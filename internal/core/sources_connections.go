package core

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"
)

func requireControlSource(source any) error {
	if isBuiltinLocalSource(source) {
		return errors.New("LOCAL_SOURCE_PROTECTED: Built-in Local CLI and panel authority cannot be disconnected, revoked or moved.")
	}
	return nil
}

func repairBuiltinSource(source object, transport string) bool {
	if transport != "local" || !isBuiltinLocalSource(source) || source["state"] != "revoked" && source["connectionRemoved"] != true {
		return false
	}
	source["state"] = "connected"
	for _, key := range []string{"connectionRemoved", "connectionName", "pendingSwitch"} {
		delete(source, key)
	}
	return true
}

func revokeControlSource(source object) error {
	if err := requireControlSource(source); err != nil {
		return err
	}
	source["state"] = "revoked"
	delete(source, "pendingSwitch")
	return nil
}

func sourceProduct(id string) string {
	if find(sourcePresets(), "id", id) != nil {
		return id
	}
	return "custom"
}

func matchSourceProduct(name string) string {
	name = lowerProviderText(name)
	if strings.Contains(name, "antigravity") {
		return "gemini"
	}
	for _, preset := range slices.Backward(sourcePresets()) {
		if slices.Contains([]string{"custom", "local-cli"}, text(preset, "id")) {
			continue
		}
		for _, key := range []string{"id", "displayName"} {
			if word := lowerProviderText(text(preset, key)); word != "" && strings.Contains(name, word) {
				return text(preset, "id")
			}
		}
	}
	for _, preset := range sourcePresets() {
		platform := text(preset, "platform")
		if platform != "custom" && platform != "local" && strings.Contains(name, platform) {
			return text(preset, "id")
		}
	}
	return "custom"
}

func oauthSourceProduct(entry object, name string) string {
	inferred := matchSourceProduct(name)
	if inferred != "custom" || entry["transport"] == "relay" {
		return inferred
	}
	return sourceProduct(text(entry, "controlSource"))
}

func newControlSource(rows []any, entry, credential object, product string, connected any) object {
	product = sourceProduct(product)
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, text(row, "label"))
	}
	return object{"id": id(), "ingressId": entry["id"], "credential": credential, "product": product,
		"platform": sourcePreset(product)["platform"], "label": sourceDefaultName(product, names), "createdAt": now(),
		"connectedAt": connected, "lastSeenAt": nil, "state": "disconnected", "capabilityProfileOffer": true}
}

func sourceSwitchLive(source any) bool {
	at, ok := uintValue(field(field(source, "pendingSwitch"), "expiresAt"))
	return ok && at > uint64(time.Now().Unix())
}

func moveSourceConnection(source object, ingress, credential any) {
	if field(source["credential"], "type") != "oauth-grant" {
		source["retiredIngressIds"] = append(arr(source["retiredIngressIds"]), source["ingressId"])
	}
	source["ingressId"], source["credential"] = ingress, credential
	for _, key := range []string{"connectionRemoved", "connectionName", "pendingSwitch"} {
		delete(source, key)
	}
}

func ingressSource(rows []any, ingress any) object {
	var revoked object
	for _, value := range rows {
		row := obj(value)
		if row["ingressId"] != ingress || field(row["credential"], "type") == "oauth-grant" {
			continue
		}
		if row["state"] != "revoked" {
			return row
		}
		if revoked == nil {
			revoked = row
		}
	}
	return revoked
}

func activeSourceLabelUsed(rows []any, label string, exceptID any) bool {
	return slices.ContainsFunc(rows, func(row any) bool {
		return field(row, "state") != "revoked" && field(row, "id") != exceptID && field(row, "label") == label
	})
}

func authorizeLocalControlSource(entry object, label string) (object, error) {
	return changeSources(false, func(rows *[]any) (object, error) {
		if row := ingressSource(*rows, entry["id"]); row != nil && row["state"] != "revoked" {
			return clone(row), nil
		}
		row := newControlSource(*rows, entry, object{"type": "local"}, text(entry, "controlSource"), nil)
		if !activeSourceLabelUsed(*rows, label, row["id"]) {
			row["label"] = label
		}
		*rows = append(*rows, row)
		return clone(row), nil
	})
}

