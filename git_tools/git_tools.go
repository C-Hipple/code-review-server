package git_tools

import (
	"context"
	"crs/config"
	"crs/forge"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/go-github/v74/github"
	"golang.org/x/oauth2"
)

type PullRequest interface {
}

type PRFilter func([]*github.PullRequest) []*github.PullRequest

func GetPRs(client *github.Client, state string, owner string, repo string) ([]*github.PullRequest, error) {
	per_page := 100
	// Sort by recent activity, not creation date. We only ever look at the first
	// max_additional_calls+1 pages, so on a repo with more open PRs than that
	// window the ordering decides what is even eligible for filtering. A PR that
	// just had a review re-requested has a fresh updated_at but may have been
	// created months ago, and under the default created-desc ordering it fell off
	// the end of the window and never reached the filters at all.
	options := github.PullRequestListOptions{
		State:       state,
		Sort:        "updated",
		Direction:   "desc",
		ListOptions: github.ListOptions{PerPage: per_page, Page: 1},
	}
	// Use make so a successful fetch with 0 results returns a non-nil empty slice.
	// Callers use nil to detect fetch failure vs success (nil == failed, non-nil == succeeded).
	prs := make([]*github.PullRequest, 0)

	// TODO: Consider if I really want deep lookups.
	// Setting to 0 limits to 1 API call.
	max_additional_calls := 1
	i := 0

	for {
		new_prs, _, err := client.PullRequests.List(context.Background(), owner, repo, &options)
		if err != nil {
			slog.Error("Error listing PRs", "error", err)
			return nil, err
		}
		prs = append(prs, new_prs...)
		if len(new_prs) != per_page || i >= max_additional_calls {
			break
		}
		options.Page += 1
		i = i + 1
	}
	return prs, nil
}

func ParseRepoName(repoEntry string) (owner string, repo string, err error) {
	parts := strings.Split(repoEntry, "/")
	if len(parts) == 2 {
		return parts[0], parts[1], nil
	}
	return "", "", fmt.Errorf("invalid repo entry: %s (expected 'owner/repo')", repoEntry)
}

func GetManyRepoPRs(client *github.Client, state string, repos []string) ([]*github.PullRequest, error) {
	var prs []*github.PullRequest
	for _, repoEntry := range repos {
		owner, repo, err := ParseRepoName(repoEntry)
		if err != nil {
			slog.Error("Skipping invalid repo entry", "entry", repoEntry, "error", err)
			continue
		}

		repo_prs, err := GetPRs(
			client,
			state,
			owner,
			repo,
		)
		if err != nil {
			return nil, err
		}
		prs = append(prs, repo_prs...)
	}
	return prs, nil
}

func GetSpecificPRs(client *github.Client, owner string, repo string, pr_numbers []int) ([]*github.PullRequest, error) {
	var prs []*github.PullRequest
	for _, number := range pr_numbers {
		pr, _, err := client.PullRequests.Get(context.Background(), owner, repo, number)
		if err != nil {
			slog.Error("Error Getting PR", "owner", owner, "repo", repo, "number", number, "error", err)
			return nil, err
		}
		prs = append(prs, pr)
	}
	return prs, nil
}

func GetPRDiff(client *github.Client, owner string, repo string, pr_number int) string {
	// Calls out to the
	diff, _, err := client.PullRequests.GetRaw(context.Background(), owner, repo, pr_number, github.RawOptions{
		Type: 1, // Diff format, not Patch format
	})
	if err != nil {
		return fmt.Sprintf("%s", err)
	}
	return diff

}

func GetPRComments(client *github.Client, owner string, repo string, number int) ([]*github.PullRequestComment, error) {
	comments, err := ListAllPRComments(context.Background(), client, owner, repo, number)
	if err != nil {
		// TODO: wump
		// unwrap in production
		return nil, err
	}
	return comments, nil
}

func ApplyPRFilters(prs []*github.PullRequest, filters []PRFilter) []*github.PullRequest {
	for _, filter := range filters {
		prs = filter(prs)
	}
	return prs
}

func FilterPRsByAuthor(prs []*github.PullRequest, author string) []*github.PullRequest {
	filtered := []*github.PullRequest{}
	for _, pr := range prs {
		if strings.EqualFold(*pr.User.Login, author) {
			filtered = append(filtered, pr)
		}
	}
	return filtered
}

func FilterPRsExcludeAuthor(prs []*github.PullRequest, author string) []*github.PullRequest {
	filtered := []*github.PullRequest{}
	for _, pr := range prs {
		if !strings.EqualFold(*pr.User.Login, author) {
			filtered = append(filtered, pr)
		}
	}
	return filtered
}

func FilterPRsByState(prs []*github.PullRequest, state string) []*github.PullRequest {
	filtered := []*github.PullRequest{}
	for _, pr := range prs {
		if *pr.State == state {
			filtered = append(filtered, pr)
		}
	}
	return filtered
}

func FilterPRsByLabel(prs []*github.PullRequest, label string) []*github.PullRequest {
	filtered := []*github.PullRequest{}
	for _, pr := range prs {
		for _, pr_label := range pr.Labels {
			if *pr_label.Name == label {
				filtered = append(filtered, pr)
				break
			}
		}
	}
	return filtered
}

func FilterMyPRs(prs []*github.PullRequest) []*github.PullRequest {
	return FilterPRsByAuthor(prs, config.C().GithubUsername)
}

func FilterNotMyPRs(prs []*github.PullRequest) []*github.PullRequest {
	return FilterPRsExcludeAuthor(prs, config.C().GithubUsername)
}

func FilterIsDraft(prs []*github.PullRequest) []*github.PullRequest {
	filtered := []*github.PullRequest{}
	for _, pr := range prs {
		if *pr.Draft {
			filtered = append(filtered, pr)
		}
	}
	return filtered
}

func FilterNotDraft(prs []*github.PullRequest) []*github.PullRequest {
	filtered := []*github.PullRequest{}
	for _, pr := range prs {
		if !*pr.Draft {
			filtered = append(filtered, pr)
		}
	}
	return filtered
}

func MakeTeamFilters(teams []string) func([]*github.PullRequest) []*github.PullRequest {
	return func(prs []*github.PullRequest) []*github.PullRequest {
		filtered := []*github.PullRequest{}
		for _, pr := range prs {
			for _, team := range pr.RequestedTeams {
				if slices.Contains(teams, *team.Slug) {
					filtered = append(filtered, pr)
					break
				}
			}
		}
		return filtered
	}
}

// githubSemaphore limits concurrent in-flight GitHub API requests to 50
// to avoid hitting GitHub's secondary rate limits.
var githubSemaphore = make(chan struct{}, 50)

// GitHub meters requests against several budgets, each with its own size and
// reset clock: REST ("core") and GraphQL get 5,000 an hour apiece, search 30 a
// minute. A reply reports the budget it was charged to under the same
// X-RateLimit-* header names whichever budget that is, and names which in
// X-RateLimit-Resource. These are the names this package tracks them by.
const (
	RateResourceCore    = "core"
	RateResourceGraphQL = "graphql"
	RateResourceSearch  = "search"
)

// defaultRateLimit is the hourly budget GitHub gives a token for REST and for
// GraphQL alike, and the budget size RateLimitManager's thresholds are set for.
const defaultRateLimit = 5000

// RateLimitStatus provides visibility into one budget's current state. The
// request counters span every budget.
type RateLimitStatus struct {
	Remaining        int
	Limit            int
	ResetAt          time.Time
	TotalRequests    int64
	ThrottledCount   int64
	RateLimitedCount int64
}

// rateReading is what one of a budget's counters (see RateLimitManager.budgets)
// was last reported to have left.
type rateReading struct {
	remaining int
	limit     int
	resetAt   time.Time
}

// expired reports whether the counter has reset since, which voids the
// reading. It allows a second for a clock slightly ahead of GitHub's.
func (r rateReading) expired(now time.Time) bool {
	return !now.Before(r.resetAt.Add(time.Second))
}

// RateLimitManager tracks GitHub API rate limits and implements throttling/retry
// logic, keeping each budget (see RateResourceCore) apart. A request waits only
// on the budget it spends, and a reply only updates the budget it was charged
// to: a fresh GraphQL budget can't make a nearly spent REST one look healthy,
// and search's 30 a minute can't make REST look nearly spent.
type RateLimitManager struct {
	mu sync.RWMutex

	// budgets holds what has been reported of each budget, by resource name
	// and then by when it resets, in Unix seconds.
	//
	// The second key is there because GitHub can meter one budget with more
	// than one counter: for the same token at the same moment, /rate_limit and
	// a PR's own endpoint have reported thousands of core requests left while
	// its reviews, statuses and check runs were refused with none. Which
	// requests go to which counter isn't documented, and both are called
	// "core", but each resets on its own clock, which tells their readings
	// apart. A budget has as much left as the emptiest of them (see left).
	budgets map[string]map[int64]rateReading

	// waitLogged is the reset each budget's requests were last said to be
	// waiting for, so that it's logged once and not by each of them.
	waitLogged map[string]time.Time

	// Backoff state for handling rate limit errors
	consecutiveFailures int
	lastFailureTime     time.Time

	// Configuration. The two thresholds are for a budget of defaultRateLimit
	// and scale with each budget's size; see thresholds.
	minRemaining  int // Start throttling when remaining drops below this
	reserveBuffer int // Block requests when remaining <= this
	maxRetries    int // Max retries on 429/403 rate limit errors

	// Metrics
	totalRequests    atomic.Int64
	throttledCount   atomic.Int64
	rateLimitedCount atomic.Int64

	// sent counts what actually went out to GitHub — a retry after a 429 is
	// another request — by the budget each spends. See GetRequestCounts.
	sentCore, sentSearch, sentGraphQL atomic.Int64
	// unanswered is how many of those GitHub didn't answer.
	unanswered atomic.Int64
}

