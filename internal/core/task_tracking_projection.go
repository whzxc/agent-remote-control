package core

import (
	"context"
	"maps"
	"slices"
)

func taskEntryHeadline(item object) string {
	kind := text(item, "type")
	key := map[string]string{"command": "command", "file": "path", "tool": "title"}[kind]
	if key == "" {
		key = "text"
	}
	return taskHeadline(kind, text(item, key))
}

func (t *taskTimeline) executionEvidence() any {
	if t.Partial {
		return "partial"
	}
	return t.ToolObserved
}

func (t *taskTimeline) evidence(turn *string) []any {
	rows := []any{}
	for _, row := range t.Entries {
		if (row["type"] == "command" || row["type"] == "file") && (turn == nil || row["turnId"] == *turn) {
			rows = append(rows, clone(row))
		}
	}
	return rows
}

func taskTrackingSummaries(session string, native map[string]object) map[string]object {
	summaries := maps.Clone(native)
	if summaries == nil {
		summaries = map[string]object{}
	}
	rows, _ := dispatchRecords(session)
	for _, record := range rows {
		turn := text(record, "turnId")
		if turn == "" {
			continue
		}
		row := clone(record)
		taskTrackingDecorateSource(obj(row["origin"]))
		delete(summaries, turn)
		if summary := dispatchSummary(row); summary != nil {
			summaries[turn] = summary
		}
	}
	return summaries
}

func (t *taskTimeline) response(session string, after uint64) object {
	entries := []object{}
	truncated := false
	for index, raw := range t.Entries {
		truncated = truncated || raw["truncated"] == true
		for _, key := range []string{"input", "output", "summary", "error"} {
			truncated = truncated || field(raw[key], "truncated") == true
		}
		if uintOr(raw["cursor"], 0) > after {
			row := clone(raw)
			if _, exists := row["position"]; !exists {
				row["position"] = index
			}
			entries = append(entries, row)
		}
	}
	coverage := object{"state": "complete", "truncated": truncated}
	if t.Partial {
		coverage["state"] = "partial"
	}
	if t.OmittedSidechainRecords > 0 {
		coverage["omittedSidechainRecords"] = t.OmittedSidechainRecords
	}
	if t.ObservationLost {
		coverage["state"], coverage["reason"] = "partial", "native-observation-lost; refreshed history does not restore a live subscription"
	}
	value := object{"sessionId": session, "status": t.Status, "entries": entries, "cursor": t.Revision, "coverage": coverage, "executionEvidence": t.executionEvidence()}
	summaries := taskTrackingSummaries(session, t.TurnDispatchSummaries)
	if summary := summaries[t.Turn]; summary != nil {
		value["dispatchSummary"] = summary
	}
	if len(summaries) > 0 {
		value["turnDispatchSummaries"] = summaries
	}
	if len(t.TurnLifecycles) > 0 {
		statuses, conflicts := object{}, object{}
		for turn, checkpoint := range t.TurnLifecycles {
			statuses[turn] = t.turnStatus(turn)
			if len(arr(field(checkpoint, "terminals"))) > 0 && coordinationCheckpointTerminal(checkpoint) == "" {
				conflicts[turn] = checkpoint
			}
		}
		value["turnStatuses"] = statuses
		if len(conflicts) > 0 {
			value["conflicts"] = conflicts
		}
	}
	if len(t.TurnTimings) > 0 {
		value["turnTimings"] = t.TurnTimings
	}
	value["snapshotHash"] = hash([]byte(wire(object{"entries": t.Entries, "status": t.Status, "turnLifecycles": t.TurnLifecycles, "turnTimings": t.TurnTimings, "coverage": coverage})))
	taskTrackingDecorateSource(value)
	return value
}

