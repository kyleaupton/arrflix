package repo

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	dbgen "github.com/kyleaupton/arrflix/internal/db/sqlc"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

// toModelOutbox translates the persistence-shaped dbgen.NotificationOutbox into
// the domain-shaped model.NotificationOutbox. Nullable columns collapse to
// pointers; the JSONB payload passes through as json.RawMessage.
func toModelOutbox(row dbgen.NotificationOutbox) model.NotificationOutbox {
	return model.NotificationOutbox{
		ID:              uuidFromPgtype(row.ID),
		EventType:       row.EventType,
		Audience:        row.Audience,
		RecipientUserID: uuidPtrFromPgtype(row.RecipientUserID),
		RecipientEmail:  row.RecipientEmail,
		Channel:         row.Channel,
		Payload:         json.RawMessage(row.Payload),
		DedupKey:        row.DedupKey,
		Transactional:   row.Transactional,
		Status:          row.Status,
		Attempts:        row.Attempts,
		NextAttemptAt:   row.NextAttemptAt,
		LastError:       row.LastError,
		CreatedAt:       row.CreatedAt,
		ClaimedAt:       timePtrFromPgTimestamptz(row.ClaimedAt),
		DeliveredAt:     timePtrFromPgTimestamptz(row.DeliveredAt),
		ReadAt:          timePtrFromPgTimestamptz(row.ReadAt),
		ResolvedAt:      timePtrFromPgTimestamptz(row.ResolvedAt),
	}
}

// toModelPreference translates the persistence-shaped dbgen.NotificationPreference
// into the domain-shaped model.NotificationPreference.
func toModelPreference(row dbgen.NotificationPreference) model.NotificationPreference {
	return model.NotificationPreference{
		UserID:     uuidFromPgtype(row.UserID),
		Bundle:     row.Bundle,
		Subscribed: row.Subscribed,
		Email:      row.Email,
		Push:       row.Push,
		CreatedAt:  row.CreatedAt,
		UpdatedAt:  row.UpdatedAt,
	}
}

// EnqueueOutboxParams is the domain-shaped input for EnqueueOutbox. Mirrors the
// producer-supplied subset of a notification_outbox row; status, attempts, and
// timestamps take their column defaults. RecipientUserID and RecipientEmail are
// mutually exclusive — a user row or a literal-address transactional row.
type EnqueueOutboxParams struct {
	EventType       string
	Audience        string
	RecipientUserID *uuid.UUID
	RecipientEmail  *string
	Channel         string
	Payload         json.RawMessage
	DedupKey        *string
	Transactional   bool
}

func (r *Repository) EnqueueOutbox(ctx context.Context, params EnqueueOutboxParams) (model.NotificationOutbox, error) {
	row, err := r.Q.EnqueueOutbox(ctx, dbgen.EnqueueOutboxParams{
		EventType:       params.EventType,
		Audience:        params.Audience,
		RecipientUserID: pgtypeFromUUIDPtr(params.RecipientUserID),
		RecipientEmail:  params.RecipientEmail,
		Channel:         params.Channel,
		Payload:         []byte(params.Payload),
		DedupKey:        params.DedupKey,
		Transactional:   params.Transactional,
	})
	if err != nil {
		return model.NotificationOutbox{}, apperrors.FromPg(err, "enqueue %q notification", params.EventType)
	}
	return toModelOutbox(row), nil
}

func (r *Repository) ListDueOutbox(ctx context.Context, batchSize int32) ([]model.NotificationOutbox, error) {
	rows, err := r.Q.ListDueOutbox(ctx, batchSize)
	if err != nil {
		return nil, apperrors.FromPg(err, "list due notifications")
	}
	out := make([]model.NotificationOutbox, 0, len(rows))
	for _, row := range rows {
		out = append(out, toModelOutbox(row))
	}
	return out, nil
}

func (r *Repository) MarkOutboxDelivering(ctx context.Context, id uuid.UUID) (model.NotificationOutbox, error) {
	row, err := r.Q.MarkOutboxDelivering(ctx, pgtypeFromUUID(id))
	if err != nil {
		return model.NotificationOutbox{}, apperrors.FromPg(err, "notification %s not found", id)
	}
	return toModelOutbox(row), nil
}

func (r *Repository) MarkOutboxDelivered(ctx context.Context, id uuid.UUID) (model.NotificationOutbox, error) {
	row, err := r.Q.MarkOutboxDelivered(ctx, pgtypeFromUUID(id))
	if err != nil {
		return model.NotificationOutbox{}, apperrors.FromPg(err, "notification %s not found", id)
	}
	return toModelOutbox(row), nil
}

// MarkOutboxAwaitingConfig parks a queued row awaiting channel configuration.
// A missing row (already claimed elsewhere) surfaces as NotFound, which the
// worker treats as "another worker beat me to it" and skips.
func (r *Repository) MarkOutboxAwaitingConfig(ctx context.Context, id uuid.UUID) (model.NotificationOutbox, error) {
	row, err := r.Q.MarkOutboxAwaitingConfig(ctx, pgtypeFromUUID(id))
	if err != nil {
		return model.NotificationOutbox{}, apperrors.FromPg(err, "notification %s not found", id)
	}
	return toModelOutbox(row), nil
}

