package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/pinchtab/pinchtab/internal/activity"
	"github.com/pinchtab/pinchtab/internal/bridge"
	bridgecdpops "github.com/pinchtab/pinchtab/internal/bridge/cdpops"
	"github.com/pinchtab/pinchtab/internal/httpx"
	"github.com/pinchtab/pinchtab/internal/routes"
	"github.com/pinchtab/pinchtab/internal/selector"
)

const (
	maxWaitTimeout   = 30_000 // 30s max
	defaultTimeout   = 10_000 // 10s default
	pollInterval     = 250 * time.Millisecond
	maxFixedWaitMS   = 30_000
	defaultIdleForMS = 500
	maxIdleForMS     = 10_000
	networkIdlePoll  = 100 * time.Millisecond
)

// waitRequest is the JSON body for POST /wait and POST /tabs/{id}/wait.
type waitRequest struct {
	TabID    string `json:"tabId,omitempty"`
	Selector string `json:"selector,omitempty"` // ref, CSS, XPath or text selector
	State    string `json:"state,omitempty"`    // "visible" (default) or "hidden"
	Text     string `json:"text,omitempty"`     // wait for text on page
	NotText  string `json:"notText,omitempty"`  // wait for text to disappear from page
	URL      string `json:"url,omitempty"`      // wait for URL glob match
	Load     string `json:"load,omitempty"`     // "ready-state" | "content-loaded" | "network-idle" (alias: networkidle)
	Fn       string `json:"fn,omitempty"`       // JS expression to poll for truthy
	Ms       *int   `json:"ms,omitempty"`       // fixed duration wait
	Timeout  *int   `json:"timeout,omitempty"`  // timeout in ms
	IdleFor  *int   `json:"idleFor,omitempty"`  // network-idle quiet period in ms (default 500, max 10000)
}

// waitResponse is the JSON response for wait endpoints.
type waitResponse struct {
	Waited    bool   `json:"waited"`
	Elapsed   int64  `json:"elapsed"`
	Match     string `json:"match,omitempty"`
	Error     string `json:"error,omitempty"`
	LastError string `json:"lastError,omitempty"`
}

func (wr *waitRequest) conditions() []string {
	candidates := []struct {
		name    string
		present bool
	}{
		{"ms", wr.Ms != nil},
		{"selector", wr.Selector != ""},
		{"text", wr.Text != ""},
		{"notText", wr.NotText != ""},
		{"url", wr.URL != ""},
		{"load", wr.Load != ""},
		{"fn", wr.Fn != ""},
	}
	var present []string
	for _, c := range candidates {
		if c.present {
			present = append(present, c.name)
		}
	}
	return present
}

func (wr *waitRequest) resolvedTimeout() time.Duration {
	ms := defaultTimeout
	if wr.Timeout != nil {
		ms = *wr.Timeout
	}
	if ms < 100 {
		ms = 100
	}
	if ms > maxWaitTimeout {
		ms = maxWaitTimeout
	}
	return time.Duration(ms) * time.Millisecond
}

func (wr *waitRequest) resolvedIdleFor() time.Duration {
	ms := defaultIdleForMS
	if wr.IdleFor != nil {
		ms = *wr.IdleFor
	}
	if ms < 0 {
		ms = 0
	}
	if ms > maxIdleForMS {
		ms = maxIdleForMS
	}
	return time.Duration(ms) * time.Millisecond
}

// canonicalLoadState maps the user-supplied --load value to a canonical
// state name and returns false if the value is not recognised. Accepts
// the legacy "networkidle" spelling as an alias for "network-idle".
func canonicalLoadState(s string) (string, bool) {
	switch s {
	case "ready-state", "content-loaded", "network-idle":
		return s, true
	case "networkidle":
		return "network-idle", true
	default:
		return "", false
	}
}

