package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/config"
)

func TestHandleStorage_StateExportGateDisabled(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: false}, nil, nil, nil)

	tests := []struct {
		name   string
		method string
		body   string
	}{
		{name: "get blocked", method: http.MethodGet},
		{name: "post blocked", method: http.MethodPost, body: `{"key":"k","value":"v","type":"local"}`},
		{name: "delete blocked", method: http.MethodDelete, body: `{"type":"all"}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var req *httptest.ResponseRecorder
			if tc.body != "" {
				r := httptest.NewRequest(tc.method, "/storage", bytes.NewReader([]byte(tc.body)))
				w := httptest.NewRecorder()
				h.HandleStorage(w, r)
				req = w
			} else {
				r := httptest.NewRequest(tc.method, "/storage", nil)
				w := httptest.NewRecorder()
				h.HandleStorage(w, r)
				req = w
			}

			if req.Code != http.StatusForbidden {
				t.Fatalf("expected 403, got %d: %s", req.Code, req.Body.String())
			}
		})
	}
}

func TestHandleStorage_StateExportGateEnabled(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: true}, nil, nil, nil)
	h.evalJS = func(ctx context.Context, expr string, out *string) error {
		switch {
		case bytes.Contains([]byte(expr), []byte("setItem")):
			*out = `{"success":true,"origin":"http://example.com"}`
		case bytes.Contains([]byte(expr), []byte("clear")) || bytes.Contains([]byte(expr), []byte("removeItem")):
			*out = `{"success":true,"origin":"http://example.com"}`
		default:
			*out = `{"local":[],"session":[],"origin":"http://example.com"}`
		}
		return nil
	}

	tests := []struct {
		name   string
		method string
		body   string
	}{
		{name: "get allowed", method: http.MethodGet},
		{name: "post allowed", method: http.MethodPost, body: `{"key":"k","value":"v","type":"local"}`},
		{name: "delete allowed", method: http.MethodDelete, body: `{"type":"all"}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var r *http.Request
			if tc.body != "" {
				r = httptest.NewRequest(tc.method, "/storage", bytes.NewReader([]byte(tc.body)))
			} else {
				r = httptest.NewRequest(tc.method, "/storage", nil)
			}
			w := httptest.NewRecorder()
			h.HandleStorage(w, r)

			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestStorageGetAndClearShareOneTypeVocabulary(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: true}, nil, nil, nil)
	h.evalJS = func(_ context.Context, _ string, out *string) error {
		*out = `{"success":true,"local":[],"session":[],"origin":"http://example.com"}`
		return nil
	}
	for _, storageType := range []string{"", "local", "session", "all"} {
		for _, method := range []string{http.MethodGet, http.MethodDelete} {
			w := httptest.NewRecorder()
			h.HandleStorage(w, storageRequest(method, storageType))
			if w.Code != http.StatusOK {
				t.Errorf("%s type=%q = %d: %s", method, storageType, w.Code, w.Body.String())
			}
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		w := httptest.NewRecorder()
		h.HandleStorage(w, storageRequest(method, "bogus"))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "bogus") || !strings.Contains(w.Body.String(), "local, session, all") {
			t.Errorf("%s type=bogus = %d %s; want 400 naming the value and the accepted set", method, w.Code, w.Body.String())
		}
	}
}

func storageRequest(method, storageType string) *http.Request {
	if method == http.MethodGet {
		return httptest.NewRequest(method, "/storage?type="+storageType, nil)
	}
	return httptest.NewRequest(method, "/storage", strings.NewReader(fmt.Sprintf(`{"type":%q}`, storageType)))
}

func TestEndpointSecurityState_IncludesStorageMutations(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: false}, nil, nil, nil)
	state := h.endpointSecurityStates()["stateExport"]

	want := []string{"GET /storage", "POST /storage", "DELETE /storage"}
	for _, p := range want {
		found := false
		for _, have := range state.Paths {
			if have == p {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected %q in stateExport paths, got %v", p, state.Paths)
		}
	}
}

