package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

const antigravityDesktopProtocol = "antigravity-agentapi"

func resolveWindowsAgentAPIWrapper(path string) string {
	if operatingSystem != "windows" {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".bat" && ext != ".cmd" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 4096 {
		return ""
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "@echo") || strings.HasPrefix(strings.ToLower(trimmed), "rem ") {
			continue
		}
		var candidate, rest string
		if strings.HasPrefix(trimmed, "\"") {
			if end := strings.IndexByte(trimmed[1:], '"'); end > 0 {
				candidate = trimmed[1 : 1+end]
				rest = strings.TrimSpace(trimmed[2+end:])
			}
		} else if fields := strings.Fields(trimmed); len(fields) >= 2 {
			candidate = fields[0]
			rest = strings.Join(fields[1:], " ")
		}
		if candidate == "" || !filepath.IsAbs(candidate) || !strings.EqualFold(filepath.Ext(candidate), ".exe") {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(rest), "agentapi") {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return ""
}

func antigravityAgentAPIBinary() string {
	if path, found := os.LookupEnv("ARC_ANTIGRAVITY_AGENTAPI"); found {
		resolved := discoverAgentExecutable(path)
		if exe := resolveWindowsAgentAPIWrapper(resolved); exe != "" {
			return exe
		}
		return resolved
	}
	home, homeErr := os.UserHomeDir()
	if operatingSystem == "windows" {
		var wrapper string
		if homeErr == nil {
			base := filepath.Join(home, ".gemini", "antigravity", "bin", "agentapi")
			if exe := discoverAgentExecutable(base + ".exe"); exe != "" {
				return exe
			}
			wrapper = discoverAgentExecutable(base)
			if exe := resolveWindowsAgentAPIWrapper(wrapper); exe != "" {
				return exe
			}
		}
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			if path := discoverAgentExecutable(filepath.Join(local, "Programs", "antigravity", "resources", "bin", "language_server.exe")); path != "" {
				return path
			}
		}
		if wrapper != "" {
			return wrapper
		}
		return discoverAgentExecutable("agentapi")
	}
	if homeErr == nil {
		if path := discoverAgentExecutable(filepath.Join(home, ".gemini", "antigravity", "bin", "agentapi")); path != "" {
			return path
		}
	}
	if path := discoverAgentExecutable("/Applications/Antigravity.app/Contents/Resources/bin/language_server"); path != "" {
		return path
	}
	return discoverAgentExecutable("agentapi")
}

func antigravityAgentAPI(binary string) bool {
	if binary == "" {
		return false
	}
	stem := strings.TrimSuffix(filepath.Base(binary), filepath.Ext(binary))
	return stem == "agentapi" || stem == "language_server" ||
		binary == os.Getenv("ARC_ANTIGRAVITY_AGENTAPI") || binary == antigravityAgentAPIBinary()
}

func antigravityEnvWithOverrides(base []string, overrides map[string]string) []string {
	matchKey := func(a, b string) bool {
		if operatingSystem == "windows" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	env := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		key, _, hasEq := strings.Cut(entry, "=")
		replaced := false
		if hasEq {
			for k := range overrides {
				if matchKey(key, k) {
					replaced = true
					break
				}
			}
		}
		if !replaced {
			env = append(env, entry)
		}
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	return env
}

func antigravityLiveDaemonEnvs() []map[string]string {
	if strings.TrimSpace(os.Getenv("ANTIGRAVITY_LS_ADDRESS")) != "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	seen := map[string]bool{}
	var envs []map[string]string
	for _, record := range antigravityDaemonRecords(home) {
		if record.httpPort == 0 {
			continue
		}
		addr := fmt.Sprintf("127.0.0.1:%d", record.httpPort)
		key := addr + "\x00" + record.csrf
		if seen[key] {
			continue
		}
		seen[key] = true
		envs = append(envs, map[string]string{
			"ANTIGRAVITY_LS_ADDRESS": addr,
			"ANTIGRAVITY_CSRF_TOKEN": record.csrf,
		})
	}
	return envs
}

func antigravityErrorDetail(output, stderr []byte) string {
	var parsed object
	if len(output) > 0 && decodeObject(output, &parsed) == nil {
		if msg := strings.TrimSpace(text(parsed, "error")); msg != "" {
			return msg
		}
		if msg := strings.TrimSpace(text(parsed["response"], "error")); msg != "" {
			return msg
		}
		if parsed["error"] != nil || field(parsed["response"], "error") != nil {
			return wire(parsed)
		}
	}
	if msg := strings.TrimSpace(decodeCommandOutput(stderr)); msg != "" {
		return msg
	}
	return strings.TrimSpace(decodeCommandOutput(output))
}

func antigravityMetadataNotFound(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "not found") || strings.Contains(lower, "not_found") || strings.Contains(lower, "notfound")
}

func antigravityCallOnce(ctx context.Context, binary string, extra map[string]string, args ...string) (object, error) {
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	callArgs := args
	if strings.TrimSuffix(filepath.Base(binary), filepath.Ext(binary)) == "language_server" {
		callArgs = append([]string{"agentapi"}, args...)
	}
	command := nativeCommand(wait, binary, callArgs...)
	overrides := map[string]string{
		"PATH": strings.Join(nativeAgentSearchPaths(), string(os.PathListSeparator)),
	}
	for k, v := range extra {
		overrides[k] = v
	}
	command.Env = antigravityEnvWithOverrides(command.Environ(), overrides)
	if err := applyNativeAgentProxy(wait, command); err != nil {
		return nil, err
	}
	output, err := command.Output()
	if errors.Is(wait.Err(), context.DeadlineExceeded) {
		return nil, errors.New("ANTIGRAVITY_AGENTAPI_TIMEOUT")
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if detail := antigravityErrorDetail(output, exit.Stderr); detail != "" {
				return nil, fmt.Errorf("ANTIGRAVITY_AGENTAPI_FAILED: %s", detail)
			}
		}
		return nil, fmt.Errorf("ANTIGRAVITY_AGENTAPI_FAILED: %w", err)
	}
	var response object
	if decodeObject(output, &response) != nil {
		return nil, errors.New("ANTIGRAVITY_AGENTAPI_INVALID_RESPONSE")
	}
	if response["error"] != nil || field(response["response"], "error") != nil {
		return nil, errors.New("ANTIGRAVITY_AGENTAPI_FAILED: " + wire(response))
	}
	return response, nil
}

