//go:build integration

package importw

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/downloader"
	"github.com/kyleaupton/arrflix/internal/jobs/state"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/mediainfo"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
)

func TestMain(m *testing.M) {
	ctx := context.Background()
	if err := dbtest.Start(ctx); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = dbtest.Stop(ctx)
	os.Exit(code)
}

// testExternalID is the downloader item every seeded download job points at.
const testExternalID = "ext-1"

// newTestWorker builds a Worker directly (not via the production New) so the
// test controls which collaborators are wired. Its downloader reports files
// (absolute paths) for every item; broker stays nil.
func newTestWorker(t *testing.T, r *repo.Repository, files ...string) *Worker {
	t.Helper()
	client := &fakeClient{}
	for _, f := range files {
		client.files = append(client.files, downloader.File{Path: f, Size: 16})
	}
	return newTestWorkerWithClient(r, client)
}

func newTestWorkerWithClient(r *repo.Repository, client *fakeClient) *Worker {
	log := logger.New(true)
	reg := downloader.NewRegistry()
	reg.Register(downloader.TypeQbittorrent, func(downloader.ConfigRecord) (downloader.Client, error) {
		return client, nil
	})
	return &Worker{
		repo:         r,
		dlm:          downloader.NewManager(reg, r, log),
		paths:        service.NewPathMappingService(r, nil),
		log:          log,
		sm:           state.NewImportTaskMachine(),
		mediaInfo:    mediainfo.NewAnalyzer(*log),
		pollInterval: 2 * time.Second,
		claimLimit:   10,
		maxAttempts:  5,
	}
}

// fakeClient is a downloader that reports a scripted file list and item. A
// non-nil err makes every call fail as an unreachable downloader would.
type fakeClient struct {
	files []downloader.File
	item  downloader.Item
	err   error
}

func (f *fakeClient) Type() downloader.Type             { return downloader.TypeQbittorrent }
func (f *fakeClient) InstanceID() downloader.InstanceID { return "fake" }
func (f *fakeClient) Test(context.Context) (downloader.TestResult, error) {
	return downloader.TestResult{Success: true}, nil
}
func (f *fakeClient) DefaultSavePath(context.Context) (string, error) {
	return "", downloader.ErrUnsupported
}
func (f *fakeClient) FreeSpace(context.Context) (int64, error) {
	return 0, downloader.ErrUnsupported
}
func (f *fakeClient) Add(context.Context, downloader.AddRequest) (downloader.AddResult, error) {
	return downloader.AddResult{}, downloader.ErrUnsupported
}
func (f *fakeClient) Get(_ context.Context, externalID string) (downloader.Item, error) {
	if f.err != nil {
		return downloader.Item{}, f.err
	}
	item := f.item
	item.ExternalID = externalID
	return item, nil
}
func (f *fakeClient) List(context.Context) ([]downloader.Item, error) {
	return nil, downloader.ErrUnsupported
}
func (f *fakeClient) ListFiles(context.Context, string) ([]downloader.File, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.files, nil
}
func (f *fakeClient) Pause(context.Context, string) error             { return nil }
func (f *fakeClient) Resume(context.Context, string) error            { return nil }
func (f *fakeClient) Remove(context.Context, string, bool) error      { return nil }
func (f *fakeClient) AddTags(context.Context, string, []string) error { return nil }

// importFixture is the seeded persistence chain plus the on-disk paths a
// processTask run needs.
type importFixture struct {
	task        model.ImportTask
	want        model.Want // zero ID when seeded without a want
	libraryRoot string
	sourcePath  string
}

