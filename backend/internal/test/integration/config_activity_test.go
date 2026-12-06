//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/config"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// --- helpers -----------------------------------------------------------------

// asStartup is ctx acting as startup does, for tests that run a startup seed
// themselves.
func asStartup(ctx context.Context) context.Context {
	return principal.With(ctx, principal.System("startup"))
}

// subjectEvents returns every event naming the subject, oldest first.
func subjectEvents(t *testing.T, app *testapp.App, typ model.ActivitySubjectType, id string) []model.ActivityEvent {
	t.Helper()
	page, err := app.Services.Activity.List(context.Background(), service.ActivityFilter{SubjectType: typ, SubjectID: id, Limit: 200})
	if err != nil {
		t.Fatalf("list activity: %v", err)
	}
	evs := page.Events
	slices.Reverse(evs)
	return evs
}

// configData decodes a configuration event's data, keeping secret markers as
// plain maps.
type configData struct {
	Before map[string]any        `json:"before"`
	After  map[string]any        `json:"after"`
	Cause  *activity.ConfigCause `json:"cause"`
}

func decodeConfigData(t *testing.T, e model.ActivityEvent) configData {
	t.Helper()
	var d configData
	if err := json.Unmarshal(e.Data, &d); err != nil {
		t.Fatalf("decode %s data %s: %v", e.Kind, e.Data, err)
	}
	return d
}

