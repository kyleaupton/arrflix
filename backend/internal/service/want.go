package service

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/repo"
)

// SearchNowInterval is the least time between two forced searches of one want
// (REQ-SEARCH-008). Scheduled searches don't count towards it.
const SearchNowInterval = 5 * time.Minute

// WantService is the user-driven write surface over a want's lifecycle: cancel,
// and asking for a search now.
type WantService struct {
	repo     *repo.Repository
	activity *ActivityService
}

func NewWantService(r *repo.Repository, a *ActivityService) *WantService {
	return &WantService{repo: r, activity: a}
}

// SearchNow brings a waiting want's next search forward to now, so the
// acquisition worker claims and searches it on its next poll; it never searches
// itself. Only a pending want with no hold can be searched now; any other state
// is a Conflict naming it, checked before the rate limit. At most one forced
// search per want is allowed every SearchNowInterval, counted from the want's
// last request, which is stored on the want so the limit survives a restart.
// Each accepted request records a search.requested event in the same
// transaction; a refused one records nothing.
//
// The want is row-locked for the decision. The worker's claim skips a locked
// want, and a request arriving while the claim holds the lock sees the want
// as searching once the claim commits, so a want being searched is never
// changed. Attempt count and last error are left to the search.
func (s *WantService) SearchNow(ctx context.Context, id uuid.UUID) (model.Want, error) {
	const op = "WantService.SearchNow"
	var out model.Want
	err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		want, err := r.LockWant(ctx, id) // 404 flows through
		if err != nil {
			return err
		}
		if err := searchNowRefusal(want); err != nil {
			return err.Op(op)
		}
		if err := searchNowLimit(want, time.Now()); err != nil {
			return err.Op(op)
		}

		updated, ok, err := r.RequestWantSearch(ctx, id)
		if err != nil {
			return err
		}
		if !ok {
			// The row lock makes this unreachable: the guard re-checks what
			// searchNowRefusal just accepted.
			return apperrors.Internalf("want %s changed under its lock", id).Op(op).NotRetryable()
		}

		var username string
		if p, ok := principal.From(ctx); ok && p.UserID != nil {
			user, err := r.GetUserByID(ctx, *p.UserID)
			if err != nil {
				return err
			}
			username = user.Username
		}
		if err := s.activity.Record(ctx, r, activity.SearchRequested{
			WantID:      updated.ID,
			MediaItemID: updated.MediaItemID,
			Username:    username,
		}); err != nil {
			return err
		}
		out = updated
		return nil
	})
	if err != nil {
		return model.Want{}, err
	}
	return out, nil
}

// searchNowRefusal is the Conflict a want's state gives a search-now request,
// or nil when the want is waiting to search: pending, with no hold.
func searchNowRefusal(w model.Want) *apperrors.Error {
	if w.Hold != nil {
		switch *w.Hold {
		case model.WantHoldNeedsPick:
			return apperrors.Conflictf("want %s is waiting for a manual pick", w.ID)
		case model.WantHoldProposed:
			return apperrors.Conflictf("want %s is waiting for approval of a proposed release", w.ID)
		default:
			return apperrors.Conflictf("want %s is held (%s)", w.ID, *w.Hold)
		}
	}
	switch model.WantStatus(w.Status) {
	case model.WantPending:
		return nil
	case model.WantSearching:
		return apperrors.Conflictf("want %s is already searching", w.ID)
	case model.WantGrabbed:
		return apperrors.Conflictf("want %s already has a release sent to the downloader", w.ID)
	case model.WantDownloading:
		return apperrors.Conflictf("want %s is downloading", w.ID)
	case model.WantImported:
		return apperrors.Conflictf("want %s is importing", w.ID)
	case model.WantAvailable:
		return apperrors.Conflictf("want %s is already available", w.ID)
	case model.WantFailed:
		return apperrors.Conflictf("want %s has failed", w.ID)
	case model.WantCanceled:
		return apperrors.Conflictf("want %s is cancelled", w.ID)
	default:
		return apperrors.Conflictf("want %s is %s, not waiting to search", w.ID, w.Status)
	}
}

// searchNowLimit is the Conflict a search-now request gets when the want's
// previous request was less than SearchNowInterval before now, naming when the
// next is allowed; nil otherwise.
func searchNowLimit(w model.Want, now time.Time) *apperrors.Error {
	if w.SearchRequestedAt == nil {
		return nil
	}
	next := w.SearchRequestedAt.Add(SearchNowInterval)
	if !now.Before(next) {
		return nil
	}
	// Rounded up to the second, so a client retrying at the stated time is
	// never refused.
	allowed := next.Add(time.Second - 1).Truncate(time.Second)
	return apperrors.Conflictf("want %s was searched on request less than %d minutes ago; the next search can be requested at %s",
		w.ID, int(SearchNowInterval/time.Minute), allowed.UTC().Format(time.RFC3339))
}

