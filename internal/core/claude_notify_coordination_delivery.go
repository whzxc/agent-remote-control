package core

import (
	"context"
	"errors"
	"slices"
	"strings"
)

type notificationCoordinationRoute struct {
	SourceID    string  `json:"sourceId"`
	RouteID     string  `json:"routeId"`
	Generation  string  `json:"generation"`
	BindingID   *string `json:"bindingId"`
	LocalTarget string  `json:"localTarget,omitempty"`
}

func (r notificationCoordinationRoute) sameDestination(other notificationCoordinationRoute) bool {
	return r.SourceID == other.SourceID && r.RouteID == other.RouteID && r.Generation == other.Generation
}

type notificationCoordinationOutcome struct {
	Route *notificationCoordinationRoute
	State string
}

func notificationCoordinationRouteID(channel, source, target string) string {
	if channel == "" {
		channel = "claude-session"
	}
	return hash([]byte(wire([]string{channel, source, target})))
}

func notificationCoordinationAuthority(ctx context.Context, source string) (object, error) {
	a, err := readSourceAuthority(source)
	if err != nil {
		return nil, err
	}
	if a == nil || a["state"] == "revoked" || a["connectionRemoved"] == true {
		return nil, errors.New("SOURCE_REVOKED")
	}
	return a, nil
}

func notificationCoordinationRoutes(state object, source string, authority object) []notificationCoordinationRoute {
	var result []notificationCoordinationRoute
	for _, item := range arr(state["targets"]) {
		target := obj(item)
		channel := text(target, "channel")
		if target["sourceId"] != source || (channel != "claude-session" && channel != "antigravity-session") ||
			text(target, "target") == "" || field(target["reachability"], "state") != "verified" ||
			(channel == "claude-session" && target["accountId"] == nil) {
			continue
		}
		generation := hash([]byte(wire([]any{target["accountId"], target["reachability"], authority["credential"], authority["ingressId"]})))
		result = append(result, notificationCoordinationRoute{
			SourceID: source, RouteID: notificationCoordinationRouteID(channel, source, text(target, "target")), Generation: generation,
		})
	}
	return result
}

func notificationCoordinationDestination(state object, route notificationCoordinationRoute) object {
	for _, row := range arr(state["targets"]) {
		channel := text(row, "channel")
		if field(row, "sourceId") == route.SourceID && (channel == "claude-session" || channel == "antigravity-session") &&
			notificationCoordinationRouteID(channel, route.SourceID, text(row, "target")) == route.RouteID {
			return obj(row)
		}
	}
	return nil
}

func localNotificationCoordinationRoute(source string, authority object, target string) notificationCoordinationRoute {
	return notificationCoordinationRoute{
		SourceID: source, RouteID: notificationCoordinationRouteID(antigravityReceiptChannel, source, target), LocalTarget: target,
		Generation: hash([]byte(wire([]any{"local-auto", authority["credential"], authority["ingressId"]}))),
	}
}

func resolveNotificationCoordination(state object, source string, authority object, target string, explicit *notificationCoordinationRoute) notificationCoordinationOutcome {
	if localSourceCredential(authority) {
		if explicit != nil && explicit.LocalTarget != "" {
			if route := localNotificationCoordinationRoute(source, authority, explicit.LocalTarget); route.sameDestination(*explicit) {
				return notificationCoordinationOutcome{explicit, "explicit-route"}
			}
			return notificationCoordinationOutcome{State: "local-route-changed"}
		}
		if explicit == nil && notificationTargetChannel(target) == antigravityReceiptChannel {
			route := localNotificationCoordinationRoute(source, authority, target)
			return notificationCoordinationOutcome{&route, "resolved"}
		}
		if localAntigravitySource(authority) && explicit == nil && target == "" {
			return notificationCoordinationOutcome{State: "local-caller-unavailable"}
		}
	}
	routes := notificationCoordinationRoutes(state, source, authority)
	if explicit != nil {
		if slices.ContainsFunc(routes, explicit.sameDestination) {
			return notificationCoordinationOutcome{explicit, "explicit-route"}
		}
		return notificationCoordinationOutcome{State: "route-target-unverified"}
	}
	if target != "" {
		id := notificationCoordinationRouteID(notificationTargetChannel(target), source, target)
		routes = slices.DeleteFunc(routes, func(r notificationCoordinationRoute) bool { return r.RouteID != id })
	} else {
		at := func(r notificationCoordinationRoute) uint64 {
			return uintOr(field(field(notificationCoordinationDestination(state, r), "reachability"), "verifiedAt"), 0)
		}
		var newest uint64
		for _, r := range routes {
			newest = max(newest, at(r))
		}
		routes = slices.DeleteFunc(routes, func(r notificationCoordinationRoute) bool { return at(r) != newest })
	}
	switch len(routes) {
	case 0:
		return notificationCoordinationOutcome{State: "no-verified-target"}
	case 1:
		return notificationCoordinationOutcome{&routes[0], "resolved"}
	default:
		return notificationCoordinationOutcome{State: "ambiguous-verified-targets"}
	}
}

func effectiveNotificationCoordinationRoute(ctx context.Context, source string, explicit *notificationCoordinationRoute) (notificationCoordinationOutcome, error) {
	a, err := notificationCoordinationAuthority(ctx, source)
	if err != nil {
		return notificationCoordinationOutcome{}, err
	}
	notificationEventOperation.Lock()
	defer notificationEventOperation.Unlock()
	state, err := readNotificationState()
	return resolveNotificationCoordination(state, source, a, "", explicit), err
}

