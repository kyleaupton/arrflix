//go:build integration

package integration

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// guardNoWriter lists the manifest kinds nothing writes, with why. A kind
// listed here has no entry in guardKinds and no registered event.
var guardNoWriter = map[configmanifest.Kind]string{
	configmanifest.KindSizeDefaults: "seeded by migration; no service writes it",
}

// guardState carries ids between one entry's operations (create, then update,
// then delete the same entity).
type guardState map[string]uuid.UUID

// guardOp is one write operation. run performs it and returns the subject id
// the event it records is expected on.
type guardOp struct {
	verb string
	run  func(t *testing.T, app *testapp.App, st guardState) string
}

// guardAtStartup lists the kinds whose only writer runs at startup, which
// testapp performs when it boots. Their operations find the subject the boot
// wrote, and record nothing themselves.
var guardAtStartup = map[configmanifest.Kind]bool{
	configmanifest.KindVAPIDConfig: true,
}

// guardKinds is every configuration manifest kind's write operations, run in
// order. Each must record exactly one <kind>.<verb> event on its subject.
var guardKinds = map[configmanifest.Kind][]guardOp{
	configmanifest.KindDownloader: {
		{"created", func(t *testing.T, app *testapp.App, st guardState) string {
			st["downloader"] = raCreateDownloader(t, app, "guard").ID
			return st["downloader"].String()
		}},
		{"updated", func(t *testing.T, app *testapp.App, st guardState) string {
			app.PUT(t, "/api/v1/downloaders/"+st["downloader"].String(), downloaderBody("guard-renamed", "", false), nil, http.StatusOK)
			return st["downloader"].String()
		}},
		{"deleted", func(t *testing.T, app *testapp.App, st guardState) string {
			app.DELETE(t, "/api/v1/downloaders/"+st["downloader"].String(), http.StatusNoContent)
			return st["downloader"].String()
		}},
	},
	configmanifest.KindLibrary: {
		{"created", func(t *testing.T, app *testapp.App, st guardState) string {
			st["library"] = raCreateLibrary(t, app, "guard").ID
			return st["library"].String()
		}},
		{"updated", func(t *testing.T, app *testapp.App, st guardState) string {
			app.PUT(t, "/api/v1/libraries/"+st["library"].String(), makeCreateBody("guard-renamed", "movie", t.TempDir(), true, false), nil, http.StatusOK)
			return st["library"].String()
		}},
		{"deleted", func(t *testing.T, app *testapp.App, st guardState) string {
			app.DELETE(t, "/api/v1/libraries/"+st["library"].String(), http.StatusNoContent)
			return st["library"].String()
		}},
	},
	configmanifest.KindNameTemplate: {
		{"created", func(t *testing.T, app *testapp.App, st guardState) string {
			st["template"] = raCreateTemplate(t, app, "guard", false).ID
			return st["template"].String()
		}},
		{"updated", func(t *testing.T, app *testapp.App, st guardState) string {
			app.PUT(t, "/api/v1/name-templates/"+st["template"].String(), raTemplateBody("guard-renamed", "{{.Media.Title}}", false), nil, http.StatusOK)
			return st["template"].String()
		}},
		{"deleted", func(t *testing.T, app *testapp.App, st guardState) string {
			app.DELETE(t, "/api/v1/name-templates/"+st["template"].String(), http.StatusNoContent)
			return st["template"].String()
		}},
	},
	configmanifest.KindRoutingRule: {
		{"created", func(t *testing.T, app *testapp.App, st guardState) string {
			st["rule"] = raCreateRule(t, app, raRuleBody("guard", nil, nil, nil)).ID
			return st["rule"].String()
		}},
		{"updated", func(t *testing.T, app *testapp.App, st guardState) string {
			app.PUT(t, "/api/v1/routing/rules/"+st["rule"].String(), raRuleBody("guard-renamed", nil, nil, nil), nil, http.StatusOK)
			return st["rule"].String()
		}},
		{"deleted", func(t *testing.T, app *testapp.App, st guardState) string {
			app.DELETE(t, "/api/v1/routing/rules/"+st["rule"].String(), http.StatusNoContent)
			return st["rule"].String()
		}},
	},
	configmanifest.KindQualityProfile: {
		{"created", func(t *testing.T, app *testapp.App, st guardState) string {
			st["profile"] = qaCreateProfile(t, app, "guard", nil).ID
			return st["profile"].String()
		}},
		{"updated", func(t *testing.T, app *testapp.App, st guardState) string {
			app.PUT(t, "/api/v1/quality-profiles/"+st["profile"].String(), qaProfileBody("guard-renamed", []parsing.BinKey{qaBluray1080, qaWebdl1080}, nil, nil), nil, http.StatusOK)
			return st["profile"].String()
		}},
		{"deleted", func(t *testing.T, app *testapp.App, st guardState) string {
			app.DELETE(t, "/api/v1/quality-profiles/"+st["profile"].String(), http.StatusNoContent)
			return st["profile"].String()
		}},
	},
	configmanifest.KindCustomFormat: {
		{"created", func(t *testing.T, app *testapp.App, st guardState) string {
			st["format"] = qaCreateFormat(t, app, "guard").ID
			return st["format"].String()
		}},
		{"updated", func(t *testing.T, app *testapp.App, st guardState) string {
			app.PUT(t, "/api/v1/custom-formats/"+st["format"].String(), qaFormatBody(t, "guard-renamed"), nil, http.StatusOK)
			return st["format"].String()
		}},
		{"deleted", func(t *testing.T, app *testapp.App, st guardState) string {
			app.DELETE(t, "/api/v1/custom-formats/"+st["format"].String(), http.StatusNoContent)
			return st["format"].String()
		}},
	},
	configmanifest.KindTierBindings: {
		{"updated", func(t *testing.T, app *testapp.App, st guardState) string {
			p := qaCreateProfile(t, app, "guard-bound", nil)
			app.PUT(t, "/api/v1/quality-tiers", map[string]any{"tier": "HD", "domain": "movie", "profileId": p.ID}, nil, http.StatusOK)
			return "all"
		}},
	},
	configmanifest.KindEmailProvider: {
		{"created", func(t *testing.T, app *testapp.App, st guardState) string {
			app.PUT(t, "/api/v1/settings/email", emailBody("guard@test.local", "pw"), nil, http.StatusOK)
			return emailProviderID(t, app)
		}},
		{"updated", func(t *testing.T, app *testapp.App, st guardState) string {
			app.PUT(t, "/api/v1/settings/email", emailBody("guard-renamed@test.local", ""), nil, http.StatusOK)
			return emailProviderID(t, app)
		}},
	},
	configmanifest.KindSetting: {
		{"created", func(t *testing.T, app *testapp.App, st guardState) string {
			app.Do(t, http.MethodPatch, "/api/v1/settings", map[string]any{"key": "site.title", "value": "Guard"}, nil, http.StatusNoContent)
			return "site.title"
		}},
		{"updated", func(t *testing.T, app *testapp.App, st guardState) string {
			app.Do(t, http.MethodPatch, "/api/v1/settings", map[string]any{"key": "site.title", "value": "Guard renamed"}, nil, http.StatusNoContent)
			return "site.title"
		}},
	},
	configmanifest.KindVAPIDConfig: {
		{"created", func(t *testing.T, app *testapp.App, st guardState) string {
			vapid, found, err := app.Repo.GetVAPIDConfig(context.Background())
			if err != nil || !found {
				t.Fatalf("vapid config: found=%v err=%v", found, err)
			}
			return vapid.ID.String()
		}},
	},
}

