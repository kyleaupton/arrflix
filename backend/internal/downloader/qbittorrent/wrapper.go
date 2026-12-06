package qbittorrent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/kyleaupton/arrflix/internal/downloader"
)

// qBittorrentClient implements downloader.Client using our custom HTTP client.
// Each instance is scoped to a single qBittorrent server.
type qBittorrentClient struct {
	instanceID downloader.InstanceID
	client     *Client

	// confirmAttempts and confirmDelay pace the check that an uploaded
	// .torrent appeared in qBittorrent.
	confirmAttempts int
	confirmDelay    time.Duration
}

// NewQBittorrentClient creates a new qBittorrent client wrapper.
func NewQBittorrentClient(instanceID downloader.InstanceID, baseURL, username, password string) *qBittorrentClient {
	return &qBittorrentClient{
		instanceID: instanceID,
		client:     NewClient(baseURL, username, password),

		confirmAttempts: 10,
		confirmDelay:    500 * time.Millisecond,
	}
}

func (c *qBittorrentClient) Type() downloader.Type             { return downloader.TypeQbittorrent }
func (c *qBittorrentClient) InstanceID() downloader.InstanceID { return c.instanceID }

// LoginRefusal returns the refusal that stopped the client's automatic logins.
func (c *qBittorrentClient) LoginRefusal() *downloader.LoginError { return c.client.LoginRefusal() }

// Test tests the connection to qBittorrent.
func (c *qBittorrentClient) Test(ctx context.Context) (downloader.TestResult, error) {
	result := downloader.TestResult{}

	if err := c.client.Login(ctx); err != nil {
		result.Success = false
		result.Error = "Connection test failed: " + err.Error()
		if le, ok := downloader.AsLoginError(err); ok {
			result.Error = le.Message
		}
		result.Err = err
		return result, nil
	}

	version, err := c.client.GetVersion(ctx)
	if err != nil {
		result.Success = false
		result.Error = "Connected but unable to retrieve version information: " + err.Error()
		return result, nil
	}

	webAPIVersion, _ := c.client.GetWebAPIVersion(ctx)

	result.Success = true
	result.Message = "Connection test successful"
	result.Version = version
	result.WebAPIVersion = webAPIVersion
	return result, nil
}

// DefaultSavePath returns qBittorrent's default save path.
func (c *qBittorrentClient) DefaultSavePath(ctx context.Context) (string, error) {
	p, err := c.client.GetDefaultSavePath(ctx)
	if err != nil {
		return "", fmt.Errorf("get default save path: %w", err)
	}
	return p, nil
}

// FreeSpace returns the free space on the disk of qBittorrent's default save
// path.
func (c *qBittorrentClient) FreeSpace(ctx context.Context) (int64, error) {
	n, err := c.client.GetFreeSpace(ctx)
	if err != nil {
		return 0, fmt.Errorf("get free space: %w", err)
	}
	return n, nil
}

// Add adds a download (magnet URL or torrent file URL).
func (c *qBittorrentClient) Add(ctx context.Context, req downloader.AddRequest) (downloader.AddResult, error) {
	var result downloader.AddResult

	torrentURL := req.MagnetURL
	if torrentURL == "" {
		return result, fmt.Errorf("magnet URL or torrent file URL is required")
	}

	isMagnet := strings.HasPrefix(torrentURL, "magnet:")

	// Build common download options
	opts := map[string]string{}
	if req.SavePath != "" {
		opts["savepath"] = req.SavePath
	}
	if req.Category != "" {
		if err := c.ensureCategory(ctx, req.Category); err != nil {
			return result, err
		}
		opts["category"] = req.Category
	}
	if req.Paused {
		opts["paused"] = "true"
	}

	if isMagnet {
		return c.addMagnet(ctx, torrentURL, opts, req.Tags)
	}
	return c.addTorrentFile(ctx, torrentURL, opts, req.Tags)
}

