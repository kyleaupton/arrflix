//go:build integration

package integration

import (
	"context"
	"net/http"
	"slices"
	"testing"

	tmdb "github.com/cyruzin/golang-tmdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/authz"
	"github.com/kyleaupton/arrflix/internal/db"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
	"github.com/kyleaupton/arrflix/internal/test/tmdbtest"
)

// meWire mirrors handlers.MeResponse for decoding. Per the integration CLAUDE.md,
// we shadow a fresh handler wire type locally rather than import the handler
// package; the fields asserted here are the contract, so a rename breaks the
// test regardless.
type meWire struct {
	Sub         string   `json:"sub"`
	Roles       []string `json:"roles"`
	Perspective string   `json:"perspective"`
	Permissions []string `json:"permissions"`
}

// roleSet is the set of role names that should clear a gate for a given op.
func roleSet(names ...string) map[string]bool {
	s := make(map[string]bool, len(names))
	for _, n := range names {
		s[n] = true
	}
	return s
}

// TestAuthzGate_CoarseRoleMatrix drives the fail-closed middleware across every
// catalog role and two narrower key sets at one representative operation per operator permission. Roles that hold
// the permission clear the gate (any status other than 403 — the request may
// then 404/422 for lack of a real target, which still proves authorization
// passed); roles that lack it are denied 403 before the handler runs.
func TestAuthzGate_CoarseRoleMatrix(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	// Two key sets narrower than any catalog role sit alongside the roles, so
	// the gate is shown keying on permissions: browse holds only library.read,
	// operator holds everything except admin.users.manage.
	operatorKeys := slices.DeleteFunc(authz.AllKeys(), func(k string) bool { return k == authz.AdminUsersManage })
	_, browse := app.KeysToken(t, ctx, "browse1", authz.LibraryRead)
	_, requester := app.UserToken(t, ctx, "requester1", "requester")
	_, operator := app.KeysToken(t, ctx, "operator1", operatorKeys...)

	roles := []struct{ name, token string }{
		{"browse", browse},
		{"requester", requester},
		{"operator", operator},
		{"admin", app.Token},
	}

	const nilUUID = "00000000-0000-0000-0000-000000000000"
	cases := []struct {
		name   string // the permission dimension under test
		method string
		path   string
		body   any
		pass   map[string]bool // roles that clear the gate
	}{
		{"library.read", http.MethodGet, "/api/v1/libraries", nil, roleSet("browse", "requester", "operator", "admin")},
		{"jobs.read", http.MethodGet, "/api/v1/download-jobs", nil, roleSet("operator", "admin")},
		{"admin.settings.read", http.MethodGet, "/api/v1/settings", nil, roleSet("operator", "admin")},
		{"admin.users.manage", http.MethodGet, "/api/v1/users", nil, roleSet("admin")},
		{"admin.indexers.read", http.MethodGet, "/api/v1/indexers/configured", nil, roleSet("operator", "admin")},
		{"admin.downloaders.read", http.MethodGet, "/api/v1/downloaders", nil, roleSet("operator", "admin")},
		{"library.write", http.MethodPost, "/api/v1/libraries", map[string]any{}, roleSet("operator", "admin")},
		{"jobs.manage", http.MethodPost, "/api/v1/tracking/" + nilUUID + "/retry", nil, roleSet("operator", "admin")},
		{"admin.settings.write", http.MethodPatch, "/api/v1/settings", map[string]any{}, roleSet("operator", "admin")},
	}

	for _, c := range cases {
		for _, r := range roles {
			got := app.Status(t, r.token, c.method, c.path, c.body)
			if c.pass[r.name] {
				if got == http.StatusForbidden {
					t.Errorf("%s: %s should clear the gate, got 403", c.name, r.name)
				}
			} else if got != http.StatusForbidden {
				t.Errorf("%s: %s should be denied 403, got %d", c.name, r.name, got)
			}
		}
	}
}

// TestAuthzGate_CoarseReadsSucceed pins the entitled-role happy path to a real
// 2xx (not merely "not 403") on read ops that need no fixture: an admin sees the
// full response, closing the gap that a "not 403" assertion alone would leave.
func TestAuthzGate_CoarseReadsSucceed(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	_, browse := app.KeysToken(t, ctx, "browse1", authz.LibraryRead)

	// browse holds only library.read: 200 on libraries, 403 on the operator read.
	var libs []model.Library
	app.GETAs(t, browse, "/api/v1/libraries", &libs, http.StatusOK)
	app.GETAs(t, browse, "/api/v1/users", nil, http.StatusForbidden)

	// admin holds everything.
	var users []model.User
	app.GET(t, "/api/v1/users", &users, http.StatusOK)
	if len(users) == 0 {
		t.Fatal("admin users-list returned empty; expected at least the admin user")
	}
}

