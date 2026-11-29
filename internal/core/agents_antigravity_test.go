package core

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAntigravityConfigurationSurvivesPolicyChange(t *testing.T) {
	// Recurring bug class: persistence recorded launch choices survive later policy changes.
	policy := object{"model": "policy-model", "options": object{"effort": "low", "mode": "auto"}}
	inherited := object{"model": "created-model", "options": object{"effort": "high", "mode": "plan"}}
	got, err := nativeAntigravityConfiguration(object{}, policy, inherited)
	if err != nil || wire(got) != wire(inherited) {
		t.Fatalf("inherited configuration = %s, %v", wire(got), err)
	}
	got, err = nativeAntigravityConfiguration(object{"model": "requested-model", "options": object{"effort": "max"}}, policy, inherited)
	if err != nil || got["model"] != "requested-model" || field(got["options"], "effort") != "max" || field(got["options"], "mode") != "plan" {
		t.Fatalf("explicit configuration = %s, %v", wire(got), err)
	}
	native, err := nativeAntigravityConfiguration(object{}, object{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	retained, err := nativeAntigravityConfiguration(object{}, policy, native)
	if err != nil || wire(native) != wire(retained) {
		t.Fatalf("retained native defaults = %s, %v", wire(retained), err)
	}
	_, err = nativeAntigravityConfiguration(object{}, object{"denyModels": []any{"policy-model"}}, native)
	if err == nil || !strings.HasPrefix(err.Error(), "DISPATCH_CONFIGURATION_UNKNOWN:") {
		t.Fatalf("restricted inherited model = %v", err)
	}
}

func TestAntigravityLaunchKeepsApprovalExplicit(t *testing.T) {
	// Contract: only bypass approval supplies the dangerous permission flag.
	driver, _ := nativeAgentDriverByID("antigravity")
	task := object{"configured": object{"model": "native", "options": object{"effort": "low", "mode": "accept-edits"}}}
	for _, approval := range []string{"approved", "bypass"} {
		task["approval"] = approval
		args, err := driver.launchArguments(task, false)
		if err != nil || slices.Contains(args, "--dangerously-skip-permissions") != (approval == "bypass") {
			t.Fatalf("%s launch = %q, %v", approval, args, err)
		}
	}
}

func TestAntigravityDaemonEnvDiscoveryAndErrorClassification(t *testing.T) {
	// Recurring bug class: lifecycle ARC daemon calls to Antigravity agentapi lacked live daemon address/CSRF and misclassified transport errors as missing sessions.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ANTIGRAVITY_LS_ADDRESS", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	if err := save(filepath.Join(home, ".gemini/antigravity/daemon/dead.json"), object{
		"pid": 2147483647, "httpPort": 50001, "csrfToken": "dead-token",
	}); err != nil {
		t.Fatal(err)
	}
	if err := save(filepath.Join(home, ".gemini/antigravity/daemon/live.json"), object{
		"pid": os.Getpid(), "httpPort": 55914, "csrfToken": "live-token",
	}); err != nil {
		t.Fatal(err)
	}
	envs := antigravityLiveDaemonEnvs()
	if len(envs) != 1 || envs[0]["ANTIGRAVITY_LS_ADDRESS"] != "127.0.0.1:55914" || envs[0]["ANTIGRAVITY_CSRF_TOKEN"] != "live-token" {
		t.Fatalf("discovered daemon envs = %v", envs)
	}
	t.Setenv("ANTIGRAVITY_LS_ADDRESS", "127.0.0.1:61000")
	if overridden := antigravityLiveDaemonEnvs(); overridden != nil {
		t.Fatalf("explicit address should suppress daemon discovery: %v", overridden)
	}
	if got := antigravityErrorDetail([]byte(`{"error":"ANTIGRAVITY_LS_ADDRESS is not set"}`), nil); got != "ANTIGRAVITY_LS_ADDRESS is not set" {
		t.Fatalf("stdout error detail = %q", got)
	}
	if !antigravityMetadataNotFound(errors.New("ANTIGRAVITY_AGENTAPI_FAILED: rpc error: code = NotFound desc = not_found: trajectory not found")) {
		t.Fatal("missing trajectory should classify as not found")
	}
	if antigravityMetadataNotFound(errors.New("ANTIGRAVITY_AGENTAPI_FAILED: ANTIGRAVITY_LS_ADDRESS is not set")) {
		t.Fatal("missing daemon environment must not classify as missing session")
	}
}
