package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/chromedp/chromedp"
	bridgecdpops "github.com/pinchtab/pinchtab/internal/bridge/cdpops"
)

// CheckableStateJS is the one definition of a checkable control, shared by the
// check actions and GET /checked.
const CheckableStateJS = `function() {
	var tag = this.tagName ? this.tagName.toLowerCase() : "";
	var type = (this.type || "").toLowerCase();
	if (tag === "input" && (type === "checkbox" || type === "radio")) {
		return {kind: type, state: this.checked ? "true" : "false"};
	}
	var role = (this.getAttribute && this.getAttribute("role") || "").toLowerCase();
	if (["checkbox", "radio", "switch", "menuitemcheckbox", "menuitemradio"].indexOf(role) >= 0) {
		var aria = (this.getAttribute("aria-checked") || "").toLowerCase();
		if (aria === "true" || aria === "false" || aria === "mixed") {
			return {kind: "aria-" + role, state: aria};
		}
		return {error: "role=" + role + " requires aria-checked=true, false, or mixed"};
	}
	return {error: "element is not a checkbox, radio, or ARIA checkable control (got " + tag + "[type=" + type + "][role=" + role + "])"};
}`

// CheckableState is what CheckableStateJS reports: State is "true", "false" or
// "mixed", or Error names why the element is not checkable.
type CheckableState struct {
	Error string `json:"error"`
	Kind  string `json:"kind"`
	State string `json:"state"`
}

func (s CheckableState) Refusal() error {
	if s.Error == "" {
		return nil
	}
	return &bridgecdpops.ElementStateError{State: bridgecdpops.ElementNotCheckable, Reason: s.Error}
}

func (s CheckableState) UncheckRefusal() error {
	if s.State != "true" || (s.Kind != "radio" && s.Kind != "aria-radio" && s.Kind != "aria-menuitemradio") {
		return nil
	}
	return &bridgecdpops.ElementStateError{State: bridgecdpops.ElementNotUncheckable,
		Reason: "a checked radio cannot be unchecked: check another option in its group instead"}
}

func readCheckableState(ctx context.Context, objectID string) (CheckableState, error) {
	var callResult json.RawMessage
	err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return chromedp.FromContext(ctx).Target.Execute(ctx, "Runtime.callFunctionOn", map[string]any{
			"functionDeclaration": CheckableStateJS,
			"objectId":            objectID,
			"returnByValue":       true,
		}, &callResult)
	}))
	if err != nil {
		return CheckableState{}, err
	}
	var response struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(callResult, &response); err != nil {
		return CheckableState{}, err
	}
	var state CheckableState
	if err := json.Unmarshal(response.Result.Value, &state); err != nil {
		return CheckableState{}, err
	}
	if err := state.Refusal(); err != nil {
		return CheckableState{}, err
	}
	return state, nil
}

func (b *Bridge) actionFocus(ctx context.Context, req ActionRequest) (map[string]any, error) {
	nodeID := req.NodeID
	if req.Selector != "" {
		node, err := firstNodeBySelector(ctx, req.Selector)
		if err != nil {
			return nil, err
		}
		nodeID = int64(node.BackendNodeID)
	}
	if nodeID > 0 {
		if err := focusBackendNode(ctx, nodeID); err != nil {
			return nil, err
		}
	}
	return map[string]any{"focused": true}, nil
}

func (b *Bridge) actionSelect(ctx context.Context, req ActionRequest) (map[string]any, error) {
	val, supplied := SelectValue(req)
	if !supplied {
		return nil, fmt.Errorf(`select requires "value" (or "text"); send "value": "" to select an empty-valued option`)
	}
	nodeID := req.NodeID
	if nodeID <= 0 {
		if req.Selector == "" {
			return nil, NewInvalidActionRequestError("need selector or ref")
		}
		node, err := firstNodeBySelector(ctx, req.Selector)
		if err != nil {
			return nil, err
		}
		nodeID = int64(node.BackendNodeID)
	}
	matchedBy, err := SelectByNodeID(ctx, nodeID, val)
	if err != nil {
		return nil, err
	}
	return map[string]any{"selected": val, "matchedBy": matchedBy}, nil
}

func (b *Bridge) actionCheck(ctx context.Context, req ActionRequest) (map[string]any, error) {
	return checkUncheck(ctx, req, true)
}

func (b *Bridge) actionUncheck(ctx context.Context, req ActionRequest) (map[string]any, error) {
	return checkUncheck(ctx, req, false)
}

// checkUncheck implements both check and uncheck actions.
// If wantChecked is true, it ensures the element is checked; if false, unchecked.
// It only clicks if the current state differs from the desired state.
func checkUncheck(ctx context.Context, req ActionRequest, wantChecked bool) (map[string]any, error) {
	nodeID := req.NodeID
	if nodeID <= 0 {
		if req.Selector == "" {
			return nil, NewInvalidActionRequestError("need selector, ref, or nodeId")
		}
		node, err := firstNodeBySelector(ctx, req.Selector)
		if err != nil {
			return nil, err
		}
		nodeID = int64(node.BackendNodeID)
	}
	if err := bridgecdpops.RefuseDisabled(ctx, nodeID); err != nil {
		return nil, err
	}

	var objectID string
	err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		var result json.RawMessage
		if err := chromedp.FromContext(ctx).Target.Execute(ctx, "DOM.resolveNode", map[string]any{
			"backendNodeId": nodeID,
		}, &result); err != nil {
			return err
		}
		var resolved struct {
			Object struct {
				ObjectID string `json:"objectId"`
			} `json:"object"`
		}
		if err := json.Unmarshal(result, &resolved); err != nil {
			return err
		}
		objectID = resolved.Object.ObjectID
		return nil
	}))
	if err != nil {
		return nil, err
	}

	state, err := readCheckableState(ctx, objectID)
	if err != nil {
		return nil, err
	}
	desired := "false"
	if wantChecked {
		desired = "true"
	} else if err := state.UncheckRefusal(); err != nil {
		return nil, err
	}

	// Click only if state needs to change. Use the JS-dispatch path so the
	// toggle isn't gated on the headless=new CDP renderer ack chain.
	if state.State != desired {
		if err := JSClickByBackendNode(ctx, nodeID); err != nil {
			return nil, err
		}
	}

	// Framework-backed ARIA controls often update state on the next task. Poll
	// briefly and report the observed value instead of claiming the requested
	// state without proof.
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		observed, observeErr := readCheckableState(ctx, objectID)
		if observeErr == nil && observed.State == desired {
			return map[string]any{
				"checked":     wantChecked,
				"controlType": observed.Kind,
				"verified":    true,
			}, nil
		}
		if time.Now().After(deadline) {
			if observeErr != nil {
				return nil, fmt.Errorf("verify checked state: %w", observeErr)
			}
			return nil, fmt.Errorf("checked state remained %q after requesting %q", observed.State, desired)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}