// TestAuthzFine_RequestsOwnAny proves the service-level own/any refinement for
// requests, past the coarse gate: a requester reads and lists only their own,
// an admin sees all, and the exact per-tier create gate blocks a tier the
// requester's grant doesn't cover.
func TestAuthzFine_RequestsOwnAny(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	_, reqA := app.UserToken(t, ctx, "req_a", "requester")
	_, reqB := app.UserToken(t, ctx, "req_b", "requester")

	// A requester is not auto-approved, so a create is persisted 'pending' with no
	// spawn — no TMDB or quality-profile fixture needed. requester holds
	// requests.create:{movie,series}:hd.
	var aReq model.Request
	app.POSTAs(t, reqA, "/api/v1/requests", map[string]any{
		"tmdbId": 603, "type": "movie", "tier": "HD",
	}, &aReq, http.StatusCreated)
	if aReq.Status != string(model.RequestPending) {
		t.Fatalf("requester create status = %q, want pending", aReq.Status)
	}

	var bReq model.Request
	app.POSTAs(t, reqB, "/api/v1/requests", map[string]any{
		"tmdbId": 1399, "type": "series", "tier": "HD",
	}, &bReq, http.StatusCreated)

	// Exact per-tier gate (service refinement): requester holds create:movie:hd
	// but not create:movie:4k, so a 4K create is 403 even though the coarse gate
	// (hold ANY create key) passed.
	app.POSTAs(t, reqA, "/api/v1/requests", map[string]any{
		"tmdbId": 603, "type": "movie", "tier": "4K",
	}, nil, http.StatusForbidden)

	// Get own/any: A reads own (200); B (a requester with only view.own) reading
	// A's request is refused (403); admin (view.any) reads it (200).
	app.GETAs(t, reqA, "/api/v1/requests/"+aReq.ID.String(), nil, http.StatusOK)
	app.GETAs(t, reqB, "/api/v1/requests/"+aReq.ID.String(), nil, http.StatusForbidden)
	app.GET(t, "/api/v1/requests/"+aReq.ID.String(), nil, http.StatusOK)

	// List own/any: each requester sees only their own; admin sees all.
	var aList, bList, adminList []model.Request
	app.GETAs(t, reqA, "/api/v1/requests", &aList, http.StatusOK)
	app.GETAs(t, reqB, "/api/v1/requests", &bList, http.StatusOK)
	app.GET(t, "/api/v1/requests", &adminList, http.StatusOK)

	if len(aList) != 1 || aList[0].ID != aReq.ID {
		t.Errorf("requester A list = %d requests, want just A's own", len(aList))
	}
	if len(bList) != 1 || bList[0].ID != bReq.ID {
		t.Errorf("requester B list = %d requests, want just B's own", len(bList))
	}
	if len(adminList) != 2 {
		t.Errorf("admin list = %d requests, want all 2", len(adminList))
	}
}

// TestAuthzFine_TrackingCancelOwnAny proves the own/any gate on stop-tracking: a
// requester holds no tracking.cancel grant at all, so cancel is refused; an
// admin (tracking.cancel.any) cancels the same tracking.
func TestAuthzFine_TrackingCancelOwnAny(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	tmdbSrv, tmdbClient := tmdbtest.New(t)
	tmdbSrv.OnMovieDetails(spawnTmdbID, tmdb.MovieDetails{
		ID:          spawnTmdbID,
		Title:       "The Matrix",
		ReleaseDate: "1999-03-31",
	})
	app := testapp.New(t, pool, testapp.WithTMDB(tmdbClient))
	ctx := context.Background()

	if err := app.Services.QualityProfiles.SeedDefaults(asStartup(ctx)); err != nil {
		t.Fatalf("seed defaults: %v", err)
	}
	// Admin auto-approves (via its role grants) so its request spawns a real
	// tracking to cancel.
	_, requester := app.UserToken(t, ctx, "requester1", "requester")

	var created model.Request
	app.POST(t, "/api/v1/requests", map[string]any{
		"tmdbId": spawnTmdbID, "type": "movie", "tier": "HD",
	}, &created, http.StatusCreated)
	if created.SpawnedTrackingID == nil {
		t.Fatalf("admin request did not spawn a tracking")
	}
	trackingID := created.SpawnedTrackingID.String()

	// requester holds neither tracking.cancel.own nor .any → gate 403.
	app.POSTAs(t, requester, "/api/v1/tracking/"+trackingID+"/cancel", nil, nil, http.StatusForbidden)

	// admin holds tracking.cancel.any → 200.
	var canceled model.Tracking
	app.POST(t, "/api/v1/tracking/"+trackingID+"/cancel", nil, &canceled, http.StatusOK)
	if canceled.State != string(model.TrackingCanceled) {
		t.Errorf("canceled tracking state = %q, want canceled", canceled.State)
	}
}

