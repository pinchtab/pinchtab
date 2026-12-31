package bridge

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func stubExecutableOfPID(t *testing.T, lookup func(pid int) (string, error)) {
	t.Helper()
	orig := executableOfPIDFunc
	t.Cleanup(func() { executableOfPIDFunc = orig })
	executableOfPIDFunc = lookup
}

func TestRenamedOwnerBinaryCountsAsPinchtab(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	stubExecutableOfPID(t, func(pid int) (string, error) {
		switch pid {
		case 1234:
			return self, nil
		case 77:
			return "/usr/bin/python3", nil
		}
		return "", errors.New("no such process")
	})

	if !(osProcess{PID: 1234, Args: []string{"pt", "bridge"}}).isPinchtab() {
		t.Fatal("a live process running our executable under another name must count as pinchtab")
	}
	if (osProcess{PID: 77, Args: []string{"pt", "worker"}}).isPinchtab() {
		t.Fatal("a process with a foreign executable must not count as pinchtab")
	}
}

func TestPidFileOwnerRunningRenamedBinaryKeepsTheProfile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows assumes every live pid is pinchtab")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	profileDir := t.TempDir()
	stubProfileOwnerProcess(t, profileDir, []osProcess{
		{PID: 1234, PPID: 1, Args: []string{"./pt", "bridge"}},
		{PID: 99, PPID: 1234, Args: []string{"/usr/bin/chromium-browser", userDataDirFlag + profileDir}},
	})
	stubExecutableOfPID(t, func(pid int) (string, error) {
		if pid == 1234 {
			return self, nil
		}
		return "", errors.New("no such process")
	})

	if owned, pid := isProfileOwnedByRunningPinchtab(profileDir); !owned || pid != 1234 {
		t.Fatalf("isProfileOwnedByRunningPinchtab() = %v, %d; want true, 1234", owned, pid)
	}
	var inUse *ProfileInUseError
	if err := CleanupOrphanedChromeProcesses(profileDir); !errors.As(err, &inUse) || inUse.OwnerPID != 1234 {
		t.Fatalf("CleanupOrphanedChromeProcesses() = %v, want ProfileInUseError owned by 1234", err)
	}
}

func TestRunsCurrentExecutableSeesThroughASymlinkedName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable lookup unsupported on windows")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(self, filepath.Join(dir, "pt")); err != nil {
		t.Fatal(err)
	}
	for name, invoked := range map[string]string{"absolute": filepath.Join(dir, "pt"), "relative": "./pt"} {
		t.Run(name, func(t *testing.T) {
			pid := startRenamedOwnerHelper(t, dir, invoked)
			if !runsCurrentExecutable(pid) {
				exe, err := executableOfPID(pid)
				t.Fatalf("runsCurrentExecutable(%d) = false; executable %q (%v), self %q", pid, exe, err, self)
			}
		})
	}
	if runsCurrentExecutable(os.Getppid()) {
		t.Fatal("the test runner must not count as our executable")
	}
}

func startRenamedOwnerHelper(t *testing.T, dir, invoked string) int {
	t.Helper()
	cmd := exec.Command(invoked, "-test.run=^TestRenamedOwnerHelper$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PINCHTAB_RENAMED_OWNER_HELPER=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})
	return cmd.Process.Pid
}

func TestRenamedOwnerHelper(t *testing.T) {
	if os.Getenv("PINCHTAB_RENAMED_OWNER_HELPER") == "" {
		t.Skip("helper process for TestRunsCurrentExecutableSeesThroughASymlinkedName")
	}
	_, _ = io.ReadAll(os.Stdin)
}
