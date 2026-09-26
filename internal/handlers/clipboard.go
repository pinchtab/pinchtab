package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/pinchtab/pinchtab/internal/activity"
	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/httpx"
	"github.com/pinchtab/pinchtab/internal/routes"
)

type clipboardRequest struct {
	Text *string `json:"text"`
}

const maxClipboardTextBytes = 64 << 10

// Headless Chrome's navigator.clipboard is unreliable, so the store lives on the
// server: page copy events never reach it and Ctrl+V never reads it.
type clipboardStore struct {
	mu   sync.RWMutex
	text string
}

func (s *clipboardStore) Read() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.text
}

func (s *clipboardStore) Write(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.text = text
}

func (h *Handlers) clipboardEnabled() bool {
	return h != nil && h.Config != nil && h.Config.AllowClipboard
}

func rejectClipboardTabID(w http.ResponseWriter, r *http.Request) bool {
	if strings.TrimSpace(r.URL.Query().Get("tabId")) != "" {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("tabId is not supported for shared clipboard operations"))
		return true
	}
	return false
}

func (h *Handlers) HandleClipboardRead(w http.ResponseWriter, r *http.Request) {
	if !h.clipboardEnabled() {
		h.writeCapabilityDisabled(w, routes.CapClipboard)
		return
	}
	if rejectClipboardTabID(w, r) {
		return
	}

	text := h.clipboard.Read()

	h.recordActivity(r, activity.Update{Action: "clipboard.read"})

	slog.Info("clipboard: read",
		"textLen", len(text),
		"remoteAddr", r.RemoteAddr,
	)

	httpx.JSON(w, http.StatusOK, map[string]any{
		"text": text,
	})
}

func (h *Handlers) HandleClipboardWrite(w http.ResponseWriter, r *http.Request) {
	if !h.clipboardEnabled() {
		h.writeCapabilityDisabled(w, routes.CapClipboard)
		return
	}
	if rejectClipboardTabID(w, r) {
		return
	}

	var req clipboardRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("decode: %w", err))
		return
	}
	if req.Text == nil {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("text required"))
		return
	}
	if len(*req.Text) > maxClipboardTextBytes {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("text too large (max %d bytes)", maxClipboardTextBytes))
		return
	}

	h.clipboard.Write(*req.Text)

	h.recordActivity(r, activity.Update{Action: "clipboard.write"})

	slog.Info("clipboard: write",
		"textLen", len(*req.Text),
		"remoteAddr", r.RemoteAddr,
	)

	httpx.JSON(w, http.StatusOK, map[string]any{
		"success": true,
	})
}

func (h *Handlers) HandleClipboardCopy(w http.ResponseWriter, r *http.Request) {
	h.HandleClipboardWrite(w, r)
}

// Deprecated: GET /clipboard/paste only reads the store; POST /clipboard/paste pastes.
func (h *Handlers) HandleClipboardPaste(w http.ResponseWriter, r *http.Request) {
	h.HandleClipboardRead(w, r)
}

type clipboardPasteRequest struct {
	TabID string `json:"tabId"`
}

type pasteDispatch struct {
	Focused bool `json:"focused"`
	Handled bool `json:"handled"`
}

const (
	pasteDeliveredByEvent      = "paste-event"
	pasteDeliveredByInsertText = "insert-text"
)

// Paste-only editors listen for the paste event, which Input.insertText never
// fires; the event goes first and insertText only runs when the page let it through.
func pasteEventExpr(text string) string {
	encoded, _ := json.Marshal(text)
	return `(function(text){` +
		`var el=document.activeElement;` +
		`if(!el||el===document.body||el===document.documentElement){return {focused:false}}` +
		`var data=new DataTransfer();data.setData('text/plain',text);` +
		`var proceed=el.dispatchEvent(new ClipboardEvent('paste',{bubbles:true,cancelable:true,clipboardData:data}));` +
		`return {focused:true,handled:!proceed}})(` + string(encoded) + `)`
}

// @Endpoint POST /clipboard/paste
func (h *Handlers) HandleClipboardPasteIntoPage(w http.ResponseWriter, r *http.Request) {
	if !h.clipboardEnabled() {
		h.writeCapabilityDisabled(w, routes.CapClipboard)
		return
	}
	var req clipboardPasteRequest
	if err := httpx.DecodeOptionalJSONBody(w, r, 0, &req); err != nil {
		httpx.Error(w, httpx.StatusForJSONDecodeError(err), err)
		return
	}
	tabID := req.TabID
	if tabID == "" {
		tabID = strings.TrimSpace(r.URL.Query().Get("tabId"))
	}
	if !h.ensureBrowserOrRespond(w, h.Config) {
		return
	}

	ctx, resolvedTabID, ok := h.guardedTabContextWithHeader(w, r, tabID, guardDialogBlocked|guardDomainPolicy|guardHandoffPause)
	if !ok {
		return
	}
	defer h.armIdleLifecycle(resolvedTabID)
	tCtx, cancel := context.WithTimeout(ctx, h.Config.ActionTimeout)
	defer cancel()
	go httpx.CancelOnClientDone(r.Context(), cancel)

	text := h.clipboard.Read()
	delivery, err := h.pasteIntoFocused(tCtx, resolvedTabID, text)
	if err != nil {
		if errors.Is(err, errNothingFocused) {
			httpx.ErrorCode(w, http.StatusConflict, "clipboard_no_focus",
				fmt.Sprintf("no element is focused in tab %s; click or focus a field, then paste again", resolvedTabID),
				false, map[string]any{"tabId": resolvedTabID})
			return
		}
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("paste: %w", err))
		return
	}

	h.recordActivity(r, activity.Update{Action: "clipboard.paste", TabID: resolvedTabID})
	slog.Info("clipboard: paste", "tabId", resolvedTabID, "delivery", delivery, "textLen", len(text))

	httpx.JSON(w, http.StatusOK, map[string]any{
		"success":  true,
		"tabId":    resolvedTabID,
		"delivery": delivery,
		"length":   len(text),
	})
}

var errNothingFocused = errors.New("nothing focused")

func (h *Handlers) pasteIntoFocused(ctx context.Context, tabID, text string) (string, error) {
	var dispatch pasteDispatch
	if err := h.Bridge.Evaluate(ctx, pasteEventExpr(text), &dispatch, bridge.EvalOpts{}); err != nil {
		return "", err
	}
	if !dispatch.Focused {
		return "", errNothingFocused
	}
	if dispatch.Handled || text == "" {
		return pasteDeliveredByEvent, nil
	}
	if _, err := h.Bridge.ExecuteAction(ctx, bridge.ActionKeyboardInsert, bridge.ActionRequest{Kind: bridge.ActionKeyboardInsert, TabID: tabID, Text: text}); err != nil {
		return "", err
	}
	return pasteDeliveredByInsertText, nil
}