// TestAuthMe_EffectiveKeys pins the /auth/me capability contract the frontend
// gates on: the effective global allow-key list, sharply different by role. An
// admin holds the operator and per-tier auto-approve keys; a requester holds the
// create + view.own keys but neither the admin nor auto-approve keys.
func TestAuthMe_EffectiveKeys(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	_, requester := app.UserToken(t, ctx, "requester1", "requester")

	// Admin: holds user-management and the HD-movie auto-approve grant.
	var adminMe meWire
	app.GET(t, "/api/v1/auth/me", &adminMe, http.StatusOK)
	for _, want := range []string{"admin.users.manage", "requests.auto_approve:movie:hd"} {
		if !slices.Contains(adminMe.Permissions, want) {
			t.Errorf("admin /auth/me permissions missing %q; got %v", want, adminMe.Permissions)
		}
	}

	// Requester: holds create + view.own, but not the admin or auto-approve keys.
	var reqMe meWire
	app.GETAs(t, requester, "/api/v1/auth/me", &reqMe, http.StatusOK)
	for _, want := range []string{"requests.create:movie:hd", "requests.view.own"} {
		if !slices.Contains(reqMe.Permissions, want) {
			t.Errorf("requester /auth/me permissions missing %q; got %v", want, reqMe.Permissions)
		}
	}
	for _, absent := range []string{"admin.users.manage", "requests.auto_approve:movie:hd"} {
		if slices.Contains(reqMe.Permissions, absent) {
			t.Errorf("requester /auth/me permissions should exclude %q; got %v", absent, reqMe.Permissions)
		}
	}
}

// REQ-ROLE-002 — any screen both audiences see renders for exactly two
// perspectives, operator and requester, and the perspective comes from the
// user's role rather than from individual permission keys. /auth/me carries it:
// an admin is "operator", a requester is "requester".
func TestReqRole002_AuthMeDerivesPerspectiveFromRole(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	_, requester := app.UserToken(t, ctx, "requester1", "requester")

	var adminMe meWire
	app.GET(t, "/api/v1/auth/me", &adminMe, http.StatusOK)
	if adminMe.Perspective != "operator" {
		t.Errorf("admin /auth/me perspective = %q, want %q", adminMe.Perspective, "operator")
	}

	var reqMe meWire
	app.GETAs(t, requester, "/api/v1/auth/me", &reqMe, http.StatusOK)
	if reqMe.Perspective != "requester" {
		t.Errorf("requester /auth/me perspective = %q, want %q", reqMe.Perspective, "requester")
	}
}

// splitOp is one operation whose key moved off admin.settings.* or an
// admin.*.manage key, with the key that now gates it.
type splitOp struct {
	id     string
	key    string
	method string
	path   string
}

