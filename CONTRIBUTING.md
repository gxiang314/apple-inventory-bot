# Contributing

```sh
make test-unit    # fast, offline, no database files
make test-e2e     # packages wired together against a saved page
make test-live    # hits apple.com — proves the parser still understands the page
make lint         # golangci-lint, once per build tag
make lint-fix     # apply what can be fixed mechanically
make build

make release-check  # everything above, as CI runs it
```

## Linting

`golangci-lint` with the config in [.golangci.yml](.golangci.yml). The strategy
is enable-everything-then-disable, so a linter added upstream shows up as a
failure to judge rather than passing unnoticed. Every disable carries the reason
it was turned off — a list without those decays into cargo cult.

`make lint` runs it once per build tag. A linter only sees the files its tag
compiles, so the `e2e` and `live` tiers are invisible to a plain run.

The version is pinned in the Makefile and in both workflows. An unpinned linter
turns an upstream release into a red build on a commit that changed nothing.

## Git hooks

Optional, one-time:

```sh
make hooks   # points core.hooksPath at .githooks/
```

- **pre-commit** — formats and lints the staged Go files, then re-stages them.
  Scoped to the packages you touched so it stays fast.
- **pre-push** — unit and e2e tests, plus a compile check of the live tier.

Both are escapable with `--no-verify`. A gate that cannot be bypassed gets
uninstalled instead, and there are legitimate reasons to record a
work-in-progress commit.

The hooks live in the repo rather than `.git/hooks` so they are reviewable, but
they only run after `make hooks` — cloning this repo should not silently install
anything that executes on your machine.

## Testing tiers

Three tiers, split by build tag:

1. **unit** — the default `go test ./...`. Hermetic: no network, no Docker, no
   database files.
2. **e2e** (tag `e2e`, in `acceptance/`) — the whole bot against captured Apple
   markup via `httptest`. A failure means this commit broke something.
3. **live** (tag `live`) — the real Apple store, scheduled CI only.

`test-live` is deliberately outside the normal test run: it fails when Apple
changes their markup, which is worth knowing about but not a reason to block a
commit. Nothing else compiles that tag, so `release-check` vets it explicitly.

Tests control the clock and the network. Don't introduce real time or real HTTP
into the unit or e2e tiers. [`acceptance/doc.go`](acceptance/doc.go) explains
what each tier is for and why they fail differently.

## Where code goes

`cmd/bot/main.go` only reads env, wires packages, and runs the cron and HTTP
server. Everything with a branch in it lives in `internal/` and is unit-tested —
keep `main.go` logic-free.

Package boundaries worth knowing before you move code across them:

- `internal/apple` — HTTP client and parsing of the grid's bootstrap JSON.
  `ErrNoGrid` means "Apple changed their page", distinct from a network error,
  and must stay `errors.Is`-checkable.
- `internal/match` — pure rule matching. A rule constraining `mem` never matches
  a product whose value is empty: empty means *unknown*, not *none*.
- `internal/store` — GORM over SQLite, but the schema is owned by
  `internal/migrate` (embedded, numbered, forward-only SQL). `AutoMigrate` is
  never called. Every store method takes an explicit `now`; the clock is never
  read inside the package.
- `internal/chat` vs `internal/notify` — chat renders, notify delivers. They
  vary independently; don't mix them.
- `internal/webhook` — the trust boundary. The constant-time secret check and
  the owner-id check live here and nowhere else.

A failed scrape looks exactly like a sellout, so the runner requires
`DelistAfterMisses` consecutive misses before calling something sold, refuses to
delist when more than `MaxVanishRatio` vanishes at once, and alerts after
`ParseFailAlertAfter` consecutive parse failures. Changes to delisting must
preserve those guards.
