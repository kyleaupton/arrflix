package mcpserver

import (
	"context"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/qualityprofile"
)

// How the write tools' descriptions end. An update replaces the entity whole,
// so a field the agent forgets is a field it clears.
const (
	aboutUpdates = ` This replaces the whole thing: start from what get_configuration returns, and send every field you want to keep. changedFields in the result names each one that changed, so check that it lists only what you meant to change.`
	aboutBatches = ` Pass the batchId of an earlier write to make this part of the same batch.`
)

type batchInput struct {
	BatchID *uuid.UUID `json:"batchId,omitempty" jsonschema:"The batchId an earlier write of yours returned, to add this change to that batch. Leave out to start a new one."`
}

type deleteInput struct {
	ID uuid.UUID `json:"id"`
	batchInput
}

type createQualityProfileInput struct {
	qualityProfileFields
	batchInput
}

type updateQualityProfileInput struct {
	ID uuid.UUID `json:"id"`
	qualityProfileFields
	batchInput
}

type createCustomFormatInput struct {
	customFormatFields
	batchInput
}

type updateCustomFormatInput struct {
	ID uuid.UUID `json:"id"`
	customFormatFields
	batchInput
}

type createRoutingRuleInput struct {
	routingRuleFields
	batchInput
}

type updateRoutingRuleInput struct {
	ID uuid.UUID `json:"id"`
	routingRuleFields
	batchInput
}

type createNameTemplateInput struct {
	nameTemplateFields
	batchInput
}

type updateNameTemplateInput struct {
	ID uuid.UUID `json:"id"`
	nameTemplateFields
	batchInput
}

type updateTierBindingInput struct {
	Tier      qualityprofile.Tier `json:"tier"`
	Domain    model.MediaType     `json:"domain"`
	ProfileID uuid.UUID           `json:"profileId" jsonschema:"A quality profile of the same domain"`
	batchInput
}

type reorderRoutingRulesInput struct {
	IDs []uuid.UUID `json:"ids" jsonschema:"Every routing rule's id, in the order to evaluate them"`
	batchInput
}

type undoChangesInput struct {
	BatchID uuid.UUID `json:"batchId" jsonschema:"The batch to undo, as a write or list_configuration_changes returned it"`
}

type writtenChange struct {
	Action        string      `json:"action" jsonschema:"created, updated, deleted, or reordered for the list of routing rules"`
	Entity        entityView  `json:"entity"`
	ChangedFields []string    `json:"changedFields" jsonschema:"Fields that differ, for an update; order for a reorder"`
	CausedBy      *entityView `json:"causedBy,omitempty" jsonschema:"The thing whose change led to this one, such as a deleted name template for a rule that used it"`
}

type writeResult struct {
	BatchID *uuid.UUID      `json:"batchId" jsonschema:"Pass to your next write to add to the same batch, or to undo_changes to reverse it. null when nothing changed and no batch was given."`
	Changes []writtenChange `json:"changes" jsonschema:"Everything this call changed, other things it affected included. Empty when everything already was as asked."`
}

type undoResult struct {
	BatchID uuid.UUID       `json:"batchId" jsonschema:"The undo's own batch. Undoing it makes the changes again. Nothing can be added to it."`
	Undoes  uuid.UUID       `json:"undoes" jsonschema:"The batch that was undone"`
	Changes []writtenChange `json:"changes" jsonschema:"Everything the undo changed"`
}

