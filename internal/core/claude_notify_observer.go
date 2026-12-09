package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

func notificationObservationReusable(b object) bool {
	observed := obj(b["observation"])
	final := notificationTerminal(text(observed, "state")) && observed["reconciliation"] == "reconciled"
	if !final && observed["reconciliation"] != "unavailable-after-restart" || len(arr(b["waiting"])) != 0 {
		return false
	}
	if slices.Contains([]string{"scheduled", "submitting"}, text(b["retry"], "status")) {
		return false
	}
	return !slices.ContainsFunc(arr(b["deliveries"]), func(row any) bool {
		d := obj(row)
		return obj(d["interaction"]) != nil && field(d["interaction"], "resolved") != true && (d["status"] == "pending" || d["status"] == "sending")
	})
}

func handleNotificationObservation(ctx context.Context, s *service, thread, turn string, observation object) error {
	notificationEventOperation.Lock()
	b, err := loadNotificationBindingInContext(ctx, notificationBindingPath(thread, turn))
	if err != nil || b == nil || !notificationObservationMatches(b, observation) {
		notificationEventOperation.Unlock()
		return err
	}
	incoming := clone(observation)
	if incoming == nil {
		incoming = object{}
	}
	_, nativeState, _, _ := nativeNotificationLifecycle(notificationAgent(b), thread, turn, nil, incoming)
	checkpoint, state, reason, conflict := nativeNotificationLifecycle(notificationAgent(b), thread, turn, b["lifecycle"], incoming)
	observation = clone(incoming)
	observation["state"], observation["reason"], observation["conflict"] = state, reason, conflict
	if checkpoint != nil {
		b["lifecycle"] = checkpoint
	}
	notificationEventOperation.Unlock()

	if state == "failed" && s != nil {
		wait, err := handleNotificationRetry(ctx, s, b, observation)
		if wait || err != nil {
			return err
		}
	}
	if s != nil && notificationAgent(b) == "codex" && nativeState == "completed" && !notificationTerminal(text(b["observation"], "state")) &&
		!notificationEmptyCompletion(b, observation) {
		incoming["changes"] = nativeNotificationChanges(ctx, s, thread, turn)
	}
	if s != nil && notificationAgent(b) == "codex" && notificationTerminal(nativeState) && b["device"] == nil &&
		!notificationTerminal(text(b["observation"], "state")) {
		at := text(b["observation"], "observedAt")
		reconciled := text(b["observation"], "reconciliation") == "pending-after-restart" || text(b["observation"], "reconciliation") == "unavailable-after-restart"
		if rows, err := completeDispatch(ctx, s, thread, turn, checkpoint, at, reconciled); err == nil && len(rows) != 0 {
			incoming["dispatches"] = rows
		}
	}
	notificationEventOperation.Lock()
	defer notificationEventOperation.Unlock()
	b, err = loadNotificationBindingInContext(ctx, notificationBindingPath(thread, turn))
	if err != nil || b == nil {
		return err
	}
	checkpoint, state, reason, conflict = nativeNotificationLifecycle(notificationAgent(b), thread, turn, b["lifecycle"], incoming)
	observation = clone(incoming)
	observation["state"], observation["reason"], observation["conflict"] = state, reason, conflict
	if checkpoint != nil {
		b["lifecycle"] = checkpoint
	}
	nativeTerminal := notificationTerminal(nativeState) && notificationContinuationState(nativeState) == notificationContinuationState(state)
	return projectNotificationObservation(b, observation, nativeTerminal)
}

