package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestQuarantineCorruptedProfile(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	profileDir := filepath.Join(tmp, "default")
	if err := os.MkdirAll(filepath.Join(profileDir, "Default"), 0755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	marker := filepath.Join(profileDir, "Default", "Preferences")
	if err := os.WriteFile(marker, []byte("original"), 0644); err != nil {
		t.Fatalf("write marker: %v", err)
	}

	quarantinePath, err := quarantineCorruptedProfile(profileDir, KeepAllQuarantinedProfiles)
	if err != nil {
		t.Fatalf("quarantineCorruptedProfile: %v", err)
	}
	if quarantinePath == "" {
		t.Fatal("expected non-empty quarantine path")
	}
	if !strings.HasPrefix(quarantinePath, profileDir+".quarantine-") {
		t.Fatalf("quarantine path %q should start with %q.quarantine-", quarantinePath, profileDir)
	}

	// Original marker must live in the quarantined copy, not the new empty dir.
	if _, err := os.Stat(filepath.Join(quarantinePath, "Default", "Preferences")); err != nil {
		t.Fatalf("expected marker preserved in quarantine: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected fresh profile dir empty, but original marker still present: err=%v", err)
	}

	// Fresh profile dir must exist and be writable.
	info, err := os.Stat(profileDir)
	if err != nil {
		t.Fatalf("expected recreated profile dir: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("expected directory at %s", profileDir)
	}
}

func TestQuarantineCorruptedProfile_MissingDir(t *testing.T) {
	t.Parallel()

	path, err := quarantineCorruptedProfile(filepath.Join(t.TempDir(), "does-not-exist"), KeepAllQuarantinedProfiles)
	if err != nil {
		t.Fatalf("missing dir should not error: %v", err)
	}
	if path != "" {
		t.Fatalf("missing dir should return empty quarantine path, got %q", path)
	}
}

func TestQuarantineCorruptedProfile_EmptyPath(t *testing.T) {
	t.Parallel()

	if _, err := quarantineCorruptedProfile("", KeepAllQuarantinedProfiles); err == nil {
		t.Fatal("expected error for empty profile dir")
	}
	if _, err := quarantineCorruptedProfile("   ", KeepAllQuarantinedProfiles); err == nil {
		t.Fatal("expected error for blank profile dir")
	}
}

func TestIsProfileLockError(t *testing.T) {
	t.Parallel()

	msg := "chrome failed to start: [2046:2046:0309/221021.856597:ERROR:chrome/browser/process_singleton_posix.cc:363] The profile appears to be in use by another Chromium process"
	if !isProfileLockError(msg) {
		t.Fatal("expected profile lock error to be detected")
	}
}

func stubProfileOwnerProcess(t *testing.T, profileDir string, table []osProcess) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	origTable, origRunning, origKill := processTableFunc, chromePIDIsRunning, killChromePIDsFunc
	t.Cleanup(func() {
		processTableFunc, chromePIDIsRunning, killChromePIDsFunc = origTable, origRunning, origKill
	})
	processTableFunc = func() []osProcess { return table }
	chromePIDIsRunning = func(pid int) (bool, error) { return pid == 1234, nil }
	killChromePIDsFunc = func(pids []int) int {
		t.Fatalf("killed %v, want the owner's chrome left alone", pids)
		return 0
	}
	pidFile := profileLockPath(profileDir)
	if err := os.WriteFile(pidFile, []byte("1234"), 0644); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-2 * lockStartupGrace)
	if err := os.Chtimes(pidFile, stale, stale); err != nil {
		t.Fatal(err)
	}
}

