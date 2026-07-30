-- The sighting dedup check filters on part_number + price + seen_at. The only
-- index so far, (spec_key, seen_at), cannot serve it, so every matched product
-- on every cycle scanned the whole append-only price_history table.
-- IF NOT EXISTS: an operator who added this index by hand must not brick the
-- upgrade over it.
CREATE INDEX IF NOT EXISTS idx_history_part_price_seen ON price_history (part_number, price, seen_at);
