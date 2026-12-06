//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

const sessionActivityUA = "session-activity-test/1.0"

// sessionFixture is an app with one requester who signs in over the wire.
type sessionFixture struct {
	app      *testapp.App
	user     model.User
	username string
	password string
}

func newSessionFixture(t *testing.T, username string) sessionFixture {
	t.Helper()
	app := testapp.New(t, dbtest.New(t))
	const password = "session-activity-password-123"
	user, err := app.Services.Users.Create(context.Background(), username+"@test.local", username, password, "requester", true)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return sessionFixture{app: app, user: user, username: username, password: password}
}

// authPost sends a POST with the test User-Agent, a forwarded client ip, and
// optionally a refresh cookie and JSON body.
func (f sessionFixture) authPost(t *testing.T, path, ip string, cookie *http.Cookie, body map[string]any) *http.Response {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			t.Fatalf("marshal body: %v", err)
		}
	}
	req, err := http.NewRequest(http.MethodPost, f.app.URL+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", sessionActivityUA)
	req.Header.Set("X-Forwarded-For", ip)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	return resp
}

// login signs the user in from ip and returns the access token, the refresh
// cookie and the new session's id.
func (f sessionFixture) login(t *testing.T, ip string) (string, *http.Cookie, uuid.UUID) {
	t.Helper()
	resp := f.authPost(t, "/api/v1/auth/login", ip, nil, map[string]any{"login": f.username, "password": f.password})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200", resp.StatusCode)
	}
	cookie := findCookie(resp, refreshCookieName)
	if cookie == nil {
		t.Fatal("login did not set the refresh cookie")
	}
	token := decodeToken(t, resp)
	return token, cookie, sidOf(t, f.app, token)
}

// sidOf reads the session id an access token is bound to.
func sidOf(t *testing.T, app *testapp.App, token string) uuid.UUID {
	t.Helper()
	claims := jwt.MapClaims{}
	if _, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) {
		return []byte(app.JWTSecret), nil
	}); err != nil {
		t.Fatalf("parse access token: %v", err)
	}
	sid, _ := claims["sid"].(string)
	id, err := uuid.Parse(sid)
	if err != nil {
		t.Fatalf("access token sid %q: %v", sid, err)
	}
	return id
}

// sessionEvents returns the user's events of one kind, newest first.
func sessionEvents(t *testing.T, app *testapp.App, userID uuid.UUID, kind string) []model.ActivityEvent {
	t.Helper()
	page, err := app.Services.Activity.List(context.Background(), service.ActivityFilter{
		SubjectType: activity.SubjectUser,
		SubjectID:   userID.String(),
		KindPrefix:  kind,
	})
	if err != nil {
		t.Fatalf("list %s events: %v", kind, err)
	}
	var out []model.ActivityEvent
	for _, e := range page.Events {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func onlyEvent(t *testing.T, app *testapp.App, userID uuid.UUID, kind string) model.ActivityEvent {
	t.Helper()
	evs := sessionEvents(t, app, userID, kind)
	if len(evs) != 1 {
		t.Fatalf("%s events = %d, want 1", kind, len(evs))
	}
	return evs[0]
}

func eventData(t *testing.T, e model.ActivityEvent) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(e.Data, &m); err != nil {
		t.Fatalf("decode %s data: %v", e.Kind, err)
	}
	return m
}

// assertSubjects checks the user is the only primary subject and the related
// subjects are exactly the given sessions.
func assertSubjects(t *testing.T, e model.ActivityEvent, userID uuid.UUID, sessions ...uuid.UUID) {
	t.Helper()
	var related []string
	primary := 0
	for _, s := range e.Subjects {
		switch s.Role {
		case model.ActivitySubjectPrimary:
			primary++
			if s.Type != activity.SubjectUser || s.ID != userID.String() {
				t.Errorf("%s primary subject = %s/%s, want user/%s", e.Kind, s.Type, s.ID, userID)
			}
		case model.ActivitySubjectRelated:
			if s.Type != activity.SubjectSession {
				t.Errorf("%s related subject type = %s, want session", e.Kind, s.Type)
			}
			related = append(related, s.ID)
		}
	}
	if primary != 1 {
		t.Errorf("%s primary subjects = %d, want 1", e.Kind, primary)
	}
	want := make([]string, len(sessions))
	for i, s := range sessions {
		want[i] = s.String()
	}
	slices.Sort(related)
	slices.Sort(want)
	if !slices.Equal(related, want) {
		t.Errorf("%s session subjects = %v, want %v", e.Kind, related, want)
	}
}

func assertActor(t *testing.T, e model.ActivityEvent, userID, sessionID uuid.UUID) {
	t.Helper()
	if e.ActorUserID == nil || *e.ActorUserID != userID {
		t.Errorf("%s actor = %v, want %s", e.Kind, e.ActorUserID, userID)
	}
	if e.ViaCredential != model.CredentialSession {
		t.Errorf("%s via credential = %s, want session", e.Kind, e.ViaCredential)
	}
	if e.ViaCredentialID == nil || *e.ViaCredentialID != sessionID {
		t.Errorf("%s via credential id = %v, want %s", e.Kind, e.ViaCredentialID, sessionID)
	}
}

// TestReqAct005_LoginRecordsSessionCreated — REQ-ACT-005 — Session lifecycle
// must be recorded as events with the user as actor and subject. A password
// login writes session.created: the user acting through the new session, the
// user as primary subject and the session as related, method password and the
// request's ip.
func TestReqAct005_LoginRecordsSessionCreated(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, "act005-login")

	_, _, sid := f.login(t, "203.0.113.10")

	e := onlyEvent(t, f.app, f.user.ID, activity.KindSessionCreated)
	assertActor(t, e, f.user.ID, sid)
	assertSubjects(t, e, f.user.ID, sid)
	if e.ViaClient == nil || *e.ViaClient != sessionActivityUA {
		t.Errorf("via client = %v, want %q", e.ViaClient, sessionActivityUA)
	}
	data := eventData(t, e)
	if data["method"] != "password" || data["ip"] != "203.0.113.10" {
		t.Errorf("data = %v, want method password and ip 203.0.113.10", data)
	}
}

