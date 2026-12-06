package model

import (
	"time"

	"github.com/google/uuid"
)

// APITokenPreset names the key set a token is limited to. The sets themselves
// are defined in code (authz.PresetKeys), so a new permission key joins the
// right preset without touching stored tokens.
type APITokenPreset string

const (
	APITokenPresetReadOnly APITokenPreset = "read_only"
	APITokenPresetRules    APITokenPreset = "rules"
	APITokenPresetFull     APITokenPreset = "full"
)

// Valid reports whether p is a declared preset.
func (p APITokenPreset) Valid() bool {
	return p == APITokenPresetReadOnly || p == APITokenPresetRules || p == APITokenPresetFull
}

// APITokenStatus is a token's state as of when it was read.
type APITokenStatus string

const (
	APITokenActive  APITokenStatus = "active"
	APITokenExpired APITokenStatus = "expired"
	APITokenRevoked APITokenStatus = "revoked"
)

// APIToken is an api_token row: a credential a user created for an agent or
// script. SecretHash is sha256 of the token's secret and never reaches the
// wire; the full token is returned once, at creation (APITokenCreated).
type APIToken struct {
	ID         uuid.UUID      `json:"id"`
	UserID     uuid.UUID      `json:"-"`
	Name       string         `json:"name"`
	Preset     APITokenPreset `json:"preset" enum:"read_only,rules,full"`
	SecretHash []byte         `json:"-"`
	CreatedAt  time.Time      `json:"createdAt"`
	LastUsedAt *time.Time     `json:"lastUsedAt"`
	// ExpiresAt is nil for a token that never expires.
	ExpiresAt *time.Time     `json:"expiresAt"`
	RevokedAt *time.Time     `json:"revokedAt"`
	Status    APITokenStatus `json:"status" enum:"active,expired,revoked"`
}

// APITokenStatusAt is t's state at now. Revoked wins over expired.
//
// It is a function rather than a method because APITokenCreated embeds
// APIToken, and huma can't build a schema for an embedded type with methods.
func APITokenStatusAt(t APIToken, now time.Time) APITokenStatus {
	switch {
	case t.RevokedAt != nil:
		return APITokenRevoked
	case t.ExpiresAt != nil && !now.Before(*t.ExpiresAt):
		return APITokenExpired
	default:
		return APITokenActive
	}
}

// APITokenCreated is a newly created token with its full wire value, which is
// shown this once and never again.
type APITokenCreated struct {
	APIToken
	Token string `json:"token" doc:"The full token, arrflix_pat_<id>_<secret>. Shown only in this response."`
}
