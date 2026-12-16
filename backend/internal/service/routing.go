package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/pathmapping"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/routing"
	"github.com/kyleaupton/arrflix/internal/rules"
)

// RoutingService orchestrates the routing domain: rule CRUD with
// authoring-time validation against the field registry, the grab-time
// dispatch (pure routing.Dispatch plus default fallbacks from config), and
// the editor's field catalog.
type RoutingService struct {
	repo     *repo.Repository
	reg      *rules.Registry
	activity *ActivityService
}

func NewRoutingService(r *repo.Repository, act *ActivityService) *RoutingService {
	return &RoutingService{repo: r, reg: rules.NewRegistry(), activity: act}
}

// RoutingRuleInput is the writeable shape for rule create/update. Conditions
// carries the canonical condition-tree JSON; it is decoded, type-checked
// against the registry, and re-encoded canonically before storage.
type RoutingRuleInput struct {
	Name           string
	Enabled        bool
	Conditions     json.RawMessage
	DownloaderID   *uuid.UUID
	LibraryID      *uuid.UUID
	NameTemplateID *uuid.UUID
	SaveTo         *string
	Continue       bool
}

func (s *RoutingService) List(ctx context.Context) ([]model.RoutingRule, error) {
	return s.repo.ListRoutingRules(ctx)
}

func (s *RoutingService) Get(ctx context.Context, id uuid.UUID) (model.RoutingRule, error) {
	return s.repo.GetRoutingRule(ctx, id)
}

// Create appends a rule to the end of the list. The rule table is locked for
// the transaction, since the new position depends on every other rule.
func (s *RoutingService) Create(ctx context.Context, in RoutingRuleInput) (model.RoutingRule, error) {
	conditions, saveTo, err := s.validateInput(ctx, s.repo, in, "RoutingService.Create")
	if err != nil {
		return model.RoutingRule{}, err
	}
	var out model.RoutingRule
	err = s.repo.InTx(ctx, func(r *repo.Repository) error {
		if err := r.LockRoutingRules(ctx); err != nil {
			return err
		}
		created, err := r.CreateRoutingRule(ctx, repo.CreateRoutingRuleParams{
			Name:           in.Name,
			Enabled:        in.Enabled,
			Conditions:     conditions,
			DownloaderID:   in.DownloaderID,
			LibraryID:      in.LibraryID,
			NameTemplateID: in.NameTemplateID,
			SaveTo:         saveTo,
			Continue:       in.Continue,
		})
		if err != nil {
			return err
		}
		if out, err = r.GetRoutingRule(ctx, created.ID); err != nil {
			return err
		}
		index, err := ruleIndex(ctx, r, out.ID)
		if err != nil {
			return err
		}
		return recordRoutingRuleChange(ctx, s.activity, r, out.ID, nil, &out, nil, &index)
	})
	return out, err
}

func (s *RoutingService) Update(ctx context.Context, id uuid.UUID, in RoutingRuleInput) (model.RoutingRule, error) {
	conditions, saveTo, err := s.validateInput(ctx, s.repo, in, "RoutingService.Update")
	if err != nil {
		return model.RoutingRule{}, err
	}
	var out model.RoutingRule
	err = s.repo.InTx(ctx, func(r *repo.Repository) error {
		before, err := r.GetRoutingRuleForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if _, err := r.UpdateRoutingRule(ctx, repo.UpdateRoutingRuleParams{
			ID:             id,
			Name:           in.Name,
			Enabled:        in.Enabled,
			Conditions:     conditions,
			DownloaderID:   in.DownloaderID,
			LibraryID:      in.LibraryID,
			NameTemplateID: in.NameTemplateID,
			SaveTo:         saveTo,
			Continue:       in.Continue,
		}); err != nil {
			return err
		}
		if out, err = r.GetRoutingRule(ctx, id); err != nil {
			return err
		}
		return recordRoutingRuleChange(ctx, s.activity, r, id, &before, &out, nil, nil)
	})
	return out, err
}

