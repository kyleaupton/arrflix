//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/activity"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// raTemplateBody is a movie name template write body.
func raTemplateBody(name, template string, isDefault bool) map[string]any {
	return map[string]any{
		"name":             name,
		"type":             "movie",
		"template":         template,
		"movieDirTemplate": "{{.Media.Title}}",
		"default":          isDefault,
	}
}

func raCreateTemplate(t *testing.T, app *testapp.App, name string, isDefault bool) model.NameTemplate {
	t.Helper()
	var nt model.NameTemplate
	app.POST(t, "/api/v1/name-templates", raTemplateBody(name, "{{.Media.Title}}", isDefault), &nt, http.StatusCreated)
	return nt
}

func raCreateDownloader(t *testing.T, app *testapp.App, name string) model.Downloader {
	t.Helper()
	var dl model.Downloader
	app.POST(t, "/api/v1/downloaders", downloaderBody(name, "", false), &dl, http.StatusCreated)
	return dl
}

func raCreateLibrary(t *testing.T, app *testapp.App, name string) model.Library {
	t.Helper()
	var lib model.Library
	app.POST(t, "/api/v1/libraries", makeCreateBody(name, "movie", t.TempDir(), true, false), &lib, http.StatusCreated)
	return lib
}

// raRuleBody is a routing rule write body with the given action targets; a
// nil target is left unset.
func raRuleBody(name string, downloaderID, libraryID, templateID *uuid.UUID) map[string]any {
	b := makeRoutingRuleBody(name, resolutionCondition("2160p"))
	if downloaderID != nil {
		b["downloaderId"] = *downloaderID
	}
	if libraryID != nil {
		b["libraryId"] = *libraryID
	}
	if templateID != nil {
		b["nameTemplateId"] = *templateID
	}
	return b
}

func raCreateRule(t *testing.T, app *testapp.App, body map[string]any) model.RoutingRule {
	t.Helper()
	var rule model.RoutingRule
	app.POST(t, "/api/v1/routing/rules", body, &rule, http.StatusCreated)
	return rule
}

func raHasRelated(e model.ActivityEvent, typ model.ActivitySubjectType, id uuid.UUID) bool {
	return slices.Contains(e.Subjects, activity.Related(typ, id.String()))
}

// raLastEvent is the newest event naming the subject.
func raLastEvent(t *testing.T, app *testapp.App, typ model.ActivitySubjectType, id string) model.ActivityEvent {
	t.Helper()
	evs := subjectEvents(t, app, typ, id)
	if len(evs) == 0 {
		t.Fatalf("no events for %s/%s", typ, id)
	}
	return evs[len(evs)-1]
}

