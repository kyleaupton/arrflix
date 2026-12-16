//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/authz"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/http/handlers"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

const apiTokenPrefix = "arrflix_pat_"

// createAPIToken creates a token through the caller's session and returns the
// create response, full token included.
func createAPIToken(t *testing.T, app *testapp.App, session, name, preset, expiresIn string) model.APITokenCreated {
	t.Helper()
	body := map[string]any{"name": name, "preset": preset}
	if expiresIn != "" {
		body["expiresIn"] = expiresIn
	}
	var out model.APITokenCreated
	app.POSTAs(t, session, "/api/v1/auth/tokens", body, &out, http.StatusCreated)
	return out
}

// refusal sends a request with the token and returns the problem detail of the
// error response, asserting its status.
func refusal(t *testing.T, app *testapp.App, token, method, path string, body any, wantStatus int) string {
	t.Helper()
	var pd apperrors.ProblemDetails
	_ = app.DoAs(t, token, method, path, body, &pd, wantStatus)
	return pd.Detail
}

func adminUserID(t *testing.T, app *testapp.App) uuid.UUID {
	t.Helper()
	u, err := app.Repo.GetUserByLogin(context.Background(), "admin")
	if err != nil {
		t.Fatalf("lookup admin: %v", err)
	}
	return u.ID
}

func patchSetting(key string, value any) map[string]any {
	return map[string]any{"key": key, "value": value}
}

// tokenEvents returns the owner's events of one kind, newest first.
func tokenEvents(t *testing.T, app *testapp.App, ownerID uuid.UUID, kind string) []model.ActivityEvent {
	t.Helper()
	return sessionEvents(t, app, ownerID, kind)
}

// assertTokenSubjects checks the owner is the only primary subject and the
// related subjects are exactly the given tokens.
func assertTokenSubjects(t *testing.T, e model.ActivityEvent, ownerID uuid.UUID, tokens ...uuid.UUID) {
	t.Helper()
	var related []string
	primary := 0
	for _, s := range e.Subjects {
		switch s.Role {
		case model.ActivitySubjectPrimary:
			primary++
			if s.Type != activity.SubjectUser || s.ID != ownerID.String() {
				t.Errorf("%s primary subject = %s/%s, want user/%s", e.Kind, s.Type, s.ID, ownerID)
			}
		case model.ActivitySubjectRelated:
			if s.Type != activity.SubjectAPIToken {
				t.Errorf("%s related subject type = %s, want api_token", e.Kind, s.Type)
			}
			related = append(related, s.ID)
		}
	}
	if primary != 1 {
		t.Errorf("%s primary subjects = %d, want 1", e.Kind, primary)
	}
	want := make([]string, len(tokens))
	for i, id := range tokens {
		want[i] = id.String()
	}
	slices.Sort(related)
	slices.Sort(want)
	if !slices.Equal(related, want) {
		t.Errorf("%s token subjects = %v, want %v", e.Kind, related, want)
	}
}

