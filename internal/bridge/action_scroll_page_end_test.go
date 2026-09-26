package bridge

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

const tallPageHTML = `<!doctype html><body style="margin:0"><div style="height:5000px">tall</div></body>`

func TestScrollToJumpsToEachPageEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(testbrowser.Context(t), 30*time.Second)
	t.Cleanup(cancel)
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(tallPageHTML)))); err != nil {
		t.Fatal(err)
	}
	b := &Bridge{}
	scrollY := func() float64 {
		var y float64
		if err := chromedp.Run(ctx, chromedp.Evaluate(`window.scrollY`, &y)); err != nil {
			t.Fatal(err)
		}
		return y
	}
	var maxY float64
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.scrollingElement.scrollHeight - window.innerHeight`, &maxY)); err != nil {
		t.Fatal(err)
	}

	if _, err := b.actionScroll(ctx, ActionRequest{Kind: ActionScroll, ScrollTo: "bottom"}); err != nil {
		t.Fatal(err)
	}
	if got := scrollY(); got != maxY {
		t.Errorf("after scrollTo bottom, scrollY = %v, want the page end %v", got, maxY)
	}
	if _, err := b.actionScroll(ctx, ActionRequest{Kind: ActionScroll, ScrollTo: "top"}); err != nil {
		t.Fatal(err)
	}
	if got := scrollY(); got != 0 {
		t.Errorf("after scrollTo top, scrollY = %v, want 0", got)
	}
}

func TestScrollToRefusesAnUnknownEndOrACompetingTarget(t *testing.T) {
	b := &Bridge{}
	for name, req := range map[string]ActionRequest{
		"unknown end": {ScrollTo: "middle"},
		"selector":    {ScrollTo: "top", Selector: "#feed"},
		"distance":    {ScrollTo: "bottom", ScrollY: 300, HasScroll: true},
		"coordinates": {ScrollTo: "bottom", HasXY: true},
	} {
		req.Kind = ActionScroll
		if _, err := b.actionScroll(context.Background(), req); !errors.Is(err, ErrInvalidActionRequest) {
			t.Errorf("%s: error = %v, want an invalid action request", name, err)
		}
	}
}
