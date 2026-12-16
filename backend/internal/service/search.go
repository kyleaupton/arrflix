package service

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/indexer"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
)

// SearchService runs an indexer search and records how each indexer answered
// it in indexer_search_outcome. Every search Arrflix runs goes through it, so
// "nothing was found" and "nothing was asked" stay distinguishable.
type SearchService struct {
	repo   *repo.Repository
	source indexer.IndexerSource
}

// NewSearchService creates a search service over source.
func NewSearchService(r *repo.Repository, source indexer.IndexerSource) *SearchService {
	return &SearchService{repo: r, source: source}
}

// Search asks the source and writes one outcome row per indexer, all sharing
// the returned search id. wantID is set for acquisition searches and nil for
// interactive ones.
//
// The source's error is returned unchanged, after its outcomes are recorded. A
// failure to record the outcomes is returned instead, so the caller retries the
// search rather than losing its record.
func (s *SearchService) Search(ctx context.Context, src model.SearchSource, wantID *uuid.UUID, query indexer.SearchQuery) (indexer.SearchResponse, uuid.UUID, error) {
	searchID := uuid.New()
	searchedAt := time.Now()

	resp, searchErr := s.source.Search(ctx, query)

	rows := make([]repo.IndexerSearchOutcomeRow, len(resp.Outcomes))
	for i, o := range resp.Outcomes {
		rows[i] = repo.IndexerSearchOutcomeRow{
			IndexerID:   o.IndexerID,
			IndexerName: o.IndexerName,
			Status:      string(o.Status),
			ResultCount: o.ResultCount,
			Duration:    o.Duration,
			Error:       indexer.TruncateOutcomeError(o.Error),
		}
	}
	if err := s.repo.InsertIndexerSearchOutcomes(ctx, repo.InsertIndexerSearchOutcomesParams{
		SearchID:   searchID,
		SearchedAt: searchedAt,
		Source:     src,
		WantID:     wantID,
		Outcomes:   rows,
	}); err != nil {
		return indexer.SearchResponse{}, searchID, err
	}

	return resp, searchID, searchErr
}
