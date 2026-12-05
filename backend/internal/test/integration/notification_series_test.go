//go:build integration

package integration

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	notificationworker "github.com/kyleaupton/arrflix/internal/jobs/notification"
	"github.com/kyleaupton/arrflix/internal/logger"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/notifications"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/service"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
)

// seriesNotif is a tracked series with seeded seasons and episodes, its
// requesters, and a notification service on a movable clock. Episodes land
// through land(), which mirrors the import worker: the file row is written,
// then NotifyWantAvailable runs for the episode's want.
type seriesNotif struct {
	pool     *pgxpool.Pool
	r        *repo.Repository
	svc      *service.NotificationService
	now      time.Time
	media    model.MediaItem
	tracking model.Tracking
	library  model.Library
	// episodes is keyed by "S01E03".
	episodes map[string]model.MediaEpisode
}

// newSeriesNotif seeds "Severance" with the given episode count per season.
// Every episode aired in 2020 except where airDates overrides it by code.
func newSeriesNotif(t *testing.T, seasons map[int32]int, airDates map[string]time.Time) *seriesNotif {
	t.Helper()
	ctx := context.Background()
	pool := dbtest.New(t)
	r := repo.New(pool)
	s := &seriesNotif{
		pool:     pool,
		r:        r,
		svc:      service.NewNotificationService(r, service.NewAuthzService(r)),
		now:      time.Now(),
		episodes: map[string]model.MediaEpisode{},
	}
	s.svc.SetClock(func() time.Time { return s.now })

	tmdbID := int64(95396)
	media, err := r.CreateMediaItem(ctx, repo.CreateMediaItemParams{Type: "series", Title: "Severance", TmdbID: &tmdbID})
	if err != nil {
		t.Fatalf("create media item: %v", err)
	}
	s.media = media

	aired := time.Date(2020, 3, 1, 0, 0, 0, 0, time.UTC)
	for season, count := range seasons {
		row, err := r.UpsertSeason(ctx, repo.UpsertSeasonParams{MediaItemID: media.ID, SeasonNumber: season})
		if err != nil {
			t.Fatalf("upsert season %d: %v", season, err)
		}
		for n := int32(1); n <= int32(count); n++ {
			code := notifications.EpisodeCode(int(season), int(n))
			air := aired
			if d, ok := airDates[code]; ok {
				air = d
			}
			title := "Episode " + code
			epTmdb := int64(season)*1000 + int64(n)
			ep, err := r.UpsertEpisode(ctx, repo.UpsertEpisodeParams{
				SeasonID:      row.ID,
				EpisodeNumber: n,
				Title:         &title,
				AirDate:       &air,
				TmdbID:        &epTmdb,
			})
			if err != nil {
				t.Fatalf("upsert episode %s: %v", code, err)
			}
			s.episodes[code] = ep
		}
	}

	bin := parsing.BinKey{Source: parsing.SourceBluRay, Resolution: parsing.Res1080p, Modifier: parsing.ModNone}
	profile, err := r.CreateQualityProfile(ctx, repo.CreateQualityProfileParams{
		Name: "HD", Domain: "series", Bins: []parsing.BinKey{bin}, Cutoff: bin,
	})
	if err != nil {
		t.Fatalf("create quality profile: %v", err)
	}
	s.tracking, err = r.CreateTracking(ctx, repo.CreateTrackingParams{
		MediaItemID:      media.ID,
		QualityProfileID: profile.ID,
		State:            string(model.TrackingActive),
		Scope:            "self",
		UpgradeBehavior:  "none",
		ScheduleStrategy: "smart",
		AutonomyBackfill: string(model.AutonomyAuto),
		AutonomyOngoing:  string(model.AutonomyAuto),
	})
	if err != nil {
		t.Fatalf("create tracking: %v", err)
	}
	s.library, err = r.CreateLibrary(ctx, repo.CreateLibraryParams{Name: "TV", Type: "series", RootPath: "/tv"})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	return s
}

