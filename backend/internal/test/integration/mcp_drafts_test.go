//go:build integration

package integration

import (
	"context"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

func fieldIs(path, litType, key string, value any) map[string]any {
	return map[string]any{
		"op":    "==",
		"left":  map[string]any{"kind": "field", "path": path},
		"right": map[string]any{"kind": "literal", "literal": map[string]any{"type": litType, key: value}},
	}
}

func with(body map[string]any, more map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range body {
		out[k] = v
	}
	for k, v := range more {
		out[k] = v
	}
	return out
}

type mcpDraftRef struct {
	ID    *string
	Name  string
	Draft bool
}

type mcpRouting struct {
	Downloader, Library, NameTemplate *mcpRef
	SaveTo                            *string
	Defaults                          []string
	Rules                             []struct {
		Rule    mcpDraftRef
		Outcome string
	}
	Missing         []struct{ Path string }
	SaveToUnchecked bool
}

// asSaved drops what only a draft's result has, so it compares equal to the
// result for the same rule saved.
func (r mcpRouting) asSaved() mcpRouting {
	r.SaveToUnchecked = false
	for i := range r.Rules {
		r.Rules[i].Rule = mcpDraftRef{Name: r.Rules[i].Rule.Name}
	}
	return r
}

func (r mcpRouting) outcomes() string {
	var out []string
	for _, rule := range r.Rules {
		out = append(out, rule.Rule.Name+":"+rule.Outcome)
	}
	return strings.Join(out, " ")
}

func TestReqMCP007_ADraftRuleRoutesAsItWouldSaved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	app := testapp.New(t, dbtest.New(t))
	seeded := seedSimMovie(t, ctx, app.Repo, 0)
	nineties, err := app.Repo.CreateLibrary(ctx, repo.CreateLibraryParams{Name: "Nineties", Type: "movie", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var all model.RoutingRule
	allBody := makeRoutingRuleBody("all", fieldIs("media.type", "enum", "str", "movie"))
	app.POST(t, "/api/v1/routing/rules", allBody, &all, http.StatusCreated)
	draft := with(makeRoutingRuleBody("nineties", fieldIs("media.year", "int", "int", 1999)), map[string]any{
		"libraryId": nineties.ID, "saveTo": t.TempDir(),
	})

	session := readOnlySession(t, app)
	simulate := func(rule map[string]any) (out mcpRouting) {
		args := map[string]any{
			"mediaType": "movie", "media": map[string]any{"mediaItemId": seeded.mediaID},
			"release": map[string]any{"title": "The Matrix 1999 1080p BluRay x264-GRP"},
		}
		if rule != nil {
			args["rule"] = rule
		}
		callTool(t, session, "simulate_routing", args, &out)
		return out
	}

	before := rowCounts(t, ctx, app.Repo)
	last := simulate(draft)
	if got := last.outcomes(); got != "all:applied nineties:skipped" {
		t.Errorf("a new rule without a position: %s, want it last", got)
	}
	first := simulate(with(draft, map[string]any{"position": 1}))
	if got := first.outcomes(); got != "nineties:applied all:skipped" {
		t.Errorf("a new rule in first place: %s", got)
	}
	if r := first.Rules[0].Rule; !r.Draft || r.ID != nil || first.Rules[1].Rule.Draft {
		t.Errorf("rules = %+v, want only the new one marked as a draft, with no id", first.Rules)
	}
	if first.Library == nil || first.Library.ID != nineties.ID.String() {
		t.Errorf("library = %+v, want the draft's", first.Library)
	}
	off := simulate(with(allBody, map[string]any{"id": all.ID, "enabled": false}))
	if r := off.Rules[0].Rule; off.outcomes() != "all:skipped" || !r.Draft || r.ID == nil || *r.ID != all.ID.String() {
		t.Errorf("the saved rule turned off: %+v", off.Rules)
	}
	if after := rowCounts(t, ctx, app.Repo); after != before {
		t.Fatalf("rows (activity, wants, jobs) %v → %v: simulating wrote", before, after)
	}
	if rules, err := app.Repo.ListRoutingRules(ctx); err != nil || len(rules) != 1 || !rules[0].Enabled {
		t.Fatalf("rules = %+v (%v), want the saved one untouched", rules, err)
	}

	var saved model.RoutingRule
	app.POST(t, "/api/v1/routing/rules", draft, &saved, http.StatusCreated)
	if got := simulate(nil); !reflect.DeepEqual(got.asSaved(), last.asSaved()) {
		t.Errorf("saved: %+v\ndraft: %+v", got, last)
	}
	app.PUT(t, "/api/v1/routing/rules/positions", map[string]any{"ids": []uuid.UUID{saved.ID, all.ID}}, nil, http.StatusOK)
	if got := simulate(nil); !reflect.DeepEqual(got.asSaved(), first.asSaved()) {
		t.Errorf("saved in first place: %+v\ndraft: %+v", got, first)
	}
}

// A draft is refused for what a save refuses, except that its folder isn't
// looked up: a read-only token mustn't learn which folders the server has.
func TestReqMCP007_ADraftRuleIsCheckedWithoutTouchingTheDisk(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	app := testapp.New(t, dbtest.New(t))
	seedSimMovie(t, ctx, app.Repo, 0)
	session := readOnlySession(t, app)
	rule := makeRoutingRuleBody("r", fieldIs("media.type", "enum", "str", "movie"))
	args := func(more map[string]any) map[string]any {
		return map[string]any{"mediaType": "movie", "release": map[string]any{"title": "Dune 2021 1080p"}, "rule": with(rule, more)}
	}

	there, gone := t.TempDir(), filepath.Join(t.TempDir(), "gone")
	for _, dir := range []string{there, gone} {
		var sim mcpRouting
		callTool(t, session, "simulate_routing", args(map[string]any{"saveTo": dir}), &sim)
		if !sim.SaveToUnchecked || sim.SaveTo == nil || *sim.SaveTo != dir {
			t.Errorf("saveTo %s: %+v, want it used and reported unchecked", dir, sim)
		}
	}
	app.POST(t, "/api/v1/routing/rules", with(rule, map[string]any{"saveTo": gone}), nil, http.StatusUnprocessableEntity)

	for field, more := range map[string]map[string]any{
		"rule.saveTo":          {"saveTo": "downloads"},
		"rule.name":            {"name": ""},
		"rule.libraryId":       {"libraryId": uuid.New()},
		"rule.position":        {"position": 2},
		"rule.conditions.left": {"conditions": fieldIs("no.such.field", "enum", "str", "movie")},
	} {
		if e := callToolError(t, session, "simulate_routing", args(more)); e.Kind != "validation" || !e.names(field) {
			t.Errorf("%v: %+v, want %s refused", more, e, field)
		}
	}
	if e := callToolError(t, session, "simulate_routing", args(map[string]any{"id": uuid.New()})); e.Kind != "not_found" || !strings.Contains(e.Detail, "get_configuration") {
		t.Errorf("an unknown rule: %+v", e)
	}
}

type mcpQuality struct {
	Profile  mcpDraftRef
	Releases []struct {
		Title, Verdict, LostOn string
		Score                  int
		RejectedBy             *struct{ Check string }
		Formats                []struct {
			CustomFormat mcpDraftRef
			Weight       int
			Matched      string
		}
	}
}

func (q mcpQuality) asSaved() mcpQuality {
	q.Profile = mcpDraftRef{Name: q.Profile.Name}
	for _, r := range q.Releases {
		for i := range r.Formats {
			r.Formats[i].CustomFormat = mcpDraftRef{Name: r.Formats[i].CustomFormat.Name}
		}
	}
	return q
}

func (q mcpQuality) verdicts() string {
	var out []string
	for _, r := range q.Releases {
		v := r.Verdict
		if r.RejectedBy != nil {
			v += ":" + r.RejectedBy.Check
		}
		out = append(out, v)
	}
	return strings.Join(out, " ")
}

func TestReqMCP007_ADraftProfileJudgesAsItWouldSaved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	app := testapp.New(t, dbtest.New(t))
	seeded := seedSimMovie(t, ctx, app.Repo, 0)
	session := readOnlySession(t, app)
	simulate := func(more map[string]any) (out mcpQuality) {
		callTool(t, session, "simulate_quality", with(map[string]any{"releases": []map[string]any{
			releaseBody(simResult("web", "The Matrix 1999 1080p WEB-DL x264-GRP", 8<<30, 20)),
			releaseBody(simResult("bluray", "The Matrix 1999 1080p BluRay x264-GRP", 8<<30, 20)),
			releaseBody(simResult("uhd", "The Matrix 1999 2160p WEB-DL x265-GRP", 8<<30, 20)),
		}}, more), &out)
		return out
	}

	var format model.CustomFormat
	formatBody := map[string]any{"name": "hd", "domain": "movie", "conditions": fieldIs("quality.resolution", "enum", "str", "1080p")}
	app.POST(t, "/api/v1/custom-formats", formatBody, &format, http.StatusCreated)
	web, uhd, bluray := map[string]any{"source": "WEB-DL", "resolution": "1080p"}, map[string]any{"source": "WEB-DL", "resolution": "2160p"},
		map[string]any{"source": "BluRay", "resolution": "1080p"}
	profile := map[string]any{
		"name": "web first", "domain": "movie", "bins": []any{web, bluray, uhd}, "cutoff": web, "minSeeders": 5,
		"gates":   []any{map[string]any{"name": "no 4K", "tree": fieldIs("quality.resolution", "enum", "str", "2160p")}},
		"formats": []any{map[string]any{"customFormatId": format.ID, "weight": 10}},
	}

	before := rowCounts(t, ctx, app.Repo)
	if got := simulate(map[string]any{"profileId": seeded.profileID}); got.verdicts() != "rejected:bin grabbed rejected:bin" || got.Profile.Draft {
		t.Fatalf("the saved profile: %+v", got)
	}
	added := simulate(map[string]any{"profile": profile})
	if added.verdicts() != "grabbed runner_up rejected:no 4K" || added.Releases[0].Score != 10 || !added.Profile.Draft || added.Profile.ID != nil {
		t.Errorf("a new profile: %+v", added)
	}
	replaced := simulate(map[string]any{"profile": with(profile, map[string]any{"id": seeded.profileID})})
	if id := replaced.Profile.ID; id == nil || *id != seeded.profileID.String() || !reflect.DeepEqual(replaced.asSaved(), added.asSaved()) {
		t.Errorf("a changed profile: %+v", replaced)
	}

	// The saved profile doesn't score the format, so the draft brings a weight.
	scored := simulate(map[string]any{"profileId": seeded.profileID, "customFormat": with(formatBody, map[string]any{"name": "new", "weight": 7})})
	if r := scored.Releases[1]; r.Score != 7 || len(r.Formats) != 1 || !r.Formats[0].CustomFormat.Draft || r.Formats[0].CustomFormat.ID != nil {
		t.Errorf("a new custom format: %+v", scored)
	}
	// The draft profile does, so the draft format keeps that weight.
	changed := map[string]any{"name": "uhd", "domain": "movie", "conditions": fieldIs("quality.resolution", "enum", "str", "2160p")}
	both := simulate(map[string]any{"profile": profile, "customFormat": with(changed, map[string]any{"id": format.ID})})
	if r := both.Releases; r[0].Score != 0 || r[2].Score != 10 || len(r[0].Formats) != 1 || r[0].Formats[0].Weight != 10 {
		t.Errorf("a changed custom format: %+v", both)
	}
	if after := rowCounts(t, ctx, app.Repo); after != before {
		t.Fatalf("rows (activity, wants, jobs) %v → %v: simulating wrote", before, after)
	}

	key := func(b map[string]any) map[string]any {
		return map[string]any{"Source": b["source"], "Resolution": b["resolution"], "Modifier": ""}
	}
	var saved struct{ ID uuid.UUID }
	app.POST(t, "/api/v1/quality-profiles", with(profile, map[string]any{
		"bins": []any{key(web), key(bluray), key(uhd)}, "cutoff": key(web),
	}), &saved, http.StatusCreated)
	if got := simulate(map[string]any{"profileId": saved.ID}); !reflect.DeepEqual(got.asSaved(), added.asSaved()) {
		t.Errorf("saved: %+v\ndraft: %+v", got, added)
	}
}

func TestReqMCP007_ADraftProfileIsCheckedAsASaveWouldBe(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	app := testapp.New(t, dbtest.New(t))
	seeded := seedSimMovie(t, ctx, app.Repo, 0)
	session := readOnlySession(t, app)
	web := map[string]any{"source": "WEB-DL", "resolution": "1080p"}
	profile := map[string]any{"name": "p", "domain": "movie", "bins": []any{web}, "cutoff": web, "minSeeders": 0}
	format := map[string]any{"name": "f", "domain": "movie", "conditions": fieldIs("quality.resolution", "enum", "str", "1080p"), "weight": 1}
	withProfile := func(more map[string]any) map[string]any { return map[string]any{"profile": with(profile, more)} }
	withFormat := func(more map[string]any) map[string]any {
		return map[string]any{"profileId": seeded.profileID, "customFormat": with(format, more)}
	}
	unweighted := withFormat(nil)
	delete(unweighted["customFormat"].(map[string]any), "weight")

	for _, tc := range []struct {
		field string
		args  map[string]any
	}{
		{"profileId", map[string]any{}},
		{"profileId", map[string]any{"profileId": seeded.profileID, "profile": profile}},
		{"profile.name", withProfile(map[string]any{"name": ""})},
		{"profile.cutoff", withProfile(map[string]any{"cutoff": map[string]any{"source": "BluRay", "resolution": "1080p"}})},
		{"profile.formats[0].customFormatId", withProfile(map[string]any{"formats": []any{map[string]any{"customFormatId": uuid.New(), "weight": 1}}})},
		{"profile.gates[0].tree.left", withProfile(map[string]any{"gates": []any{map[string]any{"name": "g", "tree": fieldIs("no.such.field", "enum", "str", "x")}}})},
		{"customFormat.name", withFormat(map[string]any{"name": ""})},
		{"customFormat.domain", withFormat(map[string]any{"domain": "series"})},
		{"customFormat.weight", unweighted},
	} {
		args := with(tc.args, map[string]any{"releases": []any{map[string]any{"title": "Dune 2021 1080p"}}})
		if e := callToolError(t, session, "simulate_quality", args); e.Kind != "validation" || !e.names(tc.field) {
			t.Errorf("%+v, want %s refused", e, tc.field)
		}
	}
	for _, args := range []map[string]any{
		withProfile(map[string]any{"id": uuid.New()}), withFormat(map[string]any{"id": uuid.New()}),
	} {
		args["releases"] = []any{map[string]any{"title": "Dune 2021 1080p"}}
		if e := callToolError(t, session, "simulate_quality", args); e.Kind != "not_found" || !strings.Contains(e.Detail, "get_configuration") {
			t.Errorf("an unknown id: %+v, want a pointer to get_configuration", e)
		}
	}
}
