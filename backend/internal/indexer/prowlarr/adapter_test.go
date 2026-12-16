package prowlarr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"golift.io/starr"
	"golift.io/starr/prowlarr"

	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/indexer"
	"github.com/kyleaupton/arrflix/internal/logger"
)

// fakeIndexer is one indexer the fake Prowlarr serves.
type fakeIndexer struct {
	id      int64
	name    string
	enabled bool
	// search answers /api/v1/search?indexerIds=<id>.
	search func(w http.ResponseWriter, r *http.Request)
}

// fakeProwlarr serves /api/v1/indexer, /api/v1/indexerstatus and
// /api/v1/search, recording which indexers were searched. status returns the
// indexerstatus body; it is called once before the searches and once after.
type fakeProwlarr struct {
	indexers []fakeIndexer
	status   func(afterSearch bool) []map[string]any

	mu       sync.Mutex
	searched map[int64]bool
	searches int
}

func (f *fakeProwlarr) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/indexer", func(w http.ResponseWriter, r *http.Request) {
		out := make([]map[string]any, 0, len(f.indexers))
		for _, idx := range f.indexers {
			out = append(out, map[string]any{"id": idx.id, "name": idx.name, "enable": idx.enabled, "protocol": "torrent"})
		}
		writeJSON(t, w, out)
	})
	mux.HandleFunc("/api/v1/indexerstatus", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		after := f.searches > 0
		f.mu.Unlock()
		out := []map[string]any{}
		if f.status != nil {
			out = f.status(after)
		}
		writeJSON(t, w, out)
	})
	mux.HandleFunc("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
		ids := r.URL.Query()["indexerIds"]
		if len(ids) != 1 {
			t.Errorf("search sent indexerIds=%v, want exactly one", ids)
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		id, _ := strconv.ParseInt(ids[0], 10, 64)
		f.mu.Lock()
		f.searched[id] = true
		f.searches++
		f.mu.Unlock()
		for _, idx := range f.indexers {
			if idx.id == id {
				idx.search(w, r)
				return
			}
		}
		t.Errorf("search for unknown indexer %d", id)
		writeJSON(t, w, []any{})
	})
	return mux
}

func (f *fakeProwlarr) wasSearched(id int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.searched[id]
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encode: %v", err)
	}
}

