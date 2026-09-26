package cdpops

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"
)

const fillFixtureHTML = `<!doctype html><html><body>
<input id="in" value="old">
<input id="ro" readonly value="old">
<textarea id="ta">old</textarea>
<select id="sel"><option value="a">A</option><option value="b">B</option></select>
<div id="ed" contenteditable="true">old <b>bold</b></div>
<div id="plain">old</div>
</body></html>`

func fillFixtureTab(t *testing.T) context.Context {
	t.Helper()
	ctx := browserTab(t)
	dataURL := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(fillFixtureHTML))
	if err := chromedp.Run(ctx, chromedp.Navigate(dataURL)); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func fixtureNodeID(t *testing.T, ctx context.Context, selector string) int64 {
	t.Helper()
	var nodes []*cdp.Node
	if err := chromedp.Run(ctx, chromedp.Nodes(selector, &nodes, chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
	return int64(nodes[0].BackendNodeID)
}

func TestFillByNodeIDReplacesTheValueOfEachFillableKind(t *testing.T) {
	ctx := fillFixtureTab(t)
	tests := []struct {
		selector string
		value    string
	}{
		{"#in", "new"},
		{"#ro", "new"},
		{"#ta", "new"},
		{"#sel", "b"},
		{"#ed", "new"},
		{"#ed", ""},
	}
	for _, tt := range tests {
		t.Run(tt.selector+"="+tt.value, func(t *testing.T) {
			nodeID := fixtureNodeID(t, ctx, tt.selector)
			if err := FillByNodeID(ctx, nodeID, tt.value); err != nil {
				t.Fatalf("FillByNodeID: %v", err)
			}
			got, err := ReadInputValue(ctx, nodeID)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.value {
				t.Errorf("read back %q, want %q", got, tt.value)
			}
		})
	}
}

func TestFillByNodeIDRefusesAnElementWithNothingToFill(t *testing.T) {
	ctx := fillFixtureTab(t)

	err := FillByNodeID(ctx, fixtureNodeID(t, ctx, "#plain"), "new")

	var stateErr *ElementStateError
	if !errors.As(err, &stateErr) || stateErr.State != ElementNotFillable || stateErr.Element != "div#plain" {
		t.Fatalf("FillByNodeID(plain div) = %v, want not_fillable naming div#plain", err)
	}
	var text string
	if err := chromedp.Run(ctx, chromedp.Text("#plain", &text, chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
	if text != "old" {
		t.Errorf("plain div text = %q, want it untouched", text)
	}
}