// seedImportTask seeds media_item → quality_profile → tracking → (optional)
// want → library → name_template → download_job → import_task, with a real
// source file on disk. When withWant is false the import_task's want_id is
// uuid.Nil, exercising the legacy/manual path the guards must leave untouched.
func seedImportTask(t *testing.T, ctx context.Context, r *repo.Repository, withWant bool) importFixture {
	t.Helper()

	year := int32(1999)
	tmdbID := int64(603)
	media, err := r.CreateMediaItem(ctx, repo.CreateMediaItemParams{
		Type:   "movie",
		Title:  "The Matrix",
		Year:   &year,
		TmdbID: &tmdbID,
	})
	if err != nil {
		t.Fatalf("create media item: %v", err)
	}

	bluray1080 := parsing.BinKey{Source: parsing.SourceBluRay, Resolution: parsing.Res1080p, Modifier: parsing.ModNone}
	profile, err := r.CreateQualityProfile(ctx, repo.CreateQualityProfileParams{
		Name:       "HD",
		Domain:     "movie",
		Bins:       []parsing.BinKey{bluray1080},
		Cutoff:     bluray1080,
		MinSeeders: 0,
	})
	if err != nil {
		t.Fatalf("create quality profile: %v", err)
	}

	tracking, err := r.CreateTracking(ctx, repo.CreateTrackingParams{
		MediaItemID:      media.ID,
		QualityProfileID: profile.ID,
		State:            string(model.TrackingActive),
		Scope:            "self",
		UpgradeBehavior:  "none",
		ScheduleStrategy: "smart",
		AutonomyBackfill: string(model.AutonomyAuto),
		AutonomyOngoing:  string(model.AutonomyAuto),
	})
	if err != nil {
		t.Fatalf("create tracking: %v", err)
	}

	var want model.Want
	wantID := uuid.Nil
	if withWant {
		want, err = r.CreateWant(ctx, repo.CreateWantParams{
			TrackingID:       tracking.ID,
			MediaItemID:      media.ID,
			QualityProfileID: profile.ID,
			Status:           string(model.WantDownloading),
			Segment:          string(model.WantSegmentOngoing),
		})
		if err != nil {
			t.Fatalf("create want: %v", err)
		}
		wantID = want.ID
	}

	libraryRoot := t.TempDir()
	library, err := r.CreateLibrary(ctx, repo.CreateLibraryParams{
		Name:     "Movies",
		Type:     "movie",
		RootPath: libraryRoot,
	})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	nameTemplate, err := r.CreateNameTemplate(ctx, repo.CreateNameTemplateParams{
		Name:     "default",
		Type:     "movie",
		Template: "{title}",
	})
	if err != nil {
		t.Fatalf("create name template: %v", err)
	}
	downloader, err := r.CreateDownloader(ctx, repo.CreateDownloaderParams{
		Name:           "qbit",
		DownloaderType: "qbittorrent",
		Protocol:       "torrent",
		URL:            "http://localhost:8080",
		Enabled:        true,
	})
	if err != nil {
		t.Fatalf("create downloader: %v", err)
	}

	job, err := r.CreateDownloadJob(ctx, repo.CreateDownloadJobParams{
		Protocol:       "torrent",
		MediaType:      "movie",
		MediaItemID:    media.ID,
		IndexerID:      1,
		Guid:           "guid",
		CandidateTitle: "The Matrix 1999 1080p BluRay x264",
		CandidateLink:  "http://localhost/canned.torrent",
		DownloaderID:   downloader.ID,
		LibraryID:      library.ID,
		NameTemplateID: nameTemplate.ID,
	})
	if err != nil {
		t.Fatalf("create download job: %v", err)
	}
	if _, _, err := r.SetDownloadJobEnqueued(ctx, job.ID, testExternalID); err != nil {
		t.Fatalf("enqueue download job: %v", err)
	}

	// Real source file in a separate temp dir; the worker hardlinks it into the
	// library root.
	srcDir := t.TempDir()
	sourcePath := filepath.Join(srcDir, "the.matrix.1999.1080p.bluray.x264.mkv")
	if err := os.WriteFile(sourcePath, []byte("fake video bytes"), 0o644); err != nil {
		t.Fatalf("write source file: %v", err)
	}

	task, err := r.CreateImportTask(ctx, repo.CreateImportTaskParams{
		DownloadJobID:  job.ID,
		SourcePath:     sourcePath,
		WantID:         wantID,
		MediaType:      "movie",
		MediaItemID:    media.ID,
		LibraryID:      library.ID,
		NameTemplateID: nameTemplate.ID,
	})
	if err != nil {
		t.Fatalf("create import task: %v", err)
	}

	return importFixture{task: task, want: want, libraryRoot: libraryRoot, sourcePath: sourcePath}
}

