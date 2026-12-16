package handlers

import (
	"time"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/service"
)

// ----- Shared body shapes -----

// SimulationReleaseBody is the release a dry run evaluates, shared by
// quality-test-profile and routing-evaluate. Only the title is required; an
// omitted field is unknown to the evaluation, while an explicit 0 is a real 0.
// It is exported because quality-test-profile embeds it, and huma only
// flattens an embedded struct whose type is exported.
type SimulationReleaseBody struct {
	Title        string     `json:"title" required:"true" minLength:"1" doc:"Release title"`
	Protocol     *string    `json:"protocol,omitempty" doc:"torrent or usenet"`
	Filename     *string    `json:"filename,omitempty"`
	Link         *string    `json:"link,omitempty"`
	Indexer      *string    `json:"indexer,omitempty" doc:"Indexer name"`
	IndexerID    *int64     `json:"indexerId,omitempty"`
	GUID         *string    `json:"guid,omitempty"`
	Peers        *int       `json:"peers,omitempty" doc:"Leechers"`
	Seeders      *int       `json:"seeders,omitempty"`
	Age          *int64     `json:"age,omitempty" doc:"Age in seconds"`
	AgeHours     *float64   `json:"ageHours,omitempty"`
	Size         *int64     `json:"size,omitempty" doc:"Size in bytes"`
	Grabs        *int       `json:"grabs,omitempty"`
	Categories   []string   `json:"categories,omitempty" doc:"Indexer categories; omitted is unknown, [] is none"`
	IndexerFlags []string   `json:"indexerFlags,omitempty"`
	PublishDate  *time.Time `json:"publishDate,omitempty"`
}

func (b SimulationReleaseBody) toRelease() service.SimulatedRelease {
	return service.SimulatedRelease{
		Title:        b.Title,
		Protocol:     b.Protocol,
		Filename:     b.Filename,
		Link:         b.Link,
		Indexer:      b.Indexer,
		IndexerID:    b.IndexerID,
		GUID:         b.GUID,
		Peers:        b.Peers,
		Seeders:      b.Seeders,
		Age:          b.Age,
		AgeHours:     b.AgeHours,
		Size:         b.Size,
		Grabs:        b.Grabs,
		Categories:   b.Categories,
		IndexerFlags: b.IndexerFlags,
		PublishDate:  b.PublishDate,
	}
}

// simulationMediaBody is the title a dry-run release is for: either a library
// title (mediaItemId, with season and episode for a series), whose facts are
// read from the database, or the facts themselves. Omitted facts are unknown.
type simulationMediaBody struct {
	MediaItemID  *uuid.UUID `json:"mediaItemId,omitempty" format:"uuid" doc:"Library title; its facts come from the database"`
	Season       *int       `json:"season,omitempty" minimum:"0" doc:"Season number (series)"`
	Episode      *int       `json:"episode,omitempty" minimum:"0" doc:"Episode number (series)"`
	Title        *string    `json:"title,omitempty" doc:"Title, when not naming a library title"`
	Year         *int       `json:"year,omitempty"`
	Runtime      *int       `json:"runtime,omitempty" minimum:"0" doc:"Runtime in minutes (per episode for a series)"`
	EpisodeTitle *string    `json:"episodeTitle,omitempty" doc:"Episode title (series)"`
}

func (b *simulationMediaBody) toMedia() *service.SimulatedMedia {
	if b == nil {
		return nil
	}
	return &service.SimulatedMedia{
		MediaItemID:  b.MediaItemID,
		Season:       b.Season,
		Episode:      b.Episode,
		Title:        b.Title,
		Year:         b.Year,
		Runtime:      b.Runtime,
		EpisodeTitle: b.EpisodeTitle,
	}
}
