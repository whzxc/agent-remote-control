package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/whzxc/agent-remote-control/internal/platform"
)

func wantsTaskSummary(name string, args object) bool {
	return args["view"] == "summary" && slices.Contains([]string{"codex_read", "codex_wait", "agent_read", "agent_wait"}, name)
}

func summarizeTaskResult(name string, args, value object) object {
	summary := selectFields(value, "agent", "taskId", "threadId", "turnId", "state", "stateScope", "recordedStatus", "runtimeStatus",
		"readObservation", "reason", "conditionMet", "snapshotHash", "changed", "elapsedMs", "observedAt", "waitLimit", "error", "next",
		"finalResponseUnchanged", "finalResponseNext", "attribution", "changeCorrection")
	if denied := arr(value["deniedActions"]); len(denied) > 0 {
		summary["deniedActions"] = denied
	}
	if toolErrors := arr(value["toolErrors"]); len(toolErrors) > 0 {
		summary["toolErrors"] = summarizeTaskToolErrors(toolErrors)
	}
	for _, key := range []string{"agent", "taskId", "threadId", "turnId"} {
		if _, ok := args[key].(string); ok && summary[key] == nil {
			summary[key] = args[key]
		}
	}
	thread, _ := summary["threadId"].(string)
	task, _ := summary["taskId"].(string)
	if thread == "" && task == "" {
		return summary
	}
	if turn, ok := summary["turnId"].(string); ok {
		if pack := dispatchTurnFact(nonemptyTaskText(thread, task), turn, "pack"); pack != nil {
			summary["pack"] = pack
		}
	}
	response, hasResponse := taskFinalResponse(value)
	summary["finalResponse"] = nil
	if hasResponse {
		summary["finalResponse"] = runeExcerpt(response, 800)
	}
	summary["finalResponseTruncated"] = hasResponse && (utf8.RuneCountInString(response) > 800 ||
		field(value["finalResponse"], "truncated") == true || field(value["finalResponse"], "textTruncated") == true || value["outputTruncated"] == true)
	summary["files"], summary["filesTruncated"], summary["diffstat"] = nil, false, nil
	evidence := "unavailable: no attributed native file-change evidence"
	if files := decodedTaskList(value["files"]); files != nil {
		evidence = "native-file-changes"
		summary["files"], summary["filesTruncated"] = files[:min(len(files), 50)], len(files) > 50
		var added, removed uint64
		unknown := 0
		for _, row := range files {
			added += uintOr(field(row, "added"), 0)
			removed += uintOr(field(row, "removed"), 0)
			if field(row, "added") == nil || field(row, "removed") == nil {
				unknown++
			}
		}
		summary["diffstat"] = object{"files": len(files), "added": added, "removed": removed, "unknown": unknown}
	}
	changeEvidence, exists := value["changeEvidence"]
	if !exists {
		changeEvidence = evidence
	}
	summary["changeEvidence"] = changeEvidence
	complete := object{"via": "query", "op": "agent_read", "args": object{"agent": summary["agent"], "taskId": summary["taskId"]}}
	if strings.HasPrefix(name, "codex_") {
		pinned := object{"threadId": summary["threadId"], "view": "review"}
		if summary["turnId"] != nil {
			pinned["turnId"] = summary["turnId"]
		}
		complete = object{"via": "query", "op": "codex_read", "args": pinned}
	}
	summary["completeEvidence"] = complete
	if next := obj(summary["next"]); slices.Contains([]string{"codex_wait", "agent_wait", "codex_read", "agent_read"}, text(next, "op")) {
		next = clone(next)
		params := dispatchSetSection(next, "args")
		params["view"] = "summary"
		if next["op"] == "codex_read" && summary["turnId"] != nil {
			params["turnId"] = summary["turnId"]
		}
		summary["next"] = next
	}
	if summary["next"] == nil {
		summary["next"] = complete
	}
	return summary
}

func summarizeTaskToolErrors(toolErrors []any) []object {
	limit := min(5, len(toolErrors))
	summary := make([]object, 0, limit)
	for _, step := range toolErrors[:limit] {
		info := field(step, "tool_info")
		row := object{
			"tool_name": boundedTaskText(nonemptyTaskText(text(step, "tool_name"), text(info, "name")), 128),
			"state":     boundedTaskText(text(step, "state"), 32),
		}
		if index, ok := taskInt(field(step, "step_index")); ok {
			row["step_index"] = index
		}
		if issue := firstTaskValue(field(info, "error"), field(step, "error")); issue != nil {
			row["error"] = boundedTaskText(nonemptyTaskText(text(issue, "message"), contentOfTaskValue(issue), wire(issue)), 512)
		}
		summary = append(summary, row)
	}
	return summary
}