// TestProcessTask_WantMirroredToAvailable proves the import-completion back-half:
// a pending import_task linked to a downloading want completes, the file lands on
// disk, and the want walks imported→available via the inline VerifyStep.
func TestProcessTask_WantMirroredToAvailable(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	r := repo.New(pool)
	ctx := context.Background()

	fix := seedImportTask(t, ctx, r, true)
	w := newTestWorker(t, r, fix.sourcePath)

	if err := w.processTask(ctx, fix.task); err != nil {
		t.Fatalf("processTask: %v", err)
	}

	gotTask, err := r.GetImportTask(ctx, fix.task.ID)
	if err != nil {
		t.Fatalf("get import task: %v", err)
	}
	if gotTask.Status != "completed" {
		t.Errorf("import task status = %q, want %q", gotTask.Status, "completed")
	}
	if gotTask.DestPath == nil {
		t.Fatalf("import task destPath is nil")
	}

	fullDest := filepath.Join(fix.libraryRoot, *gotTask.DestPath)
	if info, err := os.Stat(fullDest); err != nil || info.Size() == 0 {
		t.Fatalf("imported file missing/empty at %s: %v", fullDest, err)
	}

	gotWant, err := r.GetWant(ctx, fix.want.ID)
	if err != nil {
		t.Fatalf("get want: %v", err)
	}
	if gotWant.Status != string(model.WantAvailable) {
		t.Errorf("want status = %q, want %q", gotWant.Status, model.WantAvailable)
	}
}

// seriesImportFixture bundles a seeded series import fixture with the episode id
// the completed file is expected to link to.
type seriesImportFixture struct {
	importFixture
	episodeID uuid.UUID
}

