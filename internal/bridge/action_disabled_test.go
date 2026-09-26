package bridge

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	bridgecdpops "github.com/pinchtab/pinchtab/internal/bridge/cdpops"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

const disabledControlsHTML = `<!doctype html>
<select id="d" disabled><option value="x">X</option><option value="y">Y</option></select>
<button id="b" disabled onclick="window.clicked = true">Go</button>
<input id="c" type="checkbox" disabled>
<input id="on" type="checkbox" checked disabled>
<input id="i" disabled value="old">
<fieldset disabled><input id="fi" value="old"><input id="fc" type="checkbox"></fieldset>
<select id="ed"><option value="x">X</option><option value="y">Y</option></select>
<button id="eb" onclick="window.enabledClicked = true">Go</button>
<input id="ec" type="checkbox">`

func disabledControlsTab(t *testing.T) context.Context {
	t.Helper()
	alloc, cancelAlloc := chromedp.NewExecAllocator(context.Background(), append(
		chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(testbrowser.Path(t)),
		chromedp.UserDataDir(testbrowser.ProfileDir(t)),
		chromedp.Flag("headless", true),
		chromedp.Flag("no-sandbox", true),
	)...)
	ctx, cancel := chromedp.NewContext(alloc)
	ctx, cancelTimeout := context.WithTimeout(ctx, 30*time.Second)
	t.Cleanup(func() {
		cancelTimeout()
		cancel()
		cancelAlloc()
	})
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(disabledControlsHTML)))); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestEveryVerbRefusesADisabledControlUntouched(t *testing.T) {
	ctx := disabledControlsTab(t)
	b := &Bridge{}
	humanize := true
	tests := []struct {
		name    string
		element string
		action  func() (map[string]any, error)
	}{
		{"select", "select#d", func() (map[string]any, error) {
			return b.actionSelect(ctx, ActionRequest{Kind: "select", Selector: "#d", Value: "y"})
		}},
		{"click", "button#b", func() (map[string]any, error) {
			return b.actionClick(ctx, ActionRequest{Kind: "click", Selector: "#b"})
		}},
		{"humanized click", "button#b", func() (map[string]any, error) {
			return b.actionClick(ctx, ActionRequest{Kind: "click", Selector: "#b", Humanize: &humanize})
		}},
		{"click mode=dom", "button#b", func() (map[string]any, error) {
			return b.actionClick(ctx, ActionRequest{Kind: "click", Selector: "#b", Mode: "dom"})
		}},
		{"click mode=dispatch", "button#b", func() (map[string]any, error) {
			return b.actionClick(ctx, ActionRequest{Kind: "click", Selector: "#b", Mode: "dispatch"})
		}},
		{"click submit", "button#b", func() (map[string]any, error) {
			return b.actionClick(ctx, ActionRequest{Kind: "click", Selector: "#b", Submit: true})
		}},
		{"check", "input#c", func() (map[string]any, error) {
			return b.actionCheck(ctx, ActionRequest{Kind: "check", Selector: "#c"})
		}},
		{"uncheck", "input#on", func() (map[string]any, error) {
			return b.actionUncheck(ctx, ActionRequest{Kind: "uncheck", Selector: "#on"})
		}},
		{"fill", "input#i", func() (map[string]any, error) {
			return b.actionFill(ctx, ActionRequest{Kind: "fill", Selector: "#i", Text: "new"})
		}},
		{"focus", "input#i", func() (map[string]any, error) {
			return b.actionFocus(ctx, ActionRequest{Kind: "focus", Selector: "#i"})
		}},
		{"fill inside a disabled fieldset", "input#fi", func() (map[string]any, error) {
			return b.actionFill(ctx, ActionRequest{Kind: "fill", Selector: "#fi", Text: "new"})
		}},
		{"check inside a disabled fieldset", "input#fc", func() (map[string]any, error) {
			return b.actionCheck(ctx, ActionRequest{Kind: "check", Selector: "#fc"})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.action()
			var stateErr *bridgecdpops.ElementStateError
			if !errors.As(err, &stateErr) || stateErr.State != bridgecdpops.ElementNotEditable || stateErr.Element != tt.element {
				t.Fatalf("error = %v, want not_editable naming %s", err, tt.element)
			}
		})
	}

	var untouched bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`
		document.querySelector('#d').value === 'x' &&
		!window.clicked &&
		!document.querySelector('#c').checked &&
		document.querySelector('#on').checked &&
		document.querySelector('#i').value === 'old' &&
		document.querySelector('#fi').value === 'old' &&
		!document.querySelector('#fc').checked`, &untouched)); err != nil {
		t.Fatal(err)
	}
	if !untouched {
		t.Error("a refused action still changed the page")
	}
}

func TestVerbsOnEnabledControlsStillAct(t *testing.T) {
	ctx := disabledControlsTab(t)
	b := &Bridge{}
	if _, err := b.actionSelect(ctx, ActionRequest{Kind: "select", Selector: "#ed", Value: "y"}); err != nil {
		t.Fatalf("select: %v", err)
	}
	if _, err := b.actionClick(ctx, ActionRequest{Kind: "click", Selector: "#eb"}); err != nil {
		t.Fatalf("click: %v", err)
	}
	if _, err := b.actionCheck(ctx, ActionRequest{Kind: "check", Selector: "#ec"}); err != nil {
		t.Fatalf("check: %v", err)
	}
	var acted bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`
		document.querySelector('#ed').value === 'y' &&
		window.enabledClicked === true &&
		document.querySelector('#ec').checked`, &acted)); err != nil {
		t.Fatal(err)
	}
	if !acted {
		t.Error("an enabled control did not take its action")
	}
}

func stubEnabledClickTarget(t *testing.T) {
	t.Helper()
	orig := refuseDisabledAction
	refuseDisabledAction = func(context.Context, int64) error { return nil }
	t.Cleanup(func() { refuseDisabledAction = orig })
}
