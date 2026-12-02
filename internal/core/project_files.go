package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/whzxc/agent-remote-control/internal/platform"
)

func projectFiles(ctx context.Context, root, prefix string, ignored bool, treeDepth *int) ([]string, bool, error) {
	args := []string{"ls-files", "--cached", "--others", "-z"}
	if !ignored {
		args = append(args, "--exclude-standard")
	}
	data, err := projectGit(ctx, root, args...)
	truncated := false
	set := map[string]bool{}
	if err == nil {
		for name := range strings.SplitSeq(data, "\x00") {
			if name != "" {
				set[name] = true
			}
		}
	} else if err.Error() == "NOT_GIT_REPOSITORY" {
		if treeDepth != nil {
			remaining := 10000
			dir := projectPath(root, prefix)
			truncated, err = walkProjectFiles(ctx, root, dir, treeDepth, &remaining, set)
			if err != nil {
				return nil, false, err
			}
			if truncated {
				clear(set)
				remaining = 10000
				shallow := 1
				if _, err := walkProjectFiles(ctx, root, dir, &shallow, &remaining, set); err != nil {
					return nil, false, err
				}
			}
		} else if _, err := walkProjectFiles(ctx, root, root, nil, nil, set); err != nil {
			return nil, false, err
		}
	} else {
		return nil, false, err
	}
	result := make([]string, 0, len(set))
	for name := range set {
		if prefix == "" || name == prefix || strings.HasPrefix(name, prefix+"/") {
			result = append(result, name)
		}
	}
	slices.Sort(result)
	return result, truncated, nil
}

func walkProjectFiles(ctx context.Context, root, dir string, depth, remaining *int, set map[string]bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := checkProtectedPath(dir); err != nil {
		return false, err
	}
	rows, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if remaining != nil {
			if *remaining == 0 {
				return true, nil
			}
			*remaining--
		}
		path := filepath.Join(dir, row.Name())
		name, err := filepath.Rel(root, path)
		if err != nil {
			return false, err
		}
		name = strings.ReplaceAll(name, "\\", "/")
		if row.IsDir() {
			if depth == nil {
				if _, err := walkProjectFiles(ctx, root, path, nil, nil, set); err != nil {
					return false, err
				}
			} else {
				set[name+"/"] = true
				if *depth > 1 {
					next := *depth - 1
					if cut, err := walkProjectFiles(ctx, root, path, &next, remaining, set); cut || err != nil {
						return cut, err
					}
				}
			}
		} else {
			set[name] = true
		}
		if len(set) > 100000 {
			return false, errors.New("Directory is too large. Narrow the scope.")
		}
	}
	return false, nil
}

func projectIOReason(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("NOT_FOUND")
	case errors.Is(err, os.ErrPermission):
		return errors.New("PERMISSION_DENIED")
	default:
		return errors.New("READ_ERROR")
	}
}

