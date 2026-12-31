package bridge

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/runtime"
)

func TestErrorLocationsAreOneBasedFromBothProducers(t *testing.T) {
	cases := map[string]struct {
		record func(tm *TabManager)
	}{
		"runtime exception at cdp 0:0": {func(tm *TabManager) {
			tm.recordRuntimeException("tab1", &runtime.EventExceptionThrown{ExceptionDetails: &runtime.ExceptionDetails{
				Text: "Uncaught", URL: "https://example.test/e.html", LineNumber: 0, ColumnNumber: 0,
			}}, "")
		}},
		"console-domain message at 1:1": {func(tm *TabManager) {
			tm.recordConsoleDomainMessage("tab1", consoleDomainMessage{
				Source: "javascript", Level: "error", Text: "Uncaught", URL: "https://example.test/e.html", Line: 1, Column: 1,
			})
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tm := &TabManager{logStore: NewConsoleLogStore(10)}
			tc.record(tm)

			errs := tm.logStore.GetErrorLogs("tab1", 0)
			if len(errs) != 1 || errs[0].Line != 1 || errs[0].Column != 1 {
				t.Fatalf("stored errors = %+v, want one entry at line 1 column 1", errs)
			}
		})
	}
}

func TestConsoleMessageRendersArgsLikeChrome(t *testing.T) {
	object := &runtime.RemoteObject{Type: "object", ClassName: "Object", Description: "Object", Preview: &runtime.ObjectPreview{
		Type: "object", Description: "Object", Properties: []*runtime.PropertyPreview{
			{Name: "a", Type: "number", Value: "1"},
			{Name: "b", Type: "object", Subtype: "array", Value: "Array(2)"},
			{Name: "s", Type: "string", Value: "x"},
		},
	}}
	array := &runtime.RemoteObject{Type: "object", Subtype: "array", ClassName: "Array", Description: "Array(2)", Preview: &runtime.ObjectPreview{
		Type: "object", Subtype: "array", Description: "Array(2)", Properties: []*runtime.PropertyPreview{
			{Name: "0", Type: "number", Value: "4"},
			{Name: "1", Type: "number", Value: "5"},
		},
	}}
	cases := []struct {
		name string
		args []*runtime.RemoteObject
		want string
	}{
		{"object and array from their previews", []*runtime.RemoteObject{
			{Type: "string", Value: []byte(`"hello"`)}, object, array,
			{Type: "object", Subtype: "null", Value: []byte(`null`)},
			{Type: "undefined"},
			{Type: "number", Value: []byte(`7`), Description: "7"},
		}, "hello {a: 1, b: Array(2), s: 'x'} [4, 5] null undefined 7"},
		{"escaped string is decoded", []*runtime.RemoteObject{{Type: "string", Value: []byte(`"a\nb \"q\""`)}}, "a\nb \"q\""},
		{"no preview falls back to the description", []*runtime.RemoteObject{{Type: "object", ClassName: "Object", Description: "Object"}}, "Object"},
		{"error keeps its description", []*runtime.RemoteObject{{Type: "object", Subtype: "error", Description: "Error: boom", Preview: &runtime.ObjectPreview{Type: "object", Subtype: "error", Description: "Error: boom"}}}, "Error: boom"},
		{"overflow is marked", []*runtime.RemoteObject{{Type: "object", Preview: &runtime.ObjectPreview{Type: "object", Overflow: true, Properties: []*runtime.PropertyPreview{{Name: "a", Type: "number", Value: "1"}}}}}, "{a: 1, …}"},
		{"unserializable number", []*runtime.RemoteObject{{Type: "number", UnserializableValue: "NaN", Description: "NaN"}}, "NaN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := consoleMessage(tc.args); got != tc.want {
				t.Fatalf("consoleMessage() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRuntimeExceptionMatchesTheStackText(t *testing.T) {
	tm := &TabManager{logStore: NewConsoleLogStore(10)}
	tm.recordRuntimeException("tab1", &runtime.EventExceptionThrown{ExceptionDetails: &runtime.ExceptionDetails{
		Text: "Uncaught", URL: "https://example.test/e.html", LineNumber: 0, ColumnNumber: 216,
		Exception: &runtime.RemoteObject{Description: "Error: boom later\n    at https://example.test/e.html:1:217"},
	}}, "")

	body, err := json.Marshal(tm.logStore.GetErrorLogs("tab1", 0)[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"line":1,"column":217`) {
		t.Fatalf("entry = %s, want line 1 column 217 as the stack shows", body)
	}
}

func TestRuntimeExceptionWithoutLocationOmitsLineAndColumn(t *testing.T) {
	tm := &TabManager{logStore: NewConsoleLogStore(10)}
	tm.recordRuntimeException("tab1", &runtime.EventExceptionThrown{ExceptionDetails: &runtime.ExceptionDetails{Text: "Uncaught"}}, "")

	body, err := json.Marshal(tm.logStore.GetErrorLogs("tab1", 0)[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `"line"`) || strings.Contains(string(body), `"column"`) {
		t.Fatalf("entry = %s, want no line or column for an exception with no script location", body)
	}
}

func TestUncaughtErrorMessageIsTheFirstLineAndStackKeepsTheRest(t *testing.T) {
	const stack = "Error: boom\n    at https://example.test/app.js:1:139\n    at https://example.test/app.js:9:3"
	for _, tc := range []struct {
		name      string
		details   *runtime.ExceptionDetails
		message   string
		wantStack string
	}{
		{"thrown Error", &runtime.ExceptionDetails{Text: "Uncaught", Exception: &runtime.RemoteObject{Type: "object", Subtype: "error", ClassName: "Error", Description: stack}},
			"Uncaught: Error: boom", stack},
		{"unhandled rejection", &runtime.ExceptionDetails{Text: "Uncaught (in promise)", Exception: &runtime.RemoteObject{Type: "object", Subtype: "error", ClassName: "Error", Description: stack}},
			"Uncaught (in promise): Error: boom", stack},
		{"thrown string", &runtime.ExceptionDetails{Text: "Uncaught", Exception: &runtime.RemoteObject{Type: "string", Value: []byte(`"str"`)}},
			"Uncaught: str", ""},
		{"rejected string", &runtime.ExceptionDetails{Text: "Uncaught (in promise)", Exception: &runtime.RemoteObject{Type: "string", Value: []byte(`"rejstr"`)}},
			"Uncaught (in promise): rejstr", ""},
		{"thrown object", &runtime.ExceptionDetails{Text: "Uncaught", Exception: &runtime.RemoteObject{Type: "object", ClassName: "Object", Description: "Object"}},
			"Uncaught: Object", "Object"},
		{"no exception object", &runtime.ExceptionDetails{Text: "Uncaught"}, "Uncaught", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tm := &TabManager{logStore: NewConsoleLogStore(10)}
			tm.recordRuntimeException("tab1", &runtime.EventExceptionThrown{ExceptionDetails: tc.details}, "")
			entry := tm.logStore.GetErrorLogs("tab1", 0)[0]
			if entry.Message != tc.message || entry.Stack != tc.wantStack {
				t.Fatalf("message = %q stack = %q, want %q and %q", entry.Message, entry.Stack, tc.message, tc.wantStack)
			}
		})
	}
}
