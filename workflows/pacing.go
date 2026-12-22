package workflows

import (
	"crs/config"
	"crs/database"
	"crs/git_tools"
	"log/slog"
	"time"
)

// A cycle that fetches every PR — any cycle without webhooks, and webhooks'
// full refreshes; "full" below — can take a good part of what GitHub allows in
// an hour, and a few of them SleepDuration apart all of it. So SleepDuration
// and FullRefreshInterval are only the least time between them. After each
// cycle, the ones of its kind the hourly budgets still have room for, going by
// what recent ones were charged, are spread over the time left until the
// budgets reset; and just before any cycle the budgets are read again, since
// cycles aren't all that spends them, and one they have no room for waits for
// the reset. With webhooks on, a full refresh that has to wait leaves webhook
// cycles to run in its place. Those cost next to nothing, and so aren't spread
// out, unless webhooks leave out repositories the workflows use, whose PRs
// they fetch as a full cycle does.

const (
	// cycleReservePercent is how much of each hourly budget cycles leave
	// alone: for opening and syncing PRs, submitting reviews, webhook
	// deliveries, whatever else uses the token, and a cycle that turns out to
	// cost more than the ones before it.
	cycleReservePercent = 20
	// costSamples is how many recent cycles the next one's cost is judged by:
	// it is expected to cost as much as the dearest of them.
	costSamples = 3
	// costsKept is how many cycles of each kind are remembered. It is more
	// than costSamples because only the comparable ones count (expected).
	costsKept = 20
	// repliesFreshFor is how long after a cycle the next still finds nearly all
	// of its replies unchanged and so free. It is longer than a cycle ever
	// waits for a reset, which is an hour.
	repliesFreshFor = 2 * time.Hour
	// costHistory is how far back a new process looks for what cycles cost.
	costHistory = 7 * 24 * time.Hour
	// resetGrace is how long past a budget's reset to wait, for a clock
	// slightly ahead of GitHub's.
	resetGrace = 2 * time.Second
)

// cachedReplies is what a cycle has to go on in the response cache, whose
// replies cost nothing to ask for again while they are unchanged. It makes one
// cycle cost many times what another does, for the same requests.
type cachedReplies int

const (
	noReplies    cachedReplies = iota // a process's first cycle: the cache starts empty
	oldReplies                        // the last cycle's, from hours ago, as for webhooks' periodic refreshes
	freshReplies                      // the last cycle's, from within repliesFreshFor
)

// cachedSince is what a cycle finds cached when the last one was at last.
func cachedSince(last, now time.Time) cachedReplies {
	switch {
	case last.IsZero():
		return noReplies
	case now.Sub(last) < repliesFreshFor:
		return freshReplies
	}
	return oldReplies
}

// cycleCost is what GitHub was asked for over a cycle, with whatever else the
// server asked for since the one before.
type cycleCost struct {
	sent    int // REST requests
	charged int // the REST requests that counted: those not answered 304
	graphQL int // GraphQL points
	cached  cachedReplies
}

// pastCycles is what cycles of one kind have cost, oldest first.
type pastCycles struct {
	costs []cycleCost
	// ranAt is when this process last finished one.
	ranAt time.Time
	// notBefore is when the next is due, going by what is left of the budgets.
	notBefore time.Time
}

func (c *pastCycles) add(cost cycleCost) {
	c.costs = append(c.costs, cost)
	if extra := len(c.costs) - costsKept; extra > 0 {
		c.costs = c.costs[extra:]
	}
}

// expected is what a cycle starting now should be charged at most, in REST
// requests and GraphQL points: what others that had as much cached were, or
// for want of any, as if it had nothing cached and paid for every request.
func (c *pastCycles) expected(now time.Time) (core, graphQL int) {
	cached := cachedSince(c.ranAt, now)
	var comparable []cycleCost
	for _, cost := range c.costs {
		if cost.cached == cached {
			comparable = append(comparable, cost)
		}
	}
	paysForAll := cached == noReplies || len(comparable) == 0
	if paysForAll {
		comparable = c.costs
	}
	for _, cost := range comparable[max(0, len(comparable)-costSamples):] {
		if paysForAll {
			core = max(core, cost.sent)
		} else {
			core = max(core, cost.charged)
		}
		graphQL = max(graphQL, cost.graphQL)
	}
	// Any cycle lists PRs, even one there is nothing to judge by.
	return max(core, 1), graphQL
}

// hourlyBudgets is what is left of the budgets GitHub refills once an hour.
// Search's, refilled every minute, is no reason to put a cycle off.
type hourlyBudgets struct {
	core, graphQL git_tools.RateLimitStatus
}

// room is how many cycles charged cost each budget b has room for before it
// resets, leaving the reserve. A cost that no whole budget has room for counts
// as nearly all of one, so that such a cycle runs once the budget has reset
// rather than never.
func room(b git_tools.RateLimitStatus, cost int) int {
	reserve := b.Limit * cycleReservePercent / 100
	cost = min(cost, (b.Limit-reserve)*9/10)
	return max(0, b.Remaining-reserve) / max(cost, 1)
}

// untilReset is how long from now until b is whole again.
func untilReset(b git_tools.RateLimitStatus, now time.Time) time.Duration {
	return max(0, b.ResetAt.Add(resetGrace).Sub(now))
}