func (s *server) addWriteTools() {
	addTool(s, "create_quality_profile", "Create a quality profile",
		`Creates a quality profile. It does nothing until update_tier_binding puts it on a tier. Try it first with simulate_quality, by passing the same fields as profile.`+aboutBatches+`

Example: {"name": "HD", "domain": "movie", "bins": [{"source": "BluRay", "resolution": "1080p"}, {"source": "WEB-DL", "resolution": "1080p"}], "cutoff": {"source": "BluRay", "resolution": "1080p"}, "minSeeders": 5}`,
		s.createQualityProfile)
	addTool(s, "update_quality_profile", "Update a quality profile",
		`Changes a saved quality profile. Try it first with simulate_quality, by passing the same fields as profile.`+aboutUpdates+aboutBatches+`

Example: {"id": "…", "name": "HD", "domain": "movie", "bins": [{"source": "BluRay", "resolution": "1080p"}], "cutoff": {"source": "BluRay", "resolution": "1080p"}, "minSeeders": 10, "formats": [{"customFormatId": "…", "weight": 10}]}`,
		s.updateQualityProfile)
	addTool(s, "delete_quality_profile", "Delete a quality profile",
		`Deletes a quality profile. One that a tier or a tracked title uses is refused: put another profile on the tier first, with update_tier_binding.`+aboutBatches+`

Example: {"id": "…"}`,
		s.deleteQualityProfile)

	addTool(s, "create_custom_format", "Create a custom format",
		`Creates a custom format: a named condition quality profiles can score. It does nothing until update_quality_profile adds it to a profile's formats. Try it first with simulate_quality, by passing the same fields as customFormat with a weight.`+aboutBatches+`

Example: {"name": "Repack", "domain": "movie", "conditions": {"op": "==", "left": {"kind": "field", "path": "quality.is_repack"}, "right": {"kind": "literal", "literal": {"type": "bool", "bool": true}}}}`,
		s.createCustomFormat)
	addTool(s, "update_custom_format", "Update a custom format",
		`Changes a saved custom format, for every quality profile that scores it. Try it first with simulate_quality, by passing the same fields as customFormat.`+aboutUpdates+aboutBatches+`

Example: {"id": "…", "name": "Repack", "domain": "movie", "conditions": {…}}`,
		s.updateCustomFormat)
	addTool(s, "delete_custom_format", "Delete a custom format",
		`Deletes a custom format. Every quality profile that scored it stops scoring it, and is listed in changes.`+aboutBatches+`

Example: {"id": "…"}`,
		s.deleteCustomFormat)

	addTool(s, "create_routing_rule", "Create a routing rule",
		`Creates a routing rule, last in the order. A rule after the first match is never reached unless that match has continue set, so follow with reorder_routing_rules if it must come earlier. Try it first with simulate_routing, by passing the same fields as rule, with the position it will have.`+aboutBatches+`

Example: {"name": "4K movies", "enabled": true, "continue": false, "libraryId": "…", "conditions": {"op": "==", "left": {"kind": "field", "path": "quality.resolution"}, "right": {"kind": "literal", "literal": {"type": "enum", "str": "2160p"}}}}`,
		s.createRoutingRule)
	addTool(s, "update_routing_rule", "Update a routing rule",
		`Changes a saved routing rule, leaving its place in the order. Try it first with simulate_routing, by passing the same fields as rule.`+aboutUpdates+aboutBatches+`

Example: {"id": "…", "name": "4K movies", "enabled": false, "continue": false, "libraryId": "…", "conditions": {…}}`,
		s.updateRoutingRule)
	addTool(s, "delete_routing_rule", "Delete a routing rule",
		`Deletes a routing rule. To see what happens without it, use simulate_routing with the rule and enabled false.`+aboutBatches+`

Example: {"id": "…"}`,
		s.deleteRoutingRule)
	addTool(s, "reorder_routing_rules", "Reorder the routing rules",
		`Sets the order routing rules are evaluated in. List every rule's id exactly once, first to last; get_configuration returns them in the current order.`+aboutBatches+`

Example: {"ids": ["…", "…", "…"]}`,
		s.reorderRoutingRules)

	addTool(s, "create_name_template", "Create a name template",
		`Creates a name template: what imported files and folders are called, as a Go template. It does nothing until a routing rule uses it or it is the default. Simulating doesn't render templates, so start from one that get_configuration shows working.`+aboutBatches+`

Example: {"name": "Plex", "type": "movie", "template": "{{.Media.CleanTitle}} ({{.Media.Year}}) [{{.Quality.Full}}]", "movieDirTemplate": "{{.Media.CleanTitle}} ({{.Media.Year}})", "default": false}`,
		s.createNameTemplate)
	addTool(s, "update_name_template", "Update a name template",
		`Changes a saved name template, for files imported from now on. A type always has a default, so default can't be turned off here: make another template the default instead.`+aboutUpdates+aboutBatches+`

Example: {"id": "…", "name": "Plex", "type": "movie", "template": "{{.Media.CleanTitle}} ({{.Media.Year}})", "movieDirTemplate": "{{.Media.CleanTitle}} ({{.Media.Year}})", "default": true}`,
		s.updateNameTemplate)
	addTool(s, "delete_name_template", "Delete a name template",
		`Deletes a name template. Every routing rule that used it falls back to the default, and is listed in changes. The default itself is refused: make another template the default first.`+aboutBatches+`

Example: {"id": "…"}`,
		s.deleteNameTemplate)

	addTool(s, "update_tier_binding", "Update a tier binding",
		`Sets the quality profile a tier uses for movies or for series. People pick a tier when they request a title.`+aboutBatches+`

Example: {"tier": "HD", "domain": "movie", "profileId": "…"}`,
		s.updateTierBinding)
	addTool(s, "undo_changes", "Undo changes",
		`Undoes a batch of rule changes, all of it or none. It can be any batch, one made in the app included. It is refused if anything the batch changed has been changed since, or if something else changed it in between. Undoing the undo makes the changes again.

Example: {"batchId": "…"}`,
		s.undoChanges)
}

