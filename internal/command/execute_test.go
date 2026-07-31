package command

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
	"github.com/gxiang314/apple-inventory-bot/internal/store"
)

// newExecutor builds an Executor over a fresh in-memory database, unique to the
// calling test. Nothing in this package ever touches the disk.
func newExecutor(t *testing.T, seed ...config.Rule) *Executor {
	t.Helper()
	st, err := store.Open(store.OpenMemory(t.Name()))
	if err != nil {
		t.Fatalf("opening in-memory store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return &Executor{Store: st, Seed: seed}
}

// run parses and executes one message, failing the test if either step errors.
func run(t *testing.T, e *Executor, text string) string {
	t.Helper()
	cmd, err := Parse(text)
	if err != nil {
		t.Fatalf("Parse(%q): %v", text, err)
	}
	reply, err := e.Execute(context.Background(), cmd)
	if err != nil {
		t.Fatalf("Execute(%q): %v", text, err)
	}
	return reply
}

// runErr parses and executes, expecting execution to report a problem to the
// user. Rejections are replies, not Go errors, so the reply text is returned.
func runReply(t *testing.T, e *Executor, text string) string {
	t.Helper()
	cmd, err := Parse(text)
	if err != nil {
		t.Fatalf("Parse(%q): %v", text, err)
	}
	reply, err := e.Execute(context.Background(), cmd)
	if err != nil {
		t.Fatalf("Execute(%q) returned a Go error %v, want a reply explaining the problem", text, err)
	}
	return reply
}

func TestAddThenListShowsTheRule(t *testing.T) {
	// Given an empty rule store
	e := newExecutor(t)
	// When a rule is added
	added := run(t, e, "/watch add name=air model=macbookair mem=8gb,16gb expect=20000 under=10")
	// Then the reply confirms it and a later list shows it with its filters
	if !strings.Contains(added, "air") {
		t.Errorf("add reply %q does not name the rule", added)
	}
	listed := run(t, e, "/watch list")
	for _, want := range []string{"air", "macbookair", "8gb", "16gb", "20000"} {
		if !strings.Contains(listed, want) {
			t.Errorf("list reply %q is missing %q", listed, want)
		}
	}
	if !strings.Contains(listed, "1") {
		t.Errorf("list reply %q does not state the total", listed)
	}
}

func TestSetThenListShowsTheChange(t *testing.T) {
	// Given a store holding one rule
	e := newExecutor(t)
	run(t, e, "/watch add name=air model=macbookair expect=20000")
	// When one field is changed
	run(t, e, "/watch set air expect=18000")
	// Then the listing reflects the new value and keeps the untouched one
	listed := run(t, e, "/watch list")
	if !strings.Contains(listed, "18000") {
		t.Errorf("list reply %q does not show the updated expect", listed)
	}
	if strings.Contains(listed, "20000") {
		t.Errorf("list reply %q still shows the old expect", listed)
	}
	if !strings.Contains(listed, "macbookair") {
		t.Errorf("list reply %q dropped the field that was not set", listed)
	}
}

func TestRemoveThenListDropsTheRule(t *testing.T) {
	// Given a store holding two rules
	e := newExecutor(t)
	run(t, e, "/watch add name=air expect=20000")
	run(t, e, "/watch add name=pro expect=40000")
	// When one is removed
	removed := run(t, e, "/watch rm air")
	// Then it is gone from the listing and the other remains
	if !strings.Contains(removed, "air") {
		t.Errorf("rm reply %q does not name the removed rule", removed)
	}
	listed := run(t, e, "/watch list")
	if strings.Contains(listed, "air") {
		t.Errorf("list reply %q still shows the removed rule", listed)
	}
	if !strings.Contains(listed, "pro") {
		t.Errorf("list reply %q lost the rule that was kept", listed)
	}
}

func TestAddRejectsADuplicateName(t *testing.T) {
	// Given a store already holding a rule called air
	e := newExecutor(t)
	run(t, e, "/watch add name=air expect=20000")
	// When a second rule with the same name is added
	reply := runReply(t, e, "/watch add name=air expect=30000")
	// Then it is refused and the user is pointed at set
	if !strings.Contains(reply, "air") {
		t.Errorf("reply %q does not name the clashing rule", reply)
	}
	if !strings.Contains(reply, "set") {
		t.Errorf("reply %q does not suggest /watch set", reply)
	}
	// And the original value is untouched
	listed := run(t, e, "/watch list")
	if !strings.Contains(listed, "20000") {
		t.Errorf("list reply %q lost the original rule's value", listed)
	}
}

func TestSetRejectsAnUnknownRule(t *testing.T) {
	// Given an empty store
	e := newExecutor(t)
	// When a rule nobody added is set
	reply := runReply(t, e, "/watch set ghost expect=1")
	// Then the reply says so plainly
	if !strings.Contains(reply, "ghost") {
		t.Errorf("reply %q does not name the missing rule", reply)
	}
	if !strings.Contains(strings.ToLower(reply), "no ") && !strings.Contains(strings.ToLower(reply), "not") {
		t.Errorf("reply %q does not explain the rule does not exist", reply)
	}
}

func TestRemoveReportsWhenNoSuchRuleExisted(t *testing.T) {
	// Given an empty store
	e := newExecutor(t)
	// When a rule nobody added is removed
	reply := runReply(t, e, "/watch rm ghost")
	// Then the reply distinguishes that from a successful removal
	if !strings.Contains(reply, "ghost") {
		t.Errorf("reply %q does not name the missing rule", reply)
	}
	if !strings.Contains(strings.ToLower(reply), "no ") && !strings.Contains(strings.ToLower(reply), "not") {
		t.Errorf("reply %q does not explain the rule did not exist", reply)
	}
}

func TestAddReportsValidationErrorsFromTheWholeRuleSet(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "negative expect", text: "/watch add name=air expect=-1", want: "expect"},
		{name: "under above one hundred", text: "/watch add name=air expect=100 under=101", want: "under"},
		{name: "over above one hundred", text: "/watch add name=air expect=100 over=101", want: "over"},
		{name: "band without an expected price", text: "/watch add name=air under=10", want: "expect"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given an empty store
			e := newExecutor(t)
			// When a rule that config.Validate refuses is added
			reply := runReply(t, e, tc.text)
			// Then the human-readable validation error is passed through verbatim
			if !strings.Contains(reply, tc.want) {
				t.Errorf("reply %q does not mention %q", reply, tc.want)
			}
			// And nothing was persisted
			listed := run(t, e, "/watch list")
			if strings.Contains(listed, "air") {
				t.Errorf("the invalid rule was persisted: %q", listed)
			}
		})
	}
}