// HandleWait handles POST /wait.
//
// @Endpoint POST /wait
func (h *Handlers) HandleWait(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSONBody[waitRequest](w, r)
	if !ok {
		return
	}

	h.handleWaitCore(w, r, req)
}

// HandleTabWait handles POST /tabs/{id}/wait.
//
// @Endpoint POST /tabs/{id}/wait
func (h *Handlers) HandleTabWait(w http.ResponseWriter, r *http.Request) {
	h.withPathTabIDBody(w, r, h.HandleWait)
}

func (h *Handlers) handleWaitCore(w http.ResponseWriter, r *http.Request, req waitRequest) {
	start := time.Now()

	conditions := req.conditions()
	if len(conditions) == 0 {
		respondMissingParameter(w, missingParameter("selector").or("text, notText, url, load, fn, or ms"))
		return
	}
	if len(conditions) > 1 {
		httpx.ErrorCode(w, 400, "multiple_wait_conditions",
			fmt.Sprintf("wait takes one condition but got %s; pick one of selector, text, notText, url, load, fn, or ms", strings.Join(conditions, ", ")),
			false, map[string]any{"fields": conditions})
		return
	}
	mode := conditions[0]
	if err := validateWaitState(mode, req.State); err != nil {
		httpx.Error(w, 400, err)
		return
	}

	h.recordActivity(r, activity.Update{Action: "wait." + mode, TabID: req.TabID})
	if mode == "fn" && !h.evaluateEnabled() {
		h.writeCapabilityDisabled(w, routes.CapEvaluate)
		return
	}

	if mode == "ms" {
		h.handleFixedWait(w, r, req, start)
		return
	}

	ctx, resolvedTabID, ok := h.guardedTabContext(w, r, req.TabID, guardDialogBlocked|guardDomainPolicy)
	if !ok {
		return
	}

	tCtx, tCancel := context.WithTimeout(ctx, req.resolvedTimeout())
	defer tCancel()
	go httpx.CancelOnClientDone(r.Context(), tCancel)

	if canonical, _ := canonicalLoadState(req.Load); mode == "load" && canonical == "network-idle" {
		h.handleNetworkIdleWait(w, tCtx, start, resolvedTabID, req.resolvedIdleFor())
		return
	}
	condition, err := h.waitConditionFor(mode, req, resolvedTabID)
	if errors.Is(err, errWaitRefNotFound) {
		httpx.ErrorCode(w, http.StatusNotFound, "ref_not_found", err.Error(), false,
			map[string]any{"hint": "Take a fresh snapshot and wait on a ref it returns."})
		return
	}
	if err != nil {
		httpx.Error(w, 400, err)
		return
	}

	err = pollUntil(tCtx, pollInterval, func() (bool, error) { return condition.probe(tCtx) })
	switch {
	case errors.Is(err, bridge.ErrInvalidSelector):
		h.respondSelectorFailure(w, err, req.Selector)
	case errors.Is(err, errInvalidWaitFn):
		httpx.ErrorCode(w, 400, "invalid_fn", err.Error(), false, nil)
	case err == nil:
		httpx.JSON(w, 200, waitResponse{
			Waited:  true,
			Elapsed: time.Since(start).Milliseconds(),
			Match:   condition.label,
		})
	default:
		elapsed := time.Since(start).Milliseconds()
		httpx.JSON(w, 200, waitResponse{
			Waited:    false,
			Elapsed:   elapsed,
			Error:     fmt.Sprintf("timeout after %dms waiting for %s", elapsed, mode),
			LastError: condition.lastError,
		})
	}
}

