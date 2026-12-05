package qbittorrent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kyleaupton/arrflix/internal/downloader"
)

// Client is a low-level HTTP client for the qBittorrent Web API.
// Each instance manages its own session cookie and handles transparent
// re-authentication when the session expires.
//
// Once qBittorrent refuses a login (rejected credentials or a ban), the client
// makes no further logins on its own: every request fails with that refusal
// until Login is called explicitly. Logging in again with the same credentials
// can't succeed, and qBittorrent bans the address after a few failures.
type Client struct {
	baseURL  string
	username string
	password string

	mu       sync.Mutex // protects the session fields below
	loggedIn bool
	cookie   string // "name=value" of the session cookie; empty when none was set
	session  uint64 // counts successful logins, so concurrent re-auths log in once
	refused  *downloader.LoginError

	http *http.Client // plain client, no cookie jar
}

// Operator-facing login failure messages.
const (
	msgLoginRejected    = "qBittorrent rejected the username or password."
	msgLoginBanned      = "qBittorrent has blocked Arrflix after too many failed logins. Wait for the ban to expire or restart qBittorrent, then click Test."
	msgLoginUnreachable = "Couldn't reach qBittorrent. Check that it's running and the URL is correct."
)

// NewClient creates a new qBittorrent API client.
func NewClient(baseURL, username, password string) *Client {
	return &Client{
		baseURL:  strings.TrimSuffix(baseURL, "/"),
		username: username,
		password: password,
		http:     &http.Client{Timeout: 30 * time.Second},
	}
}

// Login authenticates with qBittorrent and stores the session cookie. It
// always makes the attempt, even after an earlier refusal. A failure is a
// *downloader.LoginError.
func (c *Client) Login(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refused = nil
	return c.loginLocked(ctx)
}

// LoginRefusal returns the refusal that stopped automatic logins, if any.
func (c *Client) LoginRefusal() *downloader.LoginError {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refused
}

// loginLocked performs login while the caller already holds c.mu.
//
// qBittorrent answers a login with 200 and body "Ok." on success, 200 and
// "Fails." on bad credentials, and 403 once it has banned the client's address.
// The session cookie is "SID" on older versions and "QBT_SID_<port>" on newer
// ones, so whichever cookie a successful login sets is the session.
func (c *Client) loginLocked(ctx context.Context) error {
	c.loggedIn = false
	c.cookie = ""

	form := url.Values{
		"username": {c.username},
		"password": {c.password},
	}

	req, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/api/v2/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return unreachableLogin(fmt.Errorf("create login request: %w", err))
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.http.Do(req)
	if err != nil {
		return unreachableLogin(fmt.Errorf("login request: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return unreachableLogin(fmt.Errorf("read login response: %w", err))
	}

	if resp.StatusCode == http.StatusForbidden {
		c.refused = &downloader.LoginError{Cause: downloader.LoginBanned, Message: msgLoginBanned}
		return c.refused
	}
	if resp.StatusCode != http.StatusOK {
		return unreachableLogin(&APIError{StatusCode: resp.StatusCode, Body: "login failed"})
	}

	switch strings.TrimSpace(string(body)) {
	case "Ok.":
		if cookies := resp.Cookies(); len(cookies) > 0 {
			c.cookie = cookies[0].Name + "=" + cookies[0].Value
		}
		c.loggedIn = true
		c.session++
		return nil
	case "Fails.":
		c.refused = &downloader.LoginError{Cause: downloader.LoginRejected, Message: msgLoginRejected}
		return c.refused
	default:
		return unreachableLogin(fmt.Errorf("unexpected login response %q", truncate(string(body), 100)))
	}
}

func unreachableLogin(err error) *downloader.LoginError {
	return &downloader.LoginError{Cause: downloader.LoginUnreachable, Message: msgLoginUnreachable, Err: err}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// do executes an API request with automatic session management.
// It accepts body as []byte so the request can be safely retried on auth failure.
// Returns the raw response body bytes.
func (c *Client) do(ctx context.Context, method, path string, body []byte, contentType string) ([]byte, error) {
	cookie, session, err := c.ensureSession(ctx)
	if err != nil {
		return nil, err
	}

	respBody, err := c.doOnce(ctx, method, path, body, contentType, cookie)
	var authErr *AuthError
	if err == nil || !errors.As(err, &authErr) {
		return respBody, err
	}

	// The session expired: log in again and retry once.
	cookie, err = c.relogin(ctx, session)
	if err != nil {
		return nil, err
	}
	return c.doOnce(ctx, method, path, body, contentType, cookie)
}

// ensureSession returns the session cookie, logging in first when there is no
// session, along with the session's sequence number.
func (c *Client) ensureSession(ctx context.Context) (string, uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refused != nil {
		return "", 0, c.refused
	}
	if !c.loggedIn {
		if err := c.loginLocked(ctx); err != nil {
			return "", 0, err
		}
	}
	return c.cookie, c.session, nil
}

// relogin replaces the session numbered stale, unless a concurrent request
// already has, and returns the cookie to retry with.
func (c *Client) relogin(ctx context.Context, stale uint64) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refused != nil {
		return "", c.refused
	}
	if !c.loggedIn || c.session == stale {
		if err := c.loginLocked(ctx); err != nil {
			return "", err
		}
	}
	return c.cookie, nil
}

// doOnce executes a single HTTP request without retry logic.
// Returns the raw response body on success.
func (c *Client) doOnce(ctx context.Context, method, path string, body []byte, contentType string, cookie string) ([]byte, error) {
	reqURL := c.baseURL + path

	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, reqURL, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, downloader.MarkUnreachable(fmt.Errorf("request %s %s: %w", method, path, err))
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, downloader.MarkUnreachable(fmt.Errorf("read response: %w", err))
	}

	// Auth errors — signal the caller to re-auth
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &AuthError{StatusCode: resp.StatusCode, Body: string(respBody)}
	}

	// Other HTTP errors
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &APIError{StatusCode: resp.StatusCode, Body: string(respBody)}
	}

	return respBody, nil
}