func projectNotificationObservation(b, observed object, nativeTerminal bool) error {
	old := obj(b["observation"])
	state := text(observed, "state")
	diag := object{"state": state, "reason": observed["reason"], "runtimeSource": observed["runtimeSource"], "runtimeStatus": observed["runtimeStatus"],
		"recordedStatus": observed["recordedStatus"], "conflict": observed["conflict"], "observedAt": observed["observedAt"],
		"progressStalled": observed["progressStalled"], "progress": nil, "reconciliation": "reconciled"}
	if state == "unconfirmed" {
		attempts := min(uintOr(old["reconciliationAttempts"], 0)+1, 3)
		diag["observedAt"], diag["reconciliationAttempts"], diag["lastError"] = old["observedAt"], attempts, observed["reason"]
		diag["reconciliation"] = "pending-after-restart"
		if attempts == 3 {
			diag["reconciliation"] = "unavailable-after-restart"
		}
	}
	if observed["progressStalled"] == true {
		progress := obj(observed["progress"])
		diag["progress"] = object{"progressStalled": true, "reason": progress["reason"], "evidence": progress["evidence"], "next": progress["next"]}
	}
	if title := text(observed, "title"); strings.TrimSpace(title) != "" {
		b["threadTitle"] = title
	}
	if err := adoptNotificationContinuation(b, observed); err != nil {
		return err
	}
	b["observation"] = diag
	if field(b["successor"], "inherited") == true {
		rows, err := notificationBindingsForThread(text(b, "threadId"))
		if err != nil {
			return err
		}
		if next := notificationContinuationNotice(b, observed, rows); next != nil {
			observed["continuation"] = next
		}
	}
	deliveries := arr(b["deliveries"])
	if !notificationObservationChanged(old, diag) {
		diag["observedAt"] = old["observedAt"]
	}
	interaction := arr(observed["interaction"])
	if state != "unconfirmed" {
		for _, item := range deliveries {
			d := obj(item)
			if prior := obj(d["interaction"]); prior != nil && prior["resolved"] != true {
				current := slices.IndexFunc(interaction, func(row any) bool {
					return wire(field(row, "id")) == wire(prior["id"]) && field(row, "resolved") != true
				})
				if current < 0 {
					prior["resolved"] = true
					if d["status"] == "pending" {
						d["status"] = "resolved"
					}
				} else if d["status"] == "pending" {
					d["interaction"] = clone(obj(interaction[current]))
				}
			}
			if d["taskState"] == "interaction-required" && d["interaction"] == nil && d["status"] == "pending" && state != "interaction-required" {
				d["status"] = "resolved"
			}
			if strings.HasPrefix(text(d, "key"), "progress-stalled") && (d["status"] == "pending" || d["status"] == "delivered") &&
				(observed["progressStalled"] != true || field(field(d["progress"], "evidence"), "lastActivityAt") != field(field(observed["progress"], "evidence"), "lastActivityAt")) {
				d["status"] = "resolved"
			}
		}
	}
	events := notificationTransitions(b, observed, nativeTerminal)
	if notificationTerminal(state) && nativeTerminal {
		if d := find(deliveries, "key", "terminal"); d != nil && (d["status"] == "pending" || d["status"] == "sending") {
			d["state"], d["taskState"] = notificationContinuationState(state), state
			if state == "completed" && observed["finalResponse"] != nil {
				d["finalResponse"] = observed["finalResponse"]
			}
		}
	}
	start := len(deliveries)
	at := notificationClock()
	for _, e := range events {
		if find(deliveries, "key", e.key) != nil {
			continue
		}
		d := object{"subscription": "", "channel": b["channel"], "key": e.key, "target": text(b, "target"),
			"eventId":   hash([]byte(wire([]any{b["agent"], b["threadId"], b["turnId"], e.key}))),
			"createdAt": at.Unix(), "batch": "", "attemptedAt": 0, "attempts": []any{}, "error": nil,
			"state": e.label, "taskState": e.taskState, "status": "pending", "timing": newNotificationTiming(at.UnixMilli()),
			"tokenCharged": false, "failures": 0, "nextAttemptAt": 0, "digest": false}
		if b["peerController"] != nil || localAutoReceipt(b) && b["target"] == nil {
			d["status"] = "inbox-only"
		}
		for _, k := range []string{"externalUserInputs", "changes", "dispatches", "continuation", "reconciliation"} {
			if observed[k] != nil {
				d[k] = observed[k]
			}
		}
		if e.interaction != nil {
			d["interaction"] = clone(e.interaction)
		}
		if state == "completed" && observed["finalResponse"] != nil {
			d["finalResponse"] = observed["finalResponse"]
		} else if observed["error"] != nil && notificationTerminal(state) {
			d["taskError"] = observed["error"]
		}
		if diag["progress"] != nil {
			d["progress"] = diag["progress"]
		}
		deliveries = append(deliveries, d)
	}
	b["deliveries"] = deliveries
	source := text(b, "sourceId")
	for _, item := range deliveries {
		if d := obj(item); obj(d["interaction"]) != nil {
			if err := observeNotificationRouting(notificationAgent(b), text(b, "threadId"), obj(d["interaction"])); err != nil {
				return err
			}
		}
	}
	if controller := text(b, "peerController"); controller != "" {
		if err := persistNotificationBinding(b); err != nil {
			return err
		}
		for _, item := range deliveries[start:] {
			d := obj(item)
			event := notificationEvent(b, d)
			event["state"] = d["state"]
			notificationObservePeer(controller, event)
		}
		return nil
	}
	for _, item := range deliveries[start:] {
		if err := appendNotificationInbox(source, notificationEvent(b, obj(item))); err != nil {
			return err
		}
	}
	if err := refreshNotificationInbox(source, b); err != nil {
		return err
	}
	if err := persistNotificationBinding(b); err != nil {
		return err
	}
	if len(deliveries) > start {
		notificationSignal()
	}
	return nil
}

