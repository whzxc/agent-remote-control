//go:build arcfixture

package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/whzxc/agent-remote-control/internal/platform"
)

func runAgentJournalFixtureEntry(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, bool) {
	if os.Getenv("ARC_FIXTURE_HOSTED_AGENTS") == "1" {
		// Why: Set after all package init() hooks so control_native_fixture.go does not override hosted task-host testing.
		useFixtureAgentTransport = false
	}
	if os.Getenv("ARC_FIXTURE_SYNTHETIC_AGENT") == "1" {
		exe, _ := os.Executable()
		base := strings.ToLower(strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe)))
		if base == "agy" || base == "pi" || base == "opencode" {
			return runSyntheticFixtureAgent(base, args, stdin, stdout, stderr), true
		}
	}
	if len(args) > 0 && args[0] == "agent-journal-selftest" {
		return exitResult(stderr, runAgentJournalSelftest(ctx, args[1:], stdout)), true
	}
	if len(args) == 0 || args[0] != "task-host" {
		installFixturePersistFault()
	}
	return 0, false
}

type fixturePersistFaultConfig struct {
	File              string `json:"file"`
	Phase             string `json:"phase"`
	MinOffset         uint64 `json:"minOffset"`
	Offset            uint64 `json:"offset"`
	Count             *int   `json:"count"`
	Code              string `json:"code"`
	DelayMs           int    `json:"delayMs"`
	ReattachTimeoutMs int    `json:"reattachTimeoutMs"`
	Barrier           string `json:"barrier"`
}

func normFixturePath(p string) string {
	return strings.ToLower(filepath.ToSlash(filepath.Clean(p)))
}

func matchesFixtureFaultTarget(target, pattern string) bool {
	if pattern == "" {
		return true
	}
	return strings.Contains(normFixturePath(target), strings.ToLower(filepath.ToSlash(pattern)))
}

func installFixturePersistFault() {
	platform.ReplaceFileHook = nil
	fixturePersistenceHook = nil
	fixtureReattachTimeout = nil
	raw := strings.TrimSpace(os.Getenv("ARC_FIXTURE_PERSIST_FAULT"))
	if raw == "" {
		return
	}
	var cfg fixturePersistFaultConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return
	}
	if cfg.ReattachTimeoutMs > 0 {
		timeout := time.Duration(cfg.ReattachTimeoutMs) * time.Millisecond
		fixtureReattachTimeout = func(string) time.Duration {
			return timeout
		}
	}
	var mu sync.Mutex
	trackedOffsets := map[string]uint64{}
	consumeAttempt := func() bool {
		if cfg.Count == nil || *cfg.Count < 0 {
			return true
		}
		if *cfg.Count == 0 {
			return false
		}
		*cfg.Count--
		return true
	}

	platform.ReplaceFileHook = func(_, to string) error {
		if cfg.Phase != "replace" {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		if !matchesFixtureFaultTarget(to, cfg.File) {
			return nil
		}
		if cfg.MinOffset > 0 {
			cur, ok := trackedOffsets[normFixturePath(to)]
			if !ok || cur < cfg.MinOffset {
				return nil
			}
		}
		if cfg.Offset > 0 {
			cur, ok := trackedOffsets[normFixturePath(to)]
			if !ok || cur != cfg.Offset {
				return nil
			}
		}
		if !consumeAttempt() {
			return nil
		}
		return fixtureErrnoFromCode(cfg.Code)
	}

	fixturePersistenceHook = func(path, phase string, offset uint64) error {
		mu.Lock()
		if phase == "track-offset" {
			trackedOffsets[normFixturePath(path)] = offset
			mu.Unlock()
			return nil
		}
		if phase != cfg.Phase || !matchesFixtureFaultTarget(path, cfg.File) {
			mu.Unlock()
			return nil
		}
		if cfg.MinOffset > 0 && offset < cfg.MinOffset {
			mu.Unlock()
			return nil
		}
		if cfg.Offset > 0 && offset != cfg.Offset {
			mu.Unlock()
			return nil
		}
		if !consumeAttempt() {
			mu.Unlock()
			return nil
		}
		delayMs := cfg.DelayMs
		code := cfg.Code
		mu.Unlock()
		if cfg.Barrier != "" {
			return holdFixtureConsumerBarrier(cfg.Barrier, offset)
		}
		if delayMs > 0 {
			time.Sleep(time.Duration(delayMs) * time.Millisecond)
			if code == "" {
				return nil
			}
		}
		return fixtureErrnoFromCode(code)
	}
}

