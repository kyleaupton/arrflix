package configmanifest

import (
	"encoding/json"
	"sort"

	"github.com/kyleaupton/arrflix/internal/model"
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
