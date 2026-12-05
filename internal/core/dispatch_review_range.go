package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const reviewPageBytes = 48 * 1024
const reviewSnapshotBytes = 8 * 1024 * 1024
const reviewSnapshotTTL = 5 * time.Minute

type reviewScope struct {
	project, root, common, lane string
}

type reviewTurn struct {
	thread, turn string
}

type reviewRangeRecord struct {
	reviewTurn
	agent string
	at    time.Time
	row   object
}

type reviewRangeSnapshot struct {
	id, secret, owner string
	expires           time.Time
	rows              []object
	scope, coverage   object
	limit             int
}

var reviewRangeSnapshots struct {
	sync.Mutex
	items []reviewRangeSnapshot
}

func reviewRangeError(code, message string) error {
	return dispatchObjectError(object{"code": code, "message": message,
		"next": object{"via": "query", "op": "guide", "args": object{"op": "task_reviews"}}})
}

func resolveReviewScope(ctx context.Context, s *service, args object) (reviewScope, error) {
	ref := text(args, "project")
	projects, err := cachedNativeProjects(ctx, s)
	if err != nil {
		return reviewScope{}, err
	}
	var project, root object
	var path string
	if filepath.IsAbs(ref) {
		target, err := canonicalProjectPath(ref)
		if err != nil {
			return reviewScope{}, err
		}
		var bestRootLen int
		var nestedAmbiguous bool
		for _, entry := range projects {
			for _, candidate := range arr(field(entry, "roots")) {
				actual, err := canonicalProjectPath(text(candidate, "path"))
				if err != nil {
					continue
				}
				if actual == target {
					if path == target {
						return reviewScope{}, reviewRangeError("PROJECT_AMBIGUOUS", "Select a registered project ID and root.")
					}
					project, root, path, bestRootLen, nestedAmbiguous = obj(entry), obj(candidate), target, len(actual), false
				} else if path == "" && projectContains(actual, target) {
					if len(actual) > bestRootLen {
						project, root, bestRootLen, nestedAmbiguous = obj(entry), obj(candidate), len(actual), false
					} else if len(actual) == bestRootLen && bestRootLen > 0 {
						nestedAmbiguous = true
					}
				}
			}
		}
		if path == "" && root != nil {
			if nestedAmbiguous {
				return reviewScope{}, reviewRangeError("PROJECT_AMBIGUOUS", "Select a registered project ID and root.")
			}
			info, err := os.Stat(target)
			if err != nil || !info.IsDir() {
				return reviewScope{}, reviewRangeError("PROJECT_NOT_FOUND", "Use a registered project ID and root, or an existing directory under a registered root.")
			}
			path = target
		}
		if root == nil || args["root"] != nil {
			return reviewScope{}, reviewRangeError("PROJECT_NOT_FOUND", "Use a registered project ID and root, or an absolute directory path under a registered root.")
		}
	} else {
		project, err = selectRegisteredProject(projects, ref)
		if err != nil {
			return reviewScope{}, err
		}
		root, err = resolveRegisteredProjectRoot(ctx, project, optionalProjectString(args["root"]), false)
		if err != nil {
			return reviewScope{}, err
		}
		path, err = canonicalProjectPath(text(root, "path"))
		if err != nil {
			return reviewScope{}, err
		}
	}
	if err := checkProtectedPath(path); err != nil {
		return reviewScope{}, err
	}
	scope := reviewScope{project: text(project, "id"), root: path, lane: text(args, "lane")}
	scope.common, _ = coordinationGitCommon(path)
	if scope.lane != "" {
		if _, err := coordinationResource("lane:" + scope.project + "/" + scope.lane); err != nil {
			return reviewScope{}, err
		}
		if scope.common == "" {
			return reviewScope{}, reviewRangeError("REVIEW_LANE_UNAVAILABLE", "Select a registered Git root for the lane.")
		}
		landed, err := reviewLaneLanded(ctx, scope)
		if err != nil {
			return reviewScope{}, err
		}
		if !landed {
			return reviewScope{}, reviewRangeError("REVIEW_LANE_UNAVAILABLE", "No landing evidence is available for this lane. Read the registered project or select a landed lane.")
		}
	}
	return scope, nil
}

