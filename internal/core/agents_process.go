package core

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/whzxc/agent-remote-control/internal/platform"
)

const (
	agentOutputLimit     = 256 << 10
	agentCheckpointDelay = time.Second
)

type nativeAgentProcess struct {
	mu, persistMu, writeMu, dispatch sync.Mutex
	driver                           nativeAgentDriver
	task                             object
	durableTask                      object
	durableOffset                    uint64
	appliedOffset                    uint64
	stagedTask                       object
	stagedPending                    map[string]object
	stagedActive                     string
	stagedSettled                    bool
	stagedFirst                      uint64
	stagedEndPos                     int64
	replayTarget                     uint64
	events                           nativeEvents
	host                             *taskHostClient
	child                            *exec.Cmd
	input                            io.WriteCloser
	cancel                           context.CancelFunc
	done, changed, faulted           chan struct{}
	consumerWake                     chan struct{}
	calls                            map[string]chan rpcResult
	pending                          map[string]object
	activePrompt                     string
	attachmentSession                string
	settled                          chan struct{}
	streamCheckpoint                 *time.Timer
	consumerFault                    object
	pendingTimerErr                  error
	rejectedOffsets                  map[uint64]bool
	reattachGate                     func(live bool) bool
}

var useFixtureAgentTransport bool

func saveNativeAgentTask(task object) error {
	path, err := nativeAgentTaskPath(text(task, "taskId"))
	if err != nil {
		return err
	}
	if fixturePersistenceHook != nil {
		if err := fixturePersistenceHook(path, "track-offset", uintOr(field(task["taskHost"], "ackedOffset"), 0)); err != nil {
			return err
		}
	}
	return saveCoordinationOwner(path, task, "agent")
}

func agentOutputTail(output string) (string, bool) {
	if len(output) <= agentOutputLimit {
		return output, false
	}
	data := output[len(output)-agentOutputLimit:]
	for len(data) != 0 && !utf8.RuneStart(data[0]) {
		data = data[1:]
	}
	return data, true
}

func recordAgentStdoutDiagnostic(prior object, data []byte) object {
	line := redactTaskOutput(decodeCommandOutput(data))
	end := min(1024, len(line))
	for end < len(line) && !utf8.RuneStart(line[end]) {
		end--
	}
	lines := append(arr(prior["lines"]), line[:end])
	count := uintOr(prior["skippedLines"], 0)
	if count != ^uint64(0) {
		count++
	}
	result := object{"lines": lines, "skippedLines": count, "truncated": prior["truncated"] == true || end < len(line)}
	for len(lines) > 32 || len(wire(result)) > 4096 {
		lines = lines[1:]
		result["lines"], result["truncated"] = lines, true
	}
	return result
}

func agentStdoutReadError(err error) error {
	if err.Error() == "FRAME_TOO_LARGE" {
		return errors.New("AGENT_STDOUT_FRAME_TOO_LARGE: A stdout line exceeded 32 MiB. Configure the Agent to split protocol output into smaller messages, then reconcile the task before resuming.")
	}
	return fmt.Errorf("AGENT_STDOUT_READ_FAILED: %s. Inspect the Agent process and logs, then reconcile the task before resuming.", redactTaskOutput(err.Error()))
}

func agentExitDiagnostic(reason string, diagnostics object) string {
	if uintOr(diagnostics["skippedLines"], 0) == 0 {
		return reason
	}
	return reason + " Recent non-JSON stdout (redacted, bounded): " + wire(diagnostics)
}

func appendAgentOutputOn(task object, value string, replace bool) {
	if !replace {
		value = text(task, "output") + value
	}
	output, truncated := agentOutputTail(value)
	task["output"] = output
	task["outputTruncated"] = truncated || !replace && task["outputTruncated"] == true
}

func prepareAgentTaskForSave(task object, pending map[string]object, events *nativeEvents) {
	task["updatedAt"] = now()
	interactions := make([]object, 0, len(pending))
	for _, key := range keysObjectMap(pending) {
		interactions = append(interactions, pending[key])
	}
	task["pendingInteractions"] = interactions
	if events != nil {
		events.Lock()
		if timeline := events.taskTimelines[text(task, "taskId")]; timeline != nil {
			var tracking object
			_ = decodeObject([]byte(wire(timeline)), &tracking)
			task["tracking"] = tracking
		}
		events.Unlock()
	}
}

func (p *nativeAgentProcess) signalChangedLocked() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *nativeAgentProcess) wakeConsumer() {
	if p.consumerWake == nil {
		return
	}
	select {
	case p.consumerWake <- struct{}{}:
	default:
	}
}

func (p *nativeAgentProcess) faultSnapshot() object {
	p.mu.Lock()
	defer p.mu.Unlock()
	return clone(p.consumerFault)
}

func (p *nativeAgentProcess) faultSignal() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.faulted != nil {
		return p.faulted
	}
	ch := make(chan struct{})
	close(ch)
	return ch
}

func (p *nativeAgentProcess) publishLocked() {
	prepareAgentTaskForSave(p.task, p.pending, &p.events)
	p.signalChangedLocked()
}

func (p *nativeAgentProcess) checkpointWithHook(edit func(object), onCommit func()) error {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	p.mu.Lock()
	if p.consumerFault != nil {
		msg := text(p.consumerFault, "message")
		p.mu.Unlock()
		return fmt.Errorf("CONSUMER_PERSISTENCE_FAILED: %s", msg)
	}
	hadStaged := p.stagedTask != nil
	var base object
	var pendingSrc map[string]object
	if hadStaged {
		base = p.stagedTask
		pendingSrc = p.stagedPending
	} else {
		base = p.task
		pendingSrc = p.pending
	}
	candidate := clone(base)
	edit(candidate)
	newOffset := p.durableOffset
	if hadStaged {
		dispatchSetSection(candidate, "taskHost")["ackedOffset"] = p.appliedOffset
		newOffset = p.appliedOffset
	} else if host := obj(candidate["taskHost"]); host != nil {
		host["ackedOffset"] = p.durableOffset
	}
	prepareAgentTaskForSave(candidate, pendingSrc, &p.events)
	wasSettled := p.stagedSettled
	p.mu.Unlock()

	if err := saveNativeAgentTask(candidate); err != nil {
		return err
	}

	p.mu.Lock()
	p.durableTask = clone(candidate)
	p.durableOffset = newOffset
	p.task = clone(candidate)
	if hadStaged {
		p.pending = maps.Clone(p.stagedPending)
		p.activePrompt = p.stagedActive
		p.stagedTask = nil
		p.stagedPending = nil
		p.stagedActive = ""
		p.stagedSettled = false
	}
	if onCommit != nil {
		onCommit()
	}
	if wasSettled && p.settled != nil {
		close(p.settled)
		p.settled = nil
	}
	p.signalChangedLocked()
	p.mu.Unlock()

	status := text(candidate, "status")
	if status == "waiting-permission" || status == "unknown" || notificationTerminal(status) {
		wakeNotificationThread(text(candidate, "taskId"))
	}
	return nil
}

func (p *nativeAgentProcess) checkpoint(edit func(object)) error {
	return p.checkpointWithHook(edit, nil)
}

