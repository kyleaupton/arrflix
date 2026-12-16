//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/http/handlers"
	"github.com/kyleaupton/arrflix/internal/indexer"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

var simBluray1080 = parsing.BinKey{Source: parsing.SourceBluRay, Resolution: parsing.Res1080p, Modifier: parsing.ModNone}

// simSizeBand is the Bluray-1080p band the simulation tests size against:
// 1–100 MiB per minute.
var simSizeBand = model.QualityBinSize{Bin: simBluray1080, Min: 1 * mib, Max: 100 * mib}

// simMovie is a seeded movie want and the ids a simulation names.
type simMovie struct {
	want      model.Want
	mediaID   uuid.UUID
	profileID uuid.UUID
}

// seedSimMovie seeds a 120-minute movie ("The Matrix", 1999) with a pending
// want under a Bluray-1080p profile that requires minSeeders and carries
// simSizeBand, plus the movie routing defaults.
func seedSimMovie(t *testing.T, ctx context.Context, r *repo.Repository, minSeeders int) simMovie {
	t.Helper()
	year := int32(1999)
	tmdbID := int64(603)
	media, err := r.CreateMediaItem(ctx, repo.CreateMediaItemParams{
		Type: "movie", Title: "The Matrix", Year: &year, TmdbID: &tmdbID,
	})
	if err != nil {
		t.Fatalf("create media item: %v", err)
	}
	runtime := int32(120)
	if _, err := r.UpdateMediaItemMetadata(ctx, repo.UpdateMediaItemMetadataParams{ID: media.ID, Runtime: &runtime}); err != nil {
		t.Fatalf("set runtime: %v", err)
	}
	profile, err := r.CreateQualityProfile(ctx, repo.CreateQualityProfileParams{
		Name:          "HD",
		Domain:        "movie",
		Bins:          []parsing.BinKey{simBluray1080},
		Cutoff:        simBluray1080,
		MinSeeders:    minSeeders,
		SizeOverrides: []model.QualityBinSize{simSizeBand},
	})
	if err != nil {
		t.Fatalf("create quality profile: %v", err)
	}
	want := seedSimWant(t, ctx, r, media.ID, nil, profile.ID)

	if _, err := r.CreateDownloader(ctx, repo.CreateDownloaderParams{
		Name: "qbit", DownloaderType: "qbittorrent", Protocol: "torrent",
		URL: "http://localhost:8080", Enabled: true, IsDefault: true,
	}); err != nil {
		t.Fatalf("create downloader: %v", err)
	}
	if _, err := r.CreateLibrary(ctx, repo.CreateLibraryParams{
		Name: "Movies", Type: "movie", RootPath: t.TempDir(), IsDefault: true,
	}); err != nil {
		t.Fatalf("create library: %v", err)
	}
	if _, err := r.CreateNameTemplate(ctx, repo.CreateNameTemplateParams{
		Name: "default", Type: "movie", Template: "{title}", IsDefault: true,
	}); err != nil {
		t.Fatalf("create name template: %v", err)
	}
	return simMovie{want: want, mediaID: media.ID, profileID: profile.ID}
}

// seedSimWant creates an active tracking and a pending want for the title.
func seedSimWant(t *testing.T, ctx context.Context, r *repo.Repository, mediaID uuid.UUID, episodeID *uuid.UUID, profileID uuid.UUID) model.Want {
	t.Helper()
	tracking, err := r.CreateTracking(ctx, repo.CreateTrackingParams{
		MediaItemID: mediaID, QualityProfileID: profileID,
		State: string(model.TrackingActive), Scope: "all", UpgradeBehavior: "none", ScheduleStrategy: "smart",
		AutonomyBackfill: string(model.AutonomyAuto), AutonomyOngoing: string(model.AutonomyAuto),
	})
	if err != nil {
		t.Fatalf("create tracking: %v", err)
	}
	want, err := r.CreateWant(ctx, repo.CreateWantParams{
		TrackingID: tracking.ID, MediaItemID: mediaID, EpisodeID: episodeID, QualityProfileID: profileID,
		Status: string(model.WantPending), Segment: string(model.WantSegmentOngoing),
	})
	if err != nil {
		t.Fatalf("create want: %v", err)
	}
	return want
}

