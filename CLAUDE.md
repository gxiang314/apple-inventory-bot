# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

A Go bot that scrapes Apple's refurbished store (Taiwan Mac grid by default), matches listings against user-defined rules, records price history in SQLite, and alerts via Telegram. Rules are editable at runtime through Telegram `/watch` commands; `watch.yml` only seeds a fresh database and the DB is the source of truth afterward.

## Commands

```sh
make test           # unit then e2e (CI gating order)
make test-unit      # go test ./... -race — hermetic, no network/Docker/disk DB
make test-e2e       # go test -tags=e2e ./... — real packages against captured fixtures, still offline
make test-live      # hits the real Apple store; scheduled CI only, red means "Apple changed their page"
make lint           # go vet + gofmt check
make build          # builds ./cmd/bot with version ldflags
make release-check  # full pre-release gate: CGO_ENABLED=0 build, vet all tags (incl. live), gofmt, -count=1 tests
```

Run a single test: `go test ./internal/runner -run TestName -race` (add `-tags=e2e` for acceptance-tier tests in `acceptance/`).

## Architecture

`cmd/bot/main.go` only reads env, wires packages, and runs the cron + Gin status/webhook server. **Everything with a branch lives in `internal/` and is unit-tested** — keep main.go logic-free.

Two independent flows share the store:

- **Scrape cycle** (`internal/runner`) — owns one cycle: fetch → backfill → match → record → notify → delist. Consumes narrow interfaces (`Fetcher`, `Notifier`, `RuleSource`) so tests script everything without HTTP.
- **Command flow** (`internal/webhook` → `internal/command`) — Telegram webhook edits rules in the DB.

Package boundaries that matter:

- `internal/apple` — HTTP client + parsing of the grid's bootstrap JSON out of the page (goquery + gjson). `ErrNoGrid` is a sentinel meaning "Apple changed their page" — distinct from network errors, must stay `errors.Is`-checkable.
- `internal/match` — pure rule matching. A rule constraining Mem/Disk never matches a product whose value is empty ("unknown", not "none"); the runner backfills those fields before matching.
- `internal/store` — GORM over SQLite, but **schema is owned by `internal/migrate`** (embedded, numbered, forward-only plain-SQL files in `migrate/sql/`); AutoMigrate is never called, and models carry explicit column tags. Every store method takes an explicit `now` — no clock reads inside the package.
- `internal/chat` vs `internal/notify` — chat is pure rendering (per-platform: Telegram HTML, etc.); notify is delivery. They vary independently; don't mix them.
- `internal/webhook` — the trust boundary. Secret check (constant-time) and owner-id check live here and nowhere else; everything downstream assumes an authorized caller.

Distrust-the-input guards: a failed scrape looks exactly like a sellout, so the runner requires `DelistAfterMisses` consecutive misses before calling something sold, refuses to delist when more than `MaxVanishRatio` vanishes at once, and alerts after `ParseFailAlertAfter` consecutive parse failures. Changes to delisting logic must preserve these guards.

## Testing tiers

Three tiers, split by build tag (see `acceptance/doc.go`):

1. **Unit** — default `go test ./...`.
2. **e2e** (tag `e2e`, in `acceptance/`) — whole bot against captured Apple markup via httptest; a failure means this commit broke something. Scenarios are code-first Given/When/Then in nested `t.Run` — no .feature files, no step registry.
3. **live** (tag `live`) — real Apple store, scheduled CI watchdog only. Nothing else compiles this tag, so `release-check` vets it explicitly.

Tests control the clock and network; don't introduce real time or real HTTP into unit/e2e tiers.