type notificationTransition struct {
	key, label, taskState string
	interaction           object
}

func notificationTransitions(b, observed object, nativeTerminal bool) []notificationTransition {
	state := text(observed, "state")
	if observed["conflict"] != nil {
		return nil
	}
	deliveries := arr(b["deliveries"])
	terminal := notificationTerminal(state)
	if state == "running" {
		b["waiting"] = []any{}
		if observed["progressStalled"] == true {
			key := "progress-stalled:" + text(field(observed["progress"], "evidence"), "lastActivityAt")
			if find(deliveries, "key", key) == nil {
				return []notificationTransition{{key, "stalled", state, nil}}
			}
		}
	}
	if state != "interaction-required" && !terminal {
		return nil
	}
	previous := arr(b["waiting"])
	waiting := []any{}
	events := []notificationTransition{}
	add := func(label string, interaction object) {
		waiting = append(waiting, label)
		if id := interaction["id"]; id != nil {
			events = append(events, notificationTransition{"request:" + wire(id), label, "interaction-required", interaction})
		} else if !slices.Contains(previous, any(label)) {
			events = append(events, notificationTransition{fmt.Sprintf("entry:%d:%s", len(deliveries), label), label, state, nil})
		}
	}
	for _, item := range arr(observed["interaction"]) {
		r := obj(item)
		if r == nil || r["resolved"] == true || terminal && r["method"] != codexAsyncQuestion {
			continue
		}
		method := text(r, "method")
		label := "waiting for input"
		if !strings.Contains(method, "requestUserInput") && method != "request_user_input_async" && !strings.Contains(method, "elicitation") && strings.Contains(strings.ToLower(method), "approval") {
			label = "waiting for approval"
		}
		add(label, r)
	}
	for _, item := range [][2]string{{"waitingOnApproval", "waiting for approval"}, {"waitingOnUserInput", "waiting for input"}} {
		if !terminal && slices.Contains(arr(observed["activeFlags"]), any(item[0])) && !slices.Contains(waiting, any(item[1])) {
			add(item[1], nil)
		}
	}
	b["waiting"] = waiting
	if terminal && nativeTerminal && find(deliveries, "key", "terminal") == nil && !notificationEmptyCompletion(b, observed) {
		events = append(events, notificationTransition{"terminal", notificationContinuationState(state), state, nil})
	}
	slices.SortStableFunc(events, func(a, b notificationTransition) int {
		return cmp.Or(strings.Compare(a.key, b.key), strings.Compare(a.label, b.label))
	})
	return slices.CompactFunc(events, func(a, b notificationTransition) bool { return a.key == b.key && a.label == b.label })
}

func refreshNotificationInbox(source string, bind object) error {
	if source == "" {
		return nil
	}
	rows, err := readNotificationInbox(source)
	if err != nil {
		return err
	}
	before := wire(rows)
	for index, row := range rows {
		if d := find(bind["deliveries"], "eventId", text(row, "eventId")); d != nil {
			event := notificationEvent(bind, d)
			for _, k := range []string{"read", "readAt", "attached", "attachedHash"} {
				if value := field(row, k); value != nil {
					event[k] = value
				}
			}
			rows[index] = event
		}
	}
	if wire(rows) != before {
		return save(notificationInboxPath(source), rows)
	}
	return nil
}

