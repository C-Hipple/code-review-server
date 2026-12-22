package workflows

import (
	"crs/config"
	"crs/database"
	"crs/git_tools"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"
)

const (
	pollingCycle = database.CycleModePolling
	fullRefresh  = database.CycleModeFullRefresh
	webhookCycle = database.CycleModeWebhook
)

// budgetOf is a 5,000-request budget with remaining left, resetting in reset.
func budgetOf(remaining int, now time.Time, reset time.Duration) git_tools.RateLimitStatus {
	return git_tools.RateLimitStatus{Remaining: remaining, Limit: 5000, ResetAt: now.Add(reset)}
}

// warmPacer is a pacer whose process has run full cycles before, the last one
// at now, each charged charged requests of the 2,000 it sent.
func warmPacer(charged int, now time.Time) *cyclePacer {
	p := &cyclePacer{}
	p.full.costs = []cycleCost{{sent: 2000, charged: 2000}, {sent: 2000, charged: charged, cached: freshReplies}}
	p.full.ranAt = now
	return p
}

// freshCyclePace gives the test the process's pacer as it starts out, with
// nothing other tests sent left to count as the next cycle's.
func freshCyclePace(t *testing.T) {
	t.Helper()
	takeTrafficSinceLastRow()
	old := cyclePace
	cyclePace = cyclePacer{}
	t.Cleanup(func() { cyclePace = old })
}

func TestFullCyclesAreSpreadOverWhatIsLeftOfTheHour(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		name      string
		charged   int
		remaining int
		reset     time.Duration
		want      time.Duration
	}{
		// 3,500 above the reserve: 35 more cycles.
		{"plenty left", 100, 4500, time.Hour, time.Hour / 36},
		// 3,000 above it: two more, then one at the reset.
		{"dear cycles", 1300, 4000, time.Hour, 20 * time.Minute},
		{"room for one more", 1300, 2400, 40 * time.Minute, 20 * time.Minute},
		{"no room before the reset", 1300, 2200, 30 * time.Minute, 30 * time.Minute},
		{"into the reserve", 100, 900, 25 * time.Minute, 25 * time.Minute},
		{"used up", 100, 0, 50 * time.Minute, 50 * time.Minute},
		{"already reset", 1300, 5000, -time.Minute, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := warmPacer(tt.charged, now)
			left := hourlyBudgets{core: budgetOf(tt.remaining, now, tt.reset), graphQL: budgetOf(5000, now, tt.reset)}
			p.finished(pollingCycle, cycleCost{sent: 2000, charged: tt.charged}, left, now, now)
			got := p.full.notBefore.Sub(now.Round(0))
			if diff := got - tt.want; diff < -time.Second || diff > resetGrace {
				t.Errorf("next cycle due in %v, want %v", got, tt.want)
			}
			// Nothing else having spent any, it can run then.
			if left.core.ResetAt.Before(now.Add(got)) {
				left.core = budgetOf(5000, now, tt.reset+time.Hour)
			}
			if hold := p.hold(pollingCycle, left, now.Add(got)); hold > 0 {
				t.Errorf("held %v more once it was due", hold)
			}
		})
	}
}

func TestSpendingSinceTheLastCycleHoldsTheNext(t *testing.T) {
	now := time.Now()
	p := warmPacer(500, now)
	p.full.notBefore = now.Add(-time.Second) // it was fine when the last one ended

	left := hourlyBudgets{core: budgetOf(1600, now, 20*time.Minute), graphQL: budgetOf(5000, now, time.Hour)}
	if hold := p.hold(pollingCycle, left, now); hold != 0 {
		t.Errorf("held %v with room for a cycle", hold)
	}
	left.core.Remaining = 1400 // the reserve would be spent from
	if hold := p.hold(pollingCycle, left, now); hold != 20*time.Minute+resetGrace {
		t.Errorf("held %v, want until the reset", hold)
	}
	// A webhook cycle costs next to nothing, so that still leaves room for it.
	p.webhook.costs = []cycleCost{{sent: 8, charged: 3}}
	if hold := p.hold(webhookCycle, left, now); hold != 0 {
		t.Errorf("held a webhook cycle %v with room for it", hold)
	}
	left.core.Remaining = 950
	if hold := p.hold(webhookCycle, left, now); hold != 20*time.Minute+resetGrace {
		t.Errorf("held a webhook cycle %v with only the reserve left, want until the reset", hold)
	}
}

