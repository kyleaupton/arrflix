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

// CreateRequestParams is the domain-shaped input for CreateRequest. Mirrors the
// writeable subset of model.Request (omits server-managed ID/timestamps and the
// spawn field set by SetRequestSpawned). The decision fields are optional: nil
// for a pending request, stamped on the auto-approve path (approved at birth
// with self-decided provenance).
type CreateRequestParams struct {
	RequestedBy  uuid.UUID
	TmdbID       int64
	Type         string
	Tier         string
	Status       string
	ScopeRule    string
	DecidedBy    *uuid.UUID
	DecidedAt    *time.Time
	DecisionAuto *bool
}

// toModelRequest translates a persistence-shaped dbgen.Request into the
// domain-shaped model.Request. SpawnedTrackingID and DecidedBy are nullable FKs,
// surfaced as *uuid.UUID; DecidedAt/DecisionAuto are nullable and surface as
// pointers directly.
func toModelRequest(row dbgen.Request) model.Request {
	return model.Request{
		ID:                uuidFromPgtype(row.ID),
		RequestedBy:       uuidFromPgtype(row.RequestedBy),
		TmdbID:            row.TmdbID,
		Type:              row.Type,
		Tier:              row.Tier,
		ScopeRule:         row.ScopeRule,
		Status:            row.Status,
		SpawnedTrackingID: uuidPtrFromPgtype(row.SpawnedTrackingID),
		DeniedReason:      row.DeniedReason,
		DecidedBy:         uuidPtrFromPgtype(row.DecidedBy),
		DecidedAt:         timePtrFromPgTimestamptz(row.DecidedAt),
		DecisionAuto:      row.DecisionAuto,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
	}
}

// toModelRequestFromListRow translates a ListRequests join row into model.Request,
// carrying the requester's username the plain toModelRequest can't (the bare row
// has no join). Same field mapping otherwise; RequesterName is set from the join.
func toModelRequestFromListRow(row dbgen.ListRequestsRow) model.Request {
	name := row.RequesterName
	return model.Request{
		ID:                uuidFromPgtype(row.ID),
		RequestedBy:       uuidFromPgtype(row.RequestedBy),
		TmdbID:            row.TmdbID,
		Type:              row.Type,
		Tier:              row.Tier,
		ScopeRule:         row.ScopeRule,
		Status:            row.Status,
		SpawnedTrackingID: uuidPtrFromPgtype(row.SpawnedTrackingID),
		DeniedReason:      row.DeniedReason,
		DecidedBy:         uuidPtrFromPgtype(row.DecidedBy),
		DecidedAt:         timePtrFromPgTimestamptz(row.DecidedAt),
		DecisionAuto:      row.DecisionAuto,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
		RequesterName:     &name,
	}
}

func (r *Repository) CreateRequest(ctx context.Context, params CreateRequestParams) (model.Request, error) {
	row, err := r.Q.CreateRequest(ctx, dbgen.CreateRequestParams{
		RequestedBy:  pgtypeFromUUID(params.RequestedBy),
		TmdbID:       params.TmdbID,
		Type:         params.Type,
		Tier:         params.Tier,
		Status:       params.Status,
		ScopeRule:    params.ScopeRule,
		DecidedBy:    pgtypeFromUUIDPtr(params.DecidedBy),
		DecidedAt:    pgTimestamptzFromTimePtr(params.DecidedAt),
		DecisionAuto: params.DecisionAuto,
	})
	if err != nil {
		return model.Request{}, apperrors.FromPg(err, "create request for tmdb id %d", params.TmdbID)
	}
	return toModelRequest(row), nil
}

func (r *Repository) GetRequest(ctx context.Context, id uuid.UUID) (model.Request, error) {
	row, err := r.Q.GetRequest(ctx, pgtypeFromUUID(id))
	if err != nil {
		return model.Request{}, apperrors.FromPg(err, "request %s not found", id)
	}
	return toModelRequest(row), nil
}

// ListRequestsByIDs returns the requests with the given IDs, in no particular
// order. IDs with no request are absent from the result.
func (r *Repository) ListRequestsByIDs(ctx context.Context, ids []uuid.UUID) ([]model.Request, error) {
	pgIDs := make([]pgtype.UUID, len(ids))
	for i, id := range ids {
		pgIDs[i] = pgtypeFromUUID(id)
	}
	rows, err := r.Q.ListRequestsByIDs(ctx, pgIDs)
	if err != nil {
		return nil, apperrors.FromPg(err, "list requests by id")
	}
	out := make([]model.Request, 0, len(rows))
	for _, row := range rows {
		out = append(out, toModelRequest(row))
	}
	return out, nil
}

