//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/pathmapping"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// fakeTorrent is one torrent as qBittorrent's /torrents/info reports it.
type fakeTorrent struct {
	Hash        string  `json:"hash"`
	Name        string  `json:"name"`
	State       string  `json:"state"`
	Progress    float64 `json:"progress"`
	SavePath    string  `json:"save_path"`
	ContentPath string  `json:"content_path"`
	TotalSize   int64   `json:"total_size"`
	AddedOn     int64   `json:"added_on"`
}

// fakeQbittorrent serves the slice of qBittorrent's Web API that a connection
// test and a path check use: it lists torrents, reports savePath as its
// default save folder, and free bytes for that folder's disk.
func fakeQbittorrent(t *testing.T, savePath string, free int64, torrents ...fakeTorrent) string {
	t.Helper()
	if torrents == nil {
		torrents = []fakeTorrent{}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v2/auth/login", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "SID", Value: "sid"})
		_, _ = w.Write([]byte("Ok."))
	})
	mux.HandleFunc("GET /api/v2/app/version", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("v5.0.0"))
	})
	mux.HandleFunc("GET /api/v2/app/webapiVersion", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("2.11"))
	})
	mux.HandleFunc("GET /api/v2/app/defaultSavePath", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(savePath))
	})
	mux.HandleFunc("GET /api/v2/torrents/info", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(torrents)
	})
	mux.HandleFunc("GET /api/v2/sync/maindata", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"server_state": map[string]any{"free_space_on_disk": free}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func qbitBody(name, url string, mappings ...map[string]any) map[string]any {
	if mappings == nil {
		mappings = []map[string]any{}
	}
	return map[string]any{
		"name":         name,
		"type":         "qbittorrent",
		"protocol":     "torrent",
		"url":          url,
		"enabled":      true,
		"default":      false,
		"pathMappings": mappings,
	}
}

func mappingBody(downloaderPath, arrflixPath string) map[string]any {
	return map[string]any{"downloaderPath": downloaderPath, "arrflixPath": arrflixPath}
}

func createQbit(t *testing.T, app *testapp.App, name, url string, mappings ...map[string]any) model.Downloader {
	t.Helper()
	var dl model.Downloader
	app.POST(t, "/api/v1/downloaders", qbitBody(name, url, mappings...), &dl, http.StatusCreated)
	return dl
}

func pathChecks(t *testing.T, app *testapp.App) map[uuid.UUID]model.PathCheck {
	t.Helper()
	var checks []model.DownloaderPathCheck
	app.GET(t, "/api/v1/downloaders/path-checks", &checks, http.StatusOK)
	byID := make(map[uuid.UUID]model.PathCheck, len(checks))
	for _, c := range checks {
		byID[c.DownloaderID] = c.Check
	}
	return byID
}

func writeSized(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPathMappings_SavedWithTheDownloader(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	url := fakeQbittorrent(t, "/downloads", 0)

	dl := createQbit(t, app, "qbit", url, mappingBody("/downloads/", "/data/torrents"))
	want := []model.PathMapping{{DownloaderPath: "/downloads", ArrflixPath: "/data/torrents"}}
	if len(dl.PathMappings) != 1 || dl.PathMappings[0] != want[0] {
		t.Errorf("created mappings = %+v, want %+v (cleaned)", dl.PathMappings, want)
	}

	var got model.Downloader
	app.GET(t, "/api/v1/downloaders/"+dl.ID.String(), &got, http.StatusOK)
	if len(got.PathMappings) != 1 || got.PathMappings[0] != want[0] {
		t.Errorf("read mappings = %+v, want %+v", got.PathMappings, want)
	}

	// An update replaces the whole set; an empty set clears it.
	app.PUT(t, "/api/v1/downloaders/"+dl.ID.String(), qbitBody("qbit", url), &got, http.StatusOK)
	if got.PathMappings == nil || len(got.PathMappings) != 0 {
		t.Errorf("mappings after clearing = %+v, want an empty list", got.PathMappings)
	}

	var problem apperrors.ProblemDetails
	app.POST(t, "/api/v1/downloaders", qbitBody("bad", url,
		mappingBody("downloads", "/data"),
		mappingBody("/a", "/data/a"),
		mappingBody("/a/", "/data/b"),
	), &problem, http.StatusUnprocessableEntity)
	locations := map[string]bool{}
	for _, e := range problem.Errors {
		locations[e.Location] = true
	}
	if !locations["body.pathMappings[0].downloaderPath"] || !locations["body.pathMappings[2].downloaderPath"] {
		t.Errorf("errors = %+v, want the relative path and the duplicate flagged", problem.Errors)
	}
}

// REQ-PATH-003 — An install where every actor sees the same paths must need
// no path configuration.
//
// With no mappings, a downloader whose finished download exists at the same
// path in Arrflix is confirmed, naming the download it found. One whose
// download Arrflix can't see is reported not visible.
func TestReqPath003_SharedPathsConfirmWithoutMappings(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	shared := t.TempDir()
	movie := filepath.Join(shared, "Movie.2024.mkv")
	writeSized(t, movie, 64)

	sharedDL := createQbit(t, app, "shared", fakeQbittorrent(t, shared, 0, fakeTorrent{
		Hash: "a", Name: "Movie.2024.mkv", State: "uploading", Progress: 1,
		SavePath: shared, ContentPath: movie, TotalSize: 64, AddedOn: 2,
	}))
	hiddenDL := createQbit(t, app, "hidden", fakeQbittorrent(t, "/downloads/nowhere", 0))

	checks := pathChecks(t, app)
	got := checks[sharedDL.ID]
	if got.Status != model.PathCheckConfirmed || len(got.Found) != 1 || got.Found[0].ArrflixPath != movie {
		t.Errorf("shared check = %+v, want confirmed by %q", got, movie)
	}
	if got.Mappings == nil || len(got.Mappings) != 0 {
		t.Errorf("shared check mappings = %+v, want an empty list", got.Mappings)
	}
	hidden := checks[hiddenDL.ID]
	if hidden.Status != model.PathCheckNotVisible || hidden.SaveFolder == nil || hidden.SaveFolder.Exists ||
		hidden.SaveFolder.ArrflixPath != "/downloads/nowhere" {
		t.Errorf("hidden check = %+v, want not visible at /downloads/nowhere", hidden)
	}
}

// REQ-PATH-004 — An operator must be able to verify a mapping before relying
// on it, including whether imports will hardlink or copy.
//
// The draft check runs before anything is saved. Without a mapping, the
// downloader's finished download is reported missing, naming both paths;
// with the draft mapping it is found, and a library on the same filesystem
// hardlinks. With no finished downloads, the save folder on the same disk
// makes the check likely. (The copy verdict needs a second filesystem and is
// covered by the pathmapping unit tests.)
func TestReqPath004_DraftCheckVerifiesMappingAndHardlinks(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	root := t.TempDir()
	torrents := filepath.Join(root, "torrents")
	writeSized(t, filepath.Join(torrents, "Movie.2024.mkv"), 64)
	libRoot := filepath.Join(root, "movies")
	if err := os.Mkdir(libRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	var lib model.Library
	app.POST(t, "/api/v1/libraries", map[string]any{
		"name": "Movies", "type": "movie", "rootPath": libRoot, "enabled": true, "default": true,
	}, &lib, http.StatusCreated)

	url := fakeQbittorrent(t, "/downloads", 0, fakeTorrent{
		Hash: "a", Name: "Movie.2024.mkv", State: "uploading", Progress: 1,
		SavePath: "/downloads", ContentPath: "/downloads/Movie.2024.mkv", TotalSize: 64, AddedOn: 1,
	})
	draft := func(mappings ...map[string]any) map[string]any {
		if mappings == nil {
			mappings = []map[string]any{}
		}
		return map[string]any{"type": "qbittorrent", "url": url, "pathMappings": mappings}
	}

	// With no saved downloader, a missing download is only evidence, so the
	// check falls back to the save folder, which Arrflix can't see.
	var unmapped model.PathCheck
	app.POST(t, "/api/v1/downloaders/path-check", draft(), &unmapped, http.StatusOK)
	if unmapped.Status != model.PathCheckNotVisible || unmapped.SaveFolder == nil || unmapped.SaveFolder.DownloaderPath != "/downloads" {
		t.Errorf("unmapped check = %+v, want not visible at the save folder /downloads", unmapped)
	}

	var mapped model.PathCheck
	app.POST(t, "/api/v1/downloaders/path-check", draft(mappingBody("/downloads", torrents)), &mapped, http.StatusOK)
	if mapped.Status != model.PathCheckConfirmed || len(mapped.Found) != 1 ||
		mapped.Found[0].ArrflixPath != filepath.Join(torrents, "Movie.2024.mkv") || mapped.Found[0].Size != 64 {
		t.Fatalf("mapped check = %+v, want the movie found through the mapping", mapped)
	}
	if len(mapped.Libraries) != 1 || mapped.Libraries[0].LibraryID != lib.ID || mapped.Libraries[0].Verdict != "hardlink" {
		t.Errorf("library verdicts = %+v, want Movies hardlink", mapped.Libraries)
	}
	if len(mapped.Mappings) != 1 || !mapped.Mappings[0].ArrflixPathExists {
		t.Errorf("mappings = %+v, want the Arrflix path reported as existing", mapped.Mappings)
	}

	var typo model.PathCheck
	app.POST(t, "/api/v1/downloaders/path-check", draft(mappingBody("/downloads", filepath.Join(root, "torrnets"))), &typo, http.StatusOK)
	if len(typo.Mappings) != 1 || typo.Mappings[0].ArrflixPathExists {
		t.Errorf("mappings = %+v, want the mistyped Arrflix path flagged", typo.Mappings)
	}

	free, err := pathmapping.FreeBytes(torrents)
	if err != nil {
		t.Fatal(err)
	}
	empty := fakeQbittorrent(t, "/downloads", free)
	var likely model.PathCheck
	app.POST(t, "/api/v1/downloaders/path-check", map[string]any{
		"type": "qbittorrent", "url": empty, "pathMappings": []map[string]any{mappingBody("/downloads", torrents)},
	}, &likely, http.StatusOK)
	if likely.Status != model.PathCheckLikely || likely.SaveFolder == nil || likely.SaveFolder.SameDisk == nil || !*likely.SaveFolder.SameDisk {
		t.Errorf("empty downloader check = %+v, want likely on the same disk", likely)
	}
}

func TestPathCheck_UnreachableDownloaderIsUnavailable(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()

	var got model.PathCheck
	app.POST(t, "/api/v1/downloaders/path-check", map[string]any{"type": "qbittorrent", "url": url}, &got, http.StatusOK)
	if got.Status != model.PathCheckUnavailable || got.Message == "" {
		t.Errorf("check = %+v, want unavailable with a reason", got)
	}
}
