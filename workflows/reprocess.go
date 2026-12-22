package workflows

// Reprocessing one PR, outside the background cycle.
//
// Submitting a review changes the answers the section filters give for that PR
// — the review request GitHub was tracking is gone, my latest review is no
// longer DISMISSED, the ball is now in the author's court — but nothing in the
// dashboard reflects that until the next workflow cycle, up to ten minutes
// later. ReprocessPR closes that gap for a single PR: it fetches the PR and
// what the filters read about it afresh, then checks it against every
// workflow, as a webhook delivery's re-evaluation does (syncSections), and
// writes the answer through the same DB path a cycle uses.
//
// Every workflow is consulted, not just the ones that currently hold the PR: a
// filter can just as easily start matching after a review (a "waiting on
// author" section) as stop matching (a "needs review" section), and a section
// the PR has never been in has no way to notice it otherwise. That includes
// the search workflows ("Review Requested", "Waiting on me"), which list no
// repositories: whether a PR belongs in one is a question about the PR.
//
// What this deliberately does NOT do is re-run the workflows. A workflow's Run
// treats its PR list as the complete contents of its section and emits a Delete
// for every item not in that list, so handing it a one-PR slice would empty the
// section. Membership for the single PR is decided by sectionMember instead,
// and only that PR's rows are touched.

import (
	"crs/config"
	"crs/database"
	"crs/git_tools"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/google/go-github/v74/github"
)

// reprocessSource names a reprocess in the logs and the workflow action log.
const reprocessSource = "review submitted"

// ReprocessPR re-evaluates a single PR against every configured workflow and
// syncs the PR's membership in their sections. Call it after an action that
// changes how the filters see a PR — submitting a review, most notably.
//
// It fetches the PR and its auxiliary data fresh: the whole point is to judge
// the PR by its post-action state, and the caches — the webhook caches among
// them, which a delivery for the action may not have reached yet — still hold
// the pre-action one.
//
// Once the sections are written, a client is told (ChangeSections), so a
// review list on screen — or one the reviewer goes back to before this
// finishes — fetches its rows again.
func ReprocessPR(owner, repo string, number int) error {
	cfg := config.C()
	workflows := activeWorkflowsSnapshot()
	if workflows == nil {
		// Not the process running the sync, or its first cycle hasn't
		// started yet.
		workflows = MatchWorkflows(cfg.RawWorkflows, &cfg.Repos, cfg.JiraDomain)
	}
	if len(workflows) == 0 {
		slog.Debug("No workflows to reprocess the PR against", "owner", owner, "repo", repo, "pr", number)
		return nil
	}

	key := PRKey{Owner: owner, Repo: repo, Number: number}
	f := key.Forge()
	prs, err := f.GetPRs(owner, repo, []int{number})
	if err != nil {
		return fmt.Errorf("fetching PR %s/%s#%d for reprocess: %w", owner, repo, number, err)
	}
	if len(prs) == 0 || prs[0] == nil {
		return fmt.Errorf("PR %s/%s#%d not found", owner, repo, number)
	}
	pr := prs[0]
	rememberPR(key, pr)

	// With the PRs put into a section by name, which may be since the
	// snapshot was taken.
	workflows = append(slices.Clone(workflows), sectionPRsWorkflows(cfg)...)

	names := make([]string, 0, len(workflows))
	for _, wf := range workflows {
		names = append(names, wf.GetName())
	}
	// Fetched rather than read from the caches even where webhooks keep
	// them: a delivery for the review may not have landed. Writing the
	// caches as it goes, the PR the user is still looking at reads back its
	// new review state.
	data := fetchAuxDataForPR(f, &apiCallCounter{}, strings.Join(names, ","), key,
		reprocessAuxRequirements(workflows, owner, repo), pr)
	fillCachedCIStatus(cfg.DB, key, data)

	result := applyReprocessedPR(cfg.DB, workflows, key, pr, data, reprocessSource)
	slog.Info("Reprocessed a PR through the workflows", "owner", owner, "repo", repo, "pr", number,
		"sections_joined", result.added, "sections_left", result.dropped)
	return nil
}

// applyReprocessedPR judges pr, with data its freshly fetched aux data, against
// each workflow and writes the difference to its section rows (syncSections),
// telling a client when any changed. source says what prompted it, for the
// logs.
//
// It waits for a cycle in progress to finish writing its sections
// (membershipMu): a cycle that listed the PR before the review would otherwise
// put back what this takes out. For the same reason the interaction state
// GetInteractionState memoized for the PR is dropped only once it has the
// lock, after any cycle that could have memoized it from before the review:
// the waiting-on filters fetch it again, review included.
func applyReprocessedPR(db *database.DB, workflows []Workflow, key PRKey, pr *github.PullRequest, data *PRAuxData, source string) sectionSync {
	if db == nil || pr == nil {
		return sectionSync{}
	}
	membershipMu.Lock()
	defer membershipMu.Unlock()

	git_tools.ForgetInteractionState(pr)

	// A private store, as a webhook re-evaluation uses: no cycle is running
	// to share one with. Under the key the filters look the PR up by, as
	// GitHub spells its repository, and the one the client named it by.
	store := NewAuxDataStore()
	if data != nil {
		store.Set(key, data)
		if prKey, ok := prKey(pr); ok && prKey != key {
			store.Set(prKey, data)
		}
	}
	SetCurrentAuxDataStore(store)
	defer SetCurrentAuxDataStore(nil)

	result := syncSections(db, workflows, key, pr, source)
	if result.changed {
		notifyPRChanged(PRChange{
			Key:     key,
			Event:   ChangeSections,
			Changes: []string{ChangeSections},
			HeadSHA: pr.GetHead().GetSHA(),
		})
	}
	return result
}

