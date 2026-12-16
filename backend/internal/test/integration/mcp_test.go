//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
)

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// mcpToken creates an API token for userID, as Arrflix's own UI would.
func mcpToken(t *testing.T, app *testapp.App, userID uuid.UUID, preset model.APITokenPreset) model.APITokenCreated {
	t.Helper()
	ctx := principal.With(t.Context(), principal.Session(userID, uuid.New(), "test"))
	tok, err := app.Services.APITokens.Create(ctx, userID, "agent "+string(preset), preset, service.APITokenExpiresNever)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	return tok
}

func adminID(t *testing.T, app *testapp.App) uuid.UUID {
	t.Helper()
	u, err := app.Repo.GetUserByLogin(t.Context(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func mcpConnect(t *testing.T, app *testapp.App, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "1.0"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:             app.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: bearerTransport{token}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

const listToolsCall = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

// postMCP sends one raw JSON-RPC call, with host as the Host header when set.
func postMCP(t *testing.T, app *testapp.App, token, host, body string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, app.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if host != "" {
		req.Host = host
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp, string(raw)
}

func TestReqMCP001_OnlyAnAPITokenIsAccepted(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	good := mcpToken(t, app, adminID(t, app), model.APITokenPresetReadOnly)

	for name, token := range map[string]string{
		"no credential":   "",
		"browser session": app.Token,
		"garbage":         "not-a-token",
		"wrong secret":    good.Token[:len(good.Token)-4] + "AAAA",
	} {
		resp, body := postMCP(t, app, token, "", listToolsCall)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401; body %s", name, resp.StatusCode, body)
		}
		if !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("%s: no WWW-Authenticate header", name)
		}
	}

	// nginx sends the public Host over loopback.
	if resp, body := postMCP(t, app, good.Token, "arrflix.example", listToolsCall); resp.StatusCode != http.StatusOK {
		t.Errorf("a valid token behind a proxy: status %d; body %s", resp.StatusCode, body)
	}
}

func TestReqMCP001_ARevokedTokenStopsWorkingMidConversation(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	admin := adminID(t, app)
	tok := mcpToken(t, app, admin, model.APITokenPresetReadOnly)
	session := mcpConnect(t, app, tok.Token)
	if _, err := session.ListTools(t.Context(), nil); err != nil {
		t.Fatal(err)
	}

	ctx := principal.With(t.Context(), principal.Session(admin, uuid.New(), "test"))
	if err := app.Services.APITokens.Revoke(ctx, admin, tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := session.ListTools(t.Context(), nil); err == nil {
		t.Error("a revoked token can still list tools")
	}
}

func TestReqMCP002_ToolsFollowTheTokensPermissions(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	requester, _ := app.UserToken(t, t.Context(), "requester", "requester")

	admin := mcpConnect(t, app, mcpToken(t, app, adminID(t, app), model.APITokenPresetReadOnly).Token)
	list, err := admin.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) == 0 {
		t.Fatal("an admin's read-only token sees no tools")
	}
	if list.CacheScope != "private" {
		t.Errorf("cache scope = %q, but the list differs per token", list.CacheScope)
	}

	limited := mcpConnect(t, app, mcpToken(t, app, requester.ID, model.APITokenPresetFull).Token)
	list, err = limited.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if tool.Name == "get_configuration" {
			t.Error("a requester's token is offered get_configuration")
		}
	}
	res, err := limited.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_configuration"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(toolText(t, res), "admin.settings.read") {
		t.Errorf("want a refusal naming the missing permission, got %s", toolText(t, res))
	}
}

func toolText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestReqMCP003_ConfigurationIsCompleteAndHoldsNoSecret(t *testing.T) {
	t.Parallel()
	app := testapp.New(t, dbtest.New(t))
	const downloaderSecret, emailSecret, tmdbSecret = "planted-downloader-pw", "planted-email-pw", "planted-tmdb-key"

	var dl, lib, rule struct {
		ID string `json:"id"`
	}
	app.POST(t, "/api/v1/downloaders", map[string]any{
		"name": "qbit", "type": "qbittorrent", "protocol": "torrent", "url": "http://qbit:8080",
		"username": "admin", "password": downloaderSecret, "enabled": true, "default": true,
	}, &dl, http.StatusCreated)
	app.POST(t, "/api/v1/libraries", map[string]any{
		"name": "Movies", "type": "movie", "rootPath": t.TempDir(), "enabled": true, "default": true,
	}, &lib, http.StatusCreated)
	app.PUT(t, "/api/v1/settings/email", map[string]any{
		"provider": "smtp", "fromAddress": "a@example.test", "host": "smtp.example.test", "port": 587,
		"security": "starttls", "auth": true, "username": "mailer", "password": emailSecret, "skipTlsVerify": false, "enabled": true,
	}, nil, http.StatusOK)
	app.POST(t, "/api/v1/routing/rules", map[string]any{
		"name": "4K", "enabled": true, "continue": false, "downloaderId": dl.ID, "libraryId": lib.ID,
		"conditions": map[string]any{
			"op":    "==",
			"left":  map[string]any{"kind": "field", "path": "quality.resolution"},
			"right": map[string]any{"kind": "literal", "literal": map[string]any{"type": "enum", "str": "2160p"}},
		},
	}, &rule, http.StatusCreated)
	ctx := principal.With(t.Context(), principal.System("test"))
	if err := app.Services.Settings.Set(ctx, "tmdb.api_key", tmdbSecret); err != nil {
		t.Fatal(err)
	}
	if err := app.Services.QualityProfiles.SeedDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.Services.NameTemplates.SeedDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	vapid, err := app.Services.VAPID.EnsureConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}

	session := mcpConnect(t, app, mcpToken(t, app, adminID(t, app), model.APITokenPresetReadOnly).Token)
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_configuration"})
	if err != nil {
		t.Fatal(err)
	}
	text := toolText(t, res)
	if res.IsError {
		t.Fatalf("get_configuration failed: %s", text)
	}
	for _, secret := range []string{downloaderSecret, emailSecret, tmdbSecret, vapid.PrivateKey} {
		if strings.Contains(text, secret) {
			t.Errorf("the configuration contains the secret %q", secret)
		}
	}

	config, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("structured content is %T", res.StructuredContent)
	}
	for _, section := range []string{
		"quality_profiles", "custom_formats", "tier_bindings", "size_defaults", "routing_rules", "name_templates",
		"condition_fields", "downloaders", "libraries", "settings",
	} {
		if list, _ := config[section].([]any); len(list) == 0 {
			t.Errorf("section %s is empty", section)
		}
	}
	if email, _ := config["email_provider"].(map[string]any); email["hasPassword"] != true {
		t.Errorf("email_provider = %v", config["email_provider"])
	}
	got := config["routing_rules"].([]any)[0].(map[string]any)
	if d, _ := got["downloader"].(map[string]any); d["id"] != dl.ID || d["name"] != "qbit" {
		t.Errorf("the rule's downloader = %v, want its id and name", got["downloader"])
	}

	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "get_configuration", Arguments: map[string]any{"sections": []string{"libraries"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if config, _ := res.StructuredContent.(map[string]any); len(config) != 1 || config["libraries"] == nil {
		t.Errorf("asked for libraries only, got %s", toolText(t, res))
	}
}
