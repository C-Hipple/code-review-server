// This file is the cheap prefilter in front of the identity filters
// (FilterWaitingOnMe / FilterWaitingOnAuthor).
//
// # Why this exists
//
// Both filters decide each PR from InteractionState, and GetInteractionState
// costs four paginated API fetches per PR (reviews, review comments, issue
// comments, commits). On small repos that was fine; pointing a workflow at a
// repo with hundreds of open PRs (multimediallc/chaturbate holds ~300) makes a
// single cold filter pass cost over a thousand core API requests — a large
// slice of the 5,000/hour authenticated rate limit, every cycle, delivered in
// a concurrent burst big enough to trip GitHub's secondary limits.
//
// # The insight
//
// Almost none of those fetches can change the answer. The filters match on:
//
//  1. "I have an open review request" — already answered by
//     pr.RequestedReviewers on the PR object the list fetch handed us. Free.
//  2. "My last review was dismissed" — impossible unless I once reviewed the PR.
//  3. "A comment thread is waiting on my reply" — impossible unless I once
//     commented (CalculateInteractionState only flags threads I participated in).
//  4. (WaitingOnAuthor) "I acted last" — impossible unless I acted at all:
//     actedSinceOthers needs a nonzero LastMeTime, which only a review or
//     comment of mine can set.
//
// Signals 2–4 all require some past review or comment of mine, and GitHub's
// search API can list every open PR with any such interaction in exactly two
// queries:
//
//	is:pr is:open reviewed-by:<login>   every review I submitted, in any state.
//	                                    This also covers standalone inline diff
//	                                    comments: GitHub wraps each one in an
//	                                    implicit review object.
//	is:pr is:open commenter:<login>     conversation-tab (issue) comments.
//
// involves:<login> looks like a one-query replacement but expands to
// author/assignee/mentions/commenter only — it misses a comment-less approval,
// which is exactly the review that gets dismissed and puts a PR back in my
// court. Hence two queries, not one.
//
// A PR outside the union of those two result sets cannot match signals 2–4,
// so the filters skip its InteractionState fetch entirely. Two requests on the
// search API's separate rate budget (30/minute) replace hundreds of calls on
// the 5,000/hour core budget.
//
// # Why there are no repo: qualifiers
//
// Search queries are capped at 256 characters, so qualifying by every
// configured repo can't fit. Instead the searches run over everything the
// token can see and membership is only ever tested for PRs the workflow
// already fetched — over-matching costs nothing.
//
// # Failure policy: fail open, loudly
//
// A failed or unavailable search yields a nil InteractionSet, which
// MayHaveInteracted treats as "unknown — check everything": the filters fall
// back to the old exhaustive behavior, expensive but never wrong. The set is
// never allowed to silently narrow results beyond what the searches actually
// returned: truncated pagination and IncompleteResults are treated as
// failures, not partial sets. An identity section quietly missing PRs is this
// project's least-debuggable failure mode (see cmd/debug_waiting_on_me), so
// slowness always wins over wrongness.
//
// # Staleness
//
// The search index is eventually consistent and the set is cached for
// interactionSetTTL, so entries can lag reality by a cycle. That is benign for
// the filters' semantics: getting INTO the set requires an action of mine, so
// a lagging entry is a PR I just acted on — precisely a PR that is not waiting
// on me right now. Signal 1 (an open review request) never goes through the
// set at all, so a fresh request or re-request still matches the same cycle.
// Signal 4 is the exception: a PR I just acted on is precisely one that may be
// waiting on its author. So a review submitted through this server is added
// to the set at once, and to sets searched while the index catches up
// (NoteOpenInteraction).

package git_tools

import (
	"context"
	"crs/forge"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v74/github"
)

// InteractionSet is the set of open PRs a login has reviewed or commented on,
// keyed by lowercased "owner/repo#number". A nil set means the searches were
// unavailable; see MayHaveInteracted for how that fails open.
type InteractionSet = forge.InteractionSet

