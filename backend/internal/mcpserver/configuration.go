package mcpserver

import (
	"context"
	"encoding/json"
	"slices"
	"sort"

	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/configmanifest"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
	"github.com/kyleaupton/arrflix/internal/model"
	"github.com/kyleaupton/arrflix/internal/parsing"
)

const getConfigurationDescription = `Returns how this Arrflix is set up. Use it first when asked to review, explain or fix someone's setup, and whenever you need an entity's id. Secrets are never included, only whether one is set.

Returns every section by default; pass sections to get only some. For example, {"sections": ["routing_rules", "condition_fields"]} is enough to explain where downloads go.

Quality profiles, routing rules and custom formats hold condition trees. A leaf compares a field with a value: {"op": "==", "left": {"kind": "field", "path": "quality.resolution"}, "right": {"kind": "literal", "literal": {"type": "enum", "str": "2160p"}}}. "and", "or" and "not" nodes hold children. condition_fields lists every field, its operators and its allowed values.`

// section is one part of the configuration an agent can ask for.
type section string

const (
	sectionQualityProfiles section = "quality_profiles"
	sectionCustomFormats   section = "custom_formats"
	sectionTierBindings    section = "tier_bindings"
	sectionSizeDefaults    section = "size_defaults"
	sectionRoutingRules    section = "routing_rules"
	sectionNameTemplates   section = "name_templates"
	sectionConditionFields section = "condition_fields"
	sectionDownloaders     section = "downloaders"
	sectionLibraries       section = "libraries"
	sectionEmailProvider   section = "email_provider"
	sectionSettings        section = "settings"
)

var allSections = []section{
	sectionQualityProfiles, sectionCustomFormats, sectionTierBindings, sectionSizeDefaults,
	sectionRoutingRules, sectionNameTemplates, sectionConditionFields,
	sectionDownloaders, sectionLibraries, sectionEmailProvider, sectionSettings,
}

type getConfigurationInput struct {
	Sections []section `json:"sections,omitempty" jsonschema:"Sections to return. Leave out for all of them."`
}

// configuration leaves out a section that wasn't asked for; an empty list
// means there are none.
type configuration struct {
	QualityProfiles []qualityProfileView `json:"quality_profiles,omitzero" jsonschema:"Quality profiles: which releases are acceptable for a title, and which one is best"`
	CustomFormats   []customFormatView   `json:"custom_formats,omitzero" jsonschema:"Named conditions that quality profiles give a score"`
	TierBindings    []tierBindingView    `json:"tier_bindings,omitzero" jsonschema:"The profile used for each tier and domain. People pick a tier when they request a title."`
	SizeDefaults    []sizeBandView       `json:"size_defaults,omitzero" jsonschema:"Size limits for each quality, used unless a profile overrides them"`
	RoutingRules    []routingRuleView    `json:"routing_rules,omitzero" jsonschema:"Routing rules in the order they are evaluated. The first enabled match decides where a grab goes; when it has continue set, later matches fill in what it left unset. Anything no rule sets falls back to the default downloader, library and name template."`
	NameTemplates   []nameTemplateView   `json:"name_templates,omitzero" jsonschema:"Go templates for the names of imported files and folders"`
	ConditionFields []conditionFieldView `json:"condition_fields,omitzero" jsonschema:"Every field a condition can use"`
	Downloaders     []downloaderView     `json:"downloaders,omitzero" jsonschema:"Download clients"`
	Libraries       []libraryView        `json:"libraries,omitzero" jsonschema:"Where imported media is filed"`
	EmailProvider   *emailProviderView   `json:"email_provider,omitempty" jsonschema:"How Arrflix sends email. Absent when email isn't set up."`
	Settings        []settingView        `json:"settings,omitzero" jsonschema:"Other settings"`
}

type ref struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type binView struct {
	Source     string `json:"source"`
	Resolution string `json:"resolution"`
	Modifier   string `json:"modifier" jsonschema:"REMUX and similar; empty for none"`
}

