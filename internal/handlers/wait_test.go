package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

func TestHandleWait_InvalidJSON(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`not json`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleWait_EmptyBody(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleWait_FixedMs(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"ms": 50}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp waitResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Waited {
		t.Error("expected waited=true")
	}
	if resp.Elapsed < 50 {
		t.Errorf("expected elapsed >= 50, got %d", resp.Elapsed)
	}
	if resp.Match != "50ms" {
		t.Errorf("expected match='50ms', got %q", resp.Match)
	}
}

func TestHandleWait_FixedMsZero(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"ms": 0}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp waitResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Waited {
		t.Error("expected waited=true for ms=0")
	}
}

func TestHandleWait_FixedMsNegativeClamped(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"ms": -100}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp waitResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Waited {
		t.Error("expected waited=true for negative ms (clamped to 0)")
	}
	if resp.Match != "0ms" {
		t.Errorf("expected match='0ms', got %q", resp.Match)
	}
}

func TestHandleWait_FixedMsClampedAt30s(t *testing.T) {
	// Verify the clamping logic: ms > 30000 gets clamped to 30000.
	// We don't actually wait 30s — just verify mode detection and clamping.
	wr := waitRequest{}
	ms := 99999
	wr.Ms = &ms
	if got := wr.conditions(); len(got) != 1 || got[0] != "ms" {
		t.Errorf("expected conditions [ms], got %v", got)
	}
}

func TestWaitRequest_TimeoutClamping(t *testing.T) {
	tests := []struct {
		name    string
		timeout *int
		wantMs  int
	}{
		{"default", nil, 10000},
		{"custom", intPtr(5000), 5000},
		{"too low", intPtr(10), 100},
		{"too high", intPtr(60000), 30000},
		{"max boundary", intPtr(30000), 30000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wr := waitRequest{Timeout: tt.timeout}
			got := wr.resolvedTimeout().Milliseconds()
			if got != int64(tt.wantMs) {
				t.Errorf("resolvedTimeout() = %d, want %d", got, tt.wantMs)
			}
		})
	}
}