func (p *nativeAgentProcess) checkpointInteractionResolution(edit func(candidate object, pending map[string]object), onCommit func()) error {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	p.mu.Lock()
	if p.consumerFault != nil {
		msg := text(p.consumerFault, "message")
		p.mu.Unlock()
		return fmt.Errorf("CONSUMER_PERSISTENCE_FAILED: %s", msg)
	}
	hadStaged := p.stagedTask != nil
	var base object
	var pendingCopy map[string]object
	if hadStaged {
		base = p.stagedTask
		pendingCopy = maps.Clone(p.stagedPending)
	} else {
		base = p.task
		pendingCopy = maps.Clone(p.pending)
	}
	if pendingCopy == nil {
		pendingCopy = map[string]object{}
	}
	candidate := clone(base)
	edit(candidate, pendingCopy)
	newOffset := p.durableOffset
	if hadStaged {
		dispatchSetSection(candidate, "taskHost")["ackedOffset"] = p.appliedOffset
		newOffset = p.appliedOffset
	} else if host := obj(candidate["taskHost"]); host != nil {
		host["ackedOffset"] = p.durableOffset
	}
	prepareAgentTaskForSave(candidate, pendingCopy, &p.events)
	wasSettled := p.stagedSettled
	p.mu.Unlock()

	if err := saveNativeAgentTask(candidate); err != nil {
		return err
	}

	p.mu.Lock()
	p.durableTask = clone(candidate)
	p.durableOffset = newOffset
	p.task = clone(candidate)
	p.pending = pendingCopy
	if hadStaged {
		p.activePrompt = p.stagedActive
		p.stagedTask = nil
		p.stagedPending = nil
		p.stagedActive = ""
		p.stagedSettled = false
	}
	if onCommit != nil {
		onCommit()
		prepareAgentTaskForSave(p.task, p.pending, &p.events)
		p.durableTask = clone(p.task)
	}
	if wasSettled && p.settled != nil {
		close(p.settled)
		p.settled = nil
	}
	p.signalChangedLocked()
	p.mu.Unlock()

	status := text(candidate, "status")
	if status == "waiting-permission" || status == "unknown" || notificationTerminal(status) {
		wakeNotificationThread(text(candidate, "taskId"))
	}
	return nil
}

func (p *nativeAgentProcess) flushStreamCheckpoint() {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	p.mu.Lock()
	if p.streamCheckpoint != nil {
		p.streamCheckpoint.Stop()
		p.streamCheckpoint = nil
	}
	if p.consumerFault != nil || p.pendingTimerErr != nil {
		p.mu.Unlock()
		return
	}
	hasStaged := p.stagedTask != nil && p.appliedOffset > p.durableOffset
	if !hasStaged {
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	if err := p.commitStagedWithPersistLock(nil); err != nil {
		recordLog("WARN", "Agent task persistence: "+err.Error(), nil)
	}
}

func agentContentDelta(agent string, frame object) bool {
	switch agent {
	case "pi":
		if frame["type"] == "message_update" {
			switch field(frame["assistantMessageEvent"], "type") {
			case "text_delta", "thinking_delta", "toolcall_delta":
				return true
			}
		}
	case "antigravity":
		return dispatchFirstString(frame["method"], frame["event"], frame["type"]) == "step_update" &&
			field(frame["step_update"], "step_type") == "agent_response" &&
			field(frame["step_update"], "state") == "ACTIVE"
	default:
		if frame["method"] == "session/update" {
			switch field(field(frame["params"], "update"), "sessionUpdate") {
			case "agent_message_chunk", "agent_thought_chunk":
				return true
			}
		}
	}
	return false
}

func (p *nativeAgentProcess) persistDirectCandidateWithPersistLock(candidate object) error {
	if err := saveNativeAgentTask(candidate); err != nil {
		return err
	}
	p.mu.Lock()
	p.durableTask = clone(candidate)
	if ack, ok := uintValue(field(candidate["taskHost"], "ackedOffset")); ok {
		p.durableOffset = ack
	}
	p.signalChangedLocked()
	p.mu.Unlock()
	status := text(candidate, "status")
	if status == "waiting-permission" || status == "unknown" || notificationTerminal(status) {
		wakeNotificationThread(text(candidate, "taskId"))
	}
	return nil
}

func (p *nativeAgentProcess) checkpointStdoutWithPersistLock(frame object, noise []byte) error {
	p.mu.Lock()
	if frame != nil {
		p.consumeLocked(frame)
	} else if len(noise) != 0 {
		p.task["stdoutDiagnostics"] = recordAgentStdoutDiagnostic(obj(p.task["stdoutDiagnostics"]), noise)
	}
	if agentContentDelta(p.driver.id, frame) {
		p.publishLocked()
		if p.streamCheckpoint == nil {
			var timer *time.Timer
			timer = time.AfterFunc(agentCheckpointDelay, func() {
				p.persistMu.Lock()
				defer p.persistMu.Unlock()
				p.mu.Lock()
				if p.streamCheckpoint != timer {
					p.mu.Unlock()
					return
				}
				p.streamCheckpoint = nil
				candidate := clone(p.task)
				prepareAgentTaskForSave(candidate, p.pending, &p.events)
				p.mu.Unlock()
				if err := p.persistDirectCandidateWithPersistLock(candidate); err != nil {
					recordLog("WARN", "Agent task persistence: "+err.Error(), nil)
				}
			})
			p.streamCheckpoint = timer
		}
		p.mu.Unlock()
		return nil
	}
	if p.streamCheckpoint != nil {
		p.streamCheckpoint.Stop()
		p.streamCheckpoint = nil
	}
	candidate := clone(p.task)
	prepareAgentTaskForSave(candidate, p.pending, &p.events)
	p.mu.Unlock()
	return p.persistDirectCandidateWithPersistLock(candidate)
}

func (p *nativeAgentProcess) snapshot() object {
	p.mu.Lock()
	defer p.mu.Unlock()
	snap := clone(p.task)
	if p.consumerFault != nil {
		snap["consumerFault"] = clone(p.consumerFault)
	}
	return snap
}

func (p *nativeAgentProcess) signal() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.changed
}

func (p *nativeAgentProcess) frame(ctx context.Context, frame object) error {
	p.mu.Lock()
	fault := clone(p.consumerFault)
	p.mu.Unlock()
	if fault != nil {
		return fmt.Errorf("CONSUMER_PERSISTENCE_FAILED: %s", text(fault, "message"))
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.host != nil {
		return p.host.write(ctx, frame, p.checkpoint)
	}
	if p.input == nil {
		return errors.New("AGENT_PROCESS_CLOSED")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	input := p.input
	stop := context.AfterFunc(ctx, func() { _ = input.Close() })
	defer stop()
	return outputLine(input, wire(frame))
}

func (p *nativeAgentProcess) request(ctx context.Context, method string, params object, timeout time.Duration) (object, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	key := id()
	response := make(chan rpcResult, 1)
	p.mu.Lock()
	p.calls[wire(key)] = response
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.calls, wire(key))
		p.mu.Unlock()
	}()
	frame := object{"jsonrpc": "2.0", "id": key, "method": method, "params": params}
	if p.driver.id == "pi" {
		frame = object{"id": key, "type": method}
		for key, value := range params {
			frame[key] = value
		}
	}
	if err := p.frame(ctx, frame); err != nil {
		return nil, err
	}
	select {
	case reply := <-response:
		return obj(reply.value), reply.err
	case <-ctx.Done():
		return nil, fmt.Errorf("AGENT_REQUEST_TIMEOUT: %s", method)
	case <-p.done:
		return nil, errors.New("AGENT_PROCESS_CLOSED")
	}
}

