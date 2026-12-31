package bridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	bridgecdpops "github.com/pinchtab/pinchtab/internal/bridge/cdpops"
	"github.com/pinchtab/pinchtab/internal/scroll"
)

var scrollByCoordinateAction = ScrollByCoordinate
var mouseMoveByCoordinateAction = MouseMoveByCoordinate
var mouseDownByCoordinateAction = MouseDownByCoordinate
var mouseUpByCoordinateAction = MouseUpByCoordinate
var clickByCoordinateAction = ClickByCoordinate
var clickElementAction = ClickElement
var refuseDisabledAction = bridgecdpops.RefuseDisabled
var hoverElementAction = HoverElement
var hoverCoordinateAction = Hover
var clickByNodeIDAction = ClickByNodeID
var jsClickByBackendNodeAction = JSClickByBackendNode
var dispatchClickByBackendNodeAction = JSDispatchClickByBackendNode
var clickFloatingFlyoutItemAction = clickFloatingFlyoutItem
var doubleClickByNodeIDAction = DoubleClickByNodeID
var jsDoubleClickByBackendNodeAction = JSDoubleClickByBackendNode

// trustedNodeClickTimeout bounds each of the trusted CDP click and its JS
// fallback. It is kept short so a dialog-blocked JS fallback cannot hang for
// the whole action timeout, but 100ms proved too tight under heavy CPU
// contention (e.g. many concurrent browser instances): a legitimate CDP click
// could exceed it, fall back to JS, and time out there too, failing the
// action. 250ms keeps the dialog-hang bound small while surviving contention.
const trustedNodeClickTimeout = 250 * time.Millisecond

func clickByNodeIDWithJSFallback(ctx context.Context, nodeID int64) error {
	trustedCtx, cancel := context.WithTimeout(ctx, trustedNodeClickTimeout)
	err := clickByNodeIDAction(trustedCtx, nodeID)
	cancel()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		// Re-check: the parent context may have been cancelled (e.g. by the
		// dialog-detection polling loop) while the trusted click was running.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Use a bounded timeout for the JS fallback so it cannot hang for the
		// full action timeout when JS execution is blocked (e.g. by an open
		// dialog).
		jsCtx, jsCancel := context.WithTimeout(ctx, trustedNodeClickTimeout)
		defer jsCancel()
		return jsClickByBackendNodeAction(jsCtx, nodeID)
	}
	return err
}

func clickByNodeIDWithMode(ctx context.Context, nodeID int64, mode string) error {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "default":
		handled, err := clickFloatingFlyoutItemAction(ctx, nodeID)
		if err != nil || handled {
			return err
		}
		return clickByNodeIDWithJSFallback(ctx, nodeID)
	case "dom":
		return jsClickByBackendNodeAction(ctx, nodeID)
	case "dispatch":
		return dispatchClickByBackendNodeAction(ctx, nodeID)
	default:
		return fmt.Errorf("invalid click mode: %s", mode)
	}
}

// clickFloatingFlyoutItem avoids DOM.scrollIntoViewIfNeeded for portal-backed
// menu options: scrolling their floating owner can rerender and detach the node
// before the pointer dispatch. A DOM click is intentional for this narrow role
// and positioning combination; all other nodes retain the trusted pointer path.
func clickFloatingFlyoutItem(ctx context.Context, nodeID int64) (handled bool, err error) {
	err = chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		node, err := dom.DescribeNode().WithBackendNodeID(cdp.BackendNodeID(nodeID)).Do(ctx)
		if err != nil {
			return err
		}
		role := strings.ToLower(strings.TrimSpace(node.AttributeValue("role")))
		if role != "menuitem" && role != "option" {
			return nil
		}

		object, err := dom.ResolveNode().WithBackendNodeID(cdp.BackendNodeID(nodeID)).Do(ctx)
		if err != nil {
			return err
		}
		result, exception, err := runtime.CallFunctionOn(`function() {
			if (!this.isConnected) return false;
			for (var el = this; el && el.nodeType === 1; el = el.parentElement) {
				var position = getComputedStyle(el).position;
				if (position === 'fixed' || position === 'absolute') {
					try { this.focus({preventScroll: true}); } catch (e) {}
					this.click();
					return true;
				}
			}
			return false;
		}`).WithObjectID(object.ObjectID).WithReturnByValue(true).Do(ctx)
		if err != nil {
			return err
		}
		if exception != nil {
			return exception
		}
		handled = string(result.Value) == "true"
		return nil
	}))
	return handled, err
}

