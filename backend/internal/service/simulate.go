package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/rules"
)

// SimulatedRelease is a release as a simulation's caller describes it. Only
// Title is required. A nil field (or a nil slice) wasn't given and is unknown
// to the evaluation; a pointer to zero is a real zero.
type SimulatedRelease struct {
	Title        string
	Protocol     *string
	Filename     *string
	Link         *string
	Indexer      *string
	IndexerID    *int64
	GUID         *string
	Peers        *int
	Seeders      *int
	Age          *int64
	AgeHours     *float64
	Size         *int64
	Grabs        *int
	Categories   []string
	IndexerFlags []string
	PublishDate  *time.Time
}

// SimulatedMedia is the title a simulated release is for: either a library
// title (MediaItemID, plus Season and Episode for a series), whose facts are
// read from the database, or the facts themselves. A fact left nil is unknown.
type SimulatedMedia struct {
	MediaItemID  *uuid.UUID
	Season       *int
	Episode      *int
	Title        *string
	Year         *int
	Runtime      *int
	EpisodeTitle *string
}

// candidate converts the release into the candidate a grab would hold, and
// lists the candidate.* paths that weren't given.
func (r SimulatedRelease) candidate() (model.DownloadCandidate, []string) {
	var unknown []string
	c := model.DownloadCandidate{Title: r.Title, Categories: r.Categories, IndexerFlags: r.IndexerFlags}
	set := func(given bool, path string, apply func()) {
		if given {
			apply()
		} else {
			unknown = append(unknown, path)
		}
	}
	set(r.Size != nil, "candidate.size", func() { c.Size = *r.Size })
	set(r.Indexer != nil, "candidate.indexer", func() { c.Indexer = *r.Indexer })
	set(r.IndexerID != nil, "candidate.indexer_id", func() { c.IndexerID = *r.IndexerID })
	set(r.Categories != nil, "candidate.categories", func() {})
	set(r.Protocol != nil, "candidate.protocol", func() { c.Protocol = *r.Protocol })
	set(r.Seeders != nil, "candidate.seeders", func() { c.Seeders = *r.Seeders })
	set(r.Peers != nil, "candidate.peers", func() { c.Peers = *r.Peers })
	set(r.Age != nil, "candidate.age", func() { c.Age = *r.Age })
	set(r.AgeHours != nil, "candidate.age_hours", func() { c.AgeHours = *r.AgeHours })
	set(r.Grabs != nil, "candidate.grabs", func() { c.Grabs = *r.Grabs })
	set(r.PublishDate != nil, "candidate.publish_date", func() { c.PublishDate = *r.PublishDate })
	set(r.Link != nil, "candidate.link", func() { c.Link = *r.Link })
	set(r.GUID != nil, "candidate.guid", func() { c.GUID = *r.GUID })
	if r.Filename != nil {
		c.Filename = *r.Filename
	}
	return c, unknown
}

// hasFacts reports whether any of the title's facts were given directly.
func (m SimulatedMedia) hasFacts() bool {
	return m.Title != nil || m.Year != nil || m.Runtime != nil || m.EpisodeTitle != nil
}

// simulatedSubject builds the Subject a real grab of the release would be
// decided on, through the same builder acquisition uses, and marks every input
// the caller didn't give as unknown. mediaType is always known: the request's,
// or the quality profile's domain. It only reads.
//
// Refusals are Validation errors naming the field: a library title together
// with facts, a library title of the other media type, and a season, episode
// or episode title on a movie. An unknown library title, season or episode is
// NotFound.
func simulatedSubject(ctx context.Context, r *repo.Repository, mediaType model.MediaType, rel SimulatedRelease, media *SimulatedMedia, op string) (model.Subject, error) {
	var m SimulatedMedia
	if media != nil {
		m = *media
	}

	var fields []apperrors.FieldError
	if m.MediaItemID != nil && m.hasFacts() {
		fields = append(fields, apperrors.Field("body.media", "give either mediaItemId or the title's facts, not both"))
	}
	if mediaType == model.MediaTypeMovie {
		if m.Season != nil {
			fields = append(fields, apperrors.Field("body.media.season", "a movie has no season"))
		}
		if m.Episode != nil {
			fields = append(fields, apperrors.Field("body.media.episode", "a movie has no episode"))
		}
		if m.EpisodeTitle != nil {
			fields = append(fields, apperrors.Field("body.media.episodeTitle", "a movie has no episode title"))
		}
	}
	if m.MediaItemID != nil && m.Episode != nil && m.Season == nil {
		fields = append(fields, apperrors.Field("body.media.season", "required with episode"))
	}
	if len(fields) > 0 {
		return model.Subject{}, apperrors.Validation("invalid simulation", fields...).Op(op)
	}

	cand, unknown := rel.candidate()

	var sm subjectMedia
	var runtimeGiven bool
	if m.MediaItemID != nil {
		var err error
		sm, runtimeGiven, err = libraryMedia(ctx, r, mediaType, m, op)
		if err != nil {
			return model.Subject{}, err
		}
		if mediaType == model.MediaTypeSeries {
			if m.Season == nil {
				unknown = append(unknown, "media.season")
			}
			if m.Episode == nil {
				unknown = append(unknown, "media.episode", "media.episode_title")
			}
		}
	} else {
		sm = subjectMedia{Type: mediaType, Runtime: m.Runtime}
		runtimeGiven = m.Runtime != nil
		// Facts given directly never carry a TMDB id.
		unknown = append(unknown, "media.tmdb_id")
		if m.Title != nil {
			sm.Title = *m.Title
		} else {
			unknown = append(unknown, "media.title", "media.clean_title")
		}
		if m.Year != nil {
			sm.Year = *m.Year
		} else {
			unknown = append(unknown, "media.year")
		}
		if mediaType == model.MediaTypeSeries {
			sm.Season, sm.Episode, sm.EpisodeTitle = m.Season, m.Episode, m.EpisodeTitle
			// The given runtime is one episode's. A pack is sized against the
			// summed runtime of the episodes it covers, which only a library
			// title knows, so a pack's runtime is unknown and its size band is
			// skipped rather than checked against one episode.
			if isPack(parsing.Parse(rel.Title, parsing.DomainSeries)) {
				sm.Runtime = nil
				runtimeGiven = false
			}
			if m.Season == nil {
				unknown = append(unknown, "media.season")
			}
			if m.Episode == nil {
				unknown = append(unknown, "media.episode")
			}
			if m.EpisodeTitle == nil {
				unknown = append(unknown, "media.episode_title")
			}
		}
	}

	subject := buildSubject(cand, sm)
	// A pack's runtime can come from its covered episodes even when no single
	// episode's runtime was given.
	if !runtimeGiven && subject.Media.Runtime == nil {
		unknown = append(unknown, "media.runtime")
	}
	return subject.WithUnknown(unknown...), nil
}

