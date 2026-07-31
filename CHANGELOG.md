# Changelog

All notable changes to this project are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.3.0] - 2026-07-31

### Added

- **Filter on the chip.** Apple publishes no chip attribute on the refurb grid,
  so "M4 Pro" was only expressible as a keyword substring of a localised title.
  `cpu` is now a real any-of filter alongside `mem` and `disk`:
  `cpu=m4pro,m4max` matches either.

  The chip is read from the title using Apple's own naming grammar, so it covers
  machines their filters cannot express — including the A-series MacBook Neo,
  which an M-series list would have missed entirely.

- **`/watch fields` — the values that are actually in stock.** Nothing told you
  what a filter would accept: `/help` said `model=..` and the only real list
  lived in a YAML comment. This reads the distinct values out of current stock,
  so it cannot go stale the way a hand-maintained table does. Sizes read
  smallest-first (`256gb, 512gb, 1tb`) rather than alphabetically.

- **`/now` — what is on the store right now.** Alerts tell you when something
  appears; this answers the other question, listing everything matching your
  rules cheapest first, with any recent price move.

  Every reply states how old it is, and re-checks the store first when the last
  check is older than one `CRON_EXPR` interval — so `/now` means *now* whether
  the bot checks every minute or every hour. Within that interval it answers
  from the last check, so repeated use never hammers Apple. If Apple cannot be
  reached, the reply is the last known answer with its true age rather than an
  error: those machines really were listed then.

  Price moves come from recorded history, not a guess. `↓ from NT$78,000
  (2h ago)` means the bot saw both prices; a machine whose price never moved
  shows no arrow at all.

### Changed

- A filter value that matches nothing in stock is now flagged when you set it.
  `model=MacBook Pro` used to validate, store, and then never fire — silence
  that looks identical to "nothing has appeared yet" for days. The rule is still
  created, because watching for something not yet listed is the point of the
  bot, but the reply says so.

- A comma in `model` or `screen` is refused rather than stored. Those match
  exactly, so `macbookpro,imac` is not "either" — it is one value no product
  ever has. `/help` now states which fields take lists and which hold one value,
  and that `keywords` is the odd one where every entry must match.

- The price-history bucket includes the chip, so an M4 and an M4 Pro of the same
  size and memory no longer share a bucket and report a band spanning both.
  Existing history is migrated in place and preserved; older observations carry
  no chip, so a spec's band rebuilds as its stock is seen again rather than
  blending two different machines.

- The README is a landing page again, with the reference material split into
  `docs/configuration.md`, `docs/deployment.md` and `CONTRIBUTING.md`.

## [0.2.0] - 2026-07-30

### Added

- **Commands work without a public address.** The bot was webhook-only, so
  changing rules by message required a domain, a reverse proxy and a
  certificate. A self-hosted bot rarely has those: with `TELEGRAM_WEBHOOK_URL`
  empty it registered no webhook, Telegram had nowhere to deliver `/watch` or
  `/status`, and the bot sat silently while its logs said commands were enabled.

  Leaving that variable empty now means the bot asks Telegram for commands over
  a connection it opens itself. No domain, no port forwarding, no certificate,
  nothing reachable from outside — the same outbound direction the alerts
  already used. Setting the URL still selects the webhook and behaves as before.

  This is also the smaller attack surface. A webhook is a public endpoint anyone
  can POST to, which is why that path checks a shared secret; polling serves no
  route at all, so there is nothing to reach. The secret is now required only
  when a webhook URL is set.

### Changed

- The startup log names which transport is carrying commands, and the HTTP line
  reports whether the webhook route is served rather than whether commands work
  — the two are no longer the same question.

## [0.1.1] - 2026-07-30

### Fixed

- **Container could not write its own database.** On a host where `/data` was
  not owned by uid 10001 — which is every host, since nothing creates that uid
  — SQLite could not create `history.db` and the container restart-looped from
  the first start. The image now runs as uid 1000, the first non-system uid on
  mainstream distros and the owner of runtipi's `${APP_DATA_DIR}`, so a data
  directory created by an ordinary user is writable without intervention.

  The image's `chown` never covered this: a bind mount replaces `/data`
  wholesale, so the host directory's owner is what decides. The failure is also
  invisible on macOS, where Docker Desktop rewrites mount ownership to match the
  container's uid.

  SQLite reports this as `unable to open database file: out of memory (14)`.
  That is `SQLITE_CANTOPEN` with a misleading message — the problem was never
  memory.

