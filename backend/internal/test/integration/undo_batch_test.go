//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// These batches hold several writes, with other people's writes in between.

// REQ-MCP-008 — A rule someone else changed between two of the batch's writes
// is never put back to before their change.
func TestReqMCP008_AChangeInTheMiddleOfABatchBlocksUndo(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	a, b, _ := undoRules(t, app)
	rename := func(id uuid.UUID, name string) uuid.UUID {
		app.PUT(t, "/api/v1/routing/rules/"+id.String(), makeRoutingRuleBody(name, resolutionCondition("2160p")), nil, http.StatusOK)
		return lastBatch(t, app, activity.SubjectRoutingRule, id.String())
	}

	batch := rename(a.ID, "a1")
	other := rename(b.ID, "b1")
	rename(a.ID, "someone else's")
	last := rename(a.ID, "a2")
	mergeBatches(t, app, batch, other, last)

	before, events := ruleSnap(t, app, a.ID), eventTotal(t, app)
	wantDetail(t, undoRefused(t, app, batch, http.StatusConflict), `routing rule "a2"`, "in the middle of the batch", "admin")
	sameSnapshot(t, "rule after a refused undo", ruleSnap(t, app, a.ID), before)
	if n := eventTotal(t, app); n != events {
		t.Errorf("a refused undo recorded %d events", n-events)
	}
}

// REQ-MCP-008 — The tier grid is undone cell by cell, so a cell someone else
// bound between two of the batch's writes keeps their profile.
func TestReqMCP008_UndoLeavesATierBoundInTheMiddle(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	hd, uhd, other := qaCreateProfile(t, app, "HD", nil), qaCreateProfile(t, app, "UHD", nil), qaCreateProfile(t, app, "Other", nil)
	bind := func(tier string, p uuid.UUID) uuid.UUID {
		app.PUT(t, "/api/v1/quality-tiers", map[string]any{"tier": tier, "domain": "movie", "profileId": p}, nil, http.StatusOK)
		return lastBatch(t, app, activity.SubjectTierBindings, "all")
	}
	bind("HD", hd.ID)
	bind("4K", hd.ID)

	batch := bind("HD", uhd.ID)
	bind("4K", other.ID)
	last := bind("HD", other.ID)
	mergeBatches(t, app, batch, last)

	undoBatch(t, app, batch)
	sameSnapshot(t, "tier grid", tierSnap(t, app), configmanifest.Snapshot{"HD/movie": hd.ID.String(), "4K/movie": other.ID.String()})
}

// REQ-MCP-008 — Template names are unique, so undoing a batch that reused a
// name has to free it first. Undoing the undo redoes the batch.
func TestReqMCP008_UndoReusedTemplateNames(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	put := func(id uuid.UUID, name string, isDefault bool) uuid.UUID {
		app.PUT(t, "/api/v1/name-templates/"+id.String(), raTemplateBody(name, "{{.Media.Title}}", isDefault), nil, http.StatusOK)
		return lastBatch(t, app, activity.SubjectNameTemplate, id.String())
	}

	t.Run("replaced", func(t *testing.T) {
		old := raCreateTemplate(t, app, "Plex", false)
		oldSnap := templateSnap(t, app, old.ID)
		app.DELETE(t, "/api/v1/name-templates/"+old.ID.String(), http.StatusNoContent)
		batch := lastBatch(t, app, activity.SubjectNameTemplate, old.ID.String())
		created := raCreateTemplate(t, app, "plex", false)
		mergeBatches(t, app, batch, lastBatch(t, app, activity.SubjectNameTemplate, created.ID.String()))

		undone := undoBatch(t, app, batch)
		sameSnapshot(t, "the replaced template", templateSnap(t, app, old.ID), oldSnap)
		app.GET(t, "/api/v1/name-templates/"+created.ID.String(), nil, http.StatusNotFound)
		undoBatch(t, app, undone.BatchID)
		app.GET(t, "/api/v1/name-templates/"+old.ID.String(), nil, http.StatusNotFound)
		app.GET(t, "/api/v1/name-templates/"+created.ID.String(), nil, http.StatusOK)
	})

	t.Run("swapped, with the default", func(t *testing.T) {
		one, two := raCreateTemplate(t, app, "One", true), raCreateTemplate(t, app, "Two", false)
		oneSnap, twoSnap := templateSnap(t, app, one.ID), templateSnap(t, app, two.ID)
		batch := put(one.ID, "Temporary", true)
		mergeBatches(t, app, batch, put(two.ID, "One", true))
		mergeBatches(t, app, batch, put(one.ID, "Two", false))

		undoBatch(t, app, batch)
		sameSnapshot(t, "One", templateSnap(t, app, one.ID), oneSnap)
		sameSnapshot(t, "Two", templateSnap(t, app, two.ID), twoSnap)
	})
}

