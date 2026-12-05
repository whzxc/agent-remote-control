package core

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/whzxc/agent-remote-control/internal/canonjson"
)

const taskMaxEntries = 2000

const taskMaxBytes = 8 * 1024 * 1024

const maxEvictableTimelines = 8

const maxEvictableTimelineBytes = 8 * 1024 * 1024

const evictableTimelineIdleTTL = 2 * time.Minute

const taskMaxText = 256 * 1024

const taskSummaryBytes = 1024

type taskTextChunk struct{ id, kind string }

type taskTimeline struct {
	Entries                 []object          `json:"entries"`
	Revision                uint64            `json:"revision"`
	Bytes                   int               `json:"bytes"`
	Partial                 bool              `json:"partial"`
	ObservedEvents          uint64            `json:"observedEvents"`
	ToolObserved            bool              `json:"toolObserved"`
	OmittedSidechainRecords uint64            `json:"omittedSidechainRecords"`
	Info                    object            `json:"info"`
	Status                  string            `json:"status"`
	Turn                    string            `json:"turn"`
	TurnDispatchSummaries   map[string]object `json:"turnDispatchSummaries"`
	TurnTimings             map[string]object `json:"turnTimings"`
	TurnStatuses            map[string]string `json:"turnStatuses"`
	TurnLifecycles          map[string]any    `json:"turnLifecycles"`
	TurnStartedAt           *string           `json:"turnStartedAt"`
	PiMessage               uint64            `json:"piMessage"`
	PiStopReason            string            `json:"piStopReason"`
	PiError                 any               `json:"piError"`
	HistoryLoaded           bool              `json:"-"`
	ObservationLost         bool              `json:"-"`
	Unsubscribed            bool              `json:"-"`
	subscribed              bool
	lastAccessed            time.Time
	chunk                   *taskTextChunk
	buffers                 map[string]string
	transcript              taskCodexTranscript
}

type taskTimelineWire taskTimeline

func (t taskTimeline) MarshalJSON() ([]byte, error) {
	t.init()
	return canonjson.Marshal(taskTimelineWire(t))
}

func (t *taskTimeline) init() {
	if t.Entries == nil {
		t.Entries = []object{}
	}
	if t.TurnDispatchSummaries == nil {
		t.TurnDispatchSummaries = map[string]object{}
	}
	if t.TurnTimings == nil {
		t.TurnTimings = map[string]object{}
	}
	if t.TurnLifecycles == nil {
		t.TurnLifecycles = map[string]any{}
	}
	if t.TurnStatuses == nil {
		t.TurnStatuses = map[string]string{}
	}
	if t.buffers == nil {
		t.buffers = map[string]string{}
	}
}

func (t *taskTimeline) lifecycle(turn string) any {
	if checkpoint := t.TurnLifecycles[turn]; checkpoint != nil {
		return checkpoint
	}
	if status := t.TurnStatuses[turn]; status != "" {
		return status
	}
	if t.Turn == turn {
		return t.Status
	}
	return nil
}

func trackedTurnStatus(checkpoint any) string {
	if cp := obj(checkpoint); cp != nil {
		terminal := coordinationCheckpointTerminal(cp)
		if terminal != "" {
			if terminal == "interrupted" {
				return "cancelled"
			}
			return terminal
		}
		if len(arr(cp["terminals"])) > 0 {
			return "unknown"
		}
		checkpoint = field(cp["owner"], "state")
	}
	switch str(checkpoint) {
	case "inProgress", "running", "in_progress", "active", "starting", "cancelling":
		return "running"
	case "waiting-permission", "interaction-required":
		return "waiting-permission"
	case "completed", "failed", "cancelled":
		return str(checkpoint)
	case "interrupted":
		return "cancelled"
	default:
		return "unknown"
	}
}

func trackedTurnEnded(checkpoint any) bool {
	if len(arr(field(checkpoint, "terminals"))) > 0 {
		return true
	}
	return slices.Contains([]string{"completed", "failed", "cancelled", "interrupted"}, str(checkpoint))
}

func (t *taskTimeline) turnStatus(turn string) string {
	if turn == "" || t.Turn != turn && t.TurnLifecycles[turn] == nil && t.TurnStatuses[turn] == "" {
		return ""
	}
	return trackedTurnStatus(t.lifecycle(turn))
}