// wantKinds fails unless evs have exactly these kinds, in order.
func wantKinds(t *testing.T, evs []model.ActivityEvent, want ...string) {
	t.Helper()
	if got := kinds(evs); !equalStrings(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

// assertAdminChange checks an event was made by the test app's admin through
// their web session, with the entity as its only primary subject.
func assertAdminChange(t *testing.T, app *testapp.App, e model.ActivityEvent, typ model.ActivitySubjectType, id string) {
	t.Helper()
	admin, err := app.Repo.GetUserByLogin(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	if e.ActorUserID == nil || *e.ActorUserID != admin.ID {
		t.Errorf("%s: actor = %v, want the admin", e.Kind, e.ActorUserID)
	}
	if e.ViaCredential != model.CredentialSession || e.ViaCredentialID == nil || e.ViaDoor != model.DoorWeb {
		t.Errorf("%s: via %s/%v/%s, want a web session", e.Kind, e.ViaCredential, e.ViaCredentialID, e.ViaDoor)
	}
	if len(e.Subjects) == 0 || e.Subjects[0] != activity.Primary(typ, id) {
		t.Errorf("%s: subjects = %+v, want %s/%s primary", e.Kind, e.Subjects, typ, id)
	}
}

// secretMarker reads a redacted secret field.
func secretMarker(t *testing.T, snap map[string]any, field string) configmanifest.SecretMarker {
	t.Helper()
	m, ok := snap[field].(map[string]any)
	if !ok {
		t.Fatalf("%q = %#v, want a secret marker", field, snap[field])
	}
	set, _ := m["set"].(bool)
	changed, _ := m["changed"].(bool)
	if len(m) != 2 {
		t.Errorf("%q marker has extra fields: %v", field, m)
	}
	return configmanifest.SecretMarker{Set: set, Changed: changed}
}

// assertNoSecrets fails if any value appears in the stored data or summary.
func assertNoSecrets(t *testing.T, e model.ActivityEvent, values ...string) {
	t.Helper()
	for _, v := range values {
		if strings.Contains(string(e.Data), v) || strings.Contains(e.Summary, v) {
			t.Errorf("%s: secret %q appears in the event: %s / %s", e.Kind, v, e.Summary, e.Data)
		}
	}
}

func downloaderBody(name, password string, isDefault bool) map[string]any {
	b := map[string]any{
		"name":     name,
		"type":     "qbittorrent",
		"protocol": "torrent",
		"url":      "http://127.0.0.1:1",
		"username": "admin",
		"enabled":  false,
		"default":  isDefault,
		"pathMappings": []map[string]any{
			{"downloaderPath": "/downloads", "arrflixPath": "/data/downloads"},
		},
	}
	if password != "" {
		b["password"] = password
	}
	return b
}

func emailBody(from, password string) map[string]any {
	b := map[string]any{
		"provider":      "smtp",
		"fromAddress":   from,
		"host":          "smtp.test.local",
		"port":          587,
		"security":      "starttls",
		"auth":          true,
		"username":      "mailer",
		"skipTlsVerify": false,
		"enabled":       false,
	}
	if password != "" {
		b["password"] = password
	}
	return b
}

func emailProviderID(t *testing.T, app *testapp.App) string {
	t.Helper()
	p, found, err := app.Repo.GetEmailProvider(context.Background())
	if err != nil || !found {
		t.Fatalf("email provider: found=%v err=%v", found, err)
	}
	return p.ID.String()
}

// --- REQ-ACT-001 -------------------------------------------------------------

func TestConfigActivity_REQ_ACT_001_Downloader(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))

	var dl model.Downloader
	app.POST(t, "/api/v1/downloaders", downloaderBody("qbit", "pw", false), &dl, http.StatusCreated)
	id := dl.ID.String()
	path := "/api/v1/downloaders/" + id

	evs := subjectEvents(t, app, activity.SubjectDownloader, id)
	wantKinds(t, evs, "downloader.created")
	assertAdminChange(t, app, evs[0], activity.SubjectDownloader, id)
	created := decodeConfigData(t, evs[0])
	if created.Before != nil || created.After["name"] != "qbit" || created.After["url"] != "http://127.0.0.1:1" {
		t.Errorf("created data = %+v", created)
	}
	if pm, _ := created.After["pathMappings"].([]any); len(pm) != 1 {
		t.Errorf("created pathMappings = %v, want the one mapping", created.After["pathMappings"])
	}
	for _, f := range []string{"id", "createdAt", "updatedAt"} {
		if _, ok := created.After[f]; ok {
			t.Errorf("snapshot holds %q", f)
		}
	}

	t.Run("saving with no changes writes none", func(t *testing.T) {
		app.PUT(t, path, downloaderBody("qbit", "", false), nil, http.StatusOK)
		wantKinds(t, subjectEvents(t, app, activity.SubjectDownloader, id), "downloader.created")
	})

	t.Run("update", func(t *testing.T) {
		app.PUT(t, path, downloaderBody("qbit-renamed", "", false), nil, http.StatusOK)
		evs := subjectEvents(t, app, activity.SubjectDownloader, id)
		wantKinds(t, evs, "downloader.created", "downloader.updated")
		assertAdminChange(t, app, evs[1], activity.SubjectDownloader, id)
		d := decodeConfigData(t, evs[1])
		if d.Before["name"] != "qbit" || d.After["name"] != "qbit-renamed" {
			t.Errorf("updated data = %+v", d)
		}
	})

	t.Run("a validation failure writes none", func(t *testing.T) {
		body := downloaderBody("qbit-renamed", "", false)
		body["type"] = "sabnzbd"
		app.PUT(t, path, body, nil, http.StatusUnprocessableEntity)
		if n := len(subjectEvents(t, app, activity.SubjectDownloader, id)); n != 2 {
			t.Errorf("%d events, want 2", n)
		}
	})

	t.Run("a database failure after the before was read writes none", func(t *testing.T) {
		var other model.Downloader
		app.POST(t, "/api/v1/downloaders", downloaderBody("other", "", false), &other, http.StatusCreated)
		app.PUT(t, path, downloaderBody("other", "", false), nil, http.StatusConflict)
		if n := len(subjectEvents(t, app, activity.SubjectDownloader, id)); n != 2 {
			t.Errorf("%d events, want 2", n)
		}
	})

	t.Run("delete", func(t *testing.T) {
		app.DELETE(t, path, http.StatusNoContent)
		evs := subjectEvents(t, app, activity.SubjectDownloader, id)
		wantKinds(t, evs, "downloader.created", "downloader.updated", "downloader.deleted")
		assertAdminChange(t, app, evs[2], activity.SubjectDownloader, id)
		d := decodeConfigData(t, evs[2])
		if d.After != nil || d.Before["name"] != "qbit-renamed" {
			t.Errorf("deleted data = %+v", d)
		}

		app.DELETE(t, path, http.StatusNoContent)
		if n := len(subjectEvents(t, app, activity.SubjectDownloader, id)); n != 3 {
			t.Errorf("deleting a missing downloader recorded something: %d events", n)
		}
	})
}

func TestConfigActivity_REQ_ACT_001_DefaultDemotionIsRecorded(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))

	var first, second, third model.Downloader
	app.POST(t, "/api/v1/downloaders", downloaderBody("first", "", true), &first, http.StatusCreated)
	app.POST(t, "/api/v1/downloaders", downloaderBody("second", "", true), &second, http.StatusCreated)

	assertDemoted := func(t *testing.T, demoted, promoted model.Downloader) {
		t.Helper()
		var got model.Downloader
		app.GET(t, "/api/v1/downloaders/"+demoted.ID.String(), &got, http.StatusOK)
		if got.Default {
			t.Fatalf("%s is still the default", demoted.Name)
		}
		evs := subjectEvents(t, app, activity.SubjectDownloader, demoted.ID.String())
		last := evs[len(evs)-1]
		if last.Kind != "downloader.updated" {
			t.Fatalf("last event = %s, want downloader.updated", last.Kind)
		}
		assertAdminChange(t, app, last, activity.SubjectDownloader, demoted.ID.String())
		d := decodeConfigData(t, last)
		if d.Before["default"] != true || d.After["default"] != false {
			t.Errorf("default %v -> %v, want true -> false", d.Before["default"], d.After["default"])
		}
		want := activity.ConfigCause{Kind: activity.SubjectDownloader, ID: promoted.ID.String()}
		if d.Cause == nil || *d.Cause != want {
			t.Errorf("cause = %+v, want %+v", d.Cause, want)
		}
		if !slices.Contains(last.Subjects, activity.Related(activity.SubjectDownloader, promoted.ID.String())) {
			t.Errorf("subjects = %+v, want the promoted downloader related", last.Subjects)
		}
	}

	t.Run("by a create", func(t *testing.T) {
		wantKinds(t, subjectEvents(t, app, activity.SubjectDownloader, first.ID.String()),
			"downloader.created", "downloader.updated")
		assertDemoted(t, first, second)
	})

	t.Run("by an update", func(t *testing.T) {
		app.POST(t, "/api/v1/downloaders", downloaderBody("third", "", false), &third, http.StatusCreated)
		app.PUT(t, "/api/v1/downloaders/"+third.ID.String(), downloaderBody("third", "", true), nil, http.StatusOK)
		assertDemoted(t, second, third)
		// third's timeline holds its own promotion, then second's demotion,
		// where third is the related cause.
		evs := subjectEvents(t, app, activity.SubjectDownloader, third.ID.String())
		wantKinds(t, evs, "downloader.created", "downloader.updated", "downloader.updated")
		if evs[2].Subjects[0] != activity.Primary(activity.SubjectDownloader, second.ID.String()) {
			t.Errorf("last event on third's timeline is not second's demotion: %+v", evs[2].Subjects)
		}
	})
}

