package authz

import (
	"slices"
	"testing"

	"github.com/kyleaupton/arrflix/internal/model"
)

// TestReqToken002_EveryKeyHasAccess — REQ-TOKEN-002 — A token can do only what
// both its user and its preset allow. Presets are built from each key's
// read/write label, so a catalog key without one would silently fall out of
// every preset; this fails when any key in AllKeys is unlabelled.
func TestReqToken002_EveryKeyHasAccess(t *testing.T) {
	t.Parallel()
	for _, k := range AllKeys() {
		if _, ok := AccessOf(k); !ok {
			t.Errorf("key %q has no read/write label", k)
		}
	}
}

func TestPresetKeys(t *testing.T) {
	t.Parallel()

	ro, ok := PresetKeys(model.APITokenPresetReadOnly)
	if !ok {
		t.Fatal("read_only is not a preset")
	}
	var got []string
	for k := range ro {
		got = append(got, k)
	}
	slices.Sort(got)
	want := []string{
		ActivityRead, AdminDownloadersRead, AdminIndexersRead, AdminRulesRead, AdminSettingsRead,
		HygieneRead, JobsRead, LibraryRead, RequestViewAny, RequestViewOwn,
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("read_only = %v, want %v", got, want)
	}

	full, ok := PresetKeys(model.APITokenPresetFull)
	if !ok {
		t.Fatal("full is not a preset")
	}
	if full[APITokensManageOwn] || full[APITokensManageAny] {
		t.Error("full includes api_tokens.manage.*")
	}
	if len(full) != len(AllKeys())-2 {
		t.Errorf("full has %d keys, want every key but the two token-management keys (%d)", len(full), len(AllKeys())-2)
	}

	if _, ok := PresetKeys("everything"); ok {
		t.Error("an undeclared preset resolved")
	}
}

// TestPresetKeys_Rules: the rules preset is every read key plus
// admin.rules.write, and no other write key. The write side is computed from
// the labels, so a new write key can't slip in unnoticed.
func TestPresetKeys_Rules(t *testing.T) {
	t.Parallel()

	rules, ok := PresetKeys(model.APITokenPresetRules)
	if !ok {
		t.Fatal("rules is not a preset")
	}
	for _, k := range AllKeys() {
		a, _ := AccessOf(k)
		switch {
		case a == AccessRead && !rules[k]:
			t.Errorf("rules is missing read key %q", k)
		case a == AccessWrite && k == AdminRulesWrite && !rules[k]:
			t.Errorf("rules is missing %q", k)
		case a == AccessWrite && k != AdminRulesWrite && rules[k]:
			t.Errorf("rules holds write key %q", k)
		}
	}
	for k := range rules {
		if !slices.Contains(AllKeys(), k) {
			t.Errorf("rules holds %q, which is not a catalog key", k)
		}
	}
}

// TestPresetKeys_NoTokenManagement: no preset may manage tokens.
func TestPresetKeys_NoTokenManagement(t *testing.T) {
	t.Parallel()
	for _, p := range []model.APITokenPreset{model.APITokenPresetReadOnly, model.APITokenPresetRules, model.APITokenPresetFull} {
		keys, ok := PresetKeys(p)
		if !ok {
			t.Fatalf("%s is not a preset", p)
		}
		if keys[APITokensManageOwn] || keys[APITokensManageAny] {
			t.Errorf("%s includes api_tokens.manage.*", p)
		}
	}
}
