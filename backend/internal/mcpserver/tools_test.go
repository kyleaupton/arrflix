package mcpserver

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/authz"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/qualityprofile"
	"github.com/kyleaupton/arrflix/internal/service"
)

func TestThirdPartyTextIsLabelledInSchemas(t *testing.T) {
	t.Parallel()
	for name, field := range map[string]struct {
		in   any
		path string
	}{
		"described field": {releaseVerdict{}, "title"},
		"plain field":     {titleView{}, "title"},
		"optional field":  {downloadView{}, "lastError"},
		"condition trace": {ruleResultView{}, "conditions"},
		"search release":  {searchReleaseView{}, "reason"},
		"indexer error":   {indexerAnswerView{}, "error"},
	} {
		schema, err := jsonschema.ForType(reflect.TypeOf(field.in), schemaOptions)
		if err != nil {
			t.Fatal(err)
		}
		if got := schema.Properties[field.path].Title; got != thirdParty {
			t.Errorf("%s: title = %q, want the third-party label", name, got)
		}
	}
}

func TestMalformedArgumentsAreValidationErrors(t *testing.T) {
	t.Parallel()
	session := connect(t, newServer(nil, logger.New(false)), authz.AllKeys()...)
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"get_title", map[string]any{"mediaItemId": "dune"}},
		{"search_library", map[string]any{"mediaType": "album"}},
		{"list_configuration_changes", map[string]any{"from": "yesterday"}},
		{"list_configuration_changes", map[string]any{"entityId": "x"}},
		{"list_configuration_changes", map[string]any{"entityType": "user"}},
		{"simulate_quality", map[string]any{"profileId": uuid.NewString(), "releases": []any{}}},
		{"simulate_quality", map[string]any{"profileId": uuid.NewString(), "releases": []any{map[string]any{"title": ""}}}},
		{"simulate_routing", map[string]any{"mediaType": "movie", "release": map[string]any{"title": ""}}},
		{"simulate_quality", map[string]any{"releases": []any{map[string]any{"title": "Dune"}}, "profile": map[string]any{
			"name": "HD", "domain": "movie", "minSeeders": 0, "bins": []any{}, "cutoff": map[string]any{"source": "bluray", "resolution": "1080p"},
		}}},
	} {
		if e := callError(t, session, tc.tool, tc.args); e.Kind != "validation" || e.Detail == "" {
			t.Errorf("%s %v: %+v, want a validation error", tc.tool, tc.args, e)
		}
	}
}

func TestWithHint(t *testing.T) {
	t.Parallel()
	err := withHint(apperrors.NotFoundf("no such title"), "search_library finds it")
	if !apperrors.IsNotFound(err) || err.Error() != "no such title; search_library finds it" {
		t.Errorf("got %v", err)
	}
	if err := withHint(apperrors.Conflictf("busy"), "hint"); err.Error() != "busy" {
		t.Errorf("a conflict got a hint: %v", err)
	}
	if withHint(nil, "hint") != nil {
		t.Error("nil became an error")
	}
}

func TestVerdictSaysWhatDecided(t *testing.T) {
	t.Parallel()
	bluray := parsing.BinKey{Source: parsing.SourceBluRay, Resolution: parsing.Res1080p}
	web := parsing.BinKey{Source: parsing.SourceWEBDL, Resolution: parsing.Res1080p}
	profile := qualityprofile.Profile{Bins: []parsing.BinKey{bluray, web}}
	winner := qualityprofile.Evaluation{Bin: bluray, Score: 10, Passed: true, Disposition: qualityprofile.DispositionGrabbed}
	runnerUp := func(b parsing.BinKey, score int) qualityprofile.Evaluation {
		return qualityprofile.Evaluation{Bin: b, Score: score, Passed: true, Disposition: qualityprofile.DispositionRunnerUp}
	}
	for want, e := range map[string]qualityprofile.Evaluation{
		"":         winner,
		"quality":  runnerUp(web, 50),
		"score":    runnerUp(bluray, 5),
		"tiebreak": runnerUp(bluray, 10),
	} {
		if v := viewVerdict(profile, service.QualityTestResult{Evaluation: e}, &winner, nil, false); v.LostOn != want || v.QualityRank == nil {
			t.Errorf("lostOn = %q, want %q (%+v)", v.LostOn, want, v)
		}
	}
	rejected := qualityprofile.Evaluation{
		Bin: parsing.BinKey{Source: parsing.SourceCAM}, Disposition: qualityprofile.DispositionRejected,
		RejectReason: qualityprofile.RejectReason{Gate: "bin"},
	}
	v := viewVerdict(profile, service.QualityTestResult{Evaluation: rejected}, &winner, nil, false)
	if v.RejectedBy == nil || v.RejectedBy.Check != "bin" || v.LostOn != "" || v.QualityRank != nil {
		t.Errorf("rejected: %+v", v)
	}
}

