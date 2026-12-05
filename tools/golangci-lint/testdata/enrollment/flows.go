package enrollment

import (
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
	"github.com/stolostron/ocm-fleet/server/pkg/optional"
)

func rawID() domain.TargetID {
	return domain.TargetID("target") // want domainconstruct.constructor-bypass known TargetID
}

func uncheckedName(raw string) domain.ResourceID {
	id, _ := domain.NewResourceID(raw)
	return id // want domainzero.invalid-zero possible ResourceID
}

func optionalKind(kind optional.Optional[domain.ManifestType]) domain.ManifestType {
	v, _ := kind.Get()
	return v // want domainzero.invalid-zero possible ManifestType
}

//domain:presence
func lookup(kinds map[string]domain.ManifestType, key string) (domain.ManifestType, bool, error) {
	v, ok := kinds[key]
	return v, ok, nil
}

func checkedKind(kinds map[string]domain.ManifestType, key string, fallback domain.ManifestType) (domain.ManifestType, error) {
	v, ok, err := lookup(kinds, key)
	if err != nil {
		return "", err
	}
	if !ok {
		return fallback, nil
	}
	return v, nil
}

func dropKindPresence(kinds map[string]domain.ManifestType, key string) (domain.ManifestType, error) {
	value, _, err := lookup(kinds, key)
	return value, err // want domainzero.invalid-zero possible ManifestType
}

func checkWrapperError(kinds map[string]domain.ManifestType, key string) (domain.ManifestType, error) {
	value, err := dropKindPresence(kinds, key)
	if err != nil {
		return "", err
	}
	return value, nil
}

func fill(ids []domain.TargetID) []domain.TargetID {
	out := make([]domain.TargetID, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

func partialFill(id domain.TargetID) []domain.TargetID {
	out := make([]domain.TargetID, 2)
	out[0] = id
	return out // want domainzero.invalid-zero known TargetID
}

func resolve(aliases domain.AliasSet, names map[domain.Alias]domain.ResourceName) (domain.ResourceName, error) {
	var target domain.ResourceName
	var found bool
	for alias := range aliases.All() {
		name, ok := names[alias]
		if !ok {
			continue
		}
		if found && name != target {
			return "", errors.New("aliases disagree")
		}
		target, found = name, true
	}
	if !found {
		return "", errors.New("no match")
	}
	return target, nil
}

func unrelatedGuard(aliases domain.AliasSet, ok bool) domain.Alias {
	var last domain.Alias
	for a := range aliases.All() {
		last = a
	}
	if ok {
		return last // want domainzero.invalid-zero possible Alias
	}
	return domain.Alias{} // want domainzero.invalid-zero known Alias
}

func afterCompletion(raw string, done <-chan error) (domain.ResourceID, error) {
	id, err := domain.NewResourceID(raw)
	if err != nil {
		return "", err
	}
	if err := <-done; err != nil {
		return "", err
	}
	return id, nil
}

func receive(ch <-chan domain.CollectionID) domain.CollectionID {
	return <-ch // want domainzero.invalid-zero possible CollectionID
}

func opaqueVisit(id domain.TargetID, visit func(*domain.TargetID)) domain.TargetID {
	visit(&id)
	return id
}

func deferredUse(enabled bool, cleanup func(), consume func([]domain.TargetID)) {
	ids := make([]domain.TargetID, 1)
	defer cleanup()
	if enabled {
		defer consume(ids) // want domainzero.invalid-zero known TargetID
	}
}

func consumeCapture(visit func(func(domain.TargetID)), consume func(domain.TargetID)) {
	var id domain.TargetID
	visit(func(v domain.TargetID) { id = v })
	consume(id) // want domainzero.invalid-zero possible TargetID
}

func encode(kind domain.ManifestType) ([]byte, error) {
	return json.Marshal(struct{ Kind domain.ManifestType }{kind}) // want domainserialization.unsupported-codec known ManifestType
}

func decode(data []byte) (domain.Alias, error) {
	var a domain.Alias
	if err := json.Unmarshal(data, &a); err != nil {
		return domain.Alias{}, err
	}
	return a, nil
}

func scan(row *sql.Row, choose bool) (domain.DeploymentUID, error) {
	var uid domain.DeploymentUID
	var first, second string
	dest := &first
	if choose {
		dest = &second
	}
	if err := row.Scan(&uid, dest); err != nil {
		return domain.DeploymentUID{}, err
	}
	return uid, nil
}
