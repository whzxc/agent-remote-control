package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func projectGitMarker(root string) bool {
	ceilings := filepath.SplitList(os.Getenv("GIT_CEILING_DIRECTORIES"))
	for path := root; ; path = filepath.Dir(path) {
		if path != root && slices.Contains(ceilings, path) {
			return false
		}
		if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
			return true
		}
		if filepath.Dir(path) == path {
			return false
		}
	}
}

type projectGitBuffer struct {
	bytes.Buffer
	limited bool
}

func (b *projectGitBuffer) Write(data []byte) (int, error) {
	room := max(0, 16*1024*1024-b.Len())
	_, _ = b.Buffer.Write(data[:min(room, len(data))])
	b.limited = b.limited || len(data) > room
	return len(data), nil
}

func projectGitBytes(ctx context.Context, root string, identity bool, args ...string) ([]byte, error) {
	null := os.DevNull
	gitArgs := []string{"--no-optional-locks", "--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + null,
		"-c", "core.attributesFile=" + null, "-c", "diff.external=", "-c", "color.ui=false", "-C", root}
	gitArgs = append(gitArgs, args...)
	wait, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := nativeCommand(wait, "git", gitArgs...)
	cmd.WaitDelay = time.Second
	cmd.Env = []string{}
	for _, name := range []string{"PATH", "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "GIT_CEILING_DIRECTORIES", "SYSTEMROOT", "TEMP", "TMP"} {
		if value, set := os.LookupEnv(name); set {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "LC_ALL=C", "GIT_NO_LAZY_FETCH=1")
	if !identity {
		cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+null)
	}
	var stdout, stderr projectGitBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := startOwnedChild(cmd); err != nil {
		return nil, err
	}
	err := cmd.Wait()
	if wait.Err() != nil {
		return nil, errors.New("GIT_TIMEOUT")
	}
	if stdout.limited || stderr.limited {
		return nil, errors.New("GIT_OUTPUT_LIMIT")
	}
	if err == nil {
		return stdout.Bytes(), nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return nil, err
	}
	code := exit.ExitCode()
	switch {
	case args[0] == "config" && code == 1:
		return []byte{}, nil
	case args[0] == "merge-base" && slices.Contains(args, "--is-ancestor") && code == 1:
		return nil, errors.New("GIT_NOT_ANCESTOR")
	case strings.Contains(stderr.String(), "not a git repository") && !projectGitMarker(root):
		return nil, errors.New("NOT_GIT_REPOSITORY")
	case args[0] == "show-ref" && slices.Contains(args, "--quiet") && code == 1:
		return nil, errors.New("GIT_REF_MISSING")
	case args[0] == "-c":
		return nil, fmt.Errorf("GIT_WRITE_FAILED: %s\n%s", projectRunePrefix(stderr.String(), 4096), projectRunePrefix(stdout.String(), 4096))
	default:
		return nil, errors.New("GIT_QUERY_FAILED")
	}
}

func projectRunePrefix(value string, limit int) string {
	value = strings.ToValidUTF8(value, "�")
	runes := []rune(value)
	return string(runes[:min(limit, len(runes))])
}

func projectGitString(ctx context.Context, root string, identity bool, args ...string) (string, error) {
	data, err := projectGitBytes(ctx, root, identity, args...)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) {
		return "", errors.New("invalid utf-8 sequence")
	}
	return string(data), nil
}

func projectGit(ctx context.Context, root string, args ...string) (string, error) {
	return projectGitString(ctx, root, false, args...)
}

func projectGitUnborn(ctx context.Context, root string) bool {
	head, err := projectGit(ctx, root, "symbolic-ref", "HEAD")
	if err != nil {
		return false
	}
	_, err = projectGit(ctx, root, "show-ref", "--verify", "--quiet", strings.TrimSpace(head))
	return err != nil && err.Error() == "GIT_REF_MISSING"
}

