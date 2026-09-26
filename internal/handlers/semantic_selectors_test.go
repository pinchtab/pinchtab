package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
	"github.com/pinchtab/semantic"
)

type scoredMatcher struct {
	semantic.ElementMatcher
	score float64
}

func (m scoredMatcher) Find(_ context.Context, _ string, elements []semantic.ElementDescriptor, _ semantic.FindOptions) (semantic.FindResult, error) {
	best := elements[0]
	return semantic.FindResult{
		BestRef:   best.Ref,
		BestScore: m.score,
		Matches:   []semantic.ElementMatch{{Ref: best.Ref, Score: m.score, Role: best.Role, Name: best.Name}},
	}, nil
}

func newSemanticActionHandler(score float64) *Handlers {
	cache := &bridge.RefCache{
		Nodes: []bridge.A11yNode{
			{Ref: "e0", Role: "button", Name: "Delete account", NodeID: 10},
			{Ref: "e1", Role: "link", Name: "Log out", NodeID: 11},
		},
		Targets: map[string]bridge.RefTarget{"e0": {BackendNodeID: 10}, "e1": {BackendNodeID: 11}},
	}
	h := New(&findMockBridge{refCache: cache}, &config.RuntimeConfig{ActionTimeout: 10 * time.Second}, nil, nil, nil)
	h.Matcher = scoredMatcher{score: score}
	return h
}

func TestSemanticActionSelectorRefusesALowConfidenceMatch(t *testing.T) {
	h := newSemanticActionHandler(0.497)
	req := bridge.ActionRequest{Kind: "click", Selector: "semantic:save changes button"}

	resolution, err := h.resolveActionRequestSelectorInScope(context.Background(), "tab1", "", 0, false, &req)

	var low *LowConfidenceMatchError
	if !errors.As(err, &low) || !errors.Is(err, ErrElementNotFound) {
		t.Fatalf("low-confidence match = %v, want LowConfidenceMatchError carrying ErrElementNotFound", err)
	}
	if resolution.httpStatus() != http.StatusNotFound || selectorFailureCode(err) != CodeElementNotFound {
		t.Fatalf("status %d code %q, want 404 element_not_found", resolution.httpStatus(), selectorFailureCode(err))
	}
	want := SemanticResolution{Ref: "e0", Role: "button", Name: "Delete account", Score: 0.497, Confidence: "low"}
	if low.Best != want || low.Details()["bestCandidate"] != want {
		t.Fatalf("best candidate = %+v, want %+v", low.Best, want)
	}
	if req.NodeID != 0 || req.Ref != "" {
		t.Fatalf("request was resolved to %+v despite the refusal", req)
	}
}

func TestSemanticActionSelectorPublishesTheResolvedTarget(t *testing.T) {
	h := newSemanticActionHandler(0.91)
	req := bridge.ActionRequest{Kind: "click", Selector: "semantic:delete account button"}

	resolution, err := h.resolveActionRequestSelectorInScope(context.Background(), "tab1", "", 0, false, &req)
	if err != nil {
		t.Fatal(err)
	}
	want := SemanticResolution{Ref: "e0", Role: "button", Name: "Delete account", Score: 0.91, Confidence: "high"}
	if resolution.resolved == nil || *resolution.resolved != want {
		t.Fatalf("resolved = %+v, want %+v", resolution.resolved, want)
	}
	if req.NodeID != 10 || req.Ref != "e0" {
		t.Fatalf("request = %+v, want node 10 via e0", req)
	}
}

func TestSemanticActionSelectorInFrameRefusesALowConfidenceMatch(t *testing.T) {
	h := newSemanticActionHandler(0.497)

	nodeID, err := h.resolveSelectorNodeIDInFrame(context.Background(), "tab1", "semantic:save changes button", "")
	if nodeID != 0 || !errors.Is(err, ErrElementNotFound) {
		t.Fatalf("frame path = (%d, %v), want no node and ErrElementNotFound", nodeID, err)
	}
}

