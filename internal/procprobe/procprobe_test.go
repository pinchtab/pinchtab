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
