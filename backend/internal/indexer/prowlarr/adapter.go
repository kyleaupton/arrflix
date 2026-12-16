package prowlarr

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"golift.io/starr"
	"golift.io/starr/prowlarr"

	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/indexer"
	"github.com/kyleaupton/arrflix/internal/logger"
)

// ProwlarrSource implements IndexerSource using Prowlarr as the backend.
type ProwlarrSource struct {
	client *prowlarr.Prowlarr
	logger *logger.Logger
	// searchTimeout is indexerSearchTimeout; tests shorten it.
	searchTimeout time.Duration
}

// New creates a new ProwlarrSource.
func New(client *prowlarr.Prowlarr, logger *logger.Logger) *ProwlarrSource {
	return &ProwlarrSource{
		client:        client,
		logger:        logger,
		searchTimeout: indexerSearchTimeout,
	}
}

// indexerSearchTimeout bounds each per-indexer search, so one slow tracker
// can't hold up the others or the whole search.
const indexerSearchTimeout = 30 * time.Second

// bpIndexerStatus is Prowlarr's indexer status endpoint. starr has no method
// for it, so it is read through the client's generic GetInto.
const bpIndexerStatus = prowlarr.APIver + "/indexerstatus"

// indexerStatus is one entry of GET /api/v1/indexerstatus. Prowlarr lists only
// indexers with a failure on record. Its timestamps have one-second precision.
type indexerStatus struct {
	IndexerID         int64      `json:"indexerId"`
	DisabledTill      *time.Time `json:"disabledTill"`
	MostRecentFailure *time.Time `json:"mostRecentFailure"`
}

// Search asks Prowlarr once per enabled indexer, in parallel, and returns the
// merged validated results plus one outcome per enabled indexer.
//
// How a failing indexer shows up, confirmed against Prowlarr 2.3.0.5236: a
// search with indexerIds=[id] whose tracker errors comes back as an empty 200,
// exactly like a tracker with nothing to offer (Prowlarr's search controller
// swallows per-indexer errors). The only trace is in /api/v1/indexerstatus,
// where the indexer gains a mostRecentFailure and a disabledTill (Prowlarr's
// back-off). So an HTTP error from the search endpoint means Prowlarr itself
// failed, and a zero-result answer is resolved against indexerstatus read
// after the searches.
func (p *ProwlarrSource) Search(ctx context.Context, query indexer.SearchQuery) (indexer.SearchResponse, error) {
	start := time.Now()

	all, err := p.client.GetIndexersContext(ctx)
	if err != nil {
		return indexer.SearchResponse{}, apperrors.BadGatewayf("prowlarr list indexers: %v", err).
			Op("ProwlarrSource.Search")
	}
	statuses, err := p.indexerStatuses(ctx)
	if err != nil {
		return indexer.SearchResponse{}, apperrors.BadGatewayf("prowlarr indexer status: %v", err).
			Op("ProwlarrSource.Search")
	}

	enabled := make([]*prowlarr.IndexerOutput, 0, len(all))
	for _, idx := range all {
		if idx.Enable {
			enabled = append(enabled, idx)
		}
	}
	sort.Slice(enabled, func(i, j int) bool { return enabled[i].ID < enabled[j].ID })

	outcomes := make([]indexer.IndexerOutcome, len(enabled))
	perIndexer := make([][]indexer.SearchResult, len(enabled))
	var wg sync.WaitGroup
	for i, idx := range enabled {
		outcomes[i] = indexer.IndexerOutcome{IndexerID: idx.ID, IndexerName: idx.Name}
		if st, ok := statuses[idx.ID]; ok && st.DisabledTill != nil && st.DisabledTill.After(start) {
			outcomes[i].Status = indexer.OutcomeUnavailable
			continue
		}
		wg.Add(1)
		go func(i int, id int64) {
			defer wg.Done()
			perIndexer[i], outcomes[i] = p.searchIndexer(ctx, id, query, outcomes[i])
		}(i, idx.ID)
	}
	wg.Wait()

	p.resolveEmpty(ctx, outcomes, start)

	var results []indexer.SearchResult
	responded := false
	for i, o := range outcomes {
		if o.Responded() {
			responded = true
			results = append(results, perIndexer[i]...)
		}
	}
	resp := indexer.SearchResponse{Results: results, Outcomes: outcomes}

	p.logger.Debug().
		Str("query", query.Query).
		Int("indexers", len(outcomes)).
		Int("valid_count", len(results)).
		Msg("Prowlarr search completed")

	if len(enabled) == 0 {
		return resp, apperrors.BadGatewayf("prowlarr has no enabled indexers").
			Op("ProwlarrSource.Search")
	}
	if !responded {
		return resp, apperrors.BadGatewayf("no indexer answered: all %d enabled indexers failed or are unavailable", len(enabled)).
			Op("ProwlarrSource.Search")
	}
	return resp, nil
}

