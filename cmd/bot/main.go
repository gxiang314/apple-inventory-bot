// Command bot watches Apple's refurbished store and alerts on Telegram.
//
// Everything with a branch lives in internal/runner, which is unit-tested.
// This file only reads the environment, wires the pieces together, and runs
// the cron and status server until a signal arrives.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/robfig/cron/v3"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/command"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
	"github.com/gxiang314/apple-inventory-bot/internal/notify"
	"github.com/gxiang314/apple-inventory-bot/internal/runner"
	"github.com/gxiang314/apple-inventory-bot/internal/store"
	"github.com/gxiang314/apple-inventory-bot/internal/webhook"
)

const (
	defaultCronExpr = "*/1 * * * *"
	defaultListURL  = "https://www.apple.com/tw/shop/refurbished/mac"
	defaultDBPath   = "/data/history.db"
	shutdownGrace   = 10 * time.Second
)

// version and commit are stamped at build time:
//
//	go build -ldflags "-X main.version=0.1.0 -X main.commit=$(git rev-parse --short HEAD)"
//
// They default to "dev" so a local build is obviously not a release. Both are
// logged at startup and reported by the liveness endpoint, because the first
// question about a container that is behaving oddly is which build it is.
var (
	version = "dev"
	commit  = "none"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(log)
	log.Info("starting", "version", version, "commit", commit)

	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	// Signals first: a slow startup should still be interruptible.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, missing, err := config.LoadOrEmpty(config.DefaultPath())
	if err != nil {
		return err
	}
	if missing {
		log.Warn("watch.yml not found, starting with no seed rules", "path", config.DefaultPath())
	} else {
		log.Info("watch config loaded", "path", config.DefaultPath(), "rules", len(cfg.Watch))
	}

	dbPath := env("DB_PATH", defaultDBPath)
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	log.Info("store opened", "path", dbPath)

	// The database is the source of truth for rules, since chat commands edit
	// them. The YAML is only a first-run seed.
	seeded, didSeed, err := st.SeedOnce(ctx, cfg.Watch)
	if err != nil {
		return err
	}
	if didSeed {
		log.Info("seeded rules from watch.yml", "rules", seeded)
	} else {
		log.Info("rules already seeded, leaving the database alone")
	}

	tg := &notify.Telegram{
		Token:  strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")),
		ChatID: strings.TrimSpace(os.Getenv("TELEGRAM_CHAT_ID")),
	}

	r := &runner.Runner{
		Store:      st,
		Fetcher:    apple.NewClient(apple.DefaultTimeout, os.Getenv("COOKIES")),
		Notifier:   tg,
		RuleSource: st,
		ListURL:    env("LIST_URL", defaultListURL),
		Now:        time.Now,
		Tuning:     runner.TuningFromEnv(log),
		Log:        log,
	}

	// ReleaseMode before any router is built: gin.New() in debug mode prints
	// every registered route and a startup banner to stdout.
	gin.SetMode(gin.ReleaseMode)

	// MaxAge is the cron interval, so /now's idea of "current" tracks how often
	// this deployment actually checks rather than a number hardcoded here.
	exec := &command.Executor{
		Store:   st,
		Seed:    cfg.Watch,
		Refresh: r,
		MaxAge:  runner.CronInterval(env("CRON_EXPR", defaultCronExpr), time.Now()),
		Now:     time.Now,
	}

	h, err := webhook.FromEnv(exec, tg, log)
	if err != nil {
		return err
	}
	if h != nil {
		hookURL := strings.TrimSpace(os.Getenv("TELEGRAM_WEBHOOK_URL"))
		secret := strings.TrimSpace(os.Getenv("TELEGRAM_WEBHOOK_SECRET"))
		if hookURL != "" {
			if err := tg.RegisterWebhook(ctx, log, hookURL, secret); err != nil {
				return err
			}
		} else {
			// No public address to be called back on, so ask for updates
			// instead. This is what makes commands work on a self-hosted bot
			// with no domain, no open port and no certificate.
			go func() {
				err := tg.Poll(ctx, log, func(ctx context.Context, raw json.RawMessage) {
					var u webhook.Update
					if err := json.Unmarshal(raw, &u); err != nil {
						// Never the body: it carries message text.
						log.Warn("poll: undecodable update", "err", err)
						return
					}
					// Same authorization path as the webhook: being able to
					// message the bot is not being its owner.
					h.Dispatch(ctx, u)
				})
				if err != nil && ctx.Err() == nil {
					log.Error("command polling stopped", "err", err)
					stop() // commands are dead; do not look healthy
				}
			}()
		}
	}

	srv := newServer(buildRouter(h, log))
	go func() {
		// "commands" reports whether the WEBHOOK ROUTE is served, not whether
		// commands work: they also work over polling, which registers no route.
		log.Info("http server listening", "addr", srv.Addr, "webhook_route", h != nil && h.ServesHTTP())
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server", "err", err)
			stop() // a dead endpoint should not leave a half-running bot
		}
	}()

	sched := startCron(ctx, r, log)

	<-ctx.Done()
	log.Info("shutting down")

	// Stop scheduling, then wait for a cycle already in flight: killing it
	// mid-write is how the sqlite file gets a partial transaction.
	cronCtx := sched.Stop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("status server shutdown", "err", err)
	}
	select {
	case <-cronCtx.Done():
		log.Info("in-flight scrape finished")
	case <-shutdownCtx.Done():
		log.Warn("gave up waiting for the in-flight scrape", "grace", shutdownGrace)
	}
	return nil
}