func TestSetRejectsAChangeThatWouldInvalidateTheRuleSet(t *testing.T) {
	// Given a store holding one valid rule
	e := newExecutor(t)
	run(t, e, "/watch add name=air expect=20000 under=10")
	// When a change is applied that would make the rule invalid
	reply := runReply(t, e, "/watch set air under=101")
	// Then it is refused and the stored rule is unchanged
	if !strings.Contains(reply, "under") {
		t.Errorf("reply %q does not explain which field was wrong", reply)
	}
	listed := run(t, e, "/watch list")
	if strings.Contains(listed, "101") {
		t.Errorf("the invalid change was persisted: %q", listed)
	}
}

func TestAddEnforcesTheRuleCountCapAtTheBoundary(t *testing.T) {
	tests := []struct {
		name     string
		existing int
		wantErr  bool
	}{
		{name: "filling the last free slot is accepted", existing: MaxRules - 1, wantErr: false},
		{name: "adding beyond the cap is rejected", existing: MaxRules, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a store already holding rules up to the boundary
			e := newExecutor(t)
			ctx := context.Background()
			for i := 0; i < tc.existing; i++ {
				r := config.Rule{Name: "seeded" + itoa(i), Expect: 1}
				if err := e.Store.PutRule(ctx, r); err != nil {
					t.Fatalf("seeding rule %d: %v", i, err)
				}
			}
			// When one more rule is added
			reply := runReply(t, e, "/watch add name=onemore expect=1")
			// Then the cap admits the one that fits and refuses the one that does not
			n, err := e.Store.RuleCount(ctx)
			if err != nil {
				t.Fatalf("counting rules: %v", err)
			}
			if tc.wantErr {
				if n != tc.existing {
					t.Errorf("rule count = %d, want %d: the rule beyond the cap was stored", n, tc.existing)
				}
				if !strings.Contains(reply, itoa(MaxRules)) {
					t.Errorf("reply %q does not state the limit of %d", reply, MaxRules)
				}
				return
			}
			if n != tc.existing+1 {
				t.Errorf("rule count = %d, want %d: the rule at the cap was refused (%q)", n, tc.existing+1, reply)
			}
		})
	}
}