func TestProfileOwnershipReadsTheSharedProcessTable(t *testing.T) {
	profileDir := t.TempDir()
	chrome := osProcess{PID: 99, PPID: 1234, Args: []string{"/usr/bin/chromium-browser", userDataDirFlag + profileDir}}
	stubProfileOwnerProcess(t, profileDir, []osProcess{
		{PID: 1234, PPID: 1, Args: []string{"/usr/local/bin/pinchtab", "server"}},
		chrome,
		{PID: 100, PPID: 1, Args: []string{"/usr/bin/chromium-browser", userDataDirFlag + "/tmp/other"}},
	})

	processes, err := findChromeProfileProcesses(profileDir)
	want := []chromeProfileProcess{{PID: "99", Command: "/usr/bin/chromium-browser " + userDataDirFlag + profileDir}}
	if err != nil || !reflect.DeepEqual(processes, want) {
		t.Fatalf("findChromeProfileProcesses() = %#v, %v; want %#v", processes, err, want)
	}
	if owned, pid := isProfileOwnedByRunningPinchtab(profileDir); !owned || pid != 1234 {
		t.Fatalf("isProfileOwnedByRunningPinchtab() = %v, %d; want true, 1234", owned, pid)
	}
	var inUse *ProfileInUseError
	if err := CleanupOrphanedChromeProcesses(profileDir); !errors.As(err, &inUse) || inUse.OwnerPID != 1234 {
		t.Fatalf("CleanupOrphanedChromeProcesses() = %v, want ProfileInUseError owned by 1234", err)
	}
}

func TestProfileOwnershipIgnoresAReusedNonPinchtabPID(t *testing.T) {
	profileDir := t.TempDir()
	stubProfileOwnerProcess(t, profileDir, []osProcess{
		{PID: 1234, PPID: 1, Args: []string{"/usr/bin/python3", "worker.py"}},
		{PID: 99, PPID: 1234, Args: []string{"/usr/bin/chromium-browser", userDataDirFlag + profileDir}},
	})

	if owned, pid := isProfileOwnedByRunningPinchtab(profileDir); owned {
		t.Fatalf("isProfileOwnedByRunningPinchtab() = true, %d; want false for a reused pid", pid)
	}
}

func TestProcessChecksAnswerFromTheSharedTable(t *testing.T) {
	origTable := processTableFunc
	t.Cleanup(func() { processTableFunc = origTable })
	table := []osProcess{
		{PID: 1234, PPID: 1, Args: []string{"/usr/local/bin/pinchtab", "server"}},
		{PID: 4321, PPID: 1, Args: []string{"/usr/bin/python3", "worker.py"}},
	}
	tests := []struct {
		name     string
		table    []osProcess
		pid      int
		running  bool
		pinchtab bool
	}{
		{"pinchtab in table", table, 1234, true, true},
		{"other process in table", table, 4321, true, false},
		{"pid absent from table", table, 5, false, false},
		{"empty table fails closed", nil, 5, true, true},
		{"non-positive pid", table, 0, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			processTableFunc = func() []osProcess { return tt.table }
			running, err := isChromePIDRunning(tt.pid)
			if err != nil || running != tt.running {
				t.Errorf("isChromePIDRunning(%d) = %v, %v; want %v", tt.pid, running, err, tt.running)
			}
			if got := isPinchTabProcess(tt.pid); got != tt.pinchtab {
				t.Errorf("isPinchTabProcess(%d) = %v, want %v", tt.pid, got, tt.pinchtab)
			}
		})
	}
}

func TestKillProcessesDelegatesParsedPIDsToKillChromePIDs(t *testing.T) {
	origKill := killChromePIDsFunc
	t.Cleanup(func() { killChromePIDsFunc = origKill })
	var got []int
	killChromePIDsFunc = func(pids []int) int { got = pids; return len(pids) }

	err := killProcesses([]chromeProfileProcess{{PID: "12"}, {PID: "x"}, {PID: "-1"}, {PID: "34"}})

	if err != nil || !reflect.DeepEqual(got, []int{12, 34}) {
		t.Fatalf("killProcesses() = %v, killed %v; want [12 34]", err, got)
	}
}

