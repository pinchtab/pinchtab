//go:build !windows

package bridge

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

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
	out, err := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output() // #nosec G204 -- pid is an int argument to a static ps command, no shell expansion
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func mappedExecutableOfPID(pid int) string {
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "txt", "-Fn").Output() // #nosec G204 -- pid is an int argument to a static lsof command, no shell expansion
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
