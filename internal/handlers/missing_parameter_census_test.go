package handlers

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/srccensus"
)

func writesBareRequired400(call *ast.CallExpr) bool {
	fun, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || fun.Sel.Name != "Error" || len(call.Args) < 3 || !isBadRequestStatus(call.Args[1]) {
		return false
	}
	if pkg, ok := fun.X.(*ast.Ident); !ok || pkg.Name != "httpx" {
		return false
	}
	bare := false
	ast.Inspect(call.Args[2], func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.HasSuffix(strings.Trim(lit.Value, "`\""), "required") {
			bare = true
		}
		return true
	})
	return bare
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
	probe, err := parser.ParseFile(token.NewFileSet(), "probe.go", `package p
func f() { httpx.Error(w, 400, fmt.Errorf("url required")) }`, 0)
	if err != nil {
		t.Fatal(err)
	}
	var probed bool
	ast.Inspect(probe, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && writesBareRequired400(call) {
			probed = true
		}
		return true
	})
	if !probed {
		t.Fatal("the predicate does not recognise the shape it guards against")
	}

	srccensus.Load(t, ".", handlersSourceFileFloor).Calls(t, "httpx.Error")
	var offenders []string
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
			if ok && writesBareRequired400(call) {
				offenders = append(offenders, source.Name)
			}
			return true
		})
	}
	if len(offenders) > 0 {
		t.Fatalf("bare 'X required' 400 outside missing_parameter.go; answer through respondMissingParameter: %v", offenders)
	}
}
