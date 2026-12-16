package service

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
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
	"github.com/kyleaupton/arrflix/internal/repo"
)

// UndoService reverses a batch of rule changes as one action
// (specs/patterns/audit/README.md, Undo). It works out each entity's state
// before and after the batch, refuses if anything has changed since, and
// restores the before in one transaction. The quality, routing and name
// template services restore their own entities; this service decides what to
// restore, in which order, and whether it may.
type UndoService struct {
	repo      *repo.Repository
	activity  *ActivityService
	quality   *QualityProfileService
	routing   *RoutingService
	templates *NameTemplatesService
}

func NewUndoService(r *repo.Repository, act *ActivityService, quality *QualityProfileService, routing *RoutingService, templates *NameTemplatesService) *UndoService {
	return &UndoService{repo: r, activity: act, quality: quality, routing: routing, templates: templates}
}

const undoOp = "UndoService.UndoBatch"

// undoableKinds are the kinds an undo can restore: the rules.
var undoableKinds = map[configmanifest.Kind]bool{
	configmanifest.KindQualityProfile: true,
	configmanifest.KindCustomFormat:   true,
	configmanifest.KindTierBindings:   true,
	configmanifest.KindRoutingRule:    true,
	configmanifest.KindNameTemplate:   true,
}

// undoNouns name each undoable kind in refusals.
var undoNouns = map[configmanifest.Kind]string{
	configmanifest.KindQualityProfile: "quality profile",
	configmanifest.KindCustomFormat:   "custom format",
	configmanifest.KindTierBindings:   "tier",
	configmanifest.KindRoutingRule:    "routing rule",
	configmanifest.KindNameTemplate:   "name template",
}

// UndoBatch reverses every change of batch batchID, all or none, and returns
// what it recorded. The undo is a batch of its own whose events name the one
// it reversed, so undoing it redoes the changes. It refuses with a Conflict,
// writing nothing, when the batch touched anything but rules, was written by
// the system, changed nothing, or when any entity it changed is no longer as
// the batch left it.
func (s *UndoService) UndoBatch(ctx context.Context, batchID uuid.UUID) (model.UndoResult, error) {
	var out model.UndoResult
	err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		if err := r.LockBatch(ctx, batchID); err != nil {
			return err
		}
		r.MarkUndoOf(batchID)
		events, err := r.ListActivityEventsByBatch(ctx, batchID)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return apperrors.NotFoundf("batch %s not found", batchID).Op(undoOp)
		}
		plan, err := planUndo(batchID, events)
		if err != nil {
			return err
		}
		u := &undoRun{s: s, r: r, batchID: batchID, plan: plan}
		if err := u.run(ctx); err != nil {
			return err
		}

		recorded, err := r.ListActivityEventsByBatch(ctx, r.BatchID())
		if err != nil {
			return err
		}
		out = model.UndoResult{BatchID: r.BatchID(), Undoes: batchID, Changes: make([]model.UndoChange, 0, len(recorded))}
		for _, ev := range recorded {
			c := model.UndoChange{Kind: ev.Kind, Summary: ev.Summary}
			for _, sub := range ev.Subjects {
				if sub.Role == model.ActivitySubjectPrimary {
					c.SubjectType, c.SubjectID = sub.Type, sub.ID
				}
			}
			out.Changes = append(out.Changes, c)
		}
		return nil
	})
	return out, err
}

// --- Planning ----------------------------------------------------------------

// batchChange is one recorded configuration change of the batch.
type batchChange struct {
	kind          configmanifest.Kind
	id            string
	name          string
	before, after configmanifest.Snapshot
	at            time.Time
}

// netChange is one entity's change across the whole batch: the first event's
// before and the last event's after. before is what the undo restores; after
// is what the entity must still be for the undo to go ahead. A nil before is
// an entity the batch created, a nil after one it deleted.
type netChange struct {
	kind          configmanifest.Kind
	id            string
	name          string
	before, after configmanifest.Snapshot
	// at is when the batch last changed the entity.
	at time.Time
	// gap is set when something else changed the entity between two of the
	// batch's writes to it.
	gap *timeSpan
}

type timeSpan struct{ from, until time.Time }

