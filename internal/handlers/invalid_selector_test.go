package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
)

const malformedCSS = "li["

func TestCountAnswersInvalidSelectorWhenThePageCannotParseIt(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	h.evalRuntime = func(ctx context.Context, expression string, out any, opts bridge.EvalOpts) error {
		if !strings.Contains(expression, "catch(e)") {
			t.Fatalf("count expression must catch the DOM SyntaxError, got %s", expression)
		}
		return json.Unmarshal([]byte(`{"invalid":"'li[' is not a valid selector."}`), out)
	}
	rec := httptest.NewRecorder()
	h.HandleCount(rec, httptest.NewRequest(http.MethodGet, "/count?selector=li%5B", nil))
	var body elementStateFailureBody
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusBadRequest || body.Code != "invalid_selector" || !strings.Contains(body.Error, "li[") {
		t.Fatalf("count = %d %s, want 400 invalid_selector naming the selector", rec.Code, rec.Body.String())
	}
}

func TestInvalidSelectorAnswers400OnReadAndActionPathsAndAMissStays404(t *testing.T) {
	h := newElementStateHandlers(t)

	rec := httptest.NewRecorder()
	h.HandleHTML(rec, httptest.NewRequest(http.MethodGet, "/html?tabId=tab-state&selector=li%5B", nil))
	var body elementStateFailureBody
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusBadRequest || body.Code != "invalid_selector" || !strings.Contains(body.Error, malformedCSS) {
		t.Fatalf("html = %d %s, want 400 invalid_selector naming the selector", rec.Code, rec.Body.String())
	}

	status, failure := postElementStateAction(t, h, `{"tabId":"tab-state","kind":"click","selector":"li["}`)
	if status != http.StatusBadRequest || failure.Code != "invalid_selector" || !strings.Contains(failure.Error, malformedCSS) {
		t.Fatalf("action = %d %+v, want 400 invalid_selector naming the selector", status, failure)
	}

	status, failure = postElementStateAction(t, h, `{"tabId":"tab-state","kind":"click","selector":"xpath:li["}`)
	if status != http.StatusBadRequest || failure.Code != "invalid_selector" {
		t.Fatalf("xpath action = %d %+v, want 400 invalid_selector", status, failure)
	}

	rec = httptest.NewRecorder()
	h.HandleHTML(rec, httptest.NewRequest(http.MethodGet, "/html?tabId=tab-state&selector=%23missing", nil))
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusNotFound || body.Code != "element_not_found" {
		t.Fatalf("miss = %d %s, want 404 element_not_found", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.HandleCount(rec, httptest.NewRequest(http.MethodGet, "/count?tabId=tab-state&selector=li%5B", nil))
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusBadRequest || body.Code != "invalid_selector" {
		t.Fatalf("count = %d %s, want 400 invalid_selector", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.HandleCount(rec, httptest.NewRequest(http.MethodGet, "/count?tabId=tab-state&selector=%23missing", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"count":0`) {
		t.Fatalf("count miss = %d %s, want 200 count 0", rec.Code, rec.Body.String())
	}
}
