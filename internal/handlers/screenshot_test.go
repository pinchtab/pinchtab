package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
)

func TestHandleScreenshot_NoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/screenshot", nil)
	w := httptest.NewRecorder()
	h.HandleScreenshot(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestImageParamsRefuseBadValuesOnBothEndpoints(t *testing.T) {
	endpoints := map[string]func(h *Handlers, w http.ResponseWriter, r *http.Request){
		"/screenshot": func(h *Handlers, w http.ResponseWriter, r *http.Request) { h.HandleScreenshot(w, r) },
		"/capture":    func(h *Handlers, w http.ResponseWriter, r *http.Request) { h.HandleCapture(w, r) },
	}
	for _, tc := range []struct {
		query    string
		wantCode int
		names    []string
	}{
		{"scale=abc", 400, []string{"scale", "positive"}},
		{"scale=0", 400, []string{"scale", "positive"}},
		{"scale=-1", 400, []string{"scale", "positive"}},
		{"quality=500", 400, []string{"quality", "0 to 100"}},
		{"quality=-1", 400, []string{"quality", "0 to 100"}},
		{"quality=abc", 400, []string{"quality", "0 to 100"}},
		{"format=gif", 400, []string{"format", "jpeg, jpg or png"}},
		{"format=png&quality=50", 404, nil},
		{"format=jpg", 404, nil},
		{"scale=10000", 404, nil},
		{"", 404, nil},
	} {
		for path, serve := range endpoints {
			t.Run(path+"?"+tc.query, func(t *testing.T) {
				h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
				w := httptest.NewRecorder()
				serve(h, w, httptest.NewRequest("GET", path+"?"+tc.query, nil))
				if w.Code != tc.wantCode {
					t.Fatalf("status = %d, want %d: %s", w.Code, tc.wantCode, w.Body.String())
				}
				if tc.wantCode != 400 {
					return
				}
				body := w.Body.String()
				if !strings.Contains(body, `"bad_request"`) {
					t.Fatalf("400 body lacks the bad_request code: %s", body)
				}
				for _, name := range tc.names {
					if !strings.Contains(body, name) {
						t.Errorf("400 body does not name %q: %s", name, body)
					}
				}
			})
		}
	}
}

func TestImageParamsDefaultsAndClamp(t *testing.T) {
	p, err := parseImageParams(url.Values{})
	if err != nil || p.format != "jpeg" || p.quality != 80 || p.scale != 1.0 {
		t.Fatalf("defaults = %+v (%v), want jpeg/80/1.0", p, err)
	}
	p, err = parseImageParams(url.Values{"scale": {"10000"}, "quality": {"0"}, "format": {"png"}})
	if err != nil || p.scale != bridge.ClampScale(10000) || p.quality != 0 || p.format != "png" || p.cdpFormat() != bridge.ScreenshotFormatPng {
		t.Fatalf("clamped = %+v (%v), want scale %v, quality 0, png", p, err, bridge.ClampScale(10000))
	}
}

func TestHandleTabScreenshot_MissingTabID(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs//screenshot", nil)
	w := httptest.NewRecorder()
	h.HandleTabScreenshot(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleTabScreenshot_NoTab(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/tabs/tab_abc/screenshot", nil)
	req.SetPathValue("id", "tab_abc")
	w := httptest.NewRecorder()
	h.HandleTabScreenshot(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestHandleScreenshot_BeyondViewportRequestParses(t *testing.T) {
	// Sanity check that the new query param does not blow up parsing — the
	// handler still bails at the tab lookup because mockBridge is failing.
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/screenshot?beyondViewport=true", nil)
	w := httptest.NewRecorder()
	h.HandleScreenshot(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}