func ensureIngressSource(entry object, observed bool) (object, error) {
	repaired := false
	source, err := changeSources(false, func(rows *[]any) (object, error) {
		if row := ingressSource(*rows, entry["id"]); row != nil {
			repaired = repairBuiltinSource(row, text(entry, "transport"))
			return clone(row), nil
		}
		for _, value := range *rows {
			row := obj(value)
			if slices.Contains(arr(row["retiredIngressIds"]), entry["id"]) {
				if !observed {
					return clone(row), nil
				}
				return nil, errors.New("CONNECTION_RETIRED: the source changed connection; remove this connection and create a new one")
			}
		}
		kind := "ingress"
		if entry["transport"] == "local" {
			kind = "local"
		}
		credential := object{"type": kind}
		for _, value := range *rows {
			row := obj(value)
			if sourceSwitchLive(row) && field(row["pendingSwitch"], "ingressId") == entry["id"] {
				if !observed {
					return clone(row), nil
				}
				moveSourceConnection(row, entry["id"], credential)
				row["state"] = "connected"
				return clone(row), nil
			}
		}
		row := newControlSource(*rows, entry, credential, text(entry, "controlSource"), nil)
		*rows = append(*rows, row)
		return clone(row), nil
	})
	if repaired && err == nil {
		recordLog("info", "Restored built-in local source "+text(source, "id")+" to connected", source["ingressId"])
	}
	return source, err
}

func ensureLocalSource() (object, error) {
	return ensureIngressSource(object{"id": "local-cli", "transport": "local", "controlSource": "local-cli"}, false)
}

func sourceSwitchMatches(row, pending object) bool {
	return sourceSwitchLive(row) && row["state"] != "revoked" && field(row["pendingSwitch"], "ingressId") == pending["ingressId"] &&
		field(row["pendingSwitch"], "requestId") == field(pending["credential"], "grantId")
}

func beginControlSourceSwitch(id string, entry object) (object, error) {
	return changeSources(false, func(rows *[]any) (object, error) {
		source, err := sourceFromRows(*rows, id)
		if err != nil {
			return nil, err
		}
		if err := requireControlSource(source); err != nil {
			return nil, err
		}
		if _, pending := source["switchSourceId"].(string); source["state"] == "revoked" || pending {
			return nil, errors.New("SOURCE_NOT_SWITCHABLE: select a connected or disconnected source")
		}
		if source["ingressId"] == entry["id"] {
			return nil, errors.New("SAME_CONNECTION: select another connection")
		}
		if entry["transport"] == "local" || entry["transport"] == "openai-tunnel" && source["product"] != "chatgpt" ||
			!slices.Contains(arr(sourcePreset(text(source, "product"))["supportedAuth"]), entry["auth"]) {
			return nil, errors.New("INCOMPATIBLE_CONNECTION: select a connection supported by this product")
		}
		for _, row := range *rows {
			if sourceSwitchLive(row) && (field(row, "id") == id || field(field(row, "pendingSwitch"), "ingressId") == entry["id"]) {
				return nil, errors.New("SWITCH_PENDING: cancel the existing switch first")
			}
		}
		if entry["auth"] != "oauth" {
			for _, row := range *rows {
				if field(row, "ingressId") == entry["id"] || slices.Contains(arr(field(row, "retiredIngressIds")), entry["id"]) {
					return nil, errors.New("CONNECTION_OCCUPIED: non-OAuth connections carry exactly one source; select another connection")
				}
			}
		}
		source["pendingSwitch"] = object{"ingressId": entry["id"], "expiresAt": time.Now().Unix() + 300}
		return clone(source), nil
	})
}

func clearOrRevokeControlSource(id string, revoke bool) (object, error) {
	return changeSources(false, func(rows *[]any) (object, error) {
		source, err := sourceFromRows(*rows, id)
		if err != nil {
			return nil, err
		}
		if revoke {
			if err := revokeControlSource(source); err != nil {
				return nil, err
			}
		} else {
			delete(source, "pendingSwitch")
		}
		return clone(source), nil
	})
}

func removeSourceConnection(entry object, pending []any) (any, error) {
	if entry["id"] == "local-cli" && entry["transport"] == "local" {
		return nil, errors.New("LOCAL_SOURCE_PROTECTED: Built-in local authority cannot be removed.")
	}
	return changeSources(false, func(rows *[]any) (any, error) {
		for _, value := range *rows {
			row := obj(value)
			current := row["ingressId"] == entry["id"]
			if current {
				if err := requireControlSource(row); err != nil {
					return nil, err
				}
			}
			if current || field(row["pendingSwitch"], "ingressId") == entry["id"] {
				delete(row, "pendingSwitch")
			}
			if current && row["state"] != "revoked" {
				if slices.Contains(pending, field(row["credential"], "grantId")) {
					row["state"] = "revoked"
				} else {
					row["state"], row["connectionRemoved"], row["connectionName"] = "disconnected", true, entry["name"]
				}
			}
		}
		return nil, nil
	})
}

