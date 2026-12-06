//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"

	tmdb "github.com/cyruzin/golang-tmdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kyleaupton/arrflix/internal/db"
	"github.com/kyleaupton/arrflix/internal/matcher"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
	"github.com/kyleaupton/arrflix/internal/test/tmdbtest"
)

// TestMatchDecisionProvenance_MatcherDecisionIsAutomatic: a decision the
// matcher writes on its own is returned with no user and decisionAuto true.
func TestMatchDecisionProvenance_MatcherDecisionIsAutomatic(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	_, tmdbClient := tmdbtest.New(t)
	app := testapp.New(t, pool, testapp.WithTMDB(tmdbClient))

	libID, _ := seedLibrary(t, app, "movies")
	fileID := seedUnmatchedFile(t, app, libID, "unknown.mkv")
	if _, err := app.Services.Matcher.MatchBatch(context.Background(),
		[]matcher.FileRef{{ID: fileID, Path: "/lib/unknown.mkv"}},
	); err != nil {
		t.Fatalf("MatchBatch: %v", err)
	}

	var view matchDecisionView
	app.GET(t, "/api/v1/files/"+fileID.String()+"/match-decision", &view, http.StatusOK)
	if view.Current.DecidedBy != nil {
		t.Errorf("decidedBy = %s, want null for a matcher decision", view.Current.DecidedBy)
	}
	if !view.Current.DecisionAuto {
		t.Errorf("decisionAuto = false, want true for a matcher decision")
	}
}

// TestMatchDecisionProvenance_ManualMatchSurvivesUserDelete: a manual
// re-match records the acting user with decisionAuto false; deleting that
// user keeps the decision, now with no user and still not automatic.
func TestMatchDecisionProvenance_ManualMatchSurvivesUserDelete(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	tmdbSrv, tmdbClient := tmdbtest.New(t)
	tmdbSrv.OnMovieDetails(603, tmdb.MovieDetails{ID: 603, ReleaseDate: "1999-03-31", Title: "The Matrix"})
	app := testapp.New(t, pool, testapp.WithTMDB(tmdbClient))
	ctx := context.Background()

	libID, _ := seedLibrary(t, app, "movies")
	fileID := seedMediaFile(t, app, libID, 27205, "Inception", 2010, "Inception (2010)/Inception.mkv")
	operator, operatorToken := app.UserToken(t, ctx, "operator", "admin")

	var out matchDecisionWire
	app.DoAs(t, operatorToken, http.MethodPost, "/api/v1/files/"+fileID.String()+"/match",
		map[string]any{"external": map[string]any{"source": "tmdb", "externalId": "603"}},
		&out, http.StatusOK,
	)
	if out.DecidedBy == nil || *out.DecidedBy != operator.ID {
		t.Fatalf("decidedBy = %v, want the operator %s", out.DecidedBy, operator.ID)
	}
	if out.DecisionAuto {
		t.Fatalf("decisionAuto = true, want false for a manual re-match")
	}

	app.DELETE(t, "/api/v1/users/"+operator.ID.String(), http.StatusNoContent)

	var view matchDecisionView
	app.GET(t, "/api/v1/files/"+fileID.String()+"/match-decision", &view, http.StatusOK)
	if view.Current.ID != out.ID {
		t.Fatalf("current decision = %d, want the operator's decision %d to remain", view.Current.ID, out.ID)
	}
	if view.Current.DecidedBy != nil {
		t.Errorf("decidedBy = %s after the user was deleted, want null", view.Current.DecidedBy)
	}
	if view.Current.DecisionAuto {
		t.Errorf("decisionAuto = true after the user was deleted, want false")
	}
}

// TestMatchDecisionProvenance_MigrationConvertsDecidedBy: migration 0042
// converts the text decided_by column. 'auto' becomes (NULL, auto);
// 'user:<id>' keeps the id when that user exists and becomes NULL when they
// don't, both marked manual.
func TestMatchDecisionProvenance_MigrationConvertsDecidedBy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := dbtest.NewUnmigrated(t)
	if err := db.MigrateTo(dsn, 41); err != nil {
		t.Fatalf("migrate to 41: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)

	var userID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO app_user (username) VALUES ('kept') RETURNING id`,
	).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	goneID := uuid.New()

	libID := seedRawLibrary(t, pool, "movies")
	insert := func(decidedBy string) int64 {
		t.Helper()
		fileID := seedFileRow(t, pool, libID, decidedBy+".mkv")
		var id int64
		if err := pool.QueryRow(ctx,
			`INSERT INTO match_decision (file_id, outcome, confidence, resolvers_consulted, evidence, decided_by)
			 VALUES ($1, 'no_match', 0, '[]', '{}', $2) RETURNING id`,
			fileID, decidedBy,
		).Scan(&id); err != nil {
			t.Fatalf("seed decision %q: %v", decidedBy, err)
		}
		return id
	}
	autoRow := insert("auto")
	keptRow := insert("user:" + userID.String())
	goneRow := insert("user:" + goneID.String())

	if err := db.ApplyMigrations(dsn); err != nil {
		t.Fatalf("apply remaining migrations: %v", err)
	}

	cases := []struct {
		name     string
		id       int64
		wantBy   *uuid.UUID
		wantAuto bool
	}{
		{"auto", autoRow, nil, true},
		{"existing user", keptRow, &userID, false},
		{"deleted user", goneRow, nil, false},
	}
	for _, c := range cases {
		var by *uuid.UUID
		var auto bool
		if err := pool.QueryRow(ctx,
			`SELECT decided_by, decision_auto FROM match_decision WHERE id = $1`, c.id,
		).Scan(&by, &auto); err != nil {
			t.Fatalf("%s: read back: %v", c.name, err)
		}
		if (by == nil) != (c.wantBy == nil) || (by != nil && *by != *c.wantBy) {
			t.Errorf("%s: decided_by = %v, want %v", c.name, by, c.wantBy)
		}
		if auto != c.wantAuto {
			t.Errorf("%s: decision_auto = %v, want %v", c.name, auto, c.wantAuto)
		}
	}

	// The converted column is a real foreign key: deleting the user nulls it.
	if _, err := pool.Exec(ctx, `DELETE FROM app_user WHERE id = $1`, userID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	var by *uuid.UUID
	if err := pool.QueryRow(ctx,
		`SELECT decided_by FROM match_decision WHERE id = $1`, keptRow,
	).Scan(&by); err != nil {
		t.Fatalf("read back after delete: %v", err)
	}
	if by != nil {
		t.Errorf("decided_by after user delete = %s, want null", by)
	}
}
