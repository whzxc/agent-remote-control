package platform

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

var privateDirs = struct {
	sync.Mutex
	protected map[string]bool
}{protected: make(map[string]bool)}

// Why: Go's MkdirAll ignores Unix mode bits on Windows; apply an owner-only SID ACL via icacls for private state directories.
func PrivateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	privateDirs.Lock()
	defer privateDirs.Unlock()
	if privateDirs.protected[path] {
		return nil
	}
	whoami := exec.Command("whoami.exe", "/user", "/fo", "csv", "/nh")
	whoami.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	result, err := whoami.Output()
	fields := strings.Split(strings.TrimSpace(string(result)), ",")
	sid := strings.Trim(fields[len(fields)-1], "\"")
	if err != nil || !strings.HasPrefix(sid, "S-1-") {
		return errors.New("Cannot determine the local account")
	}
	acl := exec.Command("icacls.exe", path, "/inheritance:r", "/grant:r", "*"+sid+":(OI)(CI)F")
	acl.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := acl.Run(); err != nil {
		return errors.New("Cannot protect the private directory")
	}
	privateDirs.protected[path] = true
	return nil
}

var ReplaceFileHook func(from, to string) error

var replaceRetryDelays = []time.Duration{
	20 * time.Millisecond,
	40 * time.Millisecond,
	80 * time.Millisecond,
	160 * time.Millisecond,
	320 * time.Millisecond,
}

func IsTransientReplaceError(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case windows.ERROR_SHARING_VIOLATION, windows.ERROR_ACCESS_DENIED, windows.ERROR_LOCK_VIOLATION, windows.ERROR_BUSY:
		return true
	default:
		return false
	}
}

func ClassifyReplaceError(err error) string {
	if err == nil {
		return ""
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case windows.ERROR_SHARING_VIOLATION:
			return "windows-sharing-violation"
		case windows.ERROR_LOCK_VIOLATION:
			return "windows-lock-violation"
		case windows.ERROR_ACCESS_DENIED:
			return "windows-access-denied"
		case windows.ERROR_BUSY:
			return "windows-busy"
		}
	}
	if errors.Is(err, os.ErrPermission) {
		return "permission-denied"
	}
	return "io-error"
}

func ReplaceFile(from, to string) error {
	source, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		if ReplaceFileHook != nil {
			if hookErr := ReplaceFileHook(from, to); hookErr != nil {
				err = hookErr
			} else {
				err = windows.MoveFileEx(source, target, windows.MOVEFILE_REPLACE_EXISTING)
			}
		} else {
			err = windows.MoveFileEx(source, target, windows.MOVEFILE_REPLACE_EXISTING)
		}
		if err == nil || !IsTransientReplaceError(err) || attempt >= len(replaceRetryDelays) {
			return err
		}
		time.Sleep(replaceRetryDelays[attempt])
	}
}

func TryLock(file *os.File) (bool, error) { return TryFileLock(file, false) }

func TryFileLock(file *os.File, shared bool) (bool, error) {
	mode := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if !shared {
		mode |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	err := windows.LockFileEx(windows.Handle(file.Fd()), mode, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

func Lock(file *os.File, shared bool) error {
	var mode uint32
	if !shared {
		mode = windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	return windows.LockFileEx(windows.Handle(file.Fd()), mode, 0, 1, 0, &windows.Overlapped{})
}
