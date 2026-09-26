package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/state"
)

func TestHandleTabState(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	tabID := "tab1"
	req := httptest.NewRequest("GET", "/tabs/"+tabID+"/state", nil)
	req.SetPathValue("tabId", tabID)
	w := httptest.NewRecorder()

	h.HandleTabState(w, req)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got["tabId"] != tabID {
		t.Fatalf("expected tabId %s, got %v", tabID, got["tabId"])
	}
	if got["dialogPresent"] != false {
		t.Fatalf("expected dialogPresent=false, got %v", got["dialogPresent"])
	}
}

// TestHandleStateLoadBatchesStorage verifies HandleStateLoad restores each origin's
// storage in a single Evaluate call (one per origin, not one per key) and that the
// per-origin item count returned by the in-page script propagates to the response.
func TestHandleStateLoadBatchesStorage(t *testing.T) {
	dir := t.TempDir()
	sf := &state.StateFile{
		Name:    "saved",
		Origins: []string{"https://a.example", "https://b.example"},
		Storage: map[string]state.OriginStorage{
			"https://a.example": {
				Local:   map[string]string{"k1": "v1", "k2": "v2"},
				Session: map[string]string{"s1": "sv1"},
			},
			"https://b.example": {
				Local:   map[string]string{"k3": "v3"},
				Session: map[string]string{"s2": "sv2", "s3": "sv3"},
			},
		},
	}
	if _, err := state.Save(dir, sf, ""); err != nil {
		t.Fatalf("save state: %v", err)
	}

	// The mock cannot run JS, so it stands in for the in-page script's return value
	// by counting the setItem call-sites in the bulk script (two per origin: the local
	// and session loops) and propagating that through the result pointer.
	mb := &mockBridge{
		evaluateFn: func(expression string, result any) error {
			if p, ok := result.(*int); ok {
				*p = strings.Count(expression, "setItem")
			}
			return nil
		},
	}
	h := New(mb, &config.RuntimeConfig{AllowStateExport: true, StateDir: dir}, nil, nil, nil)

	req := httptest.NewRequest("POST", "/state/load", strings.NewReader(`{"name":"saved","tabId":"tab1"}`))
	w := httptest.NewRecorder()
	h.HandleStateLoad(w, req)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// One Evaluate per origin proves batching; the old per-key loop would have made
	// one call per stored key (6 total) instead of 2.
	if mb.evaluateCalls != len(sf.Storage) {
		t.Fatalf("expected %d Evaluate calls (one per origin), got %d", len(sf.Storage), mb.evaluateCalls)
	}

	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// Each bulk script contains two setItem occurrences (local + session loops), so the
	// stub reports 2 per origin -> 4 across the two origins.
	if got["storageItemsRestored"] != float64(2*len(sf.Storage)) {
		t.Fatalf("expected storageItemsRestored=%d, got %v", 2*len(sf.Storage), got["storageItemsRestored"])
	}
	origins, ok := got["origins"].([]any)
	if !ok || len(origins) != len(sf.Origins) {
		t.Fatalf("expected %d origins, got %v", len(sf.Origins), got["origins"])
	}
}

// security.stateEncryptionKey is the documented knob: it loads from the config
// file, `config set` writes it, and the dashboard config API redacts it as a
// secret. Nothing read it — every state path took the key from the environment
// only — so setting it stored a secret that did nothing while an encrypted save
// still refused for want of a key.
func TestStateEncryptionKeyFallsBackToTheConfiguredKey(t *testing.T) {
	t.Setenv("PINCHTAB_STATE_KEY", "")

	h := &Handlers{Config: &config.RuntimeConfig{StateEncryptionKey: "  from-config  "}}
	if got := h.stateEncryptionKey(); got != "from-config" {
		t.Errorf("stateEncryptionKey() = %q, want the configured key; setting it must have an effect", got)
	}
}

