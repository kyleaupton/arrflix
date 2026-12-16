package configmanifest

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
)

// The Restore* functions are the inverses of the Snapshot* functions for the
// rule kinds, which undo restores: Snapshot*(Restore*(s)) equals s. They
// accept a snapshot fresh from a Snapshot* function or decoded from a stored
// event (numbers as float64). A snapshot whose fields differ from the ones
// today's Snapshot* function writes is refused with an error: it was recorded
// by another version, and restoring it by guesswork could lose a setting.
// Only the fields a snapshot holds are set; ids, positions and timestamps are
// the caller's.

// RestoreCustomFormat is the inverse of SnapshotCustomFormat.
func RestoreCustomFormat(s Snapshot) (model.CustomFormat, error) {
	d, err := newDecoder(s, "name", "domain", "conditions")
	if err != nil {
		return model.CustomFormat{}, err
	}
	f := model.CustomFormat{
		Name:       d.str("name"),
		Domain:     d.str("domain"),
		Conditions: d.raw("conditions"),
	}
	return f, d.err
}

// RestoreQualityProfile is the inverse of SnapshotQualityProfile: the profile
// and its format scores.
func RestoreQualityProfile(s Snapshot) (model.QualityProfile, []model.ProfileFormat, error) {
	d, err := newDecoder(s, "name", "domain", "bins", "cutoff", "minSeeders", "indexers", "gates", "sizeOverrides", "formats")
	if err != nil {
		return model.QualityProfile{}, nil, err
	}
	p := model.QualityProfile{
		Name:       d.str("name"),
		Domain:     d.str("domain"),
		Cutoff:     d.bin(s["cutoff"], "cutoff"),
		MinSeeders: int(d.int("minSeeders", s["minSeeders"])),
		Gates:      d.raw("gates"),
	}
	for i, b := range d.list("bins") {
		p.Bins = append(p.Bins, d.bin(b, fmt.Sprintf("bins[%d]", i)))
	}
	for i, v := range d.list("indexers") {
		p.Indexers = append(p.Indexers, d.uuid(v, fmt.Sprintf("indexers[%d]", i)))
	}
	for i, v := range d.list("sizeOverrides") {
		loc := fmt.Sprintf("sizeOverrides[%d]", i)
		o := d.object(v, loc, "bin", "min", "preferred", "max")
		if o == nil {
			continue
		}
		p.SizeOverrides = append(p.SizeOverrides, model.QualityBinSize{
			Bin:       d.bin(o["bin"], loc+".bin"),
			Min:       d.int(loc+".min", o["min"]),
			Preferred: d.int(loc+".preferred", o["preferred"]),
			Max:       d.int(loc+".max", o["max"]),
		})
	}
	var formats []model.ProfileFormat
	for i, v := range d.list("formats") {
		loc := fmt.Sprintf("formats[%d]", i)
		o := d.object(v, loc, "customFormatId", "weight")
		if o == nil {
			continue
		}
		formats = append(formats, model.ProfileFormat{
			CustomFormatID: d.uuid(o["customFormatId"], loc+".customFormatId"),
			Weight:         int(d.int(loc+".weight", o["weight"])),
		})
	}
	return p, formats, d.err
}

