//go:build e2e

package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gxiang314/apple-inventory-bot/internal/command"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
	"github.com/gxiang314/apple-inventory-bot/internal/webhook"
)

// --- the world the chat scenarios act on -------------------------------------

// ownerID and stranger are the two identities every authorization scenario uses.
const (
	ownerID  = int64(4242)
	stranger = int64(9999)
	secret   = "test-webhook-secret_01"
)

// chatWorld is one running bot reachable both ways the real one is: the cron
// scrape cycle, and the Telegram command webhook.
//
// Nothing about the command path is faked. The HTTP request goes over a real
// httptest server into the real Gin handler, which authenticates, authorizes,
// parses and executes against the same in-memory store the runner reads its
// rules from. Only the network and the clock are the test's.
type chatWorld struct {
	*world
	srv *httptest.Server
	// read is the index of the first message nobody has looked at yet. Command
	// replies and product alerts both go through the one spyTelegram, so a
	// scenario reads what arrived since its last look rather than the whole
	// history — otherwise "did this cycle alert?" would keep matching an alert
	// from three steps ago.
	read int
}

// newChatWorld wires a bot with the command webhook in front of it.
//
// Rules come from the store, not the static field: that is what the shipped
// runner does, and it is the whole mechanism under test — a chat message writes
// a rule, and the next cycle reads it back.
func newChatWorld(t *testing.T, listURL string, seed ...config.Rule) *chatWorld {
	t.Helper()

	w := newWorld(t, listURL)
	w.runner.Rules = nil
	w.runner.RuleSource = w.store

	h, err := webhook.New(webhook.Config{
		Secret:   secret,
		OwnerID:  ownerID,
		Executor: &command.Executor{Store: w.store, Seed: seed},
		Sender:   w.tg,
	})
	if err != nil {
		t.Fatalf("build webhook handler: %v", err)
	}

	gin.SetMode(gin.TestMode)
	g := gin.New()
	g.POST("/webhook/telegram", h.Handle)
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)

	return &chatWorld{world: w, srv: srv}
}

// say posts a message from the owner with the correct secret — the happy path.
func (c *chatWorld) say(t *testing.T, text string) string {
	t.Helper()
	return c.post(t, text, ownerID, secret)
}

// post sends one Telegram update and returns the reply the bot sent back, or ""
// if it sent none.
func (c *chatWorld) post(t *testing.T, text string, from int64, token string) string {
	t.Helper()

	// Marshalled, not concatenated: a scenario deliberately posts markup and
	// quotes as a rule name, and hand-built JSON would be the test's own bug.
	body, err := json.Marshal(update{Message: message{From: sender{ID: from}, Text: text}})
	if err != nil {
		t.Fatalf("encode update: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, c.srv.URL+"/webhook/telegram", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Telegram-Bot-Api-Secret-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post update: %v", err)
	}
	defer resp.Body.Close()
	// Telegram treats anything but 2xx as undelivered and redelivers it, so a
	// rejected update must still answer 200.
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("webhook answered %d, want 200 on every path", resp.StatusCode)
	}
	return c.unread()
}

// unread is everything sent since the last read, which for a command is its
// reply.
func (c *chatWorld) unread() string {
	out := strings.Join(c.tg.sent[c.read:], "\n---\n")
	c.read = len(c.tg.sent)
	return out
}

// ruleNames is what the store says is being watched, which is the fact an
// authorization scenario has to check: a rejected command must leave it alone.
func (c *chatWorld) ruleNames(t *testing.T) []string {
	t.Helper()
	rules, err := c.store.Rules(context.Background())
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}
	var names []string
	for _, r := range rules {
		names = append(names, r.Name)
	}
	return names
}

// The update shapes the scenarios post. Deliberately declared here rather than
// reused from internal/webhook: those are that package's decode targets, and a
// test that shares them could not catch a field being renamed.
type (
	sender struct {
		ID int64 `json:"id"`
	}
	message struct {
		From sender `json:"from"`
		Text string `json:"text"`
	}
	update struct {
		Message message `json:"message"`
	}
)

