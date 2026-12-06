//go:build integration

package integration

import (
	"context"
	"testing"

	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// TestAuth_PlexNewUserIdentityFailureWritesNothing: when a first-time Plex
// sign-in can't store the Plex identity, the sign-in fails and no user is left
// behind. Raw payload that isn't valid JSON makes the jsonb identity write fail
// after the user and role writes have succeeded. The upstream Plex exchange has
// no fake, so the service call stands in for the handler.
func TestAuth_PlexNewUserIdentityFailureWritesNothing(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	if err := app.Services.Settings.Set(principal.With(ctx, principal.System("test")), "auth.signup_strategy", "open"); err != nil {
		t.Fatalf("set signup strategy: %v", err)
	}

	const email = "broken@test.local"
	_, err := app.Services.Auth.LoginWithPlex(ctx, "plex-broken", email, "broken", "plex-token", []byte(`not json`))
	if err == nil {
		t.Fatal("LoginWithPlex succeeded, want an error when the identity write fails")
	}

	if u, err := app.Repo.GetUserByEmail(ctx, email); !apperrors.IsNotFound(err) {
		t.Fatalf("GetUserByEmail = (%+v, %v), want NotFound: the failed sign-in left a user behind", u, err)
	}
	if _, err := app.Repo.GetIdentityByProviderSubject(ctx, model.AuthProviderPlex, "plex-broken"); !apperrors.IsNotFound(err) {
		t.Fatalf("GetIdentityByProviderSubject err = %v, want NotFound", err)
	}
}

// TestAuth_PlexNewUserLinksIdentity: a successful first-time Plex sign-in
// leaves the user, their requester role and their Plex identity in place.
func TestAuth_PlexNewUserLinksIdentity(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	if err := app.Services.Settings.Set(principal.With(ctx, principal.System("test")), "auth.signup_strategy", "open"); err != nil {
		t.Fatalf("set signup strategy: %v", err)
	}

	user, err := app.Services.Auth.LoginWithPlex(ctx, "plex-7", "linked@test.local", "linked", "plex-token", []byte(`{}`))
	if err != nil {
		t.Fatalf("LoginWithPlex: %v", err)
	}

	stored, err := app.Repo.GetUserByEmail(ctx, "linked@test.local")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if stored.ID != user.ID {
		t.Fatalf("stored user id = %s, want %s", stored.ID, user.ID)
	}
	assertSoleRole(t, app, user.ID.String(), model.RoleRequester)

	identity, err := app.Repo.GetIdentityByProviderSubject(ctx, model.AuthProviderPlex, "plex-7")
	if err != nil {
		t.Fatalf("GetIdentityByProviderSubject: %v", err)
	}
	if identity.UserID != user.ID {
		t.Fatalf("identity user id = %s, want %s", identity.UserID, user.ID)
	}
	if identity.AccessToken == nil || *identity.AccessToken != "plex-token" {
		t.Fatalf("identity access token = %v, want plex-token", identity.AccessToken)
	}
}