func doubleClickByNodeIDWithJSFallback(ctx context.Context, nodeID int64) error {
	trustedCtx, cancel := context.WithTimeout(ctx, trustedNodeClickTimeout)
	err := doubleClickByNodeIDAction(trustedCtx, nodeID)
	cancel()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		jsCtx, jsCancel := context.WithTimeout(ctx, trustedNodeClickTimeout)
		defer jsCancel()
		return jsDoubleClickByBackendNodeAction(jsCtx, nodeID)
	}
	return err
}

// effectiveHumanize resolves whether an action should use the humanized
// (bezier + per-event jitter + pre-press sleeps) input path. Precedence:
//
//  1. Per-request override: ActionRequest.Humanize (if non-nil)
//  2. Per-instance default: bridge Config.Humanize
//  3. Built-in default: false
//
// The action kind is intentionally NOT consulted. The public API uses
// click/type with humanize=true instead of separate humanized action names.
func (b *Bridge) effectiveHumanize(req ActionRequest) bool {
	if req.Humanize != nil {
		return *req.Humanize
	}
	if b != nil && b.Config != nil {
		return b.Config.Humanize
	}
	return false
}

const (
	dialogAutoHandlePollInterval = 10 * time.Millisecond
	dialogAutoHandleSettleDelay  = 40 * time.Millisecond
	dialogAutoHandleTimeout      = 750 * time.Millisecond
)

type pointerState struct {
	X     float64
	Y     float64
	Known bool
}

var scrollViewportCenter = func(ctx context.Context) (float64, float64, error) {
	var viewport struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`({
		x: Math.max(1, Math.floor(window.innerWidth / 2)),
		y: Math.max(1, Math.floor(window.innerHeight / 2))
	})`, &viewport)); err != nil {
		return 0, 0, err
	}
	return viewport.X, viewport.Y, nil
}

// settle finalizes the popup auto-switch from a deferred call in the click
// handlers: on success it adopts/focuses any opened tab and augments result; on
// error it cancels — without restore when the error is a blocking dialog, so
// the popup isn't torn down mid-dialog. nil-safe so handlers can defer it
// unconditionally. Centralizes the finish/cancel branching that actionClick,
// actionDoubleClick, and actionHumanizedClick would otherwise each copy.
func (s *autoSwitchSession) settle(ctx context.Context, result map[string]any, err error) map[string]any {
	if s == nil {
		return result
	}
	if err == nil {
		return s.finish(ctx, result)
	}
	var dialogErr *ErrDialogBlocking
	if errors.As(err, &dialogErr) {
		s.cancelWithoutRestore()
	} else {
		s.cancel(ctx)
	}
	return result
}

// armDialogAutoHandler arms a one-shot dialog auto-handler when the request
// names a DialogAction and the tab has a dialog manager. It returns the manager
// (possibly nil) and whether a handler was armed. Shared by actionClick and
// actionHumanizedClick.
func (b *Bridge) armDialogAutoHandler(req ActionRequest) (*DialogManager, bool) {
	dm := b.GetDialogManager()
	if req.DialogAction != "" && req.TabID != "" && dm != nil {
		dm.ArmAutoHandler(req.TabID, req.DialogAction, req.DialogText)
		return dm, true
	}
	return dm, false
}