func notificationObservationChanged(a, b object) bool {
	previous, next := clone(a), clone(b)
	delete(previous, "observedAt")
	delete(next, "observedAt")
	return wire(previous) != wire(next)
}

func notificationEmptyCompletion(bind, observed object) bool {
	if observed["state"] != "completed" || notificationAgent(bind) != "codex" {
		return false
	}
	if text := str(dispatchFirstString(observed["finalResponse"], field(observed["finalResponse"], "text"))); strings.TrimSpace(text) != "" {
		return false
	}
	return bind["continuationBound"] == true || slices.ContainsFunc(arr(bind["deliveries"]), func(d any) bool {
		return field(field(d, "interaction"), "method") == codexAsyncQuestion
	}) || slices.ContainsFunc(arr(observed["interaction"]), func(row any) bool {
		return field(row, "method") == codexAsyncQuestion
	})
}

func recoverNotificationObservations(ctx context.Context, s *service, retain bool) error {
	defer beginRuntimeWork("notificationObserve")()
	ctx = withRuntimeCost(ctx, "notificationObserver", "poll")
	pass := beginRuntimeObservation()
	ctx = context.WithValue(ctx, runtimeObservationKey{}, pass)
	defer pass.finish()
	finishScan := pass.timePhase("scan")
	if retain {
		if err := pruneNotificationBindings(ctx); err != nil {
			finishScan()
			return err
		}
	}
	notificationEventOperation.Lock()
	rows, err := notificationIndexedBindingsInContext(ctx, "active-due", func(b object) bool {
		return b["scopeEnd"] == nil && b["device"] == nil && !notificationObservationReusable(b)
	})
	notificationEventOperation.Unlock()
	finishScan()
	if err != nil {
		return err
	}
	pass.add("bindingsScanned", uint64(len(rows)))
	permits := make(chan struct{}, 8)
	var workers sync.WaitGroup
	var failed sync.Once
	var passError error
	recordError := func(err error) { failed.Do(func() { passError = err }) }
	for _, b := range rows {
		if text(b, "sourceId") == "" {
			clearNotificationActiveBinding(b)
			pass.add("unattributedBindings", 1)
			continue
		}
		if b["scopeEnd"] != nil || b["device"] != nil {
			clearNotificationActiveBinding(b)
			continue
		}
		select {
		case <-ctx.Done():
			workers.Wait()
			return ctx.Err()
		case permits <- struct{}{}:
		}
		workers.Go(func() {
			defer func() { <-permits }()
			finishHistory := pass.timePhase("history")
			observing, cancel := context.WithTimeout(ctx, 10*time.Second)
			watch := captureNotificationEvidence(observing, s, b)
			pass.add("historyReads", 1)
			observation, err := nativeNotificationObserve(observing, s, b)
			cancel()
			finishHistory()
			if ctx.Err() != nil {
				return
			}
			defer pass.timePhase("process")()
			if err != nil {
				observation = object{"state": "unconfirmed", "reason": err.Error()}
				if errors.Is(err, context.DeadlineExceeded) {
					observation["reason"] = "native-observation-timeout"
				}
				if err := recordUnavailableNotification(b, observation); err != nil {
					recordError(err)
				}
			} else {
				for _, item := range arr(observation["interaction"]) {
					if req := obj(item); req != nil {
						if err := issueRespondToken(text(b, "sourceId"), req); err != nil {
							recordError(err)
							return
						}
					}
				}
				if err := handleNotificationObservation(ctx, s, text(b, "threadId"), text(b, "turnId"), observation); err != nil {
					recordError(err)
				}
			}
			finishNotificationEvidence(ctx, s, b, watch)
		})
	}
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if passError != nil {
		return passError
	}
	sampleNotificationPartitions(ctx, pass)
	pass.add("completedPasses", 1)
	return nil
}

func sampleNotificationPartitions(ctx context.Context, pass *runtimeObservationPass) {
	dir := physicalPath(notificationOwnerPath())
	notificationIndexes.Lock()
	defer notificationIndexes.Unlock()
	index := notificationIndexes.owners[dir]
	if index == nil {
		return
	}
	pass.add("pendingReconciliations", uint64(len(index.reconciling)))
	pass.add("reconciliationExhausted", uint64(len(index.exhausted)))
	if cost := currentRuntimeCost(ctx); cost != nil {
		cost.retained.Store(uint64(len(index.meta)))
		cost.observed.Store(uint64(len(index.active)))
		cost.dormant.Store(uint64(len(index.meta) - len(index.active)))
	}
}

