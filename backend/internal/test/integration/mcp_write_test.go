//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

type mcpWrite struct {
	BatchID *uuid.UUID
	Changes []struct {
		Action        string
		Entity        struct{ Type, ID, Name string }
		ChangedFields []string
		CausedBy      *struct{ Type, ID string }
	}
}

func (w mcpWrite) summary() string {
	var out []string
	for _, c := range w.Changes {
		line := c.Action + " " + c.Entity.Type
		if c.Entity.Name != "" {
			line += " " + c.Entity.Name
		}
		if len(c.ChangedFields) > 0 {
			line += " [" + strings.Join(c.ChangedFields, " ") + "]"
		}
		if c.CausedBy != nil {
			line += " by " + c.CausedBy.Type
		}
		out = append(out, line)
	}
	return strings.Join(out, ", ")
}

func rulesSession(t *testing.T, app *testapp.App) *mcp.ClientSession {
	t.Helper()
	return mcpConnect(t, app, mcpToken(t, app, adminID(t, app), model.APITokenPresetRules).Token)
}

func seedRules(t *testing.T, app *testapp.App) {
	t.Helper()
	ctx := principal.With(t.Context(), principal.System("test"))
	if err := app.Services.QualityProfiles.SeedDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.Services.NameTemplates.SeedDefaults(ctx); err != nil {
		t.Fatal(err)
	}
}

func rulesOf(t *testing.T, session *mcp.ClientSession) map[string]any {
	t.Helper()
	var out map[string]any
	callTool(t, session, "get_configuration", map[string]any{
		"sections": []string{"quality_profiles", "custom_formats", "tier_bindings", "routing_rules", "name_templates"},
	}, &out)
	// Custom formats and a profile's formats have no order of their own.
	byJSON := func(list []any) {
		slices.SortFunc(list, func(a, b any) int { return strings.Compare(mustJSON(t, a), mustJSON(t, b)) })
	}
	for _, section := range []string{"quality_profiles", "custom_formats", "name_templates"} {
		byJSON(out[section].([]any))
	}
	for _, p := range out["quality_profiles"].([]any) {
		byJSON(p.(map[string]any)["formats"].([]any))
	}
	return out
}

