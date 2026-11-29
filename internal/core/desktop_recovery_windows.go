package core

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/whzxc/agent-remote-control/internal/platform"
)

func desktopBackendPreparation(instance *nativeDesktopInstance, backend string, reason any) object {
	return object{
		"state": "ready", "transport": "local-daemon", "backend": backend, "target": instance.identity(),
		"backendReason": reason, "independent": instance.independent(),
	}
}

func nativeDesktopProcessSnapshot(_ context.Context) ([]nativeDesktopInstance, error) {
	rows, err := listWindowsProcesses()
	if err != nil {
		return nil, err
	}
	return nativeDesktopInstances(rows)
}

func waitNativeDesktopReadiness(ctx context.Context, discover func(context.Context) (*nativeDesktopInstance, error)) (*nativeDesktopInstance, error) {
	wait, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	for wait.Err() == nil {
		instance, err := discover(wait)
		if err != nil || instance != nil {
			return instance, err
		}
		select {
		case <-wait.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	return nil, errors.New("DESKTOP_RECOVERY_READY_TIMEOUT")
}

func windowsArcBridgeInfo() (string, uint16) {
	record, err := loadCodexHost(primaryCodexProfile)
	if err != nil || codexHostPID(record) == 0 {
		return "", 0
	}
	port := uint16(uintOr(record["bridgePort"], 0))
	wsURL := text(record, "bridgeUrl")
	if port == 0 || wsURL == "" {
		return "", 0
	}
	return wsURL, port
}

func windowsSharedBridgeInfo(socket string) (string, uint16) {
	record, err := loadSharedDesktopBridge()
	if err != nil || codexHostPID(record) == 0 {
		return "", 0
	}
	if socket != "" && !sameNativePath(text(record, "socket"), socket) {
		return "", 0
	}
	port := uint16(uintOr(record["bridgePort"], 0))
	wsURL := text(record, "bridgeUrl")
	if port == 0 || wsURL == "" {
		return "", 0
	}
	return wsURL, port
}

func windowsIndependentForBackend(ctx context.Context, bridgeURL string, bridgePort uint16) (*nativeDesktopInstance, error) {
	if bridgeURL == "" || bridgePort == 0 || !windowsBridgeListening(bridgePort) {
		return nil, errors.New("DESKTOP_BRIDGE_UNAVAILABLE")
	}
	instances, err := nativeDesktopProcessSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	var available string
	for _, profile := range []string{nativeIndependentDesktopProfile(false), nativeIndependentDesktopProfile(true)} {
		existing := slices.IndexFunc(instances, func(instance nativeDesktopInstance) bool {
			return sameNativePath(instance.profile, profile)
		})
		if existing < 0 {
			if available == "" {
				available = profile
			}
			continue
		}
		instance := instances[existing]
		if instance.uses(bridgeURL) {
			if connected, err := windowsDesktopConnected(ctx, bridgeURL, bridgePort, profile); err != nil {
				return nil, err
			} else if connected != nil && connected.pid == instance.pid && connected.start == instance.start && connected.independent() {
				return connected, nil
			}
		}
	}
	if available == "" {
		return nil, errors.New("DESKTOP_PROFILE_IN_USE")
	}
	if err := launchWindowsDesktopInstance(ctx, available, bridgeURL); err != nil {
		return nil, err
	}
	return waitNativeDesktopReadiness(ctx, func(ctx context.Context) (*nativeDesktopInstance, error) {
		instance, err := windowsDesktopConnected(ctx, bridgeURL, bridgePort, available)
		if err == nil && instance != nil && !instance.independent() {
			return nil, errors.New("DESKTOP_RECOVERY_TARGET_CHANGED")
		}
		return instance, err
	})
}

func windowsIndependentDesktopPreparation(ctx context.Context, s *service) (object, error) {
	private, err := s.desktopBackendRPC(ctx, "arc")
	if err == nil {
		bridgeURL, bridgePort := windowsArcBridgeInfo()
		if bridgePort == 0 || !windowsBridgeListening(bridgePort) {
			err = errors.New("DESKTOP_BRIDGE_UNAVAILABLE")
		} else if _, issue := private.call(ctx, "thread/loaded/list", object{"limit": 1}, 3*time.Second); issue != nil {
			err = issue
		} else {
			instance, issue := windowsIndependentForBackend(ctx, bridgeURL, bridgePort)
			if issue == nil {
				return desktopBackendPreparation(instance, "arc", nil), nil
			}
			err = issue
		}
	}
	switch err.Error() {
	case "DESKTOP_PROFILE_IN_USE", "DESKTOP_RECOVERY_TARGET_CHANGED":
		return nil, err
	}
	if err := startWindowsSharedDesktopDaemon(ctx); err != nil {
		return nil, err
	}
	if _, err := s.desktopBackendRPC(ctx, "shared"); err != nil {
		return nil, err
	}
	socket, err := nativeSharedDesktopSocket()
	if err != nil {
		return nil, err
	}
	bridgeURL, bridgePort, err := ensureWindowsSharedDesktopBridge(ctx, socket)
	if err != nil {
		return nil, err
	}
	instance, err := windowsIndependentForBackend(ctx, bridgeURL, bridgePort)
	if err != nil {
		return nil, err
	}
	return desktopBackendPreparation(instance, "shared", "private-unreachable"), nil
}

func windowsNativeDesktopPreparation(ctx context.Context, s *service, receipt, settings object) (object, error) {
	if fixtureUsesDesktop != nil {
		return nil, nil
	}
	s.codex.backends.preparation.Lock()
	defer s.codex.backends.preparation.Unlock()
	instances, err := nativeDesktopProcessSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	choice, policy := text(receipt["desktopRecovery"], "choice"), text(settings, "desktopRecovery")
	if choice == "restart" || choice == "independent" {
		policy = choice
	}
	if len(instances) != 0 && !slices.ContainsFunc(instances, func(instance nativeDesktopInstance) bool { return !instance.independent() }) {
		return windowsIndependentDesktopPreparation(ctx, s)
	}
	if _, err := s.nativeDesktop(ctx); err == nil {
		return object{"state": "ready", "transport": "ipc"}, nil
	} else if !desktopMissingEndpoint(err) && !desktopDiscoveryPending(err) && controlFailure(err)["code"] != "DESKTOP_IPC_CONNECT_FAILED" {
		return nil, err
	}
	connectedShared := func(ctx context.Context) (*nativeDesktopInstance, error) {
		socket, err := nativeSharedDesktopSocket()
		if err != nil {
			return nil, nil
		}
		bridgeURL, bridgePort := windowsSharedBridgeInfo(socket)
		if bridgePort == 0 || !windowsBridgeListening(bridgePort) {
			return nil, nil
		}
		instance, err := windowsDesktopConnected(ctx, bridgeURL, bridgePort, "")
		if instance == nil || err != nil {
			return instance, err
		}
		_, err = s.desktopBackendRPC(ctx, "shared")
		return instance, err
	}
	if instance, err := connectedShared(ctx); instance != nil && err == nil {
		if instance.independent() {
			return windowsIndependentDesktopPreparation(ctx, s)
		}
		return desktopBackendPreparation(instance, "shared", nil), nil
	} else if err != nil && policy != "independent" {
		return nil, err
	}
	if policy == "independent" {
		return windowsIndependentDesktopPreparation(ctx, s)
	}
	if bridgeURL, bridgePort := windowsArcBridgeInfo(); bridgePort != 0 && windowsBridgeListening(bridgePort) {
		if slices.ContainsFunc(instances, func(instance nativeDesktopInstance) bool {
			return instance.independent() && instance.uses(bridgeURL)
		}) {
			return windowsIndependentDesktopPreparation(ctx, s)
		}
	}
	var candidate *nativeDesktopInstance
	ambiguous := false
	for _, instance := range instances {
		if isNativeIndependentDesktopProfile(instance.profile) {
			continue
		}
		if instance.profile == "" {
			candidate, ambiguous = &instance, false
			break
		}
		if candidate == nil {
			candidate = &instance
		} else {
			ambiguous = true
		}
	}
	var target any
	if candidate != nil && !ambiguous {
		target = candidate.identity()
	}
	confirmed := choice == "restart" && wire(field(receipt["desktopRecovery"], "target")) == wire(target)
	reason := "desktop-not-ready"
	switch {
	case ambiguous:
		reason = "ambiguous-desktop"
	case policy == "restart" && target != nil && !confirmed:
		reason = "activity-unconfirmed"
	}
	if ambiguous || policy != "restart" || target != nil && !confirmed {
		return object{"state": "waiting-for-local", "decisionId": id(), "reason": reason, "target": target}, nil
	}
	if err := startWindowsSharedDesktopDaemon(ctx); err != nil {
		return nil, err
	}
	socket, err := nativeSharedDesktopSocket()
	if err != nil {
		return nil, err
	}
	bridgeURL, bridgePort, err := ensureWindowsSharedDesktopBridge(ctx, socket)
	if err != nil {
		return nil, err
	}
	if instance, err := connectedShared(ctx); err != nil {
		return nil, err
	} else if instance != nil {
		return desktopBackendPreparation(instance, "shared", nil), nil
	}
	profile := ""
	if candidate != nil {
		profile = candidate.profile
		if err := quitWindowsDesktopInstance(ctx, *candidate); candidate.running() && err != nil {
			return nil, err
		}
		wait, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		for candidate.running() {
			select {
			case <-wait.Done():
				return nil, errors.New("DESKTOP_RECOVERY_QUIT_TIMEOUT")
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	if err := launchWindowsDesktopInstance(ctx, profile, bridgeURL); err != nil {
		return nil, err
	}
	instance, err := waitNativeDesktopReadiness(ctx, func(ctx context.Context) (*nativeDesktopInstance, error) {
		found, err := windowsDesktopConnected(ctx, bridgeURL, bridgePort, profile)
		if found == nil || err != nil {
			return found, err
		}
		_, err = s.desktopBackendRPC(ctx, "shared")
		return found, err
	})
	if err != nil {
		return nil, err
	}
	return desktopBackendPreparation(instance, "shared", nil), nil
}

func revealWindowsNativeDesktopBackendTask(ctx context.Context, thread string, binding object) error {
	target := binding["desktopTarget"]
	pid := int(uintOr(field(target, "pid"), 0))
	start := text(target, "start")
	if pid <= 0 || start == "" || platform.ProcessStart(pid) != start {
		return errors.New("DESKTOP_RECOVERY_TARGET_CHANGED")
	}
	instances, err := nativeDesktopProcessSnapshot(ctx)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(instances, func(instance nativeDesktopInstance) bool {
		return instance.pid == pid && instance.start == start
	})
	if index < 0 {
		return errors.New("DESKTOP_RECOVERY_TARGET_CHANGED")
	}
	instance := instances[index]
	var bridgeURL string
	var bridgePort uint16
	if binding["backend"] == "arc" {
		bridgeURL, bridgePort = windowsArcBridgeInfo()
	} else if socket, err := nativeSharedDesktopSocket(); err == nil {
		bridgeURL, bridgePort = windowsSharedBridgeInfo(socket)
	}
	if bridgePort == 0 || bridgeURL == "" {
		return errors.New("DESKTOP_BRIDGE_UNAVAILABLE")
	}
	owner, err := windowsDesktopConnected(ctx, bridgeURL, bridgePort, instance.profile)
	if err != nil {
		return err
	}
	if owner == nil || owner.pid != pid || owner.start != start {
		return errors.New("DESKTOP_RECOVERY_TARGET_CHANGED")
	}
	return revealWindowsDesktopURL(ctx, instance, "codex://threads/"+thread)
}

func windowsNativeDesktopReadiness(ctx context.Context, s *service) (string, bool) {
	if bridgeURL, bridgePort := windowsArcBridgeInfo(); bridgePort != 0 && windowsBridgeListening(bridgePort) {
		if instance, err := windowsDesktopConnected(ctx, bridgeURL, bridgePort, ""); err == nil && instance != nil && instance.independent() {
			if _, err := s.desktopBackendRPC(ctx, "arc"); err == nil {
				return "private-app-server", true
			}
		}
	}
	if socket, err := nativeSharedDesktopSocket(); err == nil {
		if bridgeURL, bridgePort := windowsSharedBridgeInfo(socket); bridgePort != 0 && windowsBridgeListening(bridgePort) {
			if instance, err := windowsDesktopConnected(ctx, bridgeURL, bridgePort, ""); err == nil && instance != nil {
				if _, err := s.desktopBackendRPC(ctx, "shared"); err == nil {
					return "local-daemon", true
				}
			}
		}
	}
	return "", false
}

func init() {
	prepareNativeDesktopBackend = windowsNativeDesktopPreparation
	revealNativeDesktopBackendTask = revealWindowsNativeDesktopBackendTask
	desktopDaemonReadiness = windowsNativeDesktopReadiness
}