// TestReqToken001_CreateShowsOnceAndAuthenticatesAsUser — REQ-TOKEN-001 — A
// user allowed to manage their own tokens can create a named API token. The
// token is shown once, stored only as a hash, and authenticates API requests as
// that user.
func TestReqToken001_CreateShowsOnceAndAuthenticatesAsUser(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	ctx := context.Background()

	created := createAPIToken(t, app, app.Token, "Claude", "full", "")
	if !strings.HasPrefix(created.Token, apiTokenPrefix+strings.ReplaceAll(created.ID.String(), "-", "")+"_") {
		t.Fatalf("token %q is not arrflix_pat_<id hex>_<secret> for id %s", created.Token, created.ID)
	}
	secret := created.Token[len(apiTokenPrefix)+33:]
	if len(secret) != 43 {
		t.Errorf("secret is %d characters, want 43 (32 bytes base64url, unpadded)", len(secret))
	}
	if created.Name != "Claude" || created.Preset != model.APITokenPresetFull ||
		created.Status != model.APITokenActive || created.ExpiresAt != nil || created.RevokedAt != nil {
		t.Errorf("created metadata = %+v", created.APIToken)
	}

	// The list never carries the token, its secret or its hash.
	raw := rawBody(t, app, app.Token, http.MethodGet, "/api/v1/auth/tokens")
	if strings.Contains(raw, secret) {
		t.Fatalf("token list contains the secret: %s", raw)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("list has %d tokens, want 1", len(rows))
	}
	for _, field := range []string{"token", "secretHash", "secret_hash", "hash"} {
		if _, ok := rows[0][field]; ok {
			t.Errorf("listed token has field %q", field)
		}
	}
	// Neither does a rename response.
	renamedRaw := rawBodyWith(t, app, app.Token, http.MethodPatch, "/api/v1/auth/tokens/"+created.ID.String(),
		map[string]any{"name": "Claude"})
	if strings.Contains(renamedRaw, secret) || strings.Contains(renamedRaw, `"token"`) {
		t.Fatalf("rename response carries the token: %s", renamedRaw)
	}

	// Only sha256(secret) is stored.
	var stored []byte
	if err := app.Pool.QueryRow(ctx, "SELECT secret_hash FROM api_token WHERE id = $1", created.ID).Scan(&stored); err != nil {
		t.Fatalf("read stored hash: %v", err)
	}
	sum := sha256.Sum256([]byte(secret))
	if bytes.Equal(stored, []byte(secret)) || bytes.Contains(stored, []byte(secret)) || !bytes.Equal(stored, sum[:]) {
		t.Errorf("stored hash is not sha256 of the secret")
	}

	// The token authenticates as its user.
	var me handlers.MeResponse
	app.GETAs(t, created.Token, "/api/v1/auth/me", &me, http.StatusOK)
	if me.Sub != adminUserID(t, app).String() {
		t.Errorf("auth-me through the token = %s, want the admin", me.Sub)
	}

	// A use is recorded.
	var listed []model.APIToken
	app.GET(t, "/api/v1/auth/tokens", &listed, http.StatusOK)
	if len(listed) != 1 || listed[0].LastUsedAt == nil {
		t.Errorf("last used not recorded: %+v", listed)
	}
}

// TestReqToken002_TokenLimitedToUserAndPreset — REQ-TOKEN-002 — A token can do
// only what both its user and its preset allow, decided on every request. A
// user who loses a permission loses it on every token at once.
func TestReqToken002_TokenLimitedToUserAndPreset(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	ctx := context.Background()

	readOnly := createAPIToken(t, app, app.Token, "reader", "read_only", "")
	app.GETAs(t, readOnly.Token, "/api/v1/settings", nil, http.StatusOK)
	_ = refusal(t, app, readOnly.Token, http.MethodPatch, "/api/v1/settings", patchSetting("site.title", "RO"), http.StatusForbidden)

	full := createAPIToken(t, app, app.Token, "writer", "full", "")
	app.DoAs(t, full.Token, http.MethodPatch, "/api/v1/settings", patchSetting("site.title", "Full"), nil, http.StatusNoContent)

	// auth-me through a read_only token lists only read keys.
	var me handlers.MeResponse
	app.GETAs(t, readOnly.Token, "/api/v1/auth/me", &me, http.StatusOK)
	want := []string{
		authz.LibraryRead, authz.RequestViewOwn, authz.RequestViewAny, authz.JobsRead, authz.HygieneRead,
		authz.AdminSettingsRead, authz.AdminRulesRead, authz.AdminDownloadersRead, authz.AdminIndexersRead, authz.ActivityRead,
	}
	got := slices.Clone(me.Permissions)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("auth-me permissions through read_only = %v, want %v", got, want)
	}
	// The same user through the session still has every key.
	var sessionMe handlers.MeResponse
	app.GET(t, "/api/v1/auth/me", &sessionMe, http.StatusOK)
	if !slices.Contains(sessionMe.Permissions, authz.AdminSettingsWrite) {
		t.Errorf("the session lost admin.settings.write: %v", sessionMe.Permissions)
	}

	// A second admin's full token loses admin operations the moment the user
	// is demoted.
	other, otherSession := app.UserToken(t, ctx, "tok002-admin", "admin")
	otherFull := createAPIToken(t, app, otherSession, "agent", "full", "")
	app.GETAs(t, otherFull.Token, "/api/v1/settings", nil, http.StatusOK)
	app.PUT(t, "/api/v1/users/"+other.ID.String()+"/role", map[string]any{"role": "requester"}, nil, http.StatusNoContent)
	_ = refusal(t, app, otherFull.Token, http.MethodGet, "/api/v1/settings", nil, http.StatusForbidden)
	_ = refusal(t, app, otherFull.Token, http.MethodPatch, "/api/v1/settings", patchSetting("site.title", "x"), http.StatusForbidden)
}