func antigravityCall(ctx context.Context, binary string, args ...string) (object, error) {
	candidates := antigravityLiveDaemonEnvs()
	if len(candidates) == 0 {
		return antigravityCallOnce(ctx, binary, nil, args...)
	}
	var lastErr, notFoundErr error
	for _, env := range candidates {
		response, err := antigravityCallOnce(ctx, binary, env, args...)
		if err == nil {
			return response, nil
		}
		lastErr = err
		if antigravityMetadataNotFound(err) && notFoundErr == nil {
			notFoundErr = err
		}
	}
	if notFoundErr != nil {
		return nil, notFoundErr
	}
	return nil, lastErr
}

func antigravityMetadata(ctx context.Context, binary, session string) (object, error) {
	if _, err := uuid.Parse(session); err != nil {
		return nil, errors.New("INVALID_ANTIGRAVITY_SESSION")
	}
	result, err := antigravityCall(ctx, binary, "get-conversation-metadata", session)
	if err != nil {
		if antigravityMetadataNotFound(err) {
			return nil, errors.New("CLAUDE_SESSION_NOT_FOUND: Antigravity conversation metadata unavailable")
		}
		return nil, err
	}
	item := obj(field(result["response"], "conversationMetadata"))
	if obj(item["metadata"]) == nil {
		return nil, errors.New("CLAUDE_SESSION_NOT_FOUND: Antigravity conversation metadata missing")
	}
	return item, nil
}

func antigravitySend(ctx context.Context, binary, session, body string, notification bool) (object, error) {
	if _, err := antigravityMetadata(ctx, binary, session); err != nil {
		return nil, err
	}
	args := []string{"send-message"}
	if notification {
		args = append(args, "--title=ARC Notification")
	}
	result, err := antigravityCall(ctx, binary, append(args, session, body)...)
	if err != nil {
		return nil, err
	}
	if field(field(result["response"], "sendMessage"), "recipientId") != session {
		return nil, errors.New("ANTIGRAVITY_RECIPIENT_MISMATCH")
	}
	return result, nil
}

