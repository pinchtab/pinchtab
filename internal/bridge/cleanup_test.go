package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type fakeProcesses struct {
	killed      []int
	forceKilled []int
}

func withFakeProcesses(t *testing.T, table []osProcess, ownedBy int) *fakeProcesses {
	t.Helper()
	origTable, origKill, origForce, origOwned := processTableFunc, killChromePIDsFunc, forceKillChromePIDsFunc, isProfileOwnedByRunningPinchtabMock
	fake := &fakeProcesses{}
	processTableFunc = func() []osProcess { return table }
	killChromePIDsFunc = func(pids []int) int { fake.killed = append(fake.killed, pids...); return len(pids) }
	forceKillChromePIDsFunc = func(pids []int) int { fake.forceKilled = append(fake.forceKilled, pids...); return len(pids) }
	isProfileOwnedByRunningPinchtabMock = func(string) (bool, int) { return ownedBy != 0, ownedBy }
	t.Cleanup(func() {
		processTableFunc, killChromePIDsFunc, forceKillChromePIDsFunc, isProfileOwnedByRunningPinchtabMock = origTable, origKill, origForce, origOwned
	})
	return fake
}

func withTempRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, root)
	}
	return root
}

func chromeMain(pid, ppid int, profileDir string) osProcess {
	return osProcess{PID: pid, PPID: ppid, Args: []string{"chrome", "--user-data-dir=" + profileDir}}
}

func chromeRenderer(pid, ppid int, profileDir string) osProcess {
	return osProcess{PID: pid, PPID: ppid, Args: []string{"chrome", "--type=renderer", "--user-data-dir=" + profileDir}}
}

func pinchtabProcess(pid int) osProcess {
	return osProcess{PID: pid, PPID: 1, Args: []string{"pinchtab", "bridge"}}
}

func TestCleanupSparesChromeWithLiveParentAndNamesOwner(t *testing.T) {
	withTempRoot(t)
	profile := t.TempDir()
	fake := withFakeProcesses(t, []osProcess{
		pinchtabProcess(400),
		chromeMain(500, 400, profile),
		chromeRenderer(501, 500, profile),
	}, 0)

	err := CleanupOrphanedChromeProcesses(profile)

	var inUse *ProfileInUseError
	if !errors.As(err, &inUse) || inUse.OwnerPID != 400 {
		t.Fatalf("want ProfileInUseError naming owner 400, got %v", err)
	}
	if len(fake.killed) != 0 {
		t.Fatalf("live instance's chrome was killed: %v", fake.killed)
	}
}

func TestCleanupKillsOrphanedChrome(t *testing.T) {
	withTempRoot(t)
	profile := t.TempDir()
	fake := withFakeProcesses(t, []osProcess{
		chromeMain(500, 1, profile),
		chromeRenderer(501, 500, profile),
	}, 0)

	if err := CleanupOrphanedChromeProcesses(profile); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fake.killed, []int{500, 501}) {
		t.Fatalf("killed %v, want [500 501]", fake.killed)
	}
}

