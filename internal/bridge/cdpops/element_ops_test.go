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
<div id="cb" role="combobox" aria-expanded="false">pick one</div>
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

func TestSelectByNodeIDRefusesAnythingButASelect(t *testing.T) {
	ctx := fillFixtureTab(t)
	for _, tc := range []struct{ selector, element string }{
		{"#in", "input#in"},
		{"#cb", "div#cb"},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			_, err := SelectByNodeID(ctx, fixtureNodeID(t, ctx, tc.selector), "a")
			var stateErr *ElementStateError
			if !errors.As(err, &stateErr) || stateErr.State != ElementNotSelect || stateErr.Element != tc.element {
				t.Fatalf("SelectByNodeID(%s) = %v, want not_a_select naming %s", tc.selector, err, tc.element)
			}
		})
	}
	var inputValue, comboText string
	if err := chromedp.Run(ctx,
		chromedp.Value("#in", &inputValue, chromedp.ByQuery),
		chromedp.Text("#cb", &comboText, chromedp.ByQuery),
	); err != nil {
		t.Fatal(err)
	}
	if inputValue != "old" || comboText != "pick one" {
		t.Errorf("refused select changed the page: input=%q combobox=%q", inputValue, comboText)
	}
}

func TestSelectByNodeIDMatchesOptionsAndReportsHow(t *testing.T) {
	ctx := fillFixtureTab(t)
	for _, tc := range []struct{ value, matchedBy, want string }{
		{"b", "value", "b"},
		{"A", "text", "a"},
		{"b ", "text-ci", "b"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			matchedBy, err := SelectByNodeID(ctx, fixtureNodeID(t, ctx, "#sel"), tc.value)
			if err != nil {
				t.Fatalf("SelectByNodeID(%q): %v", tc.value, err)
			}
			if matchedBy != tc.matchedBy {
				t.Errorf("matchedBy = %q, want %q", matchedBy, tc.matchedBy)
			}
			var selected string
			if err := chromedp.Run(ctx, chromedp.Value("#sel", &selected, chromedp.ByQuery)); err != nil {
				t.Fatal(err)
			}
			if selected != tc.want {
				t.Errorf("selected = %q, want %q", selected, tc.want)
			}
		})
	}
	_, err := SelectByNodeID(ctx, fixtureNodeID(t, ctx, "#sel"), "zzz")
	var noMatch *NoOptionMatchError
	if !errors.As(err, &noMatch) || len(noMatch.Available) != 2 {
		t.Fatalf("SelectByNodeID(zzz) = %v, want option miss listing both options", err)
	}
}
