package qbittorrent

import (
	"context"
	"crypto/sha1" //nolint:gosec // computing BitTorrent v1 info hashes
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kyleaupton/arrflix/internal/downloader"
)

// testTorrent is a minimal .torrent whose info dictionary is info.
type testTorrent struct {
	info string
}

func (tt testTorrent) body() string { return "d8:announce3:url4:info" + tt.info + "e" }

func (tt testTorrent) hash() string {
	sum := sha1.Sum([]byte(tt.info)) //nolint:gosec // see import
	return hex.EncodeToString(sum[:])
}

// uploadQbit is a fake qBittorrent for .torrent uploads. Each upload is
// matched by its file body to a torrent in known; register decides whether an
// upload ever appears in the list. The list ignores the hashes filter, as a
// worst case for the client, and reports every torrent.
type uploadQbit struct {
	t     *testing.T
	known map[string]testTorrent // file body → torrent
	// onUpload runs for each upload, before it answers; it registers the
	// torrent (or doesn't).
	onUpload func(tt testTorrent)

	mu       sync.Mutex
	torrents []TorrentInfo
}

func (q *uploadQbit) register(tt testTorrent, addedOn int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.torrents = append(q.torrents, TorrentInfo{Hash: tt.hash(), Name: tt.info, AddedOn: addedOn})
}

func (q *uploadQbit) start() string {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v2/auth/login", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "SID", Value: "sid"})
		_, _ = w.Write([]byte("Ok."))
	})
	mux.HandleFunc("GET /api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		q.mu.Lock()
		defer q.mu.Unlock()
		_ = json.NewEncoder(w).Encode(q.torrents)
	})
	mux.HandleFunc("POST /api/v2/torrents/add", func(w http.ResponseWriter, r *http.Request) {
		f, _, err := r.FormFile("torrents")
		if err != nil {
			q.t.Errorf("upload without a torrents file: %v", err)
			http.Error(w, "no file", http.StatusBadRequest)
			return
		}
		data, _ := io.ReadAll(f)
		tt, ok := q.known[string(data)]
		if !ok {
			q.t.Errorf("unexpected upload %q", data)
			http.Error(w, "unknown", http.StatusBadRequest)
			return
		}
		q.onUpload(tt)
		_, _ = w.Write([]byte("Ok."))
	})
	mux.HandleFunc("POST /api/v2/torrents/addTags", func(w http.ResponseWriter, r *http.Request) {})
	srv := httptest.NewServer(mux)
	q.t.Cleanup(srv.Close)
	return srv.URL
}

// serveTorrents serves each torrent's body at /<name>.torrent.
func serveTorrents(t *testing.T, byName map[string]testTorrent) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tt, ok := byName[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), ".torrent")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(tt.body()))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestAddTorrentFileRecordsItsOwnHash: two .torrent adds running at once each
// record the hash of the torrent they uploaded, even though every list either
// add sees shows both new torrents.
func TestAddTorrentFileRecordsItsOwnHash(t *testing.T) {
	t.Parallel()
	a := testTorrent{info: "d4:name7:release6:pieces20:aaaaaaaaaaaaaaaaaaaae"}
	b := testTorrent{info: "d4:name7:release6:pieces20:bbbbbbbbbbbbbbbbbbbbe"}

	// Neither upload appears until both have arrived, so each add's list shows
	// both new torrents. b is registered as the newer one.
	var arrived sync.WaitGroup
	arrived.Add(2)
	var once sync.Once
	q := &uploadQbit{t: t, known: map[string]testTorrent{a.body(): a, b.body(): b}}
	q.onUpload = func(testTorrent) {
		arrived.Done()
		arrived.Wait()
		once.Do(func() {
			q.register(a, 100)
			q.register(b, 200)
		})
	}
	client := NewQBittorrentClient("dl", q.start(), "admin", "admin")
	host := serveTorrents(t, map[string]testTorrent{"a": a, "b": b})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	results := map[string]downloader.AddResult{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, name := range []string{"a", "b"} {
		wg.Go(func() {
			res, err := client.Add(ctx, downloader.AddRequest{MagnetURL: host + "/" + name + ".torrent"})
			if err != nil {
				t.Errorf("Add %s: %v", name, err)
				return
			}
			mu.Lock()
			results[name] = res
			mu.Unlock()
		})
	}
	wg.Wait()

	if got := results["a"].ExternalID; got != a.hash() {
		t.Errorf("add of a recorded %s, want its own hash %s", got, a.hash())
	}
	if got := results["b"].ExternalID; got != b.hash() {
		t.Errorf("add of b recorded %s, want its own hash %s", got, b.hash())
	}
	if got := results["a"].Name; got != a.info {
		t.Errorf("add of a named %q, want %q", got, a.info)
	}
}

// TestAddTorrentFileUnconfirmedFails: an upload qBittorrent answers but whose
// hash never appears in the list fails the add, even while other new torrents
// do appear.
func TestAddTorrentFileUnconfirmedFails(t *testing.T) {
	t.Parallel()
	mine := testTorrent{info: "d4:name4:mine6:pieces20:mmmmmmmmmmmmmmmmmmmme"}
	other := testTorrent{info: "d4:name5:other6:pieces20:ooooooooooooooooooooe"}

	q := &uploadQbit{t: t, known: map[string]testTorrent{mine.body(): mine}}
	q.onUpload = func(testTorrent) { q.register(other, 300) }
	client := NewQBittorrentClient("dl", q.start(), "admin", "admin")
	client.confirmAttempts = 3
	client.confirmDelay = time.Millisecond
	host := serveTorrents(t, map[string]testTorrent{"mine": mine})

	res, err := client.Add(context.Background(), downloader.AddRequest{MagnetURL: host + "/mine.torrent"})
	if err == nil {
		t.Fatalf("Add succeeded with %+v, want an error", res)
	}
	var notConfirmed *AddNotConfirmedError
	if !errors.As(err, &notConfirmed) {
		t.Fatalf("Add error = %v, want an *AddNotConfirmedError", err)
	}
	if notConfirmed.Hash != mine.hash() {
		t.Errorf("unconfirmed hash = %s, want %s", notConfirmed.Hash, mine.hash())
	}
	if downloader.IsUnreachable(err) {
		t.Error("an unconfirmed add is a verdict on the upload, not an outage")
	}
}

// TestAddTorrentFileMalformedNeverUploads: a .torrent whose info hash can't be
// computed fails before anything is sent to qBittorrent.
func TestAddTorrentFileMalformedNeverUploads(t *testing.T) {
	t.Parallel()
	q := &uploadQbit{t: t, known: map[string]testTorrent{}}
	q.onUpload = func(testTorrent) { t.Error("a malformed torrent was uploaded") }
	client := NewQBittorrentClient("dl", q.start(), "admin", "admin")
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not a torrent</html>"))
	}))
	t.Cleanup(host.Close)

	if _, err := client.Add(context.Background(), downloader.AddRequest{MagnetURL: host.URL + "/x.torrent"}); err == nil {
		t.Fatal("Add succeeded, want an error")
	}
}
