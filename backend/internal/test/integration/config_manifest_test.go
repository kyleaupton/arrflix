//go:build integration

package integration

import (
	"context"
	"slices"
	"sort"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kyleaupton/arrflix/internal/configmanifest"
	"github.com/kyleaupton/arrflix/internal/test/dbtest"
)

// schemaTables lists every base table in the app schema after migrations.
func schemaTables(t *testing.T, ctx context.Context, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT table_name FROM information_schema.tables
		WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list tables: %v", err)
	}
	return out
}

func unclassifiedTables(tables []string) []string {
	var out []string
	for _, tbl := range tables {
		if !configmanifest.Classified(tbl) {
			out = append(out, tbl)
		}
	}
	sort.Strings(out)
	return out
}

// REQ-ACT-004 — Every configuration table must be classified in the config
// manifest, and an unclassified one must fail a test. Every table the
// migrations create is classified as configuration, not configuration, or
// exempt; a table added without a classification is reported by name.
func TestReqAct004_EveryTableClassified(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.New(t)

	for _, tbl := range unclassifiedTables(schemaTables(t, ctx, pool)) {
		t.Errorf("table %q is not classified in internal/configmanifest: "+
			"add it to an Entity's Tables or to NotConfig", tbl)
	}

	// The check catches a table a migration might add.
	if _, err := pool.Exec(ctx, `CREATE TABLE unclassified_probe (id int)`); err != nil {
		t.Fatalf("create probe table: %v", err)
	}
	if got := unclassifiedTables(schemaTables(t, ctx, pool)); !slices.Contains(got, "unclassified_probe") {
		t.Errorf("unclassified tables = %v, want unclassified_probe reported", got)
	}
}

// REQ-ACT-004 — Every configuration table must be classified in the config
// manifest, and an unclassified one must fail a test. The manifest names no
// table that the schema lacks, so a dropped or renamed table must drop its
// entry rather than leave a stale classification behind.
func TestReqAct004_NoStaleTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.New(t)

	existing := schemaTables(t, ctx, pool)
	stale := []string{}
	for _, tbl := range configmanifest.DeclaredTables() {
		if !slices.Contains(existing, tbl) {
			stale = append(stale, tbl)
		}
	}
	sort.Strings(stale)
	for _, tbl := range stale {
		t.Errorf("config manifest classifies %q, which is not a table in the schema", tbl)
	}
}
