package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/principal"
	"github.com/kyleaupton/arrflix/internal/repo"
)

const (
	// maxActivityData bounds an event's marshaled data. Anything larger is
	// evidence and belongs in the producer's own table.
	maxActivityData = 64 << 10

	activityDefaultLimit = 50
	activityMaxLimit     = 200
)

// ActivityService writes and reads the shared activity event store
// (specs/patterns/audit/README.md).
type ActivityService struct {
	repo *repo.Repository
}

func NewActivityService(r *repo.Repository) *ActivityService {
	return &ActivityService{repo: r}
}

// Record attributes ev to the principal in ctx and stores it through r, which
// must be the transactional repository of the producer's own InTx, so the event
// commits or rolls back with the change it records.
//
// Record is the gate for attribution: a context with no principal, a repository
// outside a transaction, invalid subjects or oversized data are all Internal
// errors, and returning one rolls back the caller's transaction. Producers
// don't check any of this themselves.
func (s *ActivityService) Record(ctx context.Context, r *repo.Repository, ev activity.Event) error {
	const op = "ActivityService.Record"

	p, ok := principal.From(ctx)
	if !ok {
		return apperrors.Internalf("record %s: no principal in context", ev.Kind()).Op(op).NotRetryable()
	}
	if !r.InTransaction() {
		return apperrors.Internalf("record %s: repository is not in a transaction", ev.Kind()).Op(op).NotRetryable()
	}
	subjects := ev.Subjects()
	if err := activity.CheckSubjects(subjects); err != nil {
		return apperrors.Internalf("record %s: %v", ev.Kind(), err).Op(op).NotRetryable()
	}

	data := []byte("{}")
	if d := ev.Data(); d != nil {
		raw, err := json.Marshal(d)
		if err != nil {
			return apperrors.Internalf("record %s: marshal data: %v", ev.Kind(), err).Op(op).NotRetryable()
		}
		switch {
		case string(raw) == "null":
		case len(raw) == 0 || raw[0] != '{':
			return apperrors.Internalf("record %s: data must marshal to a JSON object", ev.Kind()).Op(op).NotRetryable()
		case len(raw) > maxActivityData:
			return apperrors.Internalf("record %s: data is %d bytes, over the %d limit",
				ev.Kind(), len(raw), maxActivityData).Op(op).NotRetryable()
		default:
			data = raw
		}
	}

	row := model.ActivityEvent{
		Kind:            ev.Kind(),
		ActorUserID:     p.UserID,
		ViaCredential:   p.Credential,
		ViaCredentialID: p.CredentialID,
		ViaDoor:         p.Door,
		Summary:         ev.Summary(),
		Data:            data,
		Evidence:        ev.Evidence(),
		Subjects:        subjects,
	}
	if isConfigEvent(ev) {
		batch := r.BatchID()
		row.BatchID = &batch
		row.UndoesBatchID = r.UndoesBatchID()
	}
	if p.Client != "" {
		client := p.Client
		row.ViaClient = &client
	}
	if p.UserID != nil {
		user, err := r.GetUserByID(ctx, *p.UserID)
		if err != nil {
			return err
		}
		row.ActorLabel = &user.Username
	}
	if p.Credential == model.CredentialSession && p.CredentialID != nil {
		sess, found, err := r.GetSession(ctx, *p.CredentialID)
		if err != nil {
			return err
		}
		if found {
			row.ViaCredentialLabel = sess.Label
		}
	}
	if p.Credential == model.CredentialToken && p.CredentialID != nil {
		tok, found, err := r.GetAPIToken(ctx, *p.CredentialID)
		if err != nil {
			return err
		}
		if found {
			name := tok.Name
			row.ViaCredentialLabel = &name
		}
	}

	_, err := r.InsertActivityEvent(ctx, row)
	return err
}

// isConfigEvent reports whether ev records a configuration change, and so
// belongs to its transaction's batch.
func isConfigEvent(ev activity.Event) bool {
	switch ev.(type) {
	case activity.ConfigChange, activity.RoutingRulesReordered:
		return true
	}
	return false
}

// configChange is one configuration entity's change, as recordConfigChange
// takes it: unredacted snapshots straight from the Snapshot* functions.
type configChange struct {
	kind configmanifest.Kind
	// id is the entity's subject id: its row id, or a setting's key.
	id      string
	name    string
	before  configmanifest.Snapshot
	after   configmanifest.Snapshot
	related []model.ActivitySubject
	cause   *activity.ConfigCause
	// index is a routing rule's place in the list, for its create and delete.
	index *int
}