type gateView struct {
	Name       string `json:"name"`
	Conditions any    `json:"conditions" jsonschema:"Condition tree; a release that matches it is rejected"`
}

type formatScoreView struct {
	CustomFormat ref `json:"customFormat"`
	Weight       int `json:"weight" jsonschema:"Added to the score of a release the format matches"`
}

type sizeBandView struct {
	Domain    string  `json:"domain" jsonschema:"movie or series"`
	Bin       binView `json:"bin"`
	Min       int64   `json:"min" jsonschema:"Bytes per minute of runtime; 0 is no minimum"`
	Preferred int64   `json:"preferred" jsonschema:"Bytes per minute of runtime"`
	Max       int64   `json:"max" jsonschema:"Bytes per minute of runtime; 0 is no maximum"`
}

type qualityProfileView struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Domain        string            `json:"domain" jsonschema:"movie or series"`
	Bins          []binView         `json:"bins" jsonschema:"Accepted qualities, best first. A release of any other quality is rejected, and a better quality always beats a better score."`
	Cutoff        binView           `json:"cutoff" jsonschema:"The quality that is good enough"`
	MinSeeders    int               `json:"minSeeders"`
	Indexers      []string          `json:"indexers" jsonschema:"Stored, but not applied to any decision"`
	Gates         []gateView        `json:"gates" jsonschema:"Conditions that reject a release"`
	SizeOverrides []sizeBandView    `json:"sizeOverrides" jsonschema:"Size limits that replace size_defaults for this profile"`
	Formats       []formatScoreView `json:"formats" jsonschema:"Custom formats this profile scores, to choose between releases of the same quality"`
}

type customFormatView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Domain     string `json:"domain" jsonschema:"movie or series"`
	Conditions any    `json:"conditions" jsonschema:"Condition tree"`
}

type tierBindingView struct {
	Tier    string `json:"tier"`
	Domain  string `json:"domain" jsonschema:"movie or series"`
	Profile ref    `json:"profile"`
}

type routingRuleView struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Enabled      bool    `json:"enabled"`
	Conditions   any     `json:"conditions" jsonschema:"Condition tree"`
	Downloader   *ref    `json:"downloader" jsonschema:"Where a match is sent; null leaves it unset"`
	Library      *ref    `json:"library" jsonschema:"Where a match is filed; null leaves it unset"`
	NameTemplate *ref    `json:"nameTemplate" jsonschema:"What a match is called; null leaves it unset"`
	SaveTo       *string `json:"saveTo" jsonschema:"Folder the downloader saves a match to, as Arrflix sees it; null leaves it to the downloader"`
	Continue     bool    `json:"continue" jsonschema:"Keep evaluating later rules after this one matches"`
}

type nameTemplateView struct {
	ID                   string  `json:"id"`
	Name                 string  `json:"name"`
	Type                 string  `json:"type" jsonschema:"movie or series"`
	Template             string  `json:"template" jsonschema:"File name"`
	MovieDirTemplate     *string `json:"movieDirTemplate"`
	SeriesShowTemplate   *string `json:"seriesShowTemplate"`
	SeriesSeasonTemplate *string `json:"seriesSeasonTemplate"`
	Default              bool    `json:"default" jsonschema:"Used for its type when no routing rule sets one"`
}

type conditionFieldView struct {
	Path      string   `json:"path"`
	Label     string   `json:"label"`
	Type      string   `json:"type" jsonschema:"text, number, enum, boolean or dynamic"`
	ValueType string   `json:"valueType"`
	Phase     string   `json:"phase" jsonschema:"When the field is first known. A condition on a field that isn't known yet doesn't match."`
	Operators []string `json:"operators"`
	Values    []string `json:"values,omitempty" jsonschema:"Allowed values, for an enum"`
}

type pathMappingView struct {
	DownloaderPath string `json:"downloaderPath"`
	ArrflixPath    string `json:"arrflixPath"`
}

