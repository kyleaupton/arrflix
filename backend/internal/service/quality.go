package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/activity"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
	"github.com/kyleaupton/arrflix/internal/qualityprofile"
	"github.com/kyleaupton/arrflix/internal/repo"
	"github.com/kyleaupton/arrflix/internal/rules"
)

// QualityProfileService orchestrates the quality-profile domain: profile and
// custom-format CRUD with write-time tree validation against the field
// registry, tier bindings, preset seeding, and the test-against-a-title engine
// exercise. It also assembles a persisted profile into the in-memory
// qualityprofile.Profile the engine consumes. Decoding the stored condition
// trees is a service concern (model cannot name *rules.Condition), exactly like
// RoutingService.
//
// Every write to a profile, a custom format or the tier grid is recorded as a
// configuration change in the same transaction.
type QualityProfileService struct {
	repo     *repo.Repository
	activity *ActivityService
	reg      *rules.Registry
}

func NewQualityProfileService(r *repo.Repository, act *ActivityService) *QualityProfileService {
	return &QualityProfileService{repo: r, activity: act, reg: rules.NewRegistry()}
}

// gateJSON is the persisted shape of one gate: a name plus the canonical
// rules.Condition tree, carried raw until the registry decodes it.
type gateJSON struct {
	Name string          `json:"name"`
	Tree json.RawMessage `json:"tree"`
}

// Resolve assembles a persisted profile into the in-memory engine profile:
// decoding gate and custom-format trees, joining assigned formats with their
// weights, and merging global size defaults with the profile's overrides.
func (s *QualityProfileService) Resolve(ctx context.Context, id uuid.UUID) (qualityprofile.Profile, error) {
	const op = "QualityProfileService.Resolve"

	detail, err := s.GetProfile(ctx, id)
	if err != nil {
		return qualityprofile.Profile{}, err
	}
	return s.assemble(ctx, detail.QualityProfile, detail.Formats, op)
}

func (s *QualityProfileService) assemble(ctx context.Context, profile model.QualityProfile, assignments []model.ProfileFormat, op string) (qualityprofile.Profile, error) {
	gates, err := s.decodeGates(profile.ID, profile.Gates, op)
	if err != nil {
		return qualityprofile.Profile{}, err
	}

	formats, err := s.resolveFormats(ctx, assignments, op)
	if err != nil {
		return qualityprofile.Profile{}, err
	}

	sizes, err := s.mergeSizes(ctx, profile, op)
	if err != nil {
		return qualityprofile.Profile{}, err
	}

	return qualityprofile.Profile{
		ID:         profile.ID,
		Name:       profile.Name,
		Domain:     parsing.Domain(profile.Domain),
		Bins:       profile.Bins,
		Cutoff:     profile.Cutoff,
		Sizes:      sizes,
		MinSeeders: profile.MinSeeders,
		Indexers:   profile.Indexers,
		Gates:      gates,
		Formats:    formats,
	}, nil
}

// ResolveByTier resolves the profile bound to a (tier, domain) pair. A missing
// binding is a NotFound — the requester picked a tier with no profile wired for
// that media type.
func (s *QualityProfileService) ResolveByTier(ctx context.Context, tier qualityprofile.Tier, domain parsing.Domain) (qualityprofile.Profile, error) {
	const op = "QualityProfileService.ResolveByTier"

	rows, err := s.repo.ListTierBindings(ctx)
	if err != nil {
		return qualityprofile.Profile{}, err
	}
	bindings := make([]qualityprofile.TierBinding, 0, len(rows))
	for _, b := range rows {
		bindings = append(bindings, qualityprofile.TierBinding{
			Tier:      qualityprofile.Tier(b.Tier),
			Domain:    parsing.Domain(b.Domain),
			ProfileID: b.ProfileID,
		})
	}

	id, ok := qualityprofile.ResolveTier(tier, domain, bindings)
	if !ok {
		return qualityprofile.Profile{}, apperrors.NotFoundf("no quality profile bound to tier %s/%s", tier, domain).Op(op)
	}
	return s.Resolve(ctx, id)
}

// decodeGates turns the persisted [{name, tree}] array into engine gates,
// decoding each tree to a *rules.Condition. Undecodable stored JSON is corrupt
// data — non-retryable Internal, like RoutingService.Dispatch.
func (s *QualityProfileService) decodeGates(profileID uuid.UUID, raw json.RawMessage, op string) ([]qualityprofile.Gate, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var dtos []gateJSON
	if err := json.Unmarshal(raw, &dtos); err != nil {
		return nil, apperrors.Internalf("quality profile %s has undecodable gates: %v", profileID, err).Op(op).NotRetryable()
	}
	gates := make([]qualityprofile.Gate, 0, len(dtos))
	for _, d := range dtos {
		var cond rules.Condition
		if err := json.Unmarshal(d.Tree, &cond); err != nil {
			return nil, apperrors.Internalf("quality profile %s gate %q has an undecodable tree: %v", profileID, d.Name, err).Op(op).NotRetryable()
		}
		gates = append(gates, qualityprofile.Gate{Name: d.Name, Tree: &cond})
	}
	return gates, nil
}

// resolveFormats joins a profile's assigned custom formats with their weights,
// decoding each format's condition tree to a scorer.
func (s *QualityProfileService) resolveFormats(ctx context.Context, assignments []model.ProfileFormat, op string) ([]qualityprofile.ScoredFormat, error) {
	formats := make([]qualityprofile.ScoredFormat, 0, len(assignments))
	for _, a := range assignments {
		cf, err := s.repo.GetCustomFormat(ctx, a.CustomFormatID)
		if err != nil {
			return nil, err
		}
		var cond rules.Condition
		if err := json.Unmarshal(cf.Conditions, &cond); err != nil {
			return nil, apperrors.Internalf("custom format %s has an undecodable tree: %v", cf.ID, err).Op(op).NotRetryable()
		}
		formats = append(formats, qualityprofile.ScoredFormat{ID: cf.ID, Name: cf.Name, Tree: &cond, Weight: a.Weight})
	}
	return formats, nil
}

