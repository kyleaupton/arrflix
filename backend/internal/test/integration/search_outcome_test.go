//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	tmdb "github.com/cyruzin/golang-tmdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kyleaupton/arrflix/internal/indexer"
	acquisitionworker "github.com/kyleaupton/arrflix/internal/jobs/acquisition"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/tmdbtest"
)

// outcomeRow is one indexer_search_outcome row as these tests read it. The
// table has no read path in the app yet, so the tests read it with SQL.
type outcomeRow struct {
	SearchID    uuid.UUID
	Source      string
	WantID      *uuid.UUID
	IndexerID   int64
	IndexerName string
	Status      string
	ResultCount int
	Error       *string
}

func listOutcomes(t *testing.T, ctx context.Context, pool *pgxpool.Pool) []outcomeRow {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT search_id, source, want_id, indexer_id, indexer_name, status, result_count, error
		FROM indexer_search_outcome ORDER BY searched_at, indexer_id`)
	if err != nil {
		t.Fatalf("query outcomes: %v", err)
	}
	defer rows.Close()
	var out []outcomeRow
	for rows.Next() {
		var o outcomeRow
		if err := rows.Scan(&o.SearchID, &o.Source, &o.WantID, &o.IndexerID, &o.IndexerName, &o.Status, &o.ResultCount, &o.Error); err != nil {
			t.Fatalf("scan outcome: %v", err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read outcomes: %v", err)
	}
	return out
}

// twoIndexerSource answers from indexer 7 with results and fails indexer 8.
func twoIndexerSource(results []indexer.SearchResult) stubIndexerSource {
	return stubIndexerSource{
		ResponseFn: func(context.Context, indexer.SearchQuery) (indexer.SearchResponse, error) {
			status := indexer.OutcomeAnswered
			if len(results) == 0 {
				status = indexer.OutcomeEmpty
			}
			return indexer.SearchResponse{
				Results: results,
				Outcomes: []indexer.IndexerOutcome{
					{IndexerID: 7, IndexerName: "answers", Status: status, ResultCount: len(results), Duration: 120 * time.Millisecond},
					{IndexerID: 8, IndexerName: "broken", Status: indexer.OutcomeFailed, Duration: 30 * time.Second, Error: "context deadline exceeded"},
				},
			}, nil
		},
	}
}

// TestReqSearch005_SearchRecordsHowEachIndexerAnswered — REQ-SEARCH-005: a
// search that returns nothing must still be recorded, along with which
// indexers answered. Every search writes one indexer_search_outcome row per
// indexer, sharing one search id, whether it found something, found nothing,
// or no indexer answered at all.
func TestReqSearch005_SearchRecordsHowEachIndexerAnswered(t *testing.T) {
	t.Parallel()

	t.Run("acquisition search with one answering and one failing indexer", func(t *testing.T) {
		t.Parallel()
		pool := dbtest.New(t)
		r := repo.New(pool)
		ctx := context.Background()

		want := seedPendingWant(t, ctx, r)
		want = claimWant(t, ctx, r, want.ID)

		// The answering indexer finds nothing: the search comes back empty and
		// must still be recorded.
		svc := service.NewAcquisitionService(r, logger.New(true), twoIndexerSource(nil), service.NewRoutingService(r, service.NewActivityService(r)), service.NewQualityProfileService(r, service.NewActivityService(r)), service.NewProposalService(r, service.NewQualityProfileService(r, service.NewActivityService(r)), nil, nil, logger.New(true)))
		_, outcome, err := svc.ProcessWant(asWorker(ctx), want)
		if err != nil {
			t.Fatalf("ProcessWant: %v", err)
		}
		if outcome != service.OutcomeNoRelease {
			t.Fatalf("outcome = %v, want no release", outcome)
		}

		rows := listOutcomes(t, ctx, pool)
		if len(rows) != 2 {
			t.Fatalf("outcome rows = %d, want 2: %+v", len(rows), rows)
		}
		if rows[0].SearchID != rows[1].SearchID {
			t.Errorf("rows have different search ids %s and %s", rows[0].SearchID, rows[1].SearchID)
		}
		for _, row := range rows {
			if row.Source != string(model.SearchSourceAcquisition) {
				t.Errorf("indexer %d source = %q, want acquisition", row.IndexerID, row.Source)
			}
			if row.WantID == nil || *row.WantID != want.ID {
				t.Errorf("indexer %d want_id = %v, want %s", row.IndexerID, row.WantID, want.ID)
			}
		}
		if rows[0].IndexerID != 7 || rows[0].IndexerName != "answers" || rows[0].Status != string(indexer.OutcomeEmpty) || rows[0].Error != nil {
			t.Errorf("answering indexer row = %+v, want indexer 7 empty with no error", rows[0])
		}
		if rows[1].IndexerID != 8 || rows[1].Status != string(indexer.OutcomeFailed) || rows[1].Error == nil || *rows[1].Error != "context deadline exceeded" {
			t.Errorf("failing indexer row = %+v, want indexer 8 failed with its message", rows[1])
		}
	})

	t.Run("search where every indexer fails is recorded and retried", func(t *testing.T) {
		t.Parallel()
		pool := dbtest.New(t)
		r := repo.New(pool)
		ctx := context.Background()

		want := seedPendingWant(t, ctx, r)
		source := stubIndexerSource{
			ResponseFn: func(context.Context, indexer.SearchQuery) (indexer.SearchResponse, error) {
				return indexer.SearchResponse{Outcomes: []indexer.IndexerOutcome{
					{IndexerID: 7, IndexerName: "broken", Status: indexer.OutcomeFailed, Error: "invalid status code, 500 >= 300"},
					{IndexerID: 8, IndexerName: "paused", Status: indexer.OutcomeUnavailable},
				}}, errors.New("no indexer answered")
			},
		}
		quality := service.NewQualityProfileService(r, service.NewActivityService(r))
		svc := service.NewAcquisitionService(r, logger.New(true), source, service.NewRoutingService(r, service.NewActivityService(r)), quality, service.NewProposalService(r, quality, nil, nil, logger.New(true)))
		// A long retry backoff keeps the want parked after its first failed
		// search, so the test sees exactly one search.
		cfg := retryTestConfig()
		cfg.MaxRetryBackoff = time.Hour
		w := acquisitionworker.NewWithConfig(r, svc, service.NewSchedulerService(r, logger.New(true)), logger.New(true), nil, nil, cfg)

		workerCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		go w.Run(asWorker(workerCtx))

		deadline := time.Now().Add(10 * time.Second)
		var got model.Want
		for {
			var err error
			got, err = r.GetWant(ctx, want.ID)
			if err != nil {
				t.Fatalf("get want: %v", err)
			}
			if got.AttemptCount >= 1 && got.Status != string(model.WantSearching) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("want not rescheduled within deadline (status %q, attempts %d)", got.Status, got.AttemptCount)
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()

		if got.Status != string(model.WantPending) {
			t.Errorf("want status = %q, want pending (scheduled for retry)", got.Status)
		}
		if !got.NextRunAt.After(time.Now()) {
			t.Errorf("next_run_at = %v, want a future retry", got.NextRunAt)
		}
		if got.LastError == nil {
			t.Error("last_error is empty, want the search failure")
		}

		rows := listOutcomes(t, ctx, pool)
		if len(rows) != 2 {
			t.Fatalf("outcome rows = %d, want 2: %+v", len(rows), rows)
		}
		if rows[0].SearchID != rows[1].SearchID {
			t.Errorf("rows have different search ids %s and %s", rows[0].SearchID, rows[1].SearchID)
		}
		if rows[0].Status != string(indexer.OutcomeFailed) || rows[1].Status != string(indexer.OutcomeUnavailable) {
			t.Errorf("statuses = %q, %q, want failed, unavailable", rows[0].Status, rows[1].Status)
		}
		for _, row := range rows {
			if row.WantID == nil || *row.WantID != want.ID {
				t.Errorf("indexer %d want_id = %v, want %s", row.IndexerID, row.WantID, want.ID)
			}
		}
	})

	t.Run("interactive candidate search is recorded with no want", func(t *testing.T) {
		t.Parallel()
		pool := dbtest.New(t)
		r := repo.New(pool)
		ctx := context.Background()

		tmdbSrv, tmdbClient := tmdbtest.New(t)
		tmdbSrv.OnMovieDetails(603, tmdb.MovieDetails{ID: 603, Title: "The Matrix", ReleaseDate: "1999-03-31"})

		log := logger.New(true)
		tmdbSvc := service.NewTmdbServiceWithClient(r, log, tmdbClient)
		media := service.NewMediaService(r, log, tmdbSvc, service.NewSettingsService(r, service.NewActivityService(r)))
		routingSvc := service.NewRoutingService(r, service.NewActivityService(r))
		svc := service.NewDownloadCandidatesService(r, log, twoIndexerSource([]indexer.SearchResult{cannedResult()}), media, routingSvc)

		candidates, err := svc.SearchDownloadCandidates(ctx, 603)
		if err != nil {
			t.Fatalf("SearchDownloadCandidates: %v", err)
		}
		if len(candidates) != 1 {
			t.Errorf("candidates = %d, want 1 (the answering indexer's result)", len(candidates))
		}

		rows := listOutcomes(t, ctx, pool)
		if len(rows) != 2 {
			t.Fatalf("outcome rows = %d, want 2: %+v", len(rows), rows)
		}
		if rows[0].SearchID != rows[1].SearchID {
			t.Errorf("rows have different search ids %s and %s", rows[0].SearchID, rows[1].SearchID)
		}
		for _, row := range rows {
			if row.Source != string(model.SearchSourceInteractive) {
				t.Errorf("indexer %d source = %q, want interactive", row.IndexerID, row.Source)
			}
			if row.WantID != nil {
				t.Errorf("indexer %d want_id = %s, want none", row.IndexerID, *row.WantID)
			}
		}
		if rows[0].Status != string(indexer.OutcomeAnswered) || rows[0].ResultCount != 1 {
			t.Errorf("answering indexer row = %+v, want answered with 1 result", rows[0])
		}
		if rows[1].Status != string(indexer.OutcomeFailed) {
			t.Errorf("failing indexer row status = %q, want failed", rows[1].Status)
		}
	})
}