type downloaderView struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Type         string            `json:"type"`
	Protocol     string            `json:"protocol" jsonschema:"torrent or usenet"`
	URL          string            `json:"url"`
	Username     *string           `json:"username"`
	HasPassword  bool              `json:"hasPassword"`
	ConfigJSON   any               `json:"configJson" jsonschema:"Settings specific to this type of downloader"`
	Enabled      bool              `json:"enabled"`
	Default      bool              `json:"default" jsonschema:"Used for its protocol when no routing rule sets one"`
	PathMappings []pathMappingView `json:"pathMappings" jsonschema:"How paths the downloader reports map to Arrflix's"`
}

type libraryView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type" jsonschema:"movie or series"`
	RootPath string `json:"rootPath"`
	Enabled  bool   `json:"enabled"`
	Default  bool   `json:"default" jsonschema:"Used for its type when no routing rule sets one"`
}

type emailProviderView struct {
	Provider      string  `json:"provider"`
	FromAddress   string  `json:"fromAddress"`
	FromName      *string `json:"fromName"`
	ReplyTo       *string `json:"replyTo"`
	Host          *string `json:"host"`
	Port          *int    `json:"port"`
	Security      *string `json:"security"`
	Auth          bool    `json:"auth"`
	Username      *string `json:"username"`
	HasPassword   bool    `json:"hasPassword"`
	SkipTLSVerify bool    `json:"skipTlsVerify"`
	ConfigJSON    any     `json:"configJson"`
	Enabled       bool    `json:"enabled"`
}

type settingView struct {
	Key    string `json:"key"`
	Value  any    `json:"value" jsonschema:"null for a secret"`
	Secret bool   `json:"secret"`
	Set    bool   `json:"set" jsonschema:"Whether it has a value; for a secret, all that is shown"`
}

func (s *server) addConfigurationTools() {
	addTool(s, "get_configuration", "Get configuration", getConfigurationDescription, s.getConfiguration)
}

func (s *server) getConfiguration(ctx context.Context, in getConfigurationInput) (configuration, error) {
	want := func(sec section) bool { return len(in.Sections) == 0 || slices.Contains(in.Sections, sec) }
	var out configuration
	for _, load := range []struct {
		section section
		into    func(context.Context, *configuration) error
	}{
		{sectionQualityProfiles, s.loadQualityProfiles},
		{sectionCustomFormats, s.loadCustomFormats},
		{sectionTierBindings, s.loadTierBindings},
		{sectionSizeDefaults, s.loadSizeDefaults},
		{sectionRoutingRules, s.loadRoutingRules},
		{sectionNameTemplates, s.loadNameTemplates},
		{sectionConditionFields, s.loadConditionFields},
		{sectionDownloaders, s.loadDownloaders},
		{sectionLibraries, s.loadLibraries},
		{sectionEmailProvider, s.loadEmailProvider},
		{sectionSettings, s.loadSettings},
	} {
		if !want(load.section) {
			continue
		}
		if err := load.into(ctx, &out); err != nil {
			return configuration{}, err
		}
	}
	return out, nil
}

func (s *server) loadQualityProfiles(ctx context.Context, out *configuration) error {
	profiles, err := s.services.QualityProfiles.ListProfiles(ctx)
	if err != nil {
		return err
	}
	formats, err := s.services.QualityProfiles.ListCustomFormats(ctx)
	if err != nil {
		return err
	}
	names := namesOf(formats, func(f model.CustomFormat) (uuid.UUID, string) { return f.ID, f.Name })
	out.QualityProfiles = make([]qualityProfileView, 0, len(profiles))
	for _, p := range profiles {
		detail, err := s.services.QualityProfiles.GetProfile(ctx, p.ID)
		if err != nil {
			return err
		}
		v, err := viewQualityProfile(detail.QualityProfile, detail.Formats, names)
		if err != nil {
			return err
		}
		out.QualityProfiles = append(out.QualityProfiles, v)
	}
	return nil
}

