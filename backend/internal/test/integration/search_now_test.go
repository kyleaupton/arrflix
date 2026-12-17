//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/activity"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	acquisitionworker "github.com/kyleaupton/arrflix/internal/jobs/acquisition"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

func searchNowPath(id uuid.UUID) string {
	return "/api/v1/wants/" + id.String() + "/search-now"
}

// searchNow asks for the want to be searched now as the admin and expects it
// to be accepted.
func searchNow(t *testing.T, app *testapp.App, id uuid.UUID) model.Want {
	t.Helper()
	var out model.Want
	app.POST(t, searchNowPath(id), nil, &out, http.StatusOK)
	return out
}

// searchNowRefused asks for the want to be searched now as the admin and
// expects a 409, returning its problem details.
func searchNowRefused(t *testing.T, app *testapp.App, id uuid.UUID) apperrors.ProblemDetails {
	t.Helper()
	var pd apperrors.ProblemDetails
	app.POST(t, searchNowPath(id), nil, &pd, http.StatusConflict)
	return pd
}

// searchRequestedEvents lists the want's search.requested events, newest first.
func searchRequestedEvents(t *testing.T, app *testapp.App, wantID uuid.UUID) []model.ActivityEvent {
	t.Helper()
	page, err := app.Services.Activity.List(context.Background(), service.ActivityFilter{
		SubjectType: activity.SubjectWant,
		SubjectID:   wantID.String(),
		KindPrefix:  activity.KindSearchRequested,
		Limit:       200,
	})
	if err != nil {
		t.Fatalf("list activity: %v", err)
	}
	return page.Events
}

// backdateSearchRequest moves the want's last forced search back by d, as if
// it had been asked for that long ago.
func backdateSearchRequest(t *testing.T, e *historyEnv, d time.Duration) {
	t.Helper()
	if _, err := e.app.Pool.Exec(e.ctx,
		`UPDATE want SET search_requested_at = search_requested_at - make_interval(secs => $2) WHERE id = $1`,
		e.want.ID, d.Seconds()); err != nil {
		t.Fatalf("backdate search request: %v", err)
	}
}

// deferWant pushes the want's next scheduled search d into the future.
func deferWant(t *testing.T, e *historyEnv, d time.Duration) model.Want {
	t.Helper()
	w, ok, err := e.app.Repo.DeferPendingWant(e.ctx, e.want.ID, time.Now().Add(d))
	if err != nil || !ok {
		t.Fatalf("defer want: ok=%v err=%v", ok, err)
	}
	return w
}

// scheduledSearch claims and searches the want, then reschedules it an hour
// out, as the acquisition worker does after a search that found nothing.
func scheduledSearch(t *testing.T, e *historyEnv) {
	t.Helper()
	claimWant(t, e.ctx, e.app.Repo, e.want.ID)
	e.mustSearch(t)
	if _, ok, err := e.app.Repo.RescheduleWantRecheck(e.ctx, repo.ScheduleWantRetryParams{
		ID: e.want.ID, NextRunAt: time.Now().Add(time.Hour),
	}); err != nil || !ok {
		t.Fatalf("reschedule: ok=%v err=%v", ok, err)
	}
}

func (e *historyEnv) searchRuns(t *testing.T) int {
	return e.count(t, `SELECT count(*) FROM search_run WHERE want_id = $1`, e.want.ID)
}

