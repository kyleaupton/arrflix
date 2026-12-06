package configmanifest

import (
	"encoding/json"
	"sort"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
)

// The Snapshot* functions build an entity's snapshot field by field, never by
// marshaling its model.* type: secret fields are tagged json:"-" on the models,
// so a plain marshal would drop them and redaction could never report a secret
// as changed. Each secret appears under the field name its Entity declares.
//
// A snapshot holds what the entity says: its settings, the entities it
// references by id, and its child rows in a stable order. It leaves out the
// entity's id (the event's subject), createdAt, updatedAt and a setting's
// version. Values are plain JSON-shaped Go values (string, bool, int64, nil,
// []any, map[string]any) so two snapshots of the same state compare equal.

// SnapshotDownloader is a downloader with its path mappings.
func SnapshotDownloader(d model.Downloader) Snapshot {
	mappings := make([]model.PathMapping, len(d.PathMappings))
	copy(mappings, d.PathMappings)
	sort.Slice(mappings, func(i, j int) bool {
		if mappings[i].DownloaderPath != mappings[j].DownloaderPath {
			return mappings[i].DownloaderPath < mappings[j].DownloaderPath
		}
		return mappings[i].ArrflixPath < mappings[j].ArrflixPath
	})
	pm := make([]any, 0, len(mappings))
	for _, m := range mappings {
		pm = append(pm, map[string]any{"downloaderPath": m.DownloaderPath, "arrflixPath": m.ArrflixPath})
	}
	return Snapshot{
		"name":         d.Name,
		"type":         d.Type,
		"protocol":     d.Protocol,
		"url":          d.URL,
		"username":     str(d.Username),
		"password":     str(d.Password),
		"configJson":   rawJSON(d.ConfigJSON),
		"enabled":      d.Enabled,
		"default":      d.Default,
		"pathMappings": pm,
	}
}

// SnapshotLibrary is a library.
func SnapshotLibrary(l model.Library) Snapshot {
	return Snapshot{
		"name":     l.Name,
		"type":     l.Type,
		"rootPath": l.RootPath,
		"enabled":  l.Enabled,
		"default":  l.Default,
	}
}

// SnapshotQualityProfile is a quality profile with its format scores. Bins
// keep their stored order, because the engine ranks them best-first and a
// reorder is a real change. Indexers are a set and are sorted; gates keep
// their stored order; size overrides are sorted by bin and format scores by
// custom format id.
func SnapshotQualityProfile(p model.QualityProfile, formats []model.ProfileFormat) Snapshot {
	bins := make([]any, 0, len(p.Bins))
	for _, b := range p.Bins {
		bins = append(bins, binSnapshot(b))
	}

	indexerIDs := make([]string, 0, len(p.Indexers))
	for _, id := range p.Indexers {
		indexerIDs = append(indexerIDs, id.String())
	}
	sort.Strings(indexerIDs)
	indexers := make([]any, 0, len(indexerIDs))
	for _, id := range indexerIDs {
		indexers = append(indexers, id)
	}

	overrides := make([]model.QualityBinSize, len(p.SizeOverrides))
	copy(overrides, p.SizeOverrides)
	sort.Slice(overrides, func(i, j int) bool { return binLess(overrides[i].Bin, overrides[j].Bin) })
	sizes := make([]any, 0, len(overrides))
	for _, o := range overrides {
		sizes = append(sizes, map[string]any{
			"bin":       binSnapshot(o.Bin),
			"min":       o.Min,
			"preferred": o.Preferred,
			"max":       o.Max,
		})
	}

	scored := make([]model.ProfileFormat, len(formats))
	copy(scored, formats)
	sort.Slice(scored, func(i, j int) bool {
		return scored[i].CustomFormatID.String() < scored[j].CustomFormatID.String()
	})
	fs := make([]any, 0, len(scored))
	for _, f := range scored {
		fs = append(fs, map[string]any{"customFormatId": f.CustomFormatID.String(), "weight": int64(f.Weight)})
	}

	gates := rawJSON(p.Gates)
	if gates == nil {
		gates = []any{}
	}

	return Snapshot{
		"name":          p.Name,
		"domain":        p.Domain,
		"bins":          bins,
		"cutoff":        binSnapshot(p.Cutoff),
		"minSeeders":    int64(p.MinSeeders),
		"indexers":      indexers,
		"gates":         gates,
		"sizeOverrides": sizes,
		"formats":       fs,
	}
}

// SnapshotCustomFormat is a custom format.
func SnapshotCustomFormat(f model.CustomFormat) Snapshot {
	return Snapshot{
		"name":       f.Name,
		"domain":     f.Domain,
		"conditions": rawJSON(f.Conditions),
	}
}