// mergeSizes builds the per-bin size bands: the global per-domain defaults with
// the profile's overrides layered on top (an override replaces the band for its
// bin). nil when no bin has a band.
func (s *QualityProfileService) mergeSizes(ctx context.Context, profile model.QualityProfile, op string) (map[parsing.BinKey]qualityprofile.SizeBand, error) {
	defaults, err := s.repo.ListSizeDefaultsByDomain(ctx, profile.Domain)
	if err != nil {
		return nil, err
	}
	if len(defaults) == 0 && len(profile.SizeOverrides) == 0 {
		return nil, nil
	}
	sizes := make(map[parsing.BinKey]qualityprofile.SizeBand, len(defaults)+len(profile.SizeOverrides))
	for _, d := range defaults {
		sizes[d.Bin] = qualityprofile.SizeBand{
			MinBytesPerMin:       d.Min,
			PreferredBytesPerMin: d.Preferred,
			MaxBytesPerMin:       d.Max,
		}
	}
	for _, o := range profile.SizeOverrides {
		sizes[o.Bin] = qualityprofile.SizeBand{
			MinBytesPerMin:       o.Min,
			PreferredBytesPerMin: o.Preferred,
			MaxBytesPerMin:       o.Max,
		}
	}
	return sizes, nil
}

// --- Mutating CRUD -----------------------------------------------------------

// QualityProfileInput is the writeable shape for profile create/update. Gates
// rides as the canonical [{name, tree}] JSON; each tree is decoded, type-checked
// against the registry, and re-encoded canonically before storage. Formats are
// the custom-format assignments persisted via SetProfileFormats.
type QualityProfileInput struct {
	Name          string
	Domain        string
	Bins          []parsing.BinKey
	Cutoff        parsing.BinKey
	MinSeeders    int
	Indexers      []uuid.UUID
	Gates         json.RawMessage
	SizeOverrides []model.QualityBinSize
	Formats       []model.ProfileFormat
}

// CustomFormatInput is the writeable shape for custom-format create/update.
// Conditions is the canonical rules.Condition tree, validated and re-encoded on
// write exactly like a routing rule's conditions.
type CustomFormatInput struct {
	Name       string
	Domain     string
	Conditions json.RawMessage
}

// QualityProfileDetail is a profile plus its custom-format assignments — the
// composite the admin API returns so the editor sees the scored formats with
// the profile in one fetch.
type QualityProfileDetail struct {
	model.QualityProfile
	Formats []model.ProfileFormat `json:"formats"`
}

func (s *QualityProfileService) ListProfiles(ctx context.Context) ([]model.QualityProfile, error) {
	return s.repo.ListQualityProfiles(ctx)
}

func (s *QualityProfileService) GetProfile(ctx context.Context, id uuid.UUID) (QualityProfileDetail, error) {
	return profileDetail(ctx, s.repo, id, false)
}

// profileDetail reads a profile with its format scores through r. lock locks
// the profile row until r's transaction ends.
func profileDetail(ctx context.Context, r *repo.Repository, id uuid.UUID, lock bool) (QualityProfileDetail, error) {
	get := r.GetQualityProfile
	if lock {
		get = r.GetQualityProfileForUpdate
	}
	profile, err := get(ctx, id)
	if err != nil {
		return QualityProfileDetail{}, err
	}
	formats, err := r.ListProfileFormats(ctx, id)
	if err != nil {
		return QualityProfileDetail{}, err
	}
	return QualityProfileDetail{QualityProfile: profile, Formats: formats}, nil
}

func (s *QualityProfileService) CreateProfile(ctx context.Context, in QualityProfileInput) (QualityProfileDetail, error) {
	const op = "QualityProfileService.CreateProfile"
	gates, err := s.validateProfileInput(ctx, s.repo, in, op)
	if err != nil {
		return QualityProfileDetail{}, err
	}
	var out QualityProfileDetail
	err = s.repo.InTx(ctx, func(r *repo.Repository) error {
		profile, err := r.CreateQualityProfile(ctx, repo.CreateQualityProfileParams{
			Name:          in.Name,
			Domain:        in.Domain,
			Bins:          in.Bins,
			Cutoff:        in.Cutoff,
			MinSeeders:    in.MinSeeders,
			Indexers:      in.Indexers,
			Gates:         gates,
			SizeOverrides: in.SizeOverrides,
		})
		if err != nil {
			return err
		}
		if err := r.SetProfileFormats(ctx, profile.ID, in.Formats); err != nil {
			return err
		}
		if out, err = profileDetail(ctx, r, profile.ID, false); err != nil {
			return err
		}
		return s.recordProfileChange(ctx, r, profile.ID, nil, &out, nil)
	})
	return out, err
}

func (s *QualityProfileService) UpdateProfile(ctx context.Context, id uuid.UUID, in QualityProfileInput) (QualityProfileDetail, error) {
	const op = "QualityProfileService.UpdateProfile"
	gates, err := s.validateProfileInput(ctx, s.repo, in, op)
	if err != nil {
		return QualityProfileDetail{}, err
	}
	var out QualityProfileDetail
	err = s.repo.InTx(ctx, func(r *repo.Repository) error {
		before, err := profileDetail(ctx, r, id, true)
		if err != nil {
			return err
		}
		if _, err := r.UpdateQualityProfile(ctx, repo.UpdateQualityProfileParams{
			ID:            id,
			Name:          in.Name,
			Domain:        in.Domain,
			Bins:          in.Bins,
			Cutoff:        in.Cutoff,
			MinSeeders:    in.MinSeeders,
			Indexers:      in.Indexers,
			Gates:         gates,
			SizeOverrides: in.SizeOverrides,
		}); err != nil {
			return err
		}
		// SetProfileFormats replaces the whole assignment set, so an update with
		// a trimmed Formats list drops the removed assignments.
		if err := r.SetProfileFormats(ctx, id, in.Formats); err != nil {
			return err
		}
		if out, err = profileDetail(ctx, r, id, false); err != nil {
			return err
		}
		return s.recordProfileChange(ctx, r, id, &before, &out, nil)
	})
	return out, err
}

