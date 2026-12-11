package core

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
)

type sourceIndex struct {
	mu                 sync.Mutex
	path               string
	current, persisted object
	lastSeenWrites     map[string]time.Time
}

var sourceStore sourceIndex

func sourceIndexPath() string { return filepath.Join(root(), "sources.json") }

func (cache *sourceIndex) initialize(path string, reconcile bool) error {
	if cache.path == path && !reconcile {
		return nil
	}
	raw, err := load(path)
	if errors.Is(err, os.ErrNotExist) {
		raw, err = object{"version": 0, "sources": []any{}}, nil
	}
	if err != nil {
		return err
	}
	store := obj(raw)
	if arr(store["sources"]) == nil {
		return errors.New("Invalid source store")
	}
	if reconcile {
		store, err = prepareLegacySourceState(path, store)
		if err != nil {
			return err
		}
	}
	previous := clone(store)
	now := time.Now()
	writes := map[string]time.Time{}
	for _, value := range arr(store["sources"]) {
		row := obj(value)
		if row["lastSeenAt"] != nil {
			writes[text(row, "id")] = now
		}
		if !reconcile {
			continue
		}
		delete(row, "pendingSwitch")
		if field(row["credential"], "type") != "oauth-grant" || row["state"] == "revoked" || row["connectionRemoved"] == true {
			continue
		}
		ingress := text(row, "ingressId")
		if err := validateIngressID(ingress); err != nil {
			return err
		}
		oauth, err := load(filepath.Join(filepath.Dir(path), "ingresses", ingress, "oauth.json"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if find(field(oauth, "grants"), "id", text(row["credential"], "grantId")) == nil {
			row["state"] = "revoked"
		} else {
			row["state"] = "disconnected"
		}
	}
	if !reflect.DeepEqual(previous, store) {
		if err := save(path, store); err != nil {
			return err
		}
	}
	cache.path, cache.current, cache.persisted, cache.lastSeenWrites = path, store, clone(store), writes
	return nil
}

func listSourceAuthority() ([]any, error) {
	sourceStore.mu.Lock()
	defer sourceStore.mu.Unlock()
	if err := sourceStore.initialize(sourceIndexPath(), false); err != nil {
		return nil, err
	}
	return arr(clone(sourceStore.current)["sources"]), nil
}

func readSourceAuthority(id string) (object, error) {
	rows, err := listSourceAuthority()
	if err != nil {
		return nil, err
	}
	return sourceFromRows(rows, id)
}

func sourceFromRows(rows []any, id string) (object, error) {
	if row := find(rows, "id", id); row != nil {
		return row, nil
	}
	return nil, errors.New("SOURCE_NOT_FOUND")
}

func changeSources[T any](activity bool, modify func(*[]any) (T, error)) (T, error) {
	sourceStore.mu.Lock()
	defer sourceStore.mu.Unlock()
	var empty T
	path := sourceIndexPath()
	if err := sourceStore.initialize(path, false); err != nil {
		return empty, err
	}
	current := clone(sourceStore.current)
	rows := arr(current["sources"])
	result, err := modify(&rows)
	if err != nil {
		return empty, err
	}
	current["sources"] = rows
	if !activity && reflect.DeepEqual(current, sourceStore.current) {
		return result, nil
	}
	disk := clone(current)
	at := time.Now()
	seenChanges := []string{}
	for _, value := range arr(disk["sources"]) {
		row := obj(value)
		id := text(row, "id")
		prior := find(sourceStore.persisted["sources"], "id", id)["lastSeenAt"]
		if reflect.DeepEqual(prior, row["lastSeenAt"]) {
			continue
		}
		if last, ok := sourceStore.lastSeenWrites[id]; ok && at.Sub(last) < time.Minute {
			row["lastSeenAt"] = prior
		} else {
			seenChanges = append(seenChanges, id)
		}
	}
	if !reflect.DeepEqual(disk, sourceStore.persisted) {
		if err := save(path, disk); err != nil {
			return empty, err
		}
		if !maps.Equal(notificationSourceAccessByID(arr(sourceStore.persisted["sources"])), notificationSourceAccessByID(rows)) {
			wakeNotificationScheduler()
		}
	}
	for _, id := range seenChanges {
		sourceStore.lastSeenWrites[id] = time.Now()
	}
	sourceStore.current, sourceStore.persisted = current, disk
	return result, nil
}

func init() {
	registerIndexPreparation(10, migrateLegacySourceHistory)
	registerIndexPreparation(30, completeLegacySourceMigration)
	registerSourceAuthority("peer_connect", func(_ context.Context, body object) (any, error) {
		return connectPeerSource(text(body, "deviceId"), text(body, "publicKey"), text(body, "name"))
	})
	registerSourceAuthority("peer_revoke", func(_ context.Context, body object) (any, error) {
		return revokePeerSource(text(body, "deviceId"))
	})
	registerServiceStartup(func(context.Context, *service) error {
		sourceStore.mu.Lock()
		defer sourceStore.mu.Unlock()
		return sourceStore.initialize(sourceIndexPath(), true)
	})
	for _, op := range []string{"get", "control_sources", "ensure_ingress", "begin_switch", "cancel_switch", "disconnect", "update", "pending", "connect", "connection_state",
		"remove_connection", "revoke_grants", "candidates", "validate_claim", "for_grant", "grant_active", "active_grants", "ingress_retired"} {
		registerSourceAuthority(op, func(_ context.Context, body object) (any, error) { return sourceAuthorityOperation(op, body) })
	}

	registerRoute(http.MethodGet, "source", func(context.Context, *service, object, []string) (any, error) {
		rows, err := listControlSources()
		return object{"sources": rows}, err
	})
	for _, route := range []struct{ method, pattern string }{
		{http.MethodPut, "source/([^/]+)"}, {http.MethodPost, "source/([^/]+)/(disconnect|claim|switch)"}, {http.MethodDelete, "source/([^/]+)/(switch)"},
	} {
		registerGatewayRoute(route.method, route.pattern, func(ctx context.Context, g *gatewayOwner, body object, params []string) (any, error) {
			action := ""
			if len(params) > 1 {
				action = params[1]
			}
			return gatewaySourceManagement(ctx, g, route.method, params[0], action, body)
		})
		registerRoutePattern(route.method, route.pattern, func(ctx context.Context, s *service, body object, params []string) (any, error) {
			source, err := getControlSource(params[0])
			if err != nil {
				return nil, err
			}
			if len(params) == 1 {
				return updateControlSource(params[0], body)
			}
			if err := requireControlSource(source); err != nil {
				return nil, err
			}
			if s.fixtureIngress != nil && params[1] == "disconnect" && field(source["credential"], "type") == "ingress" {
				return clearOrRevokeControlSource(params[0], true)
			}
			return gatewayRequest(ctx, "source/"+strings.Join(params, "/"), route.method, body)
		})
	}
}
