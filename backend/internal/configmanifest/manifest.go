// Package configmanifest is the declared list of what counts as configuration:
// the entities a person sets up to make Arrflix behave the way they want, the
// tables each one owns, and which of their snapshot fields are secret. Every
// other table in the schema is classified here as not configuration, with a
// reason, and an integration test fails on any table that is neither.
//
// The package is pure: it holds declarations and the redaction of snapshots,
// and never touches persistence. Design: specs/patterns/config-manifest.
package configmanifest

// Kind names a configuration entity. History is recorded per entity, and an
// entity can own several tables.
type Kind string

const (
	KindQualityProfile Kind = "quality_profile"
	KindCustomFormat   Kind = "custom_format"
	KindSizeDefaults   Kind = "size_defaults"
	KindTierBindings   Kind = "tier_bindings"
	KindRoutingRule    Kind = "routing_rule"
	KindNameTemplate   Kind = "name_template"
	KindDownloader     Kind = "downloader"
	KindLibrary        Kind = "library"
	KindEmailProvider  Kind = "email_provider"
	KindVAPIDConfig    Kind = "vapid_config"
	KindSetting        Kind = "setting"
)

// Identity says how instances of an entity are told apart.
type Identity string

const (
	// IdentityID is one entity per row of its primary table, keyed by the row id.
	IdentityID Identity = "id"
	// IdentitySingleton is one entity covering the whole table (a grid or set
	// that is saved as a unit).
	IdentitySingleton Identity = "singleton"
	// IdentitySettingKey is one entity per app_setting key; the key is its id.
	IdentitySettingKey Identity = "setting_key"
)

// Entity declares one kind of configuration.
type Entity struct {
	Kind Kind
	// Tables are every table whose rows belong to this entity. The first is the
	// primary table; the rest are saved with it (a downloader's path mappings,
	// a profile's format scores).
	Tables   []string
	Identity Identity
	// Secrets are field names in the entity's snapshot (the JSON shape of its
	// model.* type), not DB columns. Setting secrets depend on the key and are
	// resolved by SecretFields instead.
	Secrets []string
}

// Entities is every configuration entity.
var Entities = []Entity{
	{Kind: KindQualityProfile, Tables: []string{"quality_profile", "quality_profile_format"}, Identity: IdentityID},
	{Kind: KindCustomFormat, Tables: []string{"custom_format"}, Identity: IdentityID},
	{Kind: KindSizeDefaults, Tables: []string{"quality_size_default"}, Identity: IdentitySingleton},
	{Kind: KindTierBindings, Tables: []string{"tier_binding"}, Identity: IdentitySingleton},
	{Kind: KindRoutingRule, Tables: []string{"routing_rule"}, Identity: IdentityID},
	{Kind: KindNameTemplate, Tables: []string{"name_template"}, Identity: IdentityID},
	{Kind: KindDownloader, Tables: []string{"downloader", "path_mapping"}, Identity: IdentityID, Secrets: []string{"password"}},
	{Kind: KindLibrary, Tables: []string{"library"}, Identity: IdentityID},
	{Kind: KindEmailProvider, Tables: []string{"email_provider"}, Identity: IdentityID, Secrets: []string{"password"}},
	{Kind: KindVAPIDConfig, Tables: []string{"vapid_config"}, Identity: IdentityID, Secrets: []string{"privateKey"}},
	{Kind: KindSetting, Tables: []string{"app_setting"}, Identity: IdentitySettingKey},
}

// settingSecretField is the snapshot field holding a setting's value.
const settingSecretField = "value"

// Lookup returns the entity declared for kind.
func Lookup(kind Kind) (Entity, bool) {
	for _, e := range Entities {
		if e.Kind == kind {
			return e, true
		}
	}
	return Entity{}, false
}

// SecretFields returns the snapshot fields of the entity instance id that hold
// secrets. For a setting, id is its key, and the value is secret when the key
// is marked Sensitive. A setting key missing from Registry is treated as
// secret, so an undeclared key is never recorded in the clear.
func (e Entity) SecretFields(id string) []string {
	if e.Identity != IdentitySettingKey {
		return e.Secrets
	}
	spec, ok := Registry[id]
	if !ok || spec.Sensitive {
		return []string{settingSecretField}
	}
	return nil
}

// NotConfigReason says why a table is not configuration.
type NotConfigReason string

const (
	// ReasonPeople is instance data about who uses this server, and with what
	// access, rather than how it behaves.
	ReasonPeople NotConfigReason = "people"
	// ReasonState is what Arrflix has done by running.
	ReasonState NotConfigReason = "state"
	// ReasonCache is data fetched from upstream and kept to avoid refetching.
	ReasonCache NotConfigReason = "cache"
)

// NotConfig classifies every table that is not configuration.
var NotConfig = map[string]NotConfigReason{
	"app_user":                ReasonPeople,
	"role":                    ReasonPeople,
	"permission":              ReasonPeople,
	"permission_grant":        ReasonPeople,
	"user_role":               ReasonPeople,
	"user_invite":             ReasonPeople,
	"user_session":            ReasonPeople,
	"api_token":               ReasonPeople,
	"user_identity":           ReasonPeople,
	"notification_preference": ReasonPeople,
	"push_subscription":       ReasonPeople,

	"media_item":                   ReasonState,
	"media_item_external_id":       ReasonState,
	"media_season":                 ReasonState,
	"media_episode":                ReasonState,
	"file":                         ReasonState,
	"file_import":                  ReasonState,
	"file_origin":                  ReasonState,
	"file_state":                   ReasonState,
	"want":                         ReasonState,
	"want_release_exclusion":       ReasonState,
	"tracking":                     ReasonState,
	"tracking_requester":           ReasonState,
	"request":                      ReasonState,
	"download_job":                 ReasonState,
	"download_job_event":           ReasonState,
	"download_job_want":            ReasonState,
	"import_task":                  ReasonState,
	"import_task_event":            ReasonState,
	"match_decision":               ReasonState,
	"proposal":                     ReasonState,
	"proposal_want":                ReasonState,
	"notification_outbox":          ReasonState,
	"notification_episode_pending": ReasonState,
	"activity_event":               ReasonState,
	"activity_event_subject":       ReasonState,
	"indexer_search_outcome":       ReasonState,
	"search_run":                   ReasonState,
	"search_run_release":           ReasonState,

	"api_cache":             ReasonCache,
	"media_metadata_source": ReasonCache,
}

// ExemptTables are tables outside the app's data model entirely.
var ExemptTables = map[string]bool{
	// golang-migrate's bookkeeping table.
	"schema_migrations": true,
}

// ConfigTables maps every table owned by a configuration entity to its entity.
func ConfigTables() map[string]Kind {
	out := make(map[string]Kind)
	for _, e := range Entities {
		for _, t := range e.Tables {
			out[t] = e.Kind
		}
	}
	return out
}

// Classified reports whether table is declared as configuration, as not
// configuration, or exempt.
func Classified(table string) bool {
	if _, ok := ConfigTables()[table]; ok {
		return true
	}
	if _, ok := NotConfig[table]; ok {
		return true
	}
	return ExemptTables[table]
}

// DeclaredTables returns every table the manifest names, in any class.
func DeclaredTables() []string {
	var out []string
	for t := range ConfigTables() {
		out = append(out, t)
	}
	for t := range NotConfig {
		out = append(out, t)
	}
	for t := range ExemptTables {
		out = append(out, t)
	}
	return out
}