func (p *nativeAgentProcess) settle(evidence turnEvidence, detail any) {
	if evidence.terminal.outcome == 0 {
		return
	}
	applyAgentTurn(p.task, evidence)
	p.task["error"] = detail
	p.events.observe(text(p.task, "taskId"), "arc/settled", object{"status": p.task["status"], "error": detail, "turnId": p.task["turnId"]})
	clear(p.pending)
	p.activePrompt = ""
	if p.settled != nil {
		close(p.settled)
		p.settled = nil
	}
}

func rememberAgentProcessConfiguration(task object) {
	task["configurationObservedAt"] = now()
	agent := text(task, "agent")
	if agent == "pi" || agent == "antigravity" {
		return
	}
	facts := nativeAgentCatalogFacts(task, task["metadata"], task["configurationObservedAt"], "acp-session", nil)
	if err := rememberNativeAgentCatalog(agent, facts); err != nil {
		task["storageError"] = err.Error()
	}
}

func consumeAgentStdoutFrame(
	driverID string,
	task object,
	pending map[string]object,
	activePrompt *string,
	events *nativeEvents,
	calls map[string]chan rpcResult,
	persistCatalog bool,
	frame object,
) (settled bool) {
	if frame == nil {
		return false
	}
	id := frame["id"]
	method := str(dispatchFirstString(frame["method"], frame["event"], frame["type"]))
	if driverID == "pi" && text(frame, "type") != "" {
		method = text(frame, "type")
	}
	if calls != nil {
		if result := calls[wire(id)]; result != nil && frame["method"] == nil {
			delete(calls, wire(id))
			value := frame["result"]
			var err error
			if frame["error"] != nil {
				err = errors.New("AGENT_RPC_REJECTED:" + wire(frame["error"]))
			} else if driverID == "pi" {
				value = frame["data"]
				if frame["success"] != true {
					err = errors.New("AGENT_RPC_REJECTED:" + wire(frame))
				}
			}
			result <- rpcResult{value: value, err: err}
			return false
		}
	}
	var active string
	if activePrompt != nil {
		active = *activePrompt
	}
	if id != nil && id == active && (method == "" || frame["type"] == "response") {
		if host := obj(task["taskHost"]); host != nil {
			host["promptResponded"] = true
		}
	}
	taskID := text(task, "taskId")
	key := agentTurnKey(task)
	terminal := turnEvidence{}
	var failure any
	switch {
	case driverID == "antigravity":
		switch method {
		case "init":
			if native := text(frame, "conversation_id"); native != "" {
				task["sessionId"] = native
			}
			task["nativeSession"] = frame["init"]
		case "step_update":
			step := obj(frame["step_update"])
			if step["step_type"] == "agent_response" {
				appendAgentOutputOn(task, text(step, "text_delta"), false)
			}
			if antigravityStepStatus(text(step, "state")) == "failed" {
				task["toolErrors"] = append(arr(task["toolErrors"]), step)
			}
		case "result":
			result := obj(frame["result"])
			if native := text(result, "conversation_id"); native != "" {
				task["sessionId"] = native
			}
			if response := text(result, "response"); response != "" {
				appendAgentOutputOn(task, response, true)
			}
			hasResponse := strings.TrimSpace(text(result, "response")) != "" || strings.TrimSpace(text(task, "output")) != ""
			denied := arr(result["denied_actions"])
			if denied != nil {
				task["deniedActions"] = denied
			}
			terminal = antigravityResultTurn(key, result, hasResponse)
			if terminal.terminal.outcome == turnFailed {
				failure = result["error"]
				if failure == nil {
					if len(denied) > 0 {
						failure = antigravityDeniedPermissionError(denied)
					} else {
						failure = "ANTIGRAVITY_TURN_FAILED: " + nonemptyTaskText(text(result, "finished_reason"), text(result, "status"), "unknown")
					}
				}
			}
			task["stopReason"] = result["finished_reason"]
		}
	case method == "session/update":
		update := field(frame["params"], "update")
		if field(update, "sessionUpdate") == "agent_message_chunk" && field(field(update, "content"), "type") == "text" {
			appendAgentOutputOn(task, text(field(update, "content"), "text"), false)
		}
		if field(frame["params"], "sessionId") == task["sessionId"] {
			metadata := obj(task["metadata"])
			switch field(update, "sessionUpdate") {
			case "config_option_update":
				if options, ok := field(update, "configOptions").([]any); ok && wire(options) != wire(metadata["configOptions"]) {
					dispatchSetSection(task, "metadata")["configOptions"] = options
					if persistCatalog {
						rememberAgentProcessConfiguration(task)
					}
				}
			case "current_mode_update":
				if mode, ok := field(update, "currentModeId").(string); ok && mode != field(metadata["modes"], "currentModeId") {
					dispatchSetSection(dispatchSetSection(task, "metadata"), "modes")["currentModeId"] = mode
					if persistCatalog {
						rememberAgentProcessConfiguration(task)
					}
				}
			case "usage_update":
				task["contextUsage"] = object{"kind": "context-occupancy", "source": "acp-usage-update", "used": field(update, "used"), "size": field(update, "size"), "observedAt": now()}
			}
		}
	case method == "session/request_permission" || method == "extension_ui_request":
		if method == "session/request_permission" && events != nil {
			events.Lock()
			if timeline := events.taskTimelines[taskID]; timeline != nil {
				timeline.enrichPermission(frame)
			}
			events.Unlock()
		}
		interactive := method == "session/request_permission" || slices.Contains([]string{"select", "confirm", "input", "editor"}, text(frame, "method"))
		if id != nil && interactive && !agentTurnTerminal(task) && pending != nil {
			request := clone(frame)
			request["turnId"] = task["turnId"]
			pending[wire(id)] = request
			observeAgentOwner(task, "waiting-permission")
		}
	case driverID == "pi":
		if method == "message_end" {
			message := obj(frame["message"])
			if message["role"] == "assistant" {
				task["lastMessage"] = message
			}
		}
		if method == "message_update" && field(frame["assistantMessageEvent"], "type") == "text_delta" {
			appendAgentOutputOn(task, text(frame["assistantMessageEvent"], "delta"), false)
		}
		if method == "agent_settled" {
			terminal = piSettledTurn(key, text(task["lastMessage"], "stopReason"))
			failure = field(task["lastMessage"], "errorMessage")
		} else if id == active {
			terminal = piPromptTurn(key, frame)
			failure = frame["error"]
		}
	case id != nil && id == active:
		terminal = acpResponseTurn(key, frame)
		failure, task["stopReason"] = frame["error"], field(frame["result"], "stopReason")
	}
	if method != "" && events != nil {
		events.observe(taskID, method, frame)
	}
	if terminal.terminal.outcome != 0 {
		applyAgentTurn(task, evidenceWithOutcome(terminal))
		task["error"] = failure
		if events != nil {
			events.observe(taskID, "arc/settled", object{"status": task["status"], "error": failure, "turnId": task["turnId"]})
		}
		if pending != nil {
			clear(pending)
		}
		if activePrompt != nil {
			*activePrompt = ""
		}
		return true
	}
	return false
}