// netChanges folds changes into one netChange per entity, in the order each
// entity first appears. A change that doesn't start where the batch's previous
// one ended leaves a gap: a batch's writes can be separate transactions. An entity created and deleted within the batch, or
// left as it began, needs nothing and is left out.
func netChanges(changes []batchChange) []netChange {
	type key struct {
		kind configmanifest.Kind
		id   string
	}
	index := map[key]int{}
	var out []netChange
	for _, c := range changes {
		k := key{c.kind, c.id}
		i, seen := index[k]
		if !seen {
			index[k] = len(out)
			out = append(out, netChange{kind: c.kind, id: c.id, name: c.name, before: c.before, after: c.after, at: c.at})
			continue
		}
		if !sameJSON(out[i].after, c.before) {
			out[i].gap = &timeSpan{from: out[i].at, until: c.at}
		}
		out[i].after = c.after
		out[i].name = c.name
		out[i].at = c.at
	}
	kept := out[:0]
	for _, n := range out {
		if n.before == nil && n.after == nil {
			continue
		}
		if sameJSON(n.before, n.after) {
			continue
		}
		kept = append(kept, n)
	}
	return kept
}

// orderOpKind is what a recorded event did to the rule order.
type orderOpKind int

const (
	orderCreate orderOpKind = iota
	orderDelete
	orderReorder
)

// orderOp is one change to the routing rule order, as the batch recorded it.
type orderOp struct {
	kind orderOpKind
	// id and index are a created or deleted rule and its place in the list.
	id    uuid.UUID
	index int
	// before and after are a reorder's orders.
	before, after []uuid.UUID
}

// replayOrder undoes ops over current, newest first, and returns the order
// before them. Undoing a create takes the rule out; undoing a delete puts it
// back at its index, or last if the list is shorter; undoing a reorder needs
// the list to equal its after and makes it its before. ok is false when a
// reorder no longer applies.
func replayOrder(current []uuid.UUID, ops []orderOp) (order []uuid.UUID, ok bool) {
	order = slices.Clone(current)
	for i := len(ops) - 1; i >= 0; i-- {
		op := ops[i]
		switch op.kind {
		case orderCreate:
			order = slices.DeleteFunc(order, func(id uuid.UUID) bool { return id == op.id })
		case orderDelete:
			if slices.Contains(order, op.id) {
				continue
			}
			at := min(max(op.index, 0), len(order))
			order = slices.Insert(order, at, op.id)
		case orderReorder:
			if !slices.Equal(order, op.after) {
				return nil, false
			}
			order = slices.Clone(op.before)
		}
	}
	return order, true
}

// undoPlan is what a batch's events say the undo must do.
type undoPlan struct {
	changes    []netChange
	order      []orderOp
	hasReorder bool
	// end is when the batch's last event was recorded.
	end time.Time
}

// planUndo reads a batch's events, oldest first, and refuses a batch an undo
// can't reverse: one written by the system, one about anything but rules, or
// one whose events lack what undo needs.
func planUndo(batchID uuid.UUID, events []model.ActivityEvent) (undoPlan, error) {
	var plan undoPlan
	var changes []batchChange
	for _, ev := range events {
		if ev.ViaCredential == model.CredentialSystem {
			return undoPlan{}, apperrors.Conflictf("batch %s was written by the system (%s), and only a person's or an agent's changes can be undone",
				batchID, ev.Summary).Op(undoOp)
		}
		var primary model.ActivitySubject
		for _, sub := range ev.Subjects {
			if sub.Role == model.ActivitySubjectPrimary {
				primary = sub
			}
		}
		kind := configmanifest.Kind(primary.Type)
		if !undoableKinds[kind] {
			return undoPlan{}, apperrors.Conflictf("batch %s also changed a %s (%s), and only rules can be undone: quality profiles, custom formats, tier bindings, routing rules and name templates",
				batchID, strings.ReplaceAll(string(primary.Type), "_", " "), ev.Summary).Op(undoOp)
		}
		plan.end = ev.OccurredAt

		if ev.Kind == activity.KindRoutingRulesReordered {
			var data activity.RoutingRulesReorderedData
			if err := json.Unmarshal(ev.Data, &data); err != nil {
				return undoPlan{}, apperrors.Internalf("decode %s event %s: %v", ev.Kind, ev.ID, err).Op(undoOp).NotRetryable()
			}
			plan.order = append(plan.order, orderOp{kind: orderReorder, before: refIDs(data.Before), after: refIDs(data.After)})
			plan.hasReorder = true
			continue
		}

		var data activity.ConfigChangeData
		if err := json.Unmarshal(ev.Data, &data); err != nil {
			return undoPlan{}, apperrors.Internalf("decode %s event %s: %v", ev.Kind, ev.ID, err).Op(undoOp).NotRetryable()
		}
		if kind == configmanifest.KindTierBindings {
			changes = append(changes, tierChanges(data, ev.OccurredAt)...)
			continue
		}
		c := batchChange{at: ev.OccurredAt, kind: kind, id: primary.ID, name: snapshotName(data.Before, data.After), before: data.Before, after: data.After}
		changes = append(changes, c)

		if kind == configmanifest.KindRoutingRule && (c.before == nil) != (c.after == nil) {
			if data.Index == nil {
				return undoPlan{}, apperrors.Conflictf("batch %s: %s recorded no place in the rule list, so it can't be undone",
					batchID, ev.Summary).Op(undoOp)
			}
			id, err := uuid.Parse(primary.ID)
			if err != nil {
				return undoPlan{}, apperrors.Internalf("routing rule subject %q: %v", primary.ID, err).Op(undoOp).NotRetryable()
			}
			op := orderOp{kind: orderCreate, id: id, index: *data.Index}
			if c.after == nil {
				op.kind = orderDelete
			}
			plan.order = append(plan.order, op)
		}
	}
	plan.changes = netChanges(changes)
	return plan, nil
}