// REQ-ACT-001 — Every change to a routing rule records who made it, through
// which credential and door, and the rule as it was before and after, with
// the downloader, library and name template it references (before or after)
// as related subjects. The snapshot leaves out position. A no-op save, a
// validation failure and a database failure record nothing.
func TestReqAct001_RoutingRuleChangesAreRecorded(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	dl := raCreateDownloader(t, app, "qbit")
	lib := raCreateLibrary(t, app, "UHD")
	nt := raCreateTemplate(t, app, "Movies", true)

	rule := raCreateRule(t, app, raRuleBody("4K", &dl.ID, &lib.ID, &nt.ID))
	id := rule.ID.String()
	path := "/api/v1/routing/rules/" + id

	evs := subjectEvents(t, app, activity.SubjectRoutingRule, id)
	wantKinds(t, evs, "routing_rule.created")
	assertAdminChange(t, app, evs[0], activity.SubjectRoutingRule, id)
	for _, ref := range []struct {
		typ model.ActivitySubjectType
		id  uuid.UUID
	}{{activity.SubjectDownloader, dl.ID}, {activity.SubjectLibrary, lib.ID}, {activity.SubjectNameTemplate, nt.ID}} {
		if !raHasRelated(evs[0], ref.typ, ref.id) {
			t.Errorf("created subjects = %+v, want %s/%s related", evs[0].Subjects, ref.typ, ref.id)
		}
	}
	created := decodeConfigData(t, evs[0])
	if created.Before != nil || created.After["name"] != "4K" || created.After["enabled"] != true ||
		created.After["downloaderId"] != dl.ID.String() || created.After["libraryId"] != lib.ID.String() ||
		created.After["nameTemplateId"] != nt.ID.String() || created.After["continue"] != false {
		t.Errorf("created data = %+v", created)
	}
	if cond, _ := created.After["conditions"].(map[string]any); cond["op"] != "==" {
		t.Errorf("created conditions = %#v, want the decoded tree", created.After["conditions"])
	}
	for _, f := range []string{"id", "position", "createdAt", "updatedAt"} {
		if _, ok := created.After[f]; ok {
			t.Errorf("snapshot holds %q", f)
		}
	}
	if evs[0].Summary != `Routing rule "4K" created` {
		t.Errorf("summary = %q", evs[0].Summary)
	}

	t.Run("saving with no changes writes none", func(t *testing.T) {
		app.PUT(t, path, raRuleBody("4K", &dl.ID, &lib.ID, &nt.ID), nil, http.StatusOK)
		wantKinds(t, subjectEvents(t, app, activity.SubjectRoutingRule, id), "routing_rule.created")
	})

	t.Run("update", func(t *testing.T) {
		app.PUT(t, path, raRuleBody("UHD", &dl.ID, nil, &nt.ID), nil, http.StatusOK)
		evs := subjectEvents(t, app, activity.SubjectRoutingRule, id)
		wantKinds(t, evs, "routing_rule.created", "routing_rule.updated")
		assertAdminChange(t, app, evs[1], activity.SubjectRoutingRule, id)
		d := decodeConfigData(t, evs[1])
		if d.Before["name"] != "4K" || d.After["name"] != "UHD" ||
			d.Before["libraryId"] != lib.ID.String() || d.After["libraryId"] != nil {
			t.Errorf("updated data = %+v", d)
		}
		if !raHasRelated(evs[1], activity.SubjectLibrary, lib.ID) {
			t.Errorf("subjects = %+v, want the library the rule referenced before related", evs[1].Subjects)
		}
	})

	t.Run("a validation failure writes none", func(t *testing.T) {
		body := raRuleBody("UHD", &dl.ID, nil, &nt.ID)
		body["saveTo"] = "relative/path"
		app.PUT(t, path, body, nil, http.StatusUnprocessableEntity)
		wantKinds(t, subjectEvents(t, app, activity.SubjectRoutingRule, id), "routing_rule.created", "routing_rule.updated")
	})

	t.Run("a database failure after the before was read writes none", func(t *testing.T) {
		qaExec(t, app, `ALTER TABLE routing_rule ADD CONSTRAINT ra_reject_name CHECK (name <> 'rejected')`)
		app.PUT(t, path, raRuleBody("rejected", &dl.ID, nil, &nt.ID), nil, http.StatusUnprocessableEntity)
		wantKinds(t, subjectEvents(t, app, activity.SubjectRoutingRule, id), "routing_rule.created", "routing_rule.updated")
		var got model.RoutingRule
		app.GET(t, path, &got, http.StatusOK)
		if got.Name != "UHD" {
			t.Errorf("name after the failed save = %q, want it unchanged", got.Name)
		}
	})

	t.Run("delete", func(t *testing.T) {
		app.DELETE(t, path, http.StatusNoContent)
		evs := subjectEvents(t, app, activity.SubjectRoutingRule, id)
		wantKinds(t, evs, "routing_rule.created", "routing_rule.updated", "routing_rule.deleted")
		assertAdminChange(t, app, evs[2], activity.SubjectRoutingRule, id)
		if d := decodeConfigData(t, evs[2]); d.After != nil || d.Before["name"] != "UHD" {
			t.Errorf("deleted data = %+v", d)
		}

		app.DELETE(t, path, http.StatusNoContent)
		if n := len(subjectEvents(t, app, activity.SubjectRoutingRule, id)); n != 3 {
			t.Errorf("deleting a missing rule recorded something: %d events", n)
		}
	})
}

