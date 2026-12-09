package core

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

func taskInt(value any) (int64, bool) {
	switch value := value.(type) {
	case json.Number:
		n, err := value.Int64()
		return n, err == nil
	case int:
		return int64(value), true
	case int64:
		return value, true
	case uint64:
		if value <= 1<<63-1 {
			return int64(value), true
		}
	}
	return 0, false
}

func taskExitCode(raw any, output string) (int64, bool) {
	for _, key := range []string{"exitCode", "exit_code"} {
		for _, value := range []any{field(raw, key), field(field(raw, "details"), key)} {
			if code, ok := taskInt(value); ok {
				return code, true
			}
		}
	}
	for _, line := range slices.Backward(strings.Split(output, "\n")) {
		for _, marker := range []string{"Process exited with code ", "Command exited with code ", "Exit code: ", "exit code: ", "Exit Code: "} {
			if raw, ok := strings.CutPrefix(strings.TrimSpace(line), marker); ok {
				if code, err := strconv.ParseInt(strings.TrimRight(strings.TrimSpace(raw), "."), 10, 64); err == nil {
					return code, true
				}
			}
		}
	}
	return 0, false
}

func trackedToolKind(kind, name string, input any) (string, string) {
	switch kind {
	case "execute":
		return "command", ""
	case "read", "search":
		return "file", "read"
	case "edit":
		return "file", "edit"
	case "delete", "move":
		return "file", ""
	case "", "other":
	default:
		return "tool", ""
	}
	name = strings.ToLower(name)
	if index := strings.LastIndexAny(name, "/.:"); index >= 0 {
		name = name[index+1:]
	}
	if index := strings.LastIndex(name, "__"); index >= 0 {
		name = name[index+2:]
	}
	_, command := field(input, "command").(string)
	_, cmd := field(input, "cmd").(string)
	if command || cmd || slices.Contains([]string{"bash", "shell", "exec_command", "run_command", "terminal"}, name) {
		return "command", ""
	}
	switch name {
	case "read", "read_file", "readfile", "cat", "glob", "grep",
		"view_file", "view_file_outline", "view_code_item", "grep_search", "find_by_name", "list_dir", "fast_batch_search":
		return "file", "read"
	case "write", "write_file", "writefile", "write_to_file":
		return "file", "write"
	case "create", "create_file":
		return "file", "create"
	case "edit", "edit_file", "editfile", "apply_patch", "str_replace", "multiedit",
		"replace_file_content", "multi_replace_file_content", "sed_file", "notebook_edit":
		return "file", "edit"
	}
	if _, ok := field(input, "file_path").(string); ok {
		return "file", ""
	}
	return "tool", ""
}

func parseTrackedInput(value any) any {
	if raw, ok := value.(string); ok {
		var result any
		if unmarshalJSON([]byte(raw), &result) == nil {
			return result
		}
	}
	return value
}

func normalizeTrackedInput(row object, value, locations any) {
	input := obj(parseTrackedInput(value))
	for _, keys := range [][]string{{"command", "command", "cmd"}, {"cwd", "cwd", "workdir"}, {"path", "file_path", "path", "filePath"}} {
		for _, key := range keys[1:] {
			if value, ok := input[key].(string); ok {
				row[keys[0]] = boundedTaskText(value, taskSummaryBytes)
				break
			}
		}
	}
	paths := []string{}
	addPath := func(value any) {
		if path, ok := value.(string); ok && len(paths) < 100 {
			path = boundedTaskText(path, taskSummaryBytes)
			if !slices.Contains(paths, path) {
				paths = append(paths, path)
			}
		}
	}
	addPath(row["path"])
	for _, path := range arr(input["paths"]) {
		addPath(path)
	}
	for _, location := range arr(locations) {
		addPath(field(location, "path"))
	}
	if len(paths) > 0 {
		row["path"], row["paths"] = paths[0], paths
	}
	edits := arr(input["edits"])
	if edits == nil {
		edits = []any{input}
	}
	changes := []object{}
	for _, edit := range edits[:min(100, len(edits))] {
		old := firstTaskValue(field(edit, "old_string"), field(edit, "oldText"))
		next := firstTaskValue(field(edit, "new_string"), field(edit, "newText"))
		if next == nil && (row["operation"] == "write" || row["operation"] == "create") {
			next = field(edit, "content")
		}
		if old == nil && next == nil {
			continue
		}
		change := object{}
		if old != nil {
			change["oldText"] = summarizeTaskValue(old)
		}
		if next != nil {
			change["newText"] = summarizeTaskValue(next)
		}
		changes = append(changes, change)
	}
	if len(changes) > 0 {
		row["edits"] = changes
	}
}

