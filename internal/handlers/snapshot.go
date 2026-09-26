package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/browserops"
	"github.com/pinchtab/pinchtab/internal/browsers"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/httpx"
	selectorpkg "github.com/pinchtab/pinchtab/internal/selector"
	"gopkg.in/yaml.v3"
)

// HandleSnapshot returns the accessibility tree of a tab.
//
// @Endpoint GET /snapshot
// @Description Returns the page structure with clickable elements, form fields, and text content
//
// @Param tabId string query Tab ID (required)
// @Param filter string query Filter type: "interactive" for clickable/inputs only, "all" for everything (optional, default: "all")
// @Param interactive bool query Alias for filter: true means filter=interactive, false means filter=all; a value contradicting an explicit filter is a 400 (optional)
// @Param depth int query Max nesting depth (optional, default: -1 for full tree)
// @Param maxTokens int query Token budget for the response (optional, positive)
// @Param format string query Output format: "json", "compact", "text" or "yaml" (optional, default: "json")
// @Param diff bool query Include diff with previous snapshot (optional, default: false)
// @Param output string query Write to file instead of response (optional)
//
// @Response 200 application/json Returns accessibility tree with refs
// @Response 400 application/json Invalid tabId or parameters
// @Response 404 application/json Tab not found
//
// @Example curl all elements:
//
//	curl "http://localhost:9867/snapshot?tabId=abc123"
//
// @Example curl interactive only:
//
//	curl "http://localhost:9867/snapshot?tabId=abc123&filter=interactive"
//
// @Example curl compact:
//
//	curl "http://localhost:9867/snapshot?tabId=abc123&filter=interactive&format=compact"
//
// @Example cli:
//
//	pinchtab snap -i -c
//
// @Example python:
//
//	import requests
//	r = requests.get("http://localhost:9867/snapshot", params={"tabId": "abc123", "filter": "interactive"})
//	tree = r.json()
//
// attachIgnoredParams reports the query parameters the server did not read. A caller that
// mistypes a flag otherwise gets a plausible-looking answer to a question it did not ask —
// which is exactly how `compact=true` survived in the CLI for as long as it did.
func attachIgnoredParams(data map[string]any, ignored []string) map[string]any {
	if len(ignored) > 0 {
		data["ignoredParams"] = ignored
	}
	return data
}

// estimateSnapshotTokens converts framing bytes into the same tokens the truncator
// charges nodes in. Four bytes per token is the approximation the budget rests on,
// and the reserve has to be denominated in it or the two halves of the ceiling
// would be measured in different units.
//
// It rounds UP where the truncator's charge rounds down, and the asymmetry is the
// point: a charge that rounds down can spend a fraction of a token it did not pay
// for, while a reserve that rounds down leaves a fraction of the framing unfunded.
// Both were floors to begin with, and the two remainders met — framing of 44.75
// tokens reserved 44, and a 100-token budget returned 101.
func estimateSnapshotTokens(bytes int) int {
	return (bytes + 3) / 4
}

// snapshotFramingReserve is what this reply costs before a node is written. The
// untrusted-content wrapper is included when the configuration turns it on: it is
// decided by config rather than by the scan — scanSnapshotIDPI reads
// IDPI.Enabled && IDPI.WrapContent — so it is knowable here, ahead of the scan
// that deliberately runs after truncation. It is also the larger of the two
// framings, being a fixed advisory paragraph.
func (h *Handlers) snapshotFramingReserve(format, timestamp, title, url string, count int, scope *frameDisclosure, hint string, ignored []string, maxTokens int) int {
	n := len(snapshotFraming(format, snapshotHeader(format, timestamp, title, url, count, scope), hint, ignored, true, maxTokens))
	if h.Config != nil && h.Config.IDPI.Enabled && h.Config.IDPI.WrapContent && h.IDPIGuard != nil {
		n += len(h.IDPIGuard.WrapContent("", url))
	}
	return n
}

