package downloader

import (
	"strings"
	"testing"
)

func TestRedactLink(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, link, want string
	}{
		{
			name: "prowlarr url loses its query",
			link: "http://prowlarr:9696/1/download?apikey=SECRET&link=abc&file=The.Matrix",
			want: "http://prowlarr:9696/1/download",
		},
		{
			name: "fragment dropped",
			link: "https://indexer.example/dl/x.torrent?passkey=SECRET#frag",
			want: "https://indexer.example/dl/x.torrent",
		},
		{
			name: "magnet keeps hash and name only",
			link: "magnet:?xt=urn:btih:0123456789ABCDEF0123456789ABCDEF01234567&dn=The.Matrix.1999&tr=http%3A%2F%2Ftracker%2Fannounce%3Fpasskey%3DSECRET",
			want: "magnet:?dn=The.Matrix.1999&xt=urn%3Abtih%3A0123456789ABCDEF0123456789ABCDEF01234567",
		},
		{
			name: "magnet without hash keeps its name",
			link: "magnet:?dn=No.Hash&tr=udp%3A%2F%2Ftracker%3A80%2FSECRET",
			want: "magnet:?dn=No.Hash",
		},
		{name: "garbage", link: "::not a url::%%", want: "<unparseable link>"},
		{name: "empty", link: "", want: "<unparseable link>"},
		{name: "control characters", link: "http://host/\x00?apikey=SECRET", want: "<unparseable link>"},
		{name: "other scheme", link: "ftp://host/x?apikey=SECRET", want: "<unparseable link>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := RedactLink(tc.link)
			if got != tc.want {
				t.Errorf("RedactLink(%q) = %q, want %q", tc.link, got, tc.want)
			}
			if strings.Contains(got, "SECRET") {
				t.Errorf("RedactLink(%q) = %q, leaks the secret", tc.link, got)
			}
		})
	}
}
