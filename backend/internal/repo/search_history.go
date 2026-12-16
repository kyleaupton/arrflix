package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	dbgen "github.com/kyleaupton/arrflix/internal/db/sqlc"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

func toModelSearchRun(row dbgen.SearchRun) (model.SearchRun, error) {
	run := model.SearchRun{
		ID:               uuidFromPgtype(row.ID),
		WantID:           uuidFromPgtype(row.WantID),
		MediaItemID:      uuidFromPgtype(row.MediaItemID),
		QualityProfileID: uuidPtrFromPgtype(row.QualityProfileID),
		StartedAt:        row.StartedAt,
		FinishedAt:       row.FinishedAt,
		Outcome:          model.SearchRunOutcome(row.Outcome),
		OutcomeDetail:    row.OutcomeDetail,
		ResultCount:      int(row.ResultCount),
		RunnerUpCount:    int(row.RunnerUpCount),
		RejectedCount:    int(row.RejectedCount),
		ExcludedCount:    int(row.ExcludedCount),
		SameAsRunID:      uuidPtrFromPgtype(row.SameAsRunID),
		ReleasesPrunedAt: timePtrFromPgTimestamptz(row.ReleasesPrunedAt),
		Fingerprint:      row.Fingerprint,
	}
	if err := json.Unmarshal(row.Query, &run.Query); err != nil {
		return model.SearchRun{}, apperrors.Internalf("decode query of search run %s: %v", run.ID, err)
	}
	return run, nil
}

func toModelSearchRuns(rows []dbgen.SearchRun) ([]model.SearchRun, error) {
	out := make([]model.SearchRun, len(rows))
	for i, row := range rows {
		run, err := toModelSearchRun(row)
		if err != nil {
			return nil, err
		}
		out[i] = run
	}
	return out, nil
}

// LockWantForSearchRun locks the want row for the rest of the transaction, so
// concurrent runs of one want record one after the other.
func (r *Repository) LockWantForSearchRun(ctx context.Context, wantID uuid.UUID) error {
	_, err := r.Q.LockWantForSearchRun(ctx, pgtypeFromUUID(wantID))
	return apperrors.FromPg(err, "want %s not found", wantID)
}

