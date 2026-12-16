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

// isCardigannSecret reports whether f is a setting of a Cardigann indexer
// whose value must not leave Arrflix.
//
// Prowlarr masks the fields built-in indexers mark private, but it maps a
// Cardigann definition's settings (MapCardigannField) with no privacy and
// returns their stored values in clear. Definitions keep passwords in
// `password` settings and API keys, passkeys, cookies and 2FA codes in plain
// `text` ones (a `textbox` on the wire), so every non-empty password or
// textbox setting is a secret except the username. definitionFile and the
// dotted base settings (baseSettings.*, torrentBaseSettings.*) come from
// Prowlarr's own settings classes, not the definition, and hold no secret.
func isCardigannSecret(implementation string, f *starr.FieldOutput) bool {
	if implementation != cardigannImplementation || f == nil {
		return false
	}
	if f.Type != "password" && f.Type != "textbox" {
		return false
	}
	if f.Name == "username" || f.Name == "definitionFile" || strings.Contains(f.Name, ".") {
		return false
	}
	v, ok := f.Value.(string)
	return ok && v != "" && v != indexerSecretMask
}

// maskIndexerSecrets replaces each Cardigann secret in ix with the mask, in
// place. ix must be a fresh read: it is never forwarded to Prowlarr after.
func maskIndexerSecrets(ix *prowlarr.IndexerOutput) {
	if ix == nil {
		return
	}
	for _, f := range ix.Fields {
		if isCardigannSecret(ix.Implementation, f) {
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
