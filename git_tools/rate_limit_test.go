package git_tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-github/v74/github"
)

func rateHeaders(resource string, remaining, limit int) http.Header {
	return rateHeadersUntil(resource, remaining, limit, time.Now().Add(time.Minute))
}

func rateHeadersUntil(resource string, remaining, limit int, resetAt time.Time) http.Header {
	h := http.Header{}
	if resource != "" {
		h.Set("X-RateLimit-Resource", resource)
	}
	h.Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	h.Set("X-RateLimit-Limit", strconv.Itoa(limit))
	h.Set("X-RateLimit-Reset", strconv.FormatInt(resetAt.Unix(), 10))
	return h
}

// withRateLimits gives the test rate limits nothing has been read of yet, in
// place of the ones every client in the process shares.
func withRateLimits(t *testing.T) *RateLimitManager {
	t.Helper()
	old := globalRateLimitManager
	globalRateLimitManager = NewRateLimitManager()
	t.Cleanup(func() { globalRateLimitManager = old })
	return globalRateLimitManager
}

// A search reply reports search's 30-a-minute budget under the same header
// names as REST's. Read as the REST budget, a couple of searches would put
// every REST request into the throttle.
func TestSearchRepliesDoNotTouchTheRESTBudget(t *testing.T) {
	m := NewRateLimitManager()
	m.UpdateFromHeaders(RateResourceCore, rateHeaders("core", 4000, 5000))
	// The transport expected core, but the reply says what it was charged to.
	m.UpdateFromHeaders(RateResourceCore, rateHeaders("search", 3, 30))

	if core := m.GetStatus(); core.Remaining != 4000 || core.Limit != 5000 {
		t.Errorf("core = %d/%d, want the 4000/5000 core reply", core.Remaining, core.Limit)
	}
	if search := m.GetStatusFor(RateResourceSearch); search.Remaining != 3 || search.Limit != 30 {
		t.Errorf("search = %d/%d, want 3/30", search.Remaining, search.Limit)
	}
}

// A reply that doesn't name its budget is charged to the one its transport
// expected.
func TestRepliesWithoutAResourceUseTheFallback(t *testing.T) {
	m := NewRateLimitManager()
	m.UpdateFromHeaders(RateResourceGraphQL, rateHeaders("", 4321, 5000))

	if graphQL := m.GetStatusFor(RateResourceGraphQL); graphQL.Remaining != 4321 {
		t.Errorf("graphql remaining = %d, want 4321", graphQL.Remaining)
	}
	if core := m.GetStatus(); core.Remaining != defaultRateLimit {
		t.Errorf("core remaining = %d, want it untouched", core.Remaining)
	}
}

func TestRESTRequestsAreChargedToTheirBudget(t *testing.T) {
	for path, want := range map[string]string{
		"/search/issues":            RateResourceSearch,
		"/repos/acme/widgets/pulls": RateResourceCore,
		"/user/teams":               RateResourceCore,
	} {
		req := &http.Request{URL: &url.URL{Path: path}}
		if got := restRateResource(req); got != want {
			t.Errorf("restRateResource(%s) = %q, want %q", path, got, want)
		}
	}
}

// A spent budget holds back only the requests that would spend it.
func TestWaitIfNeededWaitsOnlyOnTheSpentBudget(t *testing.T) {
	m := NewRateLimitManager()
	m.UpdateFromHeaders(RateResourceSearch, rateHeaders("search", 0, 30))

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := m.WaitIfNeeded(ctx, RateResourceSearch); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("search wait = %v, want it held until the deadline", err)
	}
	if err := m.WaitIfNeeded(context.Background(), RateResourceCore); err != nil {
		t.Errorf("core wait = %v, want no wait at all", err)
	}
}

