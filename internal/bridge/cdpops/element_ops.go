package cdpops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/chromedp/chromedp"
)

// SelectOption is one <option> of a <select>, as its value attribute and its
// trimmed visible text.
type SelectOption struct {
	Value string `json:"value"`
	Text  string `json:"text"`
}

// NoOptionMatchError reports a <select> whose requested value matched no option.
// It carries every option so the caller can pick one without re-inspecting, and
// so a handler can classify the miss as a client error rather than a server fault.
type NoOptionMatchError struct {
	Value     string
	Available []SelectOption
}

func (e *NoOptionMatchError) Error() string {
	return fmt.Sprintf("no option matched %q by value or visible text", e.Value)
}

// ElementState names why an element cannot take the requested action. Its value
// is the error code the HTTP layer reports.
type ElementState string

const (
	ElementNotCheckable   ElementState = "not_checkable"
	ElementNotUncheckable ElementState = "not_uncheckable"
	ElementNotFillable    ElementState = "not_fillable"
	ElementNotEditable    ElementState = "not_editable"
	ElementNotVisible     ElementState = "not_visible"
	ElementNotFocusable   ElementState = "not_focusable"
	ElementNotSelect      ElementState = "not_a_select"
	ElementReplaced       ElementState = "element_replaced"
)

// ElementStates lists every state above; a client keyed on the wire code reads
// this list rather than retyping it.
func ElementStates() []ElementState {
	return []ElementState{
		ElementNotCheckable,
		ElementNotUncheckable,
		ElementNotFillable,
		ElementNotEditable,
		ElementNotVisible,
		ElementNotFocusable,
		ElementNotSelect,
		ElementReplaced,
	}
}

func IsElementState(code string) bool {
	for _, state := range ElementStates() {
		if string(state) == code {
			return true
		}
	}
	return false
}

// ElementStateError reports an element that cannot take an action because of
// what it is or the state it is in, as opposed to a browser or server fault.
type ElementStateError struct {
	State   ElementState
	Element string
	Reason  string
}

func (e *ElementStateError) Error() string {
	if e.Element == "" {
		return e.Reason
	}
	return fmt.Sprintf("<%s> %s", e.Element, e.Reason)
}

// The native value setter bypasses framework-patched setters (e.g. React's value
// tracker); calling the input setter on a textarea throws with an incompatible
// receiver. An editable only takes its new content from Input.insertText, so it
// is left focused with everything selected for the caller to replace.
const prepareFillJS = `function(v) {
	var describe = this.tagName.toLowerCase() + (this.id ? '#' + this.id : '');
	var textLike = ['text', 'search', 'email', 'url', 'tel', 'password', 'number', 'date', 'time', 'datetime-local', 'month', 'week'];
	var proto = null;
	if (this instanceof window.HTMLTextAreaElement) {
		proto = window.HTMLTextAreaElement.prototype;
	} else if (this instanceof window.HTMLSelectElement) {
		proto = window.HTMLSelectElement.prototype;
	} else if (this instanceof window.HTMLInputElement) {
		if (textLike.indexOf(this.type) < 0) {
			return {kind: 'none', element: describe, inputType: this.type};
		}
		proto = window.HTMLInputElement.prototype;
	}
	if (!proto && this.isContentEditable) {
		this.focus();
		var range = document.createRange();
		range.selectNodeContents(this);
		var selection = window.getSelection();
		selection.removeAllRanges();
		selection.addRange(range);
		if (v === '') { document.execCommand('delete'); }
		return {kind: 'editable', element: describe};
	}
	if (!proto) {
		return {kind: 'none', element: describe};
	}
	this.focus();
	Object.getOwnPropertyDescriptor(proto, 'value').set.call(this, v);
	this.dispatchEvent(new Event('input', {bubbles: true}));
	this.dispatchEvent(new Event('change', {bubbles: true}));
	return {kind: 'value', element: describe};
}`

func notFillableReason(inputType string) string {
	switch inputType {
	case "":
		return "is not fillable: use a text-like input, textarea, select or contenteditable element"
	case "checkbox", "radio":
		return fmt.Sprintf("is a %s input: use check or uncheck, not fill", inputType)
	}
	return fmt.Sprintf("is a %s input, which holds no text: use a text-like input, textarea, select or contenteditable element", inputType)
}

// FillByNodeID refuses a node whose document the page has replaced rather than
// letting it read as not-found: ref recovery would otherwise write into whichever
// element of the new document best matches, one the caller never named.
func FillByNodeID(ctx context.Context, nodeID int64, value string) error {
	return RefuseReplacedDocument(fillByNodeID(ctx, nodeID, value))
}

func RefuseReplacedDocument(err error) error {
	if errors.Is(err, ErrNodeDetached) {
		return &ElementStateError{State: ElementReplaced,
			Reason: "the element is gone: the page replaced its document (e.g. a rerendered iframe); take a fresh snapshot and use the new ref"}
	}
	return err
}