// tierChanges splits a change to the tier grid into one change per cell that
// differs, identified by its key. The grid's snapshot holds every cell, and a
// batch must answer only for its own.
func tierChanges(data activity.ConfigChangeData, at time.Time) []batchChange {
	keys := map[string]bool{}
	for _, snap := range []configmanifest.Snapshot{data.Before, data.After} {
		for k := range snap {
			keys[k] = true
		}
	}
	cell := func(snap configmanifest.Snapshot, key string) configmanifest.Snapshot {
		if snap[key] == nil {
			return nil
		}
		return configmanifest.Snapshot{key: snap[key]}
	}
	var out []batchChange
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if sameJSON(data.Before[k], data.After[k]) {
			continue
		}
		out = append(out, batchChange{kind: configmanifest.KindTierBindings, id: k, name: k, before: cell(data.Before, k), after: cell(data.After, k), at: at})
	}
	return out
}

func refIDs(refs []activity.RuleRef) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(refs))
	for _, r := range refs {
		out = append(out, r.ID)
	}
	return out
}

// snapshotName is the entity's name from its latest snapshot, or "".
func snapshotName(before, after configmanifest.Snapshot) string {
	for _, snap := range []configmanifest.Snapshot{after, before} {
		if name, ok := snap["name"].(string); ok {
			return name
		}
	}
	return ""
}

// sameJSON compares two snapshot values as JSON reads them back, so a fresh
// int64 equals a stored float64.
func sameJSON(a, b any) bool {
	return reflect.DeepEqual(normalizeJSON(a), normalizeJSON(b))
}

func normalizeJSON(v any) any {
	if v == nil {
		return nil
	}
	if m, ok := v.(configmanifest.Snapshot); ok && m == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return v
	}
	return out
}

// --- Running -----------------------------------------------------------------

// undoEntity is one entity the undo restores or deletes: its net change, the
// state to restore decoded from the change's before, and its current state.
type undoEntity struct {
	netChange
	uid uuid.UUID
	// cur is the entity's current snapshot, nil when it doesn't exist.
	cur configmanifest.Snapshot

	format         *model.CustomFormat
	profile        *model.QualityProfile
	profileFormats []model.ProfileFormat
	rule           *model.RoutingRule
	template       *model.NameTemplate

	curFormat   *model.CustomFormat
	curProfile  *QualityProfileDetail
	curRule     *model.RoutingRule
	curTemplate *model.NameTemplate
}

func (e *undoEntity) label() string {
	if e.name == "" {
		return undoNouns[e.kind] + " " + e.id
	}
	return fmt.Sprintf("%s %q", undoNouns[e.kind], e.name)
}

// tierCell is one cell of the tier grid the batch changed.
type tierCell struct {
	cell          model.TierBinding // Tier and Domain only
	key           string
	before, after any // profile id as a string, or nil for unbound
	cur           any
	gap           *timeSpan
}