func projectGitWrite(ctx context.Context, s *service, args object) (object, error) {
	project, err := resolveProjectArgs(ctx, s, args)
	if err != nil {
		return nil, err
	}
	root := text(project, "root")
	if _, err := projectGit(ctx, root, "rev-parse", "--git-dir"); err != nil {
		return nil, err
	}
	operation := text(args, "operation")
	permitted, ok := map[string][]string{
		"add": {"paths", "all"}, "unstage": {"paths", "all"}, "commit": {"message"}, "branch": {"branch"}, "switch": {"branch", "create"},
		"stash_push": {"message"}, "stash_pop": {},
	}[operation]
	if !ok {
		return nil, errors.New("unsupported Git write operation")
	}
	for key := range args {
		if !slices.Contains([]string{"project", "root", "operation", "requestId"}, key) && !slices.Contains(permitted, key) {
			return nil, errors.New("argument does not apply to Git operation")
		}
	}
	if operation == "stash_pop" {
		config, err := projectGit(ctx, root, "config", "--name-only", "--get-regexp", `^merge\..*\.driver$`)
		if err != nil {
			return nil, err
		}
		if config != "" {
			return nil, errors.New("stash_pop does not support configured external merge drivers")
		}
	}
	cmd := []string{"-c", "commit.gpgSign=false", "-c", "tag.gpgSign=false", "-c", "maintenance.auto=false", "-c", "gc.auto=0",
		"-c", "submodule.recurse=false", "-c", "rerere.enabled=false"}
	filters, err := projectGit(ctx, root, "config", "--null", "--name-only", "--get-regexp", `^filter\.`)
	if err != nil {
		return nil, err
	}
	for key := range strings.SplitSeq(filters, "\x00") {
		if index := strings.LastIndex(key, "."); index >= 0 {
			driver := key[:index]
			for _, setting := range []string{"clean=", "smudge=", "process=", "required=false"} {
				cmd = append(cmd, "-c", driver+"."+setting)
			}
		}
	}
	if operation == "commit" || operation == "stash_push" {
		for _, key := range []string{"user.name", "user.email"} {
			value, err := projectGitString(ctx, root, true, "config", "--get", key)
			if err != nil {
				return nil, err
			}
			value = strings.TrimRight(value, "\r\n")
			if strings.TrimSpace(value) == "" {
				return nil, fmt.Errorf("configure %s in repository or user Git config before committing", key)
			}
			cmd = append(cmd, "-c", key+"="+value)
		}
	}
	switch operation {
	case "add", "unstage":
		raw, havePaths := args["paths"].([]any)
		all := args["all"] == true
		if all == havePaths || havePaths && len(raw) == 0 {
			return nil, errors.New("provide either nonempty paths or all=true")
		}
		paths := []string{}
		if all {
			paths = append(paths, ".")
		} else {
			for _, value := range raw {
				path, ok := value.(string)
				if !ok || path == "" || strings.ContainsRune(path, 0) {
					return nil, errors.New("invalid Git path")
				}
				if filepath.IsAbs(path) || projectParentComponent(path) || filepath.VolumeName(path) != "" {
					return nil, errors.New("Git paths must stay relative to project")
				}
				paths = append(paths, path)
			}
		}
		if operation == "add" {
			cmd = append(cmd, "add", "--all", "--")
		} else if _, err := projectGit(ctx, root, "rev-parse", "--verify", "HEAD"); err == nil {
			cmd = append(cmd, "restore", "--staged", "--")
		} else {
			if !projectGitUnborn(ctx, root) {
				return nil, errors.New("cannot verify unborn Git branch")
			}
			cmd = append(cmd, "rm", "--cached", "--force", "-r", "--ignore-unmatch", "--")
		}
		cmd = append(cmd, paths...)
	case "commit":
		message := text(args, "message")
		if strings.TrimSpace(message) == "" || strings.ContainsRune(message, 0) {
			return nil, errors.New("commit message is required")
		}
		cmd = append(cmd, "commit", "--no-gpg-sign", "--cleanup=verbatim", "-m", message)
	case "branch", "switch":
		branch := text(args, "branch")
		if branch == "" || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "@") || branch == "HEAD" {
			return nil, errors.New("a literal local branch name is required")
		}
		if _, err := projectGit(ctx, root, "check-ref-format", "refs/heads/"+branch); err != nil {
			return nil, err
		}
		switch {
		case operation == "branch":
			cmd = append(cmd, "branch", "--no-track", "--", branch)
		case args["create"] == true:
			cmd = append(cmd, "switch", "--no-track", "-c", branch, "--")
		default:
			cmd = append(cmd, "switch", "--no-guess", branch, "--")
		}
	case "stash_push":
		cmd = append(cmd, "stash", "push")
		if message, ok := args["message"].(string); ok {
			cmd = append(cmd, "-m", message)
		}
	case "stash_pop":
		cmd = append(cmd, "stash", "pop")
	}
	result, err := projectGit(ctx, root, cmd...)
	if err != nil {
		return nil, err
	}
	return object{"project": project, "operation": operation, "text": result}, nil
}