// --- scenarios ----------------------------------------------------------------

// addMBP16 is the command that starts watching the fixture's 16-inch MacBook
// Pro, shared by the scenarios that need a rule to exist before acting.
const addMBP16 = "/watch add name=mbp16 model=macbookpro screen=16inch mem=24gb expect=80000 under=5 over=10"

func TestTheOwnerAddsARuleByMessageAndTheBotStartsWatchingIt(t *testing.T) {
	// Given the refurb grid is serving Apple's real markup, and the bot watches
	// nothing at all
	srv := httptest.NewServer(gridHandler(t))
	defer srv.Close()
	world := newChatWorld(t, srv.URL)

	// And a first cycle tells the user nothing, because no rule matches anything
	world.runOnce(t)
	if got := world.unread(); got != "" {
		t.Fatalf("a bot with no rules said something:\n%s", got)
	}

	// When the owner adds a rule for 16-inch MacBook Pros with 24GB
	reply := world.say(t, addMBP16)

	// Then the bot confirms it
	if !strings.Contains(reply, `Added rule &#34;mbp16&#34;`) {
		t.Fatalf("the bot did not confirm the new rule:\n%s", reply)
	}

	// And the next cycle notifies the matching machine — the chat message
	// changed what the bot watches
	world.runOnce(t)
	got := world.unread()
	for _, want := range []string{"NT$73,600", "16 吋 MacBook", "rule: mbp16"} {
		if !strings.Contains(got, want) {
			t.Errorf("the alert for the newly watched machine is missing %q:\n%s", want, got)
		}
	}
}

func TestAStrangerCannotChangeWhatTheBotWatches(t *testing.T) {
	// Given a bot watching nothing
	srv := httptest.NewServer(gridHandler(t))
	defer srv.Close()
	world := newChatWorld(t, srv.URL)

	// When somebody who is not the owner sends the exact command that would work
	// for the owner, with the correct secret token
	reply := world.post(t, addMBP16, stranger, secret)

	// Then the bot does not answer them at all. Silence is deliberate: a reply
	// would confirm to a stranger that they found a live bot.
	if reply != "" {
		t.Errorf("the bot answered a stranger:\n%s", reply)
	}

	// And no rule was created
	if names := world.ruleNames(t); len(names) != 0 {
		t.Errorf("a stranger created rules %v", names)
	}

	// And the next cycle still notifies nothing, because nothing is watched
	world.runOnce(t)
	if got := world.unread(); got != "" {
		t.Errorf("a stranger's command changed what the next cycle alerted on:\n%s", got)
	}
}

func TestAForgedRequestWithoutTheSecretChangesNothing(t *testing.T) {
	tests := []struct {
		name  string
		token string
	}{
		// The absent header is the case that matters most: comparing against an
		// empty expected secret would make "" == "" a total bypass.
		{name: "no secret header at all", token: ""},
		{name: "a guessed secret", token: "not-the-secret"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a bot watching nothing
			srv := httptest.NewServer(gridHandler(t))
			defer srv.Close()
			world := newChatWorld(t, srv.URL)

			// When a request arrives claiming to be from the owner — the id is
			// public, anyone can put it in a JSON body — but without the secret
			// only Telegram is given
			reply := world.post(t, addMBP16, ownerID, tt.token)

			// Then nothing is answered and nothing is watched
			if reply != "" {
				t.Errorf("the bot answered an unauthenticated request:\n%s", reply)
			}
			if names := world.ruleNames(t); len(names) != 0 {
				t.Errorf("an unauthenticated request created rules %v", names)
			}
			world.runOnce(t)
			if got := world.unread(); got != "" {
				t.Errorf("an unauthenticated request changed what the next cycle alerted on:\n%s", got)
			}
		})
	}
}

