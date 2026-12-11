package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/whzxc/agent-remote-control/internal/canonjson"
)

func notificationDirectory() string { return filepath.Join(root(), "notifications") }

func notificationBindingPath(thread, turn string) string {
	return notificationBindingPathIn(notificationDirectory(), thread, turn)
}

func notificationBindingPathIn(directory, thread, turn string) string {
	digest := hash([]byte(wire([]string{thread, turn})))
	return filepath.Join(directory, "tasks", digest+".json")
}

type notificationBindingMeta struct {
	threadID          string
	turnID            string
	sourceID          string
	agent             string
	deviceID          string
	obsState          string
	obsReconciliation string
	createdAt         uint64
	continuationUntil uint64
	scopeEnded        bool
	deviceOpen        bool
	continuationBound bool
	active            bool
	wakeable          bool
	wakeableReusable  bool
	hasPending        bool
	resumable         bool
	pendingTargets    [][2]string
}

func extractNotificationBindingMeta(row object) notificationBindingMeta {
	obs := obj(row["observation"])
	obsState := text(obs, "state")
	obsRec := text(obs, "reconciliation")
	deviceID := text(row["device"], "id")
	var pendingTargets [][2]string
	hasPending := false
	for _, item := range arr(row["deliveries"]) {
		d := obj(item)
		status := text(d, "status")
		if status == "pending" || status == "sending" {
			hasPending = true
			target := [2]string{text(d, "channel"), text(d, "target")}
			if !slices.Contains(pendingTargets, target) {
				pendingTargets = append(pendingTargets, target)
			}
		}
	}
	contBound := row["continuationBound"] == true
	contUntil := uintOr(row["continuationUntil"], 0)
	scopeEnded := row["scopeEnd"] != nil
	sourceID := text(row, "sourceId")
	resumable := sourceID != "" && !scopeEnded && row["device"] == nil && !contBound && contUntil > 0 && notificationContinuationState(obsState) == "interrupted"
	return notificationBindingMeta{
		threadID:          text(row, "threadId"),
		turnID:            text(row, "turnId"),
		sourceID:          sourceID,
		agent:             notificationAgent(row),
		deviceID:          deviceID,
		obsState:          obsState,
		obsReconciliation: obsRec,
		createdAt:         uintOr(row["createdAt"], 0),
		continuationUntil: contUntil,
		scopeEnded:        scopeEnded,
		deviceOpen:        deviceID != "" && notificationDeviceBindingOpen(row, deviceID),
		continuationBound: contBound,
		active:            notificationBindingActive(row),
		wakeable:          notificationBindingWakeable(row, false),
		wakeableReusable:  notificationBindingWakeable(row, true),
		hasPending:        hasPending,
		resumable:         resumable,
		pendingTargets:    pendingTargets,
	}
}

func expiredNotificationMeta(m notificationBindingMeta, now int64, superseded bool) bool {
	return (superseded || m.continuationBound || m.scopeEnded) &&
		notificationTerminal(m.obsState) && !m.hasPending &&
		now-int64(m.createdAt) > 7*24*60*60
}

type notificationIndex struct {
	revision            uint64
	collection          *fileCollection[object]
	pending             map[string]bool
	reconciling         map[string]bool
	exhausted           map[string]bool
	resumable           map[string]bool
	active              map[string]bool
	dirty               map[string]bool
	observedAt          map[string]time.Time
	nextObserveAt       map[string]time.Time
	threads             map[string]map[string]bool
	devices             map[string]map[string]bool
	meta                map[string]notificationBindingMeta
	rawProjections      map[string][]byte
	workers             sync.WaitGroup
	deliveryAt          map[string]int64
	persistedDeliveryAt map[string]int64
	statusViews         map[string]notificationStatusView
	statusOwners        *fileChanges
	nativeEvidence      *fileChanges
	evidence            map[string]map[string]bool
	evidenceByBinding   map[string]notificationEvidenceWatch
}

var notificationIndexes struct {
	sync.Mutex
	owners map[string]*notificationIndex
}

var notificationBindingCache = struct {
	sync.Mutex
	values fileCache[[]byte]
}{
	values: fileCache[[]byte]{
		byteLimit: 1 * 1024 * 1024,
		fileLimit: 128,
		dirLimit:  32,
	},
}

