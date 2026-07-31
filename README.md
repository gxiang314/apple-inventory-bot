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

## Running it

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

Check on it with `docker compose logs -f`, or open <http://localhost:17999/> for
uptime and last-check status.

Create `data/` yourself, as above: letting Docker create it makes it root-owned
and the container does not run as root. See
[permissions on `data/`](docs/deployment.md#permissions-on-data) if the
container restart-loops.

## Changing what it watches

Message the bot — rules are edited from Telegram and take effect on the next
check. `watch.yml` only seeds a fresh database; the database is the source of
truth afterwards.

```
you  /watch add name=mbp16 model=macbookpro cpu=m4pro,m4max screen=16inch mem=24gb expect=80000 under=5
bot  Added rule "mbp16".
       matches: model=macbookpro · screen=16inch · cpu=m4pro,m4max · mem=24gb
       price: expect 80000, deal at 5% below
```

`/now` shows what is on the store right now matching your rules — cheapest
first, with any recent price move and how old the answer is. `/help` lists every
command, `/watch fields` the values actually in stock. Full reference:
[docs/configuration.md](docs/configuration.md).

## Documentation

- **[Configuration](docs/configuration.md)** — commands, filter fields,
  `watch.yml`, environment variables.
- **[Deployment](docs/deployment.md)** — polling vs webhook, exposing it safely,
  volume permissions, upgrading.
- **[Contributing](CONTRIBUTING.md)** — test tiers, package layout.

## LICENSE

MIT