func TestSeedReportsWhatItAddedAndSkipped(t *testing.T) {
	seed := []config.Rule{
		{Name: "air", Expect: 20000},
		{Name: "pro", Expect: 40000},
		{Name: "mini", Expect: 15000},
	}
	// Given a store where one of the seed rules already exists
	e := newExecutor(t, seed...)
	run(t, e, "/watch add name=air expect=999")
	// When the seed is applied without force
	reply := run(t, e, "/watch seed")
	// Then it reports the two added and the one skipped, and does not overwrite
	if !strings.Contains(reply, "2") {
		t.Errorf("reply %q does not report 2 rules added", reply)
	}
	if !strings.Contains(reply, "1") {
		t.Errorf("reply %q does not report 1 rule skipped", reply)
	}
	listed := run(t, e, "/watch list")
	if !strings.Contains(listed, "999") {
		t.Errorf("seeding overwrote the user's edited rule: %q", listed)
	}
}

func TestSeedForceReinstatesTheYamlVerbatim(t *testing.T) {
	seed := []config.Rule{{Name: "air", Expect: 20000}}
	// Given a store with an edited rule and one the user added
	e := newExecutor(t, seed...)
	run(t, e, "/watch add name=air expect=999")
	run(t, e, "/watch add name=custom expect=1")
	// When the seed is forced
	reply := run(t, e, "/watch seed --force")
	// Then the YAML value is restored and the user's extra rule is gone
	if !strings.Contains(reply, "1") {
		t.Errorf("reply %q does not report 1 rule added", reply)
	}
	listed := run(t, e, "/watch list")
	if !strings.Contains(listed, "20000") {
		t.Errorf("forced seed did not restore the YAML value: %q", listed)
	}
	if strings.Contains(listed, "custom") {
		t.Errorf("forced seed kept a rule not in the YAML: %q", listed)
	}
}

func TestClearRemovesEveryRuleAndReportsTheCount(t *testing.T) {
	// Given a store holding two rules
	e := newExecutor(t)
	run(t, e, "/watch add name=air expect=1")
	run(t, e, "/watch add name=pro expect=2")
	// When they are cleared
	reply := run(t, e, "/watch clear")
	// Then the count is reported and nothing remains
	if !strings.Contains(reply, "2") {
		t.Errorf("reply %q does not report 2 rules removed", reply)
	}
	n, err := e.Store.RuleCount(context.Background())
	if err != nil {
		t.Fatalf("counting rules: %v", err)
	}
	if n != 0 {
		t.Errorf("rule count = %d, want 0", n)
	}
}

func TestListOnAnEmptyStoreSaysSo(t *testing.T) {
	// Given an empty store
	e := newExecutor(t)
	// When the rules are listed
	reply := run(t, e, "/watch list")
	// Then the reply says there are none rather than returning a bare heading
	if reply == "" {
		t.Fatal("list reply is empty")
	}
	if !strings.Contains(strings.ToLower(reply), "no rules") {
		t.Errorf("reply %q does not state that there are no rules", reply)
	}
}