func notificationIndexProjection(value any) (any, error) {
	row := clone(obj(value))
	if row == nil || text(row, "threadId") == "" || text(row, "turnId") == "" {
		return nil, nil
	}
	delete(row, "lifecycle")
	if retry := obj(row["retry"]); retry != nil {
		row["retry"] = selectFields(retry, "status", "reason", "notBefore", "successorTurnId")
	}
	for _, item := range arr(row["deliveries"]) {
		d := obj(item)
		for _, key := range []string{"finalResponse", "externalUserInputs", "changes", "dispatches", "taskError", "reconciliation", "continuation", "recovery", "attempts"} {
			delete(d, key)
		}
		if inter := obj(d["interaction"]); inter != nil {
			d["interaction"] = selectFields(inter, "method", "resolved", "routing")
		}
	}
	return object{"binding": row, "scheduled": false}, nil
}

func notificationBindingActive(row object) bool {
	return row != nil && text(row, "sourceId") != "" && row["scopeEnd"] == nil && row["device"] == nil &&
		!notificationObservationReusable(row) && (row["continuationBound"] != true || !notificationTerminal(text(row["observation"], "state")))
}

func notificationBindingWakeable(row object, includeReusable bool) bool {
	if row == nil || text(row, "sourceId") == "" || row["scopeEnd"] != nil || row["device"] != nil {
		return false
	}
	if notificationBindingActive(row) {
		return true
	}
	if !includeReusable {
		return false
	}
	return row["continuationBound"] != true && (uintOr(row["continuationUntil"], 0) > 0 || text(row["observation"], "state") == "completed")
}

func (i *notificationIndex) hasDue(at time.Time) bool {
	for path := range i.active {
		if i.dirty[path] {
			return true
		}
		next, ok := i.nextObserveAt[path]
		if !ok || !at.Before(next) {
			return true
		}
	}
	return false
}

func (i *notificationIndex) put(path string, row object) {
	i.putRecord(path, row, true)
}

func (i *notificationIndex) putRecord(path string, row object, markDirty bool) {
	old, hadOld := i.meta[path]
	wasActive := i.active[path]
	wasDirty := i.dirty[path]
	wasObservedAt, hasObservedAt := i.observedAt[path]
	wasNextObserveAt, hasNextObserveAt := i.nextObserveAt[path]
	i.revision++
	clear(i.statusViews)
	delete(i.deliveryAt, path)
	delete(i.persistedDeliveryAt, path)
	if hadOld {
		delete(i.devices[old.deviceID], path)
		if len(i.devices[old.deviceID]) == 0 {
			delete(i.devices, old.deviceID)
		}
		delete(i.threads[old.threadID], path)
		if len(i.threads[old.threadID]) == 0 {
			delete(i.threads, old.threadID)
		}
	}
	delete(i.pending, path)
	delete(i.active, path)
	delete(i.dirty, path)
	delete(i.observedAt, path)
	delete(i.nextObserveAt, path)
	delete(i.reconciling, path)
	delete(i.exhausted, path)
	delete(i.resumable, path)
	delete(i.collection.rows, path)
	if row == nil {
		delete(i.meta, path)
		delete(i.rawProjections, path)
		i.removeEvidence(path)
		return
	}
	m := extractNotificationBindingMeta(row)
	i.meta[path] = m
	i.rawProjections[path] = []byte(wire(row))
	if i.threads[m.threadID] == nil {
		i.threads[m.threadID] = map[string]bool{}
	}
	i.threads[m.threadID][path] = true
	if m.deviceOpen {
		if i.devices[m.deviceID] == nil {
			i.devices[m.deviceID] = map[string]bool{}
		}
		i.devices[m.deviceID][path] = true
	}
	if m.hasPending {
		i.pending[path] = true
	}
	switch m.obsReconciliation {
	case "pending-after-restart":
		i.reconciling[path] = true
	case "unavailable-after-restart":
		i.exhausted[path] = true
	}
	if m.active {
		i.active[path] = true
		if markDirty || !wasActive || wasDirty {
			i.dirty[path] = true
		} else {
			if hasObservedAt {
				i.observedAt[path] = wasObservedAt
			}
			if hasNextObserveAt {
				i.nextObserveAt[path] = wasNextObserveAt
			}
		}
	}
	if m.resumable {
		i.resumable[path] = true
	}
}

func (i *notificationIndex) latestResumable() map[string]bool {
	scopes := map[[3]string]string{}
	for path := range i.resumable {
		m := i.meta[path]
		scope := [3]string{m.agent, m.sourceID, m.threadID}
		latest := scopes[scope]
		oldAt, newAt := i.meta[latest].createdAt, m.createdAt
		if latest == "" || newAt > oldAt || newAt == oldAt && path > latest {
			scopes[scope] = path
		}
	}
	result := map[string]bool{}
	for _, path := range scopes {
		result[path] = true
	}
	return result
}

