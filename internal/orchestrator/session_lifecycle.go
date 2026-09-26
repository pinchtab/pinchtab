package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/pinchtab/pinchtab/internal/activity"
	"github.com/pinchtab/pinchtab/internal/handlers"
	"github.com/pinchtab/pinchtab/internal/session"
)

var sessionTabsCloseBudget = 10 * time.Second

const (
	sessionCloseSlots         = 4
	sessionCloseShutdownGrace = 5 * time.Second
)

func (o *Orchestrator) SessionLifecycleHook() session.LifecycleHook {
	if o == nil {
		return func(session.LifecycleEvent) {}
	}
	return func(evt session.LifecycleEvent) {
		if evt.SessionID == "" {
			return
		}
		o.bindings.ClearSession(evt.SessionID)
		if o.takeRevokeClaim(evt.SessionID) {
			return
		}
		ctx, slots, ok := o.beginSessionClose()
		if !ok {
			return
		}
		go func() {
			defer o.sessionCloses.Done()
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-slots }()
			o.closeEndedSessionTabs(ctx, evt.SessionID)
		}()
	}
}

// RevokeSession runs revoke and, when it succeeds, closes the session's tabs before
// returning, so the caller can report what was closed and what was kept. The session
// is claimed first, so the lifecycle hook the revoke fires skips it and no tab is
// closed twice.
func (o *Orchestrator) RevokeSession(sessionID string, revoke func() bool) (session.TabsClosure, bool) {
	o.claimRevoke(sessionID)
	if !revoke() {
		o.takeRevokeClaim(sessionID)
		return session.EmptyTabsClosure(), false
	}
	ctx, _, ok := o.beginSessionClose()
	if !ok {
		return session.EmptyTabsClosure(), true
	}
	defer o.sessionCloses.Done()
	return o.closeEndedSessionTabs(ctx, sessionID), true
}

func (o *Orchestrator) claimRevoke(sessionID string) {
	o.sessionCloseMu.Lock()
	defer o.sessionCloseMu.Unlock()
	if o.sessionsClosedByRevoke == nil {
		o.sessionsClosedByRevoke = make(map[string]struct{})
	}
	o.sessionsClosedByRevoke[sessionID] = struct{}{}
}

func (o *Orchestrator) takeRevokeClaim(sessionID string) bool {
	o.sessionCloseMu.Lock()
	defer o.sessionCloseMu.Unlock()
	if _, claimed := o.sessionsClosedByRevoke[sessionID]; !claimed {
		return false
	}
	delete(o.sessionsClosedByRevoke, sessionID)
	return true
}

func (o *Orchestrator) beginSessionClose() (context.Context, chan struct{}, bool) {
	o.sessionCloseMu.Lock()
	defer o.sessionCloseMu.Unlock()
	if o.sessionClosesEnded {
		return nil, nil, false
	}
	if o.sessionCloseCtx == nil {
		o.sessionCloseCtx, o.cancelSessionCloses = context.WithCancel(context.Background())
		o.sessionCloseSlotSem = make(chan struct{}, sessionCloseSlots)
	}
	o.sessionCloses.Add(1)
	return o.sessionCloseCtx, o.sessionCloseSlotSem, true
}

func (o *Orchestrator) endSessionCloses() {
	o.sessionCloseMu.Lock()
	defer o.sessionCloseMu.Unlock()
	o.sessionClosesEnded = true
	if o.cancelSessionCloses != nil {
		o.cancelSessionCloses()
	}
}

func (o *Orchestrator) closeEndedSessionTabs(parent context.Context, sessionID string) session.TabsClosure {
	o.mu.RLock()
	var targets []*InstanceInternal
	for _, inst := range o.instances {
		if inst.Status == "running" && instanceIsActive(inst) && o.hopIsTrusted(inst) {
			snapshot := *inst
			targets = append(targets, &snapshot)
		}
	}
	o.mu.RUnlock()

	ctx, cancel := context.WithTimeout(parent, sessionTabsCloseBudget)
	defer cancel()
	header := http.Header{}
	header.Set(activity.HeaderPTSessionID, sessionID)
	closure := session.EmptyTabsClosure()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, inst := range targets {
		wg.Add(1)
		go func(inst *InstanceInternal) {
			defer wg.Done()
			reply, err := o.closeInstanceSessionTabs(ctx, inst, header)
			if err != nil {
				slog.Warn("could not close an ended session's tabs", "sessionId", sessionID, "instanceId", inst.ID, "err", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			closure.ClosedTabIDs = append(closure.ClosedTabIDs, reply.Closed...)
			closure.KeptTabs = append(closure.KeptTabs, reply.Kept...)
		}(inst)
	}
	wg.Wait()
	sort.Strings(closure.ClosedTabIDs)
	sort.Slice(closure.KeptTabs, func(i, j int) bool { return closure.KeptTabs[i].TabID < closure.KeptTabs[j].TabID })
	return closure
}

type instanceSessionTabsReply struct {
	Closed []string          `json:"closed"`
	Kept   []session.KeptTab `json:"kept"`
}

func (o *Orchestrator) closeInstanceSessionTabs(ctx context.Context, inst *InstanceInternal, header http.Header) (instanceSessionTabsReply, error) {
	var reply instanceSessionTabsReply
	resp, err := o.instanceRequest(ctx, http.MethodPost, inst, handlers.SessionTabsClosePath, header)
	if err != nil {
		return reply, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return reply, fmt.Errorf("status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		return reply, fmt.Errorf("decode reply: %w", err)
	}
	return reply, nil
}
