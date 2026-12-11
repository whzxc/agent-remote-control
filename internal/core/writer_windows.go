package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	rstrtmgrDLL             = windows.NewLazySystemDLL("rstrtmgr.dll")
	procRmStartSession      = rstrtmgrDLL.NewProc("RmStartSession")
	procRmRegisterResources = rstrtmgrDLL.NewProc("RmRegisterResources")
	procRmGetList           = rstrtmgrDLL.NewProc("RmGetList")
	procRmEndSession        = rstrtmgrDLL.NewProc("RmEndSession")
)

type rmUniqueProcess struct {
	ProcessID        uint32
	ProcessStartTime windows.Filetime
}

type rmProcessInfo struct {
	Process     rmUniqueProcess
	AppName     [256]uint16
	ServiceName [64]uint16
	AppType     uint32
	AppStatus   uint32
	TSSessionID uint32
	Restartable int32
}

type windowsWriterQuery struct {
	ctx    context.Context
	path   string
	result chan []object
}

var windowsWriterQueries = sync.OnceValue(func() chan<- windowsWriterQuery {
	queries := make(chan windowsWriterQuery)
	go func() {
		// Why: Restart Manager retains completion and event handles on each calling OS thread until that thread exits.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		for query := range queries {
			if query.ctx.Err() == nil {
				query.result <- lookupWindowsWriterProcesses(query.path)
			}
		}
	}()
	return queries
})

func windowsWriterProcesses(ctx context.Context, path string) []object {
	if path == "" || ctx.Err() != nil {
		return []object{}
	}
	query := windowsWriterQuery{ctx: ctx, path: path, result: make(chan []object, 1)}
	select {
	case windowsWriterQueries() <- query:
	case <-ctx.Done():
		return []object{}
	}
	select {
	case result := <-query.result:
		return result
	case <-ctx.Done():
		return []object{}
	}
}

func lookupWindowsWriterProcesses(path string) []object {
	result := []object{}
	var session uint32
	var sessionKey [33]uint16
	if ret, _, _ := procRmStartSession.Call(uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&sessionKey[0]))); ret != 0 {
		return result
	}
	defer procRmEndSession.Call(uintptr(session))
	target, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return result
	}
	files := [1]*uint16{target}
	if ret, _, _ := procRmRegisterResources.Call(uintptr(session), 1, uintptr(unsafe.Pointer(&files[0])), 0, 0, 0, 0); ret != 0 {
		return result
	}
	const errMoreData = 234
	var needed, count, reboot uint32
	ret, _, _ := procRmGetList.Call(uintptr(session), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&count)), 0, uintptr(unsafe.Pointer(&reboot)))
	if ret != errMoreData || needed == 0 {
		return result
	}
	if needed > 16 {
		needed = 16
	}
	items := make([]rmProcessInfo, needed)
	count = needed
	ret, _, _ = procRmGetList.Call(uintptr(session), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&items[0])), uintptr(unsafe.Pointer(&reboot)))
	if ret != 0 && ret != errMoreData {
		return result
	}
	seen := map[uint32]bool{}
	selfPID := uint32(os.Getpid())
	for _, item := range items[:count] {
		pid := item.Process.ProcessID
		if pid == 0 || pid == selfPID || seen[pid] {
			continue
		}
		seen[pid] = true
		executable := windowsProcessExecutable(pid)
		var app any
		if strings.EqualFold(filepath.Base(executable), "ChatGPT.exe") {
			app = executable
		}
		result = append(result, object{
			"pid":        uint64(pid),
			"executable": executable,
			"app":        app,
			"evidence":   "open-descriptor-on-held-writer-lock",
		})
	}
	return result
}

func init() {
	platformWriterProcesses = windowsWriterProcesses
}
