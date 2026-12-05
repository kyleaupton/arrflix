//go:build integration

package integration

import (
	"crypto/sha1" //nolint:gosec // computing a BitTorrent v1 info hash
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestDownloadWorker_TorrentFileGrabRecordsInfoHash: a grab whose release links
// a .torrent file is fetched and uploaded to qBittorrent by the download
// worker, and the job records the file's info hash.
func TestDownloadWorker_TorrentFileGrabRecordsInfoHash(t *testing.T) {
	t.Parallel()
	app, ctx, qb := qbitApp(t)

	info := "d6:lengthi1024e4:name25:The.Matrix.1999.1080p.mkv12:piece lengthi16384e6:pieces20:abcdefghijklmnopqrste"
	sum := sha1.Sum([]byte(info)) //nolint:gosec // see import
	wantHash := hex.EncodeToString(sum[:])
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("d8:announce3:url4:info" + info + "e"))
	}))
	t.Cleanup(host.Close)

	req := createMovieRequest(t, app, app.Token)
	release := movieResult("guid-torrent-file")
	release.DownloadURL = host.URL + "/guid-torrent-file.torrent"
	job := grabTrackedMovieRelease(t, ctx, app, *req.SpawnedTrackingID, release)

	handed := handOffThroughWorker(t, ctx, app.Repo, job.ID)

	if got := *handed.DownloaderExternalID; got != wantHash {
		t.Errorf("job external id = %q, want the file's info hash %q", got, wantHash)
	}
	torrent, ok := qb.Torrent(wantHash)
	if !ok {
		t.Fatalf("torrent %s not added to the downloader", wantHash)
	}
	if torrent.Category != "arrflix" {
		t.Errorf("torrent category = %q, want %q", torrent.Category, "arrflix")
	}
}

// TestDownloadWorker_TorrentLinkRedirectingToMagnetAddsMagnet: a grab whose
// .torrent link redirects to a magnet: URI is added as that magnet, and the
// job records the magnet's info hash.
func TestDownloadWorker_TorrentLinkRedirectingToMagnetAddsMagnet(t *testing.T) {
	t.Parallel()
	app, ctx, qb := qbitApp(t)

	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "magnet:?xt=urn:btih:"+markingHash+"&dn=The.Matrix.1999.1080p.BluRay.x264", http.StatusFound)
	}))
	t.Cleanup(host.Close)

	req := createMovieRequest(t, app, app.Token)
	release := movieResult("guid-magnet-redirect")
	release.DownloadURL = host.URL + "/guid-magnet-redirect.torrent"
	job := grabTrackedMovieRelease(t, ctx, app, *req.SpawnedTrackingID, release)

	handed := handOffThroughWorker(t, ctx, app.Repo, job.ID)

	if got := *handed.DownloaderExternalID; got != markingHash {
		t.Errorf("job external id = %q, want the magnet's hash %q", got, markingHash)
	}
	torrent, ok := qb.Torrent(markingHash)
	if !ok {
		t.Fatalf("torrent %s not added to the downloader", markingHash)
	}
	if torrent.Category != "arrflix" {
		t.Errorf("torrent category = %q, want %q", torrent.Category, "arrflix")
	}
}
