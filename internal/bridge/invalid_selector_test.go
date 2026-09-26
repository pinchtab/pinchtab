package bridge

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestResolvedObjectIDNamesAnUnparsableSelector(t *testing.T) {
	reply := json.RawMessage(`{"result":{"type":"object","subtype":"error","objectId":"x"},"exceptionDetails":{"text":"Uncaught","exception":{"className":"SyntaxError","description":"SyntaxError: Failed to execute 'querySelectorAll' on 'Element': 'li[' is not a valid selector.\n    at deepQueryAll"}}}`)
	_, err := resolvedObjectID(reply)
	if !errors.Is(err, ErrInvalidSelector) || err.Error() != "invalid selector: Failed to execute 'querySelectorAll' on 'Element': 'li[' is not a valid selector." {
		t.Fatalf("err = %v, want ErrInvalidSelector with the DOM message", err)
	}
}

func TestResolvedObjectIDKeepsOtherExceptionsAsFaultsAndNullAsAMiss(t *testing.T) {
	_, err := resolvedObjectID(json.RawMessage(`{"result":{},"exceptionDetails":{"text":"Uncaught","exception":{"className":"TypeError","description":"TypeError: boom"}}}`))
	if err == nil || errors.Is(err, ErrInvalidSelector) || errors.Is(err, ErrSelectorNoMatch) {
		t.Fatalf("thrown TypeError = %v, want a plain fault", err)
	}
	_, err = resolvedObjectID(json.RawMessage(`{"result":{"type":"object","subtype":"null"}}`))
	if !errors.Is(err, ErrSelectorNoMatch) {
		t.Fatalf("null result = %v, want ErrSelectorNoMatch", err)
	}
}
