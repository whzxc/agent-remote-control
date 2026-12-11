package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type nativeAgentHost struct {
	sync.Mutex
	running        map[string]*nativeAgentProcess
	claudeActivity claudeActivityMonitor
	launches       launches
	adapterMu      sync.Mutex
	adapterCancel  context.CancelFunc
	adapterDone    chan struct{}
	adapterFailure string
}

func (host *nativeAgentHost) process(task string) *nativeAgentProcess {
	host.Lock()
	defer host.Unlock()
	return host.running[task]
}

func (host *nativeAgentHost) publish(task string, p *nativeAgentProcess) {
	host.Lock()
	defer host.Unlock()
	if host.running == nil {
		host.running = map[string]*nativeAgentProcess{}
	}
	if p == nil {
		delete(host.running, task)
	} else {
		host.running[task] = p
	}
}

func (host *nativeAgentHost) processes() []*nativeAgentProcess {
	host.Lock()
	defer host.Unlock()
	return slices.Collect(maps.Values(host.running))
}

func (host *nativeAgentHost) close() {
	host.stopClaudeAdapterPreparation()
	host.launches.close()
	var retained []object
	for _, process := range host.processes() {
		state := process.snapshot()
		if process.host != nil && process.host.alive() &&
			(agentTurnActive(state) || state["status"] == "unknown" || field(state["taskHost"], "unconfirmedWrite") != nil) {
			retained = append(retained, process.host.index)
			process.cancel()
			<-process.done
			continue
		}
		_ = process.close(context.Background())
	}
	stopUnattachedTaskHosts(context.Background(), retained)
}

func (s *service) nativeAgentTask(agent, taskID string) (object, error) {
	if process := s.agents.process(taskID); process != nil {
		state := process.snapshot()
		if agent != "" && state["agent"] != agent {
			return nil, errors.New("TASK_AGENT_MISMATCH")
		}
		return state, nil
	}
	path, err := nativeAgentTaskPath(taskID)
	if err != nil {
		return nil, err
	}
	value, err := cachedLoad(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("TASK_NOT_FOUND")
	}
	if err != nil {
		return nil, err
	}
	task := obj(value)
	if task == nil || task["taskId"] != taskID || agent != "" && task["agent"] != agent {
		return nil, errors.New("TASK_AGENT_MISMATCH")
	}
	return task, nil
}

var fixtureReattachTimeout func(taskID string) time.Duration

