package activity

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
)

// API token lifecycle kinds. The token's owner is the primary subject and the
// tokens concerned are related subjects; the actor is whoever made the change,
// which for an admin revoking someone else's tokens is the admin. Each use of a
// token is not recorded: what a token does is its own event, attributed to it.
const (
	KindAPITokenCreated = "api_token.created"
	KindAPITokenRenamed = "api_token.renamed"
	KindAPITokenRevoked = "api_token.revoked"
)

// APITokenRevokeReason says why tokens were revoked.
type APITokenRevokeReason string

const (
	// APITokenRevokeSingle: the owner revoked one token.
	APITokenRevokeSingle APITokenRevokeReason = "single"
	// APITokenRevokeAll: the owner revoked all their tokens.
	APITokenRevokeAll APITokenRevokeReason = "all"
	// APITokenRevokeAdmin: another user revoked the owner's tokens.
	APITokenRevokeAdmin APITokenRevokeReason = "admin"
)

func tokenSubjects(userID uuid.UUID, tokenIDs ...uuid.UUID) []model.ActivitySubject {
	out := make([]model.ActivitySubject, 0, 1+len(tokenIDs))
	out = append(out, Primary(SubjectUser, ID(userID)))
	for _, id := range tokenIDs {
		out = append(out, Related(SubjectAPIToken, ID(id)))
	}
	return out
}

// APITokenCreated records a user creating an API token.
type APITokenCreated struct {
	UserID    uuid.UUID
	Username  string
	TokenID   uuid.UUID
	Name      string
	Preset    model.APITokenPreset
	ExpiresAt *time.Time
}

func (APITokenCreated) Kind() string                 { return KindAPITokenCreated }
func (APITokenCreated) Retention() Retention         { return RetentionForever }
func (APITokenCreated) Evidence() *model.EvidenceRef { return nil }
func (e APITokenCreated) Summary() string {
	return fmt.Sprintf("%s created API token %q (%s)", e.Username, e.Name, e.Preset)
}
func (e APITokenCreated) Subjects() []model.ActivitySubject {
	return tokenSubjects(e.UserID, e.TokenID)
}
func (e APITokenCreated) Data() any {
	return struct {
		Name      string               `json:"name"`
		Preset    model.APITokenPreset `json:"preset"`
		ExpiresAt *time.Time           `json:"expiresAt"`
	}{e.Name, e.Preset, e.ExpiresAt}
}

// APITokenRenamed records an API token's name changing.
type APITokenRenamed struct {
	UserID   uuid.UUID
	Username string
	TokenID  uuid.UUID
	Before   string
	After    string
}

func (APITokenRenamed) Kind() string                 { return KindAPITokenRenamed }
func (APITokenRenamed) Retention() Retention         { return RetentionForever }
func (APITokenRenamed) Evidence() *model.EvidenceRef { return nil }
func (e APITokenRenamed) Summary() string {
	return fmt.Sprintf("%s renamed API token %q to %q", e.Username, e.Before, e.After)
}
func (e APITokenRenamed) Subjects() []model.ActivitySubject {
	return tokenSubjects(e.UserID, e.TokenID)
}
func (e APITokenRenamed) Data() any {
	return struct {
		Before string `json:"before"`
		After  string `json:"after"`
	}{e.Before, e.After}
}

// APITokenRevoked records one or more of a user's API tokens being revoked.
// TokenIDs lists every token that was revoked; a revoke that ends none records
// nothing.
type APITokenRevoked struct {
	UserID   uuid.UUID
	Username string
	TokenIDs []uuid.UUID
	Reason   APITokenRevokeReason
}

func (APITokenRevoked) Kind() string                 { return KindAPITokenRevoked }
func (APITokenRevoked) Retention() Retention         { return RetentionForever }
func (APITokenRevoked) Evidence() *model.EvidenceRef { return nil }
func (e APITokenRevoked) Summary() string {
	if len(e.TokenIDs) == 1 {
		return fmt.Sprintf("An API token of %s was revoked (%s)", e.Username, e.Reason)
	}
	return fmt.Sprintf("%d API tokens of %s were revoked (%s)", len(e.TokenIDs), e.Username, e.Reason)
}
func (e APITokenRevoked) Subjects() []model.ActivitySubject {
	return tokenSubjects(e.UserID, e.TokenIDs...)
}
func (e APITokenRevoked) Data() any {
	return struct {
		Reason APITokenRevokeReason `json:"reason"`
	}{e.Reason}
}

func init() {
	Registered = append(Registered,
		APITokenCreated{Preset: model.APITokenPresetFull},
		APITokenRenamed{},
		APITokenRevoked{TokenIDs: []uuid.UUID{uuid.Nil}, Reason: APITokenRevokeSingle},
	)
}