// libraryMedia reads a library title's facts the way acquisition does. For a
// series, a given season loads that season's episodes (which a pack is sized
// against) and a given episode its title and runtime. runtimeGiven reports
// whether the runtime is a fact of the title as stored, rather than missing
// because no episode was named.
func libraryMedia(ctx context.Context, r *repo.Repository, mediaType model.MediaType, m SimulatedMedia, op string) (subjectMedia, bool, error) {
	mi, err := r.GetMediaItem(ctx, *m.MediaItemID)
	if err != nil {
		return subjectMedia{}, false, err
	}
	if model.MediaType(mi.Type) != mediaType {
		return subjectMedia{}, false, apperrors.Validation("the title's media type doesn't match",
			apperrors.Field("body.media.mediaItemId", "is a "+mi.Type+", not a "+string(mediaType)),
		).Op(op)
	}

	year, tmdbID, runtime := mediaFields(mi)
	sm := subjectMedia{Type: mediaType, Title: mi.Title, Year: year, TmdbID: tmdbID, Runtime: runtime}
	if mediaType != model.MediaTypeSeries {
		return sm, true, nil
	}

	sm.Runtime = nil
	sm.SeriesRuntime = runtime
	if m.Season == nil {
		return sm, false, nil
	}
	season, err := r.GetSeasonByNumber(ctx, mi.ID, int32(*m.Season))
	if apperrors.IsNotFound(err) {
		return subjectMedia{}, false, apperrors.Wrap(err, "the series has no season %d", *m.Season)
	}
	if err != nil {
		return subjectMedia{}, false, err
	}
	if sm.SeasonEpisodes, err = r.ListEpisodesForSeason(ctx, season.ID); err != nil {
		return subjectMedia{}, false, err
	}
	sm.Season = m.Season
	if m.Episode == nil {
		return sm, false, nil
	}
	ep, err := r.GetEpisodeByNumber(ctx, season.ID, int32(*m.Episode))
	if apperrors.IsNotFound(err) {
		return subjectMedia{}, false, apperrors.Wrap(err, "the series has no episode %d in season %d", *m.Episode, *m.Season)
	}
	if err != nil {
		return subjectMedia{}, false, err
	}
	sm.Episode = m.Episode
	sm.EpisodeTitle = ep.Title
	if ep.Runtime != nil {
		rt := int(*ep.Runtime)
		sm.Runtime = &rt
	}
	return sm, true, nil
}

// draftFields takes the field problems out of a draft's validation error,
// placed under the simulation argument that holds the draft. Any other error
// is returned as it is.
func draftFields(err error, arg string) ([]apperrors.FieldError, error) {
	if !apperrors.IsValidation(err) {
		return nil, err
	}
	fields := slices.Clone(apperrors.FieldsOf(err))
	for i := range fields {
		fields[i].Location = "body." + arg + "." + strings.TrimPrefix(fields[i].Location, "body.")
	}
	return fields, nil
}

// missingInputs labels the missing field paths from the field registry.
func missingInputs(reg *rules.Registry, paths []string) []model.MissingInput {
	out := make([]model.MissingInput, 0, len(paths))
	for _, p := range paths {
		label := p
		if f, ok := reg.Field(p); ok && f.Label != "" {
			label = f.Label
		}
		out = append(out, model.MissingInput{Path: p, Label: label})
	}
	return out
}
