package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
)

func TestHandleClipboardReadWriteWithoutTabs(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{AllowClipboard: true}, nil, nil, nil)

	writeReq := httptest.NewRequest(http.MethodPost, "/clipboard/write", bytes.NewReader([]byte(`{"text":"hello"}`)))
	writeW := httptest.NewRecorder()
	h.HandleClipboardWrite(writeW, writeReq)
	if writeW.Code != http.StatusOK {
		t.Fatalf("expected write status 200, got %d: %s", writeW.Code, writeW.Body.String())
	}
	if strings.Contains(writeW.Body.String(), "tabId") {
		t.Fatalf("expected write response to omit tabId, got %s", writeW.Body.String())
	}

	readReq := httptest.NewRequest(http.MethodGet, "/clipboard/read", nil)
	readW := httptest.NewRecorder()
	h.HandleClipboardRead(readW, readReq)
	if readW.Code != http.StatusOK {
		t.Fatalf("expected read status 200, got %d: %s", readW.Code, readW.Body.String())
	}
	if !strings.Contains(readW.Body.String(), `"text":"hello"`) {
		t.Fatalf("expected read response to include clipboard text, got %s", readW.Body.String())
	}
	if strings.Contains(readW.Body.String(), "tabId") {
		t.Fatalf("expected read response to omit tabId, got %s", readW.Body.String())
	}
}

func TestHandleClipboardReadRejectsTabID(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{AllowClipboard: true}, nil, nil, nil)
	h.clipboard.Write("shared")

	req := httptest.NewRequest(http.MethodGet, "/clipboard/read?tabId=missing", nil)
	w := httptest.NewRecorder()
	h.HandleClipboardRead(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected read status 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleClipboardWriteRejectsTabIDInBody(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowClipboard: true}, nil, nil, nil)

	req := httptest.NewRequest(http.MethodPost, "/clipboard/write", bytes.NewReader([]byte(`{"text":"hello","tabId":"tab1"}`)))
	w := httptest.NewRecorder()
	h.HandleClipboardWrite(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected write status 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleClipboardPasteAliasesRead(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowClipboard: true}, nil, nil, nil)
	h.clipboard.Write("copied")

	mux := http.NewServeMux()
	h.RegisterRoutes(mux, nil)

	req := httptest.NewRequest(http.MethodGet, "/clipboard/paste", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected paste status 200, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"text":"copied"`) {
		t.Fatalf("expected paste response to include clipboard text, got %s", w.Body.String())
	}
}

func TestHandleClipboardWriteRejectsLargeText(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{AllowClipboard: true}, nil, nil, nil)
	tooLarge := strings.Repeat("x", maxClipboardTextBytes+1)

	req := httptest.NewRequest(http.MethodPost, "/clipboard/write", bytes.NewReader([]byte(`{"text":"`+tooLarge+`"}`)))
	w := httptest.NewRecorder()
	h.HandleClipboardWrite(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected oversized write status 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleClipboardDisabled(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/clipboard/read", nil)
	w := httptest.NewRecorder()
	h.HandleClipboardRead(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected disabled read status 403, got %d", w.Code)
	}
}

func TestHelpIncludesClipboardSecurityStatus(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/help", nil)
	w := httptest.NewRecorder()
	h.HandleOpenAPI(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected help status 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "security.allowClipboard") {
		t.Fatalf("expected help response to include clipboard security setting, got %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "GET /clipboard/paste") {
		t.Fatalf("expected help response to include GET clipboard paste route, got %s", w.Body.String())
	}
}

func pasteBridge(t *testing.T, dispatch string) *mockBridge {
	t.Helper()
	return &mockBridge{evaluateFn: func(expression string, result any) error {
		if !strings.Contains(expression, "clipboardData:data") || !strings.Contains(expression, `"hello clip"`) {
			t.Fatalf("paste must dispatch a ClipboardEvent carrying the stored text, got %s", expression)
		}
		return json.Unmarshal([]byte(dispatch), result)
	}}
}

func pasteInto(t *testing.T, b *mockBridge) (*Handlers, *httptest.ResponseRecorder) {
	t.Helper()
	h := New(b, &config.RuntimeConfig{AllowClipboard: true, ActionTimeout: time.Second}, nil, nil, nil)
	h.clipboard.Write("hello clip")
	w := httptest.NewRecorder()
	h.HandleClipboardPasteIntoPage(w, httptest.NewRequest(http.MethodPost, "/clipboard/paste", strings.NewReader(`{"tabId":"tab1"}`)))
	return h, w
}

func TestHandleClipboardPasteInsertsIntoPlainInput(t *testing.T) {
	b := pasteBridge(t, `{"focused":true,"handled":false}`)
	h, w := pasteInto(t, b)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"delivery":"insert-text"`) {
		t.Fatalf("expected insert-text delivery, got %s", w.Body.String())
	}
	if len(b.executedActions) != 1 || b.executedActions[0].Kind != bridge.ActionKeyboardInsert || b.executedActions[0].Text != "hello clip" {
		t.Fatalf("expected one insertText of the stored text, got %+v", b.executedActions)
	}

	readW := httptest.NewRecorder()
	h.HandleClipboardRead(readW, httptest.NewRequest(http.MethodGet, "/clipboard/read", nil))
	if !strings.Contains(readW.Body.String(), `"text":"hello clip"`) {
		t.Fatalf("paste must leave the store intact, got %s", readW.Body.String())
	}
}

func TestHandleClipboardPasteHandledListenerIsNotInsertedTwice(t *testing.T) {
	b := pasteBridge(t, `{"focused":true,"handled":true}`)
	_, w := pasteInto(t, b)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"delivery":"paste-event"`) {
		t.Fatalf("expected paste-event delivery, got %s", w.Body.String())
	}
	if len(b.executedActions) != 0 {
		t.Fatalf("a listener that called preventDefault must not be followed by insertText, got %+v", b.executedActions)
	}
}

func TestHandleClipboardPasteWithoutFocusAnswers409(t *testing.T) {
	b := pasteBridge(t, `{"focused":false}`)
	_, w := pasteInto(t, b)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "clipboard_no_focus") {
		t.Fatalf("expected clipboard_no_focus code, got %s", w.Body.String())
	}
	if len(b.executedActions) != 0 {
		t.Fatalf("nothing focused must insert nothing, got %+v", b.executedActions)
	}
}

func TestHandleClipboardPasteGetStaysARead(t *testing.T) {
	h := New(&mockBridge{failTab: true}, &config.RuntimeConfig{AllowClipboard: true}, nil, nil, nil)
	h.clipboard.Write("hello clip")
	w := httptest.NewRecorder()
	h.HandleClipboardPaste(w, httptest.NewRequest(http.MethodGet, "/clipboard/paste", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"text":"hello clip"`) {
		t.Fatalf("GET /clipboard/paste must keep answering the text, got %d: %s", w.Code, w.Body.String())
	}
}
