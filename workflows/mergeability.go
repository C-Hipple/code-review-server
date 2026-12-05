package workflows

import (
	"crs/database"
	"crs/forge"
	"crs/git_tools"
	"errors"
	"log/slog"
	"time"

	"github.com/google/go-github/v74/github"
)

// Every open PR on the review list shows whether it still merges cleanly. That
// changes whenever the PR's base branch moves, with nothing on the PR itself
// changing, so it is checked afresh for the PRs each cycle writes into a
// section rather than only when a PR is pushed to.

// lookupMergeability asks about a batch of PRs. A seam for tests.
var lookupMergeability = mergeabilityOnForges

// mergeabilityOnForges asks each forge the refs are on about its own, in one
// batch per forge, and hands back every answer it got with the errors joined.
func mergeabilityOnForges(refs []git_tools.PRRef) (map[git_tools.PRRef]git_tools.Mergeability, error) {
	groups := map[string][]git_tools.PRRef{}
	var order []string
	for _, ref := range refs {
		id := forge.IDForRepo(ref.Owner, ref.Repo)
		if _, seen := groups[id]; !seen {
			order = append(order, id)
		}
		groups[id] = append(groups[id], ref)
	}
	answers := map[git_tools.PRRef]git_tools.Mergeability{}
	var errs []error
	for _, id := range order {
		group := groups[id]
		got, err := forge.ForRepo(group[0].Owner, group[0].Repo).Mergeability(group)
		for ref, answer := range got {
			answers[ref] = answer
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return answers, errors.Join(errs...)
}

// mergeabilityRetryDelay is how long GitHub gets to finish the answers it
// reported unknown before they are asked about once more. Asking is what sets
// GitHub computing, so without the second ask a new or just-pushed PR would
// wait a whole cycle for its answer.
var mergeabilityRetryDelay = 3 * time.Second

// recordMergeability records whether each open PR in prs merges cleanly into
// its base. A PR fetched from the single-PR endpoint already carries the
// answer; the rest — every PR from the list endpoint, and any GitHub was still
// computing — are looked up together. Unknown answers are recorded too:
// RecordPRMergeability keeps the last real answer while the head is unchanged
// and drops it once the head moves.
func recordMergeability(db *database.DB, prs []*github.PullRequest) {
	if db == nil {
		return
	}
	// Taken before GitHub is asked, so a push that lands while it answers
	// counts as newer than the answer.
	askedAt := time.Now()
	answers := map[git_tools.PRRef]git_tools.Mergeability{}
	var ask []git_tools.PRRef
	current := 0
	for _, pr := range prs {
		ref, ok := openPRRef(pr)
		if !ok {
			continue
		}
		// In a webhook cycle the answer on record stands until the PR's head
		// or base branch moves (see mergeabilityCurrent).
		if webhookHandles(PRKey{Owner: ref.Owner, Repo: ref.Repo, Number: ref.Number}) && mergeabilityCurrent(db, ref, pr) {
			current++
			continue
		}
		if state := git_tools.RESTMergeability(pr); state != git_tools.MergeabilityUnknown {
			answers[ref] = git_tools.Mergeability{State: state, HeadSHA: pr.GetHead().GetSHA()}
			continue
		}
		ask = append(ask, ref)
	}
	if len(ask) > 0 {
		for ref, answer := range lookupMergeabilityWithRetry(ask) {
			answers[ref] = answer
		}
	}

	conflicting := 0
	for ref, answer := range answers {
		if answer.State == git_tools.MergeabilityConflicting {
			conflicting++
		}
		if err := db.RecordPRMergeability(ref.Owner, ref.Repo, ref.Number, answer.HeadSHA, answer.State); err != nil {
			slog.Error("Failed to cache PR mergeability", "pr", ref.Number, "repo", ref.Repo, "error", err)
			continue
		}
		if answer.State != git_tools.MergeabilityUnknown {
			markMergeabilityChecked(ref, askedAt)
		}
	}
	slog.Debug("Recorded PR mergeability", "prs", len(answers), "looked_up", len(ask), "conflicting", conflicting, "still_current", current)
}

// lookupMergeabilityWithRetry looks refs up, then asks once more, after
// mergeabilityRetryDelay, about any GitHub answered unknown. A PR missing from
// the result keeps whatever was recorded for it before.
func lookupMergeabilityWithRetry(refs []git_tools.PRRef) map[git_tools.PRRef]git_tools.Mergeability {
	answers, err := lookupMergeability(refs)
	if err != nil {
		// What it did answer is still good.
		slog.Warn("Failed to look up PR mergeability; the rest keep their last answer",
			"prs", len(refs), "answered", len(answers), "error", err)
		return answers
	}

	var pending []git_tools.PRRef
	for _, ref := range refs {
		if answers[ref].State == git_tools.MergeabilityUnknown {
			pending = append(pending, ref)
		}
	}
	if len(pending) == 0 {
		return answers
	}
	time.Sleep(mergeabilityRetryDelay)
	retried, err := lookupMergeability(pending)
	if err != nil {
		slog.Warn("Failed to look up PR mergeability again", "prs", len(pending), "error", err)
	}
	for ref, answer := range retried {
		answers[ref] = answer
	}
	return answers
}

// openPRRef identifies an open PR by its base repository — its owner and the
// short repo name every PR cache is keyed by. Closed and merged PRs have no conflicts
// worth showing.
func openPRRef(pr *github.PullRequest) (git_tools.PRRef, bool) {
	if pr == nil || pr.GetState() != "open" || pr.GetNumber() == 0 {
		return git_tools.PRRef{}, false
	}
	repo := pr.GetBase().GetRepo()
	owner, name := repo.GetOwner().GetLogin(), repo.GetName()
	if owner == "" || name == "" {
		return git_tools.PRRef{}, false
	}
	return git_tools.PRRef{Owner: owner, Repo: name, Number: pr.GetNumber()}, true
}
