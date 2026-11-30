package core

import (
	"context"
	"errors"
	"time"
)

type desktopSettledTurn struct {
	rpc  *rpcConnection
	next time.Time
	busy bool
}

func (s *service) codexRPCObserver() rpcObserver {
	observer := s.events.rpcObserver()
	if nativeDesktopBackendViewReady == nil || fixtureUsesDesktop != nil {
		return observer
	}
	observe := observer.event
	observer.event = func(rpc *rpcConnection, method string, params any) {
		observe(rpc, method, params)
		if method != "turn/completed" {
			return
		}
		if thread := text(params, "threadId"); thread != "" {
			s.codex.desktopSettled.Store(thread, &desktopSettledTurn{rpc: rpc})
		}
	}
	return observer
}

func (s *service) releaseSettledDesktopSubscriptions(ctx context.Context, home, thread string, binding object, rpc *rpcConnection) (bool, error) {
	if !rpc.alive.Load() || binding["transport"] != "local-daemon" {
		return true, nil
	}
	slots := &s.codex.backends
	slots.Lock()
	s.codex.mu.Lock()
	selected := slots.shared == rpc
	if binding["backend"] == "arc" {
		selected = slots.private == rpc || s.codex.utility == rpc && rpc.host != nil
	}
	s.codex.mu.Unlock()
	slots.Unlock()
	if !selected {
		return true, nil
	}
	// A terminal notification can precede the idle status update. Check native
	// state and drop only the subscription on the connection that observed it.
	release := func(member string) (bool, error) {
		unlock := lockReceipt("codex-thread:" + member)
		defer unlock()
		active, err := desktopHandbackActive(ctx, s, rpc, member)
		if err != nil || active {
			return false, err
		}
		reply, err := rpc.call(ctx, "thread/unsubscribe", object{"threadId": member}, 3*time.Second)
		if err != nil {
			return false, err
		}
		switch field(reply, "status") {
		case "unsubscribed", "notLoaded", "notSubscribed":
			return true, nil
		default:
			return false, errors.New("DESKTOP_SUBSCRIPTION_RELEASE_UNCONFIRMED")
		}
	}
	released, err := release(thread)
	if err != nil || !released {
		return released, err
	}
	descendants, err := desktopHandbackDescendants(ctx, rpc, home, thread)
	if err != nil {
		return false, err
	}
	allReleased := true
	for _, edge := range descendants {
		released, err := release(edge[0])
		if err != nil {
			return false, err
		}
		allReleased = allReleased && released
	}
	if allReleased {
		recordLog("INFO", "Released idle ARC Desktop daemon subscriptions for thread "+thread, nil)
	}
	return allReleased, nil
}
