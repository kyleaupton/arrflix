package pathmapping

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
)

// testFS reads the real filesystem but reports devices and free space from
// fixed answers: device 2 for anything under secondDisk, 1 otherwise.
func testFS(secondDisk string, free int64) FS {
	return FS{
		Stat: os.Stat,
		Device: func(path string) (uint64, error) {
			if _, err := os.Stat(path); err != nil {
				return 0, err
			}
			if secondDisk != "" && strings.HasPrefix(path, secondDisk) {
				return 2, nil
			}
			return 1, nil
		},
		FreeBytes: func(string) (int64, error) { return free, nil },
	}
}

func write(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

// noSaveFolder stands in where finished downloads settle the check, so the
// save folder is never needed.
func noSaveFolder() (SaveFolder, bool) {
	return SaveFolder{}, false
}

func ptr(n int64) *int64 { return &n }

func TestCheck(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	arrflix := filepath.Join(root, "data", "torrents")
	movies := filepath.Join(root, "data", "movies")
	write(t, filepath.Join(arrflix, "Movie.2024.mkv"), 10)
	write(t, filepath.Join(arrflix, "Show.S01", "e1.mkv"), 5)
	write(t, filepath.Join(movies, ".keep"), 0)
	mappings := []model.PathMapping{{DownloaderPath: "/downloads", ArrflixPath: arrflix}}
	libraries := []model.Library{{ID: uuid.New(), Name: "Movies", RootPath: movies}}

	t.Run("Arrflix's own downloads found: confirmed, with hardlink verdicts", func(t *testing.T) {
		t.Parallel()
		got := Check(CheckInput{
			Mappings:   mappings,
			Owned:      []Download{{Name: "Movie", Path: "/downloads/Movie.2024.mkv", Size: 10}, {Name: "Show", Path: "/downloads/Show.S01"}},
			SaveFolder: noSaveFolder,
			Libraries:  libraries,
		}, testFS("", 0))
		if got.Status != model.PathCheckConfirmed {
			t.Fatalf("status = %q, want confirmed (%+v)", got.Status, got)
		}
		if len(got.Found) != 2 || got.Found[0].ArrflixPath != filepath.Join(arrflix, "Movie.2024.mkv") {
			t.Errorf("found = %+v", got.Found)
		}
		if len(got.Libraries) != 1 || got.Libraries[0].Verdict != "hardlink" {
			t.Errorf("libraries = %+v, want one hardlink verdict", got.Libraries)
		}
		if len(got.Mappings) != 1 || !got.Mappings[0].ArrflixPathExists {
			t.Errorf("mappings = %+v, want the Arrflix path reported as existing", got.Mappings)
		}
	})

	t.Run("one of Arrflix's downloads missing: not visible, naming it", func(t *testing.T) {
		t.Parallel()
		got := Check(CheckInput{
			Mappings: mappings,
			Owned: []Download{
				{Name: "Movie", Path: "/downloads/Movie.2024.mkv", Size: 10},
				{Name: "Gone", Path: "/elsewhere/Gone.mkv", Size: 3},
			},
			SaveFolder: noSaveFolder,
			Libraries:  libraries,
		}, testFS("", 0))
		if got.Status != model.PathCheckNotVisible || got.Missing == nil {
			t.Fatalf("got %+v, want not_visible with a missing download", got)
		}
		if got.Missing.Name != "Gone" || got.Missing.Problem != "missing" || got.Missing.ArrflixPath != "/elsewhere/Gone.mkv" {
			t.Errorf("missing = %+v", got.Missing)
		}
		if len(got.Libraries) != 0 {
			t.Errorf("libraries = %+v, want none when not visible", got.Libraries)
		}
	})

	t.Run("a file of a different size is not the download", func(t *testing.T) {
		t.Parallel()
		got := Check(CheckInput{
			Mappings:   mappings,
			Owned:      []Download{{Name: "Movie", Path: "/downloads/Movie.2024.mkv", Size: 99}},
			SaveFolder: noSaveFolder,
		}, testFS("", 0))
		if got.Status != model.PathCheckNotVisible || got.Missing == nil || got.Missing.Problem != "size_mismatch" || got.Missing.ArrflixSize != 10 {
			t.Errorf("got %+v, want not_visible with a size mismatch of 10 bytes", got)
		}
	})

	t.Run("other downloads only count when found", func(t *testing.T) {
		t.Parallel()
		got := Check(CheckInput{
			Mappings: mappings,
			Others: []Download{
				{Name: "Personal", Path: "/personal/Home.Video.mkv", Size: 1},
				{Name: "Movie", Path: "/downloads/Movie.2024.mkv", Size: 10},
			},
			SaveFolder: noSaveFolder,
		}, testFS("", 0))
		if got.Status != model.PathCheckConfirmed || len(got.Found) != 1 || got.Found[0].Name != "Movie" {
			t.Errorf("got %+v, want confirmed by the one found download", got)
		}
	})

	t.Run("different disks: imports copy", func(t *testing.T) {
		t.Parallel()
		got := Check(CheckInput{
			Mappings:   mappings,
			Owned:      []Download{{Name: "Movie", Path: "/downloads/Movie.2024.mkv", Size: 10}},
			SaveFolder: noSaveFolder,
			Libraries:  libraries,
		}, testFS(movies, 0))
		if len(got.Libraries) != 1 || got.Libraries[0].Verdict != "copy" {
			t.Errorf("libraries = %+v, want copy", got.Libraries)
		}
	})

	saveFolder := func(path string, free *int64) func() (SaveFolder, bool) {
		return func() (SaveFolder, bool) { return SaveFolder{Path: path, FreeBytes: free}, true }
	}

	t.Run("no downloads, save folder on the same disk: likely", func(t *testing.T) {
		t.Parallel()
		got := Check(CheckInput{
			Mappings:   mappings,
			Others:     []Download{{Name: "Personal", Path: "/personal/x.mkv"}},
			SaveFolder: saveFolder("/downloads", ptr(500<<30)),
			Libraries:  libraries,
		}, testFS("", 500<<30+(200<<20)))
		if got.Status != model.PathCheckLikely || got.SaveFolder == nil {
			t.Fatalf("got %+v, want likely with a save folder", got)
		}
		f := got.SaveFolder
		if !f.Exists || f.ArrflixPath != arrflix || f.SameDisk == nil || !*f.SameDisk {
			t.Errorf("save folder = %+v, want it found on the same disk", f)
		}
		if len(got.Libraries) != 1 {
			t.Errorf("libraries = %+v, want a verdict for the save folder", got.Libraries)
		}
	})

	t.Run("no downloads, free space disagrees: not visible", func(t *testing.T) {
		t.Parallel()
		got := Check(CheckInput{
			Mappings:   mappings,
			SaveFolder: saveFolder("/downloads", ptr(500<<30)),
		}, testFS("", 20<<30))
		if got.Status != model.PathCheckNotVisible || got.SaveFolder == nil || got.SaveFolder.SameDisk == nil || *got.SaveFolder.SameDisk {
			t.Errorf("got %+v, want not_visible on a different disk", got)
		}
	})

	t.Run("no downloads, downloader reports no free space: likely, uncompared", func(t *testing.T) {
		t.Parallel()
		got := Check(CheckInput{Mappings: mappings, SaveFolder: saveFolder("/downloads", nil)}, testFS("", 1))
		if got.Status != model.PathCheckLikely || got.SaveFolder.SameDisk != nil {
			t.Errorf("got %+v, want likely with no disk comparison", got)
		}
	})

	t.Run("no downloads, save folder missing: not visible", func(t *testing.T) {
		t.Parallel()
		got := Check(CheckInput{SaveFolder: saveFolder("/downloads", nil)}, testFS("", 0))
		if got.Status != model.PathCheckNotVisible || got.SaveFolder == nil || got.SaveFolder.Exists {
			t.Errorf("got %+v, want not_visible with a missing save folder", got)
		}
	})

	t.Run("save folder unavailable: the check can't run", func(t *testing.T) {
		t.Parallel()
		got := Check(CheckInput{SaveFolder: noSaveFolder}, testFS("", 0))
		if got.Status != model.PathCheckUnavailable || got.Message == "" {
			t.Errorf("got %+v, want unavailable with the reason", got)
		}
	})

	t.Run("a mapping whose Arrflix path doesn't exist is flagged", func(t *testing.T) {
		t.Parallel()
		got := Check(CheckInput{
			Mappings:   []model.PathMapping{{DownloaderPath: "/downloads", ArrflixPath: filepath.Join(root, "nope")}},
			SaveFolder: saveFolder("/downloads", nil),
		}, testFS("", 0))
		if len(got.Mappings) != 1 || got.Mappings[0].ArrflixPathExists {
			t.Errorf("mappings = %+v, want the missing path flagged", got.Mappings)
		}
	})
}

func TestSameDisk(t *testing.T) {
	t.Parallel()
	cases := []struct {
		a, b int64
		want bool
	}{
		{100 << 30, 100<<30 + 900<<20, true}, // within 1 GiB
		{1 << 40, 1<<40 + 5<<30, true},       // within 1% of 1 TiB
		{1 << 40, 1<<40 + 20<<30, false},     // beyond 1%
		{50 << 30, 10 << 30, false},          // clearly different disks
	}
	for _, tc := range cases {
		if got := sameDisk(tc.a, tc.b); got != tc.want {
			t.Errorf("sameDisk(%d, %d) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