// reprocessAuxRequirements is the union of what the workflows that could hold
// a PR of owner/repo need — their filters' data and their rows' — plus
// comments, reviews and team standing unconditionally. Reviews are the data
// the reprocess exists to act on — the identity filters read them out of the
// aux store and the section display summarizes them — team standing is
// derived from them, so the review that triggered this reprocess is reflected
// in the row's team chips, and comments come along because Details() would
// otherwise fetch them one PR at a time anyway.
//
// A workflow listing other repositories contributes nothing; a search
// workflow can find a PR in any, so it always does.
func reprocessAuxRequirements(wfs []Workflow, owner, repo string) AuxDataRequirement {
	req := AuxDataRequirement{Comments: true, Reviews: true, Teams: true}
	for _, wf := range wfs {
		switch w := wf.(type) {
		case SyncReviewRequestsWorkflow:
			lists := false
			for _, prReq := range w.GetPRRequirements() {
				if !strings.EqualFold(prReq.Owner, owner) || !strings.EqualFold(prReq.Repo, repo) {
					continue
				}
				lists = true
				req = mergeAuxRequirements(req, prReq.AuxData)
			}
			if !lists {
				continue
			}
			// Fetched for survivors only during a cycle; here there is
			// exactly one candidate, so the distinction costs nothing.
			req = mergeAuxRequirements(req, w.PostFilterAux)
			req.Diff = req.Diff || w.IncludeDiff
		case SearchWorkflow:
			req = mergeAuxRequirements(req, w.AuxDataReq)
			req = mergeAuxRequirements(req, w.PostFilterAux)
			req.Diff = req.Diff || w.IncludeDiff
		case ProjectListWorkflow:
			req.Diff = req.Diff || w.IncludeDiff
		case SectionPRsWorkflow:
			req.Diff = req.Diff || w.IncludeDiff
		}
	}
	return req
}

func mergeAuxRequirements(a, b AuxDataRequirement) AuxDataRequirement {
	return AuxDataRequirement{
		Comments: a.Comments || b.Comments,
		CIStatus: a.CIStatus || b.CIStatus,
		Diff:     a.Diff || b.Diff,
		Reviews:  a.Reviews || b.Reviews,
		Commits:  a.Commits || b.Commits,
		Teams:    a.Teams || b.Teams,
		// Reactions ride along with the comments they annotate; fetchAuxDataForPR
		// turns them on for any request that asks for comments.
		Reactions: a.Reactions || b.Reactions,
	}
}

// reprocessRuns is the PRs a background reprocess is running for, keyed
// "owner/repo#number", each with whether another was asked for meanwhile.
var reprocessRuns struct {
	sync.Mutex
	again map[string]bool
}

// reprocessRun is a seam for tests; production always points it at ReprocessPR.
var reprocessRun = ReprocessPR

// ReprocessPRAsync runs ReprocessPR in the background and returns immediately.
//
// The work is a GitHub fan-out — the PR itself plus its comments, reviews,
// commits, CI status and review threads — and nothing the caller returns to the
// client reads its result: an RPC that reprocesses serves its own response from
// its own fresh fetch, and the review list hears when the sections change
// (Server.PRUpdated) and re-reads them. Running it inline only makes the caller
// wait out a second round trip to GitHub — and any workflow cycle in progress —
// before answering.
//
// One reprocess runs per PR at a time. Asked again while one runs — a second
// review submitted while the first waited out a cycle — it runs once more when
// that one finishes, since what the first fetched may predate the second
// review; any number of asks meanwhile make one more run.
//
// Errors are logged rather than returned — the caller has already finished by
// the time they happen, and the next workflow cycle re-syncs the PR anyway.
func ReprocessPRAsync(owner, repo string, number int) {
	key := fmt.Sprintf("%s/%s#%d", owner, repo, number)
	reprocessRuns.Lock()
	if reprocessRuns.again == nil {
		reprocessRuns.again = map[string]bool{}
	}
	if _, running := reprocessRuns.again[key]; running {
		reprocessRuns.again[key] = true
		reprocessRuns.Unlock()
		slog.Debug("Reprocess already running for this PR; it will run again once it finishes",
			"owner", owner, "repo", repo, "pr", number)
		return
	}
	reprocessRuns.again[key] = false
	reprocessRuns.Unlock()

	go func() {
		for {
			reprocessSafely(owner, repo, number)
			reprocessRuns.Lock()
			if !reprocessRuns.again[key] {
				delete(reprocessRuns.again, key)
				reprocessRuns.Unlock()
				return
			}
			reprocessRuns.again[key] = false
			reprocessRuns.Unlock()
		}
	}()
}

// reprocessSafely runs one reprocess, logging its error or panic.
func reprocessSafely(owner, repo string, number int) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("Panic reprocessing a PR through the workflows", "owner", owner, "repo", repo, "pr", number, "panic", p)
		}
	}()
	if err := reprocessRun(owner, repo, number); err != nil {
		slog.Error("Error reprocessing PR through workflows",
			"owner", owner, "repo", repo, "pr", number, "error", err)
	}
}
