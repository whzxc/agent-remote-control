package core

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestWindowsDesktopBridgeForwardsSameUserSocket(t *testing.T) {
	// Contract: Windows Desktop loopback WebSocket bridge forwards same-user traffic to the target Unix socket and reports the owning client PID.
	dir, err := os.MkdirTemp("", "arc-br-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socketPath := filepath.Join(dir, "s.sock")
	unixListener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer unixListener.Close()

	go func() {
		conn, err := unixListener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err == nil {
			_, _ = conn.Write([]byte("echo:" + line))
		}
	}()

	port, stop, err := startWindowsDesktopBridge(socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	client, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	clients := listWindowsLoopbackBridgeClients(port)
	if !clients[uint32(os.Getpid())] {
		t.Fatalf("expected bridge client table to include current PID %d, got %v", os.Getpid(), clients)
	}

	_ = client.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := client.Write([]byte("ping\n")); err != nil {
		t.Fatal(err)
	}
	reply, err := bufio.NewReader(client).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if reply != "echo:ping\n" {
		t.Fatalf("unexpected bridge reply: %q", reply)
	}
}

func TestWindowsDesktopProcessEnvAndPathNormalization(t *testing.T) {
	// Recurring bug class: lifecycle Windows Desktop discovery reads PEB environment variables and normalizes extended-length paths.
	t.Setenv("ARC_DESKTOP_LAUNCH_ID", "win-launch-check")
	env, err := windowsProcessEnv(uint32(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	if env["ARC_DESKTOP_LAUNCH_ID"] != "win-launch-check" {
		t.Fatalf("expected PEB env ARC_DESKTOP_LAUNCH_ID, got %v", env)
	}
	dir := t.TempDir()
	extended := `\\?\` + dir
	if !sameNativePath(dir, extended) {
		t.Fatalf("expected %q and %q to match", dir, extended)
	}
}

func TestWindowsDesktopRecoverySettingAccepted(t *testing.T) {
	// Contract: task-settings accepts desktopRecovery policy values on Windows and rejects unknown values.
	t.Setenv("ARC_STATE_DIR", t.TempDir())
	updated, err := updateNotificationSettings(object{"desktopRecovery": "independent"})
	if err != nil {
		t.Fatalf("expected desktopRecovery=independent to succeed on Windows: %v", err)
	}
	if updated["desktopRecovery"] != "independent" {
		t.Fatalf("expected desktopRecovery=independent, got %v", updated["desktopRecovery"])
	}
	if _, err := updateNotificationSettings(object{"desktopRecovery": "invalid-mode"}); err == nil {
		t.Fatal("expected invalid desktopRecovery value to fail")
	}
}