// REQ-ACT-001 — A reorder records one routing_rules.reordered event on
// routing_rule/all, with the order before and after as {id, name} lists and
// every rule whose place changed as a related subject. Submitting the
// current order, or an invalid one, records nothing.
func TestReqAct001_RoutingRuleReorderIsRecorded(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	a := raCreateRule(t, app, raRuleBody("a", nil, nil, nil))
	b := raCreateRule(t, app, raRuleBody("b", nil, nil, nil))
	c := raCreateRule(t, app, raRuleBody("c", nil, nil, nil))
	const path = "/api/v1/routing/rules/positions"
	reorder := func(status int, ids ...uuid.UUID) {
		t.Helper()
		app.PUT(t, path, map[string]any{"ids": ids}, nil, status)
	}
	all := func() []model.ActivityEvent { return subjectEvents(t, app, activity.SubjectRoutingRule, "all") }

	reorder(http.StatusOK, a.ID, b.ID, c.ID)
	if n := len(all()); n != 0 {
		t.Fatalf("submitting the current order recorded %d events", n)
	}
	reorder(http.StatusUnprocessableEntity, a.ID, b.ID)
	if n := len(all()); n != 0 {
		t.Fatalf("an invalid order recorded %d events", n)
	}

	reorder(http.StatusOK, b.ID, a.ID, c.ID)
	evs := all()
	wantKinds(t, evs, "routing_rules.reordered")
	e := evs[0]
	assertAdminChange(t, app, e, activity.SubjectRoutingRule, "all")
	if !raHasRelated(e, activity.SubjectRoutingRule, a.ID) || !raHasRelated(e, activity.SubjectRoutingRule, b.ID) {
		t.Errorf("subjects = %+v, want the moved rules related", e.Subjects)
	}
	if raHasRelated(e, activity.SubjectRoutingRule, c.ID) {
		t.Errorf("subjects = %+v, the unmoved rule is related", e.Subjects)
	}
	var d activity.RoutingRulesReorderedData
	if err := json.Unmarshal(e.Data, &d); err != nil {
		t.Fatal(err)
	}
	wantBefore := []activity.RuleRef{{ID: a.ID, Name: "a"}, {ID: b.ID, Name: "b"}, {ID: c.ID, Name: "c"}}
	wantAfter := []activity.RuleRef{{ID: b.ID, Name: "b"}, {ID: a.ID, Name: "a"}, {ID: c.ID, Name: "c"}}
	if !slices.Equal(d.Before, wantBefore) || !slices.Equal(d.After, wantAfter) {
		t.Errorf("data = %+v, want %v -> %v", d, wantBefore, wantAfter)
	}
	// The moved rules' own timelines show the reorder, but their own
	// snapshots never change with position.
	wantKinds(t, subjectEvents(t, app, activity.SubjectRoutingRule, a.ID.String()), "routing_rule.created", "routing_rules.reordered")

	reorder(http.StatusOK, b.ID, a.ID, c.ID)
	wantKinds(t, all(), "routing_rules.reordered")
}