// TestReqToken003_EndedTokensRefusedOnNextRequest — REQ-TOKEN-003 — A revoked
// or expired token, a token whose user is disabled, and every token while API
// access is turned off must be refused on the next request.
func TestReqToken003_EndedTokensRefusedOnNextRequest(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	ctx := context.Background()
	const me = "/api/v1/auth/me"

	t.Run("revoked", func(t *testing.T) {
		tok := createAPIToken(t, app, app.Token, "to revoke", "full", "")
		app.GETAs(t, tok.Token, me, nil, http.StatusOK)
		app.DELETE(t, "/api/v1/auth/tokens/"+tok.ID.String(), http.StatusNoContent)
		if d := refusal(t, app, tok.Token, http.MethodGet, me, nil, http.StatusUnauthorized); d != "token revoked" {
			t.Errorf("detail = %q, want token revoked", d)
		}
	})

	t.Run("expired", func(t *testing.T) {
		tok := createAPIToken(t, app, app.Token, "to expire", "full", "30d")
		if tok.ExpiresAt == nil {
			t.Fatal("a 30d token has no expiry")
		}
		app.GETAs(t, tok.Token, me, nil, http.StatusOK)
		if _, err := app.Pool.Exec(ctx, "UPDATE api_token SET expires_at = now() - interval '1 hour' WHERE id = $1", tok.ID); err != nil {
			t.Fatalf("expire token: %v", err)
		}
		if d := refusal(t, app, tok.Token, http.MethodGet, me, nil, http.StatusUnauthorized); d != "token expired" {
			t.Errorf("detail = %q, want token expired", d)
		}
	})

	t.Run("disabled user", func(t *testing.T) {
		user, session := app.UserToken(t, ctx, "tok003-disabled", "admin")
		tok := createAPIToken(t, app, session, "agent", "full", "")
		app.GETAs(t, tok.Token, me, nil, http.StatusOK)
		app.PUT(t, "/api/v1/users/"+user.ID.String(),
			map[string]any{"email": *user.Email, "username": user.Username, "isActive": false}, nil, http.StatusOK)
		if d := refusal(t, app, tok.Token, http.MethodGet, me, nil, http.StatusUnauthorized); d != "account disabled" {
			t.Errorf("detail = %q, want account disabled", d)
		}
	})

	t.Run("wrong secret and malformed", func(t *testing.T) {
		tok := createAPIToken(t, app, app.Token, "real", "full", "")
		other := createAPIToken(t, app, app.Token, "other", "full", "")
		// This token's id with the other token's secret.
		forged := tok.Token[:len(apiTokenPrefix)+33] + other.Token[len(apiTokenPrefix)+33:]
		for _, bad := range []string{forged, apiTokenPrefix + "garbage", apiTokenPrefix + strings.Repeat("0", 32) + "_x"} {
			if d := refusal(t, app, bad, http.MethodGet, me, nil, http.StatusUnauthorized); d != "invalid token" {
				t.Errorf("%q: detail = %q, want invalid token", bad, d)
			}
		}
	})
}

// TestReqToken003_SettingOffRefusesEveryToken — REQ-TOKEN-003 — Every token is
// refused while API access is turned off, and creating one is refused; turning
// it back on restores the existing tokens.
func TestReqToken003_SettingOffRefusesEveryToken(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	const me = "/api/v1/auth/me"

	tok := createAPIToken(t, app, app.Token, "agent", "read_only", "")
	app.GETAs(t, tok.Token, me, nil, http.StatusOK)

	app.Do(t, http.MethodPatch, "/api/v1/settings", patchSetting("auth.api_tokens_enabled", false), nil, http.StatusNoContent)
	if d := refusal(t, app, tok.Token, http.MethodGet, me, nil, http.StatusUnauthorized); d != "API tokens are disabled" {
		t.Errorf("detail = %q, want API tokens are disabled", d)
	}
	if d := refusal(t, app, app.Token, http.MethodPost, "/api/v1/auth/tokens",
		map[string]any{"name": "new", "preset": "full"}, http.StatusConflict); d != "API access is turned off" {
		t.Errorf("create detail = %q, want API access is turned off", d)
	}

	app.Do(t, http.MethodPatch, "/api/v1/settings", patchSetting("auth.api_tokens_enabled", true), nil, http.StatusNoContent)
	app.GETAs(t, tok.Token, me, nil, http.StatusOK)
}