// countSent records one request sent to GitHub against resource.
func (m *RateLimitManager) countSent(resource string) {
	switch resource {
	case RateResourceSearch:
		m.sentSearch.Add(1)
	case RateResourceGraphQL:
		m.sentGraphQL.Add(1)
	default:
		m.sentCore.Add(1)
	}
}

// RequestCounts is every request this process has sent GitHub since it
// started, by the budget each spends. Counted on the wire, below every caller,
// so nothing is missed: workflow cycles, webhook deliveries, filters and the
// review view's cache misses alike.
type RequestCounts struct {
	Core    int64
	Search  int64
	GraphQL int64
	// NotModified is how many of the Core requests GitHub answered 304, which
	// it doesn't charge against the rate limit.
	NotModified int64
	// Unanswered is how many of them all got no answer: none came, as when
	// this machine is offline, or only that GitHub is down (a 5xx).
	Unanswered int64
}

// GetRequestCounts returns the running totals; subtract two readings for what
// was sent between them.
func GetRequestCounts() RequestCounts {
	m := globalRateLimitManager
	return RequestCounts{
		Core:        m.sentCore.Load(),
		Search:      m.sentSearch.Load(),
		GraphQL:     m.sentGraphQL.Load(),
		NotModified: globalResponseCache.notModified.Load(),
		Unanswered:  m.unanswered.Load(),
	}
}

// Sub is what was sent between an earlier reading and r.
func (r RequestCounts) Sub(earlier RequestCounts) RequestCounts {
	return RequestCounts{
		Core:        r.Core - earlier.Core,
		Search:      r.Search - earlier.Search,
		GraphQL:     r.GraphQL - earlier.GraphQL,
		NotModified: r.NotModified - earlier.NotModified,
		Unanswered:  r.Unanswered - earlier.Unanswered,
	}
}

// MostlyUnanswered reports whether GitHub left half the requests or more
// unanswered, so that what they were charged says nothing about what the same
// requests usually are.
func (r RequestCounts) MostlyUnanswered() bool {
	return r.Unanswered > 0 && r.Unanswered*2 >= r.Core+r.Search+r.GraphQL
}

// NewRateLimitManager creates a new rate limit manager with sensible defaults
func NewRateLimitManager() *RateLimitManager {
	return &RateLimitManager{
		budgets:       map[string]map[int64]rateReading{},
		waitLogged:    map[string]time.Time{},
		minRemaining:  100, // Start throttling at 100 remaining requests
		reserveBuffer: 10,  // Block at 10 remaining (emergency reserve)
		maxRetries:    3,   // Retry up to 3 times on rate limit errors
	}
}

// thresholds scales minRemaining and reserveBuffer to a budget of limit: 100
// and 10 of REST's or GraphQL's 5,000. Search's 30 a minute scales both to
// zero, so a search waits only once its budget is spent, rather than living
// permanently under a throttle line drawn for a budget 150 times its size.
func (m *RateLimitManager) thresholds(limit int) (throttleAt, reserve int) {
	if limit <= 0 {
		limit = defaultRateLimit
	}
	return m.minRemaining * limit / defaultRateLimit, m.reserveBuffer * limit / defaultRateLimit
}

// resetCheckInterval is the longest WaitIfNeeded sleeps before it looks at the
// clock again. Timers stand still while a machine is asleep, so a laptop closed
// during one long sleep would wake to serve out the rest of it, however long
// ago the budget reset.
const resetCheckInterval = 30 * time.Second

// WaitIfNeeded blocks a request that would spend resource's budget while that
// budget is at or near empty.
func (m *RateLimitManager) WaitIfNeeded(ctx context.Context, resource string) error {
	// If we're at/past limit, block until reset. Another of the budget's
	// counters may be spent too, and reset later, so look again after.
	for {
		budget, spent := m.spent(resource)
		if !spent {
			break
		}
		m.logWait(resource, budget)
		if err := sleep(ctx, min(time.Until(budget.resetAt)+time.Second, resetCheckInterval)); err != nil {
			return err
		}
	}

	// If we're below threshold, implement adaptive throttling
	now := time.Now()
	budget, known := m.left(resource, now)
	throttleAt, reserve := m.thresholds(budget.limit)
	if known && budget.remaining <= throttleAt && budget.remaining > reserve {
		m.throttledCount.Add(1)
		// Distribute remaining requests evenly until reset
		delay := budget.resetAt.Sub(now) / time.Duration(budget.remaining-reserve)
		if delay > 0 && delay < 10*time.Second { // Cap max delay
			slog.Debug("Throttling request", "resource", resource, "remaining", budget.remaining, "delay", delay)
			return sleep(ctx, delay)
		}
	}

	return nil
}

// sleep waits for d, or until ctx is done.
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// logWait says that requests are waiting for a budget to reset, the first time
// one does.
func (m *RateLimitManager) logWait(resource string, budget rateReading) {
	m.mu.Lock()
	first := budget.resetAt.After(m.waitLogged[resource])
	if first {
		m.waitLogged[resource] = budget.resetAt
	}
	m.mu.Unlock()
	if first {
		slog.Warn("GitHub rate limit used up; requests are waiting for it to reset",
			"resource", resource, "remaining", budget.remaining, "limit", budget.limit, "reset_at", budget.resetAt)
	}
}

// left is what can be counted on of resource's budget: its emptiest counter's
// reading. known is false when no counter is running — nothing has reported on
// the budget yet, or all that was reported has reset since — and the budget is
// taken to be whole.
func (m *RateLimitManager) left(resource string, now time.Time) (budget rateReading, known bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	budget = rateReading{remaining: defaultRateLimit, limit: defaultRateLimit}
	for _, r := range m.budgets[resource] {
		switch {
		case r.expired(now):
			if !known {
				budget = rateReading{remaining: r.limit, limit: r.limit, resetAt: r.resetAt}
			}
		case !known || r.remaining < budget.remaining:
			budget, known = r, true
		}
	}
	return budget, known
}

// spent reports whether resource's budget is down to its reserve, with the
// reading that says so.
func (m *RateLimitManager) spent(resource string) (rateReading, bool) {
	budget, known := m.left(resource, time.Now())
	_, reserve := m.thresholds(budget.limit)
	return budget, known && budget.remaining <= reserve
}

// record takes in what one of resource's counters has left. A counter only
// goes down until it resets, and replies can arrive in another order than
// GitHub counted them, so its lowest reading is the one that stands.
func (m *RateLimitManager) record(resource string, reading rateReading) {
	m.mu.Lock()
	defer m.mu.Unlock()

	counters := m.budgets[resource]
	if counters == nil {
		counters = map[int64]rateReading{}
		m.budgets[resource] = counters
	}
	now := time.Now()
	maps.DeleteFunc(counters, func(_ int64, r rateReading) bool { return r.expired(now) })
	reset := reading.resetAt.Unix()
	if held, ok := counters[reset]; !ok || reading.remaining < held.remaining {
		counters[reset] = reading
	}
}

// UpdateFromHeaders records the budget a reply reports: the one its
// X-RateLimit-Resource header names, or fallback when it names none (GitHub's
// replies always do; a test server's may not). A reply that doesn't say when
// the budget resets is ignored: there is no telling which counter it is about,
// or how long it holds.
func (m *RateLimitManager) UpdateFromHeaders(fallback string, headers http.Header) {
	remaining, err := strconv.Atoi(headers.Get("X-RateLimit-Remaining"))
	if err != nil {
		return // Header not present or invalid
	}
	reset, err := strconv.ParseInt(headers.Get("X-RateLimit-Reset"), 10, 64)
	if err != nil {
		return
	}
	limit, _ := strconv.Atoi(headers.Get("X-RateLimit-Limit"))
	resource := headers.Get("X-RateLimit-Resource")
	if resource == "" {
		resource = fallback
	}
	m.record(resource, rateReading{remaining: remaining, limit: limit, resetAt: time.Unix(reset, 0)})
}

// RecordRateLimit records a rate limit error occurrence
func (m *RateLimitManager) RecordRateLimit() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.rateLimitedCount.Add(1)
	m.consecutiveFailures++
	m.lastFailureTime = time.Now()
}

// RecordSuccess resets consecutive failure count on successful request
func (m *RateLimitManager) RecordSuccess() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.consecutiveFailures = 0
}

// CalculateBackoff calculates exponential backoff duration
func (m *RateLimitManager) CalculateBackoff(attempt int) time.Duration {
	// Exponential backoff: 1s, 2s, 4s, 8s...
	base := time.Second
	backoff := base * (1 << attempt)
	// Cap at 1 minute
	if backoff > time.Minute {
		backoff = time.Minute
	}
	return backoff
}

// GetStatus returns the REST budget's current status, for monitoring.
func (m *RateLimitManager) GetStatus() RateLimitStatus {
	return m.GetStatusFor(RateResourceCore)
}

// GetStatusFor returns one budget's current status, as WaitIfNeeded sees it:
// its emptiest counter's, or a full budget when none is running (see left).
func (m *RateLimitManager) GetStatusFor(resource string) RateLimitStatus {
	budget, _ := m.left(resource, time.Now())
	return RateLimitStatus{
		Remaining:        budget.remaining,
		Limit:            budget.limit,
		ResetAt:          budget.resetAt,
		TotalRequests:    m.totalRequests.Load(),
		ThrottledCount:   m.throttledCount.Load(),
		RateLimitedCount: m.rateLimitedCount.Load(),
	}
}

// Global rate limit manager instance
var globalRateLimitManager = NewRateLimitManager()

type rateLimitedRoundTripper struct {
	next    http.RoundTripper
	manager *RateLimitManager
	// resourceFor names the budget a request spends, which is the one it
	// waits on and the one a reply that doesn't say is recorded against.
	resourceFor func(*http.Request) string
}

// restRateResource names the budget a REST request spends. Search is metered
// on its own; everything else this package asks for is core.
func restRateResource(req *http.Request) string {
	if strings.HasPrefix(req.URL.Path, "/search/") {
		return RateResourceSearch
	}
	return RateResourceCore
}