func projectReadBytes(root, name string) ([]byte, error) {
	path := projectPath(root, name)
	if err := checkProtectedPath(path); err != nil {
		return nil, err
	}
	if actual, err := canonicalProjectPath(path); err == nil {
		if err := checkProtectedPath(actual); err != nil {
			return nil, err
		}
	}
	before, err := readStamp(path)
	if err != nil {
		return nil, projectIOReason(err)
	}
	if before == nil {
		return nil, errors.New("NOT_FOUND")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, projectIOReason(err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("NOT_REGULAR_FILE")
	}
	const limit = 16 * 1024 * 1024
	if before.Length > limit {
		return nil, errors.New("FILE_TOO_LARGE")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, projectIOReason(err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, projectIOReason(err)
	}
	if len(data) > limit {
		return nil, errors.New("FILE_TOO_LARGE")
	}
	after, err := readStamp(path)
	if err != nil {
		return nil, projectIOReason(err)
	}
	if after == nil {
		return nil, errors.New("NOT_FOUND")
	}
	if !stampSame(before, after) {
		return nil, errors.New("FILE_CHANGED_DURING_READ")
	}
	return data, nil
}

func projectMetadata(path string) object {
	info, err := os.Lstat(path)
	if err != nil {
		return object{"error": err.Error()}
	}
	kind := "other"
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		kind = "symlink"
	case info.IsDir():
		kind = "directory"
	case info.Mode().IsRegular():
		kind = "file"
	}
	var created any
	if _, birth := platform.FileIdentity(path, info); !birth.IsZero() {
		created = subscriptionTimestamp(birth)
	}
	return object{"type": kind, "size": info.Size(), "readonly": info.Mode().Perm()&0o222 == 0,
		"modifiedAt": subscriptionTimestamp(info.ModTime()), "createdAt": created}
}

func sortedProjectSet(set map[string]bool) []string {
	list := make([]string, 0, len(set))
	for name := range set {
		list = append(list, name)
	}
	slices.Sort(list)
	return list
}

func projectBound(value any, fallback int) int {
	return int(min(uintOr(value, uint64(fallback)), uint64(int(^uint(0)>>1))))
}

func overviewProject(ctx context.Context, project object, review bool, skips map[string]int) (object, error) {
	root := text(project, "root")
	paths, _, err := projectFiles(ctx, root, "", false, nil)
	if err != nil {
		return nil, err
	}
	paths = projectFilteredPaths(root, paths, review, skips)
	roots := map[string]bool{}
	entries := []string{}
	for _, path := range paths {
		part, _, _ := strings.Cut(path, "/")
		roots[part] = true
		if strings.HasSuffix(path, "README.md") && len(entries) < 31 {
			entries = append(entries, path)
		}
	}
	top := sortedProjectSet(roots)
	return object{"listingHash": hash([]byte(strings.Join(paths, "\x00"))), "truncated": len(top) > 100 || len(entries) > 30,
		"name": project["name"], "topLevel": top[:min(100, len(top))], "documentEntrypoints": entries[:min(30, len(entries))]}, nil
}

func projectTree(ctx context.Context, root, path string, args object, review bool, skips map[string]int) (object, error) {
	prefix := strings.TrimRight(path, "/")
	depth := projectBound(args["depth"], 2)
	paths, truncated, err := projectFiles(ctx, root, prefix, args["includeIgnored"] == true, &depth)
	if err != nil {
		return nil, err
	}
	paths = projectFilteredPaths(root, paths, review, skips)
	actualDepth := depth
	if prefix != "" {
		actualDepth += strings.Count(prefix, "/") + 1
	}
	entries := map[string]bool{}
	for _, name := range paths {
		parts := strings.Split(name, "/")
		if actualDepth < len(parts) {
			name = strings.Join(parts[:actualDepth], "/") + "/"
		}
		entries[name] = true
	}
	rows := sortedProjectSet(entries)
	offset := min(projectBound(args["offset"], 0), len(rows))
	end := offset + min(projectBound(args["limit"], 100), len(rows)-offset)
	selected := rows[offset:end]
	entryMetadata := make([]object, 0, len(selected))
	for _, name := range selected {
		entryMetadata = append(entryMetadata, object{"path": name, "metadata": projectMetadata(projectPath(root, strings.TrimRight(name, "/")))})
	}
	var next any
	if end < len(rows) {
		next = end
	}
	if truncated {
		depth = 1
	}
	return object{"path": path, "truncated": truncated, "depth": depth, "entries": selected, "metadata": projectMetadata(projectPath(root, path)),
		"entryMetadata": entryMetadata, "total": len(rows), "listingHash": hash([]byte(strings.Join(rows, "\x00"))), "nextOffset": next}, nil
}

func recognizableProjectImage(data []byte, path string) bool {
	kind := projectBinaryKind(data, "")
	if slices.Contains([]string{"Png", "Jpeg", "Gif", "WebP"}, kind) {
		return true
	}
	if kind != "" {
		return false
	}
	return slices.Contains([]string{".png", ".jpg", ".jpeg", ".gif", ".webp"}, strings.ToLower(filepath.Ext(path)))
}

func projectBinaryKind(data []byte, path string) string {
	for _, signature := range []struct{ head, kind string }{
		{"\x89PNG\r\n\x1a\n", "Png"}, {"\xff\xd8\xff", "Jpeg"}, {"GIF87a", "Gif"}, {"GIF89a", "Gif"}, {"%PDF-", "pdf"}, {"PK\x03\x04", "zip"},
		{"BM", "Bmp"}, {"II*\x00", "Tiff"}, {"MM\x00*", "Tiff"}, {"\x00\x00\x01\x00", "Ico"},
	} {
		if bytes.HasPrefix(data, []byte(signature.head)) {
			return signature.kind
		}
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "WebP"
	}
	ext := strings.TrimPrefix(filepath.Ext(path), ".")
	if ext == "" && path != "" {
		return "unknown"
	}
	return ext
}

func projectText(data []byte, path string) (string, error) {
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", fmt.Errorf("BINARY_FILE: type=%s, bytes=%d", projectBinaryKind(data, path), len(data))
	}
	return string(data), nil
}

