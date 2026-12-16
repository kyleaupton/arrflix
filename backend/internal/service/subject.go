package service

import (
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
)

// subjectMedia is the facts about the title a release is for, as far as the
// caller knows them. Acquisition loads them from the library, a manual grab
// from TMDB, a simulation from the library or its own caller.
type subjectMedia struct {
	Type    model.MediaType
	Title   string
	Year    int
	TmdbID  int64
	Runtime *int // the movie's runtime, or the wanted episode's

	// Series only.
	Season        *int
	Episode       *int
	EpisodeTitle  *string
	SeriesRuntime *int
	// SeasonEpisodes are the season's episode rows, which a season pack is
	// sized against. Empty leaves a pack on Runtime.
	SeasonEpisodes []model.MediaEpisode
}

// buildSubject is the one way a Subject is built from a release and the title
// it's for: acquisition's pick, the manual grab paths and both simulations all
// call it, so a simulated verdict is decided on what a grab decides on. It
// parses the title in the media type's domain and fills the media half. A
// season pack (a full season, or several episodes) sizes against the summed
// runtime of the episodes it covers rather than one episode's. Pure.
func buildSubject(cand model.DownloadCandidate, m subjectMedia) model.Subject {
	domain := parsing.DomainMovie
	if m.Type == model.MediaTypeSeries {
		domain = parsing.DomainSeries
	}
	parsed := parsing.Parse(cand.Title, domain)
	subject := model.NewSubject(cand, parsed)
	if m.Type != model.MediaTypeSeries {
		return subject.WithMedia(m.Type, m.Title, m.Year, m.TmdbID, m.Runtime)
	}

	runtime := m.Runtime
	if isPack(parsed) {
		if pr := packRuntimeMinutes(parsed, m.SeasonEpisodes, m.SeriesRuntime); pr != nil {
			runtime = pr
		}
	}
	return subject.
		WithMedia(m.Type, m.Title, m.Year, m.TmdbID, runtime).
		WithSeriesInfo(m.Season, m.Episode, m.EpisodeTitle)
}

// isPack reports whether a series release covers a full season or more than
// one episode.
func isPack(parsed parsing.ParsedRelease) bool {
	n := parsed.Identity.Numbering
	return n.FullSeason.Value || len(n.EpisodeNumbers.Value) > 1
}