// mismatch is an entity something other than the batch changed, after the
// batch or, when gap is set, in the middle of it.
type mismatch struct {
	subjectType model.ActivitySubjectType
	subjectID   string
	label       string
	gap         *timeSpan
}

type undoRun struct {
	s       *UndoService
	r       *repo.Repository
	batchID uuid.UUID
	plan    undoPlan

	formats, profiles, templates, rules []*undoEntity
	tierCells                           []tierCell
	// order is the rule order at the start of the undo, and target the
	// order to restore.
	order, target []uuid.UUID
	rulesByID     map[uuid.UUID]model.RoutingRule
}

func (u *undoRun) run(ctx context.Context) error {
	if err := u.decode(); err != nil {
		return err
	}
	if err := u.lockAndLoad(ctx); err != nil {
		return err
	}
	if err := u.compare(ctx); err != nil {
		return err
	}
	return u.write(ctx)
}

// decode sorts the net changes by kind and decodes the state each must be
// restored to, refusing a snapshot from another version before anything is
// written.
func (u *undoRun) decode() error {
	for _, n := range u.plan.changes {
		e := &undoEntity{netChange: n}
		if n.kind == configmanifest.KindTierBindings {
			if err := u.decodeTier(n); err != nil {
				return err
			}
			continue
		}
		id, err := uuid.Parse(n.id)
		if err != nil {
			return apperrors.Internalf("%s subject %q: %v", n.kind, n.id, err).Op(undoOp).NotRetryable()
		}
		e.uid = id
		if err := e.decodeTarget(); err != nil {
			return err
		}
		switch n.kind {
		case configmanifest.KindCustomFormat:
			u.formats = append(u.formats, e)
		case configmanifest.KindQualityProfile:
			u.profiles = append(u.profiles, e)
		case configmanifest.KindNameTemplate:
			u.templates = append(u.templates, e)
		case configmanifest.KindRoutingRule:
			u.rules = append(u.rules, e)
		}
	}
	for _, list := range [][]*undoEntity{u.formats, u.profiles, u.templates, u.rules} {
		sort.Slice(list, func(i, j int) bool { return list[i].id < list[j].id })
	}
	return nil
}

// decodeTarget decodes the state to restore from before, and checks that
// after, the state to compare, has today's fields too.
func (e *undoEntity) decodeTarget() error {
	decode := func(snap configmanifest.Snapshot, keep bool) error {
		if snap == nil {
			return nil
		}
		switch e.kind {
		case configmanifest.KindCustomFormat:
			f, err := configmanifest.RestoreCustomFormat(snap)
			if keep {
				e.format = &f
			}
			return err
		case configmanifest.KindQualityProfile:
			p, formats, err := configmanifest.RestoreQualityProfile(snap)
			if keep {
				e.profile, e.profileFormats = &p, formats
			}
			return err
		case configmanifest.KindRoutingRule:
			rule, err := configmanifest.RestoreRoutingRule(snap)
			if keep {
				e.rule = &rule
			}
			return err
		case configmanifest.KindNameTemplate:
			t, err := configmanifest.RestoreNameTemplate(snap)
			if keep {
				e.template = &t
			}
			return err
		}
		return nil
	}
	err := decode(e.before, true)
	if err == nil {
		err = decode(e.after, false)
	}
	if err != nil {
		return apperrors.Conflictf("%s was recorded by another version of Arrflix, so undoing it could lose a setting: %v",
			e.label(), err).Op(undoOp)
	}
	return nil
}

// decodeTier adds a cell of the tier grid the batch changed.
func (u *undoRun) decodeTier(n netChange) error {
	cell := tierCell{key: n.id, before: n.before[n.id], after: n.after[n.id], gap: n.gap}
	for _, v := range []any{cell.before, cell.after} {
		if v == nil {
			continue
		}
		b, err := configmanifest.RestoreTierCell(n.id, v)
		if err != nil {
			return apperrors.Conflictf("the tier grid was recorded by another version of Arrflix, so undoing it could lose a setting: %v",
				err).Op(undoOp)
		}
		cell.cell = model.TierBinding{Tier: b.Tier, Domain: b.Domain}
	}
	u.tierCells = append(u.tierCells, cell)
	sort.Slice(u.tierCells, func(i, j int) bool { return u.tierCells[i].key < u.tierCells[j].key })
	return nil
}

