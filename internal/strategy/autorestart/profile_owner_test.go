package autorestart

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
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

func holdProfileWithAPinchtabProcess(t *testing.T, profileDir string) int {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a unix process table")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(t.TempDir(), "pinchtab-owner")
	if err := os.Symlink(self, owner); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(owner, "-test.run=^TestProfileOwnerHelper$") // #nosec G204 -- re-executes this test binary with fixed arguments.
	cmd.Env = append(os.Environ(), "PINCHTAB_PROFILE_OWNER_HELPER=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Wait() })
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profileDir, "pinchtab.pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestProfileOwnerHelper(t *testing.T) {
	if os.Getenv("PINCHTAB_PROFILE_OWNER_HELPER") == "" {
		t.Skip("helper process for holdProfileWithAPinchtabProcess")
	}
	_, _ = io.ReadAll(os.Stdin)
}

func TestProxiedRequestAnswersPromptlyWithTheProfileOwnerRemedy(t *testing.T) {
	baseDir := t.TempDir()
	profileDir := filepath.Join(baseDir, "default")
	ownerPID := holdProfileWithAPinchtabProcess(t, profileDir)
	held := &bridge.ProfileInUseError{ProfileDir: profileDir, OwnerPID: ownerPID}

	o := orchestrator.NewOrchestratorWithRunner(baseDir, &mockRunner{portAvail: true})
	if _, err := o.Launch("default", "9001", true, nil); err == nil || err.Error() != held.Error() {
		t.Fatalf("launch with a held profile: %v", err)
	}

	s := New(AutorestartConfig{ProfileName: "default"})
	s.orch = o
	started := time.Now()
	target, status, err := s.ensureRunning(httptest.NewRequest(http.MethodGet, "/snapshot", nil))
	elapsed := time.Since(started)

	if target != "" || status != http.StatusServiceUnavailable || err == nil || err.Error() != held.Error() {
		t.Fatalf("ensureRunning = %q, %d, %v; want 503 with %q", target, status, err, held.Error())
	}
	if elapsed > instanceReadyWait/4 {
		t.Fatalf("answered after %s; a held profile must not wait out the %s readiness window", elapsed, instanceReadyWait)
	}
}