// DeleteProfile removes the profile and its format scores. A profile bound to
// a tier is refused with a Conflict, so the binding never cascades away; a
// profile a tracking uses fails on its foreign key, also as a Conflict.
// Deleting one that doesn't exist succeeds and records nothing.
func (s *QualityProfileService) DeleteProfile(ctx context.Context, id uuid.UUID) error {
	const op = "QualityProfileService.DeleteProfile"
	return s.repo.InTx(ctx, func(r *repo.Repository) error {
		// The row lock comes before the binding check: binding a tier to this
		// profile takes a key-share lock on the row, so a concurrent bind
		// either commits first and is seen here, or waits and then fails on
		// its foreign key.
		before, err := profileDetail(ctx, r, id, true)
		if apperrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		bindings, err := r.ListTierBindingsByProfile(ctx, id)
		if err != nil {
			return err
		}
		if len(bindings) > 0 {
			b := bindings[0]
			return apperrors.Conflictf("quality profile %q is bound to tier %s/%s: bind another profile to %s/%s first",
				before.Name, b.Tier, b.Domain, b.Tier, b.Domain).Op(op)
		}
		if err := r.DeleteQualityProfile(ctx, id); err != nil {
			return err
		}
		return s.recordProfileChange(ctx, r, id, &before, nil, nil)
	})
}

func (s *QualityProfileService) ListCustomFormats(ctx context.Context) ([]model.CustomFormat, error) {
	return s.repo.ListCustomFormats(ctx)
}

func (s *QualityProfileService) GetCustomFormat(ctx context.Context, id uuid.UUID) (model.CustomFormat, error) {
	return s.repo.GetCustomFormat(ctx, id)
}

func (s *QualityProfileService) CreateCustomFormat(ctx context.Context, in CustomFormatInput) (model.CustomFormat, error) {
	const op = "QualityProfileService.CreateCustomFormat"
	conditions, err := s.validateCustomFormatInput(in, op)
	if err != nil {
		return model.CustomFormat{}, err
	}
	var out model.CustomFormat
	err = s.repo.InTx(ctx, func(r *repo.Repository) error {
		created, err := r.CreateCustomFormat(ctx, repo.CreateCustomFormatParams{
			Name:       in.Name,
			Domain:     in.Domain,
			Conditions: conditions,
		})
		if err != nil {
			return err
		}
		if out, err = r.GetCustomFormat(ctx, created.ID); err != nil {
			return err
		}
		return s.recordCustomFormatChange(ctx, r, out.ID, nil, &out)
	})
	return out, err
}

func (s *QualityProfileService) UpdateCustomFormat(ctx context.Context, id uuid.UUID, in CustomFormatInput) (model.CustomFormat, error) {
	const op = "QualityProfileService.UpdateCustomFormat"
	conditions, err := s.validateCustomFormatInput(in, op)
	if err != nil {
		return model.CustomFormat{}, err
	}
	var out model.CustomFormat
	err = s.repo.InTx(ctx, func(r *repo.Repository) error {
		before, err := r.GetCustomFormatForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if _, err := r.UpdateCustomFormat(ctx, repo.UpdateCustomFormatParams{
			ID:         id,
			Name:       in.Name,
			Domain:     in.Domain,
			Conditions: conditions,
		}); err != nil {
			return err
		}
		if out, err = r.GetCustomFormat(ctx, id); err != nil {
			return err
		}
		return s.recordCustomFormatChange(ctx, r, id, &before, &out)
	})
	return out, err
}

// DeleteCustomFormat removes the custom format. Its scores on profiles go with
// it by foreign-key cascade, and each profile that scored it records an update
// caused by this delete. Deleting one that doesn't exist succeeds and records
// nothing.
func (s *QualityProfileService) DeleteCustomFormat(ctx context.Context, id uuid.UUID) error {
	return s.repo.InTx(ctx, func(r *repo.Repository) error {
		before, err := r.GetCustomFormatForUpdate(ctx, id)
		if apperrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		scoring, err := r.ListQualityProfilesScoringFormatForUpdate(ctx, id)
		if err != nil {
			return err
		}
		dependents := make([]QualityProfileDetail, 0, len(scoring))
		for _, p := range scoring {
			formats, err := r.ListProfileFormats(ctx, p.ID)
			if err != nil {
				return err
			}
			dependents = append(dependents, QualityProfileDetail{QualityProfile: p, Formats: formats})
		}

		if err := r.DeleteCustomFormat(ctx, id); err != nil {
			return err
		}

		// The after snapshots are re-read, so the events record what the
		// cascade actually did.
		cause := &activity.ConfigCause{Kind: activity.SubjectCustomFormat, ID: id.String()}
		for i := range dependents {
			after, err := profileDetail(ctx, r, dependents[i].ID, false)
			if err != nil {
				return err
			}
			if err := s.recordProfileChange(ctx, r, after.ID, &dependents[i], &after, cause); err != nil {
				return err
			}
		}
		return s.recordCustomFormatChange(ctx, r, id, &before, nil)
	})
}

func (s *QualityProfileService) ListTierBindings(ctx context.Context) ([]model.TierBinding, error) {
	return s.repo.ListTierBindings(ctx)
}

