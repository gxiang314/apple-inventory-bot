-- Monitoring rules. The database is the source of truth; watch.yml is only a
-- seed of sensible defaults for a fresh install (see store.SeedOnce).
--
-- mem, disk and keywords are []string in config.Rule and are stored as JSON
-- arrays rather than child tables: a rule is always read and written whole, so
-- a child table would buy nothing but three joins and a transaction per write.
-- json_valid() keeps a hand-edited database honest.
--
-- COLLATE NOCASE on the name is the case-insensitive uniqueness rule, enforced
-- by SQLite rather than by app code. config.Validate already rejects duplicate
-- rule names case-insensitively; if storage disagreed, a name YAML calls a
-- duplicate could exist twice in the database. The stored spelling is kept
-- exactly as written — NOCASE affects comparison, not what is returned.
CREATE TABLE rule (
    name     TEXT PRIMARY KEY COLLATE NOCASE,
    model    TEXT NOT NULL DEFAULT '',
    screen   TEXT NOT NULL DEFAULT '',
    mem      TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(mem)),
    disk     TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(disk)),
    keywords TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(keywords)),
    expect   REAL NOT NULL DEFAULT 0,
    under    REAL NOT NULL DEFAULT 0,
    over     REAL NOT NULL DEFAULT 0
);

-- Small key/value store for facts about the database itself. Currently one key,
-- "rules_seeded": its presence means the YAML seed has already run, so a user
-- who deletes every rule does not get them restored on the next restart.
CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