// A webhook cycle still fetches every PR in the repositories webhooks don't
// cover, so ones that cost as much as full cycles are spread out as they are,
// and cheap ones left to SleepDuration.
func TestWebhookCyclesAreSpreadOutByWhatTheyCost(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		name    string
		charged int
		want    time.Duration // from the end of one to the next
	}{
		{"every repository covered", 30, time.Hour / 101},
		{"a busy one left out", 1000, time.Hour / 4},
	} {
		p := warmPacer(1000, now)
		p.webhook.costs = []cycleCost{{sent: 2000, charged: tt.charged, cached: freshReplies}}
		p.webhook.ranAt = now.Add(-10 * time.Minute)
		left := hourlyBudgets{core: budgetOf(4000, now, time.Hour)}
		p.finished(webhookCycle, cycleCost{sent: 2000, charged: tt.charged}, left, now, now)
		if got := p.hold(webhookCycle, left, now); (got - tt.want).Abs() > 3*time.Second {
			t.Errorf("%s: the next webhook cycle waits %v, want %v", tt.name, got, tt.want)
		}
		if got := p.hold(fullRefresh, left, now); got > 0 {
			t.Errorf("%s: a webhook cycle put off the next full refresh by %v", tt.name, got)
		}
	}
}

func TestCyclesArePacedByGraphQLToo(t *testing.T) {
	now := time.Now()
	left := hourlyBudgets{core: budgetOf(4900, now, time.Hour), graphQL: budgetOf(1500, now, 30*time.Minute)}

	p := warmPacer(100, now)
	p.finished(pollingCycle, cycleCost{sent: 2000, charged: 100, graphQL: 600}, left, now, now)
	if got := p.full.notBefore.Sub(now); got < 29*time.Minute {
		t.Errorf("next cycle due in %v, before GraphQL's budget has room for it", got)
	}
	if hold := p.hold(pollingCycle, left, now); hold < 29*time.Minute {
		t.Errorf("held %v, want until GraphQL's budget resets", hold)
	}

	// Cycles that don't use it don't wait for it.
	left.graphQL.Remaining = 0
	p = warmPacer(100, now)
	p.finished(pollingCycle, cycleCost{sent: 2000, charged: 100}, left, now, now)
	if hold := p.hold(pollingCycle, left, now.Add(5*time.Minute)); hold > 0 {
		t.Errorf("held %v for a budget cycles don't spend", hold)
	}
}

// The first cycle of a process finds nothing cached and pays for everything;
// judging the ones after it by that would hold them back for no reason.
func TestExpectedCost(t *testing.T) {
	now := time.Now()
	stats := func(mode string, requests, notModified int64) database.APICallStatsRow {
		return database.APICallStatsRow{Mode: mode, RecordedAt: now, Requests: requests, NotModified: notModified, GraphQLRequests: 4}
	}
	p := &cyclePacer{}
	if core, graphQL := p.full.expected(now); core != 1 || graphQL != 0 {
		t.Errorf("expected %d, %d with nothing to go by", core, graphQL)
	}
	p.resume([]database.APICallStatsRow{
		stats("", -1, -1), // from before traffic was recorded
		stats(pollingCycle, 9000, 8000),
		stats(fullRefresh, 2100, 1800),
		stats(webhookCycle, 10, 9),
		stats(pollingCycle, 2000, 1750),
		stats(pollingCycle, 2200, 100), // the last process's first
		stats(pollingCycle, 2050, 1850),
	}, now)

	check := func(when string, wantCore int) {
		t.Helper()
		if core, graphQL := p.full.expected(now); core != wantCore || graphQL != 4 {
			t.Errorf("%s: expected %d, %d; want %d, 4", when, core, graphQL, wantCore)
		}
	}
	check("before the first cycle", 2200)
	left := hourlyBudgets{core: budgetOf(5000, now, time.Hour), graphQL: budgetOf(5000, now, time.Hour)}
	p.finished(pollingCycle, cycleCost{sent: 2150, charged: 2100}, left, now, now)
	check("after the first cycle", 300)
	p.finished(pollingCycle, cycleCost{sent: 2150, charged: 700}, left, now, now)
	check("after a dearer one", 700)
	if core, _ := p.webhook.expected(now); core != 10 {
		t.Errorf("a webhook cycle is expected to cost %d, want 10", core)
	}

	now = now.Add(repliesFreshFor)
	check("once the cached replies are old", 2150)
}

