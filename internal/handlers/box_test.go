package handlers

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	bridgecdpops "github.com/pinchtab/pinchtab/internal/bridge/cdpops"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

func TestHandleGetBox_MissingRef(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/box", nil)
	w := httptest.NewRecorder()
	h.HandleGetBox(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "ref") {
		t.Fatalf("expected error about ref, got %s", w.Body.String())
	}
}

func TestHandleGetBox_NoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/box?ref=e5", nil)
	w := httptest.NewRecorder()
	h.HandleGetBox(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleGetBox_NoSnapshotCache(t *testing.T) {
	mb := &boxMockBridge{refCache: nil}
	h := New(mb, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/box?ref=e5", nil)
	w := httptest.NewRecorder()
	h.HandleGetBox(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "not found") {
		t.Fatalf("expected not-found error, got %s", w.Body.String())
	}
}

func TestHandleGetBox_RefNotFound(t *testing.T) {
	mb := &boxMockBridge{
		refCache: &bridge.RefCache{
			Refs:    map[string]int64{"e1": 100},
			Targets: map[string]bridge.RefTarget{"e1": {BackendNodeID: 100}},
		},
	}
	h := New(mb, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/box?ref=e99", nil)
	w := httptest.NewRecorder()
	h.HandleGetBox(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "e99") {
		t.Fatalf("expected not-found error mentioning e99, got %s", w.Body.String())
	}
}

func TestHandleTabGetBox_MissingTabID(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs//box?ref=e5", nil)
	w := httptest.NewRecorder()
	h.HandleTabGetBox(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleTabGetBox_ForwardsTabID(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs/tab_abc/box?ref=e5", nil)
	req.SetPathValue("id", "tab_abc")
	w := httptest.NewRecorder()
	h.HandleTabGetBox(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestBoxRoutesRegistered(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux, nil)

	paths := []string{"/box?ref=e1", "/tabs/tab1/box?ref=e1"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest("GET", path, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code == http.StatusNotFound && strings.Contains(w.Body.String(), "404 page not found") {
				t.Fatalf("route %s not registered", path)
			}
		})
	}
}

// boxMockBridge extends mockBridge with GetRefCache support.
type boxMockBridge struct {
	mockBridge
	refCache *bridge.RefCache
}

func (m *boxMockBridge) GetRefCache(tabID string) *bridge.RefCache {
	return m.refCache
}

func TestHandleGetBoxOnAnUnrenderedElementIsNotVisible(t *testing.T) {
	ctx, cancel := context.WithTimeout(testbrowser.Context(t), 30*time.Second)
	t.Cleanup(cancel)
	page := `<div id="shown">here</div><div id="hidden" style="display:none">gone</div>`
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(page))), chromedp.WaitReady("#shown", chromedp.ByID)); err != nil {
		t.Fatal(err)
	}
	cfg := &config.RuntimeConfig{ActionTimeout: 5 * time.Second, DefaultBrowser: config.BrowserChrome, StateDir: t.TempDir()}
	b := bridge.New(context.Background(), ctx, cfg)
	b.RegisterTab("tab-box", ctx)
	h := New(b, cfg, nil, nil, nil)

	for _, tc := range []struct {
		selector string
		status   int
		want     []string
	}{
		{"#hidden", http.StatusUnprocessableEntity, []string{`"code":"not_visible"`, `"retryable":true`, "The element is not rendered. Wait for it to appear (pinchtab wait"}},
		{"#shown", http.StatusOK, []string{`"width":`}},
		{"#missing", http.StatusNotFound, []string{`"code":"element_not_found"`}},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/tabs/tab-box/box?selector="+url.QueryEscape(tc.selector), nil)
			req.SetPathValue("id", "tab-box")
			w := httptest.NewRecorder()
			h.HandleTabGetBox(w, req)
			if w.Code != tc.status {
				t.Fatalf("status %d body %s, want %d", w.Code, w.Body.String(), tc.status)
			}
			for _, want := range tc.want {
				if !strings.Contains(w.Body.String(), want) {
					t.Fatalf("body %s, want it to carry %s", w.Body.String(), want)
				}
			}
		})
	}
}

func TestBoxFailureClassifiesEachMeasurementError(t *testing.T) {
	notVisible, ok := errors.AsType[*bridgecdpops.ElementStateError](boxFailure("#a", bridge.ErrNoBoxModel))
	if !ok || notVisible.State != bridgecdpops.ElementNotVisible {
		t.Fatalf("no box = %v, want not_visible", notVisible)
	}
	replaced, ok := errors.AsType[*bridgecdpops.ElementStateError](boxFailure("#a", fmt.Errorf("resolve node: %w", bridgecdpops.ErrNodeDetached)))
	if !ok || replaced.State != bridgecdpops.ElementReplaced {
		t.Fatalf("detached node = %v, want element_replaced", replaced)
	}
	deadline := boxFailure("#a", context.DeadlineExceeded)
	if _, isState := errors.AsType[*bridgecdpops.ElementStateError](deadline); isState || selectorFailureStatus(deadline) != http.StatusGatewayTimeout {
		t.Fatalf("deadline = %v (status %d), want the plain context error answered 504", deadline, selectorFailureStatus(deadline))
	}
}