// REQ-MCP-006 — An agent changes every kind of rule with its own tools, in one
// batch, and undo_changes puts all of it back. Every change is attributed to
// the agent's token.
func TestReqMCP006_AnAgentChangesTheRulesAndUndoesThem(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	seedRules(t, app)
	session := rulesSession(t, app)
	var batch *uuid.UUID
	write := func(tool string, args map[string]any, want string) string {
		t.Helper()
		if batch != nil {
			args = with(args, map[string]any{"batchId": batch})
		}
		var w mcpWrite
		callTool(t, session, tool, args, &w)
		if got := w.summary(); got != want {
			t.Errorf("%s changed %q, want %q", tool, got, want)
		}
		if w.BatchID == nil || batch != nil && *w.BatchID != *batch {
			t.Fatalf("%s is in batch %v, want %v", tool, w.BatchID, batch)
		}
		batch = w.BatchID
		return w.Changes[0].Entity.ID
	}

	web, bluray := map[string]any{"source": "WEB-DL", "resolution": "1080p"}, map[string]any{"source": "BluRay", "resolution": "1080p"}
	format := map[string]any{"name": "Hi", "domain": "movie", "conditions": fieldIs("quality.resolution", "enum", "str", "1080p")}
	template := func(name string, isDefault bool) map[string]any {
		return raTemplateBody(name, "{{.Media.Title}}", isDefault)
	}
	rule := makeRoutingRuleBody("movies", fieldIs("media.type", "enum", "str", "movie"))

	// What the batch finds.
	saved := func(tool string, args map[string]any) string {
		t.Helper()
		var w mcpWrite
		callTool(t, session, tool, args, &w)
		return w.Changes[0].Entity.ID
	}
	plex := saved("create_name_template", template("Plex", false))
	first := saved("create_routing_rule", with(rule, map[string]any{"nameTemplateId": plex}))
	second := saved("create_routing_rule", with(rule, map[string]any{"name": "second"}))
	before := rulesOf(t, session)

	formatID := write("create_custom_format", format, "created custom_format Hi")
	profile := map[string]any{
		"name": "Web", "domain": "movie", "bins": []any{web}, "cutoff": web, "minSeeders": 1,
		"formats": []any{map[string]any{"customFormatId": formatID, "weight": 5}},
	}
	profileID := write("create_quality_profile", profile, "created quality_profile Web")
	write("update_quality_profile", with(profile, map[string]any{"id": profileID, "bins": []any{bluray, web}, "minSeeders": 3}),
		"updated quality_profile Web [bins minSeeders]")
	write("update_custom_format", with(format, map[string]any{"id": formatID, "name": "High"}), "updated custom_format High [name]")
	write("update_tier_binding", map[string]any{"tier": "HD", "domain": "movie", "profileId": profileID}, "updated tier_bindings [HD/movie]")
	write("delete_custom_format", map[string]any{"id": formatID},
		"updated quality_profile Web [formats] by custom_format, deleted custom_format High")
	write("delete_name_template", map[string]any{"id": plex},
		"updated routing_rule movies [nameTemplateId] by name_template, deleted name_template Plex")
	templateID := write("create_name_template", template("plex", true),
		"created name_template plex, updated name_template Default Movie Template [default] by name_template")
	write("update_name_template", with(template("Jellyfin", true), map[string]any{"id": templateID}), "updated name_template Jellyfin [name]")
	ruleID := write("create_routing_rule", with(rule, map[string]any{"name": "new", "nameTemplateId": templateID}), "created routing_rule new")
	write("reorder_routing_rules", map[string]any{"ids": []string{ruleID, second, first}}, "reordered routing_rule [order]")
	write("update_routing_rule", with(rule, map[string]any{"id": second, "name": "second", "enabled": false}), "updated routing_rule second [enabled]")
	write("delete_routing_rule", map[string]any{"id": first}, "deleted routing_rule movies")
	after := rulesOf(t, session)

	events, err := app.Services.Activity.ListBatch(t.Context(), *batch)
	if err != nil || len(events) < 13 {
		t.Fatalf("%d events in the batch (%v)", len(events), err)
	}
	for _, ev := range events {
		if ev.ViaDoor != model.DoorMCP || ev.ViaCredentialLabel == nil || *ev.ViaCredentialLabel != "agent rules" || ev.ActorLabel == nil || *ev.ActorLabel != "admin" {
			t.Errorf("%s is attributed to %v via %s %v", ev.Summary, ev.ActorLabel, ev.ViaDoor, ev.ViaCredentialLabel)
		}
	}

	var undone struct {
		BatchID, Undoes uuid.UUID
		Changes         []struct{ Action string }
	}
	callTool(t, session, "undo_changes", map[string]any{"batchId": batch}, &undone)
	if undone.Undoes != *batch || len(undone.Changes) == 0 {
		t.Errorf("undo = %+v", undone)
	}
	if got := rulesOf(t, session); !reflect.DeepEqual(got, before) {
		t.Errorf("after undoing:\n got %s\nwant %s", mustJSON(t, got), mustJSON(t, before))
	}
	callTool(t, session, "undo_changes", map[string]any{"batchId": undone.BatchID}, &undone)
	if got := rulesOf(t, session); !reflect.DeepEqual(got, after) {
		t.Errorf("after undoing the undo:\n got %s\nwant %s", mustJSON(t, got), mustJSON(t, after))
	}
}