// ReclaimStaleDelivering returns rows wedged in 'delivering' since before
// staleBefore to the queue, stamping lastError as the reason. The crash-window
// reaper's entry point; the reclaimed rows are returned so the worker can log
// what it healed.
func (r *Repository) ReclaimStaleDelivering(ctx context.Context, staleBefore time.Time, lastError string) ([]model.NotificationOutbox, error) {
	rows, err := r.Q.ReclaimStaleDelivering(ctx, dbgen.ReclaimStaleDeliveringParams{
		LastError:   &lastError,
		StaleBefore: pgTimestamptzFromTimePtr(&staleBefore),
	})
	if err != nil {
		return nil, apperrors.FromPg(err, "reclaim stale delivering notifications")
	}
	out := make([]model.NotificationOutbox, 0, len(rows))
	for _, row := range rows {
		out = append(out, toModelOutbox(row))
	}
	return out, nil
}

// RequeueAwaitingConfig returns awaiting_config rows parked since `since` to the
// queue and reports how many were requeued.
func (r *Repository) RequeueAwaitingConfig(ctx context.Context, since time.Time) (int64, error) {
	n, err := r.Q.RequeueAwaitingConfig(ctx, since)
	if err != nil {
		return 0, apperrors.FromPg(err, "requeue awaiting-config notifications")
	}
	return n, nil
}

// RescheduleOutboxParams is the domain-shaped input for RescheduleOutbox — the
// transient-retry transition. NextAttemptAt is the worker-computed backoff time.
type RescheduleOutboxParams struct {
	ID            uuid.UUID
	NextAttemptAt time.Time
	LastError     *string
}

func (r *Repository) RescheduleOutbox(ctx context.Context, params RescheduleOutboxParams) (model.NotificationOutbox, error) {
	row, err := r.Q.RescheduleOutbox(ctx, dbgen.RescheduleOutboxParams{
		ID:            pgtypeFromUUID(params.ID),
		NextAttemptAt: params.NextAttemptAt,
		LastError:     params.LastError,
	})
	if err != nil {
		return model.NotificationOutbox{}, apperrors.FromPg(err, "notification %s not found", params.ID)
	}
	return toModelOutbox(row), nil
}

func (r *Repository) MarkOutboxDead(ctx context.Context, id uuid.UUID, lastError *string) (model.NotificationOutbox, error) {
	row, err := r.Q.MarkOutboxDead(ctx, dbgen.MarkOutboxDeadParams{
		ID:        pgtypeFromUUID(id),
		LastError: lastError,
	})
	if err != nil {
		return model.NotificationOutbox{}, apperrors.FromPg(err, "notification %s not found", id)
	}
	return toModelOutbox(row), nil
}

func (r *Repository) GetOutbox(ctx context.Context, id uuid.UUID) (model.NotificationOutbox, error) {
	row, err := r.Q.GetOutbox(ctx, pgtypeFromUUID(id))
	if err != nil {
		return model.NotificationOutbox{}, apperrors.FromPg(err, "notification %s not found", id)
	}
	return toModelOutbox(row), nil
}

func (r *Repository) ListInbox(ctx context.Context, userID uuid.UUID, limit int32) ([]model.NotificationOutbox, error) {
	rows, err := r.Q.ListInbox(ctx, dbgen.ListInboxParams{
		UserID:   pgtypeFromUUID(userID),
		RowLimit: limit,
	})
	if err != nil {
		return nil, apperrors.FromPg(err, "list inbox for user %s", userID)
	}
	out := make([]model.NotificationOutbox, 0, len(rows))
	for _, row := range rows {
		out = append(out, toModelOutbox(row))
	}
	return out, nil
}

func (r *Repository) CountUnreadInbox(ctx context.Context, userID uuid.UUID) (int64, error) {
	n, err := r.Q.CountUnreadInbox(ctx, pgtypeFromUUID(userID))
	return n, apperrors.FromPg(err, "count unread inbox for user %s", userID)
}

// ResolveInAppByDedupKey resolves every recipient's in_app row carrying the
// dedup key; rows already resolved are left as they are.
func (r *Repository) ResolveInAppByDedupKey(ctx context.Context, dedupKey string) (int64, error) {
	n, err := r.Q.ResolveInAppByDedupKey(ctx, &dedupKey)
	return n, apperrors.FromPg(err, "resolve in_app notifications %q", dedupKey)
}

// SupersedeUndeliveredByDedupKey cancels the not-yet-sent push/email rows carrying
// the dedup key.
func (r *Repository) SupersedeUndeliveredByDedupKey(ctx context.Context, dedupKey string) (int64, error) {
	n, err := r.Q.SupersedeUndeliveredByDedupKey(ctx, &dedupKey)
	return n, apperrors.FromPg(err, "supersede undelivered notifications %q", dedupKey)
}

func (r *Repository) MarkInboxRead(ctx context.Context, id, userID uuid.UUID) error {
	return apperrors.FromPg(r.Q.MarkInboxRead(ctx, dbgen.MarkInboxReadParams{
		ID:     pgtypeFromUUID(id),
		UserID: pgtypeFromUUID(userID),
	}), "mark notification %s read", id)
}