func TestConfigActivity_REQ_ACT_001_Library(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	root := t.TempDir()

	var lib model.Library
	app.POST(t, "/api/v1/libraries", makeCreateBody("Movies", "movie", root, true, false), &lib, http.StatusCreated)
	id := lib.ID.String()
	path := "/api/v1/libraries/" + id

	evs := subjectEvents(t, app, activity.SubjectLibrary, id)
	wantKinds(t, evs, "library.created")
	assertAdminChange(t, app, evs[0], activity.SubjectLibrary, id)
	if d := decodeConfigData(t, evs[0]); d.Before != nil || d.After["name"] != "Movies" || d.After["rootPath"] != root {
		t.Errorf("created data = %+v", d)
	}
	if evs[0].Summary != `Library "Movies" created` {
		t.Errorf("summary = %q", evs[0].Summary)
	}

	app.PUT(t, path, makeCreateBody("Movies", "movie", root, true, false), nil, http.StatusOK)
	wantKinds(t, subjectEvents(t, app, activity.SubjectLibrary, id), "library.created")

	app.PUT(t, path, makeCreateBody("Films", "movie", root, true, false), nil, http.StatusOK)
	evs = subjectEvents(t, app, activity.SubjectLibrary, id)
	wantKinds(t, evs, "library.created", "library.updated")
	assertAdminChange(t, app, evs[1], activity.SubjectLibrary, id)
	if d := decodeConfigData(t, evs[1]); d.Before["name"] != "Movies" || d.After["name"] != "Films" {
		t.Errorf("updated data = %+v", d)
	}

	app.PUT(t, path, makeCreateBody("Films", "bogus", root, true, false), nil, http.StatusUnprocessableEntity)
	var other model.Library
	app.POST(t, "/api/v1/libraries", makeCreateBody("Shows", "series", t.TempDir(), true, false), &other, http.StatusCreated)
	app.PUT(t, path, makeCreateBody("Shows", "movie", root, true, false), nil, http.StatusConflict)
	wantKinds(t, subjectEvents(t, app, activity.SubjectLibrary, id), "library.created", "library.updated")

	app.DELETE(t, path, http.StatusNoContent)
	evs = subjectEvents(t, app, activity.SubjectLibrary, id)
	wantKinds(t, evs, "library.created", "library.updated", "library.deleted")
	assertAdminChange(t, app, evs[2], activity.SubjectLibrary, id)
	if d := decodeConfigData(t, evs[2]); d.After != nil || d.Before["name"] != "Films" {
		t.Errorf("deleted data = %+v", d)
	}
}