// write runs one service write in a batch and reports what it changed.
func (s *server) write(ctx context.Context, batch batchInput, run func(ctx context.Context) error) (writeResult, error) {
	w, err := s.services.Activity.InBatch(ctx, batch.BatchID, run)
	if err != nil {
		return writeResult{}, err
	}
	changes, err := viewWritten(w.Events)
	return writeResult{BatchID: w.BatchID, Changes: changes}, err
}

func viewWritten(events []model.ActivityEvent) ([]writtenChange, error) {
	out := make([]writtenChange, len(events))
	for i, ev := range events {
		v, err := viewChange(ev, false)
		if err != nil {
			return nil, err
		}
		out[i] = writtenChange{Action: v.Action, Entity: v.Entity, ChangedFields: v.ChangedFields, CausedBy: v.CausedBy}
	}
	return out, nil
}

// The checks below that an id exists make a wrong one an error that says where
// to find the right one. A service's delete, as in REST, accepts any id.

func (s *server) profileExists(ctx context.Context, id uuid.UUID) error {
	_, err := s.services.QualityProfiles.GetProfile(ctx, id)
	return withHint(err, "get_configuration lists the quality profiles")
}

func (s *server) customFormatExists(ctx context.Context, id uuid.UUID) error {
	_, err := s.services.QualityProfiles.GetCustomFormat(ctx, id)
	return withHint(err, "get_configuration lists the custom formats")
}

func (s *server) routingRuleExists(ctx context.Context, id uuid.UUID) error {
	_, err := s.services.Routing.Get(ctx, id)
	return withHint(err, "get_configuration lists the routing rules")
}

func (s *server) nameTemplateExists(ctx context.Context, id uuid.UUID) error {
	_, err := s.services.NameTemplates.Get(ctx, id)
	return withHint(err, "get_configuration lists the name templates")
}

func (s *server) createQualityProfile(ctx context.Context, in createQualityProfileInput) (writeResult, error) {
	profile, err := in.input()
	if err != nil {
		return writeResult{}, err
	}
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		_, err := s.services.QualityProfiles.CreateProfile(ctx, profile)
		return err
	})
}

func (s *server) updateQualityProfile(ctx context.Context, in updateQualityProfileInput) (writeResult, error) {
	profile, err := in.input()
	if err != nil {
		return writeResult{}, err
	}
	if err := s.profileExists(ctx, in.ID); err != nil {
		return writeResult{}, err
	}
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		_, err := s.services.QualityProfiles.UpdateProfile(ctx, in.ID, profile)
		return err
	})
}

func (s *server) deleteQualityProfile(ctx context.Context, in deleteInput) (writeResult, error) {
	if err := s.profileExists(ctx, in.ID); err != nil {
		return writeResult{}, err
	}
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		return s.services.QualityProfiles.DeleteProfile(ctx, in.ID)
	})
}