func sourceForGrantIn(rows []any, ingress, grant string) object {
	index := slices.IndexFunc(rows, func(row any) bool {
		return field(row, "ingressId") == ingress && field(field(row, "credential"), "grantId") == grant
	})
	if index < 0 {
		return nil
	}
	return obj(rows[index])
}

func sourceGrantActive(rows []any, ingress, grant string) bool {
	row := sourceForGrantIn(rows, ingress, grant)
	return row != nil && row["state"] != "revoked" && row["connectionRemoved"] != true
}

func pendingSourceGrant(entry object, grant, client, name string) (object, error) {
	return changeSources(false, func(rows *[]any) (object, error) {
		if row := sourceForGrantIn(*rows, text(entry, "id"), grant); row != nil {
			return clone(row), nil
		}
		product := oauthSourceProduct(entry, name)
		var expected object
		for _, value := range *rows {
			row := obj(value)
			pending := obj(row["pendingSwitch"])
			if sourceSwitchLive(row) && pending["ingressId"] == entry["id"] && pending["requestId"] == nil {
				pending["requestId"], expected = grant, row
				break
			}
		}
		row := newControlSource(*rows, entry, object{"type": "oauth-grant", "grantId": grant, "clientId": client}, product, nil)
		if expected != nil {
			row["switchSourceId"], row["product"], row["platform"] = expected["id"], expected["product"], expected["platform"]
		}
		*rows = append(*rows, row)
		return clone(row), nil
	})
}

func sourceClaimCandidates(rows []any, pending object, grants []any) []any {
	result := []any{}
	for _, value := range rows {
		row := obj(value)
		_, switching := row["switchSourceId"].(string)
		if row["id"] != pending["id"] && !switching && row["ingressId"] == pending["ingressId"] && row["product"] == pending["product"] &&
			field(row["credential"], "type") == "oauth-grant" && (row["state"] == "revoked" || row["connectedAt"] != nil || slices.Contains(grants, field(row["credential"], "grantId"))) {
			result = append(result, row)
		}
	}
	return result
}

func validateSourceClaim(rows []any, pending object, target string, grants []any) error {
	if expected, ok := pending["switchSourceId"].(string); ok {
		source, err := sourceFromRows(rows, expected)
		if err != nil {
			return err
		}
		if target == expected && sourceSwitchMatches(source, pending) && pending["state"] != "revoked" {
			return nil
		}
		return errors.New("INVALID_SWITCH_CLAIM: this request can only claim its expected source; restart source switch if canceled or expired")
	}
	if target == "new" || find(sourceClaimCandidates(rows, pending, grants), "id", target) != nil {
		return nil
	}
	return errors.New("INVALID_SOURCE_CLAIM: select new or an existing source of the same product on this connection")
}

func connectSourceGrant(ingress, grant, target string, grants []any) (any, error) {
	rows, err := listSourceAuthority()
	if err != nil {
		return nil, err
	}
	pending := sourceForGrantIn(rows, ingress, grant)
	if pending == nil {
		return nil, errors.New("SOURCE_NOT_FOUND")
	}
	if err := validateSourceClaim(rows, pending, target, grants); err != nil {
		return nil, err
	}
	return changeSources(false, func(rows *[]any) (any, error) {
		current, err := sourceFromRows(*rows, text(pending, "id"))
		if err != nil {
			return nil, err
		}
		changed := errors.New("SOURCE_CHANGED: retry consent")
		if !reflect.DeepEqual(current["credential"], pending["credential"]) || current["product"] != pending["product"] || current["state"] == "revoked" {
			return nil, changed
		}
		chosen := target
		if target == "new" {
			chosen = text(pending, "id")
		}
		row, err := sourceFromRows(*rows, chosen)
		if err != nil {
			return nil, err
		}
		switching := pending["switchSourceId"] == target
		if switching {
			if !sourceSwitchMatches(row, pending) {
				return nil, errors.New("SWITCH_CHANGED: restart source switch")
			}
		} else if row["product"] != pending["product"] || row["ingressId"] != pending["ingressId"] || field(row["credential"], "type") != "oauth-grant" {
			return nil, changed
		}
		var replaced any
		if target != "new" && row["ingressId"] == pending["ingressId"] {
			replaced = text(row["credential"], "grantId")
		}
		if switching {
			moveSourceConnection(row, pending["ingressId"], pending["credential"])
		} else {
			row["credential"] = pending["credential"]
		}
		if row["connectedAt"] == nil {
			row["connectedAt"] = time.Now().Unix()
		}
		row["state"] = "connected"
		if target != "new" {
			*rows = slices.DeleteFunc(*rows, func(value any) bool { return field(value, "id") == pending["id"] })
		}
		return replaced, nil
	})
}

