package handlers

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/srccensus"
)

var serverConfigRequiredWordings = map[string]string{
	"state.go": "encryption key required",
}

func requiredWordingIn(call *ast.CallExpr) string {
	fun, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || fun.Sel.Name != "Error" || len(call.Args) < 3 || !isBadRequestStatus(call.Args[1]) {
		return ""
	}
	if pkg, ok := fun.X.(*ast.Ident); !ok || pkg.Name != "httpx" {
		return ""
	}
	message := ""
	ast.Inspect(call.Args[2], func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.Contains(strings.ToLower(lit.Value), "required") {
			message = strings.Trim(lit.Value, "`\"")
		}
		return true
	})
	return message
}

func isBadRequestStatus(arg ast.Expr) bool {
	switch v := arg.(type) {
	case *ast.BasicLit:
		return v.Value == "400"
	case *ast.SelectorExpr:
		return v.Sel.Name == "StatusBadRequest"
	}
	return false
}

func TestNoHandlerWritesABareRequired400(t *testing.T) {
	for _, message := range []string{
		"url required",
		"missing required field: url",
		"missing required field 'kind'",
		"url is required: pass a url",
		"URL Required",
	} {
		probe, err := parser.ParseFile(token.NewFileSet(), "probe.go", "package p\nfunc f() { httpx.Error(w, 400, fmt.Errorf("+strconv.Quote(message)+")) }", 0)
		if err != nil {
			t.Fatal(err)
		}
		var probed bool
		ast.Inspect(probe, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && requiredWordingIn(call) != "" {
				probed = true
			}
			return true
		})
		if !probed {
			t.Fatalf("the predicate does not recognise %q", message)
		}
	}

	srccensus.Load(t, ".", handlersSourceFileFloor).Calls(t, "httpx.Error")
	var offenders []string
	exemptionsSeen := map[string]bool{}
	for _, source := range srccensus.Tree(t, ".", handlersSourceFileFloor) {
		if source.Name == "missing_parameter.go" {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), source.Name, source.Text, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			message := requiredWordingIn(call)
			switch marker, exempt := serverConfigRequiredWordings[source.Name]; {
			case message == "":
			case exempt && strings.Contains(message, marker):
				exemptionsSeen[source.Name] = true
			default:
				offenders = append(offenders, source.Name+": "+message)
			}
			return true
		})
	}
	if len(offenders) > 0 {
		t.Fatalf("'required' 400 outside missing_parameter.go; answer through respondMissingParameter: %v", offenders)
	}
	for name, marker := range serverConfigRequiredWordings {
		if !exemptionsSeen[name] {
			t.Errorf("exemption %s %q no longer matches a 400; drop it", name, marker)
		}
	}
}
