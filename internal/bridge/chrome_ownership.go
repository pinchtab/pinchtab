package bridge

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type osProcess struct {
	PID         int
	PPID        int
	Args        []string
	CommandLine string
}

const userDataDirFlag = "--user-data-dir="

type argMatcher struct {
	want    string
	pattern *regexp.Regexp
}

func exactArg(want string) argMatcher {
	return argMatcher{want: want, pattern: regexp.MustCompile(`(?:^|[\s"])` + regexp.QuoteMeta(want) + `(?:[\s"]|$)`)}
}

func (p osProcess) hasArg(m argMatcher) bool {
	if p.Args != nil {
		for _, arg := range p.Args {
			if arg == m.want {
				return true
			}
		}
		return false
	}
	return m.pattern.MatchString(p.CommandLine)
}

func (p osProcess) hasArgPrefix(prefix string) bool {
	if p.Args != nil {
		for _, arg := range p.Args {
			if strings.HasPrefix(arg, prefix) {
				return true
			}
		}
		return false
	}
	return strings.Contains(p.CommandLine, prefix)
}

func (p osProcess) commandLine() string {
	if p.Args != nil {
		return strings.Join(p.Args, " ")
	}
	return p.CommandLine
}

func (p osProcess) isPinchtab() bool {
	return strings.Contains(strings.ToLower(p.commandLine()), "pinchtab") || runsCurrentExecutable(p.PID)
}

var executableOfPIDFunc = executableOfPID

func runsCurrentExecutable(pid int) bool {
	if pid <= 0 {
		return false
	}
	self, err := os.Executable()
	if err != nil {
		return false
	}
	exe, err := executableOfPIDFunc(pid)
	if err != nil || exe == "" {
		return false
	}
	return resolveSymlinks(exe) == resolveSymlinks(self)
}

func resolveSymlinks(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func (p osProcess) isBrowserMain() bool {
	return !p.hasArgPrefix("--type=")
}

var (
	processTableFunc        = processTable
	killChromePIDsFunc      = killChromePIDs
	forceKillChromePIDsFunc = forceKillChromePIDs
)

var findChromePIDsByProfileDirFunc = findChromePIDsByProfileDir

func findChromePIDsByProfileDir(profileDir string) []int {
	return pidsOf(chromeUsingProfile(processTableFunc(), profileDir))
}

func killChromeByProfileDir(profileDir string) int {
	return killChromePIDs(findChromePIDsByProfileDirFunc(profileDir))
}

type ProfileInUseError struct {
	ProfileDir string
	OwnerPID   int
}

func (e *ProfileInUseError) Error() string {
	return fmt.Sprintf("profile %s is in use by running process %d; stop that process, or use another profile (pinchtab instance start --profile <name>, or profiles.defaultProfile in config)", e.ProfileDir, e.OwnerPID)
}

func CleanupOrphanedChromeProcesses(profileDir string) error {
	table := processTableFunc()
	if profileDir != "" {
		if err := reapOrphanedChrome(table, profileDir); err != nil {
			return err
		}
	}
	sweepOrphanedTempProfiles(table)
	return nil
}

func ProfileOwner(profileDir string) error {
	table := processTableFunc()
	return profileInUse(table, chromeUsingProfile(table, profileDir), profileDir)
}

func profileInUse(table, chrome []osProcess, profileDir string) error {
	if owner := profileOwnerPID(table, chrome, profileDir); owner != 0 {
		return &ProfileInUseError{ProfileDir: profileDir, OwnerPID: owner}
	}
	return nil
}

func reapOrphanedChrome(table []osProcess, profileDir string) error {
	chrome := chromeUsingProfile(table, profileDir)
	if err := profileInUse(table, chrome, profileDir); err != nil {
		return err
	}
	if len(chrome) == 0 {
		return nil
	}
	killed := killChromePIDsFunc(pidsOf(chrome))
	slog.Info("cleanup: killed orphaned chrome processes using profile", "path", profileDir, "count", killed)
	return nil
}

func sweepOrphanedTempProfiles(table []osProcess) {
	tmpDir := os.TempDir()
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		slog.Debug("cleanup: cannot read temp dir", "path", tmpDir, "err", err)
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "pinchtab-profile-") {
			continue
		}
		dir := filepath.Join(tmpDir, e.Name())
		if err := reapOrphanedChrome(table, dir); err != nil {
			slog.Debug("cleanup: kept temp profile dir of a live instance", "path", dir, "err", err)
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("cleanup: failed to remove temp profile dir", "path", dir, "err", err)
		} else {
			slog.Info("cleanup: removed orphaned temp profile dir", "path", dir)
		}
	}
}

func profileOwnerPID(table, chrome []osProcess, profileDir string) int {
	if owned, pid := isProfileOwnedByRunningPinchtabMock(profileDir); owned {
		return pid
	}
	if _, err := os.Stat(profileLockPath(profileDir)); err == nil {
		return 0
	}
	for _, p := range chrome {
		if p.isBrowserMain() && parentIsLivePinchtab(table, p) {
			return p.PPID
		}
	}
	return 0
}

func parentIsLivePinchtab(table []osProcess, p osProcess) bool {
	if p.PPID <= 1 {
		return false
	}
	for _, candidate := range table {
		if candidate.PID == p.PPID {
			return candidate.isPinchtab()
		}
	}
	return false
}

func KillDescendantChrome() int {
	table := processTableFunc()
	parents := make(map[int]int, len(table))
	for _, p := range table {
		parents[p.PID] = p.PPID
	}
	var pids []int
	for _, p := range table {
		if p.hasArgPrefix(userDataDirFlag) && descendsFrom(parents, p.PID, os.Getpid()) {
			pids = append(pids, p.PID)
		}
	}
	if len(pids) == 0 {
		return 0
	}
	killed := forceKillChromePIDsFunc(pids)
	slog.Info("shutdown: killed own chrome processes", "count", killed)
	return killed
}

func descendsFrom(parents map[int]int, pid, ancestor int) bool {
	for hops := 0; pid > 0 && hops < len(parents); hops++ {
		pid = parents[pid]
		if pid == ancestor {
			return true
		}
	}
	return false
}

func chromeUsingProfile(table []osProcess, profileDir string) []osProcess {
	userDataDir := exactArg(userDataDirFlag + profileDir)
	var matched []osProcess
	for _, p := range table {
		if p.PID != os.Getpid() && p.hasArg(userDataDir) {
			matched = append(matched, p)
		}
	}
	return matched
}

func pidsOf(processes []osProcess) []int {
	pids := make([]int, 0, len(processes))
	for _, p := range processes {
		pids = append(pids, p.PID)
	}
	return pids
}