// SnapshotTierBindings is the whole tier grid, keyed "<tier>/<domain>" with
// the bound profile's id. An empty grid is an empty snapshot, never nil.
func SnapshotTierBindings(bindings []model.TierBinding) Snapshot {
	grid := Snapshot{}
	for _, b := range bindings {
		grid[b.Tier+"/"+b.Domain] = b.ProfileID.String()
	}
	return grid
}

// SnapshotRoutingRule is a routing rule. Its position is left out: the order
// of rules is recorded only by the routing_rules.reordered event.
func SnapshotRoutingRule(r model.RoutingRule) Snapshot {
	return Snapshot{
		"name":           r.Name,
		"enabled":        r.Enabled,
		"conditions":     rawJSON(r.Conditions),
		"downloaderId":   uuidStr(r.DownloaderID),
		"libraryId":      uuidStr(r.LibraryID),
		"nameTemplateId": uuidStr(r.NameTemplateID),
		"saveTo":         str(r.SaveTo),
		"continue":       r.Continue,
	}
}

// SnapshotNameTemplate is a name template.
func SnapshotNameTemplate(t model.NameTemplate) Snapshot {
	return Snapshot{
		"name":                 t.Name,
		"type":                 t.Type,
		"template":             t.Template,
		"movieDirTemplate":     str(t.MovieDirTemplate),
		"seriesShowTemplate":   str(t.SeriesShowTemplate),
		"seriesSeasonTemplate": str(t.SeriesSeasonTemplate),
		"default":              t.Default,
	}
}

// SnapshotEmailProvider is the email provider.
func SnapshotEmailProvider(p model.EmailProvider) Snapshot {
	var port any
	if p.Port != nil {
		port = int64(*p.Port)
	}
	return Snapshot{
		"provider":      p.Provider,
		"fromAddress":   p.FromAddress,
		"fromName":      str(p.FromName),
		"replyTo":       str(p.ReplyTo),
		"host":          str(p.Host),
		"port":          port,
		"security":      str(p.Security),
		"auth":          p.Auth,
		"username":      str(p.Username),
		"password":      str(p.Password),
		"skipTlsVerify": p.SkipTLSVerify,
		"configJson":    rawJSON(p.ConfigJSON),
		"enabled":       p.Enabled,
	}
}

// SnapshotVAPIDConfig is the VAPID config.
func SnapshotVAPIDConfig(c model.VAPIDConfig) Snapshot {
	return Snapshot{
		"publicKey":  c.PublicKey,
		"privateKey": c.PrivateKey,
		"subject":    c.Subject,
	}
}

// SnapshotSetting is one setting's value. key is the setting's id: it picks
// the registry type the value is normalized to, so an int setting reads the
// same whether value came from Go (int, int64) or from JSON (float64).
func SnapshotSetting(key string, value any) Snapshot {
	if spec, ok := Registry[key]; ok && spec.Type == SettingInt {
		switch v := value.(type) {
		case int:
			value = int64(v)
		case float64:
			value = int64(v)
		}
	}
	return Snapshot{settingSecretField: value}
}

// SnapshotExample is one sample snapshot of a kind, for tests.
type SnapshotExample struct {
	Kind     Kind
	ID       string
	Snapshot Snapshot
}

