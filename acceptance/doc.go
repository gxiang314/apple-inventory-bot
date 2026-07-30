// Package acceptance holds the bot's acceptance criteria, written as
// Given/When/Then scenarios about what the user sees rather than which
// functions get called.
//
// The scenarios are code-first: steps and assertions live together in one file
// per tier, with Gherkin structure expressed as nested t.Run and Given/When/Then
// comments. There is no .feature file and no step registry — the house style is
// the readable scenario, not the parser that would run it.
//
// Two tiers, because they answer different questions and fail for different
// reasons. Both are behind build tags, so the everyday `go test ./...` never
// picks them up.
//
// # Tier 1: e2e (build tag "e2e")
//
// Offline, deterministic, and hermetic. The whole bot runs for real — the
// runner, the store, matching, and message rendering — against Apple's captured
// markup served by an httptest server. Only the network and the clock are under
// the test's control, so a failure here means this commit broke something.
//
//	go test -tags=e2e ./... -count=1
//
// # Tier 2: live (build tag "live")
//
// Hits the real Apple store, and answers only one question: does the scraper
// still understand the page Apple is serving today? Assertions are loose on
// purpose — refurb stock turns over hourly, so any claim about a particular
// machine, price or count would flap for reasons unrelated to correctness.
//
// It distinguishes "cannot reach Apple" from "reached Apple and cannot parse
// it". The first is a skip: no egress, a DNS hiccup or an Apple outage says
// nothing about this commit. The second is a failure, and is the entire signal
// this tier exists to raise. That is why it runs on a schedule rather than
// gating a PR — a red here means Apple changed their markup, not that a commit
// is bad.
//
//	go test -tags=live -run TestLive ./... -count=1 -v
//
// # House rules
//
// Every database is in memory (store.OpenMemory, keyed on the test name), and
// nothing is ever sent to Telegram. An acceptance run leaves the working tree
// exactly as it found it.
package acceptance