// requester adds a user as a requester of the whole series, with their request
// made requestedAgo before now.
func (s *seriesNotif) requester(t *testing.T, name string, requestedAgo time.Duration) model.User {
	t.Helper()
	return s.scopedRequester(t, name, "all", requestedAgo)
}

// scopedRequester adds a user as a requester of the series under the given
// scope rule, with their request made requestedAgo before now.
func (s *seriesNotif) scopedRequester(t *testing.T, name, scopeRule string, requestedAgo time.Duration) model.User {
	t.Helper()
	ctx := context.Background()
	u := newNotifUser(t, ctx, s.r, name+"@test.local")
	if _, err := s.r.AddRequester(ctx, repo.AddRequesterParams{
		TrackingID: s.tracking.ID, UserID: u.ID, Tier: "HD", ScopeRule: scopeRule,
	}); err != nil {
		t.Fatalf("add requester %s: %v", name, err)
	}
	if _, err := s.pool.Exec(ctx,
		"UPDATE tracking_requester SET created_at = $3 WHERE tracking_id = $1 AND user_id = $2",
		s.tracking.ID, u.ID, time.Now().Add(-requestedAgo),
	); err != nil {
		t.Fatalf("backdate requester %s: %v", name, err)
	}
	return u
}

// land makes an episode available: its file is recorded and its want's
// availability is announced.
func (s *seriesNotif) land(t *testing.T, code string) {
	t.Helper()
	ctx := context.Background()
	ep, ok := s.episodes[code]
	if !ok {
		t.Fatalf("no seeded episode %s", code)
	}
	if _, err := s.r.CreateFile(ctx, repo.CreateFileParams{
		ID:          uuid.New(),
		LibraryID:   s.library.ID,
		Path:        fmt.Sprintf("Severance/%s.mkv", code),
		MediaItemID: &s.media.ID,
		EpisodeID:   &ep.ID,
	}); err != nil {
		t.Fatalf("create file %s: %v", code, err)
	}
	epID := ep.ID
	if err := s.svc.NotifyWantAvailable(ctx, model.Want{
		TrackingID: s.tracking.ID, MediaItemID: s.media.ID, EpisodeID: &epID,
	}); err != nil {
		t.Fatalf("notify %s available: %v", code, err)
	}
}

func (s *seriesNotif) flush(t *testing.T) int {
	t.Helper()
	n, err := s.svc.FlushEpisodeGroups(context.Background())
	if err != nil {
		t.Fatalf("flush episode groups: %v", err)
	}
	return n
}

// rendered is one queued notification rendered for its channel.
type rendered struct {
	eventType, title, body string
}

// queued returns the queued notifications for a user on a channel, rendered
// through the production templates.
func (s *seriesNotif) queued(t *testing.T, user uuid.UUID, ch model.NotificationChannel) []rendered {
	t.Helper()
	rows, err := s.r.ListDueOutbox(context.Background(), 1000)
	if err != nil {
		t.Fatalf("list outbox: %v", err)
	}
	renderer := notifications.MustNewRenderer()
	var out []rendered
	for _, row := range rows {
		if row.RecipientUserID == nil || *row.RecipientUserID != user || row.Channel != string(ch) {
			continue
		}
		title, body, err := renderer.Render(row.EventType, ch, row.Payload)
		if err != nil {
			t.Fatalf("render %s: %v", row.EventType, err)
		}
		if ref, ok := notifications.MediaRefFrom(row.Payload); !ok || ref.TmdbID != *s.media.TmdbID || ref.Type != model.MediaTypeSeries {
			t.Fatalf("%s payload media = %+v, want the series so a tap opens its page", row.EventType, ref)
		}
		out = append(out, rendered{eventType: row.EventType, title: title, body: body})
	}
	return out
}

func codes(prefix string, from, to int) []string {
	var out []string
	for n := from; n <= to; n++ {
		out = append(out, fmt.Sprintf("%sE%02d", prefix, n))
	}
	return out
}