func TestProfileOwnershipFailsClosedWithoutAProcessTable(t *testing.T) {
	profileDir := t.TempDir()
	stubProfileOwnerProcess(t, profileDir, nil)

	if _, err := findChromeProfileProcesses(profileDir); !errors.Is(err, errProcessTableUnavailable) {
		t.Fatalf("findChromeProfileProcesses() error = %v, want errProcessTableUnavailable", err)
	}
	if owned, pid := isProfileOwnedByRunningPinchtab(profileDir); !owned || pid != 1234 {
		t.Fatalf("isProfileOwnedByRunningPinchtab() = %v, %d; want true, 1234", owned, pid)
	}
	var inUse *ProfileInUseError
	if err := CleanupOrphanedChromeProcesses(profileDir); !errors.As(err, &inUse) || inUse.OwnerPID != 1234 {
		t.Fatalf("CleanupOrphanedChromeProcesses() = %v, want ProfileInUseError owned by 1234", err)
	}
}

func TestExtractChromeProfileLockPID(t *testing.T) {
	t.Parallel()

	msg := "The profile appears to be in use by another Chromium process (36) on another computer"
	pid, ok := extractChromeProfileLockPID(msg)
	if !ok {
		t.Fatal("expected pid to be parsed from profile lock error")
	}
	if pid != 36 {
		t.Fatalf("extractChromeProfileLockPID() = %d, want 36", pid)
	}
}

func TestClearStaleProfileLocksRemovesSingletonFiles(t *testing.T) {
	profileDir := t.TempDir()
	for _, name := range chromeSingletonFiles {
		if err := os.WriteFile(filepath.Join(profileDir, name), []byte("x"), 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	orig := chromeProfileProcessLister
	origPID := chromePIDIsRunning
	origMock := isProfileOwnedByRunningPinchtabMock
	chromeProfileProcessLister = func(string) ([]chromeProfileProcess, error) {
		return nil, nil
	}
	chromePIDIsRunning = func(int) (bool, error) {
		return false, nil
	}
	isProfileOwnedByRunningPinchtabMock = func(string) (bool, int) {
		return false, 0
	}
	t.Cleanup(func() {
		chromeProfileProcessLister = orig
		chromePIDIsRunning = origPID
		isProfileOwnedByRunningPinchtabMock = origMock
	})

	removed, err := clearStaleProfileLocks(profileDir, "")
	if err != nil {
		t.Fatalf("clearStaleProfileLocks() error = %v", err)
	}
	if !removed {
		t.Fatal("expected singleton files to be removed")
	}

	for _, name := range chromeSingletonFiles {
		if _, err := os.Lstat(filepath.Join(profileDir, name)); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed, got err=%v", name, err)
		}
	}
}

func TestClearStaleProfileLocksLeavesActiveProfileUntouched(t *testing.T) {
	profileDir := t.TempDir()
	lockPath := filepath.Join(profileDir, chromeSingletonFiles[0])
	if err := os.WriteFile(lockPath, []byte("x"), 0644); err != nil {
		t.Fatalf("write lock file: %v", err)
	}

	orig := chromeProfileProcessLister
	origPID := chromePIDIsRunning
	origMock := isProfileOwnedByRunningPinchtabMock
	chromeProfileProcessLister = func(string) ([]chromeProfileProcess, error) {
		return []chromeProfileProcess{{PID: "36", Command: "/usr/bin/chromium-browser --user-data-dir=" + profileDir}}, nil
	}
	chromePIDIsRunning = func(int) (bool, error) {
		return false, nil
	}
	isProfileOwnedByRunningPinchtabMock = func(string) (bool, int) {
		return true, 1234
	}
	t.Cleanup(func() {
		chromeProfileProcessLister = orig
		chromePIDIsRunning = origPID
		isProfileOwnedByRunningPinchtabMock = origMock
	})

	removed, err := clearStaleProfileLocks(profileDir, "")
	if err != nil {
		t.Fatalf("clearStaleProfileLocks() error = %v", err)
	}
	if removed {
		t.Fatal("expected active profile lock to remain in place")
	}
	if _, err := os.Lstat(lockPath); err != nil {
		t.Fatalf("expected lock file to remain, got err=%v", err)
	}
}

func TestClearStaleProfileLocksFallsBackToPIDProbe(t *testing.T) {
	profileDir := t.TempDir()
	lockPath := filepath.Join(profileDir, chromeSingletonFiles[0])
	if err := os.WriteFile(lockPath, []byte("x"), 0644); err != nil {
		t.Fatalf("write lock file: %v", err)
	}

	orig := chromeProfileProcessLister
	origPID := chromePIDIsRunning
	origMock := isProfileOwnedByRunningPinchtabMock
	chromeProfileProcessLister = func(string) ([]chromeProfileProcess, error) {
		return nil, os.ErrPermission
	}
	chromePIDIsRunning = func(pid int) (bool, error) {
		if pid != 36 {
			t.Fatalf("unexpected pid probe: got %d, want 36", pid)
		}
		return false, nil
	}
	isProfileOwnedByRunningPinchtabMock = func(string) (bool, int) {
		return false, 0
	}
	t.Cleanup(func() {
		chromeProfileProcessLister = orig
		chromePIDIsRunning = origPID
		isProfileOwnedByRunningPinchtabMock = origMock
	})

	removed, err := clearStaleProfileLocks(profileDir, "another Chromium process (36)")
	if err != nil {
		t.Fatalf("clearStaleProfileLocks() error = %v", err)
	}
	if !removed {
		t.Fatal("expected singleton file to be removed after stale pid probe")
	}
	if _, err := os.Lstat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("expected lock file to be removed, got err=%v", err)
	}
}