// BindTier binds a (tier, domain) selection to a concrete profile of that
// domain, replacing any existing binding for that pair. The grid is one
// entity: the change is recorded as tier_bindings/all, with the newly bound
// profile and the one it replaced as related subjects.
func (s *QualityProfileService) BindTier(ctx context.Context, tier, domain string, profileID uuid.UUID) (model.TierBinding, error) {
	var out model.TierBinding
	err := s.repo.InTx(ctx, func(r *repo.Repository) error {
		// A profile that doesn't exist is left to fail the foreign key.
		profile, err := r.GetQualityProfile(ctx, profileID)
		if err != nil && !apperrors.IsNotFound(err) {
			return err
		}
		if err == nil && profile.Domain != domain {
			return apperrors.Validation("invalid tier binding", apperrors.Field("body.profileId",
				fmt.Sprintf("%q is a %s profile, not a %s one", profile.Name, profile.Domain, domain))).Op("QualityProfileService.BindTier")
		}
		if err := r.LockTierBindings(ctx); err != nil {
			return err
		}
		before, err := r.ListTierBindings(ctx)
		if err != nil {
			return err
		}
		if out, err = r.UpsertTierBinding(ctx, tier, domain, profileID); err != nil {
			return err
		}
		after, err := r.ListTierBindings(ctx)
		if err != nil {
			return err
		}
		related := []uuid.UUID{profileID}
		for _, b := range before {
			if b.Tier == tier && b.Domain == domain && b.ProfileID != profileID {
				related = append(related, b.ProfileID)
			}
		}
		return s.recordTierBindingsChange(ctx, r, before, after, related)
	})
	return out, err
}

// --- Change recording --------------------------------------------------------

// recordProfileChange records a profile's change; a nil before is a create and
// a nil after a delete. Every custom format the profile scores before or after
// is a related subject.
func (s *QualityProfileService) recordProfileChange(ctx context.Context, r *repo.Repository, id uuid.UUID, before, after *QualityProfileDetail, cause *activity.ConfigCause) error {
	c := configChange{kind: configmanifest.KindQualityProfile, id: id.String(), cause: cause}
	formats := map[uuid.UUID]bool{}
	if before != nil {
		c.before, c.name = configmanifest.SnapshotQualityProfile(before.QualityProfile, before.Formats), before.Name
		for _, f := range before.Formats {
			formats[f.CustomFormatID] = true
		}
	}
	if after != nil {
		c.after, c.name = configmanifest.SnapshotQualityProfile(after.QualityProfile, after.Formats), after.Name
		for _, f := range after.Formats {
			formats[f.CustomFormatID] = true
		}
	}
	c.related = relatedSubjects(activity.SubjectCustomFormat, formats)
	return s.activity.recordConfigChange(ctx, r, c)
}

// recordCustomFormatChange records a custom format's change; a nil before is a
// create and a nil after a delete.
func (s *QualityProfileService) recordCustomFormatChange(ctx context.Context, r *repo.Repository, id uuid.UUID, before, after *model.CustomFormat) error {
	c := configChange{kind: configmanifest.KindCustomFormat, id: id.String()}
	if before != nil {
		c.before, c.name = configmanifest.SnapshotCustomFormat(*before), before.Name
	}
	if after != nil {
		c.after, c.name = configmanifest.SnapshotCustomFormat(*after), after.Name
	}
	return s.activity.recordConfigChange(ctx, r, c)
}

// recordTierBindingsChange records a change to the tier grid, with profiles as
// its related subjects.
func (s *QualityProfileService) recordTierBindingsChange(ctx context.Context, r *repo.Repository, before, after []model.TierBinding, profiles []uuid.UUID) error {
	set := make(map[uuid.UUID]bool, len(profiles))
	for _, id := range profiles {
		set[id] = true
	}
	return s.activity.recordConfigChange(ctx, r, configChange{
		kind:    configmanifest.KindTierBindings,
		id:      "all",
		before:  configmanifest.SnapshotTierBindings(before),
		after:   configmanifest.SnapshotTierBindings(after),
		related: relatedSubjects(activity.SubjectQualityProfile, set),
	})
}

// relatedSubjects is ids as related subjects of type t, in a stable order.
func relatedSubjects(t model.ActivitySubjectType, ids map[uuid.UUID]bool) []model.ActivitySubject {
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id.String())
	}
	sort.Strings(sorted)
	out := make([]model.ActivitySubject, 0, len(sorted))
	for _, id := range sorted {
		out = append(out, activity.Related(t, id))
	}
	return out
}

func (s *QualityProfileService) ListSizeDefaults(ctx context.Context, domain string) ([]model.QualitySizeDefault, error) {
	return s.repo.ListSizeDefaultsByDomain(ctx, domain)
}

// --- Write-time validation ---------------------------------------------------

// validateProfileInput runs every authoring-time check and returns the canonical
// gates bytes to store. All field problems are collected so the editor can flag
// everything at once. Custom formats are looked up through r.
func (s *QualityProfileService) validateProfileInput(ctx context.Context, r *repo.Repository, in QualityProfileInput, op string) (json.RawMessage, error) {
	var fields []apperrors.FieldError
	if in.Name == "" {
		fields = append(fields, apperrors.Field("body.name", "required"))
	}
	if in.Domain != "movie" && in.Domain != "series" {
		fields = append(fields, apperrors.Field("body.domain", "must be 'movie' or 'series'"))
	}

	// Bins non-empty; the cutoff must be one of the bins (the engine ranks the
	// cutoff against Bins, so a cutoff outside the list is meaningless).
	if len(in.Bins) == 0 {
		fields = append(fields, apperrors.Field("body.bins", "at least one bin is required"))
	} else {
		inBins := false
		for _, b := range in.Bins {
			if b == in.Cutoff {
				inBins = true
				break
			}
		}
		if !inBins {
			fields = append(fields, apperrors.Field("body.cutoff", "must be one of the profile's bins"))
		}
	}

	if in.Domain == "movie" || in.Domain == "series" {
		known := map[parsing.BinKey]bool{}
		for _, b := range parsing.Vocabulary(parsing.Domain(in.Domain)) {
			known[b.Key()] = true
		}
		problem := fmt.Sprintf("not a %s quality: no release is ever read as this source, resolution and modifier together", in.Domain)
		for i, b := range in.Bins {
			if !known[b] {
				fields = append(fields, apperrors.Field(fmt.Sprintf("body.bins[%d]", i), problem))
			}
		}
		for i, o := range in.SizeOverrides {
			if !known[o.Bin] {
				fields = append(fields, apperrors.Field(fmt.Sprintf("body.sizeOverrides[%d].bin", i), problem))
			}
		}
	}

	// Gates: decode the [{name, tree}] array, type-check each tree, re-encode
	// canonical.
	canonicalGates, gateFields := s.validateGates(in.Gates)
	fields = append(fields, gateFields...)

	// Each assigned custom format must exist and match the profile's domain.
	for i, f := range in.Formats {
		cf, err := r.GetCustomFormat(ctx, f.CustomFormatID)
		if apperrors.IsNotFound(err) {
			fields = append(fields, apperrors.Field(fmt.Sprintf("body.formats[%d].customFormatId", i), "custom format not found"))
			continue
		} else if err != nil {
			return nil, err
		}
		if cf.Domain != in.Domain {
			fields = append(fields, apperrors.Field(fmt.Sprintf("body.formats[%d].customFormatId", i),
				fmt.Sprintf("custom format domain %q does not match profile domain %q", cf.Domain, in.Domain)))
		}
	}

	if len(fields) > 0 {
		return nil, apperrors.Validation("invalid quality profile", fields...).Op(op)
	}
	return canonicalGates, nil
}