// lockAndLoad locks what the undo will touch, in a fixed order (custom
// formats, quality profiles, the tier grid, name templates, the rule table),
// and reads each entity's current state.
func (u *undoRun) lockAndLoad(ctx context.Context) error {
	r := u.r
	for _, e := range u.formats {
		f, err := r.GetCustomFormatForUpdate(ctx, e.uid)
		if found, err := exists(err); err != nil {
			return err
		} else if found {
			e.curFormat = &f
			e.cur = configmanifest.SnapshotCustomFormat(f)
		}
	}
	for _, e := range u.profiles {
		p, err := profileDetail(ctx, r, e.uid, true)
		if found, err := exists(err); err != nil {
			return err
		} else if found {
			e.curProfile = &p
			e.cur = configmanifest.SnapshotQualityProfile(p.QualityProfile, p.Formats)
		}
	}
	if len(u.tierCells) > 0 {
		if err := r.LockTierBindings(ctx); err != nil {
			return err
		}
		bindings, err := r.ListTierBindings(ctx)
		if err != nil {
			return err
		}
		grid := configmanifest.SnapshotTierBindings(bindings)
		for i := range u.tierCells {
			u.tierCells[i].cur = grid[u.tierCells[i].key]
		}
	}
	for _, e := range u.templates {
		t, err := r.GetNameTemplateForUpdate(ctx, e.uid)
		if found, err := exists(err); err != nil {
			return err
		} else if found {
			e.curTemplate = &t
			e.cur = configmanifest.SnapshotNameTemplate(t)
		}
	}
	if len(u.rules) > 0 || len(u.plan.order) > 0 {
		if err := r.LockRoutingRules(ctx); err != nil {
			return err
		}
		rules, err := r.ListRoutingRules(ctx)
		if err != nil {
			return err
		}
		u.rulesByID = make(map[uuid.UUID]model.RoutingRule, len(rules))
		for _, rule := range rules {
			u.order = append(u.order, rule.ID)
			u.rulesByID[rule.ID] = rule
		}
		for _, e := range u.rules {
			if rule, ok := u.rulesByID[e.uid]; ok {
				e.curRule = &rule
				e.cur = configmanifest.SnapshotRoutingRule(rule)
			}
		}
	}
	return nil
}

// exists reads a lookup's error: NotFound means the entity doesn't exist, and
// any other error is returned.
func exists(err error) (bool, error) {
	if apperrors.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// compare refuses the undo when any entity is no longer as the batch left it,
// when something else changed one in the middle of the batch, or when the batch changed nothing.
func (u *undoRun) compare(ctx context.Context) error {
	var ms []mismatch
	for _, list := range [][]*undoEntity{u.formats, u.profiles, u.templates, u.rules} {
		for _, e := range list {
			matches := (e.after == nil && e.cur == nil) || (e.after != nil && e.cur != nil && sameJSON(e.cur, e.after))
			if !matches || e.gap != nil {
				ms = append(ms, mismatch{subjectType: model.ActivitySubjectType(e.kind), subjectID: e.id, label: e.label(), gap: e.gap})
			}
		}
	}
	for _, c := range u.tierCells {
		if !sameJSON(c.cur, c.after) || c.gap != nil {
			ms = append(ms, mismatch{subjectType: activity.SubjectTierBindings, subjectID: "all", label: "tier " + c.key, gap: c.gap})
		}
	}
	u.target = u.order
	if len(u.plan.order) > 0 {
		target, ok := replayOrder(u.order, u.plan.order)
		if !ok {
			ms = append(ms, mismatch{subjectType: activity.SubjectRoutingRule, subjectID: "all", label: "the routing rule order"})
		} else {
			u.target = target
		}
	}
	if len(ms) > 0 {
		return u.refuseOverwrite(ctx, ms)
	}
	if len(u.formats)+len(u.profiles)+len(u.templates)+len(u.rules)+len(u.tierCells) == 0 && slices.Equal(u.target, u.order) {
		return apperrors.Conflictf("batch %s left everything as it found it: there is nothing to undo", u.batchID).Op(undoOp)
	}
	return nil
}

// refuseOverwrite is the Conflict for entities something else changed: each
// named with the latest such change, up to three. If the
// batch was already undone, it says so instead.
func (u *undoRun) refuseOverwrite(ctx context.Context, ms []mismatch) error {
	if undo, found, err := u.r.GetLatestUndoOfBatch(ctx, u.batchID); err != nil {
		return err
	} else if found {
		return apperrors.Conflictf("batch %s was already undone by %s at %s, in batch %s; undo that batch to redo it",
			u.batchID, eventActor(undo), undo.OccurredAt.UTC().Format(time.RFC3339), batchOf(undo)).Op(undoOp)
	}
	var parts []string
	for _, m := range ms[:min(len(ms), 3)] {
		ev, found, err := u.latestChange(ctx, m)
		if err != nil {
			return err
		}
		when := "has changed since"
		if m.gap != nil {
			when = "was also changed in the middle of the batch"
		}
		if !found {
			parts = append(parts, m.label+" "+when)
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %s: %s by %s at %s",
			m.label, when, ev.Summary, eventActor(ev), ev.OccurredAt.UTC().Format(time.RFC3339)))
	}
	if extra := len(ms) - 3; extra > 0 {
		parts = append(parts, fmt.Sprintf("and %d more", extra))
	}
	return apperrors.Conflictf("can't undo batch %s without overwriting other changes: %s",
		u.batchID, strings.Join(parts, "; ")).Op(undoOp)
}

