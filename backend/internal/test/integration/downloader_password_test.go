//go:build integration

package integration

import (
	"net/http"
	"testing"

	"github.com/kyleaupton/arrflix/internal/downloader"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/qbittest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

func passwordedQbitBody(url, password string) map[string]any {
	return map[string]any{
		"name":     "qbit",
		"type":     "qbittorrent",
		"protocol": "torrent",
		"url":      url,
		"username": "admin",
		"password": password,
		"enabled":  true,
		"default":  true,
	}
}

// assertDownloaderWriteOnly fails if a downloader response carries a password
// field, or if its hasPassword is not want.
func assertDownloaderWriteOnly(t *testing.T, where string, m map[string]any, want bool) {
	t.Helper()
	if v, leaked := m["password"]; leaked {
		t.Errorf("%s: response leaked a password field: %v", where, v)
	}
	if got := m["hasPassword"]; got != want {
		t.Errorf("%s: hasPassword = %v, want %v", where, got, want)
	}
}

// TestDownloaders_PasswordIsWriteOnly: a downloader created with a password is
// reported with hasPassword true and no password by create, list and get.
func TestDownloaders_PasswordIsWriteOnly(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	qb := qbittest.New(t)

	var created map[string]any
	app.POST(t, "/api/v1/downloaders", passwordedQbitBody(qb.URL, "s3cret"), &created, http.StatusCreated)
	assertDownloaderWriteOnly(t, "create", created, true)
	id, _ := created["id"].(string)

	var list []map[string]any
	app.GET(t, "/api/v1/downloaders", &list, http.StatusOK)
	if len(list) != 1 {
		t.Fatalf("list returned %d downloaders, want 1", len(list))
	}
	assertDownloaderWriteOnly(t, "list", list[0], true)

	var got map[string]any
	app.GET(t, "/api/v1/downloaders/"+id, &got, http.StatusOK)
	assertDownloaderWriteOnly(t, "get", got, true)

	var def map[string]any
	app.GET(t, "/api/v1/downloaders/default/torrent", &def, http.StatusOK)
	assertDownloaderWriteOnly(t, "get default", def, true)

	body := passwordedQbitBody(qb.URL, "")
	delete(body, "password")
	body["name"] = "qbit-open"
	body["default"] = false
	var bare map[string]any
	app.POST(t, "/api/v1/downloaders", body, &bare, http.StatusCreated)
	assertDownloaderWriteOnly(t, "create without password", bare, false)
}

// TestDownloaders_EmptyPasswordOnUpdateKeepsStored: saving a downloader with an
// empty password keeps the stored one, so it still logs in to a qBittorrent
// that requires it.
func TestDownloaders_EmptyPasswordOnUpdateKeepsStored(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	qb := qbittest.New(t)
	qb.RequireCredentials("admin", "s3cret")

	var created map[string]any
	app.POST(t, "/api/v1/downloaders", passwordedQbitBody(qb.URL, "s3cret"), &created, http.StatusCreated)
	id, _ := created["id"].(string)

	var updated map[string]any
	app.PUT(t, "/api/v1/downloaders/"+id, passwordedQbitBody(qb.URL, ""), &updated, http.StatusOK)
	assertDownloaderWriteOnly(t, "update", updated, true)

	var result downloader.TestResult
	app.POST(t, "/api/v1/downloaders/"+id+"/test", nil, &result, http.StatusOK)
	if !result.Success {
		t.Errorf("Test after update = %+v, want a successful login with the stored password", result)
	}

}