const (
	// interactionSetTTL caches the search results for roughly one workflow
	// cycle, so the two searches run once per cycle no matter how many
	// identity filters (or repos) share them.
	interactionSetTTL = 10 * time.Minute

	// interactionSetErrTTL caches a failure (as a nil set) briefly, so a
	// broken search API isn't retried by every filter call, but recovery
	// still happens well within a cycle or two.
	interactionSetErrTTL = 2 * time.Minute

	// searchInteractionMaxPages bounds each search at 5×100 results. More
	// than 500 open PRs with my involvement almost certainly means a query
	// matched something unintended; the fetch fails (→ nil, fail open)
	// rather than returning a silently truncated set.
	searchInteractionMaxPages = 5
	searchInteractionPageSize = 100
)

// interactionSets is, for each forge a filter's PRs come from, the open PRs a
// login has reviewed or commented on there, by forge ID. Only a PR's own forge
// knows what the login did on it, so a filter asks each forge once.
type interactionSets map[string]InteractionSet

// openInteractions asks each forge prs come from for login's open
// interactions (forge.PRSource.OpenInteractions: on GitHub,
// SearchMyOpenInteractions).
func openInteractions(prs []*github.PullRequest, login string) interactionSets {
	sets := interactionSets{}
	for _, pr := range prs {
		if pr == nil {
			continue
		}
		f := forge.ForPR(pr)
		if _, asked := sets[f.ID()]; !asked {
			sets[f.ID()] = f.OpenInteractions(login)
		}
	}
	return sets
}

// mayHaveInteracted is InteractionSet.MayHaveInteracted against the set from
// pr's forge; a forge that wasn't asked has a nil set, which fails open.
func (s interactionSets) mayHaveInteracted(pr *github.PullRequest) bool {
	return s[forge.ForPR(pr).ID()].MayHaveInteracted(pr)
}

// fetchInteractionSet is a seam for tests; production always points it at
// fetchInteractionSetFromGithub.
var fetchInteractionSet = fetchInteractionSetFromGithub

func interactionSetCacheKey(login string) string {
	return "open_interactions:" + strings.ToLower(login)
}

func interactionKey(owner, repo string, number int) string {
	return forge.InteractionKey(owner, repo, number)
}

// SearchMyOpenInteractions returns the set of open PRs login has reviewed or
// commented on, built from two GitHub search queries and cached for
// interactionSetTTL. On any failure it returns nil, which callers must treat
// as "unknown" — see MayHaveInteracted.
func SearchMyOpenInteractions(login string) InteractionSet {
	if login == "" {
		return nil
	}
	cacheKey := interactionSetCacheKey(login)
	if val, found := GlobalCache.Get(cacheKey); found {
		return val.(InteractionSet)
	}

	set, err := fetchInteractionSet(login)
	if err != nil {
		// Fail open: the filters revert to per-PR fetches for a while —
		// expensive, never wrong. Cached so a dead search API isn't hit
		// again by every filter call in the meantime.
		slog.Error("Interaction prefilter unavailable; identity filters fall back to per-PR fetches",
			"login", login, "error", err)
		GlobalCache.Set(cacheKey, InteractionSet(nil), interactionSetErrTTL)
		return nil
	}

	slog.Info("Interaction prefilter refreshed", "login", login, "open_prs_interacted", len(set))
	// The search index lags: a review submitted a moment ago may not be in
	// what it just returned.
	set = withInteractions(set, recentInteractionKeys(login)...)
	GlobalCache.Set(cacheKey, set, interactionSetTTL)
	return set
}

// recentInteractionTTL is how long a review or comment made through this
// server is added to login's interaction set: well past the search index
// catching up with it.
const recentInteractionTTL = 30 * time.Minute

// recentInteractions is, by lowercased login, the PRs (interactionKey) that
// login reviewed or commented on through this server, and when.
var recentInteractions struct {
	sync.Mutex
	byLogin map[string]map[string]time.Time
}