// REQ-ACT-001 — Deleting a downloader, library or name template clears it
// from every routing rule that used it. Each such rule records
// routing_rule.updated with the field cleared and the delete as its cause,
// alongside the deleted entity's own event.
func TestReqAct001_DeletingARuleTargetRecordsTheRule(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	raCreateTemplate(t, app, "Default", true)

	cases := []struct {
		name  string
		kind  model.ActivitySubjectType
		field string
		make  func() (body map[string]any, id uuid.UUID, path string)
	}{
		{"downloader", activity.SubjectDownloader, "downloaderId", func() (map[string]any, uuid.UUID, string) {
			dl := raCreateDownloader(t, app, "doomed")
			return raRuleBody("uses downloader", &dl.ID, nil, nil), dl.ID, "/api/v1/downloaders/"
		}},
		{"library", activity.SubjectLibrary, "libraryId", func() (map[string]any, uuid.UUID, string) {
			lib := raCreateLibrary(t, app, "doomed")
			return raRuleBody("uses library", nil, &lib.ID, nil), lib.ID, "/api/v1/libraries/"
		}},
		{"name template", activity.SubjectNameTemplate, "nameTemplateId", func() (map[string]any, uuid.UUID, string) {
			nt := raCreateTemplate(t, app, "doomed", false)
			return raRuleBody("uses template", nil, nil, &nt.ID), nt.ID, "/api/v1/name-templates/"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, targetID, base := tc.make()
			rule := raCreateRule(t, app, body)
			untouched := raCreateRule(t, app, raRuleBody("untouched", nil, nil, nil))

			app.DELETE(t, base+targetID.String(), http.StatusNoContent)

			// The rules are recorded before the entity's own delete.
			target := subjectEvents(t, app, tc.kind, targetID.String())
			wantKinds(t, target[len(target)-2:], "routing_rule.updated", string(tc.kind)+".deleted")
			evs := subjectEvents(t, app, activity.SubjectRoutingRule, rule.ID.String())
			wantKinds(t, evs, "routing_rule.created", "routing_rule.updated")
			e := evs[1]
			assertAdminChange(t, app, e, activity.SubjectRoutingRule, rule.ID.String())
			d := decodeConfigData(t, e)
			if d.Before[tc.field] != targetID.String() || d.After[tc.field] != nil {
				t.Errorf("%s %v -> %v, want cleared", tc.field, d.Before[tc.field], d.After[tc.field])
			}
			if d.Before["name"] != d.After["name"] {
				t.Errorf("name changed: %+v", d)
			}
			want := activity.ConfigCause{Kind: tc.kind, ID: targetID.String()}
			if d.Cause == nil || *d.Cause != want {
				t.Errorf("cause = %+v, want %+v", d.Cause, want)
			}
			if !raHasRelated(e, tc.kind, targetID) {
				t.Errorf("subjects = %+v, want the deleted %s related", e.Subjects, tc.kind)
			}
			var got model.RoutingRule
			app.GET(t, "/api/v1/routing/rules/"+rule.ID.String(), &got, http.StatusOK)
			if got.DownloaderID != nil || got.LibraryID != nil || got.NameTemplateID != nil {
				t.Errorf("rule after the delete = %+v, want every target cleared", got)
			}
			wantKinds(t, subjectEvents(t, app, activity.SubjectRoutingRule, untouched.ID.String()), "routing_rule.created")
		})
	}
}

// REQ-ACT-001 — Every change to a name template records who made it and the
// template before and after. A no-op save, a validation failure and a
// database failure (a duplicate name) record nothing.
func TestReqAct001_NameTemplateChangesAreRecorded(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))

	nt := raCreateTemplate(t, app, "Movies", false)
	id := nt.ID.String()
	path := "/api/v1/name-templates/" + id

	evs := subjectEvents(t, app, activity.SubjectNameTemplate, id)
	wantKinds(t, evs, "name_template.created")
	assertAdminChange(t, app, evs[0], activity.SubjectNameTemplate, id)
	if len(evs[0].Subjects) != 1 {
		t.Errorf("subjects = %+v, want only the template", evs[0].Subjects)
	}
	created := decodeConfigData(t, evs[0])
	if created.Before != nil || created.After["name"] != "Movies" || created.After["type"] != "movie" ||
		created.After["template"] != "{{.Media.Title}}" || created.After["movieDirTemplate"] != "{{.Media.Title}}" ||
		created.After["seriesShowTemplate"] != nil || created.After["default"] != false {
		t.Errorf("created data = %+v", created)
	}
	for _, f := range []string{"id", "createdAt", "updatedAt"} {
		if _, ok := created.After[f]; ok {
			t.Errorf("snapshot holds %q", f)
		}
	}
	if evs[0].Summary != `Name template "Movies" created` {
		t.Errorf("summary = %q", evs[0].Summary)
	}

	app.PUT(t, path, raTemplateBody("Movies", "{{.Media.Title}}", false), nil, http.StatusOK)
	wantKinds(t, subjectEvents(t, app, activity.SubjectNameTemplate, id), "name_template.created")

	app.PUT(t, path, raTemplateBody("Films", "{{.Media.Title}} ({{.Media.Year}})", false), nil, http.StatusOK)
	evs = subjectEvents(t, app, activity.SubjectNameTemplate, id)
	wantKinds(t, evs, "name_template.created", "name_template.updated")
	assertAdminChange(t, app, evs[1], activity.SubjectNameTemplate, id)
	if d := decodeConfigData(t, evs[1]); d.Before["name"] != "Movies" || d.After["name"] != "Films" ||
		d.After["template"] != "{{.Media.Title}} ({{.Media.Year}})" {
		t.Errorf("updated data = %+v", d)
	}

	bad := raTemplateBody("Films", "{{.Media.Title}}", false)
	delete(bad, "movieDirTemplate")
	app.PUT(t, path, bad, nil, http.StatusUnprocessableEntity)

	// A duplicate name fails in the database, after the before was read and
	// after the promotion demoted the current default: all of it rolls back.
	other := raCreateTemplate(t, app, "Other", true)
	app.PUT(t, path, raTemplateBody("Other", "{{.Media.Title}}", true), nil, http.StatusConflict)
	wantKinds(t, subjectEvents(t, app, activity.SubjectNameTemplate, id), "name_template.created", "name_template.updated")
	wantKinds(t, subjectEvents(t, app, activity.SubjectNameTemplate, other.ID.String()), "name_template.created")
	var got model.NameTemplate
	app.GET(t, "/api/v1/name-templates/"+other.ID.String(), &got, http.StatusOK)
	if !got.Default {
		t.Error("the failed promotion left its demotion behind")
	}

	app.DELETE(t, path, http.StatusNoContent)
	evs = subjectEvents(t, app, activity.SubjectNameTemplate, id)
	wantKinds(t, evs, "name_template.created", "name_template.updated", "name_template.deleted")
	assertAdminChange(t, app, evs[2], activity.SubjectNameTemplate, id)
	if d := decodeConfigData(t, evs[2]); d.After != nil || d.Before["name"] != "Films" {
		t.Errorf("deleted data = %+v", d)
	}
	app.DELETE(t, path, http.StatusNoContent)
	if n := len(subjectEvents(t, app, activity.SubjectNameTemplate, id)); n != 3 {
		t.Errorf("deleting a missing template recorded something: %d events", n)
	}
}