// REQ-SERIES-009 — Acquiring a series' back catalogue must not produce one
// notification per episode: back-catalogue episodes are grouped per recipient,
// series and season, and a group is sent once 15 minutes pass with no further
// episode joining it.
//
// Ten season-1 episodes land a minute apart for two requesters. Nothing goes out
// while episodes keep arriving or before the quiet window ends; once it does,
// each requester gets exactly one notification, on every channel, using the
// whole-season copy.
func TestReqSeries009_BackCatalogueIsGroupedPerSeason(t *testing.T) {
	t.Parallel()
	s := newSeriesNotif(t, map[int32]int{1: 10}, nil)
	alice := s.requester(t, "s009-alice", 30*24*time.Hour)
	bob := s.requester(t, "s009-bob", 0)

	for _, code := range codes("S01", 1, 10) {
		s.land(t, code)
		s.now = s.now.Add(time.Minute)
		if n := s.flush(t); n != 0 {
			t.Fatalf("flushed %d groups while episodes were still arriving", n)
		}
	}
	for _, u := range []model.User{alice, bob} {
		if got := s.queued(t, u.ID, model.ChannelInApp); len(got) != 0 {
			t.Fatalf("%s has %d notifications before the window passed: %+v", u.Username, len(got), got)
		}
	}

	// The last episode landed 1 minute ago; 13 more is still inside the window.
	s.now = s.now.Add(13 * time.Minute)
	if n := s.flush(t); n != 0 {
		t.Fatalf("flushed %d groups 14 minutes after the last episode", n)
	}
	s.now = s.now.Add(time.Minute)
	if n := s.flush(t); n != 2 {
		t.Fatalf("flushed %d groups once 15 minutes passed, want 2 (one per requester)", n)
	}

	for _, u := range []model.User{alice, bob} {
		for _, ch := range []model.NotificationChannel{model.ChannelInApp, model.ChannelPush} {
			got := s.queued(t, u.ID, ch)
			want := rendered{eventType: "season.available", title: "Severance Season 1 is ready", body: "10 episodes"}
			if len(got) != 1 || got[0] != want {
				t.Fatalf("%s %s notifications = %+v, want exactly [%+v]", u.Username, ch, got, want)
			}
		}
	}

	s.now = s.now.Add(time.Hour)
	if n := s.flush(t); n != 0 {
		t.Fatalf("a sent group was flushed again (%d)", n)
	}
}

// REQ-SERIES-009 — Groups are per season, and a season only partly available
// is counted rather than called ready.
func TestReqSeries009_TwoSeasonsGroupSeparately(t *testing.T) {
	t.Parallel()
	s := newSeriesNotif(t, map[int32]int{1: 10, 2: 10}, nil)
	alice := s.requester(t, "s009-seasons", 30*24*time.Hour)

	for _, code := range append(codes("S01", 1, 10), codes("S02", 1, 3)...) {
		s.land(t, code)
		s.now = s.now.Add(20 * time.Second)
	}
	s.now = s.now.Add(15 * time.Minute)
	if n := s.flush(t); n != 2 {
		t.Fatalf("flushed %d groups, want 2 (one per season)", n)
	}

	got := map[string]rendered{}
	for _, n := range s.queued(t, alice.ID, model.ChannelInApp) {
		got[n.title] = n
	}
	if len(got) != 2 {
		t.Fatalf("notifications = %+v, want two", got)
	}
	if n, ok := got["Severance Season 1 is ready"]; !ok || n.body != "10 episodes" {
		t.Fatalf("season 1 notification = %+v (present %v), want body %q", n, ok, "10 episodes")
	}
	if n, ok := got["3 episodes of Severance Season 2 are ready"]; !ok || n.body != "" {
		t.Fatalf("season 2 notification = %+v (present %v), want the partial-season copy with no body", n, ok)
	}
}