// Delete removes the rule. Deleting one that doesn't exist succeeds and
// records nothing.
func (s *RoutingService) Delete(ctx context.Context, id uuid.UUID) error {
	return s.repo.InTx(ctx, func(r *repo.Repository) error {
		if err := r.LockRoutingRules(ctx); err != nil {
			return err
		}
		before, err := r.GetRoutingRuleForUpdate(ctx, id)
		if apperrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		index, err := ruleIndex(ctx, r, id)
		if err != nil {
			return err
		}
		if err := r.DeleteRoutingRule(ctx, id); err != nil {
			return err
		}
		return recordRoutingRuleChange(ctx, s.activity, r, id, &before, nil, nil, &index)
	})
}

// Reorder reassigns positions from the full ordered id list. The list must be
// a permutation of every existing rule — reordering is a list-level
// operation, not a per-rule patch. Submitting the current order writes and
// records nothing.
func (s *RoutingService) Reorder(ctx context.Context, ids []uuid.UUID) ([]model.RoutingRule, error) {
	var out []model.RoutingRule
	err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		if err := r.LockRoutingRules(ctx); err != nil {
			return err
		}
		existing, err := r.ListRoutingRules(ctx)
		if err != nil {
			return err
		}
		if err := validateRuleOrder(existing, ids); err != nil {
			return err
		}
		unchanged := true
		for i, rule := range existing {
			if rule.ID != ids[i] {
				unchanged = false
				break
			}
		}
		if unchanged {
			out = existing
			return nil
		}

		if err := r.UpdateRoutingRulePositions(ctx, ids); err != nil {
			return err
		}
		if out, err = r.ListRoutingRules(ctx); err != nil {
			return err
		}
		return s.activity.Record(ctx, r, activity.RoutingRulesReordered{
			Before: ruleRefs(existing),
			After:  ruleRefs(out),
		})
	})
	return out, err
}

func validateRuleOrder(existing []model.RoutingRule, ids []uuid.UUID) error {
	current := make(map[uuid.UUID]bool, len(existing))
	for _, r := range existing {
		current[r.ID] = true
	}
	seen := make(map[uuid.UUID]bool, len(ids))
	var fields []apperrors.FieldError
	for i, id := range ids {
		if seen[id] {
			fields = append(fields, apperrors.Field(fmt.Sprintf("body.ids[%d]", i), "duplicate rule id"))
		}
		seen[id] = true
		if !current[id] {
			fields = append(fields, apperrors.Field(fmt.Sprintf("body.ids[%d]", i), "unknown rule id"))
		}
	}
	if len(ids) != len(existing) {
		fields = append(fields, apperrors.Field("body.ids", fmt.Sprintf("must list all %d rules, got %d", len(existing), len(ids))))
	}
	if len(fields) > 0 {
		return apperrors.Validation("invalid rule order", fields...).Op("RoutingService.Reorder")
	}
	return nil
}

func ruleRefs(rules []model.RoutingRule) []activity.RuleRef {
	out := make([]activity.RuleRef, 0, len(rules))
	for _, r := range rules {
		out = append(out, activity.RuleRef{ID: r.ID, Name: r.Name})
	}
	return out
}

// ruleIndex is the rule's 0-based place in the list as r sees it now.
func ruleIndex(ctx context.Context, r *repo.Repository, id uuid.UUID) (int, error) {
	rules, err := r.ListRoutingRules(ctx)
	if err != nil {
		return 0, err
	}
	for i, rule := range rules {
		if rule.ID == id {
			return i, nil
		}
	}
	return 0, apperrors.NotFoundf("routing rule %s not found", id).Op("RoutingService.ruleIndex")
}

