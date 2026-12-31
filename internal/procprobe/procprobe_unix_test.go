//go:build !windows

package procprobe

import (
	"syscall"
	"testing"
)

func TestSignalZeroAliveReadsAnotherUsersProcessAsAlive(t *testing.T) {
	if syscall.Getuid() == 0 {
		t.Skip("root may signal every process, so no EPERM arises")
	}
	if err := syscall.Kill(1, 0); !SignalZeroAlive(err) {
		t.Errorf("pid 1 is running under another user and read as dead: %v", err)
	}
}