// A back-catalogue group holding one episode uses the single-episode format, and
// an episode arriving after its group was sent starts a new group.
func TestNotification_BackCatalogueGroupOfOneNamesTheEpisode(t *testing.T) {
	t.Parallel()
	s := newSeriesNotif(t, map[int32]int{1: 10}, nil)
	alice := s.requester(t, "group-of-one", 30*24*time.Hour)

	s.land(t, "S01E03")
	s.now = s.now.Add(15 * time.Minute)
	if n := s.flush(t); n != 1 {
		t.Fatalf("flushed %d groups, want 1", n)
	}
	s.land(t, "S01E04")
	s.land(t, "S01E05")
	s.now = s.now.Add(15 * time.Minute)
	if n := s.flush(t); n != 1 {
		t.Fatalf("flushed %d groups for the later episodes, want 1", n)
	}

	got := map[string]rendered{}
	for _, n := range s.queued(t, alice.ID, model.ChannelInApp) {
		got[n.title] = n
	}
	want := map[string]rendered{
		"Severance S01E03 is ready":                  {eventType: "episode.available", title: "Severance S01E03 is ready", body: "Episode S01E03"},
		"2 episodes of Severance Season 1 are ready": {eventType: "season.available", title: "2 episodes of Severance Season 1 are ready"},
	}
	if len(got) != len(want) {
		t.Fatalf("notifications = %+v, want %+v", got, want)
	}
	for title, w := range want {
		if got[title] != w {
			t.Fatalf("notification %q = %+v, want %+v", title, got[title], w)
		}
	}
}

// REQ-SERIES-010 — A newly-aired episode arriving is individually noteworthy: it
// is notified at once, on its own, naming the episode (SxxEyy) with the
// episode's title as the body.
func TestReqSeries010_NewEpisodeIsNotifiedImmediatelyByName(t *testing.T) {
	t.Parallel()
	aired := time.Now().AddDate(0, 0, -5)
	s := newSeriesNotif(t, map[int32]int{2: 6}, map[string]time.Time{"S02E05": aired})
	alice := s.requester(t, "s010-alice", 30*24*time.Hour)

	s.land(t, "S02E05")

	want := rendered{eventType: "episode.available", title: "Severance S02E05 is ready", body: "Episode S02E05"}
	for _, ch := range []model.NotificationChannel{model.ChannelInApp, model.ChannelPush} {
		got := s.queued(t, alice.ID, ch)
		if len(got) != 1 || got[0] != want {
			t.Fatalf("%s notifications right after landing = %+v, want [%+v]", ch, got, want)
		}
	}

	// Nothing was held back for grouping.
	s.now = s.now.Add(time.Hour)
	if n := s.flush(t); n != 0 {
		t.Fatalf("a new episode also joined a group (%d flushed)", n)
	}
}

// Classification is per recipient: the same episode is new for a requester who
// asked before it aired and back catalogue for one who asked after.
func TestNotification_EpisodeClassifiedPerRequester(t *testing.T) {
	t.Parallel()
	aired := time.Now().AddDate(0, 0, -5)
	s := newSeriesNotif(t, map[int32]int{1: 8}, map[string]time.Time{"S01E08": aired})
	early := s.requester(t, "classify-early", 30*24*time.Hour)
	late := s.requester(t, "classify-late", 0)

	s.land(t, "S01E08")

	if got := s.queued(t, early.ID, model.ChannelInApp); len(got) != 1 || got[0].title != "Severance S01E08 is ready" {
		t.Fatalf("early requester notifications = %+v, want the episode at once", got)
	}
	if got := s.queued(t, late.ID, model.ChannelInApp); len(got) != 0 {
		t.Fatalf("late requester notifications = %+v, want none until the group is sent", got)
	}

	s.now = s.now.Add(15 * time.Minute)
	if n := s.flush(t); n != 1 {
		t.Fatalf("flushed %d groups, want 1 (the late requester's)", n)
	}
	if got := s.queued(t, late.ID, model.ChannelInApp); len(got) != 1 || got[0].title != "Severance S01E08 is ready" {
		t.Fatalf("late requester notifications = %+v, want the grouped episode", got)
	}
	if got := s.queued(t, early.ID, model.ChannelInApp); len(got) != 1 {
		t.Fatalf("early requester notifications = %+v, want still just the one", got)
	}
}

