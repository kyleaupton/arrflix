package service

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/indexer"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
)

const (
	searchHistoryChangesLimit = 20
)

// SearchHistoryService records what each automatic search of a want
// considered and why, and reads it back
// (specs/patterns/audit/README.md, First producers → Search history).
type SearchHistoryService struct {
	repo     *repo.Repository
	activity *ActivityService
}

func NewSearchHistoryService(r *repo.Repository, a *ActivityService) *SearchHistoryService {
	return &SearchHistoryService{repo: r, activity: a}
}

// SearchRunRecord is one finished search of a want, as Record takes it. ID is
// the search id its indexer outcomes share; Indexers are those outcomes.
type SearchRunRecord struct {
	ID            uuid.UUID
	Want          model.Want
	StartedAt     time.Time
	FinishedAt    time.Time
	Query         model.SearchRunQuery
	Outcome       model.SearchRunOutcome
	OutcomeDetail string
	ResultCount   int
	Indexers      []indexer.IndexerOutcome
}

// Record stores a run through r, which must be a transactional repository: the
// grab's own transaction on the grab path, a transaction of its own otherwise.
//
// A run whose fingerprint (outcome, indexer statuses, and every release's
// verdict) equals the want's previous run stores no releases and points at the
// run holding them. Otherwise its releases are stored and search.completed is
// recorded. Either way the want's search counters go up by one. siblings are
// the other wants a season-scoped search searched for.
func (s *SearchHistoryService) Record(ctx context.Context, r *repo.Repository, run SearchRunRecord, decisions []model.SearchRunRelease, siblings []uuid.UUID) error {
	const op = "SearchHistoryService.Record"
	if !r.InTransaction() {
		return apperrors.Internalf("record search run %s: repository is not in a transaction", run.ID).Op(op).NotRetryable()
	}

	fp := searchFingerprint(run.Outcome, run.Indexers, decisions)

	if err := r.LockWantForSearchRun(ctx, run.Want.ID); err != nil {
		return err
	}
	prev, found, err := r.GetLatestSearchRunForWant(ctx, run.Want.ID)
	if err != nil {
		return err
	}
	var sameAs *uuid.UUID
	if found && string(prev.Fingerprint) == string(fp) {
		holder := prev
		if prev.SameAsRunID != nil {
			if holder, err = r.GetSearchRun(ctx, *prev.SameAsRunID); err != nil {
				return err
			}
		}
		// A holder whose releases retention already deleted can't stand in
		// for this run: store this run's releases afresh.
		if holder.ReleasesPrunedAt == nil {
			sameAs = &holder.ID
		}
	}

	counts := countVerdicts(decisions)
	params := repo.InsertSearchRunParams{
		ID:            run.ID,
		WantID:        run.Want.ID,
		MediaItemID:   run.Want.MediaItemID,
		StartedAt:     run.StartedAt,
		FinishedAt:    run.FinishedAt,
		Query:         run.Query,
		Outcome:       run.Outcome,
		ResultCount:   run.ResultCount,
		RunnerUpCount: counts.runnerUp,
		RejectedCount: counts.rejected,
		ExcludedCount: counts.excluded,
		Fingerprint:   fp,
		SameAsRunID:   sameAs,
	}
	if run.Want.QualityProfileID != uuid.Nil {
		pid := run.Want.QualityProfileID
		params.QualityProfileID = &pid
	}
	if run.OutcomeDetail != "" {
		// A failed grab's cause can quote a release link and its API key.
		detail := indexer.CleanOutcomeError(run.OutcomeDetail)
		params.OutcomeDetail = &detail
	}
	if err := r.InsertSearchRun(ctx, params); err != nil {
		return err
	}

	if sameAs == nil {
		if err := r.InsertSearchRunReleases(ctx, run.ID, decisions); err != nil {
			return err
		}
		if err := s.activity.Record(ctx, r, activity.SearchCompleted{
			RunID:            run.ID,
			WantID:           run.Want.ID,
			MediaItemID:      run.Want.MediaItemID,
			QualityProfileID: params.QualityProfileID,
			SiblingWantIDs:   siblings,
			Outcome:          run.Outcome,
			ResultCount:      run.ResultCount,
			RejectedCount:    counts.rejected,
			ExcludedCount:    counts.excluded,
			RunnerUpCount:    counts.runnerUp,
			Indexers:         countIndexers(run.Indexers),
		}); err != nil {
			return err
		}
	}

	return r.IncrementWantSearchCount(ctx, run.Want.ID, run.StartedAt)
}