func evidenceWithOutcome(e turnEvidence) turnEvidence { return e }

func applyAgentWriteRow(task object, pending map[string]object, activePrompt *string, row object) {
	if row["kind"] != "write" {
		return
	}
	state := dispatchSetSection(task, "taskHost")
	sequence := field(row["frame"], "sequence")
	state["receivedSequence"] = max(uintOr(state["receivedSequence"], 0), uintOr(sequence, 0))
	if field(state["unconfirmedWrite"], "sequence") == sequence {
		delete(state, "unconfirmedWrite")
	}
	value := field(row["frame"], "value")
	if isAgentPromptWriteFrame(value) {
		valueID := text(value, "id")
		if valueID == "" {
			valueID = text(state, "promptId")
		}
		if valueID != "" {
			state["promptId"] = valueID
			if activePrompt != nil {
				*activePrompt = valueID
			}
		}
		state["promptSequence"] = sequence
		if state["promptResponded"] != true {
			state["promptResponded"] = false
		}
		dispatchSetSection(task, "dispatch")["submission"] = "accepted"
		recordAgentPromptWriteProof(task, row, obj(value))
	}
	if requestID := field(value, "id"); requestID != nil && (field(value, "result") != nil || field(value, "error") != nil || field(value, "type") == "extension_ui_response") {
		if pending != nil {
			delete(pending, wire(requestID))
		}
		if len(pending) == 0 && task["status"] == "waiting-permission" {
			observeAgentOwner(task, "running")
		}
	}
}

// Why: Retention compaction can drop this row once it is acknowledged, so its identity is saved by the same commit as that ack.
func recordAgentPromptWriteProof(task, row, value object) {
	state := obj(task["taskHost"])
	delete(state, "promptWriteProof")
	proof := agentPromptWriteBinding(task)
	content, ok := extractDriverPromptWrite(text(task, "agent"), value)
	offset, sequence := uintOr(row["offset"], 0), uintOr(field(row["frame"], "sequence"), 0)
	if !ok || offset == 0 || sequence == 0 || !agentPromptWriteBound(proof) {
		return
	}
	proof["sessionId"], proof["contentHash"] = task["sessionId"], hash([]byte(content))
	proof["offset"], proof["sequence"] = offset, sequence
	state["promptWriteProof"] = proof
}

func (p *nativeAgentProcess) consumeLocked(frame object) {
	if consumeAgentStdoutFrame(p.driver.id, p.task, p.pending, &p.activePrompt, &p.events, p.calls, true, frame) {
		if p.settled != nil {
			close(p.settled)
			p.settled = nil
		}
	}
}

func decodeAgentStdout(data []byte) (object, []byte) {
	data = bytes.TrimSpace(data)
	var frame object
	if len(data) != 0 && decodeObject(data, &frame) == nil && frame != nil {
		return frame, nil
	}
	return nil, data
}

func isUnimplementedAgentRequest(driverID string, frame object) bool {
	method := text(frame, "method")
	return driverID != "pi" && driverID != "antigravity" && frame != nil && frame["id"] != nil && method != "" && method != "session/request_permission"
}

func (p *nativeAgentProcess) sendUnimplementedAgentResponse(ctx context.Context, frame object) {
	write, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	reply := object{"jsonrpc": "2.0", "id": frame["id"], "error": object{"code": -32601, "message": "Client capability not supported"}}
	if err := p.frame(write, reply); err != nil {
		recordLog("WARN", "Agent capability response: "+err.Error(), nil)
	}
}

func (p *nativeAgentProcess) rejectUnimplementedAgentRequest(ctx context.Context, frame object) bool {
	if !isUnimplementedAgentRequest(p.driver.id, frame) {
		return false
	}
	p.sendUnimplementedAgentResponse(ctx, frame)
	return true
}

func (p *nativeAgentProcess) exited(issue error) {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	p.mu.Lock()
	// Why: A delta timer armed before exit must not later overwrite the exit record with stale state.
	if p.streamCheckpoint != nil {
		p.streamCheckpoint.Stop()
		p.streamCheckpoint = nil
	}
	p.pendingTimerErr = nil
	hadStaged := p.stagedTask != nil
	var candidate object
	var pendingCopy map[string]object
	if hadStaged {
		candidate = clone(p.stagedTask)
		pendingCopy = maps.Clone(p.stagedPending)
		if host := obj(candidate["taskHost"]); host != nil {
			host["ackedOffset"] = p.appliedOffset
		}
	} else {
		candidate = clone(p.task)
		pendingCopy = maps.Clone(p.pending)
	}
	if pendingCopy == nil {
		pendingCopy = map[string]object{}
	}
	if agentTurnActive(candidate) {
		observeAgentLoss(candidate)
		p.events.observe(text(candidate, "taskId"), "arc/settled", object{"status": "unknown", "turnId": candidate["turnId"]})
	}
	candidate["processState"] = "exited"
	if p.child != nil && p.child.ProcessState != nil {
		if code := p.child.ProcessState.ExitCode(); code >= 0 {
			candidate["exitCode"] = code
		} else {
			candidate["exitCode"] = nil
		}
	}
	reason := "PROCESS_EXIT_UNCONFIRMED"
	if issue != nil || !agentTurnTerminal(candidate) {
		reason += ": Agent stdout closed before a confirmed successful exit. Inspect stdoutDiagnostics and the Agent logs before resuming."
		var exit *exec.ExitError
		if issue != nil && !errors.As(issue, &exit) {
			reason = redactTaskOutput(issue.Error())
		}
		reason = agentExitDiagnostic(reason, obj(candidate["stdoutDiagnostics"]))
		candidate["error"] = reason
		p.events.observe(text(candidate, "taskId"), "error", object{"error": reason})
	}
	for key, reply := range p.calls {
		reply <- rpcResult{err: errors.New(reason)}
		delete(p.calls, key)
	}
	prepareAgentTaskForSave(candidate, pendingCopy, &p.events)
	p.mu.Unlock()

	err := saveNativeAgentTask(candidate)
	p.mu.Lock()
	if err != nil {
		recordLog("WARN", "Agent task exit persistence: "+err.Error(), nil)
		if p.host != nil {
			p.consumerFault = object{
				"code":           "CONSUMER_PERSISTENCE_FAILED",
				"classification": platform.ClassifyReplaceError(err),
				"message":        err.Error(),
				"durableOffset":  p.durableOffset,
				"appliedOffset":  p.appliedOffset,
				"observedAt":     now(),
			}
			if p.faulted != nil {
				close(p.faulted)
				p.faulted = nil
			}
		}
	} else {
		p.task = candidate
		p.durableTask = clone(candidate)
		if hadStaged {
			p.pending = pendingCopy
			p.activePrompt = p.stagedActive
			p.stagedTask = nil
			p.stagedPending = nil
			p.stagedActive = ""
			p.stagedSettled = false
		}
		if ack, ok := uintValue(field(candidate["taskHost"], "ackedOffset")); ok {
			p.durableOffset = ack
		}
	}
	p.signalChangedLocked()
	if p.settled != nil {
		close(p.settled)
		p.settled = nil
	}
	p.mu.Unlock()
	if err == nil {
		status := text(candidate, "status")
		if status == "waiting-permission" || status == "unknown" || notificationTerminal(status) {
			wakeNotificationThread(text(candidate, "taskId"))
		}
	}
}

