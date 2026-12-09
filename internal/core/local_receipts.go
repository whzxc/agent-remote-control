package core

import (
	"context"
	"os"
	"strings"
)

const antigravityReceiptChannel = "antigravity-session"
const localReceiptCallerHint = "Install the ARC Antigravity plugin with arc cli plugin install antigravity, or dispatch with arc cli from your Antigravity conversation."

func localSourceCredential(source any) bool {
	return field(field(source, "credential"), "type") == "local"
}

func localAntigravitySource(source any) bool {
	return localSourceCredential(source) && field(source, "ingressId") == "local-antigravity"
}

func localNotificationSourceID(source string) bool {
	authority, err := readSourceAuthority(source)
	return err == nil && localSourceCredential(authority)
}

func localCallerOperation(op string) bool {
	switch op {
	case "codex_create", "codex_send", "agent_create", "agent_send", "coordination_session", "message_route":
		return true
	}
	return false
}

func antigravityConversationTarget(conversation string) string {
	target, err := notificationSessionID("antigravity_" + conversation)
	if err != nil {
		return ""
	}
	return target
}

func explicitAntigravityNotificationTarget(notify any) string {
	raw := text(notify, "target")
	if target, err := notificationSessionID(raw); err == nil && notificationTargetChannel(target) == antigravityReceiptChannel {
		return target
	}
	if field(notify, "channel") == antigravityReceiptChannel {
		return antigravityConversationTarget(raw)
	}
	return ""
}

func localAntigravityCallerTarget(caller any) string {
	if field(caller, "agent") != "antigravity" {
		return ""
	}
	return antigravityConversationTarget(text(caller, "conversationId"))
}

func localAutoReceipt(bind object) bool {
	if bind["localReceipt"] == true {
		return true
	}
	return bind["channel"] == antigravityReceiptChannel && bind["device"] == nil && bind["peerController"] == nil &&
		localNotificationSourceID(text(bind, "sourceId"))
}

func localDispatchReceiptRoute(ctx context.Context, origin, args object, op string) (bool, string) {
	if !localCallerOperation(op) || args["_device"] != nil || !localNotificationSourceID(text(origin, "sourceId")) {
		return false, ""
	}
	target := localAntigravityCallerTarget(ctx.Value(&localControlCallerKey))
	if target == "" {
		target = explicitAntigravityNotificationTarget(args["notify"])
	}
	local := target != "" || origin["ingressId"] == "local-antigravity"
	if local && args["purpose"] == "self-test" {
		target = ""
	}
	return local, target
}

func localReceiptProjection(target, reason string, settings object, transportReady bool) object {
	status, hint := "unavailable", ""
	switch {
	case reason == "self-test":
		status = "suppressed"
	case settings["notificationsEnabled"] == false:
		status, reason = "suppressed", "disabled"
	case target == "":
		reason, hint = "caller-unavailable", localReceiptCallerHint
	case !transportReady:
		reason = "transport-unavailable"
	default:
		status, reason = "ready", ""
	}
	result := object{"mode": "local-auto", "push": status}
	if reason != "" {
		result["reason"] = reason
	}
	if target != "" {
		result["target"] = target
	}
	if hint != "" {
		result["hint"] = hint
	}
	return result
}

func localAntigravityTransportReady() bool {
	return antigravityAgentAPIBinary() != "" && (len(antigravityLiveDaemonEnvs()) != 0 ||
		strings.TrimSpace(os.Getenv("ANTIGRAVITY_LS_ADDRESS")) != "" || os.Getenv("ARC_ANTIGRAVITY_AGENTAPI") != "")
}

func localNotificationTransportFailure(err error) bool {
	message := strings.ToLower(err.Error())
	for _, detail := range []string{"connection refused", "connection reset", "failed to connect", "cannot connect", "could not connect", "error sending request", "broken pipe", "transport", "unavailable", "timeout", "deadline exceeded", "csrf"} {
		if strings.Contains(message, detail) {
			return true
		}
	}
	return false
}

func localNotificationBackoff(failures uint64) int64 {
	return int64(min(2<<min(max(failures, 1)-1, 4), 20))
}
