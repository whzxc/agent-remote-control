package core

import (
	"slices"
	"strings"
)

func (t *taskTimeline) resolve(request any, at string) {
	id := "interaction:" + wire(request)
	if _, row := t.existing(id); row != nil {
		t.put(t.entry(id, "interaction", "completed"), at)
	}
}

func (t *taskTimeline) answered(request, response any) {
	params := field(request, "params")
	id := "interaction:" + wire(field(request, "id"))
	if _, row := t.existing(id); row == nil || row["turnId"] != field(params, "turnId") {
		id = "interaction:history:" + hash([]byte(wire([]any{field(request, "backendSession"), field(params, "turnId"), field(request, "id")})))
	}
	row := t.entry(id, "interaction", "completed")
	if row["interaction"] == nil {
		kind := "question"
		if strings.Contains(text(request, "method"), "Approval") {
			kind = "permission"
		}
		questions := arr(field(params, "questions"))
		var question any
		if len(questions) > 0 {
			question = field(questions[0], "question")
		}
		title := firstTaskText(field(params, "question"), field(params, "title"), question, field(params, "command"), "Interaction")
		row["interaction"] = object{"kind": kind, "method": field(request, "method"), "summary": title, "questions": field(params, "questions")}
	}
	row["turnId"], row["response"] = field(params, "turnId"), response
	t.put(row, text(response, "resolvedAt"))
}

func (t *taskTimeline) enrichPermission(msg object) {
	params := obj(msg["params"])
	if params == nil {
		params = object{}
		msg["params"] = params
	}
	call := obj(params["toolCall"])
	if call == nil {
		call = object{}
		params["toolCall"] = call
	}
	if call["toolCallId"] == nil && params["toolCallId"] != nil {
		call["toolCallId"] = params["toolCallId"]
	}
	if _, row := t.existing(text(call, "toolCallId")); row != nil {
		for _, key := range []string{"command", "path", "title"} {
			if call[key] == nil && row[key] != nil {
				call[key] = row[key]
			}
		}
	}
}

func (t *taskTimeline) syncInteractions(requests []object, at string) {
	ids := map[string]bool{}
	for _, request := range requests {
		params := obj(request["params"])
		turn := text(params, "turnId")
		if trackedTurnEnded(t.lifecycle(turn)) || trackedTurnEnded(request["turnStatus"]) {
			continue
		}
		id := "interaction:" + wire(request["id"])
		ids[id] = true
		_, item := t.existing(text(params, "itemId"))
		title := nonemptyTaskText(text(params, "command"), text(params, "path"), text(params, "reason"), text(params, "title"), text(params, "question"))
		if title == "" {
			title = "Interaction required"
			if item != nil {
				title = text(item, "command")
			}
		}
		kind := "question"
		if strings.Contains(text(request, "method"), "Approval") {
			kind = "permission"
		}
		var questions any
		if list := arr(params["questions"]); list != nil {
			rows := []any{}
			for _, raw := range list {
				row := sanitizeTaskValue(raw)
				if flag, ok := field(raw, "isSecret").(bool); ok {
					obj(row)["isSecret"] = flag
				}
				rows = append(rows, row)
			}
			questions = rows
		}
		row := object{"kind": kind, "summary": boundedTaskText(title, taskSummaryBytes), "request": summarizeTaskValue(params),
			"method": request["method"], "questions": questions, "respond": request["next"], "canRespond": request["canRespond"], "preview": sanitizeTaskValue(params["diff"])}
		for _, key := range []string{"options", "command", "path", "cwd", "reason"} {
			row[key] = sanitizeTaskValue(params[key])
		}
		t.put(object{"id": id, "type": "interaction", "status": "pending", "turnId": turn, "interaction": row}, at)
	}
	for _, row := range slices.Clone(t.Entries) {
		id := text(row, "id")
		if row["type"] == "interaction" && row["status"] == "pending" && !ids[id] {
			t.put(t.entry(id, "interaction", "completed"), at)
		}
	}
}
