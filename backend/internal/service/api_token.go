package service

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/repo"
)

// APITokenPrefix starts every API token. The auth middleware routes a Bearer
// value with this prefix to the token path, and secret scanners use it to spot
// a leaked token.
const APITokenPrefix = "arrflix_pat_"

const (
	apiTokenSecretBytes = 32
	apiTokenNameMax     = 64
	// apiTokenIDHexLen is a UUID as lowercase hex with no dashes.
	apiTokenIDHexLen = 32
)

// APITokenExpiry is how long a new token lives.
type APITokenExpiry string

const (
	APITokenExpires30d   APITokenExpiry = "30d"
	APITokenExpires90d   APITokenExpiry = "90d"
	APITokenExpires1y    APITokenExpiry = "1y"
	APITokenExpiresNever APITokenExpiry = "never"
)

// at returns the expiry instant for a token created at now, nil for never.
// ok is false for an undeclared expiry.
func (e APITokenExpiry) at(now time.Time) (*time.Time, bool) {
	var t time.Time
	switch e {
	case APITokenExpires30d:
		t = now.AddDate(0, 0, 30)
	case APITokenExpires90d:
		t = now.AddDate(0, 0, 90)
	case APITokenExpires1y:
		t = now.AddDate(1, 0, 0)
	case APITokenExpiresNever, "":
		return nil, true
	default:
		return nil, false
	}
	return &t, true
}

// APITokenService owns API tokens: creating them, renaming, revoking, and
// authenticating a presented token. The wire token is
// "arrflix_pat_<id>_<secret>"; only sha256(secret) is stored.
//
// Every lifecycle change records its api_token.* event in the same
// transaction; if recording fails, the change rolls back.
type APITokenService struct {
	repo     *repo.Repository
	activity *ActivityService
	settings *SettingsService
}

func NewAPITokenService(r *repo.Repository, act *ActivityService, settings *SettingsService) *APITokenService {
	return &APITokenService{repo: r, activity: act, settings: settings}
}

// Create makes a token for userID and returns it with its full wire value,
// which is never available again. It is a Conflict while API access is off.
func (s *APITokenService) Create(ctx context.Context, userID uuid.UUID, name string, preset model.APITokenPreset, expiresIn APITokenExpiry) (model.APITokenCreated, error) {
	const op = "APITokenService.Create"

	on, err := s.settings.APITokensEnabled(ctx)
	if err != nil {
		return model.APITokenCreated{}, err
	}
	if !on {
		return model.APITokenCreated{}, apperrors.Conflictf("API access is turned off").Op(op)
	}

	name = strings.TrimSpace(name)
	var fields []apperrors.FieldError
	if f, ok := checkAPITokenName(name, "body.name"); !ok {
		fields = append(fields, f)
	}
	if !preset.Valid() {
		fields = append(fields, apperrors.Field("body.preset", "must be 'read_only', 'rules' or 'full'"))
	}
	expiresAt, ok := expiresIn.at(time.Now())
	if !ok {
		fields = append(fields, apperrors.Field("body.expiresIn", "must be '30d', '90d', '1y' or 'never'"))
	}
	if len(fields) > 0 {
		return model.APITokenCreated{}, apperrors.Validation("invalid api token", fields...).Op(op)
	}

	// Same shape as a refresh secret: 32 bytes from crypto/rand, base64url
	// without padding, and its sha256.
	secret, hash, err := newRefreshSecret()
	if err != nil {
		return model.APITokenCreated{}, apperrors.Internalf("generate token secret: %v", err).Op(op)
	}

	var tok model.APIToken
	err = s.repo.InTx(ctx, func(tx *repo.Repository) error {
		user, err := tx.GetUserByID(ctx, userID)
		if err != nil {
			return err
		}
		tok, err = tx.CreateAPIToken(ctx, repo.CreateAPITokenParams{
			UserID:     userID,
			Name:       name,
			Preset:     preset,
			SecretHash: hash,
			ExpiresAt:  expiresAt,
		})
		if err != nil {
			return err
		}
		return s.activity.Record(ctx, tx, activity.APITokenCreated{
			UserID:    userID,
			Username:  user.Username,
			TokenID:   tok.ID,
			Name:      tok.Name,
			Preset:    tok.Preset,
			ExpiresAt: tok.ExpiresAt,
		})
	})
	if err != nil {
		return model.APITokenCreated{}, err
	}
	return model.APITokenCreated{APIToken: tok, Token: formatAPIToken(tok.ID, secret)}, nil
}

