package bridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	bridgecdpops "github.com/pinchtab/pinchtab/internal/bridge/cdpops"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
)

func decodeSelectRequest(t *testing.T, body string) ActionRequest {
	t.Helper()

	var req ActionRequest
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return req
}

// `<option value="">` is the standard placeholder, and selecting it is how a dropdown is
// reset. An empty value and an absent one both left Value and Text empty, so select refused
// both — and told a caller that had supplied the argument it was missing.
//
// The pair is the assertion: either half alone is satisfiable by deleting the check.
func TestSelectSeparatesASuppliedEmptyValueFromAnAbsentOne(t *testing.T) {
	for _, tc := range []struct {
		body     string
		want     string
		supplied bool
	}{
		{body: `{"kind":"select","selector":"#pick"}`},
		{body: `{"kind":"select","selector":"#pick","value":""}`, supplied: true},
		{body: `{"kind":"select","selector":"#pick","text":""}`, supplied: true},
		{body: `{"kind":"select","selector":"#pick","value":"uk"}`, want: "uk", supplied: true},
		{body: `{"kind":"select","selector":"#pick","text":"United Kingdom"}`, want: "United Kingdom", supplied: true},
	} {
		got, supplied := SelectValue(decodeSelectRequest(t, tc.body))
		if supplied != tc.supplied || got != tc.want {
			t.Errorf("%s: SelectValue = (%q, %v), want (%q, %v)", tc.body, got, supplied, tc.want, tc.supplied)
		}
	}
}

// The browserless half of the pair, so the rule is still guarded where no browser runs.
// Resolving the element needs a browser this test does not have, so the assertion on the
// supplied-empty case is that it got PAST the refusal and failed later.
func TestActionSelectRefusesOnlyWhenNoValueWasSupplied(t *testing.T) {
	b := &Bridge{}

	_, err := b.actionSelect(context.Background(), decodeSelectRequest(t, `{"kind":"select","selector":"#pick"}`))
	if err == nil {
		t.Fatal("a select carrying no value at all was accepted")
	}
	if !strings.Contains(err.Error(), `send "value": ""`) {
		t.Errorf("refusal = %v, want it to name the empty-valued option idiom", err)
	}

	_, err = b.actionSelect(context.Background(), decodeSelectRequest(t, `{"kind":"select","selector":"#pick","value":""}`))
	if err != nil && strings.Contains(err.Error(), `send "value": ""`) {
		t.Errorf("a supplied empty value was refused as absent: %v", err)
	}
}