// searchIndexer runs the query against one indexer with its own timeout, and
// fills in the outcome's status, count, duration and error. A zero-result
// answer is left as empty; resolveEmpty decides whether it was a failure.
func (p *ProwlarrSource) searchIndexer(ctx context.Context, id int64, query indexer.SearchQuery, out indexer.IndexerOutcome) ([]indexer.SearchResult, indexer.IndexerOutcome) {
	input := prowlarr.SearchInput{
		Query:      query.Query,
		Limit:      query.Limit,
		IndexerIDs: []int64{id},
	}

	// Set search type based on media type. We deliberately do NOT embed
	// Prowlarr's {ImdbId:…}/{TmdbId:…} query tokens: Prowlarr restricts an
	// ID-token search to indexers that natively support that exact id type and
	// returns nothing from the rest (no text fallback), which silently drops
	// text-only indexers. Instead we search by text across all indexers and let
	// the acquisition gate match on the imdbId/tmdbId Prowlarr echoes onto each
	// result (mapped below), falling back to title+year where a result carries
	// no id.
	switch query.MediaType {
	case indexer.MediaTypeSeries:
		input.Type = "tvsearch"
	default:
		input.Type = "search"
	}

	sctx, cancel := context.WithTimeout(ctx, p.searchTimeout)
	defer cancel()
	began := time.Now()
	raw, err := p.client.SearchContext(sctx, input)
	out.Duration = time.Since(began)
	if err != nil {
		out.Status = indexer.OutcomeFailed
		out.Error = indexer.TruncateOutcomeError(err.Error())
		return nil, out
	}

	validated := make([]indexer.SearchResult, 0, len(raw))
	for _, r := range raw {
		sr, err := p.mapResult(r)
		if err != nil {
			p.logger.Debug().
				Str("guid", r.GUID).
				Str("title", r.Title).
				Err(err).
				Msg("Filtering invalid search result")
			continue
		}
		validated = append(validated, sr)
	}

	out.ResultCount = len(validated)
	if len(validated) > 0 {
		out.Status = indexer.OutcomeAnswered
	} else {
		out.Status = indexer.OutcomeEmpty
	}
	return validated, out
}

// resolveEmpty re-reads indexerstatus when any indexer came back with nothing,
// and marks those Prowlarr recorded a failure for during this search as
// failed. start is truncated to the second because Prowlarr's timestamps are.
// If the status can't be read the zero-result indexers stay empty: the search
// itself succeeded, and there is no evidence either way.
func (p *ProwlarrSource) resolveEmpty(ctx context.Context, outcomes []indexer.IndexerOutcome, start time.Time) {
	anyEmpty := false
	for _, o := range outcomes {
		if o.Status == indexer.OutcomeEmpty {
			anyEmpty = true
			break
		}
	}
	if !anyEmpty {
		return
	}
	statuses, err := p.indexerStatuses(ctx)
	if err != nil {
		p.logger.Warn().Err(err).Msg("Reading Prowlarr indexer status after search")
		return
	}
	since := start.Truncate(time.Second)
	for i, o := range outcomes {
		if o.Status != indexer.OutcomeEmpty {
			continue
		}
		st, ok := statuses[o.IndexerID]
		if ok && st.MostRecentFailure != nil && !st.MostRecentFailure.Before(since) {
			outcomes[i].Status = indexer.OutcomeFailed
			outcomes[i].Error = "Prowlarr recorded a failure"
		}
	}
}