func TestTheOwnerRemovesARuleAndTheBotStopsWatchingIt(t *testing.T) {
	// Given the owner is watching the 16-inch MacBook Pro, and has been told
	// about the one on the grid
	shop, srv := newStorefront(t)
	world := newChatWorld(t, srv.URL)
	world.say(t, addMBP16)
	world.runOnce(t)
	if got := world.unread(); !strings.Contains(got, "rule: mbp16") {
		t.Fatalf("the watched machine was never announced:\n%s", got)
	}

	// When the owner removes the rule
	reply := world.say(t, "/watch rm mbp16")
	if !strings.Contains(reply, "Removed rule") {
		t.Fatalf("the bot did not confirm the removal:\n%s", reply)
	}

	// And a machine of that exact spec arrives that would certainly have matched
	// — so the scenario proves the rule is gone, not merely that the old machine
	// was already announced once
	shop.list(t, twin(t, grid(t), "FX2T3TA/A", "FAFTERRM/A", 60000))
	world.runOnce(t)

	// Then nothing is announced about it
	if got := world.unread(); got != "" {
		t.Errorf("a removed rule still produced an alert:\n%s", got)
	}

	// And the store agrees it is gone
	if names := world.ruleNames(t); len(names) != 0 {
		t.Errorf("rules %v survived /watch rm", names)
	}
}

func TestTheOwnerNarrowsARulesPriceExpectationAndTheVerdictChanges(t *testing.T) {
	// Given the owner watches the 16-inch MacBook Pro expecting NT$80,000, which
	// makes the listed NT$73,600 a deal
	srv := httptest.NewServer(gridHandler(t))
	defer srv.Close()
	world := newChatWorld(t, srv.URL)
	world.say(t, addMBP16)
	world.runOnce(t)
	if got := world.unread(); !strings.Contains(got, "DEAL") {
		t.Fatalf("NT$73,600 against an NT$80,000 expectation was not called a deal:\n%s", got)
	}

	// When the owner decides NT$74,000 is really what that machine is worth, so
	// NT$73,600 is merely the going rate
	reply := world.say(t, "/watch set mbp16 expect=74000")
	if !strings.Contains(reply, "expect 74000") {
		t.Fatalf("the bot did not confirm the new expectation:\n%s", reply)
	}

	// And a second machine of the same spec appears at the same price, so there
	// is a fresh alert to judge — the first machine is already announced and the
	// bot never repeats itself
	shop, shopSrv := newStorefront(t)
	world.runner.ListURL = shopSrv.URL + "/tw/shop/refurbished/mac"
	shop.list(t, twin(t, grid(t), "FX2T3TA/A", "FSECOND/A", 73600))
	world.runOnce(t)

	// Then the alert reflects the narrowed expectation: the same price is no
	// longer a deal
	block := world.blockFor("FSECOND")
	if block == "" {
		t.Fatalf("the second machine was never announced:\n%s", world.joined())
	}
	if !strings.Contains(block, "Normal price") {
		t.Errorf("the verdict did not follow the new expectation:\n%s", block)
	}
	if strings.Contains(block, "DEAL") {
		t.Errorf("the old expectation is still deciding the verdict:\n%s", block)
	}
}

func TestListingRulesShowsWhatIsBeingWatched(t *testing.T) {
	// Given the owner watches two different things
	srv := httptest.NewServer(gridHandler(t))
	defer srv.Close()
	world := newChatWorld(t, srv.URL)
	world.say(t, addMBP16)
	world.say(t, "/watch add name=cheap-imac model=imac expect=40000 over=5")

	// When the owner asks what is being watched
	reply := world.say(t, "/watch list")

	// Then both rules are named, with their filters and price expectations
	for _, want := range []string{
		"mbp16",
		"model=macbookpro",
		"screen=16inch",
		"mem=24gb",
		"expect 80000",
		"cheap-imac",
		"model=imac",
		"expect 40000",
		"2 rules total",
	} {
		if !strings.Contains(reply, want) {
			t.Errorf("the listing does not mention %q:\n%s", want, reply)
		}
	}
}

