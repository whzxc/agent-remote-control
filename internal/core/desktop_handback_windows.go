package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/whzxc/agent-remote-control/internal/platform"
)

func windowsDesktopTargetExited(target any) bool {
	pid, stamp := uintOr(field(target, "pid"), 0), text(target, "start")
	if pid == 0 || pid > 1<<31-1 || stamp == "" {
		return false
	}
	if current := platform.ProcessStart(int(pid)); current != "" {
		return current != stamp
	}
	return !detachedHostAlive(int(pid))
}

func windowsSharedDaemonPID(home string) int {
	raw, err := load(filepath.Join(home, "app-server-daemon", "daemon.pid"))
	if err != nil {
		return 0
	}
	pid := int(uintOr(field(raw, "pid"), 0))
	if pid <= 0 || !detachedHostAlive(pid) {
		return 0
	}
	return pid
}

func windowsDesktopWriterEvidence(ctx context.Context, home, thread string) object {
	processes := writerProcesses(ctx, home, thread)
	result := object{"origin": "unknown", "processes": processes}
	if len(processes) == 0 || fixtureUsesDesktop != nil {
		return result
	}
	rows, err := listWindowsProcesses()
	if err != nil {
		return result
	}
	byPID := make(map[uint32]windowsProcessRow, len(rows))
	for _, row := range rows {
		byPID[row.pid] = row
	}
	var hostPID int
	if host, err := loadCodexHost(primaryCodexProfile); err == nil {
		hostPID = codexHostPID(host)
	}
	sharedPID := windowsSharedDaemonPID(home)
	sharedPackages := filepath.Join(home, "packages", "app-server-daemon")
	instances, _ := nativeDesktopInstances(rows)

	isDescendant := func(pid uint32, ancestor int) bool {
		if ancestor <= 0 {
			return false
		}
		seen := map[uint32]bool{}
		for current := pid; current != 0 && !seen[current]; {
			if int(current) == ancestor {
				return true
			}
			seen[current] = true
			row, ok := byPID[current]
			if !ok {
				break
			}
			current = row.parent
		}
		return false
	}

	for _, process := range processes {
		pid := uint32(uintOr(process["pid"], 0))
		if pid == 0 {
			continue
		}
		if hostPID != 0 && isDescendant(pid, hostPID) {
			result["origin"], result["client"] = "arc-app-server", "unknown"
			return result
		}
		execPath := text(process, "executable")
		if sharedPID != 0 && isDescendant(pid, sharedPID) ||
			(execPath != "" && strings.HasPrefix(strings.ToLower(cleanNativePath(execPath)), strings.ToLower(cleanNativePath(sharedPackages)))) {
			result["origin"], result["client"] = "shared-app-server", "unknown"
			return result
		}
		seen := map[uint32]bool{}
		for current := pid; current != 0 && !seen[current]; {
			seen[current] = true
			for _, instance := range instances {
				if uint32(instance.pid) == current && instance.running() {
					result["origin"], result["originPid"] = "main-desktop", int(current)
					if instance.profile != "" {
						result["origin"] = "desktop-profile"
					}
					return result
				}
			}
			row, ok := byPID[current]
			if !ok {
				break
			}
			if current != pid && result["parentPid"] == nil && row.exeName != "" {
				result["parentPid"], result["parentExecutable"] = int(current), row.exeName
			}
			current = row.parent
		}
	}
	return result
}

func reopenWindowsDesktopTask(ctx context.Context, s *service, thread string, status object) (bool, error) {
	if status["state"] != "running" {
		return false, nil
	}
	parent := text(status, "rootThreadId")
	unlock := lockReceipt("codex-thread:" + parent)
	defer unlock()
	s.codex.backends.preparation.Lock()
	defer s.codex.backends.preparation.Unlock()
	if current, err := desktopHandbackObservation(thread); err != nil {
		return false, err
	} else if current["state"] != "running" {
		return false, errors.New("DESKTOP_TASK_ALREADY_SETTLED")
	}
	binding, err := codexExecutionRecord(parent)
	if err != nil {
		return false, err
	}
	backend := text(binding, "backend")
	rpc, err := s.desktopBackendRPC(ctx, backend)
	if err != nil {
		return false, err
	}
	if active, err := desktopHandbackActive(ctx, s, rpc, thread); err != nil {
		return false, err
	} else if !active {
		return false, errors.New("DESKTOP_TASK_ALREADY_SETTLED")
	}
	var bridgeURL string
	var bridgePort uint16
	if backend == "arc" {
		bridgeURL, bridgePort = windowsArcBridgeInfo()
	} else {
		socket, err := nativeSharedDesktopSocket()
		if err != nil {
			return false, err
		}
		bridgeURL, bridgePort, err = ensureWindowsSharedDesktopBridge(ctx, socket)
		if err != nil {
			return false, err
		}
	}
	instance, err := windowsIndependentForBackend(ctx, bridgeURL, bridgePort)
	if err != nil {
		return false, err
	}
	if active, err := desktopHandbackActive(ctx, s, rpc, thread); err != nil {
		return false, err
	} else if !active {
		return false, errors.New("DESKTOP_TASK_ALREADY_SETTLED")
	}
	if err := revealWindowsNativeDesktopBackendTask(ctx, thread, object{"backend": backend, "desktopTarget": instance.identity()}); err != nil {
		return false, err
	}
	return true, publishDesktopHandback(thread, object{"rootThreadId": parent, "instance": instance.identity(), "state": "in-instance"})
}

