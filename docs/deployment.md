# Deployment

Both `watch.yml` and the price history live in `/data`, so that has to be a
mounted volume — without it, every restart forgets the price history and
re-notifies you about machines you've already seen.

See [configuration.md](configuration.md) for what goes in `.env` and
`watch.yml`.

## How commands reach the bot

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

## Exposing it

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

## Permissions on `data/`

Create `data/` yourself rather than letting Docker create it on first start —
Docker would make it root-owned, and the container does not run as root. A
mismatch here shows up as a restart loop logging:

```
level=ERROR msg=fatal err="open /data/history.db: unable to open database file: out of memory (14)"
```

That is SQLite's `SQLITE_CANTOPEN` wearing a very misleading message: the
problem is permissions on `data/`, never memory. The container runs as uid 1000
by default; if `data/` belongs to someone else, either `sudo chown -R 1000:1000
data` or set `PUID`/`PGID` in `.env` to its owner (`stat -c '%u %g' data`).

## Upgrading

Migrations run automatically at startup and an existing database is upgraded in
place, so upgrading is just pulling the new image — your price history is
preserved.
