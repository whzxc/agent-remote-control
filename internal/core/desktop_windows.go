package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/whzxc/agent-remote-control/internal/platform"
	"golang.org/x/sys/windows"
)

func connectNativeDesktop(ctx context.Context, _ string) (net.Conn, error) {
	const pipe = `\\.\pipe\codex-ipc`
	stream, err := platform.DialIPC(ctx, pipe)
	if err != nil {
		return nil, nativeDesktopEndpointError(pipe, err)
	}
	if err := verifyDesktopPipeUser(stream); err != nil {
		_ = stream.Close()
		return nil, err
	}
	return stream, nil
}

func verifyWindowsPIDUser(pid uint32) error {
	unavailable := errors.New("DESKTOP_PIPE_OWNER_UNAVAILABLE")
	if pid == 0 {
		return unavailable
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return unavailable
	}
	defer windows.CloseHandle(process)
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return unavailable
	}
	defer token.Close()
	owner, err := token.GetTokenUser()
	if err != nil {
		return unavailable
	}
	current, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return unavailable
	}
	if !owner.User.Sid.Equals(current.User.Sid) {
		return errors.New("DESKTOP_PIPE_OWNER_MISMATCH")
	}
	return nil
}

func verifyDesktopPipeUser(stream net.Conn) error {
	unavailable := errors.New("DESKTOP_PIPE_OWNER_UNAVAILABLE")
	pipe, ok := stream.(interface{ Fd() uintptr })
	if !ok {
		return unavailable
	}
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(pipe.Fd()), &pid); err != nil {
		return unavailable
	}
	return verifyWindowsPIDUser(pid)
}

var nativeWindowsCodexInstallation struct {
	sync.Mutex
	app, launcher, digest, binary, root string
}

func discoverWindowsCodexApp() (string, string) {
	cache := &nativeWindowsCodexInstallation
	cache.Lock()
	defer cache.Unlock()
	exists := func(path string) bool {
		if path == "" {
			return false
		}
		info, err := os.Stat(path)
		return err == nil && info.Mode().IsRegular()
	}
	aliasExists := func(path string) bool {
		if path == "" {
			return false
		}
		_, err := os.Lstat(path)
		return err == nil
	}
	if exists(cache.app) && (cache.launcher == cache.app || aliasExists(cache.launcher)) {
		return cache.app, cache.launcher
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const command = "[Console]::OutputEncoding=[System.Text.UTF8Encoding]::new(); $p = Get-AppxPackage -Name OpenAI.Codex | Sort-Object Version -Descending | Select-Object -First 1; if ($p) { \"$($p.InstallLocation)`t$($p.PackageFamilyName)\" }"
	output, err := nativeCommand(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", command).Output()
	trimmed := strings.TrimSpace(string(output))
	if err != nil || trimmed == "" {
		return "", ""
	}
	installLocation, familyName, _ := strings.Cut(trimmed, "\t")
	installLocation, familyName = strings.TrimSpace(installLocation), strings.TrimSpace(familyName)
	app := filepath.Join(installLocation, "app", "ChatGPT.exe")
	if !exists(app) {
		return "", ""
	}
	launcher := app
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" && familyName != "" {
		candidate := filepath.Join(localAppData, "Microsoft", "WindowsApps", familyName, "chatgpt-desktop.exe")
		if aliasExists(candidate) {
			launcher = candidate
		}
	}
	if cache.app != app {
		cache.digest = ""
	}
	cache.app, cache.launcher = app, launcher
	return cache.app, cache.launcher
}

func discoverWindowsCodexInstallation() (string, string) {
	app, _, binary := discoverWindowsCodexLauncher()
	return app, binary
}

func discoverWindowsCodexLauncher() (string, string, string) {
	app, launcher := discoverWindowsCodexApp()
	if app == "" {
		return "", "", ""
	}
	cache := &nativeWindowsCodexInstallation
	cache.Lock()
	defer cache.Unlock()
	exists := func(path string) bool {
		if path == "" {
			return false
		}
		info, err := os.Stat(path)
		return err == nil && info.Mode().IsRegular()
	}
	if cache.root == root() && exists(cache.binary) {
		return app, launcher, cache.binary
	}
	resources := filepath.Join(filepath.Dir(app), "resources")
	names := []string{"codex.exe", "codex-code-mode-host.exe", "codex-windows-sandbox-setup.exe", "codex-command-runner.exe"}
	digestHex := cache.digest
	if digestHex == "" {
		digest := sha256.New()
		for _, name := range names {
			digest.Write([]byte(name))
			file, err := os.Open(filepath.Join(resources, name))
			if err != nil {
				return "", "", ""
			}
			_, issue := io.Copy(digest, file)
			if err := errors.Join(issue, file.Close()); err != nil {
				return "", "", ""
			}
		}
		digestHex = hex.EncodeToString(digest.Sum(nil))
		cache.digest = digestHex
	}
	directory := filepath.Join(root(), "bin", "codex-desktop", digestHex)
	if err := platform.PrivateDir(directory); err != nil {
		return "", "", ""
	}
	for _, name := range names {
		source, destination := filepath.Join(resources, name), filepath.Join(directory, name)
		info, err := os.Stat(source)
		if err != nil {
			return "", "", ""
		}
		if copy, err := os.Stat(destination); err == nil && copy.Mode().IsRegular() && copy.Size() == info.Size() {
			continue
		}
		if err := copyWindowsCodexResource(source, destination); err != nil {
			return "", "", ""
		}
	}
	cache.binary, cache.root = filepath.Join(directory, "codex.exe"), root()
	return app, launcher, cache.binary
}

func copyWindowsCodexResource(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.CreateTemp(filepath.Dir(destination), ".codex-copy-")
	if err != nil {
		return err
	}
	defer os.Remove(output.Name())
	_, err = io.Copy(output, input)
	if err := errors.Join(err, output.Close()); err != nil {
		return err
	}
	return platform.ReplaceFile(output.Name(), destination)
}

func openWindowsCodexURL(target string) error {
	if target == "" {
		target = "codex://"
	}
	encoded, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	shellExecute := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteW")
	// Why: Win32 ShellExecuteW encodes its result in the return value (<=32 on failure) and may leave GetLastError unchanged.
	result, _, _ := shellExecute.Call(0, 0, uintptr(unsafe.Pointer(encoded)), 0, 0, 1)
	if result <= 32 {
		return fmt.Errorf("DESKTOP_OPEN_FAILED:%d", result)
	}
	return nil
}

func init() {
	nativeWindowsCodexInstalled = func() bool {
		app, _ := discoverWindowsCodexApp()
		return app != ""
	}
	nativeWindowsCodexBinary = func() string {
		_, binary := discoverWindowsCodexInstallation()
		return binary
	}
	nativeWindowsCodexOpen = openWindowsCodexURL
}