- Compose now takes `PUID`/`PGID` for hosts whose data directory belongs to
  someone other than uid 1000.

## [0.1.0] - 2026-07-30

First tagged release. The bot went from a single 353-line file that told you a
machine existed, to one that tells you whether it is worth buying — and lets you
change what it watches by messaging it.

### Added

- **Price in every alert.** The old message carried title, RAM and SSD but no
  price, so judging an item meant opening the link. Price now leads, in bold.
- **Listed and sold notices.** A machine appearing is announced; a machine
  disappearing is announced too, but only when it was a good deal — refurb stock
  is one-of-a-kind, so a disappearance means someone bought it and the only
  useful version of that news is "you missed a good one".
- **Price history judgement.** Every price the bot sees is recorded, so it can
  say whether this is the cheapest that spec has been in 90 days. It stays silent
  until it has seen three separate machines of a spec: one "sample" is the
  listing's own price, and a record low measured against yourself is not a fact.
  Apple publishes no price history and its new-product pricing cannot be matched
  to refurbished stock reliably, so the bot builds its own.
- **Per-spec watch rules in `watch.yml`.** Several specs can be watched at once,
  each with its own fair price and its own tolerance above and below it. Machines
  above the ceiling are silenced entirely; deals are flagged and never silenced.
- **Chat commands.** `/watch list|add|rm|set|seed|clear`, `/status` and `/help`
  let the owner change rules without editing a file or restarting. Rules live in
  SQLite; `watch.yml` seeds a fresh database once and is not read again.
- **Single-owner authorization** on a public webhook: a required secret token
  authenticates that Telegram sent the request, and the sender's user id
  authenticates that the owner wrote it. Both are required — the token alone only
  proves Telegram relayed it, and Telegram relays messages from everyone.
- **Three guards between a failed scrape and a wave of false "sold" alerts.** A
  blocked request looks exactly like a sellout, so: an empty grid is treated as
  failure, a mass disappearance is refused, and a machine must be missing several
  scrapes running before it counts as gone.
- **Scraper-broken alert.** After several consecutive parse failures the bot says
  so, once. A monitor that has silently stopped understanding the page is
  indistinguishable from a quiet market.
- **Pluggable message rendering** (`chat.Renderer`), with Telegram HTML and plain
  text implementations, so Line, Slack and Discord do not each need their own
  copy of the message logic.
- **Versioned schema migrations**, embedded in the binary and applied at startup.
  An already-deployed database is recognised and baselined rather than rebuilt.
- **Three test tiers**: unit, offline end-to-end against a captured store page,
  and a scheduled live check against apple.com that fails only when Apple changes
  their markup.

### Fixed

- A fresh deployment with an empty `/data` volume crash-looped on
  `opening /data/watch.yml: no such file or directory`. A missing `watch.yml`
  is now treated exactly like an empty one — the database is the source of
  truth and the file only seeds it — so the bot starts with zero rules and
  logs a warning instead of dying.
- Memory backfill ran *after* filtering, so the roughly one third of tiles where
  Apple omits `tsMemorySize` could never match a rule naming memory.
- HTTP status codes were never checked, so a 500 or a block page was parsed as an
  empty catalogue — which, before the guards above, read as "everything sold".
- The product detail fetch had no timeout.
- `SIGTERM` could not stop the bot: it blocked on a channel nobody ever closed,
  so the container had to be killed and a scrape could be cut off mid-write.
- Notifications reported the raw ISO currency code (`TWD19,600`) instead of the
  symbol Apple displays (`NT$19,600`).
- A rule edit could report machines as sold while they sat on the grid, because
  presence was collected only for products matching a rule while absence was
  counted against every tracked listing.
- The mass-disappearance guard compared two different sets and could compute a
  negative count, waving through the total wipeout it existed to stop.
- The status endpoint raced the scrape loop on the fields it reported.
- `NaN` and `Inf` passed validation — every comparison against `NaN` is false, so
  such a rule validated cleanly and then reported "normal price" for every price
  forever: a monitor that can never fire and never complains.
- The shipped example `watch.yml` used values Apple never emits (`MacBook Pro`,
  `14 inch` rather than `macbookpro`, `14inch`), so the file users were told to
  copy matched nothing while parsing and validating perfectly.

[Unreleased]: https://github.com/gxiang314/apple-inventory-bot/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/gxiang314/apple-inventory-bot/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/gxiang314/apple-inventory-bot/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/gxiang314/apple-inventory-bot/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/gxiang314/apple-inventory-bot/releases/tag/v0.1.0
