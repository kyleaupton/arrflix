package service

import (
	"context"
	"sort"
	"time"

	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/repo"
)

// Retention periods (specs/patterns/audit/README.md §Retention). They are
// constants: there is no settings page for them.
const (
	// RetentionRoutineEvents keeps routine automated outcomes, e.g.
	// search.completed.
	RetentionRoutineEvents = 90 * 24 * time.Hour
	// RetentionMilestoneEvents keeps milestones (grabbed, imported, …).
	RetentionMilestoneEvents = 365 * 24 * time.Hour
	// RetentionAuthenticationEvents keeps session lifecycle events.
	RetentionAuthenticationEvents = 365 * 24 * time.Hour

	// RetentionSupersededReleases keeps a run's releases this long after a
	// later run of the same want found something different.
	RetentionSupersededReleases = 30 * 24 * time.Hour
	// RetentionGrabbedReleases keeps the releases of a run that grabbed or
	// proposed its pick.
	RetentionGrabbedReleases = 90 * 24 * time.Hour
	// RetentionSearchRuns keeps search runs, except the run an unfulfilled
	// want's latest result is read from and a run a kept run repeats.
	RetentionSearchRuns = 90 * 24 * time.Hour
	// RetentionIndexerOutcomes keeps how each indexer answered each search.
	RetentionIndexerOutcomes = 30 * 24 * time.Hour
)

// eventRetention is how long each retention class keeps its events; a class
// absent from the map (Forever) is never pruned.
var eventRetention = map[activity.Retention]time.Duration{
	activity.RetentionRoutine:        RetentionRoutineEvents,
	activity.RetentionMilestone:      RetentionMilestoneEvents,
	activity.RetentionAuthentication: RetentionAuthenticationEvents,
}

// RetentionService deletes the activity events and search evidence that have
// outlived their retention.
type RetentionService struct {
	repo *repo.Repository
}

func NewRetentionService(r *repo.Repository) *RetentionService {
	return &RetentionService{repo: r}
}

// RetentionCounts is what one prune deleted.
type RetentionCounts struct {
	// Events is the number of activity events deleted, by retention class.
	Events          map[string]int64
	SearchReleases  int64
	SearchRuns      int64
	IndexerOutcomes int64
}

// kindsByRetention groups the registered event kinds by retention class.
// An unregistered kind is never pruned.
func kindsByRetention(events []activity.Event) map[activity.Retention][]string {
	out := map[activity.Retention][]string{}
	seen := map[string]bool{}
	for _, ev := range events {
		k := ev.Kind()
		if seen[k] {
			continue
		}
		seen[k] = true
		out[ev.Retention()] = append(out[ev.Retention()], k)
	}
	for c := range out {
		sort.Strings(out[c])
	}
	return out
}

// Prune deletes, as of now, every activity event past its kind's retention,
// search run releases past theirs, search runs older than
// RetentionSearchRuns, and indexer outcomes older than
// RetentionIndexerOutcomes.
func (s *RetentionService) Prune(ctx context.Context, now time.Time) (RetentionCounts, error) {
	counts := RetentionCounts{Events: map[string]int64{}}

	for class, kinds := range kindsByRetention(activity.Registered) {
		period, ok := eventRetention[class]
		if !ok {
			continue
		}
		n, err := s.repo.PruneActivityEvents(ctx, kinds, now.Add(-period))
		if err != nil {
			return counts, err
		}
		counts.Events[class.String()] = n
	}

	err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		n, err := r.PruneSearchRunReleases(ctx, now.Add(-RetentionSupersededReleases), now.Add(-RetentionGrabbedReleases))
		if err != nil {
			return err
		}
		counts.SearchReleases = n
		if counts.SearchRuns, err = r.PruneSearchRuns(ctx, now.Add(-RetentionSearchRuns)); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return counts, err
	}

	n, err := s.repo.PruneIndexerSearchOutcomes(ctx, now.Add(-RetentionIndexerOutcomes))
	if err != nil {
		return counts, err
	}
	counts.IndexerOutcomes = n
	return counts, nil
}