func (s *server) createCustomFormat(ctx context.Context, in createCustomFormatInput) (writeResult, error) {
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		_, err := s.services.QualityProfiles.CreateCustomFormat(ctx, in.input())
		return err
	})
}

func (s *server) updateCustomFormat(ctx context.Context, in updateCustomFormatInput) (writeResult, error) {
	if err := s.customFormatExists(ctx, in.ID); err != nil {
		return writeResult{}, err
	}
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		_, err := s.services.QualityProfiles.UpdateCustomFormat(ctx, in.ID, in.input())
		return err
	})
}

func (s *server) deleteCustomFormat(ctx context.Context, in deleteInput) (writeResult, error) {
	if err := s.customFormatExists(ctx, in.ID); err != nil {
		return writeResult{}, err
	}
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		return s.services.QualityProfiles.DeleteCustomFormat(ctx, in.ID)
	})
}

func (s *server) createRoutingRule(ctx context.Context, in createRoutingRuleInput) (writeResult, error) {
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		_, err := s.services.Routing.Create(ctx, in.input())
		return err
	})
}

func (s *server) updateRoutingRule(ctx context.Context, in updateRoutingRuleInput) (writeResult, error) {
	if err := s.routingRuleExists(ctx, in.ID); err != nil {
		return writeResult{}, err
	}
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		_, err := s.services.Routing.Update(ctx, in.ID, in.input())
		return err
	})
}

func (s *server) deleteRoutingRule(ctx context.Context, in deleteInput) (writeResult, error) {
	if err := s.routingRuleExists(ctx, in.ID); err != nil {
		return writeResult{}, err
	}
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		return s.services.Routing.Delete(ctx, in.ID)
	})
}

func (s *server) reorderRoutingRules(ctx context.Context, in reorderRoutingRulesInput) (writeResult, error) {
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		_, err := s.services.Routing.Reorder(ctx, in.IDs)
		return err
	})
}

func (s *server) createNameTemplate(ctx context.Context, in createNameTemplateInput) (writeResult, error) {
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		_, err := s.services.NameTemplates.Create(ctx, in.Name, string(in.Type), in.Template,
			in.SeriesShowTemplate, in.SeriesSeasonTemplate, in.MovieDirTemplate, in.Default)
		return err
	})
}

func (s *server) updateNameTemplate(ctx context.Context, in updateNameTemplateInput) (writeResult, error) {
	if err := s.nameTemplateExists(ctx, in.ID); err != nil {
		return writeResult{}, err
	}
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		_, err := s.services.NameTemplates.Update(ctx, in.ID, in.Name, string(in.Type), in.Template,
			in.SeriesShowTemplate, in.SeriesSeasonTemplate, in.MovieDirTemplate, in.Default)
		return err
	})
}

func (s *server) deleteNameTemplate(ctx context.Context, in deleteInput) (writeResult, error) {
	if err := s.nameTemplateExists(ctx, in.ID); err != nil {
		return writeResult{}, err
	}
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		return s.services.NameTemplates.Delete(ctx, in.ID)
	})
}

func (s *server) updateTierBinding(ctx context.Context, in updateTierBindingInput) (writeResult, error) {
	if err := s.profileExists(ctx, in.ProfileID); err != nil {
		return writeResult{}, err
	}
	return s.write(ctx, in.batchInput, func(ctx context.Context) error {
		_, err := s.services.QualityProfiles.BindTier(ctx, string(in.Tier), string(in.Domain), in.ProfileID)
		return err
	})
}

func (s *server) undoChanges(ctx context.Context, in undoChangesInput) (undoResult, error) {
	undone, err := s.services.Undo.UndoBatch(ctx, in.BatchID)
	if err != nil {
		return undoResult{}, withHint(err, "list_configuration_changes lists changes with their batchId")
	}
	events, err := s.services.Activity.ListBatch(ctx, undone.BatchID)
	if err != nil {
		return undoResult{}, err
	}
	changes, err := viewWritten(events)
	return undoResult{BatchID: undone.BatchID, Undoes: undone.Undoes, Changes: changes}, err
}
