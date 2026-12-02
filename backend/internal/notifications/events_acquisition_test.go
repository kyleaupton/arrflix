package notifications

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kyleaupton/arrflix/internal/model"
)

func TestIsNewEpisode(t *testing.T) {
	t.Parallel()
	requested := time.Date(2026, 5, 10, 15, 0, 0, 0, time.UTC)
	before := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	after := time.Date(2026, 5, 11, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		air  *time.Time
		want bool
	}{
		{"aired after the request", &after, true},
		{"aired the day of the request, before it", &before, false},
		{"no air date", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsNewEpisode(tc.air, requested); got != tc.want {
				t.Fatalf("IsNewEpisode = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEpisodeCode(t *testing.T) {
	t.Parallel()
	if got := EpisodeCode(2, 5); got != "S02E05" {
		t.Fatalf("EpisodeCode(2, 5) = %q", got)
	}
	if got := EpisodeCode(12, 105); got != "S12E105" {
		t.Fatalf("EpisodeCode(12, 105) = %q", got)
	}
}

// TestRenderer_SeriesEvents pins the copy of the episode and season
// notifications on every channel.
func TestRenderer_SeriesEvents(t *testing.T) {
	t.Parallel()
	r, err := NewRenderer()
	if err != nil {
		t.Fatalf("new renderer: %v", err)
	}
	media := MediaRef{Title: "Severance", Type: model.MediaTypeSeries, TmdbID: 95396}

	cases := []struct {
		name        string
		ev          Event
		title, body string
	}{
		{
			name:  "episode with title",
			ev:    EpisodeAvailable{Media: media, Season: 2, Episode: 5, Code: "S02E05", EpisodeTitle: "Trojan's Horse"},
			title: "Severance S02E05 is ready",
			body:  "Trojan's Horse",
		},
		{
			name:  "episode without title",
			ev:    EpisodeAvailable{Media: media, Season: 2, Episode: 5, Code: "S02E05"},
			title: "Severance S02E05 is ready",
		},
		{
			name:  "whole season",
			ev:    SeasonAvailable{Media: media, Season: 1, Count: 9, Complete: true},
			title: "Severance Season 1 is ready",
			body:  "9 episodes",
		},
		{
			name:  "part of a season",
			ev:    SeasonAvailable{Media: media, Season: 1, Count: 3},
			title: "3 episodes of Severance Season 1 are ready",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload, err := json.Marshal(tc.ev.Payload())
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			for _, ch := range []model.NotificationChannel{model.ChannelInApp, model.ChannelPush} {
				title, body, err := r.Render(tc.ev.EventType(), ch, payload)
				if err != nil {
					t.Fatalf("render %s: %v", ch, err)
				}
				if title != tc.title || body != tc.body {
					t.Fatalf("%s = (%q, %q), want (%q, %q)", ch, title, body, tc.title, tc.body)
				}
			}
			subject, html, err := r.RenderEmail(tc.ev.EventType(), payload)
			if err != nil {
				t.Fatalf("render email: %v", err)
			}
			if subject != tc.title {
				t.Fatalf("email subject = %q, want %q", subject, tc.title)
			}
			if !strings.Contains(html, "Severance") {
				t.Fatalf("email body does not name the series")
			}
			if ref, ok := MediaRefFrom(payload); !ok || ref.TmdbID != 95396 || ref.Type != model.MediaTypeSeries {
				t.Fatalf("payload media = %+v, want the series", ref)
			}
		})
	}
}
