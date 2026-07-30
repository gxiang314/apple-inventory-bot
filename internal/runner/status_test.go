package runner

import (
	"context"
	"sync"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

// The status endpoint is served from the HTTP goroutine while the cron
// goroutine is mid-scrape writing the very fields it reads. Run both at once
// under -race; without the lock this reports a data race.
func TestStatusIsSafeWhileScraping(t *testing.T) {
	grid := []apple.Product{product("P1", 44000)}
	calls := make([]fetchResult, 50)
	for i := range calls {
		calls[i] = fetchResult{products: grid}
	}
	f := &fakeFetcher{calls: calls}
	n := &fakeNotifier{}
	r, _, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { // the cron goroutine
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = r.RunOnce(context.Background())
			*clock = clock.Add(1)
		}
	}()
	go func() { // the HTTP handler goroutine
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = r.Status()
		}
	}()
	wg.Wait()
}
