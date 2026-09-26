package handlers

import (
	"context"
	"errors"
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

const accountPage = `<button id="btn" onclick="window.fired.push('Btn')">Btn</button>
<button id="delete" onclick="window.fired.push('Delete account')">Delete account</button>
<script>window.fired = [];</script>`

const invoicePage = `<ul>
<li id="invoice-1">Invoice 1 <button onclick="window.fired.push('Invoice 1')">Delete</button></li>
<li id="invoice-2">Invoice 2 <button onclick="window.fired.push('Invoice 2')">Delete</button></li>
</ul>
<script>window.fired = [];</script>`

type staleRefFixture struct {
	h     *Handlers
	ctx   context.Context
	tabID string
	ref   string
	node  int64
}

func newStaleRefFixture(t *testing.T) staleRefFixture {
	return newStaleRefFixtureOn(t, accountPage, "Btn")
}

func newStaleRefFixtureOn(t *testing.T, page, name string) staleRefFixture {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(srv.Close)

	ctx := testbrowser.Context(t)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	t.Cleanup(cancel)
	if err := chromedp.Run(ctx, chromedp.Navigate(srv.URL), chromedp.WaitReady("body", chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}

	cfg := &config.RuntimeConfig{ActionTimeout: 10 * time.Second, DefaultBrowser: config.BrowserChrome, StateDir: t.TempDir()}
	b := bridge.New(context.Background(), ctx, cfg)
	const tabID = "tab-recovery-name"
	b.RegisterTab(tabID, ctx)
	h := New(b, cfg, nil, nil, nil)

	h.refreshRefCache(ctx, tabID)
	f := staleRefFixture{h: h, ctx: ctx, tabID: tabID}
	cache := h.Bridge.GetRefCache(tabID)
	for _, node := range cache.Nodes {
		if node.Name == name {
			target, _ := cache.Lookup(node.Ref)
			f.ref, f.node = node.Ref, target.BackendNodeID
			break
		}
	}
	if f.ref == "" {
		t.Fatalf("the snapshot has no %q element to go stale", name)
	}
	h.cacheActionIntent(tabID, bridge.ActionRequest{Kind: bridge.ActionClick, Ref: f.ref})
	return f
}

func (f staleRefFixture) run(t *testing.T, script string) {
	t.Helper()
	if err := chromedp.Run(f.ctx, chromedp.Evaluate(script, nil)); err != nil {
		t.Fatal(err)
	}
}

func (f staleRefFixture) fired(t *testing.T) []string {
	t.Helper()
	var fired []string
	if err := chromedp.Run(f.ctx, chromedp.Evaluate(`window.fired`, &fired)); err != nil {
		t.Fatal(err)
	}
	return fired
}

func (f staleRefFixture) assertRefusedWithoutDispatch(t *testing.T, err error) {
	t.Helper()
	var mismatch *UnsafeRecoveryError
	if !errors.As(err, &mismatch) {
		t.Fatalf("error = %v, want the recovered-name refusal", err)
	}
	if mismatch.OriginalRef != f.ref || mismatch.CandidateName != "Delete account" || mismatch.CandidateRef == "" {
		t.Errorf("refusal = %+v, want it to name %s and the Delete account candidate", mismatch, f.ref)
	}
	if fired := f.fired(t); len(fired) != 0 {
		t.Errorf("handlers fired %v on a refused recovery", fired)
	}
	reply := f.h.classifyActionError(err, bridge.ActionRequest{Kind: bridge.ActionClick, Ref: f.ref}, f.tabID, nil, false)
	if reply.status != http.StatusConflict || reply.code != "element_replaced" {
		t.Errorf("reply = %d %s, want 409 element_replaced", reply.status, reply.code)
	}
}

func TestAMissingRefIsNotRecoveredOntoAnElementWithAnotherName(t *testing.T) {
	f := newStaleRefFixture(t)
	f.run(t, `document.getElementById('btn').remove()`)

	_, _, rr, err := f.h.executeActionResilient(f.ctx, &bridge.ActionRequest{Kind: bridge.ActionClick, Ref: f.ref}, f.h.Config, f.tabID, true)

	f.assertRefusedWithoutDispatch(t, err)
	if rr != nil {
		t.Errorf("a recovery block was published for a refused recovery: %+v", rr)
	}
}

func TestAFailedActionIsNotHealedOntoAnElementWithAnotherName(t *testing.T) {
	f := newStaleRefFixture(t)
	f.run(t, `document.getElementById('btn').remove()`)

	_, _, _, err := f.h.executeActionResilient(f.ctx, &bridge.ActionRequest{Kind: bridge.ActionClick, Ref: f.ref, NodeID: f.node}, f.h.Config, f.tabID, false)

	f.assertRefusedWithoutDispatch(t, err)
}

func TestAMissingRefIsRecoveredOntoTheSameNameUnderANewID(t *testing.T) {
	f := newStaleRefFixture(t)
	f.run(t, `(() => {
		const old = document.getElementById('btn');
		const fresh = document.createElement('button');
		fresh.id = 'btn-v2';
		fresh.textContent = 'Btn';
		fresh.onclick = () => window.fired.push('Btn');
		old.replaceWith(fresh);
	})()`)

	_, _, rr, err := f.h.executeActionResilient(f.ctx, &bridge.ActionRequest{Kind: bridge.ActionClick, Ref: f.ref}, f.h.Config, f.tabID, true)

	if err != nil {
		t.Fatalf("recovery onto the same-name button failed: %v", err)
	}
	if rr == nil || !rr.Recovered {
		t.Errorf("recovery = %+v, want recovered", rr)
	}
	if fired := f.fired(t); len(fired) != 1 || fired[0] != "Btn" {
		t.Errorf("fired = %v, want the rerendered Btn only", fired)
	}
}

func (f staleRefFixture) assertRefusedAsAmbiguous(t *testing.T, err error) {
	t.Helper()
	var unsafe *UnsafeRecoveryError
	if !errors.As(err, &unsafe) || !unsafe.Ambiguous() {
		t.Fatalf("error = %v, want the ambiguous-target refusal", err)
	}
	if unsafe.OriginalRef != f.ref || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("refusal %q does not name %s as ambiguous", err, f.ref)
	}
	if fired := f.fired(t); len(fired) != 0 {
		t.Errorf("handlers fired %v on a refused recovery", fired)
	}
	reply := f.h.classifyActionError(err, bridge.ActionRequest{Kind: bridge.ActionClick, Ref: f.ref}, f.tabID, nil, false)
	if reply.status != http.StatusConflict || reply.code != "element_replaced" || reply.details["originalRef"] != f.ref {
		t.Errorf("reply = %d %s %v, want 409 element_replaced naming %s", reply.status, reply.code, reply.details, f.ref)
	}
}

func TestAMissingRefWhoseNameRepeatedIsNotRecoveredOntoANamesake(t *testing.T) {
	f := newStaleRefFixtureOn(t, invoicePage, "Delete")
	f.run(t, `document.getElementById('invoice-1').remove()`)

	_, _, rr, err := f.h.executeActionResilient(f.ctx, &bridge.ActionRequest{Kind: bridge.ActionClick, Ref: f.ref}, f.h.Config, f.tabID, true)

	f.assertRefusedAsAmbiguous(t, err)
	if rr != nil {
		t.Errorf("a recovery block was published for a refused recovery: %+v", rr)
	}
}

func TestAFailedActionWhoseNameRepeatedIsNotHealedOntoANamesake(t *testing.T) {
	f := newStaleRefFixtureOn(t, invoicePage, "Delete")
	f.run(t, `document.getElementById('invoice-1').remove()`)

	_, _, _, err := f.h.executeActionResilient(f.ctx, &bridge.ActionRequest{Kind: bridge.ActionClick, Ref: f.ref, NodeID: f.node}, f.h.Config, f.tabID, false)

	f.assertRefusedAsAmbiguous(t, err)
}

func TestAWriteToARemovedNodeWithoutRecoveryAnswersElementReplaced(t *testing.T) {
	f := newStaleRefFixtureOn(t, `<input id="agree" type="checkbox" aria-label="Agree">`, "Agree")
	f.h.Recovery = nil
	f.run(t, `window.kept = document.getElementById('agree'); window.kept.remove()`)

	_, _, _, err := f.h.executeActionResilient(f.ctx, &bridge.ActionRequest{Kind: bridge.ActionCheck, Ref: f.ref, NodeID: f.node}, f.h.Config, f.tabID, false)

	reply := f.h.classifyActionError(err, bridge.ActionRequest{Kind: bridge.ActionCheck, Ref: f.ref}, f.tabID, nil, false)
	if reply.status != http.StatusUnprocessableEntity || reply.code != "element_replaced" || !strings.Contains(reply.message, "fresh snapshot") {
		t.Fatalf("reply = %d %s %q, want 422 element_replaced naming a fresh snapshot", reply.status, reply.code, reply.message)
	}
}
