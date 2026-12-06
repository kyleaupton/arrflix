package configmanifest

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustEntity(t *testing.T, kind Kind) Entity {
	t.Helper()
	e, ok := Lookup(kind)
	if !ok {
		t.Fatalf("no entity declared for %q", kind)
	}
	return e
}

func marker(t *testing.T, s Snapshot, field string) SecretMarker {
	t.Helper()
	m, ok := s[field].(SecretMarker)
	if !ok {
		t.Fatalf("field %q = %#v, want a SecretMarker", field, s[field])
	}
	return m
}

// assertAbsent fails if any of the secret values appear anywhere in the
// redacted output, as it would be serialized.
func assertAbsent(t *testing.T, secrets []string, snaps ...Snapshot) {
	t.Helper()
	for _, s := range snaps {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("marshal redacted snapshot: %v", err)
		}
		for _, secret := range secrets {
			if strings.Contains(string(b), secret) {
				t.Errorf("secret %q appears in redacted output %s", secret, b)
			}
		}
	}
}

func TestRedact_UnchangedSecretReadsSetAndUnchanged(t *testing.T) {
	t.Parallel()
	e := mustEntity(t, KindDownloader)
	before := Snapshot{"name": "qbit", "password": "hunter2"}
	after := Snapshot{"name": "qbit-renamed", "password": "hunter2"}

	b, a := e.Redact("d1", before, after)

	for _, s := range []Snapshot{b, a} {
		if got := marker(t, s, "password"); got != (SecretMarker{Set: true, Changed: false}) {
			t.Errorf("password marker = %+v, want set and unchanged", got)
		}
	}
	if a["name"] != "qbit-renamed" {
		t.Errorf("non-secret field name = %v, want it passed through", a["name"])
	}
	assertAbsent(t, []string{"hunter2"}, b, a)
}

func TestRedact_ChangedDownloaderPasswordReadsChangedWithNeitherValue(t *testing.T) {
	t.Parallel()
	e := mustEntity(t, KindDownloader)
	before := Snapshot{"name": "qbit", "password": "old-secret-value"}
	after := Snapshot{"name": "qbit", "password": "new-secret-value"}

	b, a := e.Redact("d1", before, after)

	for _, s := range []Snapshot{b, a} {
		if got := marker(t, s, "password"); got != (SecretMarker{Set: true, Changed: true}) {
			t.Errorf("password marker = %+v, want set and changed", got)
		}
	}
	assertAbsent(t, []string{"old-secret-value", "new-secret-value"}, b, a)
	if before["password"] != "old-secret-value" || after["password"] != "new-secret-value" {
		t.Error("Redact modified its input snapshots")
	}
}

func TestRedact_SecretSetOnCreateReadsSet(t *testing.T) {
	t.Parallel()
	e := mustEntity(t, KindEmailProvider)

	b, a := e.Redact("e1", nil, Snapshot{"host": "smtp.example", "password": "mail-secret"})

	if b != nil {
		t.Errorf("before = %v, want nil for a create", b)
	}
	if got := marker(t, a, "password"); !got.Set || !got.Changed {
		t.Errorf("password marker = %+v, want set and changed", got)
	}
	assertAbsent(t, []string{"mail-secret"}, a)
}

func TestRedact_SecretClearedReadsNotSet(t *testing.T) {
	t.Parallel()
	e := mustEntity(t, KindDownloader)

	b, a := e.Redact("d1", Snapshot{"password": "gone-secret"}, Snapshot{"password": nil})

	if got := marker(t, b, "password"); got != (SecretMarker{Set: true, Changed: true}) {
		t.Errorf("before marker = %+v, want set and changed", got)
	}
	if got := marker(t, a, "password"); got != (SecretMarker{Set: false, Changed: true}) {
		t.Errorf("after marker = %+v, want not set and changed", got)
	}
	assertAbsent(t, []string{"gone-secret"}, b, a)
}

func TestRedact_VAPIDPrivateKeyOnDelete(t *testing.T) {
	t.Parallel()
	e := mustEntity(t, KindVAPIDConfig)

	b, a := e.Redact("v1", Snapshot{"publicKey": "pub", "privateKey": "priv-key-material"}, nil)

	if a != nil {
		t.Errorf("after = %v, want nil for a delete", a)
	}
	if got := marker(t, b, "privateKey"); !got.Set {
		t.Errorf("privateKey marker = %+v, want set", got)
	}
	if b["publicKey"] != "pub" {
		t.Errorf("publicKey = %v, want it passed through", b["publicKey"])
	}
	assertAbsent(t, []string{"priv-key-material"}, b)
}

func TestRedact_SensitiveSettingRedactedAndOtherNot(t *testing.T) {
	t.Parallel()
	e := mustEntity(t, KindSetting)

	if !Registry["tmdb.api_key"].Sensitive {
		t.Fatal("tmdb.api_key is expected to be marked Sensitive")
	}
	b, a := e.Redact("tmdb.api_key",
		Snapshot{"key": "tmdb.api_key", "value": "tmdb-old"},
		Snapshot{"key": "tmdb.api_key", "value": "tmdb-new"})
	if got := marker(t, a, "value"); got != (SecretMarker{Set: true, Changed: true}) {
		t.Errorf("tmdb.api_key marker = %+v, want set and changed", got)
	}
	assertAbsent(t, []string{"tmdb-old", "tmdb-new"}, b, a)

	if Registry["site.title"].Sensitive {
		t.Fatal("site.title is expected to be non-sensitive")
	}
	b, a = e.Redact("site.title",
		Snapshot{"key": "site.title", "value": "Arrflix"},
		Snapshot{"key": "site.title", "value": "Home Cinema"})
	if b["value"] != "Arrflix" || a["value"] != "Home Cinema" {
		t.Errorf("site.title values = %v → %v, want them passed through", b["value"], a["value"])
	}
}

func TestRedact_UndeclaredSettingKeyIsRedacted(t *testing.T) {
	t.Parallel()
	e := mustEntity(t, KindSetting)

	_, a := e.Redact("no.such.key", nil, Snapshot{"value": "unknown-value"})

	if got := marker(t, a, "value"); !got.Set {
		t.Errorf("value marker = %+v, want set", got)
	}
	assertAbsent(t, []string{"unknown-value"}, a)
}

func TestRedact_EntityWithoutSecretsPassesThrough(t *testing.T) {
	t.Parallel()
	e := mustEntity(t, KindLibrary)
	after := Snapshot{"name": "Movies", "rootPath": "/data/movies"}

	_, a := e.Redact("l1", nil, after)

	if len(a) != len(after) || a["rootPath"] != "/data/movies" {
		t.Errorf("redacted = %v, want %v unchanged", a, after)
	}
}