func reviewLaneLanded(ctx context.Context, scope reviewScope) (bool, error) {
	reader := coordinationRefReader{}
	refs, err := reader.refs(scope.common, nil)
	if err != nil {
		return false, err
	}
	if lane := refs["refs/heads/wt/"+scope.lane]; lane != "" {
		_, err := projectGit(ctx, scope.root, "merge-base", "--is-ancestor", lane, refs["refs/heads/main"])
		return err == nil, ctx.Err()
	}
	resource := "lane:" + scope.project + "/" + scope.lane
	files, err := reviewRangeEntries(filepath.Join(root(), "coordination", "tooling"))
	if err != nil {
		return false, err
	}
	for _, file := range files {
		if file.kind.IsDir() || !strings.HasSuffix(file.path, ".json") {
			continue
		}
		value, err := cachedJSONInContext(ctx, file.path)
		if err != nil {
			return false, err
		}
		for _, event := range arr(field(value, "coordinationPending")) {
			if field(event, "kind") == "lane.landed" && field(event, "status") == "succeeded" &&
				slices.Contains(axStrings(field(event, "resources")), resource) {
				return true, nil
			}
		}
	}
	return false, nil
}

func collectReviewRange(ctx context.Context, session string, from, to time.Time) ([]reviewRangeRecord, map[reviewTurn]string, time.Time, int, error) {
	dispatchRecordsMu.Lock()
	defer dispatchRecordsMu.Unlock()
	to = minTime(to, time.Now().UTC().Truncate(time.Millisecond))
	directories := map[reviewTurn]string{}
	records := map[string]reviewRangeRecord{}
	gaps := map[reviewTurn]reviewRangeRecord{}
	invalid := 0
	add := func(thread, turn, agent string, review object) {
		if review == nil {
			return
		}
		at, err := time.Parse(time.RFC3339Nano, text(review, "reviewedAt"))
		if err == nil && (at.Before(from) || !at.Before(to)) {
			return
		}
		request := text(review, "requestId")
		if err != nil || thread == "" || turn == "" || request == "" {
			invalid++
			return
		}
		review = clone(review)
		normalizeDispatchReview(review, true)
		row := object{"reviewId": request, "threadId": thread, "turnId": turn, "reviewedAt": at.UTC().Format(time.RFC3339Nano)}
		for _, key := range []string{"verdict", "foundBy", "defects", "defectClasses", "advisory", "note"} {
			row[key] = review[key]
		}
		records[request] = reviewRangeRecord{reviewTurn{thread, turn}, agent, at, row}
	}
	for _, base := range []string{filepath.Join(root(), "dispatches"), filepath.Join(root(), "reviews")} {
		dirs, err := reviewRangeEntries(base)
		if err != nil {
			return nil, nil, to, invalid, err
		}
		for _, dir := range dirs {
			thread := filepath.Base(dir.path)
			if !dir.kind.IsDir() || uuid.Validate(thread) != nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, nil, to, invalid, err
			}
			rows, err := readDispatchRowsInContext(ctx, dir.path)
			if err != nil {
				return nil, nil, to, invalid, err
			}
			for _, row := range rows {
				turn := text(row, "turnId")
				agent := text(row, "agent")
				if cwd := text(row, "cwd"); cwd != "" {
					directories[reviewTurn{thread, turn}] = cwd
				}
				observations := dispatchReviewObservations(row)
				var oldest time.Time
				for _, observation := range observations {
					add(thread, turn, agent, obj(observation))
					if at, err := time.Parse(time.RFC3339Nano, text(observation, "reviewedAt")); err == nil && (oldest.IsZero() || at.Before(oldest)) {
						oldest = at
					}
				}
				if row["reviewHistoryGap"] == true && (oldest.IsZero() || from.Before(oldest)) {
					key := reviewTurn{thread, turn}
					gaps[key] = reviewRangeRecord{reviewTurn: key, agent: agent}
				}
			}
		}
	}
	for _, store := range []receiptStore{coreReceiptStore(), agentReceiptStore()} {
		files, err := reviewRangeEntries(store.base)
		if err != nil {
			return nil, nil, to, invalid, err
		}
		for _, file := range files {
			if file.kind.IsDir() || !strings.HasSuffix(file.path, ".json") || uuid.Validate(strings.TrimSuffix(filepath.Base(file.path), ".json")) != nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, nil, to, invalid, err
			}
			value, err := cachedJSONInContext(ctx, file.path)
			if err != nil {
				return nil, nil, to, invalid, err
			}
			thread, turn := text(value, "threadId"), text(value, "turnId")
			result := obj(field(value, "result"))
			switch text(value, "operation") {
			case "review", "codex_review", "agent_review":
				state := readReceiptState(text(value, "state"), field(value, "backendSession") == session)
				if state == receiptReserved || state == receiptExecuting {
					if at, err := time.Parse(time.RFC3339Nano, text(value, "createdAt")); err == nil {
						to = minTime(to, at)
					} else {
						invalid++
					}
				}
				if state != receiptCompleted {
					continue
				}
				thread = str(dispatchFirstString(result["threadId"], result["taskId"], thread, field(value, "taskId")))
				turn = str(dispatchFirstString(result["turnId"], turn))
				agent := text(result, "agent")
				if field(value, "operation") != "agent_review" {
					agent = "codex"
				}
				if obj(result["review"]) == nil {
					invalid++
					continue
				}
				add(thread, turn, agent, obj(result["review"]))
			default:
				if cwd := text(field(value, "task"), "directory"); cwd != "" && thread != "" && turn != "" {
					directories[reviewTurn{thread, turn}] = cwd
				}
			}
		}
	}
	result := make([]reviewRangeRecord, 0, len(records)+len(gaps))
	for _, record := range records {
		if record.at.Before(to) {
			result = append(result, record)
		}
	}
	for _, gap := range gaps {
		result = append(result, gap)
	}
	slices.SortFunc(result, func(a, b reviewRangeRecord) int {
		if order := a.at.Compare(b.at); order != 0 {
			return order
		}
		return strings.Compare(text(a.row, "reviewId"), text(b.row, "reviewId"))
	})
	return result, directories, to, invalid, nil
}

