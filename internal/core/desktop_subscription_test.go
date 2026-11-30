package core

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestDesktopDaemonSettledSubscriptionCanResume(t *testing.T) {
	// Recurring bug class: lifecycle Desktop can stay open while ARC releases idle subscriptions and reacquires the same thread for a later turn.
	t.Setenv("ARC_STATE_DIR", t.TempDir())
	thread, child := id(), id()
	binding := object{"owner": "desktop", "transport": "local-daemon", "backend": "shared"}

	client, server := net.Pipe()
	defer server.Close()
	s := &service{}
	rpc := &rpcConnection{
		frames: &rpcLineFrames{client, bufio.NewScanner(client)},
		role:   rpcSharedDesktop, observer: s.events.rpcObserver(),
		pending: make(map[string]chan rpcResult), readDone: make(chan struct{}),
	}
	rpc.alive.Store(true)
	s.codex.backends.shared = rpc
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go rpc.readLoop(ctx)
	defer func() {
		_ = client.Close()
		<-rpc.readDone
	}()
	var active, subscribed, childSubscribed atomic.Bool
	active.Store(true)
	subscribed.Store(true)
	childSubscribed.Store(true)
	rpc.threadSubscriptions.Store(thread, struct{}{})
	go func() {
		decoder, encoder := json.NewDecoder(server), json.NewEncoder(server)
		for {
			var request object
			if decoder.Decode(&request) != nil {
				return
			}
			member := text(request["params"], "threadId")
			var result object
			switch request["method"] {
			case "thread/read":
				status := "idle"
				if member == thread && active.Load() {
					status = "active"
				}
				result = object{"thread": object{"id": member, "status": object{"type": status}}}
			case "thread/unsubscribe":
				if member == thread {
					subscribed.Store(false)
				} else if member == child {
					childSubscribed.Store(false)
				}
				result = object{"status": "unsubscribed"}
			case "thread/list":
				result = object{"data": []object{{"id": child, "source": object{
					"subAgent": object{"thread_spawn": object{"parent_thread_id": thread}},
				}}}}
			case "thread/resume":
				subscribed.Store(true)
				result = object{"thread": object{"id": member}}
			}
			if encoder.Encode(object{"id": request["id"], "result": result}) != nil {
				return
			}
		}
	}()
	if complete, err := s.releaseSettledDesktopSubscriptions(ctx, t.TempDir(), thread, binding, rpc); err != nil || complete || !subscribed.Load() {
		t.Fatalf("active turn was not retained: complete=%v err=%v", complete, err)
	}
	active.Store(false)
	if complete, err := s.releaseSettledDesktopSubscriptions(ctx, t.TempDir(), thread, binding, rpc); err != nil || !complete || subscribed.Load() || childSubscribed.Load() {
		t.Fatalf("idle turn and descendant subscriptions were not released: complete=%v err=%v", complete, err)
	}
	if err := rpc.ensureThreadSubscription(ctx, thread); err != nil || !subscribed.Load() {
		t.Fatalf("follow-up did not reattach to the same native thread: %v", err)
	}
}
