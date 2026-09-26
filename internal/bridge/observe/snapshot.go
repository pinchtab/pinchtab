package observe

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/cdptk"
)

// MaskedValue stands in for a sensitive field's content in snapshots. Its width
// is fixed on purpose: snapshots are persisted and rendered elsewhere, so a
// length-proportional mask would leak the secret's length. It says "there is a
// value here", nothing more — an empty sensitive field carries no value at all.
const MaskedValue = "••••••••"

const maskRune = '\u2022'

func normalizeMaskedValue(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return v
	}
	for _, r := range trimmed {
		if r != maskRune {
			return v
		}
	}
	return MaskedValue
}

// IsSensitiveAutocomplete reports whether an autocomplete token marks a field
// whose content must never be printed.
func IsSensitiveAutocomplete(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "current-password", "new-password":
		return true
	}
	return false
}

// CheckedState is the accessibility tree's own "checked" property, verbatim. A bool
// could not carry it: "mixed" is a real state that both a native indeterminate
// checkbox and aria-checked="mixed" report, and absent has to mean "this node has no
// checkedness" rather than "off".
type CheckedState string

const (
	CheckedTrue  CheckedState = "true"
	CheckedFalse CheckedState = "false"
	CheckedMixed CheckedState = "mixed"
)

func checkedStateFromAX(value string) (CheckedState, bool) {
	switch CheckedState(value) {
	case CheckedTrue, CheckedFalse, CheckedMixed:
		return CheckedState(value), true
	}
	return "", false
}

// A11yNode is one snapshot node. Visible is a pointer because nil (absent on
// the wire) means the bounds pass never measured this node, which is a
// different statement from a measured false: it is set exactly when
// BoundingBox is.
type A11yNode struct {
	Ref            string       `json:"ref"`
	Role           string       `json:"role"`
	Name           string       `json:"name"`
	Depth          int          `json:"depth"`
	Value          string       `json:"value,omitempty"`
	Label          string       `json:"label,omitempty"`
	Placeholder    string       `json:"placeholder,omitempty"`
	Alt            string       `json:"alt,omitempty"`
	Title          string       `json:"title,omitempty"`
	TestID         string       `json:"testid,omitempty"`
	Text           string       `json:"text,omitempty"`
	Tag            string       `json:"tag,omitempty"`
	Disabled       bool         `json:"disabled,omitempty"`
	Focused        bool         `json:"focused,omitempty"`
	Checked        CheckedState `json:"checked,omitempty"`
	Hidden         bool         `json:"hidden,omitempty"`
	NodeID         int64        `json:"nodeId,omitempty"`
	FrameID        string       `json:"frameId,omitempty"`
	FrameURL       string       `json:"frameUrl,omitempty"`
	FrameName      string       `json:"frameName,omitempty"`
	ChildFrameID   string       `json:"childFrameId,omitempty"`
	ChildFrameURL  string       `json:"childFrameUrl,omitempty"`
	ChildFrameName string       `json:"childFrameName,omitempty"`
	BoundingBox    *BoundingBox `json:"boundingBox,omitempty"`
	Visible        *bool        `json:"visible,omitempty"`
	// Ref of the nearest ancestor that was itself emitted; "" for a root. Depth
	// cannot stand in for it: skipped wrappers still count towards Depth, so the
	// nearest earlier shallower node is often not an ancestor at all.
	Parent string `json:"-" yaml:"-"`
}

// BoundingBox is a CSS-pixel rectangle for a snapshot node. Populated only by
// PairedCapture when CaptureOpts.WithBounds is true. Coordinate space depends
// on PairedResult.CoordinateSpace: viewport-relative by default, document
// coordinates when BeyondViewport is on, and clip-relative when selector
// scoping crops the image.
type BoundingBox struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type RawAXNode struct {
	NodeID           string      `json:"nodeId"`
	Ignored          bool        `json:"ignored"`
	Role             *RawAXValue `json:"role"`
	Name             *RawAXValue `json:"name"`
	Value            *RawAXValue `json:"value"`
	Properties       []RawAXProp `json:"properties"`
	ChildIDs         []string    `json:"childIds"`
	BackendDOMNodeID int64       `json:"backendDOMNodeId"`
	FrameID          string      `json:"-"`
	FrameURL         string      `json:"-"`
	FrameName        string      `json:"-"`
	FrameOwnerNodeID int64       `json:"-"`
}

