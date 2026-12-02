package core

import (
	"context"
	"errors"
	"net/http"
	"slices"
)

func sourceAuthorityOperation(op string, body object) (any, error) {
	ingress, grant := text(body, "ingress"), text(body, "grant")
	id, grants := text(body, "id"), arr(body["grants"])
	switch op {
	case "get":
		return getControlSource(id)
	case "control_sources":
		return listControlSources()
	case "ensure_ingress":
		return ensureIngressSource(obj(body["entry"]), false)
	case "begin_switch":
		return beginControlSourceSwitch(text(body, "source_id"), obj(body["entry"]))
	case "cancel_switch":
		return clearOrRevokeControlSource(text(body, "source_id"), false)
	case "disconnect":
		return clearOrRevokeControlSource(id, true)
	case "update":
		return updateControlSource(id, obj(body["body"]))
	case "pending":
		return pendingSourceGrant(obj(body["entry"]), grant, text(body, "client"), text(body, "name"))
	case "connect":
		return connectSourceGrant(ingress, grant, text(body, "target"), grants)
	case "connection_state":
		connected, ok := body["connected"].(bool)
		if !ok {
			return nil, errors.New("invalid authority argument")
		}
		return setSourceConnectionState(ingress, connected)
	case "remove_connection":
		return removeSourceConnection(obj(body["entry"]), arr(body["pending"]))
	case "revoke_grants":
		return revokeSourceGrants(ingress, grants)
	}
	rows, err := listSourceAuthority()
	if err != nil {
		return nil, err
	}
	switch op {
	case "candidates":
		if err := decorateSourceRecords(rows); err != nil {
			return nil, err
		}
		return sourceClaimCandidates(rows, obj(body["source"]), grants), nil
	case "validate_claim":
		return nil, validateSourceClaim(rows, obj(body["pending"]), text(body, "target"), grants)
	case "for_grant":
		row := sourceForGrantIn(rows, ingress, grant)
		if row == nil {
			return nil, errors.New("SOURCE_NOT_FOUND")
		}
		return row, decorateSourceRecords([]any{row})
	case "grant_active":
		return sourceGrantActive(rows, ingress, grant), nil
	case "active_grants":
		active := []any{}
		for _, grant := range grants {
			if sourceGrantActive(rows, ingress, str(grant)) {
				active = append(active, grant)
			}
		}
		return active, nil
	case "ingress_retired":
		return slices.ContainsFunc(rows, func(row any) bool { return slices.Contains(arr(field(row, "retiredIngressIds")), any(ingress)) }), nil
	}
	return nil, errors.New("FRONT_DOOR_AUTHORITY_OPERATION: Use a matching front-door protocol.")
}

func gatewaySourceManagement(ctx context.Context, g *gatewayOwner, method, id, action string, body object) (any, error) {
	call := func(op string, value object) (any, error) { return requestSourceAuthority(ctx, g.bridge, op, value) }
	raw, err := call("get", object{"id": id})
	if err != nil {
		return nil, err
	}
	source := obj(raw)
	if method == http.MethodPut && action == "" {
		return call("update", object{"id": id, "body": body})
	}
	if action == "disconnect" {
		if err := requireControlSource(source); err != nil {
			return nil, err
		}
		switch field(source["credential"], "type") {
		case "oauth-grant":
			if _, err := manageSourceOAuth(ctx, g, text(source, "ingressId"), "revoke", object{"grantId": field(source["credential"], "grantId")}); err != nil {
				return nil, err
			}
		case "local":
			if _, err := g.management(ctx, "ingress/"+text(source, "ingressId")+"/stop", http.MethodPost, nil); err != nil {
				return nil, err
			}
		}
		return call("disconnect", object{"id": id})
	}
	if err := requireControlSource(source); err != nil {
		return nil, err
	}
	switch action {
	case "claim":
		target, ok := body["sourceId"].(string)
		if !ok {
			return nil, errors.New("sourceId must be new or an existing source ID")
		}
		_, err := manageSourceOAuth(ctx, g, text(source, "ingressId"), "decision", object{"requestId": field(source["credential"], "grantId"), "approved": true, "sourceId": target})
		return object{"approved": true, "sourceId": target}, err
	case "switch":
		if method == http.MethodDelete {
			pending := source["pendingSwitch"]
			if request, ok := field(pending, "requestId").(string); ok {
				if _, err := manageSourceOAuth(ctx, g, text(pending, "ingressId"), "revoke", object{"grantId": request}); err != nil {
					return nil, err
				}
			}
			return call("cancel_switch", object{"source_id": id})
		}
		entry, err := loadIngressEntry(text(body, "ingressId"))
		if err != nil {
			return nil, err
		}
		return call("begin_switch", object{"source_id": id, "entry": entry})
	}
	return nil, errors.New("UNKNOWN_ROUTE")
}
