package service

import (
	"bytes"
	"testing"

	"github.com/kyleaupton/arrflix/internal/indexer"
	"github.com/kyleaupton/arrflix/internal/model"
)

func TestSearchFingerprint(t *testing.T) {
	t.Parallel()

	gate := "bin"
	quality := model.SearchStageQuality
	a := model.SearchRunRelease{IndexerID: 7, GUID: "a", Verdict: model.SearchVerdictRejected, Stage: &quality, Gate: &gate}
	b := model.SearchRunRelease{IndexerID: 8, GUID: "b", Verdict: model.SearchVerdictRunnerUp, Title: "B"}
	idx := []indexer.IndexerOutcome{
		{IndexerID: 7, Status: indexer.OutcomeAnswered},
		{IndexerID: 8, Status: indexer.OutcomeFailed},
	}
	base := searchFingerprint(model.SearchOutcomeNothingAcceptable, idx, []model.SearchRunRelease{a, b})

	t.Run("order doesn't matter", func(t *testing.T) {
		t.Parallel()
		got := searchFingerprint(model.SearchOutcomeNothingAcceptable,
			[]indexer.IndexerOutcome{idx[1], idx[0]}, []model.SearchRunRelease{b, a})
		if !bytes.Equal(got, base) {
			t.Error("reordered input changed the fingerprint")
		}
	})

	t.Run("fields outside the verdict don't matter", func(t *testing.T) {
		t.Parallel()
		b2 := b
		b2.Title = "renamed"
		b2.Size = 99
		got := searchFingerprint(model.SearchOutcomeNothingAcceptable, idx, []model.SearchRunRelease{a, b2})
		if !bytes.Equal(got, base) {
			t.Error("a title or size change changed the fingerprint")
		}
	})

	changes := map[string][]byte{
		"outcome": searchFingerprint(model.SearchOutcomeGrabbed, idx, []model.SearchRunRelease{a, b}),
		"indexer status": searchFingerprint(model.SearchOutcomeNothingAcceptable,
			[]indexer.IndexerOutcome{idx[0], {IndexerID: 8, Status: indexer.OutcomeEmpty}}, []model.SearchRunRelease{a, b}),
		"verdict": func() []byte {
			b2 := b
			b2.Verdict = model.SearchVerdictGrabbed
			return searchFingerprint(model.SearchOutcomeNothingAcceptable, idx, []model.SearchRunRelease{a, b2})
		}(),
		"gate": func() []byte {
			a2 := a
			other := "size_max"
			a2.Gate = &other
			return searchFingerprint(model.SearchOutcomeNothingAcceptable, idx, []model.SearchRunRelease{a2, b})
		}(),
		"new release": searchFingerprint(model.SearchOutcomeNothingAcceptable, idx,
			[]model.SearchRunRelease{a, b, {IndexerID: 7, GUID: "c", Verdict: model.SearchVerdictRejected}}),
	}
	for name, got := range changes {
		t.Run(name+" matters", func(t *testing.T) {
			t.Parallel()
			if bytes.Equal(got, base) {
				t.Errorf("a different %s gave the same fingerprint", name)
			}
		})
	}
}
