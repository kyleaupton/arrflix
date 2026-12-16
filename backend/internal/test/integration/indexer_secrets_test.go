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

const indexerCookie = "uid=1; pass=cookie-secret"

// cardigannProwlarr fakes the Prowlarr indexer endpoints for one stored
// Cardigann indexer (ID 7) whose cookie setting Prowlarr returns in clear.
type cardigannProwlarr struct {
	mu     sync.Mutex
	cookie any
	user   any
}

func (p *cardigannProwlarr) indexer() *prowlarr.IndexerOutput {
	return &prowlarr.IndexerOutput{
		ID: 7, Name: "Private Tracker", Implementation: "Cardigann", ConfigContract: "CardigannSettings", Enable: true,
		Fields: []*starr.FieldOutput{
			{Name: "username", Type: "textbox", Value: p.user},
			{Name: "cookie", Type: "textbox", Value: p.cookie},
		},
	}
}

func (p *cardigannProwlarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
			case "cookie":
				p.cookie = f.Value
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
// token reading indexers never sees a Cardigann secret, and an admin saving
// the masked read back keeps the stored secret.
func TestIndexerSecrets_TokenReadMaskedAndMaskedSaveKeepsSecret(t *testing.T) {
	t.Parallel()
	fake := &cardigannProwlarr{cookie: indexerCookie, user: "alice"}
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
	if got := fieldValue(list[0], "cookie"); got != "********" {
		t.Errorf("listed cookie = %v, want the mask", got)
	}
	var one prowlarr.IndexerOutput
	app.GETAs(t, tok.Token, "/api/v1/indexer/7", &one, http.StatusOK)
	if got := fieldValue(&one, "cookie"); got != "********" {
		t.Errorf("read cookie = %v, want the mask", got)
	}
	if got := fieldValue(&one, "username"); got != "alice" {
		t.Errorf("read username = %v, want alice", got)
	}

	save := map[string]any{
		"id": 7, "name": "Private Tracker", "implementation": "Cardigann", "configContract": "CardigannSettings",
		"enable": true, "redirect": false, "priority": 25, "appProfileId": 1, "protocol": "torrent",
		"fields": []map[string]any{
			{"name": "username", "value": "bob"},
			{"name": "cookie", "value": fieldValue(&one, "cookie")},
		},
	}
	app.POSTAs(t, app.Token, "/api/v1/indexer", save, nil, http.StatusOK)

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.cookie != indexerCookie {
		t.Errorf("stored cookie after a masked save = %v, want it unchanged", fake.cookie)
	}
	if fake.user != "bob" {
		t.Errorf("stored username = %v, want bob", fake.user)
	}
}