// snapshotFramingIsReserved reports whether the reply carries the plain-text framing
// the reserve prices. json and yaml carry no header or advisory — only the node
// array is budgeted.
func snapshotFramingIsReserved(format string) bool {
	return format == "compact" || format == "text"
}

// snapshotNodeBudget is what is left of maxTokens for nodes once the framing is paid
// for. It holds back one token more than the framing: the truncator rounds its
// charge down, so it can spend up to three bytes past the budget it is handed.
func (h *Handlers) snapshotNodeBudget(format, timestamp, title, url string, count int, scope *frameDisclosure, hint string, ignored []string, maxTokens int) int {
	if !snapshotFramingIsReserved(format) {
		return maxTokens
	}
	reserve := estimateSnapshotTokens(h.snapshotFramingReserve(format, timestamp, title, url, count, scope, hint, ignored, maxTokens))
	return max(maxTokens-reserve-1, 0)
}

func ignoredParamsComment(ignored []string) string {
	if len(ignored) == 0 {
		return ""
	}
	return fmt.Sprintf("# ignored params: %s\n", strings.Join(ignored, ", "))
}

// snapshotFraming is everything the caller is sent that is not a node: the header,
// the hint, the ignored-params comment, and the blank line the text layout puts
// between them and the tree.
//
// It is built once and used twice — measured to reserve budget, then written — so
// the charge cannot drift from the output. Building a second model of the framing
// in order to price it is the mistake nodeCost already avoids by rendering through
// appendNode rather than describing it.
func snapshotFraming(format, header, hint string, ignored []string, truncated bool, maxTokens int) string {
	var b strings.Builder
	b.WriteString(header)
	// Only the compact layout annotates the header with the budget; text does not,
	// and this reproduces each exactly rather than making them agree.
	if truncated && format != "text" {
		fmt.Fprintf(&b, " (truncated to ~%d tokens)", maxTokens)
	}
	b.WriteString("\n")
	if hint != "" {
		fmt.Fprintf(&b, "# hint: %s\n", hint)
	}
	b.WriteString(ignoredParamsComment(ignored))
	if format == "text" {
		b.WriteString("\n")
	}
	return b.String()
}

func snapshotFormatCarriesMetadata(format string) bool {
	return format == "json" || format == "yaml"
}