// List returns the user's tokens, newest first: active ones, plus revoked and
// expired ones until they are swept.
func (s *APITokenService) List(ctx context.Context, userID uuid.UUID) ([]model.APIToken, error) {
	if _, err := s.repo.GetUserByID(ctx, userID); err != nil {
		return nil, err
	}
	return s.repo.ListAPITokensByUser(ctx, userID)
}

// Rename changes the name of one of userID's tokens. Another user's token is
// NotFound. Renaming to the current name changes and records nothing.
func (s *APITokenService) Rename(ctx context.Context, userID, tokenID uuid.UUID, name string) (model.APIToken, error) {
	const op = "APITokenService.Rename"
	name = strings.TrimSpace(name)
	if f, ok := checkAPITokenName(name, "body.name"); !ok {
		return model.APIToken{}, apperrors.Validation("invalid api token", f).Op(op)
	}

	var out model.APIToken
	err := s.repo.InTx(ctx, func(tx *repo.Repository) error {
		before, err := tx.GetAPITokenForUserForUpdate(ctx, userID, tokenID)
		if err != nil {
			return err
		}
		if before.Name == name {
			out = before
			return nil
		}
		out, err = tx.RenameAPIToken(ctx, tokenID, name)
		if err != nil {
			return err
		}
		user, err := tx.GetUserByID(ctx, userID)
		if err != nil {
			return err
		}
		return s.activity.Record(ctx, tx, activity.APITokenRenamed{
			UserID:   userID,
			Username: user.Username,
			TokenID:  tokenID,
			Before:   before.Name,
			After:    name,
		})
	})
	return out, err
}

// Revoke revokes one of ownerID's tokens. A token that isn't the owner's is
// NotFound; one already revoked or expired succeeds and records nothing. When
// the caller isn't the owner, the event's reason is admin.
func (s *APITokenService) Revoke(ctx context.Context, ownerID, tokenID uuid.UUID) error {
	return s.repo.InTx(ctx, func(tx *repo.Repository) error {
		if _, err := tx.GetAPITokenForUserForUpdate(ctx, ownerID, tokenID); err != nil {
			return err
		}
		ended, err := tx.RevokeActiveAPITokens(ctx, ownerID, []uuid.UUID{tokenID})
		if err != nil {
			return err
		}
		return s.recordRevoked(ctx, tx, ownerID, ended, activity.APITokenRevokeSingle)
	})
}

// RevokeAll revokes every active token ownerID has, recording one event for
// all of them (none when there were none). When the caller isn't the owner,
// the event's reason is admin.
func (s *APITokenService) RevokeAll(ctx context.Context, ownerID uuid.UUID) error {
	return s.repo.InTx(ctx, func(tx *repo.Repository) error {
		if _, err := tx.GetUserByID(ctx, ownerID); err != nil {
			return err
		}
		ended, err := tx.RevokeActiveAPITokens(ctx, ownerID, nil)
		if err != nil {
			return err
		}
		return s.recordRevoked(ctx, tx, ownerID, ended, activity.APITokenRevokeAll)
	})
}

// recordRevoked records api_token.revoked for the tokens of ownerID that
// ended. ownReason applies when the caller is the owner; anyone else revoking
// them is reason admin.
func (s *APITokenService) recordRevoked(ctx context.Context, tx *repo.Repository, ownerID uuid.UUID, ended []uuid.UUID, ownReason activity.APITokenRevokeReason) error {
	if len(ended) == 0 {
		return nil
	}
	reason := ownReason
	if p, ok := principal.From(ctx); !ok || p.UserID == nil || *p.UserID != ownerID {
		reason = activity.APITokenRevokeAdmin
	}
	user, err := tx.GetUserByID(ctx, ownerID)
	if err != nil {
		return err
	}
	return s.activity.Record(ctx, tx, activity.APITokenRevoked{
		UserID:   ownerID,
		Username: user.Username,
		TokenIDs: ended,
		Reason:   reason,
	})
}

