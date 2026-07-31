package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

// failingRuleSource always errors, standing in for a database that has gone
// away mid-cycle.
type failingRuleSource struct{ err error }

func (f failingRuleSource) Rules(context.Context) ([]config.Rule, error) {
	return nil, f.err
}

// blockingRuleSource hands back a fixed rule set and signals when RunOnce has
// taken its snapshot, so a test can mutate rules strictly mid-cycle. It blocks
// only the first call: a second call within one cycle means the runner is
// re-reading rules per product instead of snapshotting, which `calls` records
// so the test can say so rather than deadlock.
type blockingRuleSource struct {
	mu     sync.Mutex
	rules  []config.Rule
	calls  int
	taken  chan struct{}
	resume chan struct{}
}

func (b *blockingRuleSource) Rules(context.Context) ([]config.Rule, error) {
	b.mu.Lock()
	// Read the field first, then let the test proceed: the source has served
	// this set, and what the test mutates afterwards is the *next* cycle's.
	rules := b.rules
	b.calls++
	first := b.calls == 1
	b.mu.Unlock()

	if first {
		close(b.taken)
		<-b.resume
	}
	return rules, nil
}

func (b *blockingRuleSource) callCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

func TestRulesAreReadFromTheStore(t *testing.T) {
	// Given a rule written through the store and no static Rules field,
	// When a cycle runs against a product that rule matches,
	// Then the product is notified.
	f := &fakeFetcher{calls: []fetchResult{{products: []apple.Product{product("MXY1", 40000)}}}}
	n := &fakeNotifier{}
	r, st, clock := newRunner(t, f, n, nil)
	r.RuleSource = st

	if err := st.PutRule(context.Background(), watchRule()); err != nil {
		t.Fatalf("put rule: %v", err)
	}

	runOnce(t, r, clock)

	if got := countListed(n.sent, "MXY1"); got != 1 {
		t.Fatalf("listed notifications for MXY1 = %d, want 1\n%s", got, n.joined())
	}
}

func TestFailingRuleSourceSkipsTheCycleWithoutDelisting(t *testing.T) {
	// Ten tracked machines, one of which leaves the grid while the rule source
	// is broken. The numbers matter: with a single tracked product that never
	// leaves, nothing would be delisted whether the guard fires or not, and the
	// test passes for the wrong reason. One in ten is a 0.1 vanish ratio, well
	// under MaxVanishRatio, so guard 2 cannot mask the result either — only the
	// early return on a failed rule load can protect the listing.
	full := make([]apple.Product, 0, 10)
	for i := 0; i < 10; i++ {
		full = append(full, product(fmt.Sprintf("MXY%d", i), 40000))
	}
	shrunk := full[:9] // MXY9 is gone

	f := &fakeFetcher{calls: []fetchResult{
		{products: full},
		{products: shrunk},
		{products: shrunk},
		{products: shrunk},
		{products: shrunk},
		{products: shrunk},
	}}
	n := &fakeNotifier{}
	r, st, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	// Given ten machines tracked from a healthy cycle
	runOnce(t, r, clock)

	before, err := st.ActiveCount(context.Background())
	if err != nil {
		t.Fatalf("active count: %v", err)
	}
	if before != 10 {
		t.Fatalf("active listings after the healthy cycle = %d, want 10", before)
	}

	// When the rule source breaks and one machine leaves the grid for longer
	// than the delist threshold
	r.RuleSource = failingRuleSource{err: errors.New("database is gone")}
	for i := 0; i < 5; i++ {
		runOnce(t, r, clock)
	}

	// Then nothing was delisted: rules we cannot read are not rules that
	// vanished, and a machine still for sale must not be reported sold because
	// the database hiccuped.
	after, err := st.ActiveCount(context.Background())
	if err != nil {
		t.Fatalf("active count: %v", err)
	}
	if after != before {
		t.Fatalf("active listings = %d, want %d: a failed rule load must not delist anything", after, before)
	}
	if strings.Contains(n.joined(), "SOLD") {
		t.Errorf("a sold notice was sent while the rule source was failing:\n%s", n.joined())
	}
}

func TestRuleChangesMidCycleApplyToTheNextCycle(t *testing.T) {
	// Given a cycle that has already taken its rule snapshot,
	// When the rules are replaced while that cycle is still running,
	// Then the running cycle uses the old set and the next cycle the new one.
	src := &blockingRuleSource{
		rules:  []config.Rule{watchRule()},
		taken:  make(chan struct{}),
		resume: make(chan struct{}),
	}
	f := &fakeFetcher{calls: []fetchResult{
		{products: []apple.Product{product("MXY1", 40000)}},
		{products: []apple.Product{product("MXY2", 40000)}},
	}}
	n := &fakeNotifier{}
	r, _, clock := newRunner(t, f, n, nil)
	r.RuleSource = src

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.RunOnce(context.Background())
	}()

	<-src.taken
	// Mid-cycle edit: nothing matches any more.
	src.rules = nil
	r.SetRules(nil)
	close(src.resume)
	<-done

	if got := src.callCount(); got != 1 {
		t.Fatalf("rule source consulted %d times in one cycle, want 1 — the whole cycle must run off a single snapshot", got)
	}
	if got := countListed(n.sent, "MXY1"); got != 1 {
		t.Fatalf("listed notifications for MXY1 = %d, want 1 — the snapshot taken at the top of the cycle must survive a mid-cycle edit\n%s", got, n.joined())
	}

	// Next cycle sees the empty set.
	runOnce(t, r, clock)

	if got := countListed(n.sent, "MXY2"); got != 0 {
		t.Fatalf("listed notifications for MXY2 = %d, want 0 — the edit must apply to the next cycle\n%s", got, n.joined())
	}
}

func TestConcurrentRuleWritesAndCyclesAreRaceFree(t *testing.T) {
	// Given a runner driven by the cron goroutine,
	// When a second goroutine rewrites the rules at the same time,
	// Then -race reports nothing.
	const cycles = 50

	calls := make([]fetchResult, 0, cycles)
	for i := 0; i < cycles; i++ {
		calls = append(calls, fetchResult{products: []apple.Product{product("MXY1", 40000)}})
	}
	f := &fakeFetcher{calls: calls}
	n := &fakeNotifier{}
	r, st, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < cycles; i++ {
			r.SetRules([]config.Rule{watchRule()})
			r.SetRules(nil)
			_ = st.PutRule(context.Background(), watchRule())
		}
	}()

	for i := 0; i < cycles; i++ {
		runOnce(t, r, clock)
	}
	wg.Wait()

	// The assertion is the race detector; reaching here without it firing, and
	// without a torn slice panicking mid-cycle, is the pass condition.
	if _, err := st.ActiveCount(context.Background()); err != nil {
		t.Fatalf("active count: %v", err)
	}
}
