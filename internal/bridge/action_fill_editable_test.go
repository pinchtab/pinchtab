package bridge

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

func TestFillBySelectorReplacesContentEditableText(t *testing.T) {
	alloc, cancelAlloc := chromedp.NewExecAllocator(context.Background(), append(
		chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(testbrowser.Path(t)),
		chromedp.Flag("headless", true),
		chromedp.Flag("no-sandbox", true),
	)...)
	defer cancelAlloc()
	ctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	ctx, cancelTimeout := context.WithTimeout(ctx, 30*time.Second)
	defer cancelTimeout()

	page := `<!doctype html><div id="ed" contenteditable="true">old</div>`
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(page)))); err != nil {
		t.Fatal(err)
	}

	result, err := (&Bridge{}).actionFill(ctx, ActionRequest{Kind: "fill", Selector: "#ed", Text: "new"})
	if err != nil {
		t.Fatalf("actionFill: %v", err)
	}
	if warning, ok := result["warning"]; ok {
		t.Errorf("unexpected warning %q", warning)
	}
	var text string
	if err := chromedp.Run(ctx, chromedp.Text("#ed", &text, chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
	if text != "new" {
		t.Errorf("editor text = %q, want new", text)
	}
}