func (s *server) loadCustomFormats(ctx context.Context, out *configuration) error {
	formats, err := s.services.QualityProfiles.ListCustomFormats(ctx)
	if err != nil {
		return err
	}
	out.CustomFormats = make([]customFormatView, 0, len(formats))
	for _, f := range formats {
		v, err := viewCustomFormat(f)
		if err != nil {
			return err
		}
		out.CustomFormats = append(out.CustomFormats, v)
	}
	return nil
}

func (s *server) loadTierBindings(ctx context.Context, out *configuration) error {
	bindings, err := s.services.QualityProfiles.ListTierBindings(ctx)
	if err != nil {
		return err
	}
	profiles, err := s.services.QualityProfiles.ListProfiles(ctx)
	if err != nil {
		return err
	}
	names := namesOf(profiles, func(p model.QualityProfile) (uuid.UUID, string) { return p.ID, p.Name })
	out.TierBindings = make([]tierBindingView, 0, len(bindings))
	for _, b := range bindings {
		out.TierBindings = append(out.TierBindings, tierBindingView{
			Tier: b.Tier, Domain: b.Domain, Profile: ref{b.ProfileID.String(), names[b.ProfileID]},
		})
	}
	sort.Slice(out.TierBindings, func(i, j int) bool {
		a, b := out.TierBindings[i], out.TierBindings[j]
		if a.Domain != b.Domain {
			return a.Domain < b.Domain
		}
		return a.Tier < b.Tier
	})
	return nil
}

func (s *server) loadSizeDefaults(ctx context.Context, out *configuration) error {
	out.SizeDefaults = []sizeBandView{}
	for _, domain := range []string{"movie", "series"} {
		defaults, err := s.services.QualityProfiles.ListSizeDefaults(ctx, domain)
		if err != nil {
			return err
		}
		for _, d := range defaults {
			out.SizeDefaults = append(out.SizeDefaults, sizeBandView{
				Domain: d.Domain, Bin: viewBin(d.Bin), Min: d.Min, Preferred: d.Preferred, Max: d.Max,
			})
		}
	}
	return nil
}

func (s *server) loadRoutingRules(ctx context.Context, out *configuration) error {
	rules, err := s.services.Routing.List(ctx)
	if err != nil {
		return err
	}
	names, err := s.ruleTargets(ctx)
	if err != nil {
		return err
	}
	out.RoutingRules = make([]routingRuleView, 0, len(rules))
	for _, r := range rules {
		v, err := viewRoutingRule(r, names)
		if err != nil {
			return err
		}
		out.RoutingRules = append(out.RoutingRules, v)
	}
	return nil
}

func (s *server) loadNameTemplates(ctx context.Context, out *configuration) error {
	templates, err := s.services.NameTemplates.List(ctx)
	if err != nil {
		return err
	}
	out.NameTemplates = make([]nameTemplateView, 0, len(templates))
	for _, t := range templates {
		out.NameTemplates = append(out.NameTemplates, viewNameTemplate(t))
	}
	return nil
}

func (s *server) loadConditionFields(ctx context.Context, out *configuration) error {
	fields, err := s.services.Routing.GetFieldDefinitions(ctx)
	if err != nil {
		return err
	}
	out.ConditionFields = make([]conditionFieldView, 0, len(fields))
	for _, f := range fields {
		v := conditionFieldView{
			Path: f.Path, Label: f.Label, Type: string(f.Type), ValueType: f.ValueType,
			Phase: string(f.Phase), Operators: f.Operators,
		}
		for _, e := range f.EnumValues {
			v.Values = append(v.Values, e.Value)
		}
		out.ConditionFields = append(out.ConditionFields, v)
	}
	return nil
}

func (s *server) loadDownloaders(ctx context.Context, out *configuration) error {
	downloaders, err := s.services.Downloaders.List(ctx)
	if err != nil {
		return err
	}
	out.Downloaders = make([]downloaderView, 0, len(downloaders))
	for _, d := range downloaders {
		v, err := viewDownloader(d)
		if err != nil {
			return err
		}
		out.Downloaders = append(out.Downloaders, v)
	}
	return nil
}

