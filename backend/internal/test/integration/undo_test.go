//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// --- helpers -----------------------------------------------------------------

// undoPath is the undo operation's path for a batch.
func undoPath(batch uuid.UUID) string {
	return "/api/v1/activity/batches/" + batch.String() + "/undo"
}

// undoBatch undoes a batch as the admin and returns the result.
func undoBatch(t *testing.T, app *testapp.App, batch uuid.UUID) model.UndoResult {
	t.Helper()
	var out model.UndoResult
	app.POST(t, undoPath(batch), nil, &out, http.StatusOK)
	if out.Undoes != batch {
		t.Fatalf("undo result names batch %s, want %s", out.Undoes, batch)
	}
	return out
}

// undoRefused undoes a batch as the admin, expecting status, and returns the
// problem detail.
func undoRefused(t *testing.T, app *testapp.App, batch uuid.UUID, status int) string {
	t.Helper()
	var pd apperrors.ProblemDetails
	app.POST(t, undoPath(batch), nil, &pd, status)
	return pd.Detail
}

// lastBatch is the batch of the newest event naming the subject.
func lastBatch(t *testing.T, app *testapp.App, typ model.ActivitySubjectType, id string) uuid.UUID {
	t.Helper()
	ev := raLastEvent(t, app, typ, id)
	if ev.BatchID == nil {
		t.Fatalf("%s event on %s/%s has no batch", ev.Kind, typ, id)
	}
	return *ev.BatchID
}

// mergeBatches moves the events of others into batch, standing in for one
// write that made all of those changes.
func mergeBatches(t *testing.T, app *testapp.App, batch uuid.UUID, others ...uuid.UUID) {
	t.Helper()
	if _, err := app.Pool.Exec(context.Background(),
		"UPDATE activity_event SET batch_id = $1 WHERE batch_id = ANY($2)", batch, others); err != nil {
		t.Fatalf("merge batches: %v", err)
	}
}

// eventTotal is how many events exist.
func eventTotal(t *testing.T, app *testapp.App) int {
	t.Helper()
	var n int
	if err := app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM activity_event").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// asJSON is v as a stored event reads it back, for comparing snapshots.
func asJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func sameSnapshot(t *testing.T, what string, got, want configmanifest.Snapshot) {
	t.Helper()
	if !reflect.DeepEqual(asJSON(t, got), asJSON(t, want)) {
		t.Errorf("%s:\n got %v\nwant %v", what, got, want)
	}
}

func ruleSnap(t *testing.T, app *testapp.App, id uuid.UUID) configmanifest.Snapshot {
	t.Helper()
	var rule model.RoutingRule
	app.GET(t, "/api/v1/routing/rules/"+id.String(), &rule, http.StatusOK)
	return configmanifest.SnapshotRoutingRule(rule)
}

func profileSnap(t *testing.T, app *testapp.App, id uuid.UUID) configmanifest.Snapshot {
	t.Helper()
	var p service.QualityProfileDetail
	app.GET(t, "/api/v1/quality-profiles/"+id.String(), &p, http.StatusOK)
	return configmanifest.SnapshotQualityProfile(p.QualityProfile, p.Formats)
}

func formatSnap(t *testing.T, app *testapp.App, id uuid.UUID) configmanifest.Snapshot {
	t.Helper()
	var f model.CustomFormat
	app.GET(t, "/api/v1/custom-formats/"+id.String(), &f, http.StatusOK)
	return configmanifest.SnapshotCustomFormat(f)
}

func templateSnap(t *testing.T, app *testapp.App, id uuid.UUID) configmanifest.Snapshot {
	t.Helper()
	var nt model.NameTemplate
	app.GET(t, "/api/v1/name-templates/"+id.String(), &nt, http.StatusOK)
	return configmanifest.SnapshotNameTemplate(nt)
}

func tierSnap(t *testing.T, app *testapp.App) configmanifest.Snapshot {
	t.Helper()
	var bindings []model.TierBinding
	app.GET(t, "/api/v1/quality-tiers", &bindings, http.StatusOK)
	return configmanifest.SnapshotTierBindings(bindings)
}

func ruleOrder(t *testing.T, app *testapp.App) []uuid.UUID {
	t.Helper()
	var rules []model.RoutingRule
	app.GET(t, "/api/v1/routing/rules", &rules, http.StatusOK)
	out := make([]uuid.UUID, 0, len(rules))
	for _, r := range rules {
		out = append(out, r.ID)
	}
	return out
}

func wantOrder(t *testing.T, app *testapp.App, want ...uuid.UUID) {
	t.Helper()
	if got := ruleOrder(t, app); !slices.Equal(got, want) {
		t.Errorf("rule order = %v, want %v", got, want)
	}
}

// undoRules creates three plain rules, a, b and c, in that order.
func undoRules(t *testing.T, app *testapp.App) (a, b, c model.RoutingRule) {
	t.Helper()
	a = raCreateRule(t, app, makeRoutingRuleBody("a", resolutionCondition("2160p")))
	b = raCreateRule(t, app, makeRoutingRuleBody("b", resolutionCondition("1080p")))
	c = raCreateRule(t, app, makeRoutingRuleBody("c", resolutionCondition("720p")))
	return a, b, c
}

func wantDetail(t *testing.T, detail string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(detail, p) {
			t.Errorf("detail %q does not mention %q", detail, p)
		}
	}
}

