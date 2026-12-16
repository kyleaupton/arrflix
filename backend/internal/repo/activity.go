package repo

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	dbgen "github.com/kyleaupton/arrflix/internal/db/sqlc"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
)

func toModelActivityEvent(row dbgen.ActivityEvent) model.ActivityEvent {
	ev := model.ActivityEvent{
		ID:                 uuidFromPgtype(row.ID),
		OccurredAt:         row.OccurredAt,
		Kind:               row.Kind,
		ActorUserID:        uuidPtrFromPgtype(row.ActorUserID),
		ActorLabel:         row.ActorLabel,
		ViaCredential:      model.CredentialKind(row.ViaCredential),
		ViaCredentialID:    uuidPtrFromPgtype(row.ViaCredentialID),
		ViaCredentialLabel: row.ViaCredentialLabel,
		ViaDoor:            model.Door(row.ViaDoor),
		ViaClient:          row.ViaClient,
		Summary:            row.Summary,
		Data:               row.Data,
		BatchID:            uuidPtrFromPgtype(row.BatchID),
		UndoesBatchID:      uuidPtrFromPgtype(row.UndoesBatchID),
	}
	if row.EvidenceType != nil && row.EvidenceID != nil {
		ev.Evidence = &model.EvidenceRef{Type: *row.EvidenceType, ID: *row.EvidenceID}
	}
	return ev
}

// InsertActivityEvent appends an event and its subjects. ID and OccurredAt on
// ev are ignored: the database assigns both, and the stored event is returned.
// Call it on the transaction's repository so the event commits or rolls back
// with the change it records.
func (r *Repository) InsertActivityEvent(ctx context.Context, ev model.ActivityEvent) (model.ActivityEvent, error) {
	params := dbgen.InsertActivityEventParams{
		Kind:               ev.Kind,
		ActorUserID:        pgtypeFromUUIDPtr(ev.ActorUserID),
		ActorLabel:         ev.ActorLabel,
		ViaCredential:      string(ev.ViaCredential),
		ViaCredentialID:    pgtypeFromUUIDPtr(ev.ViaCredentialID),
		ViaCredentialLabel: ev.ViaCredentialLabel,
		ViaDoor:            string(ev.ViaDoor),
		ViaClient:          ev.ViaClient,
		Summary:            ev.Summary,
		Data:               ev.Data,
		BatchID:            pgtypeFromUUIDPtr(ev.BatchID),
		UndoesBatchID:      pgtypeFromUUIDPtr(ev.UndoesBatchID),
	}
	if ev.Evidence != nil {
		params.EvidenceType = &ev.Evidence.Type
		params.EvidenceID = &ev.Evidence.ID
	}
	row, err := r.Q.InsertActivityEvent(ctx, params)
	if err != nil {
		return model.ActivityEvent{}, apperrors.FromPg(err, "create activity event %s", ev.Kind)
	}

	types := make([]string, len(ev.Subjects))
	ids := make([]string, len(ev.Subjects))
	roles := make([]string, len(ev.Subjects))
	for i, s := range ev.Subjects {
		types[i], ids[i], roles[i] = string(s.Type), s.ID, string(s.Role)
	}
	if err := r.Q.InsertActivityEventSubjects(ctx, dbgen.InsertActivityEventSubjectsParams{
		EventID:      row.ID,
		SubjectTypes: types,
		SubjectIds:   ids,
		Roles:        roles,
		OccurredAt:   row.OccurredAt,
	}); err != nil {
		return model.ActivityEvent{}, apperrors.FromPg(err, "create activity event %s subjects", ev.Kind)
	}

	ev.ID = uuidFromPgtype(row.ID)
	ev.OccurredAt = row.OccurredAt
	return ev, nil
}

// ListActivityEventsParams is the domain-shaped filter for ListActivityEvents.
// Nil fields don't filter. SubjectType and SubjectID are set together. The
// cursor fields are the (OccurredAt, ID) of the last event already seen.
type ListActivityEventsParams struct {
	SubjectType    *model.ActivitySubjectType
	SubjectID      *string
	ActorUserID    *uuid.UUID
	BatchID        *uuid.UUID
	KindPrefix     *string
	KindFamilies   []string // the part of a kind before the dot
	OccurredFrom   *time.Time
	OccurredBefore *time.Time
	CursorAt       *time.Time
	CursorID       *uuid.UUID
	Limit          int32
}

