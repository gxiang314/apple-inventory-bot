package store

import (
	"context"
	"encoding/json"
	"fmt"

	"gorm.io/gorm"

	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

// seededKey marks in `meta` that the YAML seed has run. Its presence — not the
// number of rules — is what SeedOnce checks, so deleting every rule does not
// resurrect the defaults on the next restart.
const seededKey = "rules_seeded"

// ruleRow mirrors the rule table. mem, disk and keywords are the JSON-encoded
// forms of config.Rule's three slice fields; see encodeLists for why the
// encoding matters.
type ruleRow struct {
	Name     string  `gorm:"column:name;primaryKey"`
	Model    string  `gorm:"column:model"`
	Screen   string  `gorm:"column:screen"`
	CPU      string  `gorm:"column:cpu"`
	Mem      string  `gorm:"column:mem"`
	Disk     string  `gorm:"column:disk"`
	Keywords string  `gorm:"column:keywords"`
	Expect   float64 `gorm:"column:expect"`
	Under    float64 `gorm:"column:under"`
	Over     float64 `gorm:"column:over"`
}

func (ruleRow) TableName() string { return "rule" }

// Rules returns every rule ordered by name. The order is stable so the runner
// sees the same sequence on every cycle.
func (s *Store) Rules(ctx context.Context) ([]config.Rule, error) {
	var rows []ruleRow
	if err := s.db.WithContext(ctx).Order("name").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}

	var out []config.Rule
	for _, row := range rows {
		r := config.Rule{
			Name: row.Name, Model: row.Model, Screen: row.Screen,
			Expect: row.Expect, Under: row.Under, Over: row.Over,
		}
		for _, f := range []struct {
			raw string
			dst *[]string
		}{{row.CPU, &r.CPU}, {row.Mem, &r.Mem}, {row.Disk, &r.Disk}, {row.Keywords, &r.Keywords}} {
			if err := json.Unmarshal([]byte(f.raw), f.dst); err != nil {
				return nil, fmt.Errorf("decode rule %s: %w", r.Name, err)
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// PutRule inserts r, replacing any rule with the same name. Names compare
// case-insensitively (see the rule migration), so writing "macbook" over
// "MacBook" replaces it and stores the new spelling.
func (s *Store) PutRule(ctx context.Context, r config.Rule) error {
	s.write.Lock()
	defer s.write.Unlock()
	return putRule(s.db.WithContext(ctx), r)
}

func putRule(db *gorm.DB, r config.Rule) error {
	lists, err := encodeLists(r)
	if err != nil {
		return err
	}
	// INSERT OR REPLACE, not ON CONFLICT DO UPDATE: replacing the row is how a
	// differently-cased name overwrites the stored spelling. GORM's Save/Clauses
	// upsert would UPDATE the matched row and leave the old spelling in place.
	err = db.Exec(
		`INSERT OR REPLACE INTO rule (name, model, screen, cpu, mem, disk, keywords, expect, under, over)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.Model, r.Screen, lists.cpu, lists.mem, lists.disk, lists.keywords,
		r.Expect, r.Under, r.Over).Error
	if err != nil {
		return fmt.Errorf("put rule %s: %w", r.Name, err)
	}
	return nil
}

// encodedLists is the JSON form of config.Rule's slice fields. Named fields
// rather than positional returns: four same-typed strings in a row is an
// argument-order mistake waiting to happen, and swapping two would store a
// rule that reads back filtering on the wrong dimension.
type encodedLists struct{ cpu, mem, disk, keywords string }

// encodeLists JSON-encodes the slice fields. A nil slice encodes as `null` and
// decodes back to nil, so an absent filter round-trips unchanged.
func encodeLists(r config.Rule) (encodedLists, error) {
	var out encodedLists
	for _, f := range []struct {
		src []string
		dst *string
	}{{r.CPU, &out.cpu}, {r.Mem, &out.mem}, {r.Disk, &out.disk}, {r.Keywords, &out.keywords}} {
		b, e := json.Marshal(f.src)
		if e != nil {
			return encodedLists{}, fmt.Errorf("encode rule %s: %w", r.Name, e)
		}
		*f.dst = string(b)
	}
	return out, nil
}

// DeleteRule removes the named rule and reports whether it existed, so the chat
// command layer can answer "no such rule". The name matches case-insensitively.
func (s *Store) DeleteRule(ctx context.Context, name string) (bool, error) {
	s.write.Lock()
	defer s.write.Unlock()

	res := s.db.WithContext(ctx).Where("name = ?", name).Delete(&ruleRow{})
	if res.Error != nil {
		return false, fmt.Errorf("delete rule %s: %w", name, res.Error)
	}
	return res.RowsAffected > 0, nil
}

// ClearRules deletes every rule and returns how many went. It is deliberately
// not seeding: the seed marker is untouched, so a cleared database stays empty
// across restarts.
func (s *Store) ClearRules(ctx context.Context) (int, error) {
	s.write.Lock()
	defer s.write.Unlock()
	return clearRules(s.db.WithContext(ctx))
}

func clearRules(db *gorm.DB) (int, error) {
	// Where("1 = 1") because GORM refuses a Delete with no condition rather than
	// letting a missing WHERE clause wipe a table by accident. Here the wipe is
	// the point.
	res := db.Where("1 = 1").Delete(&ruleRow{})
	if res.Error != nil {
		return 0, fmt.Errorf("clear rules: %w", res.Error)
	}
	return int(res.RowsAffected), nil
}

// RuleCount is how many rules are stored.
func (s *Store) RuleCount(ctx context.Context) (int, error) {
	var n int64
	if err := s.db.WithContext(ctx).Model(&ruleRow{}).Count(&n).Error; err != nil {
		return 0, fmt.Errorf("rule count: %w", err)
	}
	return int(n), nil
}

// SeedRules applies the YAML defaults on demand and returns how many rules it
// inserted.
//
// force=false inserts only names that are not already present, so a rule the
// user has edited is never overwritten. force=true deletes every rule first and
// reinstates the YAML verbatim, including dropping rules the user added.
func (s *Store) SeedRules(ctx context.Context, rules []config.Rule, force bool) (int, error) {
	s.write.Lock()
	defer s.write.Unlock()
	return s.seed(ctx, rules, force)
}

// seed does the work of SeedRules. Callers must hold s.write.
func (s *Store) seed(ctx context.Context, rules []config.Rule, force bool) (int, error) {
	inserted := 0
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inserted = 0
		if force {
			if _, err := clearRules(tx); err != nil {
				return err
			}
		}
		for _, r := range rules {
			if !force {
				var exists int64
				err := tx.Model(&ruleRow{}).Where("name = ?", r.Name).Count(&exists).Error
				if err != nil {
					return fmt.Errorf("seed rules: check %s: %w", r.Name, err)
				}
				if exists > 0 {
					continue
				}
			}
			if err := putRule(tx, r); err != nil {
				return err
			}
			inserted++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return inserted, nil
}

// SeedOnce seeds the YAML defaults the first time it is ever called against a
// database, and never again: it records the fact in `meta`, so a user who
// deletes or clears every rule does not find them restored on the next restart.
//
// seeded reports whether this call did the seeding.
func (s *Store) SeedOnce(ctx context.Context, rules []config.Rule) (int, bool, error) {
	s.write.Lock()
	defer s.write.Unlock()

	db := s.db.WithContext(ctx)

	var marked int64
	err := db.Table("meta").Where("key = ?", seededKey).Count(&marked).Error
	if err != nil {
		return 0, false, fmt.Errorf("seed once: read marker: %w", err)
	}
	if marked > 0 {
		return 0, false, nil
	}

	inserted, err := s.seed(ctx, rules, false)
	if err != nil {
		return 0, false, err
	}
	// OR REPLACE, not a plain INSERT: the read above and this write are two
	// statements, and s.write only serializes callers sharing one Store. Two
	// handles on the same database — which is what a shared-cache in-memory DSN
	// gives you, and what a second process would give you — can both observe an
	// absent marker and both insert. A plain INSERT turns that into a UNIQUE
	// violation, which surfaced as an intermittent test failure. Writing the
	// marker idempotently makes the outcome the same either way: seeded.
	if err := db.Exec(
		`INSERT OR REPLACE INTO meta (key, value) VALUES (?, '1')`, seededKey).Error; err != nil {
		return 0, false, fmt.Errorf("seed once: set marker: %w", err)
	}
	return inserted, true, nil
}
