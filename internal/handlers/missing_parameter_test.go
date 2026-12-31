package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/pinchtab/pinchtab/internal/config"
)

func TestAMissingParameterAnswersOneShape(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	for _, tc := range []struct {
		name        string
		serve       http.HandlerFunc
		req         *http.Request
		wantMessage string
		wantParam   string
	}{
		{"query parameter", h.HandleGetAttr, httptest.NewRequest("GET", "/attr?selector=%23x", nil), "name is required", "name"},
		{"selector with its ref alias", h.HandleCount, httptest.NewRequest("GET", "/count", nil), "selector (or ref) is required", "selector"},
		{"body field", h.HandleSetMedia, httptest.NewRequest("POST", "/emulation/media", bytes.NewReader([]byte(`{}`))), "feature is required", "feature"},
		{"body field returned as an error", h.HandleFind, httptest.NewRequest("POST", "/find", bytes.NewReader([]byte(`{}`))), "query is required", "query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			tc.serve(w, tc.req)
			var resp struct {
				Error   string         `json:"error"`
				Code    string         `json:"code"`
				Details map[string]any `json:"details"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if w.Code != http.StatusBadRequest || resp.Code != CodeMissingParameter || resp.Error != tc.wantMessage ||
				!reflect.DeepEqual(resp.Details, map[string]any{"parameter": tc.wantParam}) {
				t.Fatalf("got %d %s, want 400 %s %q naming %s", w.Code, w.Body.String(), CodeMissingParameter, tc.wantMessage, tc.wantParam)
			}
		})
	}
}

func TestCountAcceptsARefInPlaceOfASelector(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	w := httptest.NewRecorder()
	h.HandleCount(w, httptest.NewRequest("GET", "/count?ref=e1", nil))
	if w.Code == http.StatusBadRequest {
		t.Fatalf("a ref alone was refused: %d %s", w.Code, w.Body.String())
	}
}
