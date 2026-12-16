package repo

import (
	"context"
	"time"

	"github.com/google/uuid"
	dbgen "github.com/kyleaupton/arrflix/internal/db/sqlc"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

// InsertIndexerSearchOutcomesParams is one search's outcomes: the fields every
// row shares, and one entry per indexer.
type InsertIndexerSearchOutcomesParams struct {
	SearchID   uuid.UUID
	SearchedAt time.Time
	Source     model.SearchSource
	WantID     *uuid.UUID
	Outcomes   []IndexerSearchOutcomeRow
}

// IndexerSearchOutcomeRow is one indexer's outcome within a search. An empty
// Error is stored as NULL.
type IndexerSearchOutcomeRow struct {
	IndexerID   int64
	IndexerName string
	Status      string
	ResultCount int
	Duration    time.Duration
	Error       string
}

// InsertIndexerSearchOutcomes writes every outcome of one search in a single
// statement. No outcomes is a no-op.
func (r *Repository) InsertIndexerSearchOutcomes(ctx context.Context, params InsertIndexerSearchOutcomesParams) error {
	if len(params.Outcomes) == 0 {
		return nil
	}
	n := len(params.Outcomes)
	arg := dbgen.InsertIndexerSearchOutcomesParams{
		SearchID:     pgtypeFromUUID(params.SearchID),
		SearchedAt:   params.SearchedAt,
		Source:       string(params.Source),
		WantID:       pgtypeFromUUIDPtr(params.WantID),
		IndexerIds:   make([]int64, n),
		IndexerNames: make([]string, n),
		Statuses:     make([]string, n),
		ResultCounts: make([]int32, n),
		DurationsMs:  make([]int32, n),
		Errors:       make([]string, n),
	}
	for i, o := range params.Outcomes {
		arg.IndexerIds[i] = o.IndexerID
		arg.IndexerNames[i] = o.IndexerName
		arg.Statuses[i] = o.Status
		arg.ResultCounts[i] = int32(o.ResultCount)
		arg.DurationsMs[i] = int32(o.Duration.Milliseconds())
		arg.Errors[i] = o.Error
	}
	return apperrors.FromPg(r.Q.InsertIndexerSearchOutcomes(ctx, arg),
		"record indexer outcomes for search %s", params.SearchID)
}