// GetLatestSearchRunForWant returns the want's most recent run. found is false
// when the want has never been searched.
func (r *Repository) GetLatestSearchRunForWant(ctx context.Context, wantID uuid.UUID) (model.SearchRun, bool, error) {
	row, err := r.Q.GetLatestSearchRunForWant(ctx, pgtypeFromUUID(wantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.SearchRun{}, false, nil
	}
	if err != nil {
		return model.SearchRun{}, false, apperrors.FromPg(err, "latest search run of want %s", wantID)
	}
	run, err := toModelSearchRun(row)
	return run, err == nil, err
}

// GetSearchRun returns one run. A missing run is NotFound.
func (r *Repository) GetSearchRun(ctx context.Context, id uuid.UUID) (model.SearchRun, error) {
	row, err := r.Q.GetSearchRun(ctx, pgtypeFromUUID(id))
	if err != nil {
		return model.SearchRun{}, apperrors.FromPg(err, "search run %s not found", id)
	}
	return toModelSearchRun(row)
}

// InsertSearchRunParams is the domain-shaped input for InsertSearchRun.
// Mirrors model.SearchRun without ReleasesPrunedAt, which only retention sets.
type InsertSearchRunParams struct {
	ID               uuid.UUID
	WantID           uuid.UUID
	MediaItemID      uuid.UUID
	QualityProfileID *uuid.UUID
	StartedAt        time.Time
	FinishedAt       time.Time
	Query            model.SearchRunQuery
	Outcome          model.SearchRunOutcome
	OutcomeDetail    *string
	ResultCount      int
	RunnerUpCount    int
	RejectedCount    int
	ExcludedCount    int
	Fingerprint      []byte
	SameAsRunID      *uuid.UUID
}

// InsertSearchRun stores a run.
func (r *Repository) InsertSearchRun(ctx context.Context, run InsertSearchRunParams) error {
	query, err := json.Marshal(run.Query)
	if err != nil {
		return apperrors.Internalf("encode query of search run %s: %v", run.ID, err)
	}
	return apperrors.FromPg(r.Q.InsertSearchRun(ctx, dbgen.InsertSearchRunParams{
		ID:               pgtypeFromUUID(run.ID),
		WantID:           pgtypeFromUUID(run.WantID),
		MediaItemID:      pgtypeFromUUID(run.MediaItemID),
		QualityProfileID: pgtypeFromUUIDPtr(run.QualityProfileID),
		StartedAt:        run.StartedAt,
		FinishedAt:       run.FinishedAt,
		Query:            query,
		Outcome:          string(run.Outcome),
		OutcomeDetail:    run.OutcomeDetail,
		ResultCount:      int32(run.ResultCount),
		RunnerUpCount:    int32(run.RunnerUpCount),
		RejectedCount:    int32(run.RejectedCount),
		ExcludedCount:    int32(run.ExcludedCount),
		Fingerprint:      run.Fingerprint,
		SameAsRunID:      pgtypeFromUUIDPtr(run.SameAsRunID),
	}), "record search run %s", run.ID)
}

// searchRunReleaseRow is one release as InsertSearchRunReleases reads it from
// JSON: keys are column names.
type searchRunReleaseRow struct {
	IndexerID   int64                     `json:"indexer_id"`
	IndexerName string                    `json:"indexer_name"`
	GUID        string                    `json:"guid"`
	Title       string                    `json:"title"`
	Size        int64                     `json:"size"`
	Protocol    string                    `json:"protocol"`
	Grouping    string                    `json:"grouping"`
	Parsed      model.SearchReleaseParsed `json:"parsed"`
	Verdict     string                    `json:"verdict"`
	Stage       *string                   `json:"stage"`
	Gate        *string                   `json:"gate"`
	Detail      *string                   `json:"detail"`
	Score       *int                      `json:"score"`
}

// InsertSearchRunReleases stores a run's releases in one statement. No
// releases is a no-op.
func (r *Repository) InsertSearchRunReleases(ctx context.Context, runID uuid.UUID, releases []model.SearchRunRelease) error {
	if len(releases) == 0 {
		return nil
	}
	rows := make([]searchRunReleaseRow, len(releases))
	for i, rel := range releases {
		row := searchRunReleaseRow{
			IndexerID:   rel.IndexerID,
			IndexerName: rel.IndexerName,
			GUID:        rel.GUID,
			Title:       rel.Title,
			Size:        rel.Size,
			Protocol:    rel.Protocol,
			Grouping:    rel.Grouping,
			Parsed:      rel.Parsed,
			Verdict:     string(rel.Verdict),
			Gate:        rel.Gate,
			Detail:      rel.Detail,
			Score:       rel.Score,
		}
		if rel.Stage != nil {
			stage := string(*rel.Stage)
			row.Stage = &stage
		}
		rows[i] = row
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return apperrors.Internalf("encode releases of search run %s: %v", runID, err)
	}
	return apperrors.FromPg(r.Q.InsertSearchRunReleases(ctx, dbgen.InsertSearchRunReleasesParams{
		RunID:    pgtypeFromUUID(runID),
		Releases: raw,
	}), "record releases of search run %s", runID)
}

// ListSearchRunReleases returns the releases stored on a run: the pick first,
// then runners-up, rejects and exclusions.
func (r *Repository) ListSearchRunReleases(ctx context.Context, runID uuid.UUID) ([]model.SearchRunRelease, error) {
	rows, err := r.Q.ListSearchRunReleases(ctx, pgtypeFromUUID(runID))
	if err != nil {
		return nil, apperrors.FromPg(err, "list releases of search run %s", runID)
	}
	out := make([]model.SearchRunRelease, len(rows))
	for i, row := range rows {
		rel := model.SearchRunRelease{
			IndexerID:   row.IndexerID,
			IndexerName: row.IndexerName,
			GUID:        row.Guid,
			Title:       row.Title,
			Size:        row.Size,
			Protocol:    row.Protocol,
			Grouping:    row.Grouping,
			Verdict:     model.SearchReleaseVerdict(row.Verdict),
			Gate:        row.Gate,
			Detail:      row.Detail,
		}
		if row.Stage != nil {
			stage := model.SearchReleaseStage(*row.Stage)
			rel.Stage = &stage
		}
		if row.Score != nil {
			score := int(*row.Score)
			rel.Score = &score
		}
		if err := json.Unmarshal(row.Parsed, &rel.Parsed); err != nil {
			return nil, apperrors.Internalf("decode parsed release of search run %s: %v", runID, err)
		}
		out[i] = rel
	}
	return out, nil
}

// ListSearchRunHoldersParams pages a want's runs that hold their own release
// rows. A nil cursor starts at the newest.
type ListSearchRunHoldersParams struct {
	WantID   uuid.UUID
	CursorAt *time.Time
	CursorID *uuid.UUID
	Limit    int
}

// ListSearchRunHolders returns a want's runs that hold release rows of their
// own, newest first.
func (r *Repository) ListSearchRunHolders(ctx context.Context, p ListSearchRunHoldersParams) ([]model.SearchRun, error) {
	rows, err := r.Q.ListSearchRunHolders(ctx, dbgen.ListSearchRunHoldersParams{
		WantID:   pgtypeFromUUID(p.WantID),
		CursorAt: pgTimestamptzFromTimePtr(p.CursorAt),
		CursorID: pgtypeFromUUIDPtr(p.CursorID),
		RowLimit: int32(p.Limit),
	})
	if err != nil {
		return nil, apperrors.FromPg(err, "list search runs of want %s", p.WantID)
	}
	return toModelSearchRuns(rows)
}

// ListIndexerSearchOutcomesBySearch returns how each indexer answered one
// search, by indexer id.
func (r *Repository) ListIndexerSearchOutcomesBySearch(ctx context.Context, searchID uuid.UUID) ([]model.IndexerSearchOutcome, error) {
	rows, err := r.Q.ListIndexerSearchOutcomesBySearch(ctx, pgtypeFromUUID(searchID))
	if err != nil {
		return nil, apperrors.FromPg(err, "list indexer outcomes of search %s", searchID)
	}
	out := make([]model.IndexerSearchOutcome, len(rows))
	for i, row := range rows {
		out[i] = model.IndexerSearchOutcome{
			IndexerID:   row.IndexerID,
			IndexerName: row.IndexerName,
			Status:      row.Status,
			ResultCount: int(row.ResultCount),
			DurationMs:  int(row.DurationMs),
			Error:       row.Error,
		}
	}
	return out, nil
}

// IncrementWantSearchCount counts one more search of the want, searched at at.
func (r *Repository) IncrementWantSearchCount(ctx context.Context, wantID uuid.UUID, at time.Time) error {
	return apperrors.FromPg(r.Q.IncrementWantSearchCount(ctx, dbgen.IncrementWantSearchCountParams{
		SearchedAt: at,
		ID:         pgtypeFromUUID(wantID),
	}), "count search of want %s", wantID)
}

// GetWantSearchCounters returns the want's cumulative search counters. A
// missing want is NotFound.
func (r *Repository) GetWantSearchCounters(ctx context.Context, wantID uuid.UUID) (model.WantSearchCounters, error) {
	row, err := r.Q.GetWantSearchCounters(ctx, pgtypeFromUUID(wantID))
	if err != nil {
		return model.WantSearchCounters{}, apperrors.FromPg(err, "want %s not found", wantID)
	}
	return model.WantSearchCounters{
		SearchCount:     int(row.SearchCount),
		FirstSearchedAt: timePtrFromPgTimestamptz(row.FirstSearchedAt),
		LastSearchedAt:  timePtrFromPgTimestamptz(row.LastSearchedAt),
	}, nil
}

// PruneSearchRunReleases deletes the release rows retention no longer keeps
// and marks their runs pruned: a superseded run's once the run superseding it
// started before supersededBefore, a grab's once it started before
// grabbedBefore. The rows an unfulfilled want's latest run reads are kept.
// It returns the number of release rows deleted.
func (r *Repository) PruneSearchRunReleases(ctx context.Context, supersededBefore, grabbedBefore time.Time) (int64, error) {
	n, err := r.Q.PruneSearchRunReleases(ctx, dbgen.PruneSearchRunReleasesParams{
		GrabbedBefore:    grabbedBefore,
		SupersededBefore: supersededBefore,
	})
	return n, apperrors.FromPg(err, "prune search run releases")
}

// PruneSearchRuns deletes runs that started before before, except an
// unfulfilled want's latest run and the run holding its releases. Runs that
// read their releases from a deleted run are first marked pruned. Call it in a
// transaction. It returns the number of runs deleted.
func (r *Repository) PruneSearchRuns(ctx context.Context, before time.Time) (int64, error) {
	if err := r.Q.MarkSearchRunsOrphanedByPrune(ctx, before); err != nil {
		return 0, apperrors.FromPg(err, "mark search runs orphaned by prune")
	}
	n, err := r.Q.PruneSearchRuns(ctx, before)
	return n, apperrors.FromPg(err, "prune search runs")
}

// PruneIndexerSearchOutcomes deletes indexer outcomes searched before before.
func (r *Repository) PruneIndexerSearchOutcomes(ctx context.Context, before time.Time) (int64, error) {
	n, err := r.Q.PruneIndexerSearchOutcomes(ctx, before)
	return n, apperrors.FromPg(err, "prune indexer search outcomes")
}

// PruneActivityEvents deletes events of the given kinds that occurred before
// before, with their subjects.
func (r *Repository) PruneActivityEvents(ctx context.Context, kinds []string, before time.Time) (int64, error) {
	if len(kinds) == 0 {
		return 0, nil
	}
	n, err := r.Q.PruneActivityEvents(ctx, dbgen.PruneActivityEventsParams{
		Kinds:  kinds,
		Before: before,
	})
	return n, apperrors.FromPg(err, "prune activity events")
}
