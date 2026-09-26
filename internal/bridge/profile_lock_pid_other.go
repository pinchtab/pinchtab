//go:build !windows

package bridge

import (
	"errors"
	"fmt"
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
