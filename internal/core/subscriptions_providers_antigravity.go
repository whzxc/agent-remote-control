package core

import (
	"cmp"
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/whzxc/agent-remote-control/internal/platform"
)

type antigravityDaemonRecord struct {
	httpPort  uint16
	httpsPort uint16
	csrf      string
	modTime   time.Time
	path      string
}

func antigravityDaemonRecords(home string) []antigravityDaemonRecord {
	var records []antigravityDaemonRecord
	for _, root := range []string{".gemini/antigravity/daemon", ".gemini/antigravity-cli/daemon"} {
		dir := filepath.Join(home, root)
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".json" {
				continue
			}
			full := filepath.Join(dir, entry.Name())
			daemon, err := load(full)
			if err != nil {
				continue
			}
			pid := uintOr(field(daemon, "pid"), 0)
			csrf := text(daemon, "csrfToken")
			if pid == 0 || pid > 1<<31-1 || strings.TrimSpace(csrf) == "" || platform.ProcessStart(int(pid)) == "" {
				continue
			}
			httpPort := uintOr(field(daemon, "httpPort"), 0)
			httpsPort := uintOr(field(daemon, "httpsPort"), 0)
			var record antigravityDaemonRecord
			if httpPort > 0 && httpPort <= 65535 {
				record.httpPort = uint16(httpPort)
			}
			if httpsPort > 0 && httpsPort <= 65535 {
				record.httpsPort = uint16(httpsPort)
			}
			if record.httpPort == 0 && record.httpsPort == 0 {
				continue
			}
			record.csrf, record.path = csrf, full
			if info, err := entry.Info(); err == nil {
				record.modTime = info.ModTime()
			}
			records = append(records, record)
		}
	}
	slices.SortFunc(records, func(a, b antigravityDaemonRecord) int {
		if c := b.modTime.Compare(a.modTime); c != 0 {
			return c
		}
		return cmp.Compare(a.path, b.path)
	})
	return records
}

type antigravityQuotaEndpoint struct {
	scheme string
	port   uint16
	csrf   string
}

func antigravityQuotaEndpoints(home string) []antigravityQuotaEndpoint {
	var endpoints []antigravityQuotaEndpoint
	for _, record := range antigravityDaemonRecords(home) {
		for _, item := range []struct {
			scheme string
			port   uint16
		}{{"http", record.httpPort}, {"https", record.httpsPort}} {
			if item.port == 0 {
				continue
			}
			endpoint := antigravityQuotaEndpoint{item.scheme, item.port, record.csrf}
			if !slices.Contains(endpoints, endpoint) {
				endpoints = append(endpoints, endpoint)
			}
		}
	}
	return endpoints
}

func antigravityQuotaWindows(raw any) []quotaWindow {
	groups := arr(firstTaskValue(field(field(field(raw, "command"), "data"), "groups"),
		field(raw, "groups"), field(field(raw, "response"), "groups")))
	windows := []quotaWindow{}
	for _, group := range groups {
		for _, bucket := range arr(field(group, "buckets")) {
			id := nonemptyTaskText(text(bucket, "bucketId"), text(bucket, "id"))
			pool, label, scope := "gemini", "five_hour", "Gemini"
			switch id {
			case "gemini-5h":
			case "gemini-weekly":
				label = "weekly"
			case "3p-5h":
				pool, scope = "third-party", "Claude / Other"
			case "3p-weekly":
				pool, label, scope = "third-party", "weekly", "Claude / Other"
			default:
				continue
			}
			if slices.ContainsFunc(windows, func(w quotaWindow) bool { return w.ID == id }) {
				continue
			}
			fraction, ok := subscriptionNumber(firstTaskValue(field(bucket, "remainingFraction"), field(bucket, "remaining_fraction")))
			if !ok || fraction > 1 {
				continue
			}
			reset := firstTaskValue(field(bucket, "resetTime"), field(bucket, "reset_time"))
			w, ok := newQuotaWindow(id, pool, label, (1-fraction)*100, quotaResetAfterEpoch(reset))
			if ok {
				w.Scope = &scope
				windows = append(windows, w)
			}
		}
	}
	return windows
}