// guardExtra is a write that records an event other than its own entity's
// <kind>.<verb>: an operation over several entities, or a cascade into
// another kind. kind is the event it must record on the subject run returns.
type guardExtra struct {
	name    string
	kind    string
	subject model.ActivitySubjectType
	run     func(t *testing.T, app *testapp.App) string
}

var guardExtras = []guardExtra{
	{"routing rule reorder", activity.KindRoutingRulesReordered, activity.SubjectRoutingRule, func(t *testing.T, app *testapp.App) string {
		a := raCreateRule(t, app, raRuleBody("guard-a", nil, nil, nil))
		b := raCreateRule(t, app, raRuleBody("guard-b", nil, nil, nil))
		var rules []model.RoutingRule
		app.GET(t, "/api/v1/routing/rules", &rules, http.StatusOK)
		ids := make([]uuid.UUID, 0, len(rules))
		for _, r := range rules {
			if r.ID != a.ID && r.ID != b.ID {
				ids = append(ids, r.ID)
			}
		}
		ids = append(ids, b.ID, a.ID)
		app.PUT(t, "/api/v1/routing/rules/positions", map[string]any{"ids": ids}, nil, http.StatusOK)
		return "all"
	}},
	{"downloader delete clears a routing rule", "routing_rule.updated", activity.SubjectRoutingRule, func(t *testing.T, app *testapp.App) string {
		dl := raCreateDownloader(t, app, "guard-cascade")
		rule := raCreateRule(t, app, raRuleBody("guard-dl", &dl.ID, nil, nil))
		app.DELETE(t, "/api/v1/downloaders/"+dl.ID.String(), http.StatusNoContent)
		return rule.ID.String()
	}},
	{"library delete clears a routing rule", "routing_rule.updated", activity.SubjectRoutingRule, func(t *testing.T, app *testapp.App) string {
		lib := raCreateLibrary(t, app, "guard-cascade")
		rule := raCreateRule(t, app, raRuleBody("guard-lib", nil, &lib.ID, nil))
		app.DELETE(t, "/api/v1/libraries/"+lib.ID.String(), http.StatusNoContent)
		return rule.ID.String()
	}},
	{"name template delete clears a routing rule", "routing_rule.updated", activity.SubjectRoutingRule, func(t *testing.T, app *testapp.App) string {
		nt := raCreateTemplate(t, app, "guard-cascade", false)
		rule := raCreateRule(t, app, raRuleBody("guard-nt", nil, nil, &nt.ID))
		app.DELETE(t, "/api/v1/name-templates/"+nt.ID.String(), http.StatusNoContent)
		return rule.ID.String()
	}},
	{"custom format delete clears a quality profile's score", "quality_profile.updated", activity.SubjectQualityProfile, func(t *testing.T, app *testapp.App) string {
		cf := qaCreateFormat(t, app, "guard-cascade")
		p := qaCreateProfile(t, app, "guard-scored", map[uuid.UUID]int{cf.ID: 5})
		app.DELETE(t, "/api/v1/custom-formats/"+cf.ID.String(), http.StatusNoContent)
		return p.ID.String()
	}},
	{"default downloader demotion", "downloader.updated", activity.SubjectDownloader, func(t *testing.T, app *testapp.App) string {
		var first model.Downloader
		app.POST(t, "/api/v1/downloaders", downloaderBody("guard-default-1", "", true), &first, http.StatusCreated)
		app.POST(t, "/api/v1/downloaders", downloaderBody("guard-default-2", "", true), nil, http.StatusCreated)
		return first.ID.String()
	}},
	{"default name template demotion", "name_template.updated", activity.SubjectNameTemplate, func(t *testing.T, app *testapp.App) string {
		first := raCreateTemplate(t, app, "guard-default-1", true)
		raCreateTemplate(t, app, "guard-default-2", true)
		return first.ID.String()
	}},
}

