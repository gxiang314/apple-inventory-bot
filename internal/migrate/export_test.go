package migrate

import (
	"strings"
	"testing"
)

// upTo returns the embedded migrations with version <= max, so a test can build
// a database as it stood before a later migration and then migrate it forward.
func upTo(t *testing.T, max int) []migration {
	t.Helper()
	all, err := load()
	if err != nil {
		t.Fatalf("read embedded migrations: %v", err)
	}
	var out []migration
	for _, m := range all {
		if m.version <= max {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no migrations at or below version %d", max)
	}
	return out
}

// widenStatements returns the UPDATE statements from the cpu migration: the
// ones that rewrite spec_key, excluding the ALTER that adds the column.
//
// They are extracted from the real embedded file rather than restated here, so
// a test asserting the rewrite is idempotent cannot pass against a copy while
// the shipped migration says something else.
func widenStatements(t *testing.T) []string {
	t.Helper()
	all, err := load()
	if err != nil {
		t.Fatalf("read embedded migrations: %v", err)
	}
	var body string
	for _, m := range all {
		if m.version == 4 {
			body = m.sql
		}
	}
	if body == "" {
		t.Fatal("migration 0004 not found")
	}
	// Comment lines are dropped before splitting: a statement in this file is
	// preceded by its rationale, so "starts with UPDATE" would miss it.
	var sql []string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			sql = append(sql, line)
		}
	}
	var out []string
	for _, stmt := range strings.Split(strings.Join(sql, "\n"), ";") {
		if s := strings.TrimSpace(stmt); strings.HasPrefix(strings.ToUpper(s), "UPDATE") {
			out = append(out, s)
		}
	}
	if len(out) != 2 {
		t.Fatalf("got %d UPDATE statements in 0004, want 2 (price_history and listing)", len(out))
	}
	return out
}

// versions lists every embedded migration version in ascending order.
//
// It lives in a test file because only tests need it, and it takes *testing.T so
// a failure to read the embedded files is a loud test failure rather than a
// silent nil. The production version returned nil on error, which made an
// assertion like `DeepEqual(applied, Versions())` compare nil to nil and pass
// against a broken embed — the one case it most needed to catch.
func versions(t *testing.T) []int {
	t.Helper()
	all, err := load()
	if err != nil {
		t.Fatalf("read embedded migrations: %v", err)
	}
	if len(all) == 0 {
		t.Fatal("no embedded migrations found: the go:embed pattern is not matching")
	}
	out := make([]int, len(all))
	for i, m := range all {
		out[i] = m.version
	}
	return out
}