func (h *Handlers) handleFixedWait(w http.ResponseWriter, r *http.Request, req waitRequest, start time.Time) {
	if _, tabID, err := h.tabContext(r, req.TabID); err == nil && h.refuseIfDialogBlocked(w, tabID) {
		return
	}
	ms := min(max(*req.Ms, 0), maxFixedWaitMS)
	select {
	case <-time.After(time.Duration(ms) * time.Millisecond):
		httpx.JSON(w, 200, waitResponse{
			Waited:  true,
			Elapsed: time.Since(start).Milliseconds(),
			Match:   fmt.Sprintf("%dms", ms),
		})
	case <-r.Context().Done():
		httpx.JSON(w, 200, waitResponse{
			Waited:  false,
			Elapsed: time.Since(start).Milliseconds(),
			Error:   "cancelled",
		})
	}
}

type waitCondition struct {
	label     string
	probe     func(ctx context.Context) (bool, error)
	lastError string
}

func validateWaitState(mode, state string) error {
	switch {
	case state == "":
		return nil
	case mode != "selector":
		return fmt.Errorf("state applies only to a selector wait, not %s; use notText to wait for text to disappear", mode)
	case state != "visible" && state != "hidden":
		return fmt.Errorf("unsupported state: %s (supported: visible, hidden)", state)
	}
	return nil
}

func (h *Handlers) waitConditionFor(mode string, req waitRequest, tabID string) (*waitCondition, error) {
	condition := &waitCondition{}
	switch mode {
	case "selector":
		condition.label = req.Selector
		if sel := selector.Parse(req.Selector); sel.Kind == selector.KindRef {
			target, ok := h.Bridge.GetRefCache(tabID).Lookup(sel.Value)
			if !ok {
				return nil, fmt.Errorf("%w: ref %s is not in the tab's snapshot", errWaitRefNotFound, sel.Value)
			}
			condition.probe = func(ctx context.Context) (bool, error) {
				return h.probeWaitNode(ctx, target.BackendNodeID, req.State)
			}
			break
		}
		js := buildSelectorJS(req.Selector, req.State)
		condition.probe = func(ctx context.Context) (bool, error) { return h.probeWaitSelector(ctx, js) }
	case "text":
		condition.label = req.Text
		condition.probe = h.waitForTruthyJS(fmt.Sprintf(`document.body && document.body.innerText.includes(%s)`, jsonStr(req.Text)))
	case "notText":
		condition.label = "!" + req.NotText
		condition.probe = h.waitForTruthyJS(fmt.Sprintf(`!document.body || !document.body.innerText.includes(%s)`, jsonStr(req.NotText)))
	case "url":
		condition.label = req.URL
		condition.probe = func(ctx context.Context) (bool, error) {
			var href string
			if err := h.Bridge.Evaluate(ctx, "window.location.href", &href, bridge.EvalOpts{}); err != nil {
				return false, nil
			}
			return matchURLPattern(req.URL, href), nil
		}
	case "load":
		canonical, ok := canonicalLoadState(req.Load)
		if !ok {
			return nil, fmt.Errorf("unsupported load state: %s (supported: ready-state, content-loaded, network-idle)", req.Load)
		}
		condition.label = canonical
		js := `document.readyState === 'complete'`
		if canonical == "content-loaded" {
			js = `document.readyState === 'interactive' || document.readyState === 'complete'`
		}
		condition.probe = h.waitForTruthyJS(js)
	case "fn":
		js := fnProbeJS(req.Fn)
		condition.label = "fn"
		condition.probe = func(ctx context.Context) (bool, error) { return h.probeWaitFn(ctx, js, &condition.lastError) }
	}
	return condition, nil
}

func (h *Handlers) waitForTruthyJS(js string) func(ctx context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		var result bool
		err := h.Bridge.Evaluate(ctx, js, &result, bridge.EvalOpts{})
		return err == nil && result, nil
	}
}