// graphQLRateResource names the budget every GraphQL request spends. It can't
// be told from the path, which a test server's endpoint doesn't share.
func graphQLRateResource(*http.Request) string {
	return RateResourceGraphQL
}

// waitsForReset reports whether req may be held until a spent budget resets. A
// read may: whatever asked for it gets its answer late. A write — a review, a
// reply, a merge — may not, as it would go out up to an hour after someone
// asked for it; it is sent on what the reserve leaves, and fails at once if
// GitHub refuses it. (Every GraphQL query is a POST too, and the one mutation
// sent, resolving a thread, can go out late.) /rate_limit has nothing to wait
// for: it isn't charged to the budget it reports.
func waitsForReset(req *http.Request, resource string) bool {
	if req.URL.Path == "/rate_limit" {
		return false
	}
	return req.Method == http.MethodGet || resource == RateResourceGraphQL
}

func (r *rateLimitedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	r.manager.totalRequests.Add(1)
	resource := r.resourceFor(req)
	waits := waitsForReset(req, resource)

	for attempt := 1; ; attempt++ {
		// 1. Pre-flight check: block/throttle if needed. A retry spends the
		// budget like any other request, so it is checked too — which is what
		// makes one refused because the budget is spent wait for the reset.
		if waits {
			if err := r.manager.WaitIfNeeded(req.Context(), resource); err != nil {
				return nil, err
			}
		}

		// 2. Send it, recording the rate limit state its reply reports
		resp, err := r.send(req, resource)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusTooManyRequests &&
			(resp.StatusCode != http.StatusForbidden || !isRateLimitError(resp)) {
			r.manager.RecordSuccess()
			return resp, nil
		}

		// 3. Handle rate limit errors (429 or 403 with rate limit message)
		r.manager.RecordRateLimit()

		// Must close and discard body before retry
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()

		// Without the reply saying so too, it's a limit on bursts that was
		// hit, which lets up long before the budget resets.
		budget, spent := r.manager.spent(resource)
		spent = spent && isRateLimitError(resp)
		if spent && !waits {
			return nil, fmt.Errorf("GitHub's %s rate limit is used up; it resets at %s",
				resource, budget.resetAt.Local().Format("15:04:05 MST"))
		}
		if attempt > r.manager.maxRetries {
			return nil, fmt.Errorf("rate limited after %d attempts (HTTP %d)", attempt, resp.StatusCode)
		}
		if req, err = withFreshBody(req); err != nil {
			return nil, fmt.Errorf("rate limited (HTTP %d), and can't retry: %w", resp.StatusCode, err)
		}
		if spent {
			continue
		}

		// Parse Retry-After header if present
		retryAfter := parseRetryAfter(resp.Header)
		if retryAfter == 0 {
			retryAfter = r.manager.CalculateBackoff(attempt - 1)
		}
		slog.Warn("Rate limited, retrying", "attempt", attempt, "backoff", retryAfter, "status", resp.StatusCode)
		if err := sleep(req.Context(), retryAfter); err != nil {
			return nil, err
		}
	}
}

// send makes one attempt at req. It holds its semaphore slot (burst control)
// only while the request is in flight: one waiting for a budget to reset
// mustn't keep a slot from those that spend another.
func (r *rateLimitedRoundTripper) send(req *http.Request, resource string) (*http.Response, error) {
	select {
	case githubSemaphore <- struct{}{}:
		defer func() { <-githubSemaphore }()
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}

	slog.Info("GitHub API Call", "method", req.Method, "url", req.URL.String())
	r.manager.countSent(resource)
	resp, err := r.next.RoundTrip(req)
	if err != nil {
		r.manager.unanswered.Add(1)
		return nil, err
	}
	if resp.StatusCode >= http.StatusInternalServerError {
		r.manager.unanswered.Add(1)
	}
	r.manager.UpdateFromHeaders(resource, resp.Header)
	return resp, nil
}

// withFreshBody returns req ready to be sent again: the attempt before read its
// body to the end.
func withFreshBody(req *http.Request) (*http.Request, error) {
	if req.Body == nil || req.Body == http.NoBody {
		return req, nil
	}
	if req.GetBody == nil {
		return nil, errors.New("the request's body can only be read once")
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	// A RoundTripper must leave its caller's request alone.
	again := req.Clone(req.Context())
	again.Body = body
	return again, nil
}

// isRateLimitError checks if a 403 response is due to rate limiting
func isRateLimitError(resp *http.Response) bool {
	// GitHub returns specific headers for rate limit 403s
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		return true
	}
	// Could also check response body for rate limit message, but header check is sufficient
	return false
}

// parseRetryAfter parses the Retry-After header (seconds or HTTP-date)
func parseRetryAfter(headers http.Header) time.Duration {
	retryAfter := headers.Get("Retry-After")
	if retryAfter == "" {
		return 0
	}

	// Try parsing as seconds
	if seconds, err := strconv.Atoi(retryAfter); err == nil {
		return time.Duration(seconds) * time.Second
	}

	// Try parsing as HTTP-date
	if t, err := time.Parse(time.RFC1123, retryAfter); err == nil {
		return time.Until(t)
	}

	return 0
}

// newAuthedHTTPClient builds the token-authenticated, rate-limited HTTP client
// for one of GitHub's APIs, so GraphQL calls share the same burst control and
// API-call logging as REST ones while waiting on, and recording, a budget of
// their own. A REST client also revalidates what it has fetched before (see
// http_cache.go); GraphQL replies can't be revalidated, so its client doesn't.
//
// Returns an error rather than exiting when no token is configured; callers that
// cannot proceed without one (GetGithubClient) still exit.
func newAuthedHTTPClient(api API) (*http.Client, error) {
	token := os.Getenv("CRS_GITHUB_TOKEN")
	if token == "" {
		return nil, fmt.Errorf("CRS_GITHUB_TOKEN is not set")
	}

	ts := oauth2.StaticTokenSource(
		&oauth2.Token{AccessToken: token},
	)
	tc := oauth2.NewClient(context.Background(), ts)
	next := tc.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	if api == GraphQL {
		tc.Transport = &rateLimitedRoundTripper{
			next:        next,
			manager:     globalRateLimitManager,
			resourceFor: graphQLRateResource,
		}
		return tc, nil
	}
	tc.Transport = &revalidatingRoundTripper{
		next: &rateLimitedRoundTripper{
			next:        next,
			manager:     globalRateLimitManager,
			resourceFor: restRateResource,
		},
		cache: globalResponseCache,
	}
	return tc, nil
}

func GetGithubClient() *github.Client {
	tc, err := newAuthedHTTPClient(REST)
	if err != nil {
		slog.Error("Error! No Github Token!")
		os.Exit(1)
	}
	return github.NewClient(tc)
}

// GetRateLimitStatus returns the REST budget's current status, for monitoring.
func GetRateLimitStatus() RateLimitStatus {
	return globalRateLimitManager.GetStatus()
}

// GetRateLimitStatusFor returns the current status of one budget, named by a
// RateResource* constant.
func GetRateLimitStatusFor(resource string) RateLimitStatus {
	return globalRateLimitManager.GetStatusFor(resource)
}

// ReadRateLimits takes in what GitHub's /rate_limit endpoint says is left of
// each budget, so GetRateLimitStatusFor knows GraphQL's even when nothing has
// spent from it lately. Its answer is one more reading, not the last word: for
// core it can be of a counter most requests aren't charged to (see
// RateLimitManager.budgets).
func ReadRateLimits(client *github.Client) error {
	limits, _, err := client.RateLimits(context.Background())
	if err != nil {
		return err
	}
	for resource, rate := range map[string]*github.Rate{
		RateResourceCore:    limits.GetCore(),
		RateResourceGraphQL: limits.GetGraphQL(),
		RateResourceSearch:  limits.GetSearch(),
	} {
		if rate != nil {
			globalRateLimitManager.record(resource,
				rateReading{remaining: rate.Remaining, limit: rate.Limit, resetAt: rate.Reset.Time})
		}
	}
	return nil
}

func GetLeankitCardTitle(pr PullRequest) string {
	return "abc"
}

func CheckBodyURLNotYetSet(body string) bool {
	return strings.Contains(body, "[Card Title]")

}

func ReplaceURLInBody(body string, title string, url string) string {
	lines := strings.Split(body, "\n")
	output_lines := []string{}
	for _, line := range lines {
		if strings.Contains(line, "[Card Title]") {
			output_lines = append(output_lines, fmt.Sprintf("[%s](%s)", title, url))
		} else {
			output_lines = append(output_lines, line)
		}
	}
	return strings.Join(output_lines, "\n")
}

func UpdatePRBody(pr *github.PullRequest, new_body string) bool {
	client := GetGithubClient()
	ctx := context.Background()

	pr.Body = &new_body

	pr, _, err := client.PullRequests.Edit(ctx, *pr.Base.Repo.Owner.Login, *pr.Base.Repo.Name, *pr.Number, pr)
	if err != nil {
		slog.Error("Error editing PR", "error", err)
		return false
	}
	return true
}

func FilterPRsByAssignedTeam(prs []*github.PullRequest, target_team string) []*github.PullRequest {
	filtered := []*github.PullRequest{}
	for _, pr := range prs {
		for _, team := range pr.RequestedTeams {
			if *team.Name == target_team {
				filtered = append(filtered, pr)
				continue
			}
		}
	}
	return filtered
}

func SubmitReview(client *github.Client, owner string, repo string, number int, review *github.PullRequestReviewRequest) error {
	ctx := context.Background()
	_, _, err := client.PullRequests.CreateReview(ctx, owner, repo, number, review)
	return err
}

