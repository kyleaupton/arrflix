// Package activity declares activity events: what producers record in the
// shared event store. It is pure (model, uuid and stdlib only). Writing and
// reading events is ActivityService in internal/service; the design is
// specs/patterns/audit/README.md.
package activity

import (
	"fmt"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
)

// Event is one story beat a producer records. Implementations are plain values
// built at the moment of the change; ActivityService.Record attributes and
// stores them.
type Event interface {
	// Kind is the dotted event name, e.g. "routing_rule.updated". A type may
	// compute it, so one type can cover a family (<entity>.created / .updated
	// / .deleted).
	Kind() string
	// Retention is how long events of this kind are kept.
	Retention() Retention
	// Summary is a plain-text sentence with names as they are now: the
	// fallback for any reader without a renderer for this kind.
	Summary() string
	// Subjects are the entities the event concerns: exactly one primary.
	Subjects() []model.ActivitySubject
	// Data is the small payload a renderer needs, marshaled to a JSON object.
	// nil records {}.
	Data() any
	// Evidence points at the producer's own detail record, or nil.
	Evidence() *model.EvidenceRef
}

// Retention is a kind's retention class. It is declared in code per kind and
// not stored on the event.
type Retention int

const (
	// RetentionUnset is the zero value; a registered kind must not use it.
	RetentionUnset Retention = iota
	// RetentionForever: actions by a person (configuration, user management).
	RetentionForever
	// RetentionMilestone: grabbed, imported, available, matched, ….
	RetentionMilestone
	// RetentionRoutine: routine automated outcomes, e.g. a search that found
	// nothing acceptable.
	RetentionRoutine
	// RetentionAuthentication: session lifecycle.
	RetentionAuthentication
)

func (r Retention) String() string {
	switch r {
	case RetentionForever:
		return "forever"
	case RetentionMilestone:
		return "milestone"
	case RetentionRoutine:
		return "routine"
	case RetentionAuthentication:
		return "authentication"
	default:
		return "unset"
	}
}

// Subject types. Every subject an event names uses one of these.
const (
	SubjectUser     model.ActivitySubjectType = "user"
	SubjectSession  model.ActivitySubjectType = "session"
	SubjectAPIToken model.ActivitySubjectType = "api_token"
)

// Configuration subject types, one per configuration entity. Each is the same
// string as its configmanifest.Kind (this package can't import the manifest);
// TestConfigSubjectsMatchManifest keeps the two lists equal.
const (
	SubjectQualityProfile model.ActivitySubjectType = "quality_profile"
	SubjectCustomFormat   model.ActivitySubjectType = "custom_format"
	SubjectSizeDefaults   model.ActivitySubjectType = "size_defaults"
	SubjectTierBindings   model.ActivitySubjectType = "tier_bindings"
	SubjectRoutingRule    model.ActivitySubjectType = "routing_rule"
	SubjectNameTemplate   model.ActivitySubjectType = "name_template"
	SubjectDownloader     model.ActivitySubjectType = "downloader"
	SubjectLibrary        model.ActivitySubjectType = "library"
	SubjectEmailProvider  model.ActivitySubjectType = "email_provider"
	SubjectVAPIDConfig    model.ActivitySubjectType = "vapid_config"
	SubjectSetting        model.ActivitySubjectType = "setting"
)

// ConfigSubjects lists the configuration subject types.
var ConfigSubjects = []model.ActivitySubjectType{
	SubjectQualityProfile, SubjectCustomFormat, SubjectSizeDefaults, SubjectTierBindings,
	SubjectRoutingRule, SubjectNameTemplate, SubjectDownloader, SubjectLibrary,
	SubjectEmailProvider, SubjectVAPIDConfig, SubjectSetting,
}

// Primary is the subject an event's summary is about.
func Primary(t model.ActivitySubjectType, id string) model.ActivitySubject {
	return model.ActivitySubject{Type: t, ID: id, Role: model.ActivitySubjectPrimary}
}

// Related is any other entity an event concerns.
func Related(t model.ActivitySubjectType, id string) model.ActivitySubject {
	return model.ActivitySubject{Type: t, ID: id, Role: model.ActivitySubjectRelated}
}

// ID renders a UUID as a subject id.
func ID(id uuid.UUID) string { return id.String() }

// Registered lists one example of every event type, so its kinds, retention
// classes and subjects can be checked in a test. A producer appends its types
// here; a type that computes its kind appends one value per kind.
var Registered = []Event{
	SessionCreated{Method: SessionMethodPassword},
	SessionRefreshed{},
	SessionRevoked{SessionIDs: []uuid.UUID{uuid.Nil}, Reason: SessionRevokeLogout},
	SessionReuseDetected{},
}

// CheckSubjects reports what is wrong with an event's subjects, or nil: there
// must be exactly one primary, every subject needs a type, an id and a known
// role, and no (type, id) may repeat.
func CheckSubjects(subjects []model.ActivitySubject) error {
	primaries := 0
	seen := make(map[model.ActivitySubject]bool, len(subjects))
	for _, s := range subjects {
		if s.Type == "" || s.ID == "" {
			return fmt.Errorf("subject %q/%q needs a type and an id", s.Type, s.ID)
		}
		switch s.Role {
		case model.ActivitySubjectPrimary:
			primaries++
		case model.ActivitySubjectRelated:
		default:
			return fmt.Errorf("subject %s/%s has unknown role %q", s.Type, s.ID, s.Role)
		}
		key := model.ActivitySubject{Type: s.Type, ID: s.ID}
		if seen[key] {
			return fmt.Errorf("subject %s/%s appears twice", s.Type, s.ID)
		}
		seen[key] = true
	}
	if primaries != 1 {
		return fmt.Errorf("want exactly one primary subject, got %d", primaries)
	}
	return nil
}

// CheckRegistry reports the first problem with a list of events: an empty or
// repeated kind, an unset retention class, or invalid subjects.
func CheckRegistry(events []Event) error {
	kinds := make(map[string]bool, len(events))
	for _, ev := range events {
		k := ev.Kind()
		if k == "" {
			return fmt.Errorf("%T has an empty kind", ev)
		}
		if kinds[k] {
			return fmt.Errorf("kind %q is registered twice", k)
		}
		kinds[k] = true
		if ev.Retention() == RetentionUnset {
			return fmt.Errorf("kind %q has no retention class", k)
		}
		if err := CheckSubjects(ev.Subjects()); err != nil {
			return fmt.Errorf("kind %q: %w", k, err)
		}
	}
	return nil
}