func (p *nativeAgentProcess) runDirect(reader *os.File) {
	defer close(p.done)
	defer reader.Close()
	var issue error
	frames := bufio.NewReader(reader)
	for {
		data, err := readProtocolLine(frames, taskHostMaxFrame)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				issue = agentStdoutReadError(err)
				platform.SignalTree(p.child.Process.Pid, true)
			}
			break
		}
		frame, noise := decodeAgentStdout(data)
		if p.rejectUnimplementedAgentRequest(context.Background(), frame) {
			continue
		}
		p.persistMu.Lock()
		err = p.checkpointStdoutWithPersistLock(frame, noise)
		p.persistMu.Unlock()
		if err != nil {
			recordLog("WARN", "Agent task persistence: "+err.Error(), nil)
		}
	}
	if err := p.child.Wait(); issue == nil {
		issue = err
	}
	p.exited(issue)
}

func (p *nativeAgentProcess) commitStagedWithPersistLock(reader *taskHostJournalReader) error {
	return p.commitStagedWithPersistLockMode(reader, false)
}

func (p *nativeAgentProcess) commitStagedWithPersistLockMode(reader *taskHostJournalReader, allowFaultRecovery bool) error {
	p.mu.Lock()
	if !allowFaultRecovery && p.consumerFault != nil {
		msg := text(p.consumerFault, "message")
		p.mu.Unlock()
		return fmt.Errorf("CONSUMER_PERSISTENCE_FAILED: %s", msg)
	}
	if p.stagedTask == nil {
		p.mu.Unlock()
		return nil
	}
	candidate := clone(p.stagedTask)
	dispatchSetSection(candidate, "taskHost")["ackedOffset"] = p.appliedOffset
	prepareAgentTaskForSave(candidate, p.stagedPending, &p.events)
	targetOffset := p.appliedOffset
	first := p.stagedFirst
	endPos := p.stagedEndPos
	wasSettled := p.stagedSettled
	p.mu.Unlock()

	if err := saveNativeAgentTask(candidate); err != nil {
		return err
	}

	p.mu.Lock()
	p.durableTask = clone(candidate)
	p.durableOffset = targetOffset
	p.task = clone(candidate)
	p.pending = maps.Clone(p.stagedPending)
	p.activePrompt = p.stagedActive
	p.stagedTask = nil
	p.stagedPending = nil
	p.stagedActive = ""
	p.stagedSettled = false
	p.pendingTimerErr = nil
	p.consumerFault = nil
	if reader != nil {
		reader.commit(first, endPos)
	}
	if wasSettled && p.settled != nil {
		close(p.settled)
		p.settled = nil
	}
	p.signalChangedLocked()
	p.mu.Unlock()

	status := text(candidate, "status")
	if status == "waiting-permission" || status == "unknown" || notificationTerminal(status) {
		wakeNotificationThread(text(candidate, "taskId"))
	}
	return nil
}

func (p *nativeAgentProcess) startStreamCheckpointTimerLocked(reader *taskHostJournalReader) {
	if p.streamCheckpoint != nil {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(agentCheckpointDelay, func() {
		p.persistMu.Lock()
		defer p.persistMu.Unlock()
		p.mu.Lock()
		if p.streamCheckpoint != timer {
			p.mu.Unlock()
			return
		}
		p.streamCheckpoint = nil
		offset := p.appliedOffset
		taskID := text(p.task, "taskId")
		p.mu.Unlock()

		var err error
		if fixturePersistenceHook != nil {
			if path, pathErr := nativeAgentTaskPath(taskID); pathErr == nil {
				err = fixturePersistenceHook(path, "delta-timer", offset)
			}
		}
		if err == nil {
			err = p.commitStagedWithPersistLock(reader)
		}
		if err != nil {
			p.mu.Lock()
			p.pendingTimerErr = err
			p.mu.Unlock()
			p.wakeConsumer()
		}
	})
	p.streamCheckpoint = timer
}

func (p *nativeAgentProcess) enterConsumerFault(err error) {
	p.mu.Lock()
	p.consumerFault = object{
		"code":           "CONSUMER_PERSISTENCE_FAILED",
		"classification": platform.ClassifyReplaceError(err),
		"message":        err.Error(),
		"durableOffset":  p.durableOffset,
		"appliedOffset":  p.appliedOffset,
		"observedAt":     now(),
	}
	p.pendingTimerErr = nil
	if p.faulted != nil {
		close(p.faulted)
		p.faulted = nil
	}
	p.signalChangedLocked()
	p.mu.Unlock()
	recordLog("WARN", "Agent consumer persistence fault: "+err.Error(), nil)
}

func (p *nativeAgentProcess) recoverStagedPersistence(ctx context.Context, firstErr error, reader *taskHostJournalReader, fromDeltaTimer bool) bool {
	backoffs := []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond}
	lastErr := firstErr
	for _, wait := range backoffs {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
		p.persistMu.Lock()
		var err error
		if fromDeltaTimer && fixturePersistenceHook != nil {
			p.mu.Lock()
			offset := p.appliedOffset
			taskID := text(p.task, "taskId")
			p.mu.Unlock()
			if path, pathErr := nativeAgentTaskPath(taskID); pathErr == nil {
				err = fixturePersistenceHook(path, "delta-timer", offset)
			}
		}
		if err == nil {
			err = p.commitStagedWithPersistLockMode(reader, true)
		}
		p.persistMu.Unlock()
		if err == nil {
			return true
		}
		lastErr = err
	}
	p.enterConsumerFault(lastErr)
	return false
}

func (p *nativeAgentProcess) preserveFaultOnFailedRecovery(err error) {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	p.mu.Lock()
	if p.consumerFault == nil {
		p.consumerFault = object{}
	}
	p.consumerFault["code"] = "CONSUMER_PERSISTENCE_FAILED"
	p.consumerFault["classification"] = platform.ClassifyReplaceError(err)
	p.consumerFault["message"] = err.Error()
	p.consumerFault["exitRecoveryError"] = err.Error()
	p.consumerFault["durableOffset"] = p.durableOffset
	p.consumerFault["appliedOffset"] = p.appliedOffset
	p.consumerFault["observedAt"] = now()
	if p.durableTask != nil {
		p.task = clone(p.durableTask)
	} else if host := obj(p.task["taskHost"]); host != nil {
		host["ackedOffset"] = p.durableOffset
	}
	for key, reply := range p.calls {
		reply <- rpcResult{err: err}
		delete(p.calls, key)
	}
	if p.settled != nil {
		close(p.settled)
		p.settled = nil
	}
	p.signalChangedLocked()
	p.mu.Unlock()
}