// Webhooks' periodic full refreshes run hours apart. Replies are still cached by
// then, though more of them have changed, so one is judged by what the others
// were charged, not by everything it asks for.
func TestARefreshHoursLaterIsJudgedByOthersLikeIt(t *testing.T) {
	const apart = 6 * time.Hour
	now := time.Now()
	plenty := func() hourlyBudgets {
		return hourlyBudgets{core: budgetOf(5000, now, time.Hour), graphQL: budgetOf(5000, now, time.Hour)}
	}
	check := func(p *cyclePacer, when string, want int) {
		t.Helper()
		if core, _ := p.full.expected(now); core != want {
			t.Errorf("%s: expected %d, want %d", when, core, want)
		}
	}

	p := &cyclePacer{}
	p.finished(fullRefresh, cycleCost{sent: 4000, charged: 4000}, plenty(), now, now)
	now = now.Add(10 * time.Minute)
	p.finished(fullRefresh, cycleCost{sent: 4000, charged: 200}, plenty(), now, now)
	now = now.Add(apart)
	check(p, "with only a refresh minutes after another to go by", 4000)
	p.finished(fullRefresh, cycleCost{sent: 4000, charged: 900}, plenty(), now, now)
	check(p, "minutes after it", 200)
	now = now.Add(apart)
	check(p, "with one hours after another to go by", 900)
	left := hourlyBudgets{core: budgetOf(2500, now, 30*time.Minute), graphQL: budgetOf(5000, now, time.Hour)}
	if hold := p.hold(fullRefresh, left, now); hold > 0 {
		t.Errorf("held %v with room for what it should be charged", hold)
	}

	// Rows say how far apart cycles ran, so a new process knows it too.
	var rows []database.APICallStatsRow
	for i, charged := range []int64{4000, 200, 900} {
		at := now.Add([]time.Duration{-apart - 20*time.Minute, -apart - 10*time.Minute, 0}[i])
		rows = append(rows, database.APICallStatsRow{Mode: fullRefresh, RecordedAt: at, Requests: 4000, NotModified: 4000 - charged})
	}
	p = &cyclePacer{}
	p.resume(rows, now)
	check(p, "before a new process's first cycle", 4000)
	p.full.ranAt = now
	check(p, "minutes after a new process's cycle", 200)
	p.full.ranAt = now.Add(-apart)
	check(p, "hours after a new process's cycle", 900)
}

// Until this process has run a cycle, the last one's reading of the budget
// counts: /rate_limit can say there is plenty left when there isn't.
func TestANewProcessCarriesOnWithTheBudgetTheLastOneSaw(t *testing.T) {
	now := time.Now()
	row := func(remaining int, reset time.Duration) database.APICallStatsRow {
		return database.APICallStatsRow{
			Mode: pollingCycle, Requests: 1000, NotModified: 900,
			RateLimitRemaining: remaining, RateLimitLimit: 5000, RateLimitResetAt: now.Add(reset).Format(time.RFC3339),
		}
	}
	p := &cyclePacer{}
	p.resume([]database.APICallStatsRow{row(10, -5*time.Minute), row(800, 20*time.Minute), row(700, 20*time.Minute)}, now)
	left := p.left(now)
	if left.core.Remaining != 700 {
		t.Fatalf("%d left, want the 700 the last cycle saw", left.core.Remaining)
	}
	if hold := p.hold(pollingCycle, left, now); hold < 19*time.Minute || hold > 21*time.Minute {
		t.Errorf("held %v, want until the reset", hold)
	}
	if left := p.left(now.Add(21 * time.Minute)); left.core.Remaining == 700 {
		t.Error("still going by it once the budget reset")
	}
	p.finished(pollingCycle, cycleCost{sent: 1000, charged: 1000}, left, now, now)
	if left := p.left(now); left.core.Remaining == 700 {
		t.Error("still going by it after a cycle of its own")
	}
}

