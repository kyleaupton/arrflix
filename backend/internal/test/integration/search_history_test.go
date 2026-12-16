//go:build integration

package integration

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/indexer"
	acquisitionworker "github.com/kyleaupton/arrflix/internal/jobs/acquisition"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// historySource is an indexer source whose answer a test swaps between
// searches.
type historySource struct {
	mu   sync.Mutex
	resp indexer.SearchResponse
	err  error
}

func (s *historySource) set(resp indexer.SearchResponse, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resp, s.err = resp, err
}

// answer makes one indexer (7) answer with results, or answer empty.
func (s *historySource) answer(results ...indexer.SearchResult) {
	status := indexer.OutcomeAnswered
	if len(results) == 0 {
		status = indexer.OutcomeEmpty
	}
	s.set(indexer.SearchResponse{
		Results:  results,
		Outcomes: []indexer.IndexerOutcome{{IndexerID: 7, IndexerName: "test-indexer", Status: status, ResultCount: len(results)}},
	}, nil)
}

func (s *historySource) Search(context.Context, indexer.SearchQuery) (indexer.SearchResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resp, s.err
}

func (s *historySource) ListIndexers(context.Context) ([]indexer.IndexerInfo, error) { return nil, nil }
func (s *historySource) Test(context.Context) error                                  { return nil }

// historyEnv is a test app with one seeded movie want and an acquisition
// service over a swappable indexer source.
type historyEnv struct {
	app    *testapp.App
	ctx    context.Context
	want   model.Want
	source *historySource
	svc    *service.AcquisitionService
}

func newHistoryEnv(t *testing.T) *historyEnv {
	t.Helper()
	app := testapp.New(t, dbtest.New(t))
	ctx := context.Background()
	want := seedPendingWant(t, ctx, app.Repo)
	source := &historySource{}
	source.answer()
	act := service.NewActivityService(app.Repo)
	quality := service.NewQualityProfileService(app.Repo, act)
	svc := service.NewAcquisitionService(app.Repo, logger.New(true), source, service.NewRoutingService(app.Repo, act), quality,
		service.NewProposalService(app.Repo, quality, nil, nil, logger.New(true)))
	return &historyEnv{app: app, ctx: ctx, want: want, source: source, svc: svc}
}

// search runs one automatic search of the want and returns ProcessWant's
// outcome and error.
func (e *historyEnv) search(t *testing.T) (service.ProcessOutcome, error) {
	t.Helper()
	cur, err := e.app.Repo.GetWant(e.ctx, e.want.ID)
	if err != nil {
		t.Fatalf("get want: %v", err)
	}
	_, outcome, err := e.svc.ProcessWant(asWorker(e.ctx), cur)
	return outcome, err
}

// mustSearch runs a search that must not error.
func (e *historyEnv) mustSearch(t *testing.T) service.ProcessOutcome {
	t.Helper()
	outcome, err := e.search(t)
	if err != nil {
		t.Fatalf("ProcessWant: %v", err)
	}
	return outcome
}

func (e *historyEnv) history(t *testing.T) model.SearchHistory {
	t.Helper()
	var out model.SearchHistory
	e.app.GET(t, "/api/v1/wants/"+e.want.ID.String()+"/search-history", &out, http.StatusOK)
	return out
}

