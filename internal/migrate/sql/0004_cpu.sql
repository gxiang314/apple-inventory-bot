-- Adds the cpu filter and widens the price-history bucket to carry it.
--
-- cpu is a JSON array like mem and disk: the chip is any-of, because "M4 or M4
-- Pro" is a sensible thing to watch for and a single value could not say it.
ALTER TABLE rule ADD COLUMN cpu TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(cpu));

-- spec_key gains a cpu segment, going from model|screen|mem|disk to
-- model|cpu|screen|mem|disk. Existing keys are rewritten rather than left
-- alone: match.SpecKey now emits five segments, so a stored four-segment key
-- would never be found again. Every price observation behind it would still be
-- on disk but invisible to the 90-day band, which silently reports "not enough
-- samples" for specs the bot has watched for months.
--
-- The empty segment is inserted after the FIRST separator, matching where
-- SpecKey puts CPU. Rows already holding five segments are skipped so a rerun
-- cannot widen a key twice; SQLite runs each migration in its own transaction,
-- but this keeps the statement itself idempotent.
--
-- Backfilling the real chip is deliberately not attempted. It is only derivable
-- from the title, and only for rows whose listing still exists — delisted
-- machines are gone. Leaving it empty means old observations bucket as
-- "chip unknown" and new ones bucket by chip, so the band rebuilds as stock is
-- re-seen rather than reporting a number blended across two different machines.
UPDATE price_history
   SET spec_key = substr(spec_key, 1, instr(spec_key, '|')) || '|' ||
                  substr(spec_key, instr(spec_key, '|') + 1)
 WHERE instr(spec_key, '|') > 0
   AND length(spec_key) - length(replace(spec_key, '|', '')) = 3;

UPDATE listing
   SET spec_key = substr(spec_key, 1, instr(spec_key, '|')) || '|' ||
                  substr(spec_key, instr(spec_key, '|') + 1)
 WHERE instr(spec_key, '|') > 0
   AND length(spec_key) - length(replace(spec_key, '|', '')) = 3;