// The environment variable stays the override, so a deployment that exports it
// today keeps behaving exactly as before.
func TestStateEncryptionKeyPrefersTheEnvironment(t *testing.T) {
	t.Setenv("PINCHTAB_STATE_KEY", "from-env")

	h := &Handlers{Config: &config.RuntimeConfig{StateEncryptionKey: "from-config"}}
	if got := h.stateEncryptionKey(); got != "from-env" {
		t.Errorf("stateEncryptionKey() = %q, want the environment override", got)
	}
}

// Neither source set is still "no key", which is what makes an encrypted save
// refuse rather than write something unreadable.
func TestStateEncryptionKeyIsEmptyWhenNeitherSourceIsSet(t *testing.T) {
	t.Setenv("PINCHTAB_STATE_KEY", "")

	h := &Handlers{Config: &config.RuntimeConfig{}}
	if got := h.stateEncryptionKey(); got != "" {
		t.Errorf("stateEncryptionKey() = %q, want empty", got)
	}
}

func stateRequests(name string) map[string]*http.Request {
	load := httptest.NewRequest("POST", "/state/load", strings.NewReader(`{"name":"`+name+`"}`))
	load.Header.Set("Content-Type", "application/json")
	return map[string]*http.Request{
		"show":   httptest.NewRequest("GET", "/state/show?name="+name, nil),
		"load":   load,
		"delete": httptest.NewRequest("DELETE", "/state?name="+name, nil),
	}
}

func serveState(h *Handlers, verb string, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	switch verb {
	case "show":
		h.HandleStateShow(w, req)
	case "load":
		h.HandleStateLoad(w, req)
	case "delete":
		h.HandleStateDelete(w, req)
	}
	return w
}