func recordUnavailableNotification(previous, observation object) error {
	notificationEventOperation.Lock()
	defer notificationEventOperation.Unlock()
	b, err := readNotificationBinding(text(previous, "threadId"), text(previous, "turnId"))
	if err != nil || b == nil {
		return err
	}
	if notificationObservationChanged(obj(previous["observation"]), obj(b["observation"])) {
		return nil
	}
	checkpoint, state, reason, conflict := nativeNotificationLifecycle(notificationAgent(b), text(b, "threadId"), text(b, "turnId"), b["lifecycle"], observation)
	if checkpoint != nil {
		b["lifecycle"] = checkpoint
	}
	diag := dispatchSetSection(b, "observation")
	attempts := min(uintOr(diag["reconciliationAttempts"], 0)+1, 3)
	diag["reconciliation"], diag["reconciliationAttempts"], diag["lastError"] = "pending-after-restart", attempts, observation["reason"]
	if attempts == 3 {
		diag["reconciliation"] = "unavailable-after-restart"
	}
	diag["state"], diag["reason"], diag["conflict"] = state, reason, conflict
	return persistNotificationBinding(b)
}

func prepareNotificationRestart() error {
	notificationEventOperation.Lock()
	defer notificationEventOperation.Unlock()
	rows, err := notificationIndexedBindings("restart", nil)
	if err != nil {
		return err
	}
	for _, b := range rows {
		if b["device"] != nil || b["scopeEnd"] != nil || text(b, "sourceId") == "" ||
			notificationObservationReusable(b) && field(b["observation"], "reconciliation") == "unavailable-after-restart" {
			continue
		}
		thread, turn := text(b, "threadId"), text(b, "turnId")
		checkpoint, state, reason, conflict := nativeNotificationLifecycle(notificationAgent(b), thread, turn, b["lifecycle"], object{"state": "unconfirmed"})
		if checkpoint != nil {
			b["lifecycle"] = checkpoint
		}
		diag := dispatchSetSection(b, "observation")
		diag["state"], diag["reason"], diag["conflict"] = state, reason, conflict
		if diag["reconciliation"] != "unavailable-after-restart" && (!notificationTerminal(state) || b["continuationBound"] != true && b["scopeEnd"] == nil && uintOr(b["continuationUntil"], 0) > 0) {
			diag["reconciliation"] = "pending-after-restart"
		}
		if err := persistNotificationBinding(b); err != nil {
			return err
		}
	}
	return nil
}

type notificationEvidenceWatch struct {
	paths      map[string]*fileStamp
	writer     string
	hasHistory bool
}

func clearNotificationActiveBinding(b object) {
	path := notificationBindingPath(text(b, "threadId"), text(b, "turnId"))
	dir := physicalPath(filepath.Dir(path))
	key := filepath.Join(dir, filepath.Base(path))
	notificationIndexes.Lock()
	if index := notificationIndexes.owners[dir]; index != nil {
		index.removeEvidence(key)
		delete(index.active, key)
		delete(index.dirty, key)
		delete(index.observedAt, key)
		delete(index.nextObserveAt, key)
	}
	notificationIndexes.Unlock()
}

func notificationObserveInterval(b object, watch notificationEvidenceWatch) time.Duration {
	if field(b["observation"], "reconciliation") == "pending-after-restart" ||
		slices.Contains([]string{"scheduled", "submitting"}, text(b["retry"], "status")) {
		return 2 * time.Second
	}
	if notificationAgent(b) == "codex" {
		if watch.hasHistory {
			return 15 * time.Second
		}
		return 2 * time.Second
	}
	return 5 * time.Second
}

