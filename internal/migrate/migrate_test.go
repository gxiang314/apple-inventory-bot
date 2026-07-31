package migrate

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// Every test gets its own uniquely-named shared-cache in-memory database.
// Nothing here ever touches disk — see TestNoFilesOnDisk in internal/store and
// TestMigrateWritesNoFiles below.
func openMem(t *testing.T, name string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	t.Cleanup(func() {
		if raw, err := db.DB(); err == nil {
			_ = raw.Close()
		}
	})
	return db
}

func tables(t *testing.T, db *gorm.DB) map[string]bool {
	t.Helper()
	var names []string
	if err := db.Raw(`SELECT name FROM sqlite_master WHERE type = 'table'`).Scan(&names).Error; err != nil {
		t.Fatalf("list tables: %v", err)
	}
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

func TestApplyFresh(t *testing.T) {
	t.Run("an empty database gets every migration in ascending order", func(t *testing.T) {
		// Given a genuinely empty database
		db := openMem(t, t.Name())

		// When migrations are applied
		applied, err := Apply(context.Background(), db)
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}

		// Then every embedded migration ran, in ascending version order
		want := versions(t)
		if !reflect.DeepEqual(applied, want) {
			t.Errorf("applied = %v, want %v", applied, want)
		}
		if len(want) < 2 {
			t.Fatalf("expected at least two migration files, got %v", want)
		}

		// And the schema the store needs exists
		got := tables(t, db)
		for _, name := range []string{"price_history", "listing", "rule", "meta", "schema_migrations"} {
			if !got[name] {
				t.Errorf("table %s missing after Apply", name)
			}
		}
	})

	t.Run("a second Apply is a no-op", func(t *testing.T) {
		// Given an already-migrated database
		db := openMem(t, t.Name())
		if _, err := Apply(context.Background(), db); err != nil {
			t.Fatal(err)
		}

		// When Apply runs again, as it would on the next restart
		applied, err := Apply(context.Background(), db)
		if err != nil {
			t.Fatalf("second Apply: %v", err)
		}

		// Then nothing was applied
		if len(applied) != 0 {
			t.Errorf("second Apply = %v, want none", applied)
		}
	})
}

func TestCPUMigrationWidensSpecKeys(t *testing.T) {
	// 0004 rewrites spec_key from model|screen|mem|disk to model|cpu|screen|mem|disk.
	// Existing price history is keyed by the old shape, so if the rewrite is
	// wrong those observations are still on disk but unreachable: the 90-day
	// band reports "not enough samples" for a spec watched for months.
	seed := func(t *testing.T, db *gorm.DB) {
		t.Helper()
		if _, err := apply(context.Background(), db, upTo(t, 3)); err != nil {
			t.Fatalf("migrate to 0003: %v", err)
		}
		for _, row := range []struct {
			part, key string
			price     float64
		}{
			{"A1", "macbookpro|14inch|24gb|1tb", 45000},
			{"A2", "display|27inch||", 15000},
		} {
			err := db.Exec(
				`INSERT INTO price_history (part_number, spec_key, price, seen_at) VALUES (?, ?, ?, 1)`,
				row.part, row.key, row.price).Error
			if err != nil {
				t.Fatalf("seed history: %v", err)
			}
			err = db.Exec(
				`INSERT INTO listing (part_number, spec_key, title, price, url, first_seen, last_seen, miss_count)
				 VALUES (?, ?, '', ?, '', 1, 1, 0)`, row.part, row.key, row.price).Error
			if err != nil {
				t.Fatalf("seed listing: %v", err)
			}
		}
	}

	specKeys := func(t *testing.T, db *gorm.DB, table string) []string {
		t.Helper()
		var got []string
		if err := db.Raw(`SELECT spec_key FROM ` + table + ` ORDER BY part_number`).Scan(&got).Error; err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		return got
	}

	t.Run("existing history keys gain an empty cpu segment in second position", func(t *testing.T) {
		// Given a database carrying four-segment keys from before cpu existed
		db := openMem(t, t.Name())
		seed(t, db)

		// When the cpu migration runs
		if _, err := Apply(context.Background(), db); err != nil {
			t.Fatalf("Apply: %v", err)
		}

		// Then every key is widened in place, keeping the rows addressable
		want := []string{"macbookpro||14inch|24gb|1tb", "display||27inch||"}
		for _, table := range []string{"price_history", "listing"} {
			if got := specKeys(t, db, table); !reflect.DeepEqual(got, want) {
				t.Errorf("%s spec_key = %v, want %v", table, got, want)
			}
		}
	})

	t.Run("no price observation is lost", func(t *testing.T) {
		// Given the same pre-cpu database
		db := openMem(t, t.Name())
		seed(t, db)

		// When migrated
		if _, err := Apply(context.Background(), db); err != nil {
			t.Fatalf("Apply: %v", err)
		}

		// Then the rows are rewritten, never deleted
		var n int64
		if err := db.Raw(`SELECT count(*) FROM price_history`).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		if n != 2 {
			t.Errorf("price_history has %d rows after migration, want 2", n)
		}
	})

	t.Run("keys already carrying a cpu segment are left alone", func(t *testing.T) {
		// Given a database migrated once
		db := openMem(t, t.Name())
		seed(t, db)
		if _, err := Apply(context.Background(), db); err != nil {
			t.Fatalf("first Apply: %v", err)
		}
		before := specKeys(t, db, "price_history")

		// When the widening statements run a second time. The ALTER is skipped:
		// adding a column is inherently once-only, and it is the UPDATEs whose
		// guard this test is about.
		for _, stmt := range widenStatements(t) {
			if err := db.Exec(stmt).Error; err != nil {
				t.Fatalf("rerun widen statement: %v", err)
			}
		}

		// Then five-segment keys are not widened again
		if after := specKeys(t, db, "price_history"); !reflect.DeepEqual(after, before) {
			t.Errorf("rerun changed spec_keys: %v -> %v", before, after)
		}
	})
}