// --- each rule kind ----------------------------------------------------------

// REQ-MCP-008 — An operator can undo a batch of rule changes as one action. It
// must undo all of the batch or none, and never overwrite a later change. Each
// routing rule change is undone: a create, an update and a delete. A recreated
// rule keeps its id, its snapshot equals the original, and the rule order
// equals the original.
func TestReqMCP008_UndoRoutingRuleChanges(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	a, b, c := undoRules(t, app)
	original := ruleSnap(t, app, b.ID)

	// Create.
	d := raCreateRule(t, app, makeRoutingRuleBody("d", resolutionCondition("480p")))
	res := undoBatch(t, app, lastBatch(t, app, activity.SubjectRoutingRule, d.ID.String()))
	app.GET(t, "/api/v1/routing/rules/"+d.ID.String(), nil, http.StatusNotFound)
	wantOrder(t, app, a.ID, b.ID, c.ID)
	if len(res.Changes) != 1 || res.Changes[0].Kind != "routing_rule.deleted" || res.Changes[0].SubjectID != d.ID.String() {
		t.Errorf("undo of a create recorded %+v, want one routing_rule.deleted", res.Changes)
	}
	undoEv := raLastEvent(t, app, activity.SubjectRoutingRule, d.ID.String())
	if undoEv.BatchID == nil || *undoEv.BatchID != res.BatchID || undoEv.UndoesBatchID == nil || *undoEv.UndoesBatchID != res.Undoes {
		t.Errorf("undo event batch = %v undoes %v, want %s undoes %s", undoEv.BatchID, undoEv.UndoesBatchID, res.BatchID, res.Undoes)
	}

	// Update.
	app.PUT(t, "/api/v1/routing/rules/"+b.ID.String(), makeRoutingRuleBody("b renamed", resolutionCondition("2160p")), nil, http.StatusOK)
	undoBatch(t, app, lastBatch(t, app, activity.SubjectRoutingRule, b.ID.String()))
	sameSnapshot(t, "rule after undoing its update", ruleSnap(t, app, b.ID), original)
	wantOrder(t, app, a.ID, b.ID, c.ID)

	// Delete of the middle rule: it comes back in its place, with its id.
	app.DELETE(t, "/api/v1/routing/rules/"+b.ID.String(), http.StatusNoContent)
	undoBatch(t, app, lastBatch(t, app, activity.SubjectRoutingRule, b.ID.String()))
	sameSnapshot(t, "rule after undoing its delete", ruleSnap(t, app, b.ID), original)
	wantOrder(t, app, a.ID, b.ID, c.ID)
}

