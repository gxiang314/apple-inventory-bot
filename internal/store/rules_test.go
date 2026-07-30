package store

import (
	"context"
	"reflect"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

func fullRule() config.Rule {
	return config.Rule{
		Name:     "MacBook Pro 14",
		Model:    "macbookpro",
		Screen:   "14inch",
		Mem:      []string{"32gb", "64gb"},
		Disk:     []string{"1tb", "2tb"},
		Keywords: []string{"M4", "Pro"},
		Expect:   50000,
		Under:    10,
		Over:     20,
	}
}

func names(rules []config.Rule) []string {
	out := make([]string, len(rules))
	for i, r := range rules {
		out[i] = r.Name
	}
	return out
}

func TestRuleRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		rule config.Rule
	}{
		{"a rule with every field populated survives unchanged", fullRule()},
		{"a minimal rule with only a name survives unchanged", config.Rule{Name: "everything"}},
		{
			"a Display-style rule with no mem and no disk survives unchanged",
			config.Rule{Name: "Studio Display", Model: "display", Expect: 30000, Under: 5},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given an empty store
			s := newStore(t)
			ctx := context.Background()

			// When the rule is stored and read back
			if err := s.PutRule(ctx, tc.rule); err != nil {
				t.Fatalf("PutRule: %v", err)
			}
			got, err := s.Rules(ctx)
			if err != nil {
				t.Fatalf("Rules: %v", err)
			}

			// Then exactly that rule comes back, field for field
			if len(got) != 1 {
				t.Fatalf("Rules returned %d rules, want 1", len(got))
			}
			if !reflect.DeepEqual(got[0], tc.rule) {
				t.Errorf("Rules[0] = %+v, want %+v", got[0], tc.rule)
			}
		})
	}
}

func TestRulesOrdering(t *testing.T) {
	t.Run("rules come back ordered by name regardless of insertion order", func(t *testing.T) {
		// Given rules inserted in a scrambled order
		s := newStore(t)
		ctx := context.Background()
		for _, n := range []string{"charlie", "alpha", "bravo"} {
			if err := s.PutRule(ctx, config.Rule{Name: n}); err != nil {
				t.Fatal(err)
			}
		}

		// When they are read back
		got, err := s.Rules(ctx)
		if err != nil {
			t.Fatal(err)
		}

		// Then the order is stable and alphabetical, so the runner sees the same
		// sequence on every cycle
		want := []string{"alpha", "bravo", "charlie"}
		if !reflect.DeepEqual(names(got), want) {
			t.Errorf("order = %v, want %v", names(got), want)
		}
	})
}

func TestPutRule(t *testing.T) {
	t.Run("putting the same name twice replaces rather than duplicates", func(t *testing.T) {
		// Given a stored rule
		s := newStore(t)
		ctx := context.Background()
		if err := s.PutRule(ctx, config.Rule{Name: "watch", Expect: 100}); err != nil {
			t.Fatal(err)
		}

		// When the same name is stored again with new values
		if err := s.PutRule(ctx, config.Rule{Name: "watch", Expect: 200}); err != nil {
			t.Fatal(err)
		}

		// Then there is one rule, carrying the new values
		got, err := s.Rules(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("Rules returned %d rules, want 1", len(got))
		}
		if got[0].Expect != 200 {
			t.Errorf("Expect = %v, want 200", got[0].Expect)
		}
	})

	t.Run("a name differing only in case collides instead of creating a second rule", func(t *testing.T) {
		// Given a stored rule
		s := newStore(t)
		ctx := context.Background()
		if err := s.PutRule(ctx, config.Rule{Name: "MacBook", Expect: 100}); err != nil {
			t.Fatal(err)
		}

		// When a differently-cased spelling of the same name is stored
		if err := s.PutRule(ctx, config.Rule{Name: "macbook", Expect: 200}); err != nil {
			t.Fatal(err)
		}

		// Then it replaced the first — config.Validate rejects case-insensitive
		// duplicates, so storage must agree about what a duplicate is
		got, err := s.Rules(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("Rules returned %d rules, want 1 — names are case-insensitive", len(got))
		}
		if got[0].Name != "macbook" || got[0].Expect != 200 {
			t.Errorf("rule = %+v, want the last spelling written, exactly as given", got[0])
		}
	})
}

