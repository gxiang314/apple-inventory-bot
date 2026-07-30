// Package migrate applies versioned, ordered, forward-only schema migrations.
//
// The migrations are plain SQL files under sql/, embedded into the binary and
// named NNNN_description.sql. The number is the version; it is what gets
// recorded in schema_migrations and what defines the order. Plain SQL is the
// point: a schema change shows up in a diff as the exact statements that will
// run against production, and it can do things a struct-derived migration
// cannot — add a column with a default, tighten a constraint, backfill data.
package migrate

import (
	"context"
	"embed"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

//go:embed sql/*.sql
var files embed.FS

// baselineVersion is the highest migration whose tables an ALREADY-DEPLOYED
// database is guaranteed to have. Such a database was created by the old
// `CREATE TABLE IF NOT EXISTS` schema and has no schema_migrations table, so
// Apply marks everything up to here as applied instead of running it.
//
// It is 1, not 2, because only 0001's tables (price_history, listing) ever
// shipped. The rule and meta tables in 0002 were added after the last release,
// so a real deployed database does not have them and 0002 must actually run.
// Setting this to 2 leaves such a database with no rule table at all: the
// upgrade appears to succeed, the price history survives, and then every rule
// operation fails at runtime.
//
// This number describes history, not the current schema. A migration added
// later must never be folded into it — doing so tells the next upgrade that
// tables it has never seen already exist.
const baselineVersion = 1

// migration is one embedded SQL file.
type migration struct {
	version int
	name    string
	sql     string
}

// load reads the embedded migrations, sorted ascending by version.
func load() ([]migration, error) {
	entries, err := files.ReadDir("sql")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var out []migration
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".sql") {
			continue
		}
		num, _, ok := strings.Cut(name, "_")
		if !ok {
			return nil, fmt.Errorf("migration %s: want NNNN_description.sql", name)
		}
		v, err := strconv.Atoi(num)
		if err != nil {
			return nil, fmt.Errorf("migration %s: bad version: %w", name, err)
		}
		body, err := files.ReadFile(path.Join("sql", name))
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", name, err)
		}
		out = append(out, migration{version: v, name: name, sql: string(body)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// Apply runs every embedded migration the database has not recorded yet, in
// ascending version order, each in its own transaction, and returns the
// versions it applied. A second call applies nothing.
func Apply(ctx context.Context, db *gorm.DB) ([]int, error) {
	all, err := load()
	if err != nil {
		return nil, err
	}
	return apply(ctx, db, all)
}

// apply is Apply over an explicit migration list, so tests can feed it a
// deliberately broken migration or a shuffled one.
func apply(ctx context.Context, db *gorm.DB, all []migration) ([]int, error) {
	db = db.WithContext(ctx)

	ordered := make([]migration, len(all))
	copy(ordered, all)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].version < ordered[j].version })

	fresh, err := ensureLedger(db)
	if err != nil {
		return nil, err
	}
	if fresh {
		if err := baseline(db, ordered); err != nil {
			return nil, err
		}
	}

	done, err := appliedVersions(db)
	if err != nil {
		return nil, err
	}

	var applied []int
	for _, m := range ordered {
		if done[m.version] {
			continue
		}
		if err := runOne(db, m); err != nil {
			return applied, err
		}
		applied = append(applied, m.version)
	}
	return applied, nil
}

// ensureLedger creates schema_migrations if it is missing, reporting whether it
// had to. A missing ledger means this database has never been migrated, which
// is what triggers the baseline check.
func ensureLedger(db *gorm.DB) (created bool, err error) {
	exists, err := hasTable(db, "schema_migrations")
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	if err := db.Exec(
		`CREATE TABLE schema_migrations (
		     version    INTEGER PRIMARY KEY,
		     applied_at INTEGER NOT NULL
		 )`).Error; err != nil {
		return false, fmt.Errorf("create schema_migrations: %w", err)
	}
	return true, nil
}

// baseline marks the migrations that built the current schema as applied,
// without running them, when the database already has that schema.
//
// The tell is price_history: it existed in the very first deployed schema and
// has never been renamed, so its presence in a database with no ledger means a
// live deployment predating migrations — one that already holds price history
// nobody wants to lose. A genuinely empty database has no price_history and is
// migrated from 0001.
func baseline(db *gorm.DB, ordered []migration) error {
	legacy, err := hasTable(db, "price_history")
	if err != nil {
		return err
	}
	if !legacy {
		return nil
	}
	for _, m := range ordered {
		if m.version > baselineVersion {
			continue
		}
		if err := record(db, m.version); err != nil {
			return fmt.Errorf("baseline %s: %w", m.name, err)
		}
	}
	return nil
}

func hasTable(db *gorm.DB, name string) (bool, error) {
	var n int64
	err := db.Raw(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name,
	).Scan(&n).Error
	if err != nil {
		return false, fmt.Errorf("look for table %s: %w", name, err)
	}
	return n > 0, nil
}

func appliedVersions(db *gorm.DB) (map[int]bool, error) {
	var versions []int
	if err := db.Raw(`SELECT version FROM schema_migrations`).Scan(&versions).Error; err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	done := make(map[int]bool, len(versions))
	for _, v := range versions {
		done[v] = true
	}
	return done, nil
}

// runOne applies one migration and records its version in the same
// transaction, so a failure half-way through leaves neither the partial schema
// nor the claim that it was applied.
func runOne(db *gorm.DB, m migration) error {
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(m.sql).Error; err != nil {
			return err
		}
		return record(tx, m.version)
	})
	if err != nil {
		return fmt.Errorf("apply migration %s: %w", m.name, err)
	}
	return nil
}

func record(db *gorm.DB, version int) error {
	return db.Exec(
		`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
		version, time.Now().Unix()).Error
}
