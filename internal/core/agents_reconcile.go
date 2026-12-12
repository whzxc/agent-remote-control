package core

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type agentReconcileContext struct {
	agent               string
	taskID              string
	turnID              string
	targetRequestID     string
	taskPath            string
	receiptPath         string
	journalPath         string
	expectedTaskHash    string
	expectedReceiptHash string
	expectedJournalHash string
	expectedExitHash    string
	planHash            string
	firstOffset         uint64
	lastOffset          uint64
	persistedOffset     uint64
	resolvedPromptSeq   uint64
	promptJournalOffset uint64
	writeProofSource    string
	exitCode            any
	hostPid             uint64
	hostStart           string
	agentPid            uint64
	agentStart          string
	staleProcessMapping bool
	taskCommitted       bool
	receiptCommitted    bool
	alreadyReconciled   bool
	partialCommit       bool
	task                object
	projectedTask       object
	receipt             object
}

func planNativeAgentReconcile(ctx context.Context, r operationRequest) (any, error) {
	plan, err := buildAgentReconcilePlan(ctx, r.service, r.source, r.args)
	if err != nil {
		if message := redactRecoveryText(err.Error()); message != err.Error() {
			return nil, errors.New(message)
		}
		return nil, err
	}
	return agentReconcilePlanResponse(plan), nil
}

func applyNativeAgentReconcile(ctx context.Context, r operationRequest, row object) (any, error) {
	args := obj(row["arguments"])
	taskID := text(args, "taskId")
	planHash := text(args, "planHash")
	if planHash == "" {
		return nil, errors.New("RECONCILE_PLAN_REQUIRED: run agent_reconcile_plan first and supply planHash")
	}

	taskUnlock := lockReceipt("agent-task:" + taskID)
	defer taskUnlock()

	targetRequestID := text(args, "targetRequestId")
	if targetRequestID == "" {
		if storedTask, err := loadRawAgentTask(taskID); err == nil {
			targetRequestID = text(field(storedTask, "taskHost"), "requestId")
		}
	}
	var receiptUnlock func()
	if targetRequestID != "" && targetRequestID != "agent-task:"+taskID {
		receiptUnlock = lockReceipt(targetRequestID)
		defer receiptUnlock()
	}

	plan, err := buildAgentReconcilePlan(ctx, r.service, r.source, args)
	if err != nil {
		return nil, err
	}
	if plan.targetRequestID != "" && plan.targetRequestID != targetRequestID && receiptUnlock == nil {
		// Why: Acquire receipt lock in consistent task->receipt order if discovered from taskHost after task lock.
		receiptUnlock = lockReceipt(plan.targetRequestID)
		defer receiptUnlock()
		plan, err = buildAgentReconcilePlan(ctx, r.service, r.source, args)
		if err != nil {
			return nil, err
		}
	}

	if plan.planHash != planHash {
		return nil, errors.New("RECONCILE_PLAN_STALE: task, journal, or receipt changed since plan; re-run agent_reconcile_plan")
	}
	if exp := text(args, "expectedTaskHash"); exp != "" && exp != plan.expectedTaskHash {
		return nil, errors.New("EXPECTED_HASH_MISMATCH: expectedTaskHash does not match current task state")
	}
	if exp := text(args, "expectedReceiptHash"); exp != "" && exp != plan.expectedReceiptHash {
		return nil, errors.New("EXPECTED_HASH_MISMATCH: expectedReceiptHash does not match current receipt state")
	}

	if plan.alreadyReconciled {
		return object{
			"taskId":                 plan.taskID,
			"turnId":                 plan.turnID,
			"agent":                  plan.agent,
			"targetRequestId":        emptyNil(plan.targetRequestID),
			"reconciled":             true,
			"alreadyReconciled":      true,
			"partialCommitRecovered": false,
			"status":                 plan.projectedTask["status"],
			"exitCode":               plan.exitCode,
			"ackedOffset":            plan.lastOffset,
			"promptSequence":         plan.resolvedPromptSeq,
			"receiptState":           planReceiptState(plan),
			"previousReceiptState":   plan.receipt["previousState"],
		}, nil
	}

	if plan.staleProcessMapping {
		r.service.agents.publish(taskID, nil)
	}

	if !plan.taskCommitted {
		if err := saveNativeAgentTask(plan.projectedTask); err != nil {
			return nil, err
		}
	}

	if fixturePersistenceHook != nil {
		if err := fixturePersistenceHook(plan.taskPath, "reconcile-receipt", plan.lastOffset); err != nil {
			return nil, err
		}
	}

	var prevReceiptState any
	var finalReceiptState any
	if plan.receipt != nil {
		prevReceiptState = plan.receipt["state"]
		if !plan.receiptCommitted {
			nextReceipt := clone(plan.receipt)
			nextReceipt["previousState"] = prevReceiptState
			nextReceipt["recovery"] = object{
				"recoveredFrom":        prevReceiptState,
				"previousError":        field(nextReceipt["result"], "error"),
				"previousFailureStage": nextReceipt["failureStage"],
				"reconcileRequestId":   row["requestId"],
				"recoveredAt":          now(),
				"source":               plan.writeProofSource,
			}
			nextReceipt["state"] = "completed"
			nextReceipt["result"] = buildAgentReceiptResult(plan.projectedTask)
			nextReceipt["error"] = nil
			if err := agentReceiptStore().checkpoint(ctx, nextReceipt); err != nil {
				return nil, err
			}
			finalReceiptState = nextReceipt["state"]
		} else {
			finalReceiptState = plan.receipt["state"]
		}
	}

	if !plan.taskCommitted || plan.partialCommit {
		captureTerminalNativeChanges(ctx, plan.taskID, plan.turnID)
		if err := recordAgentDispatchObservation(ctx, plan.projectedTask, "accepted"); err != nil {
			recordLog("WARN", "Agent reconcile dispatch observation: "+err.Error(), nil)
		}
		maybeNotifyReconciledTask(ctx, r.service, plan.projectedTask)
	}

	return object{
		"taskId":                 plan.taskID,
		"turnId":                 plan.turnID,
		"agent":                  plan.agent,
		"targetRequestId":        emptyNil(plan.targetRequestID),
		"reconciled":             true,
		"alreadyReconciled":      false,
		"partialCommitRecovered": plan.partialCommit,
		"status":                 plan.projectedTask["status"],
		"exitCode":               plan.exitCode,
		"ackedOffset":            plan.lastOffset,
		"promptSequence":         plan.resolvedPromptSeq,
		"receiptState":           finalReceiptState,
		"previousReceiptState":   prevReceiptState,
	}, nil
}