// TestReqAct005_RevokingOneDeviceRecordsSessionRevoked — REQ-ACT-005 — Session
// lifecycle must be recorded as events with the user as actor and subject.
// Revoking one device from the devices list writes session.revoked, reason
// single, by the user through their current session, about the revoked one.
func TestReqAct005_RevokingOneDeviceRecordsSessionRevoked(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, "act005-single")
	token, _, current := f.login(t, "203.0.113.11")
	_, _, other := f.login(t, "203.0.113.12")

	f.app.DoAs(t, token, http.MethodDelete, "/api/v1/auth/sessions/"+other.String(), nil, nil, http.StatusNoContent)

	e := onlyEvent(t, f.app, f.user.ID, activity.KindSessionRevoked)
	assertActor(t, e, f.user.ID, current)
	assertSubjects(t, e, f.user.ID, other)
	if data := eventData(t, e); data["reason"] != "single" {
		t.Errorf("data = %v, want reason single", data)
	}

	// Revoking it again ends nothing and records nothing.
	f.app.DoAs(t, token, http.MethodDelete, "/api/v1/auth/sessions/"+other.String(), nil, nil, http.StatusNotFound)
	if n := len(sessionEvents(t, f.app, f.user.ID, activity.KindSessionRevoked)); n != 1 {
		t.Errorf("session.revoked events after a no-op revoke = %d, want 1", n)
	}
}

// TestReqAct005_LogOutOtherDevicesRecordsOneEvent — REQ-ACT-005 — Session
// lifecycle must be recorded as events with the user as actor and subject.
// Logging out other devices writes one session.revoked, reason others, listing
// every ended session and not the current one.
func TestReqAct005_LogOutOtherDevicesRecordsOneEvent(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, "act005-others")
	token, _, current := f.login(t, "203.0.113.13")
	_, _, b := f.login(t, "203.0.113.14")
	_, _, c := f.login(t, "203.0.113.15")

	f.app.DoAs(t, token, http.MethodDelete, "/api/v1/auth/sessions", nil, nil, http.StatusNoContent)

	e := onlyEvent(t, f.app, f.user.ID, activity.KindSessionRevoked)
	assertActor(t, e, f.user.ID, current)
	assertSubjects(t, e, f.user.ID, b, c)
	if data := eventData(t, e); data["reason"] != "others" {
		t.Errorf("data = %v, want reason others", data)
	}

	// Nothing left to end: no second event.
	f.app.DoAs(t, token, http.MethodDelete, "/api/v1/auth/sessions", nil, nil, http.StatusNoContent)
	if n := len(sessionEvents(t, f.app, f.user.ID, activity.KindSessionRevoked)); n != 1 {
		t.Errorf("session.revoked events after a no-op revoke = %d, want 1", n)
	}
}

// TestReqAct005_LogoutRecordsSessionRevoked — REQ-ACT-005 — Session lifecycle
// must be recorded as events with the user as actor and subject. Logging out
// writes session.revoked, reason logout, through the cookie's own session.
func TestReqAct005_LogoutRecordsSessionRevoked(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, "act005-logout")
	_, cookie, sid := f.login(t, "203.0.113.16")

	if resp := f.authPost(t, "/api/v1/auth/logout", "203.0.113.16", cookie, nil); resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("logout status = %d", resp.StatusCode)
	}

	e := onlyEvent(t, f.app, f.user.ID, activity.KindSessionRevoked)
	assertActor(t, e, f.user.ID, sid)
	assertSubjects(t, e, f.user.ID, sid)
	if data := eventData(t, e); data["reason"] != "logout" {
		t.Errorf("data = %v, want reason logout", data)
	}
}