func TestIsProfileOwnedByRunningPinchtabTreatsPinchTabPIDWithoutChromeAsStale(t *testing.T) {
	profileDir := t.TempDir()
	pidFile := filepath.Join(profileDir, "pinchtab.pid")
	if err := os.WriteFile(pidFile, []byte("1234"), 0644); err != nil {
		t.Fatalf("write pid file: %v", err)
	}
	// Backdate the PID file so it falls outside the startup grace window.
	old := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(pidFile, old, old); err != nil {
		t.Fatalf("backdate pid file: %v", err)
	}

	origPID := chromePIDIsRunning
	origPinchTab := isPinchTabProcessFunc
	origLister := chromeProfileProcessLister
	t.Cleanup(func() {
		chromePIDIsRunning = origPID
		isPinchTabProcessFunc = origPinchTab
		chromeProfileProcessLister = origLister
	})

	chromePIDIsRunning = func(pid int) (bool, error) { return pid == 1234, nil }
	isPinchTabProcessFunc = func(pid int) bool { return pid == 1234 }
	chromeProfileProcessLister = func(path string) ([]chromeProfileProcess, error) { return nil, nil }

	owned, _ := isProfileOwnedByRunningPinchtab(profileDir)
	if owned {
		t.Fatal("expected stale pinchtab pid with no chrome to be treated as not owned")
	}
}

func TestIsProfileOwnedByRunningPinchtabKeepsLockDuringStartup(t *testing.T) {
	profileDir := t.TempDir()
	// PID file written just now — Chrome hasn't launched yet (startup window).
	if err := os.WriteFile(filepath.Join(profileDir, "pinchtab.pid"), []byte("1234"), 0644); err != nil {
		t.Fatalf("write pid file: %v", err)
	}

	origPID := chromePIDIsRunning
	origPinchTab := isPinchTabProcessFunc
	origLister := chromeProfileProcessLister
	t.Cleanup(func() {
		chromePIDIsRunning = origPID
		isPinchTabProcessFunc = origPinchTab
		chromeProfileProcessLister = origLister
	})

	chromePIDIsRunning = func(pid int) (bool, error) { return pid == 1234, nil }
	isPinchTabProcessFunc = func(pid int) bool { return pid == 1234 }
	chromeProfileProcessLister = func(path string) ([]chromeProfileProcess, error) { return nil, nil }

	owned, pid := isProfileOwnedByRunningPinchtab(profileDir)
	if !owned || pid != 1234 {
		t.Fatalf("expected lock to be held during startup window, got owned=%v pid=%d", owned, pid)
	}
}