func emptyNil(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func planReceiptState(plan *agentReconcileContext) any {
	if plan.receipt == nil {
		return nil
	}
	return plan.receipt["state"]
}

func loadRawAgentTask(taskID string) (object, error) {
	path, err := nativeAgentTaskPath(taskID)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var parsed object
	if err := decodeObject(raw, &parsed); err != nil || parsed == nil {
		return nil, errors.New("INVALID_TASK_RECORD")
	}
	return parsed, nil
}

func maybeNotifyReconciledTask(ctx context.Context, s *service, task object) {
	taskID, turnID := text(task, "taskId"), text(task, "turnId")
	if taskID == "" || turnID == "" || !agentTurnTerminal(task) {
		return
	}
	bindingPath := notificationBindingPath(taskID, turnID)
	b, err := loadNotificationBindingInContext(ctx, bindingPath)
	if err != nil || b == nil {
		return
	}
	if find(arr(b["deliveries"]), "key", "terminal") != nil {
		return
	}
	observation := agentTurnObservation(task)
	observation["observedAt"] = now()
	observation["finalResponse"] = nativeAgentWaitResponse(task, str(observation["state"]))
	if err := handleNotificationObservation(ctx, s, taskID, turnID, observation); err != nil {
		recordLog("WARN", "Agent reconcile notification: "+err.Error(), nil)
	}
	wakeNotificationThread(taskID)
}

func buildAgentReconcilePlan(ctx context.Context, s *service, source requestSource, args object) (*agentReconcileContext, error) {
	agent, taskID := text(args, "agent"), text(args, "taskId")
	if agent == "codex" {
		return nil, errors.New("UNKNOWN_AGENT")
	}
	if _, ok := nativeAgentDriverByID(agent); !ok {
		return nil, errors.New("UNKNOWN_AGENT")
	}
	if !nativeAgentReadAllowed(ctx, agent, taskID) {
		return nil, errors.New("TASK_NOT_FOUND")
	}

	taskPath, err := nativeAgentTaskPath(taskID)
	if err != nil {
		return nil, err
	}
	rawTaskBytes, err := os.ReadFile(taskPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("TASK_NOT_FOUND")
	}
	if err != nil {
		return nil, err
	}
	var task object
	if err := decodeObject(rawTaskBytes, &task); err != nil || task == nil {
		return nil, errors.New("INVALID_TASK_RECORD")
	}
	if task["taskId"] != taskID || task["agent"] != agent {
		return nil, errors.New("TASK_AGENT_MISMATCH")
	}
	if task["archived"] == true {
		return nil, errors.New("TASK_ARCHIVED")
	}

	origin := currentOrigin(ctx)
	taskOrigin := obj(task["origin"])
	if !source.local {
		callerSource := text(origin, "sourceId")
		taskSource := text(taskOrigin, "sourceId")
		if callerSource == "" || taskSource == "" || callerSource != taskSource {
			return nil, errors.New("UNAUTHORIZED_ORIGIN: task belongs to another control source")
		}
	}

	if len(arr(task["pendingInteractions"])) > 0 {
		return nil, errors.New("PENDING_INTERACTION_ACTIVE: resolve pending interactions before reconciling")
	}

	var staleMapping bool
	if p := s.agents.process(taskID); p != nil {
		if !processClosed(p) {
			return nil, errors.New("LIVE_HOST_ACTIVE: task consumer is still active")
		}
		if !p.dispatch.TryLock() {
			return nil, errors.New("LIVE_OWNER_ACTIVE: dispatch owner is active")
		}
		p.dispatch.Unlock()
		p.mu.Lock()
		pendingCount := len(p.pending)
		p.mu.Unlock()
		if pendingCount > 0 {
			return nil, errors.New("PENDING_INTERACTION_ACTIVE: process retains pending interactions")
		}
		staleMapping = true
	}

	taskHost := obj(task["taskHost"])
	if taskHost == nil {
		return nil, errors.New("TASK_HOST_MISSING: task has no detached host metadata")
	}
	if taskHostIdentity(taskHost, "hostPid", "hostStart") != 0 {
		return nil, errors.New("LIVE_HOST_ACTIVE: detached task-host is still running")
	}
	if taskHostIdentity(taskHost, "agentPid", "agentStart") != 0 {
		return nil, errors.New("LIVE_AGENT_ACTIVE: detached agent process is still running")
	}
	hostRaw, err := readAgentHostRecord(task)
	if err != nil {
		return nil, err
	}
	expectedHostHash := hash(hostRaw)
	journalPath := text(taskHost, "journalPath")
	hostPid, hostStart := uintOr(taskHost["hostPid"], 0), text(taskHost, "hostStart")
	agentPid, agentStart := uintOr(taskHost["agentPid"], 0), text(taskHost, "agentStart")

	exitBytes, err := os.ReadFile(filepath.Join(filepath.Dir(journalPath), "exit.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("TASK_HOST_EXIT_MISSING: host exit record is absent")
	}
	if err != nil {
		return nil, taskHostIO(err)
	}
	var exitRecord object
	if err := decodeObject(exitBytes, &exitRecord); err != nil || exitRecord == nil {
		return nil, errors.New("TASK_HOST_EXIT_INVALID")
	}
	if err := verifyAgentExitRecord(task, exitRecord); err != nil {
		return nil, err
	}

	rows, journalHash, err := validateFullTaskHostJournal(journalPath)
	if err != nil {
		return nil, err
	}
	firstOffset := uintOr(rows[0]["offset"], 0)
	lastOffset := uintOr(rows[len(rows)-1]["offset"], 0)
	if uintOr(exitRecord["firstOffset"], 1) != 1 || firstOffset != 1 {
		return nil, errors.New("JOURNAL_RETENTION_GAP: missing required journal prefix at offset 1")
	}
	if uintOr(exitRecord["nextOffset"], 0) != lastOffset+1 {
		return nil, errors.New("JOURNAL_TAMPERED: exit nextOffset does not match journal end")
	}
	persistedOffset, hasAck := uintValue(taskHost["ackedOffset"])
	if !hasAck || persistedOffset > lastOffset {
		return nil, errors.New("JOURNAL_TAMPERED: persisted ackedOffset exceeds journal end")
	}

	exitReceivedSeq, ok := uintValue(exitRecord["receivedSequence"])
	if !ok {
		return nil, errors.New("TASK_HOST_EXIT_INVALID: receivedSequence missing")
	}
	var maxWriteSeq uint64
	for _, row := range rows {
		if row["kind"] == "write" {
			maxWriteSeq = max(maxWriteSeq, uintOr(field(row["frame"], "sequence"), 0))
		}
	}
	if maxWriteSeq != exitReceivedSeq || uintOr(taskHost["receivedSequence"], 0) > exitReceivedSeq {
		return nil, errors.New("JOURNAL_TAMPERED: write sequence mismatch with exit record")
	}
	if unconfirmed := obj(taskHost["unconfirmedWrite"]); unconfirmed != nil {
		if uintOr(unconfirmed["sequence"], 0) > exitReceivedSeq {
			return nil, errors.New("UNCONFIRMED_WRITE_PRESENT: write sequence was not confirmed in journal")
		}
	}

	turnID := text(task, "turnId")
	if turnID == "" {
		return nil, errors.New("TASK_TURN_MISSING: task has no turnId")
	}

	suppliedTargetReq := text(args, "targetRequestId")
	taskHostReq := text(taskHost, "requestId")
	targetRequestID := suppliedTargetReq
	if targetRequestID == "" {
		targetRequestID = taskHostReq
	} else if taskHostReq == "" || taskHostReq != suppliedTargetReq {
		return nil, errors.New("RECEIPT_IDENTITY_MISMATCH: targetRequestId does not match taskHost.requestId")
	}

	var receipt object
	var receiptPath string
	var expectedReceiptHash string
	if targetRequestID != "" {
		receiptPath, err = agentReceiptStore().path(targetRequestID)
		if err != nil {
			return nil, err
		}
		receiptBytes, err := os.ReadFile(receiptPath)
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("RECEIPT_NOT_FOUND")
		}
		if err != nil {
			return nil, err
		}
		expectedReceiptHash = hash(receiptBytes)
		if err := decodeObject(receiptBytes, &receipt); err != nil || receipt == nil {
			return nil, errors.New("INVALID_RECEIPT")
		}
		if !source.local {
			callerSource := text(origin, "sourceId")
			receiptSource := text(field(receipt, "origin"), "sourceId")
			if callerSource == "" || receiptSource == "" || callerSource != receiptSource {
				return nil, errors.New("RECEIPT_SOURCE_MISMATCH")
			}
		}
		op := text(receipt, "operation")
		if op != "agent_create" && op != "agent_send" {
			return nil, errors.New("RECEIPT_OPERATION_MISMATCH: only agent_create or agent_send receipts can be reconciled")
		}
		if receipt["requestId"] != targetRequestID || receipt["taskId"] != taskID || receipt["agent"] != agent || receipt["turnId"] != turnID {
			return nil, errors.New("RECEIPT_IDENTITY_MISMATCH: receipt does not match task/agent/turn")
		}
		switch text(receipt, "state") {
		case "unconfirmed", "reserved", "executing", "completed":
		default:
			return nil, errors.New("RECEIPT_STATE_CONFLICT: cannot reconcile receipt in state " + text(receipt, "state"))
		}
	}

	write, err := proveAgentPromptWrite(task, rows, exitReceivedSeq, receipt)
	if err != nil {
		return nil, err
	}
	resolvedPromptSeq, promptJournalOffset := write.sequence, write.journalOffset
	expectedSession, err := verifyAgentSessionBinding(agent, rows, promptJournalOffset, text(task, "sessionId"))
	if err != nil {
		return nil, err
	}
	if _, err := verifyAgentTurnProvenance(task, rows, write, persistedOffset); err != nil {
		return nil, err
	}

	key := turnKey{agent, taskID, turnID}
	auditTurn := turnTransition{key: key}
	auditTask := clone(task)
	auditTask["output"] = ""
	auditTask["outputTruncated"] = false
	auditTask["deniedActions"] = []any{}
	delete(auditTask, "_turnLifecycle")
	activePrompt := text(taskHost, "promptId")
	if activePrompt == "" {
		activePrompt = text(write.value, "id")
	}
	for _, row := range rows {
		off := uintOr(row["offset"], 0)
		if row["kind"] != "stdout" || agent != "antigravity" || off < promptJournalOffset {
			continue
		}
		frame, _ := decodeAgentStdout([]byte(text(row, "frame")))
		if frame == nil {
			continue
		}
		switch dispatchFirstString(frame["method"], frame["event"], frame["type"]) {
		case "step_update":
			step := obj(frame["step_update"])
			if step["step_type"] == "agent_response" {
				appendAgentOutputOn(auditTask, text(step, "text_delta"), false)
			}
		case "result":
			res := obj(frame["result"])
			if response := text(res, "response"); response != "" {
				appendAgentOutputOn(auditTask, response, true)
			}
			hasResp := strings.TrimSpace(text(res, "response")) != "" || strings.TrimSpace(text(auditTask, "output")) != ""
			ev := antigravityResultTurn(key, res, hasResp)
			if ev.terminal.outcome == 0 {
				return nil, errors.New("INVALID_TERMINAL_RECORD: malformed Antigravity result event")
			}
			auditTurn = auditTurn.advance(ev)
		}
	}

	simTask := clone(task)
	if persistedOffset <= promptJournalOffset {
		simTask["output"] = ""
		simTask["outputTruncated"] = false
	}
	simPending := map[string]object{}
	for _, item := range arr(task["pendingInteractions"]) {
		if row := obj(item); row != nil {
			simPending[wire(row["id"])] = row
		}
	}
	simActivePrompt := text(taskHost, "promptId")
	if simActivePrompt == "" && persistedOffset >= promptJournalOffset {
		simActivePrompt = text(write.value, "id")
	}
	for _, row := range rows {
		off := uintOr(row["offset"], 0)
		if off <= persistedOffset {
			continue
		}
		switch row["kind"] {
		case "stdout":
			frame, noise := decodeAgentStdout([]byte(text(row, "frame")))
			if frame != nil {
				consumeAgentStdoutFrame(agent, simTask, simPending, &simActivePrompt, nil, nil, false, frame)
			} else if len(noise) != 0 {
				simTask["stdoutDiagnostics"] = recordAgentStdoutDiagnostic(obj(simTask["stdoutDiagnostics"]), noise)
			}
		case "write":
			applyAgentWriteRow(simTask, simPending, &simActivePrompt, row)
		}
	}

	// Cross-check terminal consistency in simTask as well as full-turn auditTurn.
	simTurn := readAgentTurn(simTask)
	if len(simTurn.terminals) > 1 {
		if _, ok := simTurn.terminal(); !ok {
			return nil, errors.New("TERMINAL_CONFLICT: contradictory terminal records in task/journal")
		}
	}
	simTerm, simOK := simTurn.terminal()
	if !simOK || !agentTurnTerminal(simTask) {
		return nil, errors.New("TERMINAL_EVIDENCE_MISSING: journal replay did not reach terminal outcome")
	}
	if agent == "antigravity" {
		if len(auditTurn.terminals) > 1 {
			if _, ok := auditTurn.terminal(); !ok {
				return nil, errors.New("TERMINAL_CONFLICT: contradictory terminal records in journal")
			}
		}
		auditTerm, auditOK := auditTurn.terminal()
		if !auditOK {
			return nil, errors.New("TERMINAL_EVIDENCE_MISSING: no confirmed terminal result in journal")
		}
		if auditTerm.outcome != simTerm.outcome {
			return nil, errors.New("TERMINAL_CONFLICT: audit and replay terminal outcomes disagree")
		}
		if text(simTask, "sessionId") == "" && expectedSession != "" {
			simTask["sessionId"] = expectedSession
		}
	}

	simHost := dispatchSetSection(simTask, "taskHost")
	simHost["ackedOffset"] = lastOffset
	simHost["receivedSequence"] = exitReceivedSeq
	simHost["promptSequence"] = resolvedPromptSeq
	if text(simHost, "promptId") == "" && activePrompt != "" {
		simHost["promptId"] = activePrompt
	}
	if unconfirmed := obj(simHost["unconfirmedWrite"]); unconfirmed != nil && uintOr(unconfirmed["sequence"], 0) <= exitReceivedSeq {
		delete(simHost, "unconfirmedWrite")
	}
	simTask["exitCode"] = exitRecord["exitCode"]
	simTask["processState"] = "exited"
	simTask["pendingInteractions"] = []any{}
	delete(simTask, "consumerFault")
	delete(simTask, "reattachError")
	delete(simTask, "reattachTimedOutAt")
	simTask["updatedAt"] = now()

	taskCommitted := persistedOffset == lastOffset &&
		task["processState"] == "exited" &&
		agentTurnTerminal(task) &&
		text(task, "status") == text(simTask, "status") &&
		uintOr(taskHost["promptSequence"], 0) == resolvedPromptSeq &&
		wire(task["exitCode"]) == wire(exitRecord["exitCode"]) &&
		task["consumerFault"] == nil &&
		text(task, "reattachError") == ""
	receiptCommitted := receipt == nil || text(receipt, "state") == "completed"
	alreadyReconciled := taskCommitted && receiptCommitted
	partialCommit := taskCommitted && !receiptCommitted

	expectedTaskHash := hash(rawTaskBytes)
	expectedExitHash := hash(exitBytes)
	planSeed := object{
		"agent":               agent,
		"taskId":              taskID,
		"turnId":              turnID,
		"targetRequestId":     targetRequestID,
		"expectedTaskHash":    expectedTaskHash,
		"expectedReceiptHash": expectedReceiptHash,
		"expectedJournalHash": journalHash,
		"expectedHostHash":    expectedHostHash,
		"expectedExitHash":    expectedExitHash,
		"lastOffset":          lastOffset,
		"promptSequence":      resolvedPromptSeq,
		"targetStatus":        simTask["status"],
	}
	planHash := hash([]byte(wire(planSeed)))

	return &agentReconcileContext{
		agent:               agent,
		taskID:              taskID,
		turnID:              turnID,
		targetRequestID:     targetRequestID,
		taskPath:            taskPath,
		receiptPath:         receiptPath,
		journalPath:         journalPath,
		expectedTaskHash:    expectedTaskHash,
		expectedReceiptHash: expectedReceiptHash,
		expectedJournalHash: journalHash,
		expectedExitHash:    expectedExitHash,
		planHash:            planHash,
		firstOffset:         firstOffset,
		lastOffset:          lastOffset,
		persistedOffset:     persistedOffset,
		resolvedPromptSeq:   resolvedPromptSeq,
		promptJournalOffset: promptJournalOffset,
		writeProofSource:    write.source,
		exitCode:            exitRecord["exitCode"],
		hostPid:             hostPid,
		hostStart:           hostStart,
		agentPid:            agentPid,
		agentStart:          agentStart,
		staleProcessMapping: staleMapping,
		taskCommitted:       taskCommitted,
		receiptCommitted:    receiptCommitted,
		alreadyReconciled:   alreadyReconciled,
		partialCommit:       partialCommit,
		task:                task,
		projectedTask:       simTask,
		receipt:             receipt,
	}, nil
}

func agentReconcilePlanResponse(plan *agentReconcileContext) object {
	status := "ready"
	if plan.alreadyReconciled {
		status = "already-reconciled"
	}
	targetReceiptState := "completed"
	if plan.receipt == nil {
		targetReceiptState = ""
	}
	var currentReceiptState any
	if plan.receipt != nil {
		currentReceiptState = plan.receipt["state"]
	}
	return object{
		"agent":               plan.agent,
		"taskId":              plan.taskID,
		"turnId":              plan.turnID,
		"targetRequestId":     emptyNil(plan.targetRequestID),
		"status":              status,
		"applyRequired":       !plan.alreadyReconciled,
		"partialCommit":       plan.partialCommit,
		"planHash":            plan.planHash,
		"expectedTaskHash":    plan.expectedTaskHash,
		"expectedReceiptHash": emptyNil(plan.expectedReceiptHash),
		"expectedJournalHash": plan.expectedJournalHash,
		"expectedExitHash":    plan.expectedExitHash,
		"journal": object{
			"firstOffset":     plan.firstOffset,
			"lastOffset":      plan.lastOffset,
			"persistedOffset": plan.persistedOffset,
			"replayCount":     plan.lastOffset - plan.persistedOffset,
			"sha256":          plan.expectedJournalHash,
		},
		"process": object{
			"hostPid":             plan.hostPid,
			"hostStart":           plan.hostStart,
			"agentPid":            plan.agentPid,
			"agentStart":          plan.agentStart,
			"exitCode":            plan.exitCode,
			"staleProcessMapping": plan.staleProcessMapping,
		},
		"writeProof": object{
			"source":          plan.writeProofSource,
			"promptSequence":  plan.resolvedPromptSeq,
			"promptId":        field(plan.projectedTask["taskHost"], "promptId"),
			"promptResponded": field(plan.projectedTask["taskHost"], "promptResponded") == true,
		},
		"target": object{
			"status":               plan.projectedTask["status"],
			"state":                agentTurnObservation(plan.projectedTask)["state"],
			"exitCode":             plan.exitCode,
			"ackedOffset":          plan.lastOffset,
			"currentReceiptState":  currentReceiptState,
			"receiptState":         emptyNil(targetReceiptState),
			"responsePreview":      runeExcerpt(redactRecoveryText(text(plan.projectedTask, "output")), 240),
			"taskAlreadyCommitted": plan.taskCommitted,
		},
		"sideEffects": object{
			"outboundHistoricalToolResponses": false,
			"nativeHostWrites":                false,
			"cancellations":                   false,
			"modelInvocations":                false,
		},
	}
}

func extractDriverPromptWrite(agent string, val object) (string, bool) {
	if val == nil {
		return "", false
	}
	switch agent {
	case "antigravity":
		if text(val, "event") != "user" {
			return "", false
		}
		msg := obj(val["message"])
		if msg == nil {
			return "", false
		}
		content, ok := msg["content"].(string)
		return content, ok && content != ""
	case "pi":
		if text(val, "type") != "prompt" {
			return "", false
		}
		content, ok := val["message"].(string)
		return content, ok && content != ""
	default:
		if text(val, "method") != "session/prompt" {
			return "", false
		}
		items := arr(field(val["params"], "prompt"))
		if len(items) == 0 {
			return "", false
		}
		var parts strings.Builder
		for _, item := range items {
			block := obj(item)
			if block == nil || text(block, "type") != "text" {
				continue
			}
			part, ok := block["text"].(string)
			if ok {
				parts.WriteString(part)
			}
		}
		content := parts.String()
		return content, content != ""
	}
}

func readAgentHostRecord(task object) ([]byte, error) {
	taskHost := obj(task["taskHost"])
	journalPath := text(taskHost, "journalPath")
	if journalPath == "" || !belowPath(journalPath, taskHostInstances()) {
		return nil, errors.New("HOST_IDENTITY_MISMATCH: invalid journal path")
	}
	hostPid, agentPid := uintOr(taskHost["hostPid"], 0), uintOr(taskHost["agentPid"], 0)
	hostStart, agentStart := text(taskHost, "hostStart"), text(taskHost, "agentStart")
	if hostPid == 0 || hostStart == "" || agentPid == 0 || agentStart == "" {
		return nil, errors.New("HOST_IDENTITY_MISMATCH: incomplete host/agent process identity")
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(journalPath), "host.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("HOST_IDENTITY_MISMATCH: host.json is missing")
	}
	if err != nil {
		return nil, taskHostIO(err)
	}
	var record object
	if decodeObject(raw, &record) != nil || record == nil {
		return nil, errors.New("HOST_IDENTITY_MISMATCH: invalid host.json")
	}
	if record["taskId"] != task["taskId"] || record["agent"] != task["agent"] ||
		text(record, "processSession") == "" || record["processSession"] != task["processSession"] ||
		uintOr(record["hostPid"], 0) != hostPid || text(record, "hostStart") != hostStart ||
		uintOr(record["agentPid"], 0) != agentPid || text(record, "agentStart") != agentStart ||
		filepath.Clean(text(record, "journalPath")) != filepath.Clean(journalPath) ||
		(text(taskHost, "socket") != "" && text(record, "socket") != text(taskHost, "socket")) {
		return nil, errors.New("HOST_IDENTITY_MISMATCH: host.json identity differs from task")
	}
	return raw, nil
}

func verifyAgentExitRecord(task, exit object) error {
	if exit == nil {
		return errors.New("TASK_HOST_LOST: no exit record; reconcile the task before resuming")
	}
	taskHost := obj(task["taskHost"])
	differs := func(name string, expected any) bool {
		value := text(exit, name)
		return value != "" && value != expected
	}
	hostPid := uintOr(exit["hostPid"], 0)
	if uintOr(exit["agentPid"], 0) != uintOr(taskHost["agentPid"], 0) ||
		(hostPid != 0 && hostPid != uintOr(taskHost["hostPid"], 0)) ||
		differs("agentStart", taskHost["agentStart"]) || differs("hostStart", taskHost["hostStart"]) ||
		differs("taskId", task["taskId"]) || differs("processSession", task["processSession"]) {
		return errors.New("HOST_IDENTITY_MISMATCH: exit.json identity differs from task")
	}
	if exit["alive"] != false {
		return errors.New("LIVE_HOST_ACTIVE: exit record does not confirm exited state")
	}
	if detail := text(exit, "error"); detail != "" {
		return errors.New("TASK_HOST_DRAIN_ERROR: " + detail)
	}
	return nil
}

// Why: Recovery decisions fail closed, since a skipped or unreadable row could hide the write or terminal that decides them.
func readAgentProofJournal(path string, hostLive bool) ([]object, error) {
	if path == "" {
		return nil, errors.New("TASK_HOST_JOURNAL_INVALID: journal path is missing")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, taskHostIO(err)
	}
	if end := bytes.LastIndexByte(data, '\n') + 1; end != len(data) {
		if !hostLive {
			return nil, errors.New("TASK_HOST_JOURNAL_INVALID: truncated trailing journal entry")
		}
		data = data[:end]
	}
	rows := []object{}
	var offset, sequence uint64
	for line := range bytes.Lines(data) {
		row, err := parseTaskHostJournalRow(line)
		if err != nil {
			return nil, err
		}
		// Why: Live journals are compacted, so contiguity starts at the first retained offset and write sequence.
		next := uintOr(row["offset"], 0)
		if next == 0 || offset != 0 && next != offset+1 {
			return nil, errors.New("TASK_HOST_JOURNAL_GAP: non-contiguous journal offset")
		}
		offset = next
		if row["kind"] == "write" {
			written := uintOr(field(row["frame"], "sequence"), 0)
			if written == 0 || sequence != 0 && written != sequence+1 {
				return nil, errors.New("JOURNAL_TAMPERED: non-monotonic write sequence")
			}
			sequence = written
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, errors.New("TASK_HOST_JOURNAL_INVALID: empty journal")
	}
	return rows, nil
}

type agentPromptWrite struct {
	sequence      uint64
	journalOffset uint64
	value         object
	source        string
}

const compactedPromptSource = "compacted-checkpoint"

var agentPromptBindingFields = []string{"taskId", "turnId", "requestId", "processSession", "promptId", "hostPid", "hostStart", "agentPid", "agentStart"}

func agentPromptWriteBinding(task object) object {
	binding := selectFields(task["taskHost"], agentPromptBindingFields...)
	binding["taskId"], binding["turnId"], binding["processSession"] = task["taskId"], task["turnId"], task["processSession"]
	return binding
}

func agentPromptWriteBound(binding object) bool {
	for _, key := range []string{"taskId", "turnId", "requestId", "processSession", "hostStart", "agentStart"} {
		if text(binding, key) == "" {
			return false
		}
	}
	return uintOr(binding["hostPid"], 0) != 0 && uintOr(binding["agentPid"], 0) != 0
}

// Why: Only the checkpoint committed with the ack can stand in for a compacted write; receipts and host counters cannot.
func proveCompactedPromptWrite(task object, rows []object, promptSeq uint64, receipt object) (agentPromptWrite, error) {
	missing := func(reason string) (agentPromptWrite, error) {
		return agentPromptWrite{}, errors.New("MISSING_PROMPT_WRITE_PROOF: journal compaction removed the prompt write and " + reason)
	}
	taskHost := obj(task["taskHost"])
	proof := obj(taskHost["promptWriteProof"])
	if proof == nil {
		return missing("no acknowledged write checkpoint was saved; the turn stays held")
	}
	binding := agentPromptWriteBinding(task)
	if !agentPromptWriteBound(binding) || wire(selectFields(proof, agentPromptBindingFields...)) != wire(binding) {
		return missing("its checkpoint belongs to another task, turn, request or host")
	}
	offset := uintOr(proof["offset"], 0)
	if uintOr(proof["sequence"], 0) != promptSeq || offset == 0 || offset >= uintOr(rows[0]["offset"], 0) || offset > uintOr(taskHost["ackedOffset"], 0) {
		return missing("its checkpoint does not match the dropped write")
	}
	for _, row := range rows {
		if row["kind"] != "write" {
			continue
		}
		if isAgentPromptWriteFrame(field(row["frame"], "value")) {
			return missing("a different prompt write is retained")
		}
		if uintOr(field(row["frame"], "sequence"), 0) <= promptSeq {
			return agentPromptWrite{}, errors.New("JOURNAL_TAMPERED: retained write does not follow the compacted prompt write")
		}
	}
	// Why: Pi frames carry no session id, so it alone may lack one.
	session, saved := text(task, "sessionId"), text(proof, "sessionId")
	if saved != "" && saved != session || session == "" && task["agent"] != "pi" {
		return agentPromptWrite{}, errors.New("HOST_IDENTITY_MISMATCH: write checkpoint differs from session")
	}
	prompt, _ := field(receipt["arguments"], "prompt").(string)
	if receipt["requestId"] != binding["requestId"] || prompt == "" {
		return missing("the receipt prompt is required to check its checkpoint")
	}
	if hash([]byte(prompt)) != text(proof, "contentHash") {
		return agentPromptWrite{}, errors.New("PROMPT_CONTENT_MISMATCH: write checkpoint does not match receipt prompt")
	}
	return agentPromptWrite{sequence: promptSeq, journalOffset: offset, value: object{"id": proof["promptId"]}, source: compactedPromptSource}, nil
}

func proveAgentPromptWrite(task object, rows []object, received uint64, receipt object) (agentPromptWrite, error) {
	agent, taskHost := text(task, "agent"), obj(task["taskHost"])
	var writes []agentPromptWrite
	for _, row := range rows {
		if row["kind"] != "write" {
			continue
		}
		seq := uintOr(field(row["frame"], "sequence"), 0)
		value := obj(field(row["frame"], "value"))
		if _, ok := extractDriverPromptWrite(agent, value); ok && seq <= received {
			writes = append(writes, agentPromptWrite{sequence: seq, journalOffset: uintOr(row["offset"], 0), value: value})
		}
	}
	matchesReceipt := func(write agentPromptWrite) error {
		prompt, ok := field(receipt["arguments"], "prompt").(string)
		if !ok || prompt == "" {
			return errors.New("MISSING_PROMPT_WRITE_PROOF: receipt prompt is required")
		}
		if content, valid := extractDriverPromptWrite(agent, write.value); !valid || content != prompt {
			return errors.New("PROMPT_CONTENT_MISMATCH: journal write does not match receipt prompt")
		}
		return nil
	}

	promptSeq, ok := uintValue(taskHost["promptSequence"])
	if !ok || promptSeq == 0 {
		if agent != "antigravity" || receipt == nil || text(task, "processSession") == "" {
			return agentPromptWrite{}, errors.New("MISSING_PROMPT_WRITE_PROOF: promptSequence is required")
		}
		if len(writes) == 0 {
			return agentPromptWrite{}, errors.New("MISSING_PROMPT_WRITE_PROOF: no acknowledged user write in journal")
		}
		if len(writes) > 1 {
			return agentPromptWrite{}, errors.New("AMBIGUOUS_PROMPT_WRITE_PROOF: multiple user write candidates in journal")
		}
		write := writes[0]
		write.source = "legacy-agy-journal"
		return write, matchesReceipt(write)
	}

	if promptSeq > received {
		return agentPromptWrite{}, errors.New("MISSING_PROMPT_WRITE_PROOF: promptSequence exceeds receivedSequence")
	}
	var write agentPromptWrite
	matched := 0
	for _, candidate := range writes {
		if candidate.sequence == promptSeq {
			write = candidate
			matched++
		}
	}
	if len(writes) == 0 && uintOr(rows[0]["offset"], 0) > 1 {
		return proveCompactedPromptWrite(task, rows, promptSeq, receipt)
	}
	if matched != 1 {
		return agentPromptWrite{}, errors.New("MISSING_PROMPT_WRITE_PROOF: promptSequence not uniquely present in journal")
	}
	if id := text(write.value, "id"); agent != "antigravity" && id != "" && text(taskHost, "promptId") != "" && id != text(taskHost, "promptId") {
		return agentPromptWrite{}, errors.New("PROMPT_ID_MISMATCH: journal prompt id differs from taskHost.promptId")
	}
	if receipt != nil {
		if err := matchesReceipt(write); err != nil {
			return agentPromptWrite{}, err
		}
	}
	for _, candidate := range writes {
		if candidate.journalOffset > write.journalOffset {
			return agentPromptWrite{}, errors.New("MISSING_PROMPT_WRITE_PROOF: promptSequence belongs to an earlier turn before subsequent prompt writes")
		}
	}
	write.source = "taskHost"
	return write, nil
}

// Why: Frames naming another native session are foreign; frames without an id stay valid.
func verifyAgentSessionBinding(agent string, rows []object, writeOffset uint64, session string) (string, error) {
	var conflict error
	bind := func(value, source string) {
		if value == "" {
			return
		}
		if session != "" && value != session && conflict == nil {
			conflict = errors.New("HOST_IDENTITY_MISMATCH: " + source + " differs from session")
		}
		session = value
	}
	for _, row := range rows {
		var frame object
		if row["kind"] == "stdout" {
			frame, _ = decodeAgentStdout([]byte(text(row, "frame")))
		}
		switch agent {
		case "pi":
		case "antigravity":
			switch dispatchFirstString(frame["method"], frame["event"], frame["type"]) {
			case "init":
				bind(nonemptyTaskText(text(frame, "conversation_id"), text(field(frame, "init"), "conversation_id")), "init conversation_id")
			case "result":
				bind(text(field(frame, "result"), "conversation_id"), "result conversation_id")
			}
		default:
			if uintOr(row["offset"], 0) < writeOffset {
				continue
			}
			if row["kind"] == "write" {
				frame = obj(field(row["frame"], "value"))
			}
			if method := text(frame, "method"); strings.HasPrefix(method, "session/") {
				bind(text(field(frame, "params"), "sessionId"), method+" sessionId")
			}
		}
		if conflict != nil {
			return "", conflict
		}
	}
	return session, nil
}

// Why: Only the proven turn is replayed, so an earlier turn can never supply this terminal.
func verifyAgentTurnProvenance(task object, rows []object, write agentPromptWrite, acked uint64) (bool, error) {
	agent := text(task, "agent")
	turn := object{"agent": agent, "taskId": task["taskId"], "turnId": task["turnId"], "status": "running",
		"output": "", "deniedActions": []any{}, "toolErrors": []any{}}
	active := nonemptyTaskText(text(write.value, "id"), text(task["taskHost"], "promptId"))
	var settled uint64
	for _, row := range rows {
		offset := uintOr(row["offset"], 0)
		if offset <= write.journalOffset || row["kind"] != "stdout" {
			continue
		}
		frame, _ := decodeAgentStdout([]byte(text(row, "frame")))
		if consumeAgentStdoutFrame(agent, turn, nil, &active, nil, nil, false, frame) && settled == 0 {
			settled = offset
		}
	}
	// Why: A terminal already acknowledged must be the one this turn's lifecycle recorded, otherwise it is history.
	if settled != 0 && settled <= acked {
		bound, ok := restoreTurnTransition(task["_turnLifecycle"])
		if ok && bound.key == agentTurnKey(task) {
			_, ok = bound.terminal()
		} else {
			ok = false
		}
		if !ok {
			return false, errors.New("MISSING_PROMPT_WRITE_PROOF: promptSequence belongs to an earlier settled turn")
		}
	}
	if claimed, terminal := readAgentTurn(task).terminal(); terminal {
		proven, ok := readAgentTurn(turn).terminal()
		if !ok {
			return false, errors.New("TERMINAL_EVIDENCE_MISSING: journal does not confirm the recorded terminal")
		}
		if proven.outcome != claimed.outcome {
			return false, errors.New("TERMINAL_CONFLICT: journal and task terminal outcomes disagree")
		}
	}
	return settled != 0, nil
}

func proveHostedReceipt(task, receipt object, hostLive bool) error {
	if _, err := readAgentHostRecord(task); err != nil {
		return err
	}
	taskHost := obj(task["taskHost"])
	journalPath := text(taskHost, "journalPath")
	if !hostLive {
		exit, err := load(filepath.Join(filepath.Dir(journalPath), "exit.json"))
		if err != nil {
			return taskHostIO(err)
		}
		if err := verifyAgentExitRecord(task, obj(exit)); err != nil {
			return err
		}
	}
	rows, err := readAgentProofJournal(journalPath, hostLive)
	if err != nil {
		return err
	}
	write, err := proveAgentPromptWrite(task, rows, uintOr(taskHost["receivedSequence"], 0), receipt)
	if err != nil {
		return err
	}
	if _, err := verifyAgentSessionBinding(text(task, "agent"), rows, write.journalOffset, text(task, "sessionId")); err != nil {
		return err
	}
	acked := uintOr(taskHost["ackedOffset"], 0)
	if _, err := verifyAgentTurnProvenance(task, rows, write, acked); err != nil {
		return err
	}
	if agentTurnTerminal(task) {
		return nil
	}
	// Why: Pi acknowledges prompts before settling; only a live host can still deliver the outcome.
	if text(task, "agent") == "pi" && hostLive && task["processState"] != "exited" {
		id := text(write.value, "id")
		for _, row := range rows {
			if row["kind"] != "stdout" || uintOr(row["offset"], 0) <= write.journalOffset {
				continue
			}
			frame, _ := decodeAgentStdout([]byte(text(row, "frame")))
			if id != "" && text(frame, "id") == id && frame["type"] == "response" && frame["success"] == true {
				return nil
			}
		}
	}
	return errors.New("TERMINAL_EVIDENCE_MISSING: turn has no confirmed terminal or live acknowledgement")
}

func deriveHostedPromptID(agent string, host object) string {
	seq, ok := uintValue(host["promptSequence"])
	if !ok || seq == 0 {
		return ""
	}
	rows, err := readAgentProofJournal(text(host, "journalPath"), true)
	if err != nil {
		return ""
	}
	var foundID string
	matched := 0
	for _, row := range rows {
		if row["kind"] != "write" || uintOr(field(row["frame"], "sequence"), 0) != seq {
			continue
		}
		val := obj(field(row["frame"], "value"))
		if _, valid := extractDriverPromptWrite(agent, val); valid {
			foundID = text(val, "id")
			matched++
		}
	}
	if matched != 1 {
		return ""
	}
	return foundID
}
