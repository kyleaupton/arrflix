//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tmdb "github.com/cyruzin/golang-tmdb"
	"github.com/google/uuid"

	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/indexer"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/routing"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
	"github.com/kyleaupton/arrflix/internal/test/tmdbtest"
)

const uhdHash = "fedcba9876543210fedcba9876543210fedcba98"

// uhdRelease is a 2160p magnet release the seeded 4K movie profile accepts.
func uhdRelease() indexer.SearchResult {
	r := movieResult("guid-uhd")
	r.Title = "The Matrix 1999 2160p UHD BluRay x265-GRP"
	r.DownloadURL = "magnet:?xt=urn:btih:" + uhdHash + "&dn=The.Matrix.1999.2160p.UHD.BluRay.x265-GRP"
	return r
}

// mkdir creates dir (and parents) and returns it.
func mkdir(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %q: %v", dir, err)
	}
	return dir
}

// createSaveToRule creates a rule routing 2160p releases to saveTo.
func createSaveToRule(t *testing.T, app *testapp.App, saveTo string) model.RoutingRule {
	t.Helper()
	body := makeRoutingRuleBody("4K save location", resolutionCondition("2160p"))
	body["saveTo"] = saveTo
	var rule model.RoutingRule
	app.POST(t, "/api/v1/routing/rules", body, &rule, http.StatusCreated)
	return rule
}

// evaluateTitle dry-runs routing for a movie release title.
func evaluateTitle(t *testing.T, app *testapp.App, title string) routing.Evaluation {
	t.Helper()
	var eval routing.Evaluation
	app.POST(t, "/api/v1/routing/evaluate", map[string]any{
		"mediaType": "movie",
		"candidate": map[string]any{
			"title": title, "filename": "", "link": "", "guid": "g", "indexer": "i",
			"indexerId": 1, "indexerFlags": []string{}, "categories": []string{"Movies"},
			"protocol": "torrent", "publishDate": "2024-01-01T00:00:00Z",
			"size": 1, "seeders": 1, "peers": 0, "age": 0, "ageHours": 0, "grabs": 0,
		},
	}, &eval, http.StatusOK)
	return eval
}

// mapDownloader gives the downloader one path mapping.
func mapDownloader(t *testing.T, r *repo.Repository, downloaderID uuid.UUID, downloaderPath, arrflixPath string) {
	t.Helper()
	err := r.ReplacePathMappings(t.Context(), downloaderID, []model.PathMapping{
		{DownloaderPath: downloaderPath, ArrflixPath: arrflixPath},
	})
	if err != nil {
		t.Fatalf("map downloader: %v", err)
	}
}

// REQ-PATH-002 — When routing sets a save location for a grab, the grab tells
// the downloader where to save, in the downloader's own frame.
//
// A rule matching 2160p sets saveTo=<root>/torrents/4k. With the downloader
// mapping /downloads to <root>/torrents, the download job records and the
// downloader receives /downloads/4k. With no mapping the Arrflix path is sent
// unchanged. With no rule setting saveTo, no save path is sent at all.
func TestReqPath002_GrabSendsRoutedSavePathInDownloaderFrame(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		rule   bool
		mapped bool
		want   func(root string) string
	}{
		{"the downloader's mapping translates the path", true, true, func(string) string { return "/downloads/4k" }},
		{"no mapping sends the path unchanged", true, false, func(root string) string { return filepath.Join(root, "torrents", "4k") }},
		{"no rule setting saveTo sends nothing", false, false, func(string) string { return "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app, ctx, qb := qbitApp(t)
			dl, err := app.Repo.GetDefaultDownloader(ctx, "torrent")
			if err != nil {
				t.Fatalf("default downloader: %v", err)
			}

			root := t.TempDir()
			saveTo := mkdir(t, filepath.Join(root, "torrents", "4k"))
			if tc.rule {
				createSaveToRule(t, app, saveTo)
			}
			if tc.mapped {
				mapDownloader(t, app.Repo, dl.ID, "/downloads", filepath.Join(root, "torrents"))
			}

			req := requestMovieAt(t, app, app.Token, "4K", http.StatusCreated)
			job := grabTrackedMovieRelease(t, ctx, app, *req.SpawnedTrackingID, uhdRelease())

			want := tc.want(root)
			got := ""
			if job.SavePath != nil {
				got = *job.SavePath
			}
			if want == "" && job.SavePath != nil {
				t.Errorf("job SavePath = %q, want none", got)
			} else if got != want {
				t.Errorf("job SavePath = %q, want %q", got, want)
			}

			handOffThroughWorker(t, ctx, app.Repo, job.ID)
			tor, ok := qb.Torrent(uhdHash)
			if !ok {
				t.Fatalf("torrent %s not added to the downloader", uhdHash)
			}
			if tor.SavePath != want {
				t.Errorf("downloader savepath = %q, want %q", tor.SavePath, want)
			}
		})
	}
}

