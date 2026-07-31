# Configuration

Two pieces: `watch.yml` seeds *what* to watch, `.env` holds credentials and
runtime knobs.

## Telegram commands

Message the bot and it changes what the next check looks for.

| Command | What it does |
|-|-|
| `/now` | What is on the store right now matching your rules |
| `/watch list` | Show every rule and its price expectation |
| `/watch fields` | Values that are in stock right now |
| `/watch add name=<name> [field=value ...]` | Create a rule |
| `/watch set <name> <field>=<value> ...` | Change fields of an existing rule |
| `/watch rm <name>` | Delete a rule |
| `/watch seed` | Add any `watch.yml` rules that are missing |
| `/watch seed --force` | Replace every rule with `watch.yml` |
| `/watch clear` | Delete every rule |
| `/status` | Rule and listing counts |
| `/help` | The same tables, in chat |

Only one person can do this: the account whose id is `TELEGRAM_OWNER_ID`.
Everyone else gets no answer at all.

### `/now`

Alerts arrive when something appears. `/now` answers the other question — what
is on the store *at this moment* that matches your rules — cheapest first.

```
3 matches right now — checked 2h ago

24 吋 iMac Apple M4 晶片
NT$42,200
RAM 16gb · SSD 512gb
https://apple.com/tw/shop/product/...

16 吋 MacBook Pro Apple M4 Pro 晶片
NT$73,600  ↓ from NT$78,000 (2h ago)
RAM 48gb · SSD 1tb
https://apple.com/tw/shop/product/...
```

Every reply says how old it is, and re-checks the store first when the stored
answer is older than one check interval — so `/now` means *now* whether
`CRON_EXPR` fires every minute or every hour. Within that interval it answers
from what the last check found, so repeated `/now` does not hammer Apple.

Price moves come from recorded history, not a guess: `↓ from NT$78,000 (2h ago)`
means the bot saw both prices. A machine whose price never moved shows no arrow.

If Apple can't be reached, the reply is the last known answer with its true age
rather than an error — those machines really were listed then.

## Fields

The same fields `watch.yml` uses. Values below are examples — run
**`/watch fields`** for what is actually in stock, which is the list that cannot
go stale.

| Field | Takes | Example values |
|-|-|-|
| `model` | one value | `macbookpro`, `macbookair`, `macbookneo`, `imac`, `display` |
| `cpu` | list, any-of | `m4`, `m4pro`, `m4max`, `a18pro` |
| `screen` | one value | `13inch`, `14inch`, `16inch`, `24inch` |
| `mem` | list, any-of | `16gb`, `24gb`, `32gb`, `48gb` |
| `disk` | list, any-of | `512gb`, `1tb`, `2tb` |
| `keywords` | list, **all** must match | free text found in the title |
| `expect` | number | the price you consider fair |
| `under` | number | percent below `expect` that counts as a deal |
| `over` | number | percent above `expect` that is silenced |

`mem=24gb,32gb` matches **either**. `keywords` is the exception — every keyword
must appear. `model` and `screen` hold exactly one value, so a comma in them is
refused rather than stored as a value nothing can match.

`cpu` is read from the product title, so it covers chips Apple's own filters
don't expose. Values drop spaces and case: *M4 Pro* is `m4pro`.

A rule may name something that is out of stock — that is how you wait for it.
The reply says so, because that is also what a typo looks like.

```
you  /watch add name=mbp16 model=macbookpro cpu=m4pro,m4max screen=16inch mem=24gb expect=80000 under=5 over=10
bot  Added rule "mbp16".
       matches: model=macbookpro · screen=16inch · cpu=m4pro,m4max · mem=24gb
       price: expect 80000, deal at 5% below, silent above 10%

you  /watch set mbp16 expect=74000
bot  Updated rule "mbp16".
       matches: model=macbookpro · screen=16inch · cpu=m4pro,m4max · mem=24gb
       price: expect 74000, deal at 5% below, silent above 10%
```

## watch.yml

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
    model: macbookpro      # one value; see /watch fields
    cpu: [m4pro, m4max]    # any of these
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
[internal/config/testdata/example.watch.yml](../internal/config/testdata/example.watch.yml).

## Environment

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
