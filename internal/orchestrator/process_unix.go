//go:build !windows

package orchestrator

import (
	"os/exec"
	"syscall"

	"github.com/pinchtab/pinchtab/internal/procprobe"
)

func setProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessGroup(pid int, sig syscall.Signal) error {
	return syscall.Kill(-pid, sig)
}

func processAlive(pid int) bool {
	return procprobe.SignalZeroAlive(syscall.Kill(pid, syscall.Signal(0)))
}

const sigTERM = syscall.SIGTERM

const sigKILL = syscall.SIGKILL
