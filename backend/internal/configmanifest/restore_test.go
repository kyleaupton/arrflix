package configmanifest

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// restorers maps each rule kind to its Restore function followed by its
// Snapshot function, so a test can round-trip a snapshot.
var restorers = map[Kind]func(Snapshot) (Snapshot, error){
	KindCustomFormat: func(s Snapshot) (Snapshot, error) {
		f, err := RestoreCustomFormat(s)
		return SnapshotCustomFormat(f), err
	},
	KindQualityProfile: func(s Snapshot) (Snapshot, error) {
		p, formats, err := RestoreQualityProfile(s)
		return SnapshotQualityProfile(p, formats), err
	},
	KindTierBindings: func(s Snapshot) (Snapshot, error) {
		b, err := RestoreTierBindings(s)
		return SnapshotTierBindings(b), err
	},
	KindRoutingRule: func(s Snapshot) (Snapshot, error) {
		r, err := RestoreRoutingRule(s)
		return SnapshotRoutingRule(r), err
	},
	KindNameTemplate: func(s Snapshot) (Snapshot, error) {
		t, err := RestoreNameTemplate(s)
		return SnapshotNameTemplate(t), err
	},
}

// jsonRoundTrip is s as a stored event reads it back.
func jsonRoundTrip(t *testing.T, s Snapshot) Snapshot {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var out Snapshot
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Snapshot(Restore(s)) == s for every rule kind, from a fresh snapshot and
// from one read back from storage.
func TestRestore_RoundTrips(t *testing.T) {
	t.Parallel()
	for _, ex := range Snapshots {
		restore, ok := restorers[ex.Kind]
		if !ok {
			continue
		}
		t.Run(string(ex.Kind), func(t *testing.T) {
			t.Parallel()
			for name, in := range map[string]Snapshot{"fresh": ex.Snapshot, "stored": jsonRoundTrip(t, ex.Snapshot)} {
				got, err := restore(in)
				if err != nil {
					t.Fatalf("%s: restore: %v", name, err)
				}
				if !reflect.DeepEqual(jsonRoundTrip(t, got), jsonRoundTrip(t, ex.Snapshot)) {
					t.Errorf("%s: round trip\n got %v\nwant %v", name, got, ex.Snapshot)
				}
			}
		})
	}
	for k := range restorers {
		found := false
		for _, ex := range Snapshots {
			found = found || ex.Kind == k
		}
		if !found {
			t.Errorf("%q has a restorer but no example", k)
		}
	}
}

// A snapshot with a field missing or one today's snapshot doesn't write is
// refused, since it came from another version.
func TestRestore_RefusesOtherFields(t *testing.T) {
	t.Parallel()
	for _, ex := range Snapshots {
		restore, ok := restorers[ex.Kind]
		if !ok || ex.Kind == KindTierBindings {
			continue
		}
		t.Run(string(ex.Kind), func(t *testing.T) {
			t.Parallel()
			extra := jsonRoundTrip(t, ex.Snapshot)
			extra["addedLater"] = true
			if _, err := restore(extra); err == nil || !strings.Contains(err.Error(), "addedLater") {
				t.Errorf("extra field: got %v, want an error naming it", err)
			}
			missing := jsonRoundTrip(t, ex.Snapshot)
			delete(missing, "name")
			if _, err := restore(missing); err == nil || !strings.Contains(err.Error(), "name") {
				t.Errorf("missing field: got %v, want an error naming it", err)
			}
		})
	}
	if _, err := RestoreTierBindings(Snapshot{"HD": "x"}); err == nil {
		t.Error("tier grid key without a domain: want an error")
	}
}