// NoteOpenInteraction records that login has just reviewed or commented on
// owner/repo#number. Getting into the interaction set takes an action of the
// login's, and the searches behind it can't see one that recent — so without
// this the filters would go on skipping the PR's interaction state, taking
// the review that put the ball in the author's court as never having
// happened, until the set is searched again and the index has caught up.
// The cached set has the PR added at once; a set searched afresh in the
// next recentInteractionTTL gets it too.
func NoteOpenInteraction(login, owner, repo string, number int) {
	login = strings.ToLower(strings.TrimSpace(login))
	if login == "" || owner == "" || repo == "" || number <= 0 {
		return
	}
	key := interactionKey(owner, repo, number)
	recentInteractions.Lock()
	if recentInteractions.byLogin == nil {
		recentInteractions.byLogin = map[string]map[string]time.Time{}
	}
	if recentInteractions.byLogin[login] == nil {
		recentInteractions.byLogin[login] = map[string]time.Time{}
	}
	recentInteractions.byLogin[login][key] = time.Now()
	recentInteractions.Unlock()

	GlobalCache.Update(interactionSetCacheKey(login), func(value interface{}) interface{} {
		set, _ := value.(InteractionSet)
		return withInteractions(set, key)
	})
}

// recentInteractionKeys returns the PRs noted for login within
// recentInteractionTTL, forgetting older ones.
func recentInteractionKeys(login string) []string {
	login = strings.ToLower(login)
	recentInteractions.Lock()
	defer recentInteractions.Unlock()
	noted := recentInteractions.byLogin[login]
	keys := make([]string, 0, len(noted))
	for key, at := range noted {
		if time.Since(at) > recentInteractionTTL {
			delete(noted, key)
			continue
		}
		keys = append(keys, key)
	}
	return keys
}

// withInteractions returns set with keys in it. The set may be shared by
// filters reading it, so a set missing any is copied rather than written to;
// a nil set (searches unavailable) stays nil, since it already fails open.
func withInteractions(set InteractionSet, keys ...string) InteractionSet {
	if set == nil {
		return nil
	}
	var grown InteractionSet
	for _, key := range keys {
		if set[key] || grown[key] {
			continue
		}
		if grown == nil {
			grown = maps.Clone(set)
		}
		grown[key] = true
	}
	if grown == nil {
		return set
	}
	return grown
}

func fetchInteractionSetFromGithub(login string) (InteractionSet, error) {
	client := GetGithubClient()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	set := InteractionSet{}
	for _, query := range []string{
		fmt.Sprintf("is:pr is:open reviewed-by:%s", login),
		fmt.Sprintf("is:pr is:open commenter:%s", login),
	} {
		opts := &github.SearchOptions{ListOptions: github.ListOptions{PerPage: searchInteractionPageSize, Page: 1}}
		for page := 0; ; page++ {
			if page == searchInteractionMaxPages {
				return nil, fmt.Errorf("search %q did not terminate within %d pages", query, searchInteractionMaxPages)
			}
			result, resp, err := client.Search.Issues(ctx, query, opts)
			if err != nil {
				return nil, fmt.Errorf("search %q: %w", query, err)
			}
			if result.GetIncompleteResults() {
				return nil, fmt.Errorf("search %q returned incomplete results", query)
			}
			for _, issue := range result.Issues {
				owner, repo, ok := splitRepositoryAPIURL(issue.GetRepositoryURL())
				if !ok || issue.Number == nil {
					continue
				}
				set[interactionKey(owner, repo, *issue.Number)] = true
			}
			if resp == nil || resp.NextPage == 0 {
				break
			}
			opts.Page = resp.NextPage
		}
	}
	return set, nil
}

// splitRepositoryAPIURL extracts owner and repo from an issue's RepositoryURL
// ("https://api.github.com/repos/OWNER/REPO") — search results carry their
// repository only in that form.
func splitRepositoryAPIURL(url string) (owner, repo string, ok bool) {
	_, path, found := strings.Cut(url, "/repos/")
	if !found {
		return "", "", false
	}
	parts := strings.Split(path, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}
