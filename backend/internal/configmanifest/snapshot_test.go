package configmanifest

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
)

// withoutSnapshot lists the kinds that have no snapshot function, and so no
// example in Snapshots, with why.
var withoutSnapshot = map[Kind]string{
	KindSizeDefaults: "no writer",
}

func TestSnapshots_OneExamplePerWritableKind(t *testing.T) {
	t.Parallel()
	examples := map[Kind]int{}
	for _, ex := range Snapshots {
		examples[ex.Kind]++
		if _, ok := Lookup(ex.Kind); !ok {
			t.Errorf("example for %q, which the manifest doesn't declare", ex.Kind)
		}
		if _, ok := withoutSnapshot[ex.Kind]; ok {
			t.Errorf("%q has an example but is listed as having no snapshot", ex.Kind)
		}
	}
	for _, e := range Entities {
		_, exempt := withoutSnapshot[e.Kind]
		switch n := examples[e.Kind]; {
		case n == 0 && !exempt:
			t.Errorf("%q has no example in Snapshots", e.Kind)
		case n > 1:
			t.Errorf("%q has %d examples, want one", e.Kind, n)
		}
	}
}

func TestSnapshots_SecretsAreDistinctKeys(t *testing.T) {
	t.Parallel()
	for _, ex := range Snapshots {
		e, _ := Lookup(ex.Kind)
		secrets := e.SecretFields(ex.ID)
		for _, field := range secrets {
			v, set := secretValue(ex.Snapshot, field)
			if !set {
				t.Errorf("%s: secret field %q is missing or empty in the example", ex.Kind, field)
				continue
			}
			secret := fmt.Sprint(v)
			for k, other := range ex.Snapshot {
				if k == field {
					continue
				}
				if b, _ := json.Marshal(other); strings.Contains(string(b), secret) {
					t.Errorf("%s: field %q holds the value of secret %q", ex.Kind, k, field)
				}
			}
		}
	}
}

// REQ-ACT-002: a recorded snapshot never contains a secret value, for every
// kind that is recorded.
func TestSnapshots_REQ_ACT_002_RedactionRemovesEverySecret(t *testing.T) {
	t.Parallel()
	for _, ex := range Snapshots {
		t.Run(string(ex.Kind), func(t *testing.T) {
			t.Parallel()
			e, _ := Lookup(ex.Kind)
			var secrets []string
			for _, field := range e.SecretFields(ex.ID) {
				v, _ := secretValue(ex.Snapshot, field)
				secrets = append(secrets, fmt.Sprint(v))
			}

			changed := shallowCopy(ex.Snapshot)
			for _, field := range e.SecretFields(ex.ID) {
				changed[field] = "rotated-" + fmt.Sprint(changed[field])
				secrets = append(secrets, fmt.Sprint(changed[field]))
			}

			for _, pair := range [][2]Snapshot{{nil, ex.Snapshot}, {ex.Snapshot, changed}, {ex.Snapshot, nil}} {
				b, a := e.Redact(ex.ID, pair[0], pair[1])
				assertAbsent(t, secrets, b, a)
			}
		})
	}
}

func TestSnapshotDownloader_PathMappingsInStableOrder(t *testing.T) {
	t.Parallel()
	withMappings := func(paths ...string) model.Downloader {
		d := model.Downloader{Name: "qbit"}
		for _, p := range paths {
			d.PathMappings = append(d.PathMappings, model.PathMapping{DownloaderPath: p, ArrflixPath: "/data" + p})
		}
		return d
	}
	a := SnapshotDownloader(withMappings("/b", "/a"))
	b := SnapshotDownloader(withMappings("/a", "/b"))
	if !reflect.DeepEqual(a, b) {
		t.Errorf("mapping order changes the snapshot:\n%v\n%v", a["pathMappings"], b["pathMappings"])
	}
}

func TestSnapshotSetting_IntNormalized(t *testing.T) {
	t.Parallel()
	if !reflect.DeepEqual(SnapshotSetting("requests.max_per_user", 5), SnapshotSetting("requests.max_per_user", float64(5))) {
		t.Error("an int setting snapshots differently from Go and from JSON")
	}
}

func TestSnapshotQualityProfile_OrderOnlyWhereItRanks(t *testing.T) {
	t.Parallel()
	bluray := parsing.BinKey{Source: parsing.SourceBluRay, Resolution: parsing.Res1080p}
	webdl := parsing.BinKey{Source: parsing.SourceWEBDL, Resolution: parsing.Res1080p}
	idxA, idxB := uuid.MustParse("00000000-0000-4000-8000-00000000000a"), uuid.MustParse("00000000-0000-4000-8000-00000000000b")
	cfA, cfB := uuid.MustParse("00000000-0000-4000-8000-0000000000ca"), uuid.MustParse("00000000-0000-4000-8000-0000000000cb")
	profile := func(bins []parsing.BinKey, indexers []uuid.UUID, sizes []model.QualityBinSize) model.QualityProfile {
		return model.QualityProfile{Name: "HD", Domain: "movie", Bins: bins, Cutoff: bluray, Indexers: indexers, SizeOverrides: sizes}
	}
	sizeA := model.QualityBinSize{Bin: bluray, Min: 1}
	sizeB := model.QualityBinSize{Bin: webdl, Min: 2}

	a := SnapshotQualityProfile(profile([]parsing.BinKey{bluray, webdl}, []uuid.UUID{idxA, idxB}, []model.QualityBinSize{sizeA, sizeB}),
		[]model.ProfileFormat{{CustomFormatID: cfA, Weight: 1}, {CustomFormatID: cfB, Weight: 2}})
	b := SnapshotQualityProfile(profile([]parsing.BinKey{bluray, webdl}, []uuid.UUID{idxB, idxA}, []model.QualityBinSize{sizeB, sizeA}),
		[]model.ProfileFormat{{CustomFormatID: cfB, Weight: 2}, {CustomFormatID: cfA, Weight: 1}})
	if !reflect.DeepEqual(a, b) {
		t.Errorf("indexer, size override or format order changes the snapshot:\n%v\n%v", a, b)
	}

	reordered := SnapshotQualityProfile(profile([]parsing.BinKey{webdl, bluray}, []uuid.UUID{idxA, idxB}, []model.QualityBinSize{sizeA, sizeB}),
		[]model.ProfileFormat{{CustomFormatID: cfA, Weight: 1}, {CustomFormatID: cfB, Weight: 2}})
	if reflect.DeepEqual(a, reordered) {
		t.Error("a bins reorder doesn't change the snapshot")
	}
}

func TestSnapshotTierBindings_EmptyGridIsNotNil(t *testing.T) {
	t.Parallel()
	if got := SnapshotTierBindings(nil); got == nil || len(got) != 0 {
		t.Errorf("empty grid = %#v, want an empty snapshot", got)
	}
}

func TestSnapshotRoutingRule_PositionLeftOut(t *testing.T) {
	t.Parallel()
	rule := model.RoutingRule{Name: "r", Conditions: json.RawMessage(`{"op":"=="}`), Position: 1}
	moved := rule
	moved.Position = 7
	a, b := SnapshotRoutingRule(rule), SnapshotRoutingRule(moved)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("position changes the snapshot:\n%v\n%v", a, b)
	}
	if _, ok := a["position"]; ok {
		t.Error("snapshot holds position")
	}
}