// REQ-MCP-008 — A deleted rule goes back to its place in the list, or last
// when other rules have since been deleted and the list is shorter.
func TestReqMCP008_UndoneRuleDeleteGoesLastWhenListShrank(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	a, b, c := undoRules(t, app)

	app.DELETE(t, "/api/v1/routing/rules/"+c.ID.String(), http.StatusNoContent)
	batch := lastBatch(t, app, activity.SubjectRoutingRule, c.ID.String())
	app.DELETE(t, "/api/v1/routing/rules/"+a.ID.String(), http.StatusNoContent)

	undoBatch(t, app, batch)
	wantOrder(t, app, b.ID, c.ID)
}

// REQ-MCP-008 — Each quality profile change is undone: a create, an update and
// a delete. A recreated profile keeps its id and its format scores.
func TestReqMCP008_UndoQualityProfileChanges(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	cf := qaCreateFormat(t, app, "Repack")
	p := qaCreateProfile(t, app, "HD", map[uuid.UUID]int{cf.ID: 10})
	original := profileSnap(t, app, p.ID)

	created := qaCreateProfile(t, app, "New", nil)
	undoBatch(t, app, lastBatch(t, app, activity.SubjectQualityProfile, created.ID.String()))
	app.GET(t, "/api/v1/quality-profiles/"+created.ID.String(), nil, http.StatusNotFound)

	app.PUT(t, "/api/v1/quality-profiles/"+p.ID.String(),
		qaProfileBody("HD renamed", []parsing.BinKey{qaWebdl1080, qaBluray1080}, nil, nil), nil, http.StatusOK)
	undoBatch(t, app, lastBatch(t, app, activity.SubjectQualityProfile, p.ID.String()))
	sameSnapshot(t, "profile after undoing its update", profileSnap(t, app, p.ID), original)

	app.DELETE(t, "/api/v1/quality-profiles/"+p.ID.String(), http.StatusNoContent)
	undoBatch(t, app, lastBatch(t, app, activity.SubjectQualityProfile, p.ID.String()))
	sameSnapshot(t, "profile after undoing its delete", profileSnap(t, app, p.ID), original)
}

// REQ-MCP-008 — Each custom format change is undone: a create, an update and
// a delete. A recreated format keeps its id.
func TestReqMCP008_UndoCustomFormatChanges(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	cf := qaCreateFormat(t, app, "Repack")
	original := formatSnap(t, app, cf.ID)

	created := qaCreateFormat(t, app, "New")
	undoBatch(t, app, lastBatch(t, app, activity.SubjectCustomFormat, created.ID.String()))
	app.GET(t, "/api/v1/custom-formats/"+created.ID.String(), nil, http.StatusNotFound)

	app.PUT(t, "/api/v1/custom-formats/"+cf.ID.String(), qaFormatBody(t, "Repack renamed"), nil, http.StatusOK)
	undoBatch(t, app, lastBatch(t, app, activity.SubjectCustomFormat, cf.ID.String()))
	sameSnapshot(t, "format after undoing its update", formatSnap(t, app, cf.ID), original)

	app.DELETE(t, "/api/v1/custom-formats/"+cf.ID.String(), http.StatusNoContent)
	undoBatch(t, app, lastBatch(t, app, activity.SubjectCustomFormat, cf.ID.String()))
	sameSnapshot(t, "format after undoing its delete", formatSnap(t, app, cf.ID), original)
}

