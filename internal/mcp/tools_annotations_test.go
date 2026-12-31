package mcp

import "testing"

func TestEveryRegisteredToolHasAnAnnotationClass(t *testing.T) {
	registered := map[string]bool{}
	for _, tool := range allTools() {
		registered[tool.Name] = true
		if _, ok := toolClasses[tool.Name]; !ok {
			t.Errorf("%s has no entry in toolClasses, so it advertises the SDK's destructive default; classify it", tool.Name)
		}
	}
	for name := range toolClasses {
		if !registered[name] {
			t.Errorf("toolClasses classifies %s, which is not a registered tool", name)
		}
	}
}

func TestToolsListAdvertisesEachToolsClass(t *testing.T) {
	s := NewServer("http://localhost:9867", "")
	var ignored any
	handleWire(t, s.HandleMessage, initializeRequest("2025-06-18"), &ignored)
	var listed struct {
		Result struct {
			Tools []struct {
				Name        string
				Annotations struct {
					ReadOnlyHint    *bool
					DestructiveHint *bool
				}
			}
		}
	}
	handleWire(t, s.HandleMessage, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, &listed)

	want := map[string]struct{ readOnly, destructive bool }{
		"pinchtab_health":    {readOnly: true, destructive: false},
		"pinchtab_snapshot":  {readOnly: true, destructive: false},
		"pinchtab_navigate":  {readOnly: false, destructive: false},
		"pinchtab_click":     {readOnly: false, destructive: true},
		"pinchtab_close_tab": {readOnly: false, destructive: true},
		"pinchtab_wait":      {readOnly: false, destructive: true},
	}
	seen := 0
	for _, tool := range listed.Result.Tools {
		w, ok := want[tool.Name]
		if !ok {
			continue
		}
		seen++
		a := tool.Annotations
		if a.ReadOnlyHint == nil || a.DestructiveHint == nil || *a.ReadOnlyHint != w.readOnly || *a.DestructiveHint != w.destructive {
			t.Errorf("%s advertises readOnlyHint=%v destructiveHint=%v, want %v and %v", tool.Name, deref(a.ReadOnlyHint), deref(a.DestructiveHint), w.readOnly, w.destructive)
		}
	}
	if seen != len(want) {
		t.Fatalf("tools/list carried %d of the %d probed tools", seen, len(want))
	}
}

func deref(b *bool) any {
	if b == nil {
		return nil
	}
	return *b
}
