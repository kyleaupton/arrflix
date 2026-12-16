package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"golift.io/starr"
	"golift.io/starr/prowlarr"

	"github.com/kyleaupton/arrflix/internal/logger"
)

const (
	fakeCookie   = "uid=1; pass=cookie-secret"
	fakePassword = "hunter2"
	fakeAPIKey   = "apikey-secret"
)

// fakeProwlarr serves one stored Cardigann indexer (ID 1) and records what
// Arrflix forwards on save and test.
type fakeProwlarr struct {
	mu     sync.Mutex
	stored prowlarr.IndexerOutput
	saved  *prowlarr.IndexerInput
	tested *prowlarr.IndexerInput
}

func newFakeProwlarr(t *testing.T) (*fakeProwlarr, *IndexerService) {
	t.Helper()
	return newFakeProwlarrWith(t, prowlarr.IndexerOutput{
		ID:             1,
		Name:           "Private Tracker",
		Implementation: cardigannImplementation,
		ConfigContract: "CardigannSettings",
		Enable:         true,
		Fields: []*starr.FieldOutput{
			{Name: "definitionFile", Type: "textbox", Value: "privatetracker"},
			{Name: "username", Type: "textbox", Value: "alice"},
			{Name: "password", Type: "password", Value: fakePassword},
			{Name: "cookie", Type: "textbox", Value: fakeCookie},
			{Name: "apikey", Type: "textbox", Value: fakeAPIKey},
			{Name: "2facode", Type: "textbox", Value: ""},
			{Name: "freeleech", Type: "checkbox", Value: true},
			{Name: "baseSettings.queryLimit", Type: "number", Value: float64(10)},
		},
	})
}

// newFakeProwlarrWith serves stored, which must have ID 1.
func newFakeProwlarrWith(t *testing.T, stored prowlarr.IndexerOutput) (*fakeProwlarr, *IndexerService) {
	t.Helper()
	f := &fakeProwlarr{stored: stored}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, NewIndexerService(nil, logger.New(false), srv.URL, "test-key")
}

func (f *fakeProwlarr) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/indexer"):
		writeJSON(w, []*prowlarr.IndexerOutput{f.storedCopy()})
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/indexer/1"):
		writeJSON(w, f.storedCopy())
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/indexer/test"):
		var in prowlarr.IndexerInput
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.tested = &in
		writeJSON(w, map[string]any{})
	case r.Method == http.MethodPut && strings.HasSuffix(path, "/indexer/1"):
		var in prowlarr.IndexerInput
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.saved = &in
		f.stored.Enable = in.Enable
		for _, fi := range in.Fields {
			for _, fo := range f.stored.Fields {
				if fo.Name == fi.Name {
					fo.Value = fi.Value
				}
			}
		}
		writeJSON(w, f.storedCopy())
	default:
		http.NotFound(w, r)
	}
}

// storedCopy deep-copies the stored indexer so masking a response can't
// reach the store.
func (f *fakeProwlarr) storedCopy() *prowlarr.IndexerOutput {
	b, _ := json.Marshal(f.stored)
	var out prowlarr.IndexerOutput
	_ = json.Unmarshal(b, &out)
	return &out
}