// validateGates decodes the [{name, tree}] array, type-checks each tree against
// the registry, and returns the canonical re-encoding. nil/empty input yields a
// nil canonical (the repo normalizes that to []). All problems are collected
// into field errors keyed by gate index.
func (s *QualityProfileService) validateGates(raw json.RawMessage) (json.RawMessage, []apperrors.FieldError) {
	if len(raw) == 0 {
		return nil, nil
	}
	var dtos []gateJSON
	if err := json.Unmarshal(raw, &dtos); err != nil {
		return nil, []apperrors.FieldError{apperrors.Field("body.gates", "not a valid gate list")}
	}
	var fields []apperrors.FieldError
	canonical := make([]gateJSON, 0, len(dtos))
	for i, d := range dtos {
		if d.Name == "" {
			fields = append(fields, apperrors.Field(fmt.Sprintf("body.gates[%d].name", i), "required"))
		}
		treeLoc := fmt.Sprintf("body.gates[%d].tree", i)
		var cond rules.Condition
		if err := json.Unmarshal(d.Tree, &cond); err != nil {
			fields = append(fields, apperrors.Field(treeLoc, "not a valid condition tree"))
			continue
		}
		if err := s.reg.Validate(&cond); err != nil {
			var verr *rules.ValidationError
			if errors.As(err, &verr) {
				for _, p := range verr.Problems {
					loc := treeLoc
					if p.Loc != "" {
						loc += "." + p.Loc
					}
					fields = append(fields, apperrors.Field(loc, p.Msg))
				}
			} else {
				fields = append(fields, apperrors.Field(treeLoc, err.Error()))
			}
			continue
		}
		tree, _ := json.Marshal(&cond)
		canonical = append(canonical, gateJSON{Name: d.Name, Tree: tree})
	}
	if len(fields) > 0 {
		return nil, fields
	}
	out, _ := json.Marshal(canonical)
	return out, nil
}

// validateCustomFormatInput checks name/domain and type-checks the condition
// tree against the registry, returning the canonical re-encoding. Identical in
// spirit to RoutingService's condition handling.
func (s *QualityProfileService) validateCustomFormatInput(in CustomFormatInput, op string) (json.RawMessage, error) {
	var fields []apperrors.FieldError
	if in.Name == "" {
		fields = append(fields, apperrors.Field("body.name", "required"))
	}
	if in.Domain != "movie" && in.Domain != "series" {
		fields = append(fields, apperrors.Field("body.domain", "must be 'movie' or 'series'"))
	}

	var canonical json.RawMessage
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
			canonical, _ = json.Marshal(&cond)
		}
	}

	if len(fields) > 0 {
		return nil, apperrors.Validation("invalid custom format", fields...).Op(op)
	}
	return canonical, nil
}

// --- Preset seeding ----------------------------------------------------------

// SeedDefaults installs the HD/4K preset profiles, their repack/proper custom
// formats, and the tier bindings on startup, recording each row it inserts
// under the startup principal. Presets are seeded only on a fresh install (no
// quality profile exists), so a preset the user deleted stays deleted; the
// tier grid is seeded only when it is empty. Each preset, with its formats, is
// one transaction, and the grid another.
func (s *QualityProfileService) SeedDefaults(ctx context.Context) error {
	hasProfiles, err := s.repo.HasQualityProfiles(ctx)
	if err != nil {
		return err
	}
	if !hasProfiles {
		for _, p := range qualityprofile.DefaultProfiles() {
			if err := s.repo.InTx(ctx, func(r *repo.Repository) error {
				return s.seedPreset(ctx, r, p)
			}); err != nil {
				return err
			}
		}
	}
	return s.repo.InTx(ctx, func(r *repo.Repository) error {
		return s.seedTierBindings(ctx, r)
	})
}