// Why: Open only once the consumer is parked on a lock behind this save, so the stale re-read is proven rather than timed.
func holdFixtureConsumerBarrier(prefix string, offset uint64) error {
	parked := ""
	for deadline := time.Now().Add(10 * time.Second); parked == "" && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		parked = fixtureParkedConsumer()
	}
	if err := publishFixtureFile(prefix+".held", wire(object{"offset": offset, "consumer": parked})); err != nil {
		return err
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if _, err := os.Stat(prefix + ".release"); err == nil {
			break
		}
	}
	// Why: The dump is taken after this save returns, to show where the released consumer ended up.
	time.AfterFunc(time.Second, func() { _ = publishFixtureFile(prefix+".stacks", fixtureStacks()) })
	return nil
}

func publishFixtureFile(path, data string) error {
	if err := os.WriteFile(path+".tmp", []byte(data), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func fixtureStacks() string {
	buffer := make([]byte, 1<<20)
	return string(buffer[:runtime.Stack(buffer, true)])
}

func fixtureParkedConsumer() string {
	for _, block := range strings.Split(fixtureStacks(), "\n\n") {
		header, _, _ := strings.Cut(block, "\n")
		_, callers, locking := strings.Cut(block, "sync.(*Mutex).Lock(")
		_, caller, found := strings.Cut(callers, "/internal/core.")
		if strings.Contains(header, "[sync.Mutex.Lock") && locking && found && strings.HasPrefix(caller, "(*nativeAgentProcess).runHosted(") {
			return block
		}
	}
	return ""
}

func syntheticScenario() object {
	path := os.Getenv("ARC_SYNTHETIC_AGENT_SCENARIO")
	if path == "" {
		return object{}
	}
	if strings.HasPrefix(strings.TrimSpace(path), "{") {
		var parsed object
		if decodeObject([]byte(path), &parsed) == nil && parsed != nil {
			return parsed
		}
	}
	value, err := load(path)
	if err != nil || obj(value) == nil {
		return object{}
	}
	return obj(value)
}

func runSyntheticFixtureAgent(kind string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	for _, arg := range args {
		switch arg {
		case "--version":
			_, _ = fmt.Fprintln(stdout, "1.0.0-synthetic")
			return 0
		case "--help":
			_, _ = fmt.Fprintln(stdout, "synthetic agent --input-format stream-json --output-format stream-json --conversation")
			return 0
		}
	}
	scenario := syntheticScenario()
	if perMode := obj(scenario[kind]); perMode != nil {
		scenario = perMode
	}
	input := bufio.NewReader(stdin)
	var outMu sync.Mutex
	emit := func(frame object) {
		outMu.Lock()
		defer outMu.Unlock()
		_ = outputLine(stdout, wire(frame))
	}
	mode := text(scenario, "outcome")
	if mode == "" {
		mode = "completed"
	}
	delayMs := int(uintOr(scenario["delayMs"], 0))
	convID := text(scenario, "conversationId")
	if convID == "" {
		convID = "11111111-1111-4111-8111-111111111111"
	}
	sessionID := text(scenario, "sessionId")
	if sessionID == "" {
		sessionID = "22222222-2222-4222-8222-222222222222"
	}
	var pendingPromptID any
	for {
		line, err := input.ReadBytes('\n')
		if err != nil && len(line) == 0 {
			if errors.Is(err, io.EOF) {
				return 0
			}
			_, _ = fmt.Fprintln(stderr, err.Error())
			return 1
		}
		var frame object
		if decodeObject(line, &frame) != nil || frame == nil {
			continue
		}
		if kind == "opencode" && pendingPromptID != nil && frame["id"] == "perm-1" {
			outcome := field(field(frame["result"], "outcome"), "outcome")
			if outcome == "cancelled" || field(field(frame["result"], "outcome"), "optionId") == "deny" {
				emit(object{"jsonrpc": "2.0", "id": pendingPromptID, "result": object{"stopReason": "cancelled"}})
			} else {
				emit(object{"jsonrpc": "2.0", "method": "session/update", "params": object{"sessionId": sessionID, "update": object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "SYNTHETIC_ACP_PERM_OK"}}}})
				emit(object{"jsonrpc": "2.0", "id": pendingPromptID, "result": object{"stopReason": "end_turn"}})
			}
			pendingPromptID = nil
			continue
		}
		if kind == "agy" && frame["event"] == "user" {
			emit(object{"event": "init", "conversation_id": convID, "init": object{"synthetic": true}})
			if delta := text(scenario, "delta"); delta != "" {
				emit(object{"event": "step_update", "step_update": object{"step_type": "agent_response", "step_index": 0, "state": "ACTIVE", "text_delta": delta}})
			}
			if delayMs > 0 {
				time.Sleep(time.Duration(delayMs) * time.Millisecond)
			}
			switch mode {
			case "failed":
				emit(object{"event": "result", "result": object{"status": "FAILED", "conversation_id": convID, "finished_reason": "error", "error": "SYNTHETIC_AGY_FAILED"}})
			case "cancelled":
				emit(object{"event": "result", "result": object{"status": "CANCELLED", "conversation_id": convID, "finished_reason": "interrupted"}})
			case "denied":
				emit(object{"event": "result", "result": object{"status": "SUCCESS", "conversation_id": convID, "response": "", "denied_actions": []any{object{"action": "run_command", "display_name": "Run"}}}})
			case "success-exit1":
				emit(object{"event": "result", "result": object{"status": "SUCCESS", "conversation_id": convID, "response": "SYNTHETIC_AGY_OK_EXIT1", "finished_reason": "stop"}})
				if waitMs := int(uintOr(scenario["exitDelayMs"], 20)); waitMs > 0 {
					time.Sleep(time.Duration(waitMs) * time.Millisecond)
				}
				return 1
			default:
				resp := text(scenario, "response")
				if resp == "" {
					resp = "SYNTHETIC_AGY_OK"
				}
				emit(object{"event": "result", "result": object{"status": "SUCCESS", "conversation_id": convID, "response": resp, "finished_reason": "stop"}})
			}
			continue
		}
		if kind == "pi" {
			switch frame["type"] {
			case "get_state":
				emit(object{"id": frame["id"], "type": "response", "command": "get_state", "success": true,
					"data": object{"model": object{"provider": "synthetic", "id": "synth-pi-1"}, "thinkingLevel": "medium", "sessionFile": filepath.Join(os.TempDir(), "synth-pi-session.jsonl")}})
			case "get_available_models":
				emit(object{"id": frame["id"], "type": "response", "command": "get_available_models", "success": true,
					"data": object{"models": []any{object{"provider": "synthetic", "id": "synth-pi-1", "name": "Synthetic Pi"}}}})
			case "get_available_thinking_levels":
				emit(object{"id": frame["id"], "type": "response", "command": "get_available_thinking_levels", "success": true,
					"data": object{"levels": []any{"low", "medium", "high"}}})
			case "set_model", "set_thinking_level":
				emit(object{"id": frame["id"], "type": "response", "command": frame["type"], "success": true, "data": object{}})
			case "prompt":
				emit(object{"id": frame["id"], "type": "response", "command": "prompt", "success": true, "data": object{}})
				emit(object{"type": "message_update", "assistantMessageEvent": object{"type": "text_delta", "delta": "SYNTHETIC_PI_OK"}})
				if delayMs > 0 {
					time.Sleep(time.Duration(delayMs) * time.Millisecond)
				}
				stopReason := "stop"
				var errMsg any
				switch mode {
				case "failed":
					stopReason = "error"
					errMsg = "SYNTHETIC_PI_FAILED"
				case "cancelled":
					stopReason = "aborted"
				}
				emit(object{"type": "message_end", "message": object{"role": "assistant", "provider": "synthetic", "model": "synth-pi-1", "stopReason": stopReason, "errorMessage": errMsg}})
				emit(object{"type": "agent_settled"})
			case "abort":
				emit(object{"id": frame["id"], "type": "response", "command": "abort", "success": true, "data": object{}})
				emit(object{"type": "message_end", "message": object{"role": "assistant", "provider": "synthetic", "model": "synth-pi-1", "stopReason": "aborted"}})
				emit(object{"type": "agent_settled"})
			}
			continue
		}
		if kind == "opencode" {
			method := text(frame, "method")
			switch method {
			case "initialize":
				emit(object{"jsonrpc": "2.0", "id": frame["id"], "result": object{"protocolVersion": 1, "agentCapabilities": object{"loadSession": true}}})
			case "session/new", "session/load":
				emit(object{"jsonrpc": "2.0", "id": frame["id"], "result": object{"sessionId": sessionID, "models": object{"currentModelId": "synth-acp-1", "availableModels": []any{object{"modelId": "synth-acp-1", "name": "Synthetic ACP"}}}}})
			case "session/prompt":
				if scenario["permission"] == true {
					pendingPromptID = frame["id"]
					emit(object{"jsonrpc": "2.0", "id": "perm-1", "method": "session/request_permission", "params": object{"sessionId": sessionID, "options": []any{object{"optionId": "allow", "kind": "allow_once", "name": "Allow"}, object{"optionId": "deny", "kind": "reject_once", "name": "Deny"}}}})
					continue
				}
				emit(object{"jsonrpc": "2.0", "method": "session/update", "params": object{"sessionId": sessionID, "update": object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "SYNTHETIC_ACP_OK"}}}})
				if delayMs > 0 {
					time.Sleep(time.Duration(delayMs) * time.Millisecond)
				}
				switch mode {
				case "failed":
					emit(object{"jsonrpc": "2.0", "id": frame["id"], "error": object{"code": -32000, "message": "SYNTHETIC_ACP_FAILED"}})
				case "cancelled":
					emit(object{"jsonrpc": "2.0", "id": frame["id"], "result": object{"stopReason": "cancelled"}})
				default:
					emit(object{"jsonrpc": "2.0", "id": frame["id"], "result": object{"stopReason": "end_turn"}})
				}
			case "session/cancel":
				// Handled cleanly if cancelling.
			}
		}
	}
}