// splitOps is every operation the rules/read key split moved.
func splitOps() []splitOp {
	const id = "/00000000-0000-0000-0000-000000000000"
	rr, rw := authz.AdminRulesRead, authz.AdminRulesWrite
	dr, ir := authz.AdminDownloadersRead, authz.AdminIndexersRead
	return []splitOp{
		{"quality-list-profiles", rr, http.MethodGet, "/api/v1/quality-profiles"},
		{"quality-get-profile", rr, http.MethodGet, "/api/v1/quality-profiles" + id},
		{"quality-list-custom-formats", rr, http.MethodGet, "/api/v1/custom-formats"},
		{"quality-get-custom-format", rr, http.MethodGet, "/api/v1/custom-formats" + id},
		{"quality-list-tiers", rr, http.MethodGet, "/api/v1/quality-tiers"},
		{"quality-list-bins", rr, http.MethodGet, "/api/v1/quality-bins?domain=movie"},
		{"quality-list-size-defaults", rr, http.MethodGet, "/api/v1/quality-size-defaults?domain=movie"},
		{"quality-test-profile", rr, http.MethodPost, "/api/v1/quality-profiles" + id + "/test"},
		{"routing-list-rules", rr, http.MethodGet, "/api/v1/routing/rules"},
		{"routing-get-rule", rr, http.MethodGet, "/api/v1/routing/rules" + id},
		{"routing-get-fields", rr, http.MethodGet, "/api/v1/routing/fields"},
		{"routing-evaluate", rr, http.MethodPost, "/api/v1/routing/evaluate"},
		{"name-templates-list", rr, http.MethodGet, "/api/v1/name-templates"},
		{"name-templates-get", rr, http.MethodGet, "/api/v1/name-templates" + id},
		{"name-templates-get-default", rr, http.MethodGet, "/api/v1/name-templates/default/movie"},

		{"quality-create-profile", rw, http.MethodPost, "/api/v1/quality-profiles"},
		{"quality-update-profile", rw, http.MethodPut, "/api/v1/quality-profiles" + id},
		{"quality-delete-profile", rw, http.MethodDelete, "/api/v1/quality-profiles" + id},
		{"quality-create-custom-format", rw, http.MethodPost, "/api/v1/custom-formats"},
		{"quality-update-custom-format", rw, http.MethodPut, "/api/v1/custom-formats" + id},
		{"quality-delete-custom-format", rw, http.MethodDelete, "/api/v1/custom-formats" + id},
		{"quality-bind-tier", rw, http.MethodPut, "/api/v1/quality-tiers"},
		{"routing-create-rule", rw, http.MethodPost, "/api/v1/routing/rules"},
		{"routing-update-rule", rw, http.MethodPut, "/api/v1/routing/rules" + id},
		{"routing-delete-rule", rw, http.MethodDelete, "/api/v1/routing/rules" + id},
		{"routing-reorder-rules", rw, http.MethodPut, "/api/v1/routing/rules/positions"},
		{"name-templates-create", rw, http.MethodPost, "/api/v1/name-templates"},
		{"name-templates-update", rw, http.MethodPut, "/api/v1/name-templates" + id},
		{"name-templates-delete", rw, http.MethodDelete, "/api/v1/name-templates" + id},

		{"downloaders-list", dr, http.MethodGet, "/api/v1/downloaders"},
		{"downloaders-get", dr, http.MethodGet, "/api/v1/downloaders" + id},
		{"downloaders-get-default", dr, http.MethodGet, "/api/v1/downloaders/default/torrent"},
		{"downloaders-path-checks", dr, http.MethodGet, "/api/v1/downloaders/path-checks"},

		{"indexers-list-configured", ir, http.MethodGet, "/api/v1/indexers/configured"},
		{"indexers-get", ir, http.MethodGet, "/api/v1/indexer/1"},
		{"indexers-get-schema", ir, http.MethodGet, "/api/v1/indexers/schema"},
	}
}

// TestAuthzGate_SplitKeys: every operation moved to admin.rules.*,
// admin.downloaders.read or admin.indexers.read clears the gate for an admin
// and for a caller holding only its new key, and is refused to a requester and
// to a caller holding only the key it moved from.
func TestAuthzGate_SplitKeys(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	_, requester := app.UserToken(t, ctx, "requester1", "requester")
	movedFrom := map[string]string{
		authz.AdminRulesRead:       authz.AdminSettingsRead,
		authz.AdminRulesWrite:      authz.AdminSettingsWrite,
		authz.AdminDownloadersRead: authz.AdminDownloadersManage,
		authz.AdminIndexersRead:    authz.AdminIndexersManage,
	}
	holders := map[string]string{}
	oldHolders := map[string]string{}
	for newKey, oldKey := range movedFrom {
		_, holders[newKey] = app.KeysToken(t, ctx, "holds-"+newKey, newKey)
		_, oldHolders[newKey] = app.KeysToken(t, ctx, "holds-only-"+oldKey, oldKey)
	}

	for _, op := range splitOps() {
		if got := app.Status(t, app.Token, op.method, op.path, map[string]any{}); got == http.StatusForbidden {
			t.Errorf("%s: admin got 403", op.id)
		}
		if got := app.Status(t, holders[op.key], op.method, op.path, map[string]any{}); got == http.StatusForbidden {
			t.Errorf("%s: a holder of %s got 403", op.id, op.key)
		}
		if got := app.Status(t, requester, op.method, op.path, map[string]any{}); got != http.StatusForbidden {
			t.Errorf("%s: requester got %d, want 403", op.id, got)
		}
		if got := app.Status(t, oldHolders[op.key], op.method, op.path, map[string]any{}); got != http.StatusForbidden {
			t.Errorf("%s: a holder of only %s got %d, want 403", op.id, movedFrom[op.key], got)
		}
	}

	// admin.settings.* keeps general settings and the email provider.
	_, settingsOnly := app.KeysToken(t, ctx, "settings-only", authz.AdminSettingsRead, authz.AdminSettingsWrite)
	_, rulesOnly := app.KeysToken(t, ctx, "rules-only", authz.AdminRulesRead, authz.AdminRulesWrite)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/settings"},
		{http.MethodPatch, "/api/v1/settings"},
		{http.MethodGet, "/api/v1/settings/email"},
	} {
		if got := app.Status(t, settingsOnly, c.method, c.path, map[string]any{}); got == http.StatusForbidden {
			t.Errorf("%s %s: admin.settings.* holder got 403", c.method, c.path)
		}
		if got := app.Status(t, rulesOnly, c.method, c.path, map[string]any{}); got != http.StatusForbidden {
			t.Errorf("%s %s: admin.rules.* holder got %d, want 403", c.method, c.path, got)
		}
	}
}