// MergePR asks GitHub to merge the given PR using the supplied merge method
// ("merge", "squash", or "rebase"). We pass through whatever GitHub returns;
// the caller is responsible for interpreting Merged / Message fields rather
// than inferring success locally.
func MergePR(client *github.Client, owner string, repo string, number int, method string) (*github.PullRequestMergeResult, error) {
	ctx := context.Background()
	opts := &github.PullRequestOptions{MergeMethod: method}
	result, _, err := client.PullRequests.Merge(ctx, owner, repo, number, "", opts)
	return result, err
}

// SubmitReply posts a reply to an existing review comment, joining that
// comment's thread.
//
// It goes through CreateCommentInReplyTo rather than handing CreateComment a
// PullRequestComment with InReplyTo set: that field carries GitHub's *response*
// name (`in_reply_to_id`), which the create endpoint ignores. The request then
// reads as a brand new top-level comment, and with no commit_id/path/position
// GitHub rejects it outright — which is how replies used to disappear between
// the review being submitted and anything showing up on the PR.
func SubmitReply(client *github.Client, owner string, repo string, number int, body string, replyToID int64) error {
	ctx := context.Background()
	_, _, err := client.PullRequests.CreateCommentInReplyTo(ctx, owner, repo, number, body, replyToID)
	return err
}

// GetCombinedStatus returns every commit status on a ref. The response is a
// struct wrapping a paginated Statuses list, so a repo with more contexts than
// one page would otherwise report CI as incomplete. Only Statuses accumulates;
// the summary fields come from the first page.
func GetCombinedStatus(client *github.Client, owner, repo, ref string) (*github.CombinedStatus, error) {
	ctx := context.Background()
	var combined *github.CombinedStatus
	opts := &github.ListOptions{PerPage: githubPageSize, Page: 1}
	for i := 0; i < githubMaxPages; i++ {
		status, resp, err := client.Repositories.GetCombinedStatus(ctx, owner, repo, ref, opts)
		if err != nil {
			return combined, err
		}
		if combined == nil {
			combined = status
		} else if status != nil {
			combined.Statuses = append(combined.Statuses, status.Statuses...)
		}
		if resp == nil || resp.NextPage == 0 {
			return combined, nil
		}
		opts.Page = resp.NextPage
	}
	slog.Warn("Paginated fetch hit the page cap; results are truncated",
		"endpoint", "commits/status", "max_pages", githubMaxPages, "ref", ref)
	return combined, nil
}

// GetCheckRuns returns the check runs on a commit that its PR page shows:
// every page of them, for the same reason as GetCombinedStatus (a busy repo
// has more than one page of checks, and a truncated list silently misreports
// the PR's CI state), less those a later run replaced (LatestCheckRuns). The
// superseded workflow runs come from the Actions API; when that can't be read
// (a token without Actions access) only re-run checks are left out.
func GetCheckRuns(client *github.Client, owner, repo, ref string) (*github.ListCheckRunsResults, error) {
	all, err := listCheckRuns(client, owner, repo, ref)
	if err != nil {
		return all, err
	}
	superseded, serr := SupersededCheckSuites(client, owner, repo, ref)
	if serr != nil {
		slog.Debug("Could not list workflow runs; keeping every check suite", "owner", owner, "repo", repo, "ref", ref, "error", serr)
	}
	return LatestCheckRunResults(all, superseded), nil
}

func listCheckRuns(client *github.Client, owner, repo, ref string) (*github.ListCheckRunsResults, error) {
	ctx := context.Background()
	var all *github.ListCheckRunsResults
	opts := &github.ListCheckRunsOptions{ListOptions: github.ListOptions{PerPage: githubPageSize, Page: 1}}
	for i := 0; i < githubMaxPages; i++ {
		checkRuns, resp, err := client.Checks.ListCheckRunsForRef(ctx, owner, repo, ref, opts)
		if err != nil {
			return all, err
		}
		if all == nil {
			all = checkRuns
		} else if checkRuns != nil {
			all.CheckRuns = append(all.CheckRuns, checkRuns.CheckRuns...)
		}
		if resp == nil || resp.NextPage == 0 {
			return all, nil
		}
		opts.Page = resp.NextPage
	}
	slog.Warn("Paginated fetch hit the page cap; results are truncated",
		"endpoint", "commits/check-runs", "max_pages", githubMaxPages, "ref", ref)
	return all, nil
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(output)), err
}

// HeadSHA returns the commit checked out in dir.
func HeadSHA(dir string) (string, error) {
	return runGit(dir, "rev-parse", "HEAD")
}

// fetchPRHead fetches the PR's head and returns the ref to check it out
// from: origin/<branch>, or, once the branch is gone from origin (a merged
// PR whose branch was deleted) or never was there (a fork's PR),
// origin/pr/<number> from headRef, the ref the forge keeps every PR's head at
// (forge.Repository.PRHeadRef: GitHub's refs/pull/<number>/head). Best-effort
// — offline it returns origin/<branch>, which still works when the ref is
// already present.
func fetchPRHead(repoDir, branch string, number int, headRef string) string {
	branchRef := "origin/" + branch
	out, err := runGit(repoDir, "fetch", "origin", "+refs/heads/"+branch+":refs/remotes/"+branchRef)
	if err == nil {
		return branchRef
	}
	if number > 0 && headRef != "" {
		pullRef := fmt.Sprintf("origin/pr/%d", number)
		pullOut, pullErr := runGit(repoDir, "fetch", "origin", fmt.Sprintf("+%s:refs/remotes/%s", headRef, pullRef))
		if pullErr == nil {
			slog.Debug("PR branch not on origin, using the pull ref", "repo", repoDir, "branch", branch, "ref", pullRef)
			return pullRef
		}
		out += "; " + pullOut
	}
	slog.Warn("Failed to fetch PR head", "repo", repoDir, "branch", branch, "pr", number, "output", out, "error", err)
	return branchRef
}

// CreateWorktree checks the PR out at worktreePath: on its branch when
// origin still has it, otherwise detached at the PR head, fetched from
// headRef (see fetchPRHead).
func CreateWorktree(repoDir, branch, worktreePath string, number int, headRef string) error {
	// Registrations for worktrees whose directories were deleted by hand
	// block re-adding at the same path, so clear them first.
	if out, err := runGit(repoDir, "worktree", "prune"); err != nil {
		slog.Warn("Failed to prune worktrees", "repo", repoDir, "output", out, "error", err)
	}

	// A PR branch usually only exists on the remote: fetch it so the ref
	// resolves.
	ref := fetchPRHead(repoDir, branch, number, headRef)

	if ref == "origin/"+branch {
		// git worktree add <path> <branch>. When <branch> is not a local
		// branch but origin/<branch> exists, git creates a tracking branch
		// for it.
		output, err := runGit(repoDir, "worktree", "add", worktreePath, branch)
		if err == nil {
			// If the local branch already existed it may be behind the PR
			// head; fast-forward it to origin best-effort.
			if out, err := runGit(worktreePath, "merge", "--ff-only", ref); err != nil {
				slog.Warn("Could not fast-forward worktree to origin", "path", worktreePath, "branch", branch, "output", out, "error", err)
			}
			slog.Info("Created worktree", "repo", repoDir, "branch", branch, "path", worktreePath)
			return nil
		}
		if strings.Contains(output, "already exists") {
			slog.Info("Worktree already exists, skipping creation", "repo", repoDir, "branch", branch, "path", worktreePath)
			return nil
		}
		// The branch being checked out in the main repo (or another
		// worktree), or a stale local ref, still shouldn't stop the review
		// worktree: check out the PR head detached instead.
		detachOutput, detachErr := runGit(repoDir, "worktree", "add", "--detach", worktreePath, ref)
		if detachErr != nil {
			return fmt.Errorf("git worktree add %s failed: %s; detached at %s: %s: %w", branch, output, ref, detachOutput, err)
		}
		slog.Info("Created detached worktree", "repo", repoDir, "branch", branch, "path", worktreePath)
		return nil
	}

	// The branch is gone from origin, so a local branch of that name is at
	// best stale: check out the PR head detached.
	output, err := runGit(repoDir, "worktree", "add", "--detach", worktreePath, ref)
	if err != nil {
		if strings.Contains(output, "already exists") {
			slog.Info("Worktree already exists, skipping creation", "repo", repoDir, "branch", branch, "path", worktreePath)
			return nil
		}
		return fmt.Errorf("git worktree add --detach %s failed: %s: %w", ref, output, err)
	}
	slog.Info("Created detached worktree", "repo", repoDir, "branch", branch, "ref", ref, "path", worktreePath)
	return nil
}

// UpdateWorktree brings an existing review worktree up to date with the PR
// head. Best-effort: a dirty worktree (someone is using it) is left alone.
func UpdateWorktree(repoDir, branch, worktreePath string, number int, headRef string) error {
	ref := fetchPRHead(repoDir, branch, number, headRef)

	// Only edits to tracked files count: git never removes an untracked
	// file on a fast-forward or reset, and a stray build output or scratch
	// file shouldn't pin the worktree to an old head.
	if status, err := runGit(worktreePath, "status", "--porcelain", "--untracked-files=no"); err != nil {
		return fmt.Errorf("git status failed in worktree %s: %s: %w", worktreePath, status, err)
	} else if status != "" {
		slog.Info("Worktree has local changes, skipping update", "path", worktreePath)
		return nil
	}

	if _, err := runGit(worktreePath, "symbolic-ref", "-q", "HEAD"); err != nil {
		// Detached worktree: move it to the new PR head.
		if out, err := runGit(worktreePath, "checkout", "--detach", ref); err != nil {
			return fmt.Errorf("failed to update detached worktree %s: %s: %w", worktreePath, out, err)
		}
	} else {
		// On a branch: fast-forward it. A force-pushed PR branch won't
		// fast-forward; reset to the PR head then, but never throw away
		// commits someone made locally in the worktree.
		if out, err := runGit(worktreePath, "merge", "--ff-only", ref); err != nil {
			local, localErr := localCommitsAhead(worktreePath, ref, branch)
			if localErr != nil {
				return fmt.Errorf("cannot compare worktree %s with %s: %w", worktreePath, ref, localErr)
			}
			if local != "0" {
				slog.Info("Worktree has local commits, skipping update", "path", worktreePath, "branch", branch, "local", local)
				return nil
			}
			slog.Info("Fast-forward failed (force push?), resetting worktree to PR head", "path", worktreePath, "branch", branch, "output", out)
			if out, err := runGit(worktreePath, "reset", "--hard", ref); err != nil {
				return fmt.Errorf("failed to reset worktree %s: %s: %w", worktreePath, out, err)
			}
		}
	}
	slog.Info("Updated worktree", "path", worktreePath, "branch", branch)
	return nil
}

