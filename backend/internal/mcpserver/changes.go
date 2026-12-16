package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/service"
)

const listConfigurationChangesDescription = `Lists changes to the configuration, newest first: what changed, who changed it, and through what. Use it to answer "what changed recently?" or "who changed this rule?".

Changes made together share a batchId, and an undo names the batch it reversed. Each change names the fields that differ. Pass detail for the values before and after. Secrets are never included, only whether one was set or changed.

Example: {"entityType": "routing_rule", "from": "2026-01-01T00:00:00Z", "detail": true}`

type listConfigurationChangesInput struct {
	EntityType  *model.ActivitySubjectType `json:"entityType,omitempty" jsonschema:"Only changes to this kind of thing"`
	EntityID    string                     `json:"entityId,omitempty" jsonschema:"Only changes to this one, or to this kind of thing that involved it; needs entityType. An id from get_configuration, or a setting's key."`
	ActorUserID *uuid.UUID                 `json:"actorUserId,omitempty" jsonschema:"Only changes this user made"`
	From        *time.Time                 `json:"from,omitempty" jsonschema:"Only changes at or after this time"`
	Before      *time.Time                 `json:"before,omitempty" jsonschema:"Only changes before this time"`
	BatchID     *uuid.UUID                 `json:"batchId,omitempty" jsonschema:"Only the changes made together in this batch"`
	Detail      bool                       `json:"detail,omitempty" jsonschema:"Also return the values before and after"`
	Limit       int                        `json:"limit,omitempty" jsonschema:"50 by default, at most 200"`
	Cursor      string                     `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
}

type entityView struct {
	Type model.ActivitySubjectType `json:"type"`
	ID   string                    `json:"id" jsonschema:"all for something there is only one of; a setting's key for a setting"`
	Name string                    `json:"name,omitempty" jsonschema:"Its name at the time"`
}

type viaView struct {
	Door           string    `json:"door" jsonschema:"web, api, mcp (an agent) or system"`
	Credential     string    `json:"credential" jsonschema:"session, token, system or none"`
	CredentialName string    `json:"credentialName,omitempty" jsonschema:"The API token's or browser session's name at the time"`
	Client         Untrusted `json:"client,omitempty" jsonschema:"What the client called itself"`
}

type changeView struct {
	ID            string         `json:"id"`
	OccurredAt    time.Time      `json:"occurredAt"`
	Action        string         `json:"action" jsonschema:"created, updated, deleted, or reordered for the list of routing rules"`
	Entity        entityView     `json:"entity"`
	ChangedFields []string       `json:"changedFields" jsonschema:"Fields that differ, for an update; order for a reorder"`
	Before        map[string]any `json:"before,omitempty" jsonschema:"With detail; absent for something created"`
	After         map[string]any `json:"after,omitempty" jsonschema:"With detail; absent for something deleted"`
	BatchID       *uuid.UUID     `json:"batchId,omitempty" jsonschema:"Changes made together share a batch. Absent on changes from before Arrflix recorded batches."`
	UndoesBatchID *uuid.UUID     `json:"undoesBatchId,omitempty" jsonschema:"The batch this change undid, when it was made by an undo"`
	CausedBy      *entityView    `json:"causedBy,omitempty" jsonschema:"The other thing whose change led to this one"`
	Actor         *ref           `json:"actor" jsonschema:"The user who made the change; null for Arrflix itself"`
	Via           viaView        `json:"via"`
}

type changeList struct {
	Changes    []changeView `json:"changes"`
	NextCursor string       `json:"nextCursor,omitempty" jsonschema:"Pass as cursor for older changes; absent on the last page"`
}

func (s *server) addChangeTools() {
	addTool(s, "list_configuration_changes", "List configuration changes", listConfigurationChangesDescription, s.listConfigurationChanges)
}

func (s *server) listConfigurationChanges(ctx context.Context, in listConfigurationChangesInput) (changeList, error) {
	filter := service.ActivityFilter{
		Entities: activity.ConfigSubjects, ActorUserID: in.ActorUserID, BatchID: in.BatchID,
		From: in.From, Before: in.Before, Cursor: in.Cursor, Limit: in.Limit,
	}
	if in.EntityID != "" && in.EntityType == nil {
		return changeList{}, apperrors.Validation("invalid filter", apperrors.Field("entityType", "required with entityId")).
			Op("mcpserver.listConfigurationChanges")
	}
	if in.EntityType != nil {
		filter.Entities = []model.ActivitySubjectType{*in.EntityType}
		if in.EntityID != "" {
			filter.SubjectType, filter.SubjectID = *in.EntityType, in.EntityID
		}
	}
	page, err := s.services.Activity.List(ctx, filter)
	if err != nil {
		return changeList{}, err
	}
	out := changeList{Changes: make([]changeView, len(page.Events)), NextCursor: page.NextCursor}
	for i, ev := range page.Events {
		if out.Changes[i], err = viewChange(ev, in.Detail); err != nil {
			return changeList{}, err
		}
	}
	return out, nil
}

func viewChange(ev model.ActivityEvent, detail bool) (changeView, error) {
	data, err := changeData(ev)
	if err != nil {
		return changeView{}, apperrors.Internalf("activity event %s has undecodable data: %v", ev.ID, err).Op("mcpserver.viewChange").NotRetryable()
	}
	_, action, _ := strings.Cut(ev.Kind, ".")
	v := changeView{
		ID: ev.ID.String(), OccurredAt: ev.OccurredAt, Action: action,
		ChangedFields: []string{}, BatchID: ev.BatchID, UndoesBatchID: ev.UndoesBatchID,
		Via: viaView{Door: string(ev.ViaDoor), Credential: string(ev.ViaCredential), Client: untrustedPtr(ev.ViaClient, maxName)},
	}
	for _, subject := range ev.Subjects {
		if subject.Role == model.ActivitySubjectPrimary {
			v.Entity = entityView{Type: subject.Type, ID: subject.ID, Name: snapshotName(data)}
		}
	}
	if data.Before != nil && data.After != nil {
		v.ChangedFields = changedFields(v.Entity, data.Before, data.After)
	}
	if detail {
		v.Before, v.After = data.Before, data.After
	}
	if data.Cause != nil {
		v.CausedBy = &entityView{Type: data.Cause.Kind, ID: data.Cause.ID}
	}
	if ev.ActorUserID != nil {
		v.Actor = &ref{ID: ev.ActorUserID.String()}
		if ev.ActorLabel != nil {
			v.Actor.Name = *ev.ActorLabel
		}
	}
	if ev.ViaCredentialLabel != nil {
		v.Via.CredentialName = *ev.ViaCredentialLabel
	}
	return v, nil
}

// changeData reads a change's before and after. A reorder stores two lists of
// rules, returned as one field called order.
func changeData(ev model.ActivityEvent) (activity.ConfigChangeData, error) {
	var data activity.ConfigChangeData
	if ev.Kind != activity.KindRoutingRulesReordered {
		return data, json.Unmarshal(ev.Data, &data)
	}
	var reorder struct{ Before, After any }
	if err := json.Unmarshal(ev.Data, &reorder); err != nil {
		return data, err
	}
	data.Before = map[string]any{"order": reorder.Before}
	data.After = map[string]any{"order": reorder.After}
	return data, nil
}

func snapshotName(data activity.ConfigChangeData) string {
	for _, snapshot := range []map[string]any{data.After, data.Before} {
		if name, ok := snapshot["name"].(string); ok {
			return name
		}
	}
	return ""
}

func changedFields(e entityView, before, after map[string]any) []string {
	var secrets []string
	if entity, ok := configmanifest.Lookup(configmanifest.Kind(e.Type)); ok {
		secrets = entity.SecretFields(e.ID)
	}
	fields := []string{}
	for field, value := range after {
		old, had := before[field]
		changed := !had || !reflect.DeepEqual(old, value)
		if slices.Contains(secrets, field) {
			// A replaced secret looks the same on both sides; its marker says
			// it changed.
			marker, _ := value.(map[string]any)
			changed = marker["changed"] == true
		}
		if changed {
			fields = append(fields, field)
		}
	}
	for field := range before {
		if _, kept := after[field]; !kept {
			fields = append(fields, field)
		}
	}
	sort.Strings(fields)
	return fields
}