// REQ-MCP-006 — A write through a tool is refused for what the app refuses,
// naming the argument to fix, and then changes nothing.
func TestReqMCP006_WritesAreValidatedAsInTheApp(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	seedRules(t, app)
	session := rulesSession(t, app)
	var tiers []model.TierBinding
	app.GET(t, "/api/v1/quality-tiers", &tiers, http.StatusOK)
	profileOf := func(domain string) uuid.UUID {
		return tiers[slices.IndexFunc(tiers, func(b model.TierBinding) bool { return b.Domain == domain })].ProfileID
	}
	var defaultTemplate model.NameTemplate
	app.GET(t, "/api/v1/name-templates/default/movie", &defaultTemplate, http.StatusOK)

	web := map[string]any{"source": "WEB-DL", "resolution": "1080p"}
	noSuch := map[string]any{"source": "DVD", "resolution": "2160p"}
	profile := map[string]any{"name": "p", "domain": "movie", "bins": []any{web}, "cutoff": web, "minSeeders": 0}
	rule := makeRoutingRuleBody("r", fieldIs("media.type", "enum", "str", "movie"))
	template := raTemplateBody("t", "{{.Media.Title}}", false)

	before, events := rulesOf(t, session), eventTotal(t, app)
	for _, tc := range []struct {
		tool        string
		args        map[string]any
		kind, names string
	}{
		{"create_quality_profile", with(profile, map[string]any{"bins": []any{web, noSuch}}), "validation", "bins[1]"},
		{"create_quality_profile", with(profile, map[string]any{"sizeOverrides": []any{map[string]any{"bin": noSuch, "min": 1, "preferred": 1, "max": 1}}}), "validation", "sizeOverrides[0].bin"},
		{"create_quality_profile", with(profile, map[string]any{"cutoff": map[string]any{"source": "BluRay", "resolution": "1080p"}}), "validation", "cutoff"},
		{"create_custom_format", map[string]any{"name": "", "domain": "movie", "conditions": fieldIs("media.type", "enum", "str", "movie")}, "validation", "name"},
		{"create_routing_rule", with(rule, map[string]any{"saveTo": filepath.Join(t.TempDir(), "gone")}), "validation", "saveTo"},
		{"create_routing_rule", with(rule, map[string]any{"batchId": uuid.New()}), "validation", "batchId"},
		{"reorder_routing_rules", map[string]any{"ids": []any{uuid.New()}}, "validation", "ids[0]"},
		{"create_name_template", with(template, map[string]any{"template": "{{.Media.Title"}), "validation", "template"},
		{"create_name_template", with(template, map[string]any{"movieDirTemplate": ""}), "validation", "movieDirTemplate"},
		{"update_name_template", with(template, map[string]any{"id": defaultTemplate.ID}), "validation", "default"},
		{"update_tier_binding", map[string]any{"tier": "HD", "domain": "movie", "profileId": profileOf("series")}, "validation", "profileId"},
		{"delete_quality_profile", map[string]any{"id": profileOf("movie")}, "conflict", ""},
		{"delete_name_template", map[string]any{"id": defaultTemplate.ID}, "conflict", ""},
	} {
		if e := callToolError(t, session, tc.tool, tc.args); e.Kind != tc.kind || tc.names != "" && !e.names(tc.names) {
			t.Errorf("%s %v: %+v, want %s %s", tc.tool, tc.args, e, tc.kind, tc.names)
		}
	}
	for tool, args := range map[string]map[string]any{
		"update_quality_profile": profile, "delete_quality_profile": {},
		"update_custom_format": {"name": "f", "domain": "movie", "conditions": rule["conditions"]}, "delete_custom_format": {},
		"update_routing_rule": rule, "delete_routing_rule": {},
		"update_name_template": template, "delete_name_template": {},
	} {
		if e := callToolError(t, session, tool, with(args, map[string]any{"id": uuid.New()})); e.Kind != "not_found" || !strings.Contains(e.Detail, "get_configuration") {
			t.Errorf("%s with an unknown id: %+v, want a pointer to get_configuration", tool, e)
		}
	}
	if e := callToolError(t, session, "undo_changes", map[string]any{"batchId": uuid.New()}); e.Kind != "not_found" || !strings.Contains(e.Detail, "list_configuration_changes") {
		t.Errorf("undoing an unknown batch: %+v", e)
	}
	if got := rulesOf(t, session); !reflect.DeepEqual(got, before) || eventTotal(t, app) != events {
		t.Error("a refused write changed something")
	}
}

// REQ-MCP-006 — An agent may undo a change made in the app, and a write that
// changes nothing says so.
func TestReqMCP006_UndoingAChangeMadeInTheApp(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	a, _, _ := undoRules(t, app)
	session := rulesSession(t, app)
	original := ruleSnap(t, app, a.ID)

	var same mcpWrite
	callTool(t, session, "update_routing_rule", with(makeRoutingRuleBody("a", resolutionCondition("2160p")), map[string]any{"id": a.ID}), &same)
	if same.BatchID != nil || len(same.Changes) != 0 {
		t.Errorf("saving a rule unchanged: %+v, want no batch", same)
	}

	app.DELETE(t, "/api/v1/routing/rules/"+a.ID.String(), http.StatusNoContent)
	var undone struct{ Undoes uuid.UUID }
	callTool(t, session, "undo_changes", map[string]any{"batchId": lastBatch(t, app, activity.SubjectRoutingRule, a.ID.String())}, &undone)
	sameSnapshot(t, "the rule", ruleSnap(t, app, a.ID), original)
}

// REQ-MCP-006 — A token that can't change the rules neither sees nor can call
// a write tool.
func TestReqMCP006_WriteToolsNeedRulesWrite(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	count := func(session *mcp.ClientSession) (writes int) {
		tools, err := session.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range tools.Tools {
			if !tool.Annotations.ReadOnlyHint {
				writes++
			}
		}
		return writes
	}
	if n := count(rulesSession(t, app)); n != 15 {
		t.Errorf("a rules token sees %d write tools, want 15", n)
	}
	readOnly := readOnlySession(t, app)
	if n := count(readOnly); n != 0 {
		t.Errorf("a read-only token sees %d write tools", n)
	}
	rule := makeRoutingRuleBody("r", resolutionCondition("2160p"))
	if e := callToolError(t, readOnly, "create_routing_rule", rule); e.Kind != "forbidden" || len(ruleOrder(t, app)) != 0 {
		t.Errorf("a read-only token creating a rule: %+v", e)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