// A day of cycles with a token something else uses as well. Whatever a cycle
// costs, the budget lasts the hour; cheap cycles still run every SleepDuration,
// and dear ones as often as the budget allows.
func TestADayOfCyclesStaysWithinTheRateLimit(t *testing.T) {
	const (
		limit = 5000
		sleep = 10 * time.Minute
		took  = 30 * time.Second
	)
	for _, tt := range []struct {
		charged, others int // a cycle's requests, and everything else's an hour
		minCycles       int // in the day, at least
	}{
		{charged: 60, others: 0, minCycles: 135},
		{charged: 400, others: 300, minCycles: 135},
		{charged: 900, others: 300, minCycles: 72},
		{charged: 1600, others: 600, minCycles: 40},
		{charged: 3500, others: 300, minCycles: 23},
		{charged: 4400, others: 100, minCycles: 23}, // more than the reserve allows
	} {
		t.Run(fmt.Sprintf("%d a cycle, %d an hour besides", tt.charged, tt.others), func(t *testing.T) {
			start := time.Date(2030, 1, 1, 9, 0, 0, 0, time.UTC)
			now, windowEnds := start, start.Add(time.Hour)
			used, lowest, cycles := 0, limit, 0
			othersSince := start
			// advance moves the clock, the other traffic spending as it goes.
			advance := func(d time.Duration) {
				for end := now.Add(d); now.Before(end); {
					now = now.Add(min(time.Second, end.Sub(now)))
					if !now.Before(windowEnds) {
						used, windowEnds = 0, now.Add(time.Hour)
					}
					if tt.others > 0 && now.Sub(othersSince) >= time.Hour/time.Duration(tt.others) {
						used, othersSince = used+1, now
					}
					lowest = min(lowest, limit-used)
				}
			}
			left := func() hourlyBudgets {
				core := git_tools.RateLimitStatus{Remaining: limit - used, Limit: limit, ResetAt: windowEnds}
				return hourlyBudgets{core: core, graphQL: git_tools.RateLimitStatus{Remaining: limit, Limit: limit}}
			}
			p := &cyclePacer{}
			for now.Before(start.Add(24 * time.Hour)) {
				if hold := p.hold(pollingCycle, left(), now); hold > 0 {
					advance(min(hold, sleep))
					continue
				}
				began, cost := now, tt.charged
				if cycles == 0 {
					cost = min(2*tt.charged, 4400) // nothing cached yet
				}
				advance(took)
				used += cost
				lowest = min(lowest, limit-used)
				cycles++
				p.finished(pollingCycle, cycleCost{sent: min(2*tt.charged, 4400), charged: cost}, left(), began, now)
				advance(sleep)
			}
			t.Logf("%d cycles, never under %d requests left", cycles, lowest)
			if lowest < 100 { // where requests start to be throttled
				t.Errorf("down to %d requests left", lowest)
			}
			if cycles < tt.minCycles {
				t.Errorf("only %d cycles in the day, want at least %d", cycles, tt.minCycles)
			}
		})
	}
}