func (t *taskTimeline) session(id string, info object, source string, pending object) object {
	recent := []string{}
	steps := []string{}
	turns := map[string]bool{}
	var latest object
	var currentPending object
	fallback := taskHeadline("text", text(info, "title"))
	for _, row := range slices.Backward(t.Entries) {
		kind := text(row, "type")
		if turn := text(row, "turnId"); turn != "" {
			turns[turn] = true
		}
		if len(recent) < 3 && slices.Contains([]string{"thinking", "text", "command", "file"}, kind) {
			if line := taskEntryHeadline(row); line != "" {
				recent = append(recent, line)
			}
		}
		if kind == "user" && fallback == "" {
			fallback = taskEntryHeadline(row)
		}
		if len(steps) < 5 && slices.Contains([]string{"thinking", "command", "file", "tool", "text", "interaction"}, kind) {
			steps = append(steps, kind)
		}
		if kind == "interaction" && row["status"] == "pending" && currentPending == nil {
			currentPending = row
		}
		if kind != "interaction" && kind != "notice" {
			live := row["status"] == "running" || row["status"] == "pending"
			latestLive := latest["status"] == "running" || latest["status"] == "pending"
			if latest == nil || live && !latestLive || live == latestLive && uintOr(row["cursor"], 0) > uintOr(latest["cursor"], 0) {
				latest = row
			}
		}
	}
	for turn := range t.TurnLifecycles {
		if turn != "" {
			turns[turn] = true
		}
	}
	var turn any
	if t.Turn != "" {
		turn = t.Turn
		turns[t.Turn] = true
	}
	if len(recent) > 0 {
		fallback = recent[0]
	}
	slices.Reverse(recent)
	slices.Reverse(steps)
	result := object{"id": id, "source": source, "title": redactTaskOutput(text(info, "title")), "project": info["project"], "phase": "idle", "headline": "",
		"startedAt": info["startedAt"], "phaseSince": info["startedAt"], "timeline": true, "turnId": turn, "turnStartedAt": t.TurnStartedAt, "turnCount": len(turns),
		"fallbackHeadline": fallback, "recentContent": recent, "recentSteps": steps}
	if source != "transcript" {
		if summary := taskTrackingSummaries(id, t.TurnDispatchSummaries)[t.Turn]; summary != nil {
			result["dispatchSummary"] = summary
		}
	}
	if latest != nil {
		kind := text(latest, "type")
		if slices.Contains([]string{"thinking", "command", "file", "tool", "text"}, kind) {
			result["phase"] = kind
		}
		result["headline"], result["phaseSince"] = taskEntryHeadline(latest), latest["startedAt"]
	}
	interaction := clone(pending)
	if interaction == nil {
		interaction = clone(obj(currentPending["interaction"]))
	}
	if interaction != nil {
		if respond := obj(interaction["respond"]); respond["op"] == "agent_respond" {
			if args := obj(respond["args"]); args != nil {
				args["agent"], args["taskId"] = info["agent"], id
			}
		}
		result["phase"], result["headline"], result["interaction"] = "interaction", interaction["summary"], interaction
		if currentPending != nil {
			result["phaseSince"] = currentPending["startedAt"]
		}
	}
	if source == "codex-thread" && taskTrackingNavigation != nil {
		if value := taskTrackingNavigation(id); value != nil {
			result["open"] = value
		}
	}
	return result
}

var taskTrackingNavigation func(string) any

func readTaskTrackingTimeline(ctx context.Context, request operationRequest) (any, error) {
	result, err := resolveTrackedConversation(ctx, request.service, request.args)
	if err != nil {
		return nil, err
	}
	if expected, ok := request.args["expectedHash"].(string); ok && result["snapshotHash"] == expected {
		result = maps.Clone(result)
		result["entries"], result["unchanged"] = []object{}, true
	}
	return result, nil
}

func projectTaskContextTracking(facts contextTaskEvidence) contextTaskEvidence {
	output := facts.RedactedOutput
	if raw, ok := facts.Task["output"].(string); ok {
		output = raw
	}
	facts.RedactedOutput = redactTaskOutput(output)
	if tracking := facts.Task["tracking"]; tracking != nil {
		var timeline taskTimeline
		if unmarshalJSON([]byte(wire(tracking)), &timeline) == nil {
			facts.Evidence = timeline.evidence(axOptional(facts.Task["turnId"]))
			facts.ExecutionEvidence = timeline.executionEvidence()
			facts.ObservedEvents = timeline.ObservedEvents
			facts.Partial = timeline.Partial
		}
	} else {
		turn := text(facts.Task, "turnId")
		projected := []any{}
		for _, raw := range facts.Evidence {
			kind := text(raw, "type")
			if (kind == "file" || kind == "command") && (turn == "" || field(raw, "turnId") == turn) {
				projected = append(projected, sanitizeTaskValue(raw))
			}
		}
		facts.Evidence = projected
	}
	return facts
}

func projectTrackedInteractions(ctx context.Context, s *service, thread string) ([]any, error) {
	answers, err := readTaskTrackingAnswers(ctx, s, thread)
	if err != nil {
		return nil, err
	}
	timeline := taskTimeline{}
	for _, row := range answers {
		timeline.answered(row["request"], row["response"])
	}
	entries := make([]any, len(timeline.Entries))
	for i, row := range timeline.Entries {
		entries[i] = row
	}
	return entries, nil
}