func fillByNodeID(ctx context.Context, nodeID int64, value string) error {
	if err := RefuseDisabled(ctx, nodeID); err != nil {
		return err
	}
	return chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		target := chromedp.FromContext(ctx).Target
		objectID, err := resolveNodeObjectID(ctx, nodeID)
		if err != nil {
			return err
		}
		var raw json.RawMessage
		if err := target.Execute(ctx, "Runtime.callFunctionOn", map[string]any{
			"functionDeclaration": prepareFillJS,
			"objectId":            objectID,
			"arguments":           []map[string]any{{"value": value}},
			"returnByValue":       true,
		}, &raw); err != nil {
			return MarkDetachedNode(err)
		}
		var prepared struct {
			Result struct {
				Value struct {
					Kind      string `json:"kind"`
					Element   string `json:"element"`
					InputType string `json:"inputType"`
				} `json:"value"`
			} `json:"result"`
		}
		if err := json.Unmarshal(raw, &prepared); err != nil {
			return err
		}
		switch prepared.Result.Value.Kind {
		case "none":
			return &ElementStateError{State: ElementNotFillable, Element: prepared.Result.Value.Element,
				Reason: notFillableReason(prepared.Result.Value.InputType)}
		case "editable":
			if value == "" {
				return nil
			}
			return target.Execute(ctx, "Input.insertText", map[string]any{"text": value}, nil)
		}
		return nil
	}))
}

func resolveNodeObjectID(ctx context.Context, nodeID int64) (string, error) {
	var result json.RawMessage
	if err := chromedp.FromContext(ctx).Target.Execute(ctx, "DOM.resolveNode", map[string]any{
		"backendNodeId": nodeID,
	}, &result); err != nil {
		return "", fmt.Errorf("resolve node: %w", MarkDetachedNode(err))
	}
	var resolved struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if err := json.Unmarshal(result, &resolved); err != nil {
		return "", fmt.Errorf("parse resolved node: %w", err)
	}
	if resolved.Object.ObjectID == "" {
		return "", fmt.Errorf("element not found in DOM (backendNodeId=%d)", nodeID)
	}
	return resolved.Object.ObjectID, nil
}

// SelectByNodeID picks the <select> option matching value by, in order: exact
// value attribute, exact trimmed text, case-insensitive text, case-insensitive
// substring of text (first match wins). It answers how the option matched. A
// miss carries every option; an element that is not a <select> is refused
// untouched, since setting .value on an input or a custom dropdown either acts
// as fill or does nothing while reporting success.
func SelectByNodeID(ctx context.Context, nodeID int64, value string) (string, error) {
	if err := RefuseDisabled(ctx, nodeID); err != nil {
		return "", err
	}
	var matchedBy string
	err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		objectID, err := resolveNodeObjectID(ctx, nodeID)
		if err != nil {
			return err
		}
		js := `function(v) {
			var describe = this.tagName.toLowerCase() + (this.id ? '#' + this.id : '');
			if (!(this instanceof this.ownerDocument.defaultView.HTMLSelectElement)) {
				return { ok: false, notSelect: true, element: describe };
			}
			this.focus();
			var opts = Array.from(this.options);
			var target = String(v);
			var trimmed = target.trim();
			var lower = trimmed.toLowerCase();
			var match = null, matchedBy = "";
			for (var i = 0; i < opts.length; i++) {
				if (opts[i].value === target) { match = opts[i]; matchedBy = "value"; break; }
			}
			if (!match) {
				for (var i = 0; i < opts.length; i++) {
					if ((opts[i].text || "").trim() === trimmed) { match = opts[i]; matchedBy = "text"; break; }
				}
			}
			if (!match) {
				for (var i = 0; i < opts.length; i++) {
					if ((opts[i].text || "").trim().toLowerCase() === lower) { match = opts[i]; matchedBy = "text-ci"; break; }
				}
			}
			if (!match && lower.length > 0) {
				for (var i = 0; i < opts.length; i++) {
					if ((opts[i].text || "").trim().toLowerCase().indexOf(lower) !== -1) { match = opts[i]; matchedBy = "text-contains"; break; }
				}
			}
			if (!match) {
				return {
					ok: false,
					available: opts.map(function (o) { return { value: o.value, text: (o.text || "").trim() }; })
				};
			}
			this.value = match.value;
			this.dispatchEvent(new Event('input', {bubbles: true}));
			this.dispatchEvent(new Event('change', {bubbles: true}));
			return { ok: true, matchedBy: matchedBy };
		}`
		var callResult json.RawMessage
		if err := chromedp.FromContext(ctx).Target.Execute(ctx, "Runtime.callFunctionOn", map[string]any{
			"functionDeclaration": js,
			"objectId":            objectID,
			"arguments":           []map[string]any{{"value": value}},
			"returnByValue":       true,
		}, &callResult); err != nil {
			return err
		}
		var cr struct {
			Result struct {
				Value json.RawMessage `json:"value"`
			} `json:"result"`
		}
		if err := json.Unmarshal(callResult, &cr); err != nil {
			return err
		}
		var outcome struct {
			OK        bool           `json:"ok"`
			NotSelect bool           `json:"notSelect"`
			Element   string         `json:"element"`
			MatchedBy string         `json:"matchedBy"`
			Available []SelectOption `json:"available"`
		}
		if err := json.Unmarshal(cr.Result.Value, &outcome); err != nil {
			return fmt.Errorf("parse select result: %w", err)
		}
		if outcome.NotSelect {
			return &ElementStateError{State: ElementNotSelect, Element: outcome.Element, Reason: "is not a <select>"}
		}
		if !outcome.OK {
			return &NoOptionMatchError{Value: value, Available: outcome.Available}
		}
		matchedBy = outcome.MatchedBy
		return nil
	}))
	return matchedBy, err
}

