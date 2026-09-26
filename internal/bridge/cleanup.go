//go:build !windows

package bridge

import (
	"bytes"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func processTable() []osProcess {
	if table := processTableViaProc(); table != nil {
		return table
	}
	return processTableViaPS()
}

func processTableViaProc() []osProcess {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var table []osProcess
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 || !e.IsDir() {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		ppid, ok := ppidFromProcStat(stat)
		if !ok {
			continue
		}
		cmdline, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		args := []string{}
		for _, arg := range bytes.Split(bytes.TrimRight(cmdline, "\x00"), []byte{0}) {
			args = append(args, string(arg))
		}
		table = append(table, osProcess{PID: pid, PPID: ppid, Args: args})
	}
	return table
}

func ppidFromProcStat(stat []byte) (int, bool) {
	afterComm := bytes.LastIndexByte(stat, ')')
	if afterComm < 0 {
		return 0, false
	}
	fields := strings.Fields(string(stat[afterComm+1:]))
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	return ppid, err == nil
}

func processTableViaPS() []osProcess {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,args=").Output()
	if err != nil {
		return nil
	}
	var table []osProcess
	for _, line := range strings.Split(string(out), "\n") {
		pidField, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		ppidField, args, _ := strings.Cut(strings.TrimSpace(rest), " ")
		pid, pidErr := strconv.Atoi(pidField)
		ppid, ppidErr := strconv.Atoi(ppidField)
		if pidErr != nil || ppidErr != nil || pid <= 0 {
			continue
		}
		table = append(table, osProcess{PID: pid, PPID: ppid, CommandLine: strings.TrimSpace(args)})
	}
	return table
}

func forceKillChromePIDs(pids []int) int {
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	return len(pids)
}

func killChromePIDs(pids []int) int {
	if len(pids) == 0 {
		return 0
	}
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}

	time.Sleep(500 * time.Millisecond)

	for _, pid := range pids {
		if err := syscall.Kill(pid, 0); err != nil {
			continue
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err == nil {
			slog.Info("cleanup: force-killed chrome process", "pid", pid)
		}
	}
	return len(pids)
}

// Sends SIGTERM without escalating to SIGKILL.
func terminateChromeByProfileDir(profileDir string) int {
	pids := findChromePIDsByProfileDirFunc(profileDir)
	for _, pid := range pids {
		if err := syscall.Kill(pid, syscall.SIGTERM); err == nil {
			slog.Info("cleanup: SIGTERM chrome process", "pid", pid)
		}
	}
	return len(pids)
}