func revokeSourceGrants(ingress string, grants []any) (any, error) {
	if len(grants) == 0 {
		return nil, nil
	}
	return changeSources(false, func(rows *[]any) (any, error) {
		for _, value := range *rows {
			row := obj(value)
			if field(row["pendingSwitch"], "ingressId") == ingress && slices.Contains(grants, field(row["pendingSwitch"], "requestId")) {
				delete(row, "pendingSwitch")
			}
			if row["ingressId"] == ingress && row["connectionRemoved"] != true && slices.Contains(grants, field(row["credential"], "grantId")) {
				if err := revokeControlSource(row); err != nil {
					return nil, err
				}
			}
		}
		return nil, nil
	})
}

func setSourceConnectionState(ingress string, connected bool) (any, error) {
	state := "disconnected"
	if connected {
		state = "connected"
	}
	return changeSources(false, func(rows *[]any) (any, error) {
		for _, value := range *rows {
			row := obj(value)
			if row["ingressId"] == ingress && row["state"] != "revoked" && row["connectionRemoved"] != true &&
				(field(row["credential"], "type") != "oauth-grant" || row["connectedAt"] != nil) {
				row["state"] = state
			}
		}
		return nil, nil
	})
}

func updateControlSource(id string, body object) (object, error) {
	if body == nil {
		return nil, errors.New("Expected label, product, and/or capabilityProfile")
	}
	for key := range body {
		if !slices.Contains([]string{"label", "product", "capabilityProfile"}, key) {
			return nil, errors.New("Expected label, product, and/or capabilityProfile")
		}
	}
	var product object
	if value, ok := body["product"]; ok {
		product = find(sourcePresets(), "id", str(value))
		if product == nil {
			return nil, errors.New("UNKNOWN_PRODUCT: read ingress presets")
		}
	}
	if label, ok := body["label"]; ok && !validAccountAlias(label) {
		return nil, errors.New("Invalid source label")
	}
	return changeSources(false, func(rows *[]any) (object, error) {
		row, err := sourceFromRows(*rows, id)
		if err != nil {
			return nil, err
		}
		if profile, ok := body["capabilityProfile"]; ok {
			if err := validateProfile(profile, isBuiltinLocalSource(row)); err != nil {
				return nil, err
			}
			row["capabilityProfile"] = profile
			delete(row, "capabilityProfileOffer")
		}
		if product != nil {
			row["product"], row["platform"] = product["id"], product["platform"]
		}
		if label, ok := body["label"]; ok {
			row["label"] = label
		}
		return clone(row), nil
	})
}

func connectPeerSource(device, key, name string) (object, error) {
	return changeSources(false, func(rows *[]any) (object, error) {
		for _, value := range *rows {
			if field(field(value, "credential"), "type") == "peer" {
				obj(value)["state"] = "revoked"
			}
		}
		peer := object{"id": id(), "ingressId": "peer:" + device, "credential": object{"type": "peer", "deviceId": device, "publicKey": key},
			"product": "custom", "platform": "custom", "label": name, "createdAt": now(), "connectedAt": time.Now().Unix(), "state": "connected"}
		*rows = append(*rows, peer)
		return clone(peer), nil
	})
}

func revokePeerSource(device string) (object, error) {
	return changeSources(false, func(rows *[]any) (object, error) {
		for _, value := range *rows {
			credential := field(value, "credential")
			if field(credential, "type") == "peer" && field(credential, "deviceId") == device {
				obj(value)["state"] = "revoked"
			}
		}
		return object{"ok": true}, nil
	})
}

func pairedSourceAuthority(device, publicKey string) (object, error) {
	rows, err := listSourceAuthority()
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		credential := field(row, "credential")
		if field(credential, "type") == "peer" && field(credential, "deviceId") == device && field(credential, "publicKey") == publicKey && field(row, "state") != "revoked" {
			return obj(row), nil
		}
	}
	return nil, errors.New("DEVICE_UNPAIRED: Approve a fresh member-local device offer; read cli guide.")
}