// localCommitsAhead counts the commits on the worktree's branch that the PR
// head ref doesn't have and that were never on the remote either. After the
// author force-pushes (a rebase, Renovate rebasing its branch), the branch
// still holds the PR's old commits, which the new head no longer contains:
// they aren't local work, and mustn't pin the worktree to the old head. A
// commit counts as having been on the remote when some position the
// remote-tracking ref has held (its reflog, which fetch writes) contains it.
func localCommitsAhead(worktreePath, ref, branch string) (string, error) {
	revs := []string{"HEAD", "^" + ref}
	seen := map[string]bool{}
	for _, tracking := range []string{ref, "origin/" + branch} {
		if seen[tracking] {
			continue
		}
		seen[tracking] = true
		// No reflog (logAllRefUpdates off, or expired) just means no
		// evidence: the commits then count as local.
		out, err := runGit(worktreePath, "reflog", "show", "--format=%H", "refs/remotes/"+tracking, "--")
		if err != nil {
			continue
		}
		for _, sha := range strings.Fields(out) {
			if !seen[sha] {
				seen[sha] = true
				revs = append(revs, "^"+sha)
			}
		}
	}
	// On stdin: a long-lived branch's reflog can be long.
	cmd := exec.Command("git", "rev-list", "--count", "--ignore-missing", "--stdin")
	cmd.Dir = worktreePath
	cmd.Stdin = strings.NewReader(strings.Join(revs, "\n") + "\n")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git rev-list: %s: %w", strings.TrimSpace(string(output)), err)
	}
	return strings.TrimSpace(string(output)), nil
}

func RemoveWorktree(repoDir, worktreePath string) error {
	// git worktree remove <path> --force
	cmd := exec.Command("git", "worktree", "remove", worktreePath, "--force")
	cmd.Dir = repoDir
	output, err := cmd.CombinedOutput()
	if err != nil {
		// If the worktree is already gone from disk, git might complain.
		// We might want to check if the path exists first, but git worktree prune might be needed.
		slog.Warn("Failed to remove worktree (might already be gone)", "repo", repoDir, "path", worktreePath, "output", string(output), "error", err)
		// We try to continue to prune anyway
	}

	// git worktree prune
	cmdPrune := exec.Command("git", "worktree", "prune")
	cmdPrune.Dir = repoDir
	if out, err := cmdPrune.CombinedOutput(); err != nil {
		slog.Warn("Failed to prune worktrees", "repo", repoDir, "output", string(out), "error", err)
	}

	// Ensure the directory is actually gone (if git failed to remove it for some reason but we want it gone)
	if _, err := os.Stat(worktreePath); err == nil {
		slog.Info("Worktree directory still exists, removing manually", "path", worktreePath)
		if err := os.RemoveAll(worktreePath); err != nil {
			return fmt.Errorf("failed to remove worktree directory: %w", err)
		}
	}

	return nil
}

type CIStatusInfo = forge.CIStatusInfo

type CacheEntry struct {
	Value      interface{}
	Expiration time.Time
}

type DataCache struct {
	mu    sync.RWMutex
	store map[string]CacheEntry
}

func NewDataCache() *DataCache {
	return &DataCache{
		store: make(map[string]CacheEntry),
	}
}

func (c *DataCache) Set(key string, value interface{}, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.store[key] = CacheEntry{
		Value:      value,
		Expiration: time.Now().Add(ttl),
	}
}

func (c *DataCache) Get(key string) (interface{}, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry, found := c.store[key]
	if !found {
		return nil, false
	}
	if time.Now().After(entry.Expiration) {
		return nil, false
	}
	return entry.Value, true
}

// Delete drops key, so the next Get misses and the caller asks again.
func (c *DataCache) Delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.store, key)
}

// Update replaces key's value with fn's answer, keeping when it expires, and
// reports whether it did: a missing or expired entry is left alone. fn runs
// under the cache's lock, so it must not touch the cache itself.
func (c *DataCache) Update(key string, fn func(value interface{}) interface{}) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, found := c.store[key]
	if !found || time.Now().After(entry.Expiration) {
		return false
	}
	entry.Value = fn(entry.Value)
	c.store[key] = entry
	return true
}

var GlobalCache = NewDataCache()

func GetCIStatus(owner string, repo string, branch string) CIStatusInfo {
	cacheKey := fmt.Sprintf("ci_status:%s/%s:%s", owner, repo, branch)
	if val, found := GlobalCache.Get(cacheKey); found {
		return val.(CIStatusInfo)
	}

	client := GetGithubClient()
	// branch typically comes as "username:branch_name" from GitHub API
	branchParts := strings.Split(branch, ":")
	apiBranch := branch
	if len(branchParts) > 1 {
		apiBranch = branchParts[1]
	}

	opts := github.ListWorkflowRunsOptions{Branch: apiBranch}
	runs, _, err := client.Actions.ListRepositoryWorkflowRuns(context.Background(), owner, repo, &opts)

	if err != nil {
		slog.Error("Error getting workflow runs", "error", err, "owner", owner, "repo", repo, "branch", apiBranch)
		return CIStatusInfo{Statuses: []string{}, OverallStatus: "TODO"}
	}

	var statuses []string
	hasFailure := false
	hasInProgress := false
	allSuccess := true

	processedRuns := ProcessWorkflowRuns(runs.WorkflowRuns)

	for _, run := range processedRuns {
		status := "<nil>" // completed, in_progress
		if run.Status != nil {
			status = "[" + *run.Status + "]"
			if *run.Status == "in_progress" {
				hasInProgress = true
			}
		}
		conclusion := " "
		if run.Conclusion != nil {
			if *run.Conclusion == "success" {
				conclusion = "✅"
				status = "" // We know the status if it was a success
			} else if *run.Conclusion == "failure" {
				conclusion = "❌"
				hasFailure = true
				allSuccess = false
			} else if *run.Conclusion != "success" {
				allSuccess = false // Any conclusion that is not success means not all are success
			}
		} else {
			// If conclusion is nil, it might still be in progress or pending
			allSuccess = false
			if run.Status != nil && *run.Status != "completed" {
				hasInProgress = true
			}
		}

		name := "Unknown Workflow Name"
		if run.Name != nil {
			name = *run.Name
		}

		item := fmt.Sprintf("[%s] %s %s", conclusion, status, name)
		statuses = append(statuses, item)
	}

	overallStatus := ""
	if hasFailure {
		overallStatus = "TODO"
	} else if hasInProgress {
		overallStatus = "WAITING"
	} else if allSuccess && len(processedRuns) > 0 {
		overallStatus = "DONE"
	} else {
		// Default to DONE if no failures and no in_progress, assuming non-success conclusions are also acceptable for DONE.
		overallStatus = "DONE"
	}

	info := CIStatusInfo{Statuses: statuses, OverallStatus: overallStatus}
	GlobalCache.Set(cacheKey, info, 5*time.Minute)
	return info
}

func ProcessWorkflowRuns(runs []*github.WorkflowRun) []*github.WorkflowRun {
	latestPerName := make(map[string]*github.WorkflowRun)
	for _, run := range runs {
		if run == nil || run.Name == nil {
			continue
		}
		latestByName, exists := latestPerName[*run.Name]
		if !exists || (run.CreatedAt != nil && (*run.CreatedAt).After(latestByName.CreatedAt.Time)) {
			latestPerName[*run.Name] = run
		}
	}

	var output []*github.WorkflowRun
	for _, run := range latestPerName {
		output = append(output, run)
	}
	return output
}

func FilterCIPassing(prs []*github.PullRequest) []*github.PullRequest {
	filtered := []*github.PullRequest{}
	for _, pr := range prs {
		info := ciStatusForPR(pr)
		if info.OverallStatus == "DONE" {
			filtered = append(filtered, pr)
		}
	}
	return filtered
}

func FilterCIFailing(prs []*github.PullRequest) []*github.PullRequest {
	filtered := []*github.PullRequest{}
	for _, pr := range prs {
		info := ciStatusForPR(pr)
		if info.OverallStatus == "TODO" {
			filtered = append(filtered, pr)
		}
	}
	return filtered
}

func FilterStale(prs []*github.PullRequest) []*github.PullRequest {
	filtered := []*github.PullRequest{}
	threshold := time.Now().Add(-3 * 24 * time.Hour)
	for _, pr := range prs {
		if pr.UpdatedAt != nil && pr.UpdatedAt.Before(threshold) {
			filtered = append(filtered, pr)
		}
	}
	return filtered
}

func FilterNotStale(prs []*github.PullRequest) []*github.PullRequest {
	filtered := []*github.PullRequest{}
	threshold := time.Now().Add(-3 * 24 * time.Hour)
	for _, pr := range prs {
		if pr.UpdatedAt != nil && pr.UpdatedAt.After(threshold) {
			filtered = append(filtered, pr)
		}
	}
	return filtered
}

type InteractionState struct {
	LastMeTime             time.Time
	LastOthersTime         time.Time
	LastCommitTime         time.Time
	HasUnrespondedComments bool
	// MyReviewDismissed is true when the most recent review I submitted has been
	// dismissed (stale-review dismissal, a CODEOWNERS re-request, or a manual
	// dismissal). GitHub does not put me back in RequestedReviewers in that case,
	// so this is the only signal that I owe a re-review.
	MyReviewDismissed bool
	// MyApprovalStands is true when my most recent verdict on the PR — my latest
	// APPROVED, CHANGES_REQUESTED or DISMISSED review — is an approval. A
	// COMMENTED review after it doesn't withdraw the approval, on GitHub or here.
	MyApprovalStands bool
}