const disabledProbeJS = `function() {
	return {
		disabled: this.nodeType === 1 && this.matches(':disabled'),
		element: this.tagName ? this.tagName.toLowerCase() + (this.id ? '#' + this.id : '') : ''
	};
}`

// RefuseDisabled uses the native :disabled match, so a control inside a
// disabled <fieldset> is refused too, not only one with its own attribute.
func RefuseDisabled(ctx context.Context, nodeID int64) error {
	var probe struct {
		Disabled bool   `json:"disabled"`
		Element  string `json:"element"`
	}
	if err := CallFunctionOnNode(ctx, nodeID, disabledProbeJS, nil, &probe); err != nil {
		return err
	}
	if probe.Disabled {
		return &ElementStateError{State: ElementNotEditable, Element: probe.Element, Reason: "is disabled"}
	}
	return nil
}

// FocusByNodeID focuses the element, classifying a refusal by inspecting the
// element rather than by CDP's one "Element is not focusable" message, which
// covers a hidden, a disabled and a plain non-focusable element alike.
func FocusByNodeID(ctx context.Context, nodeID int64) error {
	if err := RefuseDisabled(ctx, nodeID); err != nil {
		return err
	}
	var outcome struct {
		State   string `json:"state"`
		Element string `json:"element"`
	}
	if err := CallFunctionOnNode(ctx, nodeID, focusJS, nil, &outcome); err != nil {
		return err
	}
	switch outcome.State {
	case "not_visible":
		return &ElementStateError{State: ElementNotVisible, Element: outcome.Element,
			Reason: "is not rendered (hidden by display:none or detached from the page)"}
	case "not_focusable":
		return &ElementStateError{State: ElementNotFocusable, Element: outcome.Element,
			Reason: "cannot take focus: give it a tabindex or focus a control inside it"}
	}
	return nil
}

const focusJS = `function() {
	var element = this.tagName.toLowerCase() + (this.id ? '#' + this.id : '');
	if (!this.isConnected || this.getClientRects().length === 0) {
		return {state: 'not_visible', element: element};
	}
	this.focus();
	if (this.ownerDocument.activeElement !== this) {
		return {state: 'not_focusable', element: element};
	}
	return {state: 'focused'};
}`

// ReadInputValue reads back the effective value of an input element, or the
// text content of a contenteditable one. For React
// controlled inputs it checks the fiber's memoizedProps.value (which reflects
// React state) rather than the DOM value, since the DOM value can be stale.
// Returns the effective value the framework considers current.
func ReadInputValue(ctx context.Context, nodeID int64) (string, error) {
	var value string
	err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		objectID, err := resolveNodeObjectID(ctx, nodeID)
		if err != nil {
			return err
		}
		js := `function() {
			var el = this;
			if (el.isContentEditable) {
				return el.textContent;
			}
			var fiberKey = Object.keys(el).find(function(k) {
				return k.startsWith('__reactFiber$') || k.startsWith('__reactInternalInstance$');
			});
			if (fiberKey) {
				var fiber = el[fiberKey];
				var props = fiber && fiber.memoizedProps;
				if (props && 'value' in props) {
					return props.value || "";
				}
			}
			return el.value || "";
		}`
		var callResult json.RawMessage
		if err := chromedp.FromContext(ctx).Target.Execute(ctx, "Runtime.callFunctionOn", map[string]any{
			"functionDeclaration": js,
			"objectId":            objectID,
			"returnByValue":       true,
		}, &callResult); err != nil {
			return err
		}
		var cr struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		if err := json.Unmarshal(callResult, &cr); err != nil {
			return err
		}
		value = cr.Result.Value
		return nil
	}))
	return value, err
}
