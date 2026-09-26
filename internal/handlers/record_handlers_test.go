package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
)

type recordTabMockBridge struct{ mockBridge }

func (m *recordTabMockBridge) TabContext(tabID string) (*bridge.TabHandle, string, error) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return bridge.NewTabHandle(ctx), tabID, nil
}

func newRecordingHandlers(t *testing.T) *Handlers {
	t.Helper()
	h := New(&recordTabMockBridge{}, &config.RuntimeConfig{StateDir: t.TempDir(), AllowScreencast: true}, nil, nil, nil)
	h.recorder.captureFrame = captureNothing
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := h.recorder.start(ctx, "tab1", "", "gif", 5, 80, 1.0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = h.recorder.stop("", "") })
	return h
}

func TestHandleRecordStop_MismatchedTabIsRefusedAndTheRecordingContinues(t *testing.T) {
	h := newRecordingHandlers(t)

	req := httptest.NewRequest("POST", "/record/stop", bytes.NewReader([]byte(`{"tabId":"tab2"}`)))
	w := httptest.NewRecorder()
	h.HandleRecordStop(w, req)

	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"recording_tab_mismatch"`) || !strings.Contains(w.Body.String(), "tab1") {
		t.Fatalf("stop from tab2 = %d %s, want 409 recording_tab_mismatch naming tab1", w.Code, w.Body.String())
	}
	if got := h.recorder.recordingTab(); got != "tab1" {
		t.Fatalf("recording tab after a refused stop = %q, want tab1 still recording", got)
	}
}

func TestHandleRecordStop_MatchingTabPassesTheTabGate(t *testing.T) {
	h := newRecordingHandlers(t)

	req := httptest.NewRequest("POST", "/record/stop", bytes.NewReader([]byte(`{"tabId":"tab1"}`)))
	w := httptest.NewRecorder()
	h.HandleRecordStop(w, req)

	if w.Code == http.StatusConflict {
		t.Fatalf("stop from the recording tab was refused: %s", w.Body.String())
	}
	if got := h.recorder.recordingTab(); got != "" {
		t.Fatalf("recording tab after stop = %q, want none", got)
	}
}

func TestHandleRecordStatus_MismatchedTabNamesTheRecordingTab(t *testing.T) {
	h := newRecordingHandlers(t)

	req := httptest.NewRequest("GET", "/record/status?tabId=tab2", nil)
	w := httptest.NewRecorder()
	h.HandleRecordStatus(w, req)

	var resp struct {
		Code    string            `json:"code"`
		Details map[string]string `json:"details"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusConflict || resp.Code != "recording_tab_mismatch" || resp.Details["recordingTabId"] != "tab1" {
		t.Fatalf("status for tab2 = %d %s, want 409 naming recording tab tab1", w.Code, w.Body.String())
	}

	req = httptest.NewRequest("GET", "/record/status?tabId=tab1", nil)
	w = httptest.NewRecorder()
	h.HandleRecordStatus(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"active":true`) {
		t.Fatalf("status for the recording tab = %d %s, want 200 active", w.Code, w.Body.String())
	}
}

func TestHandleRecordStart_SecondStartNamesTheRecordingTab(t *testing.T) {
	h := newRecordingHandlers(t)

	req := httptest.NewRequest("POST", "/record/start", bytes.NewReader([]byte(`{"tabId":"tab2","format":"gif"}`)))
	w := httptest.NewRecorder()
	h.HandleRecordStart(w, req)

	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "already in progress on tab tab1") {
		t.Fatalf("second start = %d %s, want 409 naming tab1", w.Code, w.Body.String())
	}
}