// CancelWant is the operator's stop: it flips the want's tracking to 'canceled'
// and stands the want down the way the last requester's withdrawal does
// (standDownWant). A want still searching, or whose job was never sent, is
// cancelled with that job; a want whose download was already handed to the
// downloader is left to finish and be imported (story 07). Stopping a transfer is
// the download job's own cancel. Returns the want as it stands afterwards.
// Idempotent on an already-canceled want; a conflict on a want already terminal
// for another reason ('available'/'failed').
func (s *WantService) CancelWant(ctx context.Context, id uuid.UUID) (model.Want, error) {
	var out model.Want
	err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		want, err := r.GetWant(ctx, id) // 404 flows through
		if err != nil {
			return err
		}
		// Tracking before want, the lock order withdrawal and the download
		// worker's releaseOrRetire use.
		if _, err := r.LockTracking(ctx, want.TrackingID); err != nil {
			return err
		}

		stood, canceled, err := standDownWant(ctx, r, id)
		if err != nil {
			return err
		}
		if !canceled && model.WantStatus(stood.Status).IsTerminal() {
			if stood.Status == string(model.WantCanceled) {
				out = stood // idempotent
				return nil
			}
			return apperrors.Conflictf("cannot cancel want in terminal state %q", stood.Status).
				Op("WantService.CancelWant")
		}

		// Mirror the stop onto the tracking so the UI shows "Canceled" and a
		// download left to finish isn't searched again if it fails.
		if _, err := r.SetTrackingState(ctx, stood.TrackingID, string(model.TrackingCanceled)); err != nil {
			return err
		}
		out = stood
		return nil
	})
	if err != nil {
		return model.Want{}, err
	}
	return out, nil
}

// cancelWantCascade cancels a non-terminal want, then cancels each of its active
// download jobs that no other live want still needs, with the job's pending
// import tasks. A season pack covering an episode someone still wants keeps
// running (REQ-CANCEL-002). The bool reports whether the want was cancelled:
// false means it was already terminal and nothing changed.
//
// r must be a transactional repo: the want, job and import-task writes commit
// together.
func cancelWantCascade(ctx context.Context, r *repo.Repository, wantID uuid.UUID) (model.Want, bool, error) {
	canceled, ok, err := r.CancelWant(ctx, wantID) // CAS: only from non-terminal
	if err != nil || !ok {
		return model.Want{}, false, err
	}

	jobs, err := r.ListActiveDownloadJobsByWant(ctx, wantID)
	if err != nil {
		return model.Want{}, false, err
	}
	for _, j := range jobs {
		live, err := r.CountLiveWantsForDownloadJob(ctx, j.ID)
		if err != nil {
			return model.Want{}, false, err
		}
		if live > 0 {
			continue
		}
		if _, err := cancelDownloadJob(ctx, r, j.ID); err != nil {
			// The job reached a terminal state between the list and the cancel;
			// its CAS matched 0 rows, surfaced as NotFound. That is the outcome
			// the cancel wanted.
			if apperrors.IsNotFound(err) {
				continue
			}
			return model.Want{}, false, err
		}
	}
	return canceled, true, nil
}

// standDownWant cancels a want nobody justifies any more (its last requester
// withdrew, or an operator stopped acquisition), unless its download is already
// committed: a want that is downloading or importing, or that has a job
// already handed to the downloader, is left to finish (REQ-CANCEL-004). A job
// still waiting to be sent ('created') is cancelled with its want. The bool
// reports whether the want was cancelled.
//
// The want and its jobs are row-locked before the decision, so a concurrent
// grab or download worker can't hand the job off between the check and the
// cancel. r must be a transactional repo.
func standDownWant(ctx context.Context, r *repo.Repository, wantID uuid.UUID) (model.Want, bool, error) {
	want, err := r.LockWant(ctx, wantID)
	if err != nil {
		return model.Want{}, false, err
	}
	switch model.WantStatus(want.Status) {
	case model.WantDownloading, model.WantImported:
		return want, false, nil
	}
	if model.WantStatus(want.Status).IsTerminal() {
		return want, false, nil
	}

	jobs, err := r.LockDownloadJobsByWant(ctx, wantID)
	if err != nil {
		return model.Want{}, false, err
	}
	for _, j := range jobs {
		if downloadJobHandedOff(j.Status) {
			return want, false, nil
		}
	}
	return cancelWantCascade(ctx, r, wantID)
}

// downloadJobHandedOff reports whether a download job's status means it was
// already given to the downloader: 'enqueued' onward, short of a failure or
// cancel.
func downloadJobHandedOff(status string) bool {
	switch status {
	case "enqueued", "downloading", "completed":
		return true
	default:
		return false
	}
}

// cancelDownloadJob cancels a download job and its pending import tasks, and
// returns the cancelled job. A job already terminal surfaces as NotFound from the
// CAS. r must be a transactional repo so the two writes commit together.
func cancelDownloadJob(ctx context.Context, r *repo.Repository, jobID uuid.UUID) (model.DownloadJob, error) {
	job, err := r.CancelDownloadJob(ctx, jobID)
	if err != nil {
		return model.DownloadJob{}, err
	}
	return job, r.CancelPendingImportTasksForJob(ctx, jobID)
}