// REQ-MCP-008 — Each name template change is undone: a create, an update and
// a delete. A recreated template keeps its id.
func TestReqMCP008_UndoNameTemplateChanges(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	raCreateTemplate(t, app, "Default", true)
	nt := raCreateTemplate(t, app, "Plain", false)
	original := templateSnap(t, app, nt.ID)

	created := raCreateTemplate(t, app, "New", false)
	undoBatch(t, app, lastBatch(t, app, activity.SubjectNameTemplate, created.ID.String()))
	app.GET(t, "/api/v1/name-templates/"+created.ID.String(), nil, http.StatusNotFound)

	app.PUT(t, "/api/v1/name-templates/"+nt.ID.String(), raTemplateBody("Plain renamed", "{{.Media.Year}}", false), nil, http.StatusOK)
	undoBatch(t, app, lastBatch(t, app, activity.SubjectNameTemplate, nt.ID.String()))
	sameSnapshot(t, "template after undoing its update", templateSnap(t, app, nt.ID), original)

	app.DELETE(t, "/api/v1/name-templates/"+nt.ID.String(), http.StatusNoContent)
	undoBatch(t, app, lastBatch(t, app, activity.SubjectNameTemplate, nt.ID.String()))
	sameSnapshot(t, "template after undoing its delete", templateSnap(t, app, nt.ID), original)
}

// REQ-MCP-008 — A tier binding is undone while another cell was changed
// afterwards: the batch's cell goes back, a cell with no binding before loses
// it, and the other cell is untouched.
func TestReqMCP008_UndoTierBindingLeavesOtherCells(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	hd := qaCreateProfile(t, app, "HD", nil)
	uhd := qaCreateProfile(t, app, "UHD", nil)
	bind := func(tier string, p uuid.UUID) {
		app.PUT(t, "/api/v1/quality-tiers", map[string]any{"tier": tier, "domain": "movie", "profileId": p}, nil, http.StatusOK)
	}

	bind("HD", hd.ID)
	firstBind := lastBatch(t, app, activity.SubjectTierBindings, "all")
	bind("HD", uhd.ID)
	batch := lastBatch(t, app, activity.SubjectTierBindings, "all")
	bind("4K", uhd.ID)

	undoBatch(t, app, batch)
	want := configmanifest.Snapshot{"HD/movie": hd.ID.String(), "4K/movie": uhd.ID.String()}
	sameSnapshot(t, "tier grid", tierSnap(t, app), want)

	// Undoing the first bind unbinds the cell, and leaves 4K alone.
	undoBatch(t, app, firstBind)
	sameSnapshot(t, "tier grid after undoing the first bind", tierSnap(t, app), configmanifest.Snapshot{"4K/movie": uhd.ID.String()})
}

// --- cascades and references -------------------------------------------------

// REQ-MCP-008 — Undoing the delete of a custom format two profiles scored
// recreates the format first and gives both profiles their score back.
func TestReqMCP008_UndoFormatDeleteRestoresScores(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	cf := qaCreateFormat(t, app, "Repack")
	p1 := qaCreateProfile(t, app, "One", map[uuid.UUID]int{cf.ID: 10})
	p2 := qaCreateProfile(t, app, "Two", map[uuid.UUID]int{cf.ID: -5})
	s1, s2 := profileSnap(t, app, p1.ID), profileSnap(t, app, p2.ID)

	app.DELETE(t, "/api/v1/custom-formats/"+cf.ID.String(), http.StatusNoContent)
	res := undoBatch(t, app, lastBatch(t, app, activity.SubjectCustomFormat, cf.ID.String()))

	sameSnapshot(t, "profile one", profileSnap(t, app, p1.ID), s1)
	sameSnapshot(t, "profile two", profileSnap(t, app, p2.ID), s2)
	if len(res.Changes) == 0 || res.Changes[0].Kind != "custom_format.created" {
		t.Errorf("undo changes = %+v, want the format recreated first", res.Changes)
	}
}

