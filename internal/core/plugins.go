package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/whzxc/agent-remote-control/internal/platform"
)

const (
	antigravityPluginResource = "plugins/antigravity/agent-remote-control"
	pluginManifestName        = ".arc-plugin-manifest.json"
)

type pluginManifest struct {
	Version    int               `json:"version"`
	ManagedBy  string            `json:"managedBy"`
	ARCVersion string            `json:"arcVersion"`
	Files      map[string]string `json:"files"`
}

func antigravityPluginSource() string {
	dir := filepath.Dir(str(cliExecutable()))
	candidates := []string{filepath.Join(dir, antigravityPluginResource), filepath.Join(dir, "..", antigravityPluginResource), filepath.Join(dir, "../Resources", antigravityPluginResource)}
	if skillSourceCheckout || buildVersion == "0.0.0" {
		_, file, _, _ := runtime.Caller(0)
		if filepath.IsAbs(file) {
			candidates = append(candidates, filepath.Join(filepath.Dir(file), "../..", antigravityPluginResource))
		}
	}
	for _, candidate := range candidates {
		if skillFile(filepath.Join(candidate, "plugin.json")) {
			return candidate
		}
	}
	return ""
}

func antigravityPluginPath(config string) string {
	return filepath.Join(config, "plugins", localServerName)
}

func checkPluginParents(config string) error {
	for _, dir := range []string{filepath.Dir(config), config, filepath.Join(config, "plugins")} {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("PLUGIN_CONFLICT: %s is not a regular directory", dir)
		}
	}
	return nil
}

func pluginLock(config string, shared bool) (*os.File, error) {
	if err := checkPluginParents(config); err != nil {
		return nil, err
	}
	path := filepath.Join(config, ".arc-plugin.lock")
	flags := os.O_RDWR
	if !shared {
		if err := os.MkdirAll(config, 0o700); err != nil {
			return nil, err
		}
		flags |= os.O_CREATE
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("PLUGIN_CONFLICT: invalid plugin lock")
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if shared && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := platform.Lock(file, shared); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func inspectPlugin(dir string) (bool, pluginManifest, []string, error) {
	var manifest pluginManifest
	modified := []string{}
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, manifest, modified, nil
	}
	if err != nil {
		return false, manifest, modified, err
	}
	if !info.IsDir() {
		return true, manifest, modified, nil
	}
	file := filepath.Join(dir, pluginManifestName)
	info, err = os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		return true, manifest, modified, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return true, manifest, modified, err
	}
	var candidate pluginManifest
	if unmarshalJSON(data, &candidate) != nil || candidate.Version != 1 || candidate.ManagedBy != localServerName ||
		candidate.ARCVersion == "" || candidate.Files["plugin.json"] == "" || candidate.Files["mcp_config.json"] == "" {
		return true, manifest, modified, nil
	}
	dirs := map[string]bool{".": true}
	for rel, digest := range candidate.Files {
		if !fs.ValidPath(rel) || rel == "." || rel == pluginManifestName || strings.ContainsAny(rel, `\:`) ||
			len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" {
			return true, manifest, modified, nil
		}
		for parent := path.Dir(rel); !dirs[parent]; parent = path.Dir(parent) {
			dirs[parent] = true
		}
	}
	seen := map[string]bool{}
	err = filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == pluginManifestName {
			return nil
		}
		if entry.IsDir() {
			if !dirs[rel] {
				modified = append(modified, rel)
				return filepath.SkipDir
			}
			return nil
		}
		seen[rel] = true
		expected, tracked := candidate.Files[rel]
		if tracked && entry.Type().IsRegular() {
			data, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			if hash(data) == expected {
				return nil
			}
		}
		modified = append(modified, rel)
		return nil
	})
	for rel := range candidate.Files {
		if !seen[rel] {
			modified = append(modified, rel)
		}
	}
	slices.Sort(modified)
	return true, candidate, modified, err
}

func requireUnmodifiedPlugin(installed bool, manifest pluginManifest, modified []string, err error) error {
	switch {
	case err != nil:
		return err
	case installed && manifest.Version == 0:
		return errors.New("PLUGIN_CONFLICT: Antigravity plugin path is not managed by ARC")
	case len(modified) != 0:
		return fmt.Errorf("PLUGIN_MODIFIED: %s", wire(modified))
	default:
		return nil
	}
}

