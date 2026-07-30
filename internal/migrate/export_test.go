package migrate

import "testing"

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