type RawAXTreeResponse struct {
	Nodes []RawAXNode `json:"nodes"`
}

type RawFrame struct {
	ID       string `json:"id"`
	URL      string `json:"url,omitempty"`
	Name     string `json:"name,omitempty"`
	LoaderID string `json:"loaderId,omitempty"`
}

type RawFrameTree struct {
	Frame       RawFrame       `json:"frame"`
	ChildFrames []RawFrameTree `json:"childFrames"`
}

func FrameIDs(tree RawFrameTree) []string {
	ids := make([]string, 0, 1+len(tree.ChildFrames))
	var walk func(RawFrameTree)
	walk = func(t RawFrameTree) {
		if t.Frame.ID != "" {
			ids = append(ids, t.Frame.ID)
		}
		for _, child := range t.ChildFrames {
			walk(child)
		}
	}
	walk(tree)
	return ids
}

func FrameMap(tree RawFrameTree) map[string]RawFrame {
	frames := make(map[string]RawFrame, 1+len(tree.ChildFrames))
	var walk func(RawFrameTree)
	walk = func(t RawFrameTree) {
		if t.Frame.ID != "" {
			frames[t.Frame.ID] = t.Frame
		}
		for _, child := range t.ChildFrames {
			walk(child)
		}
	}
	walk(tree)
	return frames
}

func FrameOwnerMap(ctx context.Context, tree RawFrameTree) map[string]int64 {
	owners := make(map[string]int64, len(tree.ChildFrames))
	var walk func(RawFrameTree)
	walk = func(t RawFrameTree) {
		for _, child := range t.ChildFrames {
			if child.Frame.ID != "" {
				var backendNodeID cdp.BackendNodeID
				err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
					var innerErr error
					backendNodeID, _, innerErr = dom.GetFrameOwner(cdp.FrameID(child.Frame.ID)).Do(ctx)
					return innerErr
				}))
				if err == nil && backendNodeID != 0 {
					owners[child.Frame.ID] = int64(backendNodeID)
				}
			}
			walk(child)
		}
	}
	walk(tree)
	return owners
}

func FetchFrameTree(ctx context.Context) (RawFrameTree, error) {
	var frameTreeResult json.RawMessage
	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return chromedp.FromContext(ctx).Target.Execute(ctx, "Page.getFrameTree", nil, &frameTreeResult)
	})); err != nil {
		return RawFrameTree{}, err
	}

	var frameResp struct {
		FrameTree RawFrameTree `json:"frameTree"`
	}
	if err := json.Unmarshal(frameTreeResult, &frameResp); err != nil {
		return RawFrameTree{}, err
	}
	return frameResp.FrameTree, nil
}

// FrameContext bundles the request-scoped frame metadata derived from a single
// Page.getFrameTree fetch: the raw tree, the id→frame map, and the
// child-frame-id→owner-backend-node map. It is the shared substrate for both
// FetchAXTree's per-frame merge and frame-scope resolution in the handlers, so
// the getFrameTree + per-child GetFrameOwner sequence is issued once per call.
type FrameContext struct {
	Tree   RawFrameTree
	Frames map[string]RawFrame
	Owners map[string]int64
}

// FetchFrameContext fetches the frame tree once and derives the frame and owner
// maps from it. It returns the error from the underlying tree fetch unchanged;
// callers that can tolerate a missing tree (e.g. FetchAXTree's single-frame
// fallback) handle that error themselves.
func FetchFrameContext(ctx context.Context) (FrameContext, error) {
	tree, err := FetchFrameTree(ctx)
	if err != nil {
		return FrameContext{}, err
	}
	return FrameContext{
		Tree:   tree,
		Frames: FrameMap(tree),
		Owners: FrameOwnerMap(ctx, tree),
	}, nil
}

