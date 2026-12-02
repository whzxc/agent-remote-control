package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type projectCatalogCache struct {
	mu     sync.Mutex
	readAt time.Time
	rows   []any
}

var projectCatalogs sync.Map

type projectProvider func(context.Context, string, any, time.Duration) (any, error)

func projectClient(s *service) projectProvider {
	return func(ctx context.Context, method string, args any, timeout time.Duration) (any, error) {
		return requestCodexNative(ctx, s, method, args, timeout)
	}
}

func listNativeProjects(ctx context.Context, call projectProvider) ([]any, error) {
	rows := []any{}
	seen := map[string]bool{}
	var cursor any
	for {
		reply, err := call(ctx, "project/list", object{"cursor": cursor}, 60*time.Second)
		if err != nil {
			return nil, err
		}
		items := arr(field(reply, "data"))
		if items == nil {
			return nil, errors.New("invalid project list")
		}
		rows = append(rows, items...)
		cursor = field(reply, "nextCursor")
		if cursor == nil {
			onRegisteredProjects(rows)
			return rows, nil
		}
		key := wire(cursor)
		if seen[key] {
			return nil, errors.New("project pagination did not advance")
		}
		seen[key] = true
	}
}

func cachedNativeProjects(ctx context.Context, s *service) ([]any, error) {
	value, _ := projectCatalogs.LoadOrStore(s, &projectCatalogCache{})
	cache := value.(*projectCatalogCache)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if time.Since(cache.readAt) >= 30*time.Second {
		at := time.Now()
		rows, err := listNativeProjects(ctx, projectClient(s))
		if err != nil {
			return nil, err
		}
		cache.rows, cache.readAt = rows, at
	}
	return cache.rows, nil
}

func localProjectName(projects []any, directory, projectID string) any {
	if projectID != "" {
		if project := find(projects, "id", projectID); project != nil {
			return project["name"]
		}
		return nil
	}
	depth, candidates := 0, 0
	var selected any
	for _, p := range projects {
		best := 0
		for _, row := range arr(field(p, "roots")) {
			root := text(row, "path")
			if root != "" && projectContains(root, directory) {
				parts := strings.FieldsFunc(filepath.Clean(root), func(r rune) bool { return r == '/' || operatingSystem == "windows" && r == '\\' })
				best = max(best, len(parts)+1)
			}
		}
		switch {
		case best > depth:
			depth, candidates, selected = best, 1, field(p, "name")
		case best > 0 && best == depth:
			candidates++
		}
	}
	if candidates == 1 {
		return selected
	}
	return nil
}

func projectBase(path string) string {
	base := filepath.Base(path)
	if base == "." || base == string(os.PathSeparator) || base == filepath.VolumeName(path) {
		return ""
	}
	return base
}

func projectContains(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func projectPath(root, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(root, path)
}

func projectParentComponent(path string) bool {
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || operatingSystem == "windows" && r == '\\' })
	return slices.Contains(parts, "..")
}

func projectRootError(roots []any) error {
	rows := []string{}
	for _, r := range roots {
		path := text(r, "path")
		name, ok := field(r, "name").(string)
		if !ok {
			name = projectBase(path)
			if name == "" {
				name = path
			}
		}
		rows = append(rows, fmt.Sprintf("%s (%s)", name, path))
	}
	return errors.New("Specify root; available roots: " + strings.Join(rows, ", "))
}

func selectProjectRoot(roots []any, selector string) (object, error) {
	if filepath.IsAbs(selector) || projectParentComponent(selector) {
		return nil, errors.New("root must be a root name or relative path without parent traversal")
	}
	search := filepath.ToSlash(filepath.Clean(selector))
	matches := []any{}
	for _, row := range roots {
		path := filepath.ToSlash(filepath.Clean(text(row, "path")))
		if field(row, "name") == selector || search == "." || path == search || strings.HasSuffix(path, "/"+search) {
			matches = append(matches, row)
		}
	}
	if len(matches) == 1 {
		return obj(matches[0]), nil
	}
	return nil, projectRootError(roots)
}