func verifiedNotificationCoordinationTarget(ctx context.Context, source, raw string) (notificationCoordinationOutcome, error) {
	a, err := notificationCoordinationAuthority(ctx, source)
	if err != nil {
		return notificationCoordinationOutcome{}, err
	}
	target, err := notificationSessionID(raw)
	if err != nil {
		return notificationCoordinationOutcome{State: "invalid-claude-session"}, nil
	}
	notificationEventOperation.Lock()
	defer notificationEventOperation.Unlock()
	state, err := readNotificationState()
	return resolveNotificationCoordination(state, source, a, target, nil), err
}

func notificationCoordinationAdmission(state object, route notificationCoordinationRoute, a object, settings object, now int64) string {
	if a["state"] == "revoked" || a["connectionRemoved"] == true ||
		!slices.ContainsFunc(notificationCoordinationRoutes(state, route.SourceID, a), route.sameDestination) {
		return "cancelled"
	}
	if settings["notificationsEnabled"] == false || slices.ContainsFunc(arr(state["subscriptions"]), func(s any) bool {
		return field(s, "sourceId") == route.SourceID && notificationCoordinationRouteID(text(s, "channel"), route.SourceID, text(s, "target")) == route.RouteID &&
			notificationSubscriptionMuted(obj(s), now)
	}) {
		return "pending"
	}
	t := notificationCoordinationDestination(state, route)
	notificationRefill(t, settings, now)
	if t["breaker"] == true || uintOr(t["tokens"], 0) <= 2 {
		return "pending"
	}
	count := 0
	for _, row := range arr(t["batches"]) {
		if strings.HasPrefix(text(row, "id"), "coordination-") && int64(uintOr(field(row, "at"), 0)) > now-60 {
			count++
		}
	}
	if count >= 3 {
		return "pending"
	}
	return "ready"
}

func deliverNotificationCoordination(ctx context.Context, route notificationCoordinationRoute, count int, batchID string) (notificationCoordinationOutcome, error) {
	batch := "coordination-" + batchID
	source := route.SourceID
	a, err := notificationCoordinationAuthority(ctx, source)
	if err != nil {
		return notificationCoordinationOutcome{State: "cancelled"}, nil
	}
	if route.LocalTarget != "" {
		expected := localNotificationCoordinationRoute(source, a, route.LocalTarget)
		if !localSourceCredential(a) || !expected.sameDestination(route) {
			return notificationCoordinationOutcome{State: "cancelled"}, nil
		}
		return deliverLocalCoordination(ctx, route.LocalTarget, count)
	}
	at := notificationClock().Unix()
	var channel, target, profile string
	state, err := func() (string, error) {
		notificationEventOperation.Lock()
		defer notificationEventOperation.Unlock()
		settings, err := notificationSettings()
		if err != nil {
			return "", err
		}
		state, err := readNotificationState()
		if err != nil {
			return "", err
		}
		if status := notificationCoordinationAdmission(state, route, a, settings, at); status != "ready" {
			return status, nil
		}
		t := notificationCoordinationDestination(state, route)
		channel, target, profile = text(t, "channel"), text(t, "target"), text(t, "accountId")
		bindings, err := selectNotificationBindings(func(b object) bool { return b["sourceId"] == source && b["target"] == target })
		if err != nil {
			return "", err
		}
		if slices.ContainsFunc(bindings, func(b object) bool {
			return notificationThreadMode(notificationThread(state, source, text(b, "threadId"), at, false), at) != "normal"
		}) {
			return "pending", nil
		}
		if old := find(t["batches"], "id", batch); slices.Contains([]string{"sending", "delivered", "unconfirmed"}, text(old, "status")) {
			return "unconfirmed", nil
		}
		notificationCharge(t, settings, at)
		t["batches"] = append(arr(t["batches"]), object{"id": batch, "at": at, "kinds": object{"coordination": count},
			"threads": []any{}, "status": "sending", "charged": true})
		return "ready", saveNotificationState(state)
	}()
	if err != nil || state != "ready" {
		return notificationCoordinationOutcome{State: state}, err
	}
	current, err := effectiveNotificationCoordinationRoute(ctx, source, &route)
	if err != nil || current.Route == nil {
		return notificationCoordinationOutcome{State: "cancelled"}, nil
	}
	labels := make([]string, max(count, 0))
	for i := range labels {
		labels[i] = "✉ mail"
	}
	status := "delivered"
	if err := deliverNotificationSession(ctx, channel, profile, target, notificationDoorbell(labels)); err != nil {
		recordLog("WARN", "Coordination delivery via "+channel+": "+err.Error(), nil)
		status = "unconfirmed"
	}
	notificationEventOperation.Lock()
	defer notificationEventOperation.Unlock()
	settings, err := readNotificationState()
	if err != nil {
		return notificationCoordinationOutcome{}, err
	}
	if b := find(findNotificationTarget(settings, source, channel, target)["batches"], "id", batch); b != nil {
		b["status"] = status
	}
	return notificationCoordinationOutcome{State: status}, saveNotificationState(settings)
}

func deliverLocalCoordination(ctx context.Context, target string, count int) (notificationCoordinationOutcome, error) {
	labels := make([]string, max(count, 0))
	for i := range labels {
		labels[i] = "✉ mail"
	}
	if err := deliverNotificationSession(ctx, antigravityReceiptChannel, "", target, notificationDoorbell(labels)); err != nil {
		if err.Error() == "NOTIFICATIONS_DISABLED" {
			return notificationCoordinationOutcome{State: "pending"}, nil
		}
		return notificationCoordinationOutcome{State: "unconfirmed"}, err
	}
	return notificationCoordinationOutcome{State: "delivered"}, nil
}