// REQ-ACT-001 — Making a name template the default, by create or update,
// demotes its type's previous default in the same transaction; the demotion
// records name_template.updated with the promoted template as its cause.
func TestReqAct001_NameTemplateDemotionIsRecorded(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))

	assertDemoted := func(t *testing.T, demoted, promoted model.NameTemplate) {
		t.Helper()
		var got model.NameTemplate
		app.GET(t, "/api/v1/name-templates/"+demoted.ID.String(), &got, http.StatusOK)
		if got.Default {
			t.Fatalf("%s is still the default", demoted.Name)
		}
		last := raLastEvent(t, app, activity.SubjectNameTemplate, demoted.ID.String())
		if last.Kind != "name_template.updated" {
			t.Fatalf("last event = %s, want name_template.updated", last.Kind)
		}
		assertAdminChange(t, app, last, activity.SubjectNameTemplate, demoted.ID.String())
		d := decodeConfigData(t, last)
		if d.Before["default"] != true || d.After["default"] != false {
			t.Errorf("default %v -> %v, want true -> false", d.Before["default"], d.After["default"])
		}
		want := activity.ConfigCause{Kind: activity.SubjectNameTemplate, ID: promoted.ID.String()}
		if d.Cause == nil || *d.Cause != want {
			t.Errorf("cause = %+v, want %+v", d.Cause, want)
		}
		if !raHasRelated(last, activity.SubjectNameTemplate, promoted.ID) {
			t.Errorf("subjects = %+v, want the promoted template related", last.Subjects)
		}
	}

	first := raCreateTemplate(t, app, "first", true)
	second := raCreateTemplate(t, app, "second", true)
	t.Run("by a create", func(t *testing.T) {
		wantKinds(t, subjectEvents(t, app, activity.SubjectNameTemplate, first.ID.String()),
			"name_template.created", "name_template.updated")
		assertDemoted(t, first, second)
	})

	t.Run("by an update", func(t *testing.T) {
		third := raCreateTemplate(t, app, "third", false)
		app.PUT(t, "/api/v1/name-templates/"+third.ID.String(), raTemplateBody("third", "{{.Media.Title}}", true), nil, http.StatusOK)
		assertDemoted(t, second, third)
		evs := subjectEvents(t, app, activity.SubjectNameTemplate, third.ID.String())
		wantKinds(t, evs, "name_template.created", "name_template.updated", "name_template.updated")
		if d := decodeConfigData(t, evs[1]); d.Before["default"] != false || d.After["default"] != true || d.Cause != nil {
			t.Errorf("promotion data = %+v", d)
		}
	})

	t.Run("a series default is not demoted by a movie promotion", func(t *testing.T) {
		var series model.NameTemplate
		app.POST(t, "/api/v1/name-templates", map[string]any{
			"name": "series", "type": "series", "template": "{{.Media.Title}}", "default": true,
		}, &series, http.StatusCreated)
		raCreateTemplate(t, app, "fourth", true)
		wantKinds(t, subjectEvents(t, app, activity.SubjectNameTemplate, series.ID.String()), "name_template.created")
	})
}

