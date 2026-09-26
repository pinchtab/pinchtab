package cdpops

import (
	"errors"
	"testing"

	"github.com/chromedp/chromedp"
)

func TestScrollIntoViewOfAGoneNodeIsDetached(t *testing.T) {
	ctx := fillFixtureTab(t)
	for name, nodeID := range map[string]int64{
		"removed":         removeFixtureNode(t, ctx, "#in"),
		"unknown backend": 1 << 30,
	} {
		t.Run(name, func(t *testing.T) {
			err := ScrollIntoViewIfNeeded(ctx, nodeID)
			if !errors.Is(err, ErrNodeDetached) {
				t.Fatalf("scroll into view of a %s node = %v, want ErrNodeDetached", name, err)
			}
			var stateErr *ElementStateError
			if !errors.As(RefuseReplacedDocument(err), &stateErr) || stateErr.State != ElementReplaced {
				t.Fatalf("refusal of %v is not element_replaced", err)
			}
		})
	}
}

func TestScrollIntoViewOfAHiddenNodeStaysNotVisible(t *testing.T) {
	ctx := fillFixtureTab(t)
	nodeID := fixtureNodeID(t, ctx, "#in")
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('#in').style.display='none'`, nil)); err != nil {
		t.Fatal(err)
	}

	err := ScrollIntoViewIfNeeded(ctx, nodeID)
	var stateErr *ElementStateError
	if !errors.As(err, &stateErr) || stateErr.State != ElementNotVisible || errors.Is(err, ErrNodeDetached) {
		t.Fatalf("scroll into view of a display:none node = %v, want not_visible", err)
	}
}
