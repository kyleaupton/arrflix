//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"

	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// createInvite issues an invite for email through the admin API and returns it
// along with the raw token for the accept link.
func createInvite(t *testing.T, app *testapp.App, email string) (model.Invite, string) {
	t.Helper()
	var created struct {
		Invite model.Invite `json:"invite"`
		Token  string       `json:"token"`
	}
	app.POST(t, "/api/v1/invites", map[string]any{"email": email}, &created, http.StatusCreated)
	return created.Invite, created.Token
}

// inviteClaimed reports whether the invite for email has been claimed, read
// through the admin invite list.
func inviteClaimed(t *testing.T, app *testapp.App, email string) bool {
	t.Helper()
	var invites []model.Invite
	app.GET(t, "/api/v1/invites", &invites, http.StatusOK)
	for _, inv := range invites {
		if inv.Email == email {
			return inv.ClaimedAt != nil
		}
	}
	t.Fatalf("no invite listed for %s", email)
	return false
}

// TestAuth_PlexInviteSignupFailureLeavesInviteUnclaimed: under invite_only, a
// first-time Plex sign-in whose account creation fails (the username is taken)
// returns a Conflict and leaves the invite unclaimed, so a retry with a free
// username succeeds and claims it. The upstream Plex exchange has no fake, so
// the service call stands in for the handler.
func TestAuth_PlexInviteSignupFailureLeavesInviteUnclaimed(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	const email = "plexinvitee@test.local"
	createInvite(t, app, email)
	app.UserToken(t, ctx, "taken", model.RoleRequester)

	_, err := app.Services.Auth.LoginWithPlex(ctx, "plex-invitee", email, "taken", "plex-token", []byte(`{}`))
	if !apperrors.IsConflict(err) {
		t.Fatalf("LoginWithPlex with a taken username err = %v, want Conflict", err)
	}
	if inviteClaimed(t, app, email) {
		t.Fatal("invite claimed after a failed Plex signup, want unclaimed")
	}
	if u, err := app.Repo.GetUserByEmail(ctx, email); !apperrors.IsNotFound(err) {
		t.Fatalf("GetUserByEmail = (%+v, %v), want NotFound after the failed signup", u, err)
	}

	user, err := app.Services.Auth.LoginWithPlex(ctx, "plex-invitee", email, "plexinvitee", "plex-token", []byte(`{}`))
	if err != nil {
		t.Fatalf("LoginWithPlex retry with a free username: %v", err)
	}
	if user.Email == nil || *user.Email != email {
		t.Fatalf("retry user email = %v, want %s", user.Email, email)
	}
	if !inviteClaimed(t, app, email) {
		t.Fatal("invite unclaimed after a successful Plex signup, want claimed")
	}
}

// TestAuth_AcceptInviteFailureLeavesInviteUsable: accepting an invite link
// with a taken username fails with 409 and leaves the invite unclaimed; a retry
// with a free username creates the account and claims the invite, after which
// the link no longer works.
func TestAuth_AcceptInviteFailureLeavesInviteUsable(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	const email = "linkinvitee@test.local"
	_, token := createInvite(t, app, email)
	app.UserToken(t, ctx, "taken", model.RoleRequester)

	accept := func(username string, wantStatus int) {
		t.Helper()
		app.POST(t, "/api/v1/auth/accept-invite", map[string]any{
			"token": token, "username": username, "password": "test-password-123",
		}, nil, wantStatus)
	}

	accept("taken", http.StatusConflict)
	if inviteClaimed(t, app, email) {
		t.Fatal("invite claimed after a failed acceptance, want unclaimed")
	}

	accept("linkinvitee", http.StatusCreated)
	if !inviteClaimed(t, app, email) {
		t.Fatal("invite unclaimed after a successful acceptance, want claimed")
	}
	if _, err := app.Repo.GetUserByEmail(ctx, email); err != nil {
		t.Fatalf("GetUserByEmail after acceptance: %v", err)
	}

	accept("someoneelse", http.StatusNotFound)
}