// REQ-MCP-008 — Undoing the delete of a name template a rule used recreates
// the template, and the rule points at it again.
func TestReqMCP008_UndoTemplateDeleteRestoresRule(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	raCreateTemplate(t, app, "Default", true)
	nt := raCreateTemplate(t, app, "Used", false)
	rule := raCreateRule(t, app, raRuleBody("4K", nil, nil, &nt.ID))
	ruleBefore := ruleSnap(t, app, rule.ID)

	app.DELETE(t, "/api/v1/name-templates/"+nt.ID.String(), http.StatusNoContent)
	if ruleSnap(t, app, rule.ID)["nameTemplateId"] != nil {
		t.Fatal("deleting the template didn't clear the rule")
	}
	undoBatch(t, app, lastBatch(t, app, activity.SubjectNameTemplate, nt.ID.String()))
	sameSnapshot(t, "rule", ruleSnap(t, app, rule.ID), ruleBefore)
	app.GET(t, "/api/v1/name-templates/"+nt.ID.String(), nil, http.StatusOK)
}

// REQ-MCP-008 — Undoing a new default template removes it and makes the
// previous default the default again.
func TestReqMCP008_UndoNewDefaultTemplate(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	old := raCreateTemplate(t, app, "Old", true)
	oldSnap := templateSnap(t, app, old.ID)
	created := raCreateTemplate(t, app, "New", true)

	undoBatch(t, app, lastBatch(t, app, activity.SubjectNameTemplate, created.ID.String()))
	app.GET(t, "/api/v1/name-templates/"+created.ID.String(), nil, http.StatusNotFound)
	sameSnapshot(t, "previous default", templateSnap(t, app, old.ID), oldSnap)
	var def model.NameTemplate
	app.GET(t, "/api/v1/name-templates/default/movie", &def, http.StatusOK)
	if def.ID != old.ID {
		t.Errorf("default movie template = %s, want %s", def.ID, old.ID)
	}
}

// REQ-MCP-008 — A reorder is undone. A reorder followed by another is refused.
func TestReqMCP008_UndoReorder(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	a, b, c := undoRules(t, app)
	reorder := func(ids ...uuid.UUID) {
		app.PUT(t, "/api/v1/routing/rules/positions", map[string]any{"ids": ids}, nil, http.StatusOK)
	}

	reorder(c.ID, a.ID, b.ID)
	undoBatch(t, app, lastBatch(t, app, activity.SubjectRoutingRule, "all"))
	wantOrder(t, app, a.ID, b.ID, c.ID)

	reorder(b.ID, a.ID, c.ID)
	first := lastBatch(t, app, activity.SubjectRoutingRule, "all")
	reorder(b.ID, c.ID, a.ID)
	detail := undoRefused(t, app, first, http.StatusConflict)
	wantDetail(t, detail, "routing rule order", "Routing rules reordered", "admin")
	wantOrder(t, app, b.ID, c.ID, a.ID)
}

// REQ-MCP-008 — Something outside the batch that now uses what the batch
// created blocks the undo: a format created in one batch and scored on a
// profile in another can't be deleted by undoing the first, and the profile
// keeps its score.
func TestReqMCP008_LaterReferenceBlocksUndo(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	p := qaCreateProfile(t, app, "HD", nil)
	cf := qaCreateFormat(t, app, "Repack")
	batch := lastBatch(t, app, activity.SubjectCustomFormat, cf.ID.String())
	app.PUT(t, "/api/v1/quality-profiles/"+p.ID.String(),
		qaProfileBody("HD", []parsing.BinKey{qaBluray1080, qaWebdl1080}, nil, map[uuid.UUID]int{cf.ID: 7}), nil, http.StatusOK)
	scored := profileSnap(t, app, p.ID)
	events := eventTotal(t, app)

	detail := undoRefused(t, app, batch, http.StatusConflict)
	wantDetail(t, detail, `quality profile "HD" scores custom format "Repack"`)
	sameSnapshot(t, "profile", profileSnap(t, app, p.ID), scored)
	app.GET(t, "/api/v1/custom-formats/"+cf.ID.String(), nil, http.StatusOK)
	if n := eventTotal(t, app); n != events {
		t.Errorf("refused undo recorded %d events", n-events)
	}
}

// --- all or nothing ----------------------------------------------------------