// handleNetworkIdleWait polls the per-tab network monitor until in-flight
// requests have stayed at zero for idleFor, or the context is cancelled.
// Falls back to a readyState=='complete' check if the monitor is unavailable
// (e.g. tab created without network capture).
func (h *Handlers) handleNetworkIdleWait(w http.ResponseWriter, ctx context.Context, start time.Time, tabID string, idleFor time.Duration) {
	_, inflight, err := h.waitNetworkIdle(ctx, tabID, idleFor)
	switch {
	case errors.Is(err, errNetworkMonitorUnavailable):
		httpx.JSON(w, 200, waitResponse{
			Waited:  false,
			Elapsed: time.Since(start).Milliseconds(),
			Error:   "network monitor unavailable for tab",
		})
	case err != nil:
		elapsed := time.Since(start).Milliseconds()
		httpx.JSON(w, 200, waitResponse{
			Waited:  false,
			Elapsed: elapsed,
			Error:   fmt.Sprintf("timeout after %dms waiting for network-idle (inflight=%d)", elapsed, inflight),
		})
	default:
		httpx.JSON(w, 200, waitResponse{
			Waited:  true,
			Elapsed: time.Since(start).Milliseconds(),
			Match:   "network-idle",
		})
	}
}

var errNetworkMonitorUnavailable = errors.New("network monitor unavailable for tab")

// waitNetworkIdle polls the per-tab network monitor until in-flight requests have
// stayed at zero for idleFor, or ctx is cancelled. It returns
// errNetworkMonitorUnavailable when the tab has no network buffer, and the last
// observed in-flight count alongside any cancellation error.
func (h *Handlers) waitNetworkIdle(ctx context.Context, tabID string, idleFor time.Duration) (matched bool, inflight int, err error) {
	mon := h.Bridge.NetworkMonitor()
	var buf *bridge.NetworkBuffer
	if mon != nil {
		buf = mon.GetBuffer(tabID)
	}
	if buf == nil {
		return false, 0, errNetworkMonitorUnavailable
	}

	err = pollUntil(ctx, networkIdlePoll, func() (bool, error) {
		count, lastChange := buf.InflightStatus()
		inflight = count
		return count == 0 && time.Since(lastChange) >= idleFor, nil
	})
	if err != nil {
		return false, inflight, err
	}
	return true, inflight, nil
}

var errWaitRefNotFound = errors.New("ref not found")

const renderedPredicateJS = `function(el){return !!el&&el.isConnected&&el.getClientRects().length>0}`

func renderedStateJS(element, state string) string {
	rendered := "(" + renderedPredicateJS + ")(" + element + ")"
	if state == "hidden" {
		return "!" + rendered
	}
	return rendered
}

func buildSelectorJS(sel, state string) string {
	var element string
	switch {
	case hasPrefix(sel, "xpath:"):
		element = xpathElementJS(sel[len("xpath:"):])
	case hasPrefix(sel, "//") || hasPrefix(sel, "(//"):
		element = xpathElementJS(sel)
	case hasPrefix(sel, "text:"):
		element = fmt.Sprintf(`(function(){var w=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT);while(w.nextNode()){if(w.currentNode.textContent.includes(%s))return w.currentNode.parentElement}return null})()`, jsonStr(sel[len("text:"):]))
	default:
		element = fmt.Sprintf(`document.querySelector(%s)`, jsonStr(strings.TrimPrefix(sel, "css:")))
	}
	return selectorProbeJS(renderedStateJS(element, state))
}

func xpathElementJS(xpath string) string {
	return fmt.Sprintf(`document.evaluate(%s,document,null,XPathResult.FIRST_ORDERED_NODE_TYPE,null).singleNodeValue`, jsonStr(xpath))
}

// A node the document has dropped is as unrendered as a hidden one, so for
// state hidden it matches; any other probe failure keeps the poll waiting.
func (h *Handlers) probeWaitNode(ctx context.Context, backendNodeID int64, state string) (bool, error) {
	var matched bool
	err := h.Bridge.CallFunctionOnNode(ctx, backendNodeID, "function(){return "+renderedStateJS("this", state)+"}", nil, &matched)
	switch {
	case err == nil:
		return matched, nil
	case errors.Is(err, bridgecdpops.ErrNodeDetached), strings.Contains(err.Error(), "No node with given id"):
		return state == "hidden", nil
	default:
		return false, nil
	}
}