func TestThrottleThresholdsScaleWithTheBudget(t *testing.T) {
	m := NewRateLimitManager()
	for _, tc := range []struct{ limit, throttleAt, reserve int }{
		{5000, 100, 10},
		{30, 0, 0},
		{0, 100, 10}, // a reply that didn't say: assume the usual budget
	} {
		throttleAt, reserve := m.thresholds(tc.limit)
		if throttleAt != tc.throttleAt || reserve != tc.reserve {
			t.Errorf("thresholds(%d) = (%d, %d), want (%d, %d)", tc.limit, throttleAt, reserve, tc.throttleAt, tc.reserve)
		}
	}
}

// /rate_limit reports every budget at once, which is how the GraphQL budget is
// known even when nothing has spent from it lately.
func TestReadRateLimitsReadsEveryBudget(t *testing.T) {
	withRateLimits(t)
	readFakeRateLimits(t, 4900, time.Now().Add(time.Hour))

	if core := GetRateLimitStatus(); core.Remaining != 4900 || core.Limit != 5000 {
		t.Errorf("core = %d/%d, want 4900/5000", core.Remaining, core.Limit)
	}
	if graphQL := GetRateLimitStatusFor(RateResourceGraphQL); graphQL.Remaining != 1234 {
		t.Errorf("graphql remaining = %d, want 1234", graphQL.Remaining)
	}
	if search := GetRateLimitStatusFor(RateResourceSearch); search.Remaining != 29 || search.Limit != 30 {
		t.Errorf("search = %d/%d, want 29/30", search.Remaining, search.Limit)
	}
}