func trackedCheckpoint(agent, thread, turn, status string, revision uint64) object {
	terminals := []any{}
	var owner, lastLive any
	switch normalized := trackedTurnStatus(status); normalized {
	case "completed", "failed", "cancelled", "interrupted":
		if normalized == "cancelled" {
			normalized = "interrupted"
		}
		terminals = append(terminals, object{"status": normalized, "sequence": nil})
	case "running", "waiting-permission":
		if normalized == "waiting-permission" {
			normalized = "interaction-required"
		}
		reason := "native-turn-active"
		if normalized == "interaction-required" {
			reason = "native-interaction"
		}
		owner = object{"revision": revision, "state": normalized, "reason": reason}
		lastLive = object{"revision": revision, "state": normalized}
	default:
		owner = object{"revision": revision, "state": "unconfirmed", "reason": "runtime-ownership-unknown"}
	}
	return object{"agent": agent, "threadId": thread, "turnId": turn, "terminals": terminals, "owner": owner, "lastLive": lastLive}
}

func (t *taskTimeline) recordStatus(status string, native object) {
	if t.Turn == "" {
		t.Status = status
		return
	}
	t.init()
	old := t.TurnLifecycles[t.Turn]
	if old == nil {
		old = t.TurnStatuses[t.Turn]
	}
	revision := max(t.ObservedEvents+1, uintOr(field(field(old, "owner"), "revision"), 0)+1)
	agent := nonemptyTaskText(text(t.Info, "agent"), "codex")
	incoming := native
	if incoming == nil {
		incoming = trackedCheckpoint(agent, text(t.Info, "id"), t.Turn, status, revision)
	}
	if checkpoint := obj(old); checkpoint != nil {
		link := bulletinLink{ThreadID: text(t.Info, "id"), ObservedTurnID: new(t.Turn), Terminals: map[string]any{t.Turn: old}}
		mergeBulletinLink(&link, t.Turn, status, incoming)
		incoming = obj(link.Terminals[t.Turn])
		if incoming["lastLive"] == nil {
			incoming["lastLive"] = checkpoint["lastLive"]
		}
	} else if trackedTurnEnded(old) {
		link := bulletinLink{ThreadID: text(t.Info, "id"), ObservedTurnID: new(t.Turn), Terminals: map[string]any{t.Turn: trackedCheckpoint(agent, text(t.Info, "id"), t.Turn, str(old), 0)}}
		mergeBulletinLink(&link, t.Turn, status, incoming)
		incoming = obj(link.Terminals[t.Turn])
	}
	t.TurnLifecycles[t.Turn] = incoming
	t.Status = trackedTurnStatus(incoming)
	if status == "inProgress" && t.Status == "running" {
		t.Status = status
	}
	t.TurnStatuses[t.Turn] = trackedTurnStatus(incoming)
}

func (t *taskTimeline) loseObservation() {
	t.ObservationLost = true
	t.HistoryLoaded = false
	t.recordStatus("unknown", nil)
}

func (t *taskTimeline) existing(id string) (int, object) {
	for index, row := range t.Entries {
		if row["id"] == id {
			return index, row
		}
	}
	return -1, nil
}

func (t *taskTimeline) entry(id, kind, status string) object {
	_, old := t.existing(id)
	row := maps.Clone(old)
	if row == nil {
		row = object{"id": id, "type": kind}
	}
	row["status"] = status
	return row
}

