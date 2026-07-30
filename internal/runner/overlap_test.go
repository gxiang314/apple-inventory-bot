package runner

import (
	"context"
	"errors"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
)

// blockingFetcher parks Fetch until released, so a test can hold one cycle
// mid-flight while poking at the runner from another goroutine.
type blockingFetcher struct {
	entered chan struct{} // closed-ish signal that Fetch is running
	release chan struct{}
}

func (f *blockingFetcher) Fetch(context.Context, string) ([]apple.Product, error) {
	f.entered <- struct{}{}
	<-f.release
	return nil, errors.New("released")
}

func (f *blockingFetcher) Backfill(_ context.Context, ps []apple.Product) []apple.Product {
	return ps
}

// TestRunOnceSkipsWhileACycleIsInFlight pins the overlap guard. The cron
// library starts every tick on its own goroutine, so a cycle outliving the
// interval — sequential detail-page backfills make that realistic — would race
// the next one on the failure counters and double-count misses toward
// delisting. A tick that arrives mid-cycle must return immediately, having
// touched nothing.
func TestRunOnceSkipsWhileACycleIsInFlight(t *testing.T) {
	f := &blockingFetcher{entered: make(chan struct{}, 1), release: make(chan struct{})}
	r := &Runner{Fetcher: f, Tuning: DefaultTuning()}

	// Given a cycle held mid-fetch
	done := make(chan error, 1)
	go func() { done <- r.RunOnce(context.Background()) }()
	<-f.entered

	// When another tick fires — it must not reach the fetcher (Fetch would
	// block forever on `entered`, so returning at all proves the skip)
	if err := r.RunOnce(context.Background()); err != nil {
		t.Errorf("a skipped tick should be a quiet no-op, got error %v", err)
	}

	// And once the first cycle finishes, the next tick runs normally again
	close(f.release)
	<-done
	go func() { done <- r.RunOnce(context.Background()) }()
	<-f.entered
	<-done
}
