//go:build integration

package integration

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/activity"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/qualityprofile"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

var (
	qaBluray1080 = parsing.BinKey{Source: parsing.SourceBluRay, Resolution: parsing.Res1080p, Modifier: parsing.ModNone}
	qaWebdl1080  = parsing.BinKey{Source: parsing.SourceWEBDL, Resolution: parsing.Res1080p, Modifier: parsing.ModNone}
)

// qaProfileBody is a movie profile write body. formats maps custom format id
// to weight.
func qaProfileBody(name string, bins []parsing.BinKey, indexers []uuid.UUID, formats map[uuid.UUID]int) map[string]any {
	fs := []map[string]any{}
	for id, w := range formats {
		fs = append(fs, map[string]any{"customFormatId": id, "weight": w})
	}
	return map[string]any{
		"name":       name,
		"domain":     "movie",
		"bins":       bins,
		"cutoff":     qaBluray1080,
		"minSeeders": 1,
		"indexers":   indexers,
		"formats":    fs,
	}
}

func qaFormatBody(t *testing.T, name string) map[string]any {
	return map[string]any{"name": name, "domain": "movie", "conditions": repackTree(t)}
}

func qaCreateFormat(t *testing.T, app *testapp.App, name string) model.CustomFormat {
	t.Helper()
	var cf model.CustomFormat
	app.POST(t, "/api/v1/custom-formats", qaFormatBody(t, name), &cf, http.StatusCreated)
	return cf
}

func qaCreateProfile(t *testing.T, app *testapp.App, name string, formats map[uuid.UUID]int) service.QualityProfileDetail {
	t.Helper()
	var p service.QualityProfileDetail
	app.POST(t, "/api/v1/quality-profiles", qaProfileBody(name, []parsing.BinKey{qaBluray1080, qaWebdl1080}, nil, formats), &p, http.StatusCreated)
	return p
}