// acquireWith runs acquisition's decision for a claimed want against a fake
// indexer that returns only results, and reports whether it grabbed.
func acquireWith(t *testing.T, ctx context.Context, r *repo.Repository, want model.Want, results ...indexer.SearchResult) bool {
	t.Helper()
	source := stubIndexerSource{
		SearchFn: func(ctx context.Context, q indexer.SearchQuery) ([]indexer.SearchResult, error) {
			return results, nil
		},
	}
	act := service.NewActivityService(r)
	quality := service.NewQualityProfileService(r, act)
	svc := service.NewAcquisitionService(r, logger.New(true), source, service.NewRoutingService(r, act), quality,
		service.NewProposalService(r, quality, nil, nil, logger.New(true)))
	_, outcome, err := svc.ProcessWant(asWorker(ctx), claimWant(t, ctx, r, want.ID))
	if err != nil {
		t.Fatalf("ProcessWant: %v", err)
	}
	return outcome == service.OutcomeGrabbed
}

// releaseBody is a search result as a simulation's release fields: every
// field acquisition reads from the indexer.
func releaseBody(res indexer.SearchResult) map[string]any {
	seeders := 0
	if res.Seeders != nil {
		seeders = *res.Seeders
	}
	return map[string]any{
		"title":      res.Title,
		"size":       res.Size,
		"seeders":    seeders,
		"peers":      0,
		"indexer":    res.IndexerName,
		"indexerId":  res.IndexerID,
		"guid":       res.GUID,
		"protocol":   res.Protocol,
		"categories": res.Categories,
	}
}

func simResult(guid, title string, size int64, seeders int) indexer.SearchResult {
	return indexer.SearchResult{
		IndexerID:   7,
		IndexerName: "test-indexer",
		GUID:        guid,
		Title:       title,
		DownloadURL: "http://localhost/" + guid + ".torrent",
		Protocol:    "torrent",
		Size:        size,
		Seeders:     &seeders,
		Categories:  []string{"Movies"},
	}
}

