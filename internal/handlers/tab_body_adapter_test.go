package handlers

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/httpx"
	"github.com/pinchtab/pinchtab/internal/srccensus"
)

// captureRoot returns an http.HandlerFunc that decodes the JSON body it
// receives into got and records its Content-Type header.
func captureRoot(t *testing.T, got *map[string]any, contentType *string) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		*contentType = r.Header.Get("Content-Type")
		body := map[string]any{}
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&body); err != nil && err != io.EOF {
			t.Fatalf("root handler failed to decode forwarded body: %v", err)
		}
		*got = body
		w.WriteHeader(http.StatusOK)
	}
}

func TestWithPathTabIDBody_InjectsPathID(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	var got map[string]any
	var contentType string

	req := httptest.NewRequest("POST", "/tabs/tab_abc/action", strings.NewReader(`{"ref":"e5"}`))
	req.SetPathValue("id", "tab_abc")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	h.withPathTabIDBody(w, req, captureRoot(t, &got, &contentType))

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got["tabId"] != "tab_abc" {
		t.Fatalf("expected forwarded tabId = tab_abc, got %v", got["tabId"])
	}
	if got["ref"] != "e5" {
		t.Fatalf("expected forwarded ref preserved as e5, got %v", got["ref"])
	}
	if contentType != "application/json" {
		t.Fatalf("expected forwarded Content-Type application/json, got %q", contentType)
	}
}

func TestWithPathTabIDBody_EmptyBodyTolerated(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	var got map[string]any
	var contentType string

	// nil body -> EOF on decode; must be tolerated and still inject tabId.
	req := httptest.NewRequest("POST", "/tabs/tab_abc/action", nil)
	req.SetPathValue("id", "tab_abc")
	w := httptest.NewRecorder()

	h.withPathTabIDBody(w, req, captureRoot(t, &got, &contentType))

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for empty body, got %d: %s", w.Code, w.Body.String())
	}
	if got["tabId"] != "tab_abc" {
		t.Fatalf("expected injected tabId = tab_abc on empty body, got %v", got["tabId"])
	}
}

func TestWithPathTabIDBody_MatchingBodyTabID(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	var got map[string]any
	var contentType string

	req := httptest.NewRequest("POST", "/tabs/tab_abc/action", strings.NewReader(`{"tabId":"tab_abc"}`))
	req.SetPathValue("id", "tab_abc")
	w := httptest.NewRecorder()

	h.withPathTabIDBody(w, req, captureRoot(t, &got, &contentType))

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for matching tabId, got %d: %s", w.Code, w.Body.String())
	}
	if got["tabId"] != "tab_abc" {
		t.Fatalf("expected forwarded tabId = tab_abc, got %v", got["tabId"])
	}
}

func TestWithPathTabIDBody_MissingPathID(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	called := false
	root := func(w http.ResponseWriter, r *http.Request) { called = true }

	// No SetPathValue("id", ...) -> path id empty -> must 400 without calling root.
	req := httptest.NewRequest("POST", "/tabs//action", strings.NewReader(`{"ref":"e5"}`))
	w := httptest.NewRecorder()

	h.withPathTabIDBody(w, req, root)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing path id, got %d: %s", w.Code, w.Body.String())
	}
	if called {
		t.Fatal("root handler should not be called when path id is missing")
	}
}

func TestWithPathTabIDBody_MismatchedBodyTabID(t *testing.T) {
	h := New(&mockBridge{}, &config.RuntimeConfig{}, nil, nil, nil)
	called := false
	root := func(w http.ResponseWriter, r *http.Request) { called = true }

	req := httptest.NewRequest("POST", "/tabs/tab_abc/action", strings.NewReader(`{"tabId":"tab_other"}`))
	req.SetPathValue("id", "tab_abc")
	w := httptest.NewRecorder()

	h.withPathTabIDBody(w, req, root)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for mismatched tabId, got %d: %s", w.Code, w.Body.String())
	}
	if called {
		t.Fatal("root handler should not be called when body tabId mismatches path id")
	}
}