func persistNotificationBinding(binding object) error {
	return persistNotificationBindingInContext(nil, binding)
}

func persistNotificationBindingInContext(ctx context.Context, binding object) error {
	path := notificationBindingPath(text(binding, "threadId"), text(binding, "turnId"))
	old, err := loadNotificationBindingInContext(ctx, path)
	if err != nil {
		return err
	}
	if old != nil && !notificationObservationChanged(obj(old["observation"]), obj(binding["observation"])) {
		if prior, exists := old["observation"]; exists {
			binding["observation"] = prior
		} else {
			delete(binding, "observation")
		}
	}
	encoded, err := canonjson.Marshal(binding)
	if err != nil {
		return err
	}
	if wire(old) == string(encoded) {
		return nil
	}
	key := physicalPath(filepath.Dir(path))
	notificationIndexes.Lock()
	index := notificationIndexes.owners[key]
	notificationIndexes.Unlock()
	if index == nil {
		return saveNotificationBindingRecord(path, encoded)
	}
	projection, err := notificationIndexProjection(binding)
	if err != nil {
		return err
	}
	defer index.collection.watch.ownWrite(path)()
	if ctx == nil {
		ctx = context.Background()
	}
	if err = indexChange(ctx, path, func() (any, error) { return projection, saveNotificationBindingRecord(path, encoded) }); err != nil {
		return err
	}
	stamp, err := readStamp(path)
	if err != nil {
		return err
	}
	notificationIndexes.Lock()
	defer notificationIndexes.Unlock()
	if index = notificationIndexes.owners[key]; index != nil {
		path = filepath.Join(key, filepath.Base(path))
		index.putRecord(path, obj(field(projection, "binding")), old == nil)
		index.collection.stamps[path] = stamp
	}
	return nil
}

func saveNotificationBindingRecord(path string, encoded []byte) error {
	path = filepath.Join(physicalPath(filepath.Dir(path)), filepath.Base(path))
	if err := saveBytes(path, encoded); err != nil {
		return err
	}
	stamp, err := readStamp(path)
	if err != nil {
		return err
	}
	notificationBindingCache.Lock()
	defer notificationBindingCache.Unlock()
	notificationBindingCache.values.remove(path)
	notificationBindingCache.values.insert(path, stamp, encoded)
	return nil
}

func loadNotificationBinding(path string) (object, error) {
	return loadNotificationBindingInContext(nil, path)
}

