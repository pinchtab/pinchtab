package handlers

import (
	"context"
	"fmt"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/selector"
	"github.com/pinchtab/semantic"
)

func (h *Handlers) applySemanticActionSelector(ctx context.Context, tabID string, sel selector.Selector, req *bridge.ActionRequest) (bool, error) {
	_, handled, err := h.resolveSemanticActionTarget(ctx, tabID, h.selectorFrameID(tabID), 0, sel, req)
	return handled, err
}

func (h *Handlers) applySemanticActionSelectorInFrame(ctx context.Context, tabID, frameID string, sel selector.Selector, req *bridge.ActionRequest) (bool, error) {
	_, handled, err := h.resolveSemanticTarget(ctx, tabID, frameID, 0, sel, req)
	return handled, err
}

type TargetResolution struct {
	Ref        string  `json:"ref,omitempty"`
	Role       string  `json:"role,omitempty"`
	Name       string  `json:"name,omitempty"`
	Score      float64 `json:"score,omitempty"`
	Confidence string  `json:"confidence,omitempty"`
	MatchCount int     `json:"matchCount,omitempty"`
	Hint       string  `json:"hint,omitempty"`
}

func semanticResolutionOf(result semantic.FindResult) TargetResolution {
	resolved := TargetResolution{Ref: result.BestRef, Score: result.BestScore, Confidence: result.ConfidenceLabel()}
	for _, match := range result.Matches {
		if match.Ref == result.BestRef {
			resolved.Role = match.Role
			resolved.Name = match.Name
			break
		}
	}
	return resolved
}

type LowConfidenceMatchError struct {
	Query string
	Best  TargetResolution
}

func (e *LowConfidenceMatchError) Error() string {
	return fmt.Sprintf("semantic selector %q: best match %s (%s %q) scored %.2f, confidence %s; confirm it and act by ref", e.Query, e.Best.Ref, e.Best.Role, e.Best.Name, e.Best.Score, e.Best.Confidence)
}

func (e *LowConfidenceMatchError) Is(target error) bool { return target == ErrElementNotFound }

func (e *LowConfidenceMatchError) Details() map[string]any {
	return map[string]any{"bestCandidate": e.Best, "dispatched": false}
}

func (h *Handlers) resolveSemanticActionTarget(ctx context.Context, tabID, frameID string, scopeBackendNodeID int64, sel selector.Selector, req *bridge.ActionRequest) (*TargetResolution, bool, error) {
	candidate := *req
	resolved, handled, err := h.resolveSemanticTarget(ctx, tabID, frameID, scopeBackendNodeID, sel, &candidate)
	if err == nil && resolved != nil && resolved.Confidence == "low" {
		query, _ := sel.SemanticQuery()
		return nil, true, &LowConfidenceMatchError{Query: query, Best: *resolved}
	}
	*req = candidate
	return resolved, handled, err
}

func (h *Handlers) resolveSemanticTarget(ctx context.Context, tabID, frameID string, scopeBackendNodeID int64, sel selector.Selector, req *bridge.ActionRequest) (*TargetResolution, bool, error) {
	query, ok := sel.SemanticQuery()
	if !ok {
		return nil, false, nil
	}
	if h.Matcher == nil {
		return nil, true, ErrSemanticMatcherUnavailable
	}

	var (
		descs []semantic.ElementDescriptor
		nodes []bridge.A11yNode
		err   error
	)
	if scopeBackendNodeID != 0 {
		var rawNodes []bridge.RawAXNode
		rawNodes, err = bridge.FetchAXTree(ctx)
		if err == nil {
			foundScope := false
			for _, node := range rawNodes {
				if node.BackendDOMNodeID == scopeBackendNodeID {
					foundScope = true
					break
				}
			}
			if !foundScope {
				err = fmt.Errorf("semantic selector: topmost dialog is absent from the accessibility tree")
			} else {
				rawNodes = bridge.FilterSubtree(rawNodes, scopeBackendNodeID)
				nodes, _ = bridge.BuildSnapshot(rawNodes, "", -1)
				_ = bridge.EnrichA11yNodesWithDOMMetadata(ctx, nodes)
				descs = semanticDescriptorsFromNodes(nodes)
				if len(descs) == 0 {
					err = fmt.Errorf("semantic selector: no elements found in topmost dialog")
				}
			}
		}
	} else {
		descs, err = h.semanticDescriptorsForTabInFrame(ctx, tabID, frameID)
	}
	if err != nil {
		return nil, true, err
	}
	countsMatches := isStructuredLocator(sel)
	topK := 1
	if countsMatches {
		topK = len(descs)
	}
	result, err := h.Matcher.Find(ctx, query, descs, semantic.FindOptions{
		Threshold: 0.3,
		TopK:      topK,
	})
	if err != nil {
		return nil, true, fmt.Errorf("semantic selector: %w", err)
	}
	if result.BestRef == "" {
		return nil, true, h.emptySemanticMatchError(ctx, sel, query, descs)
	}
	resolved := semanticResolutionOf(result)
	if countsMatches {
		resolved.MatchCount = len(result.Matches)
		resolved.Hint = ambiguousMatchHint(sel, resolved.MatchCount)
	}

	if scopeBackendNodeID != 0 {
		for _, node := range nodes {
			if node.Ref == result.BestRef && node.NodeID != 0 {
				req.Ref = ""
				req.NodeID = node.NodeID
				req.Selector = ""
				return &resolved, true, nil
			}
		}
		return nil, true, fmt.Errorf("semantic selector %q matched ref %s but no dialog node is available", query, result.BestRef)
	}

	cache := h.Bridge.GetRefCache(tabID)
	if cache == nil {
		return nil, true, fmt.Errorf("semantic selector %q: no snapshot cache available", query)
	}
	target, ok := cache.Lookup(result.BestRef)
	if !ok || target.BackendNodeID == 0 {
		// The snapshot named a ref the cache no longer holds: from the caller's side
		// that is a stale selector, not a broken server, so it carries the not-found
		// sentinel like the other misses.
		return nil, true, fmt.Errorf("%w: semantic selector %q matched ref %s but no node is available", ErrElementNotFound, query, result.BestRef)
	}
	req.Ref = result.BestRef
	req.NodeID = target.BackendNodeID
	req.Selector = ""
	return &resolved, true, nil
}