func (t *taskTimeline) put(row object, at string) {
	t.init()
	t.Partial = t.Partial || row["truncated"] == true
	index, old := t.existing(text(row, "id"))
	started, hasStart := old["startedAt"]
	if !hasStart {
		started = at
	}
	row["startedAt"], row["updatedAt"] = started, at
	if row["position"] == nil {
		row["position"] = old["position"]
		if row["position"] == nil {
			if index >= 0 {
				row["position"] = index
			} else {
				row["position"] = t.Revision + 1
			}
		}
	}
	if _, ok := row["turnId"].(string); !ok {
		row["turnId"] = t.Turn
	}
	if (row["status"] == "running" || row["status"] == "pending") && trackedTurnEnded(t.lifecycle(text(row, "turnId"))) {
		row["status"] = "unknown"
		if slices.Contains([]string{"text", "thinking", "user"}, text(row, "type")) {
			row["status"] = "completed"
		}
	}
	if slices.Contains([]string{"completed", "failed", "cancelled", "unknown"}, text(row, "status")) {
		ended, exists := old["endedAt"]
		if !exists {
			ended = at
		}
		row["endedAt"] = ended
	}
	if old != nil {
		comparison := maps.Clone(row)
		comparison["updatedAt"], comparison["cursor"] = old["updatedAt"], old["cursor"]
		if wire(comparison) == wire(old) {
			return
		}
	}
	if t.Bytes == 0 && len(t.Entries) > 0 {
		for _, row := range t.Entries {
			t.Bytes += len(wire(row))
		}
	}
	t.Revision++
	row["cursor"] = t.Revision
	t.Bytes += len(wire(row))
	if index >= 0 {
		t.Bytes = max(0, t.Bytes-len(wire(t.Entries[index])))
		t.Entries[index] = row
	} else {
		t.Entries = append(t.Entries, row)
	}
	for len(t.Entries) > taskMaxEntries || t.Bytes > taskMaxBytes {
		removed := t.Entries[0]
		t.Bytes = max(0, t.Bytes-len(wire(removed)))
		delete(t.buffers, text(removed, "id"))
		t.Entries[0] = nil
		t.Entries = t.Entries[1:]
		t.Partial = true
	}
}

func (t *taskTimeline) endChunk(at string) {
	if t.chunk == nil {
		return
	}
	row := t.entry(t.chunk.id, t.chunk.kind, "completed")
	delete(t.buffers, t.chunk.id)
	t.chunk = nil
	t.put(row, at)
}

func (t *taskTimeline) addChunk(kind, delta, at string) {
	if t.chunk != nil && t.chunk.kind != kind {
		t.endChunk(at)
	}
	if t.chunk == nil {
		t.chunk = &taskTextChunk{fmt.Sprintf("%s:chunk:%d", t.Turn, t.Revision+1), kind}
	}
	t.delta(t.chunk.id, kind, delta, at)
}

func (t *taskTimeline) delta(id, kind, delta, at string) {
	t.init()
	raw := t.buffers[id] + delta
	text, truncated := cutTaskText(redactTaskOutput(raw), taskMaxText)
	t.buffers[id], _ = cutTaskText(raw, taskMaxText)
	row := t.entry(id, kind, "running")
	row["type"], row["truncated"] = kind, truncated || len(raw) > taskMaxText || row["truncated"] == true
	if kind == "command" {
		row["output"] = summarizeTaskValue(text)
	} else {
		row["text"] = text
	}
	t.put(row, at)
}

func (t *taskTimeline) timing() object {
	t.init()
	if t.TurnTimings[t.Turn] == nil {
		t.TurnTimings[t.Turn] = object{}
	}
	return t.TurnTimings[t.Turn]
}

func (t *taskTimeline) startTurn(at string) {
	if t.Turn == "" || trackedTurnEnded(t.lifecycle(t.Turn)) {
		return
	}
	timing := t.timing()
	if _, ok := timing["startedAt"].(string); !ok {
		timing["startedAt"] = at
	}
	delete(timing, "endedAt")
}

func (t *taskTimeline) finish(status, at string) {
	t.recordStatus(status, nil)
	t.settle(at)
}

func (t *taskTimeline) settle(at string) {
	if t.Turn != "" {
		timing := t.timing()
		if _, ok := timing["startedAt"].(string); !ok {
			timing["startedAt"] = t.TurnStartedAt
		}
		if _, ok := timing["endedAt"].(string); !ok {
			timing["endedAt"] = at
		}
	}
	t.endChunk(at)
	clear(t.buffers)
	ids := []string{}
	for _, row := range t.Entries {
		if row["turnId"] == t.Turn && (row["status"] == "pending" || row["status"] == "running") {
			ids = append(ids, text(row, "id"))
		}
	}
	status := "unknown"
	if t.Status == "cancelled" {
		status = "cancelled"
	}
	for _, id := range ids {
		t.put(t.entry(id, "tool", status), at)
	}
}