// seedSeriesImportTask seeds the series persistence chain — series media_item →
// season → episode → quality_profile(series) → tracking → episode want →
// series library → series name_template → series download_job(season+episode) →
// series import_task(episode) — with a real source file on disk. It mirrors
// seedImportTask but on the series branch so the test can assert the imported
// file is born with episode_id set.
func seedSeriesImportTask(t *testing.T, ctx context.Context, r *repo.Repository) seriesImportFixture {
	t.Helper()

	tmdbID := int64(1399)
	media, err := r.CreateMediaItem(ctx, repo.CreateMediaItemParams{
		Type:   "series",
		Title:  "Game of Thrones",
		TmdbID: &tmdbID,
	})
	if err != nil {
		t.Fatalf("create media item: %v", err)
	}

	season, err := r.UpsertSeason(ctx, repo.UpsertSeasonParams{MediaItemID: media.ID, SeasonNumber: 3})
	if err != nil {
		t.Fatalf("upsert season: %v", err)
	}
	epTitle := "Mhysa"
	epRuntime := int32(60)
	epTmdb := int64(63103)
	episode, err := r.UpsertEpisode(ctx, repo.UpsertEpisodeParams{
		SeasonID:      season.ID,
		EpisodeNumber: 5,
		Title:         &epTitle,
		Runtime:       &epRuntime,
		TmdbID:        &epTmdb,
	})
	if err != nil {
		t.Fatalf("upsert episode: %v", err)
	}

	bluray1080 := parsing.BinKey{Source: parsing.SourceBluRay, Resolution: parsing.Res1080p, Modifier: parsing.ModNone}
	profile, err := r.CreateQualityProfile(ctx, repo.CreateQualityProfileParams{
		Name:       "HD-Series",
		Domain:     "series",
		Bins:       []parsing.BinKey{bluray1080},
		Cutoff:     bluray1080,
		MinSeeders: 0,
	})
	if err != nil {
		t.Fatalf("create quality profile: %v", err)
	}

	tracking, err := r.CreateTracking(ctx, repo.CreateTrackingParams{
		MediaItemID:      media.ID,
		QualityProfileID: profile.ID,
		State:            string(model.TrackingActive),
		Scope:            "all",
		UpgradeBehavior:  "none",
		ScheduleStrategy: "smart",
		AutonomyBackfill: string(model.AutonomyAuto),
		AutonomyOngoing:  string(model.AutonomyAuto),
	})
	if err != nil {
		t.Fatalf("create tracking: %v", err)
	}

	want, err := r.CreateWant(ctx, repo.CreateWantParams{
		TrackingID:       tracking.ID,
		MediaItemID:      media.ID,
		EpisodeID:        &episode.ID,
		QualityProfileID: profile.ID,
		Status:           string(model.WantDownloading),
		Segment:          string(model.WantSegmentOngoing),
	})
	if err != nil {
		t.Fatalf("create want: %v", err)
	}

	libraryRoot := t.TempDir()
	library, err := r.CreateLibrary(ctx, repo.CreateLibraryParams{
		Name:     "Series",
		Type:     "series",
		RootPath: libraryRoot,
	})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	showTpl := "{{.Media.Title}}"
	seasonTpl := "Season {{.Media.Season}}"
	nameTemplate, err := r.CreateNameTemplate(ctx, repo.CreateNameTemplateParams{
		Name:                 "default-series",
		Type:                 "series",
		Template:             "{{.Media.Title}} - S{{.Media.Season}}E{{.Media.Episode}}",
		SeriesShowTemplate:   &showTpl,
		SeriesSeasonTemplate: &seasonTpl,
	})
	if err != nil {
		t.Fatalf("create name template: %v", err)
	}
	downloader, err := r.CreateDownloader(ctx, repo.CreateDownloaderParams{
		Name:           "qbit",
		DownloaderType: "qbittorrent",
		Protocol:       "torrent",
		URL:            "http://localhost:8080",
		Enabled:        true,
	})
	if err != nil {
		t.Fatalf("create downloader: %v", err)
	}

	job, err := r.CreateDownloadJob(ctx, repo.CreateDownloadJobParams{
		Protocol:       "torrent",
		MediaType:      "series",
		MediaItemID:    media.ID,
		SeasonID:       season.ID,
		EpisodeID:      episode.ID,
		IndexerID:      1,
		Guid:           "guid-s03e05",
		CandidateTitle: "Game of Thrones S03E05 1080p BluRay x264",
		CandidateLink:  "http://localhost/s03e05.torrent",
		DownloaderID:   downloader.ID,
		LibraryID:      library.ID,
		NameTemplateID: nameTemplate.ID,
	})
	if err != nil {
		t.Fatalf("create download job: %v", err)
	}
	if _, _, err := r.SetDownloadJobEnqueued(ctx, job.ID, testExternalID); err != nil {
		t.Fatalf("enqueue download job: %v", err)
	}

	srcDir := t.TempDir()
	sourcePath := filepath.Join(srcDir, "game.of.thrones.s03e05.1080p.bluray.x264.mkv")
	if err := os.WriteFile(sourcePath, []byte("fake video bytes"), 0o644); err != nil {
		t.Fatalf("write source file: %v", err)
	}

	task, err := r.CreateImportTask(ctx, repo.CreateImportTaskParams{
		DownloadJobID:  job.ID,
		SourcePath:     sourcePath,
		WantID:         want.ID,
		MediaType:      "series",
		MediaItemID:    media.ID,
		EpisodeID:      episode.ID,
		LibraryID:      library.ID,
		NameTemplateID: nameTemplate.ID,
	})
	if err != nil {
		t.Fatalf("create import task: %v", err)
	}

	return seriesImportFixture{
		importFixture: importFixture{task: task, want: want, libraryRoot: libraryRoot, sourcePath: sourcePath},
		episodeID:     episode.ID,
	}
}

