package mcpserver

import (
	"encoding/json"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/service"
)

// The fields an agent writes a rule with. Their names are the service inputs',
// so that a field error names the argument to fix.

// conditionTree is a condition tree as the agent wrote it. The service decodes
// and checks it.
type conditionTree struct{ json.RawMessage }

type binInput struct {
	Source     parsing.Source     `json:"source"`
	Resolution parsing.Resolution `json:"resolution"`
	Modifier   parsing.Modifier   `json:"modifier,omitempty" jsonschema:"Leave out for none"`
}

func (b binInput) key() parsing.BinKey {
	return parsing.BinKey{Source: b.Source, Resolution: b.Resolution, Modifier: b.Modifier}
}

type gateInput struct {
	Name string        `json:"name"`
	Tree conditionTree `json:"tree" jsonschema:"Condition tree; a release that matches it is rejected"`
}

type sizeBandInput struct {
	Bin       binInput `json:"bin"`
	Min       int64    `json:"min" jsonschema:"Bytes per minute of runtime; 0 is no minimum"`
	Preferred int64    `json:"preferred" jsonschema:"Bytes per minute of runtime"`
	Max       int64    `json:"max" jsonschema:"Bytes per minute of runtime; 0 is no maximum"`
}

type formatScoreInput struct {
	CustomFormatID uuid.UUID `json:"customFormatId"`
	Weight         int32     `json:"weight" jsonschema:"Added to the score of a release the format matches"`
}

type qualityProfileFields struct {
	Name          string             `json:"name"`
	Domain        model.MediaType    `json:"domain"`
	Bins          []binInput         `json:"bins" jsonschema:"Accepted qualities, best first"`
	Cutoff        binInput           `json:"cutoff" jsonschema:"The quality that is good enough; one of bins"`
	MinSeeders    int32              `json:"minSeeders"`
	Indexers      []uuid.UUID        `json:"indexers,omitempty" jsonschema:"Stored, but not applied to any decision"`
	Gates         []gateInput        `json:"gates,omitempty" jsonschema:"Conditions that reject a release"`
	SizeOverrides []sizeBandInput    `json:"sizeOverrides,omitempty" jsonschema:"Size limits that replace size_defaults for this profile"`
	Formats       []formatScoreInput `json:"formats,omitempty" jsonschema:"Saved custom formats this profile scores"`
}

func (f qualityProfileFields) input() (service.QualityProfileInput, error) {
	in := service.QualityProfileInput{
		Name: f.Name, Domain: string(f.Domain), Cutoff: f.Cutoff.key(), MinSeeders: int(f.MinSeeders), Indexers: f.Indexers,
	}
	for _, b := range f.Bins {
		in.Bins = append(in.Bins, b.key())
	}
	for _, o := range f.SizeOverrides {
		in.SizeOverrides = append(in.SizeOverrides, model.QualityBinSize{Bin: o.Bin.key(), Min: o.Min, Preferred: o.Preferred, Max: o.Max})
	}
	for _, s := range f.Formats {
		in.Formats = append(in.Formats, model.ProfileFormat{CustomFormatID: s.CustomFormatID, Weight: int(s.Weight)})
	}
	if len(f.Gates) > 0 {
		gates, err := json.Marshal(f.Gates)
		if err != nil {
			return in, err
		}
		in.Gates = gates
	}
	return in, nil
}

type customFormatFields struct {
	Name       string          `json:"name"`
	Domain     model.MediaType `json:"domain"`
	Conditions conditionTree   `json:"conditions" jsonschema:"Condition tree, as get_configuration describes"`
}

func (f customFormatFields) input() service.CustomFormatInput {
	return service.CustomFormatInput{Name: f.Name, Domain: string(f.Domain), Conditions: f.Conditions.RawMessage}
}

type routingRuleFields struct {
	Name           string        `json:"name"`
	Enabled        bool          `json:"enabled"`
	Conditions     conditionTree `json:"conditions" jsonschema:"Condition tree, as get_configuration describes"`
	DownloaderID   *uuid.UUID    `json:"downloaderId,omitempty" jsonschema:"Where a match is sent; leave out to leave it unset"`
	LibraryID      *uuid.UUID    `json:"libraryId,omitempty" jsonschema:"Where a match is filed; leave out to leave it unset"`
	NameTemplateID *uuid.UUID    `json:"nameTemplateId,omitempty" jsonschema:"What a match is called; leave out to leave it unset"`
	SaveTo         *string       `json:"saveTo,omitempty" jsonschema:"Folder the downloader saves a match to, as an absolute path Arrflix sees; leave out to leave it to the downloader"`
	Continue       bool          `json:"continue" jsonschema:"Keep evaluating later rules after this one matches"`
}

func (f routingRuleFields) input() service.RoutingRuleInput {
	return service.RoutingRuleInput{
		Name: f.Name, Enabled: f.Enabled, Conditions: f.Conditions.RawMessage, DownloaderID: f.DownloaderID,
		LibraryID: f.LibraryID, NameTemplateID: f.NameTemplateID, SaveTo: f.SaveTo, Continue: f.Continue,
	}
}

type nameTemplateFields struct {
	Name                 string          `json:"name"`
	Type                 model.MediaType `json:"type"`
	Template             string          `json:"template" jsonschema:"File name"`
	MovieDirTemplate     *string         `json:"movieDirTemplate,omitempty" jsonschema:"Folder name; required for type movie"`
	SeriesShowTemplate   *string         `json:"seriesShowTemplate,omitempty"`
	SeriesSeasonTemplate *string         `json:"seriesSeasonTemplate,omitempty"`
	Default              bool            `json:"default" jsonschema:"Use it for its type when no routing rule sets one. The current default stops being it."`
}