func TestALowConfidenceRefusalListsTheCandidateInItsDetails(t *testing.T) {
	h := newSemanticActionHandler(0.497)
	req := bridge.ActionRequest{Kind: "click", Selector: "semantic:save changes button"}
	resolution, err := h.resolveActionRequestSelectorInScope(context.Background(), "tab1", "", 0, false, &req)
	if err == nil {
		t.Fatal("a low-confidence match was not refused")
	}

	w := httptest.NewRecorder()
	h.respondResolutionFailure(w, resolution.httpStatus(), err)

	var body struct {
		Code    string `json:"code"`
		Details struct {
			BestCandidate SemanticResolution `json:"bestCandidate"`
			Dispatched    *bool              `json:"dispatched"`
		} `json:"details"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	want := SemanticResolution{Ref: "e0", Role: "button", Name: "Delete account", Score: 0.497, Confidence: "low"}
	if w.Code != http.StatusNotFound || body.Code != CodeElementNotFound || body.Details.BestCandidate != want {
		t.Fatalf("reply = %d %s %+v, want 404 element_not_found listing %+v", w.Code, body.Code, body.Details.BestCandidate, want)
	}
	if body.Details.Dispatched == nil || *body.Details.Dispatched {
		t.Fatal("the refusal does not state that nothing was dispatched")
	}
}

type liveTabFindBridge struct {
	*findMockBridge
	tab context.Context
}

func (m liveTabFindBridge) TabContext(string) (*bridge.TabHandle, string, error) {
	return bridge.NewTabHandle(m.tab), "tab1", nil
}

func newLiveTabSemanticActionHandler(t *testing.T, score float64) *Handlers {
	t.Helper()
	h := newSemanticActionHandler(score)
	h.Bridge = liveTabFindBridge{findMockBridge: h.Bridge.(*findMockBridge), tab: testbrowser.Context(t)}
	return h
}

func TestAnActionOnASemanticSelectorRepliesWithTheResolvedTarget(t *testing.T) {
	h := newLiveTabSemanticActionHandler(t, 0.91)
	w := httptest.NewRecorder()
	h.HandleAction(w, httptest.NewRequest("POST", "/action", strings.NewReader(`{"kind":"click","selector":"semantic:delete account button","tabId":"tab1"}`)))

	var body struct {
		Success  bool                `json:"success"`
		Resolved *SemanticResolution `json:"resolved"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	want := SemanticResolution{Ref: "e0", Role: "button", Name: "Delete account", Score: 0.91, Confidence: "high"}
	if w.Code != http.StatusOK || !body.Success || body.Resolved == nil || *body.Resolved != want {
		t.Fatalf("reply %d %s, want 200 with resolved %+v", w.Code, w.Body.String(), want)
	}
}

func TestAnActionOnARefRepliesWithoutAResolvedBlock(t *testing.T) {
	h := newLiveTabSemanticActionHandler(t, 0.91)
	w := httptest.NewRecorder()
	h.HandleAction(w, httptest.NewRequest("POST", "/action", strings.NewReader(`{"kind":"click","ref":"e0","tabId":"tab1"}`)))

	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"resolved"`) {
		t.Fatalf("reply %d %s, want 200 with no resolved block for a ref the caller named", w.Code, w.Body.String())
	}
}

func TestABatchStepRefusedForLowConfidenceListsTheCandidate(t *testing.T) {
	h := newSemanticActionHandler(0.497)
	req := bridge.ActionRequest{Kind: "click", Selector: "semantic:save changes button"}
	_, err := h.resolveActionRequestSelectorInScope(context.Background(), "tab1", "", 0, false, &req)

	step := h.failedStep(0, req, "tab1", err, nil)

	want := SemanticResolution{Ref: "e0", Role: "button", Name: "Delete account", Score: 0.497, Confidence: "low"}
	if step.Code != CodeElementNotFound || step.Details["bestCandidate"] != want {
		t.Fatalf("step = %s %+v, want element_not_found listing %+v", step.Code, step.Details, want)
	}
}