func (e *historyEnv) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.app.Pool.QueryRow(e.ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

// searchEvents counts the search.completed events recorded.
func (e *historyEnv) searchEvents(t *testing.T) int {
	return e.count(t, `SELECT count(*) FROM activity_event WHERE kind = 'search.completed'`)
}

// historyRelease is a search result from indexer 7.
func historyRelease(guid, title string, seeders int) indexer.SearchResult {
	return indexer.SearchResult{
		IndexerID:   7,
		IndexerName: "test-indexer",
		GUID:        guid,
		Title:       title,
		DownloadURL: "http://localhost/" + guid + ".torrent",
		Protocol:    "torrent",
		Size:        10 << 30,
		Seeders:     &seeders,
		Categories:  []string{"Movies"},
	}
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func findRelease(t *testing.T, rels []model.SearchRunRelease, guid string) model.SearchRunRelease {
	t.Helper()
	for _, r := range rels {
		if r.GUID == guid {
			return r
		}
	}
	t.Fatalf("release %q not in %+v", guid, rels)
	return model.SearchRunRelease{}
}

// TestReqSearch004_SearchHistoryShowsWhatWasConsideredAndWhy — REQ-SEARCH-004:
// for any unfulfilled want, the system must be able to show what was
// considered and why each candidate was rejected. One search offers a winner,
// a runner-up, a release the profile rejects, one that fails relevance and one
// excluded for the want; search-history-get and search-runs-get show each
// with its verdict, the stage that decided it, the gate and detail, and what
// the checks parsed from it.
func TestReqSearch004_SearchHistoryShowsWhatWasConsideredAndWhy(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)

	if err := e.app.Repo.AddWantReleaseExclusion(e.ctx, repo.AddWantReleaseExclusionParams{
		WantID: e.want.ID, IndexerID: 7, GUID: "excluded", Reason: model.ExclusionDownloadFailed,
	}); err != nil {
		t.Fatalf("add exclusion: %v", err)
	}
	e.source.answer(
		historyRelease("winner", "The Matrix 1999 1080p BluRay x264-WIN", 50),
		historyRelease("runner", "The Matrix 1999 1080p BluRay x264-RUN", 5),
		historyRelease("low", "The Matrix 1999 720p BluRay x264-LOW", 50),
		historyRelease("other", "The Matrix Reloaded 2003 1080p BluRay x264-REL", 50),
		historyRelease("excluded", "The Matrix 1999 1080p BluRay x264-OLD", 99),
	)
	claimWant(t, e.ctx, e.app.Repo, e.want.ID)
	if got := e.mustSearch(t); got != service.OutcomeGrabbed {
		t.Fatalf("outcome = %v, want grabbed", got)
	}

	h := e.history(t)
	if h.Latest == nil {
		t.Fatal("latest run missing")
	}
	run := h.Latest.Run
	if run.Outcome != model.SearchOutcomeGrabbed || run.ResultCount != 5 || run.RunnerUpCount != 1 ||
		run.RejectedCount != 2 || run.ExcludedCount != 1 {
		t.Errorf("run = %+v, want grabbed with 5 results, 1 runner-up, 2 rejected, 1 excluded", run)
	}
	if run.Query.Text != "The Matrix 1999" || run.Query.Type != "movie" {
		t.Errorf("query = %+v, want The Matrix 1999 (movie)", run.Query)
	}
	if len(h.Latest.Indexers) != 1 || h.Latest.Indexers[0].Status != "answered" {
		t.Errorf("indexers = %+v, want indexer 7 answered", h.Latest.Indexers)
	}

	rels := h.Latest.Releases
	if len(rels.Picked) != 1 || len(rels.RunnerUp) != 1 || len(rels.Rejected) != 2 || len(rels.Excluded) != 1 {
		t.Fatalf("releases = %+v, want 1 grabbed, 1 runner-up, 2 rejected, 1 excluded", rels)
	}

	win := rels.Picked[0]
	if win.GUID != "winner" || win.Stage != nil || win.Score == nil || win.Grouping != "single" {
		t.Errorf("grabbed = %+v, want the winner, scored, with no stage", win)
	}
	if win.Parsed.Resolution != "1080p" || win.Parsed.Source != "BluRay" || win.Parsed.ReleaseGroup != "WIN" ||
		!strings.HasPrefix(win.Parsed.Bin, "BluRay/1080p") {
		t.Errorf("grabbed parsed = %+v, want 1080p BluRay from WIN in the BluRay/1080p bin", win.Parsed)
	}
	if ru := rels.RunnerUp[0]; ru.GUID != "runner" || ru.Stage != nil || ru.Score == nil || ru.Verdict != model.SearchVerdictRunnerUp {
		t.Errorf("runner-up = %+v, want the runner, scored, with no stage", ru)
	}

	low := findRelease(t, rels.Rejected, "low")
	if low.Stage == nil || *low.Stage != model.SearchStageQuality || str(low.Gate) != "bin" || str(low.Detail) == "" {
		t.Errorf("quality reject = %+v, want stage quality, gate bin, with a detail", low)
	}
	if low.Parsed.Resolution != "720p" || low.Parsed.ReleaseGroup != "LOW" {
		t.Errorf("quality reject parsed = %+v, want 720p from LOW", low.Parsed)
	}

	other := findRelease(t, rels.Rejected, "other")
	if other.Stage == nil || *other.Stage != model.SearchStageRelevance || str(other.Gate) != "relevance" ||
		!strings.Contains(str(other.Detail), "does not match") {
		t.Errorf("relevance reject = %+v, want stage relevance with why it doesn't match", other)
	}
	if other.Parsed.Resolution != "1080p" {
		t.Errorf("relevance reject parsed = %+v, want 1080p", other.Parsed)
	}

	ex := rels.Excluded[0]
	if ex.GUID != "excluded" || ex.Stage == nil || *ex.Stage != model.SearchStageExclusion || str(ex.Detail) == "" {
		t.Errorf("excluded = %+v, want stage exclusion with a detail", ex)
	}

	// The run on its own reads the same.
	var one model.SearchRunDetail
	e.app.GET(t, "/api/v1/search-runs/"+run.ID.String(), &one, http.StatusOK)
	if one.Run.ID != run.ID || len(one.Releases.Rejected) != 2 || len(one.Releases.Picked) != 1 || len(one.Indexers) != 1 {
		t.Errorf("search-runs-get = %+v, want the same run with its releases and indexers", one)
	}

	if n := e.searchEvents(t); n != 1 {
		t.Errorf("search.completed events = %d, want 1", n)
	}
	var evidence string
	if err := e.app.Pool.QueryRow(e.ctx,
		`SELECT evidence_id FROM activity_event WHERE kind = 'search.completed'`).Scan(&evidence); err != nil {
		t.Fatalf("read event: %v", err)
	}
	if evidence != run.ID.String() {
		t.Errorf("event evidence = %s, want the run %s", evidence, run.ID)
	}
}

// TestReqSearch005_EmptyAndFailedSearchesAreRecorded — REQ-SEARCH-005: a
// search that returns nothing must still be recorded, along with which
// indexers answered. Each way a search can end without a grab is a run with
// its outcome and its indexers.
func TestReqSearch005_EmptyAndFailedSearchesAreRecorded(t *testing.T) {
	t.Parallel()

	t.Run("nothing found", func(t *testing.T) {
		t.Parallel()
		e := newHistoryEnv(t)
		e.source.set(indexer.SearchResponse{Outcomes: []indexer.IndexerOutcome{
			{IndexerID: 7, IndexerName: "answers", Status: indexer.OutcomeEmpty},
			{IndexerID: 8, IndexerName: "broken", Status: indexer.OutcomeFailed, Error: "timeout"},
		}}, nil)
		if got := e.mustSearch(t); got != service.OutcomeNoRelease {
			t.Fatalf("outcome = %v, want no release", got)
		}

		h := e.history(t)
		if h.Latest == nil || h.Latest.Run.Outcome != model.SearchOutcomeNothingFound || h.Latest.Run.ResultCount != 0 {
			t.Fatalf("latest = %+v, want a nothing_found run", h.Latest)
		}
		idx := h.Latest.Indexers
		if len(idx) != 2 || idx[0].IndexerID != 7 || idx[0].Status != "empty" || idx[1].Status != "failed" || str(idx[1].Error) != "timeout" {
			t.Errorf("indexers = %+v, want 7 empty and 8 failed", idx)
		}
		if h.Summary.Outcome == nil || *h.Summary.Outcome != model.SearchOutcomeNothingFound {
			t.Errorf("summary outcome = %v, want nothing_found", h.Summary.Outcome)
		}
	})

	t.Run("every indexer fails and the want is retried", func(t *testing.T) {
		t.Parallel()
		e := newHistoryEnv(t)
		e.source.set(indexer.SearchResponse{Outcomes: []indexer.IndexerOutcome{
			{IndexerID: 7, IndexerName: "broken", Status: indexer.OutcomeFailed, Error: "500"},
			{IndexerID: 8, IndexerName: "paused", Status: indexer.OutcomeUnavailable},
		}}, errors.New("no indexer answered"))

		cfg := retryTestConfig()
		cfg.MaxRetryBackoff = time.Hour
		w := acquisitionworker.NewWithConfig(e.app.Repo, e.svc, service.NewSchedulerService(e.app.Repo, logger.New(true)), logger.New(true), nil, nil, cfg)
		workerCtx, cancel := context.WithCancel(e.ctx)
		defer cancel()
		go w.Run(asWorker(workerCtx))

		deadline := time.Now().Add(10 * time.Second)
		var got model.Want
		for {
			var err error
			if got, err = e.app.Repo.GetWant(e.ctx, e.want.ID); err != nil {
				t.Fatalf("get want: %v", err)
			}
			if got.AttemptCount >= 1 && got.Status != string(model.WantSearching) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("want not rescheduled (status %q)", got.Status)
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()

		if got.Status != string(model.WantPending) || !got.NextRunAt.After(time.Now()) {
			t.Errorf("want = %s next %v, want pending with a future retry", got.Status, got.NextRunAt)
		}
		h := e.history(t)
		if h.Latest == nil || h.Latest.Run.Outcome != model.SearchOutcomeIndexersUnavailable {
			t.Fatalf("latest = %+v, want an indexers_unavailable run", h.Latest)
		}
		if idx := h.Latest.Indexers; len(idx) != 2 || idx[0].Status != "failed" || idx[1].Status != "unavailable" {
			t.Errorf("indexers = %+v, want failed and unavailable", idx)
		}
	})

	t.Run("a pick that can't be sent is grab_failed", func(t *testing.T) {
		t.Parallel()
		e := newHistoryEnv(t)
		var libs []model.Library
		e.app.GET(t, "/api/v1/libraries", &libs, http.StatusOK)
		for _, lib := range libs {
			e.app.DELETE(t, "/api/v1/libraries/"+lib.ID.String(), http.StatusNoContent)
		}
		e.source.answer(historyRelease("good", "The Matrix 1999 1080p BluRay x264-GRP", 10))
		claimWant(t, e.ctx, e.app.Repo, e.want.ID)
		if _, err := e.search(t); err == nil {
			t.Fatal("ProcessWant succeeded with no library to route to")
		}

		h := e.history(t)
		if h.Latest == nil || h.Latest.Run.Outcome != model.SearchOutcomeGrabFailed {
			t.Fatalf("latest = %+v, want a grab_failed run", h.Latest)
		}
		if str(h.Latest.Run.OutcomeDetail) == "" {
			t.Error("grab_failed run has no detail")
		}
		if len(h.Latest.Releases.Picked) != 1 || h.Latest.Releases.Picked[0].GUID != "good" {
			t.Errorf("releases = %+v, want the pick", h.Latest.Releases)
		}
	})
}

// TestReqSearch006_SearchCountReflectsEveryCycle — REQ-SEARCH-006: any
// progress figure shown to a user must reflect real cumulative effort. The
// acquisition worker searches a want three times without finding anything
// acceptable; attempt_count resets on each reached indexer, while the want's
// search count climbs with every search and its first and last search times
// are set.
func TestReqSearch006_SearchCountReflectsEveryCycle(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)
	e.source.answer(historyRelease("cam", "The Matrix 1999 CAM x264", 10))

	w := acquisitionworker.NewWithConfig(e.app.Repo, e.svc, service.NewSchedulerService(e.app.Repo, logger.New(true)), logger.New(true), nil, nil, retryTestConfig())
	workerCtx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	go w.Run(asWorker(workerCtx))

	const cycles = 3
	for cycle := 1; cycle <= cycles; cycle++ {
		deadline := time.Now().Add(10 * time.Second)
		for {
			got, err := e.app.Repo.GetWant(e.ctx, e.want.ID)
			if err != nil {
				t.Fatalf("get want: %v", err)
			}
			h := e.history(t)
			if h.Summary.SearchCount >= cycle && got.Status != string(model.WantSearching) {
				if h.Summary.SearchCount != cycle {
					t.Fatalf("cycle %d: search count = %d", cycle, h.Summary.SearchCount)
				}
				if got.AttemptCount != 0 {
					t.Errorf("cycle %d: attempt_count = %d, want 0 (reset by each recheck)", cycle, got.AttemptCount)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("cycle %d: search not handled (count %d, status %q)", cycle, h.Summary.SearchCount, got.Status)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if cycle < cycles {
			if _, err := e.app.Repo.RetryTrackingWants(e.ctx, e.want.TrackingID); err != nil {
				t.Fatalf("retry tracking wants: %v", err)
			}
		}
	}
	cancel()

	s := e.history(t).Summary
	if s.SearchCount != cycles {
		t.Errorf("search count = %d, want %d", s.SearchCount, cycles)
	}
	if s.FirstSearchedAt == nil || s.LastSearchedAt == nil || !s.LastSearchedAt.After(*s.FirstSearchedAt) {
		t.Errorf("first/last searched = %v/%v, want both set, last after first", s.FirstSearchedAt, s.LastSearchedAt)
	}
}

// TestSearchHistory_RepeatsCollapse proves a search that finds what the
// previous one found is counted, not stored again: it gets its own run row,
// no release rows and no event, and reads its releases from the run that has
// them.
func TestSearchHistory_RepeatsCollapse(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)
	cam := historyRelease("cam", "The Matrix 1999 CAM x264", 10)
	low := historyRelease("low", "The Matrix 1999 720p BluRay x264", 10)

	e.source.answer(cam, low)
	e.mustSearch(t)
	e.mustSearch(t)

	if n := e.count(t, `SELECT count(*) FROM search_run`); n != 2 {
		t.Errorf("runs = %d, want 2", n)
	}
	if n := e.count(t, `SELECT count(*) FROM search_run_release`); n != 2 {
		t.Errorf("release rows = %d, want 2 (one set)", n)
	}
	if n := e.searchEvents(t); n != 1 {
		t.Errorf("search.completed events = %d, want 1", n)
	}
	h := e.history(t)
	first := h.Changes[len(h.Changes)-1]
	if h.Latest.Run.SameAsRunID == nil || *h.Latest.Run.SameAsRunID != first.ID || h.Latest.ReleasesFromRunID != first.ID {
		t.Errorf("latest = %+v, want it to read from the first run %s", h.Latest.Run, first.ID)
	}
	if len(h.Latest.Releases.Rejected) != 2 {
		t.Errorf("latest releases = %+v, want the first run's 2 rejects", h.Latest.Releases)
	}
	if h.Summary.UnchangedSince == nil || !h.Summary.UnchangedSince.Equal(first.StartedAt) {
		t.Errorf("unchangedSince = %v, want the first run's start %v", h.Summary.UnchangedSince, first.StartedAt)
	}

	// A new release is a new result.
	e.source.answer(cam, low, historyRelease("ts", "The Matrix 1999 TS x264", 10))
	e.mustSearch(t)
	if n := e.count(t, `SELECT count(*) FROM search_run_release`); n != 5 {
		t.Errorf("release rows = %d, want 5", n)
	}
	if n := e.searchEvents(t); n != 2 {
		t.Errorf("search.completed events = %d, want 2", n)
	}
	// And a repeat of it reads from it.
	e.mustSearch(t)

	h = e.history(t)
	if h.Summary.SearchCount != 4 {
		t.Errorf("search count = %d, want 4", h.Summary.SearchCount)
	}
	if len(h.Changes) != 2 {
		t.Fatalf("changes = %d, want 2", len(h.Changes))
	}
	third := h.Changes[0]
	if h.Summary.UnchangedSince == nil || !h.Summary.UnchangedSince.Equal(third.StartedAt) {
		t.Errorf("unchangedSince = %v, want the third run's start %v", h.Summary.UnchangedSince, third.StartedAt)
	}
	if h.Latest.ReleasesFromRunID != third.ID || len(h.Latest.Releases.Rejected) != 3 {
		t.Errorf("latest reads from %s with %d rejects, want %s with 3", h.Latest.ReleasesFromRunID, len(h.Latest.Releases.Rejected), third.ID)
	}
	if n := e.count(t, `SELECT count(*) FROM search_run`); n != 4 {
		t.Errorf("runs = %d, want 4", n)
	}
}

// TestSearchHistory_Retention proves the pruner's rules, run as of days in the
// future: superseded releases go after 30 days, a grab's after 90, the
// releases an unfulfilled want's latest run reads are kept at 120 days; runs
// go at 90 days and indexer outcomes at 30; a routine event goes at 90 days
// while a configuration change is kept.
func TestSearchHistory_Retention(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour

	t.Run("superseded and latest releases", func(t *testing.T) {
		t.Parallel()
		e := newHistoryEnv(t)
		e.source.answer(historyRelease("cam", "The Matrix 1999 CAM x264", 10))
		e.mustSearch(t)
		e.source.answer(historyRelease("low", "The Matrix 1999 720p BluRay x264", 10))
		e.mustSearch(t)
		h := e.history(t)
		latest, superseded := h.Changes[0].ID, h.Changes[1].ID

		configEvents := e.count(t, `SELECT count(*) FROM activity_event WHERE kind <> 'search.completed'`)
		if configEvents == 0 {
			t.Fatal("no configuration events to keep")
		}

		if _, err := e.app.Services.Retention.Prune(e.ctx, time.Now().Add(31*day)); err != nil {
			t.Fatalf("prune: %v", err)
		}
		var run model.SearchRunDetail
		e.app.GET(t, "/api/v1/search-runs/"+superseded.String(), &run, http.StatusOK)
		if !run.ReleasesExpired || run.Run.ReleasesPrunedAt == nil {
			t.Errorf("superseded run = %+v, want its releases expired after 30 days", run)
		}
		if len(run.Indexers) != 0 {
			t.Errorf("indexer outcomes after 30 days = %+v, want none", run.Indexers)
		}
		e.app.GET(t, "/api/v1/search-runs/"+latest.String(), &run, http.StatusOK)
		if run.ReleasesExpired || len(run.Releases.Rejected) != 1 {
			t.Errorf("latest run = %+v, want its release kept", run)
		}
		if n := e.searchEvents(t); n != 2 {
			t.Errorf("search events after 31 days = %d, want 2", n)
		}

		if _, err := e.app.Services.Retention.Prune(e.ctx, time.Now().Add(120*day)); err != nil {
			t.Fatalf("prune: %v", err)
		}
		e.app.GET(t, "/api/v1/search-runs/"+superseded.String(), nil, http.StatusNotFound)
		e.app.GET(t, "/api/v1/search-runs/"+latest.String(), &run, http.StatusOK)
		if run.ReleasesExpired || len(run.Releases.Rejected) != 1 {
			t.Errorf("latest run of an unfulfilled want at 120 days = %+v, want its release kept", run)
		}
		if n := e.searchEvents(t); n != 0 {
			t.Errorf("search events after 120 days = %d, want 0 (routine)", n)
		}
		if n := e.count(t, `SELECT count(*) FROM activity_event WHERE kind <> 'search.completed'`); n != configEvents {
			t.Errorf("other events after 120 days = %d, want %d kept", n, configEvents)
		}
		if n := e.count(t, `SELECT count(*) FROM activity_event WHERE kind LIKE 'setting.%'`); n == 0 {
			t.Error("configuration events (Forever) were pruned")
		}
		h = e.history(t)
		if h.Summary.SearchCount != 2 {
			t.Errorf("search count after pruning = %d, want 2", h.Summary.SearchCount)
		}
	})

	t.Run("a holder past 90 days with newer repeats stays a holder", func(t *testing.T) {
		t.Parallel()
		e := newHistoryEnv(t)
		cam := historyRelease("cam", "The Matrix 1999 CAM x264", 10)
		e.source.answer(cam)
		for range 3 {
			e.mustSearch(t)
		}
		e.source.answer(cam, historyRelease("ts", "The Matrix 1999 TS x264", 10))
		e.mustSearch(t)

		var holder, oldRepeat, newRepeat uuid.UUID
		rows, err := e.app.Pool.Query(e.ctx, `SELECT id FROM search_run ORDER BY started_at, id`)
		if err != nil {
			t.Fatalf("list runs: %v", err)
		}
		var ids []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				t.Fatalf("scan run: %v", err)
			}
			ids = append(ids, id)
		}
		rows.Close()
		if len(ids) != 4 {
			t.Fatalf("runs = %d, want 4", len(ids))
		}
		holder, oldRepeat, newRepeat = ids[0], ids[1], ids[2]
		backdate := func(id uuid.UUID, age time.Duration) {
			t.Helper()
			if _, err := e.app.Pool.Exec(e.ctx, `UPDATE search_run SET started_at = $2, finished_at = $2 WHERE id = $1`,
				id, time.Now().Add(-age)); err != nil {
				t.Fatalf("backdate run: %v", err)
			}
		}
		backdate(holder, 100*day)
		backdate(oldRepeat, 95*day)
		backdate(newRepeat, 10*day)

		if _, err := e.app.Services.Retention.Prune(e.ctx, time.Now()); err != nil {
			t.Fatalf("prune: %v", err)
		}

		e.app.GET(t, "/api/v1/search-runs/"+oldRepeat.String(), nil, http.StatusNotFound)
		var run model.SearchRunDetail
		e.app.GET(t, "/api/v1/search-runs/"+newRepeat.String(), &run, http.StatusOK)
		if run.Run.SameAsRunID == nil || *run.Run.SameAsRunID != holder || run.ReleasesExpired || len(run.Releases.Rejected) != 1 {
			t.Errorf("newer repeat = %+v, want it still reading the holder's release", run)
		}
		h := e.history(t)
		if len(h.Changes) != 2 || h.Changes[0].ID != ids[3] || h.Changes[1].ID != holder {
			t.Errorf("changes = %+v, want only the two real results", h.Changes)
		}
	})

	t.Run("a grab's releases", func(t *testing.T) {
		t.Parallel()
		e := newHistoryEnv(t)
		e.source.answer(historyRelease("good", "The Matrix 1999 1080p BluRay x264-GRP", 10))
		claimWant(t, e.ctx, e.app.Repo, e.want.ID)
		if got := e.mustSearch(t); got != service.OutcomeGrabbed {
			t.Fatalf("outcome = %v, want grabbed", got)
		}
		e.source.answer()
		e.mustSearch(t)
		h := e.history(t)
		grab := h.Changes[1]
		if grab.Outcome != model.SearchOutcomeGrabbed {
			t.Fatalf("older run = %+v, want the grab", grab)
		}
		grabRows := func() int {
			return e.count(t, `SELECT count(*) FROM search_run_release WHERE run_id = $1`, grab.ID)
		}

		if _, err := e.app.Services.Retention.Prune(e.ctx, time.Now().Add(31*day)); err != nil {
			t.Fatalf("prune: %v", err)
		}
		if n := grabRows(); n != 1 {
			t.Errorf("grab's release rows after 31 days = %d, want 1 (kept 90 days)", n)
		}
		if _, err := e.app.Services.Retention.Prune(e.ctx, time.Now().Add(89*day)); err != nil {
			t.Fatalf("prune: %v", err)
		}
		if n := grabRows(); n != 1 {
			t.Errorf("grab's release rows after 89 days = %d, want 1", n)
		}
		if _, err := e.app.Services.Retention.Prune(e.ctx, time.Now().Add(91*day)); err != nil {
			t.Fatalf("prune: %v", err)
		}
		if n := grabRows(); n != 0 {
			t.Errorf("grab's release rows after 91 days = %d, want 0", n)
		}
	})
}

// TestSearchHistory_ProposedPick proves a pick parked for approval is recorded
// as proposed, not grabbed: the release is the run's pick, the event says it
// was proposed, and its release rows follow a grab's 90-day retention once a
// later run supersedes it.
func TestSearchHistory_ProposedPick(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	e := newHistoryEnv(t)
	if _, err := e.app.Repo.SetTrackingAutonomy(e.ctx, e.want.TrackingID, string(model.AutonomyPropose), string(model.AutonomyPropose)); err != nil {
		t.Fatalf("set autonomy propose: %v", err)
	}
	e.source.answer(
		historyRelease("good", "The Matrix 1999 1080p BluRay x264-GRP", 50),
		historyRelease("runner", "The Matrix 1999 1080p BluRay x264-RUN", 5),
	)
	claimWant(t, e.ctx, e.app.Repo, e.want.ID)
	if got := e.mustSearch(t); got != service.OutcomeProposed {
		t.Fatalf("outcome = %v, want proposed", got)
	}

	h := e.history(t)
	if h.Latest == nil || h.Latest.Run.Outcome != model.SearchOutcomeProposed || h.Latest.Run.OutcomeDetail != nil {
		t.Fatalf("latest = %+v, want a proposed run with no detail", h.Latest)
	}
	if h.Summary.Outcome == nil || *h.Summary.Outcome != model.SearchOutcomeProposed {
		t.Errorf("summary outcome = %v, want proposed", h.Summary.Outcome)
	}
	rels := h.Latest.Releases
	if len(rels.Picked) != 1 || rels.Picked[0].GUID != "good" || rels.Picked[0].Verdict != model.SearchVerdictPicked {
		t.Errorf("picked = %+v, want the good release", rels.Picked)
	}
	if len(rels.RunnerUp) != 1 || rels.RunnerUp[0].GUID != "runner" {
		t.Errorf("runner-up = %+v, want the runner release", rels.RunnerUp)
	}
	var summary string
	if err := e.app.Pool.QueryRow(e.ctx, `SELECT summary FROM activity_event WHERE kind = 'search.completed'`).Scan(&summary); err != nil {
		t.Fatalf("read search event: %v", err)
	}
	if summary != "Search proposed a release from 2 releases for approval" {
		t.Errorf("event summary = %q", summary)
	}

	// A later, different run supersedes the proposal's; its rows still
	// follow the 90-day rule, not the 30-day one.
	proposed := h.Latest.Run.ID
	e.source.answer()
	e.mustSearch(t)
	rows := func() int {
		return e.count(t, `SELECT count(*) FROM search_run_release WHERE run_id = $1`, proposed)
	}
	if _, err := e.app.Services.Retention.Prune(e.ctx, time.Now().Add(31*day)); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if n := rows(); n != 2 {
		t.Errorf("proposal's release rows after 31 days = %d, want 2 (kept 90 days)", n)
	}
	if _, err := e.app.Services.Retention.Prune(e.ctx, time.Now().Add(89*day)); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if n := rows(); n != 2 {
		t.Errorf("proposal's release rows after 89 days = %d, want 2", n)
	}
}

// TestSearchHistory_Authorization proves the read operations sit under
// jobs.read: a requester is refused, a read-only token reads.
func TestSearchHistory_Authorization(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)
	e.mustSearch(t)
	runID := e.history(t).Latest.Run.ID
	paths := []string{
		"/api/v1/wants/" + e.want.ID.String() + "/search-history",
		"/api/v1/search-runs/" + runID.String(),
	}

	_, requester := e.app.UserToken(t, e.ctx, "req", "requester")
	reader := createAPIToken(t, e.app, e.app.Token, "reader", "read_only", "")
	for _, p := range paths {
		e.app.GETAs(t, requester, p, nil, http.StatusForbidden)
		e.app.GETAs(t, reader.Token, p, nil, http.StatusOK)
	}

	e.app.GET(t, "/api/v1/wants/"+uuid.NewString()+"/search-history", nil, http.StatusNotFound)
	e.app.GET(t, "/api/v1/search-runs/"+uuid.NewString(), nil, http.StatusNotFound)
}

// TestSearchHistory_NeverSearched proves a want with no runs reads as a zero
// count and no latest run.
func TestSearchHistory_NeverSearched(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)
	h := e.history(t)
	if h.Summary.SearchCount != 0 || h.Latest != nil || h.Summary.Outcome != nil || len(h.Changes) != 0 {
		t.Errorf("history = %+v, want an empty summary", h)
	}
}