// Snapshots holds one example per kind that has a snapshot function, built
// through that function, with every secret set to a value no other field
// holds. A kind with a writer adds its example here; the manifest test fails
// for a writable kind without one.
var Snapshots = []SnapshotExample{
	{Kind: KindDownloader, ID: "6f1f3c2a-0000-4000-8000-000000000001", Snapshot: SnapshotDownloader(model.Downloader{
		Name: "qBittorrent", Type: "qbittorrent", Protocol: "torrent", URL: "http://qbit:8080",
		Username: ptr("admin"), Password: ptr("example-downloader-secret"),
		ConfigJSON: json.RawMessage(`{"category":"arrflix"}`), Enabled: true, Default: true,
		PathMappings: []model.PathMapping{{DownloaderPath: "/downloads", ArrflixPath: "/data/downloads"}},
	})},
	{Kind: KindLibrary, ID: "6f1f3c2a-0000-4000-8000-000000000002", Snapshot: SnapshotLibrary(model.Library{
		Name: "Movies", Type: "movie", RootPath: "/data/movies", Enabled: true, Default: true,
	})},
	{Kind: KindEmailProvider, ID: "6f1f3c2a-0000-4000-8000-000000000003", Snapshot: SnapshotEmailProvider(model.EmailProvider{
		Provider: "smtp", FromAddress: "arrflix@example.test", FromName: ptr("Arrflix"),
		Host: ptr("smtp.example.test"), Port: ptr(587), Security: ptr("starttls"), Auth: true,
		Username: ptr("mailer"), Password: ptr("example-smtp-secret"), Enabled: true,
	})},
	{Kind: KindVAPIDConfig, ID: "6f1f3c2a-0000-4000-8000-000000000004", Snapshot: SnapshotVAPIDConfig(model.VAPIDConfig{
		PublicKey: "BExamplePublicKey", PrivateKey: "example-vapid-private-key", Subject: "mailto:admin@example.test",
	})},
	{Kind: KindSetting, ID: "tmdb.api_key", Snapshot: SnapshotSetting("tmdb.api_key", "example-tmdb-secret")},
	{Kind: KindQualityProfile, ID: "6f1f3c2a-0000-4000-8000-000000000005", Snapshot: SnapshotQualityProfile(model.QualityProfile{
		Name: "HD", Domain: "movie",
		Bins: []parsing.BinKey{
			{Source: parsing.SourceBluRay, Resolution: parsing.Res1080p},
			{Source: parsing.SourceWEBDL, Resolution: parsing.Res1080p},
		},
		Cutoff:     parsing.BinKey{Source: parsing.SourceBluRay, Resolution: parsing.Res1080p},
		MinSeeders: 5,
		Indexers:   []uuid.UUID{uuid.MustParse("6f1f3c2a-0000-4000-8000-000000000008")},
		Gates:      json.RawMessage(`[{"name":"no-cam","tree":{"op":"eq"}}]`),
		SizeOverrides: []model.QualityBinSize{
			{Bin: parsing.BinKey{Source: parsing.SourceWEBDL, Resolution: parsing.Res1080p}, Min: 1, Preferred: 2, Max: 3},
		},
	}, []model.ProfileFormat{{CustomFormatID: uuid.MustParse("6f1f3c2a-0000-4000-8000-000000000006"), Weight: 10}})},
	{Kind: KindCustomFormat, ID: "6f1f3c2a-0000-4000-8000-000000000006", Snapshot: SnapshotCustomFormat(model.CustomFormat{
		Name: "Repack/Proper", Domain: "movie", Conditions: json.RawMessage(`{"op":"eq"}`),
	})},
	{Kind: KindTierBindings, ID: "all", Snapshot: SnapshotTierBindings([]model.TierBinding{
		{Tier: "HD", Domain: "movie", ProfileID: uuid.MustParse("6f1f3c2a-0000-4000-8000-000000000005")},
	})},
	{Kind: KindRoutingRule, ID: "6f1f3c2a-0000-4000-8000-000000000009", Snapshot: SnapshotRoutingRule(model.RoutingRule{
		Name: "4K to the UHD library", Enabled: true, Position: 3,
		Conditions:     json.RawMessage(`{"op":"==","left":{"field":"release.resolution"},"right":{"value":"2160p"}}`),
		DownloaderID:   ptr(uuid.MustParse("6f1f3c2a-0000-4000-8000-000000000001")),
		LibraryID:      ptr(uuid.MustParse("6f1f3c2a-0000-4000-8000-000000000002")),
		NameTemplateID: ptr(uuid.MustParse("6f1f3c2a-0000-4000-8000-00000000000a")),
		SaveTo:         ptr("/data/downloads/uhd"),
		Continue:       true,
	})},
	{Kind: KindNameTemplate, ID: "6f1f3c2a-0000-4000-8000-00000000000a", Snapshot: SnapshotNameTemplate(model.NameTemplate{
		Name: "Movies", Type: "movie", Template: "{{.Media.CleanTitle}} ({{.Media.Year}})",
		MovieDirTemplate: ptr("{{.Media.CleanTitle}} ({{.Media.Year}})"), Default: true,
	})},
}

func binSnapshot(b parsing.BinKey) map[string]any {
	return map[string]any{
		"source":     string(b.Source),
		"resolution": string(b.Resolution),
		"modifier":   string(b.Modifier),
	}
}

func binLess(a, b parsing.BinKey) bool {
	if a.Source != b.Source {
		return a.Source < b.Source
	}
	if a.Resolution != b.Resolution {
		return a.Resolution < b.Resolution
	}
	return a.Modifier < b.Modifier
}

func uuidStr(p *uuid.UUID) any {
	if p == nil {
		return nil
	}
	return p.String()
}

func str(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

// rawJSON decodes a stored JSON column into plain values; empty is nil, and
// anything that doesn't decode is kept as its text.
func rawJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	return v
}

func ptr[T any](v T) *T { return &v }