const hiddenPageRenderWait = time.Second

const awaitRenderedFrameJS = `new Promise(resolve => {
	const fallback = setTimeout(resolve, 500);
	requestAnimationFrame(() => requestAnimationFrame(() => { clearTimeout(fallback); resolve(); }));
})`

func renderHiddenPage(ctx context.Context, topFrameID string) error {
	var visibility string
	if err := cdptk.EvaluateInIsolatedWorld(ctx, topFrameID, `document.visibilityState`, &visibility); err != nil {
		return fmt.Errorf("read visibility state: %w", err)
	}
	if visibility != "hidden" {
		return nil
	}
	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return emulation.SetFocusEmulationEnabled(true).Do(ctx)
	})); err != nil {
		return fmt.Errorf("enable focus emulation: %w", err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, hiddenPageRenderWait)
	defer cancel()
	if err := cdptk.EvaluateInIsolatedWorld(waitCtx, topFrameID, awaitRenderedFrameJS, nil); err != nil {
		return fmt.Errorf("await rendered frame: %w", err)
	}
	return nil
}

func FetchAXTree(ctx context.Context) ([]RawAXNode, error) {
	fc, err := FetchFrameContext(ctx)
	if err != nil {
		return fetchAXTreeForFrame(ctx, "")
	}
	if err := renderHiddenPage(ctx, fc.Tree.Frame.ID); err != nil {
		slog.Debug("render hidden page before accessibility read", "err", err)
	}

	frameMap := fc.Frames
	ownerMap := fc.Owners
	ids := FrameIDs(fc.Tree)
	if len(ids) == 0 {
		return fetchAXTreeForFrame(ctx, "")
	}
	// Process child frames before the root: the root fetch uses pierce:true
	// and returns child-frame nodes too, but tags them with FrameID=root and
	// FrameOwnerNodeID=0. The seen[] dedup below is first-writer-wins, so
	// leaf frames must run first to claim those nodes with the correct
	// FrameID + FrameOwnerNodeID. Without this, ChildFrameID never gets set
	// on iframe owner refs and `frame eN` silently no-ops.
	slices.Reverse(ids)

	merged := make([]RawAXNode, 0, 256)
	seen := make(map[string]bool, 256)
	for _, id := range ids {
		nodes, err := fetchAXTreeForFrame(ctx, id)
		if err != nil {
			continue
		}
		frameMeta := frameMap[id]
		for _, n := range nodes {
			n.FrameID = id
			n.FrameURL = frameMeta.URL
			n.FrameName = frameMeta.Name
			n.FrameOwnerNodeID = ownerMap[id]
			key := n.NodeID
			if key == "" {
				key = fmt.Sprintf("backend:%d:%s:%s", n.BackendDOMNodeID, n.Role.String(), n.Name.String())
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			merged = append(merged, n)
		}
	}
	if len(merged) > 0 {
		return merged, nil
	}
	return fetchAXTreeForFrame(ctx, "")
}

func fetchAXTreeForFrame(ctx context.Context, frameID string) ([]RawAXNode, error) {
	params := map[string]any{
		// pierce:true makes the accessibility tree traverse Shadow DOM boundaries,
		// exposing content inside shadow roots (issue #381).
		"pierce": true,
	}
	if frameID != "" {
		params["frameId"] = frameID
	}
	var rawResult json.RawMessage
	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return chromedp.FromContext(ctx).Target.Execute(ctx, "Accessibility.getFullAXTree", params, &rawResult)
	})); err != nil {
		return nil, err
	}
	var treeResp RawAXTreeResponse
	if err := json.Unmarshal(rawResult, &treeResp); err != nil {
		return nil, err
	}
	return treeResp.Nodes, nil
}

type RawAXValue struct {
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value"`
}

type RawAXProp struct {
	Name  string      `json:"name"`
	Value *RawAXValue `json:"value"`
}