// ListActivityEvents returns events newest first, each with its subjects
// (primary first).
func (r *Repository) ListActivityEvents(ctx context.Context, params ListActivityEventsParams) ([]model.ActivityEvent, error) {
	filter := dbgen.ListActivityEventsParams{
		ActorUserID:    pgtypeFromUUIDPtr(params.ActorUserID),
		BatchID:        pgtypeFromUUIDPtr(params.BatchID),
		KindPrefix:     params.KindPrefix,
		KindFamilies:   params.KindFamilies,
		OccurredFrom:   pgTimestamptzFromTimePtr(params.OccurredFrom),
		OccurredBefore: pgTimestamptzFromTimePtr(params.OccurredBefore),
		CursorAt:       pgTimestamptzFromTimePtr(params.CursorAt),
		CursorID:       pgtypeFromUUIDPtr(params.CursorID),
		RowLimit:       params.Limit,
	}
	var rows []dbgen.ActivityEvent
	var err error
	if params.SubjectType != nil && params.SubjectID != nil {
		// A timeline is driven from the subject table so its index serves the
		// order and the cursor.
		rows, err = r.Q.ListActivityEventsBySubject(ctx, dbgen.ListActivityEventsBySubjectParams{
			SubjectType:    string(*params.SubjectType),
			SubjectID:      *params.SubjectID,
			ActorUserID:    filter.ActorUserID,
			BatchID:        filter.BatchID,
			KindPrefix:     filter.KindPrefix,
			KindFamilies:   filter.KindFamilies,
			OccurredFrom:   filter.OccurredFrom,
			OccurredBefore: filter.OccurredBefore,
			CursorAt:       filter.CursorAt,
			CursorID:       filter.CursorID,
			RowLimit:       filter.RowLimit,
		})
	} else {
		rows, err = r.Q.ListActivityEvents(ctx, filter)
	}
	if err != nil {
		return nil, apperrors.FromPg(err, "list activity events")
	}

	return r.withSubjects(ctx, rows)
}

// withSubjects translates rows and attaches each event's subjects (primary
// first).
func (r *Repository) withSubjects(ctx context.Context, rows []dbgen.ActivityEvent) ([]model.ActivityEvent, error) {
	events := make([]model.ActivityEvent, len(rows))
	ids := make([]pgtype.UUID, len(rows))
	index := make(map[uuid.UUID]int, len(rows))
	for i, row := range rows {
		events[i] = toModelActivityEvent(row)
		events[i].Subjects = []model.ActivitySubject{}
		ids[i] = row.ID
		index[events[i].ID] = i
	}
	if len(rows) == 0 {
		return events, nil
	}

	subjects, err := r.Q.ListActivityEventSubjects(ctx, ids)
	if err != nil {
		return nil, apperrors.FromPg(err, "list activity event subjects")
	}
	for _, s := range subjects {
		i := index[uuidFromPgtype(s.EventID)]
		events[i].Subjects = append(events[i].Subjects, model.ActivitySubject{
			Type: model.ActivitySubjectType(s.SubjectType),
			ID:   s.SubjectID,
			Role: model.ActivitySubjectRole(s.Role),
		})
	}
	return events, nil
}

// LockBatch makes every other transaction that locks the batch wait until the
// surrounding one ends. Adding to a batch and undoing it both lock it, before
// anything else, so an undo sees all of a batch or none of it.
func (r *Repository) LockBatch(ctx context.Context, batchID uuid.UUID) error {
	return apperrors.FromPg(r.Q.LockBatch(ctx, pgtypeFromUUID(batchID)), "lock batch %s", batchID)
}

// ListActivityEventsByBatch returns every event of one batch, oldest first,
// with its subjects.
func (r *Repository) ListActivityEventsByBatch(ctx context.Context, batchID uuid.UUID) ([]model.ActivityEvent, error) {
	rows, err := r.Q.ListActivityEventsByBatch(ctx, pgtypeFromUUID(batchID))
	if err != nil {
		return nil, apperrors.FromPg(err, "list activity events of batch %s", batchID)
	}
	return r.withSubjects(ctx, rows)
}

// GetLatestUndoOfBatch returns the newest event an undo of the batch recorded,
// and whether there is one.
func (r *Repository) GetLatestUndoOfBatch(ctx context.Context, batchID uuid.UUID) (model.ActivityEvent, bool, error) {
	row, err := r.Q.GetLatestUndoOfBatch(ctx, pgtypeFromUUID(batchID))
	if err != nil {
		err = apperrors.FromPg(err, "undo of batch %s not found", batchID)
		if apperrors.IsNotFound(err) {
			return model.ActivityEvent{}, false, nil
		}
		return model.ActivityEvent{}, false, err
	}
	return toModelActivityEvent(row), true, nil
}