// seedPreset inserts one preset profile and the custom formats it scores,
// recording only the rows actually inserted: a format two presets share is
// recorded once.
func (s *QualityProfileService) seedPreset(ctx context.Context, r *repo.Repository, p qualityprofile.Profile) error {
	const op = "QualityProfileService.SeedDefaults"

	assignments := make([]model.ProfileFormat, 0, len(p.Formats))
	for _, f := range p.Formats {
		cfID, ok := qualityprofile.SeedCustomFormatID(p.Domain, f.Name)
		if !ok {
			return apperrors.Internalf("preset profile %s references unseeded custom format %q", p.ID, f.Name).Op(op).NotRetryable()
		}
		conditions, err := json.Marshal(f.Tree)
		if err != nil {
			return apperrors.Internalf("encode preset custom format %q: %v", f.Name, err).Op(op).NotRetryable()
		}
		inserted, err := r.SeedCustomFormat(ctx, cfID, f.Name, string(p.Domain), conditions)
		if err != nil {
			return err
		}
		if inserted {
			cf, err := r.GetCustomFormat(ctx, cfID)
			if err != nil {
				return err
			}
			if err := s.recordCustomFormatChange(ctx, r, cfID, nil, &cf); err != nil {
				return err
			}
		}
		assignments = append(assignments, model.ProfileFormat{CustomFormatID: cfID, Weight: f.Weight})
	}

	inserted, err := r.SeedQualityProfile(ctx, repo.SeedQualityProfileParams{
		ID:     p.ID,
		Name:   p.Name,
		Domain: string(p.Domain),
		Bins:   p.Bins,
		Cutoff: p.Cutoff,
	})
	if err != nil || !inserted {
		return err
	}
	if err := r.SetProfileFormats(ctx, p.ID, assignments); err != nil {
		return err
	}
	after, err := profileDetail(ctx, r, p.ID, false)
	if err != nil {
		return err
	}
	return s.recordProfileChange(ctx, r, p.ID, nil, &after, nil)
}

// seedTierBindings binds the default tiers when the grid is empty, recording
// one tier_bindings.updated from the empty grid. A default whose preset
// profile doesn't exist is left unbound rather than failing startup.
func (s *QualityProfileService) seedTierBindings(ctx context.Context, r *repo.Repository) error {
	if err := r.LockTierBindings(ctx); err != nil {
		return err
	}
	before, err := r.ListTierBindings(ctx)
	if err != nil || len(before) > 0 {
		return err
	}
	var bound []uuid.UUID
	for _, b := range qualityprofile.DefaultTierBindings() {
		if _, err := r.GetQualityProfile(ctx, b.ProfileID); apperrors.IsNotFound(err) {
			continue
		} else if err != nil {
			return err
		}
		if _, err := r.UpsertTierBinding(ctx, string(b.Tier), string(b.Domain), b.ProfileID); err != nil {
			return err
		}
		bound = append(bound, b.ProfileID)
	}
	after, err := r.ListTierBindings(ctx)
	if err != nil {
		return err
	}
	return s.recordTierBindingsChange(ctx, r, before, after, bound)
}

// --- Test --------------------------------------------------------------------

// QualityTestResult is a simulated quality verdict: the engine's Evaluation of
// the one release, and the inputs it wasn't given that the profile asked for.
type QualityTestResult struct {
	Evaluation qualityprofile.Evaluation
	Missing    []model.MissingInput
}

// Test simulates the profile's verdict on one release: the bin it lands in,
// whether it passes the gate, its custom-format score and the rules traces. The
// Subject is the one a real grab of the release would be decided on, for the
// title media names (in the profile's domain), so the verdict is the grab's.
// An input that wasn't given is unknown, never zero, and is listed in Missing
// when the profile needed it. A gated-out release still produces an
// Evaluation, carrying its reject reason. Test only reads.
func (s *QualityProfileService) Test(ctx context.Context, id uuid.UUID, rel SimulatedRelease, media *SimulatedMedia) (QualityTestResult, error) {
	sim, err := s.Simulate(ctx, SimulatedProfile{ID: &id}, []SimulatedRelease{rel}, media)
	if err != nil {
		return QualityTestResult{}, err
	}
	return sim.Results[0], nil
}

// SimulatedProfile is the profile to simulate: the saved one ID names, or
// Draft, an unsaved profile, which stands in for ID's when both are given.
// Format adds an unsaved custom format to whichever it is.
type SimulatedProfile struct {
	ID     *uuid.UUID
	Draft  *QualityProfileInput
	Format *SimulatedFormat
}

// SimulatedFormat is an unsaved custom format. With an ID it stands in for that
// format, at the weight the profile already gives it unless Weight is set;
// without one it is a new format, which has the zero UUID and needs a Weight.
type SimulatedFormat struct {
	ID     *uuid.UUID
	Weight *int
	Format CustomFormatInput
}

// QualitySimulation is a simulated pick: the profile as the engine saw it, and
// one result per release, in the order given.
type QualitySimulation struct {
	Profile qualityprofile.Profile
	Results []QualityTestResult
}

// Simulate is Test for several releases competing for the same title: at most
// one comes back grabbed. A passing release that ties with the winner on
// quality and score also lists its unknown seeders and size in Missing,
// because the tie was broken without them.
func (s *QualityProfileService) Simulate(ctx context.Context, profile SimulatedProfile, rels []SimulatedRelease, media *SimulatedMedia) (QualitySimulation, error) {
	const op = "QualityProfileService.Simulate"
	prof, err := s.simulatedProfile(ctx, profile, op)
	if err != nil {
		return QualitySimulation{}, err
	}
	mediaType := model.MediaTypeMovie
	if prof.Domain == parsing.DomainSeries {
		mediaType = model.MediaTypeSeries
	}
	subjects := make([]model.Subject, len(rels))
	for i, rel := range rels {
		if subjects[i], err = simulatedSubject(ctx, s.repo, mediaType, rel, media, op); err != nil {
			return QualitySimulation{}, err
		}
	}

	sel := prof.Pick(s.reg, subjects)
	tied := 0
	for _, e := range sel.All {
		if tiesWith(sel.Picked, e) {
			tied++
		}
	}
	out := QualitySimulation{Profile: prof, Results: make([]QualityTestResult, len(rels))}
	for i, e := range sel.All {
		missing := prof.Missing(s.reg, subjects[i], model.PhaseSearch)
		if tied > 1 && tiesWith(sel.Picked, e) {
			for _, path := range []string{"candidate.seeders", "candidate.size"} {
				if subjects[i].IsUnknown(path) && !slices.Contains(missing, path) {
					missing = append(missing, path)
				}
			}
		}
		out.Results[i] = QualityTestResult{Evaluation: e, Missing: missingInputs(s.reg, missing)}
	}
	return out, nil
}