// seedRules is the watch.yml a seeding scenario starts from.
func seedRules() []config.Rule {
	return []config.Rule{
		{Name: "mbp16", Model: "macbookpro", Screen: "16inch", Mem: []string{"24gb"}, Expect: 80000, Under: 5, Over: 10},
		{Name: "cheap-imac", Model: "imac", Expect: 40000, Over: 5},
	}
}

func TestSeedingDoesNotOverwriteAnEditedRule(t *testing.T) {
	// Given a bot whose watch.yml carries two rules
	srv := httptest.NewServer(gridHandler(t))
	defer srv.Close()
	world := newChatWorld(t, srv.URL, seedRules()...)

	// And the owner has seeded them
	if reply := world.say(t, "/watch seed"); !strings.Contains(reply, "added 2 rules") {
		t.Fatalf("seeding did not add both rules:\n%s", reply)
	}

	// When the owner edits one of them by hand
	world.say(t, "/watch set mbp16 expect=71000")

	// And seeds again — a restart, a redeploy, or just fat fingers
	reply := world.say(t, "/watch seed")
	if !strings.Contains(reply, "added 0 rules") {
		t.Errorf("a plain reseed added rules over existing ones:\n%s", reply)
	}

	// Then the edit survived: watch.yml is a seed, not a source of truth that
	// overwrites the owner every time it is applied
	if got := world.say(t, "/watch list"); !strings.Contains(got, "expect 71000") {
		t.Errorf("seeding overwrote the owner's edit:\n%s", got)
	}

	// When the owner explicitly asks for the file to win
	reply = world.say(t, "/watch seed --force")
	if !strings.Contains(reply, "added 2 rules") {
		t.Errorf("a forced reseed did not reinstate watch.yml:\n%s", reply)
	}

	// Then the edit is gone and the file's expectation is back
	got := world.say(t, "/watch list")
	if strings.Contains(got, "expect 71000") {
		t.Errorf("--force left the edited expectation in place:\n%s", got)
	}
	if !strings.Contains(got, "expect 80000") {
		t.Errorf("--force did not restore watch.yml's expectation:\n%s", got)
	}
}

func TestClearingAllRulesStopsEveryAlertAndSeedingDoesNotBringThemBack(t *testing.T) {
	// Given a bot that has just started for the first time against a fresh
	// database, so watch.yml has seeded it — which is SeedOnce, the startup path,
	// not the /watch seed command: only SeedOnce records that the seed has run,
	// and that marker is the whole subject of this scenario.
	shop, srv := newStorefront(t)
	world := newChatWorld(t, srv.URL, seedRules()...)
	if _, seeded, err := world.store.SeedOnce(context.Background(), seedRules()); err != nil || !seeded {
		t.Fatalf("first startup did not seed watch.yml (seeded=%v): %v", seeded, err)
	}

	// And it is alerting on what it found
	world.runOnce(t)
	if got := world.unread(); !strings.Contains(got, "rule: mbp16") {
		t.Fatalf("a seeded bot announced nothing:\n%s", got)
	}

	// When the owner clears every rule
	if reply := world.say(t, "/watch clear"); !strings.Contains(reply, "Removed 2 rules") {
		t.Fatalf("clearing did not report both rules gone:\n%s", reply)
	}

	// And machines keep arriving that every cleared rule would have matched
	shop.list(t, twin(t, grid(t), "FX2T3TA/A", "FAFTERCLR/A", 60000))
	world.runOnce(t)

	// Then nothing at all is announced
	if got := world.unread(); got != "" {
		t.Errorf("a cleared bot still alerted:\n%s", got)
	}

	// When the bot restarts — which is exactly SeedOnce running again against the
	// same database
	inserted, seeded, err := world.store.SeedOnce(context.Background(), seedRules())
	if err != nil {
		t.Fatalf("seed once: %v", err)
	}

	// Then the defaults are NOT restored. "I deleted these on purpose" has to
	// survive a restart, or the owner cannot turn the bot off.
	if seeded || inserted != 0 {
		t.Errorf("a restart resurrected %d rules the owner had deleted (seeded=%v)", inserted, seeded)
	}
	if names := world.ruleNames(t); len(names) != 0 {
		t.Errorf("rules %v came back after a restart", names)
	}

	// And the next cycle is still silent
	world.runOnce(t)
	if got := world.unread(); got != "" {
		t.Errorf("a restart made a cleared bot alert again:\n%s", got)
	}
}