func (p *nativeAgentProcess) recoverFaultOnHostExit(ctx context.Context, reader *taskHostJournalReader, path string) {
	p.mu.Lock()
	var candidate object
	var pendingCopy map[string]object
	var activeCopy string
	var readAfter uint64
	if p.stagedTask != nil {
		candidate = clone(p.stagedTask)
		pendingCopy = maps.Clone(p.stagedPending)
		activeCopy = p.stagedActive
		readAfter = p.appliedOffset
	} else if p.durableTask != nil {
		candidate = clone(p.durableTask)
		pendingCopy = maps.Clone(p.pending)
		activeCopy = p.activePrompt
		readAfter = p.durableOffset
	} else {
		candidate = clone(p.task)
		pendingCopy = maps.Clone(p.pending)
		activeCopy = p.activePrompt
		readAfter = p.durableOffset
	}
	if pendingCopy == nil {
		pendingCopy = map[string]object{}
	}
	targetOffset := readAfter
	firstToCommit := p.stagedFirst
	endPosToCommit := p.stagedEndPos
	p.mu.Unlock()

	exit := p.host.exit()
	if err := verifyAgentExitRecord(candidate, exit); err != nil {
		p.preserveFaultOnFailedRecovery(err)
		return
	}
	entries, first, err := reader.read(ctx, path, readAfter)
	if err != nil {
		p.preserveFaultOnFailedRecovery(err)
		return
	}
	for _, entry := range entries {
		row := entry.row
		offset := uintOr(row["offset"], 0)
		if offset > targetOffset {
			switch row["kind"] {
			case "stdout":
				frame, noise := decodeAgentStdout([]byte(text(row, "frame")))
				if isUnimplementedAgentRequest(p.driver.id, frame) {
					// Why: Never replay historical unimplemented ACP requests after host exit; only advance cursor.
				} else if frame != nil {
					consumeAgentStdoutFrame(p.driver.id, candidate, pendingCopy, &activeCopy, &p.events, p.calls, true, frame)
				} else if len(noise) != 0 {
					candidate["stdoutDiagnostics"] = recordAgentStdoutDiagnostic(obj(candidate["stdoutDiagnostics"]), noise)
				}
			case "write":
				applyAgentWriteRow(candidate, pendingCopy, &activeCopy, row)
			}
			targetOffset = offset
		}
		if first > 0 {
			firstToCommit = first
		}
		endPosToCommit = entry.endPos
	}

	if uintOr(exit["nextOffset"], 0) != targetOffset+1 {
		p.preserveFaultOnFailedRecovery(errors.New("JOURNAL_TAMPERED: exit nextOffset does not match journal end"))
		return
	}
	candidate["exitCode"] = exit["exitCode"]
	candidate["processState"] = "exited"
	if agentTurnActive(candidate) {
		observeAgentLoss(candidate)
		p.events.observe(text(candidate, "taskId"), "arc/settled", object{"status": "unknown", "turnId": candidate["turnId"]})
	}
	if !agentTurnTerminal(candidate) {
		reason := "PROCESS_EXIT_UNCONFIRMED: Agent stdout closed before a confirmed successful exit. Inspect stdoutDiagnostics and the Agent logs before resuming."
		reason = agentExitDiagnostic(reason, obj(candidate["stdoutDiagnostics"]))
		candidate["error"] = reason
		p.events.observe(text(candidate, "taskId"), "error", object{"error": reason})
	}
	dispatchSetSection(candidate, "taskHost")["ackedOffset"] = targetOffset
	delete(candidate, "consumerFault")
	delete(candidate, "reattachError")
	delete(candidate, "reattachTimedOutAt")
	prepareAgentTaskForSave(candidate, pendingCopy, &p.events)

	p.persistMu.Lock()
	saveErr := saveNativeAgentTask(candidate)
	if saveErr != nil {
		p.persistMu.Unlock()
		p.preserveFaultOnFailedRecovery(saveErr)
		return
	}
	p.mu.Lock()
	p.durableTask = clone(candidate)
	p.durableOffset = targetOffset
	p.appliedOffset = targetOffset
	p.task = clone(candidate)
	p.pending = pendingCopy
	p.activePrompt = activeCopy
	p.stagedTask = nil
	p.stagedPending = nil
	p.stagedActive = ""
	p.stagedSettled = false
	if p.streamCheckpoint != nil {
		p.streamCheckpoint.Stop()
		p.streamCheckpoint = nil
	}
	p.pendingTimerErr = nil
	p.consumerFault = nil
	if firstToCommit > 0 && endPosToCommit >= 0 {
		reader.commit(firstToCommit, endPosToCommit)
	}
	for key, reply := range p.calls {
		reply <- rpcResult{err: errors.New("AGENT_PROCESS_CLOSED")}
		delete(p.calls, key)
	}
	if p.settled != nil {
		close(p.settled)
		p.settled = nil
	}
	p.signalChangedLocked()
	p.mu.Unlock()
	p.persistMu.Unlock()

	status := text(candidate, "status")
	if status == "waiting-permission" || status == "unknown" || notificationTerminal(status) {
		wakeNotificationThread(text(candidate, "taskId"))
	}
	if p.attachmentSession != "" || agentTurnTerminal(candidate) {
		p.recoverHostedReceipt(ctx)
	}
}