// With webhooks on, a full refresh the rate limit has no room for leaves a
// webhook cycle to run, rather than nothing.
func TestAPeriodicFullRefreshWaitsForTheRateLimit(t *testing.T) {
	newWebhookTestEnv(t)
	cfg := config.C()
	now := time.Now()
	fakeListening(t, now.Add(-24*time.Hour))
	lastFullRefresh.mu.Lock()
	lastFullRefresh.at = now.Add(-config.DefaultWebhookFullRefresh)
	lastFullRefresh.mu.Unlock()

	cyclePace.full.notBefore = now.Add(20 * time.Minute)
	if mode := beginWebhookCycle(cfg, now); mode != webhookCycle {
		t.Errorf("mode = %q with the refresh held, want webhook", mode)
	}
	if !webhookHandles(whKey(1)) {
		t.Error("webhooks not trusted for the cycle that ran instead")
	}
	if mode := beginWebhookCycle(cfg, now.Add(20*time.Minute)); mode != fullRefresh {
		t.Errorf("mode = %q once there is room for it, want a full refresh", mode)
	}

	// The one that catches up on what webhooks missed can't be skipped: until
	// it has run they aren't trusted. The cycle waits instead.
	fakeListening(t, now)
	if mode, _, _ := cycleDue(cfg, now); mode != fullRefresh {
		t.Errorf("mode = %q right after the listener came up, want a full refresh", mode)
	}
}

// From a cycle against GitHub's API to the next being held.
func TestACycleWaitsWhenTheLastOneLeftNoRoom(t *testing.T) {
	db := warmTestDB(t)
	freshCyclePace(t)
	config.SetC(config.Config{
		DB: db, GithubUsername: "me", Repos: []string{"acme/widgets"}, SleepDuration: 10 * time.Minute,
		RawWorkflows: []config.RawWorkflow{{WorkflowType: "SyncReviewRequestsWorkflow", Name: "all", SectionTitle: "Reviews"}},
	})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	cfg := config.C()

	// As a busy repository's cycles would have cost. The budget's readings
	// outlast the test, so what is left is enough for the other tests' cycles.
	cyclePace.full.add(cycleCost{sent: 1000, charged: 1000})
	reset := time.Now().Add(9 * time.Minute)
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/acme/widgets/pulls", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Resource", "core")
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "1500")
		w.Header().Set("X-RateLimit-Reset", fmt.Sprint(reset.Unix()))
		w.Write([]byte("[]"))
	})
	mux.HandleFunc("/rate_limit", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"resources": {"core": {"limit": 5000, "remaining": 4100, "reset": %d}}}`, reset.Add(30*time.Minute).Unix())
	})
	requested := serveGitHub(t, mux)

	runCycle(NewManagerService(MatchWorkflows(cfg.RawWorkflows, &cfg.Repos, ""), false, cfg.SleepDuration))
	if n := len(cyclePace.full.costs); n != 2 || cyclePace.full.costs[1].charged == 0 {
		t.Fatalf("the cycle's cost wasn't taken in: %+v", cyclePace.full.costs)
	}
	requested()

	if hold := holdCycle(cfg); hold < 8*time.Minute {
		t.Errorf("held %v, want until the reset", hold)
	}
	if got := requested(); !slices.Equal(got, []string{"/rate_limit"}) {
		t.Errorf("deciding to hold asked GitHub for %v", got)
	}

	// The next process reads what it cost and left from the cycle's row.
	cyclePace = cyclePacer{}
	resumeCyclePace(db)
	if left := cyclePace.carried.Remaining; left == 0 || left > 1500 || len(cyclePace.full.costs) != 1 {
		t.Errorf("a new process carries on with %+v, costs %+v", cyclePace.carried, cyclePace.full.costs)
	}
}

// What another tool on the same token spends of the GraphQL budget while a cycle
// runs isn't the cycle's cost: one that sends no queries, as webhook cycles
// don't, must not come to wait for a budget it doesn't use.
func TestACycleIsNotChargedForGraphQLOthersSpent(t *testing.T) {
	db := warmTestDB(t)
	freshCyclePace(t)
	config.SetC(config.Config{
		DB: db, GithubUsername: "me", Repos: []string{"acme/widgets"}, SleepDuration: 10 * time.Minute,
		RawWorkflows: []config.RawWorkflow{{WorkflowType: "SyncReviewRequestsWorkflow", Name: "all", SectionTitle: "Reviews"}},
	})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	cfg := config.C()

	// The readings outlast the test, so both are above the other tests' own.
	graphQLLeft, reset := 4900, time.Now().Add(10*time.Minute).Unix()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/acme/widgets/pulls", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("[]")) })
	mux.HandleFunc("/rate_limit", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"resources": {"graphql": {"limit": 5000, "remaining": %d, "reset": %d}}}`, graphQLLeft, reset)
	})
	serveGitHub(t, mux)
	if err := git_tools.ReadRateLimits(git_tools.GetGithubClient()); err != nil {
		t.Fatal(err)
	}

	graphQLLeft = 4800
	runCycle(NewManagerService(MatchWorkflows(cfg.RawWorkflows, &cfg.Repos, ""), false, cfg.SleepDuration))
	if costs := cyclePace.full.costs; len(costs) != 1 || costs[0].sent == 0 || costs[0].graphQL != 0 {
		t.Errorf("a cycle that sent no GraphQL queries is down as costing %+v", costs)
	}
}