func TestBaseline(t *testing.T) {
	t.Run("a legacy database with the current tables but no schema_migrations is baselined without recreating them", func(t *testing.T) {
		// Given a deployed database created by the old CREATE TABLE IF NOT EXISTS
		// path: the tables exist, hold data, and there is no schema_migrations.
		db := openMem(t, t.Name())
		legacySchema(t, db)
		if err := db.Exec(
			`INSERT INTO price_history (part_number, spec_key, price, seen_at) VALUES ('MX1', 'k1', 1000, 42)`,
		).Error; err != nil {
			t.Fatal(err)
		}
		// No meta row is seeded: meta arrived with 0002, which a deployed
		// database has never run. It must be created by this very Apply.

		// When migrations run for the first time against it
		applied, err := Apply(context.Background(), db)
		if err != nil {
			t.Fatalf("Apply against legacy database: %v", err)
		}

		// Then the migrations that created the current schema were not run
		for _, v := range applied {
			if v <= baselineVersion {
				t.Errorf("Apply re-ran baselined migration %d against a legacy database", v)
			}
		}

		// And they are recorded as applied all the same, so a later run is a no-op
		if !reflect.DeepEqual(recorded(t, db), versions(t)) {
			t.Errorf("recorded = %v, want every version %v", recorded(t, db), versions(t))
		}

		// And the existing data survived
		var n int64
		if err := db.Raw(`SELECT COUNT(*) FROM price_history WHERE part_number = 'MX1'`).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("price_history rows = %d, want 1 — baselining must not drop deployed data", n)
		}

		// And the tables from migrations past the baseline were genuinely created,
		// rather than assumed to exist.
		got := tables(t, db)
		for _, name := range []string{"rule", "meta"} {
			if !got[name] {
				t.Errorf("table %s missing: a baselined upgrade must still run newer migrations", name)
			}
		}
	})

	t.Run("an empty database is not baselined", func(t *testing.T) {
		// Given an empty database
		db := openMem(t, t.Name())

		// When Apply runs
		applied, err := Apply(context.Background(), db)
		if err != nil {
			t.Fatal(err)
		}

		// Then migration 0001 really ran rather than being assumed
		if len(applied) == 0 || applied[0] != 1 {
			t.Fatalf("applied = %v, want it to start at 1 on a fresh database", applied)
		}
	})
}

func TestFailedMigrationRollsBack(t *testing.T) {
	t.Run("a migration that fails leaves no partial schema and records no version", func(t *testing.T) {
		// Given a migrated database and one extra migration whose second statement
		// is invalid
		db := openMem(t, t.Name())
		if _, err := Apply(context.Background(), db); err != nil {
			t.Fatal(err)
		}
		bad := []migration{{
			version: 9999,
			sql:     "CREATE TABLE half_built (id INTEGER);\nTHIS IS NOT SQL;\n",
		}}

		// When it is applied
		if _, err := apply(context.Background(), db, bad); err == nil {
			t.Fatal("apply: want error from an invalid migration")
		}

		// Then its own transaction rolled back — no table, no recorded version
		if tables(t, db)["half_built"] {
			t.Error("half_built exists — the failed migration was not rolled back")
		}
		for _, v := range recorded(t, db) {
			if v == 9999 {
				t.Error("version 9999 recorded despite the migration failing")
			}
		}
	})
}

