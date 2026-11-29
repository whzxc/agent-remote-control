package core

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/whzxc/agent-remote-control/internal/platform"
	"golang.org/x/sys/windows"
)

var (
	ntdllDLL                     = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryInformationProc   = ntdllDLL.NewProc("NtQueryInformationProcess")
	user32DLL                    = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows              = user32DLL.NewProc("EnumWindows")
	procGetWindowThreadProcessID = user32DLL.NewProc("GetWindowThreadProcessId")
	procPostMessageW             = user32DLL.NewProc("PostMessageW")
)

type windowsProcessBasicInformation struct {
	ExitStatus                   uintptr
	PebBaseAddress               uintptr
	AffinityMask                 uintptr
	BasePriority                 uintptr
	UniqueProcessID              uintptr
	InheritedFromUniqueProcessID uintptr
}

type nativeDesktopInstance struct {
	pid                          int
	start, profile, endpoint, id string
}

func (i nativeDesktopInstance) identity() object {
	return object{"pid": i.pid, "start": i.start}
}

func (i nativeDesktopInstance) running() bool {
	return i.start != "" && platform.ProcessStart(i.pid) == i.start
}

func (i nativeDesktopInstance) independent() bool {
	if !isNativeIndependentDesktopProfile(i.profile) {
		return false
	}
	record, err := cachedLoad(nativeDesktopLaunchRecord(i.profile))
	return err == nil && (i.id != "" && i.id == field(record, "launchId") || wire(field(record, "legacyInstance")) == wire(i.identity()))
}

func (i nativeDesktopInstance) uses(wsURL string) bool {
	if wsURL == "" || i.endpoint == "" {
		return false
	}
	return strings.EqualFold(strings.TrimRight(i.endpoint, "/"), strings.TrimRight(wsURL, "/"))
}

func nativeIndependentDesktopProfile(alternate bool) string {
	name := "codex-desktop"
	if alternate {
		name += "-alternate"
	}
	return filepath.Join(root(), name)
}

func isNativeIndependentDesktopProfile(profile string) bool {
	return sameNativePath(profile, nativeIndependentDesktopProfile(false)) ||
		sameNativePath(profile, nativeIndependentDesktopProfile(true))
}

func nativeDesktopLaunchRecord(profile string) string {
	if sameNativePath(profile, nativeIndependentDesktopProfile(true)) {
		return filepath.Join(root(), "desktop-launch-alternate.json")
	}
	return filepath.Join(root(), "desktop-launch.json")
}

func nativeSharedDesktopSocket() (string, error) {
	home, err := nativeCodexHome()
	if err != nil {
		return "", err
	}
	socket := filepath.Join(home, "app-server-control", "app-server-control.sock")
	if _, err := os.Lstat(socket); err != nil {
		return "", err
	}
	return cleanNativePath(socket), nil
}

func windowsUnixSocketReachable(socket string) bool {
	if socket == "" {
		return false
	}
	conn, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

type windowsProcessRow struct {
	pid, parent uint32
	exeName     string
}

func listWindowsProcesses() ([]windowsProcessRow, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	rows := []windowsProcessRow{}
	for err := windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		rows = append(rows, windowsProcessRow{
			pid:     entry.ProcessID,
			parent:  entry.ParentProcessID,
			exeName: windows.UTF16ToString(entry.ExeFile[:]),
		})
	}
	return rows, nil
}