// REQ-MCP-008 — Undo never overwrites a later change, and is all or nothing.
// A batch covering several entities, one of which was edited afterwards, is
// refused with a 409 naming that entity and who changed it, and no row or
// event is written.
func TestReqMCP008_NeverOverwritesLaterChange(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	a, b, _ := undoRules(t, app)
	p := qaCreateProfile(t, app, "HD", nil)

	app.PUT(t, "/api/v1/routing/rules/"+a.ID.String(), makeRoutingRuleBody("a2", resolutionCondition("2160p")), nil, http.StatusOK)
	batch := lastBatch(t, app, activity.SubjectRoutingRule, a.ID.String())
	app.PUT(t, "/api/v1/routing/rules/"+b.ID.String(), makeRoutingRuleBody("b2", resolutionCondition("1080p")), nil, http.StatusOK)
	app.PUT(t, "/api/v1/quality-profiles/"+p.ID.String(),
		qaProfileBody("HD2", []parsing.BinKey{qaBluray1080, qaWebdl1080}, nil, nil), nil, http.StatusOK)
	mergeBatches(t, app, batch,
		lastBatch(t, app, activity.SubjectRoutingRule, b.ID.String()),
		lastBatch(t, app, activity.SubjectQualityProfile, p.ID.String()))

	// Only b changes after the batch.
	app.PUT(t, "/api/v1/routing/rules/"+b.ID.String(), makeRoutingRuleBody("b3", resolutionCondition("1080p")), nil, http.StatusOK)
	aSnap, bSnap, pSnap := ruleSnap(t, app, a.ID), ruleSnap(t, app, b.ID), profileSnap(t, app, p.ID)
	events := eventTotal(t, app)

	detail := undoRefused(t, app, batch, http.StatusConflict)
	wantDetail(t, detail, `routing rule "b2" has changed since`, `Routing rule "b3" updated`, "by admin")
	if strings.Contains(detail, `"a2"`) || strings.Contains(detail, "HD2") {
		t.Errorf("detail %q names entities that haven't changed", detail)
	}
	sameSnapshot(t, "rule a", ruleSnap(t, app, a.ID), aSnap)
	sameSnapshot(t, "rule b", ruleSnap(t, app, b.ID), bSnap)
	sameSnapshot(t, "profile", profileSnap(t, app, p.ID), pSnap)
	if n := eventTotal(t, app); n != events {
		t.Errorf("refused undo recorded %d events", n-events)
	}
}