// RecordInTx records a run in a transaction of its own.
func (s *SearchHistoryService) RecordInTx(ctx context.Context, run SearchRunRecord, decisions []model.SearchRunRelease, siblings []uuid.UUID) error {
	return s.repo.InTx(ctx, func(r *repo.Repository) error {
		return s.Record(ctx, r, run, decisions, siblings)
	})
}

type verdictCounts struct {
	runnerUp, rejected, excluded int
}

func countVerdicts(decisions []model.SearchRunRelease) verdictCounts {
	var c verdictCounts
	for _, d := range decisions {
		switch d.Verdict {
		case model.SearchVerdictRunnerUp:
			c.runnerUp++
		case model.SearchVerdictRejected:
			c.rejected++
		case model.SearchVerdictExcluded:
			c.excluded++
		}
	}
	return c
}

func countIndexers(outcomes []indexer.IndexerOutcome) activity.SearchIndexerCounts {
	var c activity.SearchIndexerCounts
	for _, o := range outcomes {
		switch o.Status {
		case indexer.OutcomeAnswered:
			c.Answered++
		case indexer.OutcomeEmpty:
			c.Empty++
		case indexer.OutcomeFailed:
			c.Failed++
		case indexer.OutcomeUnavailable:
			c.Unavailable++
		}
	}
	return c
}