// recordRoutingRuleChange records a rule's change through r; a nil before is a
// create and a nil after a delete. The downloader, library and name template
// the rule references before or after the change are related subjects. index
// is the rule's place in the list, given for a create or a delete.
func recordRoutingRuleChange(ctx context.Context, act *ActivityService, r *repo.Repository, id uuid.UUID, before, after *model.RoutingRule, cause *activity.ConfigCause, index *int) error {
	c := configChange{kind: configmanifest.KindRoutingRule, id: id.String(), cause: cause, index: index}
	var related []model.ActivitySubject
	seen := map[model.ActivitySubject]bool{}
	addRefs := func(rule model.RoutingRule) {
		for _, ref := range []struct {
			typ model.ActivitySubjectType
			id  *uuid.UUID
		}{
			{activity.SubjectDownloader, rule.DownloaderID},
			{activity.SubjectLibrary, rule.LibraryID},
			{activity.SubjectNameTemplate, rule.NameTemplateID},
		} {
			if ref.id == nil {
				continue
			}
			sub := activity.Related(ref.typ, ref.id.String())
			if !seen[sub] {
				seen[sub] = true
				related = append(related, sub)
			}
		}
	}
	if before != nil {
		c.before, c.name = configmanifest.SnapshotRoutingRule(*before), before.Name
		addRefs(*before)
	}
	if after != nil {
		c.after, c.name = configmanifest.SnapshotRoutingRule(*after), after.Name
		addRefs(*after)
	}
	c.related = related
	return act.recordConfigChange(ctx, r, c)
}

// recordRuleCascade records what deleting the entity named by cause did to
// the rules that referenced it. Those references are ON DELETE SET NULL, so
// the caller reads and locks the rules (ListRoutingRulesReferencingForUpdate)
// before the delete; each is re-read here, so the event records what the
// database actually did.
func recordRuleCascade(ctx context.Context, act *ActivityService, r *repo.Repository, before []model.RoutingRule, cause activity.ConfigCause) error {
	for i := range before {
		after, err := r.GetRoutingRule(ctx, before[i].ID)
		if err != nil {
			return err
		}
		if err := recordRoutingRuleChange(ctx, act, r, after.ID, &before[i], &after, &cause, nil); err != nil {
			return err
		}
	}
	return nil
}

// cleanSaveTo checks a save-to path without looking at the disk. Empty or nil
// is unset (nil, ""); otherwise it must be absolute. It returns the cleaned
// path, or the field problem.
func cleanSaveTo(saveTo *string) (*string, string) {
	if saveTo == nil || *saveTo == "" {
		return nil, ""
	}
	if !filepath.IsAbs(*saveTo) {
		return nil, "must be an absolute path"
	}
	clean := filepath.Clean(*saveTo)
	return &clean, ""
}

// validateSaveTo is cleanSaveTo for a path about to be saved, which must also
// be a directory Arrflix can see.
func validateSaveTo(saveTo *string) (*string, string) {
	clean, problem := cleanSaveTo(saveTo)
	if clean == nil {
		return nil, problem
	}
	info, err := os.Stat(*clean)
	switch {
	case err != nil:
		return nil, fmt.Sprintf("not accessible: %v", err)
	case !info.IsDir():
		return nil, "not a directory"
	}
	return clean, ""
}

// validateInput runs every authoring-time check and returns the canonical
// condition bytes and cleaned save-to path to store. All field problems are
// collected so the editor can flag everything at once. References are looked
// up through r.
func (s *RoutingService) validateInput(ctx context.Context, r *repo.Repository, in RoutingRuleInput, op string) ([]byte, *string, error) {
	return s.checkInput(ctx, r, in, validateSaveTo, op)
}

