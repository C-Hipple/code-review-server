package server

import (
	"crs/ai"
	"crs/config"
	"crs/database"
	"crs/git_tools"
	"encoding/json"
	"log/slog"
	"strings"
)

// Where a PR stands on GitHub, read from the caches alone: each workflow cycle
// refreshes them for the open PRs it lists, drafts included, and webhook
// deliveries patch them as things happen. Nothing here fails what asks for it:
// a cache that can't be read is logged and says nothing.

// cachedConflicts reports whether GitHub last said a PR's head conflicts with
// its base.
func cachedConflicts(db *database.DB, number int, repo string) bool {
	state, _, err := db.GetPRMergeability(number, repo)
	if err != nil {
		slog.Warn("Error loading a PR's mergeability", "pr", number, "repo", repo, "error", err)
		return false
	}
	return state == git_tools.MergeabilityConflicting
}

// cachedCI sums up the CI on a PR's head commit: the head SHA the last fetch
// recorded, and that commit's statuses and check runs.
func cachedCI(db *database.DB, number int, repo string) git_tools.CISummary {
	sha, _, err := db.GetPullRequestSHAs(number, repo)
	if err != nil {
		slog.Warn("Error loading a PR's head SHA", "pr", number, "repo", repo, "error", err)
		return git_tools.CISummary{}
	}
	if sha == "" {
		return git_tools.CISummary{}
	}
	var combined CombinedPRStatus
	if !decodeCached(number, repo, "CI status", &combined, func() (string, error) { return db.GetCIStatus(number, repo, sha) }) {
		return git_tools.CISummary{}
	}
	// Rows cached before GetCheckRuns left out superseded runs.
	return git_tools.SummarizeCI(combined.Status, git_tools.LatestCheckRunResults(combined.CheckRuns, nil))
}

// decodeCached decodes one of a PR's JSON caches into out, reporting whether
// there was one to decode.
func decodeCached(number int, repo, what string, out any, read func() (string, error)) bool {
	raw, err := read()
	if err == nil && raw == "" {
		return false
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), out)
	}
	if err != nil {
		slog.Warn("Error reading a PR's cached "+what, "pr", number, "repo", repo, "error", err)
	}
	return err == nil
}

// approvalState is what of a PR's state holds an auto-approve verdict back
// (ai.AutoApproveReport.HeldTo). A closed or merged PR has nothing left to
// approve, so nothing holds its verdict.
func approvalState(owner, repo string, number int) ai.PRState {
	db := config.C().DB
	if db == nil || prClosed(owner, repo, number) {
		return ai.PRState{}
	}
	ci := cachedCI(db, number, repo)
	state := ai.PRState{
		CIFailed:  ci.Failed,
		CIRunning: ci.State == git_tools.CIStatePending,
		Conflicts: cachedConflicts(db, number, repo),
	}
	var reviews []ReviewJSON
	if decodeCached(number, repo, "reviews", &reviews, func() (string, error) { return db.GetPRReviews(number, repo) }) {
		decisions := reviewDecisions(reviews)
		for _, review := range reviews {
			// Keyed by login in lower case; named once, as it is written.
			if login := strings.ToLower(review.User); decisions[login] == "CHANGES_REQUESTED" {
				state.ChangesRequested = append(state.ChangesRequested, review.User)
				delete(decisions, login)
			}
		}
	}
	var threads []git_tools.ReviewThread
	if decodeCached(number, repo, "review threads", &threads, func() (string, error) { return db.GetPRReviewThreads(number, repo) }) {
		for _, thread := range threads {
			if !thread.IsResolved {
				state.OpenThreads++
			}
		}
	}
	return state
}

// storedVerdict reads the verdict out of a stored auto-approve result, held to
// what the PR's state allows now. It is how every reader gets it: the state
// changes under the same commit, and no model has to be asked again when CI
// turns green.
func storedVerdict(owner, repo string, number int, stored string) (ai.AutoApproveReport, bool) {
	report, ok := ai.StoredAutoApprove(stored)
	if !ok {
		return report, false
	}
	return report.HeldTo(approvalState(owner, repo, number)), true
}