// A pending group is stored, not held in memory: a fresh service and
// notification worker (a restart) deliver it once its window is up.
func TestNotification_PendingEpisodeGroupSurvivesRestart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSeriesNotif(t, map[int32]int{1: 10}, nil)
	alice := s.requester(t, "restart", 30*24*time.Hour)

	for _, code := range codes("S01", 1, 4) {
		s.land(t, code)
	}

	restarted := service.NewNotificationService(s.r, service.NewAuthzService(s.r))
	later := s.now.Add(15 * time.Minute)
	restarted.SetClock(func() time.Time { return later })
	worker, err := notificationworker.New(s.r, logger.New(false), notifications.InAppAdapter{})
	if err != nil {
		t.Fatalf("build worker: %v", err)
	}
	worker.SetEpisodeGroupFlusher(restarted)
	if _, err := worker.Drain(ctx); err != nil {
		t.Fatalf("drain: %v", err)
	}

	inbox, err := restarted.Inbox(ctx, alice.ID, 50)
	if err != nil {
		t.Fatalf("inbox: %v", err)
	}
	if len(inbox) != 1 || inbox[0].Title != "4 episodes of Severance Season 1 are ready" {
		t.Fatalf("inbox after restart = %+v, want the one grouped notification", inbox)
	}
}

// REQ-SERIES-009 — Back-catalogue episodes are grouped per recipient, and a
// recipient is only a requester whose own scope includes the episode.
//
// Ana asked for future episodes only; Ben later asked for all of them, which
// pulls in the back catalogue. A back-catalogue episode landing reaches Ben's
// group and nothing of Ana's: no notification, no pending group.
func TestReqSeries009_BackCatalogueReachesOnlyRequestersWhoseScopeIncludesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newSeriesNotif(t, map[int32]int{1: 10}, nil)
	ana := s.scopedRequester(t, "s009-scope-ana", "future_only", 30*24*time.Hour)
	ben := s.scopedRequester(t, "s009-scope-ben", "all", 0)

	s.land(t, "S01E03")

	for _, u := range []model.User{ana, ben} {
		if got := s.queued(t, u.ID, model.ChannelInApp); len(got) != 0 {
			t.Fatalf("%s notifications right after a back-catalogue episode = %+v, want none before the group is sent", u.Username, got)
		}
	}
	var anaPending int
	if err := s.pool.QueryRow(ctx,
		"SELECT count(*) FROM notification_episode_pending WHERE recipient_user_id = $1", ana.ID,
	).Scan(&anaPending); err != nil {
		t.Fatalf("count pending rows: %v", err)
	}
	if anaPending != 0 {
		t.Fatalf("future-only requester has %d pending episode rows, want 0", anaPending)
	}

	s.now = s.now.Add(15 * time.Minute)
	if n := s.flush(t); n != 1 {
		t.Fatalf("flushed %d groups, want 1 (the all-episodes requester's)", n)
	}
	if got := s.queued(t, ben.ID, model.ChannelInApp); len(got) != 1 || got[0].title != "Severance S01E03 is ready" {
		t.Fatalf("all-episodes requester notifications = %+v, want the grouped episode", got)
	}
	if got := s.queued(t, ana.ID, model.ChannelInApp); len(got) != 0 {
		t.Fatalf("future-only requester notifications = %+v, want none", got)
	}
}

// REQ-SERIES-010 — A newly-aired episode is notified at once to every requester
// whose scope includes it, whatever the rest of their scope.
func TestReqSeries010_NewEpisodeInEveryScopeReachesEachRequester(t *testing.T) {
	t.Parallel()
	aired := time.Now().AddDate(0, 0, -5)
	s := newSeriesNotif(t, map[int32]int{1: 8}, map[string]time.Time{"S01E08": aired})
	ana := s.scopedRequester(t, "s010-scope-ana", "future_only", 30*24*time.Hour)
	ben := s.scopedRequester(t, "s010-scope-ben", "all", 30*24*time.Hour)

	s.land(t, "S01E08")

	want := rendered{eventType: "episode.available", title: "Severance S01E08 is ready", body: "Episode S01E08"}
	for _, u := range []model.User{ana, ben} {
		if got := s.queued(t, u.ID, model.ChannelInApp); len(got) != 1 || got[0] != want {
			t.Fatalf("%s notifications = %+v, want [%+v]", u.Username, got, want)
		}
	}
}
