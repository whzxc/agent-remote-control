package core

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
)

func selectFields(value any, names ...string) object {
	result := object{}
	for _, key := range names {
		if v, present := obj(value)[key]; present {
			result[key] = v
		}
	}
	return result
}

func receiptSummary(value any) (any, error) {
	row := obj(value)
	if row == nil {
		return nil, errors.New("INVALID_RECEIPT")
	}
	row = maps.Clone(row)
	result := row["result"]
	summary := selectFields(result, "error", "threadId")
	for _, key := range []string{"thread", "resolved"} {
		if data, exists := obj(result)[key]; exists {
			if key == "thread" {
				summary[key] = selectFields(data, "id", "name", "cwd")
			} else {
				resolved := selectFields(data, "cwd")
				if thread, exists := obj(data)["thread"]; exists {
					resolved["thread"] = selectFields(thread, "id", "name", "cwd")
				}
				summary[key] = resolved
			}
		}
	}
	row["result"] = summary
	if task := obj(row["task"]); task != nil {
		trimmed := selectFields(task, "origin", "agentAccountId", "detailsRecorded", "kind", "title", "project", "directory", "threadId", "model", "effort", "promptTruncated")
		if rawPrompt, ok := task["prompt"].(string); ok {
			preview, truncated := promptPreview(rawPrompt)
			trimmed["prompt"] = preview
			if truncated || task["promptTruncated"] == true {
				trimmed["promptTruncated"] = true
			}
		}
		row["task"] = trimmed
	}
	if strings.HasPrefix(text(row, "operation"), "agent_") {
		args := selectFields(row["arguments"], "approval", "title", "cwd", "model", "promptTruncated")
		if rawPrompt, ok := obj(row["arguments"])["prompt"].(string); ok {
			preview, truncated := promptPreview(rawPrompt)
			args["prompt"] = preview
			if truncated || field(row["arguments"], "promptTruncated") == true {
				args["promptTruncated"] = true
			}
		}
		row["arguments"] = args
	} else {
		delete(row, "arguments")
	}
	delete(row, "coordinationPending")
	delete(row, "coordination")
	delete(row, "turnBaseline")
	delete(row, "digest")
	return row, nil
}
func isReceiptPath(path string) bool {
	if filepath.Ext(path) != ".json" {
		return false
	}
	_, err := uuid.Parse(strings.TrimSuffix(filepath.Base(path), ".json"))
	return err == nil
}

type receiptIndexRow struct {
	stamp *fileStamp
	raw   []byte
}

func decodeReceiptIndexRow(raw []byte) object {
	if len(raw) == 0 {
		return nil
	}
	var row object
	if unmarshalJSON(raw, &row) != nil {
		return nil
	}
	return row
}

type receiptIndex struct {
	sync.Mutex
	owner    string
	rows     map[string]receiptIndexRow
	changes  []receiptChange
	revision uint64
	watch    *fileChanges
	repair   repairCursor
	after    string
}
type receiptChange struct {
	revision uint64
	path     string
}

var receiptIndexes sync.Map

