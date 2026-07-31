// Package store persists refurb sightings: an append-only price history that
// powers the 90-day band, and a listing table that tracks presence so a machine
// vanishing from the grid can be reported.
//
// Refurb stock is one-of-a-kind — a part number is one physical machine — so
// part_number is the primary key of listing and the identity used everywhere.
//
// Every method takes a context and an explicit `now`. The clock is never read
// inside this package: window and threshold behaviour has to be deterministic
// in tests, and the caller already knows what time the scrape happened.
//
// Persistence goes through GORM. The schema is owned by internal/migrate, not
// by GORM: the models below carry explicit column tags naming the columns the
// migrations create, and AutoMigrate is never called.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/match"
	"github.com/gxiang314/apple-inventory-bot/internal/migrate"
)

// dedupWindow is how long a price observation suppresses an identical one.
//
// The bot runs on a one-minute cron. Without this, an unchanged listing would
// append 1440 identical rows a day and the "samples" figure in a notification —
// meant to say how much evidence backs a price claim — would just be counting
// cron ticks. A new price_history row is written only when the same part has no
// row at the same price within the last hour; anything older, or any price
// change, is a genuine new observation and is recorded.
const dedupWindow = time.Hour

// Listing mirrors the listing table: the current presence state of one machine.
type Listing struct {
	PartNumber string  `gorm:"column:part_number;primaryKey"`
	SpecKey    string  `gorm:"column:spec_key"`
	Title      string  `gorm:"column:title"`
	Price      float64 `gorm:"column:price"`
	URL        string  `gorm:"column:url"`
	WasDeal    bool    `gorm:"column:was_deal"`
	FirstSeen  int64   `gorm:"column:first_seen"`
	LastSeen   int64   `gorm:"column:last_seen"`
	MissCount  int     `gorm:"column:miss_count"`
	DelistedAt *int64  `gorm:"column:delisted_at"` // nil while present
}

// TableName pins the table GORM would otherwise pluralise to "listings".
func (Listing) TableName() string { return "listing" }

// priceRow mirrors one price_history observation. It has no primary key: the
// table is append-only and nothing ever addresses a single row.
type priceRow struct {
	PartNumber string  `gorm:"column:part_number"`
	SpecKey    string  `gorm:"column:spec_key"`
	Price      float64 `gorm:"column:price"`
	SeenAt     int64   `gorm:"column:seen_at"`
}

func (priceRow) TableName() string { return "price_history" }

// Store is a handle on the sightings database.
type Store struct {
	db *gorm.DB

	// SQLite permits exactly one writer at a time. Under cache=shared, two
	// concurrent write transactions taken from the pool do not queue — they
	// deadlock on the table lock and one returns SQLITE_LOCKED. GORM changes
	// none of that. Serialising writers here keeps the pool free for concurrent
	// reads while making writes safe regardless of how the caller sizes the pool.
	// ponytail: one global write lock. Fine for a cron scrape; revisit only if
	// writes ever need real parallelism, which SQLite would not give anyway.
	write sync.Mutex
}

// OpenMemory builds a DSN for a private in-memory database identified by name.
//
// cache=shared is not optional: with a plain ":memory:" DSN every connection in
// the pool gets its own separate database, so a write on one connection is
// invisible to the next read. Sharing the cache makes all connections under the
// same name address one database, which lives only as long as at least one
// connection to it is open.
func OpenMemory(name string) string {
	return fmt.Sprintf("file:%s?mode=memory&cache=shared", url.QueryEscape(name))
}

// Open opens the database at dsn and brings its schema up to date. dsn is a
// file path in production, or an OpenMemory DSN in tests.
func Open(dsn string) (*Store, error) {
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		// The bot's own logs are the interesting ones; GORM's slow-query warnings
		// on a local SQLite file are not.
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", dsn, err)
	}
	if _, err := migrate.Apply(context.Background(), db); err != nil {
		closeDB(db)
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	return &Store{db: db}, nil
}