func captureNotificationEvidence(ctx context.Context, s *service, b object) notificationEvidenceWatch {
	watch := notificationEvidenceWatch{paths: map[string]*fileStamp{}}
	thread := text(b, "threadId")
	add := func(path string) bool {
		path = physicalPath(path)
		stamp, err := readStamp(path)
		if err == nil && stamp != nil {
			watch.paths[path] = stamp
			return true
		}
		return false
	}
	if notificationAgent(b) == "codex" && routeID.MatchString(thread) && thread != "." && thread != ".." {
		add(filepath.Join(root(), "execution", thread+".json"))
	}
	if notificationAgent(b) == "codex" {
		pass, _ := ctx.Value(runtimeObservationKey{}).(*runtimeObservationPass)
		finish := pass.timePhase("ownerDiscovery")
		pass.add("ownershipDiscoveries", 1)
		path, writer := nativeNotificationWatch(ctx, s, b)
		watch.writer = writer
		finish()
		if path != "" {
			watch.hasHistory = add(path)
		}
	}
	return watch
}

func finishNotificationEvidence(ctx context.Context, s *service, b object, watch notificationEvidenceWatch) {
	pass, _ := ctx.Value(runtimeObservationKey{}).(*runtimeObservationPass)
	defer pass.timePhase("ownership")()
	thread, turn := text(b, "threadId"), text(b, "turnId")
	current, err := loadNotificationBindingInContext(ctx, notificationBindingPath(thread, turn))
	if err != nil || current == nil {
		return
	}
	dir := physicalPath(notificationOwnerPath())
	key := filepath.Join(dir, filepath.Base(notificationBindingPath(thread, turn)))
	active := notificationBindingActive(current)
	if active && notificationAgent(current) == "codex" && !watch.hasHistory && ctx.Err() == nil {
		path, writer := nativeNotificationWatch(ctx, s, current)
		if watch.writer == "" {
			watch.writer = writer
		}
		if path != "" {
			path = physicalPath(path)
			if stamp, err := readStamp(path); err == nil && stamp != nil {
				watch.paths[path] = stamp
				watch.hasHistory = true
			}
		}
	}
	now := time.Now()
	notificationIndexes.Lock()
	index := notificationIndexes.owners[dir]
	if index == nil {
		notificationIndexes.Unlock()
		return
	}
	index.removeEvidence(key)
	if !active {
		delete(index.active, key)
		delete(index.dirty, key)
		delete(index.observedAt, key)
		delete(index.nextObserveAt, key)
		pass.add("bindingsReused", 1)
		notificationIndexes.Unlock()
		return
	}
	for path := range watch.paths {
		keys := index.evidence[path]
		if keys == nil {
			keys = map[string]bool{}
			index.evidence[path] = keys
			index.nativeEvidence.add(path)
		}
		keys[key] = true
	}
	index.evidenceByBinding[key] = watch
	index.observedAt[key] = now
	if !index.dirty[key] {
		index.nextObserveAt[key] = now.Add(notificationObserveInterval(current, watch))
	}
	notificationIndexes.Unlock()
	for path, previous := range watch.paths {
		next, err := readStamp(path)
		if err != nil || !stampSame(next, previous) {
			if wakeNotificationEvidence(path) {
				select {
				case notificationNativeWake <- struct{}{}:
				default:
				}
			}
		}
	}
	if watch.writer != "" && ctx.Err() == nil {
		_, writer := nativeNotificationWatch(ctx, s, current)
		if writer != watch.writer {
			wakeNotificationThread(thread)
		}
	}
}

func wakeNotificationEvidence(path string) bool {
	now := time.Now()
	immediate := false
	notificationIndexes.Lock()
	defer notificationIndexes.Unlock()
	for _, index := range notificationIndexes.owners {
		for key := range index.evidence[path] {
			if !index.meta[key].active {
				continue
			}
			index.active[key] = true
			if last, ok := index.observedAt[key]; ok && now.Sub(last) < time.Second {
				due := last.Add(time.Second)
				if next, scheduled := index.nextObserveAt[key]; !scheduled || due.Before(next) {
					index.nextObserveAt[key] = due
				}
			} else {
				index.dirty[key] = true
				immediate = true
			}
		}
	}
	return immediate
}

func (i *notificationIndex) removeEvidence(key string) {
	watch := i.evidenceByBinding[key]
	for path := range watch.paths {
		keys := i.evidence[path]
		delete(keys, key)
		if len(keys) == 0 {
			delete(i.evidence, path)
			i.nativeEvidence.remove(path)
		}
	}
	delete(i.evidenceByBinding, key)
}