// TestProcessTask_SeriesWantMirroredToAvailable proves the series import-fulfillment
// back-half: a downloading episode want completes, the file lands on disk born with
// episode_id set (the closed-world identity the series branch records), and the want
// walks imported→available via the inline VerifyStep.
func TestProcessTask_SeriesWantMirroredToAvailable(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	r := repo.New(pool)
	ctx := context.Background()

	fix := seedSeriesImportTask(t, ctx, r)
	w := newTestWorker(t, r, fix.sourcePath)

	if err := w.processTask(ctx, fix.task); err != nil {
		t.Fatalf("processTask: %v", err)
	}

	gotTask, err := r.GetImportTask(ctx, fix.task.ID)
	if err != nil {
		t.Fatalf("get import task: %v", err)
	}
	if gotTask.Status != "completed" {
		t.Errorf("import task status = %q, want %q", gotTask.Status, "completed")
	}
	if gotTask.DestPath == nil {
		t.Fatalf("import task destPath is nil")
	}
	if gotTask.FileID == uuid.Nil {
		t.Fatalf("completed import task has nil fileId")
	}

	fullDest := filepath.Join(fix.libraryRoot, *gotTask.DestPath)
	if info, err := os.Stat(fullDest); err != nil || info.Size() == 0 {
		t.Fatalf("imported file missing/empty at %s: %v", fullDest, err)
	}

	// The file is born with its episode identity — the linkage Phase 5 asserts.
	file, err := r.GetFile(ctx, gotTask.FileID)
	if err != nil {
		t.Fatalf("get file: %v", err)
	}
	if file.EpisodeID == nil || *file.EpisodeID != fix.episodeID {
		t.Errorf("file episodeId = %v, want %s", file.EpisodeID, fix.episodeID)
	}

	gotWant, err := r.GetWant(ctx, fix.want.ID)
	if err != nil {
		t.Fatalf("get want: %v", err)
	}
	if gotWant.Status != string(model.WantAvailable) {
		t.Errorf("want status = %q, want %q", gotWant.Status, model.WantAvailable)
	}
}

// TestProcessTask_NoWant proves the legacy path: an import_task with no want
// completes normally and touches no want row (the uuid.Nil guards hold).
func TestProcessTask_NoWant(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	r := repo.New(pool)
	ctx := context.Background()

	fix := seedImportTask(t, ctx, r, false)
	w := newTestWorker(t, r, fix.sourcePath)

	if err := w.processTask(ctx, fix.task); err != nil {
		t.Fatalf("processTask: %v", err)
	}

	gotTask, err := r.GetImportTask(ctx, fix.task.ID)
	if err != nil {
		t.Fatalf("get import task: %v", err)
	}
	if gotTask.Status != "completed" {
		t.Errorf("import task status = %q, want %q", gotTask.Status, "completed")
	}
	if gotTask.WantID != uuid.Nil {
		t.Errorf("import task wantId = %s, want uuid.Nil", gotTask.WantID)
	}
}

