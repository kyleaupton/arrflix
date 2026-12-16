package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

func intp(n int) *int               { return &n }
func strp(s string) *string         { return &s }
func int32p(n int32) *int32         { return &n }
func int64p(n int64) *int64         { return &n }
func uuidp(id uuid.UUID) *uuid.UUID { return &id }

func TestBuildSubject(t *testing.T) {
	t.Parallel()

	t.Run("movie", func(t *testing.T) {
		t.Parallel()
		s := buildSubject(model.DownloadCandidate{Title: "Dune 2021 1080p BluRay x264-GRP", Seeders: 9},
			subjectMedia{Type: model.MediaTypeMovie, Title: "Dune", Year: 2021, TmdbID: 438631, Runtime: intp(155)})
		if s.Media.Type != "movie" || s.Media.Year != 2021 || s.Media.Runtime == nil || *s.Media.Runtime != 155 {
			t.Errorf("media = %+v, want the movie's facts", s.Media)
		}
		if s.Release.Quality.Resolution.Value != "1080p" || s.Release.Candidate.Seeders != 9 {
			t.Errorf("release = %+v, want the parsed, candidate-carrying release", s.Release)
		}
	})

	eps := []model.MediaEpisode{
		{EpisodeNumber: 1, Runtime: int32p(50)},
		{EpisodeNumber: 2, Runtime: int32p(60)},
		{EpisodeNumber: 3},
	}
	series := subjectMedia{
		Type: model.MediaTypeSeries, Title: "Show", Runtime: intp(50), Season: intp(3), Episode: intp(1),
		SeriesRuntime: intp(40), SeasonEpisodes: eps,
	}

	t.Run("series single keeps the episode's runtime", func(t *testing.T) {
		t.Parallel()
		s := buildSubject(model.DownloadCandidate{Title: "Show S03E01 1080p BluRay x264"}, series)
		if s.Media.Runtime == nil || *s.Media.Runtime != 50 || s.Media.Season == nil || *s.Media.Season != 3 {
			t.Errorf("media = %+v, want runtime 50, season 3", s.Media)
		}
	})

	t.Run("season pack sizes against its covered episodes", func(t *testing.T) {
		t.Parallel()
		s := buildSubject(model.DownloadCandidate{Title: "Show S03 COMPLETE 1080p BluRay x264"}, series)
		if s.Media.Runtime == nil || *s.Media.Runtime != 50+60+40 {
			t.Errorf("runtime = %v, want %d", s.Media.Runtime, 50+60+40)
		}
	})
}

// TestSimulatedSubject_Validation: each refusal is a Validation error naming
// its field, raised before anything is read.
func TestSimulatedSubject_Validation(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	tests := []struct {
		name      string
		mediaType model.MediaType
		media     SimulatedMedia
		location  string
	}{
		{"library title and facts together", model.MediaTypeMovie, SimulatedMedia{MediaItemID: uuidp(id), Title: strp("Dune")}, "body.media"},
		{"season on a movie", model.MediaTypeMovie, SimulatedMedia{Season: intp(1)}, "body.media.season"},
		{"episode on a movie", model.MediaTypeMovie, SimulatedMedia{Episode: intp(1)}, "body.media.episode"},
		{"episode title on a movie", model.MediaTypeMovie, SimulatedMedia{EpisodeTitle: strp("Pilot")}, "body.media.episodeTitle"},
		{"library episode without its season", model.MediaTypeSeries, SimulatedMedia{MediaItemID: uuidp(id), Episode: intp(1)}, "body.media.season"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := simulatedSubject(context.Background(), nil, tt.mediaType, SimulatedRelease{Title: "x"}, &tt.media, "test")
			if !apperrors.IsValidation(err) {
				t.Fatalf("err = %v, want Validation", err)
			}
			if fields := apperrors.FieldsOf(err); len(fields) != 1 || fields[0].Location != tt.location {
				t.Errorf("fields = %+v, want one at %s", fields, tt.location)
			}
		})
	}
}

// TestSimulatedSubject_Unknown: an omitted input is unknown, an explicit zero
// is known, and media.type is always known.
func TestSimulatedSubject_Unknown(t *testing.T) {
	t.Parallel()
	rel := SimulatedRelease{Title: "Show S01E02 1080p BluRay x264", Seeders: intp(0), Size: int64p(0)}
	s, err := simulatedSubject(context.Background(), nil, model.MediaTypeSeries, rel,
		&SimulatedMedia{Title: strp("Show"), Season: intp(1)}, "test")
	if err != nil {
		t.Fatalf("simulatedSubject: %v", err)
	}
	for _, p := range []string{"candidate.seeders", "candidate.size", "candidate.title", "media.type", "media.title", "media.season"} {
		if s.IsUnknown(p) {
			t.Errorf("%s unknown, want known", p)
		}
	}
	for _, p := range []string{"candidate.indexer", "candidate.categories", "media.year", "media.episode", "media.runtime", "media.tmdb_id"} {
		if !s.IsUnknown(p) {
			t.Errorf("%s known, want unknown", p)
		}
	}
	if s.Media.Type != "series" {
		t.Errorf("media.type = %q, want series", s.Media.Type)
	}
}

// TestSimulatedSubject_FactsRuntime: a series' given runtime is one episode's.
// A single episode is sized against it; a season pack or multi-episode release
// leaves the runtime unknown, so its size band is skipped rather than checked
// against one episode.
func TestSimulatedSubject_FactsRuntime(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		title   string
		runtime *int
	}{
		{"single episode", "Show S03E01 1080p BluRay x264", intp(60)},
		{"season pack", "Show S03 COMPLETE 1080p BluRay x264", nil},
		{"multi-episode", "Show S03E01E02 1080p BluRay x264", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, err := simulatedSubject(context.Background(), nil, model.MediaTypeSeries, SimulatedRelease{Title: tt.title},
				&SimulatedMedia{Title: strp("Show"), Season: intp(3), Runtime: intp(60)}, "test")
			if err != nil {
				t.Fatalf("simulatedSubject: %v", err)
			}
			if tt.runtime == nil {
				if s.Media.Runtime != nil || !s.IsUnknown("media.runtime") {
					t.Errorf("runtime = %v, unknown = %v; want unset and unknown", s.Media.Runtime, s.IsUnknown("media.runtime"))
				}
				return
			}
			if s.Media.Runtime == nil || *s.Media.Runtime != *tt.runtime || s.IsUnknown("media.runtime") {
				t.Errorf("runtime = %v, unknown = %v; want %d and known", s.Media.Runtime, s.IsUnknown("media.runtime"), *tt.runtime)
			}
		})
	}
}
