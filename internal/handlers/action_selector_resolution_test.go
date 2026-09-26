package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/testbrowser"
	"github.com/pinchtab/semantic"
)

const ambiguousTargetsPage = `<button id="draft" onclick="window.fired=this.id">Delete draft</button>
<button id="account" onclick="window.fired=this.id">Delete account</button>
<a id="help" href="#help">Help</a>`

func newAmbiguousTargetsHandlers(t *testing.T) (*Handlers, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(testbrowser.Context(t), 60*time.Second)
	t.Cleanup(cancel)
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(ambiguousTargetsPage)))); err != nil {
		t.Fatal(err)
	}
	cfg := &config.RuntimeConfig{ActionTimeout: 5 * time.Second, DefaultBrowser: config.BrowserChrome, StateDir: t.TempDir()}
	b := bridge.New(context.Background(), ctx, cfg)
	b.RegisterTab("tab-ambiguous", ctx)
	return New(b, cfg, nil, nil, nil), ctx
}

type resolvedActionReply struct {
	Success  bool             `json:"success"`
	Resolved TargetResolution `json:"resolved"`
}

func postResolvedAction(t *testing.T, h *Handlers, selector string) resolvedActionReply {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/action", strings.NewReader(`{"tabId":"tab-ambiguous","kind":"click","selector":`+jsonStr(selector)+`}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.HandleAction(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("click %s = %d %s", selector, w.Code, w.Body.String())
	}
	var reply resolvedActionReply
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if strings.Count(w.Body.String(), `"matchCount"`) != 1 {
		t.Fatalf("reply carries %d target blocks, want one: %s", strings.Count(w.Body.String(), `"matchCount"`), w.Body.String())
	}
	return reply
}

func TestAnActionOnATwoMatchTextSelectorNamesItsTargetAndTheCount(t *testing.T) {
	h, ctx := newAmbiguousTargetsHandlers(t)
	reply := postResolvedAction(t, h, "text:Delete")

	var fired string
	if err := chromedp.Run(ctx, chromedp.Evaluate(`window.fired`, &fired)); err != nil {
		t.Fatal(err)
	}
	got := reply.Resolved
	if !reply.Success || got.Role != "button" || got.Name != "Delete draft" || got.MatchCount != 2 || fired != "draft" {
		t.Fatalf("resolved = %+v fired %q, want the first button, named, with matchCount 2", got, fired)
	}
	if !strings.Contains(got.Hint, "2 elements") || !strings.Contains(got.Hint, "ref") {
		t.Fatalf("hint = %q, want the count and the way to pick another", got.Hint)
	}
}

func TestAnActionOnAnUnambiguousOrPositionalSelectorCarriesNoHint(t *testing.T) {
	h, _ := newAmbiguousTargetsHandlers(t)
	for selector, want := range map[string]TargetResolution{
		"#help":            {Role: "link", Name: "Help", MatchCount: 1},
		"nth:1:css:button": {Role: "button", Name: "Delete account", MatchCount: 2},
	} {
		if got := postResolvedAction(t, h, selector).Resolved; got != want {
			t.Errorf("%s resolved = %+v, want %+v", selector, got, want)
		}
	}
}

func TestAnActionOnATwoMatchRoleSelectorNamesItsTargetAndTheCount(t *testing.T) {
	h, ctx := newAmbiguousTargetsHandlers(t)
	h.Matcher = semantic.NewCombinedMatcher(semantic.NewHashingEmbedder(128))
	reply := postResolvedAction(t, h, "role:button")

	var fired string
	if err := chromedp.Run(ctx, chromedp.Evaluate(`window.fired`, &fired)); err != nil {
		t.Fatal(err)
	}
	got := reply.Resolved
	if got.Role != "button" || got.MatchCount != 2 || got.Name != map[string]string{"draft": "Delete draft", "account": "Delete account"}[fired] {
		t.Fatalf("resolved = %+v fired %q, want the button that fired, named, with matchCount 2", got, fired)
	}
	if !strings.Contains(got.Hint, "role:button matched 2 elements") {
		t.Fatalf("hint = %q, want the selector and the count", got.Hint)
	}
}