func (p *nativeAgentProcess) runHosted(ctx context.Context) {
	defer close(p.done)
	defer p.flushStreamCheckpoint()
	var reader taskHostJournalReader
	index := p.host.index
	path := text(index, "journalPath")
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		p.mu.Lock()
		timerErr := p.pendingTimerErr
		fault := p.consumerFault
		p.pendingTimerErr = nil
		after := p.durableOffset
		replayTarget := p.replayTarget
		p.mu.Unlock()

		if timerErr != nil {
			if !p.recoverStagedPersistence(ctx, timerErr, &reader, true) {
				fault = p.faultSnapshot()
			}
		}
		if fault != nil {
			// Why: Keep consumer attached without closing p.done while detached task-host remains alive in the OS; on exit attempt full tail+exit recovery without clearing fault on partial snapshot.
			if !p.host.alive() {
				p.recoverFaultOnHostExit(ctx, &reader, path)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-p.consumerWake:
			case <-tick.C:
			}
			continue
		}

		active := p.host.alive()
		// Why: The gate sees the same liveness read that selects ended-host replay, so no tail is persisted before it is proven.
		if gate := p.reattachGate; gate != nil {
			p.reattachGate = nil
			if !gate(active) {
				return
			}
		}
		if fixturePersistenceHook != nil {
			if delayErr := fixturePersistenceHook(path, "replay-delay", after); delayErr != nil {
				if ctx.Err() == nil {
					p.exited(delayErr)
				}
				return
			}
		}
		entries, first, err := reader.read(ctx, path, after)
		if err != nil {
			if ctx.Err() == nil {
				p.exited(err)
			}
			return
		}
		recoverReceipt := false
		for _, entry := range entries {
			row := entry.row
			offset := uintOr(row["offset"], 0)
			var frame object
			var noise []byte
			unimplReq := false
			if row["kind"] == "stdout" {
				frame, noise = decodeAgentStdout([]byte(text(row, "frame")))
				if offset > replayTarget && active && isUnimplementedAgentRequest(p.driver.id, frame) {
					p.mu.Lock()
					alreadyHandled := p.rejectedOffsets[offset] || offset <= p.appliedOffset
					if !alreadyHandled {
						if p.rejectedOffsets == nil {
							p.rejectedOffsets = map[uint64]bool{}
						}
						p.rejectedOffsets[offset] = true
					}
					p.mu.Unlock()
					if !alreadyHandled {
						p.sendUnimplementedAgentResponse(ctx, frame)
					}
					unimplReq = true
				}
			}

			p.persistMu.Lock()
			p.mu.Lock()
			if p.consumerFault != nil {
				p.mu.Unlock()
				p.persistMu.Unlock()
				break
			}
			isDelta := !unimplReq && row["kind"] == "stdout" && agentContentDelta(p.driver.id, frame)
			// Why: The stream timer can commit a re-read delta before this lock is taken; it is durable and has no staged state to preview.
			if isDelta && offset <= p.durableOffset {
				p.mu.Unlock()
				p.persistMu.Unlock()
				continue
			}
			if offset > p.appliedOffset {
				if p.stagedTask == nil {
					if p.durableTask != nil {
						p.stagedTask = clone(p.durableTask)
					} else {
						p.stagedTask = clone(p.task)
					}
					p.stagedPending = maps.Clone(p.pending)
					if p.stagedPending == nil {
						p.stagedPending = map[string]object{}
					}
					p.stagedActive = p.activePrompt
				}
				switch row["kind"] {
				case "stdout":
					if unimplReq {
						p.events.observe(text(p.stagedTask, "taskId"), text(frame, "method"), frame)
					} else if frame != nil {
						if consumeAgentStdoutFrame(p.driver.id, p.stagedTask, p.stagedPending, &p.stagedActive, &p.events, p.calls, true, frame) {
							p.stagedSettled = true
						}
					} else if len(noise) != 0 {
						p.stagedTask["stdoutDiagnostics"] = recordAgentStdoutDiagnostic(obj(p.stagedTask["stdoutDiagnostics"]), noise)
					}
				case "write":
					applyAgentWriteRow(p.stagedTask, p.stagedPending, &p.stagedActive, row)
				}
				p.appliedOffset = offset
			}
			p.stagedFirst = first
			p.stagedEndPos = entry.endPos

			if isDelta {
				// Why: Update live streaming text preview while preserving durable ackedOffset until timer/terminal flush succeeds.
				preview := clone(p.stagedTask)
				dispatchSetSection(preview, "taskHost")["ackedOffset"] = p.durableOffset
				prepareAgentTaskForSave(preview, p.stagedPending, &p.events)
				p.task = preview
				p.signalChangedLocked()
				p.startStreamCheckpointTimerLocked(&reader)
				p.mu.Unlock()
				p.persistMu.Unlock()
				continue
			}

			if p.streamCheckpoint != nil {
				p.streamCheckpoint.Stop()
				p.streamCheckpoint = nil
			}
			p.mu.Unlock()
			checkpointErr := p.commitStagedWithPersistLock(&reader)
			p.persistMu.Unlock()
			if checkpointErr != nil {
				if !p.recoverStagedPersistence(ctx, checkpointErr, &reader, false) {
					break
				}
			}
			snap := p.snapshot()
			hostState := obj(snap["taskHost"])
			if row["kind"] == "stdout" && (hostState["promptResponded"] == true || agentTurnTerminal(snap)) {
				recoverReceipt = true
			}
		}
		if p.faultSnapshot() != nil {
			continue
		}
		if active && recoverReceipt && p.attachmentSession != "" {
			p.recoverHostedReceipt(ctx)
		}
		if !active {
			p.persistMu.Lock()
			if err := p.commitStagedWithPersistLock(&reader); err != nil {
				p.persistMu.Unlock()
				if !p.recoverStagedPersistence(ctx, err, &reader, false) {
					continue
				}
			} else {
				p.persistMu.Unlock()
			}
			var issue error
			exit := p.host.exit()
			if exit == nil {
				issue = errors.New("TASK_HOST_LOST: no exit record; reconcile the task before resuming")
			} else if err := verifyAgentExitRecord(p.snapshot(), exit); err != nil && text(exit, "error") == "" {
				issue = err
			} else {
				if detail := text(exit, "error"); detail != "" {
					issue = errors.New(detail)
				}
				if err := p.checkpoint(func(task object) { task["exitCode"] = exit["exitCode"] }); err != nil {
					p.enterConsumerFault(err)
					p.preserveFaultOnFailedRecovery(err)
					return
				}
			}
			p.exited(issue)
			if p.faultSnapshot() == nil && (recoverReceipt || agentTurnTerminal(p.snapshot())) && p.attachmentSession != "" {
				p.recoverHostedReceipt(ctx)
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-p.consumerWake:
		case <-tick.C:
		}
	}
}

func buildAgentReceiptResult(task object) object {
	result := object{
		"taskId":          task["taskId"],
		"turnId":          task["turnId"],
		"sessionId":       task["sessionId"],
		"status":          task["status"],
		"dispatch":        task["dispatch"],
		"promptSubmitted": true,
		"submitted":       true,
	}
	if task["exitCode"] != nil {
		result["exitCode"] = task["exitCode"]
	}
	if task["error"] != nil {
		result["error"] = task["error"]
	}
	if len(arr(task["deniedActions"])) > 0 {
		result["deniedActions"] = task["deniedActions"]
	}
	return result
}

func (p *nativeAgentProcess) recoverHostedReceipt(ctx context.Context) {
	if p.faultSnapshot() != nil {
		return
	}
	task := p.snapshot()
	host := obj(task["taskHost"])
	request := text(host, "requestId")
	prompt, known := uintValue(host["promptSequence"])
	if request == "" || !known || prompt == 0 || prompt > uintOr(host["receivedSequence"], 0) ||
		!agentTurnTerminal(task) && (p.driver.id != "pi" || host["promptResponded"] != true) {
		return
	}
	store := agentReceiptStore()
	path, err := store.path(request)
	if err != nil {
		return
	}
	unlock := lockReceipt(request)
	defer unlock()
	value, err := cachedLoadInContext(ctx, path)
	if err != nil {
		return
	}
	row := obj(value)
	op := text(row, "operation")
	if op != "agent_create" && op != "agent_send" {
		return
	}
	if row["requestId"] != request || row["taskId"] != task["taskId"] || row["agent"] != task["agent"] || row["turnId"] != task["turnId"] {
		return
	}
	if (p.attachmentSession == "" || row["backendSession"] == p.attachmentSession) && row["state"] != "unconfirmed" {
		return
	}
	if state := row["state"]; state != "reserved" && state != "executing" && state != "unconfirmed" {
		return
	}
	if err := proveHostedReceipt(task, row, taskHostIdentity(host, "hostPid", "hostStart") != 0); err != nil {
		recordLog("WARN", "Agent receipt recovery: "+err.Error(), nil)
		return
	}
	switch row["state"] {
	case "reserved", "executing", "unconfirmed":
		if agentTurnTerminal(task) {
			thread, turn := text(task, "taskId"), text(task, "turnId")
			captureTerminalNativeChanges(ctx, thread, turn)
			if err := recordAgentDispatchObservation(ctx, task, "accepted"); err != nil {
				recordLog("WARN", "Agent dispatch recovery: "+err.Error(), nil)
			}
			wakeNotificationThread(thread)
		}
		if row["state"] == "unconfirmed" {
			row["previousState"] = row["state"]
			row["recovery"] = object{
				"recoveredFrom":        row["state"],
				"previousError":        field(row["result"], "error"),
				"previousFailureStage": row["failureStage"],
				"recoveredAt":          now(),
				"source":               "hosted-journal",
			}
		}
		row["state"], row["result"], row["error"] = "completed", buildAgentReceiptResult(task), nil
		if err := store.checkpoint(ctx, row); err != nil {
			recordLog("WARN", "Agent receipt recovery: "+err.Error(), nil)
		}
	}
}