func (v *RawAXValue) String() string {
	if v == nil || v.Value == nil {
		return ""
	}
	var s string
	if err := json.Unmarshal(v.Value, &s); err == nil {
		return s
	}
	return strings.Trim(string(v.Value), `"`)
}

var InteractiveRoles = map[string]bool{
	"button": true, "link": true, "textbox": true, "searchbox": true,
	"combobox": true, "listbox": true, "option": true, "checkbox": true,
	"radio": true, "switch": true, "slider": true, "spinbutton": true,
	"menuitem": true, "menuitemcheckbox": true, "menuitemradio": true,
	"tab": true, "treeitem": true, "iframe": true, "Iframe": true,
}

// ContextRoles are non-actionable but content-bearing roles that give an agent
// structural/semantic context about the page. They are preserved under the
// FilterInteractive filter in addition to InteractiveRoles so `snap -i` returns
// a tree that is usable without a follow-up page-text fetch.
//
// Keep this set tight:
//   - Include: headings (structure), tables (cell/columnheader/rowheader), media (image/figure/caption)
//   - Exclude: StaticText (duplicates parent names), paragraph/listitem (container noise),
//     landmarks (banner/main/navigation/region add no content)
var ContextRoles = map[string]bool{
	"heading":      true,
	"image":        true,
	"cell":         true,
	"columnheader": true,
	"rowheader":    true,
	"caption":      true,
	"figure":       true,
}

const FilterInteractive = "interactive"

// Chrome's accessibility tree marks aria-hidden/display:none nodes via the
// "hidden" boolean property.
func isAXNodeHidden(n RawAXNode) bool {
	for _, prop := range n.Properties {
		if prop.Name == "hidden" && prop.Value.String() == "true" {
			return true
		}
	}
	return false
}

