//go:build integration

package integration

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/authz"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/realtime"
	"github.com/kyleaupton/arrflix/internal/sse"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
	"github.com/kyleaupton/arrflix/internal/test/testapp"
	"github.com/kyleaupton/arrflix/internal/test/tmdbtest"
)

// queueKicks attaches a session holding one grant and returns a function that
// reports how many events with the given name arrived since it was last called.
// Emit is synchronous, so a kick is on the channel by the time the request that
// caused it has answered; the wait only covers the broker's hand-off.
func queueKicks(t *testing.T, app *testapp.App, capability, name string) func() int {
	t.Helper()
	att := app.Broker.Attach(sse.AttachParams{UserID: uuid.New(), Capabilities: []string{capability}})
	t.Cleanup(att.Cancel)
	return func() int {
		n := 0
		for {
			select {
			case ev := <-att.Out:
				if ev.Type == name {
					n++
				}
			case <-time.After(200 * time.Millisecond):
				return n
			}
		}
	}
}

// Whatever puts a request in the review queue or takes it out reaches everyone
// who can read the queue, and nobody else.
func TestRequestQueue_EmitsWhenARequestEntersOrLeaves(t *testing.T) {
	t.Parallel()
	app, ctx := lifecycleApp(t)
	_, tok := app.UserToken(t, ctx, "asker", "requester")

	kicks := queueKicks(t, app, authz.RequestViewAny, realtime.NameRequestQueueUpdated)
	requesterKicks := queueKicks(t, app, authz.RequestViewOwn, realtime.NameRequestQueueUpdated)

	leave := map[string]func(base string){
		"approve": func(base string) { app.POST(t, base+"/approve", nil, nil, http.StatusOK) },
		"deny": func(base string) {
			app.POST(t, base+"/deny", map[string]string{"reason": "no"}, nil, http.StatusOK)
		},
		"withdraw": func(base string) { app.POSTAs(t, tok, base+"/cancel", nil, nil, http.StatusOK) },
	}
	for name, act := range leave {
		var req model.Request = createMovieRequest(t, app, tok)
		if got := kicks(); got != 1 {
			t.Fatalf("new pending request: %d kicks, want 1", got)
		}
		act("/api/v1/requests/" + req.ID.String())
		if got := kicks(); got != 1 {
			t.Fatalf("%s: %d kicks, want 1", name, got)
		}
	}
	if got := requesterKicks(); got != 0 {
		t.Fatalf("a requester's session received %d kicks, want 0", got)
	}
}

// A person matching, unmatching or detaching a file changes what is left to
// match, so the sessions that show it hear about it.
func TestUnmatchedFiles_EmitsWhenAPersonDecides(t *testing.T) {
	t.Parallel()
	_, tmdbClient := tmdbtest.New(t)
	app := testapp.New(t, dbtest.New(t), testapp.WithTMDB(tmdbClient))
	libID, _ := seedLibrary(t, app, "movies")
	fileID := seedMediaFile(t, app, libID, 27205, "Inception", 2010, "Inception (2010)/Inception.mkv")

	kicks := queueKicks(t, app, authz.HygieneRead, realtime.NameUnmatchedFilesUpdated)
	for _, action := range []string{"unmatch", "detach"} {
		app.POST(t, "/api/v1/files/"+fileID.String()+"/"+action, map[string]any{}, nil, http.StatusOK)
		if got := kicks(); got != 1 {
			t.Fatalf("%s: %d kicks, want 1", action, got)
		}
	}
}
