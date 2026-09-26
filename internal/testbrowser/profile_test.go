package testbrowser

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/srccensus"
)

// The property the fix delivers, proven deterministically rather than sampled by
// re-running a suite: a browser profile whose removal FAILS must not fail the test.
// The subtest's own recorder stands in for a real Chrome still flushing its cache.
//
// How a removal is made to fail is per-platform, so makeRemovalFail owns it: unix
// clears the parent's write bit, Windows holds a handle open inside the profile.
// Both produce the class of error RemoveAll reports mid-flush.
func TestProfileDirCleanupToleratesAFailedRemoval(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "profile")
	if err := os.MkdirAll(filepath.Join(dir, "Default", "Cache", "Cache_Data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Default", "Cache", "Cache_Data", "index"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeRemovalFail(t, parent, dir)

	recorder := &cleanupRecorder{TB: t}
	removeProfileDir(recorder, dir)

	if recorder.failed {
		t.Fatalf("a failed profile removal failed the test; that is the flake this helper exists to remove")
	}
	if !recorder.logged {
		t.Error("a failed profile removal was silent; the leak must be visible in the test log")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the unremovable dir vanished, so this test did not exercise a failed removal: %v", err)
	}
}

func TestProfileDirRemovesTheDirectoryOnTheHappyPath(t *testing.T) {
	var dir string
	t.Run("inner", func(inner *testing.T) {
		dir = ProfileDir(inner)
		if err := os.WriteFile(filepath.Join(dir, "SingletonLock"), []byte("x"), 0o644); err != nil {
			inner.Fatal(err)
		}
	})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("profile dir %s survived the test that created it (%v); the tolerance is for a racing browser, not a licence to leak", dir, err)
	}
}

// cleanupRecorder captures what removeProfileDir did to the test instead of doing it,
// so "does not fail" is an assertion rather than the absence of one.
type cleanupRecorder struct {
	testing.TB
	failed bool
	logged bool
}

func (r *cleanupRecorder) Helper()               {}
func (r *cleanupRecorder) Logf(string, ...any)   { r.logged = true }
func (r *cleanupRecorder) Errorf(string, ...any) { r.failed = true }
func (r *cleanupRecorder) Fatalf(string, ...any) { r.failed = true }
func (r *cleanupRecorder) Error(...any)          { r.failed = true }
func (r *cleanupRecorder) Fatal(...any)          { r.failed = true }
func (r *cleanupRecorder) Cleanup(f func())      { f() }

// t.TempDir asserts its own RemoveAll succeeded, and a browser still flushing its
// cache makes that fail on an unrelated card's gate; ContextWith is the one launcher
// that pairs a ProfileDir with the teardown that tolerates it. The rule is checked
// over every test file in the module because the next browser test is as likely to
// be written in a package that has none today.
func TestBrowserTestsLaunchOnlyThroughTestbrowser(t *testing.T) {
	for _, file := range srccensus.TestTree(t, "../..", moduleTestFileFloor) {
		if strings.Contains(filepath.ToSlash(file.Path), "/internal/testbrowser/") {
			continue
		}
		for _, at := range directLaunchSites(t, file.Path, file.Text) {
			t.Errorf("%s launches a browser directly at %s; call testbrowser.Context or testbrowser.ContextWith", file.Name, at)
		}
	}
}

func TestTheLaunchCensusSeesBothDirectSpellings(t *testing.T) {
	src := "package p\n\nfunc f(t *testing.T) {\n\talloc, _ := chromedp.NewExecAllocator(context.Background(), chromedp.UserDataDir(t.TempDir()))\n\t_ = alloc\n}\n"
	if got := directLaunchSites(t, "probe_test.go", src); len(got) != 2 {
		t.Fatalf("found %d direct launch sites in the planted probe, want NewExecAllocator and UserDataDir: %v", len(got), got)
	}
}

func directLaunchSites(t *testing.T, path, src string) []string {
	t.Helper()
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		return nil
	}
	var sites []string
	ast.Inspect(parsed, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if isSelectorCall(call.Fun, "chromedp", "NewExecAllocator") || isSelectorCall(call.Fun, "chromedp", "UserDataDir") {
			sites = append(sites, fset.Position(call.Pos()).String())
		}
		return true
	})
	return sites
}

// Set well under the real count so ordinary deletion does not trip it; it catches a
// walk that stopped seeing files at all.
const moduleTestFileFloor = 200

func isSelectorCall(fun ast.Expr, pkg, name string) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	return ok && ident.Name == pkg
}
