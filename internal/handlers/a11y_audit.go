package handlers

import (
	"context"
	"fmt"
	"net/http"

	"github.com/pinchtab/pinchtab/internal/audit"
	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/httpx"
)

// @Endpoint GET /a11y/audit
func (h *Handlers) HandleA11yAudit(w http.ResponseWriter, r *http.Request) {
	tabID := r.URL.Query().Get("tabId")

	engine, engErr := audit.ParseEngine(r.URL.Query().Get("engine"))
	if engErr != nil {
		httpx.Error(w, http.StatusBadRequest, engErr)
		return
	}

	if !h.ensureBrowserOrRespond(w, h.Config) {
		return
	}
	h.recordReadRequest(r, "a11y_audit", tabID)

	resolvedTabID, tCtx, cancel, ok := h.resolveReadContext(w, r, tabID, h.Config.ActionTimeout)
	if !ok {
		return
	}
	defer h.armIdleLifecycle(resolvedTabID)
	defer cancel()

	h.waitForReadyState(tCtx)

	if engine == audit.EngineAxe {
		h.runAxeAudit(w, r, tCtx, resolvedTabID)
		return
	}

	cache, err := h.publishAuditRefs(tCtx, resolvedTabID)
	if err != nil {
		httpx.Error(w, 500, fmt.Errorf("fetch accessibility tree: %w", err))
		return
	}

	var facts audit.PageFacts
	if err := h.Bridge.Evaluate(tCtx, audit.PageFactsScript, &facts, bridge.EvalOpts{}); err != nil {
		httpx.Error(w, 500, fmt.Errorf("collect page facts: %w", err))
		return
	}

	report := audit.EvaluateA11y(cache.Nodes, facts)
	publishVocab(w, resolvedTabID, cache.DomEpoch)
	httpx.JSON(w, 200, struct {
		TabID           string `json:"tabId"`
		VocabularyToken string `json:"vocabularyToken"`
		audit.A11yReport
	}{resolvedTabID, cache.DomEpoch, report})
}

// publishAuditRefs stores a full-tree snapshot as the tab's ref cache, so a ref
// an audit hands out resolves through /action to the audited element. The full
// tree (not the interactive filter) keeps non-interactive findings — images,
// low-contrast text — addressable.
func (h *Handlers) publishAuditRefs(tCtx context.Context, tabID string) (*bridge.RefCache, error) {
	rawNodes, err := bridge.FetchAXTree(tCtx)
	if err != nil {
		return nil, err
	}
	return h.storeAuditRefs(tabID, rawNodes), nil
}

func (h *Handlers) storeAuditRefs(tabID string, rawNodes []bridge.RawAXNode) *bridge.RefCache {
	flat, _ := bridge.BuildSnapshot(rawNodes, "", -1)
	cache := bridge.EpochRefs(h.Bridge.GetRefCache(tabID), flat)
	h.Bridge.SetRefCache(tabID, cache)
	return cache
}

// @Endpoint GET /tabs/{id}/a11y/audit
func (h *Handlers) HandleTabA11yAudit(w http.ResponseWriter, r *http.Request) {
	h.withPathTabID(w, r, h.HandleA11yAudit)
}