// startCron schedules the scrape. An unparsable CRON_EXPR falls back to the
// default rather than exiting: a typo in a knob should not take the bot down.
func startCron(ctx context.Context, r *runner.Runner, log *slog.Logger) *cron.Cron {
	// The same parser /now measures the interval with, so the two cannot
	// disagree about what a valid expression means.
	sched := cron.New(cron.WithParser(runner.CronParser))

	tick := func() {
		if err := r.RunOnce(ctx); err != nil {
			log.Warn("scrape cycle failed", "err", err)
		}
	}

	expr := env("CRON_EXPR", defaultCronExpr)
	if _, err := sched.AddFunc(expr, tick); err != nil {
		log.Warn("invalid CRON_EXPR, falling back", "expr", expr, "default", defaultCronExpr, "err", err)
		expr = defaultCronExpr
		if _, err := sched.AddFunc(expr, tick); err != nil {
			// The default is a compile-time constant; if it does not parse the
			// binary is broken, not the environment.
			log.Error("default cron expression rejected", "err", err)
		}
	}
	log.Info("cron scheduled", "expr", expr)
	sched.Start()
	return sched
}

// buildRouter builds the public HTTP surface: liveness, plus the command
// webhook when one is configured.
//
// A nil handler means commands are disabled, and the route is then not
// registered at all rather than registered and guarded — an absent route cannot
// be reached by a request that gets the guard wrong.
//
// The runner is deliberately NOT a parameter: Runner.Status() carries the last
// alert's text, which is personal shopping intent, and this surface is public.
// Keeping the runner out of reach here is what keeps a future route from
// wiring it in casually.
func buildRouter(h *webhook.Handler, log *slog.Logger) *gin.Engine {
	start := time.Now()

	// Not gin.Default(): its Logger writes one line per request to stdout,
	// including the full path, which on a public endpoint is attacker-controlled
	// content in the logs at attacker-chosen volume. Recovery stays — it is what
	// keeps a panic from killing the process.
	g := gin.New()
	g.Use(gin.Recovery(), slogMiddleware(log))

	// Telegram connects directly and nothing here trusts a client-supplied
	// address, so no proxy header is honoured: with trusted proxies left at
	// Gin's default, ClientIP() returns whatever X-Forwarded-For claims, which
	// would put a forged address in the rejection logs.
	if err := g.SetTrustedProxies(nil); err != nil {
		log.Error("could not clear trusted proxies", "err", err)
	}

	// Liveness only. Runner.Status() carries the last alert's text — product,
	// exact price, the rule name, and by implication the owner's price ceiling.
	// That is personal shopping intent, and this endpoint is public. The detailed
	// view is the authenticated /status command instead.
	//
	// The build identity is included: it is public information anyway (the repo
	// and its tags are), and it answers the first question anyone asks about a
	// container that is misbehaving.
	g.GET("/", func(c *gin.Context) {
		c.String(http.StatusOK, "Running %s\nVersion %s (%s)\n",
			time.Since(start).Round(time.Second), version, commit)
	})

	// ServesHTTP is false for a polling handler, which has no secret to check;
	// registering the route anyway would authenticate every caller equally.
	if h != nil && h.ServesHTTP() {
		g.POST("/webhook/telegram", h.Handle)
	}
	return g
}

// slogMiddleware logs one line per request: method, route, status, duration.
//
// It logs the matched ROUTE, never the raw path, and never the query string, the
// body or any header. The path of a public endpoint is attacker-controlled, and
// the body carries message text.
func slogMiddleware(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		log.Info("http",
			"method", c.Request.Method,
			"route", c.FullPath(), // "" for an unmatched request, by design
			"status", c.Writer.Status(),
			"dur", time.Since(start).Round(time.Millisecond),
		)
	}
}

// newServer wraps the router in a server with every timeout set. Bodies are read
// now that the webhook exists, so ReadHeaderTimeout alone no longer bounds a
// request: a slow body or an idle kept-alive connection would hold a goroutine
// and a file descriptor indefinitely.
func newServer(h http.Handler) *http.Server {
	return &http.Server{
		Addr:              ":" + env("PORT", "17999"),
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