// TestAuthMe_AdminHoldsSplitKeys: the admin role holds every new key, and a
// requester none of them.
func TestAuthMe_AdminHoldsSplitKeys(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t)
	app := testapp.New(t, pool)
	ctx := context.Background()

	_, requester := app.UserToken(t, ctx, "requester1", "requester")
	newKeys := []string{authz.AdminRulesRead, authz.AdminRulesWrite, authz.AdminDownloadersRead, authz.AdminIndexersRead, authz.ActivityRead}

	var adminMe, reqMe meWire
	app.GET(t, "/api/v1/auth/me", &adminMe, http.StatusOK)
	app.GETAs(t, requester, "/api/v1/auth/me", &reqMe, http.StatusOK)
	for _, k := range newKeys {
		if !slices.Contains(adminMe.Permissions, k) {
			t.Errorf("admin is missing %q", k)
		}
		if slices.Contains(reqMe.Permissions, k) {
			t.Errorf("requester holds %q", k)
		}
	}
}

// TestPermissionSplitMigration_KeepsUserDeny: a user-level deny on
// admin.settings.write made before the split still blocks rule changes after
// it, because the migration copies deny grants to the new key.
func TestPermissionSplitMigration_KeepsUserDeny(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := dbtest.NewUnmigrated(t)
	if err := db.MigrateTo(dsn, 46); err != nil {
		t.Fatalf("migrate to 46: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)

	var userID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO app_user (username, email, is_active) VALUES ('denied', 'denied@test.local', true) RETURNING id`,
	).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO user_role (user_id, role_id) SELECT $1, id FROM role WHERE name = 'admin'`, userID,
	); err != nil {
		t.Fatalf("assign admin: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO permission_grant (subject_type, subject_id, permission_key, effect)
		 VALUES ('user', $1, 'admin.settings.write', 'deny')`, userID,
	); err != nil {
		t.Fatalf("seed deny: %v", err)
	}

	if err := db.ApplyMigrations(dsn); err != nil {
		t.Fatalf("apply remaining migrations: %v", err)
	}

	app := testapp.New(t, pool)
	user, err := app.Repo.GetUserByLogin(ctx, "denied")
	if err != nil {
		t.Fatalf("lookup user: %v", err)
	}
	issued, err := app.Services.Sessions.Create(ctx, user, service.SessionMeta{Method: activity.SessionMethodPassword})
	if err != nil {
		t.Fatalf("open session: %v", err)
	}

	rule := makeRoutingRuleBody("denied", resolutionCondition("2160p"))
	if got := app.Status(t, issued.AccessToken, http.MethodPost, "/api/v1/routing/rules", rule); got != http.StatusForbidden {
		t.Errorf("routing-create-rule with a pre-split deny = %d, want 403", got)
	}
	// The deny is the only thing in the way: the user still reads rules, and an
	// admin without the deny creates the rule.
	app.GETAs(t, issued.AccessToken, "/api/v1/routing/rules", nil, http.StatusOK)
	app.POST(t, "/api/v1/routing/rules", rule, nil, http.StatusCreated)
}