func TestListIsStablyOrdered(t *testing.T) {
	// Given rules added out of alphabetical order
	e := newExecutor(t)
	run(t, e, "/watch add name=zulu expect=1")
	run(t, e, "/watch add name=alpha expect=2")
	run(t, e, "/watch add name=mike expect=3")
	// When they are listed twice
	first := run(t, e, "/watch list")
	second := run(t, e, "/watch list")
	// Then the order is by name and identical between calls
	if first != second {
		t.Errorf("list order is unstable:\nfirst:  %q\nsecond: %q", first, second)
	}
	ai, mi, zi := strings.Index(first, "alpha"), strings.Index(first, "mike"), strings.Index(first, "zulu")
	if !(ai < mi && mi < zi) {
		t.Errorf("rules are not in name order: alpha@%d mike@%d zulu@%d in %q", ai, mi, zi, first)
	}
}

func TestStatusReportsRuleAndListingCounts(t *testing.T) {
	// Given a store holding two rules and no active listings
	e := newExecutor(t)
	run(t, e, "/watch add name=air expect=1")
	run(t, e, "/watch add name=pro expect=2")
	// When status is asked for
	reply := run(t, e, "/status")
	// Then both counts appear
	if !strings.Contains(reply, "2") {
		t.Errorf("reply %q does not report the rule count", reply)
	}
	if !strings.Contains(strings.ToLower(reply), "rule") {
		t.Errorf("reply %q does not label the rule count", reply)
	}
	if !strings.Contains(strings.ToLower(reply), "listing") {
		t.Errorf("reply %q does not report the active listing count", reply)
	}
}

func TestHelpListsEveryCommand(t *testing.T) {
	// Given any store
	e := newExecutor(t)
	// When help is asked for
	reply := run(t, e, "/help")
	// Then every command the parser accepts is documented
	for _, want := range []string{"/watch list", "/watch fields", "/watch add", "/watch rm", "/watch set", "/watch seed", "/watch clear", "/status", "/help"} {
		if !strings.Contains(reply, want) {
			t.Errorf("help reply is missing %q:\n%s", want, reply)
		}
	}
}

func TestHelpDocumentsEveryField(t *testing.T) {
	// Given any store
	e := newExecutor(t)
	// When help is asked for
	reply := run(t, e, "/help")

	t.Run("every accepted field is listed", func(t *testing.T) {
		// Then a user can discover each one without reading the source
		for _, f := range fieldNames {
			if f == "name" {
				continue // shown in the add/set syntax lines, not the table
			}
			if !strings.Contains(reply, f) {
				t.Errorf("help does not document field %q:\n%s", f, reply)
			}
		}
	})

	t.Run("it says which fields take lists", func(t *testing.T) {
		// Given the syntax alone cannot express that model is single-valued
		// while mem is a list, the reply must say so in words
		if !strings.Contains(reply, "one value") {
			t.Error("help never says which fields take a single value")
		}
		if !strings.Contains(reply, "any-of") {
			t.Error("help never says which fields accept a list")
		}
		// And keywords being ALL rather than any-of is the surprising case
		if !strings.Contains(reply, "ALL") {
			t.Error("help does not distinguish keywords (all must match) from any-of lists")
		}
	})
}

// seedStock records one in-stock listing so field-value lookups have something
// to report. specKey is model|cpu|screen|mem|disk, as match.SpecKey builds it.
func seedStock(t *testing.T, e *Executor, part, specKey string) {
	t.Helper()
	err := e.Store.RecordSighting(context.Background(),
		apple.Product{PartNumber: part, Title: "t", Price: 1000, URL: "u"},
		specKey, time.Unix(1000, 0))
	if err != nil {
		t.Fatalf("seed stock: %v", err)
	}
}