func trackedFileChange(change any) object {
	row := object{"path": boundedTaskText(text(change, "path"), taskSummaryBytes), "operation": nil}
	if op := map[string]string{"add": "create", "update": "edit", "delete": "delete"}[text(field(change, "kind"), "type")]; op != "" {
		row["operation"] = op
	}
	if diff := text(change, "diff"); diff != "" {
		row["diff"] = summarizeTaskValue(diff)
		hunk, known := false, false
		added, removed := 0, 0
		for line := range strings.Lines(diff) {
			switch {
			case strings.HasPrefix(line, "@@ "):
				hunk, known = true, true
			case strings.HasPrefix(line, "diff --git "):
				hunk = false
			case hunk && strings.HasPrefix(line, "+"):
				added++
			case hunk && strings.HasPrefix(line, "-"):
				removed++
			}
		}
		if known {
			row["added"], row["removed"] = added, removed
		}
	}
	return row
}

func (t *taskTimeline) tool(update any, at string) {
	id := text(update, "toolCallId")
	if id == "" {
		t.Partial = true
		return
	}
	t.ToolObserved = true
	status := text(update, "status")
	switch status {
	case "in_progress", "inProgress":
		status = "running"
	case "pending", "running", "completed", "failed", "cancelled", "unknown":
	default:
		_, prior := t.existing(id)
		status = nonemptyTaskText(text(prior, "status"), "running")
	}
	row := t.entry(id, "tool", status)
	if duration, ok := taskInt(field(update, "durationMs")); ok {
		row["durationMs"] = duration
	}
	raw := field(update, "rawInput")
	input := parseTrackedInput(raw)
	if input != nil || field(update, "kind") != nil || field(update, "title") != nil {
		name := firstTaskText(field(update, "title"), field(update, "name"))
		kind, op := trackedToolKind(text(update, "kind"), name, input)
		if kind != "tool" || row["type"] == "tool" {
			row["type"] = kind
		}
		if op != "" {
			row["operation"] = op
		}
		if name != "" {
			row["title"] = boundedTaskText(name, taskSummaryBytes)
		}
		if input != nil {
			row["input"] = summarizeTaskValue(raw)
		}
		normalizeTrackedInput(row, input, field(update, "locations"))
		if row["command"] == nil && kind == "command" && name != "" {
			row["command"] = row["title"]
		}
	}
	if row["type"] == "command" && row["cwd"] == nil {
		if cwd, ok := t.Info["project"].(string); ok {
			row["cwd"] = boundedTaskText(cwd, taskSummaryBytes)
		}
	}
	output := field(update, "rawOutput")
	if output != nil || field(update, "content") != nil {
		visible := nonemptyTaskText(contentOfTaskValue(field(update, "content")), contentOfTaskValue(output))
		if visible == "" && output != nil {
			visible = wire(output)
		}
		row["output"] = summarizeTaskValue(visible)
		if code, ok := taskExitCode(output, ""); ok {
			row["exitCode"], row["exitCodeSource"] = code, "rawOutput"
		} else if row["exitCodeSource"] != "rawOutput" {
			if code, ok := taskExitCode(nil, visible); ok {
				row["exitCode"], row["exitCodeSource"] = code, "output"
			}
		}
	}
	t.put(row, at)
}
