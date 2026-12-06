package downloader

import (
	"net/url"
	"strings"
)

// RedactLink returns a form of a release link that is safe to log. Indexer
// links (Prowlarr's among them) carry an apikey query parameter, so an http(s)
// link keeps only its scheme, host and path. A magnet keeps only its btih hash
// and display name; its trackers can carry passkeys too. Anything else, or a
// link that doesn't parse, is "<unparseable link>". Pure and total.
func RedactLink(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return "<unparseable link>"
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return "<unparseable link>"
		}
		return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
	case "magnet":
		q := u.Query()
		out := url.Values{}
		for _, xt := range q["xt"] {
			if strings.HasPrefix(strings.ToLower(xt), "urn:btih:") {
				out.Set("xt", xt)
				break
			}
		}
		if dn := q.Get("dn"); dn != "" {
			out.Set("dn", dn)
		}
		if len(out) == 0 {
			return "magnet:"
		}
		return "magnet:?" + out.Encode()
	default:
		return "<unparseable link>"
	}
}