// REQ-MCP-008 — Undoing the undo redoes the batch: the state equals the state
// after the original batch.
func TestReqMCP008_UndoTheUndoRedoes(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	raCreateTemplate(t, app, "Default", true)
	a, b, c := undoRules(t, app)
	cf := qaCreateFormat(t, app, "Repack")
	p := qaCreateProfile(t, app, "HD", map[uuid.UUID]int{cf.ID: 3})

	// One batch: update a, delete b (the middle rule), create a template and
	// a rule using it, reorder, delete the format (clearing p's score).
	app.PUT(t, "/api/v1/routing/rules/"+a.ID.String(), makeRoutingRuleBody("a2", resolutionCondition("480p")), nil, http.StatusOK)
	batch := lastBatch(t, app, activity.SubjectRoutingRule, a.ID.String())
	app.DELETE(t, "/api/v1/routing/rules/"+b.ID.String(), http.StatusNoContent)
	b1 := lastBatch(t, app, activity.SubjectRoutingRule, b.ID.String())
	nt := raCreateTemplate(t, app, "New", false)
	b2 := lastBatch(t, app, activity.SubjectNameTemplate, nt.ID.String())
	d := raCreateRule(t, app, raRuleBody("d", nil, nil, &nt.ID))
	b3 := lastBatch(t, app, activity.SubjectRoutingRule, d.ID.String())
	app.PUT(t, "/api/v1/routing/rules/positions", map[string]any{"ids": []uuid.UUID{d.ID, c.ID, a.ID}}, nil, http.StatusOK)
	b4 := lastBatch(t, app, activity.SubjectRoutingRule, "all")
	app.DELETE(t, "/api/v1/custom-formats/"+cf.ID.String(), http.StatusNoContent)
	b5 := lastBatch(t, app, activity.SubjectCustomFormat, cf.ID.String())
	mergeBatches(t, app, batch, b1, b2, b3, b4, b5)

	type state struct {
		order       []uuid.UUID
		a, c, d, nt configmanifest.Snapshot
		p           configmanifest.Snapshot
	}
	after := state{
		order: ruleOrder(t, app), a: ruleSnap(t, app, a.ID), c: ruleSnap(t, app, c.ID), d: ruleSnap(t, app, d.ID),
		nt: templateSnap(t, app, nt.ID), p: profileSnap(t, app, p.ID),
	}

	undo := undoBatch(t, app, batch)
	wantOrder(t, app, a.ID, b.ID, c.ID)
	app.GET(t, "/api/v1/routing/rules/"+d.ID.String(), nil, http.StatusNotFound)
	app.GET(t, "/api/v1/name-templates/"+nt.ID.String(), nil, http.StatusNotFound)
	app.GET(t, "/api/v1/custom-formats/"+cf.ID.String(), nil, http.StatusOK)

	redo := undoBatch(t, app, undo.BatchID)
	if redo.BatchID == undo.BatchID || redo.Undoes != undo.BatchID {
		t.Errorf("redo = %+v, want a new batch undoing %s", redo, undo.BatchID)
	}
	if got := ruleOrder(t, app); !slices.Equal(got, after.order) {
		t.Errorf("order after redo = %v, want %v", got, after.order)
	}
	sameSnapshot(t, "rule a", ruleSnap(t, app, a.ID), after.a)
	sameSnapshot(t, "rule c", ruleSnap(t, app, c.ID), after.c)
	sameSnapshot(t, "rule d", ruleSnap(t, app, d.ID), after.d)
	sameSnapshot(t, "template", templateSnap(t, app, nt.ID), after.nt)
	sameSnapshot(t, "profile", profileSnap(t, app, p.ID), after.p)
	app.GET(t, "/api/v1/routing/rules/"+b.ID.String(), nil, http.StatusNotFound)
	app.GET(t, "/api/v1/custom-formats/"+cf.ID.String(), nil, http.StatusNotFound)
}

// --- refusals ----------------------------------------------------------------

// REQ-MCP-008 — A rule whose library was deleted since can't be put back: a
// rule the library delete cleared has changed since the batch, and a deleted
// rule whose library is gone isn't valid any more.
func TestReqMCP008_RefusesWhenLibraryGone(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	lib := raCreateLibrary(t, app, "UHD")
	cleared := raCreateRule(t, app, raRuleBody("cleared", nil, &lib.ID, nil))
	gone := raCreateRule(t, app, raRuleBody("gone", nil, &lib.ID, nil))

	app.PUT(t, "/api/v1/routing/rules/"+cleared.ID.String(), raRuleBody("cleared2", nil, &lib.ID, nil), nil, http.StatusOK)
	updated := lastBatch(t, app, activity.SubjectRoutingRule, cleared.ID.String())
	app.DELETE(t, "/api/v1/routing/rules/"+gone.ID.String(), http.StatusNoContent)
	deleted := lastBatch(t, app, activity.SubjectRoutingRule, gone.ID.String())
	app.DELETE(t, "/api/v1/libraries/"+lib.ID.String(), http.StatusNoContent)

	detail := undoRefused(t, app, updated, http.StatusConflict)
	wantDetail(t, detail, `routing rule "cleared2"`, "by admin")

	detail = undoRefused(t, app, deleted, http.StatusConflict)
	wantDetail(t, detail, `routing rule "gone"`, "libraryId", "library not found")
	app.GET(t, "/api/v1/routing/rules/"+gone.ID.String(), nil, http.StatusNotFound)
}