// checkInput is validateInput with the save-to check given by the caller.
func (s *RoutingService) checkInput(ctx context.Context, r *repo.Repository, in RoutingRuleInput, checkSaveTo func(*string) (*string, string), op string) ([]byte, *string, error) {
	var fields []apperrors.FieldError
	if in.Name == "" {
		fields = append(fields, apperrors.Field("body.name", "required"))
	}

	// Decode + type-check the condition tree against the registry.
	var canonical []byte
	if len(in.Conditions) == 0 {
		fields = append(fields, apperrors.Field("body.conditions", "required"))
	} else {
		var cond rules.Condition
		if err := json.Unmarshal(in.Conditions, &cond); err != nil {
			fields = append(fields, apperrors.Field("body.conditions", "not a valid condition tree"))
		} else if err := s.reg.Validate(&cond); err != nil {
			var verr *rules.ValidationError
			if errors.As(err, &verr) {
				for _, p := range verr.Problems {
					loc := "body.conditions"
					if p.Loc != "" {
						loc += "." + p.Loc
					}
					fields = append(fields, apperrors.Field(loc, p.Msg))
				}
			} else {
				fields = append(fields, apperrors.Field("body.conditions", err.Error()))
			}
		} else {
			// Re-encode the decoded tree so the stored bytes are the canonical
			// encoding regardless of the caller's whitespace or key order.
			canonical, _ = json.Marshal(&cond)
		}
	}

	// Referenced action targets must resolve at save time. Post-save
	// disappearance is handled by the schema's ON DELETE SET NULL plus the
	// dispatch fallback.
	if in.DownloaderID != nil {
		if _, err := r.GetDownloader(ctx, *in.DownloaderID); apperrors.IsNotFound(err) {
			fields = append(fields, apperrors.Field("body.downloaderId", "downloader not found"))
		} else if err != nil {
			return nil, nil, err
		}
	}
	if in.LibraryID != nil {
		if _, err := r.GetLibrary(ctx, *in.LibraryID); apperrors.IsNotFound(err) {
			fields = append(fields, apperrors.Field("body.libraryId", "library not found"))
		} else if err != nil {
			return nil, nil, err
		}
	}
	if in.NameTemplateID != nil {
		if _, err := r.GetNameTemplate(ctx, *in.NameTemplateID); apperrors.IsNotFound(err) {
			fields = append(fields, apperrors.Field("body.nameTemplateId", "name template not found"))
		} else if err != nil {
			return nil, nil, err
		}
	}

	// Post-save disappearance of the folder fails the grab instead (SavePath).
	saveTo, problem := checkSaveTo(in.SaveTo)
	if problem != "" {
		fields = append(fields, apperrors.Field("body.saveTo", problem))
	}

	if len(fields) > 0 {
		return nil, nil, apperrors.Validation("invalid routing rule", fields...).Op(op)
	}
	return canonical, saveTo, nil
}

// Dispatch evaluates the rule list against the subject at grab and returns
// the action set with the downloader, library and name template resolved —
// those slots no rule filled fall back to the configured defaults. SaveTo has
// no default: when no rule sets it, it stays nil. The Evaluation is routing's
// dispatch record (the returned Final reflects the post-fallback set; FellBack
// says which slots came from defaults).
func (s *RoutingService) Dispatch(ctx context.Context, subject model.Subject) (routing.ActionSet, routing.Evaluation, error) {
	rows, err := s.repo.ListRoutingRules(ctx)
	if err != nil {
		return routing.ActionSet{}, routing.Evaluation{}, err
	}
	return s.dispatch(ctx, rows, subject)
}

func (s *RoutingService) dispatch(ctx context.Context, rows []model.RoutingRule, subject model.Subject) (routing.ActionSet, routing.Evaluation, error) {
	rs := make([]routing.Rule, 0, len(rows))
	for _, row := range rows {
		var cond rules.Condition
		if err := json.Unmarshal(row.Conditions, &cond); err != nil {
			return routing.ActionSet{}, routing.Evaluation{}, apperrors.Internalf(
				"routing rule %s has undecodable conditions: %v", row.ID, err).
				Op("RoutingService.Dispatch").
				NotRetryable()
		}
		rs = append(rs, routing.Rule{
			ID:         row.ID,
			Name:       row.Name,
			Enabled:    row.Enabled,
			Position:   row.Position,
			Conditions: &cond,
			Actions: routing.ActionSet{
				DownloaderID:   row.DownloaderID,
				LibraryID:      row.LibraryID,
				NameTemplateID: row.NameTemplateID,
				SaveTo:         row.SaveTo,
			},
			Continue: row.Continue,
		})
	}

	final, eval := routing.Dispatch(s.reg, rs, subject)

	// Fill unset slots from the configured defaults. The media type for the
	// library/template defaults comes from the matched media, falling back to
	// category-prefix inference when the subject wasn't matched.
	if final.DownloaderID == nil {
		downloader, err := s.repo.GetDefaultDownloader(ctx, "torrent")
		if err != nil {
			return final, eval, err
		}
		id := downloader.ID
		final.DownloaderID = &id
	}

	mediaType := model.MediaType(subject.Media.Type)
	if mediaType == "" {
		for _, cat := range subject.Release.Candidate.Categories {
			if strings.HasPrefix(cat, "Movies/") || cat == "Movies" {
				mediaType = model.MediaTypeMovie
				break
			}
			if strings.HasPrefix(cat, "TV/") || cat == "TV" {
				mediaType = model.MediaTypeSeries
				break
			}
		}
	}

	if final.LibraryID == nil {
		library, err := s.repo.GetDefaultLibrary(ctx, string(mediaType))
		if err != nil {
			return final, eval, err
		}
		id := library.ID
		final.LibraryID = &id
	}
	if final.NameTemplateID == nil {
		nameTemplate, err := s.repo.GetDefaultNameTemplate(ctx, string(mediaType))
		if err != nil {
			return final, eval, err
		}
		id := nameTemplate.ID
		final.NameTemplateID = &id
	}

	eval.Final = final
	if final.SaveTo != nil {
		translated, err := s.toDownloaderFrame(ctx, *final.DownloaderID, *final.SaveTo)
		if err != nil {
			return final, eval, err
		}
		if translated != *final.SaveTo {
			eval.DownloaderSavePath = translated
		}
	}
	return final, eval, nil
}

