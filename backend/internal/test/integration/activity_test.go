//go:build integration

package integration

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
)

// testEvent is a test-only event kind; no producer exists in this package's
// scope to record a real one.
type testEvent struct {
	kind     string
	subjects []model.ActivitySubject
	data     any
}

func (e testEvent) Kind() string                      { return e.kind }
func (e testEvent) Retention() activity.Retention     { return activity.RetentionRoutine }
func (e testEvent) Summary() string                   { return "test event " + e.kind }
func (e testEvent) Subjects() []model.ActivitySubject { return e.subjects }
func (e testEvent) Data() any                         { return e.data }
func (e testEvent) Evidence() *model.EvidenceRef      { return nil }

func libraryEvent(kind, libraryID string) testEvent {
	return testEvent{kind: kind, subjects: []model.ActivitySubject{activity.Primary(activity.SubjectLibrary, libraryID)}}
}

func newActivity(t *testing.T) (*service.ActivityService, *repo.Repository) {
	t.Helper()
	r := repo.New(dbtest.New(t))
	return service.NewActivityService(r), r
}

// record writes events in one transaction under ctx's principal.
func record(t *testing.T, ctx context.Context, svc *service.ActivityService, r *repo.Repository, evs ...activity.Event) {
	t.Helper()
	if err := r.InTx(ctx, func(tx *repo.Repository) error {
		for _, ev := range evs {
			if err := svc.Record(ctx, tx, ev); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("record: %v", err)
	}
}

func countActivityRows(t *testing.T, ctx context.Context, r *repo.Repository) (events, subjects int) {
	t.Helper()
	if err := r.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM activity_event), (SELECT count(*) FROM activity_event_subject)`).
		Scan(&events, &subjects); err != nil {
		t.Fatalf("count activity rows: %v", err)
	}
	return events, subjects
}

func listAll(t *testing.T, ctx context.Context, svc *service.ActivityService, f service.ActivityFilter) []model.ActivityEvent {
	t.Helper()
	page, err := svc.List(ctx, f)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	return page.Events
}

func kinds(evs []model.ActivityEvent) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Kind
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestActivity_RollbackLeavesNoRows(t *testing.T) {
	t.Parallel()
	svc, r := newActivity(t)
	ctx := principal.With(context.Background(), principal.Anonymous("ua"))

	err := r.InTx(ctx, func(tx *repo.Repository) error {
		ev := testEvent{kind: "test.rolled_back", subjects: []model.ActivitySubject{
			activity.Primary(activity.SubjectLibrary, "l1"),
			activity.Related(activity.SubjectDownloader, "d1"),
		}}
		if err := svc.Record(ctx, tx, ev); err != nil {
			return err
		}
		return apperrors.Conflictf("change failed after its event was recorded")
	})
	if !apperrors.IsConflict(err) {
		t.Fatalf("InTx error = %v, want the callback's conflict", err)
	}
	if e, s := countActivityRows(t, ctx, r); e != 0 || s != 0 {
		t.Fatalf("after rollback: %d events, %d subjects; want none", e, s)
	}
}

func TestActivity_RecordWithoutPrincipalFails(t *testing.T) {
	t.Parallel()
	svc, r := newActivity(t)
	ctx := context.Background()

	err := r.InTx(ctx, func(tx *repo.Repository) error {
		if _, err := tx.CreateUser(ctx, repo.CreateUserParams{Email: "x@test.local", Username: "x", IsActive: true}); err != nil {
			return err
		}
		return svc.Record(ctx, tx, libraryEvent("test.no_principal", "l1"))
	})
	if !apperrors.IsInternal(err) {
		t.Fatalf("error = %v, want Internal", err)
	}
	if _, err := r.GetUserByLogin(ctx, "x"); !apperrors.IsNotFound(err) {
		t.Fatalf("the change before Record was committed: %v", err)
	}
	if e, _ := countActivityRows(t, ctx, r); e != 0 {
		t.Fatalf("%d events written without a principal", e)
	}
}

func TestActivity_RecordOutsideTransactionFails(t *testing.T) {
	t.Parallel()
	svc, r := newActivity(t)
	ctx := principal.With(context.Background(), principal.Anonymous("ua"))

	if err := svc.Record(ctx, r, libraryEvent("test.no_tx", "l1")); !apperrors.IsInternal(err) {
		t.Fatalf("error = %v, want Internal", err)
	}
	if e, _ := countActivityRows(t, ctx, r); e != 0 {
		t.Fatalf("%d events written outside a transaction", e)
	}
}

func TestActivity_InvalidSubjectsFail(t *testing.T) {
	t.Parallel()
	svc, r := newActivity(t)
	ctx := principal.With(context.Background(), principal.Anonymous("ua"))

	err := r.InTx(ctx, func(tx *repo.Repository) error {
		return svc.Record(ctx, tx, testEvent{kind: "test.no_primary", subjects: []model.ActivitySubject{
			activity.Related(activity.SubjectLibrary, "l1"),
		}})
	})
	if !apperrors.IsInternal(err) {
		t.Fatalf("error = %v, want Internal", err)
	}
}

func TestActivity_Attribution(t *testing.T) {
	t.Parallel()
	svc, r := newActivity(t)
	bg := context.Background()

	user := newNotifUser(t, bg, r, "actor@test.local")
	ua := "Mozilla/5.0 (iPhone)"
	named, err := r.CreateSession(bg, repo.CreateSessionParams{UserID: user.ID, RefreshHash: []byte("a"), UserAgent: &ua})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Pool.Exec(bg, `UPDATE user_session SET label = 'Kitchen iPad' WHERE id = $1`, named.ID); err != nil {
		t.Fatal(err)
	}
	unnamed, err := r.CreateSession(bg, repo.CreateSessionParams{UserID: user.ID, RefreshHash: []byte("b"), UserAgent: &ua})
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		p     model.Principal
		check func(t *testing.T, e model.ActivityEvent)
	}{
		{"session with a label", principal.Session(user.ID, named.ID, ua), func(t *testing.T, e model.ActivityEvent) {
			if e.ActorUserID == nil || *e.ActorUserID != user.ID || e.ActorLabel == nil || *e.ActorLabel != user.Username {
				t.Errorf("actor = %v / %v", e.ActorUserID, e.ActorLabel)
			}
			if e.ViaCredential != model.CredentialSession || e.ViaCredentialID == nil || *e.ViaCredentialID != named.ID {
				t.Errorf("credential = %s %v", e.ViaCredential, e.ViaCredentialID)
			}
			if e.ViaCredentialLabel == nil || *e.ViaCredentialLabel != "Kitchen iPad" {
				t.Errorf("credential label = %v", e.ViaCredentialLabel)
			}
			if e.ViaDoor != model.DoorWeb || e.ViaClient == nil || *e.ViaClient != ua {
				t.Errorf("door/client = %s %v", e.ViaDoor, e.ViaClient)
			}
		}},
		{"session without a label", principal.Session(user.ID, unnamed.ID, ua), func(t *testing.T, e model.ActivityEvent) {
			if e.ViaCredentialLabel != nil {
				t.Errorf("credential label = %q, want NULL", *e.ViaCredentialLabel)
			}
			if e.ViaClient == nil || *e.ViaClient != ua {
				t.Errorf("client = %v, want the User-Agent", e.ViaClient)
			}
		}},
		{"anonymous", principal.Anonymous(ua), func(t *testing.T, e model.ActivityEvent) {
			if e.ActorUserID != nil || e.ActorLabel != nil || e.ViaCredentialID != nil || e.ViaCredentialLabel != nil {
				t.Errorf("anonymous carries an actor or credential: %+v", e)
			}
			if e.ViaCredential != model.CredentialNone || e.ViaDoor != model.DoorWeb {
				t.Errorf("credential/door = %s/%s", e.ViaCredential, e.ViaDoor)
			}
		}},
		{"system", principal.System("import-worker"), func(t *testing.T, e model.ActivityEvent) {
			if e.ActorUserID != nil || e.ActorLabel != nil || e.ViaCredentialID != nil {
				t.Errorf("system carries an actor or credential id: %+v", e)
			}
			if e.ViaCredential != model.CredentialSystem || e.ViaDoor != model.DoorSystem ||
				e.ViaClient == nil || *e.ViaClient != "import-worker" {
				t.Errorf("credential/door/client = %s/%s/%v", e.ViaCredential, e.ViaDoor, e.ViaClient)
			}
		}},
	}
	for i, tc := range cases {
		libID := uuid.NewString()
		ctx := principal.With(bg, tc.p)
		record(t, ctx, svc, r, testEvent{
			kind: "test.attributed",
			subjects: []model.ActivitySubject{
				activity.Primary(activity.SubjectLibrary, libID),
				activity.Related(activity.SubjectDownloader, "d1"),
			},
			data: map[string]int{"case": i},
		})
		evs := listAll(t, bg, svc, service.ActivityFilter{SubjectType: activity.SubjectLibrary, SubjectID: libID})
		if len(evs) != 1 {
			t.Fatalf("%s: %d events for the subject, want 1", tc.name, len(evs))
		}
		e := evs[0]
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, e)
			if e.Summary != "test event test.attributed" || string(e.Data) == "{}" {
				t.Errorf("summary/data = %q / %s", e.Summary, e.Data)
			}
			if len(e.Subjects) != 2 || e.Subjects[0].Role != model.ActivitySubjectPrimary ||
				e.Subjects[0].ID != libID || e.Subjects[1].Type != activity.SubjectDownloader {
				t.Errorf("subjects = %+v", e.Subjects)
			}
		})
	}
}

func TestActivity_List(t *testing.T) {
	t.Parallel()
	svc, r := newActivity(t)
	bg := context.Background()

	alice := newNotifUser(t, bg, r, "alice@test.local")
	bob := newNotifUser(t, bg, r, "bob@test.local")
	aliceSess, err := r.CreateSession(bg, repo.CreateSessionParams{UserID: alice.ID, RefreshHash: []byte("a")})
	if err != nil {
		t.Fatal(err)
	}
	bobSess, err := r.CreateSession(bg, repo.CreateSessionParams{UserID: bob.ID, RefreshHash: []byte("b")})
	if err != nil {
		t.Fatal(err)
	}
	asAlice := principal.With(bg, principal.Session(alice.ID, aliceSess.ID, ""))
	asBob := principal.With(bg, principal.Session(bob.ID, bobSess.ID, ""))

	// Written in this order; several share one transaction.
	record(t, asAlice, svc, r, libraryEvent("library.created", "lib-a"))
	record(t, asBob, svc, r,
		libraryEvent("library.updated", "lib-a"),
		libraryEvent("downloader.created", "lib-b"),
		libraryEvent("library.deleted", "lib-b"),
	)
	record(t, asAlice, svc, r, libraryEvent("routing_rule.updated", "lib-a"))

	newestFirst := []string{"routing_rule.updated", "library.deleted", "downloader.created", "library.updated", "library.created"}
	all := listAll(t, bg, svc, service.ActivityFilter{})
	if got := kinds(all); !equalStrings(got, newestFirst) {
		t.Fatalf("all = %v, want %v", got, newestFirst)
	}

	t.Run("by subject", func(t *testing.T) {
		got := kinds(listAll(t, bg, svc, service.ActivityFilter{SubjectType: activity.SubjectLibrary, SubjectID: "lib-a"}))
		if want := []string{"routing_rule.updated", "library.updated", "library.created"}; !equalStrings(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
	t.Run("by actor", func(t *testing.T) {
		got := kinds(listAll(t, bg, svc, service.ActivityFilter{ActorUserID: &bob.ID}))
		if want := []string{"library.deleted", "downloader.created", "library.updated"}; !equalStrings(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
	t.Run("by kind prefix", func(t *testing.T) {
		// "_" is literal, not a LIKE wildcard.
		got := kinds(listAll(t, bg, svc, service.ActivityFilter{KindPrefix: "library."}))
		if want := []string{"library.deleted", "library.updated", "library.created"}; !equalStrings(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
		if got := listAll(t, bg, svc, service.ActivityFilter{KindPrefix: "routing_"}); len(got) != 1 {
			t.Errorf("routing_ matched %d events, want 1", len(got))
		}
	})
	t.Run("by time range", func(t *testing.T) {
		pivot := all[3].OccurredAt // library.updated, the first of bob's batch
		got := kinds(listAll(t, bg, svc, service.ActivityFilter{From: &pivot}))
		if want := newestFirst[:4]; !equalStrings(got, want) {
			t.Errorf("from: got %v, want %v", got, want)
		}
		got = kinds(listAll(t, bg, svc, service.ActivityFilter{Before: &pivot}))
		if want := newestFirst[4:]; !equalStrings(got, want) {
			t.Errorf("before: got %v, want %v", got, want)
		}
	})
	t.Run("filters combine", func(t *testing.T) {
		got := kinds(listAll(t, bg, svc, service.ActivityFilter{ActorUserID: &bob.ID, KindPrefix: "library.",
			SubjectType: activity.SubjectLibrary, SubjectID: "lib-b"}))
		if want := []string{"library.deleted"}; !equalStrings(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
	t.Run("pages without gaps or repeats", func(t *testing.T) {
		var got []string
		cursor := ""
		for pages := 0; ; pages++ {
			if pages > 5 {
				t.Fatal("paging did not terminate")
			}
			page, err := svc.List(bg, service.ActivityFilter{Limit: 2, Cursor: cursor})
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, kinds(page.Events)...)
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
		if !equalStrings(got, newestFirst) {
			t.Errorf("paged = %v, want %v", got, newestFirst)
		}
	})
	t.Run("bad cursor", func(t *testing.T) {
		if _, err := svc.List(bg, service.ActivityFilter{Cursor: "not-a-cursor"}); !apperrors.IsValidation(err) {
			t.Errorf("error = %v, want Validation", err)
		}
	})
}