func projectState(ctx context.Context, project object) (object, error) {
	root := text(project, "root")
	empty := func() object {
		return object{"project": project["id"], "root": root, "git": false, "sha": nil, "statusHash": nil, "observedAt": now()}
	}
	objects, err := os.Stat(filepath.Join(root, "objects"))
	if !projectGitMarker(root) && !(skillFile(filepath.Join(root, "HEAD")) && err == nil && objects.IsDir()) {
		return empty(), nil
	}
	if _, err := projectGit(ctx, root, "rev-parse", "--git-dir"); err != nil {
		if err.Error() == "NOT_GIT_REPOSITORY" {
			return empty(), nil
		}
		return nil, err
	}
	var sha any
	if value, err := projectGit(ctx, root, "rev-parse", "--verify", "HEAD"); err == nil {
		sha = strings.TrimSpace(value)
	} else if !projectGitUnborn(ctx, root) {
		return nil, err
	}
	branch, err := projectGit(ctx, root, "branch", "--show-current")
	if err != nil {
		return nil, err
	}
	raw, err := projectGit(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=all")
	if err != nil {
		return nil, err
	}
	parts := strings.Split(raw, "\x00")
	changes := []any{}
	count := 0
	for i := 0; i < len(parts); i++ {
		row := parts[i]
		if len(row) < 3 {
			continue
		}
		code, path := row[:2], row[3:]
		var original any
		if strings.ContainsAny(code, "RC") && i+1 < len(parts) {
			i++
			original = parts[i]
		}
		count++
		if len(changes) < 200 {
			changes = append(changes, object{"status": code, "path": path, "originalPath": original})
		}
	}
	return object{"project": project["id"], "root": root, "git": true, "sha": sha, "branch": strings.TrimSpace(branch), "dirty": raw != "",
		"statusHash": hash([]byte(raw)), "changesTruncated": count > 200, "changes": changes, "observedAt": now()}, nil
}

func projectRevision(ctx context.Context, root, rev string) (string, error) {
	value, err := projectGit(ctx, root, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	return strings.TrimSpace(value), err
}

func projectNonemptyFields(raw, separator string) []string {
	fields := strings.Split(raw, separator)
	return slices.DeleteFunc(fields, func(s string) bool { return s == "" })
}

func projectGitShow(ctx context.Context, root string, args object, review bool, skips map[string]int) (object, error) {
	revision := "HEAD"
	if value, ok := args["revision"].(string); ok {
		revision = value
	}
	rev, err := projectRevision(ctx, root, revision)
	if err != nil {
		return nil, err
	}
	raw, err := projectGit(ctx, root, "diff-tree", "--root", "--no-commit-id", "--name-only", "--no-renames", "-r", "-z", rev)
	if err != nil {
		return nil, err
	}
	paths := projectFilteredPaths(root, projectNonemptyFields(raw, "\x00"), review, skips)
	metadata, err := projectGit(ctx, root, "show", "-s", "--format=%H%n%cs%n%s", rev)
	if err != nil {
		return nil, err
	}
	hidden := 0
	for _, n := range skips {
		hidden += n
	}
	return object{"revision": rev, "text": metadata, "truncated": false, "paths": paths[:min(200, len(paths))], "truncatedPaths": len(paths) > 200, "hiddenPaths": hidden}, nil
}

func projectGitDiffCommand(ctx context.Context, root string, args object) ([]string, error) {
	_, revision := args["revision"].(string)
	if _, base := args["baseRevision"].(string); base && !revision {
		return nil, errors.New("baseRevision requires revision")
	}
	staged := args["staged"] == true
	if staged && revision {
		return nil, errors.New("staged cannot be combined with revision")
	}
	cmd := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=all", "--unified=3"}
	if staged {
		cmd = append(cmd, "--cached")
	}
	for _, name := range []string{"baseRevision", "revision"} {
		if value, ok := args[name].(string); ok {
			rev, err := projectRevision(ctx, root, value)
			if err != nil {
				return nil, err
			}
			cmd = append(cmd, rev)
		}
	}
	return cmd, nil
}

func projectReviewDiffPaths(ctx context.Context, root, file string, cmd []string, skips map[string]int) ([]string, error) {
	pathArgs := slices.Clone(cmd[:slices.Index(cmd, "--")+1])
	pathArgs = slices.DeleteFunc(pathArgs, func(arg string) bool { return arg == "--no-renames" })
	pathArgs = slices.Insert(pathArgs, 1, "--name-status", "-z", "--find-renames")
	raw, err := projectGit(ctx, root, pathArgs...)
	if err != nil {
		return nil, err
	}
	fields := projectNonemptyFields(raw, "\x00")
	safe := []string{}
	for i := 0; i < len(fields); {
		width := 2
		if strings.HasPrefix(fields[i], "R") || strings.HasPrefix(fields[i], "C") {
			width = 3
		}
		if i+width > len(fields) {
			return nil, errors.New("INVALID_GIT_PATH_METADATA")
		}
		pair := fields[i+1 : i+width]
		allowed := projectFilteredPaths(root, pair, true, skips)
		if len(allowed) == len(pair) {
			for _, path := range pair {
				if file == "" || path == file || strings.HasPrefix(path, file+"/") {
					safe = append(safe, path)
				}
			}
		}
		i += width
	}
	return safe, nil
}

func projectDiffStats(ctx context.Context, root string, cmd []string, data object) error {
	patch := text(data, "text")
	if len(patch) <= 12000 {
		return nil
	}
	cmd = slices.DeleteFunc(slices.Clone(cmd), func(a string) bool { return a == "--unified=3" })
	cmd = slices.Insert(cmd, 1, "--numstat", "-z")
	stats, err := projectGit(ctx, root, cmd...)
	if err != nil {
		return err
	}
	files := []any{}
	for _, row := range projectNonemptyFields(stats, "\x00") {
		fields := strings.SplitN(row, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		count := func(raw string) any {
			if value, err := strconv.ParseUint(raw, 10, 64); err == nil {
				return value
			}
			return nil
		}
		files = append(files, object{"path": fields[2], "added": count(fields[0]), "removed": count(fields[1]), "binary": fields[0] == "-"})
	}
	paged, err := pageOutput(object{"text": patch, "files": files}, 12000)
	if err != nil {
		return err
	}
	end := 12000
	for !utf8.RuneStart(patch[end]) {
		end--
	}
	data["text"], data["truncated"], data["files"] = patch[:end], true, files[:min(50, len(files))]
	if paths, ok := data["paths"].([]string); ok {
		data["paths"], data["truncatedPaths"] = paths[:min(50, len(paths))], len(paths) > 50
	}
	data["filesTotal"], data["filesTruncated"] = len(files), len(files) > 50
	data["output"] = object{"outputId": field(paged, "outputId"), "offset": 0, "nextAction": "control_output", "format": "JSON with complete diff and file statistics"}
	return nil
}

func projectGitQuery(ctx context.Context, root, file string, args object, review bool, skips map[string]int) (object, error) {
	var cmd []string
	var err error
	switch args["operation"] {
	case "show":
		return projectGitShow(ctx, root, args, review, skips)
	case "log":
		rev := "HEAD"
		if value, ok := args["revision"].(string); ok {
			rev = value
		}
		commit, err := projectRevision(ctx, root, rev)
		if err != nil {
			return nil, err
		}
		cmd = []string{"log", fmt.Sprintf("-%d", projectBound(args["limit"], 10)), "--format=%H %cs %s", commit}
	case "diff":
		cmd, err = projectGitDiffCommand(ctx, root, args)
		if err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("Unknown Git query")
	}
	cmd = append(cmd, "--")
	if file != "" {
		cmd = append(cmd, file)
	}
	data := object{"truncated": false}
	if args["operation"] == "diff" && review {
		safe, err := projectReviewDiffPaths(ctx, root, file, cmd, skips)
		if err != nil {
			return nil, err
		}
		data["paths"] = safe
		if len(safe) == 0 {
			data["text"] = ""
			return data, nil
		}
		cmd = append(cmd[:slices.Index(cmd, "--")+1], safe...)
	}
	result, err := projectGit(ctx, root, cmd...)
	if err != nil {
		return nil, err
	}
	data["text"] = result
	if args["operation"] == "diff" {
		if err := projectDiffStats(ctx, root, cmd, data); err != nil {
			return nil, err
		}
	}
	return data, nil
}