func findReceiptIndex(ctx context.Context, owner string) (*receiptIndex, error) {
	owner = physicalPath(owner)
	if err := indexAvailable(ctx, owner); err != nil {
		return nil, err
	}
	value, _ := receiptIndexes.LoadOrStore(owner, &receiptIndex{owner: owner})
	return value.(*receiptIndex), nil
}
func (i *receiptIndex) initialize(ctx context.Context) error {
	if i.rows != nil {
		return nil
	}
	watch := newFileChanges()
	watch.add(filepath.Join(i.owner, ".index-watch"))
	installed := false
	defer func() {
		if !installed {
			i.rows, i.watch = nil, nil
			watch.close()
		}
	}()
	err := openIndex(ctx, i.owner, "receipts", isReceiptPath, func(value any) bool { return obj(value) != nil }, receiptSummary, func(rows map[string]indexEntry) error {
		i.rows = make(map[string]receiptIndexRow, len(rows))
		for key, entry := range rows {
			i.rows[filepath.Join(i.owner, key)] = receiptIndexRow{stamp: entry.Stamp, raw: []byte(wire(entry.Row))}
		}
		i.watch = watch
		return nil
	})
	if err != nil {
		return err
	}
	installed = true
	return nil
}
func (i *receiptIndex) refresh(ctx context.Context, path string) error {
	stamp, err := readStamp(path)
	if err != nil {
		return err
	}
	if stampSame(stamp, i.rows[path].stamp) {
		return nil
	}
	var candidate *indexEntry
	if stamp != nil {
		recordFileCost(fileCost{Context: ctx, Path: path, CacheMisses: 1})
		candidate, err = indexCanonical(path, receiptSummary, &indexProfile{ctx: ctx})
		if err != nil {
			return err
		}
	}
	if stamp == nil {
		recordFileCost(fileCost{Context: ctx, Path: path, Rows: 1})
	}
	var summary any
	if candidate != nil {
		summary = candidate.Row
	}
	if err := indexUpdate(ctx, path, summary); err != nil {
		return err
	}
	if candidate != nil {
		i.rows[path] = receiptIndexRow{stamp: candidate.Stamp, raw: []byte(wire(candidate.Row))}
	} else {
		delete(i.rows, path)
	}
	i.revision++
	i.changes = append(i.changes, receiptChange{i.revision, path})
	if len(i.changes) > 8192 {
		i.changes = append([]receiptChange(nil), i.changes[len(i.changes)-8192:]...)
	}
	return nil
}
func (i *receiptIndex) drain(ctx context.Context) error {
	if err := i.initialize(ctx); err != nil {
		return err
	}
	paths, failed := i.watch.drain()
	for at, path := range paths {
		if filepath.Dir(path) == i.owner && isReceiptPath(path) {
			if err := i.refresh(ctx, path); err != nil {
				for _, pending := range paths[at:] {
					i.watch.changed(pending)
				}
				return err
			}
		}
	}
	if !failed {
		return nil
	}
	ctx = withRuntimeCost(ctx, "indexRepair", "dirty")
	keys := slices.Sorted(maps.Keys(i.rows))
	begin, _ := slices.BinarySearch(keys, i.after)
	if begin < len(keys) && keys[begin] == i.after {
		begin++
	}
	batch := keys[begin:min(len(keys), begin+32)]
	i.after = ""
	if len(batch) > 0 {
		i.after = batch[len(batch)-1]
	}
	recordFileCost(fileCost{Context: ctx, Path: i.owner, Rows: len(batch)})
	for _, path := range batch {
		if err := i.refresh(ctx, path); err != nil {
			return err
		}
	}
	next, err := repairPaths(i.owner, &i.repair, 32)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	recordFileCost(fileCost{Context: ctx, Path: i.owner, Rows: len(next)})
	for _, path := range next {
		if isReceiptPath(path) {
			if err := i.refresh(ctx, path); err != nil {
				return err
			}
		}
	}
	return nil
}
func readReceiptProjection(ctx context.Context, path string) (object, error) {
	ctx = withRuntimeCost(ctx, "receiptProjection", "poll")
	index, err := findReceiptIndex(ctx, filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	index.Lock()
	defer index.Unlock()
	if err := index.drain(ctx); err != nil {
		return nil, err
	}
	path = filepath.Join(index.owner, filepath.Base(path))
	if err := index.refresh(ctx, path); err != nil {
		return nil, err
	}
	recordFileCost(fileCost{Context: ctx, Path: path, CacheHits: 1})
	row := decodeReceiptIndexRow(index.rows[path].raw)
	if row == nil {
		return nil, errors.New("INVALID_RECEIPT")
	}
	return row, nil
}

type receiptProjectionUpdate struct {
	key string
	row object
}

func receiptProjectionUpdates(ctx context.Context, owner string, revision *uint64) (uint64, bool, []receiptProjectionUpdate, error) {
	ctx = withRuntimeCost(ctx, "receiptProjection", "poll")
	index, err := findReceiptIndex(ctx, owner)
	if err != nil {
		return 0, false, nil, err
	}
	index.Lock()
	defer index.Unlock()
	if err := index.drain(ctx); err != nil {
		return 0, false, nil, err
	}
	var minRevision uint64
	if len(index.changes) > 0 {
		minRevision = index.changes[0].revision - 1
	}
	reset := revision == nil || *revision < minRevision
	selected := map[string]bool{}
	if reset {
		for path := range index.rows {
			selected[path] = true
		}
	} else {
		for _, change := range index.changes {
			if change.revision > *revision {
				selected[change.path] = true
			}
		}
	}
	currentRuntimeCost(ctx).scanSet.Store(uint64(len(selected)))
	recordFileCost(fileCost{Context: ctx, Path: owner, Rows: len(selected)})
	updates := []receiptProjectionUpdate{}
	for _, path := range slices.Sorted(maps.Keys(selected)) {
		key := strings.TrimSuffix(filepath.Base(path), ".json")
		updates = append(updates, receiptProjectionUpdate{key, decodeReceiptIndexRow(index.rows[path].raw)})
	}
	return index.revision, reset, updates, nil
}
func seedReceiptIndex(ctx context.Context, owner string) error {
	index, err := findReceiptIndex(ctx, owner)
	if err != nil {
		return err
	}
	index.Lock()
	defer index.Unlock()
	return index.drain(ctx)
}
func closeReceiptIndex(directory string) {
	key := physicalPath(directory)
	if value, ok := receiptIndexes.LoadAndDelete(key); ok {
		index := value.(*receiptIndex)
		index.Lock()
		defer index.Unlock()
		if index.watch != nil {
			index.watch.close()
		}
		if index.repair.dir != nil {
			_ = index.repair.dir.Close()
		}
	}
}
