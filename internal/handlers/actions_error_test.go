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

type dialogDispatchedFailure struct {
	Code    string `json:"code"`
	Error   string `json:"error"`
	Details struct {
		Dispatched bool `json:"dispatched"`
	} `json:"details"`
}

func TestDialogBlockedSaysWhetherTheActionRan(t *testing.T) {
	dialog := &bridge.DialogState{Type: "confirm", Message: "sure?"}
	raised := &bridge.ErrDialogBlocking{DialogType: dialog.Type, DialogMessage: dialog.Message}
	openedByPreviousStep := func() bridge.BridgeAPI { return &dialogRaisingBridge{dialog: dialog} }
	alreadyOpen := func() bridge.BridgeAPI {
		b := &mockBridge{}
		b.GetDialogManager().SetPending("tab1", dialog)
		return b
	}
	for _, tc := range []struct {
		name         string
		single       func() bridge.BridgeAPI
		batch        func() bridge.BridgeAPI
		batchActions string
		failedStep   int
		dispatched   bool
		message      string
	}{
		{"click opens a confirm",
			func() bridge.BridgeAPI { return &dialogRaisingBridge{dialog: dialog, err: raised} },
			func() bridge.BridgeAPI { return &dialogRaisingBridge{dialog: dialog, err: raised} },
			`[{"kind":"click"}]`, 0, true, `click opened a JavaScript dialog (confirm: "sure?"); the action ran`},
		{"dialog already open", alreadyOpen, openedByPreviousStep,
			`[{"kind":"click"},{"kind":"click"}]`, 1, false, `tab tab1 is blocked by a JavaScript dialog (confirm: "sure?")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(tc.single(), &config.RuntimeConfig{}, nil, nil, nil)
			rec := httptest.NewRecorder()
			h.HandleAction(rec, httptest.NewRequest(http.MethodPost, "/action", strings.NewReader(`{"kind":"click","tabId":"tab1"}`)))
			var single dialogDispatchedFailure
			if err := json.Unmarshal(rec.Body.Bytes(), &single); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusConflict || single.Code != dialogBlockedCode || single.Details.Dispatched != tc.dispatched || !strings.Contains(single.Error, tc.message) {
				t.Fatalf("single action: %d %s", rec.Code, rec.Body.String())
			}

			h = New(tc.batch(), &config.RuntimeConfig{}, nil, nil, nil)
			rec = httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/actions", strings.NewReader(`{"tabId":"tab1","actions":`+tc.batchActions+`}`))
			req.Header.Set("Content-Type", "application/json")
			h.HandleActions(rec, req)
			var batch struct {
				Results []dialogDispatchedFailure `json:"results"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil {
				t.Fatal(err)
			}
			if len(batch.Results) != tc.failedStep+1 {
				t.Fatalf("batch results: %d %s", rec.Code, rec.Body.String())
			}
			step := batch.Results[tc.failedStep]
			if step.Code != dialogBlockedCode || step.Details.Dispatched != tc.dispatched || !strings.Contains(step.Error, tc.message) {
				t.Fatalf("batch step: %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestActionSelectorMissAnswersElementNotFound(t *testing.T) {
	h := newElementStateHandlers(t)
	for _, body := range []string{
		`{"tabId":"tab-state","kind":"click","selector":"#missing"}`,
		`{"tabId":"tab-state","kind":"hover","selector":"#missing"}`,
		`{"tabId":"tab-state","kind":"fill","selector":"#missing","value":"x"}`,
		`{"tabId":"tab-state","kind":"select","selector":"#missing","value":"x"}`,
		`{"tabId":"tab-state","kind":"check","selector":"#missing"}`,
		`{"tabId":"tab-state","kind":"click","selector":"xpath://section"}`,
		`{"tabId":"tab-state","kind":"click","selector":"text:no such words"}`,
	} {
		status, failure := postElementStateAction(t, h, body)
		if status != http.StatusNotFound || failure.Code != "element_not_found" {
			t.Errorf("%s = %d %+v, want 404 element_not_found", body, status, failure)
		}
	}
}

func TestActionRefMissKeepsRefNotFound(t *testing.T) {
	h := newElementStateHandlers(t)
	status, failure := postElementStateAction(t, h, `{"tabId":"tab-state","kind":"click","selector":"e999"}`)
	if status != http.StatusNotFound || failure.Code != "ref_not_found" {
		t.Fatalf("ref miss = %d %+v, want 404 ref_not_found", status, failure)
	}
}

func TestBatchStepSelectorMissAnswersElementNotFoundAndRefMissKeepsRefNotFound(t *testing.T) {
	h := newElementStateHandlers(t)
	req := httptest.NewRequest(http.MethodPost, "/actions", strings.NewReader(
		`{"tabId":"tab-state","stopOnError":false,"actions":[{"kind":"click","selector":"#missing"},{"kind":"click","selector":"e999"}]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleActions(rec, req)
	var batch struct {
		Results []elementStateFailureBody `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil || len(batch.Results) != 2 {
		t.Fatalf("batch results: %d %s", rec.Code, rec.Body.String())
	}
	if batch.Results[0].Code != "element_not_found" || batch.Results[1].Code != "ref_not_found" {
		t.Fatalf("step codes = %q %q, want element_not_found ref_not_found: %s", batch.Results[0].Code, batch.Results[1].Code, rec.Body.String())
	}
}

func TestPressRefusesAnUnknownKeyBeforeFocusingAndAcceptsNamedKeysAndCharacters(t *testing.T) {
	h := newElementStateHandlers(t)
	pageKeyLog(t, h)
	status, failure := postElementStateAction(t, h, `{"tabId":"tab-state","kind":"press","key":"Entr","selector":"#ok"}`)
	if status != http.StatusBadRequest || failure.Code != "unknown_key" || !strings.Contains(failure.Error, "Entr") {
		t.Fatalf("typo = %d %+v, want 400 unknown_key naming the key", status, failure)
	}
	if keys := pageKeyLog(t, h); len(keys) != 0 {
		t.Fatalf("the page saw key events %v after a refused key; nothing may be dispatched", keys)
	}
	for _, key := range []string{"enter", "x", "Shift+ArrowRight", "Ctrl+a"} {
		status, failure = postElementStateAction(t, h, `{"tabId":"tab-state","kind":"press","key":"`+key+`","selector":"#ok"}`)
		if status != http.StatusOK {
			t.Fatalf("press %s = %d %+v, want 200", key, status, failure)
		}
	}
	if keys := pageKeyLog(t, h); len(keys) != 4 || keys[0] != "Enter" || keys[1] != "x" {
		t.Fatalf("the page saw key events %v, want Enter, x and the two chords", keys)
	}
}

// pageKeyLog installs a keydown recorder on first use and returns every key the
// page has seen since.
func pageKeyLog(t *testing.T, h *Handlers) []string {
	t.Helper()
	tab, _, err := h.Bridge.TabContext("tab-state")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	err = h.Bridge.Evaluate(tab, `(function(){if(!window.__keys){window.__keys=[];document.addEventListener('keydown',e=>window.__keys.push(e.key))}return window.__keys})()`, &keys, bridge.EvalOpts{})
	if err != nil {
		t.Fatal(err)
	}
	return keys
}