// REQ-ACT-001 — Each name template type keeps exactly one default: unsetting
// the default (422) or deleting it (409) is refused, leaves it the default
// and records nothing.
func TestReqAct001_DefaultNameTemplateCannotBeUnsetOrDeleted(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	def := raCreateTemplate(t, app, "Default", true)
	path := "/api/v1/name-templates/" + def.ID.String()

	var pd apperrors.ProblemDetails
	app.PUT(t, path, raTemplateBody("Default", "{{.Media.Title}}", false), &pd, http.StatusUnprocessableEntity)
	if len(pd.Errors) != 1 || pd.Errors[0].Location != "body.default" || pd.Errors[0].Message != "make another template the default instead" {
		t.Errorf("unset problem = %+v", pd)
	}

	moved := raTemplateBody("Default", "{{.Media.Title}}", true)
	moved["type"] = "series"
	app.PUT(t, path, moved, nil, http.StatusUnprocessableEntity)

	pd = apperrors.ProblemDetails{}
	app.Do(t, http.MethodDelete, path, nil, &pd, http.StatusConflict)
	if want := `"Default" is the default movie template: make another movie template the default first`; pd.Detail != want {
		t.Errorf("delete detail = %q, want %q", pd.Detail, want)
	}

	var got model.NameTemplate
	app.GET(t, path, &got, http.StatusOK)
	if !got.Default || got.Type != "movie" {
		t.Errorf("template after the refusals = %+v, want still the movie default", got)
	}
	wantKinds(t, subjectEvents(t, app, activity.SubjectNameTemplate, def.ID.String()), "name_template.created")

	t.Run("once another template is the default, it can be deleted", func(t *testing.T) {
		raCreateTemplate(t, app, "Replacement", true)
		app.DELETE(t, path, http.StatusNoContent)
		wantKinds(t, subjectEvents(t, app, activity.SubjectNameTemplate, def.ID.String()),
			"name_template.created", "name_template.updated", "name_template.deleted")
	})
}

// REQ-ACT-001 — A fresh install's first startup records both default name
// templates under the system principal; a second startup records nothing.
func TestReqAct001_NameTemplateSeedsAreRecordedOnce(t *testing.T) {
	t.Parallel()
	r := repo.New(dbtest.New(t))
	act := service.NewActivityService(r)
	svc := service.NewNameTemplatesService(r, act)
	ctx := asStartup(context.Background())

	all := func() []model.ActivityEvent {
		t.Helper()
		page, err := act.List(ctx, service.ActivityFilter{KindPrefix: "name_template.", Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		return page.Events
	}

	if err := svc.SeedDefaults(ctx); err != nil {
		t.Fatalf("seed: %v", err)
	}
	evs := all()
	wantKinds(t, evs, "name_template.created", "name_template.created")
	types := map[any]bool{}
	for _, e := range evs {
		if e.ActorUserID != nil || e.ViaCredential != model.CredentialSystem || e.ViaDoor != model.DoorSystem ||
			e.ViaClient == nil || *e.ViaClient != "startup" {
			t.Errorf("%s attributed to %v via %s/%s/%v, want System(startup)", e.Kind, e.ActorUserID, e.ViaCredential, e.ViaDoor, e.ViaClient)
		}
		d := decodeConfigData(t, e)
		if d.After["default"] != true {
			t.Errorf("seeded template is not the default: %+v", d.After)
		}
		types[d.After["type"]] = true
	}
	if !types["movie"] || !types["series"] {
		t.Errorf("seeded types = %v, want movie and series", types)
	}

	if err := svc.SeedDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(all()); n != 2 {
		t.Errorf("a second startup recorded: %d events, want 2", n)
	}
}