func isLegacyAntigravityCommand(command string) bool {
	if command == "" {
		return false
	}
	executable := str(cliExecutable())
	cleanCommand := filepath.Clean(command)
	if executable != "" && cleanCommand == filepath.Clean(executable) {
		return true
	}
	if isInstalledARCExecutable(cleanCommand) {
		return true
	}
	resolved, err := filepath.EvalSymlinks(command)
	if err != nil {
		return false
	}
	resolved = filepath.Clean(resolved)
	if executable != "" {
		resolvedExecutable, err := filepath.EvalSymlinks(executable)
		if err != nil {
			resolvedExecutable = executable
		}
		if resolved == filepath.Clean(resolvedExecutable) {
			return true
		}
	}
	return isInstalledARCExecutable(resolved)
}

func isInstalledARCExecutable(command string) bool {
	command = filepath.Clean(command)
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		for _, app := range []string{"Agent Remote Control.app", "Agent Remote Control Dev.app"} {
			bundleExecutable := filepath.Join("Applications", app, "Contents/Resources/bin/arc")
			if command == filepath.Join("/", bundleExecutable) ||
				(err == nil && command == filepath.Join(home, bundleExecutable)) {
				return true
			}
		}
		return false
	case "windows":
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			return false
		}
		installDir := filepath.Join(local, "Agent Remote Control")
		return strings.EqualFold(command, filepath.Join(installDir, "bin", "arc.exe")) ||
			strings.EqualFold(command, filepath.Join(installDir, "agent-remote-control-desktop.exe"))
	default:
		return false
	}
}

func legacyAntigravityConfig(file string) (object, error) {
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("LOCAL_CONFIG_CONFLICT: Antigravity global MCP configuration is not a regular file")
	}
	value, err := localConfiguration(file)
	if err != nil {
		return nil, err
	}
	config, servers := obj(value), obj(field(value, "mcpServers"))
	if config == nil || config["mcpServers"] != nil && servers == nil {
		return nil, errors.New("LOCAL_CONFIG_CONFLICT: Invalid Antigravity global MCP configuration")
	}
	current, exists := servers[localServerName]
	if !exists {
		return nil, nil
	}
	if len(obj(current)) != 2 || wire(field(current, "args")) != wire([]any{"cli", "local-mcp", "local-antigravity"}) ||
		!isLegacyAntigravityCommand(text(current, "command")) {
		return nil, errors.New("LOCAL_CONFIG_CONFLICT: A custom Antigravity global MCP server already uses this name")
	}
	delete(servers, localServerName)
	return config, nil
}

func stageAntigravityHooks(stage, executable string) error {
	path := filepath.Join(stage, "hooks.json")
	value, err := localConfiguration(path)
	if err != nil {
		return err
	}
	matchers := arr(field(field(value, "arc-local-receipts"), "PreToolUse"))
	if len(matchers) != 1 {
		return errors.New("Invalid bundled Antigravity hook matcher")
	}
	hooks := arr(field(matchers[0], "hooks"))
	if len(hooks) != 1 || field(hooks[0], "command") != "arc cli local-hook antigravity" {
		return errors.New("Invalid bundled Antigravity hook command")
	}
	command := "'" + strings.ReplaceAll(executable, "'", "'\\''") + "'"
	if operatingSystem == "windows" {
		command = `"` + executable + `"`
	}
	obj(hooks[0])["command"] = command + " cli local-hook antigravity"
	return save(path, value)
}

func stageAntigravityPlugin(source, stage string, client localClient) error {
	if err := copySkill(source, stage); err != nil {
		return err
	}
	metadata := filepath.Join(stage, "plugin.json")
	value, err := localConfiguration(metadata)
	if err != nil {
		return err
	}
	plugin := obj(value)
	if plugin == nil {
		return errors.New("Invalid bundled Antigravity plugin metadata")
	}
	plugin["version"] = buildVersion
	if err := save(metadata, plugin); err != nil {
		return err
	}
	config := localServerConfig(client)
	if text(config, "command") == "" {
		return errors.New("ARC executable path unavailable")
	}
	if err := stageAntigravityHooks(stage, text(config, "command")); err != nil {
		return err
	}
	if err := save(filepath.Join(stage, "mcp_config.json"), object{"mcpServers": object{localServerName: config}}); err != nil {
		return err
	}
	manifest := pluginManifest{1, localServerName, buildVersion, map[string]string{}}
	err = filepath.WalkDir(stage, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(stage, file)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		manifest.Files[filepath.ToSlash(rel)] = hash(data)
		return nil
	})
	if err != nil {
		return err
	}
	return save(filepath.Join(stage, pluginManifestName), manifest)
}