// simulatedProfile assembles the profile to simulate. Drafts get the checks a
// save would run.
func (s *QualityProfileService) simulatedProfile(ctx context.Context, sp SimulatedProfile, op string) (qualityprofile.Profile, error) {
	var profile QualityProfileDetail
	if sp.ID != nil {
		var err error
		if profile, err = s.GetProfile(ctx, *sp.ID); err != nil {
			return qualityprofile.Profile{}, err
		}
	} else if sp.Draft == nil {
		return qualityprofile.Profile{}, apperrors.Validation("invalid simulation",
			apperrors.Field("body.profileId", "required without a draft profile")).Op(op)
	}

	var fields []apperrors.FieldError
	if in := sp.Draft; in != nil {
		gates, err := s.validateProfileInput(ctx, s.repo, *in, op)
		if fields, err = draftFields(err, "profile"); err != nil {
			return qualityprofile.Profile{}, err
		}
		profile.QualityProfile = model.QualityProfile{
			ID: profile.ID, Name: in.Name, Domain: in.Domain, Bins: in.Bins, Cutoff: in.Cutoff,
			MinSeeders: in.MinSeeders, Indexers: in.Indexers, Gates: gates, SizeOverrides: in.SizeOverrides,
		}
		profile.Formats = lastWeights(in.Formats)
	}
	var format qualityprofile.ScoredFormat
	if sp.Format != nil {
		var formatFields []apperrors.FieldError
		var err error
		if format, formatFields, err = s.draftFormat(ctx, *sp.Format, profile, op); err != nil {
			return qualityprofile.Profile{}, err
		}
		fields = append(fields, formatFields...)
	}
	if len(fields) > 0 {
		return qualityprofile.Profile{}, apperrors.Validation("invalid simulation", fields...).Op(op)
	}

	prof, err := s.assemble(ctx, profile.QualityProfile, profile.Formats, op)
	if err != nil || sp.Format == nil {
		return prof, err
	}
	if i := slices.IndexFunc(prof.Formats, func(f qualityprofile.ScoredFormat) bool { return f.ID == format.ID }); i >= 0 {
		prof.Formats[i] = format
	} else {
		prof.Formats = append(prof.Formats, format)
	}
	return prof, nil
}

// draftFormat validates an unsaved custom format against the profile it is
// simulated in, returning it scored, or its field problems.
func (s *QualityProfileService) draftFormat(ctx context.Context, draft SimulatedFormat, profile QualityProfileDetail, op string) (qualityprofile.ScoredFormat, []apperrors.FieldError, error) {
	out := qualityprofile.ScoredFormat{Name: draft.Format.Name}
	weight := draft.Weight
	if draft.ID != nil {
		out.ID = *draft.ID
		if _, err := s.repo.GetCustomFormat(ctx, out.ID); err != nil {
			return out, nil, err
		}
		for _, f := range profile.Formats {
			if weight == nil && f.CustomFormatID == out.ID {
				weight = &f.Weight
			}
		}
	}

	conditions, err := s.validateCustomFormatInput(draft.Format, op)
	fields, err := draftFields(err, "customFormat")
	if err != nil {
		return out, nil, err
	}
	if len(fields) == 0 && draft.Format.Domain != profile.Domain {
		fields = append(fields, apperrors.Field("body.customFormat.domain",
			fmt.Sprintf("custom format domain %q does not match profile domain %q", draft.Format.Domain, profile.Domain)))
	}
	if weight == nil {
		fields = append(fields, apperrors.Field("body.customFormat.weight", "required, because the profile doesn't score this format yet"))
	}
	if len(fields) > 0 {
		return out, fields, nil
	}

	var cond rules.Condition
	if err := json.Unmarshal(conditions, &cond); err != nil {
		return out, nil, apperrors.Internalf("decode validated conditions: %v", err).Op(op).NotRetryable()
	}
	out.Tree, out.Weight = &cond, *weight
	return out, nil, nil
}

// lastWeights keeps one entry per custom format, the last, which is the one a
// save keeps.
func lastWeights(formats []model.ProfileFormat) []model.ProfileFormat {
	out := make([]model.ProfileFormat, 0, len(formats))
	for _, f := range formats {
		if i := slices.IndexFunc(out, func(o model.ProfileFormat) bool { return o.CustomFormatID == f.CustomFormatID }); i >= 0 {
			out[i] = f
		} else {
			out = append(out, f)
		}
	}
	return out
}

// tiesWith reports whether e passed with the winner's quality and score.
func tiesWith(winner *qualityprofile.Evaluation, e qualityprofile.Evaluation) bool {
	return winner != nil && e.Passed && e.Bin == winner.Bin && e.Score == winner.Score
}

// Pick gates, scores, and ranks the given subjects against the profile, returning
// the winner (Selection.Picked, nil if all gated out) plus every release's verdict.
func (s *QualityProfileService) Pick(ctx context.Context, profileID uuid.UUID, subjects []model.Subject) (qualityprofile.Selection, error) {
	prof, err := s.Resolve(ctx, profileID)
	if err != nil {
		return qualityprofile.Selection{}, err
	}
	return prof.Pick(s.reg, subjects), nil
}

// StrictlyBetterQuality resolves the profile and reports whether candidate is a
// strictly better pick than current on bin+score alone — the comparison the
// propose supersede uses, where both sides are the {Bin,Score} a proposal
// persists. Mirrors Pick's resolve-then-delegate shape.
func (s *QualityProfileService) StrictlyBetterQuality(ctx context.Context, profileID uuid.UUID, current, candidate qualityprofile.FileQuality) (bool, error) {
	prof, err := s.Resolve(ctx, profileID)
	if err != nil {
		return false, err
	}
	return prof.StrictlyBetterQuality(current, candidate), nil
}

// --- Undo --------------------------------------------------------------------