func reviewRangeEntries(path string) ([]directoryEntry, error) {
	files, err := cachedEntries(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return files, err
}

func (scope reviewScope) match(ctx context.Context, record reviewRangeRecord, cwd string) (bool, bool) {
	path := nativeChangeBaselinePath(record.thread, record.turn)
	baseline, _ := cachedJSONInContext(ctx, path)
	if cwd == "" {
		cwd = text(baseline, "cwd")
	}
	if !filepath.IsAbs(cwd) {
		return false, false
	}
	if actual, err := canonicalProjectPath(cwd); err == nil {
		cwd = actual
	}
	if scope.lane == "" && projectContains(scope.root, cwd) {
		return true, true
	}
	common, ref := text(baseline, "commonDir"), text(baseline, "ref")
	if common == "" && scope.common != "" {
		if gitDir, err := projectGit(ctx, cwd, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil {
			common, _ = canonicalProjectPath(strings.TrimSpace(gitDir))
		}
	}
	if common == "" {
		_, err := os.Stat(cwd)
		return false, err == nil
	}
	if common != scope.common {
		return false, true
	}
	lane, isLane := strings.CutPrefix(ref, "refs/heads/wt/")
	if !isLane && ref == "" {
		if branch, err := projectGit(ctx, cwd, "symbolic-ref", "-q", "HEAD"); err == nil {
			lane, isLane = strings.CutPrefix(strings.TrimSpace(branch), "refs/heads/wt/")
		}
	}
	return isLane && (scope.lane == "" || scope.lane == lane), isLane || ref != "" || projectContains(scope.root, cwd)
}

func reviewTaskDirectory(ctx context.Context, s *service, record reviewRangeRecord) string {
	if path, err := nativeAgentTaskPath(record.thread); err == nil {
		if value, err := cachedJSONInContext(ctx, path); err == nil && text(value, "cwd") != "" {
			return text(value, "cwd")
		}
	}
	if record.agent != "" && record.agent != "codex" {
		return ""
	}
	response, _ := requestCodexNative(ctx, s, "thread/read", object{"threadId": record.thread, "includeTurns": false}, 5*time.Second)
	return text(field(response, "thread"), "cwd")
}

func dispatchReviewRange(ctx context.Context, r operationRequest) (any, error) {
	origin := currentOrigin(ctx)
	if text(origin, "authType") == "peer" {
		return nil, reviewRangeError("DEVICE_TASK_NOT_VISIBLE", "Paired controllers can read reviews only for visible tasks by id.")
	}
	owner := wire(selectFields(origin, "sourceId", "authType", "ingressId", "deviceId"))
	if cursor := text(r.args, "cursor"); cursor != "" {
		return readReviewRangePage(owner, cursor)
	}
	args := obj(r.args["range"])
	from, fromErr := time.Parse(time.RFC3339Nano, text(args, "from"))
	to, toErr := time.Parse(time.RFC3339Nano, text(args, "to"))
	if fromErr != nil || toErr != nil || !from.Before(to) {
		return nil, reviewRangeError("INVALID_ARGUMENTS", "Supply an increasing RFC3339 review time range.")
	}
	scope, err := resolveReviewScope(ctx, r.service, args)
	if err != nil {
		return nil, err
	}
	records, directories, to, invalid, err := collectReviewRange(ctx, text(r.service.metadata, "instance"), from, to)
	if err != nil {
		return nil, err
	}
	if to.Before(from) {
		return nil, reviewRangeError("REVIEW_RANGE_NOT_READY", "The start of the requested range is ahead of the review watermark.")
	}
	rows, bytes, unknown, truncated := []object{}, 0, 0, 0
	taskDirectories := map[string]string{}
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cwd := directories[record.reviewTurn]
		matches, known := scope.match(ctx, record, cwd)
		if !known && cwd == "" {
			if _, ok := taskDirectories[record.thread]; !ok {
				taskDirectories[record.thread] = reviewTaskDirectory(ctx, r.service, record)
			}
			if cwd := taskDirectories[record.thread]; cwd != "" {
				matches, known = scope.match(ctx, record, cwd)
			}
		}
		if record.row == nil {
			if matches || !known {
				truncated++
			}
			continue
		}
		if !known {
			unknown++
		}
		if matches {
			size := len(wire(record.row)) + 1
			bytes += size
			if bytes > reviewSnapshotBytes || size > reviewPageBytes {
				return nil, reviewRangeError("REVIEW_SNAPSHOT_CAPACITY", "The snapshot exceeds its byte budget. Retry with a shorter time range or report an oversized retained review.")
			}
			rows = append(rows, record.row)
		}
	}
	coverage := object{"state": "complete", "from": from.UTC().Format(time.RFC3339Nano), "to": to.UTC().Format(time.RFC3339Nano),
		"unattributed": unknown, "invalid": invalid, "truncatedTurns": truncated, "total": len(rows)}
	if unknown != 0 || invalid != 0 || truncated != 0 {
		coverage["state"] = "partial"
	}
	snapshot := reviewRangeSnapshot{id: id(), secret: id(), owner: owner, expires: time.Now().Add(reviewSnapshotTTL),
		rows: rows, scope: object{"project": scope.project, "root": scope.root, "lane": args["lane"]}, coverage: coverage,
		limit: int(uintOr(r.args["limit"], 50))}
	first := snapshot.page(0)
	if first["nextCursor"] != nil {
		reviewRangeSnapshots.Lock()
		reviewRangeSnapshots.items = slices.DeleteFunc(reviewRangeSnapshots.items, func(s reviewRangeSnapshot) bool { return time.Now().After(s.expires) })
		if len(reviewRangeSnapshots.items) >= 4 {
			reviewRangeSnapshots.items = reviewRangeSnapshots.items[1:]
		}
		reviewRangeSnapshots.items = append(reviewRangeSnapshots.items, snapshot)
		reviewRangeSnapshots.Unlock()
	}
	return first, nil
}

func (s reviewRangeSnapshot) cursor(offset int) string {
	value := s.id + ":" + strconv.Itoa(offset)
	return value + ":" + hash([]byte(s.secret+":"+value))
}

func (s reviewRangeSnapshot) page(offset int) object {
	end, bytes := offset, 0
	for end < len(s.rows) && end-offset < s.limit {
		bytes += len(wire(s.rows[end])) + 1
		if bytes > reviewPageBytes {
			break
		}
		end++
	}
	page := object{"snapshotId": s.id, "scope": s.scope, "coverage": s.coverage,
		"reviews": s.rows[offset:end], "nextCursor": nil, "advanceTo": nil}
	if end < len(s.rows) {
		page["nextCursor"] = s.cursor(end)
	} else if s.coverage["state"] == "complete" {
		page["advanceTo"] = s.coverage["to"]
	}
	return page
}

func readReviewRangePage(owner, cursor string) (object, error) {
	snapshotID, rest, _ := strings.Cut(cursor, ":")
	index, _, _ := strings.Cut(rest, ":")
	offset, err := strconv.Atoi(index)
	if err == nil && offset > 0 {
		reviewRangeSnapshots.Lock()
		defer reviewRangeSnapshots.Unlock()
		for _, s := range reviewRangeSnapshots.items {
			if s.id == snapshotID && s.owner == owner && time.Now().Before(s.expires) && offset < len(s.rows) && cursor == s.cursor(offset) {
				return s.page(offset), nil
			}
		}
	}
	return nil, reviewRangeError("REVIEW_CURSOR_EXPIRED", "Restart task_reviews with the original range and no cursor.")
}