// readFakeRateLimits calls ReadRateLimits against a /rate_limit that has
// core left of the REST budget until resetAt.
func readFakeRateLimits(t *testing.T, core int, resetAt time.Time) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"resources":{
			"core":{"limit":5000,"remaining":%d,"reset":%d},
			"graphql":{"limit":5000,"remaining":1234,"reset":%[2]d},
			"search":{"limit":30,"remaining":29,"reset":%[2]d}}}`, core, resetAt.Unix())
	}))
	t.Cleanup(srv.Close)
	client := github.NewClient(nil)
	client.BaseURL, _ = url.Parse(srv.URL + "/")
	if err := ReadRateLimits(client); err != nil {
		t.Fatalf("ReadRateLimits: %v", err)
	}
}

// GitHub can meter core with two counters at once, and /rate_limit describes
// the one most requests aren't charged to: thousands left there while reviews
// and check runs are being refused. What is left is what the emptier one says.
func TestTheEmptiestCounterIsWhatIsLeft(t *testing.T) {
	m := withRateLimits(t)
	spentUntil := time.Now().Add(20 * time.Minute)
	m.UpdateFromHeaders(RateResourceCore, rateHeadersUntil("core", 0, 5000, spentUntil))
	// Later readings of the healthy one, from a reply and from /rate_limit.
	m.UpdateFromHeaders(RateResourceCore, rateHeadersUntil("core", 4132, 5000, time.Now().Add(26*time.Minute)))
	readFakeRateLimits(t, 4131, time.Now().Add(26*time.Minute))

	core := GetRateLimitStatus()
	if core.Remaining != 0 || core.ResetAt.Unix() != spentUntil.Unix() {
		t.Errorf("core = %d left until %v, want the spent counter's 0 until %v", core.Remaining, core.ResetAt, spentUntil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := m.WaitIfNeeded(ctx, RateResourceCore); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("core wait = %v, want it held for the spent counter", err)
	}
}

// Requests overlap, so replies don't arrive in the order GitHub counted them.
func TestALateReplyDoesNotGiveBudgetBack(t *testing.T) {
	m := NewRateLimitManager()
	resetAt := time.Now().Add(time.Minute)
	m.UpdateFromHeaders(RateResourceCore, rateHeadersUntil("core", 40, 5000, resetAt))
	m.UpdateFromHeaders(RateResourceCore, rateHeadersUntil("core", 55, 5000, resetAt))
	if core := m.GetStatus(); core.Remaining != 40 {
		t.Errorf("core remaining = %d, want the lower 40", core.Remaining)
	}
}

func TestACounterStopsCountingOnceItResets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewRateLimitManager()
		m.UpdateFromHeaders(RateResourceCore, rateHeadersUntil("core", 0, 15000, time.Now().Add(time.Minute)))
		m.UpdateFromHeaders(RateResourceCore, rateHeadersUntil("core", 900, 15000, time.Now().Add(time.Hour)))

		time.Sleep(2 * time.Minute)
		if core := m.GetStatus(); core.Remaining != 900 {
			t.Errorf("core remaining = %d, want the 900 of the counter still running", core.Remaining)
		}
		time.Sleep(time.Hour)
		if core := m.GetStatus(); core.Remaining != 15000 || core.Limit != 15000 {
			t.Errorf("core = %d/%d, want a whole budget once both have reset", core.Remaining, core.Limit)
		}
		// Nothing piles up over a long run.
		m.UpdateFromHeaders(RateResourceCore, rateHeadersUntil("core", 14999, 15000, time.Now().Add(time.Hour)))
		if n := len(m.budgets[RateResourceCore]); n != 1 {
			t.Errorf("%d counters held, want only the one still running", n)
		}
	})
}

// limitedTransport answers each request with the next of replies, the last one
// for good, and records what was sent.
type limitedTransport struct {
	replies []func() *http.Response
	sent    []string // each request's method and body
}

func (l *limitedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body := ""
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		body = string(b)
	}
	reply := l.replies[min(len(l.sent), len(l.replies)-1)]
	l.sent = append(l.sent, strings.TrimSpace(r.Method+" "+body))
	resp := reply()
	resp.Request = r
	return resp, nil
}

func answer(status int, header http.Header) func() *http.Response {
	return func() *http.Response {
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader("{}"))}
	}
}

func restTransport(next http.RoundTripper) http.RoundTripper {
	return &rateLimitedRoundTripper{next: next, manager: NewRateLimitManager(), resourceFor: restRateResource}
}

// A read refused because the budget is spent goes out again when it resets,
// however far off that is, instead of failing after a few seconds.
func TestAReadWaitsOutASpentBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		resetAt := start.Add(40 * time.Minute)
		next := &limitedTransport{replies: []func() *http.Response{
			answer(http.StatusForbidden, rateHeadersUntil("core", 0, 5000, resetAt)),
			answer(http.StatusOK, rateHeadersUntil("core", 4999, 5000, resetAt.Add(time.Hour))),
		}}
		req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/acme/widgets/pulls/1/reviews", nil)
		resp, err := restTransport(next).RoundTrip(req)
		if err != nil {
			t.Fatalf("RoundTrip: %v", err)
		}
		if resp.StatusCode != http.StatusOK || len(next.sent) != 2 {
			t.Errorf("status %d after %d requests, want 200 after 2", resp.StatusCode, len(next.sent))
		}
		if waited := time.Since(start); waited < 40*time.Minute || waited > 41*time.Minute {
			t.Errorf("waited %v, want until the reset 40m away", waited)
		}
	})
}

// Reads waiting for one budget leave the requests that spend another alone.
func TestWaitingReadsHoldNoSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		m := NewRateLimitManager()
		next := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && time.Since(start) < time.Minute {
				return answer(http.StatusForbidden, rateHeadersUntil("core", 0, 5000, start.Add(time.Minute)))(), nil
			}
			return answer(http.StatusOK, http.Header{})(), nil
		})
		rest := &rateLimitedRoundTripper{next: next, manager: m, resourceFor: restRateResource}
		var reads sync.WaitGroup
		defer reads.Wait()
		for range cap(githubSemaphore) {
			reads.Go(func() {
				req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/acme/widgets/pulls/1", nil)
				if _, err := rest.RoundTrip(req); err != nil {
					t.Errorf("read: %v", err)
				}
			})
		}
		synctest.Wait() // every one refused, and waiting

		if held := len(githubSemaphore); held != 0 {
			t.Fatalf("%d slots held by waiting requests", held)
		}
		graphQL := &rateLimitedRoundTripper{next: next, manager: m, resourceFor: graphQLRateResource}
		req, _ := http.NewRequest(http.MethodPost, "https://api.github.com/graphql", strings.NewReader("{}"))
		if _, err := graphQL.RoundTrip(req); err != nil {
			t.Fatalf("GraphQL: %v", err)
		}
		if waited := time.Since(start); waited != 0 {
			t.Errorf("the GraphQL request took %v, want it sent at once", waited)
		}
	})
}

// A review submitted while the budget is spent must not go out up to an hour
// after the reviewer pressed the button.
func TestAWriteFailsAtOnceOnASpentBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		resetAt := start.Add(40 * time.Minute)
		next := &limitedTransport{replies: []func() *http.Response{
			answer(http.StatusForbidden, rateHeadersUntil("core", 0, 5000, resetAt)),
		}}
		rt := restTransport(next)
		for range 2 { // the second with the budget already known to be spent
			req, _ := http.NewRequest(http.MethodPost, "https://api.github.com/repos/acme/widgets/pulls/1/reviews", strings.NewReader("LGTM"))
			_, err := rt.RoundTrip(req)
			if err == nil || !strings.Contains(err.Error(), resetAt.Local().Format("15:04")) {
				t.Errorf("err = %v, want it to say when the limit resets", err)
			}
		}
		if waited := time.Since(start); waited != 0 || len(next.sent) != 2 {
			t.Errorf("%d requests over %v, want each sent once, at once", len(next.sent), waited)
		}
	})
}

// Asking how much is left is free, and is how a cycle that used the budget up
// gets to say so.
func TestAskingForTheRateLimitNeverWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		m := NewRateLimitManager()
		m.UpdateFromHeaders(RateResourceCore, rateHeadersUntil("core", 0, 5000, start.Add(time.Hour)))
		next := &limitedTransport{replies: []func() *http.Response{answer(http.StatusOK, http.Header{})}}
		rt := &rateLimitedRoundTripper{next: next, manager: m, resourceFor: restRateResource}
		req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/rate_limit", nil)
		if _, err := rt.RoundTrip(req); err != nil {
			t.Fatalf("RoundTrip: %v", err)
		}
		if waited := time.Since(start); waited != 0 {
			t.Errorf("waited %v for a request GitHub doesn't charge", waited)
		}
	})
}

// The first attempt reads the request's body to its end, so a retry needs it
// over again.
func TestARetrySendsTheBodyAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		next := &limitedTransport{replies: []func() *http.Response{
			answer(http.StatusTooManyRequests, http.Header{"Retry-After": {"5"}}),
			answer(http.StatusOK, http.Header{}),
		}}
		start := time.Now()
		req, _ := http.NewRequest(http.MethodPost, "https://api.github.com/repos/acme/widgets/pulls/1/reviews", strings.NewReader("LGTM"))
		if _, err := restTransport(next).RoundTrip(req); err != nil {
			t.Fatalf("RoundTrip: %v", err)
		}
		if len(next.sent) != 2 || next.sent[0] != "POST LGTM" || next.sent[1] != "POST LGTM" {
			t.Errorf("sent %q, want the review both times", next.sent)
		}
		if waited := time.Since(start); waited != 5*time.Second {
			t.Errorf("retried after %v, want the 5s GitHub asked for", waited)
		}
	})
}

// A limit that never lets up ends in an error, not in retrying for good.
func TestRetriesRunOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for name, header := range map[string]http.Header{
			"backing off":                    {},
			"a reset that is already behind": rateHeadersUntil("core", 0, 5000, time.Now().Add(-time.Minute)),
		} {
			next := &limitedTransport{replies: []func() *http.Response{answer(http.StatusTooManyRequests, header)}}
			start := time.Now()
			req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/acme/widgets/pulls", nil)
			if _, err := restTransport(next).RoundTrip(req); err == nil {
				t.Errorf("%s: no error", name)
			}
			if waited := time.Since(start); len(next.sent) != 4 || waited != 7*time.Second {
				t.Errorf("%s: %d requests over %v, want 4 over 1s+2s+4s", name, len(next.sent), waited)
			}
		}
	})
}