func TestIsProfileOwnedByRunningPinchtabKeepsLockWhenChromeUsesProfile(t *testing.T) {
	profileDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(profileDir, "pinchtab.pid"), []byte("1234"), 0644); err != nil {
		t.Fatalf("write pid file: %v", err)
	}

	origPID := chromePIDIsRunning
	origPinchTab := isPinchTabProcessFunc
	origLister := chromeProfileProcessLister
	t.Cleanup(func() {
		chromePIDIsRunning = origPID
		isPinchTabProcessFunc = origPinchTab
		chromeProfileProcessLister = origLister
	})

	chromePIDIsRunning = func(pid int) (bool, error) { return pid == 1234, nil }
	isPinchTabProcessFunc = func(pid int) bool { return pid == 1234 }
	chromeProfileProcessLister = func(path string) ([]chromeProfileProcess, error) {
		return []chromeProfileProcess{{PID: "99", Command: "/usr/bin/chromium --user-data-dir=" + path}}, nil
	}

	owned, pid := isProfileOwnedByRunningPinchtab(profileDir)
	if !owned || pid != 1234 {
		t.Fatalf("expected profile with active chrome to stay locked, got owned=%v pid=%d", owned, pid)
	}
}

// M11 regression: quarantine must wait for the dying browser to release the
// profile before renaming, proceed anyway after the bounded wait times out,
// and recreate the dir with 0700.
func TestQuarantineCorruptedProfile_WaitsForBrowserExit(t *testing.T) {
	profileDir := filepath.Join(t.TempDir(), "profile")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		t.Fatal(err)
	}

	oldFind := findChromePIDsByProfileDirFunc
	oldWait := quarantineExitWait
	oldPoll := chromeExitPollInterval
	quarantineExitWait = 20 * time.Millisecond
	chromeExitPollInterval = 5 * time.Millisecond
	calls := 0
	findChromePIDsByProfileDirFunc = func(dir string) []int {
		calls++
		if calls < 2 {
			return []int{4242} // first poll: browser still holds the profile
		}
		return nil
	}
	t.Cleanup(func() {
		findChromePIDsByProfileDirFunc = oldFind
		quarantineExitWait = oldWait
		chromeExitPollInterval = oldPoll
	})

	quarantinePath, err := quarantineCorruptedProfile(profileDir, KeepAllQuarantinedProfiles)
	if err != nil {
		t.Fatalf("quarantineCorruptedProfile: %v", err)
	}
	if calls < 2 {
		t.Fatalf("expected quarantine to poll for browser exit, polls=%d", calls)
	}
	if quarantinePath == "" {
		t.Fatal("expected quarantine to proceed after the browser exited")
	}
	info, err := os.Stat(profileDir)
	if err != nil {
		t.Fatalf("recreated profile dir missing: %v", err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o700 {
		t.Fatalf("recreated profile dir perms = %o, want 0700", perm)
	}
}

func TestQuarantineCorruptedProfile_ProceedsAfterWaitTimeout(t *testing.T) {
	profileDir := filepath.Join(t.TempDir(), "profile")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		t.Fatal(err)
	}

	oldFind := findChromePIDsByProfileDirFunc
	oldWait := quarantineExitWait
	oldPoll := chromeExitPollInterval
	quarantineExitWait = 10 * time.Millisecond
	chromeExitPollInterval = 2 * time.Millisecond
	findChromePIDsByProfileDirFunc = func(dir string) []int { return []int{4242} } // never exits
	t.Cleanup(func() {
		findChromePIDsByProfileDirFunc = oldFind
		quarantineExitWait = oldWait
		chromeExitPollInterval = oldPoll
	})

	quarantinePath, err := quarantineCorruptedProfile(profileDir, KeepAllQuarantinedProfiles)
	if err != nil {
		t.Fatalf("quarantine should proceed (with a warning) after the wait times out: %v", err)
	}
	if quarantinePath == "" {
		t.Fatal("expected a quarantine path despite the timed-out wait")
	}
}