// indexerStatuses reads /api/v1/indexerstatus, keyed by indexer id.
func (p *ProwlarrSource) indexerStatuses(ctx context.Context) (map[int64]indexerStatus, error) {
	var list []indexerStatus
	if err := p.client.GetInto(ctx, starr.Request{URI: bpIndexerStatus}, &list); err != nil {
		return nil, err
	}
	out := make(map[int64]indexerStatus, len(list))
	for _, st := range list {
		out[st.IndexerID] = st
	}
	return out, nil
}

// ListIndexers returns information about all configured indexers.
func (p *ProwlarrSource) ListIndexers(ctx context.Context) ([]indexer.IndexerInfo, error) {
	indexers, err := p.client.GetIndexersContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("prowlarr get indexers: %w", err)
	}

	result := make([]indexer.IndexerInfo, len(indexers))
	for i, idx := range indexers {
		result[i] = indexer.IndexerInfo{
			ID:       idx.ID,
			Name:     idx.Name,
			Protocol: string(idx.Protocol),
			Enabled:  idx.Enable,
		}
	}

	return result, nil
}

// Test verifies connectivity to Prowlarr.
func (p *ProwlarrSource) Test(ctx context.Context) error {
	_, err := p.client.GetIndexersContext(ctx)
	if err != nil {
		return fmt.Errorf("prowlarr connectivity test: %w", err)
	}
	return nil
}

// mapResult converts a prowlarr.Search to an indexer.SearchResult with validation.
// Returns an error if the result is invalid and should be filtered out.
func (p *ProwlarrSource) mapResult(r *prowlarr.Search) (indexer.SearchResult, error) {
	// Handle Prowlarr quirks - find download URL with fallbacks
	// Priority: DownloadURL > GUID magnet (has trackers) > constructed magnet (bare)
	downloadURL := r.DownloadURL
	if downloadURL == "" {
		// Check if GUID is a magnet link (preferred - includes trackers)
		if strings.HasPrefix(r.GUID, "magnet:") {
			downloadURL = r.GUID
		}
	}
	if downloadURL == "" {
		// Last resort: construct bare magnet from info hash
		if r.InfoHash != "" {
			downloadURL = fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=%s", r.InfoHash, r.Title)
		}
	}

	// Validate required fields
	if downloadURL == "" {
		return indexer.SearchResult{}, fmt.Errorf("no download URL available")
	}
	if r.Title == "" {
		return indexer.SearchResult{}, fmt.Errorf("empty title")
	}

	// Extract categories
	categories := make([]string, 0, len(r.Categories))
	for _, cat := range r.Categories {
		if cat != nil && cat.Name != "" {
			categories = append(categories, cat.Name)
		}
	}

	// Map seeders/leechers to pointers (they may be 0 for usenet)
	var seeders, leechers *int
	if r.Seeders > 0 || string(r.Protocol) == "torrent" {
		seeders = &r.Seeders
	}
	if r.Leechers > 0 || string(r.Protocol) == "torrent" {
		leechers = &r.Leechers
	}

	return indexer.SearchResult{
		IndexerID:    r.IndexerID,
		IndexerName:  r.Indexer,
		GUID:         r.GUID,
		TmdbID:       r.TmdbID,
		ImdbID:       r.ImdbID,
		Title:        r.Title,
		DownloadURL:  downloadURL,
		Protocol:     string(r.Protocol),
		Size:         r.Size,
		Seeders:      seeders,
		Leechers:     leechers,
		Age:          r.Age,
		AgeHours:     r.AgeHours,
		PublishDate:  r.PublishDate,
		Categories:   categories,
		Grabs:        r.Grabs,
		IndexerFlags: r.IndexerFlags,
	}, nil
}