func processClosed(p *nativeAgentProcess) bool {
	if p == nil {
		return true
	}
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func reloadNativeAgentHosts(ctx context.Context, s *service) error {
	for _, index := range taskHostIndexes() {
		client := newTaskHostClient(index)
		taskID := text(index, "taskId")
		if existing := s.agents.process(taskID); existing != nil {
			if !processClosed(existing) {
				continue
			}
			// Why: Clean up stale same-core dead consumer mappings so startup/passive reattach can recover.
			s.agents.publish(taskID, nil)
		}
		task, err := s.nativeAgentTask(text(index, "agent"), taskID)
		if err != nil || task["archived"] == true || task["processSession"] != index["processSession"] {
			continue
		}
		driver, ok := nativeAgentDriverByID(text(task, "agent"))
		if !ok {
			continue
		}
		checkpoint := obj(task["taskHost"])
		merged := clone(index)
		if checkpoint != nil && uintOr(checkpoint["hostPid"], 0) == uintOr(index["hostPid"], 0) && checkpoint["hostStart"] == index["hostStart"] {
			maps.Copy(merged, checkpoint)
		}
		if !client.alive() && (merged["promptSequence"] == nil || task["processState"] == "exited") {
			// Why: Leave pre-fix dead hosts lacking persisted promptSequence or already-exited tasks for explicit passive plan/apply reconciliation.
			continue
		}
		if !client.alive() && client.exit() == nil {
			if !agentTurnTerminal(task) {
				recordEndedHostRejection(taskID, text(task, "processSession"), verifyAgentExitRecord(task, nil))
			}
			continue
		}
		task["taskHost"] = merged
		p := newNativeAgentProcess(driver, task)
		p.host = newTaskHostClient(merged)
		p.attachmentSession = text(s.metadata, "instance")
		p.activePrompt = text(merged, "promptId")
		if p.activePrompt == "" {
			p.activePrompt = deriveHostedPromptID(driver.id, merged)
		}
		for _, interaction := range arr(task["pendingInteractions"]) {
			p.pending[wire(field(interaction, "id"))] = obj(interaction)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		timeout := 10 * time.Second
		if fixtureReattachTimeout != nil {
			if custom := fixtureReattachTimeout(taskID); custom > 0 {
				timeout = custom
			}
		}
		replay, stop := context.WithTimeout(ctx, timeout)
		status, issue := p.host.status(replay)
		if issue != nil {
			status = p.host.exit()
		}
		if status == nil {
			stop()
			if issue == nil {
				issue = errors.New("TASK_HOST_STATUS_INVALID")
			}
			recordLog("WARN", "Task "+taskID+" could not reattach: "+issue.Error(), nil)
			continue
		}
		merged["receivedSequence"] = status["receivedSequence"]
		merged["drainOnly"] = uintOr(merged["hostProtocol"], 0) != taskHostProtocol
		p.task["taskHost"] = merged
		p.task["processState"] = "recovering"
		last := max(1, uintOr(status["nextOffset"], 1)) - 1
		p.replayTarget = last
		run, cancel := context.WithCancel(context.Background())
		p.cancel = cancel
		admitted := make(chan bool, 1)
		p.reattachGate = func(live bool) bool {
			ok := live || admitEndedHost(ctx, p)
			admitted <- ok
			return ok
		}
		go p.runHosted(run)
		if !<-admitted {
			cancel()
			stop()
			<-p.done
			continue
		}
		exitedDuringReplay := false
		for replay.Err() == nil {
			changed := p.signal()
			if uintOr(field(p.snapshot()["taskHost"], "ackedOffset"), 0) >= last {
				break
			}
			select {
			case <-changed:
			case <-p.done:
				exitedDuringReplay = true
			case <-replay.Done():
			}
			if exitedDuringReplay {
				break
			}
		}
		if !exitedDuringReplay && replay.Err() == nil && !client.alive() {
			// Why: Dead replay still writes exitCode and closes p.done; wait so dead consumers are not published active.
			select {
			case <-p.done:
				exitedDuringReplay = true
			case <-replay.Done():
			}
		}
		timedOut := errors.Is(replay.Err(), context.DeadlineExceeded)
		if timedOut && uintOr(field(p.snapshot()["taskHost"], "ackedOffset"), 0) < last {
			cancel()
			stop()
			<-p.done
			p.persistMu.Lock()
			p.mu.Lock()
			snap := clone(p.task)
			if p.durableTask != nil && uintOr(field(p.durableTask["taskHost"], "ackedOffset"), 0) >= uintOr(field(snap["taskHost"], "ackedOffset"), 0) {
				snap = clone(p.durableTask)
			}
			snap["reattachError"] = "TASK_HOST_REPLAY_TIMEOUT"
			snap["reattachTimedOutAt"] = now()
			snap["processState"] = "reattach-timeout"
			p.mu.Unlock()
			if saveErr := saveNativeAgentTask(snap); saveErr != nil {
				recordLog("WARN", "Task "+taskID+" reattach timeout persistence: "+saveErr.Error(), nil)
			}
			p.persistMu.Unlock()
			recordLog("WARN", "Task "+taskID+" could not reattach: TASK_HOST_REPLAY_TIMEOUT", nil)
			continue
		}
		if replay.Err() != nil && !exitedDuringReplay && uintOr(field(p.snapshot()["taskHost"], "ackedOffset"), 0) < last {
			cancel()
			stop()
			<-p.done
			continue
		}
		stop()
		if !processClosed(p) {
			if text(p.snapshot(), "reattachError") != "" {
				_ = p.checkpoint(func(state object) {
					delete(state, "reattachError")
					delete(state, "reattachTimedOutAt")
					if state["processState"] == "reattach-timeout" || state["processState"] == "recovering" {
						state["processState"] = "running"
					}
				})
			}
			p.recoverHostedReceipt(ctx)
			s.agents.publish(taskID, p)
		} else {
			p.recoverHostedReceipt(ctx)
		}
	}
	return nil
}

func admitEndedHost(ctx context.Context, p *nativeAgentProcess) bool {
	p.mu.Lock()
	task := clone(p.durableTask)
	p.mu.Unlock()
	if err := proveEndedHostReplay(ctx, task, p.host.exit(), p.activePrompt); err != nil {
		taskID := text(task, "taskId")
		recordLog("WARN", "Task "+taskID+" could not reattach: "+err.Error(), nil)
		recorded := recordEndedHostRejection(taskID, text(task, "processSession"), err)
		p.mu.Lock()
		if recorded == nil {
			recorded = task
		}
		p.task, p.durableTask = recorded, clone(recorded)
		p.signalChangedLocked()
		p.mu.Unlock()
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, record := range []object{p.task, p.durableTask} {
		if record["reattachError"] != nil {
			if record["error"] == record["reattachError"] {
				delete(record, "error")
			}
			delete(record, "reattachError")
			delete(record, "reattachTimedOutAt")
		}
	}
	return true
}

// Why: An ended host cannot be asked again, so its tail is persisted only when host, exit, journal and turn evidence agree.
func proveEndedHostReplay(ctx context.Context, task, exit object, activePrompt string) error {
	if _, err := readAgentHostRecord(task); err != nil {
		return err
	}
	if err := verifyAgentExitRecord(task, exit); err != nil {
		return err
	}
	taskHost := obj(task["taskHost"])
	rows, err := readAgentProofJournal(text(taskHost, "journalPath"), false)
	if err != nil {
		return err
	}
	first, last := uintOr(rows[0]["offset"], 0), uintOr(rows[len(rows)-1]["offset"], 0)
	acked := uintOr(taskHost["ackedOffset"], 0)
	if acked > last {
		return errors.New("JOURNAL_TAMPERED: persisted ackedOffset exceeds journal end")
	}
	if first > acked+1 {
		return errors.New("TASK_HOST_JOURNAL_GAP: journal does not continue from the persisted offset")
	}
	if uintOr(exit["nextOffset"], 0) != last+1 {
		return errors.New("JOURNAL_TAMPERED: exit nextOffset does not match journal end")
	}
	var written uint64
	for _, row := range rows {
		if row["kind"] == "write" {
			written = uintOr(field(row["frame"], "sequence"), 0)
		}
	}
	// Why: A compacted journal may retain no write, but a complete one must end at the host's last received write.
	received, ok := uintValue(exit["receivedSequence"])
	if !ok || uintOr(taskHost["receivedSequence"], 0) > received || written != received && (written != 0 || first == 1) {
		return errors.New("JOURNAL_TAMPERED: write sequence mismatch with exit record")
	}
	if acked == last {
		return nil
	}

	agent := text(task, "agent")
	projected, pending := clone(task), map[string]object{}
	for _, row := range rows {
		if uintOr(row["offset"], 0) <= acked {
			continue
		}
		switch row["kind"] {
		case "stdout":
			frame, _ := decodeAgentStdout([]byte(text(row, "frame")))
			consumeAgentStdoutFrame(agent, projected, nil, &activePrompt, nil, nil, false, frame)
		case "write":
			applyAgentWriteRow(projected, pending, &activePrompt, row)
		}
	}
	before, after := readAgentTurn(task), readAgentTurn(projected)
	if slices.Equal(before.terminals, after.terminals) {
		_, err := verifyAgentSessionBinding(agent, rows, acked+1, text(task, "sessionId"))
		return err
	}
	if _, ok := after.terminal(); !ok {
		return errors.New("TERMINAL_CONFLICT: journal terminals disagree")
	}
	receipt, err := loadEndedHostReceipt(ctx, task)
	if err != nil {
		return err
	}
	write, err := proveAgentPromptWrite(task, rows, received, receipt)
	if err != nil {
		return err
	}
	if write.source == compactedPromptSource && uintOr(exit["firstOffset"], 0) != first {
		return errors.New("JOURNAL_TAMPERED: exit firstOffset does not match journal start")
	}
	if _, err := verifyAgentSessionBinding(agent, rows, write.journalOffset, text(task, "sessionId")); err != nil {
		return err
	}
	settled, err := verifyAgentTurnProvenance(task, rows, write, acked)
	if err == nil && !settled {
		err = errors.New("TERMINAL_EVIDENCE_MISSING: terminal does not belong to the current turn write")
	}
	return err
}

func loadEndedHostReceipt(ctx context.Context, task object) (object, error) {
	request := text(task["taskHost"], "requestId")
	if request == "" {
		return nil, nil
	}
	path, err := agentReceiptStore().path(request)
	if err != nil {
		return nil, err
	}
	value, err := cachedLoadInContext(ctx, path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row := obj(value)
	if row["requestId"] != request || row["taskId"] != task["taskId"] || row["agent"] != task["agent"] || row["turnId"] != task["turnId"] {
		return nil, errors.New("RECEIPT_IDENTITY_MISMATCH: receipt does not match task/agent/turn")
	}
	return row, nil
}

// Why: Only diagnostics are added, so offset, status, exit state and ownership stay as last committed.
func recordEndedHostRejection(taskID, processSession string, issue error) object {
	unlock := lockReceipt("agent-task:" + taskID)
	defer unlock()
	task, err := loadRawAgentTask(taskID)
	if err != nil {
		recordLog("WARN", "Task "+taskID+" reattach diagnostic: "+err.Error(), nil)
		return nil
	}
	detail := issue.Error()
	// Why: A saved terminal stays resumable and keeps its own failure; only an unresolved turn is held.
	held := !agentTurnTerminal(task)
	if task["processSession"] != processSession || held && task["reattachError"] == detail || !held && task["error"] != nil {
		return task
	}
	task["error"] = detail
	if held {
		task["reattachError"] = detail
	}
	if err := saveNativeAgentTask(task); err != nil {
		recordLog("WARN", "Task "+taskID+" reattach diagnostic: "+err.Error(), nil)
		return nil
	}
	return task
}

func (s *service) startNativeAgent(ctx context.Context, driver nativeAgentDriver, task object, resume bool) (*nativeAgentProcess, error) {
	key := text(task, "taskId")
	task["processSession"], task["processState"] = id(), "starting"
	delete(task, "taskHost")
	command, err := nativeAgentLaunchCommand(ctx, driver, task, resume)
	if err != nil {
		return nil, err
	}
	if err := saveNativeAgentTask(task); err != nil {
		return nil, err
	}
	p := newNativeAgentProcess(driver, task)
	if err := p.launch(ctx, command, &s.agents.launches); err != nil {
		task["processState"], task["error"] = "exited", err.Error()
		_ = saveNativeAgentTask(task)
		return nil, err
	}
	s.agents.publish(key, p)
	if err := p.initialize(ctx, resume); err != nil {
		_ = p.close(context.WithoutCancel(ctx))
		return nil, err
	}
	return p, nil
}

var nativeAgentPreferences sync.Mutex

func disabledNativeAgents() ([]any, error) {
	value, err := cachedLoad(filepath.Join(root(), "agents", "disabled.json"))
	if errors.Is(err, os.ErrNotExist) {
		return []any{}, nil
	}
	if err != nil {
		return nil, err
	}
	return arr(value), nil
}

func nativeAgentEnabled(agent string) (bool, error) {
	disabled, err := disabledNativeAgents()
	return !slices.Contains(disabled, any(agent)), err
}

func ensureNativeAgentEnabled(agent string) error {
	enabled, err := nativeAgentEnabled(agent)
	if err == nil && !enabled {
		return errors.New("AGENT_DISABLED")
	}
	if err == nil && agent == "claude" && !nativeClaudeAdapterReady() {
		return errors.New("CLAUDE_ADAPTER_NOT_READY")
	}
	return err
}

func updateNativeAgentEnabled(body object) (object, error) {
	nativeAgentPreferences.Lock()
	defer nativeAgentPreferences.Unlock()
	agent := text(body, "agent")
	if _, exists := nativeAgentDriverByID(agent); !exists {
		return nil, errors.New("UNKNOWN_AGENT")
	}
	enabled, present := body["enabled"].(bool)
	if !present {
		return nil, errors.New("enabled boolean required")
	}
	disabled, err := disabledNativeAgents()
	if err != nil {
		return nil, err
	}
	disabled = slices.DeleteFunc(disabled, func(value any) bool { return value == agent })
	if !enabled {
		disabled = append(disabled, agent)
	}
	if err := save(filepath.Join(root(), "agents", "disabled.json"), disabled); err != nil {
		return nil, err
	}
	return object{"agent": agent, "enabled": enabled}, nil
}

func nativeAgentInventory(ctx context.Context, s *service, optionsOnly bool) (object, error) {
	disabled, err := disabledNativeAgents()
	if err != nil {
		return nil, err
	}
	drivers, err := agentRegistry()
	if err != nil {
		return nil, err
	}
	rows := make([]object, len(drivers))
	live := map[string]bool{}
	if s != nil {
		for _, process := range s.agents.processes() {
			select {
			case <-process.done:
			default:
				live[process.driver.id] = true
			}
		}
	}
	var ready sync.WaitGroup
	for i, driver := range drivers {
		ready.Go(func() {
			found := nativeAgentDiscovery{}
			if driver.id == "codex" {
				binary, _, err := codexInputs()
				if !optionsOnly && err == nil {
					found.binary = binary
				}
				found.err = err
			} else if !optionsOnly {
				found = driver.discover(ctx)
			}
			protocol := driver.protocol
			if driver.id == "antigravity" && antigravityAgentAPI(found.binary) {
				protocol = antigravityDesktopProtocol
			}
			enabled := !slices.Contains(disabled, any(driver.id))
			installed := found.binary != ""
			descriptor, integration := driver.descriptor(), "native"
			if driver.manifest != nil {
				integration = driver.manifest.Integration
			}
			if driver.id == "claude" {
				enabled = enabled && nativeClaudeAdapterReady()
				integration = "adapter"
			}
			row := object{"agent": driver.id, "id": driver.id, "name": driver.name, "displayName": driver.name, "protocol": protocol,
				"installed": installed, "enabled": enabled, "available": installed && enabled && found.err == nil, "discoveryError": nil,
				"version": dispatchFirstString(found.version), "path": dispatchFirstString(found.binary), "capabilities": capabilitiesForAgent(driver.id),
				"configuration": "inherited", "descriptor": descriptor, "integration": integration,
				"readiness": "ready means a live initialized session, not provider authentication"}
			switch {
			case live[driver.id]:
				row["status"] = "ready"
			case row["available"] == true:
				row["status"] = "installed"
			default:
				row["status"] = "unavailable"
			}
			if driver.id == "claude" && s != nil {
				s.agents.adapterMu.Lock()
				preparing, failure := s.agents.adapterDone != nil, s.agents.adapterFailure
				s.agents.adapterMu.Unlock()
				state := "missing"
				switch {
				case preparing:
					state = "preparing"
				case failure != "":
					state = "failed"
				case nativeClaudeAdapterReady():
					state = "ready"
				}
				row["adapter"] = object{"state": state, "error": dispatchFirstString(failure), "managed": true}
			}
			if found.err != nil {
				row["discoveryError"] = found.err.Error()
			}
			rows[i] = row
		})
	}
	ready.Wait()
	slices.SortFunc(rows, func(a, b object) int { return strings.Compare(text(a, "agent"), text(b, "agent")) })
	return object{"agents": rows, "defaultAgent": "codex", "observedAt": now()}, nil
}

func runAgentMutation(ctx context.Context, r operationRequest, perform func(context.Context, operationRequest, object) (any, error)) (any, error) {
	args := clone(r.args)
	if slices.Contains([]string{"agent_create", "agent_send"}, r.name) {
		if err := normalizeNotification(args); err != nil {
			return nil, err
		}
	}
	if args["requestId"] == nil {
		args["requestId"] = id()
	}
	request, session := text(args, "requestId"), text(r.service.metadata, "instance")
	store := agentReceiptStore()
	unlock := lockReceipt(request)
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	payload := maps.Clone(args)
	delete(payload, "waitMs")
	digest := hash([]byte(wire(object{"name": r.name, "args": payload})))
	if replay, err := store.replay(ctx, request, digest, session); err != nil || replay != nil {
		return replay, err
	}
	if slices.Contains([]string{"agent_create", "agent_send"}, r.name) {
		if err := applyDispatchPack(args, text(args, "agent"), r.name); err != nil {
			return nil, err
		}
	}
	origin, at := currentOrigin(ctx), now()
	row := object{"origin": origin, "requestId": request, "backendSession": session, "digest": digest, "operation": r.name,
		"agent": args["agent"], "arguments": args, "state": "reserved", "createdAt": at, "updatedAt": at}
	if r.name == "agent_create" {
		row["taskId"] = id()
	} else {
		row["taskId"] = args["taskId"]
		if task, err := r.service.nativeAgentTask(text(args, "agent"), text(args, "taskId")); err == nil {
			row["previousTurnId"] = task["turnId"]
		}
	}
	attachDispatchCaller(ctx, row)
	if slices.Contains([]string{"agent_create", "agent_send", "agent_interrupt"}, r.name) {
		settings, err := notificationSettings()
		if err != nil {
			return nil, err
		}
		switch args["approval"] {
		case "approved", "bypass":
			row["answeredBy"] = interactionAnsweredBy(origin)
		default:
			if settings["enabled"] == true {
				row["state"], row["nextAction"] = "awaiting-approval", "receipt"
				return row, store.reserve(ctx, row)
			}
		}
	}
	lifetime := r.service.jobs.begin()
	if lifetime == nil {
		return nil, errors.New("CORE_SHUTTING_DOWN: retry after Core restarts")
	}
	if err := store.reserve(ctx, row); err != nil {
		r.service.jobs.finish()
		return nil, err
	}
	unlock()
	unlock = nil
	wait := min(uintOr(args["waitMs"], 25000), 120000)
	return launchControlMutation(ctx, r.service, store, row, lifetime, wait, func(ctx context.Context, row object) (any, error) {
		return perform(ctx, r, row)
	})
}

func agentReceiptCheckpoint(ctx context.Context, row object, stage string) error {
	row["submissionStage"] = stage
	return agentReceiptStore().checkpoint(ctx, row)
}

func agentMutationArchived(task object) error {
	if task["archived"] == true {
		return dispatchObjectError(object{"code": "TASK_ARCHIVED",
			"message": "This task is archived. Use agent_read for retained evidence or agent_create for new work.",
			"next":    object{"via": "query", "op": "agent_read", "args": selectFields(task, "agent", "taskId")}})
	}
	return nil
}

func nativeAgentPrompt(ctx context.Context, r operationRequest, process *nativeAgentProcess, row object, configured object) (object, error) {
	process.dispatch.Lock()
	defer process.dispatch.Unlock()
	task := process.snapshot()
	if err := agentMutationArchived(task); err != nil {
		return nil, err
	}
	if agentTurnActive(task) {
		return nil, errors.New("AGENT_TURN_ACTIVE")
	}
	if task["status"] == "unknown" || task["consumerFault"] != nil || text(task, "reattachError") != "" {
		return nil, errors.New("AGENT_TURN_UNCONFIRMED")
	}
	args := obj(row["arguments"])
	taskID := text(task, "taskId")
	turn := id()
	promptID := id()
	observed := make(chan struct{})
	prompt := text(args, "prompt")
	baseline := captureNativeChangeBaseline(ctx, text(task, "cwd"))
	admission := coordinationDispatchAdvisory(ctx, currentOrigin(ctx), baseline)
	var sourceRef any
	if args["srcConversation"] != nil || currentOrigin(ctx)["accountId"] != nil {
		src, err := captureSRCReference(ctx, r.service, args)
		if err != nil {
			return nil, err
		}
		sourceRef = src
	}
	args["srcConversation"] = sourceRef
	var dispatch object
	if process.driver.id == "antigravity" {
		dispatch = object{"reason": args["reason"], "model": configured["model"], "options": configured["options"], "submittedAt": now(),
			"sessionConfirmation": object{"model": configured["model"], "options": configured["options"], "evidence": "requested-not-executed"},
			"submission":          "pending", "turnEvidence": nil}
	} else {
		var err error
		dispatch, err = configureNativeAgentDispatch(ctx, process, task, args)
		if err != nil {
			state := "rejected"
			if strings.HasPrefix(err.Error(), "AGENT_REQUEST_TIMEOUT:") || errors.Is(err, context.DeadlineExceeded) {
				state = "unconfirmed"
				closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
				defer cancel()
				_ = process.close(closeCtx)
				_ = process.checkpoint(observeAgentLoss)
			}
			row["result"] = object{"promptSubmitted": false, "configurationError": err.Error(), "configurationState": state}
			return nil, err
		}
	}
	if r.name == "agent_send" {
		dispatch["trigger"] = dispatchSendTrigger(args)
	}
	if pack := dispatchPackRecord(args); pack != nil {
		dispatch["pack"] = pack
	}
	row["taskId"], row["turnId"], row["coordination"] = taskID, turn, admission
	if body := obj(row["task"]); body != nil {
		body["dispatch"] = dispatch
	}
	if err := agentReceiptCheckpoint(ctx, row, "submitting"); err != nil {
		return nil, err
	}
	err := process.checkpointWithHook(func(candidate object) {
		candidate["turnId"], candidate["output"], candidate["outputTruncated"], candidate["error"] = turn, "", false, nil
		candidate["deniedActions"], candidate["toolErrors"] = []any{}, []any{}
		candidate["origin"], candidate["dispatch"], candidate["coordination"] = currentOrigin(ctx), dispatch, admission
		if process.driver.id != "antigravity" {
			candidate["configured"] = dispatch["sessionConfirmation"]
		}
		delete(candidate, "_turnLifecycle")
		candidate["status"] = "running"
		delete(candidate, "lastMessage")
		delete(candidate, "stopReason")
		delete(candidate, "reattachError")
		delete(candidate, "reattachTimedOutAt")
		observeAgentOwner(candidate, "running")
		if process.host != nil {
			host := dispatchSetSection(candidate, "taskHost")
			host["requestId"], host["promptId"] = row["requestId"], promptID
			delete(host, "promptSequence")
			delete(host, "promptResponded")
			delete(host, "promptWriteProof")
			delete(host, "unconfirmedWrite")
		}
	}, func() {
		process.activePrompt, process.settled = promptID, observed
		process.events.observe(taskID, "arc/user", object{"turnId": turn, "text": prompt})
		task = clone(process.task)
	})
	if err != nil {
		return nil, err
	}
	if err := recordAgentDispatch(ctx, task, args, r.name); err != nil {
		return nil, err
	}
	if err := recordNativeChangeBaseline(taskID, turn, baseline); err != nil {
		recordLog("WARN", err.Error(), nil)
	}
	frame := object{"jsonrpc": "2.0", "id": promptID, "method": "session/prompt",
		"params": object{"sessionId": task["sessionId"], "prompt": []any{object{"type": "text", "text": prompt}}}}
	switch process.driver.id {
	case "pi":
		frame = object{"id": promptID, "type": "prompt", "message": prompt}
	case "antigravity":
		frame = object{"event": "user", "message": object{"content": prompt}}
	}
	if err := process.frame(ctx, frame); err != nil {
		if !strings.HasPrefix(err.Error(), "CONSUMER_PERSISTENCE_FAILED") {
			_ = process.checkpoint(observeAgentLoss)
		}
		return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: %w", err)
	}
	if err := recordAgentDispatchSubmission(task); err != nil {
		recordLog("WARN", "Agent submission: "+err.Error(), nil)
	}
	recordNotificationBindingFailure(row, bindNotification(ctx, args, taskID, turn, text(task, "cwd"),
		object{"op": r.name, "at": row["createdAt"], "requestId": row["requestId"]}))
	select {
	case <-observed:
	case <-process.faultSignal():
		fault := process.faultSnapshot()
		return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: consumer persistence failed: %s", text(fault, "message"))
	case <-process.done:
	case <-ctx.Done():
		return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: %w", ctx.Err())
	}
	if fault := process.faultSnapshot(); fault != nil {
		return nil, fmt.Errorf("SUBMISSION_UNCONFIRMED: consumer persistence failed: %s", text(fault, "message"))
	}
	task = process.snapshot()
	if !agentTurnTerminal(task) {
		return nil, errors.New("SUBMISSION_UNCONFIRMED: Agent exited without a native turn outcome")
	}
	captureTerminalNativeChanges(ctx, taskID, turn)
	if err := recordAgentDispatchObservation(ctx, task, "accepted"); err != nil {
		recordLog("WARN", "Agent dispatch: "+err.Error(), nil)
	}
	observation := agentTurnObservation(task)
	if err := handleNotificationObservation(ctx, r.service, taskID, turn, observation); err != nil {
		recordLog("WARN", "Agent notification: "+err.Error(), nil)
	}
	receipt := object{"taskId": taskID, "turnId": turn, "sessionId": task["sessionId"], "status": task["status"], "dispatch": dispatch,
		"promptSubmitted": true, "submitted": true}
	if task["error"] != nil {
		receipt["error"] = task["error"]
	}
	if len(arr(task["deniedActions"])) > 0 {
		receipt["deniedActions"] = task["deniedActions"]
	}
	return receipt, nil
}

func agentDispatchConfiguration(agent string, args, inherited object) (object, error) {
	if agent != "antigravity" {
		return nil, nil
	}
	policy, err := dispatchAgentPolicy(agent)
	if err != nil {
		return nil, err
	}
	return nativeAntigravityConfiguration(args, policy, inherited)
}

func createNativeAgentTask(ctx context.Context, r operationRequest, row object) (any, error) {
	args := obj(row["arguments"])
	agent := text(args, "agent")
	driver, known := nativeAgentDriverByID(agent)
	if !known || agent == "codex" {
		return nil, errors.New("UNKNOWN_AGENT")
	}
	if err := ensureNativeAgentEnabled(agent); err != nil {
		return nil, err
	}
	cwd, err := resolveNativeAgentCWD(ctx, r.service, args)
	if err != nil {
		return nil, err
	}
	configured, err := agentDispatchConfiguration(agent, args, nil)
	if err != nil {
		return nil, err
	}
	taskID := text(row, "taskId")
	if err := agentReceiptCheckpoint(ctx, row, "launching"); err != nil {
		return nil, err
	}
	task := object{"agent": agent, "taskId": taskID, "cwd": cwd, "title": dispatchTitle(args),
		"createdAt": now(), "status": "idle", "turnId": nil, "approval": args["approval"], "agentAccountId": args["agentAccountId"],
		"output": "", "configured": configured, "origin": row["origin"]}
	if agent == "antigravity" {
		binary := driver.discover(ctx).binary
		if antigravityAgentAPI(binary) {
			return submitAntigravityDesktop(ctx, r, row, task, binary)
		}
	}
	p, err := r.service.startNativeAgent(ctx, driver, task, false)
	if err != nil {
		return nil, err
	}
	if text(args, "prompt") == "" {
		state := p.snapshot()
		state["submitted"] = false
		return state, nil
	}
	return nativeAgentPrompt(ctx, r, p, row, configured)
}

func sendNativeAgentTask(ctx context.Context, r operationRequest, row object) (any, error) {
	args := obj(row["arguments"])
	agent, taskID := text(args, "agent"), text(args, "taskId")
	if err := ensureNativeAgentEnabled(agent); err != nil {
		return nil, err
	}
	guard := lockReceipt("agent-task:" + taskID)
	state, err := r.service.nativeAgentTask(agent, taskID)
	if err != nil {
		guard()
		return nil, err
	}
	if err := agentMutationArchived(state); err != nil {
		guard()
		return nil, err
	}
	configured, err := agentDispatchConfiguration(agent, args, obj(state["configured"]))
	if err != nil {
		guard()
		row["result"] = object{"promptSubmitted": false, "configurationError": err.Error(), "configurationState": "rejected"}
		return nil, err
	}
	if state["runtimeSource"] == antigravityDesktopProtocol {
		defer guard()
		driver, _ := nativeAgentDriverByID(agent)
		binary := driver.discover(ctx).binary
		if !antigravityAgentAPI(binary) {
			binary = antigravityAgentAPIBinary()
		}
		if binary == "" {
			return nil, errors.New("AGENT_NOT_INSTALLED")
		}
		state["configured"] = configured
		return submitAntigravityDesktop(ctx, r, row, state, binary)
	}
	p := r.service.agents.process(taskID)
	if p != nil {
		if p.faultSnapshot() != nil {
			guard()
			return nil, errors.New("CONSUMER_PERSISTENCE_FAILED: reconcile task persistence fault before sending")
		}
		select {
		case <-p.done:
			p = nil
		default:
		}
	}
	if p == nil {
		if state["status"] == "unknown" || agentTurnActive(state) || state["consumerFault"] != nil || text(state, "reattachError") != "" {
			guard()
			return nil, errors.New("AGENT_TURN_UNCONFIRMED")
		}
		driver, ok := nativeAgentDriverByID(agent)
		if !ok {
			guard()
			return nil, errors.New("UNKNOWN_AGENT")
		}
		state["configured"] = configured
		p, err = r.service.startNativeAgent(ctx, driver, state, true)
	}
	guard()
	if err != nil {
		return nil, err
	}
	if agent == "antigravity" && wire(configured) != wire(p.snapshot()["configured"]) {
		err := errors.New("UNSUPPORTED_DISPATCH_CONFIGURATION: Antigravity launch flags cannot change within a live session")
		row["result"] = object{"promptSubmitted": false, "configurationError": err.Error(), "configurationState": "rejected"}
		return nil, err
	}
	return nativeAgentPrompt(ctx, r, p, row, configured)
}

func interruptNativeAgentTask(ctx context.Context, r operationRequest, row object) (any, error) {
	task := text(row, "taskId")
	if state, err := r.service.nativeAgentTask(text(row, "agent"), task); err == nil && state["runtimeSource"] == antigravityDesktopProtocol {
		return nil, errors.New("ANTIGRAVITY_AGENTAPI_OPERATION_UNSUPPORTED: interrupt this conversation in Desktop")
	}
	p := r.service.agents.process(task)
	if p == nil || p.driver.id != row["agent"] {
		return nil, errors.New("AGENT_PROCESS_CLOSED")
	}
	state := p.snapshot()
	if !agentTurnActive(state) {
		return nil, errors.New("NO_ACTIVE_TURN")
	}
	if err := agentReceiptCheckpoint(ctx, row, "interrupting"); err != nil {
		return nil, err
	}
	if p.host != nil && uintOr(p.host.index["hostProtocol"], 0) != taskHostProtocol {
		if err := p.host.signal(ctx, false); err != nil {
			return nil, err
		}
		return object{"taskId": task, "turnId": state["turnId"], "accepted": true}, nil
	}
	for _, request := range decodedTaskList(state["pendingInteractions"]) {
		if err := respondNativeAgentInteraction(ctx, p, obj(request), object{"cancelled": true}); err != nil {
			return nil, err
		}
	}
	if err := p.interrupt(ctx); err != nil {
		return nil, err
	}
	if err := p.checkpoint(func(task object) {
		task["interruptRequested"] = true
		if agentTurnActive(task) && !agentTurnTerminal(task) {
			observeAgentOwner(task, "cancelling")
			task["status"] = "cancelling"
		}
	}); err != nil {
		return nil, err
	}
	return object{"taskId": task, "turnId": state["turnId"], "accepted": true}, nil
}

func nativeAgentPending(ctx context.Context, r operationRequest) (any, error) {
	agent, taskID := text(r.args, "agent"), text(r.args, "taskId")
	if !nativeAgentReadAllowed(ctx, agent, taskID) {
		return nil, errors.New("TASK_NOT_FOUND")
	}
	task, err := r.service.nativeAgentTask(agent, taskID)
	if err != nil {
		return nil, err
	}
	p := r.service.agents.process(taskID)
	if p == nil || p.driver.id != agent {
		return nil, errors.New("AGENT_PROCESS_CLOSED")
	}
	requests, err := nativeAgentInteractions(task)
	return object{"taskId": taskID, "agent": agent, "requests": requests}, err
}

func keysObjectMap(rows map[string]object) []string { return slices.Sorted(maps.Keys(rows)) }

func respondNativeAgentTask(ctx context.Context, r operationRequest, row object) (any, error) {
	args := obj(row["arguments"])
	taskID, agent := text(args, "taskId"), text(args, "agent")
	p := r.service.agents.process(taskID)
	if p == nil || p.driver.id != agent {
		return nil, errors.New("AGENT_PROCESS_CLOSED")
	}
	if err := agentReceiptCheckpoint(ctx, row, "responding"); err != nil {
		return nil, err
	}
	item := object{"id": args["interactionId"]}
	if err := respondNativeAgentInteraction(ctx, p, item, args); err != nil {
		return nil, err
	}
	return object{"taskId": taskID, "turnId": p.snapshot()["turnId"], "responseSent": true}, nil
}

func respondNativeAgentInteraction(ctx context.Context, p *nativeAgentProcess, item, args object) error {
	taskID, key := text(p.snapshot(), "taskId"), wire(item["id"])
	guard := lockReceipt("agent-interaction:" + taskID + ":" + key)
	defer guard()
	p.mu.Lock()
	item = clone(p.pending[key])
	p.mu.Unlock()
	if item == nil {
		return errors.New("INTERACTION_NOT_PENDING")
	}
	response := object{"id": item["id"], "jsonrpc": "2.0"}
	if p.driver.id == "pi" {
		response = object{"id": item["id"], "type": "extension_ui_response"}
		switch {
		case args["cancelled"] == true:
			response["cancelled"] = true
		case item["method"] == "confirm":
			if _, ok := args["confirmed"].(bool); !ok {
				return errors.New("CONFIRMATION_REQUIRED")
			}
			response["confirmed"] = args["confirmed"]
		default:
			value, ok := args["value"].(string)
			if !ok {
				return errors.New("VALUE_REQUIRED")
			}
			if item["method"] == "select" && !slices.Contains(arr(item["options"]), any(value)) {
				return errors.New("INVALID_OPTION")
			}
			response["value"] = value
		}
	} else {
		decision := object{"outcome": "cancelled"}
		if args["cancelled"] != true {
			selected := text(args, "optionId")
			options := arr(field(item["params"], "options"))
			if selected == "" || !slices.ContainsFunc(options, func(v any) bool { return field(v, "optionId") == selected }) {
				return errors.New("INVALID_OPTION")
			}
			decision["outcome"], decision["optionId"] = "selected", selected
		}
		response["result"] = object{"outcome": decision}
	}
	if err := p.frame(ctx, response); err != nil {
		return fmt.Errorf("SUBMISSION_UNCONFIRMED: %w", err)
	}
	origin := currentOrigin(ctx)
	err := p.checkpointInteractionResolution(func(candidate object, pending map[string]object) {
		delete(pending, key)
		if len(pending) == 0 && candidate["status"] == "waiting-permission" {
			observeAgentOwner(candidate, "running")
		}
	}, func() {
		p.events.observe(taskID, "arc/interaction-resolved", object{"id": item["id"], "turnId": item["turnId"]})
		p.events.Lock()
		if timeline := p.events.taskTimelines[taskID]; timeline != nil {
			answered := object{"id": item["id"], "method": item["method"], "backendSession": p.task["processSession"], "params": object{"turnId": item["turnId"]}}
			result := object{"decision": "accept"}
			switch {
			case args["cancelled"] == true:
				result = object{"answers": object{}}
			case args["value"] != nil:
				result = object{"answer": args["value"]}
			case args["confirmed"] == false || slices.ContainsFunc(arr(field(item["params"], "options")), func(option any) bool {
				return field(option, "optionId") == args["optionId"] && strings.HasPrefix(text(option, "kind"), "reject")
			}):
				result["decision"] = "decline"
			}
			timeline.answered(answered, object{"result": result, "native": args, "origin": origin,
				"answeredBy": interactionAnsweredBy(origin), "resolvedAt": now()})
		}
		p.events.Unlock()
	})
	if err != nil {
		return fmt.Errorf("SUBMISSION_UNCONFIRMED: %w", err)
	}
	return nil
}

var nativeAgentMutationHandlers = map[string]func(context.Context, operationRequest, object) (any, error){
	"agent_create": createNativeAgentTask, "agent_send": sendNativeAgentTask, "agent_interrupt": interruptNativeAgentTask,
	"agent_respond": respondNativeAgentTask, "agent_archive": archiveNativeAgentTask, "agent_review": reviewNativeAgentTask,
	"agent_reconcile": applyNativeAgentReconcile,
}

func dispatchRegisteredAgent(_ *service, agent string) bool {
	_, ok := nativeAgentDriverByID(agent)
	return ok
}

func subscriptionAgentInventory(ctx context.Context, s *service, optionsOnly bool) ([]object, error) {
	inventory, err := nativeAgentInventory(ctx, s, optionsOnly)
	if err != nil {
		return nil, err
	}
	return inventory["agents"].([]object), nil
}

func init() {
	registerServiceStartup(func(_ context.Context, s *service) error {
		if _, err := agentRegistry(); err != nil {
			return err
		}
		if err := pruneNativeClaudeAdapters(); err != nil {
			recordLog("WARN", "Cannot prune unused Agent components: "+err.Error(), nil)
		}
		s.cleanup = append(s.cleanup, s.agents.close)
		return nil
	})
	registerAfterIndexStartup(15, reloadNativeAgentHosts)
	for name, perform := range nativeAgentMutationHandlers {
		registerOperation(name, func(ctx context.Context, r operationRequest) (any, error) {
			return runAgentMutation(ctx, r, perform)
		}, nil)
	}
	registerOperation("agent_pending", nativeAgentPending, nil)
	registerOperation("agent_read", readNativeAgentOperation, nil)
	registerOperation("agent_wait", waitNativeAgentOperation, nil)
	registerOperation("agent_tasks", listNativeAgentOperation, nil)
	registerOperation("agent_reconcile_plan", planNativeAgentReconcile, nil)
	registerOperation("task_activity", func(ctx context.Context, r operationRequest) (any, error) {
		return taskActivity(ctx, r.service, "")
	}, nil)
	registerRoute(http.MethodGet, "agents", func(ctx context.Context, s *service, _ object, _ []string) (any, error) {
		return nativeAgentInventory(ctx, s, false)
	})
	registerRoute(http.MethodPost, "agents", func(ctx context.Context, s *service, _ object, _ []string) (any, error) {
		return nativeAgentInventory(ctx, s, false)
	})
	registerRoute(http.MethodPut, "agents", func(ctx context.Context, s *service, body object, _ []string) (any, error) {
		return s.agents.setEnabled(ctx, body)
	})
}
