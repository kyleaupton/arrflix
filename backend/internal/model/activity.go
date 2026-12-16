package model

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// ActivitySubjectType names the kind of entity an activity event is about.
// The declared values live in internal/activity.
type ActivitySubjectType string

// ActivitySubjectRole is a subject's role on its event: exactly one primary
// (what the summary is about) and any number of related.
type ActivitySubjectRole string

const (
	ActivitySubjectPrimary ActivitySubjectRole = "primary"
	ActivitySubjectRelated ActivitySubjectRole = "related"
)

// ActivitySubject is one entity an activity event concerns. ID is text: a UUID
// as text, a setting by its key, a singleton entity as "all".
type ActivitySubject struct {
	Type ActivitySubjectType `json:"type"`
	ID   string              `json:"id"`
	Role ActivitySubjectRole `json:"role"`
}

// EvidenceRef points at a producer's own record that explains an event in
// depth. ID is text because evidence may be keyed by UUID or by bigint.
type EvidenceRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// ActivityEvent is one story beat in activity_event, with its subjects.
// ActorUserID nil means the system (or an anonymous caller: see ViaCredential).
// ActorLabel and ViaCredentialLabel are snapshots taken when the event was
// written. ViaCredentialLabel is the session's label as stored (nil when the
// device was never named), or the API token's name at the time.
type ActivityEvent struct {
	ID                 uuid.UUID         `json:"id"`
	OccurredAt         time.Time         `json:"occurredAt"`
	Kind               string            `json:"kind"`
	ActorUserID        *uuid.UUID        `json:"actorUserId"`
	ActorLabel         *string           `json:"actorLabel"`
	ViaCredential      CredentialKind    `json:"viaCredential"`
	ViaCredentialID    *uuid.UUID        `json:"viaCredentialId"`
	ViaCredentialLabel *string           `json:"viaCredentialLabel"`
	ViaDoor            Door              `json:"viaDoor"`
	ViaClient          *string           `json:"viaClient"`
	Summary            string            `json:"summary"`
	Data               json.RawMessage   `json:"data"`
	Evidence           *EvidenceRef      `json:"evidence"`
	Subjects           []ActivitySubject `json:"subjects"`
	// BatchID groups the configuration events one write recorded; nil on
	// other events and on events from before batches existed.
	BatchID *uuid.UUID `json:"batchId"`
	// UndoesBatchID is set on the events an undo recorded: the batch it
	// reversed.
	UndoesBatchID *uuid.UUID `json:"undoesBatchId"`
}

// UndoResult is what undoing a batch of configuration changes did.
type UndoResult struct {
	BatchID uuid.UUID    `json:"batchId" doc:"The undo's own batch: undo it to redo the changes"`
	Undoes  uuid.UUID    `json:"undoes" doc:"The batch the undo reversed"`
	Changes []UndoChange `json:"changes" doc:"Each change the undo recorded, in the order it made them"`
}

// UndoChange is one configuration change an undo recorded.
type UndoChange struct {
	Kind        string              `json:"kind" doc:"Event kind, e.g. routing_rule.created"`
	SubjectType ActivitySubjectType `json:"subjectType"`
	SubjectID   string              `json:"subjectId"`
	Summary     string              `json:"summary"`
}
