package core

import (
	"bytes"
	"context"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/whzxc/agent-remote-control/internal/platform"
)

const codexStallMs int64 = 3 * 60 * 1000
const codexProgressHistoryBytes int64 = 1 << 20
const codexProgressHistoryCacheMax = 256

type codexToolActivity struct {
	at      int64
	running bool
}

type codexProgressActivity struct {
	started, observed, itemAt, tokenAt int64
	signal                             string
	tools                              map[string]codexToolActivity
	items                              map[string]string
	usage                              any
	unchanged                          uint64
	ended                              bool
}

func codexActivityTimestamp(value any) int64 {
	if at, err := time.Parse(time.RFC3339Nano, str(value)); err == nil {
		return at.UnixMilli()
	}
	n, err := strconv.ParseInt(wire(value), 10, 64)
	if err != nil {
		return 0
	}
	if n > -1_000_000_000_000 && n < 1_000_000_000_000 {
		n *= 1000
	}
	return n
}

func codexActivityDate(at int64) any {
	if at == 0 {
		return nil
	}
	return time.UnixMilli(at).UTC().Format("2006-01-02T15:04:05.999Z07:00")
}

func codexProgressTool(kind string) bool {
	return slices.Contains([]string{"commandExecution", "mcpToolCall", "dynamicToolCall", "collabAgentToolCall", "fileChange",
		"function_call", "custom_tool_call", "local_shell_call", "web_search_call", "tool_search_call"}, kind)
}

func (a *codexProgressActivity) touch(at int64, signal string) {
	if a.started == 0 {
		a.started = at
	}
	if at >= a.observed {
		a.observed, a.signal = at, signal
	}
}

func (a *codexProgressActivity) tokens(usage any, at int64) {
	if obj(usage) == nil {
		return
	}
	if a.usage != nil {
		if wire(a.usage) != wire(usage) {
			a.touch(at, "token-count-change")
			a.unchanged = 0
		} else {
			a.unchanged++
		}
	}
	a.usage, a.tokenAt = usage, at
}

func (a *codexProgressActivity) tool(id string, at int64, running bool) {
	if a.tools == nil {
		a.tools = map[string]codexToolActivity{}
	}
	a.tools[id] = codexToolActivity{at, running}
}

func (a *codexProgressActivity) item(item any, at int64, completed bool) {
	id := str(dispatchFirstString(field(item, "call_id"), field(item, "id")))
	kind := text(item, "type")
	digest := hash([]byte(wire(item)))
	if a.items == nil {
		a.items = map[string]string{}
	}
	if a.items[id] != digest {
		a.touch(at, "response-item")
		a.itemAt = at
		a.items[id] = digest
	}
	if id != "" && codexProgressTool(kind) {
		a.tool(id, at, !completed)
	}
	if slices.Contains([]string{"function_call_output", "custom_tool_call_output", "tool_search_output"}, kind) {
		a.tool(id, at, false)
	}
}

func (a *codexProgressActivity) merge(other codexProgressActivity) {
	a.ended = a.ended || other.ended
	if other.tokenAt > a.tokenAt {
		a.usage, a.unchanged, a.tokenAt = other.usage, other.unchanged, other.tokenAt
	}
	if other.started != 0 && (a.started == 0 || other.started < a.started) {
		a.started = other.started
	}
	if other.observed != 0 {
		a.touch(other.observed, other.signal)
	}
	a.itemAt = max(a.itemAt, other.itemAt)
	for id, status := range other.tools {
		if previous, ok := a.tools[id]; !ok || status.at >= previous.at {
			a.tool(id, status.at, status.running)
		}
	}
}

func (a codexProgressActivity) diagnostic(thread, turn string, at int64) object {
	if a.observed == 0 || a.ended || at-a.observed < codexStallMs {
		return nil
	}
	for _, tool := range a.tools {
		if tool.running {
			return nil
		}
	}
	return object{"progressStalled": true, "reason": "native-progress-stalled",
		"evidence": object{"thresholdMs": codexStallMs, "startedAt": codexActivityDate(a.started), "lastActivityAt": codexActivityDate(a.observed),
			"lastActivitySignal": a.signal, "lastItemAt": codexActivityDate(a.itemAt), "unchangedTokenCounts": a.unchanged,
			"lastTokenCountAt": codexActivityDate(a.tokenAt), "nativeTokenUsage": a.usage},
		"next": object{"via": "act", "op": "codex_interrupt", "args": object{"threadId": thread, "turnId": turn},
			"hint": "Interrupt this stalled turn. Confirm interruption with codex_read, then redispatch the authorized work with codex_send and a new requestId."}}
}