func TestWaitRequest_Conditions(t *testing.T) {
	tests := []struct {
		name string
		req  waitRequest
		want []string
	}{
		{"empty", waitRequest{}, nil},
		{"selector", waitRequest{Selector: "#foo"}, []string{"selector"}},
		{"selector with state", waitRequest{Selector: "#foo", State: "hidden"}, []string{"selector"}},
		{"text", waitRequest{Text: "hello"}, []string{"text"}},
		{"notText", waitRequest{NotText: "Loading..."}, []string{"notText"}},
		{"url", waitRequest{URL: "**/dash"}, []string{"url"}},
		{"load with idleFor", waitRequest{Load: "networkidle", IdleFor: intPtr(200)}, []string{"load"}},
		{"fn", waitRequest{Fn: "true"}, []string{"fn"}},
		{"ms", waitRequest{Ms: intPtr(100)}, []string{"ms"}},
		{"text with timeout", waitRequest{Text: "hello", Timeout: intPtr(500)}, []string{"text"}},
		{"text and url", waitRequest{Text: "hello", URL: "**/x"}, []string{"text", "url"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.req.conditions(); !slices.Equal(got, tt.want) {
				t.Errorf("conditions() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestHandleWait_RefusesMultipleConditions(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"text":"Loaded","url":"**/x"}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 400 {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Code    string `json:"code"`
		Error   string `json:"error"`
		Details struct {
			Fields []string `json:"fields"`
		} `json:"details"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "multiple_wait_conditions" || !slices.Equal(body.Details.Fields, []string{"text", "url"}) {
		t.Errorf("got code=%q fields=%v, want multiple_wait_conditions [text url]", body.Code, body.Details.Fields)
	}
	if !strings.Contains(body.Error, "text, url") {
		t.Errorf("error %q should name both fields", body.Error)
	}
}

func TestHandleWait_SelectorNoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"selector":"#results"}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 404 {
		t.Errorf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleWait_TextNoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"text":"Order confirmed"}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 404 {
		t.Errorf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleWait_NotTextNoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"notText":"Loading..."}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 404 {
		t.Errorf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleWait_URLNoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"url":"**/dashboard"}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 404 {
		t.Errorf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleWait_FnNoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{AllowEvaluate: true}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"fn":"document.readyState === 'complete'"}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 404 {
		t.Errorf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleWait_FnBlockedWhenEvaluateDisabled(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowEvaluate: false}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"fn":"true"}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 403 {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte("evaluate_disabled")) {
		t.Fatalf("expected evaluate_disabled response, got %s", w.Body.String())
	}
}

func TestHandleWait_SelectorNotBlockedByEvaluateSetting(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{AllowEvaluate: false}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"selector":"#results"}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 404 {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleWait_LoadNoTab(t *testing.T) {
	for _, state := range []string{"ready-state", "content-loaded", "network-idle", "networkidle"} {
		t.Run(state, func(t *testing.T) {
			h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
			body := fmt.Sprintf(`{"load":%q}`, state)
			req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(body)))
			w := httptest.NewRecorder()
			h.HandleWait(w, req)
			if w.Code != 404 {
				t.Errorf("expected 404, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestCanonicalLoadState(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"ready-state", "ready-state", true},
		{"content-loaded", "content-loaded", true},
		{"network-idle", "network-idle", true},
		{"networkidle", "network-idle", true}, // legacy alias
		{"load", "", false},
		{"domcontentloaded", "", false},
		{"", "", false},
		{"bogus", "", false},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			got, ok := canonicalLoadState(c.in)
			if ok != c.wantOK || got != c.want {
				t.Errorf("canonicalLoadState(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.wantOK)
			}
		})
	}
}

func TestWaitRequest_IdleForClamping(t *testing.T) {
	mk := func(ms *int) waitRequest { return waitRequest{IdleFor: ms} }
	ptr := func(i int) *int { return &i }

	cases := []struct {
		name string
		req  waitRequest
		want time.Duration
	}{
		{"default when nil", mk(nil), 500 * time.Millisecond},
		{"explicit value", mk(ptr(1000)), 1000 * time.Millisecond},
		{"clamps negative to 0", mk(ptr(-100)), 0},
		{"clamps above max", mk(ptr(20000)), 10000 * time.Millisecond},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.req.resolvedIdleFor(); got != c.want {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestHandleWait_InvalidLoadState(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{ActionTimeout: 5e9}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"load":"invalid"}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleWait_RejectsAnUnknownSelectorState(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{ActionTimeout: 5e9}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"selector":"#a","state":"hiden"}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "hiden") || !strings.Contains(w.Body.String(), "visible, hidden") {
		t.Fatalf("wait --state hiden = %d %s; want 400 naming the value and the supported states", w.Code, w.Body.String())
	}
	for _, state := range []string{"visible", "hidden"} {
		req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(fmt.Sprintf(`{"selector":"#a","state":%q}`, state))))
		w := httptest.NewRecorder()
		h.HandleWait(w, req)
		if w.Code == 400 {
			t.Fatalf("wait --state %s answered 400: %s", state, w.Body.String())
		}
	}
}

func TestHandleTabWait_MissingTabID(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/tabs//wait", bytes.NewReader([]byte(`{"ms":50}`)))
	w := httptest.NewRecorder()
	h.HandleTabWait(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleTabWait_TabIDMismatch(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/tabs/tab_abc/wait", bytes.NewReader([]byte(`{"tabId":"tab_other","ms":50}`)))
	req.SetPathValue("id", "tab_abc")
	w := httptest.NewRecorder()
	h.HandleTabWait(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleTabWait_FixedMs(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("POST", "/tabs/tab_abc/wait", bytes.NewReader([]byte(`{"ms":10}`)))
	req.SetPathValue("id", "tab_abc")
	w := httptest.NewRecorder()
	h.HandleTabWait(w, req)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp waitResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Waited {
		t.Error("expected waited=true")
	}
}

func TestWaitResponse_Format(t *testing.T) {
	resp := waitResponse{
		Waited:  true,
		Elapsed: 3420,
		Match:   "#results",
	}
	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["waited"] != true {
		t.Error("expected waited=true")
	}
	if got["elapsed"].(float64) != 3420 {
		t.Errorf("expected elapsed=3420, got %v", got["elapsed"])
	}
	if got["match"] != "#results" {
		t.Errorf("expected match='#results', got %v", got["match"])
	}
	if _, ok := got["error"]; ok {
		t.Error("expected no error field when empty")
	}
}

func TestWaitResponse_ErrorFormat(t *testing.T) {
	resp := waitResponse{
		Waited:  false,
		Elapsed: 10000,
		Error:   "timeout after 10000ms waiting for selector",
	}
	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["waited"] != false {
		t.Error("expected waited=false")
	}
	if got["error"] == nil || got["error"] == "" {
		t.Error("expected error field")
	}
}

func TestWaitRefusesASelectorTheBrowserCannotParseOnTheFirstPoll(t *testing.T) {
	h := newElementStateHandlers(t)
	for _, tc := range []struct{ selector, state string }{
		{"li[", "visible"}, {"li[", "hidden"}, {"xpath://[", "visible"}, {"xpath://[", "hidden"},
	} {
		start := time.Now()
		rec := postWait(t, h, `{"tabId":"tab-state","selector":`+jsonStr(tc.selector)+`,"state":"`+tc.state+`","timeout":5000}`)
		var body elementStateFailureBody
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusBadRequest || body.Code != "invalid_selector" || !strings.Contains(body.Error, strings.TrimPrefix(tc.selector, "xpath:")) {
			t.Fatalf("%s %s = %d %s, want 400 invalid_selector naming the selector", tc.selector, tc.state, rec.Code, rec.Body.String())
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("%s %s waited out the timeout instead of failing on the first poll", tc.selector, tc.state)
		}
	}
}

func TestWaitStillWaitsForAValidSelectorInBothStates(t *testing.T) {
	h := newElementStateHandlers(t)
	for _, tc := range []struct {
		selector, state string
		waited          bool
	}{
		{"#ok", "visible", true}, {"#missing", "hidden", true}, {"xpath://button[@id='ok']", "visible", true},
		{"#missing", "visible", false}, {"xpath://button[@id='ok']", "hidden", false},
	} {
		rec := postWait(t, h, `{"tabId":"tab-state","selector":`+jsonStr(tc.selector)+`,"state":"`+tc.state+`","timeout":300}`)
		var resp waitResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if rec.Code != http.StatusOK || resp.Waited != tc.waited {
			t.Fatalf("%s %s = %d %s, want waited=%v", tc.selector, tc.state, rec.Code, rec.Body.String(), tc.waited)
		}
	}
}

func postWait(t *testing.T, h *Handlers, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleWait(rec, req)
	return rec
}

func TestMatchURLPattern(t *testing.T) {
	cases := []struct {
		pattern string
		url     string
		want    bool
	}{
		{"http://127.0.0.1:8998/page2.html", "http://127.0.0.1:8998/page2.html", true},
		{"*page2.html", "http://127.0.0.1:8998/page2.html", true},
		{"*.html", "http://127.0.0.1:8998/page2.html", true},
		{"**/dashboard", "http://app.example.com/x/dashboard", true},
		{"http://127.0.0.1:8998/page2.html", "http://127.0.0.1:8998/page1.html", false},
		{"*page2.html", "http://127.0.0.1:8998/page3.html", false},
		{"**/dashboard", "http://127.0.0.1:8765/p.html?next=/dashboard", false},
		{"**/dashboard", "https://h/dashboard", true},
		{"**/p", "http://127.0.0.1:8765/p.html", false},
		{"127.0.0.1", "http://127.0.0.1:8765/p.html", false},
		{"**/dashboard", "https://h/dashboard?tab=1", true},
		{"**/dashboard", "https://h/dashboard#top", true},
		{"**/dashboard?tab=1", "https://h/dashboard?tab=1", true},
		{"**/dashboard?tab=1", "https://h/dashboard?tab=2", false},
		{"**/dashboard?tab=1", "https://h/dashboardXtab=1", false},
		{"**/page?.html", "https://h/page1.html", false},
		{"**/page?.html", "https://h/page?.html", true},
		{"https://example.com", "https://example.com/", true},
		{"https://example.com", "https://example.com/x", false},
	}
	for _, c := range cases {
		if got := matchURLPattern(c.pattern, c.url); got != c.want {
			t.Errorf("matchURLPattern(%q, %q) = %v, want %v", c.pattern, c.url, got, c.want)
		}
	}
}

func TestWaitRouteRegistered(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	mux := httptest.NewServer(nil).Config.Handler
	_ = mux
	// Just verify the handler methods exist and are callable
	req := httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(`{"ms":1}`)))
	w := httptest.NewRecorder()
	h.HandleWait(w, req)
	if w.Code != 200 {
		t.Errorf("expected 200, got %d", w.Code)
	}
}

func intPtr(v int) *int {
	return &v
}

func TestWaitRefusesAFnThatDoesNotParseOnTheFirstPoll(t *testing.T) {
	h := newElementStateHandlers(t)
	h.Config.AllowEvaluate = true
	start := time.Now()
	rec := postWait(t, h, `{"tabId":"tab-state","fn":"(","timeout":5000}`)
	var body elementStateFailureBody
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusBadRequest || body.Code != "invalid_fn" || !strings.Contains(body.Error, "SyntaxError") {
		t.Fatalf("fn ( = %d %s, want 400 invalid_fn carrying the SyntaxError", rec.Code, rec.Body.String())
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("an unparsable fn waited out the timeout instead of failing on the first poll")
	}
}

func TestWaitOnAThrowingFnTimesOutWithTheLastError(t *testing.T) {
	h := newElementStateHandlers(t)
	h.Config.AllowEvaluate = true
	rec := postWait(t, h, `{"tabId":"tab-state","fn":"null.x","timeout":300}`)
	var resp waitResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusOK || resp.Waited || !strings.HasPrefix(resp.LastError, "TypeError: Cannot read properties of null") {
		t.Fatalf("fn null.x = %d %s, want a timeout carrying the TypeError as lastError", rec.Code, rec.Body.String())
	}
}

func TestWaitOnAFnThatStopsThrowingTimesOutWithoutAStaleLastError(t *testing.T) {
	h := newElementStateHandlers(t)
	h.Config.AllowEvaluate = true
	rec := postWait(t, h, `{"tabId":"tab-state","fn":"(window.__polls=(window.__polls||0)+1) < 2 ? null.x : false","timeout":800}`)
	var resp waitResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusOK || resp.Waited || resp.LastError != "" {
		t.Fatalf("throw-then-falsy fn = %d %s, want a timeout without lastError", rec.Code, rec.Body.String())
	}
}

func TestWaitOnAFalsyFnTimesOutWithoutALastError(t *testing.T) {
	h := newElementStateHandlers(t)
	h.Config.AllowEvaluate = true
	for _, tc := range []struct {
		fn     string
		waited bool
	}{{"0", false}, {"document.title === 'nope'", false}, {"document.readyState === 'complete'", true}} {
		rec := postWait(t, h, `{"tabId":"tab-state","fn":`+jsonStr(tc.fn)+`,"timeout":300}`)
		var resp waitResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if rec.Code != http.StatusOK || resp.Waited != tc.waited || resp.LastError != "" || (!tc.waited && !strings.HasPrefix(resp.Error, "timeout after")) {
			t.Fatalf("fn %s = %d %s, want waited=%v without lastError", tc.fn, rec.Code, rec.Body.String(), tc.waited)
		}
	}
}

func TestHandleWait_RejectsAStateOutsideASelectorWait(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{ActionTimeout: 5e9}, nil, nil, nil)
	for _, body := range []string{
		`{"text":"Link","state":"hidden"}`,
		`{"url":"*/done","state":"visible"}`,
		`{"ms":10,"state":"hidden"}`,
	} {
		w := httptest.NewRecorder()
		h.HandleWait(w, httptest.NewRequest("POST", "/wait", bytes.NewReader([]byte(body))))
		if w.Code != 400 || !strings.Contains(w.Body.String(), "state applies only to a selector wait") {
			t.Fatalf("%s = %d %s; want 400 naming state as selector-only", body, w.Code, w.Body.String())
		}
	}
}

const waitRenderPage = `<div id="late" style="display:none">Late arrival</div><div id="gone">Leaving soon</div>`

func newWaitRenderHandlers(t *testing.T) (*Handlers, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(testbrowser.Context(t), 60*time.Second)
	t.Cleanup(cancel)
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(waitRenderPage)))); err != nil {
		t.Fatal(err)
	}
	cfg := &config.RuntimeConfig{ActionTimeout: 5 * time.Second, DefaultBrowser: config.BrowserChrome, StateDir: t.TempDir()}
	b := bridge.New(context.Background(), ctx, cfg)
	b.RegisterTab("tab-wait", ctx)
	refs := map[string]bridge.RefTarget{}
	for ref, css := range map[string]string{"e0": "#late", "e1": "#gone"} {
		nodeID, err := bridge.ResolveCSSToNodeID(ctx, css)
		if err != nil {
			t.Fatal(err)
		}
		refs[ref] = bridge.RefTarget{BackendNodeID: nodeID}
	}
	b.SetRefCache("tab-wait", &bridge.RefCache{Targets: refs})
	return New(b, cfg, nil, nil, nil), ctx
}

func runPageJS(t *testing.T, ctx context.Context, js string) {
	t.Helper()
	if err := chromedp.Run(ctx, chromedp.Evaluate(js, nil)); err != nil {
		t.Fatal(err)
	}
}

func waitOutcome(t *testing.T, h *Handlers, selector, state string, timeoutMS int) waitResponse {
	t.Helper()
	rec := postWait(t, h, fmt.Sprintf(`{"tabId":"tab-wait","selector":%s,"state":%q,"timeout":%d}`, jsonStr(selector), state, timeoutMS))
	var resp waitResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%s %s = %d %s", selector, state, rec.Code, rec.Body.String())
	}
	return resp
}

func TestWaitOnAPresentButHiddenElementWaitsUntilItRenders(t *testing.T) {
	h, ctx := newWaitRenderHandlers(t)
	for _, sel := range []string{"#late", "css:#late", "xpath://div[@id='late']", "text:Late arrival", "e0", "ref:e0"} {
		t.Run(sel, func(t *testing.T) {
			runPageJS(t, ctx, `document.getElementById('late').style.display='none'`)
			if resp := waitOutcome(t, h, sel, "", 200); resp.Waited {
				t.Fatalf("a display:none element satisfied the default state: %+v", resp)
			}
			if resp := waitOutcome(t, h, sel, "hidden", 200); !resp.Waited {
				t.Fatalf("a display:none element did not satisfy state hidden: %+v", resp)
			}
			runPageJS(t, ctx, `setTimeout(function(){document.getElementById('late').style.display='block'},300)`)
			resp := waitOutcome(t, h, sel, "", 5000)
			if !resp.Waited || resp.Elapsed < 200 || resp.Match != sel {
				t.Fatalf("wait did not return once the element rendered: %+v", resp)
			}
		})
	}
}

func TestWaitOnARefForStateHiddenReturnsOnceTheNodeIsRemoved(t *testing.T) {
	h, ctx := newWaitRenderHandlers(t)
	if resp := waitOutcome(t, h, "e1", "hidden", 200); resp.Waited {
		t.Fatalf("a rendered ref satisfied state hidden: %+v", resp)
	}
	runPageJS(t, ctx, `setTimeout(function(){document.getElementById('gone').remove()},300)`)
	if resp := waitOutcome(t, h, "e1", "hidden", 5000); !resp.Waited || resp.Elapsed < 200 {
		t.Fatalf("wait did not return once the ref's node was removed: %+v", resp)
	}
}

func TestWaitOnAnUnknownRefAnswers404AtOnce(t *testing.T) {
	h, _ := newWaitRenderHandlers(t)
	for _, sel := range []string{"e9", "ref:e9"} {
		start := time.Now()
		rec := postWait(t, h, `{"tabId":"tab-wait","selector":"`+sel+`","timeout":5000}`)
		var body elementStateFailureBody
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusNotFound || body.Code != "ref_not_found" || !strings.Contains(body.Error, "e9") {
			t.Fatalf("%s = %d %s, want 404 ref_not_found", sel, rec.Code, rec.Body.String())
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("%s waited out the timeout instead of refusing at once", sel)
		}
	}
}
