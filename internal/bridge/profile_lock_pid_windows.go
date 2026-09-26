//go:build windows

package bridge

import "errors"

func isChromePIDRunning(pid int) (bool, error) {
	_ = pid
	return false, nil
}

func killProcesses(processes []chromeProfileProcess) error {
	_ = processes
	return nil
}

func isPinchTabProcess(pid int) bool {
	_ = pid
	return true // Better to assume true on Windows for now to avoid accidental deletions
}

func executableOfPID(pid int) (string, error) {
	_ = pid
	return "", errors.New("executable lookup unsupported on windows")
}
