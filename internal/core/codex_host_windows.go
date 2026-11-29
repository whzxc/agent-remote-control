package core

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/whzxc/agent-remote-control/internal/platform"
	"golang.org/x/sys/windows"
)

var (
	iphlpapiDLL             = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = iphlpapiDLL.NewProc("GetExtendedTcpTable")
)

type mibTCPRowOwnerPID struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
	OwningPID  uint32
}

const (
	winAFInet                     = 2
	winTCPTableOwnerPIDConn       = 4
	winTCPStateEstab              = 5
	winLoopbackIPv4NetworkOrder   = 0x0100007f
	sharedDesktopBridgeRecordFile = "desktop-shared-bridge.json"
)

func htons16(v uint16) uint32 {
	return uint32((v>>8)|(v<<8)) & 0xffff
}

func readWindowsTCPTable() ([]mibTCPRowOwnerPID, error) {
	var size uint32
	_, _, _ = procGetExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, winAFInet, winTCPTableOwnerPIDConn, 0)
	if size == 0 {
		return nil, errors.New("DESKTOP_BRIDGE_TCP_TABLE_UNAVAILABLE")
	}
	buf := make([]byte, size+4096)
	size = uint32(len(buf))
	ret, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, winAFInet, winTCPTableOwnerPIDConn, 0)
	if ret != 0 {
		return nil, fmt.Errorf("DESKTOP_BRIDGE_TCP_TABLE_FAILED: %d", ret)
	}
	if len(buf) < 4 {
		return nil, errors.New("DESKTOP_BRIDGE_TCP_TABLE_INVALID")
	}
	count := binary.LittleEndian.Uint32(buf[:4])
	rowSize := unsafe.Sizeof(mibTCPRowOwnerPID{})
	rows := make([]mibTCPRowOwnerPID, 0, count)
	for i := uint32(0); i < count; i++ {
		off := 4 + uintptr(i)*rowSize
		if off+rowSize > uintptr(len(buf)) {
			break
		}
		rows = append(rows, *(*mibTCPRowOwnerPID)(unsafe.Pointer(&buf[off])))
	}
	return rows, nil
}

func findWindowsLoopbackClientPID(clientPort, serverPort uint16) (uint32, error) {
	rows, err := readWindowsTCPTable()
	if err != nil {
		return 0, err
	}
	wantLocal := htons16(clientPort)
	wantRemote := htons16(serverPort)
	for _, row := range rows {
		if row.LocalAddr == winLoopbackIPv4NetworkOrder && row.RemoteAddr == winLoopbackIPv4NetworkOrder &&
			(row.LocalPort&0xffff) == wantLocal && (row.RemotePort&0xffff) == wantRemote {
			return row.OwningPID, nil
		}
	}
	return 0, errors.New("DESKTOP_BRIDGE_CLIENT_UNKNOWN")
}

func listWindowsLoopbackBridgeClients(bridgePort uint16) map[uint32]bool {
	clients := map[uint32]bool{}
	if bridgePort == 0 {
		return clients
	}
	rows, err := readWindowsTCPTable()
	if err != nil {
		return clients
	}
	wantRemote := htons16(bridgePort)
	for _, row := range rows {
		if row.State == winTCPStateEstab &&
			row.LocalAddr == winLoopbackIPv4NetworkOrder &&
			row.RemoteAddr == winLoopbackIPv4NetworkOrder &&
			(row.RemotePort&0xffff) == wantRemote &&
			row.OwningPID != 0 {
			clients[row.OwningPID] = true
		}
	}
	return clients
}

func windowsBridgeListening(port uint16) bool {
	if port == 0 {
		return false
	}
	conn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func windowsBridgeURL(port uint16) string {
	return fmt.Sprintf("ws://127.0.0.1:%d/rpc", port)
}

func startWindowsDesktopBridge(targetSocket string) (uint16, func(), error) {
	if targetSocket == "" {
		return 0, nil, errors.New("DESKTOP_BRIDGE_SOCKET_MISSING")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, nil, fmt.Errorf("DESKTOP_BRIDGE_LISTEN_FAILED: %w", err)
	}
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 || addr.Port > 65535 {
		_ = listener.Close()
		return 0, nil, errors.New("DESKTOP_BRIDGE_PORT_UNAVAILABLE")
	}
	port := uint16(addr.Port)
	var closeOnce sync.Once
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go serveWindowsDesktopBridgeConn(client, port, targetSocket)
		}
	}()
	stop := func() {
		closeOnce.Do(func() {
			_ = listener.Close()
			<-done
		})
	}
	return port, stop, nil
}

func serveWindowsDesktopBridgeConn(client net.Conn, serverPort uint16, targetSocket string) {
	defer client.Close()
	remote, ok := client.RemoteAddr().(*net.TCPAddr)
	if !ok || !remote.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		return
	}
	pid, err := findWindowsLoopbackClientPID(uint16(remote.Port), serverPort)
	if err != nil || verifyWindowsPIDUser(pid) != nil {
		return
	}
	upstream, err := net.DialTimeout("unix", targetSocket, 5*time.Second)
	if err != nil {
		return
	}
	defer upstream.Close()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, client)
		if closeWriter, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = closeWriter.CloseWrite()
		}
	}()
	_, _ = io.Copy(client, upstream)
	if tcp, ok := client.(*net.TCPConn); ok {
		_ = tcp.CloseWrite()
	}
	_ = upstream.SetReadDeadline(time.Now().Add(time.Second))
	wg.Wait()
}