// dialogBlocking returns a populated *ErrDialogBlocking when a blocking dialog
// is pending on the tab, or nil otherwise. Shared by the click handlers' dialog
// poll loops so the pending-check and error construction stay identical.
func dialogBlocking(dm *DialogManager, tabID string) error {
	pending := dm.GetPending(tabID)
	if pending == nil {
		return nil
	}
	return &ErrDialogBlocking{
		DialogType:    pending.Type,
		DialogMessage: pending.Message,
	}
}

// scaleScreencastCoords rescales req.X/Y from the screencast frame pixel space
// (req.FrameW/FrameH) into the live CSS viewport. Dashboard input maps a click on
// the frame to frame-pixel coordinates; on HiDPI the frame is larger than the CSS
// viewport (e.g. 2x), so without this the click would land at the wrong position
// and miss its target. No-op when FrameW/FrameH are unset (coords already CSS px).
func scaleScreencastCoords(ctx context.Context, req *ActionRequest) {
	if !req.HasXY || req.FrameW <= 0 || req.FrameH <= 0 {
		return
	}
	vw, vh := fetchViewportSize(ctx)
	if vw <= 0 || vh <= 0 {
		return
	}
	req.X = req.X * vw / req.FrameW
	req.Y = req.Y * vh / req.FrameH
}

func clickTargetNode(ctx context.Context, req ActionRequest) (int64, error) {
	if req.Selector != "" && (!req.Submit || req.NodeID <= 0) {
		node, err := firstNodeBySelector(ctx, req.Selector)
		if err != nil {
			return 0, err
		}
		return int64(node.BackendNodeID), nil
	}
	return req.NodeID, nil
}

