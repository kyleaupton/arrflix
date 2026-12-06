package service

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestFormatParseAPIToken(t *testing.T) {
	t.Parallel()

	id := uuid.New()
	secret, _, err := newRefreshSecret()
	if err != nil {
		t.Fatal(err)
	}
	raw := formatAPIToken(id, secret)
	if want := APITokenPrefix + strings.ReplaceAll(id.String(), "-", "") + "_" + secret; raw != want {
		t.Fatalf("format = %q, want %q", raw, want)
	}
	gotID, gotSecret, ok := parseAPIToken(raw)
	if !ok || gotID != id || gotSecret != secret {
		t.Fatalf("parse(%q) = %s, %q, %v", raw, gotID, gotSecret, ok)
	}

	idHex := strings.ReplaceAll(id.String(), "-", "")
	for _, bad := range []string{
		"",
		APITokenPrefix,
		APITokenPrefix + "garbage",
		APITokenPrefix + idHex,
		APITokenPrefix + idHex + "_",
		APITokenPrefix + idHex + "-" + secret,
		APITokenPrefix + strings.ToUpper(idHex) + "_" + secret,
		APITokenPrefix + idHex + "_" + secret[:20],
		APITokenPrefix + idHex + "_" + secret + "==",
		APITokenPrefix + id.String() + "_" + secret,
		"arrflix_pot_" + idHex + "_" + secret,
	} {
		if _, _, ok := parseAPIToken(bad); ok {
			t.Errorf("parse(%q) accepted a malformed token", bad)
		}
	}
}

func TestAPITokenExpiry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	cases := map[APITokenExpiry]*time.Time{
		APITokenExpires30d:   ptrTime(now.AddDate(0, 0, 30)),
		APITokenExpires90d:   ptrTime(now.AddDate(0, 0, 90)),
		APITokenExpires1y:    ptrTime(now.AddDate(1, 0, 0)),
		APITokenExpiresNever: nil,
		"":                   nil,
	}
	for e, want := range cases {
		got, ok := e.at(now)
		if !ok || (got == nil) != (want == nil) || (got != nil && !got.Equal(*want)) {
			t.Errorf("%q.at = %v, %v; want %v", e, got, ok, want)
		}
	}
	if _, ok := APITokenExpiry("2w").at(now); ok {
		t.Error("an undeclared expiry was accepted")
	}
}

func ptrTime(t time.Time) *time.Time { return &t }