func addCodexTaskSummaryEvidence(ctx context.Context, thread string, value object, turn any) error {
	items := arr(field(turn, "items"))
	value["files"] = nil
	if files := nativeReviewFiles(items); files != nil {
		value["files"] = files
	}
	recoverCodexTaskResponse(value, items)
	turnID := str(dispatchFirstString(field(turn, "id"), value["turnId"]))
	if turnID == "" {
		return addTaskSummaryContinuation(value)
	}
	baseline, _ := load(nativeChangeBaselinePath(thread, turnID))
	git := nativeChangeEvidence(ctx, thread, turnID, text(baseline, "cwd"), isNativeTerminal(turn))
	if git["fallback"] == false {
		files := []object{}
		for _, file := range arr(git["files"]) {
			files = append(files, selectFields(obj(file), "path", "added", "removed"))
		}
		value["files"], value["changeEvidence"], value["attribution"] = files, git["changeEvidence"], git["attribution"]
	} else if decodedTaskList(value["files"]) == nil {
		value["changeEvidence"], value["changeCorrection"] = "unavailable: "+text(git, "reason"), git["next"]
	}
	return addTaskSummaryContinuation(value)
}

func recoverCodexTaskResponse(value object, items []any) {
	state, _ := parseTurnWaitState(text(value, "state"))
	if current, resume := field(value["finalResponse"], "itemId").(string); state.terminal() || resume {
		value["finalResponse"] = nil
		for _, item := range slices.Backward(items) {
			if field(item, "type") != "agentMessage" || state.terminal() && field(item, "phase") == "commentary" ||
				!state.terminal() && field(item, "id") != current {
				continue
			}
			value["finalResponse"] = field(item, "text")
			break
		}
	}
}

func addAgentTaskSummaryEvidence(value object) error {
	if value["state"] == nil {
		if status, known := value["status"].(string); known {
			value["state"], value["recordedStatus"] = status, status
		}
	}
	if err := recoverAgentTaskResponse(value); err != nil {
		return err
	}
	return addTaskSummaryContinuation(value)
}

func recoverAgentTaskResponse(value object) error {
	if tail, hasOutput := value["finalResponse"].(string); value["outputTruncated"] == true && hasOutput {
		turn := value["turnId"]
		var output strings.Builder
		var selected, found bool
		err := visitEventArchive(text(value, "taskId"), func(row any) error {
			method, params := field(row, "method"), field(row, "params")
			if method == "arc/user" {
				selected = field(params, "turnId") == turn
				found = found || selected
			}
			if !selected {
				return nil
			}
			switch method {
			case "session/update":
				update := field(field(params, "params"), "update")
				part := field(update, "content")
				if field(update, "sessionUpdate") == "agent_message_chunk" && field(part, "type") == "text" {
					output.WriteString(text(part, "text"))
				}
			case "step_update":
				update := field(params, "step_update")
				if field(update, "step_type") == "agent_response" {
					output.WriteString(text(update, "text_delta"))
				}
			case "result":
				if response := text(field(params, "result"), "response"); response != "" {
					output.Reset()
					output.WriteString(response)
				}
			case "message_update":
				update := field(params, "assistantMessageEvent")
				if field(update, "type") == "text_delta" {
					output.WriteString(text(update, "delta"))
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if !found || !strings.HasSuffix(output.String(), tail) {
			return errors.New("FINAL_RESPONSE_UNAVAILABLE: The selected turn's complete message could not be recovered from its event archive")
		}
		value["finalResponse"] = output.String()
	}
	return nil
}

func addTaskSummaryContinuation(value object) error {
	if response := waitResponseText(value); utf8.RuneCountInString(response) > 800 {
		next, err := textContinuation(response)
		if err != nil {
			return err
		}
		value["finalResponseNext"] = next
	}
	return nil
}

func taskFinalResponse(value object) (string, bool) {
	if response, ok := value["finalResponse"].(string); ok {
		return response, true
	}
	response, ok := field(value["finalResponse"], "text").(string)
	return response, ok
}

type cliFinalResponseKey struct{}

func cliExportsFinalResponse(ctx context.Context) bool {
	return ctx.Value(cliFinalResponseKey{}) == true
}

func writeCLIResponse(destination, output string) error {
	if uuid.Validate(output) != nil {
		return errors.New("FINAL_RESPONSE_UNAVAILABLE: The operation returned no final response to export")
	}
	data, err := os.ReadFile(filepath.Join(root(), "outputs", output+".txt"))
	if err != nil {
		return err
	}
	if !utf8.Valid(data) {
		return errors.New("FINAL_RESPONSE_UNAVAILABLE: The final response is not valid UTF-8")
	}
	parent := filepath.Dir(destination)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(parent, ".arc-response-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return platform.ReplaceFile(file.Name(), destination)
}