func (s *server) loadLibraries(ctx context.Context, out *configuration) error {
	libraries, err := s.services.Libraries.List(ctx)
	if err != nil {
		return err
	}
	out.Libraries = make([]libraryView, 0, len(libraries))
	for _, l := range libraries {
		out.Libraries = append(out.Libraries, viewLibrary(l))
	}
	return nil
}

func (s *server) loadEmailProvider(ctx context.Context, out *configuration) error {
	p, found, err := s.services.EmailProvider.Get(ctx)
	if err != nil || !found {
		return err
	}
	v, err := viewEmailProvider(p)
	if err != nil {
		return err
	}
	out.EmailProvider = &v
	return nil
}

func (s *server) loadSettings(ctx context.Context, out *configuration) error {
	settings, err := s.services.Settings.GetAll(ctx)
	if err != nil {
		return err
	}
	out.Settings = make([]settingView, 0, len(settings))
	for key, value := range settings {
		out.Settings = append(out.Settings, viewSetting(key, value))
	}
	sort.Slice(out.Settings, func(i, j int) bool { return out.Settings[i].Key < out.Settings[j].Key })
	return nil
}

func viewBin(b parsing.BinKey) binView {
	return binView{Source: string(b.Source), Resolution: string(b.Resolution), Modifier: string(b.Modifier)}
}

func viewQualityProfile(p model.QualityProfile, formats []model.ProfileFormat, formatNames map[uuid.UUID]string) (qualityProfileView, error) {
	v := qualityProfileView{
		ID: p.ID.String(), Name: p.Name, Domain: p.Domain, Cutoff: viewBin(p.Cutoff), MinSeeders: p.MinSeeders,
		Bins: []binView{}, Indexers: []string{}, Gates: []gateView{}, SizeOverrides: []sizeBandView{}, Formats: []formatScoreView{},
	}
	for _, b := range p.Bins {
		v.Bins = append(v.Bins, viewBin(b))
	}
	for _, id := range p.Indexers {
		v.Indexers = append(v.Indexers, id.String())
	}
	if len(p.Gates) > 0 {
		var gates []struct {
			Name string `json:"name"`
			Tree any    `json:"tree"`
		}
		if err := json.Unmarshal(p.Gates, &gates); err != nil {
			return v, apperrors.Internalf("quality profile %s has undecodable gates: %v", p.ID, err).Op("mcpserver.viewQualityProfile").NotRetryable()
		}
		for _, g := range gates {
			v.Gates = append(v.Gates, gateView{Name: g.Name, Conditions: g.Tree})
		}
	}
	for _, o := range p.SizeOverrides {
		v.SizeOverrides = append(v.SizeOverrides, sizeBandView{
			Domain: p.Domain, Bin: viewBin(o.Bin), Min: o.Min, Preferred: o.Preferred, Max: o.Max,
		})
	}
	for _, f := range formats {
		v.Formats = append(v.Formats, formatScoreView{
			CustomFormat: ref{f.CustomFormatID.String(), formatNames[f.CustomFormatID]}, Weight: f.Weight,
		})
	}
	return v, nil
}

func viewCustomFormat(f model.CustomFormat) (customFormatView, error) {
	conditions, err := decodeJSON(f.Conditions, "custom format", f.ID)
	return customFormatView{ID: f.ID.String(), Name: f.Name, Domain: f.Domain, Conditions: conditions}, err
}

type ruleTargets struct {
	downloaders, libraries, nameTemplates map[uuid.UUID]string
}

func (s *server) ruleTargets(ctx context.Context) (ruleTargets, error) {
	downloaders, err := s.services.Downloaders.List(ctx)
	if err != nil {
		return ruleTargets{}, err
	}
	libraries, err := s.services.Libraries.List(ctx)
	if err != nil {
		return ruleTargets{}, err
	}
	templates, err := s.services.NameTemplates.List(ctx)
	if err != nil {
		return ruleTargets{}, err
	}
	return ruleTargets{
		downloaders:   namesOf(downloaders, func(d model.Downloader) (uuid.UUID, string) { return d.ID, d.Name }),
		libraries:     namesOf(libraries, func(l model.Library) (uuid.UUID, string) { return l.ID, l.Name }),
		nameTemplates: namesOf(templates, func(t model.NameTemplate) (uuid.UUID, string) { return t.ID, t.Name }),
	}, nil
}