func legacyAntigravityWindows(value any) []quotaWindow {
	type model struct {
		name     string
		fraction float64
		reset    *string
	}
	models := []model{}
	var walk func(any)
	walk = func(value any) {
		quota := field(value, "quotaInfo")
		if fraction, ok := subscriptionNumber(field(quota, "remainingFraction")); ok && fraction <= 1 {
			for _, key := range []string{"label", "displayName", "model"} {
				if name, ok := field(value, key).(string); ok {
					if name != "" {
						models = append(models, model{name, fraction, quotaResetAfterEpoch(field(quota, "resetTime"))})
					}
					break
				}
			}
		}
		switch value := value.(type) {
		case object:
			for _, key := range keys(value) {
				row := value[key]
				quota := field(row, "quotaInfo")
				if fraction, ok := subscriptionNumber(field(quota, "remainingFraction")); ok && fraction <= 1 && field(row, "label") == nil && field(row, "displayName") == nil && field(row, "model") == nil {
					models = append(models, model{key, fraction, quotaResetAfterEpoch(field(quota, "resetTime"))})
				}
				walk(row)
			}
		case []any:
			for _, row := range value {
				walk(row)
			}
		}
	}
	walk(value)
	windows := []quotaWindow{}
	for _, group := range []struct {
		pool, scope string
		gemini      bool
	}{{"gemini", "Gemini", true}, {"third-party", "Claude / Other", false}} {
		var best *model
		for _, candidate := range models {
			if strings.Contains(strings.ToLower(candidate.name), "gemini") == group.gemini && (best == nil || candidate.fraction < best.fraction) {
				best = &candidate
			}
		}
		if best != nil {
			w, _ := newQuotaWindow(group.pool, group.pool, "five_hour", (1-best.fraction)*100, best.reset)
			w.Scope = &group.scope
			windows = append(windows, w)
		}
	}
	return windows
}

func readAntigravitySubscription(ctx context.Context) (subscriptionReading, string, *subscriptionFailure) {
	reading, failure := readAntigravityDaemonSubscription(ctx)
	if failure == nil || failure.Code != "client-not-running" {
		return reading, "antigravity-daemon", failure
	}
	cli := discoverAntigravityCLI(ctx)
	if cli.err != nil {
		return reading, "", failure
	}
	reading, failure = readAntigravityCLISubscription(ctx, cli.binary)
	return reading, "antigravity-cli", failure
}

func readAntigravityDaemonSubscription(ctx context.Context) (subscriptionReading, *subscriptionFailure) {
	home, err := os.UserHomeDir()
	if err != nil {
		return subscriptionReading{}, subscriptionError("client-not-running")
	}
	// Why: Antigravity's local daemon uses a self-signed loopback cert; disable proxies and redirects so the CSRF header never leaves loopback.
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	return queryAntigravitySubscription(ctx, client, antigravityQuotaEndpoints(home))
}

func runAntigravityCLI(ctx context.Context, binary string, args ...string) (subscriptionProcessOutput, *subscriptionFailure) {
	dir, err := os.MkdirTemp("", "arc-agy-")
	if err != nil {
		return subscriptionProcessOutput{}, subscriptionError("request-failed")
	}
	defer os.RemoveAll(dir)
	cmd, err := launchSubscriptionAgent(ctx, binary, args)
	if err != nil {
		return subscriptionProcessOutput{}, subscriptionError("request-failed")
	}
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	if err := applyNativeAgentProxy(ctx, cmd); err != nil {
		return subscriptionProcessOutput{}, subscriptionError("network-error")
	}
	return executeSubscriptionProcess(ctx, cmd, true)
}

func antigravityCLIOutputText(out subscriptionProcessOutput) string {
	return strings.ToLower(decodeCommandOutput(out.stdout) + "\n" + decodeCommandOutput(out.stderr))
}

func antigravityUsageUnsupported(out subscriptionProcessOutput) bool {
	if out.success {
		return false
	}
	message := antigravityCLIOutputText(out)
	return strings.Contains(message, "usage") && (strings.Contains(message, "unknown command") ||
		strings.Contains(message, "unknown subcommand") || strings.Contains(message, "unrecognized command") ||
		strings.Contains(message, "unrecognized subcommand") || strings.Contains(message, "unexpected argument") ||
		strings.Contains(message, "unexpected positional argument")) ||
		strings.Contains(message, "flag provided but not defined: -json") || strings.Contains(message, "unknown flag: --json")
}

