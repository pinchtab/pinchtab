package orchestrator

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/pinchtab/pinchtab/internal/activity"
	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/handlers"
	"github.com/pinchtab/pinchtab/internal/session"
)

func TestSessionLifecycleHook_ClearsBinding(t *testing.T) {
	o := NewOrchestrator(t.TempDir())
	o.bindings.BindSession("ses_dead", "inst_a")

	hook := o.SessionLifecycleHook()
	hook(session.LifecycleEvent{SessionID: "ses_dead", AgentID: "agent-x", Reason: session.LifecycleReasonRevoked})
	o.sessionCloses.Wait()

	if _, ok := o.bindings.ResolveSession("ses_dead"); ok {
		t.Fatal("binding should have been cleared")
	}
}

func TestSessionLifecycleHook_NoopOnEmptyID(t *testing.T) {
	o := NewOrchestrator(t.TempDir())
	o.bindings.BindSession("ses_a", "inst_a")
	hook := o.SessionLifecycleHook()
	hook(session.LifecycleEvent{SessionID: "", Reason: session.LifecycleReasonExpired})
	o.sessionCloses.Wait()
	if _, ok := o.bindings.ResolveSession("ses_a"); !ok {
		t.Fatal("unrelated binding should not be touched")
	}
}

type recordedClose struct {
	path, sessionID string
	trusted         bool
}

type closeRecorder struct {
	mu    sync.Mutex
	calls []recordedClose
}

