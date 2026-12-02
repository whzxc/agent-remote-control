package core

import (
	"context"
	"reflect"
	"slices"
	"sync"
)

type cachedSourceAccount struct{ input, account, resolution any }

var sourceAccountProjection struct {
	sync.Mutex
	path  string
	stamp *fileStamp
	rows  map[string]cachedSourceAccount
}

func projectSourceAccounts(sources []any) error {
	var external []object
	for _, value := range sources {
		row := obj(value)
		if isBuiltinLocalSource(row) {
			row["accountId"], row["identityResolution"] = nil, object{"state": "not-applicable"}
		} else {
			external = append(external, row)
		}
	}
	if len(external) == 0 {
		return nil
	}
	cache := &sourceAccountProjection
	cache.Lock()
	defer cache.Unlock()
	accountsWriter.Lock()
	defer accountsWriter.Unlock()
	path := accountIndexPath()
	stamp, err := readStamp(path)
	if err != nil {
		return err
	}
	if cache.path != path || !stampSame(cache.stamp, stamp) {
		cache.path, cache.stamp, cache.rows = path, stamp, map[string]cachedSourceAccount{}
	}
	input := func(s object) any { return []any{s["platform"], s["authorizationFacts"]} }
	if !slices.ContainsFunc(external, func(row object) bool { return !reflect.DeepEqual(input(row), cache.rows[text(row, "id")].input) }) {
		for _, row := range external {
			cached := cache.rows[text(row, "id")]
			row["accountId"], row["identityResolution"] = cached.account, clone(obj(cached.resolution))
		}
		return nil
	}
	defer beginRuntimeWork("accounts")()
	_, err = changeAccountsLocked(func(rows *[]any) (any, error) {
		for _, row := range external {
			id := observeSourceAccount(rows, row)
			account := find(*rows, "id", id)
			resolution := obj(field(account["sourceIdentities"], text(row, "id")))
			if resolution == nil || !liveAccount(account) {
				resolution = object{"state": "unresolved"}
			}
			row["accountId"], row["identityResolution"] = id, clone(resolution)
		}
		return nil, nil
	})
	if err != nil {
		return err
	}
	after, err := readStamp(path)
	if err != nil {
		return err
	}
	if !stampSame(cache.stamp, after) {
		cache.stamp, cache.rows = after, map[string]cachedSourceAccount{}
	}
	for _, row := range external {
		cache.rows[text(row, "id")] = cachedSourceAccount{input(row), row["accountId"], clone(obj(row["identityResolution"]))}
	}
	return nil
}

func decorateSourceRecords(rows []any) error {
	if err := projectSourceAccounts(rows); err != nil {
		return err
	}
	for _, value := range rows {
		row := obj(value)
		if row["capabilityProfileOffer"] == true {
			row["capabilityProfileOffer"] = profileOffer(text(row, "product"), isBuiltinLocalSource(row))
		}
		if !sourceSwitchLive(row) {
			delete(row, "pendingSwitch")
		}
	}
	return nil
}

func getControlSource(id string) (object, error) {
	row, err := readSourceAuthority(id)
	if err != nil {
		return nil, err
	}
	return row, decorateSourceRecords([]any{row})
}

func listControlSources() ([]any, error) {
	rows, err := listSourceAuthority()
	if err != nil {
		return nil, err
	}
	if err := decorateSourceRecords(rows); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, isBuiltinLocalSource), nil
}

func decorateSourceLabels(value any, rows []any) {
	labels := map[string]object{}
	for _, row := range rows {
		if id, ok := field(row, "id").(string); ok {
			labels[id] = obj(row)
		}
	}
	var visit func(any)
	visit = func(value any) {
		switch value := value.(type) {
		case object:
			if by := obj(value["answeredBy"]); by["kind"] == "source" {
				if source := labels[text(by, "sourceId")]; source != nil {
					by["label"], by["brand"] = source["label"], source["platform"]
				}
			}
			if _, isOrigin := value["authType"]; isOrigin {
				if source := labels[text(value, "sourceId")]; source != nil {
					value["sourceLabel"] = source["label"]
					if field(source["credential"], "type") == "peer" {
						value["deviceId"] = field(source["credential"], "deviceId")
					}
				}
			}
			for key, nested := range value {
				if !slices.Contains([]string{"arguments", "args", "input", "output", "metadata", "items", "finalResponse", "externalUserInputs"}, key) {
					visit(nested)
				}
			}
		case []any:
			for _, row := range value {
				visit(row)
			}
		}
	}
	visit(value)
}

func managementSourceProjection(value object) {
	if source, err := listSourceAuthority(); err == nil {
		decorateSourceLabels(value, source)
	}
	if accounts, err := readAccounts(); err == nil {
		decorateAccountLabels(value, accounts)
	}
}

func decorateControlSource(_ context.Context, value object) {
	managementSourceProjection(value)
}

func confirmControlSourceAccount(source string, evidence object) (object, error) {
	row, err := getControlSource(source)
	if err != nil {
		return nil, err
	}
	if isBuiltinLocalSource(row) {
		return object{"state": "not-applicable"}, nil
	}
	return changeAccounts(func(rows *[]any) (object, error) { return linkAccountSourceIdentity(*rows, source, evidence) })
}

func coordinationSourceAuthorities() ([]any, error) {
	return listSourceAuthority()
}

func revokedCoordinationSources() ([]string, error) {
	rows, err := listSourceAuthority()
	if err != nil {
		return nil, err
	}
	result := []string{}
	for _, row := range rows {
		if !isBuiltinLocalSource(row) && (field(row, "state") == "revoked" || field(row, "connectionRemoved") == true) {
			result = append(result, text(row, "id"))
		}
	}
	return result, nil
}

func taskSourceOrigin(thread string, turn *string) any {
	rows, err := sourceDispatchRecords(thread)
	if err != nil {
		return nil
	}
	for _, row := range slices.Backward(rows) {
		if turn == nil || field(row, "turnId") == *turn {
			origin := clone(obj(field(row, "origin")))
			if sources, err := listSourceAuthority(); err == nil {
				decorateSourceLabels(origin, sources)
			}
			return origin
		}
	}
	return nil
}