// TestReqSearch008_OperatorCanAskForAWantToBeSearchedNow — REQ-SEARCH-008: a
// user must be able to ask the system to look again now, subject to a rate
// limit. A pending want whose next search is hours away isn't searched by a
// running acquisition worker; once an operator asks for a search, the worker
// claims it, searches it, and the run appears in the want's search history.
func TestReqSearch008_OperatorCanAskForAWantToBeSearchedNow(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)
	deferWant(t, e, 6*time.Hour)

	log := logger.New(true)
	w := acquisitionworker.NewWithConfig(e.app.Repo, e.svc, service.NewSchedulerService(e.app.Repo, log), log, nil, nil, retryTestConfig())
	defer runWorker(t, e.ctx, w)()

	// Many poll intervals pass without the deferred want being claimed.
	time.Sleep(300 * time.Millisecond)
	if n := e.searchRuns(t); n != 0 {
		t.Fatalf("search runs before the request = %d, want 0 (next search is hours away)", n)
	}

	got := searchNow(t, e.app, e.want.ID)
	if got.Status != string(model.WantPending) {
		t.Errorf("returned status = %q, want pending (the request doesn't wait for the search)", got.Status)
	}
	if got.NextRunAt.After(time.Now()) {
		t.Errorf("returned nextRunAt = %v, want due now", got.NextRunAt)
	}
	if got.SearchRequestedAt == nil {
		t.Errorf("returned searchRequestedAt is nil, want the request time")
	}

	deadline := time.Now().Add(10 * time.Second)
	for e.searchRuns(t) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no search run within the deadline after asking for a search")
		}
		time.Sleep(20 * time.Millisecond)
	}

	h := e.history(t)
	if h.Latest == nil || h.Summary.SearchCount != 1 {
		t.Fatalf("search history = %+v, want one run", h.Summary)
	}
	if h.Latest.Run.Outcome != model.SearchOutcomeNothingFound {
		t.Errorf("latest outcome = %q, want nothing_found", h.Latest.Run.Outcome)
	}
	// The worker reschedules it as usual after finding nothing.
	deadline = time.Now().Add(10 * time.Second)
	for {
		cur, err := e.app.Repo.GetWant(e.ctx, e.want.ID)
		if err != nil {
			t.Fatalf("get want: %v", err)
		}
		if cur.Status == string(model.WantPending) && cur.NextRunAt.After(time.Now()) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("want after search = %s next %v, want pending with a later search scheduled", cur.Status, cur.NextRunAt)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// At most one forced search per want every 5 minutes: a second request within
// the window is refused naming when the next is allowed; one after it is
// accepted.
func TestSearchNow_RateLimited(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)
	deferWant(t, e, 6*time.Hour)

	first := searchNow(t, e.app, e.want.ID)
	if first.SearchRequestedAt == nil {
		t.Fatal("searchRequestedAt not set")
	}

	pd := searchNowRefused(t, e.app, e.want.ID)
	next := first.SearchRequestedAt.Add(service.SearchNowInterval).Add(time.Second - 1).Truncate(time.Second)
	if !strings.Contains(pd.Detail, next.UTC().Format(time.RFC3339)) {
		t.Errorf("refusal detail = %q, want it to name %s", pd.Detail, next.UTC().Format(time.RFC3339))
	}

	backdateSearchRequest(t, e, 4*time.Minute)
	searchNowRefused(t, e.app, e.want.ID)

	backdateSearchRequest(t, e, 2*time.Minute)
	searchNow(t, e.app, e.want.ID)

	if n := len(searchRequestedEvents(t, e.app, e.want.ID)); n != 2 {
		t.Errorf("search.requested events = %d, want 2 (refusals record nothing)", n)
	}
}

// A scheduled search doesn't count towards the limit: a want just searched by
// the worker can still be searched now.
func TestSearchNow_ScheduledSearchDoesNotBlock(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)

	scheduledSearch(t, e)

	searchNow(t, e.app, e.want.ID)
}

// A want already due can be searched now; the request is recorded and counts
// towards the limit.
func TestSearchNow_AlreadyDue(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)
	if e.want.NextRunAt.After(time.Now()) {
		t.Fatalf("seeded want not due: %v", e.want.NextRunAt)
	}

	searchNow(t, e.app, e.want.ID)
	if n := len(searchRequestedEvents(t, e.app, e.want.ID)); n != 1 {
		t.Errorf("search.requested events = %d, want 1", n)
	}
	searchNowRefused(t, e.app, e.want.ID)
}

