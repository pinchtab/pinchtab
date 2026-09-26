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
)

const elementStatePage = `<div style="display:none"><button id="hb">hidden</button></div>
<input id="dis" disabled value="x">
<div id="plain">plain</div>
<button id="ok">ok</button>`

func newElementStateHandlers(t *testing.T) *Handlers {
	t.Helper()
	alloc, cancelAlloc := chromedp.NewExecAllocator(context.Background(), append(
		chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(testbrowser.Path(t)),
		chromedp.Flag("headless", true),
		chromedp.Flag("no-sandbox", true),
	)...)
	t.Cleanup(cancelAlloc)
	ctx, cancelBrowser := chromedp.NewContext(alloc)
	t.Cleanup(cancelBrowser)
	ctx, cancelTimeout := context.WithTimeout(ctx, 60*time.Second)
	t.Cleanup(cancelTimeout)
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html;base64,"+base64.StdEncoding.EncodeToString([]byte(elementStatePage)))); err != nil {
		t.Fatal(err)
	}
	cfg := &config.RuntimeConfig{ActionTimeout: 5 * time.Second, DefaultBrowser: config.BrowserChrome, StateDir: t.TempDir()}
	b := bridge.New(context.Background(), ctx, cfg)
	b.RegisterTab("tab-state", ctx)
	return New(b, cfg, nil, nil, nil)
}

type elementStateFailureBody struct {
	Code    string         `json:"code"`
	Error   string         `json:"error"`
	Details map[string]any `json:"details"`
}

func postElementStateAction(t *testing.T, h *Handlers, body string) (int, elementStateFailureBody) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/action", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.HandleAction(w, req)
	var failure elementStateFailureBody
	_ = json.Unmarshal(w.Body.Bytes(), &failure)
	return w.Code, failure
}

func TestActionOnAHiddenElementNamesTheSentSelectorInTheWaitHint(t *testing.T) {
	h := newElementStateHandlers(t)
	status, failure := postElementStateAction(t, h, `{"tabId":"tab-state","kind":"click","selector":"#hb"}`)
	if status != http.StatusUnprocessableEntity || failure.Code != "not_visible" {
		t.Fatalf("click hidden = %d %+v, want 422 not_visible", status, failure)
	}
	hint, _ := failure.Details["hint"].(string)
	if !strings.Contains(hint, `pinchtab wait "#hb"`) {
		t.Fatalf("hint = %q, want it to name the sent selector", hint)
	}
}

func TestFocusClassifiesTheElementInsteadOfEchoingCDP(t *testing.T) {
	h := newElementStateHandlers(t)
	for _, tc := range []struct {
		selector string
		status   int
		code     string
	}{
		{"#hb", http.StatusUnprocessableEntity, "not_visible"},
		{"#dis", http.StatusUnprocessableEntity, "not_editable"},
		{"#plain", http.StatusUnprocessableEntity, "not_focusable"},
		{"#ok", http.StatusOK, ""},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			status, failure := postElementStateAction(t, h, `{"tabId":"tab-state","kind":"focus","selector":"`+tc.selector+`"}`)
			if status != tc.status || failure.Code != tc.code {
				t.Fatalf("focus %s = %d %+v, want %d %q", tc.selector, status, failure, tc.status, tc.code)
			}
			if strings.Contains(failure.Error, "-32000") || strings.Contains(failure.Error, "Element is not focusable") {
				t.Fatalf("focus %s leaked CDP text: %q", tc.selector, failure.Error)
			}
		})
	}
}