func (f *fakeProwlarr) storedValue(name string) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, fo := range f.stored.Fields {
		if fo.Name == name {
			return fo.Value
		}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func outputValue(ix *prowlarr.IndexerOutput, name string) any {
	for _, f := range ix.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return nil
}

func inputValue(in *prowlarr.IndexerInput, name string) any {
	for _, f := range in.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return nil
}

// assertMasked checks a response shows the mask for every secret and the
// clear value for everything else.
func assertMasked(t *testing.T, ix *prowlarr.IndexerOutput) {
	t.Helper()
	for _, name := range []string{"password", "cookie", "apikey"} {
		if got := outputValue(ix, name); got != indexerSecretMask {
			t.Errorf("%s = %v, want the mask", name, got)
		}
	}
	for name, want := range map[string]any{
		"username": "alice", "definitionFile": "privatetracker", "2facode": "",
		"freeleech": true, "baseSettings.queryLimit": float64(10),
	} {
		if got := outputValue(ix, name); got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
}

// editInput is what the edit form sends back after a read: every field as
// read, with one non-secret change.
func editInput(read *prowlarr.IndexerOutput) *prowlarr.IndexerInput {
	in := &prowlarr.IndexerInput{
		ID: read.ID, Name: read.Name, Enable: read.Enable,
		Implementation: read.Implementation, ConfigContract: read.ConfigContract,
	}
	for _, f := range read.Fields {
		v := f.Value
		if f.Name == "username" {
			v = "bob"
		}
		in.Fields = append(in.Fields, &starr.FieldInput{Name: f.Name, Value: v})
	}
	return in
}

func TestIndexerService_ListMasksCardigannSecrets(t *testing.T) {
	t.Parallel()
	_, svc := newFakeProwlarr(t)
	out, err := svc.ListConfiguredIndexers(t.Context())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("list = %d indexers, want 1", len(out))
	}
	assertMasked(t, out[0])
}

func TestIndexerService_GetMasksCardigannSecrets(t *testing.T) {
	t.Parallel()
	_, svc := newFakeProwlarr(t)
	out, err := svc.GetIndexer(t.Context(), 1)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	assertMasked(t, out)
}

func TestIndexerService_BuiltinBaseURLStaysVisible(t *testing.T) {
	t.Parallel()
	ix := &prowlarr.IndexerOutput{Implementation: "Newznab", Fields: []*starr.FieldOutput{
		{Name: "baseUrl", Type: "textbox", Value: "https://example.test"},
		{Name: "apiKey", Type: "textbox", Value: indexerSecretMask},
		{Name: "additionalParameters", Type: "textbox", Value: "&key=secret"},
		{Name: "passkey", Type: "textbox", Value: ""},
	}}
	maskIndexerSecrets(ix)
	for name, want := range map[string]any{
		"baseUrl": "https://example.test", "apiKey": indexerSecretMask,
		"additionalParameters": indexerSecretMask, "passkey": "",
	} {
		if got := outputValue(ix, name); got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
}

// builtinSecretCase is a built-in indexer with one setting Prowlarr returns
// in clear.
type builtinSecretCase struct {
	name           string
	implementation string
	secretField    string
	secret         string
	visibleField   string
	visible        string
}

var builtinSecretCases = []builtinSecretCase{
	{"MyAnonamouse mamId", "MyAnonamouse", "mamId", "mam-session-secret", "baseUrl", "https://www.myanonamouse.net/"},
	{"SceneHD passkey", "SceneHD", "passkey", "passkey-secret", "baseUrl", "https://scenehd.org/"},
	{"SpeedApp apiKey", "SpeedApp", "apiKey", "speedapp-secret", "email", "alice@example.test"},
	{"Libble twoFactorAuthCode", "Libble", "twoFactorAuthCode", "123456", "username", "alice"},
	{"Torznab additionalParameters", "Torznab", "additionalParameters", "&apikey=secret", "baseUrl", "https://torznab.example.test"},
	{"Torrent RSS cookie", torrentRSSImplementation, "cookie", "uid=1; pass=x", "defaultReleaseSize", "2"},
	{"Torrent RSS feed URL", torrentRSSImplementation, "baseUrl", "https://tracker.example.test/rss?passkey=abc", "defaultReleaseSize", "2"},
}

func (c builtinSecretCase) stored() prowlarr.IndexerOutput {
	return prowlarr.IndexerOutput{
		ID: 1, Name: c.implementation, Implementation: c.implementation,
		ConfigContract: c.implementation + "Settings", Enable: true,
		Fields: []*starr.FieldOutput{
			{Name: c.secretField, Type: "textbox", Value: c.secret},
			{Name: c.visibleField, Type: "textbox", Value: c.visible},
			{Name: "username", Type: "textbox", Value: "alice"},
		},
	}
}

func TestIndexerService_BuiltinSecretsMaskedOnRead(t *testing.T) {
	t.Parallel()
	for _, c := range builtinSecretCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, svc := newFakeProwlarrWith(t, c.stored())
			read, err := svc.GetIndexer(t.Context(), 1)
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			list, err := svc.ListConfiguredIndexers(t.Context())
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			for _, ix := range []*prowlarr.IndexerOutput{read, list[0]} {
				if got := outputValue(ix, c.secretField); got != indexerSecretMask {
					t.Errorf("%s = %v, want the mask", c.secretField, got)
				}
				if got := outputValue(ix, c.visibleField); got != c.visible {
					t.Errorf("%s = %v, want %v", c.visibleField, got, c.visible)
				}
			}
		})
	}
}