// latestChange is the newest event about m's entity from outside the batch,
// recorded after it or in m's gap.
func (u *undoRun) latestChange(ctx context.Context, m mismatch) (model.ActivityEvent, bool, error) {
	params := repo.ListActivityEventsParams{OccurredFrom: &u.plan.end, Limit: 50}
	if m.gap != nil {
		params.OccurredFrom, params.OccurredBefore = &m.gap.from, &m.gap.until
	}
	orderKinds := m.subjectType == activity.SubjectRoutingRule && m.subjectID == "all"
	if orderKinds {
		prefix := "routing_rule"
		params.KindPrefix = &prefix
	} else {
		st, sid := m.subjectType, m.subjectID
		params.SubjectType, params.SubjectID = &st, &sid
	}
	events, err := u.r.ListActivityEvents(ctx, params)
	if err != nil {
		return model.ActivityEvent{}, false, err
	}
	for _, ev := range events {
		if ev.BatchID != nil && *ev.BatchID == u.batchID {
			continue
		}
		if orderKinds {
			if ev.Kind == activity.KindRoutingRulesReordered || ev.Kind == "routing_rule.created" || ev.Kind == "routing_rule.deleted" {
				return ev, true, nil
			}
			continue
		}
		if slices.Contains(ev.Subjects, activity.Primary(m.subjectType, m.subjectID)) {
			return ev, true, nil
		}
	}
	return model.ActivityEvent{}, false, nil
}

// eventActor is who recorded ev, for a refusal.
func eventActor(ev model.ActivityEvent) string {
	who := "an anonymous caller"
	switch {
	case ev.ViaCredential == model.CredentialSystem:
		who = "the system"
	case ev.ActorLabel != nil:
		who = *ev.ActorLabel
	}
	if ev.ViaCredential == model.CredentialToken && ev.ViaCredentialLabel != nil {
		who += fmt.Sprintf(" via token %q", *ev.ViaCredentialLabel)
	}
	return who
}

func batchOf(ev model.ActivityEvent) string {
	if ev.BatchID == nil {
		return "(none)"
	}
	return ev.BatchID.String()
}