func (c *closeRecorder) handler(hang bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.calls = append(c.calls, recordedClose{
			path:      r.Method + " " + r.URL.Path,
			sessionID: r.Header.Get(activity.HeaderPTSessionID),
			trusted:   r.Header.Get(handlers.InternalTokenHeader) != "",
		})
		c.mu.Unlock()
		if hang {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"closed":[],"kept":[]}`))
	}
}

func (c *closeRecorder) snapshot() []recordedClose {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]recordedClose(nil), c.calls...)
}

func addInstanceOver(t *testing.T, o *Orchestrator, id string, handler http.Handler, authToken string) {
	t.Helper()
	backend := httptest.NewServer(handler)
	t.Cleanup(backend.Close)
	o.client = backend.Client()
	o.mu.Lock()
	o.instances[id] = &InstanceInternal{
		Instance:  bridge.Instance{ID: id, ProfileName: id, Status: "running"},
		URL:       backend.URL,
		authToken: authToken,
	}
	o.mu.Unlock()
}

func TestAnEndedSessionAsksEverySpawnedInstanceToCloseItsTabs(t *testing.T) {
	for _, reason := range []string{session.LifecycleReasonRevoked, session.LifecycleReasonExpired, session.LifecycleReasonPruned} {
		t.Run(reason, func(t *testing.T) {
			o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})
			spawnedA, spawnedB, attached := &closeRecorder{}, &closeRecorder{}, &closeRecorder{}
			addInstanceOver(t, o, "inst_a", spawnedA.handler(false), "")
			addInstanceOver(t, o, "inst_b", spawnedB.handler(false), "")
			addInstanceOver(t, o, "inst_attached", attached.handler(false), "bridge-token")
			o.bindings.BindSession("ses_dead", "inst_a")

			o.SessionLifecycleHook()(session.LifecycleEvent{SessionID: "ses_dead", Reason: reason})
			o.sessionCloses.Wait()

			want := recordedClose{path: "POST " + handlers.SessionTabsClosePath, sessionID: "ses_dead", trusted: true}
			for name, rec := range map[string]*closeRecorder{"inst_a": spawnedA, "inst_b": spawnedB} {
				if calls := rec.snapshot(); len(calls) != 1 || calls[0] != want {
					t.Errorf("%s received %+v, want one %+v", name, calls, want)
				}
			}
			if calls := attached.snapshot(); len(calls) != 0 {
				t.Errorf("the attached bridge received %+v: it cannot honour the trusted hop", calls)
			}
			if _, ok := o.bindings.ResolveSession("ses_dead"); ok {
				t.Error("binding should have been cleared")
			}
		})
	}
}

func TestAHangingInstanceNeitherStallsTheHookNorOutlivesTheCloseBudget(t *testing.T) {
	previous := sessionTabsCloseBudget
	sessionTabsCloseBudget = 200 * time.Millisecond
	t.Cleanup(func() { sessionTabsCloseBudget = previous })
	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})
	hanging := &closeRecorder{}
	addInstanceOver(t, o, "inst_hang", hanging.handler(true), "")

	started := time.Now()
	o.SessionLifecycleHook()(session.LifecycleEvent{SessionID: "ses_dead", Reason: session.LifecycleReasonRevoked})
	if elapsed := time.Since(started); elapsed > 50*time.Millisecond {
		t.Fatalf("the hook took %v: the close must run off the dispatch goroutine", elapsed)
	}
	o.sessionCloses.Wait()
	if elapsed := time.Since(started); elapsed < sessionTabsCloseBudget || elapsed > sessionTabsCloseBudget+300*time.Millisecond {
		t.Fatalf("the close took %v against a hanging instance, want the %v budget", elapsed, sessionTabsCloseBudget)
	}
	if len(hanging.snapshot()) != 1 {
		t.Fatal("the hanging instance was never asked")
	}
}

func replyingCloseHandler(calls *int, mu *sync.Mutex, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*calls++
		mu.Unlock()
		_, _ = w.Write([]byte(body))
	}
}

func TestRevokeSessionReportsEachInstancesClosedAndKeptTabsAndClosesOnce(t *testing.T) {
	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})
	var mu sync.Mutex
	callsA, callsB := 0, 0
	addInstanceOver(t, o, "inst_a", replyingCloseHandler(&callsA, &mu, `{"closed":["tab_2"],"kept":[]}`), "")
	addInstanceOver(t, o, "inst_b", replyingCloseHandler(&callsB, &mu, `{"closed":["tab_1"],"kept":[{"tabId":"tab_3","reason":"locked by other-agent"}]}`), "")

	store := session.NewStore(session.Config{Enabled: true})
	store.OnLifecycle(o.SessionLifecycleHook())
	id, _, err := store.Create("agent-1", "", "")
	if err != nil {
		t.Fatal(err)
	}

	closure, ok := o.RevokeSession(id, func() bool { return store.Revoke(id) })
	if !ok {
		t.Fatal("RevokeSession reported a live session as not revoked")
	}
	if got := closure.ClosedTabIDs; len(got) != 2 || got[0] != "tab_1" || got[1] != "tab_2" {
		t.Errorf("ClosedTabIDs = %v, want [tab_1 tab_2]", got)
	}
	if got := closure.KeptTabs; len(got) != 1 || got[0] != (session.KeptTab{TabID: "tab_3", Reason: "locked by other-agent"}) {
		t.Errorf("KeptTabs = %+v, want tab_3 locked by other-agent", got)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		o.sessionCloseMu.Lock()
		_, pending := o.sessionsClosedByRevoke[id]
		o.sessionCloseMu.Unlock()
		if !pending {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	o.sessionCloses.Wait()
	mu.Lock()
	defer mu.Unlock()
	if callsA != 1 || callsB != 1 {
		t.Errorf("close requests = %d and %d, want one each: the lifecycle hook closed the revoked session's tabs again", callsA, callsB)
	}
}

func TestRevokeSessionThatDoesNotRevokeClosesNothingAndLeavesTheHookArmed(t *testing.T) {
	o := NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})
	rec := &closeRecorder{}
	addInstanceOver(t, o, "inst_a", rec.handler(false), "")

	if _, ok := o.RevokeSession("ses_missing", func() bool { return false }); ok {
		t.Fatal("RevokeSession reported a refused revoke as done")
	}
	if calls := rec.snapshot(); len(calls) != 0 {
		t.Fatalf("a refused revoke sent %+v", calls)
	}
	o.SessionLifecycleHook()(session.LifecycleEvent{SessionID: "ses_missing", Reason: session.LifecycleReasonExpired})
	o.sessionCloses.Wait()
	if calls := rec.snapshot(); len(calls) != 1 {
		t.Fatalf("the hook sent %d close requests after a refused revoke, want 1: the claim was not released", len(calls))
	}
}
