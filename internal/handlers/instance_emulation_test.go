package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
)

// Emulation sent without a tab is the instance's, so new tabs inherit it; a
// tab-scoped route or an explicit tabId stays on that tab.
func TestEmulationWithoutTabIsInstanceWide(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		body    string
		global  func(*Handlers) http.HandlerFunc
		perTab  func(*Handlers) http.HandlerFunc
		touched func(bridge.InstanceEmulation) bool
	}{
		{"viewport", "emulation/viewport", `{"width":360,"height":700,"mobile":true}`,
			func(h *Handlers) http.HandlerFunc { return h.HandleSetViewport },
			func(h *Handlers) http.HandlerFunc { return h.HandleTabSetViewport },
			func(e bridge.InstanceEmulation) bool {
				return e.Viewport != nil && e.Viewport.Width == 360 && e.Viewport.Mobile
			}},
		{"geolocation", "emulation/geolocation", `{"latitude":26.2,"longitude":50.6}`,
			func(h *Handlers) http.HandlerFunc { return h.HandleSetGeolocation },
			func(h *Handlers) http.HandlerFunc { return h.HandleTabSetGeolocation },
			func(e bridge.InstanceEmulation) bool { return e.Geolocation != nil && e.Geolocation.Latitude == 26.2 }},
		{"media", "emulation/media", `{"feature":"prefers-color-scheme","value":"dark"}`,
			func(h *Handlers) http.HandlerFunc { return h.HandleSetMedia },
			func(h *Handlers) http.HandlerFunc { return h.HandleTabSetMedia },
			func(e bridge.InstanceEmulation) bool { return e.Media["prefers-color-scheme"] == "dark" }},
		{"offline", "emulation/offline", `{"offline":true}`,
			func(h *Handlers) http.HandlerFunc { return h.HandleSetOffline },
			func(h *Handlers) http.HandlerFunc { return h.HandleTabSetOffline },
			func(e bridge.InstanceEmulation) bool { return e.Network != nil && e.Network.Offline }},
		{"headers", "emulation/headers", `{"headers":{"X-Test":"1"}}`,
			func(h *Handlers) http.HandlerFunc { return h.HandleSetHeaders },
			func(h *Handlers) http.HandlerFunc { return h.HandleTabSetHeaders },
			func(e bridge.InstanceEmulation) bool { return e.Headers["X-Test"] == "1" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mb := &mockBridge{}
			h := New(mb, &config.RuntimeConfig{}, nil, nil, nil)

			w := httptest.NewRecorder()
			tc.global(h)(w, httptest.NewRequest(http.MethodPost, "/"+tc.path, strings.NewReader(tc.body)))
			if w.Code != 200 {
				t.Fatalf("tabless request: %d %s", w.Code, w.Body.String())
			}
			if len(mb.instanceEmulation) != 1 || !tc.touched(mb.instanceEmulation[0]) {
				t.Fatalf("tabless request must set instance emulation, got %+v", mb.instanceEmulation)
			}

			req := httptest.NewRequest(http.MethodPost, "/tabs/tab_abc/"+tc.path, strings.NewReader(tc.body))
			req.SetPathValue("id", "tab_abc")
			w = httptest.NewRecorder()
			tc.perTab(h)(w, req)
			if w.Code != 200 {
				t.Fatalf("tab request: %d %s", w.Code, w.Body.String())
			}
			if len(mb.instanceEmulation) != 1 {
				t.Fatalf("a tab-scoped request leaked into instance emulation: %+v", mb.instanceEmulation)
			}
		})
	}
}