func BuildSnapshot(nodes []RawAXNode, filter string, maxDepth int) ([]A11yNode, map[string]int64) {
	nodeByID := make(map[string]RawAXNode, len(nodes))
	parentMap := make(map[string]string)
	childMap := make(map[string][]string, len(nodes))
	backendToAX := make(map[int64]string, len(nodes))
	frameRoots := make(map[string][]string, 4)
	frameOwners := make(map[string]int64, 4)
	ownerToChildFrame := make(map[int64]RawFrame, 4)
	frameOrder := make([]string, 0, 4)
	seenFrames := make(map[string]bool, 4)

	for _, n := range nodes {
		nodeByID[n.NodeID] = n
		childMap[n.NodeID] = append(childMap[n.NodeID], n.ChildIDs...)
		if n.BackendDOMNodeID != 0 {
			backendToAX[n.BackendDOMNodeID] = n.NodeID
		}
		if !seenFrames[n.FrameID] {
			frameOrder = append(frameOrder, n.FrameID)
			seenFrames[n.FrameID] = true
		}
		if n.FrameOwnerNodeID != 0 && frameOwners[n.FrameID] == 0 {
			frameOwners[n.FrameID] = n.FrameOwnerNodeID
			ownerToChildFrame[n.FrameOwnerNodeID] = RawFrame{
				ID:   n.FrameID,
				URL:  n.FrameURL,
				Name: n.FrameName,
			}
		}
		for _, childID := range n.ChildIDs {
			parentMap[childID] = n.NodeID
		}
	}
	maxAncestorWalk := max(len(parentMap)+1, 1)

	// Build a set of AX node IDs that are hidden, including inherited hidden
	// status from ancestors. A child of a hidden node is also hidden.
	hiddenNodes := make(map[string]bool, len(nodes)/4)
	for _, n := range nodes {
		if isAXNodeHidden(n) {
			hiddenNodes[n.NodeID] = true
		}
	}
	isHidden := func(nodeID string) bool {
		cur := nodeID
		for range maxAncestorWalk {
			if hiddenNodes[cur] {
				return true
			}
			p, ok := parentMap[cur]
			if !ok {
				break
			}
			cur = p
		}
		return false
	}

	for _, n := range nodes {
		parentID, ok := parentMap[n.NodeID]
		if !ok {
			frameRoots[n.FrameID] = append(frameRoots[n.FrameID], n.NodeID)
			continue
		}
		parentNode, ok := nodeByID[parentID]
		if !ok || parentNode.FrameID != n.FrameID {
			frameRoots[n.FrameID] = append(frameRoots[n.FrameID], n.NodeID)
		}
	}

	rootFrameID := ""
	for _, frameID := range frameOrder {
		if frameOwners[frameID] == 0 {
			rootFrameID = frameID
			break
		}
	}
	if rootFrameID == "" && len(frameOrder) > 0 {
		rootFrameID = frameOrder[0]
	}

	topRoots := make([]string, 0, len(nodes))
	frameChildRoots := make(map[string][]string)
	for _, frameID := range frameOrder {
		roots := frameRoots[frameID]
		if len(roots) == 0 {
			continue
		}
		ownerBackendID := frameOwners[frameID]
		ownerAXID := backendToAX[ownerBackendID]
		if frameID == rootFrameID || ownerAXID == "" {
			topRoots = append(topRoots, roots...)
			continue
		}
		frameChildRoots[ownerAXID] = append(frameChildRoots[ownerAXID], roots...)
	}
	if len(topRoots) == 0 {
		for _, n := range nodes {
			topRoots = append(topRoots, n.NodeID)
		}
	}

	flat := make([]A11yNode, 0)
	refs := make(map[string]int64)
	refID := 0
	appendNode := func(n RawAXNode, depth int, parent string) string {
		role := n.Role.String()
		name := n.Name.String()
		ref := fmt.Sprintf("e%d", refID)
		entry := A11yNode{
			Ref:       ref,
			Role:      role,
			Name:      name,
			Depth:     depth,
			Parent:    parent,
			FrameID:   n.FrameID,
			FrameURL:  n.FrameURL,
			FrameName: n.FrameName,
		}
		if childFrame, ok := ownerToChildFrame[n.BackendDOMNodeID]; ok {
			entry.ChildFrameID = childFrame.ID
			entry.ChildFrameURL = childFrame.URL
			entry.ChildFrameName = childFrame.Name
		}

		if v := n.Value.String(); v != "" {
			entry.Value = normalizeMaskedValue(v)
		}
		if n.BackendDOMNodeID != 0 {
			entry.NodeID = n.BackendDOMNodeID
			refs[ref] = n.BackendDOMNodeID
		}

		for _, prop := range n.Properties {
			if prop.Name == "disabled" && prop.Value.String() == "true" {
				entry.Disabled = true
			}
			if prop.Name == "focused" && prop.Value.String() == "true" {
				entry.Focused = true
			}
			// The accessibility tree already answers this for checkboxes, radios,
			// menuitemcheckbox/radio and any custom role carrying aria-checked, and
			// it answers "mixed" for a native indeterminate box too. Reading it here
			// costs nothing: no DOM access and no extra round trip. The other route
			// — evaluating aria-checked in the page, as /checked and the check action
			// do — would add a page call to every snapshot and would have to run in
			// the best-effort DOM pass, where a failure produces an absent field that
			// every consumer reads as unchecked.
			if prop.Name == "checked" {
				if state, ok := checkedStateFromAX(prop.Value.String()); ok {
					entry.Checked = state
				}
			}
			// Unconditional by design: this pass has no DOM access, and the DOM
			// enrichment that knows whether the field is empty is best-effort. If
			// it never runs, this mask is what keeps a password out of the
			// snapshot, so it must not depend on a signal available only there.
			if prop.Name == "autocomplete" && IsSensitiveAutocomplete(prop.Value.String()) {
				entry.Value = MaskedValue
			}
		}

		// Tag nodes that are visually hidden but still present in the a11y tree
		// (e.g. display:none with explicit ARIA attributes). This lets consumers
		// (AI agents) know the content is not visible to the user.
		if isHidden(n.NodeID) {
			entry.Hidden = true
		}

		flat = append(flat, entry)
		refID++
		return ref
	}

	isSkippableNode := func(n RawAXNode) bool {
		role := n.Role.String()
		name := n.Name.String()
		if n.Ignored {
			return true
		}
		if role == "none" || role == "generic" || role == "InlineTextBox" {
			return true
		}
		if name == "" && role == "StaticText" {
			return true
		}
		return false
	}

	isFlattenableFrameRoot := func(n RawAXNode) bool {
		role := n.Role.String()
		return n.FrameOwnerNodeID != 0 && (role == "WebArea" || role == "RootWebArea")
	}

	visited := make(map[string]bool, len(nodes))
	var visitFrameRoot func(string, int, string)
	var visit func(string, int, string)

	visit = func(nodeID string, depth int, parent string) {
		if nodeID == "" || visited[nodeID] {
			return
		}
		n, ok := nodeByID[nodeID]
		if !ok {
			return
		}
		visited[nodeID] = true
		if maxDepth >= 0 && depth > maxDepth {
			return
		}

		if !isSkippableNode(n) && (filter != FilterInteractive || InteractiveRoles[n.Role.String()] || ContextRoles[n.Role.String()]) {
			parent = appendNode(n, depth, parent)
		}

		for _, childID := range childMap[nodeID] {
			visit(childID, depth+1, parent)
		}
		for _, frameRootID := range frameChildRoots[nodeID] {
			visitFrameRoot(frameRootID, depth+1, parent)
		}
	}

	visitFrameRoot = func(nodeID string, depth int, parent string) {
		n, ok := nodeByID[nodeID]
		if !ok {
			return
		}
		if isFlattenableFrameRoot(n) {
			for _, childID := range childMap[nodeID] {
				visit(childID, depth, parent)
			}
			return
		}
		visit(nodeID, depth, parent)
	}

	for _, rootID := range topRoots {
		visit(rootID, 0, "")
	}

	return flat, refs
}

