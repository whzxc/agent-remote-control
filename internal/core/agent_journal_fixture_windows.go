//go:build arcfixture && windows

package core

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

func fixtureErrnoFromCode(code string) error {
	switch code {
	case "ERROR_SHARING_VIOLATION":
		return windows.ERROR_SHARING_VIOLATION
	case "ERROR_ACCESS_DENIED":
		return windows.ERROR_ACCESS_DENIED
	case "ERROR_LOCK_VIOLATION":
		return windows.ERROR_LOCK_VIOLATION
	default:
		if code != "" {
			return errors.New(code)
		}
		return windows.ERROR_SHARING_VIOLATION
	}
}

func holdWindowsExclusiveDeleteLock(path string, duration time.Duration, done chan<- error) error {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	// Why: Omitting FILE_SHARE_DELETE reproduces real Windows MoveFileEx(MOVEFILE_REPLACE_EXISTING) sharing denials without deleting or mutating ACLs.
	handle, err := windows.CreateFile(
		ptr,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return err
	}
	go func() {
		time.Sleep(duration)
		done <- windows.CloseHandle(handle)
	}()
	return nil
}
