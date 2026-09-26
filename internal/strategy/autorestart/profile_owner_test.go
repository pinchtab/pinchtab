package autorestart

import (
	"context"
	"testing"
	"time"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/orchestrator"
)

func TestRestartWaitsForProfileOwnerWithoutSpendingAttempts(t *testing.T) {
	origLaunch, origPoll := launchManaged, profileReleasePoll
	t.Cleanup(func() { launchManaged, profileReleasePoll = origLaunch, origPoll })
	profileReleasePoll = time.Millisecond

	ownerAlivePolls := 5
	launches := 0
	launchManaged = func(_ *orchestrator.Orchestrator, name, _ string, headless bool, _ []string) (*bridge.Instance, error) {
		launches++
		if ownerAlivePolls > 0 {
			ownerAlivePolls--
			return nil, &bridge.ProfileInUseError{ProfileDir: name, OwnerPID: 4321}
		}
		return &bridge.Instance{ID: "inst_after_owner", Headless: headless}, nil
	}

	s := New(AutorestartConfig{ProfileName: "default", MaxRestarts: -1})
	s.orch = orchestrator.NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})
	s.ctx, s.cancel = context.WithCancel(context.Background())
	defer s.cancel()
	s.restartCount = 1
	s.restarting = true

	s.restartInstance()

	if launches != 6 {
		t.Fatalf("launches = %d, want 5 refused while the owner lived and 1 after", launches)
	}
	if s.instanceID != "inst_after_owner" || s.restarting || s.restartCount != 1 {
		t.Fatalf("instanceID=%q restarting=%v restartCount=%d", s.instanceID, s.restarting, s.restartCount)
	}
}

func TestLaunchInitialStopsWaitingForProfileOwnerOnShutdown(t *testing.T) {
	origLaunch := launchManaged
	t.Cleanup(func() { launchManaged = origLaunch })
	launchManaged = func(*orchestrator.Orchestrator, string, string, bool, []string) (*bridge.Instance, error) {
		return nil, &bridge.ProfileInUseError{ProfileDir: "default", OwnerPID: 4321}
	}

	s := New(AutorestartConfig{ProfileName: "default"})
	s.orch = orchestrator.NewOrchestratorWithRunner(t.TempDir(), &mockRunner{portAvail: true})
	s.ctx, s.cancel = context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() { s.launchInitial(); close(done) }()
	s.cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("launchInitial kept waiting on the profile owner after shutdown")
	}
	if s.instanceID != "" {
		t.Fatalf("instanceID = %q, want none", s.instanceID)
	}
}
