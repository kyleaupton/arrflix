//go:build integration

package integration

import (
	"context"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kyleaupton/arrflix/internal/downloader"
	"github.com/kyleaupton/arrflix/internal/downloader/qbittorrent"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/qbittest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

const (
	msgRejected    = "qBittorrent rejected the username or password."
	msgBanned      = "qBittorrent has blocked Arrflix after too many failed logins. Wait for the ban to expire or restart qBittorrent, then click Test."
	msgUnreachable = "Couldn't reach qBittorrent. Check that it's running and the URL is correct."
)

// pastReconnect is comfortably longer than the manager's 5-second throttle on
// reconnecting an unreachable downloader.
const pastReconnect = 6500 * time.Millisecond

// newLoginManager saves an enabled qBittorrent downloader at url and returns a
// manager over the real qBittorrent client, with nothing connected yet.
func newLoginManager(t *testing.T, url string) (*downloader.Manager, *repo.Repository, downloader.InstanceID) {
	t.Helper()
	r := repo.New(dbtest.New(t))
	user, pass := "admin", "secret"
	dl, err := r.CreateDownloader(context.Background(), repo.CreateDownloaderParams{
		Name:           "qbit",
		DownloaderType: "qbittorrent",
		Protocol:       "torrent",
		URL:            url,
		Username:       &user,
		Password:       &pass,
		Enabled:        true,
		IsDefault:      true,
	})
	if err != nil {
		t.Fatalf("create downloader: %v", err)
	}
	reg := downloader.NewRegistry()
	qbittorrent.Register(reg)
	return downloader.NewManager(reg, r, logger.New(false)), r, downloader.InstanceID(dl.ID.String())
}

// hammerGetClient calls GetClient repeatedly for d, as the download worker and
// path checks would, and requires every call to fail unreachable-kind.
func hammerGetClient(t *testing.T, m *downloader.Manager, id downloader.InstanceID, d time.Duration) {
	t.Helper()
	ctx := context.Background()
	for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		client, err := m.GetClient(ctx, id)
		if err == nil {
			t.Fatalf("GetClient returned %v, want an error", client)
		}
		if !downloader.IsUnreachable(err) {
			t.Fatalf("GetClient error %v is not unreachable-kind; jobs must stay retryable", err)
		}
	}
}

// TestRejectedLoginStopsRetrying: once qBittorrent rejects the saved
// credentials, the manager makes no further login attempts of its own, however
// long and often it is asked for the client; every caller gets an
// unreachable-kind error, so jobs stay retryable and nothing is blocklisted.
func TestRejectedLoginStopsRetrying(t *testing.T) {
	t.Parallel()
	qb := qbittest.New(t)
	qb.AnswerLogins(qbittest.LoginRejected)
	m, _, id := newLoginManager(t, qb.URL)

	hammerGetClient(t, m, id, pastReconnect)

	if got := qb.Logins(); got != 1 {
		t.Errorf("logins = %d, want 1 (the one that was rejected)", got)
	}
	if f := m.LoginFailure(id); f == nil || f.Message != msgRejected {
		t.Errorf("LoginFailure = %v, want %q", f, msgRejected)
	}
}

// TestBannedLoginStopsRetrying: a 403 from qBittorrent's login stops automatic
// logins the same way, and the Test result says Arrflix is blocked.
func TestBannedLoginStopsRetrying(t *testing.T) {
	t.Parallel()
	qb := qbittest.New(t)
	qb.AnswerLogins(qbittest.LoginBanned)
	m, _, id := newLoginManager(t, qb.URL)

	hammerGetClient(t, m, id, pastReconnect)
	if got := qb.Logins(); got != 1 {
		t.Errorf("logins = %d, want 1 (the one that was banned)", got)
	}

	result, err := m.Test(context.Background(), string(id))
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if result.Success || result.Error != msgBanned {
		t.Errorf("Test = %+v, want a failure saying %q", result, msgBanned)
	}
	hammerGetClient(t, m, id, time.Second)
	if got := qb.Logins(); got != 2 {
		t.Errorf("logins = %d, want 2 (the first and the Test's)", got)
	}
}

// TestTestAfterRejectionLogsInOnce: each Test click makes exactly one login
// attempt, and one that succeeds connects and caches the client.
func TestTestAfterRejectionLogsInOnce(t *testing.T) {
	t.Parallel()
	qb := qbittest.New(t)
	qb.AnswerLogins(qbittest.LoginRejected)
	m, _, id := newLoginManager(t, qb.URL)
	ctx := context.Background()

	hammerGetClient(t, m, id, 300*time.Millisecond)

	result, err := m.Test(ctx, string(id))
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if result.Success || result.Error != msgRejected {
		t.Errorf("Test = %+v, want a failure saying %q", result, msgRejected)
	}
	if got := qb.Logins(); got != 2 {
		t.Fatalf("logins after one Test = %d, want 2", got)
	}

	qb.AnswerLogins(qbittest.LoginOK)
	result, err = m.Test(ctx, string(id))
	if err != nil || !result.Success {
		t.Fatalf("Test = %+v, %v; want success", result, err)
	}
	if got := qb.Logins(); got != 3 {
		t.Errorf("logins after the second Test = %d, want 3", got)
	}

	client, err := m.GetClient(ctx, id)
	if err != nil {
		t.Fatalf("GetClient after a successful Test: %v", err)
	}
	if _, err := client.List(ctx); err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := qb.Logins(); got != 3 {
		t.Errorf("logins = %d, want 3 (the Test's client is the one cached)", got)
	}
	if f := m.LoginFailure(id); f != nil {
		t.Errorf("LoginFailure = %v, want none once connected", f)
	}
}

