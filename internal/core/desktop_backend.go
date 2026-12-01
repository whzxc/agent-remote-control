package core

import (
	"context"
	"errors"
	"sync"
)

type nativeDesktopBackends struct {
	sync.Mutex
	preparation sync.Mutex
	shared      *rpcConnection
	private     *rpcConnection
}

var nativeDesktopSharedSocket func() (string, error)
var prepareNativeDesktopBackend func(context.Context, *service, object, object) (object, error)
var nativeDesktopBackendViewReady func(context.Context, object) bool
var revealNativeDesktopBackendTask func(context.Context, string, object) error

// The caller holds the Codex state mutex.
func (state *nativeCodexState) detachedUtilityLocked() *rpcConnection {
	if rpc := state.utility; rpc != nil && rpc.host != nil && rpc.alive.Load() {
		return rpc
	}
	return nil
}

func (s *service) desktopReadOnUtility(backend string) (*rpcConnection, error) {
	if backend != "arc" || nativeDesktopSharedSocket == nil {
		return nil, nil
	}
	state := &s.codex
	state.mu.Lock()
	defer state.mu.Unlock()
	rpc := state.detachedUtilityLocked()
	if rpc == nil {
		return nil, nil
	}
	// The Desktop backend and the read-only fallback use this same connection.
	// Checking ownership cannot change the route for this request.
	return rpc, state.launches.run(func() error { return nil })
}

func (s *service) desktopBackendRPC(ctx context.Context, backend string) (*rpcConnection, error) {
	if nativeDesktopSharedSocket == nil {
		return nil, errors.New("DESKTOP_SHARED_DAEMON_UNSUPPORTED")
	}
	state := &s.codex
	slots := &state.backends
	slots.Lock()
	defer slots.Unlock()
	if err := state.launches.run(func() error { return nil }); err != nil {
		return nil, err
	}
	binary, home, err := codexInputs()
	if err != nil {
		return nil, err
	}
	if backend != "arc" {
		if connection := slots.shared; connection != nil {
			if connection.alive.Load() {
				return connection, nil
			}
			connection.close()
		}
		socket, err := nativeDesktopSharedSocket()
		if err != nil {
			return nil, err
		}
		err = state.launches.run(func() error {
			var issue error
			slots.shared, issue = connectSharedDesktopRPC(ctx, binary, home, socket, s.codexRPCObserver())
			return issue
		})
		return slots.shared, err
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if utility := state.detachedUtilityLocked(); utility != nil {
		return utility, nil
	}
	current := state.utility
	if private := slots.private; private != nil && private.alive.Load() {
		return private, nil
	}
	session, role := text(s.metadata, "instance"), rpcConnector
	if current != nil && current.alive.Load() {
		session, role = id(), rpcPrivateDesktop
	} else if current != nil {
		current.close()
		state.utility = nil
	}
	rpc, err := rpcConnectHost(ctx, binary, home, session, &state.launches, role, s.codexRPCObserver())
	if err != nil {
		return nil, err
	}
	if role == rpcPrivateDesktop {
		slots.private = rpc
	} else {
		state.utility = rpc
	}
	return rpc, nil
}

func (s *service) closeDesktopBackendConnections() {
	slots := &s.codex.backends
	slots.Lock()
	defer slots.Unlock()
	for _, rpc := range []*rpcConnection{slots.shared, slots.private} {
		if rpc != nil {
			rpc.close()
		}
	}
	slots.shared, slots.private = nil, nil
}

func (s *service) interactionRPC(session, connection string) *rpcConnection {
	s.codex.backends.Lock()
	defer s.codex.backends.Unlock()
	s.codex.mu.Lock()
	defer s.codex.mu.Unlock()
	for _, rpc := range []*rpcConnection{s.codex.utility, s.codex.backends.shared, s.codex.backends.private} {
		if rpc != nil && rpc.alive.Load() && rpc.session == session && rpc.connection == connection {
			return rpc
		}
	}
	return nil
}

func nativeDesktopProxyIdentity(connection *rpcConnection) object {
	if connection == nil {
		return nil
	}
	return object{"pid": connection.pid, "start": connection.processStart, "connection": connection.connection}
}
