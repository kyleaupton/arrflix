package configmanifest

// SettingType is the value type an app_setting key holds.
type SettingType string

const (
	SettingText SettingType = "text"
	SettingBool SettingType = "bool"
	SettingInt  SettingType = "int"
	SettingJSON SettingType = "json"
)

// SettingSpec declares one app_setting key. Sensitive marks a secret: its value
// is masked on read and redacted from configuration snapshots.
type SettingSpec struct {
	Key       string
	Type      SettingType
	Default   any
	Sensitive bool
}

// Registry is every app_setting key Arrflix reads, with its type and default.
// A key missing from it is rejected on write and treated as secret when
// redacting snapshots.
var Registry = map[string]SettingSpec{
	"site.title": {Key: "site.title", Type: SettingText, Default: "Arrflix"},
	// site.base_url is the public URL Arrflix is reached at (e.g.
	// "https://arrflix.example"). It is the authoritative source for building links
	// in outbound email, such as invite magic links, where there is no browser
	// origin to borrow. Empty by default; when unset, the invite flow falls back to
	// the admin request's Origin and, failing that, doesn't email (the copyable
	// link still works).
	"site.base_url":         {Key: "site.base_url", Type: SettingText, Default: ""},
	"auth.signup_strategy":  {Key: "auth.signup_strategy", Type: SettingText, Default: "invite_only"},
	"requests.max_per_user": {Key: "requests.max_per_user", Type: SettingInt, Default: int64(5)},
	"tmdb.api_key":          {Key: "tmdb.api_key", Type: SettingText, Default: "", Sensitive: true},
	// auth.api_tokens_enabled ("API access") gates every API token. Off refuses
	// every token on every door and refuses creating one; tokens are kept, so
	// turning it back on restores them.
	"auth.api_tokens_enabled": {Key: "auth.api_tokens_enabled", Type: SettingBool, Default: true},
}