// TestSaveClearsRefusedLogin: saving the downloader's settings lifts the
// parked state, and the client logs in again.
func TestSaveClearsRefusedLogin(t *testing.T) {
	t.Parallel()
	qb := qbittest.New(t)
	qb.AnswerLogins(qbittest.LoginRejected)
	m, _, id := newLoginManager(t, qb.URL)
	ctx := context.Background()

	hammerGetClient(t, m, id, 300*time.Millisecond)

	qb.AnswerLogins(qbittest.LoginOK)
	if err := m.InitializeDownloader(ctx, string(id)); err != nil {
		t.Fatalf("InitializeDownloader (the save): %v", err)
	}
	client, err := m.GetClient(ctx, id)
	if err != nil {
		t.Fatalf("GetClient after the save: %v", err)
	}
	if _, err := client.List(ctx); err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := qb.Logins(); got != 2 {
		t.Errorf("logins = %d, want 2 (the rejected one, then the save's)", got)
	}
}

// TestRefusedReloginParksCachedClient: a connected downloader whose session
// expires and whose re-login is rejected is parked too: no further logins.
func TestRefusedReloginParksCachedClient(t *testing.T) {
	t.Parallel()
	qb := qbittest.New(t)
	m, _, id := newLoginManager(t, qb.URL)
	ctx := context.Background()

	client, err := m.GetClient(ctx, id)
	if err != nil {
		t.Fatalf("GetClient: %v", err)
	}
	qb.AnswerLogins(qbittest.LoginRejected)
	qb.ExpireSessions()
	if _, err := client.List(ctx); !downloader.IsUnreachable(err) {
		t.Fatalf("List after a rejected re-login = %v, want an unreachable-kind error", err)
	}

	hammerGetClient(t, m, id, pastReconnect)
	if got := qb.Logins(); got != 2 {
		t.Errorf("logins = %d, want 2 (the first, and the rejected re-login)", got)
	}
	if f := m.LoginFailure(id); f == nil || f.Message != msgRejected {
		t.Errorf("LoginFailure = %v, want %q", f, msgRejected)
	}
}

// TestUnreachableLoginStillReconnects: an unreachable downloader keeps today's
// behaviour, one reconnect attempt per throttle interval.
func TestUnreachableLoginStillReconnects(t *testing.T) {
	t.Parallel()
	// A listener that drops every connection: each login is a transport error.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var attempts atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			attempts.Add(1)
			_ = conn.Close()
		}
	}()
	m, _, id := newLoginManager(t, "http://"+ln.Addr().String())

	hammerGetClient(t, m, id, time.Second)
	if got := attempts.Load(); got != 1 {
		t.Fatalf("connection attempts within the throttle = %d, want 1", got)
	}
	if f := m.LoginFailure(id); f == nil || f.Message != msgUnreachable {
		t.Errorf("LoginFailure = %v, want %q", f, msgUnreachable)
	}

	hammerGetClient(t, m, id, pastReconnect)
	if got := attempts.Load(); got < 2 {
		t.Errorf("connection attempts after the throttle = %d, want a reconnect", got)
	}
}

// TestDownloaderLoginFailuresOnTheWire: the Downloaders list row, the Test
// result and the path check each say why the downloader can't be logged in to,
// in the same words.
func TestDownloaderLoginFailuresOnTheWire(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		url     func(t *testing.T) string
		message string
	}{
		{"rejected", func(t *testing.T) string {
			qb := qbittest.New(t)
			qb.AnswerLogins(qbittest.LoginRejected)
			return qb.URL
		}, msgRejected},
		{"banned", func(t *testing.T) string {
			qb := qbittest.New(t)
			qb.AnswerLogins(qbittest.LoginBanned)
			return qb.URL
		}, msgBanned},
		{"unreachable", func(t *testing.T) string {
			srv := qbittest.New(t)
			srv.Close()
			return srv.URL
		}, msgUnreachable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			app := testapp.New(t, dbtest.New(t))
			url := c.url(t)
			dl := createQbit(t, app, "qbit", url)

			var rows []model.DownloaderWithStatus
			app.GET(t, "/api/v1/downloaders", &rows, http.StatusOK)
			if len(rows) != 1 || rows[0].Initialized || rows[0].ConnectionError != c.message {
				t.Errorf("list rows = %+v, want one uninitialized row with connectionError %q", rows, c.message)
			}

			var result downloader.TestResult
			app.POST(t, "/api/v1/downloaders/"+dl.ID.String()+"/test", nil, &result, http.StatusOK)
			if result.Success || result.Error != c.message {
				t.Errorf("test result = %+v, want error %q", result, c.message)
			}

			if check := pathChecks(t, app)[dl.ID]; check.Message != c.message {
				t.Errorf("saved path check message = %q, want %q", check.Message, c.message)
			}
			var draft model.PathCheck
			app.POST(t, "/api/v1/downloaders/path-check", map[string]any{"type": "qbittorrent", "url": url}, &draft, http.StatusOK)
			if draft.Message != c.message {
				t.Errorf("draft path check message = %q, want %q", draft.Message, c.message)
			}
		})
	}
}