// FindPendingRequestForUser returns the caller's still-pending request for a
// title (tmdb id + type). Returns a NotFound error when none exists — callers
// that treat "no pending request" as a normal state check the kind rather than
// propagating.
func (r *Repository) FindPendingRequestForUser(ctx context.Context, userID uuid.UUID, tmdbID int64, typ string) (model.Request, error) {
	row, err := r.Q.FindPendingRequestForUser(ctx, dbgen.FindPendingRequestForUserParams{
		RequestedBy: pgtypeFromUUID(userID),
		TmdbID:      tmdbID,
		Type:        typ,
	})
	if err != nil {
		return model.Request{}, apperrors.FromPg(err, "pending request for tmdb id %d (type %s)", tmdbID, typ)
	}
	return toModelRequest(row), nil
}

// FindLatestRequestForUser returns the caller's most recent request for a title
// (tmdb id + type) whatever its status. Returns a NotFound error when the user
// has never requested it — callers that treat "no request" as a normal state
// check the kind rather than propagating.
func (r *Repository) FindLatestRequestForUser(ctx context.Context, userID uuid.UUID, tmdbID int64, typ string) (model.Request, error) {
	row, err := r.Q.FindLatestRequestForUser(ctx, dbgen.FindLatestRequestForUserParams{
		RequestedBy: pgtypeFromUUID(userID),
		TmdbID:      tmdbID,
		Type:        typ,
	})
	if err != nil {
		return model.Request{}, apperrors.FromPg(err, "request for tmdb id %d (type %s)", tmdbID, typ)
	}
	return toModelRequest(row), nil
}

func (r *Repository) ListRequests(ctx context.Context) ([]model.Request, error) {
	rows, err := r.Q.ListRequests(ctx)
	if err != nil {
		return nil, apperrors.FromPg(err, "list requests")
	}
	out := make([]model.Request, 0, len(rows))
	for _, row := range rows {
		out = append(out, toModelRequestFromListRow(row))
	}
	return out, nil
}

// SetRequestApproved transitions a pending request to 'approved' and stamps the
// manual decision provenance (decided_by = the approver, decision_auto = false).
// The subsequent SetRequestSpawned leaves these fields intact, so a spawned
// request still carries who approved it. It is a compare-and-swap from
// 'pending': the bool reports whether it landed, false meaning the request had
// already left 'pending' (another decision won).
func (r *Repository) SetRequestApproved(ctx context.Context, id, approverID uuid.UUID) (model.Request, bool, error) {
	row, err := r.Q.SetRequestApproved(ctx, dbgen.SetRequestApprovedParams{
		ID:        pgtypeFromUUID(id),
		DecidedBy: pgtypeFromUUID(approverID),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return model.Request{}, false, nil
		}
		return model.Request{}, false, apperrors.FromPg(err, "mark request %s approved", id)
	}
	return toModelRequest(row), true, nil
}

func (r *Repository) SetRequestSpawned(ctx context.Context, id, trackingID uuid.UUID) (model.Request, error) {
	row, err := r.Q.SetRequestSpawned(ctx, dbgen.SetRequestSpawnedParams{
		ID:                pgtypeFromUUID(id),
		SpawnedTrackingID: pgtypeFromUUID(trackingID),
	})
	if err != nil {
		return model.Request{}, apperrors.FromPg(err, "mark request %s spawned", id)
	}
	return toModelRequest(row), nil
}

// SetRequestDenied transitions a pending request to 'denied' with an optional
// reason and stamps the manual decision provenance (decided_by = the denier).
// Like SetRequestApproved it is a compare-and-swap from 'pending': false means
// the request had already left 'pending'.
func (r *Repository) SetRequestDenied(ctx context.Context, id, approverID uuid.UUID, deniedReason *string) (model.Request, bool, error) {
	row, err := r.Q.SetRequestDenied(ctx, dbgen.SetRequestDeniedParams{
		ID:           pgtypeFromUUID(id),
		DeniedReason: deniedReason,
		DecidedBy:    pgtypeFromUUID(approverID),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return model.Request{}, false, nil
		}
		return model.Request{}, false, apperrors.FromPg(err, "mark request %s denied", id)
	}
	return toModelRequest(row), true, nil
}

// SetRequestCanceled transitions a request to 'canceled' and records who
// withdrew it (decided_by). decision_auto is left NULL — a cancel is a
// withdrawal, not an approve/deny decision. It is a compare-and-swap from
// fromStatuses: false means the request was in none of them.
func (r *Repository) SetRequestCanceled(ctx context.Context, id, cancellerID uuid.UUID, fromStatuses []string) (model.Request, bool, error) {
	row, err := r.Q.SetRequestCanceled(ctx, dbgen.SetRequestCanceledParams{
		ID:           pgtypeFromUUID(id),
		DecidedBy:    pgtypeFromUUID(cancellerID),
		FromStatuses: fromStatuses,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return model.Request{}, false, nil
		}
		return model.Request{}, false, apperrors.FromPg(err, "mark request %s canceled", id)
	}
	return toModelRequest(row), true, nil
}