// TestReqToken004_SessionOnlyOperationsRefuseTokens — REQ-TOKEN-004 — No token
// may manage tokens or change account credentials (passwords, sessions). Those
// need a browser session.
func TestReqToken004_SessionOnlyOperationsRefuseTokens(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	adminID := adminUserID(t, app).String()

	full := createAPIToken(t, app, app.Token, "agent", "full", "")
	someID := uuid.New().String()
	password := map[string]any{"password": "a-new-password-123"}
	cases := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/auth/sessions", nil},
		{http.MethodDelete, "/api/v1/auth/sessions/" + someID, nil},
		{http.MethodDelete, "/api/v1/auth/sessions", nil},
		{http.MethodPut, "/api/v1/auth/profile/password", password},
		{http.MethodPut, "/api/v1/users/" + adminID + "/password", password},
		{http.MethodGet, "/api/v1/auth/tokens", nil},
		{http.MethodPost, "/api/v1/auth/tokens", map[string]any{"name": "minted", "preset": "full"}},
		{http.MethodPatch, "/api/v1/auth/tokens/" + full.ID.String(), map[string]any{"name": "renamed"}},
		{http.MethodDelete, "/api/v1/auth/tokens/" + full.ID.String(), nil},
		{http.MethodDelete, "/api/v1/auth/tokens", nil},
		{http.MethodGet, "/api/v1/users/" + adminID + "/tokens", nil},
		{http.MethodDelete, "/api/v1/users/" + adminID + "/tokens/" + full.ID.String(), nil},
		{http.MethodDelete, "/api/v1/users/" + adminID + "/tokens", nil},
	}
	for _, c := range cases {
		if got := app.Status(t, full.Token, c.method, c.path, c.body); got != http.StatusForbidden {
			t.Errorf("%s %s through a full token = %d, want 403", c.method, c.path, got)
		}
	}
	// None of those went through: the token still works and is the only one.
	var listed []model.APIToken
	app.GET(t, "/api/v1/auth/tokens", &listed, http.StatusOK)
	if len(listed) != 1 || listed[0].Name != "agent" || listed[0].Status != model.APITokenActive {
		t.Errorf("tokens after the refused calls = %+v", listed)
	}

	// A token can turn API access off, which refuses its own next request.
	app.DoAs(t, full.Token, http.MethodPatch, "/api/v1/settings", patchSetting("auth.api_tokens_enabled", false), nil, http.StatusNoContent)
	if d := refusal(t, app, full.Token, http.MethodGet, "/api/v1/auth/me", nil, http.StatusUnauthorized); d != "API tokens are disabled" {
		t.Errorf("detail = %q, want API tokens are disabled", d)
	}
}