// REQ-MCP-006 — Writes made one after another can share a batch, which only the
// token that started it may add to, and not once it has been undone.
func TestReqMCP006_JoiningABatch(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	admin := adminID(t, app)
	mine := principal.With(t.Context(), principal.Token(admin, mcpToken(t, app, admin, model.APITokenPresetRules).ID, model.DoorMCP, "test"))
	another := principal.With(t.Context(), principal.Token(admin, mcpToken(t, app, admin, model.APITokenPresetFull).ID, model.DoorMCP, "test"))
	create := func(ctx context.Context, name string, join *uuid.UUID) (service.BatchWrite, error) {
		return app.Services.Activity.InBatch(ctx, join, func(ctx context.Context) error {
			conditions, err := json.Marshal(resolutionCondition("2160p"))
			if err != nil {
				return err
			}
			_, err = app.Services.Routing.Create(ctx, service.RoutingRuleInput{Name: name, Enabled: true, Conditions: conditions})
			return err
		})
	}
	mustCreate := func(name string, join *uuid.UUID) service.BatchWrite {
		t.Helper()
		w, err := create(mine, name, join)
		if err != nil || w.BatchID == nil || len(w.Events) != 1 {
			t.Fatalf("create %s: %+v, %v", name, w, err)
		}
		return w
	}
	refused := func(what string, ctx context.Context, batch uuid.UUID, is func(error) bool) {
		t.Helper()
		before := eventTotal(t, app)
		if _, err := create(ctx, what, &batch); err == nil || !is(err) {
			t.Errorf("%s: error = %v", what, err)
		}
		if after, rules := eventTotal(t, app), len(ruleOrder(t, app)); after != before || rules != 2 {
			t.Errorf("%s: %d events recorded, %d rules", what, after-before, rules)
		}
	}

	batch := *mustCreate("one", nil).BatchID
	if joined := mustCreate("two", &batch); *joined.BatchID != batch {
		t.Errorf("the second write is in batch %s, want %s", joined.BatchID, batch)
	}
	refused("another token", another, batch, apperrors.IsConflict)
	refused("a browser session", principal.With(t.Context(), principal.Session(admin, uuid.New(), "test")), batch, apperrors.IsConflict)
	refused("an unknown batch", mine, uuid.New(), apperrors.IsValidation)

	// Reordering to the current order changes nothing, so there is no batch.
	if w, err := app.Services.Activity.InBatch(mine, nil, func(ctx context.Context) error {
		_, err := app.Services.Routing.Reorder(ctx, ruleOrder(t, app))
		return err
	}); err != nil || w.BatchID != nil || len(w.Events) != 0 {
		t.Errorf("a write that changes nothing: %+v, %v", w, err)
	}

	undone, err := app.Services.Undo.UndoBatch(mine, batch)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(ruleOrder(t, app)); n != 0 {
		t.Errorf("%d rules left after undoing the batch", n)
	}
	for what, id := range map[string]uuid.UUID{"an undone batch": batch, "an undo": undone.BatchID} {
		if _, err := create(mine, what, &id); !apperrors.IsConflict(err) {
			t.Errorf("%s: error = %v, want a conflict", what, err)
		}
	}
	if _, err := app.Services.Undo.UndoBatch(mine, undone.BatchID); err != nil {
		t.Fatal(err)
	}
	if n := len(ruleOrder(t, app)); n != 2 {
		t.Errorf("%d rules after redoing, want 2", n)
	}
}

// An undo waits for a write that is joining its batch, so it reverses that
// write too rather than leaving it behind.
func TestReqMCP008_UndoWaitsForAJoiningWrite(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	admin := adminID(t, app)
	ctx := principal.With(t.Context(), principal.Token(admin, mcpToken(t, app, admin, model.APITokenPresetRules).ID, model.DoorMCP, "test"))
	a, b, _ := undoRules(t, app)
	first, err := app.Services.Activity.InBatch(ctx, nil, func(ctx context.Context) error { return app.Services.Routing.Delete(ctx, a.ID) })
	if err != nil {
		t.Fatal(err)
	}

	// Holding b's row stops the joining write after it has the batch lock.
	tx, err := app.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), "SELECT 1 FROM routing_rule WHERE id = $1 FOR UPDATE", b.ID); err != nil {
		t.Fatal(err)
	}
	waiting := func(n int) {
		t.Helper()
		for range 200 {
			var got int
			if err := app.Pool.QueryRow(t.Context(),
				"SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got >= n {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("never saw %d transactions waiting", n)
	}
	errs := make(chan error, 2)
	go func() {
		_, err := app.Services.Activity.InBatch(ctx, first.BatchID, func(ctx context.Context) error { return app.Services.Routing.Delete(ctx, b.ID) })
		errs <- err
	}()
	waiting(1)
	go func() {
		_, err := app.Services.Undo.UndoBatch(ctx, *first.BatchID)
		errs <- err
	}()
	waiting(2)
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if n := len(ruleOrder(t, app)); n != 3 {
		t.Errorf("%d rules after the undo, want all 3 back", n)
	}
}
