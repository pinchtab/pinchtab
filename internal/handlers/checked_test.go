package handlers

import (
	"context"
	"encoding/base64"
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

func TestHandleGetChecked_MissingRef(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/checked", nil)
	w := httptest.NewRecorder()
	h.HandleGetChecked(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "ref") {
		t.Fatalf("expected error about ref, got %s", w.Body.String())
	}
}

func TestHandleGetChecked_NoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/checked?ref=e5", nil)
	w := httptest.NewRecorder()
	h.HandleGetChecked(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleGetChecked_NoSnapshotCache(t *testing.T) {
	mb := &checkedMockBridge{refCache: nil}
	h := New(mb, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/checked?ref=e5", nil)
	w := httptest.NewRecorder()
	h.HandleGetChecked(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "not found") {
		t.Fatalf("expected not-found error, got %s", w.Body.String())
	}
}

func TestHandleGetChecked_RefNotFound(t *testing.T) {
	mb := &checkedMockBridge{
		refCache: &bridge.RefCache{
			Refs:    map[string]int64{"e1": 100},
			Targets: map[string]bridge.RefTarget{"e1": {BackendNodeID: 100}},
		},
	}
	h := New(mb, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/checked?ref=e99", nil)
	w := httptest.NewRecorder()
	h.HandleGetChecked(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "e99") {
		t.Fatalf("expected not-found error mentioning e99, got %s", w.Body.String())
	}
}

func TestHandleTabGetChecked_MissingTabID(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs//checked?ref=e5", nil)
	w := httptest.NewRecorder()
	h.HandleTabGetChecked(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleTabGetChecked_ForwardsTabID(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs/tab_abc/checked?ref=e5", nil)
	req.SetPathValue("id", "tab_abc")
	w := httptest.NewRecorder()
	h.HandleTabGetChecked(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCheckedRoutesRegistered(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux, nil)

	paths := []string{"/checked?ref=e1", "/tabs/tab1/checked?ref=e1"}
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

// checkedMockBridge extends mockBridge with GetRefCache support.
type checkedMockBridge struct {
	mockBridge
	refCache *bridge.RefCache
}

func (m *checkedMockBridge) GetRefCache(tabID string) *bridge.RefCache {
	return m.refCache
}

const checkedFixtureHTML = `<input id="text" value="hello">
<input id="box" type="checkbox" checked>
<input id="radio" type="radio" name="r">
<div id="switch" role="switch" aria-checked="true">Wi-Fi</div>
<div id="mixed" role="checkbox" aria-checked="mixed">Select all</div>
<div id="menu" role="menuitemcheckbox" aria-checked="false">Bold</div>
<div id="bare" role="switch">No state</div>`

func checkedFixtureHandlers(t *testing.T) *Handlers {
	t.Helper()
	ctx, cancel := context.WithTimeout(testbrowser.Context(t), 30*time.Second)
	t.Cleanup(cancel)
	dataURL := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(checkedFixtureHTML))
	if err := chromedp.Run(ctx, chromedp.Navigate(dataURL), chromedp.WaitReady("#bare", chromedp.ByID)); err != nil {
		t.Fatal(err)
	}
	cfg := &config.RuntimeConfig{ActionTimeout: 5 * time.Second, DefaultBrowser: config.BrowserChrome, StateDir: t.TempDir()}
	b := bridge.New(context.Background(), ctx, cfg)
	b.RegisterTab("tab-checked", ctx)
	return New(b, cfg, nil, nil, nil)
}

func TestHandleGetCheckedClassifiesThroughTheSharedCheckableDefinition(t *testing.T) {
	h := checkedFixtureHandlers(t)
	for _, tc := range []struct {
		selector string
		status   int
		want     string
	}{
		{"#text", http.StatusUnprocessableEntity, `"code":"not_checkable"`},
		{"#bare", http.StatusUnprocessableEntity, `"code":"not_checkable"`},
		{"#box", http.StatusOK, `"checked":true}`},
		{"#radio", http.StatusOK, `"checked":false}`},
		{"#switch", http.StatusOK, `"checked":true}`},
		{"#mixed", http.StatusOK, `"checked":false,"mixed":true}`},
		{"#menu", http.StatusOK, `"checked":false}`},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/tabs/tab-checked/checked?selector="+url.QueryEscape(tc.selector), nil)
			req.SetPathValue("id", "tab-checked")
			w := httptest.NewRecorder()
			h.HandleTabGetChecked(w, req)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("status %d body %s, want %d with %s", w.Code, w.Body.String(), tc.status, tc.want)
			}
		})
	}
}