// registeredConfigVerbs returns, per configuration kind, the verbs of the
// <kind>.<verb> events activity.Registered declares, and every other
// registered kind whose primary subject is a configuration entity.
func registeredConfigVerbs() (map[configmanifest.Kind][]string, []string) {
	configSubjects := map[model.ActivitySubjectType]bool{}
	for _, s := range activity.ConfigSubjects {
		configSubjects[s] = true
	}
	verbs := map[configmanifest.Kind][]string{}
	var others []string
	for _, ev := range activity.Registered {
		var primary model.ActivitySubjectType
		for _, s := range ev.Subjects() {
			if s.Role == model.ActivitySubjectPrimary {
				primary = s.Type
			}
		}
		if !configSubjects[primary] {
			continue
		}
		if verb, ok := strings.CutPrefix(ev.Kind(), string(primary)+"."); ok {
			verbs[configmanifest.Kind(primary)] = append(verbs[configmanifest.Kind(primary)], verb)
		} else {
			others = append(others, ev.Kind())
		}
	}
	return verbs, others
}

// guardCount is how many events of kind name the subject.
func guardCount(t *testing.T, app *testapp.App, typ model.ActivitySubjectType, id, kind string) int {
	t.Helper()
	page, err := app.Services.Activity.List(context.Background(), service.ActivityFilter{SubjectType: typ, SubjectID: id, KindPrefix: kind, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range page.Events {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

// REQ-ACT-001 — Every configuration entity records its changes. The table
// above holds each configuration manifest kind's write operations; each must
// record exactly one event of its kind. The test fails when a manifest kind
// has no entry (unless declared as having no writer), when an entry's verbs
// differ from the events registered for that kind, or when a registered
// event about configuration is covered by no operation.
func TestReqAct001_EveryConfigKindRecordsItsWrites(t *testing.T) {
	t.Parallel()

	registered, others := registeredConfigVerbs()
	for _, e := range configmanifest.Entities {
		ops, hasEntry := guardKinds[e.Kind]
		_, noWriter := guardNoWriter[e.Kind]
		switch {
		case noWriter && hasEntry:
			t.Errorf("%q is declared as having no writer but has an entry", e.Kind)
		case noWriter:
			if len(registered[e.Kind]) > 0 {
				t.Errorf("%q is declared as having no writer but registers events %v", e.Kind, registered[e.Kind])
			}
		case !hasEntry:
			t.Errorf("configuration kind %q has no entry: add its write operations to guardKinds", e.Kind)
		default:
			var verbs []string
			for _, op := range ops {
				verbs = append(verbs, op.verb)
			}
			want := slices.Clone(registered[e.Kind])
			sort.Strings(verbs)
			sort.Strings(want)
			if !slices.Equal(slices.Compact(verbs), want) {
				t.Errorf("%q: entry verbs %v, registered events %v", e.Kind, verbs, want)
			}
		}
	}
	for k := range guardKinds {
		if _, ok := configmanifest.Lookup(k); !ok {
			t.Errorf("entry for %q, which the manifest doesn't declare", k)
		}
	}
	for _, kind := range others {
		if !slices.ContainsFunc(guardExtras, func(x guardExtra) bool { return x.kind == kind }) {
			t.Errorf("registered configuration event %q has no entry in guardExtras", kind)
		}
	}
	if t.Failed() {
		return
	}

	app := testapp.New(t, dbtest.New(t))
	for _, e := range configmanifest.Entities {
		st := guardState{}
		for _, op := range guardKinds[e.Kind] {
			kind := string(e.Kind) + "." + op.verb
			t.Run(kind, func(t *testing.T) {
				typ := model.ActivitySubjectType(e.Kind)
				// A create's subject is only known after it runs, so the
				// count is taken over the whole kind.
				before := guardKindTotal(t, app, kind)
				id := op.run(t, app, st)
				if n := guardCount(t, app, typ, id, kind); n < 1 {
					t.Fatalf("%s/%s: no %s event", typ, id, kind)
				}
				want := 1
				if guardAtStartup[e.Kind] {
					want = 0
				}
				if added := guardKindTotal(t, app, kind) - before; added != want {
					t.Errorf("%s recorded %d %s events, want %d", op.verb, added, kind, want)
				}
			})
		}
	}
	for _, x := range guardExtras {
		t.Run(x.name, func(t *testing.T) {
			before := guardKindTotal(t, app, x.kind)
			id := x.run(t, app)
			if n := guardCount(t, app, x.subject, id, x.kind); n != 1 {
				t.Errorf("%s/%s: %d %s events, want 1", x.subject, id, n, x.kind)
			}
			if added := guardKindTotal(t, app, x.kind) - before; added != 1 {
				t.Errorf("recorded %d %s events, want 1", added, x.kind)
			}
		})
	}
	t.Run("every configuration event has a batch", func(t *testing.T) {
		configSubject := map[model.ActivitySubjectType]bool{}
		for _, s := range activity.ConfigSubjects {
			configSubject[s] = true
		}
		f := service.ActivityFilter{Limit: 200}
		seen := 0
		for {
			page, err := app.Services.Activity.List(context.Background(), f)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range page.Events {
				for _, sub := range e.Subjects {
					if sub.Role != model.ActivitySubjectPrimary || !configSubject[sub.Type] {
						continue
					}
					seen++
					if e.BatchID == nil {
						t.Errorf("%s on %s/%s has no batch id", e.Kind, sub.Type, sub.ID)
					}
				}
			}
			if page.NextCursor == "" {
				break
			}
			f.Cursor = page.NextCursor
		}
		if seen == 0 {
			t.Error("no configuration events to check")
		}
	})
}

// guardKindTotal is how many events of kind exist.
func guardKindTotal(t *testing.T, app *testapp.App, kind string) int {
	t.Helper()
	page, err := app.Services.Activity.List(context.Background(), service.ActivityFilter{KindPrefix: kind, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range page.Events {
		if e.Kind == kind {
			n++
		}
	}
	return n
}
