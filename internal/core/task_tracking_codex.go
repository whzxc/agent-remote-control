package core

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

func (t *taskTimeline) codexItem(item any, status, at string) {
	id := text(item, "id")
	if id == "" {
		t.Partial = true
		return
	}
	var kind string
	switch raw := text(item, "type"); raw {
	case "userMessage", "steeringUserMessage":
		kind = "user"
	case "agentMessage":
		kind = "text"
	case "reasoning":
		kind = "thinking"
	case "commandExecution":
		kind = "command"
	case "fileChange":
		kind = "file"
	case "plan", "error":
		kind = raw
	case "mcpToolCall", "dynamicToolCall", "webSearch", "imageGeneration", "collabAgentToolCall":
		kind = "tool"
	case "contextCompaction":
		stage := "end"
		if status == "running" {
			stage = "start"
		}
		t.notice(id, "compaction", stage, item, at)
		return
	case "enteredReviewMode", "exitedReviewMode":
		return
	default:
		t.Partial = true
		return
	}
	row := t.entry(id, kind, status)
	row["type"] = kind
	if phase, ok := field(item, "phase").(string); kind == "text" && ok {
		row["phase"] = phase
	}
	if _, ok := taskInt(field(item, "durationMs")); ok {
		row["durationMs"] = field(item, "durationMs")
	}
	switch kind {
	case "user", "text", "thinking":
		value := firstTaskValue(field(item, "content"), field(item, "input"))
		if kind == "text" {
			value = field(item, "text")
		} else if kind == "thinking" {
			value = field(item, "summary")
		}
		row["text"], row["truncated"] = cutTaskText(redactTaskOutput(contentOfTaskValue(value)), taskMaxText)
	case "command":
		t.ToolObserved = true
		for _, key := range []string{"command", "cwd"} {
			row[key] = boundedTaskText(text(item, key), taskSummaryBytes)
		}
		row["output"] = summarizeTaskValue(firstTaskValue(field(item, "aggregatedOutput"), ""))
		if actions := arr(field(item, "commandActions")); actions != nil {
			row["commandActions"] = sanitizeTaskValue(actions)
		}
		if code, ok := taskInt(field(item, "exitCode")); ok {
			row["exitCode"] = code
		}
	case "file":
		t.ToolObserved = true
		changes, paths := []object{}, []any{}
		for _, change := range arr(field(item, "changes")) {
			projected := trackedFileChange(change)
			changes, paths = append(changes, projected), append(paths, projected["path"])
		}
		row["path"] = nil
		if len(changes) > 0 {
			row["path"] = changes[0]["path"]
			if changes[0]["operation"] != nil {
				row["operation"] = changes[0]["operation"]
			}
		}
		row["paths"], row["changes"] = paths, changes
	case "plan":
		if arr(field(item, "plan")) != nil {
			row["plan"] = taskPlan(field(item, "plan"))
		} else {
			row["plan"] = []object{{"content": summarizeTaskValue(field(item, "text")), "status": status}}
		}
	case "error":
		row["text"] = summarizeTaskValue(item)["text"]
	case "tool":
		t.ToolObserved = true
		name := text(item, "tool")
		input := parseTrackedInput(field(item, "arguments"))
		kind, op := trackedToolKind("", name, input)
		row["title"], row["type"], row["input"] = name, kind, summarizeTaskValue(field(item, "arguments"))
		if op != "" {
			row["operation"] = op
		}
		normalizeTrackedInput(row, input, nil)
		row["output"] = summarizeTaskValue(field(item, "result"))
	}
	delete(t.buffers, id)
	t.put(row, at)
}

func (t *taskTimeline) codex(method string, params any, at string) {
	t.ObservedEvents++
	turn := firstTaskText(field(params, "turnId"), field(field(params, "turn"), "id"))
	selected, status, started := t.Turn, t.Status, t.TurnStartedAt
	if turn != "" {
		t.Status = nonemptyTaskText(t.turnStatus(turn), "unknown")
		t.Turn = turn
	}
	switch method {
	case "turn/started":
		if selected != turn || t.TurnStartedAt == nil {
			t.TurnStartedAt = &at
		}
		t.recordStatus("running", nil)
		t.startTurn(at)
	case "turn/completed":
		incoming := field(params, "turn")
		t.recordStatus(text(incoming, "status"), obj(field(incoming, "_turnLifecycle")))
		t.settle(at)
	case "item/started", "item/completed":
		item := field(params, "item")
		state := "running"
		if method == "item/completed" {
			state = "completed"
		}
		if value := text(item, "status"); value == "failed" || value == "declined" {
			state = "failed"
		}
		t.codexItem(item, state, at)
	case "item/agentMessage/delta", "item/reasoning/summaryTextDelta", "item/reasoning/textDelta", "item/commandExecution/outputDelta":
		kind := "text"
		if strings.Contains(method, "reasoning") {
			kind = "thinking"
		} else if strings.Contains(method, "commandExecution") {
			kind = "command"
		}
		t.delta(text(params, "itemId"), kind, text(params, "delta"), at)
	case "turn/plan/updated":
		t.put(object{"id": t.Turn + ":plan", "type": "plan", "status": "completed", "plan": taskPlan(field(params, "plan"))}, at)
	case "thread/compacted":
		t.notice("", "compaction", "end", params, at)
	case "warning":
		t.notice("", "warning", "message", params, at)
	case "error":
		if field(params, "willRetry") == true {
			t.notice("", "retry", "start", params, at)
		} else {
			t.failure(params, at)
		}
	}
	if turn != "" && selected != "" && turn != selected && method != "turn/started" {
		t.Turn, t.Status, t.TurnStartedAt = selected, status, started
	}
}

