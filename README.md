# Apple Refurbished Inventory Bot

Watches Apple's refurbished store and sends a Telegram message when something
you're looking for appears — with the price, how it compares to what you expect
to pay, and how it compares to what that spec has actually sold for before.

Apple's refurbished stock is one-of-a-kind: each listing is a single physical
machine that disappears once someone buys it. So the useful signal is not "is
there a MacBook Pro" but "is *this* one worth taking, right now".

## What it tells you

```
Refurbished 14-inch MacBook Pro Apple M4 Pro Chip
NT$62,900
🔥 DEAL — 12.5% below expected
90-day low (7 samples)
RAM 48gb · SSD 1tb
Ships 24 小時內
rule: mbp-14-48gb
```

- **Price**, up front, so you can judge without opening the link.
- **Against your expectation** — you set a fair price per spec; the bot says how
  far off it is, and stays quiet about machines priced above your ceiling.
- **Against real history** — the bot records every price it sees, so after a few
  weeks it can tell you whether this is the cheapest that spec has been. Until
  it has seen three separate machines of that spec it says nothing at all: one
  "sample" is the listing's own price, and a record low measured against
  yourself is not a fact.
- **Sold notices** for machines that were a good deal, so you know what you
  missed and can recalibrate.

## Changing what it watches, from Telegram

Message the bot and it changes what the next check looks for.

| Command | What it does |
|-|-|
| `/watch list` | Show every rule and its price expectation |
| `/watch add name=<name> [field=value ...]` | Create a rule |
| `/watch set <name> <field>=<value> ...` | Change fields of an existing rule |
| `/watch rm <name>` | Delete a rule |
| `/watch seed` | Add any `watch.yml` rules that are missing |
| `/watch seed --force` | Replace every rule with `watch.yml` |
| `/watch clear` | Delete every rule |
| `/status` | Rule and listing counts |
| `/help` | The same table, in chat |

Fields are `model`, `screen`, `mem`, `disk`, `keywords`, `expect`, `under`,
`over` — the same ones `watch.yml` uses. `mem`, `disk` and `keywords` take
comma-separated lists.

```
you  /watch add name=mbp16 model=macbookpro screen=16inch mem=24gb expect=80000 under=5 over=10
bot  Added rule "mbp16".
       matches: model=macbookpro · screen=16inch · mem=24gb
       price: expect 80000, deal at 5% below, silent above 10%

you  /watch set mbp16 expect=74000
bot  Updated rule "mbp16".
       matches: model=macbookpro · screen=16inch · mem=24gb
       price: expect 74000, deal at 5% below, silent above 10%
```

Only one person can do this: the account whose id is `TELEGRAM_OWNER_ID`.
Everyone else gets no answer at all.

## Configuration

Two pieces: `watch.yml` seeds *what* to watch, `.env` holds credentials and
runtime knobs.

### watch.yml

Each rule is a spec you care about plus what you'd consider a fair price.
Omitted filters mean "don't care", so a rule can be as broad or narrow as you
like. First matching rule wins, so list specific rules above general ones.

`watch.yml` is a **seed, not a source of truth**. It populates a fresh database
once, on the first start. After that the database holds the rules and the chat
commands are how you change them — editing the file again does nothing on its
own, because overwriting rules you had edited on every restart would undo your
own work. `/watch seed` adds anything missing without touching what you changed;
`/watch seed --force` throws away the database rules and reinstates the file.

Deleting rules sticks, too. `/watch clear` on a bot seeded from `watch.yml`
leaves it empty across restarts — otherwise you could never turn it off.

```yaml
watch:
  - name: "MBP 14 high-end"
    model: macbookpro      # macbookpro | macbookneo | imac | display
    screen: 14inch
    mem: [32gb, 36gb, 48gb]  # any of these
    disk: [1tb, 2tb]
    expect: 75000          # what you consider a fair price
    under: 10              # 10% below that -> flagged as a deal
    over: 15               # 15% above that -> not notified at all

  - name: "any cheap iMac"
    model: imac
    expect: 40000
    over: 5

  - name: "Studio Display watchlist"
    model: display         # no mem/disk: displays have neither
```

`expect` is optional. Without it you get every match with no price verdict —
useful as a plain watchlist.

A full annotated example lives in
[internal/config/testdata/example.watch.yml](internal/config/testdata/example.watch.yml).

### Environment

| Key | Description | Default |
|-|-|-|
| `TELEGRAM_BOT_TOKEN` | Bot token from BotFather | required |
| `TELEGRAM_CHAT_ID` | Chat, group or channel alerts are posted to | required |
| `TELEGRAM_OWNER_ID` | Your own user id — the only account allowed to run commands | commands disabled |
| `TELEGRAM_WEBHOOK_SECRET` | Shared secret Telegram sends with every update | required with a webhook URL |
| `TELEGRAM_WEBHOOK_URL` | Public URL of the webhook. Leave it empty and the bot polls instead | poll |
| `LIST_URL` | Store page to watch | Taiwan Mac refurb grid |
| `COOKIES` | Only needed if Apple gates the page in your region | empty |
| `CRON_EXPR` | Check schedule | `*/1 * * * *` |
| `PORT` | Port the liveness page and webhook listen on | `17999` |
| `WATCH_CONFIG` | Path to watch.yml | `/data/watch.yml` |
| `DB_PATH` | Path to the price-history database | `/data/history.db` |
| `HISTORY_WINDOW_DAYS` | Days of history used to judge "cheap" | `90` |
| `DELIST_AFTER_MISSES` | Consecutive misses before calling something sold | `3` |
| `MAX_VANISH_RATIO` | Skip delisting if more than this fraction vanishes at once | `0.5` |
| `PARSE_FAIL_ALERT_AFTER` | Consecutive parse failures before warning you | `3` |