func (t *taskTimeline) notice(id, kind, stage string, native any, at string) {
	t.endChunk(at)
	if id == "" {
		id = fmt.Sprintf("%s:notice:%d", t.Turn, t.Revision+1)
	}
	row := t.entry(id, "notice", "completed")
	if turn, ok := field(native, "turnId").(string); ok {
		row["turnId"] = turn
	}
	notice := maps.Clone(obj(row["notice"]))
	if notice == nil {
		notice = object{}
	}
	notice["kind"], notice["stage"] = kind, stage
	projection := selectFields(native, "attempt", "maxAttempts", "title", "severity", "success", "aborted")
	projection["message"] = firstTaskValue(field(native, "errorMessage"), field(native, "finalError"), field(native, "message"), field(field(native, "error"), "message"), field(native, "description"))
	projection["nativeStatus"] = field(native, "status")
	projection["trigger"] = firstTaskValue(field(native, "trigger"), field(native, "reason"))
	projection["tokensBefore"] = firstTaskValue(field(native, "preTokens"), field(native, "tokensBefore"), field(field(native, "result"), "tokensBefore"))
	projection["tokensAfter"] = firstTaskValue(field(native, "tokensAfter"), field(field(native, "result"), "tokensAfter"))
	for key, value := range projection {
		if value == nil {
			continue
		}
		if value, ok := value.(string); ok {
			bounded, truncated := cutTaskText(redactTaskOutput(value), taskSummaryBytes)
			if truncated {
				row["truncated"] = true
			}
			notice[key] = bounded
		} else {
			notice[key] = value
		}
	}
	row["notice"] = notice
	t.put(row, at)
}

func (t *taskTimeline) failure(err any, at string) {
	t.put(object{"id": fmt.Sprintf("%s:error:%d", t.Turn, t.Revision+1), "type": "error", "status": "failed", "text": summarizeTaskValue(err)["text"]}, at)
}

func taskPlan(value any) []object {
	entries := []object{}
	rows := arr(value)
	for _, row := range rows[:min(100, len(rows))] {
		entries = append(entries, object{"content": summarizeTaskValue(firstTaskValue(field(row, "content"), field(row, "step"))), "status": field(row, "status"), "priority": field(row, "priority")})
	}
	return entries
}

func trackedNativeEvents(e *nativeEvents, session, method string, params any, at string) {
	if e.durable {
		timeline := e.taskTrackingTimeline(session)
		timeline.agent(method, params, at)
		return
	}
	defer syncTrackedNativeInteractions(e, at)
	thread := firstTaskText(field(params, "threadId"), field(params, "conversationId"))
	timeline := e.taskTimelines[thread]
	if timeline == nil {
		return
	}
	timeline.lastAccessed = time.Now()
	if method == "desktop/thread-stream-state-changed" {
		change := field(params, "change")
		if field(change, "type") != "snapshot" {
			return
		}
		timeline.ObservedEvents++
		for _, turn := range coordinationNativeDesktopTurns(field(change, "conversationState")) {
			timeline.Turn = text(turn, "id")
			timeline.recordStatus(text(turn, "status"), obj(turn["_turnLifecycle"]))
			status := "completed"
			if trackedTurnStatus(timeline.lifecycle(timeline.Turn)) == "running" {
				status = "running"
			}
			for _, item := range arr(turn["items"]) {
				timeline.codexItem(item, status, at)
			}
		}
	} else {
		timeline.codex(method, params, at)
	}
}

func syncTrackedNativeInteractions(events *nativeEvents, at string) {
	if len(events.taskTimelines) == 0 {
		return
	}
	pending := map[string][]object{}
	for _, key := range slices.Sorted(maps.Keys(events.pending)) {
		request := events.pending[key]
		thread := text(request["params"], "threadId")
		pending[thread] = append(pending[thread], request)
	}
	for thread, timeline := range events.taskTimelines {
		timeline.syncInteractions(pending[thread], at)
	}
}

func (t *taskTimeline) compact() {
	t.Entries = nil
	t.Bytes = 0
	t.TurnDispatchSummaries = nil
	t.TurnTimings = nil
	t.TurnStatuses = nil
	t.TurnLifecycles = nil
	t.buffers = nil
	t.chunk = nil
	t.transcript = taskCodexTranscript{}
	t.HistoryLoaded = false
}

func (e *nativeEvents) timelinePinned(thread string, t *taskTimeline) bool {
	if e.durable || t == nil {
		return true
	}
	if !t.Unsubscribed && !t.ObservationLost {
		switch t.Status {
		case "running", "inProgress", "waiting-permission":
			return true
		case "":
			if t.subscribed {
				return true
			}
		}
	}
	for _, request := range e.pending {
		if text(request["params"], "threadId") == thread {
			return true
		}
	}
	return false
}

