package pathmapping

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kyleaupton/arrflix/internal/model"
)

func mapping(downloaderPath, arrflixPath string) model.PathMapping {
	return model.PathMapping{DownloaderPath: downloaderPath, ArrflixPath: arrflixPath}
}

func TestToCanonical(t *testing.T) {
	t.Parallel()
	r := New([]model.PathMapping{
		mapping("/downloads", "/data/torrents"),
		mapping("/downloads/tv", "/mnt/tv"),
		mapping("/", "/srv"),
	})

	cases := []struct {
		name, in, want, via string
	}{
		{"swaps the downloader prefix for Arrflix's", "/downloads/X/X.mkv", "/data/torrents/X/X.mkv", "/downloads"},
		{"the prefix itself maps", "/downloads", "/data/torrents", "/downloads"},
		{"nested mapping wins by longest prefix", "/downloads/tv/Y/Y.mkv", "/mnt/tv/Y/Y.mkv", "/downloads/tv"},
		{"prefix matches whole segments only", "/downloadsextra/Z.mkv", "/srv/downloadsextra/Z.mkv", "/"},
		{"input is cleaned before matching", "/downloads//X/../X/X.mkv", "/data/torrents/X/X.mkv", "/downloads"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := r.ToCanonical(tc.in)
			if err != nil {
				t.Fatalf("ToCanonical(%q): %v", tc.in, err)
			}
			if got.Path != tc.want {
				t.Errorf("ToCanonical(%q) = %q, want %q", tc.in, got.Path, tc.want)
			}
			if got.Mapping == nil || got.Mapping.DownloaderPath != tc.via {
				t.Errorf("ToCanonical(%q) mapping = %v, want %q", tc.in, got.Mapping, tc.via)
			}
		})
	}

	t.Run("no matching mapping leaves the path unchanged", func(t *testing.T) {
		t.Parallel()
		r := New([]model.PathMapping{mapping("/data", "/mnt/data")})
		got, err := r.ToCanonical("/database/x.mkv")
		if err != nil {
			t.Fatal(err)
		}
		if got.Path != "/database/x.mkv" || got.Mapping != nil {
			t.Errorf("ToCanonical(/database/x.mkv) = %+v, want unchanged with no mapping", got)
		}
	})

	t.Run("no mappings at all leaves every path unchanged", func(t *testing.T) {
		t.Parallel()
		got, err := New(nil).ToCanonical("/data/seed/X.mkv")
		if err != nil || got.Path != "/data/seed/X.mkv" || got.Mapping != nil {
			t.Errorf("ToCanonical = %+v, %v; want unchanged", got, err)
		}
	})

	t.Run("relative path is rejected", func(t *testing.T) {
		t.Parallel()
		if got, err := r.ToCanonical("X/X.mkv"); err == nil {
			t.Errorf("ToCanonical(relative) = %+v, want an error", got)
		}
	})
}

func TestFromCanonical(t *testing.T) {
	t.Parallel()
	r := New([]model.PathMapping{
		mapping("/downloads", "/data/torrents"),
		mapping("/fast", "/data/torrents/4k"),
	})

	cases := []struct {
		name, in, want, via string
	}{
		{"swaps Arrflix's prefix for the downloader's", "/data/torrents/hd", "/downloads/hd", "/downloads"},
		{"nested mapping wins by longest prefix", "/data/torrents/4k/x", "/fast/x", "/fast"},
		{"outside every mapping is unchanged, cleaned", "/srv/other/", "/srv/other", ""},
		{"prefix matches whole segments only", "/data/torrentsextra", "/data/torrentsextra", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := r.FromCanonical(tc.in)
			if err != nil {
				t.Fatalf("FromCanonical(%q): %v", tc.in, err)
			}
			if got.Path != tc.want {
				t.Errorf("FromCanonical(%q) = %q, want %q", tc.in, got.Path, tc.want)
			}
			via := ""
			if got.Mapping != nil {
				via = got.Mapping.DownloaderPath
			}
			if via != tc.via {
				t.Errorf("FromCanonical(%q) via %q, want %q", tc.in, via, tc.via)
			}
		})
	}

	t.Run("a relative path is an error", func(t *testing.T) {
		t.Parallel()
		if _, err := r.FromCanonical("data/torrents"); err == nil {
			t.Errorf("want an error")
		}
	})
}

func TestDevice(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a := filepath.Join(dir, "a.mkv")
	if err := os.WriteFile(a, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	da, err := Device(a)
	if err != nil {
		t.Fatal(err)
	}
	dd, err := Device(dir)
	if err != nil {
		t.Fatal(err)
	}
	if da != dd {
		t.Errorf("Device differs within one directory: %d vs %d", da, dd)
	}
	if _, err := Device(filepath.Join(dir, "missing")); err == nil {
		t.Errorf("Device(missing): want an error")
	}
	if free, err := FreeBytes(dir); err != nil || free <= 0 {
		t.Errorf("FreeBytes(dir) = %d, %v; want a positive figure", free, err)
	}
}