func (c *qBittorrentClient) addMagnet(ctx context.Context, magnetURL string, opts map[string]string, tags []string) (downloader.AddResult, error) {
	var result downloader.AddResult

	// The hash is the job's only handle on the torrent, so a magnet without one
	// is refused before qBittorrent holds a torrent Arrflix can't track.
	hash, err := extractHashFromMagnet(magnetURL)
	if err != nil {
		return result, fmt.Errorf("extract hash from magnet URL: %w", err)
	}

	if err := c.client.AddMagnet(ctx, magnetURL, opts); err != nil {
		return result, fmt.Errorf("add magnet: %w", err)
	}

	result.ExternalID = hash
	result.Name = extractNameFromMagnet(magnetURL)

	if len(tags) > 0 {
		// Best-effort, don't fail the add if tagging fails
		_ = c.client.AddTags(ctx, []string{hash}, tags)
	}

	return result, nil
}

func (c *qBittorrentClient) addTorrentFile(ctx context.Context, torrentURL string, opts map[string]string, tags []string) (downloader.AddResult, error) {
	var result downloader.AddResult

	// Fetch the .torrent file from the URL (e.g. Prowlarr proxy)
	torrentBytes, torrentFilename, magnetURL, err := c.fetchTorrentFile(ctx, torrentURL)
	if err != nil {
		return result, fmt.Errorf("fetch torrent file: %w", err)
	}
	if magnetURL != "" {
		return c.addMagnet(ctx, magnetURL, opts, tags)
	}

	hash, err := downloader.TorrentInfoHash(torrentBytes)
	if err != nil {
		return result, err
	}

	body, contentType, err := buildTorrentUploadForm(torrentBytes, torrentFilename, opts)
	if err != nil {
		return result, fmt.Errorf("build upload form: %w", err)
	}

	if err := c.client.AddTorrentFile(ctx, body, contentType); err != nil {
		return result, fmt.Errorf("upload torrent: %w", err)
	}

	added, err := c.confirmAdded(ctx, hash)
	if err != nil {
		return result, err
	}

	result.ExternalID = hash
	result.Name = added.Name

	if len(tags) > 0 {
		_ = c.client.AddTags(ctx, []string{hash}, tags)
	}

	return result, nil
}

// confirmAdded waits for the torrent with the given info hash to show up in
// qBittorrent after an upload. qBittorrent may register an upload a moment
// after answering it, and older versions answer a rejected file with 200
// "Fails.", so a torrent that never appears is reported as an
// AddNotConfirmedError.
func (c *qBittorrentClient) confirmAdded(ctx context.Context, hash string) (TorrentInfo, error) {
	var lastErr error
	for attempt := 0; attempt < c.confirmAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return TorrentInfo{}, ctx.Err()
			case <-time.After(c.confirmDelay):
			}
		}
		torrents, err := c.client.ListTorrents(ctx, hash)
		if err != nil {
			lastErr = err
			continue
		}
		lastErr = nil
		for _, t := range torrents {
			if strings.EqualFold(t.Hash, hash) {
				return t, nil
			}
		}
	}
	// A downloader that went unreachable mid-confirm is an outage, not a
	// verdict on the torrent.
	if lastErr != nil && downloader.IsUnreachable(lastErr) {
		return TorrentInfo{}, fmt.Errorf("confirm added torrent %s: %w", hash, lastErr)
	}
	return TorrentInfo{}, &AddNotConfirmedError{Hash: hash}
}

// Get gets a torrent by external ID (hash).
func (c *qBittorrentClient) Get(ctx context.Context, externalID string) (downloader.Item, error) {
	var item downloader.Item

	torrents, err := c.client.ListTorrents(ctx, externalID)
	if err != nil {
		return item, fmt.Errorf("downloader get: %w", err)
	}

	if len(torrents) == 0 {
		return item, fmt.Errorf("torrent not found: %s", externalID)
	}

	return torrentInfoToItem(torrents[0]), nil
}