func TestDeleteRule(t *testing.T) {
	t.Run("deleting an existing rule reports true and removes it", func(t *testing.T) {
		// Given a stored rule
		s := newStore(t)
		ctx := context.Background()
		if err := s.PutRule(ctx, config.Rule{Name: "watch"}); err != nil {
			t.Fatal(err)
		}

		// When it is deleted
		ok, err := s.DeleteRule(ctx, "watch")
		if err != nil {
			t.Fatal(err)
		}

		// Then it reports the removal and the rule is gone
		if !ok {
			t.Error("DeleteRule = false, want true")
		}
		n, err := s.RuleCount(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("RuleCount = %d, want 0", n)
		}
	})

	t.Run("deleting an unknown name reports false so the caller can say no such rule", func(t *testing.T) {
		// Given a store holding a different rule
		s := newStore(t)
		ctx := context.Background()
		if err := s.PutRule(ctx, config.Rule{Name: "watch"}); err != nil {
			t.Fatal(err)
		}

		// When a name that was never stored is deleted
		ok, err := s.DeleteRule(ctx, "nope")
		if err != nil {
			t.Fatal(err)
		}

		// Then nothing was removed
		if ok {
			t.Error("DeleteRule = true, want false for an unknown name")
		}
		n, _ := s.RuleCount(ctx)
		if n != 1 {
			t.Errorf("RuleCount = %d, want 1 — the other rule must survive", n)
		}
	})

	t.Run("deleting matches the name case-insensitively", func(t *testing.T) {
		// Given a rule stored with mixed case
		s := newStore(t)
		ctx := context.Background()
		if err := s.PutRule(ctx, config.Rule{Name: "MacBook"}); err != nil {
			t.Fatal(err)
		}

		// When it is deleted by a differently-cased spelling
		ok, err := s.DeleteRule(ctx, "macbook")
		if err != nil {
			t.Fatal(err)
		}

		// Then it is removed
		if !ok {
			t.Error("DeleteRule = false, want true — names are case-insensitive")
		}
	})
}

func TestClearRules(t *testing.T) {
	t.Run("clearing returns how many rules went and empties the table", func(t *testing.T) {
		// Given three stored rules
		s := newStore(t)
		ctx := context.Background()
		for _, n := range []string{"a", "b", "c"} {
			if err := s.PutRule(ctx, config.Rule{Name: n}); err != nil {
				t.Fatal(err)
			}
		}

		// When they are cleared
		n, err := s.ClearRules(ctx)
		if err != nil {
			t.Fatal(err)
		}

		// Then the count is reported and nothing is left
		if n != 3 {
			t.Errorf("ClearRules = %d, want 3", n)
		}
		count, _ := s.RuleCount(ctx)
		if count != 0 {
			t.Errorf("RuleCount = %d, want 0", count)
		}
	})

	t.Run("clearing an empty table returns zero", func(t *testing.T) {
		// Given an empty store
		s := newStore(t)

		// When it is cleared
		n, err := s.ClearRules(context.Background())
		if err != nil {
			t.Fatal(err)
		}

		// Then nothing was removed
		if n != 0 {
			t.Errorf("ClearRules = %d, want 0", n)
		}
	})

	t.Run("clearing is not seeding — a later SeedOnce still does nothing", func(t *testing.T) {
		// Given a seeded store the user has then cleared
		s := newStore(t)
		ctx := context.Background()
		seed := []config.Rule{{Name: "a"}, {Name: "b"}}
		if _, _, err := s.SeedOnce(ctx, seed); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ClearRules(ctx); err != nil {
			t.Fatal(err)
		}

		// When the bot restarts and SeedOnce runs again
		inserted, seeded, err := s.SeedOnce(ctx, seed)
		if err != nil {
			t.Fatal(err)
		}

		// Then nothing is restored — clearing is a deliberate user choice
		if seeded || inserted != 0 {
			t.Errorf("SeedOnce = (%d, %v), want (0, false) — cleared rules must not come back", inserted, seeded)
		}
		n, _ := s.RuleCount(ctx)
		if n != 0 {
			t.Errorf("RuleCount = %d, want 0", n)
		}
	})
}