func windowsProcessExecutable(pid uint32) string {
	if pid == 0 {
		return ""
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(handle)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(handle, 0, &buf[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

func windowsProcessEnv(pid uint32) (map[string]string, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(handle)
	var pbi windowsProcessBasicInformation
	var retLen uint32
	status, _, _ := procNtQueryInformationProc.Call(
		uintptr(handle), 0, uintptr(unsafe.Pointer(&pbi)), unsafe.Sizeof(pbi), uintptr(unsafe.Pointer(&retLen)),
	)
	if status != 0 || pbi.PebBaseAddress == 0 {
		return nil, errors.New("DESKTOP_PROCESS_SCOPE_UNAVAILABLE")
	}
	readPtr := func(addr uintptr) (uintptr, error) {
		var raw [8]byte
		var read uintptr
		if err := windows.ReadProcessMemory(handle, addr, &raw[0], 8, &read); err != nil || read != 8 {
			return 0, errors.New("DESKTOP_PROCESS_SCOPE_UNAVAILABLE")
		}
		return uintptr(binary.LittleEndian.Uint64(raw[:])), nil
	}
	// PEB.ProcessParameters (0x20) -> RTL_USER_PROCESS_PARAMETERS.Environment (0x80), EnvironmentSize (0x3F0) on x64 Windows 10/11.
	procParams, err := readPtr(pbi.PebBaseAddress + 0x20)
	if err != nil || procParams == 0 {
		return nil, errors.New("DESKTOP_PROCESS_SCOPE_UNAVAILABLE")
	}
	envPtr, err := readPtr(procParams + 0x80)
	if err != nil || envPtr == 0 {
		return nil, errors.New("DESKTOP_PROCESS_SCOPE_UNAVAILABLE")
	}
	envSize, err := readPtr(procParams + 0x3F0)
	if err != nil || envSize == 0 || envSize > 4<<20 {
		envSize = 65536
	}
	data := make([]byte, envSize)
	var total uintptr
	if err := windows.ReadProcessMemory(handle, envPtr, &data[0], envSize, &total); err != nil && total == 0 {
		// Fall back to reading one page at a time if envSize extends past committed memory.
		const chunk = 4096
		data = make([]byte, 0, min(envSize, 65536))
		for off := uintptr(0); off < envSize; off += chunk {
			buf := make([]byte, chunk)
			var n uintptr
			if readErr := windows.ReadProcessMemory(handle, envPtr+off, &buf[0], chunk, &n); readErr != nil && n == 0 {
				break
			}
			data = append(data, buf[:n]...)
			if len(data) >= 4 && binary.LittleEndian.Uint32(data[len(data)-4:]) == 0 {
				break
			}
		}
		if len(data) == 0 {
			return nil, errors.New("DESKTOP_PROCESS_SCOPE_UNAVAILABLE")
		}
	} else {
		data = data[:total]
	}
	u16 := make([]uint16, len(data)/2)
	for idx := range u16 {
		u16[idx] = binary.LittleEndian.Uint16(data[idx*2:])
	}
	result := map[string]string{}
	start := 0
	for idx := 0; idx < len(u16); idx++ {
		if u16[idx] == 0 {
			if idx == start {
				break
			}
			entry := string(utf16.Decode(u16[start:idx]))
			if name, value, found := strings.Cut(entry, "="); found {
				switch strings.ToUpper(name) {
				case "CODEX_HOME", "CODEX_ELECTRON_USER_DATA_PATH", "CODEX_APP_SERVER_WS_URL", "ARC_DESKTOP_LAUNCH_ID":
					result[strings.ToUpper(name)] = value
				}
			}
			start = idx + 1
		}
	}
	return result, nil
}

func nativeDesktopInstances(rows []windowsProcessRow) ([]nativeDesktopInstance, error) {
	if fixtureUsesDesktop != nil {
		return nil, nil
	}
	app, _ := discoverWindowsCodexApp()
	if app == "" {
		return nil, nil
	}
	exeBase := filepath.Base(app)
	userHome, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.New("CODEX_HOME_UNAVAILABLE")
	}
	home, err := nativeCodexHome()
	if err != nil {
		return nil, err
	}
	matchingPIDs := map[uint32]bool{}
	for _, row := range rows {
		if strings.EqualFold(row.exeName, exeBase) {
			if execPath := windowsProcessExecutable(row.pid); sameNativePath(execPath, app) {
				matchingPIDs[row.pid] = true
			}
		}
	}
	var result []nativeDesktopInstance
	for _, row := range rows {
		if !matchingPIDs[row.pid] || matchingPIDs[row.parent] {
			continue
		}
		if verifyWindowsPIDUser(row.pid) != nil {
			continue
		}
		start := platform.ProcessStart(int(row.pid))
		if start == "" {
			continue
		}
		env, err := windowsProcessEnv(row.pid)
		if err != nil {
			if platform.ProcessStart(int(row.pid)) == "" {
				continue
			}
			return nil, err
		}
		ownerHome := nonemptyTaskText(env["CODEX_HOME"], filepath.Join(userHome, ".codex"))
		if sameNativePath(ownerHome, home) {
			result = append(result, nativeDesktopInstance{
				pid:      int(row.pid),
				start:    start,
				profile:  env["CODEX_ELECTRON_USER_DATA_PATH"],
				endpoint: env["CODEX_APP_SERVER_WS_URL"],
				id:       env["ARC_DESKTOP_LAUNCH_ID"],
			})
		}
	}
	return result, nil
}

func windowsDesktopConnected(_ context.Context, bridgeURL string, bridgePort uint16, profile string) (*nativeDesktopInstance, error) {
	if bridgeURL == "" || bridgePort == 0 {
		return nil, nil
	}
	rows, err := listWindowsProcesses()
	if err != nil {
		return nil, err
	}
	instances, err := nativeDesktopInstances(rows)
	if err != nil {
		return nil, err
	}
	candidates := slices.DeleteFunc(instances, func(value nativeDesktopInstance) bool {
		return !value.uses(bridgeURL) || (profile != "" && !sameNativePath(value.profile, profile))
	})
	if len(candidates) == 0 {
		return nil, nil
	}
	slices.SortFunc(candidates, func(a, b nativeDesktopInstance) int {
		if (a.profile == "") != (b.profile == "") {
			if a.profile == "" {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.pid, b.pid)
	})
	clients := listWindowsLoopbackBridgeClients(bridgePort)
	if len(clients) == 0 {
		return nil, nil
	}
	parents := make(map[uint32]uint32, len(rows))
	for _, row := range rows {
		parents[row.pid] = row.parent
	}
	ownerOf := func(pid uint32) int {
		for range 12 {
			for _, candidate := range candidates {
				if uint32(candidate.pid) == pid {
					return candidate.pid
				}
			}
			parent, known := parents[pid]
			if !known || parent == 0 || parent == pid {
				break
			}
			pid = parent
		}
		return 0
	}
	connectedOwners := map[int]bool{}
	for clientPID := range clients {
		if owner := ownerOf(clientPID); owner != 0 {
			connectedOwners[owner] = true
		}
	}
	for _, instance := range candidates {
		if connectedOwners[instance.pid] && instance.running() {
			return &instance, nil
		}
	}
	return nil, nil
}

func windowsPrivateDesktopRunning(_ context.Context) bool {
	if fixtureUsesDesktop != nil {
		return false
	}
	rows, err := listWindowsProcesses()
	if err != nil {
		return true
	}
	instances, err := nativeDesktopInstances(rows)
	if err != nil {
		return true
	}
	bridgeURL, _ := windowsArcBridgeInfo()
	for _, instance := range instances {
		if instance.independent() || (bridgeURL != "" && instance.uses(bridgeURL)) {
			return true
		}
	}
	return false
}

func runWindowsNativeDesktopCommand(ctx context.Context, binary string, timeout time.Duration, args ...string) error {
	home, err := nativeCodexHome()
	if err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := nativeCommand(wait, binary, args...)
	command.Env = append(filterEnvKeys(command.Environ(), "CODEX_HOME"), "CODEX_HOME="+home)
	err = command.Run()
	if wait.Err() != nil {
		return errors.New("DESKTOP_RECOVERY_TIMEOUT")
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Errorf("DESKTOP_RECOVERY_COMMAND_FAILED: %s exited %s", filepath.Base(binary), exit.ProcessState)
	}
	return err
}

func startWindowsSharedDesktopDaemon(ctx context.Context) error {
	if socket, err := nativeSharedDesktopSocket(); err == nil && windowsUnixSocketReachable(socket) {
		return nil
	}
	binary := desktopCodexBinary()
	if binary == "" {
		return errors.New("Install Codex Desktop and ensure its bundled Codex CLI is available")
	}
	return runWindowsNativeDesktopCommand(ctx, binary, 12*time.Second, "app-server", "daemon", "start")
}

func filterEnvKeys(env []string, keys ...string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		skip := false
		for _, key := range keys {
			if strings.EqualFold(name, key) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, entry)
		}
	}
	return out
}

func launchWindowsDesktopInstance(_ context.Context, profile, wsURL string) error {
	_, launcher := discoverWindowsCodexApp()
	if launcher == "" {
		return errors.New("Install Codex Desktop and ensure its bundled Codex CLI is available")
	}
	home, err := nativeCodexHome()
	if err != nil {
		return err
	}
	env := filterEnvKeys(os.Environ(), "CODEX_HOME", "CODEX_APP_SERVER_WS_URL", "CODEX_ELECTRON_USER_DATA_PATH", "ARC_DESKTOP_LAUNCH_ID", "NO_PROXY")
	env = append(env, "CODEX_HOME="+home, "CODEX_APP_SERVER_WS_URL="+wsURL, "NO_PROXY=127.0.0.1,localhost")
	var args []string
	if isNativeIndependentDesktopProfile(profile) {
		launch := id()
		if err := save(nativeDesktopLaunchRecord(profile), object{"launchId": launch}); err != nil {
			return err
		}
		env = append(env, "ARC_DESKTOP_LAUNCH_ID="+launch)
	}
	if profile != "" {
		if err := platform.PrivateDir(profile); err != nil {
			return err
		}
		env = append(env, "CODEX_ELECTRON_USER_DATA_PATH="+profile)
		args = append(args, "--user-data-dir="+profile)
	}
	command := exec.Command(launcher, args...)
	command.Env = env
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	if err := command.Start(); err != nil {
		return fmt.Errorf("DESKTOP_LAUNCH_FAILED: %w", err)
	}
	return command.Process.Release()
}

func revealWindowsDesktopURL(ctx context.Context, instance nativeDesktopInstance, targetURL string) error {
	if !instance.running() {
		return errors.New("DESKTOP_RECOVERY_TARGET_CHANGED")
	}
	_, launcher := discoverWindowsCodexApp()
	if launcher == "" {
		return errors.New("Install Codex Desktop and ensure its bundled Codex CLI is available")
	}
	home, err := nativeCodexHome()
	if err != nil {
		return err
	}
	env := filterEnvKeys(os.Environ(), "CODEX_HOME", "CODEX_ELECTRON_USER_DATA_PATH")
	env = append(env, "CODEX_HOME="+home)
	var args []string
	if instance.profile != "" {
		env = append(env, "CODEX_ELECTRON_USER_DATA_PATH="+instance.profile)
		args = append(args, "--user-data-dir="+instance.profile)
	}
	args = append(args, "--single-argument", targetURL)
	if !instance.running() {
		return errors.New("DESKTOP_RECOVERY_TARGET_CHANGED")
	}
	command := exec.Command(launcher, args...)
	command.Env = env
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	if err := command.Start(); err != nil {
		return fmt.Errorf("DESKTOP_REVEAL_FAILED: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

var windowsCloseWindowCallback = syscall.NewCallback(func(hwnd uintptr, targetPID uintptr) uintptr {
	const wmClose = 0x0010
	var windowPID uint32
	_, _, _ = procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&windowPID)))
	if windowPID == uint32(targetPID) {
		_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
	return 1
})

func quitWindowsDesktopInstance(ctx context.Context, instance nativeDesktopInstance) error {
	if !instance.running() {
		return errors.New("DESKTOP_RECOVERY_TARGET_CHANGED")
	}
	// Ask top-level windows to close so Electron flushes state before verified termination.
	_, _, _ = procEnumWindows.Call(windowsCloseWindowCallback, uintptr(uint32(instance.pid)))
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(500 * time.Millisecond):
	}
	if instance.running() {
		platform.SignalVerifiedTree(instance.pid, instance.start, false)
	}
	return nil
}

func init() {
	codexDesktopAttached = windowsPrivateDesktopRunning
	nativeDesktopSharedSocket = nativeSharedDesktopSocket
}