func TestMissingSavedStateIsNotFoundWithTheListHint(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: true, StateDir: t.TempDir()}, nil, nil, nil)
	for verb, req := range stateRequests("nope") {
		t.Run(verb, func(t *testing.T) {
			w := serveState(h, verb, req)
			if w.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404 body=%s", w.Code, w.Body.String())
			}
			var payload struct {
				Code    string         `json:"code"`
				Details map[string]any `json:"details"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode: %v body=%s", err, w.Body.String())
			}
			hint, _ := payload.Details["hint"].(string)
			if payload.Code != "state_not_found" || !strings.Contains(hint, "pinchtab state list") {
				t.Fatalf("body = %s, want code state_not_found with the state list hint", w.Body.String())
			}
		})
	}
}

func TestCorruptSavedStateStillFails(t *testing.T) {
	dir := t.TempDir()
	if _, err := state.EnsureSessionsDir(dir); err != nil {
		t.Fatal(err)
	}
	path, err := state.ResolvePath(dir, "bad")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("\x00not json, not a sealed box"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowStateExport: true, StateDir: dir, StateEncryptionKey: "0123456789abcdef0123456789abcdef"}, nil, nil, nil)
	for _, verb := range []string{"show", "load"} {
		t.Run(verb, func(t *testing.T) {
			w := serveState(h, verb, stateRequests("bad")[verb])
			if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "state_not_found") {
				t.Fatalf("status = %d body=%s, want 500 without state_not_found", w.Code, w.Body.String())
			}
		})
	}
}

func TestInvalidStateNamesAreRefusedAndTouchNoOtherState(t *testing.T) {
	dir := t.TempDir()
	if _, err := state.Save(dir, &state.StateFile{Name: "login", Origins: []string{"https://kept.example"}}, ""); err != nil {
		t.Fatal(err)
	}
	mb := &mockBridge{evaluateFn: func(_ string, result any) error {
		if out, ok := result.(*string); ok {
			*out = `{"local":{},"session":{},"origin":"https://kept.example"}`
		}
		return nil
	}}
	h := New(mb, &config.RuntimeConfig{AllowStateExport: true, StateDir: dir}, nil, nil, nil)

	for _, name := range []string{"team/login", "../../escape", "a:b"} {
		requests := stateRequests(name)
		requests["save"] = httptest.NewRequest("POST", "/state/save", strings.NewReader(`{"name":"`+name+`","tabId":"tab1"}`))
		for verb, req := range requests {
			t.Run(verb+" "+name, func(t *testing.T) {
				w := httptest.NewRecorder()
				if verb == "save" {
					h.HandleStateSave(w, req)
				} else {
					w = serveState(h, verb, req)
				}
				var payload struct {
					Code string `json:"code"`
				}
				_ = json.Unmarshal(w.Body.Bytes(), &payload)
				if w.Code != http.StatusBadRequest || payload.Code != "invalid_state_name" {
					t.Fatalf("status = %d body=%s, want 400 invalid_state_name", w.Code, w.Body.String())
				}
			})
		}
	}

	entries, err := state.List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "login" || len(entries[0].Origins) != 1 || entries[0].Origins[0] != "https://kept.example" {
		t.Fatalf("states on disk = %+v, want login alone and unchanged", entries)
	}
	w := serveState(h, "show", stateRequests("login")["show"])
	if w.Code != http.StatusOK {
		t.Fatalf("show login = %d %s", w.Code, w.Body.String())
	}
	w = serveState(h, "delete", stateRequests("login")["delete"])
	if w.Code != http.StatusOK {
		t.Fatalf("delete login = %d %s", w.Code, w.Body.String())
	}

	for _, body := range []string{`{"name":"login","tabId":"tab1"}`, `{"tabId":"tab1"}`} {
		w := httptest.NewRecorder()
		h.HandleStateSave(w, httptest.NewRequest("POST", "/state/save", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Errorf("save %s = %d %s", body, w.Code, w.Body.String())
		}
	}
}

func TestStateSaveReportsTheStateItReplaced(t *testing.T) {
	t.Setenv("PINCHTAB_STATE_KEY", "")
	dir := t.TempDir()
	mb := &mockBridge{evaluateFn: func(_ string, result any) error {
		if out, ok := result.(*string); ok {
			*out = `{"local":{},"session":{},"origin":"https://kept.example"}`
		}
		return nil
	}}
	h := New(mb, &config.RuntimeConfig{AllowStateExport: true, StateDir: dir, StateEncryptionKey: "0123456789abcdef0123456789abcdef"}, nil, nil, nil)

	save := func(body string) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		h.HandleStateSave(w, httptest.NewRequest("POST", "/state/save", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("save %s = %d %s", body, w.Code, w.Body.String())
		}
		var reply map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}

	first := save(`{"name":"login","tabId":"tab1"}`)
	if first["replaced"] != false {
		t.Fatalf("first save replaced = %v, want false", first["replaced"])
	}
	if _, ok := first["previousSavedAt"]; ok {
		t.Fatalf("first save carries previousSavedAt: %v", first)
	}
	entries, err := state.List(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("states after first save = %+v (%v)", entries, err)
	}
	firstSavedAt := entries[0].SavedAt

	encrypted := save(`{"name":"login","tabId":"tab1","encrypt":true}`)
	if encrypted["replaced"] != true {
		t.Fatalf("plain-to-encrypted re-save replaced = %v, want true", encrypted["replaced"])
	}
	previous, _ := encrypted["previousSavedAt"].(string)
	if parsed, err := time.Parse(time.RFC3339Nano, previous); err != nil || !parsed.Equal(firstSavedAt) {
		t.Fatalf("previousSavedAt = %q, want %s", previous, firstSavedAt)
	}

	again := save(`{"name":"login","tabId":"tab1"}`)
	if again["replaced"] != true {
		t.Fatalf("re-save over encrypted replaced = %v, want true", again["replaced"])
	}
	if _, ok := again["previousSavedAt"]; ok {
		t.Fatalf("re-save over an encrypted state carries previousSavedAt: %v", again)
	}
}