func TestOrdering(t *testing.T) {
	t.Run("versions are ascending regardless of the order the files are read in", func(t *testing.T) {
		// Given the embedded migrations loaded in reverse filename order
		all, err := load()
		if err != nil {
			t.Fatal(err)
		}
		shuffled := make([]migration, len(all))
		for i, m := range all {
			shuffled[len(all)-1-i] = m
		}

		// When they are applied to an empty database
		db := openMem(t, t.Name())
		applied, err := apply(context.Background(), db, shuffled)
		if err != nil {
			t.Fatalf("apply: %v", err)
		}

		// Then they still ran in ascending version order
		for i := 1; i < len(applied); i++ {
			if applied[i] <= applied[i-1] {
				t.Fatalf("applied = %v, want strictly ascending", applied)
			}
		}
		if !reflect.DeepEqual(applied, versions(t)) {
			t.Errorf("applied = %v, want %v", applied, versions(t))
		}
	})
}

// TestMigrateWritesNoFiles is the package-local half of the hard constraint:
// migrating must never create a database file.
func TestMigrateWritesNoFiles(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]bool{}
	walk(t, wd, before)

	db := openMem(t, t.Name())
	legacySchema(t, db)
	if _, err := Apply(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	fresh := openMem(t, t.Name()+"-fresh")
	if _, err := Apply(context.Background(), fresh); err != nil {
		t.Fatal(err)
	}

	after := map[string]bool{}
	walk(t, wd, after)
	for p := range after {
		if !before[p] {
			t.Errorf("new file appeared on disk: %s — migrations must stay in memory", p)
		}
	}
	for p := range after {
		switch strings.ToLower(filepath.Ext(p)) {
		case ".db", ".sqlite", ".sqlite3":
			t.Errorf("database file on disk: %s", p)
		}
	}
}

func walk(t *testing.T, root string, into map[string]bool) {
	t.Helper()
	if err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			into[p] = true
		}
		return nil
	}); err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}

func recorded(t *testing.T, db *gorm.DB) []int {
	t.Helper()
	var out []int
	if err := db.Raw(`SELECT version FROM schema_migrations ORDER BY version`).Scan(&out).Error; err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	return out
}

// legacySchema recreates by hand what an ACTUALLY DEPLOYED database looks like.
//
// Only price_history and listing ever shipped — the rule and meta tables were
// added after the last release, so a real upgrade target does not have them and
// migration 0002 must genuinely run against it. A fixture that includes them
// would let a baseline that skips 0002 pass while leaving a live deployment with
// no rule table at all.
func legacySchema(t *testing.T, db *gorm.DB) {
	t.Helper()
	stmts := []string{
		`CREATE TABLE price_history (
			part_number TEXT NOT NULL, spec_key TEXT NOT NULL,
			price REAL NOT NULL, seen_at INTEGER NOT NULL)`,
		`CREATE INDEX idx_history_spec_seen ON price_history (spec_key, seen_at)`,
		`CREATE TABLE listing (
			part_number TEXT PRIMARY KEY, spec_key TEXT NOT NULL, title TEXT NOT NULL,
			price REAL NOT NULL, url TEXT NOT NULL, was_deal INTEGER NOT NULL DEFAULT 0,
			first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL,
			miss_count INTEGER NOT NULL DEFAULT 0, delisted_at INTEGER)`,
		`CREATE INDEX idx_listing_active ON listing (delisted_at, miss_count)`,
	}
	for _, s := range stmts {
		if err := db.Exec(s).Error; err != nil {
			t.Fatalf("legacy schema: %v", err)
		}
	}
}

// A legacy database must end up with the tables from every migration past the
// baseline, not merely keep its own. Losing the rule table is a silent upgrade
// failure: the price history survives, so the upgrade looks successful, and then
// every rule operation fails at runtime.
func TestBaselineStillRunsNewerMigrations(t *testing.T) {
	// Given a database as actually deployed: 0001's tables, no ledger
	db := openMem(t, t.Name())
	legacySchema(t, db)

	// And a row of real price history in it
	if err := db.Exec(
		`INSERT INTO price_history VALUES ('P1','spec',1000,unixepoch('now'))`).Error; err != nil {
		t.Fatalf("seed history: %v", err)
	}

	// When the migrations are applied
	applied, err := Apply(context.Background(), db)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}

	// Then 0001 was baselined and everything after it genuinely ran
	if len(applied) == 0 || applied[0] != 2 {
		t.Errorf("applied = %v, want it to start at 2: 0001 baselined, the rest run", applied)
	}
	for _, v := range applied {
		if v == 1 {
			t.Errorf("applied = %v: the baselined 0001 must not re-run against its own tables", applied)
		}
	}
	for _, table := range []string{"rule", "meta"} {
		ok, err := hasTable(db, table)
		if err != nil {
			t.Fatalf("has table %s: %v", table, err)
		}
		if !ok {
			t.Errorf("%q was never created; the upgrade would fail at runtime", table)
		}
	}

	// And the pre-existing history is untouched
	var n int64
	if err := db.Raw(`SELECT COUNT(*) FROM price_history`).Scan(&n).Error; err != nil {
		t.Fatalf("count history: %v", err)
	}
	if n != 1 {
		t.Errorf("price history rows = %d, want 1 — the upgrade lost data", n)
	}
}