// TestReqAct005_AdminDisablingUserRecordsRevokeByAdmin — REQ-ACT-005 — Session
// lifecycle must be recorded as events with the user as actor and subject; an
// admin disabling a user is the admin as actor and the user as subject. The
// event is session.revoked, reason disabled, listing every ended session.
func TestReqAct005_AdminDisablingUserRecordsRevokeByAdmin(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, "act005-disable")
	ctx := context.Background()
	_, _, a := f.login(t, "203.0.113.17")
	_, _, b := f.login(t, "203.0.113.18")

	admin, err := f.app.Repo.GetUserByLogin(ctx, "admin")
	if err != nil {
		t.Fatalf("lookup admin: %v", err)
	}
	f.app.PUT(t, "/api/v1/users/"+f.user.ID.String(), map[string]any{
		"email": f.username + "@test.local", "username": f.username, "isActive": false,
	}, nil, http.StatusOK)

	e := onlyEvent(t, f.app, f.user.ID, activity.KindSessionRevoked)
	assertActor(t, e, admin.ID, sidOf(t, f.app, f.app.Token))
	assertSubjects(t, e, f.user.ID, a, b)
	if data := eventData(t, e); data["reason"] != "disabled" {
		t.Errorf("data = %v, want reason disabled", data)
	}
}

// TestReqAct005_ReusedRefreshTokenRecordsReuseDetected — REQ-ACT-005 — Session
// lifecycle must be recorded as events with the user as actor and subject;
// reuse detection has no actor, because the presented token authenticated
// nobody. The event has no actor and credential none, the user as primary
// subject, the session as related, and the presenter's ip.
func TestReqAct005_ReusedRefreshTokenRecordsReuseDetected(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, "act005-reuse")
	_, rt1, sid := f.login(t, "203.0.113.19")

	refresh := func(c *http.Cookie, ip string, want int) *http.Cookie {
		t.Helper()
		resp := f.authPost(t, "/api/v1/auth/refresh", ip, c, nil)
		if resp.StatusCode != want {
			t.Fatalf("refresh status = %d, want %d", resp.StatusCode, want)
		}
		return findCookie(resp, refreshCookieName)
	}
	rt2 := refresh(rt1, "203.0.113.19", http.StatusOK)
	refresh(rt2, "203.0.113.19", http.StatusOK) // rt1 is now neither current nor prev
	refresh(rt1, "198.51.100.66", http.StatusUnauthorized)

	e := onlyEvent(t, f.app, f.user.ID, activity.KindSessionReuseDetected)
	if e.ActorUserID != nil {
		t.Errorf("actor = %s, want none", *e.ActorUserID)
	}
	if e.ViaCredential != model.CredentialNone || e.ViaCredentialID != nil {
		t.Errorf("via = %s/%v, want none", e.ViaCredential, e.ViaCredentialID)
	}
	assertSubjects(t, e, f.user.ID, sid)
	if data := eventData(t, e); data["ip"] != "198.51.100.66" {
		t.Errorf("data = %v, want ip 198.51.100.66", data)
	}
}

// TestReqAct005_RefreshFromNewIPRecordsSessionRefreshed — REQ-ACT-005 — Session
// lifecycle must be recorded as events with the user as actor and subject. A
// refresh from a new ip writes session.refreshed with both addresses; a
// refresh from the same ip writes nothing.
func TestReqAct005_RefreshFromNewIPRecordsSessionRefreshed(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, "act005-refresh")
	_, rt, sid := f.login(t, "203.0.113.20")

	resp := f.authPost(t, "/api/v1/auth/refresh", "203.0.113.20", rt, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same-ip refresh status = %d", resp.StatusCode)
	}
	if n := len(sessionEvents(t, f.app, f.user.ID, activity.KindSessionRefreshed)); n != 0 {
		t.Fatalf("session.refreshed after a same-ip refresh = %d, want 0", n)
	}

	resp = f.authPost(t, "/api/v1/auth/refresh", "198.51.100.7", findCookie(resp, refreshCookieName), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new-ip refresh status = %d", resp.StatusCode)
	}
	e := onlyEvent(t, f.app, f.user.ID, activity.KindSessionRefreshed)
	assertActor(t, e, f.user.ID, sid)
	assertSubjects(t, e, f.user.ID, sid)
	data := eventData(t, e)
	if data["prev_ip"] != "203.0.113.20" || data["ip"] != "198.51.100.7" {
		t.Errorf("data = %v, want prev_ip 203.0.113.20 and ip 198.51.100.7", data)
	}
}

// TestReqAct005_AuthAuditTableIsDropped — REQ-ACT-005 — Session lifecycle is
// recorded only as activity events: auth_audit no longer exists.
func TestReqAct005_AuthAuditTableIsDropped(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	var exists bool
	if err := pool.QueryRow(context.Background(), `SELECT to_regclass('auth_audit') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("look up auth_audit: %v", err)
	}
	if exists {
		t.Fatal("auth_audit still exists after migration")
	}
}
