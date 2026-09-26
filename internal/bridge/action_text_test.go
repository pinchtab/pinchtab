package bridge

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"
	bridgecdpops "github.com/pinchtab/pinchtab/internal/bridge/cdpops"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

const typeFixturePage = `<!doctype html>
<input id="q" value="start">
<div id="ed" contenteditable="true">old</div>
<input id="em" type="email" value="a@b.c">`

func newTypeFixture(t *testing.T) context.Context {
	t.Helper()
	ctx, cancelTimeout := context.WithTimeout(testbrowser.Context(t), 60*time.Second)
	t.Cleanup(cancelTimeout)
	loadTypeFixture(t, ctx)
	return ctx
}

func loadTypeFixture(t *testing.T, ctx context.Context) {
	t.Helper()
	url := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(typeFixturePage))
	if err := chromedp.Run(ctx, chromedp.Navigate(url)); err != nil {
		t.Fatal(err)
	}
}

func inputValue(t *testing.T, ctx context.Context, selector string) string {
	t.Helper()
	var v string
	if err := chromedp.Run(ctx, chromedp.Value(selector, &v, chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
	return v
}

func editorText(t *testing.T, ctx context.Context, selector string) string {
	t.Helper()
	var v string
	if err := chromedp.Run(ctx, chromedp.Text(selector, &v, chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTypeAppendsToExistingTextOnEveryTargetingPath(t *testing.T) {
	ctx := newTypeFixture(t)
	yes := true
	for _, tc := range []struct {
		name string
		req  func(t *testing.T) ActionRequest
	}{
		{"selector", func(*testing.T) ActionRequest { return ActionRequest{Kind: "type", Selector: "#q", Text: "X"} }},
		{"ref", func(t *testing.T) ActionRequest {
			node, err := firstNodeBySelector(ctx, "#q")
			if err != nil {
				t.Fatal(err)
			}
			return ActionRequest{Kind: "type", NodeID: int64(node.BackendNodeID), Text: "X"}
		}},
		{"humanized", func(*testing.T) ActionRequest {
			return ActionRequest{Kind: "type", Selector: "#q", Text: "X", Humanize: &yes, Fast: true}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loadTypeFixture(t, ctx)
			if _, err := (&Bridge{}).actionType(ctx, tc.req(t)); err != nil {
				t.Fatalf("actionType: %v", err)
			}
			if got := inputValue(t, ctx, "#q"); got != "startX" {
				t.Fatalf("value = %q, want startX", got)
			}
		})
	}
}

func TestTypeAppendsToContentEditable(t *testing.T) {
	ctx := newTypeFixture(t)
	if _, err := (&Bridge{}).actionType(ctx, ActionRequest{Kind: "type", Selector: "#ed", Text: " more"}); err != nil {
		t.Fatalf("actionType: %v", err)
	}
	if got := editorText(t, ctx, "#ed"); got != "old more" {
		t.Fatalf("editor text = %q, want %q", got, "old more")
	}
}

func TestTypeKeepsTheCaretOfAnAlreadyFocusedField(t *testing.T) {
	ctx := newTypeFixture(t)
	if err := chromedp.Run(ctx, chromedp.Focus("#q", chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
	if err := DispatchNamedKey(ctx, "Home", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Bridge{}).actionType(ctx, ActionRequest{Kind: "type", Selector: "#q", Text: "Y"}); err != nil {
		t.Fatalf("actionType: %v", err)
	}
	if got := inputValue(t, ctx, "#q"); got != "Ystart" {
		t.Fatalf("value = %q, want Ystart", got)
	}
}

func TestTypeAppendsToAnEmailInput(t *testing.T) {
	ctx := newTypeFixture(t)
	if _, err := (&Bridge{}).actionType(ctx, ActionRequest{Kind: "type", Selector: "#em", Text: "X"}); err != nil {
		t.Fatalf("actionType: %v", err)
	}
	if got := inputValue(t, ctx, "#em"); got != "a@b.cX" {
		t.Fatalf("value = %q, want a@b.cX", got)
	}
}

func TestTypeRefusesATargetThatCannotTakeFocus(t *testing.T) {
	ctx := newTypeFixture(t)
	page := `<!doctype html><input id="a" value="first" autofocus><div id="w">wrapper</div>`
	for _, tc := range []struct {
		name string
		req  func(t *testing.T) ActionRequest
	}{
		{"selector", func(*testing.T) ActionRequest { return ActionRequest{Kind: "type", Selector: "#w", Text: "ZQ"} }},
		{"ref", func(t *testing.T) ActionRequest {
			node, err := firstNodeBySelector(ctx, "#w")
			if err != nil {
				t.Fatal(err)
			}
			return ActionRequest{Kind: "type", NodeID: int64(node.BackendNodeID), Text: "ZQ"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := chromedp.Run(ctx,
				chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(page))),
				chromedp.Focus("#a", chromedp.ByQuery),
			); err != nil {
				t.Fatal(err)
			}
			_, err := (&Bridge{}).actionType(ctx, tc.req(t))
			var stateErr *bridgecdpops.ElementStateError
			if !errors.As(err, &stateErr) || stateErr.State != bridgecdpops.ElementNotFocusable {
				t.Fatalf("actionType(div) = %v, want not_focusable", err)
			}
			if got := inputValue(t, ctx, "#a"); got != "first" {
				t.Fatalf("focused field = %q, want it untouched", got)
			}
		})
	}
}

func TestTypeIntoARemovedNodeIsRefusedAsDetached(t *testing.T) {
	for name, humanize := range map[string]bool{"direct": false, "humanized": true} {
		t.Run(name, func(t *testing.T) {
			ctx := newTypeFixture(t)
			node, err := firstNodeBySelector(ctx, "#q")
			if err != nil {
				t.Fatal(err)
			}
			if err := chromedp.Run(ctx, chromedp.Evaluate(`window.kept = document.getElementById('q'); window.kept.remove()`, nil)); err != nil {
				t.Fatal(err)
			}

			_, err = (&Bridge{}).actionType(ctx, ActionRequest{Kind: "type", NodeID: int64(node.BackendNodeID), Text: "lost", Humanize: &humanize})

			if !errors.Is(err, bridgecdpops.ErrNodeDetached) {
				t.Fatalf("actionType(removed input) = %v, want ErrNodeDetached", err)
			}
			var kept string
			if err := chromedp.Run(ctx, chromedp.Evaluate(`window.kept.value`, &kept)); err != nil {
				t.Fatal(err)
			}
			if kept != "start" {
				t.Fatalf("removed input holds %q, want it untouched", kept)
			}
		})
	}
}

func TestTypeReachesAnInputInsideAShadowRoot(t *testing.T) {
	ctx := newTypeFixture(t)
	page := `<!doctype html><x-field></x-field><script>
customElements.define('x-field', class extends HTMLElement {
	constructor() { super(); this.attachShadow({mode: 'open'}).innerHTML = '<input value="start">'; }
});
</script>`
	const inner = `document.querySelector('x-field').shadowRoot.querySelector('input')`
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(page)))); err != nil {
		t.Fatal(err)
	}
	var nodes []*cdp.Node
	if err := chromedp.Run(ctx, chromedp.Nodes(inner, &nodes, chromedp.ByJSPath)); err != nil || len(nodes) == 0 {
		t.Fatalf("resolve shadow input: %v", err)
	}
	req := ActionRequest{Kind: "type", NodeID: int64(nodes[0].BackendNodeID)}
	shadowValue := func() string {
		var v string
		if err := chromedp.Run(ctx, chromedp.Evaluate(inner+`.value`, &v)); err != nil {
			t.Fatal(err)
		}
		return v
	}

	req.Text = "X"
	if _, err := (&Bridge{}).actionType(ctx, req); err != nil {
		t.Fatalf("actionType: %v", err)
	}
	if got := shadowValue(); got != "startX" {
		t.Fatalf("value = %q, want startX", got)
	}

	if err := DispatchNamedKey(ctx, "Home", 0); err != nil {
		t.Fatal(err)
	}
	req.Text = "Y"
	if _, err := (&Bridge{}).actionType(ctx, req); err != nil {
		t.Fatalf("actionType on the focused shadow input: %v", err)
	}
	if got := shadowValue(); got != "YstartX" {
		t.Fatalf("value = %q, want the caret the agent placed kept (YstartX)", got)
	}
}
