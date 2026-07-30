package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/command"
	"github.com/gxiang314/apple-inventory-bot/internal/store"
	"github.com/gxiang314/apple-inventory-bot/internal/webhook"
)

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// nopSender stands in for the Telegram client: these tests are about which
// routes exist, not about delivery.
type nopSender struct{}

func (nopSender) Send(context.Context, string) error { return nil }

// TestLivenessEndpointLeaksNothing proves the public root endpoint reports
// uptime and nothing else. Runner.Status() carries the last alert's full text —
// product, exact price, the user's rule name and by implication their price
// ceiling — which is personal shopping intent that must not be public.
func TestLivenessEndpointLeaksNothing(t *testing.T) {
	// Given a router; the runner cannot even be wired in — buildRouter does not
	// accept one, which is itself the guarantee this test pins.
	srv := httptest.NewServer(buildRouter(nil, discardLog()))
	t.Cleanup(srv.Close)

	// When the root endpoint is fetched
	resp, err := srv.Client().Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	got := string(body)

	// Then it answers 200 as plain text with uptime
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status: got %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("content type: got %q, want text/plain; charset=utf-8", ct)
	}
	if !strings.Contains(got, "Running") {
		t.Errorf("expected uptime in the body, got %q", got)
	}

	// And it carries none of the detail Runner.Status() renders
	for _, leak := range []string{"Last Message", "Last Checked"} {
		if strings.Contains(got, leak) {
			t.Errorf("the liveness body leaks %q: %q", leak, got)
		}
	}
}

// TestWebhookRouteRegistration proves the route exists only when a handler was
// built. Which configurations produce a handler — and which are startup errors —
// is internal/webhook's contract and is tested there; this is only the wiring.
func TestWebhookRouteRegistration(t *testing.T) {
	tests := []struct {
		name       string
		enabled    bool
		wantStatus int
	}{
		{
			name:       "Given commands are enabled, When the router is built, Then the webhook route exists",
			enabled:    true,
			wantStatus: http.StatusOK,
		},
		{
			name:       "Given commands are disabled, When the router is built, Then the route is absent",
			enabled:    false,
			wantStatus: http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given an in-memory store and a handler only when enabled
			st, err := store.Open(store.OpenMemory(t.Name()))
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			t.Cleanup(func() { st.Close() })

			var h *webhook.Handler
			if tt.enabled {
				h, err = webhook.New(webhook.Config{
					Secret:   "a-secret",
					OwnerID:  4242,
					Executor: &command.Executor{Store: st},
					Sender:   nopSender{},
					Log:      discardLog(),
				})
				if err != nil {
					t.Fatalf("new handler: %v", err)
				}
			}

			// When the router is built and the webhook path is posted to
			srv := httptest.NewServer(buildRouter(h, discardLog()))
			t.Cleanup(srv.Close)

			resp, err := srv.Client().Post(srv.URL+"/webhook/telegram", "application/json", strings.NewReader(`{}`))
			if err != nil {
				t.Fatalf("post: %v", err)
			}
			defer resp.Body.Close()

			// Then the route answers only when commands are enabled
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("webhook status: got %d, want %d", resp.StatusCode, tt.wantStatus)
			}
		})
	}
}

// TestServerTimeouts proves the bodies the webhook now reads cannot be dribbled
// out to hold a connection open forever.
func TestServerTimeouts(t *testing.T) {
	// Given the production server
	srv := newServer(buildRouter(nil, discardLog()))

	// Then every timeout is set
	if srv.ReadHeaderTimeout == 0 {
		t.Error("ReadHeaderTimeout is unset")
	}
	if srv.ReadTimeout == 0 {
		t.Error("ReadTimeout is unset")
	}
	if srv.WriteTimeout == 0 {
		t.Error("WriteTimeout is unset")
	}
	if srv.IdleTimeout == 0 {
		t.Error("IdleTimeout is unset")
	}
}
