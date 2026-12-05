//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// holdInTx runs hold inside a transaction and keeps that transaction open, with
// whatever locks hold took, until the returned release is called. release
// commits and returns the transaction's error.
func holdInTx(t *testing.T, ctx context.Context, app *testapp.App, hold func(r *repo.Repository) error) (release func() error) {
	t.Helper()
	held := make(chan error, 1)
	commit := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- app.Repo.InTx(ctx, func(r *repo.Repository) error {
			if err := hold(r); err != nil {
				held <- err
				return err
			}
			held <- nil
			<-commit
			return nil
		})
	}()
	if err := <-held; err != nil {
		t.Fatalf("holding transaction: %v", err)
	}
	var released bool
	release = func() error {
		if released {
			return nil
		}
		released = true
		close(commit)
		return <-done
	}
	t.Cleanup(func() { _ = release() })
	return release
}

// withdrawBlockedBehind sends the withdrawal of requestID as token, waits until
// it is blocked on a row lock the holding transaction took, then commits that
// transaction and returns the withdrawal's response status.
func withdrawBlockedBehind(t *testing.T, app *testapp.App, pool *pgxpool.Pool, token string, requestID uuid.UUID, release func() error) int {
	t.Helper()
	ctx := context.Background()

	result := make(chan decisionResult, 1)
	go func() {
		result <- sendDecision(app, decision{token: token, path: "/api/v1/requests/" + requestID.String() + "/cancel"})
	}()

	deadline := time.Now().Add(15 * time.Second)
	for {
		var waiting int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`,
		).Scan(&waiting); err != nil {
			t.Fatalf("count lock waiters: %v", err)
		}
		if waiting >= 1 {
			break
		}
		select {
		case r := <-result:
			t.Fatalf("withdrawal finished (status %d, err %v) without waiting on the held transaction", r.status, r.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("withdrawal never blocked on the held transaction")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := release(); err != nil {
		t.Fatalf("commit held transaction: %v", err)
	}
	r := <-result
	if r.err != nil {
		t.Fatalf("withdrawal: %v", r.err)
	}
	return r.status
}

// REQ-CANCEL-008 — A withdrawal never overwrites a decision. A reviewer approves
// a pending request after the withdrawal read it as pending but before the
// withdrawal wrote: the withdrawal is a 409 and the approval stands.
func TestReqCancel008_WithdrawalRacingApprovalLeavesItApproved(t *testing.T) {
	t.Parallel()
	app, pool, ctx := reviewRaceApp(t)
	admin := adminUser(t, app, ctx)
	_, requesterToken := app.UserToken(t, ctx, "rita", "requester")

	req := createMovieRequest(t, app, requesterToken)
	if req.Status != string(model.RequestPending) {
		t.Fatalf("setup: request status = %q, want pending", req.Status)
	}

	release := holdInTx(t, ctx, app, func(r *repo.Repository) error {
		_, _, err := r.SetRequestApproved(ctx, req.ID, admin.ID)
		return err
	})
	if status := withdrawBlockedBehind(t, app, pool, requesterToken, req.ID, release); status != http.StatusConflict {
		t.Errorf("withdrawal status = %d, want 409", status)
	}

	var after model.Request
	app.GET(t, "/api/v1/requests/"+req.ID.String(), &after, http.StatusOK)
	if after.Status != string(model.RequestApproved) {
		t.Errorf("request status after the race = %q, want approved", after.Status)
	}
	if after.DecidedBy == nil || *after.DecidedBy != admin.ID {
		t.Errorf("decidedBy = %v, want the approver %s", after.DecidedBy, admin.ID)
	}
}

// REQ-CANCEL-008 — The same for a denial: a withdrawal racing a deny is a 409
// and the request stays denied, with its reason.
func TestReqCancel008_WithdrawalRacingDenialLeavesItDenied(t *testing.T) {
	t.Parallel()
	app, pool, ctx := reviewRaceApp(t)
	admin := adminUser(t, app, ctx)
	_, requesterToken := app.UserToken(t, ctx, "rita", "requester")

	req := createMovieRequest(t, app, requesterToken)
	if req.Status != string(model.RequestPending) {
		t.Fatalf("setup: request status = %q, want pending", req.Status)
	}

	reason := "not this one"
	release := holdInTx(t, ctx, app, func(r *repo.Repository) error {
		_, _, err := r.SetRequestDenied(ctx, req.ID, admin.ID, &reason)
		return err
	})
	if status := withdrawBlockedBehind(t, app, pool, requesterToken, req.ID, release); status != http.StatusConflict {
		t.Errorf("withdrawal status = %d, want 409", status)
	}

	var after model.Request
	app.GET(t, "/api/v1/requests/"+req.ID.String(), &after, http.StatusOK)
	if after.Status != string(model.RequestDenied) {
		t.Errorf("request status after the race = %q, want denied", after.Status)
	}
	if after.DeniedReason == nil || *after.DeniedReason != reason {
		t.Errorf("deniedReason = %v, want %q", after.DeniedReason, reason)
	}
}

// REQ-CANCEL-008 — A withdrawal never goes through on an available title. The
// file lands while the withdrawal is on its way: an import holding the
// tracking lock records the title's file, and the withdrawal, which must wait
// for that lock, then sees the title available and is a 409. The request stays
// spawned and the requester stays on the tracking.
func TestReqCancel008_WithdrawalRacingArrivalIsRefused(t *testing.T) {
	t.Parallel()
	app, pool, ctx := reviewRaceApp(t)
	_, library, _ := seedDefaults(t, app)
	rita, requesterToken := app.UserToken(t, ctx, "rita", "requester")

	req := createMovieRequest(t, app, requesterToken)
	app.POST(t, "/api/v1/requests/"+req.ID.String()+"/approve", nil, &req, http.StatusOK)
	if req.Status != string(model.RequestSpawned) || req.SpawnedTrackingID == nil {
		t.Fatalf("setup: request status = %q, tracking %v; want spawned", req.Status, req.SpawnedTrackingID)
	}
	trackingID := *req.SpawnedTrackingID
	item, err := app.Repo.GetMediaItemByTmdbIDAndType(ctx, spawnTmdbID, "movie")
	if err != nil {
		t.Fatalf("get media item: %v", err)
	}
	if st := titleStatusAs(t, app, requesterToken, "movie", spawnTmdbID); st.State == "available" {
		t.Fatalf("setup: title is already available")
	}

	release := holdInTx(t, ctx, app, func(r *repo.Repository) error {
		if _, err := r.LockTracking(ctx, trackingID); err != nil {
			return err
		}
		itemID := item.ID
		file, err := r.CreateFile(ctx, repo.CreateFileParams{
			ID:          uuid.New(),
			LibraryID:   library.ID,
			Path:        "The Matrix (1999)/The Matrix (1999).mkv",
			MediaItemID: &itemID,
		})
		if err != nil {
			return err
		}
		size := int64(1024)
		_, err = r.UpsertFileState(ctx, repo.UpsertFileStateParams{FileID: file.ID, Exists: true, SizeBytes: &size})
		return err
	})
	if status := withdrawBlockedBehind(t, app, pool, requesterToken, req.ID, release); status != http.StatusConflict {
		t.Errorf("withdrawal status = %d, want 409", status)
	}

	if st := titleStatusAs(t, app, requesterToken, "movie", spawnTmdbID); st.State != "available" {
		t.Fatalf("title state after the arrival = %q, want available", st.State)
	}
	var after model.Request
	app.GET(t, "/api/v1/requests/"+req.ID.String(), &after, http.StatusOK)
	if after.Status != string(model.RequestSpawned) {
		t.Errorf("request status after the race = %q, want spawned", after.Status)
	}
	var requesters []model.TrackingRequester
	app.GET(t, "/api/v1/tracking/"+trackingID.String()+"/requesters", &requesters, http.StatusOK)
	if len(requesters) != 1 || requesters[0].UserID != rita.ID {
		t.Errorf("requesters after refused withdrawal = %+v, want rita (%s) still on the tracking", requesters, rita.ID)
	}
}
