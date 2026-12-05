package core

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/whzxc/agent-remote-control/internal/platform"
)

var nativeDesktopTargetExited func(any) bool
var reopenNativeDesktopTask func(context.Context, *service, string, object) (bool, error)
var nativeDesktopWriterEvidence func(context.Context, string, string) object
var adoptLegacyNativeDesktop func(context.Context, any) (bool, error)

func desktopHandbackObservation(thread string) (object, error) {
	if uuid.Validate(thread) != nil {
		return nil, nil
	}
	value, err := cachedLoad(filepath.Join(root(), "desktop-handback", thread+".json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	previous := obj(value)
	binding, err := codexExecutionRecord(thread)
	if err != nil {
		return nil, err
	}
	if from := binding["continuedFrom"]; from != nil && (previous == nil || wire(previous["instance"]) == wire(from)) {
		if binding["transport"] == "local-daemon" {
			return object{"rootThreadId": binding["handbackRoot"], "state": "in-instance", "instance": binding["desktopTarget"], "previousOwnHold": previous["ownHold"]}, nil
		}
		current := clone(previous)
		if current == nil {
			current = object{}
		}
		current["rootThreadId"], current["instance"], current["state"] = binding["handbackRoot"], from, "continued"
		return current, nil
	}
	return previous, nil
}

func nativeDesktopIdentityRunning(target any) bool {
	pid, start := uintOr(field(target, "pid"), 0), text(target, "start")
	return pid != 0 && pid <= 1<<31-1 && start != "" && platform.ProcessStart(int(pid)) == start
}

func spawnedCodexExecutionBinding(thread string) (object, error) {
	if uuid.Validate(thread) != nil {
		return nil, nil
	}
	home, err := nativeCodexHome()
	if err != nil {
		return nil, nil
	}
	path := codexArchiveDatabase(home)
	if path == "" {
		return nil, nil
	}
	db, err := openCodexArchive(path, true)
	if err != nil {
		return nil, nil
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	seen := map[string]bool{thread: true}
	for {
		var parent string
		err := db.QueryRowContext(ctx, "SELECT parent_thread_id FROM thread_spawn_edges WHERE child_thread_id=?1", thread).Scan(&parent)
		if err != nil || seen[parent] || uuid.Validate(parent) != nil {
			return nil, nil
		}
		binding, err := codexExecutionRecord(parent)
		if err != nil || binding != nil {
			return binding, err
		}
		seen[parent], thread = true, parent
	}
}

func codexDesktopBinding(thread string) (object, error) {
	binding, err := codexExecutionRecord(thread)
	if err != nil {
		return nil, err
	}
	if nativeDesktopTargetExited == nil || fixtureUsesDesktop != nil {
		return binding, nil
	}
	status, err := desktopHandbackObservation(thread)
	if err != nil {
		return nil, err
	}
	if binding == nil && status["state"] != "continued" {
		if parent := text(status, "rootThreadId"); parent != "" && parent != thread {
			binding, err = codexExecutionRecord(parent)
		} else {
			binding, err = spawnedCodexExecutionBinding(thread)
		}
		if err != nil {
			return nil, err
		}
	}
	if binding["transport"] == "local-daemon" && status["instance"] != nil && status["state"] != "continued" {
		binding = clone(binding)
		binding["desktopTarget"] = status["instance"]
	}
	return binding, nil
}

func publishDesktopHandback(thread string, state object) error {
	path := filepath.Join(root(), "desktop-handback", thread+".json")
	if value, err := cachedLoad(path); err == nil && wire(value) == wire(state) {
		return nil
	}
	return save(path, state)
}

func returnedDesktopInstance(ctx context.Context, thread string) (any, error) {
	status, err := desktopHandbackObservation(thread)
	if err != nil {
		return nil, err
	}
	if status["state"] == "continued" {
		return nil, nil
	}
	target := status["instance"]
	binding, err := codexDesktopBinding(thread)
	if err != nil {
		return nil, err
	}
	if target == nil {
		target = binding["desktopInstance"]
	}
	if nativeDesktopTargetExited != nil && nativeDesktopTargetExited(target) {
		if nativeDesktopBackendViewReady != nil && fixtureUsesDesktop == nil {
			if binding["transport"] == "local-daemon" && nativeDesktopBackendViewReady(ctx, binding) {
				return nil, nil
			}
		}
		return target, nil
	}
	if fixtureUsesDesktop != nil && status["state"] == "handed-back" {
		return target, nil
	}
	return nil, nil
}

func desktopHandbackActive(ctx context.Context, s *service, rpc *rpcConnection, thread string) (bool, error) {
	native, err := rpc.call(ctx, "thread/read", object{"threadId": thread, "includeTurns": false}, 3*time.Second)
	if err != nil {
		return false, err
	}
	record := field(native, "thread")
	if field(record, "id") != thread {
		return false, errors.New("DESKTOP_HANDBACK_THREAD_MISMATCH")
	}
	if nativeThreadHasInteraction(s, thread) {
		return true, nil
	}
	switch field(field(record, "status"), "type") {
	case "active":
		return true, nil
	case "idle", "notLoaded":
		return false, nil
	case "systemError":
		last, err := rpc.call(ctx, "thread/turns/list", object{"threadId": thread, "limit": 1, "sortDirection": "desc", "itemsView": "notLoaded"}, 3*time.Second)
		if err != nil {
			return false, err
		}
		if rows, _ := field(last, "data").([]any); len(rows) != 0 {
			switch field(rows[0], "status") {
			case "failed", "completed", "interrupted":
				return false, nil
			}
		}
	}
	return false, errors.New("DESKTOP_HANDBACK_ACTIVITY_UNKNOWN")
}

func desktopHandbackMember(ctx context.Context, s *service, rpc *rpcConnection, proxy, target any, home, thread, rootThread, reason string) (object, error) {
	previous, err := desktopHandbackObservation(thread)
	if err != nil || previous["state"] == "continued" {
		return previous, err
	}
	if prior := previous["instance"]; prior != nil {
		target = prior
	}
	state := object{"rootThreadId": rootThread, "instance": target}
	if !nativeDesktopTargetExited(target) {
		state["state"] = "in-instance"
		return state, nil
	}
	priorHold := obj(previous["ownHold"])
	connection := field(proxy, "connection")
	if rpc != nil {
		connection = rpc.connection
		if previous["checkedConnection"] == connection && priorHold != nil {
			state["ownHold"] = priorHold
		} else {
			active, err := desktopHandbackActive(ctx, s, rpc, thread)
			if err != nil {
				return nil, err
			}
			if active {
				state["state"] = "running"
				if priorHold != nil {
					state["state"], state["ownHold"] = "held", priorHold
				}
				return state, nil
			}
			reply, err := rpc.call(ctx, "thread/unsubscribe", object{"threadId": thread}, 3*time.Second)
			if err != nil {
				return nil, err
			}
			status := text(reply, "status")
			if !slices.Contains([]string{"unsubscribed", "notLoaded", "notSubscribed"}, status) {
				return nil, errors.New("DESKTOP_HANDBACK_UNCONFIRMED")
			}
			if previous["state"] == "running" {
				reason = "turn-settled"
			}
			state["ownHold"] = object{"state": "dropped", "evidence": "thread/unsubscribe", "nativeStatus": status, "connection": connection, "observedAt": now(), "reason": reason}
		}
	} else if nativeDesktopTargetExited(proxy) {
		state["ownHold"] = object{"state": "dropped", "evidence": "connection-close", "connection": connection, "observedAt": now(), "reason": reason, "basis": "proxy-process-exited"}
	} else if priorHold == nil {
		return nil, errors.New("DESKTOP_HANDBACK_CONNECTION_UNCONFIRMED")
	}
	if field(state["ownHold"], "nativeStatus") != "unsubscribed" {
		if priorHold != nil {
			state["ownHold"] = priorHold
		} else if previousConnection := text(proxy, "connection"); previousConnection != "" {
			for _, file := range []string{"desktop-last-disconnect.json", "private-last-disconnect.json"} {
				if closed, err := cachedLoad(filepath.Join(root(), file)); err == nil && field(closed, "connection") == previousConnection {
					state["ownHold"] = object{"state": "dropped", "evidence": "connection-close", "connection": previousConnection,
						"observedAt": field(closed, "observedAt"), "reason": reason, "confirmedAt": now(), "nativeStatus": field(state["ownHold"], "nativeStatus")}
					break
				}
			}
		}
	}
	state["checkedConnection"] = connection
	if wire(state["ownHold"]) != wire(priorHold) || previous["checkedConnection"] != connection {
		state["state"] = "unconfirmed"
		if err := publishDesktopHandback(thread, state); err != nil {
			return nil, err
		}
	}
	switch probeWriter(home, thread)["state"] {
	case "unheld":
		state["state"] = "handed-back"
	case "held":
		state["state"] = "held"
	default:
		state["state"] = "unconfirmed"
	}
	return state, nil
}

func desktopHandbackDescendants(ctx context.Context, rpc *rpcConnection, home, thread string) ([][2]string, error) {
	if rpc != nil {
		if edges, err := desktopHandbackNativeDescendants(ctx, rpc, thread); err == nil {
			return edges, nil
		}
	}
	return codexSpawnedDescendants(ctx, home, thread)
}

func desktopHandbackNativeDescendants(ctx context.Context, rpc *rpcConnection, thread string) ([][2]string, error) {
	var edges [][2]string
	var cursor any
	seen := map[string]bool{}
	for {
		page, err := rpc.call(ctx, "thread/list", object{"ancestorThreadId": thread, "sourceKinds": []string{"subAgentThreadSpawn"},
			"modelProviders": []string{}, "limit": 100, "cursor": cursor}, 5*time.Second)
		if err != nil {
			return nil, err
		}
		rows, ok := field(page, "data").([]any)
		if !ok {
			return nil, errors.New("DESKTOP_HANDBACK_INVALID_THREAD_LIST")
		}
		for _, row := range rows {
			child := text(row, "id")
			if uuid.Validate(child) != nil || child == thread {
				return nil, errors.New("DESKTOP_HANDBACK_INVALID_DESCENDANT")
			}
			parent := text(field(field(field(row, "source"), "subAgent"), "thread_spawn"), "parent_thread_id")
			if parent == "" {
				return nil, errors.New("DESKTOP_HANDBACK_PARENT_MISSING")
			}
			edges = append(edges, [2]string{child, parent})
		}
		cursor = field(page, "nextCursor")
		if cursor == nil {
			return edges, nil
		}
		key := wire(cursor)
		if seen[key] {
			return nil, errors.New("DESKTOP_HANDBACK_CURSOR_REPEATED")
		}
		seen[key] = true
	}
}

func desktopHandbackTargets(thread string, target any, edges [][2]string) (map[string]any, error) {
	parents, targets := map[string]string{}, map[string]any{thread: target}
	for _, edge := range edges {
		child := edge[0]
		if child == thread || uuid.Validate(child) != nil {
			return nil, errors.New("DESKTOP_HANDBACK_INVALID_DESCENDANT")
		}
		parents[child] = edge[1]
		state, err := desktopHandbackObservation(child)
		if err != nil {
			return nil, err
		}
		if state["instance"] != nil {
			targets[child] = state["instance"]
		}
	}
	for child := range parents {
		var path []string
		cursor := child
		for targets[cursor] == nil {
			next, ok := parents[cursor]
			if !ok || len(path) >= len(parents) {
				return nil, errors.New("DESKTOP_HANDBACK_INVALID_SPAWN_TREE")
			}
			path = append(path, cursor)
			cursor = next
		}
		for _, member := range path {
			targets[member] = targets[cursor]
		}
	}
	delete(targets, thread)
	return targets, nil
}

func reconcileDesktopHandback(ctx context.Context, s *service, home, thread string, startup bool) (bool, []string, error) {
	unlock := lockReceipt("codex-thread:" + thread)
	defer unlock()
	binding, err := codexExecutionRecord(thread)
	if err != nil {
		return false, nil, err
	}
	target, backend, proxy := binding["desktopInstance"], binding["backend"], binding["desktopProxy"]
	previous := binding["pendingPreviousSubtree"] == true
	if previous {
		target, backend, proxy = binding["continuedFrom"], binding["previousSubtreeBackend"], binding["previousSubtreeProxy"]
	}
	if target == nil {
		return true, nil, nil
	}
	if !nativeDesktopTargetExited(target) {
		return false, nil, nil
	}
	rpc, err := s.desktopBackendRPC(ctx, str(backend))
	if err != nil && !nativeDesktopTargetExited(proxy) {
		return false, nil, err
	}
	reason := "instance-exit"
	if startup {
		reason = "startup-reconciliation"
	}
	parent, err := desktopHandbackMember(ctx, s, rpc, proxy, target, home, thread, thread, reason)
	if err != nil {
		parent = object{"rootThreadId": thread, "instance": target, "state": "unconfirmed", "reason": "activity-or-release-unconfirmed"}
	}
	if err := publishDesktopHandback(thread, parent); err != nil {
		return false, nil, err
	}
	edges, err := desktopHandbackDescendants(ctx, rpc, home, thread)
	if err != nil {
		return false, nil, err
	}
	targets, err := desktopHandbackTargets(thread, parent["instance"], edges)
	if err != nil {
		return false, nil, err
	}
	var ids []string
	for child := range targets {
		ids = append(ids, child)
	}
	slices.Sort(ids)
	blockers := []object{}
	connection := field(proxy, "connection")
	if rpc != nil {
		connection = rpc.connection
	}
	allReleased := desktopHandbackReleased(parent, connection)
	var held []string
	if parent["state"] == "held" {
		held = append(held, thread)
	}
	for _, child := range ids {
		release := lockReceipt("codex-thread:" + child)
		status, err := desktopHandbackMember(ctx, s, rpc, proxy, targets[child], home, child, thread, reason)
		if err != nil {
			status = object{"rootThreadId": thread, "instance": targets[child], "state": "unconfirmed"}
		}
		err = publishDesktopHandback(child, status)
		release()
		if err != nil {
			return false, nil, err
		}
		allReleased = allReleased && desktopHandbackReleased(status, connection)
		if status["state"] == "held" {
			held = append(held, child)
		}
		if status["state"] != "handed-back" && status["state"] != "continued" {
			blockers = append(blockers, object{"threadId": child, "state": status["state"]})
		}
	}
	delete(parent, "descendants")
	if len(blockers) > 0 {
		if parent["state"] == "handed-back" {
			parent["state"] = "subtree-held"
		}
		parent["descendants"] = blockers
	}
	if err := publishDesktopHandback(thread, parent); err != nil {
		return false, nil, err
	}
	if previous && len(blockers) == 0 {
		delete(binding, "pendingPreviousSubtree")
		delete(binding, "previousSubtreeBackend")
		delete(binding, "previousSubtreeProxy")
		if err := save(filepath.Join(root(), "execution", thread+".json"), binding); err != nil {
			return false, nil, err
		}
	}
	complete := len(blockers) == 0 && (parent["state"] == "handed-back" || parent["state"] == "continued")
	if !allReleased {
		held = nil
	}
	return complete, held, nil
}

func desktopHandbackReleased(status object, connection any) bool {
	return status["state"] == "continued" ||
		status["checkedConnection"] == connection && obj(status["ownHold"]) != nil && (status["state"] == "held" || status["state"] == "handed-back")
}

type desktopHandbackSample struct {
	digest         string
	next, since    time.Time
	held           []string
	busy, complete bool
	lastError      string
}

func discoverLegacyDesktopHandbacks(ctx context.Context, s *service) error {
	rows, err := s.readCodexTaskRecords(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		recovery := obj(row["desktopRecovery"])
		if row["backendSession"] == s.metadata["instance"] || row["operation"] != "create" ||
			recovery["transport"] != "local-daemon" || recovery["independent"] == false {
			continue
		}
		thread := receiptThread(row)
		if uuid.Validate(thread) != nil {
			continue
		}
		unlock := lockReceipt("codex-thread:" + thread)
		binding, err := codexExecutionRecord(thread)
		if err == nil && binding["transport"] == "local-daemon" && binding["continuedFrom"] == nil && binding["desktopInstance"] == nil &&
			text(recovery["target"], "start") != "" {
			target := recovery["target"]
			adopt := nativeDesktopTargetExited(target)
			if !adopt && adoptLegacyNativeDesktop != nil {
				adopt, err = adoptLegacyNativeDesktop(ctx, target)
			}
			if adopt && err == nil {
				binding = clone(binding)
				binding["desktopInstance"] = target
				err = save(filepath.Join(root(), "execution", thread+".json"), binding)
			}
		}
		unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

func startNativeDesktopHandback(ctx context.Context, s *service) error {
	if nativeDesktopTargetExited == nil || fixtureUsesDesktop != nil {
		return nil
	}
	dir := physicalPath(filepath.Join(root(), "execution"))
	done := make(chan struct{})
	lifetime, cancel := context.WithCancel(ctx)
	s.cleanup = append(s.cleanup, func() { cancel(); <-done })
	go func() {
		defer close(done)
		var workers sync.WaitGroup
		defer workers.Wait()
		watch := newFileChanges()
		defer watch.close()
		watch.add(filepath.Join(dir, ".index-watch"))
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		type result struct {
			settled  *desktopSettledTurn
			thread   string
			complete bool
			held     []string
			err      error
		}
		results := make(chan result, 4)
		samples := map[string]*desktopHandbackSample{}
		fileStamps := map[string]*fileStamp{}
		candidates := map[string]object{}
		var dirStamp *fileStamp
		initialized := false
		startup, discovered, inFlight := true, false, 0
		refreshFile := func(path string) {
			name := filepath.Base(path)
			if len(name) != 41 || filepath.Ext(name) != ".json" {
				return
			}
			thread := name[:36]
			stamp, err := readStamp(path)
			if err != nil {
				return
			}
			if stamp == nil {
				delete(fileStamps, thread)
				delete(candidates, thread)
				delete(samples, thread)
				return
			}
			if stampSame(fileStamps[thread], stamp) {
				return
			}
			fileStamps[thread] = stamp
			binding, err := codexExecutionRecord(thread)
			if err != nil || binding["desktopInstance"] == nil && binding["pendingPreviousSubtree"] != true {
				delete(candidates, thread)
				delete(samples, thread)
				return
			}
			candidates[thread] = binding
		}
		scan := func() {
			if !discovered {
				if err := discoverLegacyDesktopHandbacks(lifetime, s); err != nil {
					recordLog("WARN", "Desktop handback discovery: "+err.Error(), nil)
				} else {
					discovered = true
				}
			}
			changedPaths, failed := watch.drain()
			currentDirStamp, _ := readStamp(dir)
			if !initialized || failed || !stampSame(dirStamp, currentDirStamp) {
				entries, _ := cachedEntries(dir)
				present := make(map[string]bool, len(entries))
				for _, entry := range entries {
					name := filepath.Base(entry.path)
					if len(name) != 41 || filepath.Ext(name) != ".json" {
						continue
					}
					present[name[:36]] = true
					refreshFile(entry.path)
				}
				for thread := range fileStamps {
					if !present[thread] {
						delete(fileStamps, thread)
						delete(candidates, thread)
						delete(samples, thread)
					}
				}
				dirStamp = currentDirStamp
				initialized = true
			} else if len(changedPaths) > 0 {
				for _, path := range changedPaths {
					if filepath.Dir(path) == dir {
						refreshFile(path)
					}
				}
			}
			hasSettled := false
			s.codex.desktopSettled.Range(func(_, _ any) bool {
				hasSettled = true
				return false
			})
			if !hasSettled && len(candidates) == 0 {
				startup = !discovered
				return
			}
			_, home, err := codexInputs()
			if err != nil {
				return
			}
			at := time.Now()
			s.codex.desktopSettled.Range(func(key, value any) bool {
				if lifetime.Err() != nil || inFlight >= cap(results) {
					return false
				}
				thread, settled := key.(string), value.(*desktopSettledTurn)
				if settled.busy || at.Before(settled.next) {
					return true
				}
				settled.busy, inFlight = true, inFlight+1
				workers.Go(func() {
					binding, err := codexDesktopBinding(thread)
					complete := false
					if err == nil {
						complete, err = s.releaseSettledDesktopSubscriptions(lifetime, home, thread, binding, settled.rpc)
					}
					select {
					case results <- result{settled: settled, thread: thread, complete: complete, err: err}:
					case <-lifetime.Done():
					}
				})
				return true
			})
			for _, thread := range slices.Sorted(maps.Keys(candidates)) {
				if lifetime.Err() != nil || inFlight >= cap(results) {
					break
				}
				binding := candidates[thread]
				digest := wire(binding)
				sample := samples[thread]
				if sample != nil && sample.busy {
					continue
				}
				if sample == nil || sample.digest != digest {
					sample = &desktopHandbackSample{digest: digest}
					samples[thread] = sample
				}
				if sample.complete || at.Before(sample.next) {
					continue
				}
				if len(sample.held) > 0 && !slices.ContainsFunc(sample.held, func(member string) bool { return probeWriter(home, member)["state"] != "held" }) {
					delay := 2 * time.Second
					if at.Sub(sample.since) >= 30*time.Second {
						delay = time.Minute
					}
					sample.next = at.Add(delay)
					continue
				}
				target := binding["desktopInstance"]
				if binding["pendingPreviousSubtree"] == true {
					target = binding["continuedFrom"]
				}
				if !nativeDesktopTargetExited(target) {
					sample.next = at.Add(10 * time.Second)
					continue
				}
				sample.busy, inFlight = true, inFlight+1
				initial := startup
				workers.Go(func() {
					complete, held, err := reconcileDesktopHandback(lifetime, s, home, thread, initial)
					select {
					case results <- result{thread: thread, complete: complete, held: held, err: err}:
					case <-lifetime.Done():
					}
				})
			}
			startup = !discovered
		}
		scan()
		for lifetime.Err() == nil {
			select {
			case <-lifetime.Done():
				return
			case <-watch.wake:
				scan()
			case <-ticker.C:
				scan()
			case returned := <-results:
				inFlight--
				if settled := returned.settled; settled != nil {
					if returned.complete {
						s.codex.desktopSettled.CompareAndDelete(returned.thread, settled)
					} else {
						settled.busy = false
						settled.next = time.Now().Add(10 * time.Second)
						if returned.err != nil {
							recordLog("WARN", "Desktop daemon subscription cleanup: "+returned.err.Error(), nil)
							settled.next = time.Now().Add(time.Minute)
						}
					}
					continue
				}
				sample := samples[returned.thread]
				if sample == nil {
					continue
				}
				sample.busy, sample.complete, sample.held = false, returned.complete, returned.held
				at := time.Now()
				if sample.since.IsZero() {
					sample.since = at
				}
				delay := 2 * time.Second
				if len(returned.held) == 0 && at.Sub(sample.since) >= 30*time.Second {
					delay = 10 * time.Second
				}
				sample.next = at.Add(delay)
				if returned.err == nil {
					sample.lastError = ""
				} else if returned.err.Error() != sample.lastError && lifetime.Err() == nil {
					sample.lastError = returned.err.Error()
					recordLog("WARN", "Desktop handback "+returned.thread+": "+sample.lastError, nil)
				}
			}
		}
	}()
	return nil
}

func init() {
	registerAfterIndexStartup(20, startNativeDesktopHandback)
}

var prepareNativeDesktopFollowup func(context.Context, *service, string, string, string) (object, error)

func requireUnheldDesktopWriter(ctx context.Context, home, thread string) error {
	lock := probeWriter(home, thread)
	if lock["state"] == "unheld" {
		return nil
	}
	if lock["state"] == "held" {
		if nativeDesktopWriterEvidence != nil {
			holder := nativeDesktopWriterEvidence(ctx, home, thread)
			if holder["origin"] == "main-desktop" {
				return errors.New(wire(object{"code": "DESKTOP_TASK_HANDED_BACK",
					"message": "This task is in use in your main Desktop. ARC did not deliver the input.", "threadId": thread,
					"next": object{"via": "query", "op": "codex_owner", "args": object{"threadId": thread}}}))
			}
			lock["holder"] = holder
		}
		lock["owner"] = "external"
	}
	return errors.New(wire(writerBusy(thread, lock)))
}

func prepareReturnedDesktopThread(ctx context.Context, s *service, thread string, previous any) (string, error) {
	_, home, err := codexInputs()
	if err != nil {
		return "", err
	}
	if err := requireUnheldDesktopWriter(ctx, home, thread); err != nil {
		return "", err
	}
	old, err := desktopHandbackObservation(thread)
	if err != nil {
		return "", err
	}
	rootThread := nonemptyTaskText(text(old, "rootThreadId"), thread)
	taskSettings, err := notificationSettings()
	if err != nil {
		return "", err
	}
	var binding object
	if taskSettings["desktopRecovery"] == "independent" && fixtureUsesDesktop == nil && prepareNativeDesktopFollowup != nil {
		binding, err = prepareNativeDesktopFollowup(ctx, s, home, rootThread, thread)
		if err != nil {
			return "", err
		}
	} else {
		d, err := s.nativeDesktop(ctx)
		if err == nil {
			err = revealNativeDesktopThread(ctx, d, thread)
		}
		if err == nil {
			binding = object{"owner": "desktop", "transport": "ipc"}
		} else {
			if !desktopMissingEndpoint(err) && !desktopMissingOwner(err) {
				return "", err
			}
			rpc, err := s.codexUtility(ctx)
			if err != nil {
				return "", err
			}
			if err := requireUnheldDesktopWriter(ctx, home, thread); err != nil {
				return "", err
			}
			value, err := rpc.call(ctx, "thread/resume", object{"threadId": thread, "excludeTurns": true}, time.Minute)
			if err != nil {
				if nativeWriterRejected(err) {
					return "", writerFailure(ctx, s, home, thread, err)
				}
				return "", err
			}
			if text(field(value, "thread"), "id") != thread {
				return "", errors.New("native-thread-id-mismatch")
			}
			binding = object{"owner": "connector", "reason": "desktop-handback-no-owner"}
		}
	}
	binding["continuedFrom"], binding["handbackRoot"] = previous, rootThread
	descendants, _ := old["descendants"].([]any)
	if rootThread == thread && old["state"] != "handed-back" && (len(descendants) != 0 || obj(old["ownHold"]) == nil) {
		prior, err := codexExecutionRecord(thread)
		if err != nil {
			return "", err
		}
		binding["pendingPreviousSubtree"], binding["previousSubtreeBackend"], binding["previousSubtreeProxy"] = true, prior["backend"], prior["desktopProxy"]
		if binding["desktopProxy"] == nil {
			binding["desktopProxy"] = prior["desktopProxy"]
		}
	}
	if err := save(filepath.Join(root(), "execution", thread+".json"), binding); err != nil {
		return "", err
	}
	if binding["transport"] == "local-daemon" && revealNativeDesktopBackendTask != nil {
		if err := revealNativeDesktopBackendTask(ctx, thread, binding); err != nil {
			return "", err
		}
	}
	return text(binding, "owner"), nil
}