// RoutingSimulation is a simulated routing verdict: the dispatch record a real
// grab of the release would get, and the inputs it wasn't given that an
// evaluated rule asked for.
type RoutingSimulation struct {
	Evaluation routing.Evaluation
	Missing    []model.MissingInput
	// SaveToUnchecked is set when the draft has a save-to folder: a save would
	// refuse one that doesn't exist, and a simulation doesn't look.
	SaveToUnchecked bool
}

// RoutingDraft is an unsaved rule to simulate among the saved ones. With an ID
// it stands in for that rule; without one it is a new rule, evaluated under
// the zero UUID. Position is its 1-based place in the order; nil is where a
// save would leave it, which is last for a new rule.
type RoutingDraft struct {
	ID       *uuid.UUID
	Position *int
	Rule     RoutingRuleInput
}

// Simulate dry-runs the rules against a release for the title media names. The
// Subject is the one a real grab would be decided on, built the way
// acquisition builds it, so the rules that fire and the defaults that fill the
// rest are the grab's. An input that wasn't given is unknown, never zero, and
// is listed in Missing when an evaluated rule's condition asked for it. A
// non-nil draft is evaluated as if it had been saved. Simulate only reads, and
// never touches the filesystem.
func (s *RoutingService) Simulate(ctx context.Context, mediaType model.MediaType, rel SimulatedRelease, media *SimulatedMedia, draft *RoutingDraft) (RoutingSimulation, error) {
	const op = "RoutingService.Simulate"
	if mediaType != model.MediaTypeMovie && mediaType != model.MediaTypeSeries {
		return RoutingSimulation{}, apperrors.Validation("media type is required to evaluate routing rules — pick movie or series",
			apperrors.Field("body.mediaType", "must be 'movie' or 'series'"),
		).Op(op)
	}
	subject, err := simulatedSubject(ctx, s.repo, mediaType, rel, media, op)
	if err != nil {
		return RoutingSimulation{}, err
	}
	rows, err := s.repo.ListRoutingRules(ctx)
	if err != nil {
		return RoutingSimulation{}, err
	}
	saveToUnchecked := false
	if draft != nil {
		rule, at, err := s.draftRule(ctx, rows, *draft, op)
		if err != nil {
			return RoutingSimulation{}, err
		}
		saveToUnchecked = rule.SaveTo != nil
		rows = slices.DeleteFunc(rows, func(r model.RoutingRule) bool { return draft.ID != nil && r.ID == *draft.ID })
		rows = slices.Insert(rows, at, rule)
		for i := range rows {
			rows[i].Position = int32(i)
		}
	}
	_, eval, err := s.dispatch(ctx, rows, subject)
	if err != nil {
		return RoutingSimulation{}, err
	}
	var traces []rules.Trace
	for _, r := range eval.Rules {
		if r.Trace != nil {
			traces = append(traces, *r.Trace)
		}
	}
	return RoutingSimulation{
		Evaluation:      eval,
		Missing:         missingInputs(s.reg, rules.UnknownFields(subject, traces...)),
		SaveToUnchecked: saveToUnchecked,
	}, nil
}