func viewRoutingRule(r model.RoutingRule, names ruleTargets) (routingRuleView, error) {
	conditions, err := decodeJSON(r.Conditions, "routing rule", r.ID)
	return routingRuleView{
		ID: r.ID.String(), Name: r.Name, Enabled: r.Enabled, Conditions: conditions,
		Downloader:   refTo(r.DownloaderID, names.downloaders),
		Library:      refTo(r.LibraryID, names.libraries),
		NameTemplate: refTo(r.NameTemplateID, names.nameTemplates),
		SaveTo:       r.SaveTo, Continue: r.Continue,
	}, err
}

func viewNameTemplate(t model.NameTemplate) nameTemplateView {
	return nameTemplateView{
		ID: t.ID.String(), Name: t.Name, Type: t.Type, Template: t.Template, MovieDirTemplate: t.MovieDirTemplate,
		SeriesShowTemplate: t.SeriesShowTemplate, SeriesSeasonTemplate: t.SeriesSeasonTemplate, Default: t.Default,
	}
}

func viewDownloader(d model.Downloader) (downloaderView, error) {
	config, err := decodeJSON(d.ConfigJSON, "downloader", d.ID)
	v := downloaderView{
		ID: d.ID.String(), Name: d.Name, Type: d.Type, Protocol: d.Protocol, URL: d.URL, Username: d.Username,
		HasPassword: d.Password != nil && *d.Password != "", ConfigJSON: config, Enabled: d.Enabled, Default: d.Default,
		PathMappings: []pathMappingView{},
	}
	for _, m := range d.PathMappings {
		v.PathMappings = append(v.PathMappings, pathMappingView{m.DownloaderPath, m.ArrflixPath})
	}
	return v, err
}

func viewLibrary(l model.Library) libraryView {
	return libraryView{ID: l.ID.String(), Name: l.Name, Type: l.Type, RootPath: l.RootPath, Enabled: l.Enabled, Default: l.Default}
}

func viewEmailProvider(p model.EmailProvider) (emailProviderView, error) {
	config, err := decodeJSON(p.ConfigJSON, "email provider", p.ID)
	return emailProviderView{
		Provider: p.Provider, FromAddress: p.FromAddress, FromName: p.FromName, ReplyTo: p.ReplyTo, Host: p.Host,
		Port: p.Port, Security: p.Security, Auth: p.Auth, Username: p.Username,
		HasPassword: p.Password != nil && *p.Password != "", SkipTLSVerify: p.SkipTLSVerify, ConfigJSON: config, Enabled: p.Enabled,
	}, err
}

func viewSetting(key string, value any) settingView {
	v := settingView{Key: key, Set: value != nil && value != ""}
	setting, _ := configmanifest.Lookup(configmanifest.KindSetting)
	if len(setting.SecretFields(key)) > 0 {
		v.Secret = true
		return v
	}
	v.Value = value
	return v
}

func namesOf[T any](items []T, of func(T) (uuid.UUID, string)) map[uuid.UUID]string {
	out := make(map[uuid.UUID]string, len(items))
	for _, item := range items {
		id, name := of(item)
		out[id] = name
	}
	return out
}

func refTo(id *uuid.UUID, names map[uuid.UUID]string) *ref {
	if id == nil {
		return nil
	}
	return &ref{id.String(), names[*id]}
}

// decodeJSON turns a stored JSON column into plain values. json.RawMessage
// itself would be described to the agent as a list of bytes.
func decodeJSON(raw json.RawMessage, what string, id uuid.UUID) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, apperrors.Internalf("%s %s has undecodable JSON: %v", what, id, err).Op("mcpserver.decodeJSON").NotRetryable()
	}
	return v, nil
}