func newNativeAgentProcess(driver nativeAgentDriver, task object) *nativeAgentProcess {
	initial := clone(task)
	ack := uintOr(field(initial["taskHost"], "ackedOffset"), 0)
	p := &nativeAgentProcess{
		driver:        driver,
		task:          initial,
		durableTask:   clone(initial),
		durableOffset: ack,
		appliedOffset: ack,
		events:        nativeEvents{durable: true},
		done:          make(chan struct{}),
		changed:       make(chan struct{}),
		faulted:       make(chan struct{}),
		consumerWake:  make(chan struct{}, 1),
		calls:         map[string]chan rpcResult{},
		pending:       map[string]object{},
	}
	taskID := text(task, "taskId")
	if saved := obj(task["tracking"]); saved != nil {
		var tracking taskTimeline
		if unmarshalJSON([]byte(wire(saved)), &tracking) == nil {
			p.events.taskTimelines = map[string]*taskTimeline{taskID: &tracking}
		}
	}
	timeline := p.events.taskTrackingTimeline(taskID)
	timeline.Info = object{"id": taskID, "agent": task["agent"], "title": task["title"], "project": task["cwd"], "startedAt": task["createdAt"]}
	return p
}

func (p *nativeAgentProcess) launch(ctx context.Context, command *exec.Cmd, gate *launches) error {
	if !useFixtureAgentTransport {
		host, err := launchTaskHost(ctx, command, p.task, gate)
		if err == nil {
			p.host = host
			run, cancel := context.WithCancel(context.Background())
			p.cancel = cancel
			if err := p.checkpoint(func(state object) { state["taskHost"] = host.index }); err != nil {
				cancel()
				_ = host.close(context.Background())
				return err
			}
			go p.runHosted(run)
			return nil
		}
		if ctx.Err() != nil || err.Error() == "CORE_SHUTTING_DOWN" {
			return err
		}
		recordLog("WARN", "Detached task host unavailable; using Core-owned Agent transport: "+err.Error(), nil)
	}
	command.Stderr = nil
	platform.ConfigureCommand(command)
	platform.OwnChild(command)
	input, err := command.StdinPipe()
	if err != nil {
		return err
	}
	reader, stdout, err := os.Pipe()
	if err != nil {
		input.Close()
		return err
	}
	defer stdout.Close()
	command.Stdout = stdout
	if err := gate.run(func() error { return startOwnedChild(command) }); err != nil {
		reader.Close()
		input.Close()
		return err
	}
	p.child, p.input = command, input
	go p.runDirect(reader)
	return nil
}

func (p *nativeAgentProcess) initialize(ctx context.Context, resume bool) error {
	base := p.snapshot()
	var metadata object
	var capabilities any
	var serverNames []any
	switch p.driver.id {
	case "antigravity":
		metadata = nativeAntigravityFacts(ctx, base, "launch-flags")
		capabilities = object{"protocol": "antigravity-stream-json", "resume": true, "cancel": true,
			"streaming": true, "permissions": "headless-auto-deny", "completionEvent": "result"}
	case "pi":
		state, err := p.request(ctx, "get_state", object{}, 15*time.Second)
		if err != nil {
			return err
		}
		metadata = state
		capabilities = object{"protocol": "pi-rpc", "resume": true, "cancel": true,
			"streaming": true, "permissions": "extension-ui-only", "completionEvent": "agent_settled"}
	default:
		client := object{"session": object{"notices": object{}, "compaction": object{}}}
		if p.driver.id == "cursor" {
			client["_meta"] = object{"parameterizedModelPicker": true}
		}
		init, err := p.request(ctx, "initialize", object{"protocolVersion": 1, "clientCapabilities": client,
			"clientInfo": object{"name": "agent-remote-control", "version": buildVersion}}, 15*time.Second)
		if err != nil {
			return err
		}
		if uintOr(init["protocolVersion"], 0) != 1 {
			return errors.New("ACP_VERSION_UNSUPPORTED")
		}
		capabilities = init
		if p.driver.id == "cursor" && find(arr(init["authMethods"]), "id", "cursor_login") != nil {
			if _, err := p.request(ctx, "authenticate", object{"methodId": "cursor_login"}, 15*time.Second); err != nil {
				return err
			}
		}
		servers, err := nativeACPServers(p.driver.id)
		if err != nil {
			return err
		}
		serverNames = []any{}
		for _, server := range servers {
			serverNames = append(serverNames, server["name"])
		}
		params := object{"cwd": base["cwd"], "mcpServers": servers}
		method := "session/new"
		if resume {
			if field(init["agentCapabilities"], "loadSession") != true {
				return errors.New("RESUME_UNSUPPORTED")
			}
			method = "session/load"
			params["sessionId"] = base["sessionId"]
		}
		metadata, err = p.request(ctx, method, params, time.Minute)
		if err != nil {
			return err
		}
		init["session"] = metadata
		if !resume && text(metadata, "sessionId") == "" {
			return errors.New("MISSING_SESSION_ID")
		}
	}
	if err := p.checkpoint(func(task object) {
		task["metadata"], task["capabilities"], task["configurationObservedAt"] = metadata, capabilities, now()
		if session := text(metadata, "sessionId"); session != "" {
			task["sessionId"] = session
		}
		if serverNames != nil {
			task["mcpServers"] = serverNames
		}
		if !resume {
			task["status"] = "idle"
		}
		task["processState"] = "running"
	}); err != nil {
		return err
	}
	state := p.snapshot()
	if p.driver.id != "pi" {
		if _, err := nativeAgentSessionFacts(ctx, state, p); err != nil {
			recordLog("WARN", "Agent catalog: "+err.Error(), nil)
		}
	}
	return nil
}

func (p *nativeAgentProcess) close(ctx context.Context) error {
	if p.host != nil {
		_ = p.host.close(ctx)
	} else {
		p.writeMu.Lock()
		if p.input != nil {
			_ = p.input.Close()
			p.input = nil
		}
		p.writeMu.Unlock()
	}
	select {
	case <-p.done:
		return nil
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
	}
	if p.host != nil {
		stopTaskHostIndex(context.WithoutCancel(ctx), p.host)
	} else if p.child != nil && p.child.Process != nil {
		platform.SignalTree(p.child.Process.Pid, true)
	}
	select {
	case <-p.done:
		return nil
	case <-time.After(3 * time.Second):
		return errors.New("AGENT_OUTPUT_DRAIN_FAILED")
	}
}

func (p *nativeAgentProcess) interrupt(ctx context.Context) error {
	select {
	case <-p.done:
		return errors.New("AGENT_PROCESS_CLOSED")
	default:
	}
	switch p.driver.id {
	case "pi":
		_, err := p.request(ctx, "abort", object{}, 5*time.Second)
		return err
	case "antigravity":
		if p.host != nil {
			return p.host.signal(ctx, false)
		}
		signalTaskHostAgent(p.child.Process.Pid, false)
		return nil
	default:
		return p.frame(ctx, object{"jsonrpc": "2.0", "method": "session/cancel", "params": object{"sessionId": p.snapshot()["sessionId"]}})
	}
}

func agentSettledOutput(task object) (string, bool) {
	if agentTurnTerminal(task) {
		return strings.TrimPrefix(text(task, "output"), "\ufeff"), true
	}
	return "", false
}