// Close releases the underlying pool. For an in-memory database this destroys
// the data, since the shared cache only lives while a connection is open.
func (s *Store) Close() error { return closeDB(s.db) }

func closeDB(db *gorm.DB) error {
	raw, err := db.DB()
	if err != nil {
		return err
	}
	return raw.Close()
}

// SQL exposes the underlying pool so a caller can size it. Tests use it; the
// production path leaves the defaults alone.
func (s *Store) SQL() (*sql.DB, error) { return s.db.DB() }

// RecordSighting records that p was on the grid at `now`.
//
// It upserts the listing — refreshing price, title, url and last_seen, resetting
// miss_count, and clearing delisted_at so a machine Apple puts back on the grid
// counts as present again — and appends a price_history row subject to the
// dedup rule described on dedupWindow.
func (s *Store) RecordSighting(ctx context.Context, p apple.Product, specKey string, now time.Time) error {
	s.write.Lock()
	defer s.write.Unlock()

	ts := now.Unix()

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var dupe int64
		// seen_at > cutoff, not >=: a sighting exactly dedupWindow later is a
		// genuine new observation and is recorded.
		err := tx.Model(&priceRow{}).
			Where("part_number = ? AND price = ? AND seen_at > ?",
				p.PartNumber, p.Price, ts-int64(dedupWindow.Seconds())).
			Count(&dupe).Error
		if err != nil {
			return fmt.Errorf("dedup check %s: %w", p.PartNumber, err)
		}
		if dupe == 0 {
			row := priceRow{PartNumber: p.PartNumber, SpecKey: specKey, Price: p.Price, SeenAt: ts}
			if err := tx.Create(&row).Error; err != nil {
				return fmt.Errorf("insert history %s: %w", p.PartNumber, err)
			}
		}

		// was_deal is deliberately absent from both the insert and the update:
		// a fresh row defaults to 0 and the flag is sticky once set.
		err = tx.Exec(
			`INSERT INTO listing (part_number, spec_key, title, price, url, first_seen, last_seen, miss_count, delisted_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, 0, NULL)
			 ON CONFLICT(part_number) DO UPDATE SET
			     spec_key    = excluded.spec_key,
			     title       = excluded.title,
			     price       = excluded.price,
			     url         = excluded.url,
			     last_seen   = excluded.last_seen,
			     miss_count  = 0,
			     delisted_at = NULL`,
			p.PartNumber, specKey, p.Title, p.Price, p.URL, ts, ts).Error
		if err != nil {
			return fmt.Errorf("upsert listing %s: %w", p.PartNumber, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

// PriceBand summarises the price history for specKey over the last windowDays.
//
// Samples counts DISTINCT part numbers, not rows: a machine observed every day
// for a month is still one data point about what this spec sells for, and
// counting rows would inflate the confidence a notification claims.
//
// IsLowest is always false here. Whether a price is the lowest is a question
// about a candidate price the store has never seen — the caller compares its
// candidate against Low and sets the flag.
func (s *Store) PriceBand(ctx context.Context, specKey string, windowDays int, now time.Time) (match.History, error) {
	cutoff := now.Add(-time.Duration(windowDays) * 24 * time.Hour).Unix()

	// Raw SQL, not the query builder: MIN over no rows is NULL rather than zero,
	// so Low has to be scanned as a nullable and cannot ride on a plain float
	// field. Written as SQL the aggregate reads exactly as it executes.
	var band struct {
		Samples int
		Low     sql.NullFloat64
	}
	err := s.db.WithContext(ctx).Raw(
		`SELECT COUNT(DISTINCT part_number) AS samples, MIN(price) AS low
		   FROM price_history WHERE spec_key = ? AND seen_at > ?`,
		specKey, cutoff,
	).Scan(&band).Error
	if err != nil {
		return match.History{}, fmt.Errorf("price band %s: %w", specKey, err)
	}
	return match.History{Samples: band.Samples, Low: band.Low.Float64, WindowDays: windowDays}, nil
}

// ActiveListings returns every listing currently on the grid, cheapest first.
//
// Only matched products are ever recorded, so these rows are exactly "in stock
// and matching one of your rules" — the question /now asks. Cheapest first
// because the reply is read top-down and the best offer is the point.
func (s *Store) ActiveListings(ctx context.Context) ([]Listing, error) {
	var out []Listing
	err := s.db.WithContext(ctx).
		Where("delisted_at IS NULL").
		Order("price, part_number"). // part_number breaks ties so the order is stable
		Find(&out).Error
	if err != nil {
		return nil, fmt.Errorf("active listings: %w", err)
	}
	return out, nil
}

// LastScrape returns when the most recent sighting was recorded, and whether
// there has been one at all.
//
// This is what lets a reply state its own age instead of implying freshness it
// cannot vouch for. last_seen is written on every cycle for every present
// machine, so the newest one across the table is the last time a scrape
// actually succeeded.
func (s *Store) LastScrape(ctx context.Context) (time.Time, bool, error) {
	var newest sql.NullInt64
	err := s.db.WithContext(ctx).Model(&Listing{}).
		Select("MAX(last_seen)").Scan(&newest).Error
	if err != nil {
		return time.Time{}, false, fmt.Errorf("last scrape: %w", err)
	}
	if !newest.Valid {
		return time.Time{}, false, nil
	}
	return time.Unix(newest.Int64, 0), true, nil
}

// PriceChange is a listing's most recent price move: what it used to cost and
// when the change was first observed.
type PriceChange struct {
	From float64
	At   time.Time
}

// PreviousPrice returns the last price this machine carried that differs from
// its current one, or ok=false when it has only ever had one price.
//
// price_history is append-only and the dedup window suppresses only IDENTICAL
// prices, so every genuine change is on record. The query walks back to the
// most recent row whose price differs, then reports when the current price was
// first seen after it — which is when the change happened, not when the old
// price was last seen.
func (s *Store) PreviousPrice(ctx context.Context, partNumber string, current float64) (PriceChange, bool, error) {
	var prev struct {
		Price  sql.NullFloat64
		SeenAt sql.NullInt64
	}
	err := s.db.WithContext(ctx).Raw(
		`SELECT price, seen_at FROM price_history
		  WHERE part_number = ? AND price <> ?
		  ORDER BY seen_at DESC LIMIT 1`,
		partNumber, current,
	).Scan(&prev).Error
	if err != nil {
		return PriceChange{}, false, fmt.Errorf("previous price %s: %w", partNumber, err)
	}
	if !prev.Price.Valid {
		return PriceChange{}, false, nil
	}

	// When the CURRENT price first appeared after that older row. Reporting the
	// old row's own timestamp would say when the machine last cost the old
	// price, which reads as "changed 3 days ago" for a change made minutes ago.
	var changed sql.NullInt64
	err = s.db.WithContext(ctx).Raw(
		`SELECT MIN(seen_at) FROM price_history
		  WHERE part_number = ? AND price = ? AND seen_at > ?`,
		partNumber, current, prev.SeenAt.Int64,
	).Scan(&changed).Error
	if err != nil {
		return PriceChange{}, false, fmt.Errorf("price change time %s: %w", partNumber, err)
	}
	at := prev.SeenAt.Int64
	if changed.Valid {
		at = changed.Int64
	}
	return PriceChange{From: prev.Price.Float64, At: time.Unix(at, 0)}, true, nil
}

// absentQuery selects the active listings missing from presentParts. Both the
// miss-count bump and the mass-vanish denominator must mean exactly the same
// thing by "absent", so they ask the same query rather than each spelling it out.
func absentQuery(db *gorm.DB, presentParts []string) *gorm.DB {
	q := db.Model(&Listing{}).Where("delisted_at IS NULL")
	if len(presentParts) > 0 {
		q = q.Where("part_number NOT IN ?", presentParts)
	}
	return q
}

// MarkAbsent increments miss_count for every active listing whose part number
// is not in presentParts, and resets it for every one that is. The reset covers
// listings no rule matches: RecordSighting only runs for matched products, so
// without it a tracked machine whose rule was deleted keeps a stale miss_count
// and its eventual real disappearance delists early. Already-delisted rows are
// frozen — they have been reported already.
func (s *Store) MarkAbsent(ctx context.Context, presentParts []string) error {
	s.write.Lock()
	defer s.write.Unlock()

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := absentQuery(tx, presentParts).
			UpdateColumn("miss_count", gorm.Expr("miss_count + 1")).Error; err != nil {
			return err
		}
		if len(presentParts) > 0 {
			if err := tx.Model(&Listing{}).
				Where("delisted_at IS NULL AND miss_count > 0 AND part_number IN ?", presentParts).
				UpdateColumn("miss_count", 0).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("mark absent: %w", err)
	}
	return nil
}

// MissingCount reports how many active listings are absent from presentParts.
// This is the quantity the mass-vanish guard needs: subtracting the size of the
// grid from the number of tracked listings compares two different sets, since
// the grid also carries machines nobody is watching.
func (s *Store) MissingCount(ctx context.Context, presentParts []string) (int, error) {
	var n int64
	if err := absentQuery(s.db.WithContext(ctx), presentParts).Count(&n).Error; err != nil {
		return 0, fmt.Errorf("missing count: %w", err)
	}
	return int(n), nil
}

// Delist stamps delisted_at on every active listing that has been missed at
// least threshold times, and returns exactly those rows so the caller can
// notify. Because it only touches rows where delisted_at IS NULL, calling it
// twice never returns the same disappearance twice.
func (s *Store) Delist(ctx context.Context, threshold int, now time.Time) ([]Listing, error) {
	s.write.Lock()
	defer s.write.Unlock()

	// UPDATE ... RETURNING in one statement, rather than SELECT-then-UPDATE:
	// the rows reported are exactly the rows this call transitioned, with no
	// window in which a concurrent writer could change the set in between.
	var out []Listing
	err := s.db.WithContext(ctx).Raw(
		`UPDATE listing SET delisted_at = ?
		  WHERE delisted_at IS NULL AND miss_count >= ?
		 RETURNING part_number, spec_key, title, price, url, was_deal, first_seen, last_seen, miss_count, delisted_at`,
		now.Unix(), threshold,
	).Scan(&out).Error
	if err != nil {
		return nil, fmt.Errorf("delist: %w", err)
	}
	return out, nil
}

// MarkDeal remembers that a machine was a good price while it was listed, so a
// later delist notification can be limited to machines worth mourning. The flag
// is sticky: a sighting at a boring price does not clear it.
func (s *Store) MarkDeal(ctx context.Context, partNumber string) error {
	s.write.Lock()
	defer s.write.Unlock()

	err := s.db.WithContext(ctx).Model(&Listing{}).
		Where("part_number = ?", partNumber).
		UpdateColumn("was_deal", 1).Error
	if err != nil {
		return fmt.Errorf("mark deal %s: %w", partNumber, err)
	}
	return nil
}

// ActiveCount is how many listings are currently present. Callers use it as a
// sanity guard: a scrape that suddenly sees nothing is more likely a broken
// parser than Apple emptying the store.
func (s *Store) ActiveCount(ctx context.Context) (int, error) {
	var n int64
	err := s.db.WithContext(ctx).Model(&Listing{}).Where("delisted_at IS NULL").Count(&n).Error
	if err != nil {
		return 0, fmt.Errorf("active count: %w", err)
	}
	return int(n), nil
}

// FieldValues returns the distinct value of each filterable dimension across
// every listing currently in stock, keyed by field name ("model", "cpu",
// "screen", "mem", "disk") and sorted within each field.
//
// The values come from spec_key rather than from columns of their own: it is
// already model|cpu|screen|mem|disk, normalized by exactly the same rules that
// normalize a filter typed in chat, so what comes out is directly comparable to
// what a user would type. A parallel set of columns would be a second copy of
// the same facts, free to disagree with the first.
//
// Only listings still present are considered. The answer is meant to be "what
// can I filter on right now", and delisted stock would offer values that match
// nothing — which is the confusion this exists to remove.
func (s *Store) FieldValues(ctx context.Context) (map[string][]string, error) {
	var keys []string
	err := s.db.WithContext(ctx).Model(&Listing{}).
		Where("delisted_at IS NULL").
		Distinct().Pluck("spec_key", &keys).Error
	if err != nil {
		return nil, fmt.Errorf("field values: %w", err)
	}

	fields := []string{"model", "cpu", "screen", "mem", "disk"}
	seen := make(map[string]map[string]bool, len(fields))
	for _, f := range fields {
		seen[f] = map[string]bool{}
	}
	for _, key := range keys {
		parts := strings.Split(key, "|")
		// A key of the wrong shape predates a migration or was hand-edited.
		// Skipping it is better than indexing past the end.
		if len(parts) != len(fields) {
			continue
		}
		for i, f := range fields {
			// Empty means "unknown" for this product, not a value to offer:
			// a Display has no chip, and a third of tiles omit memory.
			if parts[i] != "" {
				seen[f][parts[i]] = true
			}
		}
	}

	out := make(map[string][]string, len(fields))
	for _, f := range fields {
		vals := make([]string, 0, len(seen[f]))
		for v := range seen[f] {
			vals = append(vals, v)
		}
		sortValues(vals)
		out[f] = vals
	}
	return out, nil
}

// sortValues orders a field's values by size where they have one, falling back
// to alphabetical.
//
// Plain lexicographic order puts "1tb" before "256gb" and "13inch" after
// "128gb", which reads as wrong in a list whose whole purpose is to be scanned
// by someone choosing a value. Sizes are compared in bytes so tb and gb
// interleave correctly.
func sortValues(vals []string) {
	sort.Slice(vals, func(i, j int) bool {
		a, aok := sizeOf(vals[i])
		b, bok := sizeOf(vals[j])
		if aok && bok && a != b {
			return a < b
		}
		if aok != bok {
			return aok
		}
		return vals[i] < vals[j]
	})
}

// sizeOf reads the leading number of a value like "24gb", "1tb" or "14inch",
// scaled so units compare against each other. The bool reports whether the
// value had a recognisable size at all — "macbookpro" does not.
func sizeOf(v string) (float64, bool) {
	for _, unit := range []struct {
		suffix string
		scale  float64
	}{{"tb", 1024}, {"gb", 1}, {"inch", 1}} {
		num, ok := strings.CutSuffix(v, unit.suffix)
		if !ok {
			continue
		}
		n, err := strconv.ParseFloat(num, 64)
		if err != nil {
			return 0, false
		}
		return n * unit.scale, true
	}
	return 0, false
}

// ErrNotFound reports that no listing has the requested part number. It is a
// sentinel so callers can tell "never seen" apart from a database failure —
// the runner treats the former as a new listing and the latter as unknown.
var ErrNotFound = errors.New("store: listing not found")

// Get returns one listing by part number, or ErrNotFound.
func (s *Store) Get(ctx context.Context, partNumber string) (Listing, error) {
	var l Listing
	err := s.db.WithContext(ctx).
		Where("part_number = ?", partNumber).
		Take(&l).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Listing{}, fmt.Errorf("get %s: %w", partNumber, ErrNotFound)
	}
	if err != nil {
		return Listing{}, fmt.Errorf("get %s: %w", partNumber, err)
	}
	return l, nil
}
