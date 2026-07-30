package command

import (
	"strings"
	"testing"
)

// TestSetRefusesRename pins that /watch set cannot change a rule's name.
// PutRule upserts by name, so applying a rename would insert a second rule
// under the new name and leave the old row alerting alongside it.
func TestSetRefusesRename(t *testing.T) {
	e := newExecutor(t)
	run(t, e, "/watch add name=old model=macbookpro expect=50000")

	// When the owner tries to rename it via set
	reply := runReply(t, e, "/watch set old name=new")

	// Then the change is refused with the workaround named
	if !strings.Contains(reply, "Rejected") || !strings.Contains(reply, "/watch rm") {
		t.Errorf("rename should be rejected pointing at rm+add, got %q", reply)
	}

	// And exactly the original rule remains
	list := run(t, e, "/watch list")
	if !strings.Contains(list, "old") || strings.Contains(list, "new") {
		t.Errorf("rule set changed despite the rejection:\n%s", list)
	}
	if !strings.Contains(list, "1 rule") {
		t.Errorf("want exactly one rule after a rejected rename:\n%s", list)
	}
}

// TestChatValuesAreNormalizedLikeYAML pins that filter values typed in chat get
// the same lowercasing the YAML loader applies. Product dimensions are always
// lowercase and the match is exact, so a rule stored as "MacBookPro" would
// silently never fire — the dead-rule failure this package exists to prevent.
func TestChatValuesAreNormalizedLikeYAML(t *testing.T) {
	e := newExecutor(t)

	run(t, e, "/watch add name=x model=MacBookPro screen=14Inch mem=16GB,32GB disk=1TB expect=50000")
	list := run(t, e, "/watch list")
	for _, want := range []string{"model=macbookpro", "screen=14inch", "mem=16gb,32gb", "disk=1tb"} {
		if !strings.Contains(list, want) {
			t.Errorf("add: list should show normalized %q:\n%s", want, list)
		}
	}

	// And set normalizes the same way
	run(t, e, "/watch set x mem=48GB")
	list = run(t, e, "/watch list")
	if !strings.Contains(list, "mem=48gb") {
		t.Errorf("set: list should show normalized mem=48gb:\n%s", list)
	}
}

// TestKeywordsKeepTheirCase pins the deliberate exception: keywords match
// against titles, which are case- and language-sensitive, so they are stored
// verbatim — same as the YAML path.
func TestKeywordsKeepTheirCase(t *testing.T) {
	e := newExecutor(t)
	run(t, e, "/watch add name=y keywords=Neo")
	list := run(t, e, "/watch list")
	if !strings.Contains(list, "keywords=Neo") {
		t.Errorf("keywords should keep their case:\n%s", list)
	}
}