func (e *nativeEvents) pruneTimelinesLocked(at time.Time) bool {
	if e.durable || len(e.taskTimelines) == 0 {
		return false
	}
	pruned := false
	type candidate struct {
		thread string
		row    *taskTimeline
		bytes  int
	}
	var evictable []candidate
	totalBytes := 0
	for thread, row := range e.taskTimelines {
		if e.timelinePinned(thread, row) {
			continue
		}
		keepStub := row.subscribed && !row.Unsubscribed && !row.ObservationLost
		if !row.lastAccessed.IsZero() && at.Sub(row.lastAccessed) >= evictableTimelineIdleTTL {
			if keepStub {
				if len(row.Entries) > 0 || row.HistoryLoaded {
					row.compact()
					pruned = true
				}
			} else {
				delete(e.taskTimelines, thread)
				pruned = true
			}
			continue
		}
		if keepStub && len(row.Entries) == 0 && !row.HistoryLoaded {
			continue
		}
		size := row.Bytes
		if size <= 0 {
			size = 4096
		}
		evictable = append(evictable, candidate{thread, row, size})
		totalBytes += size
	}
	if len(evictable) <= maxEvictableTimelines && totalBytes <= maxEvictableTimelineBytes {
		return pruned
	}
	slices.SortFunc(evictable, func(a, b candidate) int {
		if c := a.row.lastAccessed.Compare(b.row.lastAccessed); c != 0 {
			return c
		}
		return cmp.Compare(a.thread, b.thread)
	})
	remaining := len(evictable)
	for _, item := range evictable {
		if remaining <= maxEvictableTimelines && totalBytes <= maxEvictableTimelineBytes {
			break
		}
		if item.row.subscribed && !item.row.Unsubscribed && !item.row.ObservationLost {
			item.row.compact()
		} else {
			delete(e.taskTimelines, item.thread)
		}
		pruned = true
		remaining--
		totalBytes -= item.bytes
	}
	return pruned
}

func (e *nativeEvents) pruneTimelines(at time.Time) bool {
	e.Lock()
	pruned := e.pruneTimelinesLocked(at)
	e.Unlock()
	return pruned
}

func (e *nativeEvents) taskTrackingTimeline(session string) *taskTimeline {
	if e.taskTimelines == nil {
		e.taskTimelines = make(map[string]*taskTimeline)
	}
	timeline := e.taskTimelines[session]
	if timeline == nil {
		info := object{"id": session}
		if !e.durable {
			info["agent"] = "codex"
		}
		timeline = &taskTimeline{Info: info}
		e.taskTimelines[session] = timeline
	}
	timeline.lastAccessed = time.Now()
	return timeline
}

func taskTimelineLiveTurns(_ context.Context, service *service, threads []string) []coordinationLiveTurn {
	events := &service.events
	events.Lock()
	live := []coordinationLiveTurn{}
	for _, thread := range threads {
		if timeline := events.taskTimelines[thread]; timeline != nil && timeline.Turn != "" {
			checkpoint := obj(timeline.lifecycle(timeline.Turn))
			live = append(live, coordinationLiveTurn{thread, timeline.Turn, timeline.Status, clone(checkpoint)})
		}
	}
	events.Unlock()
	live = append(live, liveNativeAgentTurns(threads)...)
	return live
}

func sourceDispatchRecords(thread string) ([]any, error) {
	rows, err := dispatchRecords(thread)
	if err != nil {
		return nil, err
	}
	result := make([]any, len(rows))
	for i, row := range rows {
		result[i] = row
	}
	return result, nil
}

func runtimeTimelineDiagnostics(events *nativeEvents) (int, int) {
	n := 0
	for _, timeline := range events.taskTimelines {
		n += len(timeline.Entries)
	}
	return len(events.taskTimelines), n
}

func init() {
	registerOperation("task_timeline", readTaskTrackingTimeline, nil)
	nativeEventObserved = append(nativeEventObserved, trackedNativeEvents)
	nativeEventEvicted = append(nativeEventEvicted, func(events *nativeEvents, session string, row object) {
		id := session
		if !events.durable {
			params := row["params"]
			id = firstTaskText(field(params, "threadId"), field(params, "conversationId"))
		}
		if timeline := events.taskTimelines[id]; timeline != nil && (events.durable || !timeline.HistoryLoaded) {
			timeline.Partial = true
		}
	})
}