func selectRegisteredProject(catalog []any, id string) (object, error) {
	if project := find(catalog, "id", id); project != nil {
		return project, nil
	}
	candidates := []any{}
	for _, p := range catalog {
		if field(p, "name") == id {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 1 {
		return obj(candidates[0]), nil
	}
	code := "PROJECT_NOT_FOUND"
	hint := fmt.Sprintf("No registered project matches %s. Select a registered project ID or unique name from query projects.", wire(id))
	if len(candidates) > 1 {
		code = "PROJECT_AMBIGUOUS"
		hint = fmt.Sprintf("The project name %s matches multiple registered projects. Select a project ID from query projects.", wire(id))
	}
	var match any
	var matchPath string
	count := 0
	for _, p := range catalog {
		for _, row := range arr(field(p, "roots")) {
			if path, ok := field(row, "path").(string); ok && projectBase(path) == id {
				match, matchPath, count = p, path, count+1
			}
		}
	}
	if count == 1 {
		hint += fmt.Sprintf(" The matching root %s belongs to project %s (ID %s). Retry with that registered ID or unique name.",
			wire(matchPath), wire(text(match, "name")), wire(text(match, "id")))
	}
	return nil, errors.New(wire(object{"code": code, "message": hint, "next": object{"via": "query", "op": "projects", "args": object{}, "hint": hint}}))
}

func resolveRegisteredProjectRoot(ctx context.Context, project object, selector *string, forExecution bool) (object, error) {
	roots := arr(project["roots"])
	if roots == nil {
		return nil, errors.New("project has no directories")
	}
	if selector != nil {
		return selectProjectRoot(roots, *selector)
	}
	if len(roots) == 1 {
		return obj(roots[0]), nil
	}
	if forExecution {
		return nil, projectRootError(roots)
	}
	named := []any{}
	for _, row := range roots {
		if projectBase(text(row, "path")) == text(project, "name") {
			named = append(named, row)
		}
	}
	if len(named) == 1 {
		return obj(named[0]), nil
	}
	repos := []any{}
	for _, candidate := range roots {
		path := text(candidate, "path")
		top, err := projectGit(ctx, path, "rev-parse", "--show-toplevel")
		if err != nil {
			continue
		}
		root, err := canonicalProjectPath(path)
		if err != nil {
			continue
		}
		if actual, err := canonicalProjectPath(strings.TrimSpace(top)); err == nil && actual == root {
			repos = append(repos, candidate)
		}
	}
	if len(repos) == 1 {
		return obj(repos[0]), nil
	}
	return nil, projectRootError(roots)
}

func canonicalProjectPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(absolute)
}

func resolveProjectRoot(ctx context.Context, s *service, ref string, selector *string, forExecution bool, call projectProvider) (object, error) {
	if ref == "" {
		return nil, errors.New("PROJECT_REQUIRED_FOR_RELATIVE_PATH")
	}
	path, projectID, name := ref, ref, projectBase(ref)
	if filepath.IsAbs(ref) {
		if selector != nil {
			if _, err := selectProjectRoot([]any{object{"path": ref}}, *selector); err != nil {
				return nil, err
			}
		}
	} else {
		var rows []any
		var err error
		if call != nil {
			rows, err = listNativeProjects(ctx, call)
		} else {
			rows, err = cachedNativeProjects(ctx, s)
		}
		if err != nil {
			return nil, err
		}
		project, err := selectRegisteredProject(rows, ref)
		if err != nil {
			return nil, err
		}
		selected, err := resolveRegisteredProjectRoot(ctx, project, selector, forExecution)
		if err != nil {
			return nil, err
		}
		path, projectID, name = text(selected, "path"), text(project, "id"), text(project, "name")
	}
	if !forExecution {
		if err := checkProtectedPath(path); err != nil {
			return nil, err
		}
	}
	actual, err := canonicalProjectPath(path)
	if err != nil {
		return nil, err
	}
	if !forExecution {
		if err := checkProtectedPath(actual); err != nil {
			return nil, err
		}
	}
	if info, err := os.Stat(actual); err != nil || !info.IsDir() {
		return nil, errors.New("project must be a directory")
	}
	return object{"id": projectID, "name": name, "root": actual}, nil
}

func resolveProjectArgs(ctx context.Context, s *service, args object) (object, error) {
	return resolveProjectRoot(ctx, s, text(args, "project"), optionalProjectString(args["root"]), false, nil)
}

func optionalProjectString(value any) *string {
	if text, ok := value.(string); ok {
		return &text
	}
	return nil
}

func projectWorkingDirectory(ctx context.Context, s *service, args object) (any, error) {
	if value, ok := args["cwd"]; ok {
		return value, nil
	}
	project, err := resolveProjectRoot(ctx, s, text(args, "project"), optionalProjectString(args["root"]), true, nil)
	return project["root"], err
}

func dispatchProject(ctx context.Context, s *service, args object, call projectProvider) (object, *string, error) {
	project, err := resolveProjectRoot(ctx, s, text(args, "project"), optionalProjectString(args["root"]), false, call)
	if err != nil {
		return nil, nil, err
	}
	if id := text(project, "id"); !filepath.IsAbs(id) {
		return project, &id, nil
	}
	if call == nil {
		call = projectClient(s)
	}
	rows, err := listNativeProjects(ctx, call)
	if err != nil {
		return nil, nil, err
	}
	matched := map[string]bool{}
	for _, row := range rows {
		for _, r := range arr(field(row, "roots")) {
			if path, err := canonicalProjectPath(text(r, "path")); err == nil && path == project["root"] {
				matched[text(row, "id")] = true
			}
		}
	}
	if len(matched) == 1 {
		for id := range matched {
			return project, &id, nil
		}
	}
	return project, nil, nil
}