// List lists all torrents.
func (c *qBittorrentClient) List(ctx context.Context) ([]downloader.Item, error) {
	torrents, err := c.client.ListTorrents(ctx)
	if err != nil {
		return nil, fmt.Errorf("list torrents: %w", err)
	}

	items := make([]downloader.Item, len(torrents))
	for i, t := range torrents {
		items[i] = torrentInfoToItem(t)
	}
	return items, nil
}

// ListFiles lists files for a torrent.
func (c *qBittorrentClient) ListFiles(ctx context.Context, externalID string) ([]downloader.File, error) {
	torrentFiles, err := c.client.ListTorrentFiles(ctx, externalID)
	if err != nil {
		return nil, fmt.Errorf("list torrent files: %w", err)
	}

	files := make([]downloader.File, len(torrentFiles))
	for i, f := range torrentFiles {
		files[i] = downloader.File{
			Path:     f.Name,
			Size:     f.Size,
			Progress: f.Progress,
			Priority: f.Priority,
		}
	}
	return files, nil
}

func (c *qBittorrentClient) Pause(ctx context.Context, externalID string) error {
	return c.client.Pause(ctx, []string{externalID})
}

func (c *qBittorrentClient) Resume(ctx context.Context, externalID string) error {
	return c.client.Resume(ctx, []string{externalID})
}

func (c *qBittorrentClient) Remove(ctx context.Context, externalID string, deleteData bool) error {
	return c.client.Delete(ctx, []string{externalID}, deleteData)
}

// AddTags tags a torrent. qBittorrent creates tags that don't exist yet.
func (c *qBittorrentClient) AddTags(ctx context.Context, externalID string, tags []string) error {
	if err := c.client.AddTags(ctx, []string{externalID}, tags); err != nil {
		return fmt.Errorf("add tags: %w", err)
	}
	return nil
}

// ensureCategory creates the category unless qBittorrent already has it, so an
// add never depends on qBittorrent's own handling of an unknown category.
func (c *qBittorrentClient) ensureCategory(ctx context.Context, name string) error {
	existing, err := c.client.ListCategories(ctx)
	if err != nil {
		return fmt.Errorf("list categories: %w", err)
	}
	if slices.Contains(existing, name) {
		return nil
	}
	if err := c.client.CreateCategory(ctx, name); err != nil {
		// A concurrent add may have created it between the list and the create.
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict {
			return nil
		}
		return fmt.Errorf("create category %q: %w", name, err)
	}
	return nil
}

// --- Helpers ---

func torrentInfoToItem(t TorrentInfo) downloader.Item {
	return downloader.Item{
		ExternalID:    t.Hash,
		Name:          t.Name,
		Status:        mapStateToStatus(t.State),
		Progress:      t.Progress,
		SavePath:      t.SavePath,
		ContentPath:   t.ContentPath,
		DownloadSpeed: int64(t.Dlspeed),
		ETA:           int64(t.Eta),
		TotalSize:     t.TotalSize,
		AddedAt:       time.Unix(t.AddedOn, 0),
	}
}

func mapStateToStatus(state string) downloader.JobStatus {
	switch state {
	case "downloading", "metaDL", "stalledDL", "checkingDL", "forcedDL", "allocating":
		return downloader.StatusDownloading
	case "uploading", "stalledUP", "checkingUP", "forcedUP", "seeding":
		return downloader.StatusSeeding
	case "completed":
		return downloader.StatusCompleted
	case "pausedDL", "pausedUP":
		return downloader.StatusPaused
	case "queuedDL", "queuedUP", "checkingResumeData", "moving":
		return downloader.StatusQueued
	case "error", "missingFiles":
		return downloader.StatusErrored
	default:
		return downloader.StatusUnknown
	}
}