// rowCounts is the number of activity events, wants and download jobs.
func rowCounts(t *testing.T, ctx context.Context, r *repo.Repository) [3]int {
	t.Helper()
	var c [3]int
	if err := r.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM activity_event), (SELECT count(*) FROM want), (SELECT count(*) FROM download_job)`).
		Scan(&c[0], &c[1], &c[2]); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return c
}

// REQ-MCP-004 — Given the same release and title, a simulated quality verdict
// is the one a real grab would get: the grab happens exactly when the
// simulation passes. Simulating writes nothing.
func TestReqMCP004_QualitySimulationMatchesAcquisition(t *testing.T) {
	t.Parallel()

	const gib = int64(1) << 30
	// The movie runs 120 minutes, so the band allows up to 12000 MiB.
	movieCases := []struct {
		name    string
		release indexer.SearchResult
		grab    bool
	}{
		{"meets everything", simResult("ok", "The Matrix 1999 1080p BluRay x264-GRP", 8*gib, 20), true},
		{"too few seeders", simResult("few", "The Matrix 1999 1080p BluRay x264-GRP", 8*gib, 2), false},
		{"over the size band for its runtime", simResult("big", "The Matrix 1999 1080p BluRay x264-GRP", 20*gib, 20), false},
	}
	for _, tc := range movieCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			app := testapp.New(t, dbtest.New(t))
			seeded := seedSimMovie(t, ctx, app.Repo, 5)

			body := releaseBody(tc.release)
			body["media"] = map[string]any{"mediaItemId": seeded.mediaID.String()}
			before := rowCounts(t, ctx, app.Repo)
			var sim handlers.QualityTestResult
			app.POST(t, "/api/v1/quality-profiles/"+seeded.profileID.String()+"/test", body, &sim, http.StatusOK)
			if after := rowCounts(t, ctx, app.Repo); after != before {
				t.Fatalf("rows (activity, wants, jobs) %v → %v: simulating wrote", before, after)
			}

			grabbed := acquireWith(t, ctx, app.Repo, seeded.want, tc.release)
			if sim.Passed != grabbed {
				t.Fatalf("simulation passed = %v (%+v), acquisition grabbed = %v", sim.Passed, sim.RejectReason, grabbed)
			}
			if grabbed != tc.grab {
				t.Errorf("grabbed = %v, want %v", grabbed, tc.grab)
			}
			if len(sim.Missing) != 0 {
				t.Errorf("missing = %+v, want none: every input was given", sim.Missing)
			}
		})
	}

	// Three 60-minute episodes: one episode allows 6000 MiB, the season 18000.
	t.Run("season pack fits only against its covered episodes", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		app := testapp.New(t, dbtest.New(t))
		seeded := seedPendingSeasonWants(t, ctx, app.Repo, 3, 1, 2, 3)
		profileID := seeded.wants[1].QualityProfileID
		prof, err := app.Repo.GetQualityProfile(ctx, profileID)
		if err != nil {
			t.Fatalf("get profile: %v", err)
		}
		if _, err := app.Repo.UpdateQualityProfile(ctx, repo.UpdateQualityProfileParams{
			ID: prof.ID, Name: prof.Name, Domain: prof.Domain, Bins: prof.Bins, Cutoff: prof.Cutoff,
			MinSeeders: prof.MinSeeders, Indexers: prof.Indexers, Gates: prof.Gates,
			SizeOverrides: []model.QualityBinSize{simSizeBand},
		}); err != nil {
			t.Fatalf("set size band: %v", err)
		}

		pack := simResult("pack", "Game of Thrones S03 COMPLETE 1080p BluRay x264", 10*gib, 20)
		pack.Categories = []string{"TV"}
		body := releaseBody(pack)
		body["media"] = map[string]any{"mediaItemId": seeded.mediaItemID.String(), "season": 3, "episode": 1}
		var sim handlers.QualityTestResult
		app.POST(t, "/api/v1/quality-profiles/"+profileID.String()+"/test", body, &sim, http.StatusOK)

		grabbed := acquireWith(t, ctx, app.Repo, seeded.wants[1], pack)
		if sim.Passed != grabbed {
			t.Fatalf("simulation passed = %v (%+v), acquisition grabbed = %v", sim.Passed, sim.RejectReason, grabbed)
		}
		if !grabbed {
			t.Errorf("grabbed = false, want the pack sized against 180 minutes to pass")
		}
	})
}

// REQ-MCP-004 — Given the same release and title, a simulated routing verdict
// is the one a real grab would get: the downloader, library and name template
// match the download job acquisition creates, for rules on the title's facts.
func TestReqMCP004_RoutingSimulationMatchesAcquisition(t *testing.T) {
	t.Parallel()

	// routeTo creates a non-default library and name template of the type and a
	// rule sending condition matches to them.
	routeTo := func(t *testing.T, app *testapp.App, mediaType string, condition map[string]any) (model.Library, model.NameTemplate) {
		t.Helper()
		lib, err := app.Repo.CreateLibrary(context.Background(), repo.CreateLibraryParams{
			Name: "Routed " + mediaType, Type: mediaType, RootPath: t.TempDir(),
		})
		if err != nil {
			t.Fatalf("create library: %v", err)
		}
		tmpl, err := app.Repo.CreateNameTemplate(context.Background(), repo.CreateNameTemplateParams{
			Name: "Routed " + mediaType, Type: mediaType, Template: "{title}",
		})
		if err != nil {
			t.Fatalf("create name template: %v", err)
		}
		body := makeRoutingRuleBody("by title facts", condition)
		body["libraryId"] = lib.ID.String()
		body["nameTemplateId"] = tmpl.ID.String()
		app.POST(t, "/api/v1/routing/rules", body, nil, http.StatusCreated)
		return lib, tmpl
	}
	numberIs := func(path string, n int) map[string]any {
		return map[string]any{
			"op":    "==",
			"left":  map[string]any{"kind": "field", "path": path},
			"right": map[string]any{"kind": "literal", "literal": map[string]any{"type": "int", "int": n}},
		}
	}
	jobOf := func(t *testing.T, r *repo.Repository, mediaID uuid.UUID) model.DownloadJob {
		t.Helper()
		jobs, err := r.ListDownloadJobsByMediaItem(context.Background(), mediaID)
		if err != nil || len(jobs) != 1 {
			t.Fatalf("download jobs = %d (%v), want 1", len(jobs), err)
		}
		return jobs[0]
	}
	sameRoute := func(t *testing.T, sim handlers.RoutingSimulation, job model.DownloadJob, lib model.Library, tmpl model.NameTemplate) {
		t.Helper()
		if sim.Final.DownloaderID == nil || *sim.Final.DownloaderID != job.DownloaderID {
			t.Errorf("simulated downloader = %v, job's = %s", sim.Final.DownloaderID, job.DownloaderID)
		}
		if sim.Final.LibraryID == nil || *sim.Final.LibraryID != job.LibraryID {
			t.Errorf("simulated library = %v, job's = %s", sim.Final.LibraryID, job.LibraryID)
		}
		if sim.Final.NameTemplateID == nil || *sim.Final.NameTemplateID != job.NameTemplateID {
			t.Errorf("simulated name template = %v, job's = %s", sim.Final.NameTemplateID, job.NameTemplateID)
		}
		if job.LibraryID != lib.ID || job.NameTemplateID != tmpl.ID {
			t.Errorf("job library/template = %s/%s, want the routed %s/%s", job.LibraryID, job.NameTemplateID, lib.ID, tmpl.ID)
		}
	}

	t.Run("movie, rule on media.year", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		app := testapp.New(t, dbtest.New(t))
		seeded := seedSimMovie(t, ctx, app.Repo, 0)
		lib, tmpl := routeTo(t, app, "movie", numberIs("media.year", 1999))
		release := simResult("ok", "The Matrix 1999 1080p BluRay x264-GRP", 8<<30, 20)

		before := rowCounts(t, ctx, app.Repo)
		var sim handlers.RoutingSimulation
		app.POST(t, "/api/v1/routing/evaluate", map[string]any{
			"mediaType": "movie",
			"candidate": releaseBody(release),
			"media":     map[string]any{"mediaItemId": seeded.mediaID.String()},
		}, &sim, http.StatusOK)
		if after := rowCounts(t, ctx, app.Repo); after != before {
			t.Fatalf("rows (activity, wants, jobs) %v → %v: simulating wrote", before, after)
		}

		if !acquireWith(t, ctx, app.Repo, seeded.want, release) {
			t.Fatal("acquisition didn't grab")
		}
		sameRoute(t, sim, jobOf(t, app.Repo, seeded.mediaID), lib, tmpl)
	})

	t.Run("series, rule on media.season", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		app := testapp.New(t, dbtest.New(t))
		seeded := seedPendingEpisodeWant(t, ctx, app.Repo) // season 3, episode 5
		lib, tmpl := routeTo(t, app, "series", numberIs("media.season", 3))
		release := simResult("ep", "Game of Thrones S03E05 1080p BluRay x264", 2<<30, 20)
		release.Categories = []string{"TV"}

		var sim handlers.RoutingSimulation
		app.POST(t, "/api/v1/routing/evaluate", map[string]any{
			"mediaType": "series",
			"candidate": releaseBody(release),
			"media":     map[string]any{"mediaItemId": seeded.want.MediaItemID.String(), "season": 3, "episode": 5},
		}, &sim, http.StatusOK)

		if !acquireWith(t, ctx, app.Repo, seeded.want, release) {
			t.Fatal("acquisition didn't grab")
		}
		sameRoute(t, sim, jobOf(t, app.Repo, seeded.want.MediaItemID), lib, tmpl)
	})
}

// TestQualitySimulation_TitleOnly: a release given by title alone passes a
// profile's seeder minimum, which it can't check, and names the seeder count
// as missing; an explicit 0 seeders is a real 0 and is rejected.
func TestQualitySimulation_TitleOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	app := testapp.New(t, dbtest.New(t))
	seeded := seedSimMovie(t, ctx, app.Repo, 5)
	path := "/api/v1/quality-profiles/" + seeded.profileID.String() + "/test"
	const title = "The Matrix 1999 1080p BluRay x264-GRP"

	var sim handlers.QualityTestResult
	app.POST(t, path, map[string]any{"title": title}, &sim, http.StatusOK)
	if !sim.Passed {
		t.Errorf("passed = false (%+v), want pass: seeders weren't given", sim.RejectReason)
	}
	want := map[string]string{"candidate.seeders": "Seeders", "candidate.size": "Size", "media.runtime": "Runtime (minutes)"}
	if len(sim.Missing) != len(want) {
		t.Errorf("missing = %+v, want %v", sim.Missing, want)
	}
	for _, m := range sim.Missing {
		if want[m.Path] != m.Label {
			t.Errorf("missing %+v, want one of %v", m, want)
		}
	}

	app.POST(t, path, map[string]any{"title": title, "seeders": 0}, &sim, http.StatusOK)
	if sim.Passed || sim.RejectReason.Gate != "min_seeders" {
		t.Errorf("passed = %v, reason = %+v, want rejected on min_seeders", sim.Passed, sim.RejectReason)
	}
}

// TestQualitySimulation_Refusals: a library title of the other media type is
// a Validation error naming the field; an unknown title, season or episode is
// NotFound.
func TestQualitySimulation_Refusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	app := testapp.New(t, dbtest.New(t))
	series := seedPendingEpisodeWant(t, ctx, app.Repo) // season 3, episode 5
	movieProfile, err := app.Repo.CreateQualityProfile(ctx, repo.CreateQualityProfileParams{
		Name: "HD", Domain: "movie", Bins: []parsing.BinKey{simBluray1080}, Cutoff: simBluray1080,
	})
	if err != nil {
		t.Fatalf("create quality profile: %v", err)
	}
	path := "/api/v1/quality-profiles/" + movieProfile.ID.String() + "/test"
	seriesPath := "/api/v1/quality-profiles/" + series.want.QualityProfileID.String() + "/test"
	const title = "Some Release 1080p BluRay x264"

	var prob apperrors.ProblemDetails
	app.POST(t, path, map[string]any{"title": title, "media": map[string]any{"mediaItemId": series.want.MediaItemID.String()}},
		&prob, http.StatusUnprocessableEntity)
	if len(prob.Errors) != 1 || prob.Errors[0].Location != "body.media.mediaItemId" {
		t.Errorf("errors = %+v, want one on body.media.mediaItemId", prob.Errors)
	}

	app.POST(t, path, map[string]any{"title": title, "media": map[string]any{"mediaItemId": uuid.NewString()}},
		nil, http.StatusNotFound)
	app.POST(t, seriesPath, map[string]any{"title": title, "media": map[string]any{"mediaItemId": series.want.MediaItemID.String(), "season": 9}},
		nil, http.StatusNotFound)
	app.POST(t, seriesPath, map[string]any{"title": title, "media": map[string]any{"mediaItemId": series.want.MediaItemID.String(), "season": 3, "episode": 99}},
		nil, http.StatusNotFound)
}

// TestRoutingSimulation_NoCategoriesNoRules: a release given by title alone,
// with no rules, routes to the media type's default library and name template.
func TestRoutingSimulation_NoCategoriesNoRules(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	_, library, template := seedDefaults(t, app)

	var sim handlers.RoutingSimulation
	app.POST(t, "/api/v1/routing/evaluate", map[string]any{
		"mediaType": "movie",
		"candidate": map[string]any{"title": "Dune.2021.1080p.WEB-DL.x264-GROUP"},
	}, &sim, http.StatusOK)
	if sim.Final.LibraryID == nil || *sim.Final.LibraryID != library.ID {
		t.Errorf("library = %v, want the movie default %s", sim.Final.LibraryID, library.ID)
	}
	if sim.Final.NameTemplateID == nil || *sim.Final.NameTemplateID != template.ID {
		t.Errorf("name template = %v, want the movie default %s", sim.Final.NameTemplateID, template.ID)
	}
	if sim.Missing == nil || len(sim.Missing) != 0 {
		t.Errorf("missing = %#v, want empty: no rule asked for anything", sim.Missing)
	}
}

// TestQualitySimulation_SeriesFactsRuntime: given a series' facts rather than
// a library title, the runtime is one episode's. A single episode is sized
// against it, as a grab would; a season pack or multi-episode release can't be
// sized from it, so the size band is skipped and media.runtime is missing
// rather than the release being rejected against one episode.
func TestQualitySimulation_SeriesFactsRuntime(t *testing.T) {
	t.Parallel()

	const gib = int64(1) << 30
	// Three 60-minute episodes: one episode allows 6000 MiB.
	tests := []struct {
		name        string
		title       string
		size        int64
		grab        bool
		missRuntime bool
	}{
		{"season pack", "Game of Thrones S03 COMPLETE 1080p BluRay x264", 10 * gib, true, true},
		{"multi-episode", "Game of Thrones S03E01E02 1080p BluRay x264", 10 * gib, true, true},
		{"single episode over its band", "Game of Thrones S03E01 1080p BluRay x264", 8 * gib, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			app := testapp.New(t, dbtest.New(t))
			seeded := seedPendingSeasonWants(t, ctx, app.Repo, 3, 1, 2, 3)
			profileID := seeded.wants[1].QualityProfileID
			prof, err := app.Repo.GetQualityProfile(ctx, profileID)
			if err != nil {
				t.Fatalf("get profile: %v", err)
			}
			if _, err := app.Repo.UpdateQualityProfile(ctx, repo.UpdateQualityProfileParams{
				ID: prof.ID, Name: prof.Name, Domain: prof.Domain, Bins: prof.Bins, Cutoff: prof.Cutoff,
				MinSeeders: prof.MinSeeders, Indexers: prof.Indexers, Gates: prof.Gates,
				SizeOverrides: []model.QualityBinSize{simSizeBand},
			}); err != nil {
				t.Fatalf("set size band: %v", err)
			}

			release := simResult("rel", tc.title, tc.size, 20)
			release.Categories = []string{"TV"}
			body := releaseBody(release)
			body["media"] = map[string]any{"title": "Game of Thrones", "season": 3, "episode": 1, "runtime": 60}
			var sim handlers.QualityTestResult
			app.POST(t, "/api/v1/quality-profiles/"+profileID.String()+"/test", body, &sim, http.StatusOK)

			grabbed := acquireWith(t, ctx, app.Repo, seeded.wants[1], release)
			if grabbed != tc.grab {
				t.Fatalf("grabbed = %v, want %v", grabbed, tc.grab)
			}
			if sim.Passed != grabbed {
				t.Errorf("simulation passed = %v (%+v), acquisition grabbed = %v", sim.Passed, sim.RejectReason, grabbed)
			}
			missRuntime := false
			for _, m := range sim.Missing {
				if m.Path == "media.runtime" {
					missRuntime = true
				}
			}
			if missRuntime != tc.missRuntime {
				t.Errorf("missing = %+v, media.runtime listed = %v, want %v", sim.Missing, missRuntime, tc.missRuntime)
			}
		})
	}
}
