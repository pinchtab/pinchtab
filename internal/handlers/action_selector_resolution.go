package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/selector"
)

type actionSelectorResolution struct {
	refMissing bool
	status     int
	resolved   *TargetResolution
}

func (r actionSelectorResolution) httpStatus() int {
	if r.status != 0 {
		return r.status
	}
	return http.StatusBadRequest
}

func frameScopedSelectorError(kind string, err error) error {
	return fmt.Errorf("%s in current frame: %w", kind, err)
}

func (h *Handlers) resolveActionRequestSelector(ctx context.Context, tabID string, req *bridge.ActionRequest) (actionSelectorResolution, error) {
	original := *req
	original.RequestedSelector = req.Selector
	original.NormalizeSelector()
	if original.NodeID != 0 {
		*req = original
		return actionSelectorResolution{}, nil
	}
	if original.Selector == "" {
		*req = original
		if original.Ref != "" {
			return actionSelectorResolution{refMissing: true}, nil
		}
		return actionSelectorResolution{}, nil
	}

	frameID := h.selectorFrameID(tabID)
	for attempt := 0; attempt < 2; attempt++ {
		modalNodeID, modalOpen, err := bridge.TopmostModalNodeID(ctx, frameID)
		if err != nil {
			return actionSelectorResolution{status: selectorFailureStatus(err)}, frameScopedSelectorError("topmost dialog", err)
		}

		attemptReq := original
		resolution, resolveErr := h.resolveActionRequestSelectorInScope(ctx, tabID, frameID, modalNodeID, modalOpen, &attemptReq)

		afterNodeID, afterOpen, scopeErr := bridge.TopmostModalNodeID(ctx, frameID)
		if scopeErr != nil {
			return actionSelectorResolution{status: selectorFailureStatus(scopeErr)}, frameScopedSelectorError("recheck topmost dialog", scopeErr)
		}
		if modalNodeID == afterNodeID && modalOpen == afterOpen {
			*req = attemptReq
			return resolution, resolveErr
		}
	}

	return actionSelectorResolution{status: http.StatusConflict}, fmt.Errorf("topmost dialog changed twice during selector resolution; retry after the page settles")
}

// resolveActionRequestDestination runs a scratch request through the source resolver so a
// drag destination accepts the same selector vocabulary, with the same frame and modal
// scoping, as the source.
func (h *Handlers) resolveActionRequestDestination(ctx context.Context, tabID string, req *bridge.ActionRequest) (actionSelectorResolution, error) {
	if req.ToSelector == "" || req.ToNodeID != 0 {
		return actionSelectorResolution{}, nil
	}
	destination := bridge.ActionRequest{Kind: req.Kind, TabID: req.TabID, Selector: req.ToSelector}
	resolution, err := h.resolveActionRequestSelector(ctx, tabID, &destination)
	if err != nil {
		return resolution, fmt.Errorf("drag destination: %w", err)
	}
	req.ToNodeID = destination.NodeID
	return resolution, nil
}

func (h *Handlers) resolveActionRequestSelectorInScope(
	ctx context.Context,
	tabID, frameID string,
	modalNodeID int64,
	modalOpen bool,
	req *bridge.ActionRequest,
) (actionSelectorResolution, error) {
	sel := selector.Parse(req.Selector)

	if resolved, handled, err := h.resolveSemanticActionTarget(ctx, tabID, frameID, modalNodeID, sel, req); handled {
		if err != nil {
			return actionSelectorResolution{status: selectorFailureStatus(err)}, err
		}
		return actionSelectorResolution{resolved: resolved}, nil
	}
	resolve := func(sel selector.Selector) (bridge.SelectorMatch, error) {
		if modalOpen {
			return bridge.ResolveUnifiedSelectorMatchWithinNode(ctx, sel, h.Bridge.GetRefCache(tabID), modalNodeID)
		}
		return bridge.ResolveUnifiedSelectorMatchInFrame(ctx, sel, h.Bridge.GetRefCache(tabID), frameID)
	}

	switch sel.Kind {
	case selector.KindRef:
		req.Ref = sel.Value
		req.Selector = ""
		match, err := resolve(sel)
		if err != nil {
			if errors.Is(err, bridge.ErrSelectorNoMatch) {
				if modalOpen {
					return actionSelectorResolution{status: selectorFailureStatus(err)}, frameScopedSelectorError("ref selector inside topmost dialog", err)
				}
				return actionSelectorResolution{refMissing: true}, nil
			}
			return actionSelectorResolution{status: selectorFailureStatus(err)}, frameScopedSelectorError("ref selector", err)
		}
		req.NodeID = match.NodeID
		if match.NodeID == 0 {
			return actionSelectorResolution{refMissing: true}, nil
		}
		if modalOpen {
			// The backend node is already validated against the active modal.
			// Clear the ref so stale-ref recovery cannot later refresh a global
			// snapshot and accidentally execute against a background ref with
			// the same ordinal.
			req.Ref = ""
		}
	case selector.KindCSS, selector.KindXPath, selector.KindText:
		match, err := resolve(sel)
		if err != nil {
			return actionSelectorResolution{status: selectorFailureStatus(err)}, frameScopedSelectorError(string(sel.Kind)+" selector", err)
		}
		req.NodeID, req.Selector, req.Ref = match.NodeID, "", ""
		return actionSelectorResolution{resolved: h.describeSelectorMatch(ctx, tabID, sel, match)}, nil
	case selector.KindFirst, selector.KindLast, selector.KindNth:
		match, err := resolve(sel)
		if err != nil {
			return actionSelectorResolution{status: selectorFailureStatus(err)}, frameScopedSelectorError("selector", err)
		}
		req.NodeID = match.NodeID
		req.Selector = ""
		req.Ref = ""
		return actionSelectorResolution{resolved: h.describeSelectorMatch(ctx, tabID, sel, match)}, nil
	case selector.KindSemantic:
		return actionSelectorResolution{status: http.StatusBadRequest}, fmt.Errorf("semantic selector requires a non-empty query")
	}

	return actionSelectorResolution{}, nil
}

func (h *Handlers) describeSelectorMatch(ctx context.Context, tabID string, sel selector.Selector, match bridge.SelectorMatch) *TargetResolution {
	node := h.cachedNodeByBackendID(tabID, match.NodeID)
	resolved := &TargetResolution{Ref: node.Ref, Role: node.Role, Name: node.Name, MatchCount: match.Count}
	if resolved.Role == "" && resolved.Name == "" {
		resolved.Role, resolved.Name, _ = bridge.AXRoleAndName(ctx, match.NodeID)
	}
	resolved.Hint = ambiguousMatchHint(sel, match.Count)
	return resolved
}

func ambiguousMatchHint(sel selector.Selector, matchCount int) string {
	if matchCount <= 1 || isPositional(sel) {
		return ""
	}
	return fmt.Sprintf("%s matched %d elements and the action went to the one named here; use a ref from a snapshot or a narrower selector to pick another", sel, matchCount)
}

func isPositional(sel selector.Selector) bool {
	return sel.Kind == selector.KindFirst || sel.Kind == selector.KindLast || sel.Kind == selector.KindNth
}