func TestDecodeJSONBodyAnswersAnOversizedBodyWith413(t *testing.T) {
	oversized := `{"pad":"` + strings.Repeat("x", httpx.DefaultMaxJSONBodyBytes) + `"}`
	for body, want := range map[string]int{oversized: http.StatusRequestEntityTooLarge, `{"pad":`: http.StatusBadRequest} {
		w := httptest.NewRecorder()
		if _, ok := decodeJSONBody[map[string]any](w, httptest.NewRequest("POST", "/action", strings.NewReader(body))); ok {
			t.Fatalf("body of %d bytes decoded", len(body))
		}
		if w.Code != want {
			t.Errorf("body of %d bytes answered %d, want %d", len(body), w.Code, want)
		}
	}
}

func answersADecodeFailureWithALiteral400(call *ast.CallExpr) bool {
	if len(call.Args) < 3 || !isBadRequestStatus(call.Args[1]) {
		return false
	}
	found := false
	for _, arg := range call.Args[2:] {
		ast.Inspect(arg, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING &&
				(strings.Contains(lit.Value, "decode: %") || strings.Contains(lit.Value, "invalid JSON body: %")) {
				found = true
			}
			return true
		})
	}
	return found
}

func TestNoHandlerAnswersADecodeFailureWithALiteral400(t *testing.T) {
	for _, probe := range []string{
		`httpx.Error(w, 400, fmt.Errorf("decode: %w", err))`,
		`httpx.Error(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))`,
		`httpx.ErrorCode(w, 400, "bad_request", fmt.Sprintf("decode: %v", err), false, nil)`,
	} {
		call, err := parser.ParseExpr(probe)
		if err != nil {
			t.Fatal(err)
		}
		if !answersADecodeFailureWithALiteral400(call.(*ast.CallExpr)) {
			t.Fatalf("the census does not recognise %s", probe)
		}
	}

	var offenders []string
	for _, source := range srccensus.Tree(t, ".", handlersSourceFileFloor) {
		file, err := parser.ParseFile(token.NewFileSet(), source.Name, source.Text, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && answersADecodeFailureWithALiteral400(call) {
				offenders = append(offenders, source.Name)
			}
			return true
		})
	}
	if len(offenders) > 0 {
		t.Fatalf("decode failure answered with a literal 400; take the status from httpx.StatusForJSONDecodeError: %v", offenders)
	}
}

func decodesAnUncappedRequestBody(fn *ast.FuncDecl) bool {
	if fn.Body == nil {
		return false
	}
	rawBody, capped := false, false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.SelectorExpr:
			switch fun.Sel.Name {
			case "MaxBytesReader":
				capped = true
			case "NewDecoder":
				if len(call.Args) == 1 {
					if body, ok := call.Args[0].(*ast.SelectorExpr); ok && body.Sel.Name == "Body" {
						rawBody = true
					}
				}
			}
		}
		return true
	})
	return rawBody && !capped
}

func TestNoHandlerDecodesAnUncappedRequestBody(t *testing.T) {
	for probe, want := range map[string]bool{
		`package p; func f() { json.NewDecoder(r.Body).Decode(&req) }`:                                             true,
		`package p; func f() { r.Body = http.MaxBytesReader(w, r.Body, n); json.NewDecoder(r.Body).Decode(&req) }`: false,
		`package p; func f() { json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize)).Decode(&req) }`:        false,
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "probe.go", probe, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := decodesAnUncappedRequestBody(file.Decls[0].(*ast.FuncDecl)); got != want {
			t.Fatalf("the census answers %v for %s, want %v", got, probe, want)
		}
	}

	var offenders []string
	for _, source := range srccensus.Tree(t, ".", handlersSourceFileFloor) {
		file, err := parser.ParseFile(token.NewFileSet(), source.Name, source.Text, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && decodesAnUncappedRequestBody(fn) {
				offenders = append(offenders, source.Name+":"+fn.Name.Name)
			}
		}
	}
	if len(offenders) > 0 {
		t.Fatalf("a request body decoded without http.MaxBytesReader is uncapped; use decodeJSONBody: %v", offenders)
	}
}