type codexProgressHistoryState struct {
	stamp      *fileStamp
	offset     int64
	current    string
	transcript taskCodexTranscript
	usage      any
	activity   codexProgressActivity
	usedAt     int64
}

var codexProgressHistoryCache struct {
	sync.Mutex
	entries map[[2]string]*codexProgressHistoryState
}

func cloneCodexProgressActivity(a codexProgressActivity) codexProgressActivity {
	copied := a
	if a.tools != nil {
		copied.tools = maps.Clone(a.tools)
	}
	if a.items != nil {
		copied.items = maps.Clone(a.items)
	}
	return copied
}

func cloneCodexProgressHistoryState(s *codexProgressHistoryState) codexProgressHistoryState {
	copied := *s
	copied.activity = cloneCodexProgressActivity(s.activity)
	return copied
}

func (s *codexProgressHistoryState) consumeLine(line []byte, selected string) {
	line = bytes.TrimSuffix(line, []byte{'\r'})
	if len(line) == 0 {
		return
	}
	var row object
	if decodeObject(line, &row) != nil || !s.transcript.include(row) {
		return
	}
	at := codexActivityTimestamp(row["timestamp"])
	if at == 0 {
		return
	}
	p := row["payload"]
	kind := text(p, "type")
	if row["type"] == "turn_context" || row["type"] == "event_msg" && kind == "task_started" {
		if turn, ok := field(p, "turn_id").(string); ok {
			s.current = turn
			if s.current == selected && s.activity.started == 0 {
				s.activity.usage = s.usage
				s.activity.touch(at, "turn-start")
			} else if s.current != selected && s.activity.started != 0 {
				s.activity.ended = true
			}
		}
	}
	if s.current == selected {
		switch row["type"] {
		case "response_item":
			s.activity.touch(at, "response-item")
			s.activity.item(p, at, slices.Contains([]string{"completed", "failed", "cancelled"}, text(p, "status")))
		case "event_msg":
			switch kind {
			case "task_complete", "turn_aborted":
				s.activity.ended = true
			case "agent_message", "agent_reasoning":
				s.activity.touch(at, "response-item")
			case "token_count":
				s.activity.tokens(field(field(p, "info"), "total_token_usage"), at)
			}
		}
	}
	if row["type"] == "event_msg" && kind == "token_count" {
		s.usage = field(field(p, "info"), "total_token_usage")
	}
}

func (s *codexProgressHistoryState) consumeLines(data []byte, selected string) {
	for len(data) > 0 {
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			s.consumeLine(data, selected)
			return
		}
		s.consumeLine(data[:idx], selected)
		data = data[idx+1:]
	}
}

func codexProgressHistory(history, selected string) codexProgressActivity {
	var state codexProgressHistoryState
	state.consumeLines([]byte(history), selected)
	return state.activity
}

