package procprobe

import (
	"fmt"
	"syscall"
	"testing"
)

func TestSignalZeroAlive(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, true},
		{syscall.EPERM, true},
		{fmt.Errorf("kill: %w", syscall.EPERM), true},
		{syscall.ESRCH, false},
		{fmt.Errorf("kill: %w", syscall.ESRCH), false},
	} {
		if got := SignalZeroAlive(tc.err); got != tc.want {
			t.Errorf("SignalZeroAlive(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestSignalZeroAliveReadsAnotherUsersProcessAsAlive(t *testing.T) {
	if syscall.Getuid() == 0 {
		t.Skip("root may signal every process, so no EPERM arises")
	}
	if err := syscall.Kill(1, 0); !SignalZeroAlive(err) {
		t.Errorf("pid 1 is running under another user and read as dead: %v", err)
	}
}