func projectReadCommitFile(ctx context.Context, root, file, revision string) ([]byte, error) {
	entry, err := projectGit(ctx, root, "ls-tree", revision, "--", file)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(entry, "100644 blob ") && !strings.HasPrefix(entry, "100755 blob ") {
		return nil, errors.New("No readable regular files in this commit")
	}
	fields := strings.Fields(entry)
	if len(fields) < 3 {
		return nil, errors.New("invalid git object")
	}
	oid := fields[2]
	size, err := projectGit(ctx, root, "cat-file", "-s", oid)
	if err != nil {
		return nil, err
	}
	n, err := strconv.ParseUint(strings.TrimSpace(size), 10, 64)
	if err != nil || n > 16*1024*1024 {
		return nil, errors.New("File is too large")
	}
	return projectGitBytes(ctx, root, false, "cat-file", "blob", oid)
}

func projectRead(ctx context.Context, root, file string, args object) (object, []any, error) {
	revision := "working"
	var data []byte
	var err error
	if rev, ok := args["revision"].(string); ok {
		revision, err = projectRevision(ctx, root, rev)
		if err == nil {
			data, err = projectReadCommitFile(ctx, root, file, revision)
		}
	} else {
		data, err = projectReadBytes(root, file)
	}
	if err != nil {
		return nil, nil, err
	}
	if recognizableProjectImage(data, file) {
		return prepareProjectImage(data, file, args)
	}
	content, err := projectText(data, file)
	if err != nil {
		return nil, nil, err
	}
	lines := strings.Split(content, "\n")
	start := max(1, projectBound(args["startLine"], 1))
	count := projectBound(args["lineCount"], 160)
	begin := min(start-1, len(lines))
	end := begin + min(count, len(lines)-begin)
	display := []string{}
	for i, line := range lines[begin:end] {
		display = append(display, fmt.Sprintf("%d: %s", start+i, line))
	}
	var next any
	if end < len(lines) {
		next = end + 1
	}
	return object{"path": file, "revision": revision, "sha256": hash([]byte(content)), "startLine": start,
		"totalLines": len(lines), "nextLine": next, "text": strings.Join(display, "\n"), "truncated": false}, nil, nil
}

func rustProjectLines(content string) []string {
	if content == "" {
		return []string{}
	}
	list := strings.Split(content, "\n")
	if list[len(list)-1] == "" {
		list = list[:len(list)-1]
	}
	for i := range list {
		if i+1 < len(list) || strings.HasSuffix(content, "\n") {
			list[i] = strings.TrimSuffix(list[i], "\r")
		}
	}
	return list
}

func projectSearch(ctx context.Context, root, file string, args object, review bool, skips map[string]int) (object, error) {
	paths, _, err := projectFiles(ctx, root, file, args["includeIgnored"] == true, nil)
	if err != nil {
		return nil, err
	}
	paths = projectFilteredPaths(root, paths, review, skips)
	query := text(args, "query")
	sensitive := args["caseSensitive"] == true
	if !sensitive {
		query = lowerProviderText(query)
	}
	contains := func(value string) bool {
		if !sensitive {
			value = lowerProviderText(value)
		}
		return strings.Contains(value, query)
	}
	results := []any{}
	index, limit := projectBound(args["offset"], 0), projectBound(args["limit"], 30)
	bytes, scanned, skipped := 0, 0, 0
	for index < len(paths) && len(results) < limit && scanned < 1500 && bytes < 256*1024*1024 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path := paths[index]
		index++
		data, err := projectReadBytes(root, path)
		var content string
		if err == nil {
			content, err = projectText(data, path)
		}
		if err != nil {
			skipped++
			skips[err.Error()]++
			continue
		}
		bytes += len(content)
		scanned++
		count, complete := 0, true
		matches := []any{}
		for i, line := range rustProjectLines(content) {
			if !contains(line) {
				continue
			}
			count++
			if count <= 5 {
				matches = append(matches, object{"line": i + 1, "text": projectRunePrefix(line, 500)})
			}
			complete = complete && count <= 5 && utf8.RuneCountInString(line) <= 500
		}
		if count > 0 || contains(path) {
			result := object{"path": path, "matches": matches, "matchesComplete": complete, "totalMatches": count}
			if args["view"] == "full" {
				result["sha256"] = hash([]byte(content))
			}
			results = append(results, result)
		}
	}
	var next any
	if index < len(paths) {
		next = index
	}
	view := "raw"
	if review {
		view = "review"
	}
	return object{"query": args["query"], "results": results, "scanned": scanned, "skipped": skipped, "listingHash": hash([]byte(strings.Join(paths, "\x00"))),
		"nextOffset": next, "readNext": object{"via": "query", "op": "read", "args": object{"project": args["project"], "path": "<result.path>", "view": view}}}, nil
}
