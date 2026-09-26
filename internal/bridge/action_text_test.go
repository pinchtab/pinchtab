package bridge

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

const typeFixturePage = `<!doctype html>
<input id="q" value="start">
<div id="ed" contenteditable="true">old</div>
<input id="em" type="email" value="a@b.c">`

func newTypeFixture(t *testing.T) context.Context {
	t.Helper()
	alloc, cancelAlloc := chromedp.NewExecAllocator(context.Background(), append(
		chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(testbrowser.Path(t)),
		chromedp.Flag("headless", true),
		chromedp.Flag("no-sandbox", true),
	)...)
	t.Cleanup(cancelAlloc)
	ctx, cancel := chromedp.NewContext(alloc)
	t.Cleanup(cancel)
	ctx, cancelTimeout := context.WithTimeout(ctx, 60*time.Second)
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
