-- Price history and listing state for the refurb monitor.
--
-- Two tables, two jobs:
--   price_history  append-only observations, powers the 90-day band
--   listing        current presence state, powers listed/delisted alerts
--
-- Times are unix seconds (SQLite unixepoch()), not text, so window queries are
-- plain integer comparisons.

CREATE TABLE price_history (
    part_number TEXT    NOT NULL,
    spec_key    TEXT    NOT NULL, -- model|screen|mem|disk — the comparison bucket
    price       REAL    NOT NULL,
    seen_at     INTEGER NOT NULL
);

-- The 90-day band query filters on spec_key + seen_at; this covers it.
CREATE INDEX idx_history_spec_seen ON price_history (spec_key, seen_at);

CREATE TABLE listing (
    part_number TEXT PRIMARY KEY,
    spec_key    TEXT    NOT NULL,
    title       TEXT    NOT NULL,
    price       REAL    NOT NULL,
    url         TEXT    NOT NULL,
    was_deal    INTEGER NOT NULL DEFAULT 0, -- 1 if it was ever a BandDeal while listed
    first_seen  INTEGER NOT NULL,
    last_seen   INTEGER NOT NULL,
    miss_count  INTEGER NOT NULL DEFAULT 0, -- consecutive scrapes not seen; delist at threshold
    delisted_at INTEGER                     -- NULL while present
);

CREATE INDEX idx_listing_active ON listing (delisted_at, miss_count);