func runAgentJournalSelftest(_ context.Context, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("selftest subcommand required")
	}
	switch args[0] {
	case "windows-replace":
		return selftestWindowsReplace(stdout)
	case "lock-order":
		return selftestLockOrder(stdout)
	default:
		return fmt.Errorf("unknown selftest subcommand: %s", args[0])
	}
}

func selftestWindowsReplace(stdout io.Writer) error {
	dir, err := os.MkdirTemp("", "arc-win-replace-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	target := filepath.Join(dir, "state.json")
	if err := os.WriteFile(target, []byte(`{"seq":1}`), 0o600); err != nil {
		return err
	}
	// Case 1: transient sharing violation released after 120ms.
	releaseDone := make(chan error, 1)
	if err := holdWindowsExclusiveDeleteLock(target, 120*time.Millisecond, releaseDone); err != nil {
		return err
	}
	stage1 := filepath.Join(dir, "state.1.tmp")
	if err := os.WriteFile(stage1, []byte(`{"seq":2}`), 0o600); err != nil {
		return err
	}
	transientErr := platform.ReplaceFile(stage1, target)
	if lockErr := <-releaseDone; lockErr != nil {
		return lockErr
	}
	transientBytes, _ := os.ReadFile(target)

	// Case 2: persistent denial (>1s) must fail cleanly without corrupting or deleting target.
	persistDone := make(chan error, 1)
	if err := holdWindowsExclusiveDeleteLock(target, 1200*time.Millisecond, persistDone); err != nil {
		return err
	}
	stage2 := filepath.Join(dir, "state.2.tmp")
	if err := os.WriteFile(stage2, []byte(`{"seq":3}`), 0o600); err != nil {
		return err
	}
	persistErr := platform.ReplaceFile(stage2, target)
	if lockErr := <-persistDone; lockErr != nil {
		return lockErr
	}
	persistBytes, readPersistErr := os.ReadFile(target)
	_ = os.Remove(stage1)
	_ = os.Remove(stage2)

	res := object{
		"transientErr":    errString(transientErr),
		"transientValue":  string(transientBytes),
		"persistErr":      errString(persistErr),
		"persistTargetOk": readPersistErr == nil && len(persistBytes) > 0,
		"persistValue":    string(persistBytes),
	}
	return outputLine(stdout, wire(res))
}

func errString(err error) any {
	if err == nil {
		return nil
	}
	return err.Error()
}

// Why: Count only competitors actually parked on a mutex so the barrier opens on a proven state, not on elapsed time.
func fixtureParkedSelftestGoroutines() int {
	buffer := make([]byte, 1<<20)
	count := 0
	for _, block := range strings.Split(string(buffer[:runtime.Stack(buffer, true)]), "\n\n") {
		header, _, _ := strings.Cut(block, "\n")
		if strings.Contains(header, "[sync.Mutex.Lock") && strings.Contains(block, "core.selftestLockOrder") {
			count++
		}
	}
	return count
}

func selftestLockOrder(stdout io.Writer) error {
	dir, err := os.MkdirTemp("", "arc-lock-order-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	prevStateDir, hadStateDir := os.LookupEnv("ARC_STATE_DIR")
	_ = os.Setenv("ARC_STATE_DIR", dir)
	defer func() {
		if hadStateDir {
			_ = os.Setenv("ARC_STATE_DIR", prevStateDir)
		} else {
			_ = os.Unsetenv("ARC_STATE_DIR")
		}
	}()

	prevHook := platform.ReplaceFileHook
	defer func() { platform.ReplaceFileHook = prevHook }()

	newProcess := func(taskID string) (*nativeAgentProcess, string, error) {
		p := newNativeAgentProcess(antigravityDriver, object{
			"agent":               "antigravity",
			"taskId":              taskID,
			"turnId":              "turn-1",
			"status":              "running",
			"cwd":                 dir,
			"pendingInteractions": []any{},
			"taskHost":            object{"ackedOffset": uint64(1)},
		})
		path, err := nativeAgentTaskPath(taskID)
		return p, filepath.Clean(path), err
	}
	p, taskPath, err := newProcess("11111111-1111-4111-8111-111111111111")
	if err != nil {
		return err
	}
	p.stagedTask = clone(p.task)
	p.stagedTask["output"] = "staged-v1"
	p.stagedPending = map[string]object{}
	p.appliedOffset = 2

	var activeReplaces atomic.Int32
	var maxConcurrentReplaces atomic.Int32
	var totalReplaces atomic.Int32
	var barrierHeldPersistMu, barrierMuFree, failNext atomic.Bool
	enteredFirst := make(chan struct{})
	releaseFirst := make(chan struct{})
	var once sync.Once

	platform.ReplaceFileHook = func(_, to string) error {
		if filepath.Clean(to) != taskPath {
			return nil
		}
		if failNext.Load() {
			return errors.New("PERSIST_DENIED_TEST")
		}
		cur := activeReplaces.Add(1)
		for {
			prev := maxConcurrentReplaces.Load()
			if cur <= prev || maxConcurrentReplaces.CompareAndSwap(prev, cur) {
				break
			}
		}
		totalReplaces.Add(1)
		once.Do(func() {
			if p.persistMu.TryLock() {
				p.persistMu.Unlock()
			} else {
				barrierHeldPersistMu.Store(true)
			}
			if p.mu.TryLock() {
				barrierMuFree.Store(true)
				p.mu.Unlock()
			}
			close(enteredFirst)
			<-releaseFirst
		})
		activeReplaces.Add(-1)
		return nil
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	wg.Go(p.flushStreamCheckpoint)
	select {
	case <-enteredFirst:
	case <-time.After(5 * time.Second):
		return errors.New("LOCK_ORDER_BARRIER_NOT_ENTERED")
	}

	snapshotStart := time.Now()
	for range 10 {
		_ = p.snapshot()
		_ = p.signal()
	}
	snapshotElapsedMs := time.Since(snapshotStart).Milliseconds()

	wg.Go(func() {
		if err := p.checkpointWithHook(func(c object) {
			c["turnId"] = "turn-new"
			c["status"] = "running"
			dispatchSetSection(c, "taskHost")["promptId"] = "p-new"
			delete(dispatchSetSection(c, "taskHost"), "promptSequence")
		}, nil); err != nil {
			errs <- fmt.Errorf("checkpointWithHook: %w", err)
		}
	})
	wg.Go(func() {
		if err := p.checkpointInteractionResolution(func(c object, pending map[string]object) {
			c["interactionChecked"] = true
		}, nil); err != nil {
			errs <- fmt.Errorf("checkpointInteraction: %w", err)
		}
	})
	wg.Go(func() {
		p.persistMu.Lock()
		defer p.persistMu.Unlock()
		frame := object{"event": "step_update", "step_update": object{"step_type": "tool_call", "state": "DONE"}}
		if err := p.checkpointStdoutWithPersistLock(frame, nil); err != nil {
			errs <- fmt.Errorf("checkpointStdout: %w", err)
		}
	})

	competitorsParked := 0
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && totalReplaces.Load() == 1; time.Sleep(time.Millisecond) {
		if competitorsParked = fixtureParkedSelftestGoroutines(); competitorsParked == 3 {
			break
		}
	}
	replacesDuringBlock := totalReplaces.Load()
	close(releaseFirst)

	doneCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneCh)
	}()
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		return errors.New("LOCK_ORDER_DEADLOCK_OR_TIMEOUT")
	}
	close(errs)
	for err := range errs {
		return err
	}

	finalSnap := p.snapshot()
	// Scenario B: write failure preserves pending projection and durableOffset.
	p.mu.Lock()
	p.pending["int-1"] = object{"id": "int-1", "turnId": "turn-new"}
	p.mu.Unlock()
	failNext.Store(true)
	errFail := p.checkpointInteractionResolution(func(c object, pending map[string]object) {
		delete(pending, "int-1")
	}, nil)
	p.mu.Lock()
	_, pendingPreserved := p.pending["int-1"]
	durableAfterFail := p.durableOffset
	p.mu.Unlock()

	diskTask, err := load(taskPath)
	if err != nil {
		return err
	}
	diskAck := uintOr(field(field(diskTask, "taskHost"), "ackedOffset"), 0)
	memoryAck := uintOr(field(finalSnap["taskHost"], "ackedOffset"), 0)

	q, latePath, err := newProcess("22222222-2222-4222-8222-222222222222")
	if err != nil {
		return err
	}
	var lateWrites atomic.Int32
	platform.ReplaceFileHook = func(_, to string) error {
		if filepath.Clean(to) == latePath && lateWrites.Add(1) == 1 {
			time.Sleep(agentCheckpointDelay + 300*time.Millisecond)
		}
		return nil
	}
	delta := object{"event": "step_update", "step_update": object{"step_type": "agent_response", "state": "ACTIVE", "text_delta": "late"}}
	q.persistMu.Lock()
	err = q.checkpointStdoutWithPersistLock(delta, nil)
	q.persistMu.Unlock()
	if err != nil {
		return err
	}
	q.exited(nil)
	q.mu.Lock()
	timerClearedByExit := q.streamCheckpoint == nil
	q.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	lateReplaces := lateWrites.Load() - 1

	passed := maxConcurrentReplaces.Load() == 1 &&
		replacesDuringBlock == 1 &&
		barrierHeldPersistMu.Load() &&
		barrierMuFree.Load() &&
		competitorsParked == 3 &&
		totalReplaces.Load() == 4 &&
		snapshotElapsedMs < 150 &&
		finalSnap["turnId"] == "turn-new" &&
		finalSnap["output"] == "staged-v1" &&
		field(diskTask, "turnId") == "turn-new" &&
		field(diskTask, "output") == "staged-v1" &&
		diskAck == 2 &&
		memoryAck == 2 &&
		errFail != nil &&
		pendingPreserved &&
		durableAfterFail == 2

	return outputLine(stdout, wire(object{
		"passed":                passed,
		"barrierHeldPersistMu":  barrierHeldPersistMu.Load(),
		"barrierMuFree":         barrierMuFree.Load(),
		"competitorsParked":     competitorsParked,
		"maxConcurrentReplaces": maxConcurrentReplaces.Load(),
		"replacesDuringBlock":   replacesDuringBlock,
		"totalReplaces":         totalReplaces.Load(),
		"snapshotElapsedMs":     snapshotElapsedMs,
		"finalTurnId":           finalSnap["turnId"],
		"diskTurnId":            field(diskTask, "turnId"),
		"diskAck":               diskAck,
		"memoryAck":             memoryAck,
		"pendingPreserved":      pendingPreserved,
		"durableAfterFail":      durableAfterFail,
		"timerClearedByExit":    timerClearedByExit,
		"lateTimerReplaces":     lateReplaces,
	}))
}