func CalculateInteractionState(myLogin string, pr *github.PullRequest, reviews []*github.PullRequestReview, reviewComments []*github.PullRequestComment, issueComments []*github.IssueComment) InteractionState {
	state := InteractionState{}

	if pr == nil {
		return state
	}

	// Fetch Reviews
	//
	// myVerdictTime is when I last submitted an explicit verdict (APPROVED or
	// CHANGES_REQUESTED). A verdict is a holistic response to the whole PR:
	// anything others said before it was on my screen when I judged, so a
	// thread reply older than the verdict is not "waiting on me" — without
	// this, one "done!" reply from the author pins the PR in Waiting on Me
	// forever, straight through my approval. COMMENTED reviews don't count as
	// verdicts because GitHub wraps every standalone inline comment in an
	// implicit COMMENTED review — treating those as PR-wide responses would
	// let a drive-by comment in one thread clear every other thread. A later
	// dismissal rewrites the review's state to DISMISSED, so a dismissed
	// verdict stops clearing anything and MyReviewDismissed flags the PR
	// instead.
	//
	// myLatestVerdict, which MyApprovalStands reads, counts DISMISSED reviews
	// as verdicts too: only an approval or a change request can be dismissed,
	// and a dismissed approval no longer stands.
	var myLatestReview *github.PullRequestReview
	var myLatestVerdict *github.PullRequestReview
	var myVerdictTime time.Time
	for _, r := range reviews {
		if r == nil || r.SubmittedAt == nil || r.User == nil || r.User.Login == nil {
			continue
		}
		if strings.EqualFold(*r.User.Login, myLogin) {
			if myLatestReview == nil || r.SubmittedAt.After(myLatestReview.SubmittedAt.Time) {
				myLatestReview = r
			}
			switch r.GetState() {
			case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
				if myLatestVerdict == nil || r.SubmittedAt.After(myLatestVerdict.SubmittedAt.Time) {
					myLatestVerdict = r
				}
			}
			if (r.GetState() == "APPROVED" || r.GetState() == "CHANGES_REQUESTED") && r.SubmittedAt.After(myVerdictTime) {
				myVerdictTime = r.SubmittedAt.Time
			}
			if r.SubmittedAt.After(state.LastMeTime) {
				state.LastMeTime = r.SubmittedAt.Time
			}
		} else {
			if r.SubmittedAt.After(state.LastOthersTime) {
				state.LastOthersTime = r.SubmittedAt.Time
			}
		}
	}
	state.MyReviewDismissed = myLatestReview != nil && myLatestReview.GetState() == "DISMISSED"
	state.MyApprovalStands = myLatestVerdict != nil && myLatestVerdict.GetState() == "APPROVED"

	// Fetch Review Comments
	// Group comments by their "thread", remembering who spoke last and when.
	type lastComment struct {
		login string
		at    time.Time
	}
	threads := make(map[int64]lastComment)
	participation := make(map[int64]bool)

	for _, c := range reviewComments {
		if c == nil || c.ID == nil || c.User == nil || c.User.Login == nil {
			continue
		}

		rootID := *c.ID
		if c.InReplyTo != nil {
			rootID = *c.InReplyTo
		}

		var at time.Time
		if c.CreatedAt != nil {
			at = c.CreatedAt.Time
		}
		if prev, ok := threads[rootID]; !ok || !at.Before(prev.at) {
			threads[rootID] = lastComment{login: *c.User.Login, at: at}
		}

		if strings.EqualFold(*c.User.Login, myLogin) {
			participation[rootID] = true
			if c.CreatedAt != nil && c.CreatedAt.After(state.LastMeTime) {
				state.LastMeTime = c.CreatedAt.Time
			}
		} else {
			if c.CreatedAt != nil && c.CreatedAt.After(state.LastOthersTime) {
				state.LastOthersTime = c.CreatedAt.Time
			}
		}
	}

	// A thread is waiting on me only if someone else spoke last in it AND
	// that happened after my latest verdict (see myVerdictTime above).
	for rootID, last := range threads {
		if participation[rootID] && !strings.EqualFold(last.login, myLogin) && last.at.After(myVerdictTime) {
			state.HasUnrespondedComments = true
			break
		}
	}

	// Fetch Issue Comments
	//
	// The conversation tab is treated as one more thread, except the bar for
	// "I responded" is any later activity of mine (LastMeTime), not only a
	// verdict. Only conversation-tab comments count as the dangling reply:
	// this used to compare against LastOthersTime, which also moves on other
	// people's reviews — so a third reviewer approving after me would re-flag
	// any PR I had ever conversation-commented on.
	iParticipated := false
	var lastOtherIssueAt time.Time
	for _, c := range issueComments {
		if c == nil || c.User == nil || c.User.Login == nil {
			continue
		}
		if strings.EqualFold(*c.User.Login, myLogin) {
			iParticipated = true
			if c.CreatedAt != nil && c.CreatedAt.After(state.LastMeTime) {
				state.LastMeTime = c.CreatedAt.Time
			}
		} else {
			if c.CreatedAt != nil {
				if c.CreatedAt.After(state.LastOthersTime) {
					state.LastOthersTime = c.CreatedAt.Time
				}
				if c.CreatedAt.After(lastOtherIssueAt) {
					lastOtherIssueAt = c.CreatedAt.Time
				}
			}
		}
	}
	if iParticipated && lastOtherIssueAt.After(state.LastMeTime) {
		state.HasUnrespondedComments = true
	}

	return state
}

// githubPageSize / githubMaxPages bound every paginated fetch in this package.
// GitHub caps a PR's commit list at 250 entries, and a PR with more than 500
// comments is far past the point where any of this matters, so five pages is
// plenty while keeping the worst case at five calls per list.
const (
	githubPageSize = 100
	githubMaxPages = 5

	// interactionStateConcurrency bounds how many candidate PRs have their
	// interaction state fetched at once. Each GetInteractionState call fans
	// out four HTTP requests of its own, so this caps a filter pass at ~4×
	// this many in-flight calls instead of four per candidate PR — a burst
	// that trips GitHub's secondary rate limits on large repos.
	interactionStateConcurrency = 8
)

// ListAllPages walks the paginated endpoint fetch until it runs out of pages (or
// hits githubMaxPages), returning everything it collected. On error it returns
// the pages gathered so far alongside the error, so callers can still work with
// a partial history rather than falling back to nothing.
//
// Every GitHub list endpoint is paginated, defaults to 30 items per page, and
// returns oldest-first. A caller that passes nil options therefore gets the
// *start* of a PR's history and silently loses the newest entries — the newest
// review, the latest push — which is the opposite of what any caller wants.
// Route every list call through here rather than calling the client directly.
//
// label names the endpoint for the page-cap warning; truncating at githubMaxPages
// is the same silent-data-loss failure this helper exists to prevent, so it is
// logged rather than swallowed.
func ListAllPages[T any](label string, fetch func(opts *github.ListOptions) ([]T, *github.Response, error)) ([]T, error) {
	var all []T
	opts := &github.ListOptions{PerPage: githubPageSize, Page: 1}
	for i := 0; i < githubMaxPages; i++ {
		page, resp, err := fetch(opts)
		if err != nil {
			return all, err
		}
		all = append(all, page...)
		if resp == nil || resp.NextPage == 0 {
			return all, nil
		}
		opts.Page = resp.NextPage
	}
	slog.Warn("Paginated fetch hit the page cap; results are truncated",
		"endpoint", label, "max_pages", githubMaxPages, "per_page", githubPageSize, "collected", len(all))
	return all, nil
}

// ListAllPRReviews returns every review on a PR, not just the first page.
func ListAllPRReviews(ctx context.Context, client *github.Client, owner, repo string, number int) ([]*github.PullRequestReview, error) {
	return ListAllPages("pulls/reviews", func(opts *github.ListOptions) ([]*github.PullRequestReview, *github.Response, error) {
		return client.PullRequests.ListReviews(ctx, owner, repo, number, opts)
	})
}

// ListAllPRComments returns every review comment (comment on code) on a PR.
func ListAllPRComments(ctx context.Context, client *github.Client, owner, repo string, number int) ([]*github.PullRequestComment, error) {
	return ListAllPages("pulls/comments", func(opts *github.ListOptions) ([]*github.PullRequestComment, *github.Response, error) {
		return client.PullRequests.ListComments(ctx, owner, repo, number,
			&github.PullRequestListCommentsOptions{ListOptions: *opts})
	})
}

// ListAllIssueComments returns every conversation comment on a PR.
func ListAllIssueComments(ctx context.Context, client *github.Client, owner, repo string, number int) ([]*github.IssueComment, error) {
	return ListAllPages("issues/comments", func(opts *github.ListOptions) ([]*github.IssueComment, *github.Response, error) {
		return client.Issues.ListComments(ctx, owner, repo, number,
			&github.IssueListCommentsOptions{ListOptions: *opts})
	})
}

// ListAllPRCommits returns every commit on a PR, up to GitHub's own 250 cap.
func ListAllPRCommits(ctx context.Context, client *github.Client, owner, repo string, number int) ([]*github.RepositoryCommit, error) {
	return ListAllPages("pulls/commits", func(opts *github.ListOptions) ([]*github.RepositoryCommit, *github.Response, error) {
		return client.PullRequests.ListCommits(ctx, owner, repo, number, opts)
	})
}

// ParentSHAs returns a commit's parents' SHAs, never nil: a merge has more
// than one, which is how the filtered diffs tell a base branch was merged in.
func ParentSHAs(c *github.RepositoryCommit) []string {
	parents := make([]string, 0, len(c.Parents))
	for _, p := range c.Parents {
		parents = append(parents, p.GetSHA())
	}
	return parents
}