func TestConfigActivity_REQ_ACT_001_EmailProvider(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	const path = "/api/v1/settings/email"

	app.PUT(t, path, emailBody("arrflix@test.local", "pw"), nil, http.StatusOK)
	id := emailProviderID(t, app)
	evs := subjectEvents(t, app, activity.SubjectEmailProvider, id)
	wantKinds(t, evs, "email_provider.created")
	assertAdminChange(t, app, evs[0], activity.SubjectEmailProvider, id)
	if d := decodeConfigData(t, evs[0]); d.Before != nil || d.After["fromAddress"] != "arrflix@test.local" {
		t.Errorf("created data = %+v", d)
	}

	app.PUT(t, path, emailBody("arrflix@test.local", ""), nil, http.StatusOK)
	wantKinds(t, subjectEvents(t, app, activity.SubjectEmailProvider, id), "email_provider.created")

	app.PUT(t, path, emailBody("media@test.local", ""), nil, http.StatusOK)
	evs = subjectEvents(t, app, activity.SubjectEmailProvider, id)
	wantKinds(t, evs, "email_provider.created", "email_provider.updated")
	assertAdminChange(t, app, evs[1], activity.SubjectEmailProvider, id)
	if d := decodeConfigData(t, evs[1]); d.Before["fromAddress"] != "arrflix@test.local" || d.After["fromAddress"] != "media@test.local" {
		t.Errorf("updated data = %+v", d)
	}

	bad := emailBody("media@test.local", "")
	bad["port"] = 0
	app.PUT(t, path, bad, nil, http.StatusUnprocessableEntity)
	wantKinds(t, subjectEvents(t, app, activity.SubjectEmailProvider, id), "email_provider.created", "email_provider.updated")
}

func TestConfigActivity_REQ_ACT_001_Setting(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	const key = "site.title"
	set := func(value any, status int) {
		t.Helper()
		app.Do(t, http.MethodPatch, "/api/v1/settings", map[string]any{"key": key, "value": value}, nil, status)
	}

	set("Home Cinema", http.StatusNoContent)
	evs := subjectEvents(t, app, activity.SubjectSetting, key)
	wantKinds(t, evs, "setting.created")
	assertAdminChange(t, app, evs[0], activity.SubjectSetting, key)
	if d := decodeConfigData(t, evs[0]); d.Before != nil || d.After["value"] != "Home Cinema" {
		t.Errorf("created data = %+v", d)
	}

	set("Home Cinema", http.StatusNoContent)
	wantKinds(t, subjectEvents(t, app, activity.SubjectSetting, key), "setting.created")

	set("Den", http.StatusNoContent)
	evs = subjectEvents(t, app, activity.SubjectSetting, key)
	wantKinds(t, evs, "setting.created", "setting.updated")
	assertAdminChange(t, app, evs[1], activity.SubjectSetting, key)
	if d := decodeConfigData(t, evs[1]); d.Before["value"] != "Home Cinema" || d.After["value"] != "Den" {
		t.Errorf("updated data = %+v", d)
	}
	if _, ok := decodeConfigData(t, evs[1]).After["version"]; ok {
		t.Error("snapshot holds the setting's version")
	}

	set(42, http.StatusUnprocessableEntity)
	wantKinds(t, subjectEvents(t, app, activity.SubjectSetting, key), "setting.created", "setting.updated")
}