func submitAntigravityDesktop(ctx context.Context, r operationRequest, row, task object, binary string) (object, error) {
	options := obj(field(task["configured"], "options"))
	if text(options, "effort") != "" || nonemptyTaskText(text(options, "mode"), "accept-edits") != "accept-edits" {
		return nil, errors.New("UNSUPPORTED_DISPATCH_CONFIGURATION: agentapi supports model selection on create; effort and mode require agy")
	}
	taskID, session := text(task, "taskId"), text(task, "sessionId")
	turn := id()
	args := obj(row["arguments"])
	row["turnId"] = turn
	if err := agentReceiptCheckpoint(ctx, row, "submitting"); err != nil {
		return nil, err
	}
	baseline := captureNativeChangeBaseline(ctx, text(task, "cwd"))
	task["coordination"] = coordinationDispatchAdvisory(ctx, currentOrigin(ctx), baseline)
	task["turnId"], task["runtimeSource"], task["agentapiBinary"] = turn, antigravityDesktopProtocol, binary
	task["processState"], task["status"] = "running", "idle"
	task["metadata"] = nativeAntigravityFacts(task, "agentapi")
	dispatch := object{"model": field(task["configured"], "model"), "options": options, "reason": args["reason"], "submittedAt": now()}
	if r.name == "agent_send" {
		dispatch["trigger"] = dispatchSendTrigger(args)
	}
	task["dispatch"] = dispatch
	if err := recordAgentDispatch(ctx, task, args, r.name); err != nil {
		return nil, err
	}
	if err := recordNativeChangeBaseline(taskID, turn, baseline); err != nil {
		recordLog("WARN", err.Error(), nil)
	}
	if err := saveNativeAgentTask(task); err != nil {
		return nil, err
	}
	prompt := text(args, "prompt")
	if session != "" {
		if _, err := antigravitySend(ctx, binary, session, prompt, false); err != nil {
			return nil, err
		}
	} else {
		arguments := []string{"new-conversation"}
		if model := text(dispatch, "model"); model != "" {
			arguments = append(arguments, "--model="+model)
		}
		if title, exists := task["title"].(string); exists {
			arguments = append(arguments, "--title="+title)
		}
		result, err := antigravityCall(ctx, binary, append(arguments, prompt)...)
		if err != nil {
			return nil, err
		}
		session = text(field(result["response"], "newConversation"), "conversationId")
		if session == "" {
			return nil, errors.New("ANTIGRAVITY_CONVERSATION_ID_MISSING")
		}
		if _, err := uuid.Parse(session); err != nil {
			return nil, errors.New("INVALID_ANTIGRAVITY_SESSION")
		}
	}
	task["sessionId"], task["updatedAt"] = session, now()
	metadata := obj(task["metadata"])
	metadata["submission"], metadata["completionObserved"] = "accepted", false
	if err := recordAgentDispatchSubmission(task); err != nil {
		return nil, err
	}
	if err := recordAgentDispatchObservation(ctx, task, "accepted"); err != nil {
		return nil, err
	}
	if err := saveNativeAgentTask(task); err != nil {
		return nil, err
	}
	recordNotificationBindingFailure(row, bindNotification(ctx, args, taskID, turn, text(task, "cwd"),
		object{"op": r.name, "at": row["createdAt"], "requestId": row["requestId"]}))
	return object{"taskId": taskID, "turnId": turn, "sessionId": session, "status": task["status"], "dispatch": dispatch,
		"promptSubmitted": true, "submitted": true, "completionObserved": false}, nil
}

func init() {
	notificationAntigravitySend = func(ctx context.Context, target, body string) error {
		binary := antigravityAgentAPIBinary()
		if binary == "" {
			return errors.New("ANTIGRAVITY_AGENTAPI_NOT_FOUND")
		}
		_, err := antigravitySend(ctx, binary, strings.TrimPrefix(target, "antigravity_"), body, true)
		return err
	}
}