func TestChangedFields(t *testing.T) {
	t.Parallel()
	downloader := entityView{Type: activity.SubjectDownloader, ID: uuid.NewString()}
	secret := func(changed bool) map[string]any { return map[string]any{"set": true, "changed": changed} }
	for _, tc := range []struct {
		name          string
		before, after map[string]any
		want          []string
	}{
		{"a value", map[string]any{"name": "a", "url": "x"}, map[string]any{"name": "b", "url": "x"}, []string{"name"}},
		{"a replaced secret", map[string]any{"password": secret(true)}, map[string]any{"password": secret(true)}, []string{"password"}},
		{"an untouched secret", map[string]any{"password": secret(false)}, map[string]any{"password": secret(false)}, []string{}},
		{"added and removed", map[string]any{"old": 1.0}, map[string]any{"new": 1.0}, []string{"new", "old"}},
	} {
		if got := changedFields(downloader, tc.before, tc.after); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestChangeByArrflixItselfHasNoActor(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal(activity.ConfigChangeData{After: map[string]any{"name": "HD"}})
	if err != nil {
		t.Fatal(err)
	}
	client := strings.Repeat("x", maxName+50)
	v, err := viewChange(model.ActivityEvent{
		Kind: "quality_profile.created", Data: data, ViaDoor: model.DoorSystem, ViaCredential: model.CredentialSystem, ViaClient: &client,
		Subjects: []model.ActivitySubject{activity.Primary(activity.SubjectQualityProfile, "1")},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if v.Actor != nil || v.Action != "created" || v.Entity.Name != "HD" || v.After != nil || len([]rune(string(v.Via.Client))) != maxName+1 {
		t.Errorf("got %+v", v)
	}
}

func TestSearchDetailCountsTheWholeSearchAndPages(t *testing.T) {
	t.Parallel()
	quality, relevance := model.SearchStageQuality, model.SearchStageRelevance
	rejected := func(stage *model.SearchReleaseStage, gate, detail string) model.SearchRunRelease {
		return model.SearchRunRelease{GUID: "secret-guid", Verdict: model.SearchVerdictRejected, Stage: stage, Gate: &gate, Detail: &detail}
	}
	var rels model.SearchRunReleases
	rels.Picked = []model.SearchRunRelease{{Title: "pick", Verdict: model.SearchVerdictPicked}}
	for i := range 30 {
		rels.Rejected = append(rels.Rejected, rejected(&quality, "bin", strings.Repeat("r", i)))
	}
	for range 8 {
		rels.Rejected = append(rels.Rejected, rejected(&relevance, "relevance", "wrong title"))
	}
	run := model.SearchRun{ID: uuid.New()}
	d := model.SearchRunDetail{Run: run, ReleasesFromRunID: run.ID, Releases: rels}

	first := viewSearchDetail(d, nil, 0, defaultReleasePage)
	r := first.Releases
	if r.Totals == nil || r.Totals.Picked != 1 || r.Totals.Rejected != 38 {
		t.Errorf("totals = %+v, want the whole search", r.Totals)
	}
	want := []rejectionCount{{Stage: "quality", Gate: "bin", Count: 30}, {Stage: "relevance", Gate: "relevance", Count: 8}}
	if !reflect.DeepEqual(r.Rejections, want) {
		t.Errorf("rejections = %+v, want %+v", r.Rejections, want)
	}
	if len(r.Items) != defaultReleasePage || r.Items[0].Verdict != "picked" || r.Next == nil || r.Next.RunID != run.ID.String() || r.Next.ReleaseOffset != defaultReleasePage {
		t.Errorf("first page = %d items, next %+v", len(r.Items), r.Next)
	}
	last := viewSearchDetail(d, nil, 20, defaultReleasePage).Releases
	if len(last.Items) != 19 || last.Next != nil {
		t.Errorf("last page = %d items, next %+v", len(last.Items), last.Next)
	}
	raw, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-guid") {
		t.Error("a release's guid is in the result")
	}

	d.ReleasesExpired, d.Releases = true, model.SearchRunReleases{}
	if e := viewSearchDetail(d, nil, 0, defaultReleasePage).Releases; !e.Expired || e.Totals != nil || len(e.Items) != 0 {
		t.Errorf("expired = %+v", e)
	}
}