// TestReqToken005_ActionsAttributedToTokenByName — REQ-TOKEN-005 — Every
// action taken with a token is attributed to the token by its name at the
// time. Creating, renaming and revoking tokens are recorded as activity events.
func TestReqToken005_ActionsAttributedToTokenByName(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	ctx := context.Background()
	adminID := adminUserID(t, app)

	tok := createAPIToken(t, app, app.Token, "Claude", "full", "90d")

	created := onlyEvent(t, app, adminID, activity.KindAPITokenCreated)
	assertTokenSubjects(t, created, adminID, tok.ID)
	data := eventData(t, created)
	if data["name"] != "Claude" || data["preset"] != "full" || data["expiresAt"] == nil {
		t.Errorf("created data = %v", data)
	}
	if created.ViaCredential != model.CredentialSession {
		t.Errorf("created via %s, want session", created.ViaCredential)
	}

	// A settings change through the token is attributed to it by name.
	app.DoAs(t, tok.Token, http.MethodPatch, "/api/v1/settings", patchSetting("site.title", "Via token"), nil, http.StatusNoContent)
	page, err := app.Services.Activity.List(ctx, service.ActivityFilter{SubjectType: activity.SubjectSetting, SubjectID: "site.title"})
	if err != nil || len(page.Events) == 0 {
		t.Fatalf("list site.title events: %v (%d)", err, len(page.Events))
	}
	change := page.Events[0]
	if change.ViaCredential != model.CredentialToken || change.ViaDoor != model.DoorAPI ||
		change.ViaCredentialID == nil || *change.ViaCredentialID != tok.ID ||
		change.ViaCredentialLabel == nil || *change.ViaCredentialLabel != "Claude" ||
		change.ActorUserID == nil || *change.ActorUserID != adminID {
		t.Errorf("settings change attribution = via %s/%v label %v door %s actor %v",
			change.ViaCredential, change.ViaCredentialID, change.ViaCredentialLabel, change.ViaDoor, change.ActorUserID)
	}

	// Renaming afterwards records the rename and leaves history alone.
	var renamed model.APIToken
	app.DoAs(t, app.Token, http.MethodPatch, "/api/v1/auth/tokens/"+tok.ID.String(), map[string]any{"name": "Claude Desktop"}, &renamed, http.StatusOK)
	if renamed.Name != "Claude Desktop" {
		t.Errorf("renamed name = %q", renamed.Name)
	}
	renameEv := onlyEvent(t, app, adminID, activity.KindAPITokenRenamed)
	assertTokenSubjects(t, renameEv, adminID, tok.ID)
	if d := eventData(t, renameEv); d["before"] != "Claude" || d["after"] != "Claude Desktop" {
		t.Errorf("renamed data = %v", d)
	}
	page, err = app.Services.Activity.List(ctx, service.ActivityFilter{SubjectType: activity.SubjectSetting, SubjectID: "site.title"})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Events {
		if e.ID == change.ID && (e.ViaCredentialLabel == nil || *e.ViaCredentialLabel != "Claude") {
			t.Errorf("the earlier event's label changed to %v", e.ViaCredentialLabel)
		}
	}

	// Revoking one token records it; revoking it again records nothing.
	app.DELETE(t, "/api/v1/auth/tokens/"+tok.ID.String(), http.StatusNoContent)
	app.DELETE(t, "/api/v1/auth/tokens/"+tok.ID.String(), http.StatusNoContent)
	revoked := onlyEvent(t, app, adminID, activity.KindAPITokenRevoked)
	assertTokenSubjects(t, revoked, adminID, tok.ID)
	if d := eventData(t, revoked); d["reason"] != "single" {
		t.Errorf("revoked reason = %v, want single", d["reason"])
	}

	// Revoke-all ends every active token in one event, and ending none records
	// nothing.
	a := createAPIToken(t, app, app.Token, "a", "full", "")
	b := createAPIToken(t, app, app.Token, "b", "read_only", "")
	app.DELETE(t, "/api/v1/auth/tokens", http.StatusNoContent)
	app.DELETE(t, "/api/v1/auth/tokens", http.StatusNoContent)
	evs := tokenEvents(t, app, adminID, activity.KindAPITokenRevoked)
	if len(evs) != 2 {
		t.Fatalf("revoked events = %d, want 2 (one single, one all)", len(evs))
	}
	assertTokenSubjects(t, evs[0], adminID, a.ID, b.ID)
	if d := eventData(t, evs[0]); d["reason"] != "all" {
		t.Errorf("revoke-all reason = %v, want all", d["reason"])
	}
	for _, e := range evs {
		if e.ActorUserID == nil || *e.ActorUserID != adminID {
			t.Errorf("revoked actor = %v, want the admin", e.ActorUserID)
		}
	}
}