func releases(indexerID int64, titles ...string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		out := make([]map[string]any, 0, len(titles))
		for _, title := range titles {
			out = append(out, map[string]any{
				"guid":        "guid-" + title,
				"title":       title,
				"downloadUrl": "http://example.test/" + title,
				"indexerId":   indexerID,
				"protocol":    "torrent",
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

func nothing(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("[]"))
}

func serverError(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "tracker exploded", http.StatusInternalServerError)
}

func newSource(t *testing.T, f *fakeProwlarr) *ProwlarrSource {
	t.Helper()
	f.searched = map[int64]bool{}
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	return New(prowlarr.New(starr.New("key", srv.URL, 0)), logger.New(true))
}

func outcomeFor(t *testing.T, resp indexer.SearchResponse, id int64) indexer.IndexerOutcome {
	t.Helper()
	for _, o := range resp.Outcomes {
		if o.IndexerID == id {
			return o
		}
	}
	t.Fatalf("no outcome for indexer %d in %+v", id, resp.Outcomes)
	return indexer.IndexerOutcome{}
}

var query = indexer.SearchQuery{Query: "The Matrix 1999", MediaType: indexer.MediaTypeMovie, Limit: 100}

func TestSearch_ClassifiesEachIndexerAndMergesResults(t *testing.T) {
	t.Parallel()
	f := &fakeProwlarr{indexers: []fakeIndexer{
		{id: 1, name: "Answers", enabled: true, search: releases(1, "The.Matrix.1999.1080p", "The.Matrix.1999.720p")},
		{id: 2, name: "Nothing", enabled: true, search: nothing},
		{id: 3, name: "Broken", enabled: true, search: serverError},
	}}
	p := newSource(t, f)

	resp, err := p.Search(context.Background(), query)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(resp.Results) != 2 {
		t.Errorf("results = %d, want 2", len(resp.Results))
	}
	if len(resp.Outcomes) != 3 {
		t.Fatalf("outcomes = %d, want 3", len(resp.Outcomes))
	}
	if o := outcomeFor(t, resp, 1); o.Status != indexer.OutcomeAnswered || o.ResultCount != 2 || o.IndexerName != "Answers" {
		t.Errorf("indexer 1 = %+v, want answered with 2 results", o)
	}
	if o := outcomeFor(t, resp, 2); o.Status != indexer.OutcomeEmpty || o.ResultCount != 0 {
		t.Errorf("indexer 2 = %+v, want empty", o)
	}
	if o := outcomeFor(t, resp, 3); o.Status != indexer.OutcomeFailed || o.Error == "" {
		t.Errorf("indexer 3 = %+v, want failed with a message", o)
	}
}

func TestSearch_PausedIndexerIsUnavailableAndNotSearched(t *testing.T) {
	t.Parallel()
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	f := &fakeProwlarr{
		indexers: []fakeIndexer{
			{id: 1, name: "Answers", enabled: true, search: releases(1, "The.Matrix.1999.1080p")},
			{id: 2, name: "Paused", enabled: true, search: releases(2, "The.Matrix.1999.2160p")},
		},
		status: func(bool) []map[string]any {
			return []map[string]any{{"indexerId": 2, "disabledTill": future, "mostRecentFailure": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}}
		},
	}
	p := newSource(t, f)

	resp, err := p.Search(context.Background(), query)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if f.wasSearched(2) {
		t.Error("paused indexer 2 was searched")
	}
	if o := outcomeFor(t, resp, 2); o.Status != indexer.OutcomeUnavailable {
		t.Errorf("indexer 2 status = %q, want unavailable", o.Status)
	}
	if len(resp.Results) != 1 {
		t.Errorf("results = %d, want 1", len(resp.Results))
	}
}

func TestSearch_HangingIndexerTimesOutWhileOthersReturn(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f := &fakeProwlarr{indexers: []fakeIndexer{
		{id: 1, name: "Answers", enabled: true, search: releases(1, "The.Matrix.1999.1080p")},
		{id: 2, name: "Hangs", enabled: true, search: func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}},
	}}
	p := newSource(t, f)
	p.searchTimeout = 200 * time.Millisecond

	began := time.Now()
	resp, err := p.Search(context.Background(), query)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if elapsed := time.Since(began); elapsed > 5*time.Second {
		t.Errorf("Search took %v; the hanging indexer was not cut off", elapsed)
	}
	if o := outcomeFor(t, resp, 2); o.Status != indexer.OutcomeFailed || o.Error == "" {
		t.Errorf("indexer 2 = %+v, want failed with a message", o)
	}
	if o := outcomeFor(t, resp, 1); o.Status != indexer.OutcomeAnswered {
		t.Errorf("indexer 1 status = %q, want answered", o.Status)
	}
	if len(resp.Results) != 1 {
		t.Errorf("results = %d, want 1", len(resp.Results))
	}
}

func TestSearch_ZeroResultsWithRecentFailureIsFailed(t *testing.T) {
	t.Parallel()
	f := &fakeProwlarr{
		indexers: []fakeIndexer{
			{id: 1, name: "Answers", enabled: true, search: releases(1, "The.Matrix.1999.1080p")},
			{id: 2, name: "Swallowed", enabled: true, search: nothing},
			{id: 3, name: "Quiet", enabled: true, search: nothing},
		},
		status: func(after bool) []map[string]any {
			if !after {
				return nil
			}
			return []map[string]any{
				// Prowlarr reports in whole seconds; a failure in the search's
				// own second still counts.
				{"indexerId": 2, "mostRecentFailure": time.Now().UTC().Format(time.RFC3339)},
				{"indexerId": 3, "mostRecentFailure": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
			}
		},
	}
	p := newSource(t, f)

	resp, err := p.Search(context.Background(), query)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if o := outcomeFor(t, resp, 2); o.Status != indexer.OutcomeFailed || o.Error != "Prowlarr recorded a failure" {
		t.Errorf("indexer 2 = %+v, want failed: Prowlarr recorded a failure", o)
	}
	if o := outcomeFor(t, resp, 3); o.Status != indexer.OutcomeEmpty {
		t.Errorf("indexer 3 status = %q, want empty (its failure predates the search)", o.Status)
	}
}

func TestSearch_EveryIndexerFailingIsBadGatewayWithOutcomes(t *testing.T) {
	t.Parallel()
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	f := &fakeProwlarr{
		indexers: []fakeIndexer{
			{id: 1, name: "Broken", enabled: true, search: serverError},
			{id: 2, name: "Paused", enabled: true, search: nothing},
		},
		status: func(bool) []map[string]any {
			return []map[string]any{{"indexerId": 2, "disabledTill": future}}
		},
	}
	p := newSource(t, f)

	resp, err := p.Search(context.Background(), query)
	if !apperrors.IsBadGateway(err) {
		t.Fatalf("err = %v, want BadGateway", err)
	}
	if len(resp.Outcomes) != 2 {
		t.Fatalf("outcomes = %d, want 2", len(resp.Outcomes))
	}
	if o := outcomeFor(t, resp, 1); o.Status != indexer.OutcomeFailed {
		t.Errorf("indexer 1 status = %q, want failed", o.Status)
	}
	if o := outcomeFor(t, resp, 2); o.Status != indexer.OutcomeUnavailable {
		t.Errorf("indexer 2 status = %q, want unavailable", o.Status)
	}
}

func TestSearch_NoEnabledIndexersIsBadGateway(t *testing.T) {
	t.Parallel()
	f := &fakeProwlarr{indexers: []fakeIndexer{
		{id: 1, name: "Off", enabled: false, search: releases(1, "The.Matrix.1999.1080p")},
	}}
	p := newSource(t, f)

	resp, err := p.Search(context.Background(), query)
	if !apperrors.IsBadGateway(err) {
		t.Fatalf("err = %v, want BadGateway", err)
	}
	if len(resp.Outcomes) != 0 {
		t.Errorf("outcomes = %+v, want none", resp.Outcomes)
	}
}

func TestSearch_DisabledIndexerIsNeitherSearchedNorRecorded(t *testing.T) {
	t.Parallel()
	f := &fakeProwlarr{indexers: []fakeIndexer{
		{id: 1, name: "Answers", enabled: true, search: releases(1, "The.Matrix.1999.1080p")},
		{id: 2, name: "Off", enabled: false, search: releases(2, "The.Matrix.1999.2160p")},
	}}
	p := newSource(t, f)

	resp, err := p.Search(context.Background(), query)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if f.wasSearched(2) {
		t.Error("disabled indexer 2 was searched")
	}
	if len(resp.Outcomes) != 1 || resp.Outcomes[0].IndexerID != 1 {
		t.Errorf("outcomes = %+v, want only indexer 1", resp.Outcomes)
	}
}

func TestSearch_ProwlarrUnreachableIsBadGateway(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	p := New(prowlarr.New(starr.New("key", srv.URL, 0)), logger.New(true))

	if _, err := p.Search(context.Background(), query); !apperrors.IsBadGateway(err) {
		t.Fatalf("err = %v, want BadGateway", err)
	}
}

func TestTruncateOutcomeError(t *testing.T) {
	t.Parallel()
	long := make([]rune, indexer.MaxOutcomeErrorLen+50)
	for i := range long {
		long[i] = 'é'
	}
	if got := []rune(indexer.TruncateOutcomeError(string(long))); len(got) != indexer.MaxOutcomeErrorLen {
		t.Errorf("truncated length = %d, want %d", len(got), indexer.MaxOutcomeErrorLen)
	}
	if got := indexer.TruncateOutcomeError("short"); got != "short" {
		t.Errorf("short message changed to %q", got)
	}
}
