package staticfetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWalkLinksEachNodeToItsNearestEmittedAncestor(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><button>OK</button><div role="dialog" aria-label="Delete project"><p>Sure?</p><button>OK</button></div></body></html>`))
	}))
	defer ts.Close()
	lite := NewBrowser()
	defer func() { _ = lite.Close() }()
	if _, err := lite.Navigate(context.Background(), ts.URL); err != nil {
		t.Fatal(err)
	}

	all := snapshotNodes(t, lite, "all")
	parentRole := map[string]string{"": ""}
	for _, n := range all {
		parentRole[n.Ref] = n.Role
	}
	want := []struct{ role, parentRole string }{
		{"generic", ""}, {"button", "generic"}, {"dialog", "generic"}, {"generic", "dialog"}, {"button", "dialog"},
	}
	if len(all) != len(want) {
		t.Fatalf("got %d nodes, want %d: %+v", len(all), len(want), all)
	}
	for i, w := range want {
		if all[i].Role != w.role || parentRole[all[i].Parent] != w.parentRole {
			t.Errorf("node %d = %s under %q, want %s under %q", i, all[i].Role, parentRole[all[i].Parent], w.role, w.parentRole)
		}
	}

	for _, n := range snapshotNodes(t, lite, "interactive") {
		if n.Parent != "" {
			t.Errorf("interactive filter linked %s to %q, a node it never emitted", n.Ref, n.Parent)
		}
	}
}
