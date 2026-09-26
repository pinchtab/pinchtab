//go:build !windows

package bridge

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func isChromePIDRunning(pid int) (bool, error) {
	if pid <= 0 {
		return false, nil
	}
	err := syscall.Kill(pid, syscall.Signal(0))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	if errors.Is(err, syscall.EPERM) {
		return true, nil
	}
	return false, err
}

func killProcesses(processes []chromeProfileProcess) error {
	for _, proc := range processes {
		var pid int
		if _, err := fmt.Sscanf(proc.PID, "%d", &pid); err != nil {
			continue
		}
		if pid <= 0 {
			continue
		}
		// Straight to SIGKILL: in this stale-recovery path, being aggressive
		// is better to ensure the next startup succeeds.
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	time.Sleep(100 * time.Millisecond)
	return nil
}

func isPinchTabProcess(pid int) bool {
	if pid <= 0 {
		return false
	}
	table := processTableFunc()
	if len(table) == 0 {
		return true
	}
	for _, p := range table {
		if p.PID == pid {
			return p.isPinchtab()
		}
	}
	return false
}

func executableOfPID(pid int) (string, error) {
	exe, err := reportedExecutableOfPID(pid)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(exe) {
		return "", fmt.Errorf("pid %d executable %q is not an absolute path", pid, exe)
	}
	return exe, nil
}

// ps reports comm as invoked, so a binary started as ./pt is only identified
// by the text mapping lsof reads where there is no /proc.
func reportedExecutableOfPID(pid int) (string, error) {
	if exe, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe"); err == nil {
		return exe, nil
	}
	if exe := mappedExecutableOfPID(pid); exe != "" {
		return exe, nil
	}
	out, err := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func mappedExecutableOfPID(pid int) string {
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "txt", "-Fn").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "n/") {
			return line[1:]
		}
	}
	return ""
}