// ListAllRequestedReviewers returns every pending reviewer on a PR. The endpoint
// returns a struct holding two slices rather than a single list, so it needs its
// own accumulation loop instead of ListAllPages.
func ListAllRequestedReviewers(ctx context.Context, client *github.Client, owner, repo string, number int) (*github.Reviewers, error) {
	all := &github.Reviewers{}
	opts := &github.ListOptions{PerPage: githubPageSize, Page: 1}
	for i := 0; i < githubMaxPages; i++ {
		page, resp, err := client.PullRequests.ListReviewers(ctx, owner, repo, number, opts)
		if err != nil {
			return all, err
		}
		if page != nil {
			all.Users = append(all.Users, page.Users...)
			all.Teams = append(all.Teams, page.Teams...)
		}
		if resp == nil || resp.NextPage == 0 {
			return all, nil
		}
		opts.Page = resp.NextPage
	}
	slog.Warn("Paginated fetch hit the page cap; results are truncated",
		"endpoint", "pulls/requested_reviewers", "max_pages", githubMaxPages,
		"users", len(all.Users), "teams", len(all.Teams))
	return all, nil
}

// latestCommitTime returns the newest commit timestamp in commits. It scans for
// the maximum rather than trusting the last element: pagination and rebases both
// hand back lists whose final entry is not the most recent commit, and an
// under-reported "last push" time makes a PR look like I have already responded
// to it.
func latestCommitTime(commits []*github.RepositoryCommit) time.Time {
	var latest time.Time
	for _, c := range commits {
		if c == nil || c.Commit == nil {
			continue
		}
		for _, ts := range []*github.CommitAuthor{c.Commit.Committer, c.Commit.Author} {
			if ts != nil && ts.Date != nil && ts.Date.After(latest) {
				latest = ts.Date.Time
			}
		}
	}
	return latest
}

// PRStateSource answers questions the filters would otherwise ask GitHub, from
// data this process already holds. The workflows layer registers one while
// GitHub webhooks keep that data current (workflows/webhooks.go); git_tools
// can't read those caches itself, since workflows imports it. ok=false sends
// the caller to GitHub as before.
type PRStateSource interface {
	InteractionState(owner, repo string, pr *github.PullRequest) (state InteractionState, ok bool)
	CIStatus(pr *github.PullRequest) (info CIStatusInfo, ok bool)
}

var prStateSource struct {
	sync.RWMutex
	source PRStateSource
}

// SetPRStateSource registers the source GetInteractionState and the CI filters
// consult before asking GitHub. nil clears it.
func SetPRStateSource(source PRStateSource) {
	prStateSource.Lock()
	defer prStateSource.Unlock()
	prStateSource.source = source
}

func currentPRStateSource() PRStateSource {
	prStateSource.RLock()
	defer prStateSource.RUnlock()
	return prStateSource.source
}

// ciStatusForPR is the PR's CI standing for the CI filters: from the registered
// PRStateSource when it can answer, otherwise from the CI runs on the PR's
// branch, as the PR's forge reports them (on GitHub, its Actions runs).
func ciStatusForPR(pr *github.PullRequest) CIStatusInfo {
	if source := currentPRStateSource(); source != nil {
		if info, ok := source.CIStatus(pr); ok {
			return info
		}
	}
	return forge.ForPR(pr).CIStatus(*pr.Base.Repo.Owner.Login, forge.HeadRepoName(pr), pr.GetHead().GetLabel())
}

// interactionStateCacheKey is where GetInteractionState memoizes a PR's
// state, under the owner and repository as the filters pass them: as GitHub
// spells them on the PR.
func interactionStateCacheKey(owner, repo string, number int) string {
	return fmt.Sprintf("interaction_state:%s/%s:%d", owner, repo, number)
}

// ForgetInteractionState drops the state GetInteractionState memoized for pr,
// so the next filter to ask fetches it again. Called once something has
// changed it — a review just submitted — since the memo would otherwise go on
// answering from before for up to ten minutes.
func ForgetInteractionState(pr *github.PullRequest) {
	if pr == nil || pr.Number == nil {
		return
	}
	repo := pr.GetBase().GetRepo()
	GlobalCache.Delete(interactionStateCacheKey(repo.GetOwner().GetLogin(), repo.GetName(), pr.GetNumber()))
}

func GetInteractionState(owner, repo string, pr *github.PullRequest) InteractionState {
	if pr == nil || pr.Number == nil {
		return InteractionState{}
	}

	// Ahead of GlobalCache: a source that can answer has data at least as
	// fresh as anything memoized there.
	if source := currentPRStateSource(); source != nil {
		if state, ok := source.InteractionState(owner, repo, pr); ok {
			return state
		}
	}

	cacheKey := interactionStateCacheKey(owner, repo, *pr.Number)
	if val, found := GlobalCache.Get(cacheKey); found {
		return val.(InteractionState)
	}

	// The PR's own forge holds its reviews and comments.
	f := forge.ForRepo(owner, repo)
	// Add timeout to prevent hanging indefinitely
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	myLogin := config.C().GithubUsername

	// Use goroutines to fetch data in parallel instead of sequentially
	type result struct {
		reviews        []*github.PullRequestReview
		reviewComments []*github.PullRequestComment
		issueComments  []*github.IssueComment
		commits        []*github.RepositoryCommit
		err            error
	}

	resultChan := make(chan result, 4)

	// Every list below is paginated, and shares the timeout ctx above.

	// Fetch Reviews
	go func() {
		reviews, err := f.Reviews(ctx, owner, repo, *pr.Number)
		if err != nil {
			slog.Warn("Error listing reviews", "owner", owner, "repo", repo, "number", *pr.Number, "error", err)
		}
		resultChan <- result{reviews: reviews, err: err}
	}()

	// Fetch Review Comments
	go func() {
		reviewComments, err := f.ReviewComments(ctx, owner, repo, *pr.Number)
		if err != nil {
			slog.Warn("Error listing review comments", "owner", owner, "repo", repo, "number", *pr.Number, "error", err)
		}
		resultChan <- result{reviewComments: reviewComments, err: err}
	}()

	// Fetch Issue Comments
	go func() {
		issueComments, err := f.IssueComments(ctx, owner, repo, *pr.Number)
		if err != nil {
			slog.Warn("Error listing issue comments", "owner", owner, "repo", repo, "number", *pr.Number, "error", err)
		}
		resultChan <- result{issueComments: issueComments, err: err}
	}()

	// Fetch Commits
	go func() {
		commits, err := f.Commits(ctx, owner, repo, *pr.Number)
		if err != nil {
			slog.Warn("Error listing commits", "owner", owner, "repo", repo, "number", *pr.Number, "error", err)
		}
		resultChan <- result{commits: commits, err: err}
	}()

	// Collect results
	var reviews []*github.PullRequestReview
	var reviewComments []*github.PullRequestComment
	var issueComments []*github.IssueComment
	var commits []*github.RepositoryCommit
	hasError := false

	for i := 0; i < 4; i++ {
		res := <-resultChan
		if res.err != nil {
			hasError = true
		}
		if res.reviews != nil {
			reviews = res.reviews
		}
		if res.reviewComments != nil {
			reviewComments = res.reviewComments
		}
		if res.issueComments != nil {
			issueComments = res.issueComments
		}
		if res.commits != nil {
			commits = res.commits
		}
	}

	state := CalculateInteractionState(myLogin, pr, reviews, reviewComments, issueComments)

	// Set LastCommitTime from commits
	state.LastCommitTime = latestCommitTime(commits)

	// Cache the result even if there were errors (with shorter TTL)
	// This prevents retry storms
	ttl := 10 * time.Minute
	if hasError {
		ttl = 2 * time.Minute // Shorter cache for partial/error states
	}
	GlobalCache.Set(cacheKey, state, ttl)
	return state
}

func GetMyTeams() []string {
	cacheKey := "my_teams"
	if val, found := GlobalCache.Get(cacheKey); found {
		return val.([]string)
	}

	client := GetGithubClient()
	ctx := context.Background()

	// List teams for the authenticated user
	// Note: go-github v48 might have different structure. Checking...
	teams, _, err := client.Teams.ListUserTeams(ctx, nil)
	if err != nil {
		slog.Error("Error fetching user teams", "error", err)
		return []string{}
	}

	slugs := []string{}
	for _, t := range teams {
		if t.Slug != nil {
			slugs = append(slugs, *t.Slug)
		}
	}

	GlobalCache.Set(cacheKey, slugs, 30*time.Minute)
	return slugs
}

// reviewRequestedFrom reports whether login has an open personal review request
// on the PR. GitHub logins are case-insensitive, so the comparison uses
// EqualFold: a casing mismatch between the configured GithubUsername and the
// login returned by the API would otherwise match nobody.
func reviewRequestedFrom(pr *github.PullRequest, login string) bool {
	for _, r := range pr.RequestedReviewers {
		if r != nil && r.Login != nil && strings.EqualFold(*r.Login, login) {
			return true
		}
	}
	return false
}

// FilterWaitingOnMe filters against the root-level GithubUsername. Workflows
// build their filters with MakeWaitingOnMeFilter so a per-workflow
// GithubUsername is honored and an unset one is caught at build time.
func FilterWaitingOnMe(prs []*github.PullRequest) []*github.PullRequest {
	return MakeWaitingOnMeFilter(config.C().GithubUsername)(prs)
}

// MakeWaitingOnMeFilter returns a filter matching PRs that need action from
// myLogin. An empty myLogin matches nothing — every check below is an identity
// comparison — so callers must reject that before building the filter.
func MakeWaitingOnMeFilter(myLogin string) PRFilter {
	return func(prs []*github.PullRequest) []*github.PullRequest {
		return filterWaitingOnMe(prs, myLogin)
	}
}