// A server started before the network is up, or left running without it, learns
// nothing from cycles GitHub never answered: not that cycles are cheap, nor
// that it has replies cached, nor that the budget is whole.
func TestACycleGitHubDidNotAnswerTeachesNothing(t *testing.T) {
	db := warmTestDB(t)
	freshCyclePace(t)
	config.SetC(config.Config{
		DB: db, GithubUsername: "me", Repos: []string{"acme/widgets"}, SleepDuration: 10 * time.Minute,
		RawWorkflows: []config.RawWorkflow{{WorkflowType: "SyncReviewRequestsWorkflow", Name: "all", SectionTitle: "Reviews"}},
	})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	cfg := config.C()
	serveGitHub(t, http.NotFoundHandler())
	fakeGitHub := http.DefaultTransport
	run := func() {
		runCycle(NewManagerService(MatchWorkflows(cfg.RawWorkflows, &cfg.Repos, ""), false, cfg.SleepDuration))
	}
	rowsNow := func() int {
		t.Helper()
		rows, err := db.GetAPICallStatsSince(time.Now().Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}

	if err := db.InsertAPICallStats(database.APICallStatsRow{
		Mode: pollingCycle, Requests: 2200, NotModified: 1900,
		RateLimitRemaining: 700, RateLimitLimit: 5000, RateLimitResetAt: time.Now().Add(20 * time.Minute).UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	resumeCyclePace(db)

	for name, transport := range map[string]roundTripFunc{
		"offline": func(*http.Request) (*http.Response, error) { return nil, errors.New("no route to host") },
		"GitHub down": func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
		},
	} {
		http.DefaultTransport = transport
		webhookActivity.apiCalls.Add(3)
		for range costSamples {
			run()
		}
		if core, _ := cyclePace.full.expected(time.Now()); core != 2200 {
			t.Errorf("%s: the next cycle is expected to cost %d, want the full 2200", name, core)
		}
		if cyclePace.carried.Remaining != 700 {
			t.Errorf("%s: forgot what the last process saw left of the budget: %+v", name, cyclePace.carried)
		}
		if n := rowsNow(); n != 1 {
			t.Errorf("%s: %d rows for the next process to go by, want the 1 from before", name, n)
		}
	}

	// GitHub answering, if only that there is no such repository, is a cycle,
	// and costs what it sent itself: not what the ones before it sent in vain.
	http.DefaultTransport = fakeGitHub
	before := git_tools.GetRequestCounts()
	run()
	sent := git_tools.GetRequestCounts().Sub(before).Core
	rows, err := db.GetAPICallStatsSince(time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || cyclePace.full.ranAt.IsZero() {
		t.Fatalf("a cycle GitHub answered wasn't taken in: %d rows, last ran %v", len(rows), cyclePace.full.ranAt)
	}
	if cost := cyclePace.full.costs[len(cyclePace.full.costs)-1]; sent == 0 || int64(cost.sent) != sent {
		t.Errorf("the cycle after the outage is down as %d requests, want the %d it sent", cost.sent, sent)
	}
	if !slices.ContainsFunc(rows, func(r database.APICallStatsRow) bool {
		return r.Requests == sent && r.WebhookAPICalls == 0
	}) {
		t.Errorf("no row has the %d requests the cycle after the outage sent, and no others: %+v", sent, rows)
	}
}