func readCodexProgressHistory(ctx context.Context, home string, thread object, selected string) codexProgressActivity {
	path := text(thread, "path")
	if path == "" || selected == "" {
		return codexProgressActivity{}
	}
	file, err := openNativeHistory(home, thread)
	if err != nil {
		return codexProgressActivity{}
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return codexProgressActivity{}
	}
	identity, birth := platform.FileIdentity(path, info)
	stamp := &fileStamp{stampTime(info.ModTime()), stampTime(birth), uint64(info.Size()), identity}
	key := [2]string{path, selected}
	cost := currentRuntimeCost(ctx)
	nowNs := time.Now().UnixNano()

	codexProgressHistoryCache.Lock()
	cached := codexProgressHistoryCache.entries[key]
	if cached != nil && stampSame(stamp, cached.stamp) {
		cached.usedAt = nowNs
		activity := cloneCodexProgressActivity(cached.activity)
		codexProgressHistoryCache.Unlock()
		if cost != nil {
			cost.hits.Add(1)
		}
		return activity
	}
	var base codexProgressHistoryState
	incremental := false
	if cached != nil && stamp.appendsTo(cached.stamp) && cached.offset <= info.Size() && info.Size()-cached.offset <= codexProgressHistoryBytes {
		base = cloneCodexProgressHistoryState(cached)
		incremental = true
	}
	codexProgressHistoryCache.Unlock()

	var start int64
	if incremental {
		start = base.offset
	} else {
		start = max(int64(0), info.Size()-codexProgressHistoryBytes)
		base = codexProgressHistoryState{offset: start}
	}
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return codexProgressActivity{}
	}
	limit := codexProgressHistoryBytes
	if incremental {
		limit = info.Size() - start
	}
	data, err := io.ReadAll(io.LimitReader(file, limit))
	if err != nil {
		return codexProgressActivity{}
	}
	if cost != nil {
		cost.read.Add(uint64(len(data)))
		if incremental {
			cost.hits.Add(1)
		} else {
			cost.misses.Add(1)
		}
	}
	chunk := data
	if !incremental && start > 0 {
		firstNL := bytes.IndexByte(chunk, '\n')
		if firstNL < 0 {
			base.offset = start + int64(len(chunk))
			chunk = nil
		} else {
			base.offset = start + int64(firstNL+1)
			chunk = chunk[firstNL+1:]
		}
	}
	var trailing []byte
	if lastNL := bytes.LastIndexByte(chunk, '\n'); lastNL >= 0 {
		base.consumeLines(chunk[:lastNL+1], selected)
		base.offset += int64(lastNL + 1)
		trailing = chunk[lastNL+1:]
	} else {
		trailing = chunk
	}
	base.stamp = stamp
	base.usedAt = nowNs

	result := cloneCodexProgressActivity(base.activity)
	if len(trailing) > 0 {
		preview := cloneCodexProgressHistoryState(&base)
		preview.consumeLine(trailing, selected)
		result = preview.activity
	}

	codexProgressHistoryCache.Lock()
	if codexProgressHistoryCache.entries == nil {
		codexProgressHistoryCache.entries = map[[2]string]*codexProgressHistoryState{}
	}
	existing := codexProgressHistoryCache.entries[key]
	if existing == nil || existing.stamp == nil || stamp.Length >= existing.stamp.Length {
		stored := base
		codexProgressHistoryCache.entries[key] = &stored
		if len(codexProgressHistoryCache.entries) > codexProgressHistoryCacheMax {
			var oldest [2]string
			var oldestAt int64
			for candidate, item := range codexProgressHistoryCache.entries {
				if oldestAt == 0 || item.usedAt < oldestAt {
					oldest, oldestAt = candidate, item.usedAt
				}
			}
			delete(codexProgressHistoryCache.entries, oldest)
		}
	}
	codexProgressHistoryCache.Unlock()
	return result
}

type codexProgressStates map[[2]string]codexProgressActivity

func (states codexProgressStates) store(key [2]string, activity codexProgressActivity) {
	states[key] = activity
	if len(states) > 2000 {
		oldest := key
		for candidate, state := range states {
			if state.observed < states[oldest].observed {
				oldest = candidate
			}
		}
		delete(states, oldest)
	}
}

func (states codexProgressStates) snapshot(metadata object, at int64) {
	for _, turn := range arr(metadata["turns"]) {
		key := [2]string{text(metadata, "id"), text(turn, "id")}
		if key[0] == "" || key[1] == "" {
			continue
		}
		a := states[key]
		if a.started == 0 {
			a.started = codexActivityTimestamp(field(turn, "startedAt"))
		}
		a.ended = a.ended || slices.Contains([]string{"completed", "failed", "interrupted", "cancelled"}, text(turn, "status"))
		for _, item := range arr(field(turn, "items")) {
			a.item(item, at, slices.Contains([]string{"completed", "failed", "cancelled"}, text(item, "status")))
		}
		states.store(key, a)
	}
}