// write restores every entity, in an order that satisfies references: custom
// formats, quality profiles, tier cells, name templates, routing rules, the
// rule order; then, once nothing outside the batch is found using them, it
// deletes what the batch created.
func (u *undoRun) write(ctx context.Context) error {
	s, r := u.s, u.r
	for _, e := range u.formats {
		if e.format != nil {
			if err := s.quality.restoreCustomFormat(ctx, r, e.uid, e.curFormat, *e.format); err != nil {
				return err
			}
		}
	}
	for _, e := range u.profiles {
		if e.profile != nil {
			if err := s.quality.restoreProfile(ctx, r, e.uid, e.curProfile, *e.profile, e.profileFormats); err != nil {
				return err
			}
		}
	}
	if len(u.tierCells) > 0 {
		cells := make(map[model.TierBinding]*uuid.UUID, len(u.tierCells))
		for _, c := range u.tierCells {
			var profile *uuid.UUID
			if c.before != nil {
				b, err := configmanifest.RestoreTierCell(c.key, c.before)
				if err != nil {
					return apperrors.Internalf("tier cell %s: %v", c.key, err).Op(undoOp).NotRetryable()
				}
				profile = &b.ProfileID
			}
			cells[c.cell] = profile
		}
		if err := s.quality.restoreTierCells(ctx, r, cells); err != nil {
			return err
		}
	}
	for _, e := range u.templates {
		if e.curTemplate != nil {
			if err := s.templates.parkForUndo(ctx, r, *e.curTemplate); err != nil {
				return err
			}
		}
	}
	for _, e := range u.templates {
		if e.template != nil {
			if err := s.templates.restoreTemplate(ctx, r, e.uid, e.curTemplate, *e.template); err != nil {
				return err
			}
		}
	}
	restored := map[uuid.UUID]model.RoutingRule{}
	for _, e := range u.rules {
		if e.rule != nil {
			rule, err := s.routing.restoreRule(ctx, r, e.uid, e.curRule, *e.rule)
			if err != nil {
				return err
			}
			restored[e.uid] = rule
		}
	}
	var deleting []uuid.UUID
	for _, id := range u.order {
		if slices.ContainsFunc(u.rules, func(e *undoEntity) bool { return e.uid == id && e.rule == nil }) {
			deleting = append(deleting, id)
		}
	}
	if err := u.writeOrder(ctx, deleting); err != nil {
		return err
	}
	if err := u.checkReferences(ctx); err != nil {
		return err
	}

	for _, id := range deleting {
		if err := r.DeleteRoutingRule(ctx, id); err != nil {
			return err
		}
	}
	for _, e := range u.templates {
		if e.template == nil {
			if err := s.templates.deleteForUndo(ctx, r, *e.curTemplate); err != nil {
				return err
			}
		}
	}
	for _, e := range u.profiles {
		if e.profile == nil {
			if err := s.quality.deleteProfileForUndo(ctx, r, *e.curProfile); err != nil {
				return err
			}
		}
	}
	for _, e := range u.formats {
		if e.format == nil {
			if err := s.quality.deleteCustomFormatForUndo(ctx, r, *e.curFormat); err != nil {
				return err
			}
		}
	}
	return u.recordRules(ctx, restored, deleting)
}