// Startup seeds run under the system principal. testapp boots the way the API
// does: VAPID config and the TMDB key are written under System("startup").
func TestConfigActivity_REQ_ACT_001_StartupWritesAsSystem(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	ctx := principal.With(context.Background(), principal.System("startup"))

	vapid, found, err := app.Repo.GetVAPIDConfig(ctx)
	if err != nil || !found {
		t.Fatalf("vapid config: found=%v err=%v", found, err)
	}
	evs := subjectEvents(t, app, activity.SubjectVAPIDConfig, vapid.ID.String())
	wantKinds(t, evs, "vapid_config.created")
	e := evs[0]
	if e.ActorUserID != nil || e.ViaCredential != model.CredentialSystem || e.ViaDoor != model.DoorSystem ||
		e.ViaClient == nil || *e.ViaClient != "startup" {
		t.Errorf("vapid_config.created attributed to %v via %s/%s/%v, want the system", e.ActorUserID, e.ViaCredential, e.ViaDoor, e.ViaClient)
	}
	d := decodeConfigData(t, e)
	if m := secretMarker(t, d.After, "privateKey"); m != (configmanifest.SecretMarker{Set: true, Changed: true}) {
		t.Errorf("privateKey marker = %+v", m)
	}
	assertNoSecrets(t, e, vapid.PrivateKey)
	if d.After["publicKey"] != vapid.PublicKey {
		t.Errorf("publicKey = %v, want the stored one", d.After["publicKey"])
	}

	t.Run("a second startup writes nothing", func(t *testing.T) {
		if _, err := app.Services.VAPID.EnsureConfig(ctx); err != nil {
			t.Fatal(err)
		}
		if err := app.Services.Settings.SeedDefaults(ctx, &config.Config{TmdbAPIKey: "env-key"}); err != nil {
			t.Fatal(err)
		}
		wantKinds(t, subjectEvents(t, app, activity.SubjectVAPIDConfig, vapid.ID.String()), "vapid_config.created")
		wantKinds(t, subjectEvents(t, app, activity.SubjectSetting, "tmdb.api_key"), "setting.created")
	})
}

// The TMDB seed has no HTTP surface: it runs against a database whose key is
// unset, which testapp never leaves.
func TestConfigActivity_REQ_ACT_001_TMDBSeedRecorded(t *testing.T) {
	t.Parallel()
	r := repo.New(dbtest.New(t))
	act := service.NewActivityService(r)
	settings := service.NewSettingsService(r, act)
	ctx := principal.With(context.Background(), principal.System("startup"))

	if err := settings.SeedDefaults(ctx, &config.Config{TmdbAPIKey: "env-tmdb-key"}); err != nil {
		t.Fatal(err)
	}
	if err := settings.SeedDefaults(ctx, &config.Config{TmdbAPIKey: "env-tmdb-key"}); err != nil {
		t.Fatal(err)
	}
	page, err := act.List(ctx, service.ActivityFilter{SubjectType: activity.SubjectSetting, SubjectID: "tmdb.api_key"})
	if err != nil {
		t.Fatal(err)
	}
	wantKinds(t, page.Events, "setting.created")
	e := page.Events[0]
	if e.ViaCredential != model.CredentialSystem || e.ViaClient == nil || *e.ViaClient != "startup" {
		t.Errorf("seed attributed via %s/%v, want System(startup)", e.ViaCredential, e.ViaClient)
	}
	assertNoSecrets(t, e, "env-tmdb-key")
}

