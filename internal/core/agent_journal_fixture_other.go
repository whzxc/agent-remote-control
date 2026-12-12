//go:build arcfixture && !windows

package core

import (
	"errors"
	"syscall"
	"time"
)

func fixtureErrnoFromCode(code string) error {
	switch code {
	case "ERROR_ACCESS_DENIED":
		return syscall.EACCES
	case "ERROR_SHARING_VIOLATION", "ERROR_LOCK_VIOLATION":
		return syscall.EBUSY
	default:
		if code != "" {
			return errors.New(code)
		}
		return syscall.EBUSY
	}
}

func holdWindowsExclusiveDeleteLock(string, time.Duration, chan<- error) error {
	return errors.New("WINDOWS_HANDLE_TEST_UNSUPPORTED_ON_NON_WINDOWS")
}
