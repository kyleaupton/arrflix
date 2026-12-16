package activity

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/model"
)

// ConfigChange records one configuration entity being created, updated or
// deleted, with its snapshot before and after. Snapshots are built and
// redacted through internal/configmanifest before they reach this type; it
// stores them as given.
type ConfigChange struct {
	// Subject is the entity's kind, the same string as its configmanifest.Kind.
	Subject model.ActivitySubjectType
	// ID identifies the entity: its row id, a setting's key, or "all" for a
	// singleton that covers a whole table.
	ID string
	// Name is how the summary refers to the entity, e.g. a downloader's name.
	// Empty for an entity with no name of its own.
	Name string
	// Before is nil for a create; After is nil for a delete.
	Before, After map[string]any
	// Related are the entities this one references, e.g. a routing rule's
	// target library.
	Related []model.ActivitySubject
	// Cause is set when this change was made by a write to another entity,
	// e.g. a downloader losing its default flag because another one was made
	// the default. The cause is also a related subject.
	Cause *ConfigCause
	// Index is a routing rule's 0-based place in the rule list: after a
	// create, before a delete. Nil for every other change.
	Index *int
}

// ConfigCause names the entity whose write caused a configuration change.
type ConfigCause struct {
	Kind model.ActivitySubjectType `json:"kind"`
	ID   string                    `json:"id"`
}

// ConfigChangeData is the payload of a ConfigChange event.
type ConfigChangeData struct {
	Before map[string]any `json:"before"`
	After  map[string]any `json:"after"`
	Cause  *ConfigCause   `json:"cause,omitempty"`
	Index  *int           `json:"index,omitempty"`
}

func (c ConfigChange) verb() string {
	switch {
	case c.Before == nil:
		return "created"
	case c.After == nil:
		return "deleted"
	default:
		return "updated"
	}
}

// Kind is <subject>.created, .updated or .deleted.
func (c ConfigChange) Kind() string { return string(c.Subject) + "." + c.verb() }

// Retention: configuration changes are actions by a person (or a startup
// seed standing in for one) and are kept forever.
func (c ConfigChange) Retention() Retention { return RetentionForever }

func (c ConfigChange) Summary() string {
	noun := configNouns[c.Subject]
	if noun == "" {
		noun = strings.ReplaceAll(string(c.Subject), "_", " ")
	}
	noun = strings.ToUpper(noun[:1]) + noun[1:]
	if c.Name != "" {
		return fmt.Sprintf("%s %q %s", noun, c.Name, c.verb())
	}
	return noun + " " + c.verb()
}

var configNouns = map[model.ActivitySubjectType]string{
	SubjectEmailProvider: "email provider",
	SubjectVAPIDConfig:   "VAPID config",
	SubjectSizeDefaults:  "size defaults",
	SubjectTierBindings:  "tier bindings",
	SubjectRoutingRule:   "routing rule",
	SubjectNameTemplate:  "name template",
}

func (c ConfigChange) Subjects() []model.ActivitySubject {
	out := []model.ActivitySubject{Primary(c.Subject, c.ID)}
	out = append(out, c.Related...)
	if c.Cause != nil {
		listed := false
		for _, s := range c.Related {
			if s.Type == c.Cause.Kind && s.ID == c.Cause.ID {
				listed = true
				break
			}
		}
		if !listed {
			out = append(out, Related(c.Cause.Kind, c.Cause.ID))
		}
	}
	return out
}

func (c ConfigChange) Data() any {
	return ConfigChangeData{Before: c.Before, After: c.After, Cause: c.Cause, Index: c.Index}
}

func (c ConfigChange) Evidence() *model.EvidenceRef { return nil }

// configExample is one ConfigChange of the given kind, for Registered.
func configExample(subject model.ActivitySubjectType, verb string) ConfigChange {
	snap := map[string]any{"example": true}
	c := ConfigChange{Subject: subject, ID: "example"}
	switch verb {
	case "created":
		c.After = snap
	case "updated":
		c.Before, c.After = snap, snap
	case "deleted":
		c.Before = snap
	}
	return c
}