func (h *Handlers) HandleSnapshot(w http.ResponseWriter, r *http.Request) {
	controls, err := ParseSnapshotCostControls(r.URL.Query())
	if err != nil {
		httpx.Error(w, 400, err)
		return
	}
	filter := controls.Filter

	tabID := r.URL.Query().Get("tabId")
	effectiveCfg, snapChromeRoute, ok := h.resolveReadRouting(w, r, tabID, "snapshot", browsers.ShapeStaticSnapshot)
	if !ok {
		return
	}

	if !h.ensureBrowserOrRespond(w, effectiveCfg) {
		return
	}

	doDiff := r.URL.Query().Get("diff") == "true"
	format := controls.Format
	output := r.URL.Query().Get("output")
	outputPath := r.URL.Query().Get("path")
	selector := r.URL.Query().Get("selector")
	reqNoAnim := r.URL.Query().Get("noAnimations") == "true"
	maxDepth := controls.MaxDepth
	maxTokens := controls.MaxTokens
	wireCarriesMetadata := snapshotFormatCarriesMetadata(format)

	resolvedTabID, tCtx, cancel, ok := h.resolveReadContext(w, r, tabID, effectiveCfg.ActionTimeout)
	if !ok {
		return
	}
	defer h.armIdleLifecycle(resolvedTabID)
	defer cancel()

	if reqNoAnim && !h.Config.NoAnimations {
		if err := bridge.DisableAnimationsOnce(tCtx); err != nil {
			httpx.Error(w, 500, fmt.Errorf("disable animations: %w", err))
			return
		}
	}

	var flat []bridge.A11yNode
	var url, title string
	var scopeNodeID int64

	frameScope := h.selectorFrameID(resolvedTabID)
	scopeInfo := h.frameDisclosureFor(tCtx, resolvedTabID, frameScope)
	ghostRoute := snapChromeRoute != nil && snapChromeRoute.UsedBrowser == config.BrowserGhostChrome
	var modalOpen bool
	if frameScope != "" || selector != "" || !ghostRoute {
		// Frame-scoped or selector-scoped: inline AX tree fetch with scoping.
		var rawNodes []bridge.RawAXNode
		stable := false
		for attempt := 0; attempt < 2; attempt++ {
			var modalNodeID int64
			var modalErr error
			if !ghostRoute {
				modalNodeID, modalOpen, modalErr = bridge.TopmostModalNodeID(tCtx, frameScope)
				if modalErr != nil {
					respondSelectorFailure(w, modalErr)
					return
				}
			}

			candidateNodes, candidateScope, scopeErr := h.scopedSnapshotNodes(
				tCtx, resolvedTabID, frameScope, selector, modalNodeID, modalOpen,
			)
			if !ghostRoute {
				afterNodeID, afterOpen, recheckErr := bridge.TopmostModalNodeID(tCtx, frameScope)
				if recheckErr != nil {
					respondSelectorFailure(w, fmt.Errorf("recheck topmost dialog: %w", recheckErr))
					return
				}
				if modalNodeID != afterNodeID || modalOpen != afterOpen {
					continue
				}
			}
			if scopeErr != nil {
				respondSelectorFailure(w, scopeErr)
				return
			}
			rawNodes, scopeNodeID, stable = candidateNodes, candidateScope, true
			break
		}
		if !stable {
			httpx.Error(w, http.StatusConflict, fmt.Errorf("topmost dialog changed twice during snapshot; retry after the page settles"))
			return
		}

		flat, _ = bridge.BuildSnapshot(rawNodes, filter, maxDepth)
		if wireCarriesMetadata {
			_ = bridge.EnrichA11yNodesWithDOMMetadata(tCtx, flat)
		}
		url, _ = h.Bridge.CurrentURL(tCtx)
		title, _ = h.Bridge.CurrentTitle(tCtx)
	} else {
		// Unscoped: delegate to Bridge (enables ghost-chrome routing via BridgeAdapter).
		result, err := h.Bridge.Snapshot(tCtx, resolvedTabID, filter, bridge.ContentParams{
			MaxDepth:     maxDepth,
			SkipMetadata: !wireCarriesMetadata,
		})
		if err != nil {
			httpx.Error(w, 500, fmt.Errorf("snapshot: %w", err))
			return
		}
		flat = result.Nodes
		url = result.URL
		title = result.Title
		if result.Route != nil {
			snapChromeRoute = result.Route
		}
	}

	var scopedEmptyHint string
	if len(flat) == 0 && selector != "" && scopeNodeID != 0 {
		var elemInfo string
		nodeInfo, descErr := h.Bridge.DescribeNode(tCtx, scopeNodeID)
		if descErr == nil && nodeInfo != nil {
			tag := nodeInfo.LocalName
			childCount := nodeInfo.ChildNodeCount
			attrs := ""
			for i := 0; i+1 < len(nodeInfo.Attributes); i += 2 {
				switch nodeInfo.Attributes[i] {
				case "id":
					attrs += "#" + nodeInfo.Attributes[i+1]
				case "class":
					classes := strings.Fields(nodeInfo.Attributes[i+1])
					if len(classes) > 0 {
						attrs += "." + strings.Join(classes[:min(2, len(classes))], ".")
					}
				}
			}
			if tag != "" {
				elemInfo = fmt.Sprintf("<%s%s> with %d child nodes", tag, attrs, childCount)
			}
		}
		if elemInfo != "" {
			scopedEmptyHint = fmt.Sprintf("Element exists in DOM (%s) but has no accessible nodes. Use `text` with the same selector, or `eval`, to extract content.", elemInfo)
		} else if descErr == nil {
			scopedEmptyHint = "Element exists in DOM but has no accessible nodes. Use `text` with the same selector, or `eval`, to extract content."
		}
	}

	prev := h.Bridge.GetRefCache(resolvedTabID)
	var prevNodes []bridge.A11yNode
	if doDiff && prev != nil {
		prevNodes = prev.Nodes
	}
	var removed []bridge.A11yNode
	if prevNodes != nil {
		_, _, removed = bridge.DiffSnapshot(prevNodes, flat)
	}
	compactDiff := prevNodes != nil && format == "compact"
	removedLine := snapshotRemovedLine(removed, -1)
	var fileStamp string
	if output == "file" {
		fileStamp = time.Now().Format(time.RFC3339)
	}

	truncated := false
	if maxTokens > 0 {
		// The budget has to cover the reply, not just the part of it made of nodes.
		// TruncateToTokens was fitting the tree to maxTokens and the header was then
		// written on top of it, so what the caller received was over by whatever the
		// header cost — and the header carries the title and the URL, so that is a
		// page-dependent amount, not a constant to shrug at. Measured on a page with
		// an ordinary marketing title and path, a budget of 100 returned ~142 tokens.
		//
		// Reserved before allocating, with truncation assumed: a budget is a ceiling,
		// so where the two readings differ this takes the larger one. The node count
		// in the header is the pre-truncation one for the same reason — it has at
		// least as many digits as the count that will be printed.
		nodeBudget := h.snapshotNodeBudget(format, fileStamp, title, url, len(flat), scopeInfo, scopedEmptyHint, controls.Ignored, maxTokens)
		if compactDiff {
			flat, truncated, removedLine = fitCompactDiff(prevNodes, flat, removed, nodeBudget)
		} else {
			flat, truncated = bridge.TruncateToTokens(flat, nodeBudget, format)
		}
	}

	cache := bridge.EpochRefs(prev, flat)
	h.Bridge.SetRefCache(resolvedTabID, cache)
	publishVocab(w, resolvedTabID, cache.DomEpoch)

	h.recordResolvedURL(r, url)

	// IDPI: scan accessibility-tree node names and values for injection patterns.
	// The scan runs after the snapshot is built so truncation has already reduced
	// the corpus. Headers are set before any write so they always reach the client.
	idpiResult := h.scanSnapshotIDPI(w, flat)
	if idpiResult.Blocked {
		return
	}
	render := snapshotRender{
		title:           title,
		url:             url,
		scope:           scopeInfo,
		route:           snapChromeRoute,
		nodes:           flat,
		prev:            prevNodes,
		removed:         removed,
		removedLine:     removedLine,
		hint:            scopedEmptyHint,
		ignored:         controls.Ignored,
		truncated:       truncated,
		maxTokens:       maxTokens,
		vocabularyToken: cache.DomEpoch,
		idpi:            idpiResult,
		timestamp:       fileStamp,
	}
	if h.IDPIGuard != nil {
		render.wrap = h.IDPIGuard.WrapContent
	}

	if output != "file" {
		content, contentType, _, err := renderSnapshot(format, render)
		if err != nil {
			httpx.Error(w, 500, err)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(200)
		_, _ = w.Write(content)
		return
	}

	snapshotDir := filepath.Join(h.Config.StateDir, "snapshots")
	if err := os.MkdirAll(snapshotDir, 0750); err != nil {
		httpx.Error(w, 500, fmt.Errorf("create snapshot dir: %w", err))
		return
	}
	timestamp := exportTimestamp()
	content, _, ext, err := renderSnapshot(format, render)
	if err != nil {
		httpx.Error(w, 500, err)
		return
	}

	var filePath string
	if outputPath != "" {
		safe, err := httpx.SafeCreatePath(h.Config.StateDir, outputPath)
		if err != nil {
			httpx.Error(w, 400, fmt.Errorf("invalid path: %w", err))
			return
		}
		absBase, _ := filepath.Abs(h.Config.StateDir)
		absPath, err := filepath.Abs(safe)
		if err != nil || !strings.HasPrefix(absPath, absBase+string(filepath.Separator)) {
			httpx.Error(w, 400, fmt.Errorf("invalid output path"))
			return
		}
		filePath = absPath
		if err := os.MkdirAll(filepath.Dir(filePath), 0750); err != nil {
			httpx.Error(w, 500, fmt.Errorf("create output dir: %w", err))
			return
		}
		// A caller-named path keeps overwriting: this fix is about generated
		// default names, and a caller who names a file is entitled to replace it.
		if err := os.WriteFile(filePath, content, 0600); err != nil {
			httpx.Error(w, 500, fmt.Errorf("write snapshot: %w", err))
			return
		}
	} else {
		filePath, err = writeUniqueFile(snapshotDir, "snapshot-"+timestamp, ext, content)
		if err != nil {
			httpx.Error(w, 500, fmt.Errorf("write snapshot: %w", err))
			return
		}
	}

	httpx.JSON(w, 200, attachIgnoredParams(map[string]any{
		"path":      filePath,
		"size":      len(content),
		"format":    format,
		"timestamp": timestamp,
	}, controls.Ignored))
}

type snapshotRender struct {
	title, url      string
	scope           *frameDisclosure
	route           *browserops.RouteMetadata
	nodes           []bridge.A11yNode
	prev            []bridge.A11yNode
	removed         []bridge.A11yNode
	removedLine     string
	hint            string
	ignored         []string
	truncated       bool
	maxTokens       int
	vocabularyToken string
	idpi            snapshotIDPIResult
	wrap            func(content, url string) string
	timestamp       string
}

func (in snapshotRender) diff() bool { return in.prev != nil }

func (in snapshotRender) wrapped(content string) string {
	if in.idpi.WrapContent && in.wrap != nil {
		return in.wrap(content, in.url)
	}
	return content
}

func renderSnapshot(format string, in snapshotRender) (content []byte, contentType, ext string, err error) {
	switch {
	case format == "compact":
		return []byte(renderSnapshotCompact(in)), "text/plain; charset=utf-8", ".txt", nil
	case format == "text" && !in.diff():
		return []byte(renderSnapshotText(in)), "text/plain; charset=utf-8", ".txt", nil
	case format == "yaml":
		data := snapshotData(in)
		if data["route"], err = jsonShape(in.route); err != nil {
			return nil, "", "", fmt.Errorf("marshal route: %w", err)
		}
		content, err = yaml.Marshal(data)
		if err != nil {
			return nil, "", "", fmt.Errorf("marshal yaml: %w", err)
		}
		return content, "text/yaml; charset=utf-8", ".yaml", nil
	default:
		content, err = json.Marshal(snapshotData(in))
		if err != nil {
			return nil, "", "", fmt.Errorf("marshal snapshot: %w", err)
		}
		return append(content, '\n'), "application/json", ".json", nil
	}
}

// yaml.Marshal ignores json tags, so a json-tagged struct is rendered through
// its JSON shape to keep the yaml keys identical to the json reply.
func jsonShape(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var shape any
	err = json.Unmarshal(raw, &shape)
	return shape, err
}

func renderSnapshotCompact(in snapshotRender) string {
	header := snapshotHeader("compact", in.timestamp, in.title, in.url, len(in.nodes), in.scope)
	if !in.diff() {
		return snapshotFraming("compact", header, in.hint, in.ignored, in.truncated, in.maxTokens) +
			in.wrapped(bridge.FormatSnapshotCompact(in.nodes))
	}
	added, changed, _ := bridge.DiffSnapshot(in.prev, in.nodes)
	header += compactDiffCounts(len(added), len(changed), len(in.removed))
	return snapshotFraming("compact", header, "", in.ignored, in.truncated, in.maxTokens) +
		in.wrapped(bridge.FormatSnapshotCompactDiff(in.nodes, added, changed)+in.removedLine)
}

func renderSnapshotText(in snapshotRender) string {
	header := snapshotHeader("text", in.timestamp, in.title, in.url, len(in.nodes), in.scope)
	return snapshotFraming("text", header, in.hint, in.ignored, in.truncated, in.maxTokens) +
		in.wrapped(bridge.FormatSnapshotText(in.nodes))
}

func snapshotData(in snapshotRender) map[string]any {
	data := in.scope.attach(map[string]any{
		"url":             in.url,
		"title":           in.title,
		"route":           in.route,
		"vocabularyToken": in.vocabularyToken,
	})
	if in.timestamp != "" {
		data["timestamp"] = in.timestamp
	}
	if in.diff() {
		added, changed, _ := bridge.DiffSnapshot(in.prev, in.nodes)
		data["diff"] = true
		data["added"] = added
		data["changed"] = changed
		data["removed"] = in.removed
		data["counts"] = map[string]int{
			"added":   len(added),
			"changed": len(changed),
			"removed": len(in.removed),
			"total":   len(in.nodes),
		}
	} else {
		data["nodes"] = in.nodes
		data["count"] = len(in.nodes)
		if in.hint != "" {
			data["hint"] = in.hint
		}
	}
	if in.truncated {
		data["truncated"] = true
		data["maxTokens"] = in.maxTokens
	}
	if in.idpi.Threat {
		data["idpiWarning"] = in.idpi.Reason
	}
	if in.idpi.WrapContent {
		data["untrustedContent"] = true
		data["idpiNotice"] = idpiNoticeText
	}
	return attachIgnoredParams(data, in.ignored)
}

// snapshotCompactHeader and snapshotTextHeader are the one place each header shape is built,
// so the scope marker cannot reach three of the four sites that print one. The marker keeps
// title and url meaning what they always meant — the TAB's document — and adds the fact that
// the nodes below came from a frame inside it; re-pointing url at the frame would make one
// field mean two things depending on invisible state, which is the defect being fixed.
func snapshotCompactHeader(title, url string, count int, scope *frameDisclosure) string {
	parts := []string{"# " + title, url}
	if marker := scope.marker(); marker != "" {
		parts = append(parts, marker)
	}
	return strings.Join(append(parts, fmt.Sprintf("%d nodes", count)), " | ")
}

func compactDiffCounts(added, changed, removed int) string {
	return fmt.Sprintf(" | +%d ~%d -%d", added, changed, removed)
}

// snapshotRemovedLine lists removed refs within maxBytes, ending in an "…and N more"
// tail once the next ref would not fit; a negative maxBytes lists them all.
func snapshotRemovedLine(removed []bridge.A11yNode, maxBytes int) string {
	if len(removed) == 0 {
		return ""
	}
	moreTail := func(n int) string { return fmt.Sprintf(" …and %d more", n) }
	var b strings.Builder
	b.WriteString("# removed:")
	for i, n := range removed {
		need := b.Len() + len(" ") + len(n.Ref) + len("\n")
		if rest := len(removed) - i - 1; rest > 0 {
			need += len(moreTail(rest))
		}
		if maxBytes >= 0 && need > maxBytes {
			b.WriteString(moreTail(len(removed) - i))
			break
		}
		b.WriteByte(' ')
		b.WriteString(n.Ref)
	}
	b.WriteByte('\n')
	return b.String()
}

// fitCompactDiff fits a compact diff reply to nodeBudget. The removed line may take
// half of it, the header counts are priced at their untruncated values, and every
// kept node carrying a [+] or [~] marker is charged a token for it. The marker
// charge depends on which nodes survive, so the fit repeats until the kept set
// carries no more markers than were paid for.
func fitCompactDiff(prev, nodes, removed []bridge.A11yNode, nodeBudget int) ([]bridge.A11yNode, bool, string) {
	added, changed, _ := bridge.DiffSnapshot(prev, nodes)
	removedLine := snapshotRemovedLine(removed, nodeBudget/2*4)
	budget := nodeBudget - estimateSnapshotTokens(len(compactDiffCounts(len(added), len(changed), len(removed)))+len(removedLine))
	markersPaid := 0
	for {
		kept, truncated := bridge.TruncateToTokens(nodes, max(budget-markersPaid, 0), "compact")
		keptAdded, keptChanged, _ := bridge.DiffSnapshot(prev, kept)
		if markers := len(keptAdded) + len(keptChanged); markers > markersPaid {
			markersPaid = markers
			continue
		}
		return kept, truncated, removedLine
	}
}

func snapshotHeader(format, timestamp, title, url string, count int, scope *frameDisclosure) string {
	if format != "text" {
		return snapshotCompactHeader(title, url, count, scope)
	}
	header := snapshotTextHeader(title, url, count, scope)
	if timestamp != "" {
		header += "\n# " + timestamp
	}
	return header
}

func snapshotTextHeader(title, url string, count int, scope *frameDisclosure) string {
	header := fmt.Sprintf("# %s\n# %s\n", title, url)
	if marker := scope.marker(); marker != "" {
		header += "# " + marker + "\n"
	}
	return header + fmt.Sprintf("# %d nodes", count)
}

func (h *Handlers) scopedSnapshotNodes(
	ctx context.Context,
	tabID, frameScope, rawSelector string,
	modalNodeID int64,
	modalOpen bool,
) ([]bridge.RawAXNode, int64, error) {
	rawNodes, err := bridge.FetchAXTree(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("a11y tree: %w", err)
	}
	if !modalOpen {
		rawNodes = bridge.FilterAXNodesByFrame(rawNodes, frameScope)
	}
	scopeNodeID := int64(0)
	if modalOpen {
		if !axTreeContainsBackendNode(rawNodes, modalNodeID) {
			return nil, 0, fmt.Errorf("topmost dialog is absent from the accessibility tree")
		}
		rawNodes = bridge.FilterSubtree(rawNodes, modalNodeID)
		scopeNodeID = modalNodeID
	}

	if rawSelector == "" {
		return rawNodes, scopeNodeID, nil
	}
	if modalOpen {
		scopeNodeID, err = bridge.ResolveUnifiedSelectorWithinNode(ctx, selectorpkg.Parse(rawSelector), h.Bridge.GetRefCache(tabID), modalNodeID)
	} else {
		scopeNodeID, err = h.resolveSelectorNodeID(ctx, tabID, rawSelector)
	}
	if err != nil {
		return nil, 0, frameScopedSelectorError("selector", err)
	}
	if !axTreeContainsBackendNode(rawNodes, scopeNodeID) {
		// A valid DOM element can be absent from the accessibility tree. Return
		// an empty scoped result so FilterSubtree's legacy not-found fallback
		// cannot expose the surrounding modal or page.
		return nil, scopeNodeID, nil
	}
	return bridge.FilterSubtree(rawNodes, scopeNodeID), scopeNodeID, nil
}

func axTreeContainsBackendNode(nodes []bridge.RawAXNode, backendNodeID int64) bool {
	for _, node := range nodes {
		if node.BackendDOMNodeID == backendNodeID {
			return true
		}
	}
	return false
}

// @Endpoint GET /tabs/{id}/snapshot
func (h *Handlers) HandleTabSnapshot(w http.ResponseWriter, r *http.Request) {
	h.withPathTabID(w, r, h.HandleSnapshot)
}
