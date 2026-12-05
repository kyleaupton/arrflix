package qbittorrent

import (
	"context"
	"testing"

	"github.com/kyleaupton/arrflix/internal/downloader"
	"github.com/kyleaupton/arrflix/internal/test/qbittest"
)

// TestLoginFailureMessages: each way a qBittorrent login can fail reaches the
// operator as its own Test message, and carries its cause as a typed error.
func TestLoginFailureMessages(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		url     func(t *testing.T) string
		cause   downloader.LoginCause
		message string
	}{
		{
			name: "rejected credentials",
			url: func(t *testing.T) string {
				qb := qbittest.New(t)
				qb.AnswerLogins(qbittest.LoginRejected)
				return qb.URL
			},
			cause:   downloader.LoginRejected,
			message: "qBittorrent rejected the username or password.",
		},
		{
			name: "banned",
			url: func(t *testing.T) string {
				qb := qbittest.New(t)
				qb.AnswerLogins(qbittest.LoginBanned)
				return qb.URL
			},
			cause:   downloader.LoginBanned,
			message: "qBittorrent has blocked Arrflix after too many failed logins. Wait for the ban to expire or restart qBittorrent, then click Test.",
		},
		{
			name:    "unreachable",
			url:     deadURL,
			cause:   downloader.LoginUnreachable,
			message: "Couldn't reach qBittorrent. Check that it's running and the URL is correct.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			client := NewQBittorrentClient("dl", c.url(t), "admin", "wrong")
			result, err := client.Test(context.Background())
			if err != nil {
				t.Fatalf("Test: %v", err)
			}
			if result.Success {
				t.Fatal("Test succeeded, want a failed login")
			}
			if result.Error != c.message {
				t.Errorf("Test error = %q, want %q", result.Error, c.message)
			}
			le, ok := downloader.AsLoginError(result.Err)
			if !ok {
				t.Fatalf("Test Err = %v, want a *downloader.LoginError", result.Err)
			}
			if le.Cause != c.cause {
				t.Errorf("cause = %q, want %q", le.Cause, c.cause)
			}
			if !downloader.IsUnreachable(result.Err) {
				t.Error("a failed login must be unreachable-kind, so jobs stay retryable")
			}
		})
	}
}

// TestLoginAcceptsAnySessionCookieName: newer qBittorrent versions name the
// session cookie QBT_SID_<port>; a login that sets it succeeds, and later API
// calls send it back under that name.
func TestLoginAcceptsAnySessionCookieName(t *testing.T) {
	t.Parallel()
	qb := qbittest.New(t)
	qb.SessionCookie("QBT_SID_8480")
	client := NewQBittorrentClient("dl", qb.URL, "admin", "admin")

	result, err := client.Test(context.Background())
	if err != nil || !result.Success {
		t.Fatalf("Test = %+v, %v; want success", result, err)
	}
	// The fake answers 403 to any request without the live QBT_SID_8480
	// session, so a listing that succeeds sent the cookie.
	if _, err := client.List(context.Background()); err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := qb.Logins(); got != 1 {
		t.Errorf("logins = %d, want 1 (the session cookie was not reused)", got)
	}
}

// TestRefusedReloginStopsLoggingIn: a client whose session expires and whose
// re-login is refused makes no further logins on its own; each request fails
// with the refusal until Login is called.
func TestRefusedReloginStopsLoggingIn(t *testing.T) {
	t.Parallel()
	qb := qbittest.New(t)
	client := NewQBittorrentClient("dl", qb.URL, "admin", "admin")
	ctx := context.Background()
	if _, err := client.List(ctx); err != nil {
		t.Fatalf("List: %v", err)
	}

	qb.AnswerLogins(qbittest.LoginRejected)
	qb.ExpireSessions()
	for range 5 {
		_, err := client.List(ctx)
		le, ok := downloader.AsLoginError(err)
		if !ok || le.Cause != downloader.LoginRejected {
			t.Fatalf("List error = %v, want the rejected login", err)
		}
		if !downloader.IsUnreachable(err) {
			t.Fatalf("List error %v is not unreachable-kind", err)
		}
	}
	if got := qb.Logins(); got != 2 {
		t.Errorf("logins = %d, want 2 (the first, and one refused re-login)", got)
	}
	if client.LoginRefusal() == nil {
		t.Error("LoginRefusal = nil, want the rejection")
	}

	qb.AnswerLogins(qbittest.LoginOK)
	result, err := client.Test(ctx)
	if err != nil || !result.Success {
		t.Fatalf("Test = %+v, %v; want success once the credentials are accepted", result, err)
	}
	if client.LoginRefusal() != nil {
		t.Error("LoginRefusal after a successful Test, want nil")
	}
}
