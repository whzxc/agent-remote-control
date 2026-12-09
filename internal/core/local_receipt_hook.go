package core

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const localHookRoute = "cli/local-hook/antigravity"
const localHookTTL = 15 * time.Second

type generatedReceiptIDKey struct{}

type localHookCall struct {
	fingerprint, callID, conversation string
	expires                           time.Time
}

type localHookCalls struct {
	sync.Mutex
	pending []localHookCall
}

func localHookFingerprint(envelope any, generatedReceiptID string) string {
	if !localCallerOperation(text(envelope, "op")) {
		return ""
	}
	args := obj(field(envelope, "args"))
	if args == nil {
		args = object{}
	}
	request := text(envelope, "requestId")
	if request == "" || request == generatedReceiptID {
		request = text(args, "requestId")
	}
	if request != "" && args["requestId"] == request {
		args = maps.Clone(args)
		delete(args, "requestId")
	}
	return hash([]byte(wire([]any{text(envelope, "op"), request, args})))
}

func (h *localHookCalls) prune(now time.Time) {
	h.pending = slices.DeleteFunc(h.pending, func(call localHookCall) bool { return !now.Before(call.expires) })
}

func (h *localHookCalls) add(fingerprint, callID, conversation string) {
	h.Lock()
	defer h.Unlock()
	now := time.Now()
	h.prune(now)
	if len(h.pending) >= 256 {
		h.pending = slices.Delete(h.pending, 0, 1)
	}
	h.pending = append(h.pending, localHookCall{fingerprint, callID, conversation, now.Add(localHookTTL)})
}

func (h *localHookCalls) take(fingerprint, callID, conversation string) string {
	h.Lock()
	defer h.Unlock()
	h.prune(time.Now())
	exact := callID != "" && slices.ContainsFunc(h.pending, func(call localHookCall) bool {
		return call.fingerprint == fingerprint && call.callID == callID
	})
	match := func(call localHookCall) bool {
		return call.fingerprint == fingerprint && (!exact || call.callID == callID) &&
			(conversation == "" || call.conversation == conversation)
	}
	selected := ""
	conflict := false
	for _, call := range h.pending {
		if match(call) {
			conflict = conflict || selected != "" && selected != call.conversation
			selected = call.conversation
		}
	}
	h.pending = slices.DeleteFunc(h.pending, match)
	if conflict {
		return ""
	}
	return selected
}

func antigravityMCPLocalCaller(ctx context.Context, s *service, source requestSource, params object, payload, rpcID any) object {
	if text(params, "name") != "act" || !localAntigravitySource(source.profile) {
		return nil
	}
	generatedReceiptID, _ := ctx.Value(generatedReceiptIDKey{}).(string)
	fingerprint := localHookFingerprint(payload, generatedReceiptID)
	if fingerprint == "" {
		return nil
	}
	meta := params["_meta"]
	conversation := text(meta, "conversationId")
	if conversation == "" {
		conversation = text(meta, "conversation_id")
	}
	callID := text(meta, "toolCallId")
	if callID == "" {
		callID = text(meta, "requestId")
	}
	if callID == "" {
		callID, _ = rpcID.(string)
	}
	if target := antigravityConversationTarget(conversation); target != "" {
		conversation = strings.TrimPrefix(target, "antigravity_")
		s.localHooks.take(fingerprint, callID, conversation)
	} else {
		conversation = s.localHooks.take(fingerprint, callID, "")
	}
	if conversation == "" {
		return nil
	}
	return object{"agent": "antigravity", "conversationId": conversation}
}

func localHookEnvelope(call object) object {
	name := strings.ReplaceAll(text(call, "name"), "-", "_")
	args := obj(call["args"])
	var raw any = args
	switch name {
	case "call_mcp_tool", "mcp_tool":
		server := nonemptyTaskText(text(args, "ServerName"), text(args, "serverName"))
		tool := nonemptyTaskText(text(args, "ToolName"), text(args, "toolName"))
		if (server != localServerName && server != localServerName+"_"+localServerName) || tool != "act" {
			return nil
		}
		raw = firstTaskValue(args["Arguments"], args["arguments"])
	case "mcp_agent_remote_control_act", "mcp_agent_remote_control_agent_remote_control_act":
	default:
		return nil
	}
	if encoded, ok := raw.(string); ok {
		var envelope object
		if decodeObject([]byte(encoded), &envelope) == nil {
			return envelope
		}
	}
	return obj(raw)
}

func runAntigravityLocalHook(ctx context.Context, stdin io.Reader, stdout io.Writer) int {
	var input object
	reader := json.NewDecoder(io.LimitReader(stdin, 16<<20))
	reader.UseNumber()
	if reader.Decode(&input) == nil {
		call := obj(input["toolCall"])
		fingerprint := localHookFingerprint(localHookEnvelope(call), "")
		if target := antigravityConversationTarget(text(input, "conversationId")); fingerprint != "" && target != "" {
			wait, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer cancel()
			if conn, hello, err := attachPrivate(wait, "core"); err == nil {
				defer conn.Close()
				_, _ = privateRequest(wait, conn, hello, localHookRoute, http.MethodPost, object{
					"fingerprint": fingerprint, "callId": text(call, "id"), "conversationId": strings.TrimPrefix(target, "antigravity_"),
				})
			}
		}
	}
	_ = outputLine(stdout, `{"decision":"allow"}`)
	return 0
}

func init() {
	registerRoute(http.MethodPost, localHookRoute, func(_ context.Context, s *service, body object, _ []string) (any, error) {
		fingerprint, callID := text(body, "fingerprint"), text(body, "callId")
		if target := antigravityConversationTarget(text(body, "conversationId")); target != "" && len(fingerprint) == 64 && len(callID) <= 256 {
			s.localHooks.add(fingerprint, callID, strings.TrimPrefix(target, "antigravity_"))
		}
		return object{}, nil
	})
}
