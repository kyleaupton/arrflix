//go:build integration

package integration

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"golift.io/starr"
	"golift.io/starr/prowlarr"

	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// secretProwlarr fakes the Prowlarr indexer endpoints for one stored
// indexer (ID 7) whose secret setting Prowlarr returns in clear.
type secretProwlarr struct {
	implementation string
	secretField    string

	mu     sync.Mutex
	secret any
	user   any
}

func (p *secretProwlarr) indexer() *prowlarr.IndexerOutput {
	return &prowlarr.IndexerOutput{
		ID: 7, Name: "Private Tracker", Implementation: p.implementation,
		ConfigContract: p.implementation + "Settings", Enable: true,
		Fields: []*starr.FieldOutput{
			{Name: "username", Type: "textbox", Value: p.user},
			{Name: p.secretField, Type: "textbox", Value: p.secret},
		},
	}
}

func (p *secretProwlarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	path := strings.TrimSuffix(r.URL.Path, "/")
	var body any
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/indexer"):
		body = []*prowlarr.IndexerOutput{p.indexer()}
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/indexer/7"):
		body = p.indexer()
	case r.Method == http.MethodPut && strings.HasSuffix(path, "/indexer/7"):
		var in prowlarr.IndexerInput
		_ = json.NewDecoder(r.Body).Decode(&in)
		for _, f := range in.Fields {
			switch f.Name {
			case p.secretField:
				p.secret = f.Value
			case "username":
				p.user = f.Value
			}
		}
		body = p.indexer()
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func fieldValue(ix *prowlarr.IndexerOutput, name string) any {
	for _, f := range ix.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return nil
}

// TestIndexerSecrets_TokenReadMaskedAndMaskedSaveKeepsSecret: a read_only
// token reading indexers never sees a secret Prowlarr returns in clear (a
// Cardigann setting, a built-in indexer's unmarked secret, the Torrent RSS
// feed URL), and an admin saving the masked read back keeps the stored secret.
func TestIndexerSecrets_TokenReadMaskedAndMaskedSaveKeepsSecret(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		implementation string
		field          string
		secret         string
	}{
		{"cardigann cookie", "Cardigann", "cookie", "uid=1; pass=cookie-secret"},
		{"MyAnonamouse mamId", "MyAnonamouse", "mamId", "mam-session-secret"},
		{"Torrent RSS feed URL", "TorrentRssIndexer", "baseUrl", "https://tracker.example.test/rss?passkey=abc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			fake := &secretProwlarr{implementation: c.implementation, secretField: c.field, secret: c.secret, user: "alice"}
			srv := httptest.NewServer(fake)
			t.Cleanup(srv.Close)
			u, _ := url.Parse(srv.URL)
			_, port, _ := net.SplitHostPort(u.Host)

			app := testapp.New(t, dbtest.New(t), testapp.WithProwlarrPort(port))
			tok := createAPIToken(t, app, app.Token, "reader", "read_only", "")

			var list []*prowlarr.IndexerOutput
			app.GETAs(t, tok.Token, "/api/v1/indexers/configured", &list, http.StatusOK)
			if len(list) != 1 {
				t.Fatalf("list = %d indexers, want 1", len(list))
			}
			if got := fieldValue(list[0], c.field); got != "********" {
				t.Errorf("listed %s = %v, want the mask", c.field, got)
			}
			var one prowlarr.IndexerOutput
			app.GETAs(t, tok.Token, "/api/v1/indexer/7", &one, http.StatusOK)
			if got := fieldValue(&one, c.field); got != "********" {
				t.Errorf("read %s = %v, want the mask", c.field, got)
			}
			if got := fieldValue(&one, "username"); got != "alice" {
				t.Errorf("read username = %v, want alice", got)
			}

			save := map[string]any{
				"id": 7, "name": "Private Tracker", "implementation": c.implementation,
				"configContract": c.implementation + "Settings",
				"enable":         true, "redirect": false, "priority": 25, "appProfileId": 1, "protocol": "torrent",
				"fields": []map[string]any{
					{"name": "username", "value": "bob"},
					{"name": c.field, "value": fieldValue(&one, c.field)},
				},
			}
			app.POSTAs(t, app.Token, "/api/v1/indexer", save, nil, http.StatusOK)

			fake.mu.Lock()
			defer fake.mu.Unlock()
			if fake.secret != c.secret {
				t.Errorf("stored %s after a masked save = %v, want it unchanged", c.field, fake.secret)
			}
			if fake.user != "bob" {
				t.Errorf("stored username = %v, want bob", fake.user)
			}
		})
	}
}