// draftRule validates a draft as a save would, short of looking its save-to
// folder up, and returns the rule with its index among the others.
func (s *RoutingService) draftRule(ctx context.Context, rows []model.RoutingRule, draft RoutingDraft, op string) (model.RoutingRule, int, error) {
	var id uuid.UUID
	at, last := len(rows), len(rows)
	if draft.ID != nil {
		id = *draft.ID
		last--
		at = slices.IndexFunc(rows, func(r model.RoutingRule) bool { return r.ID == id })
		if at < 0 {
			return model.RoutingRule{}, 0, apperrors.NotFoundf("routing rule %s not found", id).Op(op)
		}
	}
	conditions, saveTo, err := s.checkInput(ctx, s.repo, draft.Rule, cleanSaveTo, op)
	fields, err := draftFields(err, "rule")
	if err != nil {
		return model.RoutingRule{}, 0, err
	}
	if draft.Position != nil {
		at = *draft.Position - 1
		if at < 0 || at > last {
			fields = append(fields, apperrors.Field("body.rule.position", fmt.Sprintf("must be 1 to %d", last+1)))
		}
	}
	if len(fields) > 0 {
		return model.RoutingRule{}, 0, apperrors.Validation("invalid simulation", fields...).Op(op)
	}
	return model.RoutingRule{
		ID:             id,
		Name:           draft.Rule.Name,
		Enabled:        draft.Rule.Enabled,
		Conditions:     conditions,
		DownloaderID:   draft.Rule.DownloaderID,
		LibraryID:      draft.Rule.LibraryID,
		NameTemplateID: draft.Rule.NameTemplateID,
		SaveTo:         saveTo,
		Continue:       draft.Rule.Continue,
	}, at, nil
}

// SavePath resolves a dispatched action set's save location for the grab: the
// folder in the chosen downloader's frame, or nil when none is set. A folder
// that no longer exists fails the grab with an error naming it; the error is
// retryable, so an acquisition want backs off and tries again rather than
// silently downloading to the downloader's default.
func (s *RoutingService) SavePath(ctx context.Context, actions routing.ActionSet) (*string, error) {
	if actions.SaveTo == nil {
		return nil, nil
	}
	saveTo := *actions.SaveTo
	if !isAccessibleDir(saveTo) {
		return nil, apperrors.Internalf("routing save location %q is not an accessible directory; fix the routing rule", saveTo).
			Op("RoutingService.SavePath")
	}
	translated, err := s.toDownloaderFrame(ctx, *actions.DownloaderID, saveTo)
	if err != nil {
		return nil, err
	}
	return &translated, nil
}

// isAccessibleDir reports whether path exists in Arrflix's filesystem and is a
// directory.
func isAccessibleDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// toDownloaderFrame maps an Arrflix path into downloaderID's frame through
// that downloader's path mappings; with no matching mapping the path is
// unchanged.
func (s *RoutingService) toDownloaderFrame(ctx context.Context, downloaderID uuid.UUID, arrflixPath string) (string, error) {
	mappings, err := s.repo.ListPathMappings(ctx, downloaderID)
	if err != nil {
		return "", err
	}
	res, err := pathmapping.New(mappings).FromCanonical(arrflixPath)
	return res.Path, err
}

// GetFieldDefinitions returns the editor's field catalog, generated from the
// Subject struct tags. Unassembled namespaces (want.* — registered, but no
// producer populates them yet) are omitted so the editor can't offer fields
// that always evaluate indeterminate.
func (s *RoutingService) GetFieldDefinitions(ctx context.Context) ([]model.FieldDefinition, error) {
	subjectFields := model.ListSubjectFields()
	fields := make([]model.FieldDefinition, 0, len(subjectFields))

	for _, sf := range subjectFields {
		if strings.HasPrefix(sf.Path, "want.") {
			continue
		}
		fields = append(fields, subjectFieldToDefinition(sf))
	}

	return fields, nil
}

