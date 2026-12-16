// Package retention implements the daily pruner that deletes activity events
// and search evidence past their retention (RetentionService).
package retention

import (
	"context"
	"time"

	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/service"
)

// pruneInterval is how often the pruner runs.
const pruneInterval = 24 * time.Hour

// Worker runs RetentionService.Prune once at startup and then daily.
type Worker struct {
	svc *service.RetentionService
	log *logger.Logger
}

// New creates a new retention worker.
func New(svc *service.RetentionService, log *logger.Logger) *Worker {
	return &Worker{svc: svc, log: log}
}

// Run prunes once on startup, then on the prune cadence, until ctx is
// cancelled.
func (w *Worker) Run(ctx context.Context) {
	w.log.Info().Msg("retention pruner started")
	w.tick(ctx)

	ticker := time.NewTicker(pruneInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			w.log.Info().Msg("retention pruner stopped")
			return
		case <-ticker.C:
			w.tick(ctx)
		}
	}
}

func (w *Worker) tick(ctx context.Context) {
	counts, err := w.svc.Prune(ctx, time.Now())
	if err != nil {
		w.log.Error().Err(err).Msg("retention prune failed")
		return
	}
	ev := w.log.Info()
	for class, n := range counts.Events {
		ev = ev.Int64("events_"+class, n)
	}
	ev.Int64("search_releases", counts.SearchReleases).
		Int64("search_runs", counts.SearchRuns).
		Int64("indexer_outcomes", counts.IndexerOutcomes).
		Msg("retention prune")
}