func loadNotificationBindingInContext(ctx context.Context, path string) (object, error) {
	path = filepath.Join(physicalPath(filepath.Dir(path)), filepath.Base(path))
	var decoded any
	hasDecoded := false
	notificationBindingCache.Lock()
	raw, err := notificationBindingCache.values.readInContext(ctx, path, func(data []byte) ([]byte, error) {
		if err := unmarshalJSON(data, &decoded); err != nil {
			return nil, fmt.Errorf("INVALID_JSON: %w", err)
		}
		hasDecoded = true
		return data, nil
	})
	notificationBindingCache.Unlock()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil && strings.HasPrefix(err.Error(), "INVALID_JSON:") {
		recordLog("WARN", "Ignored malformed notification binding", nil)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if hasDecoded {
		return obj(decoded), nil
	}
	if err := unmarshalJSON(raw, &decoded); err != nil {
		recordLog("WARN", "Ignored malformed notification binding", nil)
		return nil, nil
	}
	return obj(decoded), nil
}

func readNotificationBinding(thread, turn string) (object, error) {
	return loadNotificationBinding(notificationBindingPath(thread, turn))
}

func notificationBindings() ([]object, error) { return notificationIndexedBindings("", nil) }
func selectNotificationBindings(selectRow func(object) bool) ([]object, error) {
	return notificationIndexedBindings("", selectRow)
}
func pendingNotificationBindings() ([]object, error) {
	return notificationIndexedBindings("pending", func(b object) bool {
		return find(b["deliveries"], "status", "pending") != nil || find(b["deliveries"], "status", "sending") != nil
	})
}

func pendingNotificationProjectionData(ctx context.Context) ([][]byte, []object, error) {
	dir := physicalPath(notificationOwnerPath())
	if err := indexAvailable(ctx, dir); err != nil {
		return nil, nil, err
	}
	notificationIndexes.Lock()
	index := notificationIndexes.owners[dir]
	if index == nil {
		notificationIndexes.Unlock()
		rows, err := pendingNotificationBindings()
		return nil, rows, err
	}
	if err := index.refreshInContext(ctx); err != nil {
		notificationIndexes.Unlock()
		return nil, nil, err
	}
	paths := slices.Sorted(maps.Keys(index.pending))
	raw := make([][]byte, 0, len(paths))
	for _, path := range paths {
		if data := index.rawProjections[path]; len(data) > 0 {
			raw = append(raw, data)
		}
	}
	notificationIndexes.Unlock()
	recordRuntimeWork(ctx, runtimeWorkCost{Owner: "notification", Reason: "pending", Rows: len(raw), ScanSet: len(raw)})
	return raw, nil, nil
}
func notificationBindingsForThread(thread string) ([]object, error) {
	dir := physicalPath(notificationOwnerPath())
	if err := indexAvailable(context.Background(), dir); err != nil {
		return nil, err
	}
	notificationIndexes.Lock()
	index := notificationIndexes.owners[dir]
	if index == nil {
		notificationIndexes.Unlock()
		return selectNotificationBindings(func(b object) bool { return b["threadId"] == thread })
	}
	if err := index.refresh(); err != nil {
		notificationIndexes.Unlock()
		return nil, err
	}
	paths := slices.Sorted(maps.Keys(index.threads[thread]))
	notificationIndexes.Unlock()
	recordRuntimeWork(context.Background(), runtimeWorkCost{Owner: "notification", Reason: "thread", Rows: len(paths), ScanSet: len(paths)})
	rows := make([]object, 0, len(paths))
	for _, path := range paths {
		row, err := loadNotificationBinding(path)
		if err != nil {
			return nil, err
		}
		if row != nil && row["threadId"] == thread {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func notificationThreadsForTargets(keys [][3]string) (map[[3]string]map[string]bool, error) {
	result := make(map[[3]string]map[string]bool, len(keys))
	if len(keys) == 0 {
		return result, nil
	}
	bySource := make(map[string][][3]string)
	for _, key := range keys {
		bySource[key[0]] = append(bySource[key[0]], key)
	}
	match := func(row object) {
		targets := bySource[text(row, "sourceId")]
		if len(targets) == 0 {
			return
		}
		threadID := text(row, "threadId")
		ch, tgt := text(row, "channel"), text(row, "target")
		deliveries := arr(row["deliveries"])
		for _, key := range targets {
			if ch == key[1] && tgt == key[2] || slices.ContainsFunc(deliveries, func(d any) bool {
				return text(d, "channel") == key[1] && text(d, "target") == key[2]
			}) {
				set := result[key]
				if set == nil {
					set = map[string]bool{}
					result[key] = set
				}
				set[threadID] = true
			}
		}
	}
	dir := physicalPath(notificationOwnerPath())
	if err := indexAvailable(context.Background(), dir); err != nil {
		return nil, err
	}
	notificationIndexes.Lock()
	index := notificationIndexes.owners[dir]
	if index == nil {
		notificationIndexes.Unlock()
		rows, err := notificationBindings()
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			match(row)
		}
		return result, nil
	}
	if err := index.refresh(); err != nil {
		notificationIndexes.Unlock()
		return nil, err
	}
	var rawList [][]byte
	for path, m := range index.meta {
		if len(bySource[m.sourceID]) > 0 {
			if raw := index.rawProjections[path]; len(raw) > 0 {
				rawList = append(rawList, raw)
			}
		}
	}
	notificationIndexes.Unlock()
	for _, raw := range rawList {
		if row := decodeReceiptIndexRow(raw); row != nil {
			match(row)
		}
	}
	return result, nil
}

func notificationHasTargetBinding(source, channel, target string) (bool, error) {
	dir := physicalPath(notificationOwnerPath())
	if err := indexAvailable(context.Background(), dir); err != nil {
		return false, err
	}
	notificationIndexes.Lock()
	index := notificationIndexes.owners[dir]
	if index == nil {
		notificationIndexes.Unlock()
		rows, err := notificationBindings()
		if err != nil {
			return false, err
		}
		return slices.ContainsFunc(rows, func(b object) bool {
			return b["sourceId"] == source && b["channel"] == channel && b["target"] == target
		}), nil
	}
	if err := index.refresh(); err != nil {
		notificationIndexes.Unlock()
		return false, err
	}
	var rawList [][]byte
	for path, m := range index.meta {
		if m.sourceID == source {
			if raw := index.rawProjections[path]; len(raw) > 0 {
				rawList = append(rawList, raw)
			}
		}
	}
	notificationIndexes.Unlock()
	for _, raw := range rawList {
		if row := decodeReceiptIndexRow(raw); row != nil && row["sourceId"] == source && row["channel"] == channel && row["target"] == target {
			return true, nil
		}
	}
	return false, nil
}

func notificationBindingsForEvents(source string, eventIDs []string) ([]object, error) {
	if len(eventIDs) == 0 {
		return nil, nil
	}
	want := make(map[string]bool, len(eventIDs))
	for _, id := range eventIDs {
		want[id] = true
	}
	dir := physicalPath(notificationOwnerPath())
	if err := indexAvailable(context.Background(), dir); err != nil {
		return nil, err
	}
	notificationIndexes.Lock()
	index := notificationIndexes.owners[dir]
	if index == nil {
		notificationIndexes.Unlock()
		return notificationBindings()
	}
	if err := index.refresh(); err != nil {
		notificationIndexes.Unlock()
		return nil, err
	}
	type candidate struct {
		path string
		raw  []byte
	}
	var candidates []candidate
	for path, m := range index.meta {
		if m.sourceID == source {
			if raw := index.rawProjections[path]; len(raw) > 0 {
				candidates = append(candidates, candidate{path: path, raw: raw})
			}
		}
	}
	notificationIndexes.Unlock()
	var paths []string
	for _, item := range candidates {
		row := decodeReceiptIndexRow(item.raw)
		if row == nil {
			continue
		}
		if slices.ContainsFunc(arr(row["deliveries"]), func(d any) bool { return want[text(d, "eventId")] }) {
			paths = append(paths, item.path)
		}
	}
	slices.Sort(paths)
	rows := make([]object, 0, len(paths))
	for _, path := range paths {
		row, err := loadNotificationBinding(path)
		if err != nil {
			return nil, err
		}
		if row != nil {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func notificationIndexedBindings(partition string, filter func(object) bool) ([]object, error) {
	return notificationIndexedBindingsInContext(context.Background(), partition, filter)
}

func notificationIndexedBindingsInContext(ctx context.Context, partition string, filter func(object) bool) ([]object, error) {
	dir := physicalPath(filepath.Join(notificationDirectory(), "tasks"))
	if err := indexAvailable(ctx, dir); err != nil {
		return nil, err
	}
	notificationIndexes.Lock()
	index := notificationIndexes.owners[dir]
	var paths []string
	if index != nil {
		if err := index.refreshInContext(ctx); err != nil {
			notificationIndexes.Unlock()
			return nil, err
		}
		switch partition {
		case "pending":
			paths = slices.Sorted(maps.Keys(index.pending))
		case "delivery-due":
			now := notificationClock().Unix()
			for path := range index.pending {
				if at, exists := index.deliveryAt[path]; !exists || at != 0 && at <= now {
					paths = append(paths, path)
				}
			}
			slices.Sort(paths)
		case "active":
			paths = slices.Sorted(maps.Keys(index.active))
		case "active-due":
			now := time.Now()
			for path := range index.active {
				if !index.meta[path].wakeableReusable {
					delete(index.active, path)
					delete(index.dirty, path)
					delete(index.observedAt, path)
					delete(index.nextObserveAt, path)
					index.removeEvidence(path)
					continue
				}
				next, scheduled := index.nextObserveAt[path]
				if index.dirty[path] || !scheduled || !now.Before(next) {
					paths = append(paths, path)
					delete(index.dirty, path)
				}
			}
			slices.Sort(paths)
		case "restart":
			keys := index.latestResumable()
			maps.Copy(keys, index.active)
			maps.Copy(keys, index.reconciling)
			maps.Copy(keys, index.pending)
			paths = slices.Sorted(maps.Keys(keys))
		default:
			if device, ok := strings.CutPrefix(partition, "device:"); ok {
				paths = slices.Sorted(maps.Keys(index.devices[device]))
				break
			}
			for path, raw := range index.rawProjections {
				if filter == nil {
					paths = append(paths, path)
					continue
				}
				if row := decodeReceiptIndexRow(raw); row != nil && filter(row) {
					paths = append(paths, path)
				}
			}
			slices.Sort(paths)
		}
	}
	notificationIndexes.Unlock()
	if index == nil {
		files, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			return []object{}, nil
		}
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			if !file.IsDir() && strings.HasSuffix(file.Name(), ".json") {
				paths = append(paths, filepath.Join(dir, file.Name()))
			}
		}
	}
	recordRuntimeWork(ctx, runtimeWorkCost{Owner: "notification", Reason: partition, Rows: len(paths), ScanSet: len(paths)})
	rows := make([]object, 0, len(paths))
	for _, path := range paths {
		row, err := loadNotificationBindingInContext(ctx, path)
		if err != nil {
			return nil, err
		}
		if row != nil && (filter == nil || filter(row) || (partition == "active" || partition == "active-due") && index != nil) {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func (i *notificationIndex) refresh() error {
	return i.refreshInContext(nil)
}

func (i *notificationIndex) refreshInContext(ctx context.Context) error {
	changed, err := i.collection.refresh(func(path string) (object, error) {
		row, err := loadNotificationBindingInContext(ctx, path)
		if err != nil || row == nil {
			return nil, err
		}
		projection, err := notificationIndexProjection(row)
		return obj(field(projection, "binding")), err
	})
	if err != nil {
		return err
	}
	for _, path := range changed {
		i.put(path, i.collection.rows[path])
	}
	return nil
}

func notificationStatusIndex() (*notificationIndex, error) {
	dir := physicalPath(notificationOwnerPath())
	if err := indexAvailable(context.Background(), dir); err != nil {
		return nil, err
	}
	notificationIndexes.Lock()
	defer notificationIndexes.Unlock()
	index := notificationIndexes.owners[dir]
	if index == nil {
		return nil, nil
	}
	if err := index.refresh(); err != nil {
		return nil, err
	}
	if changed, failed := index.statusOwners.drain(); len(changed) != 0 || failed {
		clear(index.statusViews)
	}
	return index, nil
}

func invalidateNotificationScheduling() {
	notificationIndexes.Lock()
	defer notificationIndexes.Unlock()
	for _, index := range notificationIndexes.owners {
		clear(index.deliveryAt)
	}
}

func stageNotificationSchedule(b object, at int64) bool {
	path := notificationBindingPath(text(b, "threadId"), text(b, "turnId"))
	dir := physicalPath(filepath.Dir(path))
	key := filepath.Join(dir, filepath.Base(path))
	notificationIndexes.Lock()
	defer notificationIndexes.Unlock()
	index := notificationIndexes.owners[dir]
	if index == nil {
		return false
	}
	current, known := index.deliveryAt[key]
	persisted, hasPersisted := index.persistedDeliveryAt[key]
	if known && current == at {
		return false
	}
	index.deliveryAt[key] = at
	return !hasPersisted || persisted != at
}

func persistNotificationSchedule(ctx context.Context, b object, at int64) error {
	path := notificationBindingPath(text(b, "threadId"), text(b, "turnId"))
	dir := physicalPath(filepath.Dir(path))
	key := filepath.Join(dir, filepath.Base(path))
	notificationIndexes.Lock()
	index := notificationIndexes.owners[dir]
	if index == nil {
		notificationIndexes.Unlock()
		return nil
	}
	persisted, hasPersisted := index.persistedDeliveryAt[key]
	if hasPersisted && persisted == at {
		index.deliveryAt[key] = at
		notificationIndexes.Unlock()
		return nil
	}
	notificationIndexes.Unlock()
	row, err := notificationIndexProjection(b)
	if err != nil || row == nil {
		return err
	}
	p := obj(row)
	p["scheduled"], p["deliveryAt"] = true, nil
	if at != 0 {
		p["deliveryAt"] = at
	}
	if err := indexUpdate(ctx, path, p); err != nil {
		return err
	}
	notificationIndexes.Lock()
	index.deliveryAt[key] = at
	index.persistedDeliveryAt[key] = at
	notificationIndexes.Unlock()
	return nil
}

func wakeNotificationThread(thread string) {
	wakeNotificationThreadWith(thread, false)
}

func wakeNotificationThreadWith(thread string, includeReusable bool) {
	woke := false
	notificationIndexes.Lock()
	for _, index := range notificationIndexes.owners {
		for path := range index.threads[thread] {
			m := index.meta[path]
			if m.wakeable || includeReusable && m.wakeableReusable {
				index.active[path] = true
				index.dirty[path] = true
				woke = true
			}
		}
	}
	notificationIndexes.Unlock()
	if woke {
		select {
		case notificationNativeWake <- struct{}{}:
		default:
		}
	}
}

func wakeNotificationBinding(thread, turn string) {
	path := notificationBindingPath(thread, turn)
	dir := physicalPath(filepath.Dir(path))
	key := filepath.Join(dir, filepath.Base(path))
	woke := false
	notificationIndexes.Lock()
	if index := notificationIndexes.owners[dir]; index != nil && index.meta[key].wakeableReusable {
		index.active[key] = true
		index.dirty[key] = true
		woke = true
	}
	notificationIndexes.Unlock()
	if woke {
		select {
		case notificationNativeWake <- struct{}{}:
		default:
		}
	}
}

var notificationNativeWake = make(chan struct{}, 1)

func notificationOwnerPath() string {
	return filepath.Join(notificationDirectory(), "tasks")
}

func openNotificationOwner(ctx context.Context, _ *service) error {
	dir := physicalPath(notificationOwnerPath())
	index := &notificationIndex{
		pending: map[string]bool{}, active: map[string]bool{}, dirty: map[string]bool{},
		observedAt: map[string]time.Time{}, nextObserveAt: map[string]time.Time{}, threads: map[string]map[string]bool{},
		reconciling: map[string]bool{}, exhausted: map[string]bool{}, resumable: map[string]bool{}, devices: map[string]map[string]bool{},
		meta: map[string]notificationBindingMeta{}, rawProjections: map[string][]byte{}, deliveryAt: map[string]int64{}, persistedDeliveryAt: map[string]int64{}, statusViews: map[string]notificationStatusView{},
		evidence: map[string]map[string]bool{}, evidenceByBinding: map[string]notificationEvidenceWatch{},
	}
	return openIndex(ctx, dir, "notification",
		func(path string) bool { return filepath.Ext(path) == ".json" },
		func(row any) bool { return text(field(row, "binding"), "turnId") != "" },
		notificationIndexProjection,
		func(rows map[string]indexEntry) error {
			index.nativeEvidence = newFileChanges()
			index.statusOwners = newFileChanges()
			index.statusOwners.add(filepath.Join(root(), "execution", "handoffs", ".index-watch"))
			index.collection = newFileCollection[object](dir)
			index.collection.initialized = true
			for name, row := range rows {
				path := filepath.Join(dir, name)
				index.put(path, obj(field(row.Row, "binding")))
				if field(row.Row, "scheduled") == true {
					at := int64(uintOr(field(row.Row, "deliveryAt"), 0))
					index.deliveryAt[path] = at
					index.persistedDeliveryAt[path] = at
				}
				index.collection.stamps[path] = row.Stamp
			}
			notificationIndexes.Lock()
			defer notificationIndexes.Unlock()
			if notificationIndexes.owners == nil {
				notificationIndexes.owners = map[string]*notificationIndex{}
			}
			notificationIndexes.owners[dir] = index
			return nil
		})
}

func closeNotificationOwner(dir string) {
	notificationIndexes.Lock()
	index := notificationIndexes.owners[dir]
	notificationIndexes.Unlock()
	if index != nil {
		index.workers.Wait()
		notificationIndexes.Lock()
		delete(notificationIndexes.owners, dir)
		notificationIndexes.Unlock()
		index.collection.close()
		index.statusOwners.close()
		index.nativeEvidence.close()
	}
}

func startNotificationWorkers(ctx context.Context, s *service) error {
	notificationIndexes.Lock()
	index := notificationIndexes.owners[physicalPath(notificationOwnerPath())]
	notificationIndexes.Unlock()
	if index == nil {
		return errors.New(indexPending)
	}
	index.workers.Go(func() {
		if err := prepareNotificationRestart(); err != nil {
			recordLog("WARN", "Notification restart preparation: "+err.Error(), nil)
			return
		}
		if err := recoverNotificationObservations(withRuntimeCost(ctx, "notificationObserver", "startup"), s, true); err != nil && ctx.Err() == nil {
			recordLog("WARN", "Notification startup observation: "+err.Error(), nil)
		}
		if ctx.Err() != nil {
			return
		}
		if err := recoverNotificationDeliveries(); err != nil {
			recordLog("WARN", "Notification startup delivery: "+err.Error(), nil)
			return
		}
		invalidateNotificationScheduling()
		index.workers.Go(func() { runNotificationScheduler(ctx, s) })
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		retention := time.NewTicker(time.Hour)
		defer retention.Stop()
		for {
			var reason string
			select {
			case <-ctx.Done():
				return
			case <-notificationNativeWake:
				reason = "event"
			case <-index.nativeEvidence.wake:
				paths, _ := index.nativeEvidence.drain()
				immediate := false
				for _, path := range paths {
					if wakeNotificationEvidence(path) {
						immediate = true
					}
				}
				if !immediate {
					continue
				}
				reason = "dirty"
			case <-tick.C:
				notificationIndexes.Lock()
				due := index.hasDue(time.Now())
				notificationIndexes.Unlock()
				if !due {
					continue
				}
				reason = "deadline"
			case <-retention.C:
				reason = "timer"
			}
			if err := recoverNotificationObservations(withRuntimeCost(ctx, "notificationObserver", reason), s, reason == "timer"); err != nil && ctx.Err() == nil {
				recordLog("WARN", "Notification observation: "+err.Error(), nil)
			}
		}
	})
	return nil
}

func init() {
	registerStartupIndex(notificationOwnerPath, 30, openNotificationOwner, closeNotificationOwner)
	registerIndexPreparation(20, func(ctx context.Context, s *service) error {
		err := migrateNotificationState(ctx, s)
		s.sourceNotificationMigrationReady = err == nil
		return err
	})
	registerAfterIndexStartup(30, startNotificationWorkers)
	nativeThreadChanged = append(nativeThreadChanged, wakeNotificationThread)
	nativeInteractionObserved = append(nativeInteractionObserved, func(_ *rpcConnection, request object) {
		task := text(request["params"], "threadId")
		if task != "" {
			if err := notificationRoutingObserve("codex", task, request); err != nil {
				recordLog("WARN", "Notification request routing: "+err.Error(), nil)
			}
			wakeNotificationThread(task)
		}
	})
	nativeTerminalObserved = append(nativeTerminalObserved, func(method string, params any) {
		if method == "turn/completed" || method == "turn/started" {
			if task := text(params, "threadId"); task != "" {
				wakeNotificationThreadWith(task, true)
			}
		}
	})
}

func expiredNotificationBinding(b object, now int64, superseded bool) bool {
	return (superseded || b["continuationBound"] == true || b["scopeEnd"] != nil) &&
		notificationTerminal(text(b["observation"], "state")) && find(b["deliveries"], "status", "pending") == nil && find(b["deliveries"], "status", "sending") == nil &&
		now-int64(uintOr(b["createdAt"], 0)) > 7*24*60*60
}

func pruneNotificationBindings(ctx context.Context) error {
	notificationEventOperation.Lock()
	defer notificationEventOperation.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now := notificationClock().Unix()
	latest := map[[2]string]uint64{}
	dir := physicalPath(notificationOwnerPath())
	notificationIndexes.Lock()
	index := notificationIndexes.owners[dir]
	if index == nil {
		notificationIndexes.Unlock()
		return nil
	}
	for _, m := range index.meta {
		key := [2]string{m.sourceID, m.threadID}
		latest[key] = max(latest[key], m.createdAt)
	}
	var expired []notificationBindingMeta
	for _, m := range index.meta {
		key := [2]string{m.sourceID, m.threadID}
		if expiredNotificationMeta(m, now, latest[key] > m.createdAt) {
			expired = append(expired, m)
		}
	}
	notificationIndexes.Unlock()
	if len(expired) == 0 {
		return nil
	}
	state, err := readNotificationState()
	if err != nil {
		return err
	}
	for _, m := range expired {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		thread, turn := m.threadID, m.turnID
		key := [2]string{m.sourceID, thread}
		path := notificationBindingPath(thread, turn)
		current, err := loadNotificationBinding(path)
		if err != nil {
			return err
		}
		if current == nil || !expiredNotificationBinding(current, now, latest[key] > uintOr(current["createdAt"], 0)) {
			continue
		}
		before, _ := readStamp(filepath.Dir(path))
		if err := indexChange(ctx, path, func() (any, error) {
			err := os.Remove(path)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
			return nil, err
		}); err != nil {
			return err
		}
		markCachedFileChanged(path, before)
		notificationBindingCache.Lock()
		notificationBindingCache.values.remove(filepath.Join(dir, filepath.Base(path)))
		notificationBindingCache.Unlock()
		pass, _ := ctx.Value(runtimeObservationKey{}).(*runtimeObservationPass)
		pass.add("retiredBindings", 1)
		notificationIndexes.Lock()
		index.put(filepath.Join(dir, filepath.Base(path)), nil)
		notificationIndexes.Unlock()
		sub := "sub_" + hash([]byte(wire([]any{current["channel"], current["sourceId"], current["agent"], thread, turn})))
		removeNotificationSubscription(state, sub)
	}
	return saveNotificationState(state)
}