// A quarantined directory that keeps profile.json still claims to be the
// profile it was moved away from; the listing then shows two directories under
// one name and one ID.
func TestQuarantineDropsTheStaleProfileMetadata(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	profileDir := filepath.Join(tmp, "default")
	if err := os.MkdirAll(filepath.Join(profileDir, "Default"), 0755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	meta := []byte(`{"id":"prof_37a8eec1","name":"default"}`)
	if err := os.WriteFile(filepath.Join(profileDir, "profile.json"), meta, 0644); err != nil {
		t.Fatalf("setup metadata: %v", err)
	}

	quarantinePath, err := quarantineCorruptedProfile(profileDir, KeepAllQuarantinedProfiles)
	if err != nil {
		t.Fatalf("quarantineCorruptedProfile: %v", err)
	}

	if _, err := os.Stat(filepath.Join(quarantinePath, "profile.json")); !os.IsNotExist(err) {
		data, _ := os.ReadFile(filepath.Join(quarantinePath, "profile.json"))
		t.Fatalf("quarantined directory still claims a profile identity: %s", data)
	}
	if _, err := os.Stat(filepath.Join(quarantinePath, "Default")); err != nil {
		t.Fatalf("quarantine must preserve the rest of the profile: %v", err)
	}
	if _, err := os.Stat(profileDir); err != nil {
		t.Fatalf("live profile directory not recreated: %v", err)
	}
}

func TestQuarantineWithoutMetadataStillSucceeds(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	profileDir := filepath.Join(tmp, "default")
	if err := os.MkdirAll(filepath.Join(profileDir, "Default"), 0755); err != nil {
		t.Fatalf("setup: %v", err)
	}

	quarantinePath, err := quarantineCorruptedProfile(profileDir, KeepAllQuarantinedProfiles)
	if err != nil {
		t.Fatalf("quarantineCorruptedProfile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(quarantinePath, "Default")); err != nil {
		t.Fatalf("quarantined directory incomplete: %v", err)
	}
}

func TestIsQuarantinedProfileDirMatchesOnlyTheSuffix(t *testing.T) {
	tests := map[string]bool{
		"default.quarantine-1785343990": true,
		"work.quarantine-0":             true,
		"quarantine-notes":              false,
		"my-quarantine":                 false,
		"default.quarantine-":           false,
		"default.quarantine-abc":        false,
		"default.quarantine-123.backup": false,
		"default":                       false,
	}
	for name, want := range tests {
		if got := IsQuarantinedProfileDir(name); got != want {
			t.Errorf("IsQuarantinedProfileDir(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestQuarantineCorruptedProfileProducesAFlaggedName(t *testing.T) {
	profileDir := filepath.Join(t.TempDir(), "default")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		t.Fatal(err)
	}

	quarantinePath, err := quarantineCorruptedProfile(profileDir, KeepAllQuarantinedProfiles)
	if err != nil {
		t.Fatalf("quarantineCorruptedProfile: %v", err)
	}
	if !IsQuarantinedProfileDir(filepath.Base(quarantinePath)) {
		t.Fatalf("quarantine produced %q, which the listing would not flag", quarantinePath)
	}
	if IsQuarantinedProfileDir(filepath.Base(profileDir)) {
		t.Fatalf("the recreated profile dir %q must not be flagged", profileDir)
	}
}
