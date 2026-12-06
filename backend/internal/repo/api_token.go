package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	dbgen "github.com/kyleaupton/arrflix/internal/db/sqlc"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

func toModelAPIToken(row dbgen.ApiToken) model.APIToken {
	t := model.APIToken{
		ID:         uuidFromPgtype(row.ID),
		UserID:     uuidFromPgtype(row.UserID),
		Name:       row.Name,
		Preset:     model.APITokenPreset(row.Preset),
		SecretHash: row.SecretHash,
		CreatedAt:  row.CreatedAt,
		LastUsedAt: timePtrFromPgTimestamptz(row.LastUsedAt),
		ExpiresAt:  timePtrFromPgTimestamptz(row.ExpiresAt),
		RevokedAt:  timePtrFromPgTimestamptz(row.RevokedAt),
	}
	t.Status = model.APITokenStatusAt(t, time.Now())
	return t
}

// CreateAPITokenParams is the input for CreateAPIToken. The secret hash and
// expiry are computed by the service; a nil ExpiresAt never expires.
type CreateAPITokenParams struct {
	UserID     uuid.UUID
	Name       string
	Preset     model.APITokenPreset
	SecretHash []byte
	ExpiresAt  *time.Time
}

func (r *Repository) CreateAPIToken(ctx context.Context, p CreateAPITokenParams) (model.APIToken, error) {
	row, err := r.Q.CreateAPIToken(ctx, dbgen.CreateAPITokenParams{
		UserID:     pgtypeFromUUID(p.UserID),
		Name:       p.Name,
		Preset:     string(p.Preset),
		SecretHash: p.SecretHash,
		ExpiresAt:  pgTimestamptzFromTimePtr(p.ExpiresAt),
	})
	if err != nil {
		return model.APIToken{}, apperrors.FromPg(err, "create api token for user %s", p.UserID)
	}
	return toModelAPIToken(row), nil
}

// GetAPIToken loads a token by id in any state. The bool reports existence:
// the middleware maps a missing token to Unauthenticated, and activity
// attribution to an empty label, so absence is not an error.
func (r *Repository) GetAPIToken(ctx context.Context, id uuid.UUID) (model.APIToken, bool, error) {
	row, err := r.Q.GetAPIToken(ctx, pgtypeFromUUID(id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return model.APIToken{}, false, nil
		}
		return model.APIToken{}, false, apperrors.FromPg(err, "get api token %s", id)
	}
	return toModelAPIToken(row), true, nil
}

// GetAPITokenForUserForUpdate loads and locks one of userID's tokens. A token
// that doesn't exist or belongs to someone else is NotFound.
func (r *Repository) GetAPITokenForUserForUpdate(ctx context.Context, userID, id uuid.UUID) (model.APIToken, error) {
	row, err := r.Q.GetAPITokenForUserForUpdate(ctx, dbgen.GetAPITokenForUserForUpdateParams{
		ID:     pgtypeFromUUID(id),
		UserID: pgtypeFromUUID(userID),
	})
	if err != nil {
		return model.APIToken{}, apperrors.FromPg(err, "api token %s not found", id)
	}
	return toModelAPIToken(row), nil
}

// ListAPITokensByUser returns every token the user has, newest first,
// including revoked and expired tokens not yet swept.
func (r *Repository) ListAPITokensByUser(ctx context.Context, userID uuid.UUID) ([]model.APIToken, error) {
	rows, err := r.Q.ListAPITokensByUser(ctx, pgtypeFromUUID(userID))
	if err != nil {
		return nil, apperrors.FromPg(err, "list api tokens for user %s", userID)
	}
	out := make([]model.APIToken, 0, len(rows))
	for _, row := range rows {
		out = append(out, toModelAPIToken(row))
	}
	return out, nil
}

func (r *Repository) RenameAPIToken(ctx context.Context, id uuid.UUID, name string) (model.APIToken, error) {
	row, err := r.Q.RenameAPIToken(ctx, dbgen.RenameAPITokenParams{ID: pgtypeFromUUID(id), Name: name})
	if err != nil {
		return model.APIToken{}, apperrors.FromPg(err, "rename api token %s", id)
	}
	return toModelAPIToken(row), nil
}

// RevokeActiveAPITokens revokes userID's active tokens among ids, or all of
// them when ids is nil, and returns the ids it ended.
func (r *Repository) RevokeActiveAPITokens(ctx context.Context, userID uuid.UUID, ids []uuid.UUID) ([]uuid.UUID, error) {
	var pgIDs []pgtype.UUID
	if ids != nil {
		pgIDs = make([]pgtype.UUID, 0, len(ids))
		for _, id := range ids {
			pgIDs = append(pgIDs, pgtypeFromUUID(id))
		}
	}
	rows, err := r.Q.RevokeActiveAPITokens(ctx, dbgen.RevokeActiveAPITokensParams{
		UserID: pgtypeFromUUID(userID),
		Ids:    pgIDs,
	})
	if err != nil {
		return nil, apperrors.FromPg(err, "revoke api tokens for user %s", userID)
	}
	return uuidsFromPgtype(rows), nil
}

// TouchAPITokenLastUsed sets last_used_at to now unless it was set within the
// last minute.
func (r *Repository) TouchAPITokenLastUsed(ctx context.Context, id uuid.UUID) error {
	if err := r.Q.TouchAPITokenLastUsed(ctx, pgtypeFromUUID(id)); err != nil {
		return apperrors.FromPg(err, "touch api token %s", id)
	}
	return nil
}

// SweepTerminalAPITokens deletes tokens revoked or expired before the cutoff
// and returns how many it deleted.
func (r *Repository) SweepTerminalAPITokens(ctx context.Context, before time.Time) (int64, error) {
	n, err := r.Q.DeleteTerminalAPITokens(ctx, pgtype.Timestamptz{Time: before, Valid: true})
	if err != nil {
		return 0, apperrors.FromPg(err, "sweep terminal api tokens")
	}
	return n, nil
}