func (h *Handlers) semanticDescriptorsForTabInFrame(ctx context.Context, tabID, frameID string) ([]semantic.ElementDescriptor, error) {
	nodes := h.resolveOrRefreshSnapshotNodes(ctx, tabID)
	if len(nodes) == 0 {
		return nil, fmt.Errorf("semantic selector: no snapshot available; navigate or snapshot first")
	}

	if cache := h.Bridge.GetRefCache(tabID); cache != nil && len(cache.Nodes) > 0 {
		_ = bridge.EnrichA11yNodesWithDOMMetadata(ctx, cache.Nodes)
		nodes = cache.Nodes
	}
	nodes = scopeSemanticNodesByFrame(nodes, frameID)
	if len(nodes) == 0 {
		return nil, fmt.Errorf("semantic selector: no elements found in current frame")
	}
	return semanticDescriptorsFromNodes(nodes), nil
}

func scopeSemanticNodesByFrame(nodes []bridge.A11yNode, frameID string) []bridge.A11yNode {
	if frameID == "" {
		return nodes
	}
	filtered := make([]bridge.A11yNode, 0, len(nodes))
	for _, node := range nodes {
		if node.FrameID == frameID {
			filtered = append(filtered, node)
		}
	}
	return filtered
}

// emptySemanticMatchError distinguishes an empty page from an index nobody can satisfy.
// A positional nth: wrapper that runs off the end of the match set otherwise reports
// "no matching element found" while the elements are plainly there, which reads as a
// broken page rather than a bad index. The message names the index the CALLER wrote —
// zero-based, the spelling this project publishes — never the translated one the matcher
// received.
func (h *Handlers) emptySemanticMatchError(ctx context.Context, sel selector.Selector, query string, descs []semantic.ElementDescriptor) error {
	index, base, ok := sel.SemanticNthBase()
	if !ok {
		return fmt.Errorf("%w: semantic selector %q: no matching element found", ErrElementNotFound, query)
	}
	matches := h.countSemanticMatches(ctx, base, descs)
	if matches == 0 {
		return fmt.Errorf("%w: semantic selector %q: no matching element found", ErrElementNotFound, sel.String())
	}
	return fmt.Errorf("%w: semantic selector %q: index %d is out of range, %q matched %d element(s)", ErrElementNotFound, sel.String(), index, base, matches)
}

func (h *Handlers) countSemanticMatches(ctx context.Context, base string, descs []semantic.ElementDescriptor) int {
	result, err := h.Matcher.Find(ctx, base, descs, semantic.FindOptions{
		Threshold: 0.3,
		TopK:      len(descs),
	})
	if err != nil {
		return 0
	}
	return len(result.Matches)
}

// A structured locator filters candidates by kind before scoring, so every
// candidate over the threshold is a real match; a free-text query's are not.
func isStructuredLocator(sel selector.Selector) bool {
	switch sel.Kind {
	case selector.KindRole, selector.KindLabel, selector.KindPlaceholder,
		selector.KindAlt, selector.KindTitle, selector.KindTestID:
		return true
	}
	return false
}