func FilterSubtree(nodes []RawAXNode, scopeBackendID int64) []RawAXNode {
	scopeAXID := ""
	for _, n := range nodes {
		if n.BackendDOMNodeID == scopeBackendID {
			scopeAXID = n.NodeID
			break
		}
	}
	if scopeAXID == "" {
		return nodes
	}

	childMap := make(map[string][]string, len(nodes))
	for _, n := range nodes {
		childMap[n.NodeID] = append(childMap[n.NodeID], n.ChildIDs...)
	}

	include := make(map[string]bool)
	include[scopeAXID] = true
	// Head-index BFS: advance a cursor while appending children rather than
	// re-slicing (queue = queue[1:]) on every pop. include dedupes, so the queue
	// is bounded by the subtree size.
	queue := []string{scopeAXID}
	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		for _, cid := range childMap[cur] {
			if !include[cid] {
				include[cid] = true
				queue = append(queue, cid)
			}
		}
	}

	result := make([]RawAXNode, 0, len(include))
	for _, n := range nodes {
		if include[n.NodeID] {
			result = append(result, n)
		}
	}
	return result
}

func DiffSnapshot(prev, curr []A11yNode) (added, changed, removed []A11yNode) {
	prevMap := make(map[string]A11yNode, len(prev))
	for _, n := range prev {
		key := fmt.Sprintf("%s:%s:%d", n.Role, n.Name, n.NodeID)
		prevMap[key] = n
	}

	currMap := make(map[string]bool, len(curr))
	for _, n := range curr {
		key := fmt.Sprintf("%s:%s:%d", n.Role, n.Name, n.NodeID)
		currMap[key] = true
		old, existed := prevMap[key]
		if !existed {
			added = append(added, n)
		} else if old.Value != n.Value || old.Focused != n.Focused || old.Disabled != n.Disabled || old.Checked != n.Checked {
			changed = append(changed, n)
		}
	}

	for _, n := range prev {
		key := fmt.Sprintf("%s:%s:%d", n.Role, n.Name, n.NodeID)
		if !currMap[key] {
			removed = append(removed, n)
		}
	}

	return
}