// TestRouting_SaveToFilledThroughContinue asserts a later rule fills saveTo
// when an earlier matching rule leaves it unset and continues, dry-run reports
// the downloader-frame path, and with no rule setting saveTo the slot stays
// unset (no save path is sent) rather than falling back to a default.
func TestRouting_SaveToFilledThroughContinue(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	dl, _, _ := seedDefaults(t, app)

	root := t.TempDir()
	ruleDir := mkdir(t, filepath.Join(root, "torrents", "4k"))

	// A first 2160p rule sets nothing but continues; the later one sets saveTo.
	first := makeRoutingRuleBody("4K first", resolutionCondition("2160p"))
	first["continue"] = true
	app.POST(t, "/api/v1/routing/rules", first, nil, http.StatusCreated)
	createSaveToRule(t, app, ruleDir)

	eval := evaluateTitle(t, app, "Dune.2021.2160p.BluRay.REMUX-FraMeSToR")
	if eval.Final.SaveTo == nil || *eval.Final.SaveTo != ruleDir {
		t.Errorf("2160p: Final.SaveTo = %v, want %q from the later rule", eval.Final.SaveTo, ruleDir)
	}
	if len(eval.Fired) != 2 {
		t.Errorf("Fired = %v, want both rules", eval.Fired)
	}
	if eval.DownloaderSavePath != "" {
		t.Errorf("no mapping: DownloaderSavePath = %q, want empty", eval.DownloaderSavePath)
	}

	mapDownloader(t, app.Repo, dl.ID, "/downloads", filepath.Join(root, "torrents"))
	eval = evaluateTitle(t, app, "Dune.2021.2160p.BluRay.REMUX-FraMeSToR")
	if eval.DownloaderSavePath != "/downloads/4k" {
		t.Errorf("DownloaderSavePath = %q, want /downloads/4k", eval.DownloaderSavePath)
	}

	// No rule matches 1080p: saveTo stays unset and nothing is sent.
	eval = evaluateTitle(t, app, "Dune.2021.1080p.BluRay.x264-GRP")
	if eval.Final.SaveTo != nil {
		t.Errorf("1080p: Final.SaveTo = %q, want unset", *eval.Final.SaveTo)
	}
	if eval.DownloaderSavePath != "" {
		t.Errorf("1080p: DownloaderSavePath = %q, want empty", eval.DownloaderSavePath)
	}
	routingSvc := service.NewRoutingService(app.Repo, service.NewActivityService(app.Repo))
	savePath, err := routingSvc.SavePath(context.Background(), eval.Final)
	if err != nil {
		t.Fatalf("SavePath: %v", err)
	}
	if savePath != nil {
		t.Errorf("SavePath = %q, want none sent", *savePath)
	}
}

// TestRouting_SaveToValidation asserts a relative or missing saveTo is a 422
// on that field, for a rule on create and on update.
func TestRouting_SaveToValidation(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)

	missing := filepath.Join(t.TempDir(), "nope")
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"data/torrents", missing, file} {
		body := makeRoutingRuleBody("bad save", resolutionCondition("2160p"))
		body["saveTo"] = bad
		var pd apperrors.ProblemDetails
		app.POST(t, "/api/v1/routing/rules", body, &pd, http.StatusUnprocessableEntity)
		findFieldError(t, pd, "body.saveTo")
	}

	rule := createSaveToRule(t, app, t.TempDir())
	body := makeRoutingRuleBody(rule.Name, resolutionCondition("2160p"))
	body["saveTo"] = "relative"
	var pd apperrors.ProblemDetails
	app.PUT(t, "/api/v1/routing/rules/"+rule.ID.String(), body, &pd, http.StatusUnprocessableEntity)
	findFieldError(t, pd, "body.saveTo")
}

// TestRouting_SaveToDeletedFailsGrab asserts a save location removed after the
// rule was saved fails the grab with a retryable error naming the path, rather
// than grabbing without a save path.
func TestRouting_SaveToDeletedFailsGrab(t *testing.T) {
	t.Parallel()
	app, ctx, _ := qbitApp(t)

	saveTo := mkdir(t, filepath.Join(t.TempDir(), "4k"))
	createSaveToRule(t, app, saveTo)
	if err := os.Remove(saveTo); err != nil {
		t.Fatal(err)
	}

	req := requestMovieAt(t, app, app.Token, "4K", http.StatusCreated)
	wants, err := app.Repo.ListWantsByTracking(ctx, *req.SpawnedTrackingID)
	if err != nil || len(wants) != 1 {
		t.Fatalf("wants = %v, %v; want one", wants, err)
	}
	claimed := claimWant(t, ctx, app.Repo, wants[0].ID)

	r := app.Repo
	source := stubIndexerSource{
		SearchFn: func(context.Context, indexer.SearchQuery) ([]indexer.SearchResult, error) {
			return []indexer.SearchResult{uhdRelease()}, nil
		},
	}
	quality := service.NewQualityProfileService(r, service.NewActivityService(r))
	svc := service.NewAcquisitionService(r, logger.New(true), source, service.NewRoutingService(r, service.NewActivityService(r)), quality,
		service.NewProposalService(r, quality, nil, nil, logger.New(true)))

	_, outcome, err := svc.ProcessWant(asWorker(ctx), claimed)
	if err == nil {
		t.Fatalf("ProcessWant succeeded (outcome %v), want a grab failure", outcome)
	}
	if !strings.Contains(err.Error(), saveTo) {
		t.Errorf("error %q does not name the save location %q", err, saveTo)
	}
	if !apperrors.IsRetryable(err) {
		t.Errorf("error %q is not retryable; the want must stay retryable", err)
	}

	jobs, err := r.ListActiveDownloadJobsByWant(ctx, claimed.ID)
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobs) != 0 {
		t.Errorf("active download jobs = %d, want none", len(jobs))
	}
}

