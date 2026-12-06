package download

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/kyleaupton/arrflix/internal/downloader"
	"github.com/kyleaupton/arrflix/internal/model"
)

// refusingClient refuses every add; the rest of downloader.Client is unused.
type refusingClient struct {
	downloader.Client
	added []downloader.AddRequest
}

func (c *refusingClient) Add(_ context.Context, req downloader.AddRequest) (downloader.AddResult, error) {
	c.added = append(c.added, req)
	return downloader.AddResult{}, errors.New("refused")
}

// TestEnqueueDownloadLogHidesAPIKey: the worker's "adding download to client"
// line for a Prowlarr download URL names the link without its apikey, while
// the downloader still receives the full link.
func TestEnqueueDownloadLogHidesAPIKey(t *testing.T) {
	t.Parallel()
	const link = "http://prowlarr:9696/1/download?apikey=SECRETKEY&link=abc&file=The.Matrix"
	var buf bytes.Buffer
	log := zerolog.New(&buf)
	w := &Worker{log: &log}
	client := &refusingClient{}

	job := model.DownloadJob{ID: uuid.New(), Protocol: "torrent", CandidateLink: link}
	if err := w.enqueueDownload(context.Background(), client, job); err == nil {
		t.Fatal("enqueueDownload succeeded, want the refusal")
	}

	if len(client.added) != 1 || client.added[0].MagnetURL != link {
		t.Errorf("adds = %+v, want one add of the full link", client.added)
	}
	logged := buf.String()
	if !strings.Contains(logged, "adding download to client") {
		t.Fatalf("log = %q, want the adding line", logged)
	}
	if !strings.Contains(logged, `"link":"http://prowlarr:9696/1/download"`) {
		t.Errorf("log = %q, want the link logged as scheme, host and path", logged)
	}
	if strings.Contains(logged, "SECRETKEY") {
		t.Errorf("log = %q, leaks the api key", logged)
	}
}
