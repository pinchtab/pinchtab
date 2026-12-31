package bridge

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chromedp/cdproto/target"
	"github.com/pinchtab/pinchtab/internal/config"
)

type closeFixture struct {
	bridge  *Bridge
	tabCtx  context.Context
	removed []string
	closed  []target.ID
}

func newCloseFixture(t *testing.T, closeErr error, listedAfterClose []string) *closeFixture {
	t.Helper()
	tm := NewTabManager(context.Background(), &config.RuntimeConfig{}, nil, nil, nil)
	tabCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	tm.tabs["tab1"] = &TabEntry{Ctx: tabCtx, Cancel: cancel, CDPID: "CDP1"}

	f := &closeFixture{bridge: &Bridge{TabManager: tm, Locks: NewLockManager()}, tabCtx: tabCtx}
	tm.AddTabRemovedHook(func(tabID string) { f.removed = append(f.removed, tabID) })

	listed := []string{"CDP1", "CDP2"}
	tm.listTargetsFn = func() ([]*target.Info, error) {
		pages := make([]*target.Info, 0, len(listed))
		for _, id := range listed {
			pages = append(pages, &target.Info{TargetID: target.ID(id), Type: TargetTypePage})
		}
		return pages, nil
	}
	tm.closeTargetFn = func(id target.ID) error {
		f.closed = append(f.closed, id)
		listed = listedAfterClose
		return closeErr
	}
	if err := f.bridge.Lock("tab1", "agent-a", time.Minute); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *closeFixture) tracked() bool {
	tm := f.bridge.TabManager
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	_, ok := tm.tabs["tab1"]
	return ok
}

func TestCloseTabKeepsTabWhenCloseFailsAndTargetStillOpen(t *testing.T) {
	closeErr := context.DeadlineExceeded
	f := newCloseFixture(t, closeErr, []string{"CDP1", "CDP2"})

	err := f.bridge.CloseTab("tab1")

	if !errors.Is(err, closeErr) {
		t.Fatalf("CloseTab error = %v, want it to wrap %v", err, closeErr)
	}
	var notFound *TabNotFoundError
	if errors.As(err, &notFound) {
		t.Fatalf("a still-open tab was reported as not found: %v", err)
	}
	if !f.tracked() {
		t.Fatal("tab was dropped although Chrome still lists it")
	}
	if f.tabCtx.Err() != nil {
		t.Fatalf("kept tab's context was cancelled: %v", f.tabCtx.Err())
	}
	if len(f.removed) != 0 {
		t.Fatalf("tab-removed hooks fired for a tab that is still open: %v", f.removed)
	}
	if lock := f.bridge.TabLockInfo("tab1"); lock == nil || lock.Owner != "agent-a" {
		t.Fatalf("lock = %+v, want still held by agent-a", lock)
	}
}

func TestCloseTabPurgesWhenCloseFailsBecauseTargetIsGone(t *testing.T) {
	f := newCloseFixture(t, errors.New("No target with given id found"), []string{"CDP2"})

	if err := f.bridge.CloseTab("tab1"); err != nil {
		t.Fatalf("CloseTab of an already-gone target = %v, want nil", err)
	}
	assertPurged(t, f)
}

func TestCloseTabPurgesAfterSuccessfulClose(t *testing.T) {
	f := newCloseFixture(t, nil, []string{"CDP2"})

	if err := f.bridge.CloseTab("tab1"); err != nil {
		t.Fatal(err)
	}
	if len(f.closed) != 1 || f.closed[0] != "CDP1" {
		t.Fatalf("closed %v, want [CDP1]", f.closed)
	}
	assertPurged(t, f)
}

func assertPurged(t *testing.T, f *closeFixture) {
	t.Helper()
	if f.tracked() {
		t.Fatal("closed tab is still tracked")
	}
	if f.tabCtx.Err() == nil {
		t.Fatal("closed tab's context was not cancelled")
	}
	if len(f.removed) != 1 || f.removed[0] != "tab1" {
		t.Fatalf("tab-removed hooks = %v, want [tab1]", f.removed)
	}
}

func newSingleTargetTabManager(t *testing.T) (*TabManager, *[]target.ID) {
	t.Helper()
	tm := NewTabManager(context.Background(), &config.RuntimeConfig{}, nil, nil, nil)
	tabCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	tm.tabs["tab1"] = &TabEntry{Ctx: tabCtx, Cancel: cancel, CDPID: "CDP1"}
	tm.listTargetsFn = func() ([]*target.Info, error) {
		return []*target.Info{{TargetID: "CDP1", Type: TargetTypePage}}, nil
	}
	var closed []target.ID
	tm.closeTargetFn = func(id target.ID) error {
		closed = append(closed, id)
		return nil
	}
	return tm, &closed
}

func TestCloseTabUnknownIDOnSingleTabIsNotFound(t *testing.T) {
	tm, closed := newSingleTargetTabManager(t)

	err := tm.CloseTab("NOPE")

	var notFound *TabNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("CloseTab(unknown) = %v, want TabNotFoundError", err)
	}
	if len(*closed) != 0 {
		t.Fatalf("closed %v, want no CDP close for an unknown id", *closed)
	}
}

func TestCloseTabRefusesTheOnlyTab(t *testing.T) {
	tm, closed := newSingleTargetTabManager(t)

	if err := tm.CloseTab("tab1"); !errors.Is(err, ErrCannotCloseLastTab) {
		t.Fatalf("CloseTab(only tab) = %v, want ErrCannotCloseLastTab", err)
	}
	if err := tm.CloseTab("CDP1"); !errors.Is(err, ErrCannotCloseLastTab) {
		t.Fatalf("CloseTab(only tab by CDP id) = %v, want ErrCannotCloseLastTab", err)
	}
	if len(*closed) != 0 {
		t.Fatalf("closed %v, want the last tab left open", *closed)
	}
}

func TestCloseTabPurgesATrackedTabWhoseTargetIsGoneBesideOneLiveTab(t *testing.T) {
	f := newCloseFixture(t, errors.New("No target with given id found"), []string{"CDP2"})
	f.bridge.listTargetsFn = func() ([]*target.Info, error) {
		return []*target.Info{{TargetID: "CDP2", Type: TargetTypePage}}, nil
	}

	if err := f.bridge.CloseTab("tab1"); err != nil {
		t.Fatalf("CloseTab of a stale tracked tab beside the only live tab = %v, want nil", err)
	}
	assertPurged(t, f)
}
