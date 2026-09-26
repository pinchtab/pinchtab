package orchestrator

import (
	"errors"
	"testing"

	"github.com/pinchtab/pinchtab/internal/bridge"
)

func stubProfileOwner(t *testing.T, check func(string) error) {
	t.Helper()
	orig := profileOwnerCheck
	profileOwnerCheck = check
	t.Cleanup(func() { profileOwnerCheck = orig })
}

func TestLaunchRefusesAProfileHeldByAnotherProcess(t *testing.T) {
	old := processAliveFunc
	processAliveFunc = func(pid int) bool { return pid > 0 }
	defer func() { processAliveFunc = old }()
	stubPortAvailability(t, func(int) bool { return true })

	held := &bridge.ProfileInUseError{ProfileDir: "/profiles/default", OwnerPID: 4321}
	stubProfileOwner(t, func(string) error { return held })
	runner := &mockRunner{portAvail: true}
	o := NewOrchestratorWithRunner(t.TempDir(), runner)

	_, err := o.Launch("default", "9001", true, nil)
	var inUse *bridge.ProfileInUseError
	if !errors.As(err, &inUse) {
		t.Fatalf("want ProfileInUseError, got %v", err)
	}
	if runner.runCalled {
		t.Fatal("a held profile still spawned a bridge")
	}
	listed := o.List()
	if len(listed) != 1 || listed[0].Status != "error" || listed[0].Error != held.Error() {
		t.Fatalf("/instances should carry the owner remedy, got %+v", listed)
	}
	if reason, blocked := o.LaunchBlockedReason(); !blocked || reason != held.Error() {
		t.Fatalf("LaunchBlockedReason = %q, %v", reason, blocked)
	}

	if _, err := o.Launch("default", "9001", true, nil); !errors.As(err, &inUse) {
		t.Fatalf("second blocked launch: %v", err)
	}
	if n := len(o.List()); n != 1 {
		t.Fatalf("repeated blocked launches must not pile up records, got %d", n)
	}

	stubProfileOwner(t, func(string) error { return nil })
	if _, err := o.Launch("default", "9001", true, nil); err != nil {
		t.Fatalf("launch after the owner exited: %v", err)
	}
	if _, blocked := o.LaunchBlockedReason(); blocked {
		t.Fatal("the blocked record outlived a successful launch")
	}
	if listed := o.List(); len(listed) != 1 || listed[0].Status == "error" {
		t.Fatalf("want only the launched instance, got %+v", listed)
	}
}