func (r *Repository) MarkAllInboxRead(ctx context.Context, userID uuid.UUID) error {
	return apperrors.FromPg(r.Q.MarkAllInboxRead(ctx, pgtypeFromUUID(userID)),
		"mark all inbox read for user %s", userID)
}

// SetBundlePreference upserts one column of a (user, bundle) preference row: the
// subscription master ("subscribed") or an outbound channel ("email"/"push"). Only
// the targeted column is written, so the others keep their value (or stay NULL =
// defer to the registry default). The service validates target before calling, so
// an unknown target here is a programming error surfaced as an Internal error.
func (r *Repository) SetBundlePreference(ctx context.Context, userID uuid.UUID, bundle, target string, enabled bool) error {
	uid := pgtypeFromUUID(userID)
	flag := &enabled
	var err error
	switch target {
	case "subscribed":
		_, err = r.Q.SetBundleSubscribed(ctx, dbgen.SetBundleSubscribedParams{UserID: uid, Bundle: bundle, Subscribed: flag})
	case string(model.ChannelEmail):
		_, err = r.Q.SetBundleEmail(ctx, dbgen.SetBundleEmailParams{UserID: uid, Bundle: bundle, Email: flag})
	case string(model.ChannelPush):
		_, err = r.Q.SetBundlePush(ctx, dbgen.SetBundlePushParams{UserID: uid, Bundle: bundle, Push: flag})
	default:
		return apperrors.Internalf("unknown preference target %q", target).Op("Repository.SetBundlePreference")
	}
	return apperrors.FromPg(err, "set %q preference on bundle %q for user %s", target, bundle, userID)
}

func (r *Repository) ListPreferences(ctx context.Context, userID uuid.UUID) ([]model.NotificationPreference, error) {
	rows, err := r.Q.ListPreferences(ctx, pgtypeFromUUID(userID))
	if err != nil {
		return nil, apperrors.FromPg(err, "list preferences for user %s", userID)
	}
	out := make([]model.NotificationPreference, 0, len(rows))
	for _, row := range rows {
		out = append(out, toModelPreference(row))
	}
	return out, nil
}

// PendingEpisodeGroup identifies one recipient's pending back-catalogue
// episodes for one season of a tracked series.
type PendingEpisodeGroup struct {
	RecipientUserID uuid.UUID
	TrackingID      uuid.UUID
	SeasonNumber    int32
}

// AddPendingEpisode files an episode into its recipient's pending group,
// stamped with addedAt. Re-adding the same episode refreshes its stamp.
func (r *Repository) AddPendingEpisode(ctx context.Context, g PendingEpisodeGroup, episodeID uuid.UUID, addedAt time.Time) error {
	err := r.Q.AddPendingEpisode(ctx, dbgen.AddPendingEpisodeParams{
		RecipientUserID: pgtypeFromUUID(g.RecipientUserID),
		TrackingID:      pgtypeFromUUID(g.TrackingID),
		SeasonNumber:    g.SeasonNumber,
		EpisodeID:       pgtypeFromUUID(episodeID),
		AddedAt:         addedAt,
	})
	if err != nil {
		return apperrors.FromPg(err, "add pending episode %s", episodeID)
	}
	return nil
}

// ListDuePendingEpisodeGroups returns the groups whose newest episode was added
// at or before cutoff.
func (r *Repository) ListDuePendingEpisodeGroups(ctx context.Context, cutoff time.Time) ([]PendingEpisodeGroup, error) {
	rows, err := r.Q.ListDuePendingEpisodeGroups(ctx, cutoff)
	if err != nil {
		return nil, apperrors.FromPg(err, "list due pending episode groups")
	}
	out := make([]PendingEpisodeGroup, 0, len(rows))
	for _, row := range rows {
		out = append(out, PendingEpisodeGroup{
			RecipientUserID: uuidFromPgtype(row.RecipientUserID),
			TrackingID:      uuidFromPgtype(row.TrackingID),
			SeasonNumber:    row.SeasonNumber,
		})
	}
	return out, nil
}

// TakePendingEpisodeGroup deletes a group that is still due at cutoff and
// returns its episode ids. An empty result means the group is gone or an
// episode has joined it since cutoff.
func (r *Repository) TakePendingEpisodeGroup(ctx context.Context, g PendingEpisodeGroup, cutoff time.Time) ([]uuid.UUID, error) {
	rows, err := r.Q.TakePendingEpisodeGroup(ctx, dbgen.TakePendingEpisodeGroupParams{
		RecipientUserID: pgtypeFromUUID(g.RecipientUserID),
		TrackingID:      pgtypeFromUUID(g.TrackingID),
		SeasonNumber:    g.SeasonNumber,
		Cutoff:          cutoff,
	})
	if err != nil {
		return nil, apperrors.FromPg(err, "take pending episode group")
	}
	out := make([]uuid.UUID, 0, len(rows))
	for _, id := range rows {
		out = append(out, uuidFromPgtype(id))
	}
	return out, nil
}
