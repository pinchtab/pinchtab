package elementstate

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestStatesListsEveryDeclaredConstant(t *testing.T) {
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, "elementstate.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok || len(value.Values) != 1 {
				continue
			}
			if ident, ok := value.Type.(*ast.Ident); !ok || ident.Name != "State" {
				continue
			}
			if lit, ok := value.Values[0].(*ast.BasicLit); ok {
				declared[strings.Trim(lit.Value, `"`)] = true
			}
		}
	}
	if len(declared) == 0 {
		t.Fatal("found no State constants; the census matched nothing")
	}
	listed := map[string]bool{}
	for _, state := range States() {
		listed[string(state)] = true
	}
	if !reflect.DeepEqual(declared, listed) {
		t.Fatalf("States() = %v, want every declared constant %v", listed, declared)
	}
	if !IsState("not_focusable") || IsState("element_not_found") {
		t.Fatal("IsState must answer for element states only")
	}
}

func TestStatesAreDocumentedWithTheirRemedy(t *testing.T) {
	const wholeFile = ""
	const exitThreeRow = "| 3 |"
	references := []struct{ path, scope, entry string }{
		{"../../docs/endpoints.md", wholeFile, "| `%s` |"},
		{"../../skills/pinchtab/references/api.md", wholeFile, "  - `%s`"},
		{"../../docs/commands.md", exitThreeRow, "`%s`"},
		{"../../skills/pinchtab/references/commands.md", exitThreeRow, "`%s`"},
		{"../../plugins/grok/skills/pinchtab/references/commands.md", exitThreeRow, "`%s`"},
	}
	for _, ref := range references {
		content, err := os.ReadFile(ref.path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(content)
		if ref.scope != wholeFile {
			text = lineStartingWith(text, ref.scope)
			if text == "" {
				t.Fatalf("%s has no line starting %q", ref.path, ref.scope)
			}
		}
		for _, state := range States() {
			if !strings.Contains(text, fmt.Sprintf(ref.entry, state)) {
				t.Errorf("%s has no entry %q for element state %s", ref.path, fmt.Sprintf(ref.entry, state), state)
			}
		}
	}
}

func lineStartingWith(text, prefix string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}

func TestReflectedInputTypeReadsLikeABrowser(t *testing.T) {
	for attribute, want := range map[string]string{
		"": "text", "bogus": "text", "EMAIL": "email", " Checkbox ": "checkbox", "file": "file",
	} {
		if got := ReflectedInputType(attribute); got != want {
			t.Errorf("ReflectedInputType(%q) = %q, want %q", attribute, got, want)
		}
	}
}