func (states codexProgressStates) event(method string, params any, at int64) {
	if method == "desktop/thread-stream-state-changed" {
		if turns, err := nativeDesktopTurns(obj(field(field(params, "change"), "conversationState"))); err == nil {
			states.snapshot(object{"id": field(params, "conversationId"), "turns": turns}, at)
		}
		return
	}
	key := [2]string{text(params, "threadId"), str(dispatchFirstString(field(params, "turnId"), field(field(params, "turn"), "id")))}
	if key[0] == "" || key[1] == "" {
		return
	}
	a := states[key]
	switch {
	case method == "turn/started":
		if a.started == 0 || at < a.started {
			a.started = at
		}
		a.touch(at, "turn-start")
	case method == "turn/completed":
		a.ended = true
	case method == "item/started" || method == "item/completed":
		a.touch(at, "response-item")
		a.item(field(params, "item"), at, method == "item/completed")
	case method == "thread/tokenUsage/updated":
		a.tokens(field(field(params, "tokenUsage"), "total"), at)
	case strings.HasPrefix(method, "item/") && strings.Contains(strings.ToLower(method), "delta") && text(params, "delta") != "":
		a.touch(at, "streaming-delta")
	default:
		return
	}
	states.store(key, a)
}

func applyCodexProgress(ctx context.Context, events *nativeEvents, result, thread object) {
	if result["state"] != "running" || result["progressStalled"] != nil {
		return
	}
	result["progressStalled"] = false
	selected, id := text(result, "turnId"), text(thread, "id")
	at := time.Now().UnixMilli()
	activity := codexProgressActivity{}
	_, home, err := codexInputs()
	if err == nil {
		activity = readCodexProgressHistory(ctx, home, thread, selected)
	}
	events.Lock()
	if events.codexProgress == nil {
		events.codexProgress = codexProgressStates{}
	}
	events.codexProgress.snapshot(thread, at)
	activity.merge(events.codexProgress[[2]string{id, selected}])
	events.Unlock()

	if native := find(arr(thread["turns"]), "id", selected); native != nil {
		if !activity.ended && activity.observed == 0 {
			if started := codexActivityTimestamp(field(native, "startedAt")); started != 0 {
				activity.touch(started, "turn-start")
			}
		}
		for _, item := range arr(field(native, "items")) {
			if !codexProgressTool(text(item, "type")) {
				continue
			}
			id := text(item, "id")
			switch text(item, "status") {
			case "inProgress", "running":
				if tool, ok := activity.tools[id]; !ok || tool.running {
					activity.tool(id, 0, true)
				}
			case "completed", "failed", "cancelled":
				activity.tool(id, 0, false)
			}
		}
	}
	projectCodexProgress(result, activity.diagnostic(id, selected, at))
}

func projectCodexProgress(result, diagnostic object) {
	if diagnostic["progressStalled"] == true {
		result["progressStalled"] = true
		maps.Copy(dispatchSetSection(result, "progress"), diagnostic)
		result["reason"], result["next"] = diagnostic["reason"], diagnostic["next"]
	}
}

func projectCodexReceiptProgress(ctx context.Context, service *service, receipt object) {
	if op := text(receipt, "operation"); (op != "create" && op != "send") ||
		uintOr(receipt["phaseAgeMs"], 0) < uint64(codexStallMs) {
		return
	}
	thread := str(dispatchFirstString(receipt["threadId"], field(receipt["result"], "threadId")))
	turn := str(dispatchFirstString(receipt["turnId"], field(receipt["result"], "turnId")))
	if thread == "" || turn == "" {
		return
	}
	read, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	metadata, err := requestCodexNative(read, service, "thread/read", object{"threadId": thread, "includeTurns": true}, 2*time.Second)
	if err != nil || field(field(field(metadata, "thread"), "status"), "type") != "active" {
		return
	}
	progress := object{"state": "running", "turnId": turn}
	applyCodexProgress(read, &service.events, progress, obj(field(metadata, "thread")))
	projectCodexProgress(receipt, obj(progress["progress"]))
}

func init() {
	nativeEventObserved = append(nativeEventObserved, func(events *nativeEvents, _, method string, params any, at string) {
		if events.codexProgress == nil {
			events.codexProgress = codexProgressStates{}
		}
		events.codexProgress.event(method, params, codexActivityTimestamp(at))
	})
}