func TestSeedOnce(t *testing.T) {
	t.Run("seeds a fresh database and reports what it inserted", func(t *testing.T) {
		// Given an empty store
		s := newStore(t)
		ctx := context.Background()

		// When SeedOnce runs with two YAML rules
		inserted, seeded, err := s.SeedOnce(ctx, []config.Rule{{Name: "a"}, {Name: "b"}})
		if err != nil {
			t.Fatal(err)
		}

		// Then both landed
		if !seeded || inserted != 2 {
			t.Errorf("SeedOnce = (%d, %v), want (2, true)", inserted, seeded)
		}
		n, _ := s.RuleCount(ctx)
		if n != 2 {
			t.Errorf("RuleCount = %d, want 2", n)
		}
	})

	t.Run("a second call inserts nothing and reports it did not seed", func(t *testing.T) {
		// Given an already-seeded store
		s := newStore(t)
		ctx := context.Background()
		seed := []config.Rule{{Name: "a"}, {Name: "b"}}
		if _, _, err := s.SeedOnce(ctx, seed); err != nil {
			t.Fatal(err)
		}

		// When it runs again, as it would on the next restart
		inserted, seeded, err := s.SeedOnce(ctx, seed)
		if err != nil {
			t.Fatal(err)
		}

		// Then it is a no-op
		if seeded || inserted != 0 {
			t.Errorf("SeedOnce = (%d, %v), want (0, false)", inserted, seeded)
		}
	})

	t.Run("deleting every rule does not bring the seed back on the next restart", func(t *testing.T) {
		// Given a seeded store whose rules the user has deleted one by one
		s := newStore(t)
		ctx := context.Background()
		seed := []config.Rule{{Name: "a"}, {Name: "b"}}
		if _, _, err := s.SeedOnce(ctx, seed); err != nil {
			t.Fatal(err)
		}
		for _, n := range []string{"a", "b"} {
			if ok, err := s.DeleteRule(ctx, n); err != nil || !ok {
				t.Fatalf("DeleteRule(%s) = %v, %v", n, ok, err)
			}
		}

		// When the bot restarts
		inserted, seeded, err := s.SeedOnce(ctx, seed)
		if err != nil {
			t.Fatal(err)
		}

		// Then the rules stay deleted — the marker records that seeding happened,
		// not that rules exist
		if seeded || inserted != 0 {
			t.Errorf("SeedOnce = (%d, %v), want (0, false) — no silent restore", inserted, seeded)
		}
		n, _ := s.RuleCount(ctx)
		if n != 0 {
			t.Errorf("RuleCount = %d, want 0 — deleted rules must stay deleted", n)
		}
	})

	t.Run("seeding an empty rule list still marks the database as seeded", func(t *testing.T) {
		// Given an empty store seeded from an empty YAML
		s := newStore(t)
		ctx := context.Background()
		if _, _, err := s.SeedOnce(ctx, nil); err != nil {
			t.Fatal(err)
		}

		// When a later restart seeds with real rules
		inserted, seeded, err := s.SeedOnce(ctx, []config.Rule{{Name: "a"}})
		if err != nil {
			t.Fatal(err)
		}

		// Then it is still a no-op — seeding happened, however empty
		if seeded || inserted != 0 {
			t.Errorf("SeedOnce = (%d, %v), want (0, false)", inserted, seeded)
		}
	})
}