func filterWaitingOnMe(prs []*github.PullRequest, myLogin string) []*github.PullRequest {
	if myLogin == "" {
		// Without an identity every comparison in here is against "", so the
		// filter would quietly match nothing and leave the section empty with no
		// indication of why.
		slog.Error("FilterWaitingOnMe cannot match anything: GithubUsername is not configured")
		return []*github.PullRequest{}
	}

	// A PR is "Waiting on me" if:
	// 1. I have a pending review request on it, OR
	// 2. my last review was dismissed (so I owe a re-review), OR
	// 3. I have unresponded comments and haven't approved the PR.
	//
	// Case 3 ends at an approval. Once I've approved I'm not holding the PR
	// up, so a reply that arrives afterwards — typically the author
	// acknowledging a non-blocking comment — is not waiting on me. An author
	// who does need me again re-requests my review (case 1), and a dismissed
	// approval comes back through case 2. Requesting changes gets no such pass:
	// a reply to that is usually "fixed", and my verdict still blocks the PR.
	//
	// Case 1 is deliberately unconditional. GitHub clears a review request
	// the moment the requested reviewer submits a review, and "re-request
	// review" puts them back into RequestedReviewers — so a login sitting in
	// RequestedReviewers *now* always means an outstanding request, however
	// recently that person reviewed or commented. This used to be gated on
	// "have I acted since the last push / last other action", which hid
	// exactly the re-review case: the prior review is newer than both the
	// last commit and the last comment, so every re-request was filtered out.
	//
	// Case 1 is also free: RequestedReviewers rides along on the PR list we
	// already fetched. Cases 2 and 3 need GetInteractionState's four fetches,
	// but both require some past review or comment of mine, so the
	// interaction set (two search calls, shared and cached — see
	// interaction_prefilter.go) rules them out for most PRs without fetching
	// anything. Only PRs that pass the prefilter pay for a state fetch.
	interacted := openInteractions(prs, myLogin)

	// Process the remaining PRs concurrently to avoid sequential API calls
	type prResult struct {
		pr           *github.PullRequest
		shouldFilter bool
		prefiltered  bool
	}

	resultChan := make(chan prResult)
	var wg sync.WaitGroup
	sem := make(chan struct{}, interactionStateConcurrency)

	for _, pr := range prs {
		if pr == nil || pr.Base == nil || pr.Base.Repo == nil || pr.Base.Repo.Owner == nil || pr.Base.Repo.Owner.Login == nil || pr.Base.Repo.Name == nil {
			continue
		}

		wg.Add(1)
		go func(pr *github.PullRequest) {
			defer wg.Done()

			// Case 1: open review request, no API calls needed.
			if reviewRequestedFrom(pr, myLogin) {
				slog.Debug("FilterWaitingOnMe",
					"repo", *pr.Base.Repo.Name, "number", *pr.Number,
					"included", true, "requested", true)
				resultChan <- prResult{pr: pr, shouldFilter: true}
				return
			}

			// Cases 2 and 3 are impossible without a past interaction of mine.
			if !interacted.mayHaveInteracted(pr) {
				resultChan <- prResult{pr: pr, shouldFilter: false, prefiltered: true}
				return
			}

			sem <- struct{}{}
			state := GetInteractionState(*pr.Base.Repo.Owner.Login, *pr.Base.Repo.Name, pr)
			<-sem

			shouldFilter := state.MyReviewDismissed || (state.HasUnrespondedComments && !state.MyApprovalStands)

			slog.Debug("FilterWaitingOnMe",
				"repo", *pr.Base.Repo.Name, "number", *pr.Number, "included", shouldFilter,
				"requested", false, "review_dismissed", state.MyReviewDismissed,
				"unresponded_comments", state.HasUnrespondedComments,
				"approval_stands", state.MyApprovalStands,
				"last_me", state.LastMeTime, "last_others", state.LastOthersTime,
				"last_commit", state.LastCommitTime)

			resultChan <- prResult{pr: pr, shouldFilter: shouldFilter}
		}(pr)
	}

	// Close channel when all goroutines complete
	go func() {
		wg.Wait()
		close(resultChan)
	}()

	// Collect results
	filtered := []*github.PullRequest{}
	prefiltered := 0
	for result := range resultChan {
		if result.shouldFilter {
			filtered = append(filtered, result.pr)
		}
		if result.prefiltered {
			prefiltered++
		}
	}

	// One line per cycle saying how many PRs survived. An empty section is
	// otherwise indistinguishable from a section nobody asked a review on.
	// prefilter_skipped says how many candidates were decided without any
	// per-PR API calls; ~0 on a big candidate list means the prefilter is
	// failing open (see the error log in SearchMyOpenInteractions).
	slog.Info("FilterWaitingOnMe", "user", myLogin, "candidates", len(prs),
		"matched", len(filtered), "prefilter_skipped", prefiltered)

	return filtered
}

// FilterWaitingOnAuthor filters against the root-level GithubUsername. See
// FilterWaitingOnMe for why workflows use the Make… variant instead.
func FilterWaitingOnAuthor(prs []*github.PullRequest) []*github.PullRequest {
	return MakeWaitingOnAuthorFilter(config.C().GithubUsername)(prs)
}

// MakeWaitingOnAuthorFilter returns a filter matching PRs where myLogin acted
// last and the author owes the next move. As with MakeWaitingOnMeFilter, an
// empty myLogin can only match nothing.
func MakeWaitingOnAuthorFilter(myLogin string) PRFilter {
	return func(prs []*github.PullRequest) []*github.PullRequest {
		return filterWaitingOnAuthor(prs, myLogin)
	}
}

func filterWaitingOnAuthor(prs []*github.PullRequest, myLogin string) []*github.PullRequest {
	if myLogin == "" {
		slog.Error("FilterWaitingOnAuthor cannot match anything: GithubUsername is not configured")
		return []*github.PullRequest{}
	}

	// "Waiting on the author" means I acted last and nothing new has come
	// back since. As in filterWaitingOnMe, two cheap checks decide most PRs
	// before paying for a GetInteractionState fetch:
	//
	//   - An open review request on me (free to check) outranks the
	//     timestamps: the ball is back in my court, not the author's. Without
	//     this a re-requested PR would show up in both the "Waiting on Me"
	//     and "Waiting on Author" sections.
	//   - "I acted last" requires that I acted at all: actedSinceOthers needs
	//     a nonzero LastMeTime, and only a review or comment of mine sets it.
	//     A PR outside the interaction set (see interaction_prefilter.go)
	//     cannot match, so its state fetch is skipped.
	interacted := openInteractions(prs, myLogin)

	// Process the remaining PRs concurrently to avoid sequential API calls
	type prResult struct {
		pr           *github.PullRequest
		shouldFilter bool
	}

	resultChan := make(chan prResult)
	var wg sync.WaitGroup
	sem := make(chan struct{}, interactionStateConcurrency)

	for _, pr := range prs {
		if pr == nil || pr.Base == nil || pr.Base.Repo == nil || pr.Base.Repo.Owner == nil || pr.Base.Repo.Owner.Login == nil || pr.Base.Repo.Name == nil {
			continue
		}

		wg.Add(1)
		go func(pr *github.PullRequest) {
			defer wg.Done()

			if reviewRequestedFrom(pr, myLogin) {
				resultChan <- prResult{pr: pr, shouldFilter: false}
				return
			}

			if !interacted.mayHaveInteracted(pr) {
				resultChan <- prResult{pr: pr, shouldFilter: false}
				return
			}

			sem <- struct{}{}
			state := GetInteractionState(*pr.Base.Repo.Owner.Login, *pr.Base.Repo.Name, pr)
			<-sem

			actedSinceOthers := !state.LastMeTime.IsZero() && state.LastMeTime.After(state.LastOthersTime) && state.LastMeTime.After(state.LastCommitTime)

			// A dismissal of my last review also puts the ball back in my
			// court (the open-request case was already handled above).
			resultChan <- prResult{pr: pr, shouldFilter: actedSinceOthers && !state.MyReviewDismissed}
		}(pr)
	}

	// Close channel when all goroutines complete
	go func() {
		wg.Wait()
		close(resultChan)
	}()

	// Collect results
	filtered := []*github.PullRequest{}
	for result := range resultChan {
		if result.shouldFilter {
			filtered = append(filtered, result.pr)
		}
	}

	return filtered
}

func MakeLabelFilter(targetLabel string) PRFilter {
	return func(prs []*github.PullRequest) []*github.PullRequest {
		filtered := []*github.PullRequest{}
		for _, pr := range prs {
			for _, label := range pr.Labels {
				if label.Name != nil && *label.Name == targetLabel {
					filtered = append(filtered, pr)
					break
				}
			}
		}
		return filtered
	}
}
func MakeAuthorFilter(authorLogin string) PRFilter {
	return func(prs []*github.PullRequest) []*github.PullRequest {
		return FilterPRsByAuthor(prs, authorLogin)
	}
}

func MakeExcludeAuthorFilter(authorLogin string) PRFilter {
	return func(prs []*github.PullRequest) []*github.PullRequest {
		return FilterPRsExcludeAuthor(prs, authorLogin)
	}
}

// GetFileContent fetches the content of a file from a GitHub repository at a given ref (branch, tag, or SHA).
func GetFileContent(client *github.Client, owner, repo, path, ref string) (string, error) {
	opts := &github.RepositoryContentGetOptions{Ref: ref}
	fileContent, _, _, err := client.Repositories.GetContents(context.Background(), owner, repo, path, opts)
	if err != nil {
		return "", fmt.Errorf("error fetching file content for %s at ref %s: %w", path, ref, err)
	}
	if fileContent == nil {
		return "", fmt.Errorf("path %s is a directory, not a file", path)
	}
	content, err := fileContent.GetContent()
	if err != nil {
		return "", fmt.Errorf("error decoding file content for %s: %w", path, err)
	}
	return content, nil
}