// TestRouting_SaveToDeletedFailsManualGrabVisibly asserts a manual grab whose
// routed save location was removed after saving fails with a wire-visible
// Conflict naming the path, not an opaque 500.
func TestRouting_SaveToDeletedFailsManualGrabVisibly(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	r := repo.New(pool)
	ctx := context.Background()

	tmdbSrv, tmdbClient := tmdbtest.New(t)
	tmdbSrv.OnMovieDetails(603, tmdb.MovieDetails{ID: 603, Title: "The Matrix", ReleaseDate: "1999-03-31"})
	seedRoutingDefaults(t, ctx, r)

	routingSvc := service.NewRoutingService(r, service.NewActivityService(r))
	saveTo := mkdir(t, filepath.Join(t.TempDir(), "movies"))
	conditions, err := json.Marshal(resolutionCondition("1080p"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := routingSvc.Create(asStartup(ctx), service.RoutingRuleInput{
		Name: "1080p save location", Enabled: true, Conditions: conditions, SaveTo: &saveTo,
	}); err != nil {
		t.Fatalf("create routing rule: %v", err)
	}
	if err := os.Remove(saveTo); err != nil {
		t.Fatal(err)
	}

	log := logger.New(true)
	tmdbSvc := service.NewTmdbServiceWithClient(r, log, tmdbClient)
	media := service.NewMediaService(r, log, tmdbSvc, service.NewSettingsService(r, service.NewActivityService(r)))
	source := stubIndexerSource{
		SearchFn: func(context.Context, indexer.SearchQuery) ([]indexer.SearchResult, error) {
			return []indexer.SearchResult{cannedResult()}, nil
		},
	}
	svc := service.NewDownloadCandidatesService(r, log, source, media, routingSvc)
	if _, err := svc.SearchDownloadCandidates(ctx, 603); err != nil {
		t.Fatalf("SearchDownloadCandidates: %v", err)
	}

	canned := cannedResult()
	_, _, err = svc.EnqueueCandidate(ctx, 603, canned.IndexerID, canned.GUID)
	if err == nil {
		t.Fatal("EnqueueCandidate succeeded, want a grab failure")
	}
	if !apperrors.IsConflict(err) {
		t.Errorf("error kind = %v, want Conflict", apperrors.KindOf(err))
	}
	if pd := apperrors.ToProblem(err); !strings.Contains(pd.Detail, saveTo) {
		t.Errorf("wire detail %q does not name the save location %q", pd.Detail, saveTo)
	}
}

// TestRouting_SaveToProposalApproveHandsPathToJob asserts a proposal created
// under a rule that sets saveTo records the save path, and approving it hands
// that same path to the download job.
func TestRouting_SaveToProposalApproveHandsPathToJob(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	r := repo.New(pool)
	ctx := context.Background()

	seeded := seedProposeMovieWant(t, ctx, r)
	saveTo := mkdir(t, filepath.Join(t.TempDir(), "movies"))
	conditions, err := json.Marshal(resolutionCondition("1080p"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.NewRoutingService(r, service.NewActivityService(r)).Create(asStartup(ctx), service.RoutingRuleInput{
		Name: "1080p save location", Enabled: true, Conditions: conditions, SaveTo: &saveTo,
	}); err != nil {
		t.Fatalf("create routing rule: %v", err)
	}

	want := claimWant(t, ctx, r, seeded.want.ID)
	acq, proposals := newProposeSvcs(r, []indexer.SearchResult{movieRelease("guid-bluray", "BluRay")})
	if _, outcome, err := acq.ProcessWant(asWorker(ctx), want); err != nil {
		t.Fatalf("ProcessWant: %v", err)
	} else if outcome != service.OutcomeProposed {
		t.Fatalf("ProcessWant outcome = %v, want proposed", outcome)
	}
	open, err := r.ListProposalsForTracking(ctx, seeded.trackingID)
	if err != nil || len(open) != 1 {
		t.Fatalf("proposals = %v, %v; want one", open, err)
	}
	if open[0].SavePath == nil || *open[0].SavePath != saveTo {
		t.Fatalf("proposal SavePath = %v, want %q", open[0].SavePath, saveTo)
	}

	if _, err := proposals.Approve(ctx, open[0].ID); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	jobs, err := r.ListDownloadJobsByMediaItem(ctx, seeded.mediaItemID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs = %v, %v; want one", jobs, err)
	}
	if jobs[0].SavePath == nil || *jobs[0].SavePath != saveTo {
		t.Errorf("job SavePath = %v, want %q", jobs[0].SavePath, saveTo)
	}
}