// Only a want waiting to search can be searched now. Every other state is a
// Conflict naming it, checked before the limit, and changes nothing.
func TestSearchNow_RefusedStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status string
		hold   *string
		says   string
	}{
		{"pending", ptr(model.WantHoldNeedsPick), "manual pick"},
		{"searching", ptr(model.WantHoldProposed), "approval"},
		{"searching", nil, "already searching"},
		{"grabbed", nil, "sent to the downloader"},
		{"downloading", nil, "downloading"},
		{"imported", nil, "importing"},
		{"available", nil, "already available"},
		{"failed", nil, "failed"},
		{"canceled", nil, "cancelled"},
	} {
		name := tc.status
		if tc.hold != nil {
			name += "/" + *tc.hold
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newHistoryEnv(t)
			// A recent request too, so the state must win over the limit.
			if _, err := e.app.Pool.Exec(e.ctx,
				`UPDATE want SET status = $2, hold = $3, search_requested_at = now(), next_run_at = now() + interval '6 hours' WHERE id = $1`,
				e.want.ID, tc.status, tc.hold); err != nil {
				t.Fatalf("set want state: %v", err)
			}
			before, err := e.app.Repo.GetWant(e.ctx, e.want.ID)
			if err != nil {
				t.Fatalf("get want: %v", err)
			}

			pd := searchNowRefused(t, e.app, e.want.ID)
			if !strings.Contains(pd.Detail, tc.says) {
				t.Errorf("refusal detail = %q, want it to say %q", pd.Detail, tc.says)
			}

			after, err := e.app.Repo.GetWant(e.ctx, e.want.ID)
			if err != nil {
				t.Fatalf("get want: %v", err)
			}
			if !after.NextRunAt.Equal(before.NextRunAt) || after.Status != before.Status {
				t.Errorf("refused request changed the want: %s %v → %s %v", before.Status, before.NextRunAt, after.Status, after.NextRunAt)
			}
			if n := len(searchRequestedEvents(t, e.app, e.want.ID)); n != 0 {
				t.Errorf("search.requested events = %d, want none for a refused request", n)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// The event names who asked, and is recorded for each accepted request even
// when the search it causes repeats the previous result (which records no
// search.completed). A refused request records nothing.
func TestSearchNow_RecordsWhoAsked(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)

	scheduledSearch(t, e)
	if n := e.searchEvents(t); n != 1 {
		t.Fatalf("search.completed events after first search = %d, want 1", n)
	}

	searchNow(t, e.app, e.want.ID)
	scheduledSearch(t, e)
	if n := e.searchEvents(t); n != 1 {
		t.Fatalf("search.completed events after a repeated result = %d, want still 1", n)
	}

	events := searchRequestedEvents(t, e.app, e.want.ID)
	if len(events) != 1 {
		t.Fatalf("search.requested events = %d, want 1", len(events))
	}
	ev := events[0]
	admin, err := e.app.Repo.GetUserByLogin(e.ctx, "admin")
	if err != nil {
		t.Fatalf("get admin: %v", err)
	}
	if ev.ActorUserID == nil || *ev.ActorUserID != admin.ID || str(ev.ActorLabel) != "admin" {
		t.Errorf("actor = %v %q, want the admin", ev.ActorUserID, str(ev.ActorLabel))
	}
	if ev.Summary != "admin asked for a search" {
		t.Errorf("summary = %q, want %q", ev.Summary, "admin asked for a search")
	}
	subjects := map[model.ActivitySubject]bool{}
	for _, s := range ev.Subjects {
		subjects[s] = true
	}
	if !subjects[activity.Primary(activity.SubjectWant, e.want.ID.String())] ||
		!subjects[activity.Related(activity.SubjectMediaItem, e.want.MediaItemID.String())] {
		t.Errorf("subjects = %+v, want the want primary and its media item related", ev.Subjects)
	}

	searchNowRefused(t, e.app, e.want.ID)
	if n := len(searchRequestedEvents(t, e.app, e.want.ID)); n != 1 {
		t.Errorf("search.requested events after a refusal = %d, want still 1", n)
	}

	backdateSearchRequest(t, e, 6*time.Minute)
	searchNow(t, e.app, e.want.ID)
	if n := len(searchRequestedEvents(t, e.app, e.want.ID)); n != 2 {
		t.Errorf("search.requested events = %d, want 2", n)
	}
}

// Two requests at the same moment: one is accepted, the other refused by the
// limit, and one event is recorded.
func TestSearchNow_ConcurrentRequests(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)
	deferWant(t, e, 6*time.Hour)

	var wg sync.WaitGroup
	codes := make([]int, 2)
	start := make(chan struct{})
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			codes[i] = e.app.Status(t, e.app.Token, http.MethodPost, searchNowPath(e.want.ID), nil)
		}()
	}
	close(start)
	wg.Wait()

	ok, conflict := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
			conflict++
		}
	}
	if ok != 1 || conflict != 1 {
		t.Errorf("statuses = %v, want one 200 and one 409", codes)
	}
	if n := len(searchRequestedEvents(t, e.app, e.want.ID)); n != 1 {
		t.Errorf("search.requested events = %d, want 1", n)
	}
}