// cyclePacer decides when the next cycle may run. Only the goroutine running
// the cycles uses it.
type cyclePacer struct {
	full, webhook pastCycles
	// carried is the REST budget as the process before this one last saw it.
	// Until a cycle has run, /rate_limit is all this process has to go by, and
	// that can show thousands left while requests are being refused (see
	// git_tools.ReadRateLimits).
	carried git_tools.RateLimitStatus
}

// cyclePace paces the cycles this process runs.
var cyclePace cyclePacer

func (p *cyclePacer) cycles(mode string) *pastCycles {
	if mode == database.CycleModeWebhook {
		return &p.webhook
	}
	return &p.full
}

// left is what the hourly budgets have left now.
func (p *cyclePacer) left(now time.Time) hourlyBudgets {
	left := hourlyBudgets{
		core:    git_tools.GetRateLimitStatusFor(git_tools.RateResourceCore),
		graphQL: git_tools.GetRateLimitStatusFor(git_tools.RateResourceGraphQL),
	}
	if p.carried.ResetAt.After(now) && p.carried.Remaining < left.core.Remaining {
		left.core = p.carried
	}
	return left
}

// resume takes in the cycles recorded before this process started, oldest
// first: what they cost, and what they left of the REST budget.
func (p *cyclePacer) resume(rows []database.APICallStatsRow, now time.Time) {
	last := map[*pastCycles]time.Time{}
	for _, row := range rows {
		resetAt, err := time.Parse(time.RFC3339, row.RateLimitResetAt)
		if err == nil && resetAt.After(now) && row.RateLimitLimit > 0 &&
			(p.carried.ResetAt.IsZero() || row.RateLimitRemaining < p.carried.Remaining) {
			p.carried = git_tools.RateLimitStatus{
				Remaining: row.RateLimitRemaining, Limit: row.RateLimitLimit, ResetAt: resetAt,
			}
		}
		if row.Requests < 0 {
			continue // from before a cycle's traffic was recorded
		}
		cycles := p.cycles(row.Mode)
		cost := cycleCost{
			sent:    int(row.Requests),
			charged: int(row.Requests - row.NotModified),
			graphQL: int(row.GraphQLRequests),
		}
		// The row doesn't say whether it was its process's first, but one with
		// nothing cached is charged for most of what it asks for.
		if row.NotModified*2 >= row.Requests {
			cost.cached = cachedSince(last[cycles], row.RecordedAt)
		}
		last[cycles] = row.RecordedAt
		cycles.add(cost)
	}
}

// finished takes in a cycle that ran from start to now, what it cost and what
// it left, and works out when the next of its kind is due.
func (p *cyclePacer) finished(mode string, cost cycleCost, left hourlyBudgets, start, now time.Time) {
	// The wall clock: the other one stands still while a laptop is asleep,
	// and GitHub's budgets reset regardless.
	now = now.Round(0)
	p.carried = git_tools.RateLimitStatus{}
	cycles := p.cycles(mode)
	cost.cached = cachedSince(cycles.ranAt, start)
	cycles.add(cost)
	cycles.ranAt = now

	// Evenly apart: the cycles there is room for, and then one at the reset.
	core, graphQL := cycles.expected(now)
	wait := untilReset(left.core, now) / time.Duration(room(left.core, core)+1)
	if graphQL > 0 {
		wait = max(wait, untilReset(left.graphQL, now)/time.Duration(room(left.graphQL, graphQL)+1))
	}
	cycles.notBefore = now.Add(wait)
}

// hold is how long a cycle of the given kind should wait before starting, given
// what is left of the hourly budgets; zero when it can start now.
func (p *cyclePacer) hold(mode string, left hourlyBudgets, now time.Time) time.Duration {
	cycles := p.cycles(mode)
	core, graphQL := cycles.expected(now)
	wait := max(0, cycles.notBefore.Sub(now))
	if room(left.core, core) == 0 {
		wait = max(wait, untilReset(left.core, now))
	}
	if graphQL > 0 && room(left.graphQL, graphQL) == 0 {
		wait = max(wait, untilReset(left.graphQL, now))
	}
	return wait
}

// resumeCyclePace has cyclePace go by the cycles run before this process
// started.
func resumeCyclePace(db *database.DB) {
	now := time.Now()
	rows, err := db.GetAPICallStatsSince(now.Add(-costHistory))
	if err != nil {
		slog.Warn("Failed to read what earlier cycles cost; pacing goes by this process's own", "error", err)
		return
	}
	cyclePace.resume(rows, now)
}

// holdCycle is how long the cycle that is due should be held to stay within
// GitHub's rate limit; zero when it can run now.
func holdCycle(cfg config.Config) time.Duration {
	// Free of charge, and the only way to know what anything else using the
	// token has spent.
	if err := git_tools.ReadRateLimits(git_tools.GetGithubClient()); err != nil {
		slog.Warn("Failed to read GitHub's /rate_limit; going by its replies alone", "error", err)
	}
	now := time.Now()
	mode, _, _ := cycleDue(cfg, now)
	left := cyclePace.left(now)
	wait := cyclePace.hold(mode, left, now)
	if wait <= 0 {
		return 0
	}
	core, graphQL := cyclePace.cycles(mode).expected(now)
	slog.Info("Holding the next cycle to stay within GitHub's rate limit",
		"mode", mode,
		"for", wait.Round(time.Second),
		"until", now.Add(wait).Format(time.RFC3339),
		"expected_requests", core,
		"remaining", left.core.Remaining,
		"limit", left.core.Limit,
		"reset_at", left.core.ResetAt,
		"expected_graphql", graphQL,
		"graphql_remaining", left.graphQL.Remaining,
	)
	return wait
}