// --- REQ-ACT-002 -------------------------------------------------------------

func TestConfigActivity_REQ_ACT_002_DownloaderPassword(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	const oldPW, newPW = "downloader-pw-one", "downloader-pw-two"

	var dl model.Downloader
	app.POST(t, "/api/v1/downloaders", downloaderBody("qbit", oldPW, false), &dl, http.StatusCreated)
	id := dl.ID.String()
	path := "/api/v1/downloaders/" + id

	app.PUT(t, path, downloaderBody("qbit", newPW, false), nil, http.StatusOK)
	app.PUT(t, path, downloaderBody("qbit-renamed", "", false), nil, http.StatusOK)

	evs := subjectEvents(t, app, activity.SubjectDownloader, id)
	wantKinds(t, evs, "downloader.created", "downloader.updated", "downloader.updated")
	for _, e := range evs {
		assertNoSecrets(t, e, oldPW, newPW)
	}

	pwChange := decodeConfigData(t, evs[1])
	for _, snap := range []map[string]any{pwChange.Before, pwChange.After} {
		if m := secretMarker(t, snap, "password"); m != (configmanifest.SecretMarker{Set: true, Changed: true}) {
			t.Errorf("password-only change marker = %+v, want set and changed", m)
		}
	}
	if pwChange.Before["name"] != pwChange.After["name"] {
		t.Errorf("only the password changed, but name %v -> %v", pwChange.Before["name"], pwChange.After["name"])
	}

	rename := decodeConfigData(t, evs[2])
	if m := secretMarker(t, rename.After, "password"); m != (configmanifest.SecretMarker{Set: true, Changed: false}) {
		t.Errorf("rename marker = %+v, want set and unchanged", m)
	}
}

func TestConfigActivity_REQ_ACT_002_EmailProviderPassword(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	const path = "/api/v1/settings/email"
	const oldPW, newPW = "smtp-pw-one", "smtp-pw-two"

	app.PUT(t, path, emailBody("arrflix@test.local", oldPW), nil, http.StatusOK)
	app.PUT(t, path, emailBody("arrflix@test.local", newPW), nil, http.StatusOK)
	app.PUT(t, path, emailBody("media@test.local", ""), nil, http.StatusOK)

	evs := subjectEvents(t, app, activity.SubjectEmailProvider, emailProviderID(t, app))
	wantKinds(t, evs, "email_provider.created", "email_provider.updated", "email_provider.updated")
	for _, e := range evs {
		assertNoSecrets(t, e, oldPW, newPW)
	}
	if m := secretMarker(t, decodeConfigData(t, evs[1]).After, "password"); m != (configmanifest.SecretMarker{Set: true, Changed: true}) {
		t.Errorf("password-only change marker = %+v, want set and changed", m)
	}
	if m := secretMarker(t, decodeConfigData(t, evs[2]).After, "password"); m != (configmanifest.SecretMarker{Set: true, Changed: false}) {
		t.Errorf("from-address change marker = %+v, want set and unchanged", m)
	}
}

func TestConfigActivity_REQ_ACT_002_TMDBKey(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	const newKey = "tmdb-key-rotated"

	// testapp seeds tmdb.api_key = "test-key".
	app.Do(t, http.MethodPatch, "/api/v1/settings", map[string]any{"key": "tmdb.api_key", "value": newKey}, nil, http.StatusNoContent)

	evs := subjectEvents(t, app, activity.SubjectSetting, "tmdb.api_key")
	wantKinds(t, evs, "setting.created", "setting.updated")
	e := evs[1]
	assertAdminChange(t, app, e, activity.SubjectSetting, "tmdb.api_key")
	d := decodeConfigData(t, e)
	for _, snap := range []map[string]any{d.Before, d.After} {
		if m := secretMarker(t, snap, "value"); m != (configmanifest.SecretMarker{Set: true, Changed: true}) {
			t.Errorf("tmdb key marker = %+v, want set and changed", m)
		}
	}
	for _, e := range evs {
		assertNoSecrets(t, e, "test-key", newKey)
	}
}