// REQ-CANCEL-007 — A download that completes after its want was cancelled
// doesn't bring the want back to life.
//
// The import of a finished download is already claimed when the want is
// cancelled. The import then runs to completion and lands the file, but the
// want must stay 'canceled' rather than advance to 'imported' or 'available'.
//
// The want is cancelled with the repo's CAS: WantService.CancelWant leaves a
// downloading want to finish (story 07), so it can't set this state up.
func TestReqCancel007_LateCompletionDoesNotReviveCanceledWant(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	r := repo.New(pool)
	ctx := context.Background()

	fix := seedImportTask(t, ctx, r, true)
	claimed, err := r.ClaimRunnableImportTasks(ctx, 10)
	if err != nil {
		t.Fatalf("claim import tasks: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != fix.task.ID {
		t.Fatalf("claimed import tasks = %d, want the seeded task", len(claimed))
	}

	if _, ok, err := r.CancelWant(ctx, fix.want.ID); err != nil || !ok {
		t.Fatalf("cancel want: ok=%v err=%v", ok, err)
	}

	w := newTestWorker(t, r, fix.sourcePath)
	if err := w.processTask(ctx, claimed[0]); err != nil {
		t.Fatalf("processTask: %v", err)
	}

	gotTask, err := r.GetImportTask(ctx, fix.task.ID)
	if err != nil {
		t.Fatalf("get import task: %v", err)
	}
	if gotTask.Status != "completed" || gotTask.DestPath == nil {
		t.Fatalf("import task status = %q, want completed with a destination", gotTask.Status)
	}
	if _, err := os.Stat(filepath.Join(fix.libraryRoot, *gotTask.DestPath)); err != nil {
		t.Fatalf("late import did not land its file: %v", err)
	}

	gotWant, err := r.GetWant(ctx, fix.want.ID)
	if err != nil {
		t.Fatalf("get want: %v", err)
	}
	if gotWant.Status != string(model.WantCanceled) {
		t.Errorf("want status after late completion = %q, want %q", gotWant.Status, model.WantCanceled)
	}
}

// REQ-FULFIL-002 — A want reaches available when Arrflix itself verifies the
// file is present and readable, never on a media server's say-so.
//
// The import runs with no media server of any kind wired in. When the placed
// file is present with its bytes, Arrflix's own check alone must carry the want
// to 'available'. When the placed file is empty (a zero-byte download payload,
// hardlinked as-is) or exists but can't be opened for reading (wrong
// permissions, a broken mount), the verification must fail: the want stays
// short of 'available' and no file row is recorded for it.
func TestReqFulfil002_AvailableOnlyOnOwnDiskVerification(t *testing.T) {
	t.Parallel()

	t.Run("verified file makes the want available", func(t *testing.T) {
		t.Parallel()
		pool := dbtest.New(t)
		r := repo.New(pool)
		ctx := context.Background()

		fix := seedImportTask(t, ctx, r, true)
		want, err := os.ReadFile(fix.sourcePath)
		if err != nil {
			t.Fatalf("read source: %v", err)
		}
		if err := newTestWorker(t, r, fix.sourcePath).processTask(ctx, fix.task); err != nil {
			t.Fatalf("processTask: %v", err)
		}

		gotWant, err := r.GetWant(ctx, fix.want.ID)
		if err != nil {
			t.Fatalf("get want: %v", err)
		}
		if gotWant.Status != string(model.WantAvailable) {
			t.Fatalf("want status = %q, want %q", gotWant.Status, model.WantAvailable)
		}
		gotTask, err := r.GetImportTask(ctx, fix.task.ID)
		if err != nil || gotTask.DestPath == nil {
			t.Fatalf("import task has no destination (err %v)", err)
		}
		got, err := os.ReadFile(filepath.Join(fix.libraryRoot, *gotTask.DestPath))
		if err != nil {
			t.Fatalf("available want's file is not readable: %v", err)
		}
		if string(got) != string(want) {
			t.Errorf("available want's file content = %q, want %q", got, want)
		}
	})

	cases := []struct {
		name      string
		breakFile func(t *testing.T, sourcePath string)
	}{
		{"empty file never makes the want available", func(t *testing.T, sourcePath string) {
			if err := os.Truncate(sourcePath, 0); err != nil {
				t.Fatalf("truncate source: %v", err)
			}
		}},
		// The placed file is a hardlink of the source, so it shares the
		// source's mode: present, non-empty, but not openable for reading.
		{"unreadable file never makes the want available", func(t *testing.T, sourcePath string) {
			if err := os.Chmod(sourcePath, 0o000); err != nil {
				t.Fatalf("chmod source: %v", err)
			}
			if f, err := os.Open(sourcePath); err == nil {
				_ = f.Close()
				t.Skip("process can read a mode-000 file (running as root?); cannot simulate an unreadable file")
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pool := dbtest.New(t)
			r := repo.New(pool)
			ctx := context.Background()

			fix := seedImportTask(t, ctx, r, true)
			tc.breakFile(t, fix.sourcePath)
			if err := newTestWorker(t, r, fix.sourcePath).processTask(ctx, fix.task); err == nil {
				t.Errorf("processTask succeeded importing an unverifiable file, want a verification failure")
			}

			gotWant, err := r.GetWant(ctx, fix.want.ID)
			if err != nil {
				t.Fatalf("get want: %v", err)
			}
			if gotWant.Status == string(model.WantAvailable) || gotWant.Status == string(model.WantImported) {
				t.Errorf("want status = %q after a failed verification, want it short of imported/available", gotWant.Status)
			}
			files, err := r.ListFilesForItem(ctx, fix.task.MediaItemID)
			if err != nil {
				t.Fatalf("list files: %v", err)
			}
			if len(files) != 0 {
				t.Errorf("file rows after a failed verification = %d, want 0", len(files))
			}
		})
	}
}
