// Package elementstate names why an element cannot take a requested action. Its
// values are the error codes the HTTP layer reports, shared by every browser
// backend so a refusal reads the same whichever one answered.
package elementstate

import (
	"fmt"
	"slices"
)

type State string

const (
	NotCheckable   State = "not_checkable"
	NotUncheckable State = "not_uncheckable"
	NotFillable    State = "not_fillable"
	NotEditable    State = "not_editable"
	NotVisible     State = "not_visible"
	NotFocusable   State = "not_focusable"
	NotSelect      State = "not_a_select"
	Replaced       State = "element_replaced"
)

func States() []State {
	return []State{
		NotCheckable,
		NotUncheckable,
		NotFillable,
		NotEditable,
		NotVisible,
		NotFocusable,
		NotSelect,
		Replaced,
	}
}

func IsState(code string) bool {
	return slices.Contains(States(), State(code))
}

// Error reports an element that cannot take an action because of what it is or
// the state it is in, as opposed to a browser or server fault.
type Error struct {
	State   State
	Element string
	Reason  string
}

func (e *Error) Error() string {
	if e.Element == "" {
		return e.Reason
	}
	return fmt.Sprintf("<%s> %s", e.Element, e.Reason)
}

var TextLikeInputTypes = []string{"text", "search", "email", "url", "tel", "password", "number", "date", "time", "datetime-local", "month", "week"}

func IsTextLikeInputType(inputType string) bool {
	return slices.Contains(TextLikeInputTypes, inputType)
}

func RefuseFill(element, inputType string) *Error {
	return &Error{State: NotFillable, Element: element, Reason: notFillableReason(inputType)}
}

func notFillableReason(inputType string) string {
	switch inputType {
	case "":
		return "is not fillable: use a text-like input, textarea, select or contenteditable element"
	case "checkbox", "radio":
		return fmt.Sprintf("is a %s input: use check or uncheck, not fill", inputType)
	}
	return fmt.Sprintf("is a %s input, which holds no text: use a text-like input, textarea, select or contenteditable element", inputType)
}
