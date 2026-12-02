package core

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

func queryProject(ctx context.Context, s *service, action string, args object) (object, error) {
	if _, path := args["path"]; action == "git" && args["operation"] == "show" && path {
		return nil, errors.New(wire(invalidArguments("git", "path", "git show returns commit metadata and does not accept path. Use git operation:diff with baseRevision:<commit>^, revision:<commit> and path to read a file's commit diff.")))
	}
	requestedPath := text(args, "path")
	_, revision := args["revision"]
	_, hasProject := args["project"]
	if (action == "read" || action == "tree" || action == "search") && filepath.IsAbs(requestedPath) && !revision && (action != "read" || !hasProject) {
		if _, project := args["project"].(string); project && args["view"] == "review" {
			original, err := resolveProjectArgs(ctx, s, args)
			if err != nil {
				return nil, err
			}
			if err := reviewProjectPath(text(original, "root"), requestedPath); err != nil {
				return nil, err
			}
		}
		args = maps.Clone(args)
		if action == "read" {
			name := projectBase(requestedPath)
			if name == "" {
				return nil, errors.New("INVALID_PATH")
			}
			args["project"], args["path"] = filepath.Dir(requestedPath), name
		} else {
			args["project"], args["path"] = requestedPath, ""
		}
	}
	project, err := resolveProjectArgs(ctx, s, args)
	if err != nil {
		return nil, err
	}
	root := text(project, "root")
	started := now()
	review, includeSource := args["view"] == "review", args["includeSource"] == true
	if review {
		if err := reviewProjectPath(root, ""); err != nil {
			return nil, err
		}
	}
	status := action == "git" && args["operation"] == "status"
	var source object
	if includeSource || status {
		source, err = projectState(ctx, project)
		if err != nil {
			if status {
				return nil, err
			}
			source = object{"error": err.Error()}
		}
	}
	skips, sourceSkips := map[string]int{}, map[string]int{}
	projectFilteredState(root, source, review, sourceSkips)
	file := text(args, "path")
	if strings.ContainsRune(file, 0) {
		return nil, errors.New("invalid path")
	}
	if review && file != "" {
		if err := reviewProjectPath(root, file); err != nil {
			return nil, err
		}
	}
	var data object
	var images []any
	switch action {
	case "overview":
		data, err = overviewProject(ctx, project, review, skips)
	case "tree":
		data, err = projectTree(ctx, root, file, args, review, skips)
	case "read":
		data, images, err = projectRead(ctx, root, file, args)
	case "search":
		data, err = projectSearch(ctx, root, file, args, review, skips)
	case "git":
		if status {
			data, skips = clone(source), maps.Clone(sourceSkips)
		} else {
			data, err = projectGitQuery(ctx, root, file, args, review, skips)
		}
	default:
		return nil, errors.New("Unknown project query")
	}
	if err != nil {
		return nil, err
	}
	if action == "read" && args["revision"] == nil {
		data["metadata"] = projectMetadata(projectPath(root, file))
	}
	if (action == "read" || action == "tree") && filepath.IsAbs(requestedPath) {
		data["path"] = requestedPath
	}
	if includeSource {
		paged := data["nextLine"] != nil || data["nextOffset"] != nil
		partialSnippets := slices.ContainsFunc(arr(data["results"]), func(result any) bool { return field(result, "matchesComplete") == false })
		coverage, sourceCoverage := "complete", "complete"
		if paged || partialSnippets || len(skips) > 0 || data["changesTruncated"] == true || data["truncatedPaths"] == true || data["truncated"] == true || data["state"] == "restricted" {
			coverage = "partial"
		}
		if source["changesTruncated"] == true || len(sourceSkips) > 0 {
			sourceCoverage = "partial"
		}
		data["coverage"] = object{"state": coverage, "paged": paged, "snippetsComplete": !partialSnippets, "skippedByReason": skips}
		view := "raw"
		if review {
			view = "review"
		}
		source["consistency"], source["statusHashScope"], source["observationStartedAt"], source["observationEndedAt"], source["view"] = "best-effort", "git-status-text-not-workspace-content", started, now(), view
		source["coverage"] = object{"state": sourceCoverage, "skippedByReason": sourceSkips}
	}
	if expected, ok := args["expectedHash"].(string); ok {
		actual := data["listingHash"]
		if action == "read" {
			actual = data["sha256"]
		}
		if actual != expected {
			return nil, errors.New("CONTENT_CHANGED_RESTART_PAGINATION")
		}
	}
	result := object{"data": data}
	if includeSource {
		result["source"] = source
	}
	if len(images) > 0 {
		result["_connectorImageContent"] = images
	}
	return result, nil
}

func resolveContextProject(ctx context.Context, s *service, reference string) (object, error) {
	return resolveProjectRoot(ctx, s, reference, nil, false, nil)
}

func readContextWorkspace(ctx context.Context, s *service, args object) (object, error) {
	return queryProject(ctx, s, "git", args)
}

func init() {
	registerServiceStartup(func(_ context.Context, s *service) error {
		s.cleanup = append(s.cleanup, func() { projectCatalogs.Delete(s) })
		return nil
	})
	registerOperation("projects", func(ctx context.Context, request operationRequest) (any, error) {
		projects, err := listNativeProjects(ctx, projectClient(request.service))
		if err != nil {
			return nil, err
		}
		return object{"observedAt": now(), "source": "codex-app-server:project/list", "projects": projects}, nil
	}, nil)
	for _, action := range []string{"overview", "tree", "search", "read", "git"} {
		registerOperation(action, func(ctx context.Context, request operationRequest) (any, error) {
			result, err := queryProject(ctx, request.service, action, request.args)
			if err != nil {
				return nil, err
			}
			if action == "overview" {
				permissions, err := request.service.management(ctx, "permissions", "GET", object{})
				if err != nil {
					return nil, err
				}
				result["permissions"] = permissions
			}
			return result, nil
		}, nil)
	}
	registerOperation("git_write", func(ctx context.Context, request operationRequest) (any, error) {
		return runControlMutation(ctx, request, "git_write", request.args, func(ctx context.Context, row object) (any, error) {
			row["submissionStage"] = "submitting"
			if err := coreReceiptStore().checkpoint(ctx, row); err != nil {
				return nil, err
			}
			return projectGitWrite(ctx, request.service, obj(row["arguments"]))
		})
	}, nil)
}