func TestHandleTabStorage_StateExportGateDisabled(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: false}, nil, nil, nil)

	tests := []struct {
		name    string
		method  string
		handler func(http.ResponseWriter, *http.Request)
		body    string
	}{
		{name: "tab get blocked", method: http.MethodGet, handler: h.HandleTabStorageGet},
		{name: "tab post blocked", method: http.MethodPost, handler: h.HandleTabStorageSet, body: `{"key":"k","value":"v","type":"local"}`},
		{name: "tab delete blocked", method: http.MethodDelete, handler: h.HandleTabStorageDelete, body: `{"type":"all"}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var r *http.Request
			if tc.body != "" {
				r = httptest.NewRequest(tc.method, "/tabs/tab_abc/storage", bytes.NewReader([]byte(tc.body)))
			} else {
				r = httptest.NewRequest(tc.method, "/tabs/tab_abc/storage", nil)
			}
			r.SetPathValue("id", "tab_abc")
			w := httptest.NewRecorder()
			tc.handler(w, r)

			if w.Code != http.StatusForbidden {
				t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestHandleTabStorage_StateExportGateEnabled(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: true}, nil, nil, nil)
	h.evalJS = func(ctx context.Context, expr string, out *string) error {
		switch {
		case bytes.Contains([]byte(expr), []byte("setItem")):
			*out = `{"success":true,"origin":"http://example.com"}`
		case bytes.Contains([]byte(expr), []byte("clear")) || bytes.Contains([]byte(expr), []byte("removeItem")):
			*out = `{"success":true,"origin":"http://example.com"}`
		default:
			*out = `{"local":[],"session":[],"origin":"http://example.com"}`
		}
		return nil
	}

	tests := []struct {
		name    string
		method  string
		handler func(http.ResponseWriter, *http.Request)
		body    string
	}{
		{name: "tab get allowed", method: http.MethodGet, handler: h.HandleTabStorageGet},
		{name: "tab post allowed", method: http.MethodPost, handler: h.HandleTabStorageSet, body: `{"key":"k","value":"v","type":"local"}`},
		{name: "tab delete allowed", method: http.MethodDelete, handler: h.HandleTabStorageDelete, body: `{"type":"all"}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var r *http.Request
			if tc.body != "" {
				r = httptest.NewRequest(tc.method, "/tabs/tab_abc/storage", bytes.NewReader([]byte(tc.body)))
			} else {
				r = httptest.NewRequest(tc.method, "/tabs/tab_abc/storage", nil)
			}
			r.SetPathValue("id", "tab_abc")
			w := httptest.NewRecorder()
			tc.handler(w, r)

			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestHandleTabStorage_MissingTabID(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: true}, nil, nil, nil)

	tests := []struct {
		name    string
		method  string
		handler func(http.ResponseWriter, *http.Request)
	}{
		{name: "get missing id", method: http.MethodGet, handler: h.HandleTabStorageGet},
		{name: "post missing id", method: http.MethodPost, handler: h.HandleTabStorageSet},
		{name: "delete missing id", method: http.MethodDelete, handler: h.HandleTabStorageDelete},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/tabs//storage", nil)
			w := httptest.NewRecorder()
			tc.handler(w, r)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestHandleTabStorage_TabIDMismatch(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: true}, nil, nil, nil)

	tests := []struct {
		name    string
		method  string
		handler func(http.ResponseWriter, *http.Request)
		body    string
	}{
		{name: "post tabId mismatch", method: http.MethodPost, handler: h.HandleTabStorageSet, body: `{"tabId":"tab_other","key":"k","value":"v","type":"local"}`},
		{name: "delete tabId mismatch", method: http.MethodDelete, handler: h.HandleTabStorageDelete, body: `{"tabId":"tab_other","type":"all"}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/tabs/tab_abc/storage", bytes.NewReader([]byte(tc.body)))
			r.SetPathValue("id", "tab_abc")
			w := httptest.NewRecorder()
			tc.handler(w, r)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestOpenAPI_StorageModeledOnceWithMethodMetadata(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: false}, nil, nil, nil)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)

	h.HandleOpenAPI(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}

	if strings.Contains(w.Body.String(), "/storage (GET)") {
		t.Fatalf("openapi should not expose synthetic /storage (GET) path")
	}

	var doc map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal openapi: %v", err)
	}
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		t.Fatalf("paths missing or invalid")
	}
	storagePath, ok := paths["/storage"].(map[string]any)
	if !ok {
		t.Fatalf("/storage path missing")
	}
	for _, method := range []string{"get", "post", "delete"} {
		meta, ok := storagePath[method].(map[string]any)
		if !ok {
			t.Fatalf("/storage.%s missing", method)
		}
		if _, ok := meta["x-pinchtab-enabled"]; !ok {
			t.Fatalf("/storage.%s missing x-pinchtab-enabled", method)
		}
	}
}

func TestStorageDeleteTakesTypeAndKeyFromTheQueryWhenTheBodyOmitsThem(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: true}, nil, nil, nil)
	var scripts []string
	h.evalJS = func(_ context.Context, expr string, out *string) error {
		scripts = append(scripts, expr)
		*out = `{"success":true,"origin":"http://example.com"}`
		return nil
	}
	for _, tc := range []struct {
		target, body string
		status       int
		clears       []string
		keeps        []string
	}{
		{"/storage?type=bogus", "", http.StatusBadRequest, nil, nil},
		{"/storage?type=session", "", http.StatusOK, []string{"sessionStorage.clear()"}, []string{"localStorage"}},
		{"/storage?type=local&key=token", "", http.StatusOK, []string{`localStorage.removeItem("token")`}, []string{"sessionStorage"}},
		{"/storage?type=session", `{"type":"local"}`, http.StatusOK, []string{"localStorage.clear()"}, []string{"sessionStorage"}},
		{"/storage?type=bogus", `{"type":"local"}`, http.StatusOK, []string{"localStorage.clear()"}, []string{"sessionStorage"}},
	} {
		t.Run(tc.target+" "+tc.body, func(t *testing.T) {
			scripts = nil
			w := httptest.NewRecorder()
			h.HandleStorage(w, httptest.NewRequest(http.MethodDelete, tc.target, strings.NewReader(tc.body)))
			if w.Code != tc.status {
				t.Fatalf("status %d %s, want %d", w.Code, w.Body.String(), tc.status)
			}
			if tc.status != http.StatusOK {
				if len(scripts) != 0 {
					t.Fatalf("a refused delete ran %d scripts", len(scripts))
				}
				return
			}
			if len(scripts) != 1 {
				t.Fatalf("ran %d scripts, want 1", len(scripts))
			}
			for _, want := range tc.clears {
				if !strings.Contains(scripts[0], want) {
					t.Errorf("script does not run %s:\n%s", want, scripts[0])
				}
			}
			for _, untouched := range tc.keeps {
				if strings.Contains(scripts[0], untouched) {
					t.Errorf("script touches %s:\n%s", untouched, scripts[0])
				}
			}
		})
	}
}