func TestCleanupKillsChromeOfDeadRecordedOwnerEvenUnderLiveReaper(t *testing.T) {
	withTempRoot(t)
	profile := t.TempDir()
	if err := os.WriteFile(profileLockPath(profile), []byte("999999"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := withFakeProcesses(t, []osProcess{
		pinchtabProcess(300),
		chromeMain(500, 300, profile),
	}, 0)

	if err := CleanupOrphanedChromeProcesses(profile); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fake.killed, []int{500}) {
		t.Fatalf("killed %v, want [500]", fake.killed)
	}
}

func TestCleanupKillsChromeAdoptedByNonPinchtabParent(t *testing.T) {
	for name, parent := range map[string]osProcess{
		"linux subreaper":       {PID: 500, PPID: 1, Args: []string{"/usr/lib/systemd/systemd", "--user"}},
		"reused windows parent": {PID: 500, PPID: 4, CommandLine: `C:\Windows\explorer.exe`},
	} {
		t.Run(name, func(t *testing.T) {
			withTempRoot(t)
			profile := t.TempDir()
			fake := withFakeProcesses(t, []osProcess{parent, chromeMain(600, 500, profile)}, 0)

			if err := CleanupOrphanedChromeProcesses(profile); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(fake.killed, []int{600}) {
				t.Fatalf("killed %v, want the adopted orphan [600]", fake.killed)
			}
		})
	}
}

func TestCleanupRefusesProfileOfLiveRecordedOwner(t *testing.T) {
	withTempRoot(t)
	profile := t.TempDir()
	fake := withFakeProcesses(t, []osProcess{chromeMain(500, 1, profile)}, 777)

	var inUse *ProfileInUseError
	if err := CleanupOrphanedChromeProcesses(profile); !errors.As(err, &inUse) || inUse.OwnerPID != 777 {
		t.Fatalf("want ProfileInUseError naming owner 777, got %v", err)
	}
	if len(fake.killed) != 0 {
		t.Fatalf("live instance's chrome was killed: %v", fake.killed)
	}
}

func TestCleanupKeepsLiveTempProfileAndReapsOrphanedOne(t *testing.T) {
	root := withTempRoot(t)
	live := filepath.Join(root, "pinchtab-profile-live")
	orphan := filepath.Join(root, "pinchtab-profile-orphan")
	for _, dir := range []string{live, orphan} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fake := withFakeProcesses(t, []osProcess{
		pinchtabProcess(400),
		chromeMain(500, 400, live),
		chromeMain(600, 1, orphan),
	}, 0)

	if err := CleanupOrphanedChromeProcesses(""); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fake.killed, []int{600}) {
		t.Fatalf("killed %v, want only the orphan [600]", fake.killed)
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatalf("live instance's temp profile was removed: %v", err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphaned temp profile was kept: %v", err)
	}
}

func TestKillDescendantChromeLeavesOtherInstancesRunning(t *testing.T) {
	self := os.Getpid()
	fake := withFakeProcesses(t, []osProcess{
		{PID: self, PPID: 1},
		{PID: 600, PPID: self, Args: []string{"pinchtab", "bridge"}},
		chromeMain(700, 600, "/profiles/mine"),
		chromeRenderer(701, 700, "/profiles/mine"),
		pinchtabProcess(900),
		chromeMain(800, 900, "/profiles/theirs"),
	}, 0)

	KillDescendantChrome()

	if !slices.Equal(fake.forceKilled, []int{700, 701}) {
		t.Fatalf("force-killed %v, want only own chrome [700 701]", fake.forceKilled)
	}
}

func TestHasArgMatchesWholeUserDataDirOnly(t *testing.T) {
	argv := osProcess{Args: []string{"/Applications/Chrome", "--user-data-dir=/var/lib/pt/profile10"}}
	line := osProcess{CommandLine: "/Applications/Chrome --user-data-dir=/Users/a/Application Support/pt/profile10 --no-first-run"}

	if argv.hasArg(exactArg("--user-data-dir=/var/lib/pt/profile1")) {
		t.Fatal("argv: profile1 matched profile10")
	}
	if !argv.hasArg(exactArg("--user-data-dir=/var/lib/pt/profile10")) {
		t.Fatal("argv: exact profile10 did not match")
	}
	if line.hasArg(exactArg("--user-data-dir=/Users/a/Application Support/pt/profile1")) {
		t.Fatal("command line: profile1 matched profile10")
	}
	if !line.hasArg(exactArg("--user-data-dir=/Users/a/Application Support/pt/profile10")) {
		t.Fatal("command line: exact profile10 with a space in its path did not match")
	}
}

func TestProfileOwnerNamesTheLiveOwner(t *testing.T) {
	profile := t.TempDir()
	fake := withFakeProcesses(t, []osProcess{
		pinchtabProcess(400),
		chromeMain(500, 400, profile),
	}, 0)

	var inUse *ProfileInUseError
	if err := ProfileOwner(profile); !errors.As(err, &inUse) || inUse.OwnerPID != 400 {
		t.Fatalf("want ProfileInUseError naming owner 400, got %v", err)
	}
	if len(fake.killed) != 0 || len(fake.forceKilled) != 0 {
		t.Fatalf("owner check killed %v / %v", fake.killed, fake.forceKilled)
	}
}

func TestProfileOwnerLeavesOrphanedChromeAlive(t *testing.T) {
	profile := t.TempDir()
	fake := withFakeProcesses(t, []osProcess{
		chromeMain(500, 1, profile),
		chromeRenderer(501, 500, profile),
	}, 0)

	if err := ProfileOwner(profile); err != nil {
		t.Fatalf("orphaned chrome has no live owner, got %v", err)
	}
	if len(fake.killed) != 0 || len(fake.forceKilled) != 0 {
		t.Fatalf("owner check killed %v / %v", fake.killed, fake.forceKilled)
	}
}
