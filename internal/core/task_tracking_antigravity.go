package core

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

func antigravityStepStatus(state string) string {
	switch state {
	case "PENDING":
		return "pending"
	case "ACTIVE", "RUNNING", "IN_PROGRESS":
		return "running"
	case "DONE", "COMPLETED", "FINISHED":
		return "completed"
	case "ERROR", "FAILED":
		return "failed"
	case "CANCELLED", "CANCELED", "INTERRUPTED":
		return "cancelled"
	default:
		return ""
	}
}

func antigravityStepDurationMs(update any) (int64, bool) {
	var seconds float64
	switch value := field(update, "duration_seconds").(type) {
	case json.Number:
		var err error
		seconds, err = value.Float64()
		if err != nil {
			return 0, false
		}
	case float64:
		seconds = value
	case int64:
		seconds = float64(value)
	case int:
		seconds = float64(value)
	default:
		return 0, false
	}
	ms := math.Round(seconds * 1000)
	if math.IsNaN(seconds) || seconds < 0 || ms >= 1<<63 {
		return 0, false
	}
	return int64(ms), true
}

func antigravityStepID(turn string, update any) (string, bool) {
	index := field(update, "step_index")
	if index == nil {
		return "", false
	}
	return fmt.Sprintf("%s:antigravity:step:%s", turn, wire(index)), true
}

func antigravityDeniedActionLabel(action any) string {
	display := strings.TrimSpace(text(action, "display_name"))
	name := strings.TrimSpace(text(action, "action"))
	if display != "" && name != "" && display != name {
		return boundedTaskText(display+" ("+name+")", taskSummaryBytes)
	}
	return nonemptyTaskText(boundedTaskText(nonemptyTaskText(display, name), taskSummaryBytes), text(summarizeTaskValue(action), "text"))
}

func antigravityDeniedPermissionError(denied []any) string {
	labels := make([]string, 0, min(5, len(denied)))
	for _, action := range denied[:min(5, len(denied))] {
		labels = append(labels, antigravityDeniedActionLabel(action))
	}
	if len(denied) > len(labels) {
		labels = append(labels, fmt.Sprintf("%d more", len(denied)-len(labels)))
	}
	return fmt.Sprintf("ANTIGRAVITY_PERMISSION_DENIED: Headless mode auto-denied required permission (%s) and produced no response. Re-create the task with approval:\"bypass\" or allow the permission in Antigravity settings.", strings.Join(labels, ", "))
}

func (t *taskTimeline) antigravity(event string, msg any, at string) {
	if event == "step_update" {
		update := field(msg, "step_update")
		stepType := text(update, "step_type")
		status := antigravityStepStatus(text(update, "state"))
		id, hasID := antigravityStepID(t.Turn, update)
		switch {
		case stepType == "agent_response":
			if delta, ok := field(update, "text_delta").(string); ok {
				if !hasID {
					t.Partial = true
					return
				}
				t.delta(id, "text", delta, at)
			}
			if hasID && (status == "completed" || status == "failed" || status == "cancelled") {
				if _, prior := t.existing(id); prior != nil {
					delete(t.buffers, id)
					row := t.entry(id, "text", status)
					if ms, ok := antigravityStepDurationMs(update); ok {
						row["durationMs"] = ms
					}
					t.put(row, at)
				}
			}
		case field(update, "subagent_info") != nil && field(update, "tool_info") == nil:
			if !hasID {
				t.Partial = true
				return
			}
			toolUpdate := object{"toolCallId": id, "title": nonemptyTaskText(text(update, "tool_name"), "subagent"),
				"status": status, "rawOutput": field(update, "subagent_info")}
			if ms, ok := antigravityStepDurationMs(update); ok {
				toolUpdate["durationMs"] = ms
			}
			t.tool(toolUpdate, at)
			return
		case stepType == "tool" || field(update, "tool_info") != nil:
			if !hasID {
				t.Partial = true
				return
			}
			info := field(update, "tool_info")
			toolUpdate := object{"toolCallId": id, "status": status}
			if name := firstTaskText(field(update, "tool_name"), field(info, "name")); name != "" {
				toolUpdate["title"] = name
			}
			if params := field(info, "parameters"); params != nil {
				toolUpdate["rawInput"] = antigravityNativeToolArgs(params)
			}
			outVal, errVal := field(info, "output"), field(info, "error")
			errMsg := ""
			if errVal != nil {
				errMsg = nonemptyTaskText(text(errVal, "message"), wire(errVal))
			}
			switch {
			case errMsg != "":
				visible := contentOfTaskValue(outVal)
				if strings.TrimSpace(visible) != "" {
					errMsg = visible + "\n" + errMsg
				}
				toolUpdate["rawOutput"] = errMsg
			case outVal != nil:
				toolUpdate["rawOutput"] = outVal
			}
			if ms, ok := antigravityStepDurationMs(update); ok {
				toolUpdate["durationMs"] = ms
			}
			t.tool(toolUpdate, at)
			return
		case stepType == "user_input" || stepType == "system_message" || stepType == "checkpoint":
		default:
			t.Partial = true
		}
		if status == "failed" {
			t.failure(update, at)
		}
		return
	}
	result := field(msg, "result")
	if response := text(result, "response"); response != "" {
		id := t.Turn + ":antigravity:result"
		for index := len(t.Entries) - 1; index >= 0; index-- {
			row := t.Entries[index]
			if row["turnId"] == t.Turn && row["type"] == "text" {
				id = text(row, "id")
				break
			}
		}
		body, truncated := cutTaskText(redactTaskOutput(response), taskMaxText)
		delete(t.buffers, id)
		row := t.entry(id, "text", "completed")
		row["text"], row["truncated"], row["phase"] = body, truncated, "final_answer"
		t.put(row, at)
	}
	actions := arr(field(result, "denied_actions"))
	t.Partial = t.Partial || len(actions) > taskMaxEntries
	for index, action := range actions[:min(taskMaxEntries, len(actions))] {
		id := fmt.Sprintf("%s:antigravity:denied:%d", t.Turn, index)
		row := t.entry(id, "error", "failed")
		row["text"] = "Permission denied: " + antigravityDeniedActionLabel(action)
		t.put(row, at)
	}
}
