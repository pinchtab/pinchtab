//go:build windows

package bridge

import (
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
)

const processTablePowerShellScript = `Get-CimInstance Win32_Process |
ForEach-Object { "$($_.ProcessId)` + "`t" + `$($_.ParentProcessId)` + "`t" + `$($_.CommandLine)" }`

func processTable() []osProcess {
	out, err := exec.Command("powershell", "-NoProfile", "-Command", processTablePowerShellScript).Output()
	if err != nil {
		return nil
	}
	var table []osProcess
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.SplitN(strings.TrimRight(line, "\r"), "\t", 3)
		if len(fields) < 2 {
			continue
		}
		pid, pidErr := strconv.Atoi(strings.TrimSpace(fields[0]))
		ppid, ppidErr := strconv.Atoi(strings.TrimSpace(fields[1]))
		if pidErr != nil || ppidErr != nil || pid <= 0 {
			continue
		}
		p := osProcess{PID: pid, PPID: ppid}
		if len(fields) == 3 {
			p.CommandLine = fields[2]
		}
		table = append(table, p)
	}
	return table
}

func killChromePIDs(pids []int) int {
	killed := 0
	for _, pid := range pids {
		// #nosec G204 -- pid is an int, not user-controlled string
		cmd := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid))
		if cmd.Run() == nil {
			killed++
			slog.Info("cleanup: killed chrome process", "pid", pid)
		}
	}
	return killed
}

func forceKillChromePIDs(pids []int) int {
	return killChromePIDs(pids)
}

// taskkill without /F (no SIGKILL escalation).
func terminateChromeByProfileDir(profileDir string) int {
	pids := findChromePIDsByProfileDirFunc(profileDir)
	for _, pid := range pids {
		// #nosec G204 -- pid is an int, not user-controlled string
		cmd := exec.Command("taskkill", "/PID", strconv.Itoa(pid))
		if err := cmd.Run(); err == nil {
			slog.Info("cleanup: taskkill chrome process", "pid", pid)
		}
	}
	return len(pids)
}
