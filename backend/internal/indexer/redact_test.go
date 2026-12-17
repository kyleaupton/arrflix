package indexer

import (
	"strings"
	"testing"
)

func TestRedactCredentials(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, in, want string
	}{
		{
			name: "a link loses its query",
			in:   `Get "http://prowlarr:9696/1/api?apikey=SECRET&t=search": dial tcp: refused`,
			want: `Get "http://prowlarr:9696/1/api": dial tcp: refused`,
		},
		{
			name: "user info and fragment",
			in:   "fetch https://user:SECRET@tracker.example/dl/x.torrent#SECRET failed",
			want: "fetch https://tracker.example/dl/x.torrent failed",
		},
		{
			name: "a link inside a link's query",
			in:   "bad link http://prowlarr/1/download?apikey=SECRET&link=http://x/?passkey=SECRET end",
			want: "bad link http://prowlarr/1/download end",
		},
		{
			name: "a magnet keeps its hash",
			in:   "magnet:?xt=urn:btih:ABCDEF0123&tr=http://tracker/announce?passkey=SECRET rejected",
			want: "magnet:?xt=urn:btih:ABCDEF0123 rejected",
		},
		{name: "a parameter outside a link", in: "GET /api?t=search&apikey=SECRET 401", want: "GET /api?t=search&apikey=[redacted] 401"},
		{name: "a header", in: "sent X-Api-Key: SECRET, got 401", want: "sent X-Api-Key: [redacted], got 401"},
		{name: "a bearer token", in: "Authorization: Bearer SECRET", want: "Authorization: [redacted]"},
		{name: "nothing to strip", in: "connection refused", want: "connection refused"},
		{name: "empty", in: "", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := RedactCredentials(tc.in); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// A link the cap would cut in half is stripped before it is cut, so no part
// of its key survives.
func TestCleanOutcomeErrorStripsBeforeCapping(t *testing.T) {
	t.Parallel()
	const key = "0123456789abcdef0123456789abcdef"
	prefix := strings.Repeat("x", MaxOutcomeErrorLen-30)
	for _, link := range []string{
		"https://agent:" + key + "@tracker.example/dl/x.torrent",
		"http://prowlarr:9696/1/download?apikey=" + key + "&file=x",
	} {
		got := CleanOutcomeError(prefix + " " + link)
		if strings.Contains(got, key[:8]) {
			t.Errorf("the key survived: %q", got)
		}
	}
	if n := len([]rune(CleanOutcomeError(strings.Repeat("é", MaxOutcomeErrorLen+10)))); n != MaxOutcomeErrorLen {
		t.Errorf("length = %d, want the cap %d", n, MaxOutcomeErrorLen)
	}
}