func TestAHostileRuleNameCannotBreakTheOwnersOwnAlerts(t *testing.T) {
	// Given the owner names a rule with markup. Telegram answers parse_mode=HTML
	// it cannot parse with a 400, so an unbalanced tag echoed into a message does
	// not mangle one reply — it stops every notification the bot sends.
	//
	// Names cannot contain spaces: the parser tokenizes on whitespace.
	const hostile = "<b>x"

	shop, srv := newStorefront(t)
	world := newChatWorld(t, srv.URL)

	reply := world.say(t, "/watch add name="+hostile+" model=macbookpro screen=16inch expect=80000 under=5 over=10")
	if !strings.Contains(reply, "Added rule") {
		t.Fatalf("the hostile name was not accepted, so nothing is under test:\n%s", reply)
	}

	// When that rule fires a product alert, and the owner lists their rules
	shop.list(t, twin(t, grid(t), "FX2T3TA/A", "FHOSTILE/A", 60000))
	world.runOnce(t)
	alerts := world.unread()
	listing := world.say(t, "/watch list")

	// Then neither message carries the raw tag: every one is escaped
	for _, m := range []struct{ what, text string }{
		{"the product alert", alerts},
		{"the rule listing", listing},
	} {
		if m.text == "" {
			t.Fatalf("%s is empty, so nothing is under test", m.what)
		}
		if strings.Contains(m.text, hostile) {
			t.Errorf("%s carries the raw tag %q, which Telegram would reject with a 400:\n%s", m.what, hostile, m.text)
		}
		if !strings.Contains(m.text, "&lt;b&gt;x") {
			t.Errorf("%s does not carry the escaped name, so the name may have been dropped rather than escaped:\n%s", m.what, m.text)
		}
		// And what remains is well-formed: every tag the message does contain is
		// one the renderer opened deliberately and closed.
		if err := balanced(m.text); err != nil {
			t.Errorf("%s is not well-formed HTML (%v):\n%s", m.what, err, m.text)
		}
	}
}

// balanced reports whether every tag in s is closed in order. It is deliberately
// crude — the messages are a handful of <a>, <b> and <i> — and exists only to
// catch the failure Telegram punishes: a stray tag from user-supplied text.
func balanced(s string) error {
	var stack []string
	for {
		open := strings.Index(s, "<")
		if open < 0 {
			break
		}
		close := strings.Index(s[open:], ">")
		if close < 0 {
			return fmt.Errorf("unterminated %q", s[open:min(open+20, len(s))])
		}
		tag := s[open+1 : open+close]
		s = s[open+close+1:]

		name, _, _ := strings.Cut(tag, " ")
		switch {
		case strings.HasPrefix(name, "/"):
			want := strings.TrimPrefix(name, "/")
			if len(stack) == 0 {
				return fmt.Errorf("closing </%s> with nothing open", want)
			}
			if got := stack[len(stack)-1]; got != want {
				return fmt.Errorf("closing </%s> while <%s> is open", want, got)
			}
			stack = stack[:len(stack)-1]
		default:
			stack = append(stack, name)
		}
	}
	if len(stack) > 0 {
		return fmt.Errorf("unclosed %v", stack)
	}
	return nil
}