// searchFingerprint hashes what makes two runs the same result: the outcome,
// each indexer's status, and each release's verdict and reason. Order doesn't
// matter; both lists are sorted first. Pure.
func searchFingerprint(outcome model.SearchRunOutcome, indexers []indexer.IndexerOutcome, decisions []model.SearchRunRelease) []byte {
	type idxKey struct {
		id     int64
		status string
	}
	idx := make([]idxKey, len(indexers))
	for i, o := range indexers {
		idx[i] = idxKey{o.IndexerID, string(o.Status)}
	}
	sort.Slice(idx, func(i, j int) bool {
		if idx[i].id != idx[j].id {
			return idx[i].id < idx[j].id
		}
		return idx[i].status < idx[j].status
	})

	type relKey struct {
		indexerID                          int64
		guid, verdict, stage, gate, detail string
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	rels := make([]relKey, len(decisions))
	for i, d := range decisions {
		stage := ""
		if d.Stage != nil {
			stage = string(*d.Stage)
		}
		rels[i] = relKey{d.IndexerID, d.GUID, string(d.Verdict), stage, str(d.Gate), str(d.Detail)}
	}
	sort.Slice(rels, func(i, j int) bool {
		a, b := rels[i], rels[j]
		if a.indexerID != b.indexerID {
			return a.indexerID < b.indexerID
		}
		for _, p := range [][2]string{{a.guid, b.guid}, {a.verdict, b.verdict}, {a.stage, b.stage}, {a.gate, b.gate}, {a.detail, b.detail}} {
			if p[0] != p[1] {
				return p[0] < p[1]
			}
		}
		return false
	})

	h := sha256.New()
	// Every string is length-prefixed so adjacent fields can't run together.
	writeStr := func(s string) {
		_ = binary.Write(h, binary.BigEndian, uint32(len(s)))
		h.Write([]byte(s))
	}
	writeInt := func(n int64) { _ = binary.Write(h, binary.BigEndian, n) }

	writeStr(string(outcome))
	writeInt(int64(len(idx)))
	for _, k := range idx {
		writeInt(k.id)
		writeStr(k.status)
	}
	writeInt(int64(len(rels)))
	for _, k := range rels {
		writeInt(k.indexerID)
		writeStr(k.guid)
		writeStr(k.verdict)
		writeStr(k.stage)
		writeStr(k.gate)
		writeStr(k.detail)
	}
	return h.Sum(nil)
}

// History returns a want's search history: its counters, the latest run in
// full, and a page of the runs whose result changed, newest first. A want that
// was never searched has a zero count and no latest run; a missing want is
// NotFound.
func (s *SearchHistoryService) History(ctx context.Context, wantID uuid.UUID, cursor string) (model.SearchHistory, error) {
	const op = "SearchHistoryService.History"

	var cursorAt *time.Time
	var cursorID *uuid.UUID
	if cursor != "" {
		at, id, ok := decodeActivityCursor(cursor)
		if !ok {
			return model.SearchHistory{}, apperrors.Validation("invalid cursor",
				apperrors.Field("query.cursor", "invalid cursor")).Op(op)
		}
		cursorAt, cursorID = &at, &id
	}

	counters, err := s.repo.GetWantSearchCounters(ctx, wantID)
	if err != nil {
		return model.SearchHistory{}, err
	}
	out := model.SearchHistory{
		Summary: model.SearchHistorySummary{
			SearchCount:     counters.SearchCount,
			FirstSearchedAt: counters.FirstSearchedAt,
			LastSearchedAt:  counters.LastSearchedAt,
		},
		Changes: []model.SearchRun{},
	}

	latest, found, err := s.repo.GetLatestSearchRunForWant(ctx, wantID)
	if err != nil {
		return model.SearchHistory{}, err
	}
	if found {
		detail, err := s.runDetail(ctx, latest)
		if err != nil {
			return model.SearchHistory{}, err
		}
		out.Latest = &detail
		outcome := latest.Outcome
		out.Summary.Outcome = &outcome
		since := latest.StartedAt
		if latest.SameAsRunID != nil {
			holder, err := s.repo.GetSearchRun(ctx, *latest.SameAsRunID)
			if err != nil {
				return model.SearchHistory{}, err
			}
			since = holder.StartedAt
		}
		out.Summary.UnchangedSince = &since
	}

	changes, err := s.repo.ListSearchRunHolders(ctx, repo.ListSearchRunHoldersParams{
		WantID:   wantID,
		CursorAt: cursorAt,
		CursorID: cursorID,
		Limit:    searchHistoryChangesLimit + 1,
	})
	if err != nil {
		return model.SearchHistory{}, err
	}
	if len(changes) > searchHistoryChangesLimit {
		changes = changes[:searchHistoryChangesLimit]
		last := changes[len(changes)-1]
		out.NextCursor = encodeActivityCursor(last.StartedAt, last.ID)
	}
	out.Changes = append(out.Changes, changes...)
	return out, nil
}

// Run returns one run in full, with its releases read from the run holding
// them. A missing run is NotFound.
func (s *SearchHistoryService) Run(ctx context.Context, id uuid.UUID) (model.SearchRunDetail, error) {
	run, err := s.repo.GetSearchRun(ctx, id)
	if err != nil {
		return model.SearchRunDetail{}, err
	}
	return s.runDetail(ctx, run)
}

// RunOfWant is Run for a run of the given want. A run of another want is
// NotFound, as a missing one is.
func (s *SearchHistoryService) RunOfWant(ctx context.Context, wantID, id uuid.UUID) (model.SearchRunDetail, error) {
	run, err := s.repo.GetSearchRun(ctx, id)
	if err != nil {
		return model.SearchRunDetail{}, err
	}
	if run.WantID != wantID {
		return model.SearchRunDetail{}, apperrors.NotFoundf("search run %s not found for want %s", id, wantID).Op("SearchHistoryService.RunOfWant")
	}
	return s.runDetail(ctx, run)
}

func (s *SearchHistoryService) runDetail(ctx context.Context, run model.SearchRun) (model.SearchRunDetail, error) {
	indexers, err := s.repo.ListIndexerSearchOutcomesBySearch(ctx, run.ID)
	if err != nil {
		return model.SearchRunDetail{}, err
	}
	holder := run
	if run.SameAsRunID != nil {
		if holder, err = s.repo.GetSearchRun(ctx, *run.SameAsRunID); err != nil {
			return model.SearchRunDetail{}, err
		}
	}
	detail := model.SearchRunDetail{
		Run:               run,
		Indexers:          indexers,
		ReleasesFromRunID: holder.ID,
		ReleasesExpired:   holder.ReleasesPrunedAt != nil,
		Releases: model.SearchRunReleases{
			Picked:   []model.SearchRunRelease{},
			RunnerUp: []model.SearchRunRelease{},
			Rejected: []model.SearchRunRelease{},
			Excluded: []model.SearchRunRelease{},
		},
	}
	if detail.ReleasesExpired {
		return detail, nil
	}
	releases, err := s.repo.ListSearchRunReleases(ctx, holder.ID)
	if err != nil {
		return model.SearchRunDetail{}, err
	}
	for _, rel := range releases {
		switch rel.Verdict {
		case model.SearchVerdictPicked:
			detail.Releases.Picked = append(detail.Releases.Picked, rel)
		case model.SearchVerdictRunnerUp:
			detail.Releases.RunnerUp = append(detail.Releases.RunnerUp, rel)
		case model.SearchVerdictRejected:
			detail.Releases.Rejected = append(detail.Releases.Rejected, rel)
		case model.SearchVerdictExcluded:
			detail.Releases.Excluded = append(detail.Releases.Excluded, rel)
		}
	}
	return detail, nil
}