// A selector the DOM cannot parse throws a SyntaxError on every poll, so it is
// caught in the page and reported as a value rather than read as "absent": for
// state hidden, "absent" is exactly the false success a typo used to earn.
func selectorProbeJS(matched string) string {
	return "(function(){try{return {matched:" + matched + "}}catch(e){if(e.name==='SyntaxError')return {invalid:e.message};throw e}})()"
}

type waitSelectorProbe struct {
	Matched bool   `json:"matched"`
	Invalid string `json:"invalid"`
}

func (h *Handlers) probeWaitSelector(ctx context.Context, js string) (bool, error) {
	var probe waitSelectorProbe
	if err := h.Bridge.Evaluate(ctx, js, &probe, bridge.EvalOpts{}); err != nil {
		return false, nil
	}
	if probe.Invalid != "" {
		return false, fmt.Errorf("%w: %s", bridge.ErrInvalidSelector, probe.Invalid)
	}
	return probe.Matched, nil
}

var errInvalidWaitFn = errors.New("invalid fn")

// A throw is caught in the page and reported as a value so the poll can keep
// waiting on a page that is still loading; a fn that does not parse fails the
// whole expression, which surfaces as a SyntaxError exception instead.
func fnProbeJS(fn string) string {
	return "(function(){var v;try{v=(function(){return " + fn + "})()}catch(e){return {thrown:String(e)}}return {matched:!!v}})()"
}

type waitFnProbe struct {
	Matched bool   `json:"matched"`
	Thrown  string `json:"thrown"`
}

func (h *Handlers) probeWaitFn(ctx context.Context, js string, lastError *string) (bool, error) {
	var probe waitFnProbe
	err := h.Bridge.Evaluate(ctx, js, &probe, bridge.EvalOpts{})
	var exc *runtime.ExceptionDetails
	if errors.As(err, &exc) && exc.Exception != nil && exc.Exception.ClassName == "SyntaxError" {
		message, _, _ := strings.Cut(exc.Exception.Description, "\n")
		return false, fmt.Errorf("%w: %s", errInvalidWaitFn, message)
	}
	if err != nil {
		return false, nil
	}
	*lastError = probe.Thrown
	return probe.Matched, nil
}

// The glob must match through the end of the URL, and a pattern that names no
// query or fragment is matched against the URL without them: "**/dashboard" is a
// page, so a login page carrying ?next=/dashboard keeps the caller waiting while a
// landing on /dashboard?welcome=1 does not. A pattern may still start anywhere,
// which is what keeps "*page2.html" matching a full URL.
func matchURLPattern(pattern, rawURL string) bool {
	re, err := regexp.Compile(globToRegexp(pattern) + "$")
	if err != nil {
		return false
	}
	target := rawURL
	if !strings.ContainsAny(pattern, "?#") {
		target = withoutQueryAndFragment(rawURL)
	}
	return re.MatchString(target) || re.MatchString(withoutRootSlash(target))
}

func globToRegexp(pattern string) string {
	var b strings.Builder
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				b.WriteString(".*")
				i++
				continue
			}
			b.WriteString("[^/]*")
		case '?', '.', '+', '^', '$', '{', '}', '(', ')', '|', '[', ']', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func withoutQueryAndFragment(rawURL string) string {
	if i := strings.IndexAny(rawURL, "?#"); i >= 0 {
		return rawURL[:i]
	}
	return rawURL
}

// Chrome reports an origin as "https://h/", so a pattern naming the bare origin
// must match it.
func withoutRootSlash(target string) string {
	u, err := url.Parse(target)
	if err != nil || u.Path != "/" {
		return target
	}
	return strings.TrimSuffix(target, "/")
}

func jsonStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func hasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}