The last three exist because a failed scrape looks exactly like a sellout. If
Apple blocks a request or changes their page, the bot would otherwise announce
that everything sold at once. Instead it needs to miss a machine several times
in a row before believing it, refuses to act when too much vanishes at once, and
tells you when it can't read the page at all.

`TELEGRAM_OWNER_ID` and `TELEGRAM_CHAT_ID` are different things and are often
different numbers. `TELEGRAM_CHAT_ID` is where alerts go, and may be a group.
`TELEGRAM_OWNER_ID` is *who is allowed to give orders* — one personal account.
Leave it unset and commands are switched off entirely; the bot still watches and
still alerts.

Generate the secret as 32 random bytes, base64url:

```sh
openssl rand -base64 32 | tr '+/' '-_' | tr -d '='
```

Telegram accepts only `A-Za-z0-9_-` in this value and rejects anything else, so
the bot refuses to start on an illegal one rather than starting up healthy and
never receiving a single update.

### How commands reach the bot

Sending alerts and receiving commands are separate directions, and only the
second one needs anything from you. Alerts are the bot calling Telegram, which
works from anywhere. Commands are the other way round, and Telegram offers two
ways to hand them over:

**Polling — the default, and nothing to configure.** Leave
`TELEGRAM_WEBHOOK_URL` empty and the bot asks Telegram for new messages over a
connection it opens itself. No domain, no port forwarding, no certificate, no
inbound firewall rule. Everything is outbound, exactly like the alerts. This is
the right choice for a bot on a home server, and it is what runs if you do
nothing.

**Webhook — Telegram calls you.** Set `TELEGRAM_WEBHOOK_URL` to a public HTTPS
address and the bot registers it at startup; Telegram then POSTs each message to
`/webhook/telegram`. This needs that address to actually be reachable from the
internet, which is the part that costs you a domain and a reverse proxy. Worth
it at scale; unnecessary for one person.

They are mutually exclusive — Telegram refuses `getUpdates` while a webhook is
registered — so the bot clears any stale registration before it starts polling.
Either way the sender check is identical: a message is executed only if it came
from `TELEGRAM_OWNER_ID`. Being able to message the bot is not the same as being
allowed to command it, and anyone can message a bot.

### Exposing it

You only need this section if you set `TELEGRAM_WEBHOOK_URL`. When polling, the
bot serves no command route at all and nothing needs to be reachable.

Only `/webhook/telegram` needs to be reachable from the internet. `/` is a
liveness page and is for you, not the public.

That webhook URL is world-reachable — anyone who finds it can POST to it. The
secret is the only thing standing between a stranger and your rule set: every
request without it is dropped before the body is even read, and even a request
carrying the secret is ignored unless the sender is `TELEGRAM_OWNER_ID`. Treat
the secret like the bot token, and serve it over HTTPS so it isn't sent in the
clear.

### Upgrading

Migrations run automatically at startup. An existing database is upgraded in
place and your price history is preserved, so upgrading is just pulling the new
image.

## Running it

Both `watch.yml` and the price history live in `/data`, so that has to be a
mounted volume — without it, every restart forgets the price history and
re-notifies you about machines you've already seen.

```sh
git clone https://github.com/gxiang314/apple-inventory-bot.git
cd apple-inventory-bot
cp .env.example .env                                   # fill in the Telegram values
mkdir -p data
cp internal/config/testdata/example.watch.yml data/watch.yml   # then edit it
docker compose pull && docker compose up -d
```

That runs the released image from GHCR. To build from your checkout instead —
you're developing, or there is no published image for your platform — use
`docker compose up -d --build`.

Check on it with `docker compose logs -f`, or open
<http://localhost:17999/> for uptime and last-check status.

Create `data/` yourself, as in the snippet above, rather than letting Docker
create it on first start — Docker would make it root-owned, and the container
does not run as root. A mismatch here shows up as a restart loop logging:

```
level=ERROR msg=fatal err="open /data/history.db: unable to open database file: out of memory (14)"
```

That is SQLite's `SQLITE_CANTOPEN` wearing a very misleading message: the
problem is permissions on `data/`, never memory. The container runs as uid 1000
by default; if `data/` belongs to someone else, either `sudo chown -R 1000:1000
data` or set `PUID`/`PGID` in `.env` to its owner (`stat -c '%u %g' data`).

### runtipi

Point the volume at the app's data directory:

```yaml
volumes:
  - ${APP_DATA_DIR}/data:/data
```

Then put `watch.yml` in `runtipi/app-data/<store>/apple-inventory-bot/data/`
on the host and edit it there directly. Any compose overrides belong in
`runtipi/user-config/<store>/apple-inventory-bot/` so an app update doesn't
overwrite them.

## Development

```sh
make test-unit    # fast, offline, no database files
make test-e2e     # packages wired together against a saved page
make test-live    # hits apple.com — proves the parser still understands the page
make lint
make build
```

`test-live` is deliberately outside the normal test run: it fails when Apple
changes their markup, which is a real thing you want to know about but not a
reason to block a commit. CI runs it on a schedule and opens an issue when it
breaks.

## LICENSE

MIT
