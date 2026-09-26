package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
)

func TestNumericQueryParamsRefuseInvalidValues(t *testing.T) {
	missingTab := func() *Handlers {
		return New(&mockBridge{failTab: true}, &config.RuntimeConfig{}, nil, nil, nil)
	}
	seededNetwork := func() *Handlers {
		nm := bridge.NewNetworkMonitor(100)
		seedBuffer(nm, "tab1")
		return newNetworkTestHandler(nm)
	}
	for _, tc := range []struct {
		path, param, bad string
		handlers         func() *Handlers
		serve            func(h *Handlers) http.HandlerFunc
	}{
		{"/console", "limit", "abc", missingTab, func(h *Handlers) http.HandlerFunc { return h.HandleGetConsoleLogs }},
		{"/errors", "limit", "-3", missingTab, func(h *Handlers) http.HandlerFunc { return h.HandleGetErrorLogs }},
		{"/text", "maxChars", "abc", missingTab, func(h *Handlers) http.HandlerFunc { return h.HandleText }},
		{"/capture", "depth", "abc", missingTab, func(h *Handlers) http.HandlerFunc { return h.HandleCapture }},
		{"/html", "maxChars", "abc", missingTab, func(h *Handlers) http.HandlerFunc { return h.HandleHTML }},
		{"/network", "bufferSize", "abc", seededNetwork, func(h *Handlers) http.HandlerFunc { return h.HandleNetwork }},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			tc.serve(tc.handlers())(w, httptest.NewRequest("GET", tc.path+"?"+tc.param+"="+tc.bad, nil))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("%s?%s=%s = %d, want 400: %s", tc.path, tc.param, tc.bad, w.Code, w.Body.String())
			}
			var resp struct {
				Code  string `json:"code"`
				Error string `json:"error"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &resp)
			if resp.Code != "bad_request" || !strings.Contains(resp.Error, `"`+tc.param+`"`) {
				t.Fatalf("body = %s, want bad_request naming %q", w.Body.String(), tc.param)
			}

			w = httptest.NewRecorder()
			tc.serve(tc.handlers())(w, httptest.NewRequest("GET", tc.path, nil))
			if strings.Contains(w.Body.String(), "bad_request") {
				t.Fatalf("%s without %s was refused, want today's default: %s", tc.path, tc.param, w.Body.String())
			}
		})
	}
}
