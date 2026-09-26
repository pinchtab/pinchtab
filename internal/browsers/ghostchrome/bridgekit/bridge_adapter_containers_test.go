package bridgekit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/browsers/ghostchrome/staticfetch"
)

const dialogAndBodyButtonHTML = `<html><body>
<p>Projects</p>
<button>OK</button>
<div role="dialog" aria-label="Delete project">
<p>Are you sure? This cannot be undone once the project is gone.</p>
<button>OK</button>
</div>
</body></html>`

func TestStaticSnapshotKeepsTheDialogAboveItsButtonUnderABudget(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(dialogAndBodyButtonHTML))
	}))
	defer ts.Close()
	lite := staticfetch.NewBrowser()
	defer func() { _ = lite.Close() }()
	adapter := newTestAdapter(t, lite, &mockChromeBridge{})
	if _, err := lite.Navigate(context.Background(), ts.URL); err != nil {
		t.Fatal(err)
	}

	result, err := adapter.Snapshot(context.Background(), "", "all", bridge.ContentParams{})
	if err != nil {
		t.Fatal(err)
	}
	body, dialog := result.Nodes[0], nodeWith(t, result.Nodes, "dialog")
	buttons := nodesWith(result.Nodes, "button")
	if len(buttons) != 2 {
		t.Fatalf("want the body OK and the dialog OK, got %+v", buttons)
	}
	bodyOK, dialogOK := buttons[0], buttons[1]
	enough := []bridge.A11yNode{body, bodyOK, dialog, dialogOK}
	budget := len(bridge.FormatSnapshotText(enough)) / 4

	kept, truncated := bridge.TruncateToTokens(result.Nodes, budget, "text")
	if !truncated {
		t.Fatalf("budget %d did not constrain the page; the test proves nothing", budget)
	}
	lines := strings.Split(strings.TrimRight(bridge.FormatSnapshotText(kept), "\n"), "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), dialogOK.Ref+" ") {
			if i == 0 || !strings.HasPrefix(strings.TrimSpace(lines[i-1]), dialog.Ref+" ") {
				t.Fatalf("the dialog's OK is not directly under its dialog:\n%s", strings.Join(lines, "\n"))
			}
			return
		}
	}
	t.Fatalf("the dialog's OK was dropped though it fits with its dialog:\n%s", strings.Join(lines, "\n"))
}

func nodesWith(nodes []bridge.A11yNode, role string) []bridge.A11yNode {
	var matched []bridge.A11yNode
	for _, n := range nodes {
		if n.Role == role {
			matched = append(matched, n)
		}
	}
	return matched
}

func nodeWith(t *testing.T, nodes []bridge.A11yNode, role string) bridge.A11yNode {
	t.Helper()
	matched := nodesWith(nodes, role)
	if len(matched) != 1 {
		t.Fatalf("want one %s node, got %+v", role, matched)
	}
	return matched[0]
}