func installAntigravityPlugin(client localClient) (object, error) {
	source := antigravityPluginSource()
	if source == "" {
		return nil, errors.New("PLUGIN_UNAVAILABLE: Bundled Antigravity plugin resources not found")
	}
	config := filepath.Dir(client.path)
	dir := antigravityPluginPath(config)
	if err := checkPluginParents(config); err != nil {
		return nil, err
	}
	if err := requireUnmodifiedPlugin(inspectPlugin(dir)); err != nil {
		return nil, err
	}
	if _, err := legacyAntigravityConfig(client.path); err != nil {
		return nil, err
	}
	guard, err := pluginLock(config, false)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(parent, ".arc-plugin-stage-")
	if err != nil {
		return nil, err
	}
	var backup string
	defer func() {
		if stage != backup {
			_ = os.RemoveAll(stage)
		}
	}()
	if err := stageAntigravityPlugin(source, stage, client); err != nil {
		return nil, err
	}
	installed, manifest, modified, err := inspectPlugin(dir)
	if err := requireUnmodifiedPlugin(installed, manifest, modified, err); err != nil {
		return nil, err
	}
	legacy, err := legacyAntigravityConfig(client.path)
	if err != nil {
		return nil, err
	}
	if installed {
		exchanged, err := platform.ExchangeDirectories(stage, dir)
		if err != nil {
			return nil, err
		}
		backup = stage
		if !exchanged {
			backup = stage + "-previous"
			if err := os.Rename(dir, backup); err != nil {
				return nil, err
			}
		}
	}
	if backup != stage {
		if err := os.Rename(stage, dir); err != nil {
			if backup != "" {
				err = errors.Join(err, os.Rename(backup, dir))
			}
			return nil, err
		}
	}
	if legacy != nil {
		if err := save(client.path, legacy); err != nil {
			if backup == stage {
				restored, restoreErr := platform.ExchangeDirectories(stage, dir)
				if restored {
					backup = ""
				} else if restoreErr == nil {
					restoreErr = errors.New("Could not restore the previous Antigravity plugin")
				}
				return nil, errors.Join(err, restoreErr)
			}
			if moveErr := os.Rename(dir, stage); moveErr != nil {
				return nil, errors.Join(err, moveErr)
			}
			if backup != "" {
				err = errors.Join(err, os.Rename(backup, dir))
			}
			return nil, err
		}
	}
	if backup != "" {
		if err := os.RemoveAll(backup); err != nil {
			return nil, err
		}
	}
	return object{"target": "antigravity", "installed": true, "pluginPath": dir, "pluginVersion": buildVersion, "migratedLegacyMcp": legacy != nil}, nil
}

func runCLIPlugin(_ context.Context, args []string, _ object, _ io.Reader) (any, error) {
	if args[3] != "antigravity" {
		return nil, errors.New("INVALID_ARGUMENT: target must be antigravity")
	}
	client := localClients()["antigravity"]
	if client.path == "" {
		return nil, errors.New("HOME_UNAVAILABLE")
	}
	if args[1] == "install" {
		return installAntigravityPlugin(client)
	}
	config := filepath.Dir(client.path)
	dir := antigravityPluginPath(config)
	guard, err := pluginLock(config, args[1] == "status" || !uninstallExists(dir))
	if err != nil {
		return nil, err
	}
	if guard != nil {
		defer guard.Close()
	}
	installed, manifest, modified, err := inspectPlugin(dir)
	if args[1] == "status" {
		if err != nil {
			return nil, err
		}
		var mcp any
		if info, err := os.Lstat(client.path); err == nil && info.Mode().IsRegular() {
			mcp, _ = localConfiguration(client.path)
		}
		_, legacy := obj(field(mcp, "mcpServers"))[localServerName]
		return object{"target": "antigravity", "available": antigravityPluginSource() != "", "installed": installed, "path": dir,
			"managed": manifest.Version != 0, "version": manifest.ARCVersion, "modifiedFiles": modified, "legacyMcpPresent": legacy,
			"legacySkillPresent": uninstallExists(filepath.Join(config, "skills", "arc-local-code"))}, nil
	}
	if err := requireUnmodifiedPlugin(installed, manifest, modified, err); err != nil {
		return nil, err
	}
	if installed {
		if err := os.RemoveAll(dir); err != nil {
			return nil, err
		}
	}
	return object{"target": "antigravity", "installed": false, "path": dir}, nil
}

func init() {
	registerCLI("plugin status", runCLIPlugin)
	registerCLI("plugin install", runCLIPlugin)
	registerCLI("plugin uninstall", runCLIPlugin)
}
