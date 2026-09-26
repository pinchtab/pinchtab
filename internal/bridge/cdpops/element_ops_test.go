package cdpops

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/chromedp"
	"github.com/pinchtab/semantic/recovery"
)

const fillFixtureHTML = `<!doctype html><html><body>
<input id="in" value="old">
<input id="ro" readonly value="old">
<input id="em" type="email" value="old@x.io">
<input id="num" type="number" value="1">
<input id="unk" type="bogus" value="old">
<input id="chk" type="checkbox" name="a">
<input id="rad" type="radio" name="r" value="r1">
<input id="ibtn" type="button" value="Go">
<button id="btn">Send</button>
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
		{"#em", "new@x.io"},
		{"#num", "42"},
		{"#unk", "new"},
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

func TestFillByNodeIDRefusesInputsThatHoldNoText(t *testing.T) {
	ctx := fillFixtureTab(t)
	tests := []struct {
		selector string
		element  string
		hint     string
	}{
		{"#chk", "input#chk", "use check or uncheck"},
		{"#rad", "input#rad", "use check or uncheck"},
		{"#ibtn", "input#ibtn", "holds no text"},
		{"#btn", "button#btn", "is not fillable"},
	}
	for _, tt := range tests {
		t.Run(tt.selector, func(t *testing.T) {
			err := FillByNodeID(ctx, fixtureNodeID(t, ctx, tt.selector), "hi")
			var stateErr *ElementStateError
			if !errors.As(err, &stateErr) || stateErr.State != ElementNotFillable || stateErr.Element != tt.element || !strings.Contains(stateErr.Reason, tt.hint) {
				t.Fatalf("FillByNodeID(%s) = %v, want not_fillable naming %s with %q", tt.selector, err, tt.element, tt.hint)
			}
		})
	}
	var submitted string
	if err := chromedp.Run(ctx, chromedp.Value("#chk", &submitted, chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
	if submitted != "on" {
		t.Errorf("checkbox value = %q, want the browser default on, untouched", submitted)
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

const rerenderedFrameHTML = `<!doctype html><body><iframe id="f" srcdoc="<input id='legacy' value='old'>"></iframe>
<script>window.replaceTestFrame=function(){var n=document.createElement('iframe');n.id='f';n.srcdoc="<input id='fresh' value=''>";document.getElementById('f').replaceWith(n);}</script></body>`

func frameInputNodeID(t *testing.T, ctx context.Context, id string) int64 {
	t.Helper()
	var find func(n *cdp.Node) *cdp.Node
	find = func(n *cdp.Node) *cdp.Node {
		if n.AttributeValue("id") == id {
			return n
		}
		children := n.Children
		if n.ContentDocument != nil {
			children = append(children, n.ContentDocument)
		}
		for _, c := range children {
			if f := find(c); f != nil {
				return f
			}
		}
		return nil
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var nodeID int64
		if err := chromedp.Run(ctx, chromedp.ActionFunc(func(c context.Context) error {
			root, err := dom.GetDocument().WithDepth(-1).WithPierce(true).Do(c)
			if err != nil {
				return err
			}
			if node := find(root); node != nil {
				nodeID = int64(node.BackendNodeID)
			}
			return nil
		})); err != nil {
			t.Fatal(err)
		}
		if nodeID != 0 {
			return nodeID
		}
		if time.Now().After(deadline) {
			t.Fatalf("no #%s in any frame", id)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestFillByNodeIDRefusesANodeWhoseIframeWasRerendered(t *testing.T) {
	ctx := browserTab(t)
	dataURL := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(rerenderedFrameHTML))
	if err := chromedp.Run(ctx, chromedp.Navigate(dataURL)); err != nil {
		t.Fatal(err)
	}
	legacy := frameInputNodeID(t, ctx, "legacy")
	if err := chromedp.Run(ctx, chromedp.Evaluate("window.replaceTestFrame()", nil)); err != nil {
		t.Fatal(err)
	}
	fresh := frameInputNodeID(t, ctx, "fresh")

	err := FillByNodeID(ctx, legacy, "stale")

	var stateErr *ElementStateError
	if !errors.As(err, &stateErr) || stateErr.State != ElementReplaced || !strings.Contains(err.Error(), "fresh snapshot") {
		t.Fatalf("FillByNodeID(rerendered iframe node) = %v, want element_replaced naming a fresh snapshot", err)
	}
	if ft := recovery.ClassifyFailure(fmt.Errorf("action fill: %w", err)); ft.Recoverable() {
		t.Fatalf("ref recovery classifies the refusal as %s and would write into another element", ft)
	}
	if got, err := ReadInputValue(ctx, fresh); err != nil || got != "" {
		t.Fatalf("fresh field = %q (%v), want it untouched", got, err)
	}
	if err := FillByNodeID(ctx, fresh, "fresh-456"); err != nil {
		t.Fatalf("a live node in the new frame must still fill: %v", err)
	}
}

func TestCallFunctionOnNodeMarksARerenderedFrameNodeDetached(t *testing.T) {
	ctx := browserTab(t)
	dataURL := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(rerenderedFrameHTML))
	if err := chromedp.Run(ctx, chromedp.Navigate(dataURL)); err != nil {
		t.Fatal(err)
	}
	legacy := frameInputNodeID(t, ctx, "legacy")
	if err := chromedp.Run(ctx, chromedp.Evaluate("window.replaceTestFrame()", nil)); err != nil {
		t.Fatal(err)
	}
	fresh := frameInputNodeID(t, ctx, "fresh")

	err := CallFunctionOnNode(ctx, legacy, "function(){return 1}", nil, nil)
	if !errors.Is(err, ErrNodeDetached) || !strings.Contains(err.Error(), "does not belong to the document") {
		t.Fatalf("CallFunctionOnNode(rerendered iframe node) = %v, want ErrNodeDetached keeping the CDP message", err)
	}
	if err := CallFunctionOnNode(ctx, fresh, "function(){return 1}", nil, nil); err != nil {
		t.Fatalf("a live node must still resolve: %v", err)
	}
}

func TestResolveNodeObjectIDMarksARerenderedFrameNodeDetached(t *testing.T) {
	ctx := browserTab(t)
	dataURL := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(rerenderedFrameHTML))
	if err := chromedp.Run(ctx, chromedp.Navigate(dataURL)); err != nil {
		t.Fatal(err)
	}
	legacy := frameInputNodeID(t, ctx, "legacy")
	if err := chromedp.Run(ctx, chromedp.Evaluate("window.replaceTestFrame()", nil)); err != nil {
		t.Fatal(err)
	}

	var err error
	if runErr := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		_, err = resolveNodeObjectID(ctx, legacy)
		return nil
	})); runErr != nil {
		t.Fatal(runErr)
	}
	if !errors.Is(err, ErrNodeDetached) || !strings.Contains(err.Error(), "does not belong to the document") {
		t.Fatalf("resolveNodeObjectID(rerendered iframe node) = %v, want ErrNodeDetached keeping the CDP message", err)
	}
}

func removeFixtureNode(t *testing.T, ctx context.Context, selector string) int64 {
	t.Helper()
	nodeID := fixtureNodeID(t, ctx, selector)
	script := fmt.Sprintf(`(window.removed = window.removed || {})[%q] = document.querySelector(%q); window.removed[%q].remove()`, selector, selector, selector)
	if err := chromedp.Run(ctx, chromedp.Evaluate(script, nil)); err != nil {
		t.Fatal(err)
	}
	return nodeID
}

func TestFillIntoARemovedNodeIsRefusedAsReplaced(t *testing.T) {
	ctx := fillFixtureTab(t)
	nodeID := removeFixtureNode(t, ctx, "#in")

	err := FillByNodeID(ctx, nodeID, "lost")

	var stateErr *ElementStateError
	if !errors.As(err, &stateErr) || stateErr.State != ElementReplaced || !strings.Contains(err.Error(), "fresh snapshot") {
		t.Fatalf("fill into a removed node = %v, want element_replaced naming a fresh snapshot", err)
	}
	var kept string
	if err := chromedp.Run(ctx, chromedp.Evaluate(`window.removed['#in'].value`, &kept)); err != nil {
		t.Fatal(err)
	}
	if kept != "old" {
		t.Fatalf("removed #in holds %q, want the refusal to leave it untouched", kept)
	}
}

func TestTheWriteGuardRefusesARemovedNodeAsStale(t *testing.T) {
	ctx := fillFixtureTab(t)
	for selector, write := range map[string]func(nodeID int64) error{
		"#chk": func(nodeID int64) error { return RefuseDisabled(ctx, nodeID) },
		"#sel": func(nodeID int64) error { _, err := SelectByNodeID(ctx, nodeID, "b"); return err },
		"#ta":  func(nodeID int64) error { return FocusByNodeID(ctx, nodeID) },
	} {
		t.Run(selector, func(t *testing.T) {
			err := write(removeFixtureNode(t, ctx, selector))

			if !errors.Is(err, ErrNodeDetached) {
				t.Fatalf("write to removed %s = %v, want ErrNodeDetached", selector, err)
			}
			if ft := recovery.ClassifyFailure(fmt.Errorf("action: %w", err)); ft != recovery.FailureElementStale {
				t.Fatalf("recovery classifies the refusal as %s, want element_stale so it re-resolves under the recovery guards", ft)
			}
		})
	}
}