func sharedDesktopBridgePath() string {
	return filepath.Join(root(), sharedDesktopBridgeRecordFile)
}

func loadSharedDesktopBridge() (object, error) {
	value, err := load(sharedDesktopBridgePath())
	return obj(value), err
}

func stopWindowsSharedDesktopBridge(_ context.Context) error {
	record, err := loadSharedDesktopBridge()
	if err == nil {
		if pid := codexHostPID(record); pid != 0 {
			start := text(record, "processStart")
			platform.SignalVerifiedTree(pid, start, false)
			deadline := time.Now().Add(5 * time.Second)
			for codexHostPID(record) == pid {
				if time.Now().After(deadline) {
					if codexHostPID(record) == pid {
						platform.SignalVerifiedTree(pid, start, true)
					}
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
	if err := os.Remove(sharedDesktopBridgePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func ensureWindowsSharedDesktopBridge(ctx context.Context, socket string) (string, uint16, error) {
	if record, err := loadSharedDesktopBridge(); err == nil && codexHostPID(record) != 0 {
		port := uint16(uintOr(record["bridgePort"], 0))
		if sameNativePath(text(record, "socket"), socket) && port != 0 && windowsBridgeListening(port) {
			return text(record, "bridgeUrl"), port, nil
		}
		_ = stopWindowsSharedDesktopBridge(ctx)
	}
	executable, err := taskHostExecutable()
	if err != nil {
		return "", 0, err
	}
	command := exec.Command(executable, "desktop-bridge")
	command.Env = append(command.Environ(), "ARC_STATE_DIR="+root())
	var creatorStart any
	if value := platform.ProcessStart(os.Getpid()); value != "" {
		creatorStart = value
	}
	record := object{
		"socket": socket, "startedAt": now(), "creatorPid": os.Getpid(),
		"creatorStart": creatorStart, "executable": executable,
	}
	if err := indexedHostSpawn(command, object{"record": record}); err != nil {
		_ = stopWindowsSharedDesktopBridge(ctx)
		return "", 0, err
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if loaded, err := loadSharedDesktopBridge(); err == nil && codexHostPID(loaded) != 0 {
			if port := uint16(uintOr(loaded["bridgePort"], 0)); port != 0 && windowsBridgeListening(port) {
				return text(loaded, "bridgeUrl"), port, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", 0, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	_ = stopWindowsSharedDesktopBridge(ctx)
	return "", 0, errors.New("DESKTOP_BRIDGE_START_FAILED")
}

func runWindowsDesktopBridge(stdin io.Reader, stdout io.Writer) error {
	line, err := readProtocolLine(bufio.NewReader(stdin), rpcFrameLimit)
	if err != nil {
		return err
	}
	var spec object
	if err := decodeObject(line, &spec); err != nil {
		return err
	}
	record := obj(spec["record"])
	socket := text(record, "socket")
	identity := platform.ProcessStart(os.Getpid())
	if identity == "" {
		return errors.New("DESKTOP_BRIDGE_IDENTITY_UNAVAILABLE")
	}
	release, err := prepareDetachedAgentHost()
	if err != nil {
		return err
	}
	defer release()
	port, stopBridge, err := startWindowsDesktopBridge(socket)
	if err != nil {
		return err
	}
	defer stopBridge()
	record["pid"], record["processStart"] = os.Getpid(), identity
	record["bridgePort"], record["bridgeUrl"] = int(port), windowsBridgeURL(port)
	if err := save(sharedDesktopBridgePath(), record); err != nil {
		return err
	}
	if err := outputLine(stdout, "indexed"); err != nil {
		return err
	}
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	<-signals
	_ = os.Remove(sharedDesktopBridgePath())
	return nil
}

func detachedHostAlive(pid int) bool {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	var code uint32
	return windows.GetExitCodeProcess(handle, &code) == nil && code == 259
}

func startDetachedAgentHost(command *exec.Cmd, breakaway bool) error {
	platform.Detach(command)
	if breakaway {
		command.SysProcAttr.CreationFlags |= windows.CREATE_BREAKAWAY_FROM_JOB
	}
	return command.Start()
}

func prepareDetachedAgentHost() (func(), error) {
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(handle, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err == nil {
		err = windows.AssignProcessToJobObject(handle, windows.CurrentProcess())
	}
	if err != nil {
		_ = windows.CloseHandle(handle)
		return nil, err
	}
	return func() { _ = windows.CloseHandle(handle) }, nil
}

func execCodexHost(command *exec.Cmd) error {
	if err := command.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("CODEX_HOST_EXIT: %s", exit.ProcessState)
		}
		return err
	}
	return nil
}

func init() {
	prepareCodexHostBridge = func(record object) (func(), error) {
		port, stopBridge, err := startWindowsDesktopBridge(text(record, "socket"))
		if err != nil {
			return nil, err
		}
		record["bridgePort"], record["bridgeUrl"] = int(port), windowsBridgeURL(port)
		return stopBridge, nil
	}
	codexHostBridgeOutdated = func(record object) bool {
		return uintOr(record["bridgePort"], 0) == 0
	}
	desktopBridgeRunner = runWindowsDesktopBridge
	stopSharedDesktopBridgeHook = stopWindowsSharedDesktopBridge
}