// REQ-MCP-008 — A rule whose "Save to" folder is gone isn't valid any more,
// and the undo is refused with that reason.
func TestReqMCP008_RefusesWhenFolderMissing(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	dir := t.TempDir() + "/uhd"
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := makeRoutingRuleBody("saved", resolutionCondition("2160p"))
	body["saveTo"] = dir
	rule := raCreateRule(t, app, body)
	app.DELETE(t, "/api/v1/routing/rules/"+rule.ID.String(), http.StatusNoContent)
	batch := lastBatch(t, app, activity.SubjectRoutingRule, rule.ID.String())
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}

	detail := undoRefused(t, app, batch, http.StatusConflict)
	wantDetail(t, detail, `routing rule "saved"`, "saveTo")
	app.GET(t, "/api/v1/routing/rules/"+rule.ID.String(), nil, http.StatusNotFound)
}

// REQ-MCP-008 — A batch written by the system, such as a startup seed, a batch
// that touches anything but rules, a second undo of the same batch and an
// unknown batch are refused.
func TestReqMCP008_RefusedBatches(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	ctx := context.Background()

	if err := app.Services.NameTemplates.SeedDefaults(asStartup(ctx)); err != nil {
		t.Fatal(err)
	}
	def, err := app.Services.NameTemplates.GetDefault(ctx, "movie")
	if err != nil {
		t.Fatal(err)
	}
	detail := undoRefused(t, app, lastBatch(t, app, activity.SubjectNameTemplate, def.ID.String()), http.StatusConflict)
	wantDetail(t, detail, "written by the system")

	dl := raCreateDownloader(t, app, "qbit")
	detail = undoRefused(t, app, lastBatch(t, app, activity.SubjectDownloader, dl.ID.String()), http.StatusConflict)
	wantDetail(t, detail, "downloader", "only rules can be undone")

	rule := raCreateRule(t, app, makeRoutingRuleBody("r", resolutionCondition("2160p")))
	batch := lastBatch(t, app, activity.SubjectRoutingRule, rule.ID.String())
	undo := undoBatch(t, app, batch)
	detail = undoRefused(t, app, batch, http.StatusConflict)
	wantDetail(t, detail, "already undone", undo.BatchID.String())

	undoRefused(t, app, uuid.New(), http.StatusNotFound)
}

// REQ-MCP-008 — Undo is available under admin.rules.write: a rules token can
// undo and its events carry the token's name; a read_only token and a
// requester are refused.
func TestReqMCP008_UndoPermission(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	ctx := context.Background()
	rule := raCreateRule(t, app, makeRoutingRuleBody("r", resolutionCondition("2160p")))
	batch := lastBatch(t, app, activity.SubjectRoutingRule, rule.ID.String())

	ro := createAPIToken(t, app, app.Token, "reader", "read_only", "")
	_, requester := app.UserToken(t, ctx, "undo-requester", "requester")
	for name, token := range map[string]string{"read_only token": ro.Token, "requester": requester} {
		if got := app.Status(t, token, http.MethodPost, undoPath(batch), nil); got != http.StatusForbidden {
			t.Errorf("undo through a %s = %d, want 403", name, got)
		}
	}

	agent := createAPIToken(t, app, app.Token, "Claude", "rules", "")
	var res model.UndoResult
	app.POSTAs(t, agent.Token, undoPath(batch), nil, &res, http.StatusOK)
	ev := raLastEvent(t, app, activity.SubjectRoutingRule, rule.ID.String())
	if ev.Kind != "routing_rule.deleted" || ev.ViaCredential != model.CredentialToken ||
		ev.ViaCredentialLabel == nil || *ev.ViaCredentialLabel != "Claude" {
		t.Errorf("undo event = %s via %s %v, want routing_rule.deleted via token \"Claude\"", ev.Kind, ev.ViaCredential, ev.ViaCredentialLabel)
	}
}