func TestFieldsListsWhatIsInStock(t *testing.T) {
	t.Run("it reports the distinct value of every dimension", func(t *testing.T) {
		// Given two machines differing in chip and memory
		e := newExecutor(t)
		seedStock(t, e, "P1", "macbookpro|m4pro|14inch|24gb|1tb")
		seedStock(t, e, "P2", "macbookpro|m4max|16inch|48gb|1tb")

		// When the values are asked for
		reply := run(t, e, "/watch fields")

		// Then every value in stock is offered
		for _, want := range []string{"macbookpro", "m4pro", "m4max", "14inch", "16inch", "24gb", "48gb", "1tb"} {
			if !strings.Contains(reply, want) {
				t.Errorf("fields reply is missing %q:\n%s", want, reply)
			}
		}
	})

	t.Run("empty segments are not offered as values", func(t *testing.T) {
		// Given a Display, which has no chip, memory or disk at all
		e := newExecutor(t)
		seedStock(t, e, "D1", "display||27inch||")

		// When the values are asked for
		reply := run(t, e, "/watch fields")

		// Then the dimensions it does not have are absent rather than blank:
		// an empty value means "unknown", never something to filter on
		if strings.Contains(reply, "cpu") {
			t.Errorf("fields offered a cpu value for a Display-only store:\n%s", reply)
		}
		if !strings.Contains(reply, "27inch") {
			t.Errorf("fields dropped the one real value it had:\n%s", reply)
		}
	})

	t.Run("a store that has never scraped says so", func(t *testing.T) {
		// Given a fresh install, which is exactly when someone asks
		e := newExecutor(t)

		// When the values are asked for
		reply := run(t, e, "/watch fields")

		// Then it explains the emptiness rather than printing a bare list,
		// which would read as "there are no filters"
		if !strings.Contains(strings.ToLower(reply), "nothing is in stock") {
			t.Errorf("empty-store reply does not explain itself:\n%s", reply)
		}
	})
}

func TestUnmatchedValuesWarnButDoNotBlock(t *testing.T) {
	t.Run("a rule naming nothing in stock is still created, with a warning", func(t *testing.T) {
		// Given a store holding only M4 Pro machines
		e := newExecutor(t)
		seedStock(t, e, "P1", "macbookpro|m4pro|14inch|24gb|1tb")

		// When a rule asks for a chip that is not in stock — which is what
		// both a typo and a legitimate "waiting for it" look like
		reply := run(t, e, "/watch add name=future model=macbookpro cpu=m5ultra")

		// Then the rule is created: watching for absent stock is the point
		if !strings.Contains(reply, "Added rule") {
			t.Fatalf("rule naming unstocked values was refused:\n%s", reply)
		}
		if got := run(t, e, "/watch list"); !strings.Contains(got, "future") {
			t.Errorf("rule was not persisted:\n%s", got)
		}
		// And the reply flags it, because a silent typo stays silent for days
		if !strings.Contains(reply, "cpu=m5ultra") {
			t.Errorf("reply does not name the unmatched value:\n%s", reply)
		}
	})

	t.Run("a rule matching stock gets no warning", func(t *testing.T) {
		// Given a store holding an M4 Pro
		e := newExecutor(t)
		seedStock(t, e, "P1", "macbookpro|m4pro|14inch|24gb|1tb")

		// When a rule names values that are in stock
		reply := run(t, e, "/watch add name=now model=macbookpro cpu=m4pro mem=24gb")

		// Then nothing is flagged — a warning on a correct rule is noise
		if strings.Contains(reply, "⚠") {
			t.Errorf("correct rule was warned about:\n%s", reply)
		}
	})

	t.Run("an empty store warns about nothing", func(t *testing.T) {
		// Given a fresh install with no stock recorded
		e := newExecutor(t)

		// When any rule is added
		reply := run(t, e, "/watch add name=first model=macbookpro cpu=m4pro")

		// Then it is not warned about: with nothing to compare against, every
		// value would be "unmatched", which is noise rather than signal
		if strings.Contains(reply, "⚠") {
			t.Errorf("rule was warned about against an empty store:\n%s", reply)
		}
	})
}