// A request that arrives while the worker's claim holds the want waits for the
// claim and is refused as already searching; the claimed want is untouched.
func TestSearchNow_RacesTheWorkerClaim(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)

	tx, err := e.app.Pool.Begin(e.ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(e.ctx) }()
	// The claim's lock and flip, held open.
	if _, err := tx.Exec(e.ctx,
		`UPDATE want SET status = 'searching', updated_at = now() WHERE id = $1 AND status = 'pending'`, e.want.ID); err != nil {
		t.Fatalf("claim: %v", err)
	}

	done := make(chan apperrors.ProblemDetails, 1)
	go func() {
		var pd apperrors.ProblemDetails
		e.app.DoAs(t, e.app.Token, http.MethodPost, searchNowPath(e.want.ID), nil, &pd, -1)
		done <- pd
	}()
	select {
	case pd := <-done:
		t.Fatalf("request finished while the claim held the want: %+v", pd)
	case <-time.After(200 * time.Millisecond):
	}
	if err := tx.Commit(e.ctx); err != nil {
		t.Fatalf("commit claim: %v", err)
	}

	pd := <-done
	if pd.Status != http.StatusConflict || !strings.Contains(pd.Detail, "already searching") {
		t.Errorf("response = %+v, want 409 already searching", pd)
	}
	cur, err := e.app.Repo.GetWant(e.ctx, e.want.ID)
	if err != nil {
		t.Fatalf("get want: %v", err)
	}
	if cur.Status != string(model.WantSearching) || cur.SearchRequestedAt != nil {
		t.Errorf("claimed want = %s requested %v, want searching and untouched", cur.Status, cur.SearchRequestedAt)
	}
	if n := len(searchRequestedEvents(t, e.app, e.want.ID)); n != 0 {
		t.Errorf("search.requested events = %d, want none", n)
	}
}

func TestSearchNow_UnknownWant(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	app.POST(t, searchNowPath(uuid.New()), nil, nil, http.StatusNotFound)
}

// Asking for a search needs jobs.manage, which a requester doesn't hold.
func TestSearchNow_RequesterForbidden(t *testing.T) {
	t.Parallel()
	e := newHistoryEnv(t)
	_, token := e.app.UserToken(t, e.ctx, "rita", "requester")
	e.app.POSTAs(t, token, searchNowPath(e.want.ID), nil, nil, http.StatusForbidden)
	if n := len(searchRequestedEvents(t, e.app, e.want.ID)); n != 0 {
		t.Errorf("search.requested events = %d, want none", n)
	}
}