// subjectFieldToDefinition converts a SubjectFieldInfo to a FieldDefinition
func subjectFieldToDefinition(cf model.SubjectFieldInfo) model.FieldDefinition {
	fieldDef := model.FieldDefinition{
		Path:      cf.Path,
		Label:     cf.Label,
		ValueType: cf.ValueType,
		Phase:     cf.Phase,
	}

	// Convert type string to FieldType and set appropriate operators
	switch cf.Type {
	case "number":
		fieldDef.Type = model.FieldTypeNumber
		fieldDef.Operators = []string{"==", "!=", ">", ">=", "<", "<="}
	case "text":
		fieldDef.Type = model.FieldTypeText
		fieldDef.Operators = []string{"==", "!=", "contains", "in", "not in"}
	case "enum":
		fieldDef.Type = model.FieldTypeEnum
		fieldDef.Operators = []string{"==", "!=", "in", "not in"}
		// Convert enum values from []string to []EnumValue
		if len(cf.EnumValues) > 0 {
			fieldDef.EnumValues = make([]model.EnumValue, len(cf.EnumValues))
			for i, v := range cf.EnumValues {
				fieldDef.EnumValues[i] = model.EnumValue{Value: v, Label: v}
			}
		}
	case "boolean":
		fieldDef.Type = model.FieldTypeBoolean
		fieldDef.EnumValues = []model.EnumValue{
			{Value: "true", Label: "True"},
			{Value: "false", Label: "False"},
		}
		fieldDef.Operators = []string{"==", "!="}
	case "dynamic":
		fieldDef.Type = model.FieldTypeDynamic
		fieldDef.DynamicSource = cf.DynamicSource
		fieldDef.Operators = []string{"==", "!=", "in", "not in"}
	default:
		fieldDef.Type = model.FieldTypeText
		fieldDef.Operators = []string{"==", "!=", "contains"}
	}

	return fieldDef
}

// --- Undo --------------------------------------------------------------------

// restoreRule writes target as rule id's state through r, recreating it under
// id, last in the list, when cur is nil. It runs the checks a save runs
// against r, so a template restored earlier in the same transaction resolves.
// It records nothing: the undo records rule changes once the order is final,
// so each create carries its true place.
func (s *RoutingService) restoreRule(ctx context.Context, r *repo.Repository, id uuid.UUID, cur *model.RoutingRule, target model.RoutingRule) (model.RoutingRule, error) {
	conditions, saveTo, err := s.validateInput(ctx, r, RoutingRuleInput{
		Name:           target.Name,
		Enabled:        target.Enabled,
		Conditions:     target.Conditions,
		DownloaderID:   target.DownloaderID,
		LibraryID:      target.LibraryID,
		NameTemplateID: target.NameTemplateID,
		SaveTo:         target.SaveTo,
		Continue:       target.Continue,
	}, "RoutingService.restoreRule")
	if err != nil {
		return model.RoutingRule{}, notRestorable(err, "routing rule", target.Name)
	}
	params := repo.CreateRoutingRuleParams{
		Name:           target.Name,
		Enabled:        target.Enabled,
		Conditions:     conditions,
		DownloaderID:   target.DownloaderID,
		LibraryID:      target.LibraryID,
		NameTemplateID: target.NameTemplateID,
		SaveTo:         saveTo,
		Continue:       target.Continue,
	}
	if cur == nil {
		_, err = r.InsertRoutingRuleWithID(ctx, repo.InsertRoutingRuleWithIDParams{ID: id, CreateRoutingRuleParams: params})
	} else {
		_, err = r.UpdateRoutingRule(ctx, repo.UpdateRoutingRuleParams{
			ID: id, Name: params.Name, Enabled: params.Enabled, Conditions: params.Conditions,
			DownloaderID: params.DownloaderID, LibraryID: params.LibraryID, NameTemplateID: params.NameTemplateID,
			SaveTo: params.SaveTo, Continue: params.Continue,
		})
	}
	if err != nil {
		return model.RoutingRule{}, err
	}
	return r.GetRoutingRule(ctx, id)
}
