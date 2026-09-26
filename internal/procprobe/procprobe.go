package procprobe

import (
	"errors"
	"syscall"
)

// SignalZeroAlive reads the error of kill(pid, 0). EPERM means the process
// exists but belongs to another user, so it is alive.
func SignalZeroAlive(err error) bool {
	return err == nil || errors.Is(err, syscall.EPERM)
}
