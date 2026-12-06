//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"

	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

// TestUsers_PlexOnboardingAssignsRequester: a user signing in through Plex for
// the first time is created holding exactly one role, requester. The upstream
// Plex exchange has no fake, so the service call stands in for the handler.
func TestUsers_PlexOnboardingAssignsRequester(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	if err := app.Services.Settings.Set(principal.With(ctx, principal.System("test")), "auth.signup_strategy", "open"); err != nil {
		t.Fatalf("set signup strategy: %v", err)
	}

	user, err := app.Services.Auth.LoginWithPlex(ctx, "plex-42", "newcomer@test.local", "newcomer", "plex-token", []byte(`{}`))
	if err != nil {
		t.Fatalf("LoginWithPlex: %v", err)
	}
	assertSoleRole(t, app, user.ID.String(), model.RoleRequester)
}

// TestUsers_UpdateReturnsFullUser: the edit response carries the same roles and
// request settings a fresh get returns, not just the user row.
func TestUsers_UpdateReturnsFullUser(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	target, _ := app.UserToken(t, ctx, "editee", "requester")
	path := "/api/v1/users/" + target.ID.String()
	setRequestSettings(t, app, target.ID, true, true)

	var updated model.User
	app.PUT(t, path, map[string]any{
		"email":    "edited@test.local",
		"username": "edited",
		"isActive": true,
	}, &updated, http.StatusOK)

	var fresh model.User
	app.GET(t, path, &fresh, http.StatusOK)

	if updated.Username != "edited" || updated.Email == nil || *updated.Email != "edited@test.local" {
		t.Fatalf("update response = %+v, want the edited email and username", updated)
	}
	if len(updated.Roles) != 1 || updated.Roles[0].Name != model.RoleRequester {
		t.Fatalf("update response roles = %+v, want exactly [requester]", updated.Roles)
	}
	if len(fresh.Roles) != 1 || updated.Roles[0].Name != fresh.Roles[0].Name {
		t.Fatalf("update response roles = %+v, get roles = %+v", updated.Roles, fresh.Roles)
	}
	if updated.AutoApprove != fresh.AutoApprove || updated.Allow4k != fresh.Allow4k || !updated.AutoApprove || !updated.Allow4k {
		t.Fatalf("update response settings = (autoApprove %v, allow4k %v), get = (%v, %v), want both true",
			updated.AutoApprove, updated.Allow4k, fresh.AutoApprove, fresh.Allow4k)
	}
}
