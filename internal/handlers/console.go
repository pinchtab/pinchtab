package handlers

import (
	"context"
	"net/http"
	"net/url"

	"github.com/pinchtab/pinchtab/internal/activity"
	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/httpx"
)

const maxLogLimit = 1000

func (h *Handlers) resolveConsoleTab(w http.ResponseWriter, r *http.Request) (context.Context, string, bool) {
	tabID := r.URL.Query().Get("tabId")
	if tabID == "" {
		ctx, resolvedID, err := h.tabContext(r, "")
		if err != nil {
			WriteTabContextError(w, err, http.StatusBadRequest)
			return nil, "", false
		}
		return ctx, resolvedID, true
	}

	ctx, resolvedID, err := h.tabContext(r, tabID)
	if err != nil {
		WriteTabContextError(w, err, http.StatusNotFound)
		return nil, "", false
	}
	return ctx, resolvedID, true
}

func parseLogLimit(q url.Values) (int, error) {
	limit := 0
	d := newQueryDecoder(q)
	d.PositiveInt("limit", &limit)
	return min(limit, maxLogLimit), d.Err()
}

// HandleGetConsoleLogs returns console logs for a tab.
func (h *Handlers) HandleGetConsoleLogs(w http.ResponseWriter, r *http.Request) {
	limit, err := parseLogLimit(r.URL.Query())
	if err != nil {
		respondBadQuery(w, err)
		return
	}
	ctx, tabID, ok := h.resolveConsoleTab(w, r)
	if !ok {
		return
	}
	if _, ok := h.applyTabGuards(w, r, ctx, tabID, guardDomainPolicy); !ok {
		return
	}

	logs := h.Bridge.GetConsoleLogs(tabID, limit)
	if logs == nil {
		logs = make([]bridge.LogEntry, 0)
	}

	h.recordActivity(r, activity.Update{Action: "console.logs", TabID: tabID})

	httpx.JSON(w, http.StatusOK, map[string]any{
		"tabId":   tabID,
		"console": logs,
	})
}

// HandleClearConsoleLogs clears console logs for a tab.
func (h *Handlers) HandleClearConsoleLogs(w http.ResponseWriter, r *http.Request) {
	_, tabID, ok := h.resolveConsoleTab(w, r)
	if !ok {
		return
	}

	h.Bridge.ClearConsoleLogs(tabID)

	h.recordActivity(r, activity.Update{Action: "console.clear", TabID: tabID})

	httpx.JSON(w, http.StatusOK, map[string]any{
		"success": true,
		"tabId":   tabID,
	})
}

// HandleGetErrorLogs returns error logs for a tab.
func (h *Handlers) HandleGetErrorLogs(w http.ResponseWriter, r *http.Request) {
	limit, err := parseLogLimit(r.URL.Query())
	if err != nil {
		respondBadQuery(w, err)
		return
	}
	ctx, tabID, ok := h.resolveConsoleTab(w, r)
	if !ok {
		return
	}
	if _, ok := h.applyTabGuards(w, r, ctx, tabID, guardDomainPolicy); !ok {
		return
	}

	errors := h.Bridge.GetErrorLogs(tabID, limit)
	if errors == nil {
		errors = make([]bridge.ErrorEntry, 0)
	}

	h.recordActivity(r, activity.Update{Action: "errors.logs", TabID: tabID})

	httpx.JSON(w, http.StatusOK, map[string]any{
		"tabId":  tabID,
		"errors": errors,
	})
}

// HandleClearErrorLogs clears error logs for a tab.
func (h *Handlers) HandleClearErrorLogs(w http.ResponseWriter, r *http.Request) {
	_, tabID, ok := h.resolveConsoleTab(w, r)
	if !ok {
		return
	}

	h.Bridge.ClearErrorLogs(tabID)

	h.recordActivity(r, activity.Update{Action: "errors.clear", TabID: tabID})

	httpx.JSON(w, http.StatusOK, map[string]any{
		"success": true,
		"tabId":   tabID,
	})
}