// doJSON executes a request and JSON-decodes the response into result.
func (c *Client) doJSON(ctx context.Context, method, path string, body []byte, contentType string, result any) error {
	respBody, err := c.do(ctx, method, path, body, contentType)
	if err != nil {
		return err
	}
	if result != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, result); err != nil {
			return fmt.Errorf("decode response from %s: %w", path, err)
		}
	}
	return nil
}

// doRaw executes a request and returns the response as a trimmed string.
func (c *Client) doRaw(ctx context.Context, method, path string) (string, error) {
	respBody, err := c.do(ctx, method, path, nil, "")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(respBody)), nil
}

// doForm is a convenience wrapper for POST requests with form-encoded body.
func (c *Client) doForm(ctx context.Context, path string, form url.Values, result any) error {
	return c.doJSON(ctx, "POST", path, []byte(form.Encode()), "application/x-www-form-urlencoded", result)
}

// doGet is a convenience wrapper for GET requests with query parameters.
func (c *Client) doGet(ctx context.Context, path string, params url.Values, result any) error {
	if len(params) > 0 {
		path = path + "?" + params.Encode()
	}
	return c.doJSON(ctx, "GET", path, nil, "", result)
}

// doMultipart executes a multipart POST request (used for uploading .torrent files).
func (c *Client) doMultipart(ctx context.Context, path string, body []byte, contentType string) error {
	_, err := c.do(ctx, "POST", path, body, contentType)
	return err
}

// GetVersion returns the qBittorrent application version string.
func (c *Client) GetVersion(ctx context.Context) (string, error) {
	return c.doRaw(ctx, "GET", "/api/v2/app/version")
}

// GetWebAPIVersion returns the Web API version string.
func (c *Client) GetWebAPIVersion(ctx context.Context) (string, error) {
	return c.doRaw(ctx, "GET", "/api/v2/app/webapiVersion")
}

// GetDefaultSavePath returns the directory torrents are saved to when added
// without a save path.
func (c *Client) GetDefaultSavePath(ctx context.Context) (string, error) {
	return c.doRaw(ctx, "GET", "/api/v2/app/defaultSavePath")
}

