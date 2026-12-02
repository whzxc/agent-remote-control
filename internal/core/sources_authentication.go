package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"
)

func sourceAuthorizationError(source object) error {
	reason := "credentials or connection superseded"
	if source["connectionRemoved"] == true {
		reason = "connection removed"
	} else if source["state"] == "revoked" {
		reason = "authorization revoked"
	}
	recovery := "Open ARC Remote link. For a revoked source, add and authorize a new control source. For a removed connection, select the disconnected source and Change connection, then authorize it. Retry from the restored connection."
	if isBuiltinLocalSource(source) {
		recovery = "Restart the upgraded ARC app and retry the local command; built-in local authority repairs automatically."
	}
	return fmt.Errorf("SOURCE_REVOKED: Source %s on ingress %s is not authorized (%s). %s", wire(source["id"]), wire(source["ingressId"]), reason, recovery)
}

func checkSourceAnchor(source object, ingress string, credential any) error {
	if source["state"] == "revoked" || source["connectionRemoved"] == true || source["ingressId"] != ingress || !reflect.DeepEqual(source["credential"], credential) {
		return sourceAuthorizationError(source)
	}
	return nil
}

func touchControlSource(source object, auth string) (object, error) {
	row, err := changeSources(true, func(rows *[]any) (object, error) {
		row, err := sourceFromRows(*rows, text(source, "id"))
		if err != nil {
			return nil, err
		}
		if err := checkSourceAnchor(row, text(source, "ingressId"), source["credential"]); err != nil {
			return nil, err
		}
		at := time.Now().Unix()
		row["lastSeenAt"], row["state"] = at, "connected"
		if row["connectedAt"] == nil {
			row["connectedAt"] = at
		}
		return clone(row), nil
	})
	if err != nil {
		return nil, err
	}
	if err := projectSourceAccounts([]any{row}); err != nil {
		return nil, err
	}
	origin := object{"ingressId": row["ingressId"], "sourceId": row["id"], "accountId": row["accountId"], "controlSource": row["product"], "authType": auth, "sourceLabel": row["label"]}
	if field(row["credential"], "type") == "peer" {
		origin["deviceId"] = field(row["credential"], "deviceId")
	}
	return origin, nil
}

func sourceOrigin(ctx context.Context, panel bool) (requestSource, error) {
	row, err := ensureLocalSource()
	if err != nil {
		return requestSource{}, err
	}
	origin, err := touchControlSource(row, "local")
	if err != nil {
		return requestSource{}, err
	}
	if panel {
		origin["controlSource"], origin["sourceLabel"], origin["ingressId"] = "ARC", "ARC", "local-ui"
	}
	origin["controlTransport"] = "cli"
	return requestSource{local: true, origin: origin, profile: row, policy: "all"}, nil
}

func sourceIngressRecord(ingress string) (object, error) {
	if err := validateIngressID(ingress); err != nil {
		return nil, err
	}
	raw, err := load(filepath.Join(root(), "ingresses", ingress, "config.json"))
	if err != nil {
		return nil, err
	}
	entry := obj(raw)
	if entry["id"] != ingress {
		return nil, errors.New("ingress id mismatch")
	}
	return entry, nil
}

func authenticatedSourceRequest(ctx context.Context, service *service, ingress string, principal object, header *string) (requestSource, error) {
	entry, err := sourceIngressRecord(ingress)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && ingress == "default" && service != nil &&
			principal["type"] == "ingress" && principal["ingressId"] == ingress && header == nil {
			return service.source, nil
		}
		return requestSource{}, err
	}
	if entry["enabled"] != true {
		return requestSource{}, errors.New("Connection closed")
	}
	auth := text(entry, "auth")
	var row object
	var eventPrincipal any
	switch principal["type"] {
	case "oauth-grant":
		if auth != "oauth" {
			return requestSource{}, errors.New(contextMismatch)
		}
		rows, err := listSourceAuthority()
		if err != nil {
			return requestSource{}, err
		}
		grant := text(principal, "grantId")
		row = sourceForGrantIn(rows, ingress, grant)
		if row == nil {
			return requestSource{}, errors.New("SOURCE_NOT_FOUND")
		}
		eventPrincipal = grant
	case "ingress":
		if principal["ingressId"] != ingress {
			return requestSource{}, errors.New(contextMismatch)
		}
		if auth == "oauth" {
			return requestSource{}, errors.New("OAuth principal required")
		}
		row, err = ensureIngressSource(entry, true)
		if err != nil {
			return requestSource{}, err
		}
		if full, err := loadIngressEntry(ingress); err == nil {
			eventPrincipal = hash([]byte(wire([]any{ingress, full["auth"], full["bearerToken"], field(full["config"], "tunnelId"), field(full["config"], "apiKey")})))
		}
	default:
		return requestSource{}, errors.New(contextMismatch)
	}
	origin, err := touchControlSource(row, auth)
	if err != nil {
		return requestSource{}, err
	}
	if eventPrincipal != nil {
		origin["eventPrincipal"] = eventPrincipal
	}
	return requestSource{origin: origin, profile: row, policy: entry["toolPolicy"]}, nil
}

func localSourceOrigin(ctx context.Context) (requestSource, error) { return sourceOrigin(ctx, false) }

func panelControlSource(ctx context.Context) (requestSource, error) { return sourceOrigin(ctx, true) }

func resolveAuthenticatedMCP(_ context.Context, _ *service, ingress, id string) (requestSource, error) {
	source, err := readSourceAuthority(id)
	if err != nil {
		return requestSource{}, err
	}
	entry, err := sourceIngressRecord(ingress)
	if err != nil {
		return requestSource{}, err
	}
	return requestSource{profile: source, policy: entry["toolPolicy"]}, nil
}

func validateMCPCredential(_ context.Context, ingress, id string, credential any) error {
	source, err := readSourceAuthority(id)
	if err != nil {
		return err
	}
	return checkSourceAnchor(source, ingress, credential)
}
