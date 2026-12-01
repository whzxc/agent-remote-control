package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

func codexStaleInteraction(thread string) error {
	args := object{}
	if thread != "" {
		args["threadId"] = thread
	}
	return dispatchObjectError(object{"code": "STALE_INTERACTION",
		"message": "The original interaction is no longer exposed by its owner. Read the current native interactions and answer the exact current request; do not replay a previous approval.",
		"next":    object{"via": "query", "op": "codex_pending", "args": args}})
}

func respondCodexMutation(ctx context.Context, r operationRequest, row object) (object, error) {
	args := obj(row["arguments"])
	key, session, thread := text(args, "id"), text(args, "backendSession"), text(args, "threadId")
	var resolved object
	if args["respondToken"] != nil {
		var err error
		resolved, err = resolveRespondToken(ctx, args)
		if err != nil {
			return nil, err
		}
		key = text(resolved, "responseId")
		if key == "" {
			key = wire(resolved["id"])
		}
		session, thread = text(resolved, "backendSession"), text(resolved["params"], "threadId")
	}
	var identity any
	if unmarshalJSON([]byte(key), &identity) == nil {
		parts := arr(identity)
		if len(parts) >= 2 && parts[0] == "desktop" {
			thread = str(parts[1])
			if len(parts) == 5 && parts[3] == codexAsyncQuestion {
				binding, err := codexDesktopBinding(thread)
				if err != nil {
					return nil, err
				}
				if binding["transport"] == "local-daemon" {
					return respondDaemonAsyncQuestion(ctx, r.service, row, args, resolved, session, thread, str(parts[2]), key)
				}
			}
			if d, err := r.service.nativeDesktop(ctx); err == nil {
				if session != d.session && text(resolved, "owner") != "desktop" {
					known, err := recoverableNotificationResponse(ctx, key, session)
					if err != nil {
						return nil, err
					}
					if !known {
						return nil, codexStaleInteraction(thread)
					}
				}
				if owner, err := d.owner(ctx, thread); err == nil {
					if _, err := d.refreshInteractions(ctx, thread, owner); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	unlock := lockReceipt("interaction:" + key)
	defer unlock()
	s := r.service
	s.events.Lock()
	pending := clone(s.events.pending[key])
	s.events.Unlock()
	if pending == nil || session != text(pending, "backendSession") && pending["owner"] != "desktop" {
		return nil, codexStaleInteraction(thread)
	}
	if resolved != nil {
		if connection := text(resolved, "connection"); connection != "" && connection != pending["connection"] {
			return nil, codexStaleInteraction(thread)
		}
		if field(pending["params"], "threadId") != field(resolved["params"], "threadId") ||
			field(pending["params"], "turnId") != field(resolved["params"], "turnId") {
			return nil, errors.New("RESPOND_TOKEN_SCOPE_MISMATCH")
		}
	}
	thread = text(pending["params"], "threadId")
	unlockThread := lockReceipt("codex-thread:" + thread)
	defer unlockThread()
	_, result := args["result"]
	_, failure := args["error"]
	if result == failure {
		return nil, errors.New("provide exactly one of result/error")
	}
	if pending["owner"] == "desktop" {
		if failure {
			return nil, errors.New("Desktop responses require result; use the native decline/cancel response")
		}
		return respondDesktopMutation(ctx, r.service, row, args, pending, thread, key)
	}
	rpc := s.interactionRPC(session, text(pending, "connection"))
	if rpc == nil {
		return nil, codexStaleInteraction(thread)
	}
	row["threadId"], row["turnId"] = thread, field(pending["params"], "turnId")
	if err := codexMutationCheckpoint(ctx, row, "responding"); err != nil {
		return nil, err
	}
	if err := noteExternalResponse(thread, pending, nil); err != nil {
		return nil, err
	}
	response := object{"id": pending["id"]}
	if result {
		response["result"] = args["result"]
	} else {
		response["error"] = args["error"]
	}
	if err := rpc.write(ctx, response); err != nil {
		return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: %w", err)
	}
	if err := recordInteractionAnswer(ctx, pending, args); err != nil {
		return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: response sent; answer persistence failed: %w", err)
	}
	s.events.Lock()
	if field(s.events.pending[key], "connection") == rpc.connection {
		delete(s.events.pending, key)
		s.events.signal()
	}
	s.events.Unlock()
	if err := consumeRespondToken(ctx, args); err != nil {
		return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: response sent; token persistence failed: %w", err)
	}
	return object{"responseSent": true, "backendSession": session, "id": key}, nil
}

func respondDesktopMutation(ctx context.Context, s *service, receipt, args, pending object, thread, key string) (object, error) {
	d, err := s.nativeDesktop(ctx)
	if err != nil {
		return nil, err
	}
	var baseline object
	if pending["method"] == codexAsyncQuestion {
		state, err := requestCodexNative(ctx, s, "thread/read", object{"threadId": thread, "includeTurns": false}, 10*time.Second)
		if err != nil {
			baseline = object{"unavailable": err.Error()}
		} else {
			baseline = captureNativeChangeBaseline(ctx, text(field(state, "thread"), "cwd"))
		}
	}
	return respondOwnedInteraction(ctx, receipt, args, pending, thread, baseline, func() (object, error) {
		return d.respond(ctx, thread, key, args["result"])
	})
}

func respondDaemonAsyncQuestion(ctx context.Context, s *service, receipt, args, resolved object, session, thread, turn, key string) (object, error) {
	if thread == "" || turn == "" {
		return nil, codexStaleInteraction(thread)
	}
	if asserted, ok := args["threadId"].(string); ok && asserted != thread {
		return nil, errors.New("RESPOND_TOKEN_SCOPE_MISMATCH")
	}
	_, result := args["result"]
	_, failure := args["error"]
	if !result || failure {
		return nil, errors.New("Asynchronous questions require result.answer")
	}
	if resolved == nil && session != text(s.metadata, "instance") {
		known, err := recoverableNotificationResponse(ctx, key, session)
		if err != nil {
			return nil, err
		}
		if !known {
			return nil, codexStaleInteraction(thread)
		}
	}
	unlock := lockReceipt("codex-thread:" + thread)
	defer unlock()
	observation, err := readCodexObservation(ctx, s, thread, &turn, false, false)
	if err != nil {
		return nil, err
	}
	requests, _ := observation["pending"].([]object)
	i := slices.IndexFunc(requests, func(row object) bool { return row["responseId"] == key })
	if i < 0 {
		return nil, codexStaleInteraction(thread)
	}
	pending := requests[i]
	baseline := captureNativeChangeBaseline(ctx, text(observation["thread"], "cwd"))
	return respondOwnedInteraction(ctx, receipt, args, pending, thread, baseline, func() (object, error) {
		turns := arr(field(observation["thread"], "turns"))
		next, err := sendCodexAsyncAnswer(ctx, thread, turns, pending, args["result"], func(ctx context.Context, method string, params object) (any, error) {
			return requestCodexNative(ctx, s, method, params, 10*time.Second)
		})
		if err != nil {
			return nil, err
		}
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		for {
			current, err := readCodexObservation(check, s, thread, &turn, false, false)
			if err != nil {
				return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: %w", err)
			}
			if codexAsyncAnswers(arr(field(current["thread"], "turns")))[text(pending, "nativeId")] {
				return object{"responseSent": true, "resolved": true, "threadId": thread, "id": key, "backendSession": pending["backendSession"],
					"nextTurnId": next, "answeredTurnId": turn}, nil
			}
			select {
			case <-check.Done():
				return nil, errors.New("SUBMISSION_UNCONFIRMED: the native answer is not visible; read before retrying")
			case <-time.After(100 * time.Millisecond):
			}
		}
	})
}

func respondOwnedInteraction(ctx context.Context, receipt, args, pending object, thread string, baseline object, respond func() (object, error)) (object, error) {
	receipt["threadId"], receipt["turnId"] = thread, field(pending["params"], "turnId")
	if err := codexMutationCheckpoint(ctx, receipt, "responding"); err != nil {
		return nil, err
	}
	if err := noteExternalResponse(thread, pending, nil); err != nil {
		return nil, err
	}
	value, err := respond()
	if err != nil {
		if persistErr := noteExternalResponse(thread, pending, err); persistErr != nil {
			return nil, persistErr
		}
		return nil, err
	}
	if err := recordInteractionAnswer(ctx, pending, args); err != nil {
		return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: response sent; answer persistence failed: %w", err)
	}
	if next := text(value, "nextTurnId"); next != "" {
		if err := recordNativeChangeBaseline(thread, next, baseline); err != nil {
			recordLog("WARN", err.Error(), nil)
		}
		if err := bindNotification(ctx, object{}, thread, next, "", nil); err != nil {
			return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: %w", err)
		}
		if err := inheritNotificationBinding(ctx, thread, text(value, "answeredTurnId"), next); err != nil {
			return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: %w", err)
		}
	}
	if err := consumeRespondToken(ctx, args); err != nil {
		return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: response sent; token persistence failed: %w", err)
	}
	return value, nil
}

func init() {
	nativeEventObserved = append(nativeEventObserved, func(events *nativeEvents, _ string, method string, params any, _ string) {
		if events.durable || method != "turn/completed" {
			return
		}
		thread, turn := text(params, "threadId"), text(field(params, "turn"), "id")
		if thread == "" || turn == "" || events.taskTimelines[thread] != nil {
			return
		}
		for _, request := range events.pending {
			if field(request["params"], "threadId") == thread && field(request["params"], "turnId") == turn {
				events.taskTrackingTimeline(thread)
				return
			}
		}
	})
	readThreadPending = func(ctx context.Context, s *service, thread string) ([]object, error) {
		binding, err := codexDesktopBinding(thread)
		if err != nil {
			return nil, err
		}
		if binding["transport"] == "local-daemon" {
			observation, err := readCodexObservation(ctx, s, thread, nil, false, false)
			pending, _ := observation["pending"].([]object)
			return pending, err
		}
		_, err = readCodexMetadata(ctx, s, thread)
		return s.events.pendingInteractions(), err
	}
	authorizeNativeInteraction = func(ctx context.Context, request object) error {
		if err := notificationRoutingObserve("codex", text(request["params"], "threadId"), request); err != nil {
			return err
		}
		return issueRespondToken(text(currentOrigin(ctx), "sourceId"), request)
	}
	registerOperation("codex_respond", codexWriteOperation("respond", respondCodexMutation), nil)
}
