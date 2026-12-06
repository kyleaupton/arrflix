package configmanifest

import "testing"

func TestManifest_NoTableInTwoClasses(t *testing.T) {
	t.Parallel()
	seen := map[string]Kind{}
	for _, e := range Entities {
		for _, tbl := range e.Tables {
			if prev, ok := seen[tbl]; ok {
				t.Errorf("table %q is owned by both %q and %q", tbl, prev, e.Kind)
			}
			seen[tbl] = e.Kind
		}
	}
	for tbl := range NotConfig {
		if k, ok := seen[tbl]; ok {
			t.Errorf("table %q is classified as not configuration but owned by %q", tbl, k)
		}
		if ExemptTables[tbl] {
			t.Errorf("table %q is both not configuration and exempt", tbl)
		}
	}
	for tbl := range ExemptTables {
		if k, ok := seen[tbl]; ok {
			t.Errorf("table %q is exempt but owned by %q", tbl, k)
		}
	}
}

func TestManifest_KindsUniqueAndComplete(t *testing.T) {
	t.Parallel()
	kinds := map[Kind]bool{}
	for _, e := range Entities {
		if kinds[e.Kind] {
			t.Errorf("entity %q declared twice", e.Kind)
		}
		kinds[e.Kind] = true
		if len(e.Tables) == 0 {
			t.Errorf("entity %q owns no tables", e.Kind)
		}
		if e.Identity == "" {
			t.Errorf("entity %q has no identity", e.Kind)
		}
	}
}
