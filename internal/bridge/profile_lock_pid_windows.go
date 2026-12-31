//go:build windows

package bridge

import "errors"

func executableOfPID(pid int) (string, error) {
	_ = pid
	return "", errors.New("executable lookup unsupported on windows")
}