func (b *Bridge) actionClick(ctx context.Context, req ActionRequest) (result map[string]any, err error) {
	scaleScreencastCoords(ctx, &req)
	if !req.Submit && b.effectiveHumanize(req) {
		return b.actionHumanizedClick(ctx, req)
	}

	// Arm popup-aware auto-switch: if this click opens a new tab, we adopt
	// + focus it and surface the new tab ID on the response.
	auto := b.beginAutoSwitch(req)
	defer func() { result = auto.settle(ctx, result, err) }()

	// Arm a one-shot dialog auto-handler if the caller expects the click
	// to open a native JS dialog. Without this, the click would hang
	// waiting for the dialog to be handled from a separate request.
	dm, armedDialog := b.armDialogAutoHandler(req)

	detectDialog := !armedDialog && req.TabID != "" && dm != nil
	var clickCtx context.Context
	var clickCancel context.CancelFunc
	if detectDialog {
		clickCtx, clickCancel = context.WithCancel(ctx)
		defer clickCancel()
	} else {
		clickCtx = ctx
	}

	type clickResult struct {
		err error
	}
	resultCh := make(chan clickResult, 1)

	// Run click in goroutine so we can poll for dialogs
	go func() {
		if auto != nil {
			auto.prepareWindowOpenCapture(clickCtx)
		}
		nodeID, err := clickTargetNode(clickCtx, req)
		if err != nil {
			resultCh <- clickResult{err: err}
			return
		}
		if nodeID > 0 {
			if err := refuseDisabledAction(clickCtx, nodeID); err != nil {
				resultCh <- clickResult{err: err}
				return
			}
			if auto != nil {
				auto.prepareNode(clickCtx, nodeID)
			}
		}
		switch {
		case req.Submit && nodeID <= 0:
			err = fmt.Errorf("click submit requires a selector, ref, or nodeId")
		case req.Submit:
			// One DOM click only. In particular, do not use the trusted-click
			// timeout fallback: its second dispatch can double-submit a slow SPA.
			err = jsClickByBackendNodeAction(clickCtx, nodeID)
		case nodeID > 0:
			err = clickByNodeIDWithMode(clickCtx, nodeID, req.Mode)
		case req.HasXY:
			err = clickByCoordinateAction(clickCtx, req.X, req.Y, req.Modifiers)
		default:
			err = NewInvalidActionRequestError("need selector, ref, nodeId, or x/y coordinates")
		}
		resultCh <- clickResult{err: err}
	}()

	if detectDialog {
		ticker := time.NewTicker(dialogAutoHandlePollInterval)
		defer ticker.Stop()
		for {
			select {
			case result := <-resultCh:
				if result.err != nil {
					return nil, result.err
				}
				if req.WaitNav {
					_ = chromedp.Run(ctx, chromedp.Sleep(b.Config.WaitNavDelay))
				}
				return map[string]any{"clicked": true}, nil
			case <-ticker.C:
				if e := dialogBlocking(dm, req.TabID); e != nil {
					clickCancel()
					return nil, e
				}
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}

	res := <-resultCh
	if res.err != nil {
		return nil, res.err
	}
	if armedDialog {
		waitForArmedDialogSettle(dm, req.TabID, dialogAutoHandleTimeout)
	}
	if req.WaitNav {
		_ = chromedp.Run(ctx, chromedp.Sleep(b.Config.WaitNavDelay))
	}
	return map[string]any{"clicked": true}, nil
}

func waitForArmedDialogSettle(dm *DialogManager, tabID string, timeout time.Duration) {
	if dm == nil || strings.TrimSpace(tabID) == "" {
		return
	}
	if timeout <= 0 {
		timeout = dialogAutoHandleTimeout
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !dm.HasAutoHandler(tabID) {
			// Allow the handler goroutine to finish UI side-effects before
			// immediate follow-up reads (for example get_text assertions).
			time.Sleep(dialogAutoHandleSettleDelay)
			return
		}
		time.Sleep(dialogAutoHandlePollInterval)
	}

	// Prevent stale one-shot handlers from leaking into later clicks.
	_ = dm.TakeAutoHandler(tabID)
}

func (b *Bridge) actionDoubleClick(ctx context.Context, req ActionRequest) (result map[string]any, err error) {
	auto := b.beginAutoSwitch(req)
	defer func() { result = auto.settle(ctx, result, err) }()
	if req.Selector != "" {
		node, nodeErr := firstNodeBySelector(ctx, req.Selector)
		if nodeErr != nil {
			return nil, nodeErr
		}
		if auto != nil {
			auto.prepareNode(ctx, int64(node.BackendNodeID))
		}
		err = doubleClickByNodeIDWithJSFallback(ctx, int64(node.BackendNodeID))
	} else if req.NodeID > 0 {
		if auto != nil {
			auto.prepareNode(ctx, req.NodeID)
		}
		err = doubleClickByNodeIDWithJSFallback(ctx, req.NodeID)
	} else if req.HasXY {
		if auto != nil {
			auto.prepareWindowOpenCapture(ctx)
		}
		err = DoubleClickByCoordinate(ctx, req.X, req.Y)
	} else {
		return nil, NewInvalidActionRequestError("need selector, ref, nodeId, or x/y coordinates")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"doubleclicked": true}, nil
}

func (b *Bridge) actionHover(ctx context.Context, req ActionRequest) (map[string]any, error) {
	if b.effectiveHumanize(req) {
		return b.actionHumanizedHover(ctx, req)
	}
	if req.NodeID > 0 {
		return map[string]any{"hovered": true}, HoverByNodeID(ctx, req.NodeID)
	}
	if req.Selector != "" {
		node, err := firstNodeBySelector(ctx, req.Selector)
		if err != nil {
			return nil, err
		}
		return map[string]any{"hovered": true}, HoverByNodeID(ctx, int64(node.BackendNodeID))
	}
	if req.HasXY {
		return map[string]any{"hovered": true}, HoverByCoordinate(ctx, req.X, req.Y)
	}
	return nil, NewInvalidActionRequestError("need selector, ref, nodeId, or x/y coordinates")
}

func (b *Bridge) actionHumanizedHover(ctx context.Context, req ActionRequest) (map[string]any, error) {
	var err error
	switch {
	case req.NodeID > 0:
		err = hoverElementAction(ctx, cdp.BackendNodeID(req.NodeID))
	case req.Selector != "":
		node, nodeErr := firstNodeBySelector(ctx, req.Selector)
		if nodeErr != nil {
			return nil, nodeErr
		}
		err = hoverElementAction(ctx, node.BackendNodeID)
	case req.HasXY:
		err = hoverCoordinateAction(ctx, req.X, req.Y)
	default:
		return nil, NewInvalidActionRequestError("need selector, ref, nodeId, or x/y coordinates")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"hovered": true, "human": true}, nil
}

func (b *Bridge) rememberPointerPosition(tabID string, x, y float64) {
	if b == nil || tabID == "" {
		return
	}
	b.pointerMu.Lock()
	b.pointerByTab[tabID] = pointerState{X: x, Y: y, Known: true}
	b.pointerMu.Unlock()
}

func (b *Bridge) currentPointerPosition(tabID string) (float64, float64, bool) {
	if b == nil || tabID == "" {
		return 0, 0, false
	}
	b.pointerMu.RLock()
	defer b.pointerMu.RUnlock()
	state, ok := b.pointerByTab[tabID]
	if !ok || !state.Known {
		return 0, 0, false
	}
	return state.X, state.Y, true
}

func pointerTargetRequiredError(req ActionRequest, allowCurrent bool) error {
	if allowCurrent && strings.TrimSpace(req.TabID) != "" {
		return fmt.Errorf("no pointer position known for tab %s; move pointer first or provide selector, ref, nodeId, or x/y coordinates", req.TabID)
	}
	return NewInvalidActionRequestError("need selector, ref, nodeId, or x/y coordinates")
}

func (b *Bridge) pointerCoordinatesFromRequest(ctx context.Context, req ActionRequest, allowCurrent bool) (float64, float64, error) {
	if req.HasXY {
		return req.X, req.Y, nil
	}
	if req.NodeID > 0 {
		return PointerPointForNode(ctx, req.NodeID, false)
	}
	if req.Selector != "" {
		node, err := firstNodeBySelector(ctx, req.Selector)
		if err != nil {
			return 0, 0, err
		}
		return PointerPointForNode(ctx, int64(node.BackendNodeID), false)
	}
	if allowCurrent {
		if x, y, ok := b.currentPointerPosition(req.TabID); ok {
			return x, y, nil
		}
	}
	return 0, 0, pointerTargetRequiredError(req, allowCurrent)
}

func (b *Bridge) actionMouseMove(ctx context.Context, req ActionRequest) (map[string]any, error) {
	x, y, err := b.pointerCoordinatesFromRequest(ctx, req, false)
	if err != nil {
		return nil, err
	}
	if err := mouseMoveByCoordinateAction(ctx, x, y); err != nil {
		return nil, err
	}
	b.rememberPointerPosition(req.TabID, x, y)
	return map[string]any{"moved": true, "x": x, "y": y}, nil
}

func (b *Bridge) actionMouseDown(ctx context.Context, req ActionRequest) (map[string]any, error) {
	x, y, err := b.pointerCoordinatesFromRequest(ctx, req, true)
	if err != nil {
		return nil, err
	}
	button := req.Button
	if button == "" {
		button = "left"
	}
	if err := mouseDownByCoordinateAction(ctx, x, y, button, req.Modifiers); err != nil {
		return nil, err
	}
	b.rememberPointerPosition(req.TabID, x, y)
	return map[string]any{"down": true, "x": x, "y": y, "button": button}, nil
}

func (b *Bridge) actionMouseUp(ctx context.Context, req ActionRequest) (map[string]any, error) {
	x, y, err := b.pointerCoordinatesFromRequest(ctx, req, true)
	if err != nil {
		return nil, err
	}
	button := req.Button
	if button == "" {
		button = "left"
	}
	if err := mouseUpByCoordinateAction(ctx, x, y, button, req.Modifiers); err != nil {
		return nil, err
	}
	b.rememberPointerPosition(req.TabID, x, y)
	return map[string]any{"up": true, "x": x, "y": y, "button": button}, nil
}

func (b *Bridge) actionMouseWheel(ctx context.Context, req ActionRequest) (map[string]any, error) {
	// Resolved before the pointer target, so a request that cannot scroll is refused
	// without reaching CDP at all.
	deltaX, deltaY, err := wheelDelta(req)
	if err != nil {
		return nil, err
	}
	x, y, err := b.pointerCoordinatesFromRequest(ctx, req, true)
	if err != nil {
		if req.HasXY || req.NodeID > 0 || req.Selector != "" || req.TabID == "" {
			return nil, err
		}
		x, y, err = scrollViewportCenter(ctx)
		if err != nil {
			return nil, fmt.Errorf("resolve wheel viewport center: %w", err)
		}
	}
	if err := scrollByCoordinateAction(ctx, x, y, deltaX, deltaY, req.Modifiers); err != nil {
		return nil, err
	}
	b.rememberPointerPosition(req.TabID, x, y)
	return map[string]any{"wheel": true, "x": x, "y": y, "deltaX": deltaX, "deltaY": deltaY}, nil
}

const defaultScrollNotch = 120

func resolveScrollDelta(x, y int, explicit bool, spelling string) (int, int, error) {
	if x != 0 || y != 0 {
		return x, y, nil
	}
	if explicit {
		return 0, 0, fmt.Errorf("a zero delta is not a scroll: pass a non-zero %s", spelling)
	}
	return 0, defaultScrollNotch, nil
}

func scrollDeltaFromRequest(primaryX, primaryY, fallbackX, fallbackY int, explicit bool, spelling string) (int, int, error) {
	if primaryX == 0 && primaryY == 0 {
		primaryX, primaryY = fallbackX, fallbackY
	}
	return resolveScrollDelta(primaryX, primaryY, explicit, spelling)
}

func wheelDelta(req ActionRequest) (int, int, error) {
	return scrollDeltaFromRequest(req.DeltaX, req.DeltaY, req.ScrollX, req.ScrollY, req.HasDelta || req.HasScroll, "deltaX/deltaY")
}

func scrollDelta(req ActionRequest) (int, int, error) {
	return scrollDeltaFromRequest(req.ScrollX, req.ScrollY, req.DeltaX, req.DeltaY, req.HasScroll || req.HasDelta, "scrollX/scrollY, or a selector to scroll into view")
}

func (b *Bridge) actionScroll(ctx context.Context, req ActionRequest) (map[string]any, error) {
	if req.ScrollTo != "" {
		return scrollToPageEnd(ctx, req)
	}
	scaleScreencastCoords(ctx, &req)
	if req.NodeID > 0 {
		return map[string]any{"scrolled": true}, ScrollByNodeID(ctx, req.NodeID)
	}
	if req.Selector != "" {
		node, err := firstNodeBySelector(ctx, req.Selector)
		if err != nil {
			return nil, err
		}
		return map[string]any{"scrolled": true}, ScrollByNodeID(ctx, int64(node.BackendNodeID))
	}

	scrollX, scrollY, err := scrollDelta(req)
	if err != nil {
		return nil, err
	}

	scrollTargetX := req.X
	scrollTargetY := req.Y
	if !req.HasXY {
		scrollTargetX, scrollTargetY, err = scrollViewportCenter(ctx)
		if err != nil {
			return nil, fmt.Errorf("resolve scroll viewport center: %w", err)
		}
	}

	return map[string]any{
			"scrolled": true,
			// Legacy keys retained for compatibility with existing clients.
			"x":       scrollX,
			"y":       scrollY,
			"targetX": scrollTargetX,
			"targetY": scrollTargetY,
			"deltaX":  scrollX,
			"deltaY":  scrollY,
		},
		scrollByCoordinateAction(ctx, scrollTargetX, scrollTargetY, scrollX, scrollY, req.Modifiers)
}

const scrollToPageEndJS = `(function(end) {
	var page = document.scrollingElement || document.documentElement;
	window.scrollTo({left: window.scrollX, top: end === 'top' ? 0 : page.scrollHeight, behavior: 'instant'});
	return window.scrollY;
})(%q)`

func scrollToPageEnd(ctx context.Context, req ActionRequest) (map[string]any, error) {
	if !scroll.IsPageEnd(req.ScrollTo) {
		return nil, NewInvalidActionRequestError(fmt.Sprintf("scrollTo must be %q or %q, got %q", scroll.PageTop, scroll.PageBottom, req.ScrollTo))
	}
	if req.NodeID > 0 || req.Selector != "" || req.HasScroll || req.HasDelta || req.HasXY {
		return nil, NewInvalidActionRequestError("scrollTo jumps the page to an end; send it without a selector, coordinates or a scroll distance")
	}
	var scrollY float64
	if err := chromedp.Run(ctx, chromedp.Evaluate(fmt.Sprintf(scrollToPageEndJS, req.ScrollTo), &scrollY)); err != nil {
		return nil, fmt.Errorf("scroll to page %s: %w", req.ScrollTo, err)
	}
	return map[string]any{"scrolled": true, "scrollTo": req.ScrollTo, "scrollY": scrollY}, nil
}

func (b *Bridge) actionDrag(ctx context.Context, req ActionRequest) (map[string]any, error) {
	if req.hasDragDestination() {
		if req.DragX != 0 || req.DragY != 0 {
			return nil, NewInvalidActionRequestError("drag takes a destination (toSelector/toNodeId/toX+toY) or an offset (dragX/dragY), not both")
		}
		return b.dragToDestination(ctx, req)
	}
	if req.DragX == 0 && req.DragY == 0 {
		return nil, NewInvalidActionRequestError("dragX or dragY required for drag")
	}
	if req.NodeID > 0 {
		err := DragByNodeID(ctx, req.NodeID, req.DragX, req.DragY, req.Button)
		if err != nil {
			return nil, err
		}
		return map[string]any{"dragged": true, "dragX": req.DragX, "dragY": req.DragY}, nil
	}
	if req.Selector != "" {
		node, err := firstNodeBySelector(ctx, req.Selector)
		if err != nil {
			return nil, err
		}
		err = DragByNodeID(ctx, int64(node.BackendNodeID), req.DragX, req.DragY, req.Button)
		if err != nil {
			return nil, err
		}
		return map[string]any{"dragged": true, "dragX": req.DragX, "dragY": req.DragY}, nil
	}
	return nil, NewInvalidActionRequestError("need selector, ref, or nodeId")
}

func (b *Bridge) dragToDestination(ctx context.Context, req ActionRequest) (map[string]any, error) {
	fromX, fromY, err := dragPointFor(ctx, dragEnd{nodeID: req.NodeID, selector: req.Selector, x: req.X, y: req.Y, hasPoint: req.HasXY})
	if err != nil {
		return nil, fmt.Errorf("drag source: %w", err)
	}
	toX, toY, err := dragPointFor(ctx, dragEnd{nodeID: req.ToNodeID, selector: req.ToSelector, x: req.ToX, y: req.ToY, hasPoint: req.HasToXY})
	if err != nil {
		return nil, fmt.Errorf("drag destination: %w", err)
	}
	if err := DragBetweenPoints(ctx, fromX, fromY, toX, toY, req.Button); err != nil {
		return nil, err
	}
	return map[string]any{
		"dragged": true,
		"fromX":   fromX,
		"fromY":   fromY,
		"toX":     toX,
		"toY":     toY,
	}, nil
}

type dragEnd struct {
	nodeID   int64
	selector string
	x, y     float64
	hasPoint bool
}

func dragPointFor(ctx context.Context, end dragEnd) (float64, float64, error) {
	switch {
	case end.nodeID > 0:
		return PointerPointForNode(ctx, end.nodeID, true)
	case end.selector != "":
		node, err := firstNodeBySelector(ctx, end.selector)
		if err != nil {
			return 0, 0, err
		}
		return PointerPointForNode(ctx, int64(node.BackendNodeID), true)
	case end.hasPoint:
		return end.x, end.y, nil
	}
	return 0, 0, NewInvalidActionRequestError("need selector, ref, nodeId, or coordinates")
}

func (r ActionRequest) hasDragDestination() bool {
	return r.ToNodeID > 0 || r.ToSelector != "" || r.HasToXY
}

func (b *Bridge) actionHumanizedClick(ctx context.Context, req ActionRequest) (result map[string]any, err error) {
	auto := b.beginAutoSwitch(req)
	defer func() { result = auto.settle(ctx, result, err) }()
	var backendNodeID cdp.BackendNodeID
	switch {
	case req.NodeID > 0:
		backendNodeID = cdp.BackendNodeID(req.NodeID)
		if auto != nil {
			auto.prepareNode(ctx, req.NodeID)
		}
	case req.Selector != "":
		node, err := firstNodeBySelector(ctx, req.Selector)
		if err != nil {
			return nil, err
		}
		backendNodeID = node.BackendNodeID
		if auto != nil {
			auto.prepareNode(ctx, int64(node.BackendNodeID))
		}
	default:
		return nil, NewInvalidActionRequestError("need selector, ref, or nodeId")
	}
	if err := refuseDisabledAction(ctx, int64(backendNodeID)); err != nil {
		return nil, err
	}

	// If the caller expects this click to open a native JS dialog, arm a
	// one-shot auto-handler so it gets accepted/dismissed instead of leaving the
	// renderer blocked. Without this the humanized path can only ever report
	// dialog_blocking. Mirrors actionClick's non-humanized branch.
	dm, armedDialog := b.armDialogAutoHandler(req)

	// Run the multi-step humanized click (bezier mouse-move + press + release) in
	// a goroutine. When no dialog-action was provided, poll for an unexpected
	// blocking dialog so it surfaces as ErrDialogBlocking rather than hanging the
	// renderer for the full action timeout.
	detectDialog := !armedDialog && req.TabID != "" && dm != nil
	clickCtx := ctx
	var clickCancel context.CancelFunc
	if detectDialog {
		clickCtx, clickCancel = context.WithCancel(ctx)
		defer clickCancel()
	}

	resultCh := make(chan error, 1)
	go func() {
		resultCh <- clickElementAction(clickCtx, backendNodeID)
	}()

	if detectDialog {
		ticker := time.NewTicker(dialogAutoHandlePollInterval)
		defer ticker.Stop()
		for {
			select {
			case err := <-resultCh:
				if err != nil {
					return nil, err
				}
				return map[string]any{"clicked": true, "human": true}, nil
			case <-ticker.C:
				if e := dialogBlocking(dm, req.TabID); e != nil {
					clickCancel()
					return nil, e
				}
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}

	if err := <-resultCh; err != nil {
		return nil, err
	}
	if armedDialog {
		waitForArmedDialogSettle(dm, req.TabID, dialogAutoHandleTimeout)
	}
	return map[string]any{"clicked": true, "human": true}, nil
}

func (b *Bridge) actionScrollIntoView(ctx context.Context, req ActionRequest) (map[string]any, error) {
	if req.NodeID > 0 {
		return ScrollIntoViewAndGetBox(ctx, req.NodeID)
	}
	if req.Selector != "" {
		nid, err := ResolveCSSToNodeID(ctx, req.Selector)
		if err != nil {
			return nil, err
		}
		return ScrollIntoViewAndGetBox(ctx, nid)
	}
	return nil, NewInvalidActionRequestError("need selector or ref")
}