// qaExec runs DDL against the test's database, to make a later write fail
// inside the database.
func qaExec(t *testing.T, app *testapp.App, sql string) {
	t.Helper()
	if _, err := app.Pool.Exec(context.Background(), sql); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

// qaBins reads a profile snapshot's bins as "source/resolution" strings.
func qaBins(t *testing.T, snap map[string]any) []string {
	t.Helper()
	raw, _ := snap["bins"].([]any)
	out := make([]string, 0, len(raw))
	for _, b := range raw {
		m, ok := b.(map[string]any)
		if !ok {
			t.Fatalf("bin = %#v, want an object", b)
		}
		out = append(out, m["source"].(string)+"/"+m["resolution"].(string))
	}
	return out
}

// qaWeights reads a profile snapshot's formats as custom format id → weight.
func qaWeights(t *testing.T, snap map[string]any) map[string]float64 {
	t.Helper()
	raw, ok := snap["formats"].([]any)
	if !ok {
		t.Fatalf("formats = %#v, want a list", snap["formats"])
	}
	out := map[string]float64{}
	for _, f := range raw {
		m := f.(map[string]any)
		out[m["customFormatId"].(string)] = m["weight"].(float64)
	}
	return out
}

func binName(b parsing.BinKey) string { return string(b.Source) + "/" + string(b.Resolution) }

// REQ-ACT-001 — Every change to a configuration entity records who made it,
// when, through which credential and door, and the entity before and after; a
// change that fails or rolls back leaves no record. For quality profiles:
// create, update (a bins reorder, a weight change) and delete each record one
// event with the profile and its format scores; an unchanged save, a
// validation failure and a database failure record none.
func TestReqAct001_QualityProfileChangesAreRecorded(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	cf := qaCreateFormat(t, app, "Repack")
	idxA, idxB := uuid.New(), uuid.New()

	var p service.QualityProfileDetail
	app.POST(t, "/api/v1/quality-profiles",
		qaProfileBody("HD", []parsing.BinKey{qaBluray1080, qaWebdl1080}, []uuid.UUID{idxA, idxB}, map[uuid.UUID]int{cf.ID: 5}),
		&p, http.StatusCreated)
	id := p.ID.String()
	path := "/api/v1/quality-profiles/" + id

	evs := subjectEvents(t, app, activity.SubjectQualityProfile, id)
	wantKinds(t, evs, "quality_profile.created")
	assertAdminChange(t, app, evs[0], activity.SubjectQualityProfile, id)
	if !slices.Contains(evs[0].Subjects, activity.Related(activity.SubjectCustomFormat, cf.ID.String())) {
		t.Errorf("subjects = %+v, want the scored custom format related", evs[0].Subjects)
	}
	if evs[0].Summary != `Quality profile "HD" created` {
		t.Errorf("summary = %q", evs[0].Summary)
	}
	created := decodeConfigData(t, evs[0])
	if created.Before != nil || created.After["name"] != "HD" || created.After["domain"] != "movie" {
		t.Errorf("created data = %+v", created)
	}
	if w := qaWeights(t, created.After); len(w) != 1 || w[cf.ID.String()] != 5 {
		t.Errorf("created formats = %v, want %s weight 5", w, cf.ID)
	}
	if got := qaBins(t, created.After); !slices.Equal(got, []string{binName(qaBluray1080), binName(qaWebdl1080)}) {
		t.Errorf("created bins = %v", got)
	}
	for _, f := range []string{"id", "createdAt", "updatedAt"} {
		if _, ok := created.After[f]; ok {
			t.Errorf("snapshot holds %q", f)
		}
	}

	t.Run("saving with no changes writes none, whatever the indexer order", func(t *testing.T) {
		app.PUT(t, path, qaProfileBody("HD", []parsing.BinKey{qaBluray1080, qaWebdl1080}, []uuid.UUID{idxB, idxA}, map[uuid.UUID]int{cf.ID: 5}), nil, http.StatusOK)
		wantKinds(t, subjectEvents(t, app, activity.SubjectQualityProfile, id), "quality_profile.created")
	})

	t.Run("a bins reorder", func(t *testing.T) {
		app.PUT(t, path, qaProfileBody("HD", []parsing.BinKey{qaWebdl1080, qaBluray1080}, []uuid.UUID{idxA, idxB}, map[uuid.UUID]int{cf.ID: 5}), nil, http.StatusOK)
		evs := subjectEvents(t, app, activity.SubjectQualityProfile, id)
		wantKinds(t, evs, "quality_profile.created", "quality_profile.updated")
		assertAdminChange(t, app, evs[1], activity.SubjectQualityProfile, id)
		d := decodeConfigData(t, evs[1])
		if got := qaBins(t, d.Before); !slices.Equal(got, []string{binName(qaBluray1080), binName(qaWebdl1080)}) {
			t.Errorf("before bins = %v", got)
		}
		if got := qaBins(t, d.After); !slices.Equal(got, []string{binName(qaWebdl1080), binName(qaBluray1080)}) {
			t.Errorf("after bins = %v", got)
		}
	})

	t.Run("a weight change", func(t *testing.T) {
		app.PUT(t, path, qaProfileBody("HD", []parsing.BinKey{qaWebdl1080, qaBluray1080}, []uuid.UUID{idxA, idxB}, map[uuid.UUID]int{cf.ID: 9}), nil, http.StatusOK)
		evs := subjectEvents(t, app, activity.SubjectQualityProfile, id)
		wantKinds(t, evs, "quality_profile.created", "quality_profile.updated", "quality_profile.updated")
		assertAdminChange(t, app, evs[2], activity.SubjectQualityProfile, id)
		d := decodeConfigData(t, evs[2])
		if b, a := qaWeights(t, d.Before)[cf.ID.String()], qaWeights(t, d.After)[cf.ID.String()]; b != 5 || a != 9 {
			t.Errorf("weight %v -> %v, want 5 -> 9", b, a)
		}
	})

	t.Run("a validation failure writes none", func(t *testing.T) {
		body := qaProfileBody("HD", []parsing.BinKey{qaWebdl1080}, nil, nil) // cutoff outside the bins
		app.PUT(t, path, body, nil, http.StatusUnprocessableEntity)
		if n := len(subjectEvents(t, app, activity.SubjectQualityProfile, id)); n != 3 {
			t.Errorf("%d events, want 3", n)
		}
	})

	t.Run("a database failure after the before was read writes none and undoes the change", func(t *testing.T) {
		// The profile row is written before its format scores, so this fails
		// after the rename has reached the database.
		qaExec(t, app, `ALTER TABLE quality_profile_format ADD CONSTRAINT qa_reject_weight CHECK (weight <> 666)`)
		app.PUT(t, path, qaProfileBody("HD renamed", []parsing.BinKey{qaWebdl1080, qaBluray1080}, nil, map[uuid.UUID]int{cf.ID: 666}), nil, http.StatusUnprocessableEntity)
		if n := len(subjectEvents(t, app, activity.SubjectQualityProfile, id)); n != 3 {
			t.Errorf("%d events, want 3", n)
		}
		var got service.QualityProfileDetail
		app.GET(t, path, &got, http.StatusOK)
		if got.Name != "HD" || len(got.Indexers) != 2 || len(got.Formats) != 1 || got.Formats[0].Weight != 9 {
			t.Errorf("profile after the failed save = %+v, want it unchanged", got)
		}
	})

	t.Run("delete", func(t *testing.T) {
		app.DELETE(t, path, http.StatusNoContent)
		evs := subjectEvents(t, app, activity.SubjectQualityProfile, id)
		wantKinds(t, evs, "quality_profile.created", "quality_profile.updated", "quality_profile.updated", "quality_profile.deleted")
		assertAdminChange(t, app, evs[3], activity.SubjectQualityProfile, id)
		d := decodeConfigData(t, evs[3])
		if d.After != nil || d.Before["name"] != "HD" || qaWeights(t, d.Before)[cf.ID.String()] != 9 {
			t.Errorf("deleted data = %+v", d)
		}

		app.DELETE(t, path, http.StatusNoContent)
		if n := len(subjectEvents(t, app, activity.SubjectQualityProfile, id)); n != 4 {
			t.Errorf("deleting a missing profile recorded something: %d events", n)
		}
	})
}

// REQ-ACT-001 — For custom formats: create, update and delete each record one
// event with the format before and after; an unchanged save, a validation
// failure and a database failure record none.
func TestReqAct001_CustomFormatChangesAreRecorded(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	cf := qaCreateFormat(t, app, "Repack")
	id := cf.ID.String()
	path := "/api/v1/custom-formats/" + id

	evs := subjectEvents(t, app, activity.SubjectCustomFormat, id)
	wantKinds(t, evs, "custom_format.created")
	assertAdminChange(t, app, evs[0], activity.SubjectCustomFormat, id)
	if len(evs[0].Subjects) != 1 {
		t.Errorf("subjects = %+v, want the format alone", evs[0].Subjects)
	}
	created := decodeConfigData(t, evs[0])
	cond, _ := created.After["conditions"].(map[string]any)
	if created.Before != nil || created.After["name"] != "Repack" || created.After["domain"] != "movie" || cond["op"] == nil {
		t.Errorf("created data = %+v", created)
	}

	app.PUT(t, path, qaFormatBody(t, "Repack"), nil, http.StatusOK)
	wantKinds(t, subjectEvents(t, app, activity.SubjectCustomFormat, id), "custom_format.created")

	app.PUT(t, path, qaFormatBody(t, "Repack/Proper"), nil, http.StatusOK)
	evs = subjectEvents(t, app, activity.SubjectCustomFormat, id)
	wantKinds(t, evs, "custom_format.created", "custom_format.updated")
	assertAdminChange(t, app, evs[1], activity.SubjectCustomFormat, id)
	if d := decodeConfigData(t, evs[1]); d.Before["name"] != "Repack" || d.After["name"] != "Repack/Proper" {
		t.Errorf("updated data = %+v", d)
	}

	bad := qaFormatBody(t, "Repack/Proper")
	bad["conditions"] = map[string]any{"op": "eq", "left": map[string]any{"kind": "field", "path": "no.such.field"}}
	app.PUT(t, path, bad, nil, http.StatusUnprocessableEntity)

	qaCreateFormat(t, app, "Other")
	qaExec(t, app, `CREATE UNIQUE INDEX qa_custom_format_name ON custom_format (name)`)
	app.PUT(t, path, qaFormatBody(t, "Other"), nil, http.StatusConflict)
	wantKinds(t, subjectEvents(t, app, activity.SubjectCustomFormat, id), "custom_format.created", "custom_format.updated")
	var got model.CustomFormat
	app.GET(t, path, &got, http.StatusOK)
	if got.Name != "Repack/Proper" {
		t.Errorf("name after the failed save = %q, want it unchanged", got.Name)
	}

	app.DELETE(t, path, http.StatusNoContent)
	evs = subjectEvents(t, app, activity.SubjectCustomFormat, id)
	wantKinds(t, evs, "custom_format.created", "custom_format.updated", "custom_format.deleted")
	assertAdminChange(t, app, evs[2], activity.SubjectCustomFormat, id)
	if d := decodeConfigData(t, evs[2]); d.After != nil || d.Before["name"] != "Repack/Proper" {
		t.Errorf("deleted data = %+v", d)
	}

	app.DELETE(t, path, http.StatusNoContent)
	if n := len(subjectEvents(t, app, activity.SubjectCustomFormat, id)); n != 3 {
		t.Errorf("deleting a missing format recorded something: %d events", n)
	}
}

// REQ-ACT-001 — Deleting a custom format cascades its scores away; every
// profile that scored it records quality_profile.updated with the delete as
// its cause and the score gone, in the same transaction as the delete.
func TestReqAct001_CustomFormatDeleteRecordsScoringProfiles(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	kept := qaCreateFormat(t, app, "Kept")
	gone := qaCreateFormat(t, app, "Gone")
	one := qaCreateProfile(t, app, "One", map[uuid.UUID]int{kept.ID: 1, gone.ID: 2})
	two := qaCreateProfile(t, app, "Two", map[uuid.UUID]int{gone.ID: 3})
	untouched := qaCreateProfile(t, app, "Untouched", map[uuid.UUID]int{kept.ID: 4})

	app.DELETE(t, "/api/v1/custom-formats/"+gone.ID.String(), http.StatusNoContent)

	cause := activity.ConfigCause{Kind: activity.SubjectCustomFormat, ID: gone.ID.String()}
	for _, tc := range []struct {
		profile service.QualityProfileDetail
		after   map[string]float64
	}{
		{one, map[string]float64{kept.ID.String(): 1}},
		{two, map[string]float64{}},
	} {
		pid := tc.profile.ID.String()
		evs := subjectEvents(t, app, activity.SubjectQualityProfile, pid)
		wantKinds(t, evs, "quality_profile.created", "quality_profile.updated")
		e := evs[1]
		assertAdminChange(t, app, e, activity.SubjectQualityProfile, pid)
		d := decodeConfigData(t, e)
		if d.Cause == nil || *d.Cause != cause {
			t.Errorf("%s: cause = %+v, want %+v", tc.profile.Name, d.Cause, cause)
		}
		if _, ok := qaWeights(t, d.Before)[gone.ID.String()]; !ok {
			t.Errorf("%s: before formats = %v, want the deleted format's score", tc.profile.Name, d.Before["formats"])
		}
		if got := qaWeights(t, d.After); len(got) != len(tc.after) || (len(tc.after) > 0 && got[kept.ID.String()] != tc.after[kept.ID.String()]) {
			t.Errorf("%s: after formats = %v, want %v", tc.profile.Name, got, tc.after)
		}
		if !slices.Contains(e.Subjects, activity.Related(activity.SubjectCustomFormat, gone.ID.String())) {
			t.Errorf("%s: subjects = %+v, want the deleted format related", tc.profile.Name, e.Subjects)
		}
	}
	wantKinds(t, subjectEvents(t, app, activity.SubjectQualityProfile, untouched.ID.String()), "quality_profile.created")

	// The format's timeline holds both cascaded updates, then its own delete.
	wantKinds(t, subjectEvents(t, app, activity.SubjectCustomFormat, gone.ID.String()),
		"custom_format.created", "quality_profile.created", "quality_profile.created",
		"quality_profile.updated", "quality_profile.updated", "custom_format.deleted")
}

// REQ-ACT-001 — The tier grid is one entity: binding a cell records
// tier_bindings.updated on tier_bindings/all with the whole grid before and
// after, and the newly bound and replaced profiles as related subjects.
// Re-binding a cell to its current profile, a validation failure and a
// database failure record none.
func TestReqAct001_TierBindingChangesAreRecorded(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	first := qaCreateProfile(t, app, "First", nil)
	second := qaCreateProfile(t, app, "Second", nil)
	bind := func(tier string, profileID uuid.UUID, status int) {
		t.Helper()
		app.PUT(t, "/api/v1/quality-tiers", map[string]any{"tier": tier, "domain": "movie", "profileId": profileID}, nil, status)
	}
	grid := func() []model.ActivityEvent { return subjectEvents(t, app, activity.SubjectTierBindings, "all") }

	bind("HD", first.ID, http.StatusOK)
	evs := grid()
	wantKinds(t, evs, "tier_bindings.updated")
	assertAdminChange(t, app, evs[0], activity.SubjectTierBindings, "all")
	d := decodeConfigData(t, evs[0])
	if d.Before == nil || len(d.Before) != 0 || d.After["HD/movie"] != first.ID.String() || len(d.After) != 1 {
		t.Errorf("first bind data = %+v, want {} -> {HD/movie: first}", d)
	}
	if evs[0].Summary != "Tier bindings updated" {
		t.Errorf("summary = %q", evs[0].Summary)
	}

	bind("HD", second.ID, http.StatusOK)
	evs = grid()
	wantKinds(t, evs, "tier_bindings.updated", "tier_bindings.updated")
	assertAdminChange(t, app, evs[1], activity.SubjectTierBindings, "all")
	for _, p := range []service.QualityProfileDetail{first, second} {
		if !slices.Contains(evs[1].Subjects, activity.Related(activity.SubjectQualityProfile, p.ID.String())) {
			t.Errorf("subjects = %+v, want %s related", evs[1].Subjects, p.Name)
		}
	}
	d = decodeConfigData(t, evs[1])
	if d.Before["HD/movie"] != first.ID.String() || d.After["HD/movie"] != second.ID.String() {
		t.Errorf("rebind data = %+v", d)
	}

	bind("HD", second.ID, http.StatusOK)
	bind("8K", second.ID, http.StatusUnprocessableEntity)
	bind("4K", uuid.New(), http.StatusConflict)
	wantKinds(t, grid(), "tier_bindings.updated", "tier_bindings.updated")
	var bindings []model.TierBinding
	app.GET(t, "/api/v1/quality-tiers", &bindings, http.StatusOK)
	if len(bindings) != 1 || bindings[0].ProfileID != second.ID {
		t.Errorf("bindings = %+v, want HD/movie -> second only", bindings)
	}
}

// REQ-ACT-001 — Deleting a quality profile bound to a tier is refused with a
// Conflict naming the cell, so the binding never cascades away; nothing is
// deleted and nothing is recorded.
func TestReqAct001_DeletingABoundProfileIsRefused(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	p := qaCreateProfile(t, app, "Bound", nil)
	app.PUT(t, "/api/v1/quality-tiers", map[string]any{"tier": "4K", "domain": "movie", "profileId": p.ID}, nil, http.StatusOK)
	before := len(subjectEvents(t, app, activity.SubjectQualityProfile, p.ID.String()))

	var problem apperrors.ProblemDetails
	app.Do(t, http.MethodDelete, "/api/v1/quality-profiles/"+p.ID.String(), nil, &problem, http.StatusConflict)
	if !strings.Contains(problem.Detail, "4K/movie") {
		t.Errorf("detail = %q, want it to name 4K/movie", problem.Detail)
	}

	app.GET(t, "/api/v1/quality-profiles/"+p.ID.String(), nil, http.StatusOK)
	var bindings []model.TierBinding
	app.GET(t, "/api/v1/quality-tiers", &bindings, http.StatusOK)
	if len(bindings) != 1 || bindings[0].ProfileID != p.ID {
		t.Errorf("bindings = %+v, want 4K/movie still bound", bindings)
	}
	if n := len(subjectEvents(t, app, activity.SubjectQualityProfile, p.ID.String())); n != before {
		t.Errorf("%d events on the profile, want %d", n, before)
	}
}

// REQ-ACT-001 — A fresh install's first startup records the preset profiles,
// their custom formats (a format two presets share, once) and the tier grid
// under the system principal. A second startup records nothing, and a preset
// deleted since stays deleted.
func TestReqAct001_QualitySeedsAreRecordedOnce(t *testing.T) {
	t.Parallel()
	r := repo.New(dbtest.New(t))
	act := service.NewActivityService(r)
	svc := service.NewQualityProfileService(r, act)
	ctx := asStartup(context.Background())

	all := func() []model.ActivityEvent {
		t.Helper()
		page, err := act.List(ctx, service.ActivityFilter{Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		return page.Events
	}

	if err := svc.SeedDefaults(ctx); err != nil {
		t.Fatalf("seed: %v", err)
	}
	evs := all()
	count := map[string]int{}
	for _, e := range evs {
		count[e.Kind]++
		if e.ActorUserID != nil || e.ViaCredential != model.CredentialSystem || e.ViaDoor != model.DoorSystem ||
			e.ViaClient == nil || *e.ViaClient != "startup" {
			t.Errorf("%s attributed to %v via %s/%s/%v, want System(startup)", e.Kind, e.ActorUserID, e.ViaCredential, e.ViaDoor, e.ViaClient)
		}
	}
	presets := qualityprofile.DefaultProfiles()
	want := map[string]int{"custom_format.created": 2, "quality_profile.created": len(presets), "tier_bindings.updated": 1}
	if len(count) != len(want) {
		t.Errorf("event kinds = %v, want %v", count, want)
	}
	for k, n := range want {
		if count[k] != n {
			t.Errorf("%s: %d events, want %d", k, count[k], n)
		}
	}
	gridEvs := subjectEventsOf(t, act, ctx, activity.SubjectTierBindings, "all")
	wantKinds(t, gridEvs, "tier_bindings.updated")
	g := decodeConfigData(t, gridEvs[0])
	if g.Before == nil || len(g.Before) != 0 || len(g.After) != len(qualityprofile.DefaultTierBindings()) {
		t.Errorf("seeded grid data = %+v, want {} -> every default binding", g)
	}

	t.Run("a second startup writes nothing", func(t *testing.T) {
		if err := svc.SeedDefaults(ctx); err != nil {
			t.Fatal(err)
		}
		if n := len(all()); n != len(evs) {
			t.Errorf("%d events, want %d", n, len(evs))
		}
	})

	t.Run("a deleted preset stays deleted", func(t *testing.T) {
		hd := seededMovieHDID(t)
		admin := principal.With(context.Background(), principal.System("test"))
		custom, err := svc.CreateProfile(admin, service.QualityProfileInput{
			Name: "Custom", Domain: "movie", Bins: []parsing.BinKey{qaBluray1080}, Cutoff: qaBluray1080,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.BindTier(admin, "HD", "movie", custom.ID); err != nil {
			t.Fatal(err)
		}
		if err := svc.DeleteProfile(admin, hd); err != nil {
			t.Fatal(err)
		}
		before := len(all())

		if err := svc.SeedDefaults(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.GetProfile(ctx, hd); err == nil {
			t.Error("the deleted preset was seeded again")
		}
		if n := len(all()); n != before {
			t.Errorf("%d events, want %d", n, before)
		}
	})
}

func subjectEventsOf(t *testing.T, act *service.ActivityService, ctx context.Context, typ model.ActivitySubjectType, id string) []model.ActivityEvent {
	t.Helper()
	page, err := act.List(ctx, service.ActivityFilter{SubjectType: typ, SubjectID: id, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	evs := page.Events
	slices.Reverse(evs)
	return evs
}