// TestReqToken006_AdminRevokesAnyUsersTokens — REQ-TOKEN-006 — An admin can
// revoke any user's tokens.
func TestReqToken006_AdminRevokesAnyUsersTokens(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	ctx := context.Background()
	adminID := adminUserID(t, app)

	owner, ownerSession := app.UserToken(t, ctx, "tok006-owner", "admin")
	tok := createAPIToken(t, app, ownerSession, "owner agent", "full", "")
	spare := createAPIToken(t, app, ownerSession, "spare", "read_only", "")
	app.GETAs(t, tok.Token, "/api/v1/auth/me", nil, http.StatusOK)

	// The /auth/tokens operations act only on the caller's own tokens.
	app.Do(t, http.MethodDelete, "/api/v1/auth/tokens/"+tok.ID.String(), nil, nil, http.StatusNotFound)
	app.Do(t, http.MethodPatch, "/api/v1/auth/tokens/"+tok.ID.String(), map[string]any{"name": "hijack"}, nil, http.StatusNotFound)

	base := "/api/v1/users/" + owner.ID.String() + "/tokens"
	var listed []model.APIToken
	app.GET(t, base, &listed, http.StatusOK)
	if len(listed) != 2 {
		t.Fatalf("admin sees %d of the owner's tokens, want 2", len(listed))
	}

	app.DELETE(t, base+"/"+tok.ID.String(), http.StatusNoContent)
	if d := refusal(t, app, tok.Token, http.MethodGet, "/api/v1/auth/me", nil, http.StatusUnauthorized); d != "token revoked" {
		t.Errorf("detail = %q, want token revoked", d)
	}
	ev := onlyEvent(t, app, owner.ID, activity.KindAPITokenRevoked)
	assertTokenSubjects(t, ev, owner.ID, tok.ID)
	if ev.ActorUserID == nil || *ev.ActorUserID != adminID {
		t.Errorf("actor = %v, want the revoking admin %s", ev.ActorUserID, adminID)
	}
	if d := eventData(t, ev); d["reason"] != "admin" {
		t.Errorf("reason = %v, want admin", d["reason"])
	}

	app.DELETE(t, base, http.StatusNoContent)
	app.GETAs(t, spare.Token, "/api/v1/auth/me", nil, http.StatusUnauthorized)

	// A requester holds neither token key.
	_, requester := app.UserToken(t, ctx, "tok006-requester", "requester")
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, base},
		{http.MethodDelete, base + "/" + spare.ID.String()},
		{http.MethodDelete, base},
	} {
		if got := app.Status(t, requester, c.method, c.path, nil); got != http.StatusForbidden {
			t.Errorf("requester %s %s = %d, want 403", c.method, c.path, got)
		}
	}
}

// rawBody returns the body of a 200 response as text.
func rawBody(t *testing.T, app *testapp.App, token, method, path string) string {
	t.Helper()
	return rawBodyWith(t, app, token, method, path, nil)
}

func rawBodyWith(t *testing.T, app *testapp.App, token, method, path string, body any) string {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, app.URL+path, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s = %d: %s", method, path, resp.StatusCode, b)
	}
	return string(b)
}

// evaluateBody is a routing-evaluate body for a movie release title.
func evaluateBody(title string) map[string]any {
	return map[string]any{
		"mediaType": "movie",
		"candidate": map[string]any{
			"title": title, "filename": "", "link": "", "guid": "test-guid",
			"indexer": "Test Indexer", "indexerId": 1, "indexerFlags": []string{},
			"categories": []string{"Movies"}, "protocol": "torrent",
			"publishDate": "2024-01-01T00:00:00Z",
			"size":        1, "seeders": 1, "peers": 0, "age": 0, "ageHours": 0, "grabs": 0,
		},
	}
}