// writeOrder puts the rules in the target order, with the rules about to be
// deleted after them.
func (u *undoRun) writeOrder(ctx context.Context, deleting []uuid.UUID) error {
	if u.rulesByID == nil {
		return nil
	}
	want := append(slices.Clone(u.target), deleting...)
	rules, err := u.r.ListRoutingRules(ctx)
	if err != nil {
		return err
	}
	have := make([]uuid.UUID, 0, len(rules))
	for _, rule := range rules {
		have = append(have, rule.ID)
	}
	sortedHave, sortedWant := slices.Clone(have), slices.Clone(want)
	slices.SortFunc(sortedHave, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	slices.SortFunc(sortedWant, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	if !slices.Equal(sortedHave, sortedWant) {
		return apperrors.Internalf("rule order to restore lists %d rules, the table has %d", len(want), len(have)).Op(undoOp).NotRetryable()
	}
	if slices.Equal(have, want) {
		return nil
	}
	return u.r.UpdateRoutingRulePositions(ctx, want)
}

// checkReferences refuses the undo when something outside the batch now uses
// an entity the batch created: deleting it would cascade into that entity
// unrecorded.
func (u *undoRun) checkReferences(ctx context.Context) error {
	r := u.r
	deletingProfile := map[uuid.UUID]bool{}
	for _, e := range u.profiles {
		if e.profile == nil {
			deletingProfile[e.uid] = true
		}
	}
	deletingRule := map[uuid.UUID]bool{}
	for _, e := range u.rules {
		if e.rule == nil {
			deletingRule[e.uid] = true
		}
	}

	var uses []string
	for _, e := range u.formats {
		if e.format != nil {
			continue
		}
		scoring, err := r.ListQualityProfilesScoringFormatForUpdate(ctx, e.uid)
		if err != nil {
			return err
		}
		for _, p := range scoring {
			if !deletingProfile[p.ID] {
				uses = append(uses, fmt.Sprintf("quality profile %q scores %s", p.Name, e.label()))
			}
		}
	}
	for _, e := range u.profiles {
		if e.profile != nil {
			continue
		}
		bindings, err := r.ListTierBindingsByProfile(ctx, e.uid)
		if err != nil {
			return err
		}
		for _, b := range bindings {
			uses = append(uses, fmt.Sprintf("tier %s/%s is bound to %s", b.Tier, b.Domain, e.label()))
		}
		used, err := r.QualityProfileUsedByTracking(ctx, e.uid)
		if err != nil {
			return err
		}
		if used {
			uses = append(uses, fmt.Sprintf("a tracked title uses %s", e.label()))
		}
	}
	for _, e := range u.templates {
		if e.template != nil {
			continue
		}
		rules, err := r.ListRoutingRulesReferencingForUpdate(ctx, repo.RoutingRuleRefs{NameTemplateID: &e.uid})
		if err != nil {
			return err
		}
		for _, rule := range rules {
			if !deletingRule[rule.ID] {
				uses = append(uses, fmt.Sprintf("routing rule %q uses %s", rule.Name, e.label()))
			}
		}
	}
	if len(uses) == 0 {
		return nil
	}
	shown := uses[:min(len(uses), 3)]
	if extra := len(uses) - 3; extra > 0 {
		shown = append(shown, fmt.Sprintf("and %d more", extra))
	}
	return apperrors.Conflictf("can't undo batch %s: it created what other configuration now uses, and deleting it would change that too: %s",
		u.batchID, strings.Join(shown, "; ")).Op(undoOp)
}

// recordRules records the routing rule changes as one coherent history, so
// undoing this undo replays it: updates, then deletes, each at its place in
// the list at that moment, then recreations, then the reorder. Without a
// reorder in the batch, each recreated rule is recorded at its final place;
// with one, recreated rules are recorded last in the list and the reorder
// puts them in place.
func (u *undoRun) recordRules(ctx context.Context, restored map[uuid.UUID]model.RoutingRule, deleting []uuid.UUID) error {
	s, r := u.s, u.r
	for _, e := range u.rules {
		if e.curRule != nil && e.rule != nil {
			after := restored[e.uid]
			if err := recordRoutingRuleChange(ctx, s.activity, r, e.uid, e.curRule, &after, nil, nil); err != nil {
				return err
			}
		}
	}
	list := slices.Clone(u.order)
	for _, id := range deleting {
		index := slices.Index(list, id)
		before := u.rulesByID[id]
		if err := recordRoutingRuleChange(ctx, s.activity, r, id, &before, nil, nil, &index); err != nil {
			return err
		}
		list = slices.Delete(list, index, index+1)
	}

	var created []uuid.UUID
	for _, e := range u.rules {
		if e.curRule == nil && e.rule != nil {
			created = append(created, e.uid)
		}
	}
	sort.Slice(created, func(i, j int) bool {
		return slices.Index(u.target, created[i]) < slices.Index(u.target, created[j])
	})
	for _, id := range created {
		index := len(list)
		if !u.plan.hasReorder {
			index = slices.Index(u.target, id)
		}
		list = slices.Insert(list, index, id)
		after := restored[id]
		if err := recordRoutingRuleChange(ctx, s.activity, r, id, nil, &after, nil, &index); err != nil {
			return err
		}
	}

	if !u.plan.hasReorder || slices.Equal(list, u.target) {
		return nil
	}
	rules, err := r.ListRoutingRules(ctx)
	if err != nil {
		return err
	}
	names := make(map[uuid.UUID]string, len(rules))
	for _, rule := range rules {
		names[rule.ID] = rule.Name
	}
	refs := func(ids []uuid.UUID) []activity.RuleRef {
		out := make([]activity.RuleRef, 0, len(ids))
		for _, id := range ids {
			out = append(out, activity.RuleRef{ID: id, Name: names[id]})
		}
		return out
	}
	return s.activity.Record(ctx, r, activity.RoutingRulesReordered{Before: refs(list), After: refs(u.target)})
}

// notRestorable turns a save's validation error into a Conflict about the
// entity being restored: the undo request has no such fields.
func notRestorable(err error, noun, name string) error {
	if !apperrors.IsValidation(err) {
		return err
	}
	var parts []string
	for _, f := range apperrors.FieldsOf(err) {
		parts = append(parts, strings.TrimPrefix(f.Location, "body.")+": "+f.Message)
	}
	if len(parts) == 0 {
		parts = append(parts, err.Error())
	}
	return apperrors.Conflictf("%s %q can't be restored as it was: %s", noun, name, strings.Join(parts, "; ")).Op(undoOp)
}
