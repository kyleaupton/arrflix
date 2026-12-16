package authz

import (
	"strings"

	"github.com/kyleaupton/arrflix/internal/model"
)

// Access labels a key as reading state or changing it. Token presets are built
// from these labels, so every key in AllKeys must carry one
// (TestEveryKeyHasAccess).
type Access int

const (
	AccessRead Access = iota + 1
	AccessWrite
)

// flatAccess labels each flat key.
var flatAccess = map[string]Access{
	LibraryRead:            AccessRead,
	LibraryWrite:           AccessWrite,
	LibraryScan:            AccessWrite,
	MediaWrite:             AccessWrite,
	RequestCancelOwn:       AccessWrite,
	RequestCancelAny:       AccessWrite,
	RequestViewOwn:         AccessRead,
	RequestViewAny:         AccessRead,
	TrackingCreateOwn:      AccessWrite,
	TrackingCreateAny:      AccessWrite,
	TrackingCancelOwn:      AccessWrite,
	TrackingCancelAny:      AccessWrite,
	JobsRead:               AccessRead,
	JobsManage:             AccessWrite,
	HygieneRead:            AccessRead,
	HygieneResolve:         AccessWrite,
	AdminUsersManage:       AccessWrite,
	AdminSettingsRead:      AccessRead,
	AdminSettingsWrite:     AccessWrite,
	AdminRulesRead:         AccessRead,
	AdminRulesWrite:        AccessWrite,
	AdminIndexersRead:      AccessRead,
	AdminIndexersManage:    AccessWrite,
	AdminDownloadersRead:   AccessRead,
	AdminDownloadersManage: AccessWrite,
	ActivityRead:           AccessRead,
	APITokensManageOwn:     AccessWrite,
	APITokensManageAny:     AccessWrite,
}

// familyAccess labels each parameterized family by its key prefix.
var familyAccess = map[string]Access{
	"requests.create:":       AccessWrite,
	"requests.auto_approve:": AccessWrite,
	"requests.approve:":      AccessWrite,
	"requests.deny:":         AccessWrite,
}

// AccessOf returns key's label. false means the key is unlabelled, which for a
// catalog key is a bug the unit test catches.
func AccessOf(key string) (Access, bool) {
	if a, ok := flatAccess[key]; ok {
		return a, true
	}
	for prefix, a := range familyAccess {
		if strings.HasPrefix(key, prefix) {
			return a, true
		}
	}
	return 0, false
}

// tokenManageKeys are never in any preset: a token must not be able to mint a
// replacement for itself or keep one alive.
var tokenManageKeys = map[string]bool{APITokensManageOwn: true, APITokensManageAny: true}

// PresetKeys returns the keys a token of preset p may use:
//   - read_only: every read key;
//   - rules: every read key plus admin.rules.write;
//   - full: every key except api_tokens.manage.*.
//
// The sets are resolved from AllKeys on each call, so a new key joins the right
// preset by its label. false means p is not a preset.
func PresetKeys(p model.APITokenPreset) (map[string]bool, bool) {
	out := make(map[string]bool)
	switch p {
	case model.APITokenPresetReadOnly, model.APITokenPresetRules:
		for _, k := range AllKeys() {
			if a, _ := AccessOf(k); a == AccessRead {
				out[k] = true
			}
		}
		if p == model.APITokenPresetRules {
			out[AdminRulesWrite] = true
		}
	case model.APITokenPresetFull:
		for _, k := range AllKeys() {
			if !tokenManageKeys[k] {
				out[k] = true
			}
		}
	default:
		return nil, false
	}
	return out, true
}