// restoreCustomFormat writes target as format id's state through r, the undo's
// transaction, recreating it under id when cur is nil, and records the change.
// It runs the checks a save runs.
func (s *QualityProfileService) restoreCustomFormat(ctx context.Context, r *repo.Repository, id uuid.UUID, cur *model.CustomFormat, target model.CustomFormat) error {
	const op = "QualityProfileService.restoreCustomFormat"
	conditions, err := s.validateCustomFormatInput(CustomFormatInput{
		Name: target.Name, Domain: target.Domain, Conditions: target.Conditions,
	}, op)
	if err != nil {
		return notRestorable(err, "custom format", target.Name)
	}
	params := repo.CreateCustomFormatParams{Name: target.Name, Domain: target.Domain, Conditions: conditions}
	if cur == nil {
		_, err = r.InsertCustomFormatWithID(ctx, repo.InsertCustomFormatWithIDParams{ID: id, CreateCustomFormatParams: params})
	} else {
		_, err = r.UpdateCustomFormat(ctx, repo.UpdateCustomFormatParams{
			ID: id, Name: params.Name, Domain: params.Domain, Conditions: params.Conditions,
		})
	}
	if err != nil {
		return err
	}
	after, err := r.GetCustomFormat(ctx, id)
	if err != nil {
		return err
	}
	return s.recordCustomFormatChange(ctx, r, id, cur, &after)
}

// restoreProfile writes target, with its format scores, as profile id's state
// through r, recreating it under id when cur is nil, and records the change.
// It runs the checks a save runs against r, so formats restored earlier in the
// same transaction resolve.
func (s *QualityProfileService) restoreProfile(ctx context.Context, r *repo.Repository, id uuid.UUID, cur *QualityProfileDetail, target model.QualityProfile, formats []model.ProfileFormat) error {
	const op = "QualityProfileService.restoreProfile"
	in := QualityProfileInput{
		Name: target.Name, Domain: target.Domain, Bins: target.Bins, Cutoff: target.Cutoff,
		MinSeeders: target.MinSeeders, Indexers: target.Indexers, Gates: target.Gates,
		SizeOverrides: target.SizeOverrides, Formats: formats,
	}
	gates, err := s.validateProfileInput(ctx, r, in, op)
	if err != nil {
		return notRestorable(err, "quality profile", target.Name)
	}
	params := repo.CreateQualityProfileParams{
		Name: in.Name, Domain: in.Domain, Bins: in.Bins, Cutoff: in.Cutoff, MinSeeders: in.MinSeeders,
		Indexers: in.Indexers, Gates: gates, SizeOverrides: in.SizeOverrides,
	}
	if cur == nil {
		_, err = r.InsertQualityProfileWithID(ctx, repo.InsertQualityProfileWithIDParams{ID: id, CreateQualityProfileParams: params})
	} else {
		_, err = r.UpdateQualityProfile(ctx, repo.UpdateQualityProfileParams{
			ID: id, Name: params.Name, Domain: params.Domain, Bins: params.Bins, Cutoff: params.Cutoff,
			MinSeeders: params.MinSeeders, Indexers: params.Indexers, Gates: params.Gates, SizeOverrides: params.SizeOverrides,
		})
	}
	if err != nil {
		return err
	}
	if err := r.SetProfileFormats(ctx, id, formats); err != nil {
		return err
	}
	after, err := profileDetail(ctx, r, id, false)
	if err != nil {
		return err
	}
	return s.recordProfileChange(ctx, r, id, cur, &after, nil)
}

// restoreTierCells sets each given cell of the tier grid through r: a nil
// profile unbinds the cell. Other cells are untouched. The grid's change is
// recorded as one event. The caller holds the grid lock.
func (s *QualityProfileService) restoreTierCells(ctx context.Context, r *repo.Repository, cells map[model.TierBinding]*uuid.UUID) error {
	before, err := r.ListTierBindings(ctx)
	if err != nil {
		return err
	}
	related := map[uuid.UUID]bool{}
	for _, b := range before {
		for cell := range cells {
			if b.Tier == cell.Tier && b.Domain == cell.Domain {
				related[b.ProfileID] = true
			}
		}
	}
	keys := make([]model.TierBinding, 0, len(cells))
	for cell := range cells {
		keys = append(keys, cell)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Tier != keys[j].Tier {
			return keys[i].Tier < keys[j].Tier
		}
		return keys[i].Domain < keys[j].Domain
	})
	for _, cell := range keys {
		profile := cells[cell]
		if profile == nil {
			if err := r.DeleteTierBinding(ctx, cell.Tier, cell.Domain); err != nil {
				return err
			}
			continue
		}
		related[*profile] = true
		if _, err := r.UpsertTierBinding(ctx, cell.Tier, cell.Domain, *profile); err != nil {
			return err
		}
	}
	after, err := r.ListTierBindings(ctx)
	if err != nil {
		return err
	}
	ids := make([]uuid.UUID, 0, len(related))
	for id := range related {
		ids = append(ids, id)
	}
	return s.recordTierBindingsChange(ctx, r, before, after, ids)
}

// deleteProfileForUndo deletes a profile the undone batch created, and
// records it. The caller has checked nothing outside the batch uses it.
func (s *QualityProfileService) deleteProfileForUndo(ctx context.Context, r *repo.Repository, cur QualityProfileDetail) error {
	if err := r.DeleteQualityProfile(ctx, cur.ID); err != nil {
		return err
	}
	return s.recordProfileChange(ctx, r, cur.ID, &cur, nil, nil)
}

// deleteCustomFormatForUndo deletes a custom format the undone batch created,
// and records it. The caller has checked no profile still scores it.
func (s *QualityProfileService) deleteCustomFormatForUndo(ctx context.Context, r *repo.Repository, cur model.CustomFormat) error {
	if err := r.DeleteCustomFormat(ctx, cur.ID); err != nil {
		return err
	}
	return s.recordCustomFormatChange(ctx, r, cur.ID, &cur, nil)
}
