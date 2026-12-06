package configmanifest

import "reflect"

// Snapshot is a configuration entity as JSON-decoded fields: the shape of its
// model.* type, keyed by JSON field name.
type Snapshot = map[string]any

// SecretMarker stands in for a secret value in a redacted snapshot. It says
// only whether the secret is set and whether it differs between the before
// and after snapshots; it never carries the value or anything derived from it.
type SecretMarker struct {
	Set     bool `json:"set"`
	Changed bool `json:"changed"`
}

// Redact returns copies of an entity instance's before and after snapshots
// with every secret field replaced by a SecretMarker. Either snapshot may be
// nil (a create has no before, a delete no after) and stays nil. id
// identifies the instance; for a setting it is the key, which decides whether
// the value is secret. The inputs are not modified.
func (e Entity) Redact(id string, before, after Snapshot) (Snapshot, Snapshot) {
	secrets := e.SecretFields(id)
	outBefore, outAfter := shallowCopy(before), shallowCopy(after)
	for _, field := range secrets {
		bv, bSet := secretValue(before, field)
		av, aSet := secretValue(after, field)
		changed := bSet != aSet || (bSet && aSet && !reflect.DeepEqual(bv, av))
		if outBefore != nil {
			outBefore[field] = SecretMarker{Set: bSet, Changed: changed}
		}
		if outAfter != nil {
			outAfter[field] = SecretMarker{Set: aSet, Changed: changed}
		}
	}
	return outBefore, outAfter
}

// secretValue reports the field's value and whether it counts as set. A nil
// snapshot, a missing field, null and the empty string all read as not set.
func secretValue(s Snapshot, field string) (any, bool) {
	if s == nil {
		return nil, false
	}
	v, ok := s[field]
	if !ok || v == nil {
		return nil, false
	}
	if str, ok := v.(string); ok && str == "" {
		return nil, false
	}
	return v, true
}

func shallowCopy(s Snapshot) Snapshot {
	if s == nil {
		return nil
	}
	out := make(Snapshot, len(s))
	for k, v := range s {
		out[k] = v
	}
	return out
}
