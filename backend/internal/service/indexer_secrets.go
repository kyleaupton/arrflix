package service

import (
	"strings"

	"golift.io/starr"
	"golift.io/starr/prowlarr"
)

// indexerSecretMask stands in for a secret indexer setting on the wire. It is
// the string Prowlarr itself uses for the fields it marks private, so a form
// that round-trips either kind of mask behaves the same.
const indexerSecretMask = "********"

// cardigannImplementation is Prowlarr's implementation name for indexers
// driven by a Cardigann YAML definition.
const cardigannImplementation = "Cardigann"

// torrentRSSImplementation is Prowlarr's implementation name for the Torrent
// RSS Feed indexer, whose feed URL usually embeds the user's passkey.
const torrentRSSImplementation = "TorrentRssIndexer"

// builtinSecretFields are settings of built-in indexers that Prowlarr 2.3.0
// declares with no privacy on at least one indexer, so it returns them in
// clear (e.g. MyAnonamouse mamId, SceneHD passkey, SpeedApp apiKey, Libble
// twoFactorAuthCode, Newznab/Torznab additionalParameters, Torrent RSS
// cookie). Fields Prowlarr does mark private come back as the mask already.
var builtinSecretFields = map[string]bool{
	"mamId":                true,
	"passkey":              true,
	"cookie":               true,
	"apiKey":               true,
	"twoFactorAuthCode":    true,
	"additionalParameters": true,
}

// isIndexerSecret reports whether f is a setting of an indexer with the given
// implementation whose value must not leave Arrflix. Empty values and values
// already masked are left alone.
//
// Cardigann: Prowlarr maps a definition's settings (MapCardigannField) with
// no privacy and returns their stored values in clear. Definitions keep
// passwords in `password` settings and API keys, passkeys, cookies and 2FA
// codes in plain `text` ones (a `textbox` on the wire), so every password or
// textbox setting is a secret except the username. definitionFile and the
// dotted base settings (baseSettings.*, torrentBaseSettings.*) come from
// Prowlarr's own settings classes, not the definition, and hold no secret.
//
// Built-in indexers: the fields in builtinSecretFields, plus baseUrl on the
// Torrent RSS Feed indexer only. Other indexers' baseUrl is a public site
// address and stays visible.
func isIndexerSecret(implementation string, f *starr.FieldOutput) bool {
	if f == nil {
		return false
	}
	v, ok := f.Value.(string)
	if !ok || v == "" || v == indexerSecretMask {
		return false
	}
	if implementation == cardigannImplementation {
		if f.Type != "password" && f.Type != "textbox" {
			return false
		}
		return f.Name != "username" && f.Name != "definitionFile" && !strings.Contains(f.Name, ".")
	}
	if implementation == torrentRSSImplementation && f.Name == "baseUrl" {
		return true
	}
	return builtinSecretFields[f.Name]
}

// maskIndexerSecrets replaces each secret in ix with the mask, in
// place. ix must be a fresh read: it is never forwarded to Prowlarr after.
func maskIndexerSecrets(ix *prowlarr.IndexerOutput) {
	if ix == nil {
		return
	}
	for _, f := range ix.Fields {
		if isIndexerSecret(ix.Implementation, f) {
			f.Value = indexerSecretMask
		}
	}
}

func isMaskedField(f *starr.FieldInput) bool {
	if f == nil {
		return false
	}
	v, ok := f.Value.(string)
	return ok && v == indexerSecretMask
}

// restoreSecrets replaces each field input carries as the mask with the
// value stored holds for the same field name. A field stored doesn't have
// keeps the mask, which Prowlarr treats as "unchanged" for its own private
// fields.
func restoreSecrets(input *prowlarr.IndexerInput, stored *prowlarr.IndexerOutput) {
	if stored == nil {
		return
	}
	byName := make(map[string]any, len(stored.Fields))
	for _, f := range stored.Fields {
		if f != nil {
			byName[f.Name] = f.Value
		}
	}
	for _, f := range input.Fields {
		if !isMaskedField(f) {
			continue
		}
		if v, ok := byName[f.Name]; ok {
			f.Value = v
		}
	}
}