func extractHashFromMagnet(magnetURL string) (string, error) {
	if !strings.HasPrefix(magnetURL, "magnet:") {
		return "", fmt.Errorf("not a magnet URL")
	}

	u, err := url.Parse(magnetURL)
	if err != nil {
		return "", fmt.Errorf("parse magnet URL: %w", err)
	}

	for _, xt := range u.Query()["xt"] {
		if strings.HasPrefix(xt, "urn:btih:") {
			hash := strings.ToLower(strings.TrimPrefix(xt, "urn:btih:"))
			if len(hash) != 40 && len(hash) != 32 {
				return "", fmt.Errorf("invalid hash length: got %d chars", len(hash))
			}
			return hash, nil
		}
	}

	return "", fmt.Errorf("no btih hash found in magnet URL")
}

func extractNameFromMagnet(magnetURL string) string {
	u, err := url.Parse(magnetURL)
	if err != nil {
		return ""
	}
	name := u.Query().Get("dn")
	if name != "" {
		if decoded, err := url.QueryUnescape(name); err == nil {
			return decoded
		}
		return name
	}
	return ""
}

// fetchTorrentFile downloads a .torrent file from the given URL. Some
// indexers answer a .torrent link with a redirect to a magnet: URI; that
// redirect is not followed, and the magnet is returned instead of a file.
// Redirects to http(s) URLs are followed as usual.
func (c *qBittorrentClient) fetchTorrentFile(ctx context.Context, torrentURL string) (data []byte, filename, magnetURL string, err error) {
	req, err := http.NewRequestWithContext(ctx, "GET", torrentURL, nil)
	if err != nil {
		return nil, "", "", fmt.Errorf("create request: %w", redactURLError(err))
	}
	req.Header.Set("User-Agent", "Arrflix/1.0")

	httpClient := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if next.URL.Scheme == "magnet" {
				return http.ErrUseLastResponse
			}
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return nil
		},
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, "", "", fmt.Errorf("fetch torrent: %w", redactURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if loc := resp.Header.Get("Location"); isRedirect(resp.StatusCode) && strings.HasPrefix(strings.ToLower(loc), "magnet:") {
		return nil, "", loc, nil
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, "", "", fmt.Errorf("unexpected status %d: %s", resp.StatusCode, string(body[:min(len(body), 200)]))
	}

	filename = "download.torrent"
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if fn, ok := params["filename"]; ok {
				filename = fn
			}
		}
	} else if u, err := url.Parse(torrentURL); err == nil {
		if base := path.Base(u.Path); base != "" && base != "." && base != "/" {
			filename = base
		}
	}

	data, err = io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", "", fmt.Errorf("read response: %w", err)
	}

	if len(data) == 0 {
		return nil, "", "", fmt.Errorf("empty response")
	}

	return data, filename, "", nil
}

// redactURLError strips the link in a *url.Error down to its redacted form:
// the error text names the URL, whose query may hold an indexer API key.
func redactURLError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		urlErr.URL = downloader.RedactLink(urlErr.URL)
	}
	return err
}

func isRedirect(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// buildTorrentUploadForm creates a multipart form body for uploading a .torrent file.
func buildTorrentUploadForm(torrentBytes []byte, filename string, opts map[string]string) ([]byte, string, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	formWriter, err := writer.CreateFormFile("torrents", filename)
	if err != nil {
		return nil, "", fmt.Errorf("create form file: %w", err)
	}
	if _, err := formWriter.Write(torrentBytes); err != nil {
		return nil, "", fmt.Errorf("write torrent bytes: %w", err)
	}

	for k, v := range opts {
		if err := writer.WriteField(k, v); err != nil {
			return nil, "", fmt.Errorf("write form field %q: %w", k, err)
		}
	}

	if err := writer.Close(); err != nil {
		return nil, "", fmt.Errorf("close writer: %w", err)
	}

	return buf.Bytes(), writer.FormDataContentType(), nil
}
