package bridge

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	bridgecdpops "github.com/pinchtab/pinchtab/internal/bridge/cdpops"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

func TestElementStateFailuresAreTypedWithoutCDPText(t *testing.T) {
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

	page := `<!doctype html><input id="q"><input id="dis" disabled value="x"><div style="display:none"><button id="hb">Hidden</button></div>`
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(page)))); err != nil {
		t.Fatal(err)
	}

	b := &Bridge{}
	tests := []struct {
		name   string
		action func() (map[string]any, error)
		want   bridgecdpops.ElementState
	}{
		{"check a text input", func() (map[string]any, error) {
			return b.actionCheck(ctx, ActionRequest{Kind: "check", Selector: "#q"})
		}, bridgecdpops.ElementNotCheckable},
		{"fill a disabled input", func() (map[string]any, error) {
			return b.actionFill(ctx, ActionRequest{Kind: "fill", Selector: "#dis", Text: "new"})
		}, bridgecdpops.ElementNotEditable},
		{"click a hidden button", func() (map[string]any, error) {
			return b.actionClick(ctx, ActionRequest{Kind: "click", Selector: "#hb"})
		}, bridgecdpops.ElementNotVisible},
		{"hover a hidden button", func() (map[string]any, error) {
			return b.actionHover(ctx, ActionRequest{Kind: "hover", Selector: "#hb"})
		}, bridgecdpops.ElementNotVisible},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.action()
			var stateErr *bridgecdpops.ElementStateError
			if !errors.As(err, &stateErr) || stateErr.State != tt.want {
				t.Fatalf("error = %v, want element state %s", err, tt.want)
			}
			if strings.Contains(err.Error(), "-32000") {
				t.Errorf("error %q carries raw CDP text", err)
			}
		})
	}
}