// RestoreTierBindings is the inverse of SnapshotTierBindings: the bindings, in
// a stable order.
func RestoreTierBindings(s Snapshot) ([]model.TierBinding, error) {
	keys := make([]string, 0, len(s))
	for k := range s {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]model.TierBinding, 0, len(keys))
	for _, k := range keys {
		b, err := RestoreTierCell(k, s[k])
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// RestoreTierCell is one cell of a tier grid snapshot: its "<tier>/<domain>"
// key and the bound profile's id.
func RestoreTierCell(key string, value any) (model.TierBinding, error) {
	tier, domain, ok := strings.Cut(key, "/")
	if !ok || tier == "" || domain == "" {
		return model.TierBinding{}, fmt.Errorf("tier grid key %q is not <tier>/<domain>", key)
	}
	id, ok := value.(string)
	if !ok {
		return model.TierBinding{}, fmt.Errorf("tier grid cell %q is not a profile id", key)
	}
	profileID, err := uuid.Parse(id)
	if err != nil {
		return model.TierBinding{}, fmt.Errorf("tier grid cell %q: %v", key, err)
	}
	return model.TierBinding{Tier: tier, Domain: domain, ProfileID: profileID}, nil
}

// RestoreRoutingRule is the inverse of SnapshotRoutingRule. Position is left
// zero: a snapshot doesn't hold it.
func RestoreRoutingRule(s Snapshot) (model.RoutingRule, error) {
	d, err := newDecoder(s, "name", "enabled", "conditions", "downloaderId", "libraryId", "nameTemplateId", "saveTo", "continue")
	if err != nil {
		return model.RoutingRule{}, err
	}
	r := model.RoutingRule{
		Name:           d.str("name"),
		Enabled:        d.bool("enabled"),
		Conditions:     d.raw("conditions"),
		DownloaderID:   d.optUUID("downloaderId"),
		LibraryID:      d.optUUID("libraryId"),
		NameTemplateID: d.optUUID("nameTemplateId"),
		SaveTo:         d.optStr("saveTo"),
		Continue:       d.bool("continue"),
	}
	return r, d.err
}

// RestoreNameTemplate is the inverse of SnapshotNameTemplate.
func RestoreNameTemplate(s Snapshot) (model.NameTemplate, error) {
	d, err := newDecoder(s, "name", "type", "template", "movieDirTemplate", "seriesShowTemplate", "seriesSeasonTemplate", "default")
	if err != nil {
		return model.NameTemplate{}, err
	}
	t := model.NameTemplate{
		Name:                 d.str("name"),
		Type:                 d.str("type"),
		Template:             d.str("template"),
		MovieDirTemplate:     d.optStr("movieDirTemplate"),
		SeriesShowTemplate:   d.optStr("seriesShowTemplate"),
		SeriesSeasonTemplate: d.optStr("seriesSeasonTemplate"),
		Default:              d.bool("default"),
	}
	return t, d.err
}

// decoder reads a snapshot's fields, keeping the first problem in err so a
// Restore function reads straight through and reports once.
type decoder struct {
	s   Snapshot
	err error
}

// newDecoder checks that s has exactly the given fields.
func newDecoder(s Snapshot, fields ...string) (*decoder, error) {
	if s == nil {
		return nil, fmt.Errorf("snapshot is empty")
	}
	if err := sameFields(s, fields); err != nil {
		return nil, err
	}
	return &decoder{s: s}, nil
}

func sameFields(m map[string]any, fields []string) error {
	want := make(map[string]bool, len(fields))
	for _, f := range fields {
		want[f] = true
		if _, ok := m[f]; !ok {
			return fmt.Errorf("snapshot has no field %q", f)
		}
	}
	for k := range m {
		if !want[k] {
			return fmt.Errorf("snapshot has unknown field %q", k)
		}
	}
	return nil
}

func (d *decoder) fail(format string, args ...any) {
	if d.err == nil {
		d.err = fmt.Errorf(format, args...)
	}
}

func (d *decoder) str(field string) string {
	v, ok := d.s[field].(string)
	if !ok {
		d.fail("field %q is not a string", field)
	}
	return v
}

func (d *decoder) optStr(field string) *string {
	if d.s[field] == nil {
		return nil
	}
	v := d.str(field)
	return &v
}

func (d *decoder) bool(field string) bool {
	v, ok := d.s[field].(bool)
	if !ok {
		d.fail("field %q is not a boolean", field)
	}
	return v
}

// int reads a whole number, which a fresh snapshot holds as int64 and a stored
// one as float64.
func (d *decoder) int(loc string, v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		if n == math.Trunc(n) && math.Abs(n) < 1<<53 {
			return int64(n)
		}
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
	}
	d.fail("field %q is not a whole number", loc)
	return 0
}

func (d *decoder) uuid(v any, loc string) uuid.UUID {
	s, ok := v.(string)
	if !ok {
		d.fail("field %q is not an id", loc)
		return uuid.Nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		d.fail("field %q: %v", loc, err)
	}
	return id
}

func (d *decoder) optUUID(field string) *uuid.UUID {
	if d.s[field] == nil {
		return nil
	}
	id := d.uuid(d.s[field], field)
	return &id
}

func (d *decoder) list(field string) []any {
	v, ok := d.s[field].([]any)
	if !ok {
		d.fail("field %q is not a list", field)
	}
	return v
}

func (d *decoder) object(v any, loc string, fields ...string) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		d.fail("field %q is not an object", loc)
		return nil
	}
	if err := sameFields(m, fields); err != nil {
		d.fail("field %q: %v", loc, err)
		return nil
	}
	return m
}

func (d *decoder) bin(v any, loc string) parsing.BinKey {
	m := d.object(v, loc, "source", "resolution", "modifier")
	if m == nil {
		return parsing.BinKey{}
	}
	part := func(k string) string {
		s, ok := m[k].(string)
		if !ok {
			d.fail("field %q is not a string", loc+"."+k)
		}
		return s
	}
	return parsing.BinKey{
		Source:     parsing.Source(part("source")),
		Resolution: parsing.Resolution(part("resolution")),
		Modifier:   parsing.Modifier(part("modifier")),
	}
}

// raw re-encodes a decoded JSON column; nil stays nil, as rawJSON reads an
// empty column.
func (d *decoder) raw(field string) json.RawMessage {
	v := d.s[field]
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		d.fail("field %q: %v", field, err)
	}
	return b
}