func TestIndexerService_BuiltinSaveWithMaskKeepsStoredSecret(t *testing.T) {
	t.Parallel()
	for _, c := range builtinSecretCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			fake, svc := newFakeProwlarrWith(t, c.stored())
			read, err := svc.GetIndexer(t.Context(), 1)
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			out, err := svc.SaveIndexerConfig(t.Context(), editInput(read))
			if err != nil {
				t.Fatalf("save: %v", err)
			}
			if got := fake.storedValue(c.secretField); got != c.secret {
				t.Errorf("stored %s after a masked save = %v, want it unchanged", c.secretField, got)
			}
			if got := fake.storedValue("username"); got != "bob" {
				t.Errorf("stored username = %v, want the edit applied", got)
			}
			if got := outputValue(out, c.secretField); got != indexerSecretMask {
				t.Errorf("save response %s = %v, want the mask", c.secretField, got)
			}
		})
	}
}

func TestIndexerService_SaveWithMaskKeepsStoredSecrets(t *testing.T) {
	t.Parallel()
	fake, svc := newFakeProwlarr(t)
	read, err := svc.GetIndexer(t.Context(), 1)
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	out, err := svc.SaveIndexerConfig(t.Context(), editInput(read))
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	for name, want := range map[string]any{"password": fakePassword, "cookie": fakeCookie, "apikey": fakeAPIKey} {
		if got := inputValue(fake.saved, name); got != want {
			t.Errorf("forwarded %s = %v, want the stored value", name, got)
		}
		if got := fake.storedValue(name); got != want {
			t.Errorf("stored %s after save = %v, want %v", name, got, want)
		}
	}
	if got := fake.storedValue("username"); got != "bob" {
		t.Errorf("stored username = %v, want the edit applied", got)
	}
	if got := outputValue(out, "cookie"); got != indexerSecretMask {
		t.Errorf("save response cookie = %v, want the mask", got)
	}
}

func TestIndexerService_SaveWithNewSecretReplacesIt(t *testing.T) {
	t.Parallel()
	fake, svc := newFakeProwlarr(t)
	read, err := svc.GetIndexer(t.Context(), 1)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	in := editInput(read)
	for _, f := range in.Fields {
		if f.Name == "cookie" {
			f.Value = "uid=2; pass=new"
		}
	}
	if _, err := svc.SaveIndexerConfig(t.Context(), in); err != nil {
		t.Fatalf("save: %v", err)
	}
	if got := fake.storedValue("cookie"); got != "uid=2; pass=new" {
		t.Errorf("stored cookie = %v, want the new value", got)
	}
	if got := fake.storedValue("password"); got != fakePassword {
		t.Errorf("stored password = %v, want it unchanged", got)
	}
}

func TestIndexerService_TestUnsavedWithMaskUsesStoredSecrets(t *testing.T) {
	t.Parallel()
	fake, svc := newFakeProwlarr(t)
	read, err := svc.GetIndexer(t.Context(), 1)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	res, err := svc.TestIndexer(t.Context(), editInput(read))
	if err != nil {
		t.Fatalf("test: %v", err)
	}
	if !res.Success {
		t.Fatalf("test result = %+v, want success", res)
	}
	for name, want := range map[string]any{"password": fakePassword, "cookie": fakeCookie, "apikey": fakeAPIKey} {
		if got := inputValue(fake.tested, name); got != want {
			t.Errorf("tested %s = %v, want the stored value", name, got)
		}
	}
}

func TestIndexerService_TestSavedUsesStoredSecrets(t *testing.T) {
	t.Parallel()
	fake, svc := newFakeProwlarr(t)
	if _, err := svc.TestIndexerByID(t.Context(), 1); err != nil {
		t.Fatalf("test: %v", err)
	}
	if got := inputValue(fake.tested, "cookie"); got != fakeCookie {
		t.Errorf("tested cookie = %v, want the stored value", got)
	}
}

func TestIndexerService_ToggleKeepsSecrets(t *testing.T) {
	t.Parallel()
	fake, svc := newFakeProwlarr(t)
	out, err := svc.ToggleIndexer(t.Context(), 1)
	if err != nil {
		t.Fatalf("toggle: %v", err)
	}
	if out.Enable {
		t.Errorf("toggled indexer enabled = true, want false")
	}
	for name, want := range map[string]any{"password": fakePassword, "cookie": fakeCookie, "apikey": fakeAPIKey} {
		if got := fake.storedValue(name); got != want {
			t.Errorf("stored %s after toggle = %v, want %v", name, got, want)
		}
	}
	if got := outputValue(out, "password"); got != indexerSecretMask {
		t.Errorf("toggle response password = %v, want the mask", got)
	}
}