func init() {
	for _, k := range []struct {
		subject model.ActivitySubjectType
		verbs   []string
	}{
		{SubjectDownloader, []string{"created", "updated", "deleted"}},
		{SubjectLibrary, []string{"created", "updated", "deleted"}},
		{SubjectEmailProvider, []string{"created", "updated"}},
		{SubjectSetting, []string{"created", "updated"}},
		{SubjectVAPIDConfig, []string{"created"}},
		{SubjectQualityProfile, []string{"created", "updated", "deleted"}},
		{SubjectCustomFormat, []string{"created", "updated", "deleted"}},
		{SubjectTierBindings, []string{"updated"}},
		{SubjectRoutingRule, []string{"created", "updated", "deleted"}},
		{SubjectNameTemplate, []string{"created", "updated", "deleted"}},
	} {
		for _, v := range k.verbs {
			Registered = append(Registered, configExample(k.subject, v))
		}
	}
}

// KindRoutingRulesReordered is the kind of RoutingRulesReordered.
const KindRoutingRulesReordered = "routing_rules.reordered"

// RuleRef is one routing rule in an order, as RoutingRulesReordered records it.
type RuleRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// RoutingRulesReordered records the routing rule list being put in a new
// order. It is not a ConfigChange: no single rule is the entity, and a rule's
// snapshot leaves its position out, so this event is the only record of
// order. The primary subject is routing_rule/all; every rule whose place in
// the order changed is related.
type RoutingRulesReordered struct {
	Before, After []RuleRef
}

// RoutingRulesReorderedData is the payload of a RoutingRulesReordered event.
type RoutingRulesReorderedData struct {
	Before []RuleRef `json:"before"`
	After  []RuleRef `json:"after"`
}

func (RoutingRulesReordered) Kind() string { return KindRoutingRulesReordered }

// Retention: a reorder is an action by a person, kept like any other
// configuration change.
func (RoutingRulesReordered) Retention() Retention { return RetentionForever }

func (RoutingRulesReordered) Summary() string { return "Routing rules reordered" }

func (e RoutingRulesReordered) Subjects() []model.ActivitySubject {
	out := []model.ActivitySubject{Primary(SubjectRoutingRule, "all")}
	for _, id := range e.Moved() {
		out = append(out, Related(SubjectRoutingRule, ID(id)))
	}
	return out
}

// Moved returns the rules whose index in After differs from their index in
// Before, in After order.
func (e RoutingRulesReordered) Moved() []uuid.UUID {
	was := make(map[uuid.UUID]int, len(e.Before))
	for i, r := range e.Before {
		was[r.ID] = i
	}
	var out []uuid.UUID
	for i, r := range e.After {
		if j, ok := was[r.ID]; !ok || j != i {
			out = append(out, r.ID)
		}
	}
	return out
}

func (e RoutingRulesReordered) Data() any {
	return RoutingRulesReorderedData(e)
}

func (RoutingRulesReordered) Evidence() *model.EvidenceRef { return nil }

func init() {
	a, b := uuid.MustParse("00000000-0000-4000-8000-00000000000a"), uuid.MustParse("00000000-0000-4000-8000-00000000000b")
	Registered = append(Registered, RoutingRulesReordered{
		Before: []RuleRef{{ID: a, Name: "a"}, {ID: b, Name: "b"}},
		After:  []RuleRef{{ID: b, Name: "b"}, {ID: a, Name: "a"}},
	})
}

// KindFamilies returns the first part of every kind that records a change to
// one of the entities. A reorder changes the rule list rather than one rule,
// so its kind has a family of its own.
func KindFamilies(entities []model.ActivitySubjectType) []string {
	var out []string
	for _, e := range entities {
		out = append(out, string(e))
		if e == SubjectRoutingRule {
			family, _, _ := strings.Cut(KindRoutingRulesReordered, ".")
			out = append(out, family)
		}
	}
	return out
}
