package downloader

import (
	"os"
	"path/filepath"
	"testing"
)

// The fixtures in testdata are hand-built .torrent files; each want hash was
// computed independently (Python hashlib over the encoded info dictionary).
func TestTorrentInfoHash(t *testing.T) {
	t.Parallel()
	cases := []struct {
		file string
		want string
	}{
		// v1: SHA-1 of the info dictionary.
		{"fixture-v1.torrent", "f0b949651b0f501f66bd1d4d80f58ec2d107b697"},
		// Hybrid: carries a v1 piece list, so qBittorrent reports the v1 hash.
		{"fixture-hybrid.torrent", "548a5b2021e7224c368c198cf4b3655aceff2f4a"},
		// v2-only: SHA-256 of the info dictionary, truncated to 40 hex chars.
		{"fixture-v2.torrent", "65e512695cf494699f9496ea2361ae55a0ac92e2"},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			t.Parallel()
			data, err := os.ReadFile(filepath.Join("testdata", c.file))
			if err != nil {
				t.Fatal(err)
			}
			got, err := TorrentInfoHash(data)
			if err != nil {
				t.Fatalf("TorrentInfoHash: %v", err)
			}
			if got != c.want {
				t.Errorf("TorrentInfoHash = %s, want %s", got, c.want)
			}
		})
	}
}

func TestTorrentInfoHashMalformed(t *testing.T) {
	t.Parallel()
	v1, err := os.ReadFile(filepath.Join("testdata", "fixture-v1.torrent"))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"empty":                 "",
		"html error page":       "<html><body>502 Bad Gateway</body></html>",
		"truncated":             string(v1[:len(v1)-10]),
		"top level is a list":   "l4:infoe",
		"no info dictionary":    "d8:announce3:urle",
		"info is not a dict":    "d4:info3:abce",
		"string past the end":   "d4:infod4:name99:xee",
		"bad integer":           "d4:infod6:lengthi1x2eee",
		"unterminated info":     "d4:infod4:name1:x",
		"non-digit key length":  "d4:infodx:name1:xee",
		"unexpected value byte": "d4:infod4:name?ee",
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := TorrentInfoHash([]byte(data))
			if err == nil {
				t.Fatalf("TorrentInfoHash = %q, want an error", got)
			}
			if got != "" {
				t.Errorf("TorrentInfoHash returned hash %q alongside error %v", got, err)
			}
		})
	}
}