// Authenticate checks a presented token, in this order: its format, the API
// access setting, that the token exists and the secret matches, that it is
// neither revoked nor expired, and that its user is active. Every refusal is
// Unauthenticated with the reason as detail.
//
// tokenID is the id parsed from the token whenever it was well-formed, even
// when authentication fails, so the caller can log which token was refused.
func (s *APITokenService) Authenticate(ctx context.Context, raw string) (userID, tokenID uuid.UUID, err error) {
	const op = "APITokenService.Authenticate"

	id, secret, ok := parseAPIToken(raw)
	if !ok {
		return uuid.Nil, uuid.Nil, apperrors.Unauthenticatedf("invalid token").Op(op)
	}

	on, err := s.settings.APITokensEnabled(ctx)
	if err != nil {
		return uuid.Nil, id, err
	}
	if !on {
		return uuid.Nil, id, apperrors.Unauthenticatedf("API tokens are disabled").Op(op)
	}

	tok, found, err := s.repo.GetAPIToken(ctx, id)
	if err != nil {
		return uuid.Nil, id, err
	}
	if !found || subtle.ConstantTimeCompare(hashSecret(secret), tok.SecretHash) != 1 {
		return uuid.Nil, id, apperrors.Unauthenticatedf("invalid token").Op(op)
	}
	switch model.APITokenStatusAt(tok, time.Now()) {
	case model.APITokenRevoked:
		return uuid.Nil, id, apperrors.Unauthenticatedf("token revoked").Op(op)
	case model.APITokenExpired:
		return uuid.Nil, id, apperrors.Unauthenticatedf("token expired").Op(op)
	}

	user, err := s.repo.GetUserByID(ctx, tok.UserID)
	if err != nil {
		return uuid.Nil, id, err
	}
	if !user.IsActive {
		return uuid.Nil, id, apperrors.Unauthenticatedf("account disabled").Op(op)
	}
	return tok.UserID, id, nil
}

// TouchLastUsed records that the token was just used, at most once a minute.
func (s *APITokenService) TouchLastUsed(ctx context.Context, tokenID uuid.UUID) error {
	return s.repo.TouchAPITokenLastUsed(ctx, tokenID)
}

// SweepTerminal deletes tokens that have been revoked or expired for longer
// than retention, and returns how many it deleted. Active tokens are never
// touched.
func (s *APITokenService) SweepTerminal(ctx context.Context, retention time.Duration) (int64, error) {
	return s.repo.SweepTerminalAPITokens(ctx, time.Now().Add(-retention))
}

// checkAPITokenName validates a trimmed token name: 1 to 64 characters.
func checkAPITokenName(name, location string) (apperrors.FieldError, bool) {
	if n := utf8.RuneCountInString(name); n < 1 || n > apiTokenNameMax {
		return apperrors.Field(location, "must be 1 to 64 characters"), false
	}
	return apperrors.FieldError{}, true
}

// formatAPIToken builds the wire token: the prefix, the id as 32 lowercase hex
// characters, an underscore, and the base64url secret.
func formatAPIToken(id uuid.UUID, secret string) string {
	return APITokenPrefix + hex.EncodeToString(id[:]) + "_" + secret
}

// parseAPIToken splits a wire token into its id and secret. The id has a fixed
// length, so an underscore inside the base64url secret is never ambiguous.
func parseAPIToken(raw string) (uuid.UUID, string, bool) {
	rest, ok := strings.CutPrefix(raw, APITokenPrefix)
	if !ok || len(rest) < apiTokenIDHexLen+2 || rest[apiTokenIDHexLen] != '_' {
		return uuid.Nil, "", false
	}
	idHex, secret := rest[:apiTokenIDHexLen], rest[apiTokenIDHexLen+1:]
	var id uuid.UUID
	if n, err := hex.Decode(id[:], []byte(idHex)); err != nil || n != len(id) || idHex != strings.ToLower(idHex) {
		return uuid.Nil, "", false
	}
	if b, err := base64.RawURLEncoding.DecodeString(secret); err != nil || len(b) != apiTokenSecretBytes {
		return uuid.Nil, "", false
	}
	return id, secret, true
}