// GetFreeSpace returns the free space qBittorrent reports on the disk holding
// its default save path. Only the full sync snapshot carries it.
func (c *Client) GetFreeSpace(ctx context.Context) (int64, error) {
	var data struct {
		ServerState struct {
			FreeSpaceOnDisk int64 `json:"free_space_on_disk"`
		} `json:"server_state"`
	}
	if err := c.doGet(ctx, "/api/v2/sync/maindata", url.Values{"rid": {"0"}}, &data); err != nil {
		return 0, err
	}
	return data.ServerState.FreeSpaceOnDisk, nil
}

// ListTorrents returns torrents matching the given options.
func (c *Client) ListTorrents(ctx context.Context, hashes ...string) ([]TorrentInfo, error) {
	params := url.Values{}
	if len(hashes) > 0 {
		params.Set("hashes", strings.Join(hashes, "|"))
	}

	var torrents []TorrentInfo
	if err := c.doGet(ctx, "/api/v2/torrents/info", params, &torrents); err != nil {
		return nil, err
	}
	return torrents, nil
}

// ListTorrentFiles returns the files within a torrent.
func (c *Client) ListTorrentFiles(ctx context.Context, hash string) ([]TorrentFile, error) {
	params := url.Values{"hash": {hash}}

	var files []TorrentFile
	if err := c.doGet(ctx, "/api/v2/torrents/files", params, &files); err != nil {
		return nil, err
	}
	return files, nil
}

// AddMagnet adds a magnet link to qBittorrent.
func (c *Client) AddMagnet(ctx context.Context, magnetURL string, opts map[string]string) error {
	form := url.Values{"urls": {magnetURL}}
	for k, v := range opts {
		form.Set(k, v)
	}
	return c.doForm(ctx, "/api/v2/torrents/add", form, nil)
}

// AddTorrentFile uploads a .torrent file to qBittorrent.
// body should be the raw bytes of a multipart form, contentType the matching content type.
func (c *Client) AddTorrentFile(ctx context.Context, body []byte, contentType string) error {
	return c.doMultipart(ctx, "/api/v2/torrents/add", body, contentType)
}

// Pause pauses torrents by hash.
func (c *Client) Pause(ctx context.Context, hashes []string) error {
	form := url.Values{"hashes": {strings.Join(hashes, "|")}}
	return c.doForm(ctx, "/api/v2/torrents/pause", form, nil)
}

// Resume resumes torrents by hash.
func (c *Client) Resume(ctx context.Context, hashes []string) error {
	form := url.Values{"hashes": {strings.Join(hashes, "|")}}
	return c.doForm(ctx, "/api/v2/torrents/resume", form, nil)
}

// Delete deletes torrents by hash, optionally removing data.
func (c *Client) Delete(ctx context.Context, hashes []string, deleteFiles bool) error {
	form := url.Values{
		"hashes":      {strings.Join(hashes, "|")},
		"deleteFiles": {fmt.Sprintf("%t", deleteFiles)},
	}
	return c.doForm(ctx, "/api/v2/torrents/delete", form, nil)
}

// AddTags adds tags to torrents.
func (c *Client) AddTags(ctx context.Context, hashes, tags []string) error {
	form := url.Values{
		"hashes": {strings.Join(hashes, "|")},
		"tags":   {strings.Join(tags, ",")},
	}
	return c.doForm(ctx, "/api/v2/torrents/addTags", form, nil)
}

// ListCategories returns the names of the categories qBittorrent knows.
func (c *Client) ListCategories(ctx context.Context) ([]string, error) {
	var categories map[string]json.RawMessage
	if err := c.doGet(ctx, "/api/v2/torrents/categories", nil, &categories); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(categories))
	for name := range categories {
		names = append(names, name)
	}
	return names, nil
}

// CreateCategory creates a category with qBittorrent's default save path.
// qBittorrent answers 409 when the category already exists.
func (c *Client) CreateCategory(ctx context.Context, name string) error {
	form := url.Values{"category": {name}, "savePath": {""}}
	return c.doForm(ctx, "/api/v2/torrents/createCategory", form, nil)
}

// BaseURL returns the base URL of the qBittorrent instance.
func (c *Client) BaseURL() string {
	return c.baseURL
}