// TestAPIToken_ReadOnlySimulatesAndSeesEnvironment: a read_only token can run
// the two dry runs and see downloaders, and still can't change rules,
// settings or downloaders.
func TestAPIToken_ReadOnlySimulatesAndSeesEnvironment(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))

	dl, _, _ := seedDefaults(t, app)
	profile := qaCreateProfile(t, app, "Test HD", nil)
	tok := createAPIToken(t, app, app.Token, "reader", "read_only", "")

	app.POSTAs(t, tok.Token, "/api/v1/quality-profiles/"+profile.ID.String()+"/test",
		map[string]any{"title": "Movie.2020.1080p.BluRay.x264-GRP"}, nil, http.StatusOK)
	app.POSTAs(t, tok.Token, "/api/v1/routing/evaluate",
		evaluateBody("Movie.2020.1080p.BluRay.x264-GRP"), nil, http.StatusOK)
	var dls []model.Downloader
	app.GETAs(t, tok.Token, "/api/v1/downloaders", &dls, http.StatusOK)
	if len(dls) != 1 {
		t.Errorf("downloaders through read_only = %d, want 1", len(dls))
	}
	app.GETAs(t, tok.Token, "/api/v1/downloaders/path-checks", nil, http.StatusOK)

	_ = refusal(t, app, tok.Token, http.MethodPost, "/api/v1/routing/rules",
		makeRoutingRuleBody("ro", resolutionCondition("2160p")), http.StatusForbidden)
	_ = refusal(t, app, tok.Token, http.MethodPatch, "/api/v1/settings",
		patchSetting("site.title", "RO"), http.StatusForbidden)
	_ = refusal(t, app, tok.Token, http.MethodPut, "/api/v1/downloaders/"+dl.ID.String(),
		map[string]any{"name": "renamed"}, http.StatusForbidden)
}

// TestAPIToken_RulesPresetChangesOnlyRules: a rules token can create, update
// and delete routing rules and quality profiles, and is refused every other
// change.
func TestAPIToken_RulesPresetChangesOnlyRules(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))

	dl, _, _ := seedDefaults(t, app)
	tok := createAPIToken(t, app, app.Token, "rules agent", "rules", "")
	if tok.Preset != model.APITokenPresetRules {
		t.Fatalf("created preset = %q, want rules", tok.Preset)
	}

	var rule model.RoutingRule
	app.POSTAs(t, tok.Token, "/api/v1/routing/rules", makeRoutingRuleBody("4K", resolutionCondition("2160p")), &rule, http.StatusCreated)
	app.DoAs(t, tok.Token, http.MethodPut, "/api/v1/routing/rules/"+rule.ID.String(),
		makeRoutingRuleBody("4K renamed", resolutionCondition("2160p")), nil, http.StatusOK)
	app.DoAs(t, tok.Token, http.MethodDelete, "/api/v1/routing/rules/"+rule.ID.String(), nil, nil, http.StatusNoContent)

	var profile service.QualityProfileDetail
	bins := []parsing.BinKey{qaBluray1080, qaWebdl1080}
	app.POSTAs(t, tok.Token, "/api/v1/quality-profiles", qaProfileBody("Agent HD", bins, nil, nil), &profile, http.StatusCreated)
	app.DoAs(t, tok.Token, http.MethodPut, "/api/v1/quality-profiles/"+profile.ID.String(),
		qaProfileBody("Agent HD renamed", bins, nil, nil), nil, http.StatusOK)
	app.DoAs(t, tok.Token, http.MethodDelete, "/api/v1/quality-profiles/"+profile.ID.String(), nil, nil, http.StatusNoContent)

	const nilUUID = "00000000-0000-0000-0000-000000000000"
	for _, c := range []struct {
		id, method, path string
		body             any
	}{
		{"settings-patch", http.MethodPatch, "/api/v1/settings", patchSetting("site.title", "rules")},
		{"email-provider-save", http.MethodPut, "/api/v1/settings/email", map[string]any{}},
		{"downloaders-update", http.MethodPut, "/api/v1/downloaders/" + dl.ID.String(), map[string]any{"name": "renamed"}},
		{"indexers-save", http.MethodPost, "/api/v1/indexer", map[string]any{}},
		{"wants-cancel", http.MethodPost, "/api/v1/wants/" + nilUUID + "/cancel", nil},
	} {
		if got := app.Status(t, tok.Token, c.method, c.path, c.body); got != http.StatusForbidden {
			t.Errorf("%s through a rules token = %d, want 403", c.id, got)
		}
	}

	// auth-me lists every read key plus admin.rules.write.
	var me handlers.MeResponse
	app.GETAs(t, tok.Token, "/api/v1/auth/me", &me, http.StatusOK)
	var want []string
	for _, k := range authz.AllKeys() {
		if a, _ := authz.AccessOf(k); a == authz.AccessRead {
			want = append(want, k)
		}
	}
	want = append(want, authz.AdminRulesWrite)
	got := slices.Clone(me.Permissions)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("auth-me permissions through rules = %v, want %v", got, want)
	}
}
