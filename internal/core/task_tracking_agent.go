package core

import (
	"fmt"
	"slices"
	"strings"
)

func (t *taskTimeline) agent(method string, msg any, at string) {
	terminal := trackedTurnEnded(t.lifecycle(t.Turn))
	if terminal && (method == "session/request_permission" || method == "extension_ui_request") {
		return
	}
	switch method {
	case "arc/user":
		t.endChunk(at)
		t.Turn, t.TurnStartedAt = text(msg, "turnId"), &at
		t.PiStopReason, t.PiError = "", nil
		t.recordStatus("running", nil)
		t.startTurn(at)
		value, truncated := cutTaskText(redactTaskOutput(text(msg, "text")), taskMaxText)
		t.put(object{"id": fmt.Sprintf("%s:user:%d", t.Turn, t.Revision+1), "type": "user", "status": "completed", "text": value, "truncated": truncated}, at)
		return
	case "arc/settled":
		if failure := field(msg, "error"); failure != nil {
			t.failure(failure, at)
		}
		t.finish(text(msg, "status"), at)
		return
	case "arc/interaction-resolved":
		t.resolve(field(msg, "id"), at)
		return
	}
	t.ObservedEvents++
	switch method {
	case "step_update", "result":
		t.antigravity(method, msg, at)
	case "session/update":
		t.agentSessionUpdate(field(field(msg, "params"), "update"), at)
	case "session/request_permission", "extension_ui_request":
		t.agentInteraction(method, msg, at)
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		t.endChunk(at)
		output := field(msg, "result")
		if method == "tool_execution_update" {
			output = field(msg, "partialResult")
		}
		status := "running"
		if method == "tool_execution_end" {
			status = "completed"
			if field(msg, "isError") == true {
				status = "failed"
			}
		}
		update := object{"toolCallId": field(msg, "toolCallId"), "title": field(msg, "toolName"), "status": status, "rawInput": field(msg, "args"), "rawOutput": output, "content": field(output, "content")}
		t.tool(update, at)
	case "message_update":
		event := field(msg, "assistantMessageEvent")
		kind := text(event, "type")
		switch kind {
		case "text_delta":
			kind = "text"
		case "thinking_delta":
			kind = "thinking"
		default:
			return
		}
		id := fmt.Sprintf("%s:pi:%d:%d", t.Turn, t.PiMessage, uintOr(field(event, "contentIndex"), 0))
		t.delta(id, kind, text(event, "delta"), at)
	case "message_end":
		message := field(msg, "message")
		if field(message, "role") != "assistant" {
			return
		}
		for index, block := range arr(field(message, "content")) {
			kind := text(block, "type")
			switch kind {
			case "toolCall":
				if _, row := t.existing(text(block, "id")); row == nil {
					t.tool(object{"toolCallId": field(block, "id"), "title": field(block, "name"), "rawInput": field(block, "arguments"), "status": "unknown"}, at)
				}
			case "text", "thinking":
				id := fmt.Sprintf("%s:pi:%d:%d", t.Turn, t.PiMessage, index)
				value, truncated := cutTaskText(redactTaskOutput(contentOfTaskValue(block)), taskMaxText)
				delete(t.buffers, id)
				t.put(object{"id": id, "type": kind, "status": "completed", "text": value, "truncated": truncated}, at)
			}
		}
		t.PiStopReason = text(message, "stopReason")
		t.PiError = summarizeTaskValue(field(message, "errorMessage"))["text"]
		t.PiMessage++
	case "agent_settled":
		status := "completed"
		switch t.PiStopReason {
		case "error":
			status = "failed"
		case "aborted":
			status = "cancelled"
		default:
		}
		t.finish(status, at)
		if t.Status == "failed" {
			t.failure(t.PiError, at)
		}
	case "auto_retry_start", "auto_retry_end", "auto_compaction_start", "auto_compaction_end", "compaction_start", "compaction_end":
		kind, stage := "compaction", "end"
		if strings.Contains(method, "retry") {
			kind = "retry"
		}
		if strings.HasSuffix(method, "start") {
			stage = "start"
		}
		t.notice("", kind, stage, msg, at)
	case "error":
		if field(msg, "willRetry") == true {
			t.notice("", "retry", "start", msg, at)
		} else {
			t.failure(msg, at)
		}
	}
}

func (t *taskTimeline) agentSessionUpdate(update any, at string) {
	switch text(update, "sessionUpdate") {
	case "notice":
		t.notice("", "warning", "message", update, at)
	case "compaction_update":
		id := "compaction:" + text(update, "compactionId")
		stage := "end"
		if field(update, "status") == "in_progress" {
			stage = "start"
		}
		t.notice(id, "compaction", stage, update, at)
		row := t.entry(id, "notice", "completed")
		for _, key := range []string{"summary", "error"} {
			if value, ok := obj(update)[key]; ok {
				row[key] = nil
				if value != nil {
					row[key] = summarizeTaskValue(contentOfTaskValue(value))
				}
			}
		}
		t.put(row, at)
	case "compaction_summary_chunk":
		id := "compaction:" + text(update, "compactionId")
		row := t.entry(id, "notice", "completed")
		if row["notice"] == nil {
			row["notice"] = object{"kind": "compaction", "stage": "start"}
		}
		row["summary"] = summarizeTaskValue(text(row["summary"], "text") + contentOfTaskValue(field(update, "content")))
		t.put(row, at)
	case "agent_message_chunk":
		t.addChunk("text", contentOfTaskValue(field(update, "content")), at)
	case "agent_thought_chunk":
		t.addChunk("thinking", contentOfTaskValue(field(update, "content")), at)
	case "user_message_chunk":
		t.addChunk("user", contentOfTaskValue(field(update, "content")), at)
	case "tool_call", "tool_call_update":
		t.endChunk(at)
		t.tool(update, at)
	case "plan":
		t.endChunk(at)
		list := field(update, "entries")
		t.put(object{"id": t.Turn + ":plan", "type": "plan", "status": "completed", "plan": taskPlan(list), "truncated": len(arr(list)) > 100}, at)
	}
}

func (t *taskTimeline) agentInteraction(method string, msg any, at string) {
	if method == "extension_ui_request" {
		name := text(msg, "method")
		if name == "notify" {
			t.notice("", "warning", "message", msg, at)
			return
		}
		if !slices.Contains([]string{"select", "confirm", "input", "editor"}, name) {
			return
		}
	}
	t.endChunk(at)
	params, kind := field(msg, "params"), "question"
	if method == "session/request_permission" || field(msg, "method") == "confirm" {
		kind = "permission"
	}
	call := field(params, "toolCall")
	title := nonemptyTaskText(text(call, "command"), text(call, "path"), text(call, "title"), text(msg, "title"), text(msg, "message"), "Interaction required")
	options := field(msg, "options")
	if method == "session/request_permission" {
		options = field(params, "options")
	}
	row := object{"kind": kind, "summary": boundedTaskText(title, taskSummaryBytes), "method": field(msg, "method"), "options": sanitizeTaskValue(options),
		"respond": object{"via": "act", "op": "agent_respond", "args": object{"interactionId": field(msg, "id")}}}
	for _, key := range []string{"command", "path", "title"} {
		row[key] = sanitizeTaskValue(field(call, key))
	}
	t.put(object{"id": "interaction:" + wire(field(msg, "id")), "type": "interaction", "status": "pending", "interaction": row}, at)
}
