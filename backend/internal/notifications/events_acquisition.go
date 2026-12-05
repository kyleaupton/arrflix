package notifications

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/model"
)

// Event type identifiers for the acquisition events.
const (
	EventWantAvailable    = "want.available"
	EventEpisodeAvailable = "episode.available"
	EventSeasonAvailable  = "season.available"
)

// WantAvailable — audience: user, bundle: my_requests. Emitted by acquisition when
// a tracked movie want reaches the 'available' terminal state: the requested title
// is ready to watch. Recipient is the requesting user; PlexLink deep-links to play.
// Series episodes announce through EpisodeAvailable and SeasonAvailable instead.
type WantAvailable struct {
	Recipient uuid.UUID `json:"-"`
	Media     MediaRef  `json:"media"`
	PlexLink  string    `json:"plexLink,omitempty"`
}

func (e WantAvailable) EventType() string                    { return EventWantAvailable }
func (e WantAvailable) Audience() model.NotificationAudience { return model.AudienceUser }
func (e WantAvailable) Bundle() string                       { return BundleMyRequests }
func (e WantAvailable) Recipients() []uuid.UUID              { return []uuid.UUID{e.Recipient} }
func (e WantAvailable) DedupKey() string                     { return "" }
func (e WantAvailable) Payload() any                         { return e }

var _ Event = WantAvailable{}

// EpisodeAvailable — audience: user, bundle: my_requests. One episode of a
// requested series is ready: a newly-aired episode, or a back-catalogue group
// that holds a single episode. Code is the SxxEyy label; EpisodeTitle is empty
// when the title is unknown.
type EpisodeAvailable struct {
	Recipient    uuid.UUID `json:"-"`
	Media        MediaRef  `json:"media"`
	Season       int       `json:"season"`
	Episode      int       `json:"episode"`
	Code         string    `json:"code"`
	EpisodeTitle string    `json:"episodeTitle"`
}

func (e EpisodeAvailable) EventType() string                    { return EventEpisodeAvailable }
func (e EpisodeAvailable) Audience() model.NotificationAudience { return model.AudienceUser }
func (e EpisodeAvailable) Bundle() string                       { return BundleMyRequests }
func (e EpisodeAvailable) Recipients() []uuid.UUID              { return []uuid.UUID{e.Recipient} }
func (e EpisodeAvailable) DedupKey() string                     { return "" }
func (e EpisodeAvailable) Payload() any                         { return e }

var _ Event = EpisodeAvailable{}

// SeasonAvailable — audience: user, bundle: my_requests. A group of
// back-catalogue episodes from one season is ready. Complete is true when every
// episode of the season in the recipient's scope is available, and Count is then
// the number of those episodes; otherwise Count is the number in the group.
type SeasonAvailable struct {
	Recipient uuid.UUID `json:"-"`
	Media     MediaRef  `json:"media"`
	Season    int       `json:"season"`
	Count     int       `json:"count"`
	Complete  bool      `json:"complete"`
}

func (e SeasonAvailable) EventType() string                    { return EventSeasonAvailable }
func (e SeasonAvailable) Audience() model.NotificationAudience { return model.AudienceUser }
func (e SeasonAvailable) Bundle() string                       { return BundleMyRequests }
func (e SeasonAvailable) Recipients() []uuid.UUID              { return []uuid.UUID{e.Recipient} }
func (e SeasonAvailable) DedupKey() string                     { return "" }
func (e SeasonAvailable) Payload() any                         { return e }

var _ Event = SeasonAvailable{}

// EpisodeGroupWindow is how long a back-catalogue group waits with no new
// episode joining it before it is announced.
const EpisodeGroupWindow = 15 * time.Minute

// IsNewEpisode reports whether an episode counts as newly aired for a recipient:
// it aired after the recipient requested the series. Everything else, including
// an episode with no known air date, is back catalogue.
func IsNewEpisode(airDate *time.Time, requestedAt time.Time) bool {
	return airDate != nil && airDate.After(requestedAt)
}

// EpisodeCode formats a season and episode number as "S02E05".
func EpisodeCode(season, episode int) string {
	return fmt.Sprintf("S%02dE%02d", season, episode)
}