func (t *taskTimeline) backfillCodex(thread any, timings, configurations map[string]object, baseline, observed uint64, at string) {
	t.init()
	for turn, timing := range timings {
		current := t.TurnTimings[turn]
		if current == nil {
			current = object{}
			t.TurnTimings[turn] = current
		}
		for _, key := range []string{"startedAt", "endedAt"} {
			if value, ok := timing[key].(string); ok {
				current[key] = value
			}
		}
	}
	for turn, config := range configurations {
		if summary := dispatchSummary(config); summary != nil {
			t.TurnDispatchSummaries[turn] = summary
		}
	}
	history := taskTimeline{Info: object{"id": field(thread, "id"), "agent": "codex", "title": trackedCodexTitle(thread), "project": field(thread, "cwd")}, ObservedEvents: observed}
	if t.Info == nil {
		t.Info = history.Info
	}
	turns := arr(field(thread, "turns"))
	history.Partial = turns == nil
	for _, turn := range turns {
		history.Turn = text(turn, "id")
		history.recordStatus(text(turn, "status"), obj(field(turn, "_turnLifecycle")))
		if history.Turn != "" {
			for _, pair := range [][2]string{{"startedAt", "startedAt"}, {"completedAt", "endedAt"}} {
				if seconds, ok := taskInt(field(turn, pair[0])); ok {
					timing := t.TurnTimings[history.Turn]
					if timing == nil {
						timing = object{}
						t.TurnTimings[history.Turn] = timing
					}
					if timing[pair[1]] == nil {
						timing[pair[1]] = time.Unix(seconds, 0).UTC().Format("2006-01-02T15:04:05+00:00")
					}
				}
			}
		}
		items := arr(field(turn, "items"))
		history.Partial = history.Partial || items == nil
		for _, item := range items {
			status := "completed"
			switch text(item, "status") {
			case "failed", "declined":
				status = "failed"
			case "inProgress", "running":
				status = "running"
			case "cancelled", "interrupted":
				status = "cancelled"
			case "completed":
			default:
				if trackedTurnStatus(history.Status) == "running" && field(item, "type") != "userMessage" && field(item, "type") != "steeringUserMessage" {
					status = "running"
				}
			}
			history.codexItem(item, status, at)
		}
	}
	historicalIDs := map[string]bool{}
	for index, row := range history.Entries {
		id := text(row, "id")
		historicalIDs[id] = true
		_, old := t.existing(id)
		if old == nil {
			row["startedAt"], row["endedAt"] = nil, nil
		} else if uintOr(old["cursor"], 0) > baseline {
			history.Entries[index] = clone(old)
		} else {
			row["startedAt"] = old["startedAt"]
			if ended, ok := old["endedAt"]; ok {
				row["endedAt"] = ended
			}
		}
	}
	for _, row := range t.Entries {
		if !historicalIDs[text(row, "id")] {
			history.Entries = append(history.Entries, clone(row))
		}
	}
	t.Partial = history.Partial
	t.ToolObserved = t.ToolObserved || history.ToolObserved
	active, liveStatus := t.Turn, t.Status
	for turn, checkpoint := range history.TurnLifecycles {
		if t.TurnLifecycles[turn] != nil && !trackedTurnEnded(checkpoint) {
			continue
		}
		t.Turn = turn
		t.recordStatus(trackedTurnStatus(checkpoint), obj(checkpoint))
	}
	t.Turn, t.Status = active, liveStatus
	if t.ObservedEvents == observed || liveStatus == "" {
		if active != history.Turn {
			t.TurnStartedAt = nil
		}
		t.Turn, t.Status = history.Turn, history.Status
	}
	if t.Turn != "" {
		status := trackedTurnStatus(t.lifecycle(t.Turn))
		if t.Status != "inProgress" || status != "running" {
			t.Status = status
		}
	}
	for position, row := range history.Entries {
		started, ended := row["startedAt"], row["endedAt"]
		id := text(row, "id")
		row["position"] = position
		t.put(row, at)
		if _, current := t.existing(id); current != nil {
			current["startedAt"] = started
			if _, ok := row["endedAt"]; ok {
				current["endedAt"] = ended
			}
			if current["status"] == "running" && (current["type"] == "text" || current["type"] == "thinking") {
				if _, ok := t.buffers[id]; !ok {
					t.buffers[id] = text(current, "text")
				}
			}
		}
	}
	slices.SortStableFunc(t.Entries, func(a, b object) int {
		return cmp.Compare(uintOr(a["position"], ^uint64(0)), uintOr(b["position"], ^uint64(0)))
	})
	t.Bytes = 0
	for _, row := range t.Entries {
		t.Bytes += len(wire(row))
	}
	t.HistoryLoaded = true
}