func readAntigravityCLISubscription(ctx context.Context, binary string) (subscriptionReading, *subscriptionFailure) {
	wait, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	out, failure := runAntigravityCLI(wait, binary, "usage", "--json")
	if failure == nil && antigravityUsageUnsupported(out) {
		out, failure = runAntigravityCLI(wait, binary, "-p", "/usage", "--output-format", "json")
	}
	if failure != nil {
		return subscriptionReading{}, failure
	}
	var raw object
	valid := decodeObject(out.stdout, &raw) == nil && raw != nil
	if valid && out.success {
		if windows := antigravityQuotaWindows(raw); len(windows) != 0 {
			return subscriptionReadingFrom(windows, raw)
		}
	}
	message := antigravityCLIOutputText(out)
	switch {
	case strings.Contains(message, "authentication required"), strings.Contains(message, "not logged in"),
		strings.Contains(message, "please sign in"), strings.Contains(message, "sign in to view"):
		return subscriptionReading{}, subscriptionError("credentials-missing")
	case strings.Contains(message, "api key"), strings.Contains(message, "api_key"),
		strings.Contains(message, "api-key"), strings.Contains(message, "no limits"), strings.Contains(message, "no quota"):
		return subscriptionReading{}, subscriptionError("no-limits-reported")
	case !out.success:
		return subscriptionReading{}, subscriptionError("request-failed")
	case !valid:
		return subscriptionReading{}, subscriptionError("invalid-response")
	default:
		return subscriptionReading{}, subscriptionError("no-limits-reported")
	}
}

func queryAntigravitySubscription(ctx context.Context, client *http.Client, endpoints []antigravityQuotaEndpoint) (subscriptionReading, *subscriptionFailure) {
	responded := false
	var planOnly object
	for _, endpoint := range endpoints {
		call := func(method string) (any, *subscriptionFailure) {
			url := fmt.Sprintf("%s://127.0.0.1:%d/exa.language_server_pb.LanguageServerService/%s", endpoint.scheme, endpoint.port, method)
			headers := make(http.Header)
			headers.Set("x-codeium-csrf-token", endpoint.csrf)
			headers.Set("Connect-Protocol-Version", "1")
			return requestSubscriptionJSON(ctx, client, http.MethodPost, url, "", headers, object{"metadata": object{
				"ideName": "antigravity", "extensionName": "antigravity", "ideVersion": "unknown", "locale": "en",
			}})
		}
		var status any
		var statusFailure *subscriptionFailure
		var calls sync.WaitGroup
		calls.Go(func() { status, statusFailure = call("GetUserStatus") })
		summary, summaryFailure := call("RetrieveUserQuotaSummary")
		calls.Wait()
		raw := object{}
		if statusFailure == nil {
			responded = true
			if nested, ok := obj(status)["response"]; ok {
				status = nested
			}
			user, wrapped := obj(status)["userStatus"]
			if !wrapped {
				user = status
			}
			raw["plan"] = field(field(user, "userTier"), "name")
			if !wrapped && obj(field(status, "userTier")) != nil {
				status = object{"userStatus": status}
			}
			raw["status"] = status
		}
		var windows []quotaWindow
		if summaryFailure == nil {
			responded = true
			windows = antigravityQuotaWindows(summary)
			raw["quotaSummary"] = summary
		}
		if len(windows) == 0 && obj(raw["status"]) != nil {
			windows = legacyAntigravityWindows(raw["status"])
			if len(windows) == 0 {
				models, failure := call("GetCommandModelConfigs")
				if failure == nil {
					raw["models"] = models
					windows = legacyAntigravityWindows(models)
				}
			}
		}
		if len(windows) != 0 {
			return subscriptionReadingFrom(windows, raw)
		}
		if planOnly == nil && text(raw, "plan") != "" {
			planOnly = raw
		}
	}
	if planOnly != nil {
		return subscriptionReadingFrom(nil, planOnly)
	}
	if responded {
		return subscriptionReading{}, subscriptionError("no-limits-reported")
	}
	return subscriptionReading{}, subscriptionError("client-not-running")
}