func prepareWindowsDesktopFollowup(ctx context.Context, s *service, home, rootThread, thread string) (object, error) {
	s.codex.backends.preparation.Lock()
	defer s.codex.backends.preparation.Unlock()
	prior, err := codexExecutionRecord(rootThread)
	if err != nil {
		return nil, err
	}
	backend := text(prior, "backend")
	if backend == "" {
		backend = "shared"
	}
	if backend == "shared" {
		if err := startWindowsSharedDesktopDaemon(ctx); err != nil {
			return nil, err
		}
	}
	rpc, err := s.desktopBackendRPC(ctx, backend)
	if err != nil {
		return nil, err
	}
	var bridgeURL string
	var bridgePort uint16
	if backend == "arc" {
		bridgeURL, bridgePort = windowsArcBridgeInfo()
	} else {
		socket, err := nativeSharedDesktopSocket()
		if err != nil {
			return nil, err
		}
		bridgeURL, bridgePort, err = ensureWindowsSharedDesktopBridge(ctx, socket)
		if err != nil {
			return nil, err
		}
	}
	instance, err := windowsIndependentForBackend(ctx, bridgeURL, bridgePort)
	if err != nil {
		return nil, err
	}
	args := object{"threadId": thread, "includeTurns": false}
	state, err := rpc.call(ctx, "thread/read", args, 3*time.Second)
	if err != nil {
		return nil, err
	}
	if err := requireUnheldDesktopWriter(ctx, home, thread); err != nil {
		return nil, err
	}
	native := field(state, "thread")
	if field(native, "id") != thread || field(field(native, "status"), "type") != "notLoaded" {
		return nil, errors.New("DESKTOP_OWNER_UNCONFIRMED")
	}
	value, err := rpc.call(ctx, "thread/resume", object{"threadId": thread, "excludeTurns": true}, 10*time.Second)
	if err != nil {
		if checked := requireUnheldDesktopWriter(ctx, home, thread); checked != nil {
			return nil, checked
		}
		return nil, err
	}
	expected := "shared-app-server"
	if backend == "arc" {
		expected = "arc-app-server"
	}
	native = field(value, "thread")
	if field(native, "id") != thread || field(field(native, "status"), "type") != "idle" ||
		windowsDesktopWriterEvidence(ctx, home, thread)["origin"] != expected {
		return nil, errors.New(wire(writerBusy(thread, probeWriter(home, thread))))
	}
	return object{
		"owner": "desktop", "transport": "local-daemon", "desktopInstance": instance.identity(),
		"backend": backend, "desktopTarget": instance.identity(), "desktopProxy": nativeDesktopProxyIdentity(rpc),
		"backendReason": prior["backendReason"],
	}, nil
}

func adoptWindowsLegacyDesktop(ctx context.Context, target any) (bool, error) {
	instances, err := nativeDesktopProcessSnapshot(ctx)
	if err != nil {
		return false, err
	}
	for _, instance := range instances {
		if sameNativePath(instance.profile, nativeIndependentDesktopProfile(false)) && wire(instance.identity()) == wire(target) && instance.running() {
			if instance.independent() {
				return true, nil
			}
			return true, save(nativeDesktopLaunchRecord(instance.profile), object{"legacyInstance": instance.identity()})
		}
	}
	return false, nil
}

func init() {
	adoptLegacyNativeDesktop = adoptWindowsLegacyDesktop
	nativeDesktopTargetExited = windowsDesktopTargetExited
	nativeDesktopWriterEvidence = windowsDesktopWriterEvidence
	reopenNativeDesktopTask = reopenWindowsDesktopTask
	prepareNativeDesktopFollowup = prepareWindowsDesktopFollowup
}