// recordConfigChange records c through r, the producer's transactional
// repository, unless nothing changed. The comparison runs on the unredacted
// snapshots, so a change to a secret alone counts as a change; the event
// stores them only after redaction through the manifest.
func (s *ActivityService) recordConfigChange(ctx context.Context, r *repo.Repository, c configChange) error {
	if reflect.DeepEqual(c.before, c.after) {
		return nil
	}
	entity, ok := configmanifest.Lookup(c.kind)
	if !ok {
		return apperrors.Internalf("record config change: %q is not a configuration kind", c.kind).
			Op("ActivityService.recordConfigChange").NotRetryable()
	}
	before, after := entity.Redact(c.id, c.before, c.after)
	return s.Record(ctx, r, activity.ConfigChange{
		Subject: model.ActivitySubjectType(c.kind),
		ID:      c.id,
		Name:    c.name,
		Before:  before,
		After:   after,
		Related: c.related,
		Cause:   c.cause,
		Index:   c.index,
	})
}

// ActivityFilter selects events for List. Zero fields don't filter; set fields
// combine with AND.
type ActivityFilter struct {
	// SubjectType and SubjectID select one entity's timeline; set both or
	// neither.
	SubjectType model.ActivitySubjectType
	SubjectID   string
	// ActorUserID selects what one user did.
	ActorUserID *uuid.UUID
	// BatchID selects the events of one batch.
	BatchID *uuid.UUID
	// Entities selects the configuration changes to any of these entities,
	// rule reorders included for routing_rule.
	Entities []model.ActivitySubjectType
	// KindPrefix matches kinds that start with it, e.g. "routing_rule.".
	KindPrefix string
	// From (inclusive) and Before (exclusive) bound occurred_at.
	From   *time.Time
	Before *time.Time
	// Cursor is a previous page's NextCursor.
	Cursor string
	// Limit defaults to 50 and is capped at 200.
	Limit int
}

// ActivityPage is one page of events, newest first. NextCursor is empty on the
// last page.
type ActivityPage struct {
	Events     []model.ActivityEvent
	NextCursor string
}

// List returns events matching f, newest first, with their subjects.
//
// List is unscoped: it returns every matching event regardless of who asks. It
// must only be exposed behind an admin permission; requester visibility is a
// subject predicate that doesn't exist yet.
func (s *ActivityService) List(ctx context.Context, f ActivityFilter) (ActivityPage, error) {
	const op = "ActivityService.List"

	var fields []apperrors.FieldError
	if (f.SubjectType == "") != (f.SubjectID == "") {
		fields = append(fields, apperrors.Field("query.subject", "subject type and id must be given together"))
	}
	var cursorAt *time.Time
	var cursorID *uuid.UUID
	if f.Cursor != "" {
		at, id, ok := decodeActivityCursor(f.Cursor)
		if !ok {
			fields = append(fields, apperrors.Field("query.cursor", "invalid cursor"))
		} else {
			cursorAt, cursorID = &at, &id
		}
	}
	if len(fields) > 0 {
		return ActivityPage{}, apperrors.Validation("invalid activity filter", fields...).Op(op)
	}

	limit := f.Limit
	if limit <= 0 {
		limit = activityDefaultLimit
	}
	if limit > activityMaxLimit {
		limit = activityMaxLimit
	}

	params := repo.ListActivityEventsParams{
		ActorUserID:    f.ActorUserID,
		BatchID:        f.BatchID,
		OccurredFrom:   f.From,
		OccurredBefore: f.Before,
		CursorAt:       cursorAt,
		CursorID:       cursorID,
		KindFamilies:   activity.KindFamilies(f.Entities),
		// One extra row says whether another page exists.
		Limit: int32(limit + 1),
	}
	if f.SubjectType != "" {
		st, sid := f.SubjectType, f.SubjectID
		params.SubjectType, params.SubjectID = &st, &sid
	}
	if f.KindPrefix != "" {
		kp := f.KindPrefix
		params.KindPrefix = &kp
	}

	events, err := s.repo.ListActivityEvents(ctx, params)
	if err != nil {
		return ActivityPage{}, err
	}
	page := ActivityPage{Events: events}
	if len(events) > limit {
		page.Events = events[:limit]
		last := page.Events[limit-1]
		page.NextCursor = encodeActivityCursor(last.OccurredAt, last.ID)
	}
	return page, nil
}

// The cursor is opaque to callers: base64url("<RFC3339Nano occurred_at>|<id>").
func encodeActivityCursor(at time.Time, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id.String()))
}

func decodeActivityCursor(c string) (time.Time, uuid.UUID, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	ts, idStr, ok := strings.Cut(string(raw), "|")
	if !ok {
		return time.Time{}, uuid.Nil, false
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	return at, id, true
}