// The outcome asserted against the PAGE, not against the action result: the result echoes
// back what the caller asked for, so it reports success for a selection that never landed.
func TestSelectAppliesASuppliedEmptyValueToThePage(t *testing.T) {
	ctx, cancelTimeout := context.WithTimeout(testbrowser.Context(t), 20*time.Second)
	t.Cleanup(cancelTimeout)

	html := `<select id="pick">
		<option value="uk">United Kingdom</option>
		<option value="">-- choose --</option>
		<option value="fr">France</option>
	</select>`
	dataURL := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(html))
	if err := chromedp.Run(ctx, chromedp.Navigate(dataURL)); err != nil {
		t.Fatal(err)
	}
	selected := func() string {
		t.Helper()
		var value string
		if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('#pick').value`, &value)); err != nil {
			t.Fatalf("read the selected value: %v", err)
		}
		return value
	}
	b := New(context.Background(), nil, &config.RuntimeConfig{})

	if _, err := b.Actions[ActionSelect](ctx, decodeSelectRequest(t, `{"kind":"select","selector":"#pick","value":""}`)); err != nil {
		t.Fatalf("a supplied empty value was refused: %v", err)
	}
	if got := selected(); got != "" {
		t.Errorf("the page has %q selected, want the empty-valued placeholder", got)
	}

	// The value-then-text fallback is what makes most placeholders reachable by label, so
	// selection by visible text must keep working alongside the empty-value case.
	if _, err := b.Actions[ActionSelect](ctx, decodeSelectRequest(t, `{"kind":"select","selector":"#pick","value":"France"}`)); err != nil {
		t.Fatalf("select by visible text: %v", err)
	}
	if got := selected(); got != "fr" {
		t.Errorf("selection by visible text left %q selected, want fr", got)
	}

	if _, err := b.Actions[ActionSelect](ctx, decodeSelectRequest(t, `{"kind":"select","selector":"#pick"}`)); err == nil {
		t.Error("a select carrying no value at all was accepted")
	}
	if got := selected(); got != "fr" {
		t.Errorf("the refused select changed the page to %q; a refusal must not act", got)
	}
}

func TestCheckActionTogglesAnARIASwitchAndRefusesATextInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(testbrowser.Context(t), 30*time.Second)
	defer cancel()
	page := `<!doctype html><input id="text" value="x">
<div id="sw" role="switch" aria-checked="false" onclick="this.setAttribute('aria-checked', this.getAttribute('aria-checked') === 'true' ? 'false' : 'true')">Wi-Fi</div>`
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(page)))); err != nil {
		t.Fatal(err)
	}

	result, err := checkUncheck(ctx, ActionRequest{Kind: "check", Selector: "#sw"}, true)
	if err != nil || result["verified"] != true || result["controlType"] != "aria-switch" {
		t.Fatalf("check on a role=switch = %v, %v; want it verified on as aria-switch", result, err)
	}

	_, err = checkUncheck(ctx, ActionRequest{Kind: "check", Selector: "#text"}, true)
	var stateErr *bridgecdpops.ElementStateError
	if !errors.As(err, &stateErr) || stateErr.State != bridgecdpops.ElementNotCheckable {
		t.Fatalf("check on a text input = %v, want not_checkable", err)
	}
}

func TestUncheckRefusesACheckedRadioBeforeClickingAndPassesAnUncheckedOne(t *testing.T) {
	ctx, cancel := context.WithTimeout(testbrowser.Context(t), 30*time.Second)
	defer cancel()
	page := `<!doctype html><form>
<input id="a" type="radio" name="r" value="a" checked><input id="b" type="radio" name="r" value="b">
<div id="ar" role="radio" aria-checked="true">One</div>
<div id="mr" role="menuitemradio" aria-checked="true">Two</div>
<input id="cb" type="checkbox" checked>
</form>`
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(page)))); err != nil {
		t.Fatal(err)
	}

	for _, selector := range []string{"#a", "#ar", "#mr"} {
		started := time.Now()
		_, err := checkUncheck(ctx, ActionRequest{Kind: "uncheck", Selector: selector}, false)
		var stateErr *bridgecdpops.ElementStateError
		if !errors.As(err, &stateErr) || stateErr.State != bridgecdpops.ElementNotUncheckable {
			t.Fatalf("uncheck on checked %s = %v, want not_uncheckable", selector, err)
		}
		if !strings.Contains(err.Error(), "check another option") {
			t.Fatalf("uncheck on checked %s = %q, want a hint to check another option in the group", selector, err)
		}
		if time.Since(started) >= 500*time.Millisecond {
			t.Fatalf("uncheck on checked %s took %v; the refusal must come before the verify poll", selector, time.Since(started))
		}
	}
	var stillChecked bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.getElementById("a").checked`, &stillChecked)); err != nil {
		t.Fatal(err)
	}
	if !stillChecked {
		t.Fatal("the refused uncheck clicked the radio")
	}

	result, err := checkUncheck(ctx, ActionRequest{Kind: "uncheck", Selector: "#b"}, false)
	if err != nil || result["checked"] != false || result["verified"] != true {
		t.Fatalf("uncheck on an unchecked radio = %v, %v; want it verified off", result, err)
	}
	result, err = checkUncheck(ctx, ActionRequest{Kind: "uncheck", Selector: "#cb"}, false)
	if err != nil || result["checked"] != false || result["verified"] != true {
		t.Fatalf("uncheck on a checked checkbox = %v, %v; want it verified off", result, err)
	}
}