func TestSeedRules(t *testing.T) {
	t.Run("without force it skips existing names and leaves user edits alone", func(t *testing.T) {
		// Given a seed rule the user has since edited
		s := newStore(t)
		ctx := context.Background()
		yaml := []config.Rule{{Name: "MacBook Pro 14", Expect: 50000}, {Name: "Studio Display", Expect: 30000}}
		if _, err := s.SeedRules(ctx, yaml, false); err != nil {
			t.Fatal(err)
		}
		edited := config.Rule{Name: "MacBook Pro 14", Expect: 45000, Under: 15}
		if err := s.PutRule(ctx, edited); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteRule(ctx, "Studio Display"); err != nil {
			t.Fatal(err)
		}

		// When the seed is re-run on demand
		inserted, err := s.SeedRules(ctx, yaml, false)
		if err != nil {
			t.Fatal(err)
		}

		// Then only the missing rule was re-inserted, and the edit survived
		if inserted != 1 {
			t.Errorf("SeedRules inserted %d, want 1 — only the missing rule", inserted)
		}
		got, err := s.Rules(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 {
			t.Fatalf("Rules returned %d, want 2", len(got))
		}
		if !reflect.DeepEqual(got[0], edited) {
			t.Errorf("edited rule = %+v, want %+v — seeding must never overwrite a user edit", got[0], edited)
		}
	})

	t.Run("without force an existing name differing only in case is still skipped", func(t *testing.T) {
		// Given a rule the user stored under a different casing
		s := newStore(t)
		ctx := context.Background()
		if err := s.PutRule(ctx, config.Rule{Name: "macbook pro 14", Expect: 45000}); err != nil {
			t.Fatal(err)
		}

		// When the YAML seed carries the canonical casing
		inserted, err := s.SeedRules(ctx, []config.Rule{{Name: "MacBook Pro 14", Expect: 50000}}, false)
		if err != nil {
			t.Fatal(err)
		}

		// Then nothing is inserted and the user's rule is untouched
		if inserted != 0 {
			t.Errorf("SeedRules inserted %d, want 0", inserted)
		}
		got, _ := s.Rules(ctx)
		if len(got) != 1 || got[0].Name != "macbook pro 14" || got[0].Expect != 45000 {
			t.Errorf("rules = %+v, want the user's rule untouched", got)
		}
	})

	t.Run("with force it wipes everything and reinstates the YAML", func(t *testing.T) {
		// Given a store with a user-edited rule and an extra rule of their own
		s := newStore(t)
		ctx := context.Background()
		yaml := []config.Rule{{Name: "MacBook Pro 14", Expect: 50000}}
		if err := s.PutRule(ctx, config.Rule{Name: "MacBook Pro 14", Expect: 45000}); err != nil {
			t.Fatal(err)
		}
		if err := s.PutRule(ctx, config.Rule{Name: "Mine", Expect: 1}); err != nil {
			t.Fatal(err)
		}

		// When the seed is forced
		inserted, err := s.SeedRules(ctx, yaml, true)
		if err != nil {
			t.Fatal(err)
		}

		// Then only the YAML rules remain, at their YAML values
		if inserted != 1 {
			t.Errorf("SeedRules inserted %d, want 1", inserted)
		}
		got, err := s.Rules(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("Rules returned %d, want 1 — force wipes the user's own rules too", len(got))
		}
		if !reflect.DeepEqual(got[0], yaml[0]) {
			t.Errorf("rule = %+v, want %+v", got[0], yaml[0])
		}
	})

	t.Run("a YAML carrying two spellings of one name yields a single rule", func(t *testing.T) {
		// Given a seed list with a case-insensitive duplicate
		s := newStore(t)
		ctx := context.Background()

		// When it is seeded with force
		if _, err := s.SeedRules(ctx, []config.Rule{{Name: "Air", Expect: 1}, {Name: "air", Expect: 2}}, true); err != nil {
			t.Fatal(err)
		}

		// Then storage collapses them, matching what config.Validate calls a duplicate
		n, err := s.RuleCount(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("RuleCount = %d, want 1 — names collide case-insensitively", n)
		}
	})
}

func TestSchemaReapplyPreservesRules(t *testing.T) {
	t.Run("reapplying the schema keeps rules price history and the seed marker", func(t *testing.T) {
		// Given a database with a rule, a price observation and a seed marker
		dsn := OpenMemory(t.Name())
		s, err := Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		ctx := context.Background()
		if _, _, err := s.SeedOnce(ctx, []config.Rule{fullRule()}); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordSighting(ctx, prod("MX1", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}

		// When the process restarts against the same database and applies the schema
		s2, err := Open(dsn)
		if err != nil {
			t.Fatalf("reapplying schema: %v", err)
		}
		defer s2.Close()

		// Then existing data is intact
		got, err := s2.Rules(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || !reflect.DeepEqual(got[0], fullRule()) {
			t.Errorf("rules after restart = %+v, want the seeded rule intact", got)
		}
		rows, err := s2.historyRows(ctx, "k1")
		if err != nil {
			t.Fatal(err)
		}
		if rows != 1 {
			t.Errorf("price_history rows = %d, want 1 — an existing deployment must not lose history", rows)
		}

		// And the seed marker survived, so nothing is re-seeded
		_, seeded, err := s2.SeedOnce(ctx, []config.Rule{{Name: "new"}})
		if err != nil {
			t.Fatal(err)
		}
		if seeded {
			t.Error("SeedOnce seeded again after restart, want false — the marker must persist")
		}
	})
}

func TestRuleContextCancellation(t *testing.T) {
	t.Run("a cancelled context fails every rule method", func(t *testing.T) {
		// Given a store and an already-cancelled context
		s := newStore(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		// When each rule method is called
		// Then each returns an error rather than doing work
		if _, err := s.Rules(ctx); err == nil {
			t.Error("Rules: want error")
		}
		if err := s.PutRule(ctx, config.Rule{Name: "a"}); err == nil {
			t.Error("PutRule: want error")
		}
		if _, err := s.DeleteRule(ctx, "a"); err == nil {
			t.Error("DeleteRule: want error")
		}
		if _, err := s.ClearRules(ctx); err == nil {
			t.Error("ClearRules: want error")
		}
		if _, err := s.SeedRules(ctx, []config.Rule{{Name: "a"}}, false); err == nil {
			t.Error("SeedRules: want error")
		}
		if _, _, err := s.SeedOnce(ctx, []config.Rule{{Name: "a"}}); err == nil {
			t.Error("SeedOnce: want error")
		}
		if _, err := s.RuleCount(ctx); err == nil {
			t.Error("RuleCount: want error")
		}
	})
}
