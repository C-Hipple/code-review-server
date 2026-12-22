package workflows

import (
	"context"
	"crs/config"
	"crs/database"
	"crs/forge"
	"crs/git_tools"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/go-github/v74/github"
)

// prUpdatedHook is called once per PR that a cycle newly added or re-fetched
// after a push, after that PR's aux data has been written to the DB caches.
// The server registers server.WarmPRAnalysis here so plugins and the automatic
// AI features are computed off the back of the workflow rather than when a
// reviewer opens the PR. It is a registered callback rather than a direct call
// because server imports this package, so the dependency cannot run both ways.
//
// Nil when nothing is registered — a workflow-only process (`--oneoff` without
// `--server`) exits as soon as the cycle finishes and would kill any hook work
// in flight, leaving plugin results stuck at "pending" for that head SHA.
var prUpdatedHook atomic.Pointer[func(owner, repo string, number int)]

// SetPRUpdatedHook registers the callback invoked for each PR a cycle added or
// updated. Call it during startup, before the manager runs. A nil fn clears
// any registered hook.
func SetPRUpdatedHook(fn func(owner, repo string, number int)) {
	if fn == nil {
		prUpdatedHook.Store(nil)
		return
	}
	prUpdatedHook.Store(&fn)
}

// cycleEndHook is called once each cycle has written and pruned its sections,
// outside membershipMu. The server registers server.RankSections, which ranks
// the sections a workflow's RankPrompt asks for. It runs on the manager's
// goroutine and the next cycle waits for it, so it bounds its own time. Nil
// when nothing is registered.
var cycleEndHook atomic.Pointer[func()]

// SetCycleEndHook registers the callback invoked once each cycle ends. Call it
// during startup, before the manager runs. A nil fn clears any registered
// hook.
func SetCycleEndHook(fn func()) {
	if fn == nil {
		cycleEndHook.Store(nil)
		return
	}
	cycleEndHook.Store(&fn)
}

// notifyCycleEnded runs the cycle-end hook, if one is registered.
func notifyCycleEnded() {
	if hook := cycleEndHook.Load(); hook != nil {
		(*hook)()
	}
}

// sectionPluginsHook is called for each PR an item change writes into a
// section that always runs some plugins (a workflow's AlwaysRunPlugins). The
// server registers server.RunSectionPlugins, which runs those that haven't had
// an explicit run at the PR's head yet. prUpdatedHook can't cover it:
// it fires before the cycle writes its sections, so a PR the cycle is adding
// isn't in one yet. Nil when nothing is registered, for the same reason as
// prUpdatedHook.
var sectionPluginsHook atomic.Pointer[func(owner, repo string, number int)]

// SetSectionPluginsHook registers the callback invoked for each PR written
// into a section that always runs some plugins. Call it during startup,
// before the manager runs. A nil fn clears any registered hook.
func SetSectionPluginsHook(fn func(owner, repo string, number int)) {
	if fn == nil {
		sectionPluginsHook.Store(nil)
		return
	}
	sectionPluginsHook.Store(&fn)
}

// runSectionPlugins fires the section-plugins hook for an item just written,
// when its section always runs some plugins or turns auto-approve on (whose
// decision follows its checks). Every cycle rewrites the items of open PRs,
// so a PR that joined such a section, or whose section gained one, gets its
// run within a cycle. The hook gets its own goroutine: applyChange runs on
// the cycle's change listener and on the webhook worker, and neither may wait
// on a plugin.
func runSectionPlugins(change *FileChanges) {
	hook := sectionPluginsHook.Load()
	if hook == nil {
		return
	}
	cfg := config.C()
	if _, autoApprove := cfg.SectionAutoApprove()[change.SectionName]; !autoApprove && len(cfg.SectionPlugins()[change.SectionName]) == 0 {
		return
	}
	owner, repo, number, ok := parsePRIdentifier(change.Identifier)
	if !ok {
		return
	}
	go (*hook)(owner, repo, number)
}

// apiCallCounter tracks GitHub API calls by type for a single RunOnce cycle.
type apiCallCounter struct {
	PRList         atomic.Int64
	PRSpecific     atomic.Int64
	Comments       atomic.Int64
	IssueComments  atomic.Int64
	CIStatus       atomic.Int64
	Diff           atomic.Int64
	Reviews        atomic.Int64
	CombinedStatus atomic.Int64
	CheckRuns      atomic.Int64
	Commits        atomic.Int64
	ReviewThreads  atomic.Int64
	TeamReviews    atomic.Int64
	Reactions      atomic.Int64
}

func (c *apiCallCounter) total() int64 {
	return c.PRList.Load() + c.PRSpecific.Load() + c.Comments.Load() +
		c.IssueComments.Load() + c.CIStatus.Load() + c.Diff.Load() +
		c.Reviews.Load() + c.CombinedStatus.Load() + c.CheckRuns.Load() +
		c.Commits.Load() + c.ReviewThreads.Load() + c.TeamReviews.Load() +
		c.Reactions.Load()
}

func (c *apiCallCounter) log(mode string) {
	slog.Info("GitHub API calls this cycle",
		"mode", mode,
		"pr_list", c.PRList.Load(),
		"pr_specific", c.PRSpecific.Load(),
		"comments", c.Comments.Load(),
		"issue_comments", c.IssueComments.Load(),
		"ci_status", c.CIStatus.Load(),
		"diff", c.Diff.Load(),
		"reviews", c.Reviews.Load(),
		"combined_status", c.CombinedStatus.Load(),
		"check_runs", c.CheckRuns.Load(),
		"commits", c.Commits.Load(),
		"review_threads", c.ReviewThreads.Load(),
		"team_reviews", c.TeamReviews.Load(),
		"reactions", c.Reactions.Load(),
		"total", c.total(),
	)
}

// waitTimeout waits for the WaitGroup for the specified duration.
// It returns true if the wait timed out, false otherwise.
func waitTimeout(wg *sync.WaitGroup, timeout time.Duration) bool {
	c := make(chan struct{})
	go func() {
		defer close(c)
		wg.Wait()
	}()
	select {
	case <-c:
		return false
	case <-time.After(timeout):
		return true
	}
}

type ManagerService struct {
	Workflows     []Workflow
	workflow_chan chan FileChanges
	sleepTime     time.Duration
	oneoff        bool
}

func deduplicateChanges(changes []SerializedFileChange) []SerializedFileChange {
	// Dedup is per (identifier, workflow): a single workflow may emit at most
	// one canonical change per item per cycle, but different workflows that
	// touch the same item must each contribute (e.g. one Update from workflow
	// A and one Delete from workflow B both need to land so ownership is
	// tracked correctly). Two workflows adding the same PR both land too;
	// notifyOncePerRow keeps that to one notification.
	changesByIdentifier := make(map[string][]SerializedFileChange)
	for _, change := range changes {
		identifier := change.FileChange.Identifier + "\x00" + change.FileChange.WorkflowName
		changesByIdentifier[identifier] = append(changesByIdentifier[identifier], change)
	}

	finalChanges := []SerializedFileChange{}
	slog.Debug("Deduplicating changes", "count", len(changesByIdentifier))

	for identifier, itemChanges := range changesByIdentifier {
		var updateChange *SerializedFileChange
		var addChange *SerializedFileChange
		var deleteChange *SerializedFileChange

		for i, change := range itemChanges {
			switch change.FileChange.ChangeType {
			case "Addition":
				addChange = &itemChanges[i]
			case "Update":
				updateChange = &itemChanges[i]
			case "Delete":
				deleteChange = &itemChanges[i]
			}
		}

		if updateChange != nil {
			slog.Debug("Found update, discarding other changes", "identifier", identifier)
			finalChanges = append(finalChanges, *updateChange)
		} else if addChange != nil {
			slog.Debug("Found add, discarding delete", "identifier", identifier)
			finalChanges = append(finalChanges, *addChange)
		} else if deleteChange != nil {
			slog.Debug("Found delete", "identifier", identifier)
			finalChanges = append(finalChanges, *deleteChange)
		}
	}
	return finalChanges
}

func ListenChanges(channel chan FileChanges, wg *sync.WaitGroup) {
	changesMap := make(map[string][]SerializedFileChange)
	for fileChange := range channel {
		if fileChange.ChangeType == "No Change" {
			wg.Done()
			continue
		}
		fileChange.Report()
		key := fileChange.SectionName

		var lines []string
		if fileChange.ChangeType != "Delete" {
			lines = fileChange.GetLines(2)
		}

		changesMap[key] = append(changesMap[key], SerializedFileChange{
			FileChange: &fileChange,
			Lines:      lines,
		})
	}

	var serialziedChannel = make(chan SerializedFileChange)
	go ApplyChanges(serialziedChannel, wg)

	for _, changes := range changesMap {
		deduplicatedChanges := deduplicateChanges(changes)
		numDeduplicated := len(changes) - len(deduplicatedChanges)
		if numDeduplicated > 0 {
			slog.Debug("Deduplicated changes, adjusting WaitGroup", "count", numDeduplicated)
			for i := 0; i < numDeduplicated; i++ {
				wg.Done()
			}
		}
		fileChanges := make([]*FileChanges, len(deduplicatedChanges))
		for i, change := range deduplicatedChanges {
			fileChanges[i] = change.FileChange
		}
		notifyOncePerRow(fileChanges)
		for _, change := range deduplicatedChanges {
			serialziedChannel <- change
		}
	}
	close(serialziedChannel)
}

func ApplyChanges(channel chan SerializedFileChange, wg *sync.WaitGroup) {
	changeCount := 0
	for deserializedChange := range channel {
		applyChange(deserializedChange, "")
		changeCount++
		wg.Done()
	}
	slog.Info(fmt.Sprintf("Completed processing all DCR changes (%d total)", changeCount))
}

// applyChange writes one item change to the DB. detail, when set, is recorded
// with it in the action log.
func applyChange(deserializedChange SerializedFileChange, detail string) {
	db := config.C().DB

	if config.C().AutoWorktree {
		handleWorktreeChange(db, deserializedChange)
	}

	switch deserializedChange.FileChange.ChangeType {
	case "Addition", "Update":
		_, err := db.UpsertItemWithWorkflow(
			deserializedChange.FileChange.SectionID,
			deserializedChange.FileChange.Identifier,
			deserializedChange.FileChange.Status,
			deserializedChange.FileChange.Title,
			deserializedChange.FileChange.Details,
			deserializedChange.FileChange.Tags,
			deserializedChange.FileChange.TTL,
			deserializedChange.FileChange.WorkflowName,
		)
		if err != nil {
			slog.Error("Error upserting item", "error", err, "identifier", deserializedChange.FileChange.Identifier)
		} else {
			logItemAction(deserializedChange.FileChange,
				[]string{"status", "title", "details", "tags", "workflows"}, detail)
			runSectionPlugins(deserializedChange.FileChange)
		}
		if deserializedChange.FileChange.ChangeType == "Addition" && deserializedChange.FileChange.NotifyOnAdd {
			notifyPRAdded(deserializedChange.FileChange.SectionName, deserializedChange.FileChange.Title)
		}
	case "Delete":
		// "Delete" now means "this workflow no longer claims this item".
		// The row stays in place; PruneOrphanedItems removes anything
		// left with no remaining owners after the cycle completes.
		err := db.RemoveWorkflowFromItem(
			deserializedChange.FileChange.SectionID,
			deserializedChange.FileChange.Identifier,
			deserializedChange.FileChange.WorkflowName,
		)
		if err != nil {
			slog.Error("Error releasing workflow ownership", "error", err, "identifier", deserializedChange.FileChange.Identifier, "workflow", deserializedChange.FileChange.WorkflowName)
		} else {
			if detail == "" {
				detail = "workflow released ownership; item pruned if no owners remain"
			}
			logItemAction(deserializedChange.FileChange, []string{"workflows"}, detail)
		}
	}
}

// logItemAction records an item write (Addition / Update / Delete) in
// WorkflowActionLog. Identifiers that aren't PR items are skipped rather than
// logged with empty coordinates.
func logItemAction(change *FileChanges, fields []string, detail string) {
	owner, repo, number, ok := parsePRIdentifier(change.Identifier)
	if !ok {
		return
	}
	logWorkflowAction(database.WorkflowAction{
		WorkflowName:  change.WorkflowName,
		Action:        change.ChangeType,
		Owner:         owner,
		Repo:          repo,
		PRNumber:      number,
		SHA:           change.HeadSHA,
		FieldsWritten: fields,
		SectionName:   change.SectionName,
		Detail:        detail,
	})
}

// parsePRIdentifier splits a workflow item identifier ("owner/repo-123") into
// its parts. The number is taken from the last "-" so owner and repo names that
// contain dashes ("C-hipple/code-review-server-207") parse correctly. The repo
// it returns is the short name, matching the cache-key convention used by the
// PR cache tables.
func parsePRIdentifier(identifier string) (string, string, int, bool) {
	dash := strings.LastIndex(identifier, "-")
	if dash < 0 {
		return "", "", 0, false
	}
	number, err := strconv.Atoi(identifier[dash+1:])
	if err != nil || number <= 0 {
		return "", "", 0, false
	}
	owner, repo, found := strings.Cut(identifier[:dash], "/")
	if !found || owner == "" || repo == "" {
		return "", "", 0, false
	}
	return owner, repo, number, true
}

func handleWorktreeChange(db *database.DB, change SerializedFileChange) {
	// Identifier is owner/repo-PRNumber for PRs. Owners and repos contain
	// dashes (C-Hipple/code-review-server-207), so split on the last one.
	ownerName, repoName, prNumber, ok := parsePRIdentifier(change.FileChange.Identifier)
	if !ok {
		return
	}

	// We need head SHA and branch name. These are NOT in FileChanges.
	// We might need to fetch them from DB if they were cached — under the
	// short repo name, like every cache table.
	_, sha, _ := db.GetPullRequest(prNumber, repoName)
	if sha == "" {
		// If we don't have it in DB, we can't easily manage worktree here without a refactor
		// to include more info in FileChanges or performing a GitHub API call.
		// For now, let's assume we can't do it if not in DB.
		return
	}

	// We also don't have HeadRef here, so take it from the metadata cache.
	branchName := cachedHeadRef(db, ownerName, repoName, prNumber)
	if branchName == "" {
		return
	}

	repoLocation := expandedRepoLocation()
	repoDir := filepath.Join(repoLocation, repoName)
	worktreeRoot := filepath.Join(repoLocation, fmt.Sprintf("%s_worktrees", repoName))
	// Branch names may contain slashes (feature/foo); keep the worktree a
	// single directory under the root.
	worktreeDir := fmt.Sprintf("%d_%s", prNumber, strings.ReplaceAll(branchName, "/", "-"))
	worktreePath := filepath.Join(worktreeRoot, worktreeDir)

	// Check if repo exists
	if _, err := os.Stat(repoDir); os.IsNotExist(err) {
		// Log debug if we can't find the repo, but don't error out loudly as it might be expected
		slog.Debug("Skipping worktree management, repo not found locally", "path", repoDir)
		return
	}

	if change.FileChange.ChangeType == "Addition" || change.FileChange.ChangeType == "Update" {
		// Create worktree
		slog.Debug("Ensuring worktree exists", "pr", prNumber, "path", worktreePath)

		// Ensure worktree root exists
		if err := os.MkdirAll(worktreeRoot, 0755); err != nil {
			slog.Error("Failed to create worktree root directory", "path", worktreeRoot, "error", err)
			return
		}

		// Check if it's already in DB and still on disk
		existingPath, err := db.GetWorktree(prNumber, repoName, ownerName)
		if err == nil && existingPath != "" {
			if _, statErr := os.Stat(existingPath); statErr == nil {
				// Already tracked: keep it in sync with the PR head so the
				// LSPs aren't looking at stale code after a push.
				refreshWorktree(repoDir, branchName, existingPath, sha, prNumber, prHeadRef(ownerName, repoName, prNumber))
				return
			}
			// The directory was deleted out from under us; drop the record
			// and recreate below.
			slog.Info("Recorded worktree is gone from disk, recreating", "pr", prNumber, "path", existingPath)
			if err := db.RemoveWorktreeRecord(prNumber, repoName, ownerName); err != nil {
				slog.Error("Failed to remove stale worktree record", "error", err)
				return
			}
		}

		if err := git_tools.CreateWorktree(repoDir, branchName, worktreePath, prNumber, prHeadRef(ownerName, repoName, prNumber)); err != nil {
			// If it fails, we log it but don't stop the workflow
			slog.Error("Failed to create worktree", "pr", prNumber, "repo", repoName, "path", worktreePath, "error", err)
		} else {
			if err := db.AddWorktree(prNumber, repoName, ownerName, worktreePath, branchName); err != nil {
				slog.Error("Failed to record worktree in DB", "error", err)
			}
		}

	} else if change.FileChange.ChangeType == "Delete" {
		// A Delete only means this workflow stopped claiming the PR; while
		// another still lists it the review can be opened, so keep its
		// worktree.
		if prClaimedElsewhere(db, change.FileChange) {
			return
		}
		// Remove worktree
		path, err := db.GetWorktree(prNumber, repoName, ownerName)
		if err != nil {
			slog.Error("Error checking for worktree", "error", err)
			return
		}
		if path != "" {
			slog.Info("Removing worktree", "pr", prNumber, "path", path)
			if err := git_tools.RemoveWorktree(repoDir, path); err != nil {
				slog.Error("Failed to remove worktree", "error", err)
			}
			if err := db.RemoveWorktreeRecord(prNumber, repoName, ownerName); err != nil {
				slog.Error("Failed to remove worktree record from DB", "error", err)
			}
		}
	}
}

// cachedHeadRef is the PR's branch name from the metadata cache, or "".
func cachedHeadRef(db *database.DB, owner, repo string, number int) string {
	metadataJSON, _ := db.GetPRMetadataCache(owner, repo, number)
	if metadataJSON == "" {
		return ""
	}
	var metadata struct {
		HeadRef string `json:"head_ref"`
	}
	json.Unmarshal([]byte(metadataJSON), &metadata)
	return metadata.HeadRef
}

// expandedRepoLocation is config.RepoLocation with a leading ~ expanded.
func expandedRepoLocation() string {
	repoLocation := config.C().RepoLocation
	if strings.HasPrefix(repoLocation, "~") {
		home, err := os.UserHomeDir()
		if err == nil {
			repoLocation = strings.Replace(repoLocation, "~", home, 1)
		}
	}
	return repoLocation
}

// prHeadRef is the ref the PR's forge keeps its head at, which a worktree
// fetches from once the PR's branch is gone from origin.
func prHeadRef(owner, repo string, number int) string {
	return forge.ForRepo(owner, repo).PRHeadRef(number)
}

// refreshWorktree moves a review worktree to headSHA, the PR head the cached
// diff was built from. A worktree already there is left alone without a
// fetch, so a cycle costs a rev-parse per PR rather than a network round trip.
func refreshWorktree(repoDir, branch, path, headSHA string, number int, headRef string) {
	if head, err := git_tools.HeadSHA(path); err == nil && head == headSHA {
		return
	}
	if err := git_tools.UpdateWorktree(repoDir, branch, path, number, headRef); err != nil {
		slog.Warn("Failed to update worktree", "path", path, "error", err)
	}
}

// SyncPRWorktree moves the PR's review worktree to the head SHA cached for it.
// SyncPR calls it after refetching the PR, so the diff it serves and the
// checkout diff-lsp reads agree without waiting for the next workflow cycle.
func SyncPRWorktree(db *database.DB, owner, repo string, number int) {
	if !config.C().AutoWorktree {
		return
	}
	path, err := db.GetWorktree(number, repo, owner)
	if err != nil || path == "" {
		return
	}
	if _, err := os.Stat(path); err != nil {
		return
	}
	_, sha, _ := db.GetPullRequest(number, repo)
	branch := cachedHeadRef(db, owner, repo, number)
	if sha == "" || branch == "" {
		return
	}
	refreshWorktree(filepath.Join(expandedRepoLocation(), repo), branch, path, sha, number, prHeadRef(owner, repo, number))
}

// prClaimedElsewhere reports whether the PR a Delete releases is still listed
// by another workflow or in another section. On a lookup error it says yes,
// so a worktree is never removed on a guess.
func prClaimedElsewhere(db *database.DB, change *FileChanges) bool {
	items, err := db.GetAllItems()
	if err != nil {
		slog.Error("Error listing items for worktree cleanup", "error", err)
		return true
	}
	for _, item := range items {
		if item.Identifier != change.Identifier {
			continue
		}
		for _, workflow := range item.GetWorkflows() {
			if item.SectionID != change.SectionID || workflow != change.WorkflowName {
				return true
			}
		}
	}
	return false
}

func NewManagerService(workflows []Workflow, oneoff bool, sleepTime time.Duration) ManagerService {
	return ManagerService{
		Workflows:     workflows,
		workflow_chan: make(chan FileChanges),
		sleepTime:     sleepTime,
		oneoff:        oneoff,
	}
}

// SectionRunResult summarizes an on-demand run of one section's workflows.
type SectionRunResult struct {
	Section      string
	WorkflowsRun int
	Added        int
	Updated      int
	Deleted      int
	Skipped      int
}

func runWorkflow(workflow Workflow, prs []*github.PullRequest, workflow_chan chan FileChanges, file_change_wg *sync.WaitGroup) (RunResult, error) {
	// Helper which times the workflow run command.
	slog.Info("Starting Workflow", "workflow", workflow.GetName())
	start := time.Now()
	result, err := workflow.Run(prs, workflow_chan, file_change_wg)
	duration := time.Since(start)
	if err != nil {
		slog.Error("Errored in Workflow", "workflow", workflow.GetName(), "after", duration, "error", err)
	}
	slog.Info("Finishing Workflow", "workflow", workflow.GetName(), "took", duration, "result", result.Report())
	return result, err
}

// repoSource is one repository on one forge: what the collection phase lists
// PRs from. The same owner/repo on two forges is two sources.
type repoSource struct {
	// Forge is the forge's ID, resolved: never "".
	Forge string
	// Repo is "owner/repo".
	Repo string
}

// source is the repository req asks for PRs from.
func (req PRRequirement) source() repoSource {
	return repoSource{Forge: config.C().ForgeID(req.Forge), Repo: fmt.Sprintf("%s/%s", req.Owner, req.Repo)}
}

// hasUnfetchedRequirements returns true if any PR data required by the workflow was
// not successfully fetched. A nil slice in repoStatePRs or a nil PR pointer in
// specificPRs indicates that the fetch either failed (e.g. 429 rate limit) or was
// never attempted. In either case the workflow must be skipped — running section
// matching against an empty list would delete all existing database items.
func hasUnfetchedRequirements(
	workflow Workflow,
	repoStatePRs map[repoSource]map[string][]*github.PullRequest,
	specificPRs map[repoSource]map[int]*github.PullRequest,
) bool {
	for _, req := range workflow.GetPRRequirements() {
		repoKey := req.source()
		if len(req.PRNumbers) > 0 {
			// Specific PRs: each entry starts nil and is set on success.
			// If any required PR is still nil, the fetch failed.
			for _, num := range req.PRNumbers {
				if specificPRs[repoKey][num] == nil {
					return true
				}
			}
		} else {
			// State-based PRs: GetPRs returns a non-nil slice on success (even
			// when there are 0 results). nil means the fetch failed or was skipped.
			if repoStatePRs[repoKey][req.State] == nil {
				return true
			}
		}
	}
	return false
}

// executeWorkflows runs the collection, PR-fetch, aux-data-prefetch and
// workflow-execution phases for wfs, emitting item changes onto workflowChan.
// When forgetInteraction is true, memoized per-PR interaction states are
// dropped ahead of filtering so an on-demand run judges each PR afresh.
func executeWorkflows(
	wfs []Workflow,
	apiCalls *apiCallCounter,
	workflowChan chan FileChanges,
	fileChangeWG *sync.WaitGroup,
	forgetInteraction bool,
) (SectionRunResult, bool, error) {
	// Map to store fetched PRs: repo -> state -> PRs
	repoStatePRs := make(map[repoSource]map[string][]*github.PullRequest)
	// Map to store specific PRs: repo -> PRNumber -> PR
	specificPRs := make(map[repoSource]map[int]*github.PullRequest)

	// Collection phase
	for _, wf := range wfs {
		reqs := wf.GetPRRequirements()
		for _, req := range reqs {
			repoKey := req.source()
			if len(req.PRNumbers) > 0 {
				if specificPRs[repoKey] == nil {
					specificPRs[repoKey] = make(map[int]*github.PullRequest)
				}
				for _, num := range req.PRNumbers {
					specificPRs[repoKey][num] = nil // Mark for fetching
				}
			} else {
				if repoStatePRs[repoKey] == nil {
					repoStatePRs[repoKey] = make(map[string][]*github.PullRequest)
				}
				repoStatePRs[repoKey][req.State] = nil // Mark for fetching
			}
		}
	}

	// Fetching phase.
	// On success, repoStatePRs[repoKey][state] is set to a non-nil slice (possibly empty).
	// On failure it stays nil. This nil sentinel lets hasUnfetchedRequirements detect
	// errors without a separate error-tracking map.
	for repoKey, states := range repoStatePRs {
		owner, repo, _ := git_tools.ParseRepoName(repoKey.Repo)
		f, err := forge.For(repoKey.Forge)
		if err != nil {
			slog.Error("Failed to open the forge, will skip dependent workflows", "forge", repoKey.Forge, "repo", repoKey.Repo, "error", err)
			continue
		}
		for state := range states {
			slog.Debug("Fetching PRs", "forge", repoKey.Forge, "repo", repoKey.Repo, "state", state)
			prs, err := f.ListPRs(owner, repo, state)
			apiCalls.PRList.Add(1)
			if err != nil {
				slog.Error("Failed to fetch PRs, will skip dependent workflows", "forge", repoKey.Forge, "repo", repoKey.Repo, "state", state, "error", err)
				// repoStatePRs[repoKey][state] remains nil — signals failure to hasUnfetchedRequirements
				continue
			}
			repoStatePRs[repoKey][state] = prs
		}
	}

	for repoKey, prMap := range specificPRs {
		owner, repo, _ := git_tools.ParseRepoName(repoKey.Repo)
		numbers := []int{}
		for num := range prMap {
			numbers = append(numbers, num)
		}
		f, err := forge.For(repoKey.Forge)
		if err != nil {
			slog.Error("Failed to open the forge, will skip dependent workflows", "forge", repoKey.Forge, "repo", repoKey.Repo, "error", err)
			continue
		}
		if len(numbers) > 0 {
			slog.Debug("Fetching specific PRs", "forge", repoKey.Forge, "repo", repoKey.Repo, "count", len(numbers))
			prs, err := f.GetPRs(owner, repo, numbers)
			apiCalls.PRSpecific.Add(1)
			if err != nil {
				slog.Error("Failed to fetch specific PRs, will skip dependent workflows", "forge", repoKey.Forge, "repo", repoKey.Repo, "error", err)
				// specificPRs[repoKey][num] entries remain nil — signals failure
				continue
			}
			for _, pr := range prs {
				specificPRs[repoKey][*pr.Number] = pr
			}
		}
	}

	if forgetInteraction {
		for _, states := range repoStatePRs {
			for _, prs := range states {
				for _, pr := range prs {
					git_tools.ForgetInteractionState(pr)
				}
			}
		}
		for _, prMap := range specificPRs {
			for _, pr := range prMap {
				git_tools.ForgetInteractionState(pr)
			}
		}
	}

	// Pre-fetch auxiliary data for all PRs
	auxDataStore := prefetchAuxData(wfs, apiCalls, repoStatePRs, specificPRs)
	SetCurrentAuxDataStore(auxDataStore)
	defer SetCurrentAuxDataStore(nil)

	var (
		wg         sync.WaitGroup
		incomplete atomic.Bool
		summaryMu  sync.Mutex
		summary    SectionRunResult
		runErrs    []error
	)
	for _, workflow := range wfs {
		// Skip if any required PR data was not successfully fetched (e.g. rate limit).
		// Running section-matching against an empty list would delete all DB items.
		if hasUnfetchedRequirements(workflow, repoStatePRs, specificPRs) {
			slog.Warn("Skipping workflow due to PR fetch error; will retry next cycle", "workflow", workflow.GetName())
			incomplete.Store(true)
			summaryMu.Lock()
			runErrs = append(runErrs, fmt.Errorf("workflow %q skipped: failed to fetch required PRs", workflow.GetName()))
			summaryMu.Unlock()
			continue
		}

		// Collect PRs for THIS workflow
		var workflowPRs []*github.PullRequest
		reqs := workflow.GetPRRequirements()
		for _, req := range reqs {
			repoKey := req.source()
			if len(req.PRNumbers) > 0 {
				for _, num := range req.PRNumbers {
					if pr := specificPRs[repoKey][num]; pr != nil {
						workflowPRs = append(workflowPRs, pr)
					}
				}
			} else {
				workflowPRs = append(workflowPRs, repoStatePRs[repoKey][req.State]...)
			}
		}

		wg.Add(1)
		go func(workflow Workflow, prs []*github.PullRequest) {
			defer wg.Done()
			res, err := runWorkflow(workflow, prs, workflowChan, fileChangeWG)
			summaryMu.Lock()
			defer summaryMu.Unlock()
			if err != nil {
				incomplete.Store(true)
				runErrs = append(runErrs, fmt.Errorf("workflow %q: %w", workflow.GetName(), err))
				return
			}
			summary.WorkflowsRun++
			summary.Added += res.Added
			summary.Updated += res.Updated
			summary.Deleted += res.Deleted
			summary.Skipped += res.Skipped
		}(workflow, workflowPRs)
	}
	if waitTimeout(&wg, 240*time.Second) {
		slog.Error("RunOnce waitgroup timed out waiting for workflows")
		incomplete.Store(true)
		summaryMu.Lock()
		runErrs = append(runErrs, errors.New("timed out waiting for workflows"))
		summaryMu.Unlock()
	} else {
		slog.Info("Completed RunOnce Waitgroup")
	}
	summaryMu.Lock()
	err := errors.Join(runErrs...)
	res := summary
	summaryMu.Unlock()
	return res, incomplete.Load(), err
}

// RunSection runs only the configured workflows that write into sectionName, on
// demand. It does not check WorkflowCycleLog throttle history, does not record
// a workflow cycle or update the background refresh/webhook full-refresh
// timers, and bypasses webhook/search caches so the section's PRs are fetched
// afresh.
func RunSection(sectionName string) (SectionRunResult, error) {
	sectionName = strings.TrimSpace(sectionName)
	if sectionName == "" {
		return SectionRunResult{}, errors.New("section name is required")
	}
	cfg := config.C()
	if cfg.DB == nil {
		return SectionRunResult{}, errors.New("database is not initialized")
	}

	// Build every workflow so MatchWorkflows keeps forge.SetListedRepos and
	// sectionsIncludingDiff complete across the whole configuration, then run
	// only the workflows targeting sectionName.
	allWorkflows := MatchWorkflows(cfg.RawWorkflows, &cfg.Repos, cfg.JiraDomain)
	var sectionWorkflows []Workflow
	for _, wf := range allWorkflows {
		if wf.GetOrgSectionName() == sectionName {
			sectionWorkflows = append(sectionWorkflows, wf)
		}
	}
	if len(sectionWorkflows) == 0 {
		return SectionRunResult{}, fmt.Errorf("no workflows configured for section %q", sectionName)
	}

	for _, wf := range sectionPRsWorkflows(cfg) {
		if wf.GetOrgSectionName() == sectionName {
			sectionWorkflows = append(sectionWorkflows, wf)
		}
	}

	slog.Info("Running section workflows on demand", "section", sectionName, "workflows", len(sectionWorkflows))

	// Serialize with full cycles and webhook re-evaluations (which share
	// currentAuxDataStore and section ownership writes). bypassWebhookCache is
	// cleared before releasing membershipMu so webhook cycles and deliveries
	// resume with activeCoverage and lastFullRefresh untouched.
	membershipMu.Lock()
	defer membershipMu.Unlock()
	bypassWebhookCache.Store(true)
	defer bypassWebhookCache.Store(false)

	// Drop memoized search results for logins these workflows use so SearchWorkflow
	// and interaction-prefilter sections query GitHub afresh.
	if cfg.GithubUsername != "" {
		git_tools.ForgetSearchCaches(cfg.GithubUsername)
	}
	for _, wf := range sectionWorkflows {
		if sw, ok := wf.(SearchWorkflow); ok && sw.Login != "" {
			git_tools.ForgetSearchCaches(sw.Login)
		}
	}

	if _, err := cfg.DB.GetOrCreateSection(sectionName, cfg.SectionPriority[sectionName]); err != nil {
		return SectionRunResult{}, fmt.Errorf("getting section %q: %w", sectionName, err)
	}

	var cycleWG sync.WaitGroup
	cycleWG.Add(1)
	workflowChan := make(chan FileChanges)
	go ListenChanges(workflowChan, &cycleWG)

	apiCalls := &apiCallCounter{}
	summary, _, runErr := executeWorkflows(sectionWorkflows, apiCalls, workflowChan, &cycleWG, true)
	summary.Section = sectionName
	close(workflowChan)
	cycleWG.Done()

	if waitTimeout(&cycleWG, 240*time.Second) {
		slog.Error("Section rerun waitgroup timed out waiting for changes to be applied", "section", sectionName)
		runErr = errors.Join(runErr, errors.New("timed out waiting for section changes to be applied"))
	}

	releaseStaleWorkflowOwnershipInSection(sectionName)
	pruneOrphanedItems()

	slog.Info("Completed on-demand section run",
		"section", sectionName,
		"workflows_run", summary.WorkflowsRun,
		"added", summary.Added,
		"updated", summary.Updated,
		"deleted", summary.Deleted,
		"skipped", summary.Skipped,
		"api_calls", apiCalls.total(),
	)
	return summary, runErr
}

func (ms ManagerService) RunOnce(file_change_wg *sync.WaitGroup) {
	apiCalls := &apiCallCounter{}
	cacheAtStart := git_tools.GetHTTPCacheStats()

	// With webhooks on, most cycles leave the PRs they cover to webhook
	// deliveries; the rest refresh every PR. complete says whether every
	// workflow ran to the end, which a refresh-everything cycle must for the
	// webhook cycles after it to build on it.
	cycleStart := time.Now()
	requestsAtStart := git_tools.GetRequestCounts()
	graphQLAtStart := git_tools.GetRateLimitStatusFor(git_tools.RateResourceGraphQL)
	mode := beginWebhookCycle(config.C(), cycleStart)
	var incomplete bool
	defer func() { endWebhookCycle(config.C(), cycleStart, mode, !incomplete) }()

	wfs := append(slices.Clone(ms.Workflows), sectionPRsWorkflows(config.C())...)
	_, incomplete, _ = executeWorkflows(wfs, apiCalls, ms.workflow_chan, file_change_wg, false)
	apiCalls.log(mode)
	// What a cycle GitHub mostly didn't answer cost says nothing about the
	// next, which must not be paced by it, here or in the process after this
	// one. Nor may what it sent be left for the next cycle's row, which would
	// make that one look as dear as every cycle of the outage together.
	sent := git_tools.GetRequestCounts().Sub(requestsAtStart)
	if sent.MostlyUnanswered() {
		slog.Warn("GitHub answered few of the cycle's requests; leaving it out of the API statistics",
			"mode", mode, "unanswered", sent.Unanswered, "requests", sent.Core+sent.Search+sent.GraphQL)
		takeTrafficSinceLastRow()
		logWebhookActivity(mode, takeWebhookActivity())
		return
	}

	// What's left of each budget is what GitHub's replies said, which is what
	// it goes by when it refuses a request. /rate_limit fills in a budget none
	// of them spent from, GraphQL's usually; for REST it can report thousands
	// left while requests are being refused (see git_tools.ReadRateLimits).
	if err := git_tools.ReadRateLimits(git_tools.GetGithubClient()); err != nil {
		slog.Warn("Failed to read GitHub's /rate_limit; going by its replies alone", "error", err)
	}
	core := git_tools.GetRateLimitStatus()
	graphQL := git_tools.GetRateLimitStatusFor(git_tools.RateResourceGraphQL)
	cache := git_tools.GetHTTPCacheStats()
	// Everything sent GitHub since the last row, on the wire: this cycle's
	// calls, including those apiCalls has no type for, and whatever webhook
	// deliveries and the review view asked for since the cycle before.
	traffic := takeTrafficSinceLastRow()
	activity := takeWebhookActivity()
	slog.Info("GitHub rate limit post-cycle",
		"mode", mode,
		"remaining", core.Remaining,
		"limit", core.Limit,
		"used_this_cycle", apiCalls.total(),
		"reset_at", core.ResetAt,
		// Requests GitHub answered 304 while the cycle ran: served from the
		// response cache and not charged against the rate limit.
		"not_modified_this_cycle", cache.NotModified-cacheAtStart.NotModified,
		"graphql_remaining", graphQL.Remaining,
		"graphql_limit", graphQL.Limit,
		"requests_since_last_cycle", traffic.Core,
		"not_modified_since_last_cycle", traffic.NotModified,
		"search_requests_since_last_cycle", traffic.Search,
		"graphql_requests_since_last_cycle", traffic.GraphQL,
	)
	logWebhookActivity(mode, activity)

	cost := cycleCost{
		sent:    int(traffic.Core),
		charged: int(traffic.Core - traffic.NotModified),
		graphQL: int(traffic.GraphQL),
	}
	// A GraphQL query can cost more than one point, which the budget shows as
	// long as it didn't reset meanwhile. If none were sent while the cycle ran,
	// whatever the budget went down by was spent by something else using the
	// token.
	if sent.GraphQL > 0 && graphQL.ResetAt.Equal(graphQLAtStart.ResetAt) {
		cost.graphQL = max(cost.graphQL, graphQLAtStart.Remaining-graphQL.Remaining)
	}
	cyclePace.finished(mode, cost, hourlyBudgets{core: core, graphQL: graphQL}, cycleStart, time.Now())

	resetAt := ""
	if !core.ResetAt.IsZero() {
		resetAt = core.ResetAt.UTC().Format(time.RFC3339)
	}

	db := config.C().DB
	if err := db.InsertAPICallStats(database.APICallStatsRow{
		PRList:             apiCalls.PRList.Load(),
		PRSpecific:         apiCalls.PRSpecific.Load(),
		Comments:           apiCalls.Comments.Load(),
		IssueComments:      apiCalls.IssueComments.Load(),
		CIStatus:           apiCalls.CIStatus.Load(),
		Diff:               apiCalls.Diff.Load(),
		Reviews:            apiCalls.Reviews.Load(),
		CombinedStatus:     apiCalls.CombinedStatus.Load(),
		CheckRuns:          apiCalls.CheckRuns.Load(),
		Commits:            apiCalls.Commits.Load(),
		ReviewThreads:      apiCalls.ReviewThreads.Load(),
		TeamReviews:        apiCalls.TeamReviews.Load(),
		Reactions:          apiCalls.Reactions.Load(),
		RateLimitRemaining: core.Remaining,
		RateLimitLimit:     core.Limit,
		RateLimitResetAt:   resetAt,
		Mode:               mode,
		Requests:           traffic.Core,
		NotModified:        traffic.NotModified,
		SearchRequests:     traffic.Search,
		GraphQLRequests:    traffic.GraphQL,
		WebhookDeliveries:  activity.Applied,
		WebhookAPICalls:    activity.APICalls,
		GraphQLRemaining:   graphQL.Remaining,
		GraphQLLimit:       graphQL.Limit,
	}); err != nil {
		slog.Error("Failed to save API call stats to database", "error", err)
	}
}

func (ms *ManagerService) Run() {
	slog.Info("Starting Service")

	// Advisory lock to prevent multiple concurrent syncs (skip for oneoff mode)
	if !ms.oneoff {
		crsHome, err := os.UserHomeDir() // Fallback to home if getCRSHome fails but we use config.UserHomeDir elsewhere
		if err == nil {
			crsHome = filepath.Join(crsHome, ".crs")
			if err := os.MkdirAll(crsHome, 0755); err != nil {
				slog.Error("Failed to create CRS directory for lock file", "path", crsHome, "error", err)
			}
			lockPath := filepath.Join(crsHome, "codereviewserver_sync.lock")
			lockFile, err := os.Create(lockPath)
			if err == nil {
				err = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
				if err != nil {
					slog.Warn("Another instance is already running background sync, skipping sync in this process.")
					lockFile.Close()
					return
				}
				defer syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
				defer lockFile.Close()
			}
		}
	}

	if ms.oneoff {
		var listener_wg sync.WaitGroup
		listener_wg.Add(1)
		go ListenChanges(ms.workflow_chan, &listener_wg)

		slog.Info("Running Once")
		ms.RunOnce(&listener_wg)
		close(ms.workflow_chan)
		listener_wg.Done()
		if waitTimeout(&listener_wg, 240*time.Second) {
			slog.Error("Listener waitgroup timed out waiting for changes to be applied")
		}
		releaseStaleWorkflowOwnership()
		pruneOrphanedItems()
		pruneRetiredSections()
		pruneWorkflowActionLog()
		notifyCycleEnded()
	} else {
		resumeCyclePace(config.C().DB)
		cycle_count := 0
		for {
			// Reload config and workflows before each cycle
			if err := config.Reload(); err != nil {
				slog.Error("Failed to reload config before cycle", "error", err)
			} else {
				// Re-generate workflows
				cfg := config.C()
				ms.Workflows = MatchWorkflows(cfg.RawWorkflows, &cfg.Repos, cfg.JiraDomain)
				ms.sleepTime = cfg.SleepDuration
				ms.Initialize()
			}
			// Only the process running the sync listens for webhooks: it is
			// the one whose cycles can leave PRs to them. A --oneoff run
			// never gets here, and polls everything.
			setActiveWorkflows(ms.Workflows)
			syncWebhookListener(config.C())

			// Throttle: skip this cycle if the last completed cycle was within half the sleep interval.
			// This prevents hammering the GitHub API when the server is restarted frequently.
			db := config.C().DB
			lastCycle, lastErr := db.GetLastWorkflowCycleTime()
			if lastErr != nil {
				slog.Warn("Failed to get last workflow cycle time", "error", lastErr)
			} else if !lastCycle.IsZero() {
				elapsed := time.Since(lastCycle)
				minInterval := ms.sleepTime / 2
				if elapsed < minInterval {
					slog.Info("Skipping cycle, last run was too recent",
						"last_run", lastCycle.Format(time.RFC3339),
						"elapsed", elapsed.Round(time.Second),
						"min_interval", minInterval)
					time.Sleep(ms.sleepTime)
					cycle_count++
					continue
				}
			}

			// sleepTime is the least time between cycles; one the rate limit
			// has no room for yet waits longer. Waking every sleepTime
			// meanwhile keeps up with the config, and with spending that moves
			// the time it can run.
			if hold := holdCycle(config.C()); hold > 0 {
				time.Sleep(min(hold, ms.sleepTime))
				continue
			}

			slog.Info("Cycle", "count", cycle_count, "sleepTime", ms.sleepTime)
			// A webhook delivery's re-evaluation of which sections a PR is in
			// waits for the cycle to have written its own (see membershipMu).
			membershipMu.Lock()
			var cycle_wg sync.WaitGroup
			cycle_wg.Add(1)
			ms.workflow_chan = make(chan FileChanges)

			go ListenChanges(ms.workflow_chan, &cycle_wg)
			ms.RunOnce(&cycle_wg)
			close(ms.workflow_chan)
			cycle_wg.Done()

			if waitTimeout(&cycle_wg, 240*time.Second) {
				slog.Error("Cycle waitgroup timed out waiting for changes to be applied")
			}

			releaseStaleWorkflowOwnership()
			pruneOrphanedItems()
			pruneRetiredSections()
			pruneWorkflowActionLog()
			membershipMu.Unlock()

			// Log cycle completion so the throttle check works on next server start.
			if err := db.LogWorkflowCycle(); err != nil {
				slog.Error("Failed to log workflow cycle completion", "error", err)
			}
			// Rank the sections that ask for it, now that they hold what this
			// cycle found. Outside membershipMu: it waits on an API, and a
			// webhook delivery needn't wait on that.
			notifyCycleEnded()

			time.Sleep(ms.sleepTime)
			cycle_count++
		}
	}
	slog.Info("Exiting Service")
}

// configuredWorkflowSections maps each configured workflow name to the section
// it writes into. It reads the raw config rather than the built workflow list on
// purpose: a workflow that is present in the TOML but fails to build (unknown
// WorkflowType, bad filter name) is skipped by MatchWorkflows, and treating that
// as a removal would evict its items over a typo. Only a workflow actually
// deleted from the config should lose its claims. The claims on PRs put into
// these sections by name are among them (sectionPRClaims).
func configuredWorkflowSections() map[string]string {
	raw := config.C().RawWorkflows
	sections := make(map[string]string, len(raw))
	for _, wf := range raw {
		sections[wf.Name] = wf.SectionTitle
	}
	sectionPRClaims(sections)
	return sections
}

// releaseStaleWorkflowOwnership drops item ownership held by workflows the
// config no longer defines, so the items fall to pruneOrphanedItems. Run before
// it, at the end of a cycle.
//
// The empty-config guard matters: config.Reload failing mid-run leaves the
// previous config in place, but a config that legitimately parses to zero
// workflows would otherwise release every item in the database.
func releaseStaleWorkflowOwnership() {
	ownedSections := configuredWorkflowSections()
	if len(ownedSections) == 0 {
		slog.Warn("No workflows configured; skipping stale ownership release")
		return
	}
	released, err := config.C().DB.ReleaseStaleWorkflowOwnership(ownedSections)
	if err != nil {
		slog.Error("Failed to release stale workflow ownership", "error", err)
		return
	}
	if released > 0 {
		slog.Info("Released ownership held by workflows no longer in the config", "items", released)
	}
	releaseRemovedSectionPRs(config.C().DB)
}

func releaseStaleWorkflowOwnershipInSection(sectionName string) {
	ownedSections := configuredWorkflowSections()
	if len(ownedSections) == 0 {
		slog.Warn("No workflows configured; skipping stale ownership release")
		return
	}
	released, err := config.C().DB.ReleaseStaleWorkflowOwnershipInSection(sectionName, ownedSections)
	if err != nil {
		slog.Error("Failed to release stale workflow ownership in section", "section", sectionName, "error", err)
		return
	}
	if released > 0 {
		slog.Info("Released ownership held by workflows no longer in the config", "section", sectionName, "items", released)
	}
	releaseRemovedSectionPRs(config.C().DB)
}

// pruneRetiredSections deletes empty sections that no configured workflow writes
// into. Run after pruneOrphanedItems, which is what empties them.
func pruneRetiredSections() {
	ownedSections := configuredWorkflowSections()
	if len(ownedSections) == 0 {
		return
	}
	keep := make([]string, 0, len(ownedSections))
	for _, section := range ownedSections {
		keep = append(keep, section)
	}
	deleted, err := config.C().DB.DeleteEmptySectionsNotIn(keep)
	if err != nil {
		slog.Error("Failed to prune retired sections", "error", err)
		return
	}
	if deleted > 0 {
		slog.Info("Pruned retired sections", "count", deleted)
	}
}

// pruneOrphanedItems deletes any items that are no longer claimed by any
// workflow. Run after every cycle once all per-workflow ownership updates have
// been applied.
func pruneOrphanedItems() {
	deleted, err := config.C().DB.PruneOrphanedItems()
	if err != nil {
		slog.Error("Failed to prune orphaned items", "error", err)
		return
	}
	if deleted > 0 {
		slog.Info("Pruned orphaned items", "count", deleted)
	}
}

// workflowActionLogRetention is how far back WorkflowActionLog rows are kept.
// Every cycle writes roughly two rows per PR it touches (one cache write, one
// item write), so on the default 10-minute cycle a 200-PR dashboard accumulates
// on the order of a few hundred thousand rows a week. That is well within what
// SQLite handles and far longer than any cache-miss investigation needs; lower
// it if the database size becomes a concern.
const workflowActionLogRetention = 7 * 24 * time.Hour

// pruneWorkflowActionLog drops action log rows past the retention window. Run
// after every cycle.
func pruneWorkflowActionLog() {
	deleted, err := config.C().DB.PruneWorkflowActionsBefore(time.Now().Add(-workflowActionLogRetention))
	if err != nil {
		slog.Error("Failed to prune workflow action log", "error", err)
		return
	}
	if deleted > 0 {
		slog.Info("Pruned workflow action log", "count", deleted)
	}
}

func (ms *ManagerService) Initialize() {
	// Ensure all required sections exist.
	// Does this sync since GetSection has creation side effect
	db := config.C().DB
	for _, wf := range ms.Workflows {
		db.GetOrCreateSection(wf.GetOrgSectionName(), config.C().SectionPriority[wf.GetOrgSectionName()])
	}
}

// prefetchConcurrency caps how many PRs have their aux data fetched at once.
// Each PR fans out to as many as six concurrent GitHub calls, so an unbounded
// loop over a repo's open PR list (up to 200, see git_tools.GetPRs) can put
// well over a thousand requests in flight simultaneously. GitHub answers that
// with secondary rate-limit errors, and every call that fails silently leaves
// its cache row unwritten — which is what a later "reviews: MISS" in
// ~/.crs/cache_miss.log looks like from the outside. Keeping a lid on the
// fan-out costs wall-clock time in the background cycle but makes the writes
// land.
const prefetchConcurrency = 8

// prefetchAuxData gathers auxiliary data for all PRs that need it
func prefetchAuxData(wfs []Workflow, apiCalls *apiCallCounter,
	repoStatePRs map[repoSource]map[string][]*github.PullRequest,
	specificPRs map[repoSource]map[int]*github.PullRequest) *AuxDataStore {

	store := NewAuxDataStore()

	// Collect all PRs and merge their aux data requirements
	prRequirements := make(map[PRKey]AuxDataRequirement)
	prObjects := make(map[PRKey]*github.PullRequest)
	// The forge each PR is fetched from: its requirement's. The fetching phase
	// already opened each one, so this can't fail where that didn't.
	prForges := make(map[PRKey]forge.Forge)
	// Requirements are merged across workflows, so a single fetch can be on
	// behalf of several of them. Track every requester so the action log names
	// them all rather than picking one arbitrarily.
	prWorkflows := make(map[PRKey][]string)

	for _, wf := range wfs {
		for _, req := range wf.GetPRRequirements() {
			slog.Info("AuxDataRequirement", "workflow", wf.GetName(),
				"repo", fmt.Sprintf("%s/%s", req.Owner, req.Repo),
				"comments", req.AuxData.Comments, "ci_status", req.AuxData.CIStatus,
				"diff", req.AuxData.Diff, "reviews", req.AuxData.Reviews, "commits", req.AuxData.Commits)

			repoKey := req.source()
			f, err := forge.For(repoKey.Forge)
			if err != nil {
				continue
			}

			var prs []*github.PullRequest
			if len(req.PRNumbers) > 0 {
				for _, num := range req.PRNumbers {
					if pr := specificPRs[repoKey][num]; pr != nil {
						prs = append(prs, pr)
					}
				}
			} else {
				prs = repoStatePRs[repoKey][req.State]
			}

			for _, pr := range prs {
				if pr == nil || pr.Number == nil {
					continue
				}
				key := PRKey{Owner: req.Owner, Repo: req.Repo, Number: *pr.Number}
				prObjects[key] = pr
				prForges[key] = f
				rememberPR(key, pr)
				if !slices.Contains(prWorkflows[key], wf.GetName()) {
					prWorkflows[key] = append(prWorkflows[key], wf.GetName())
				}

				// Merge requirements (OR them together)
				existing := prRequirements[key]
				existing.Comments = existing.Comments || req.AuxData.Comments
				existing.CIStatus = existing.CIStatus || req.AuxData.CIStatus
				existing.Diff = existing.Diff || req.AuxData.Diff
				existing.Reviews = existing.Reviews || req.AuxData.Reviews
				existing.Commits = existing.Commits || req.AuxData.Commits
				existing.ReviewThreads = existing.ReviewThreads || req.AuxData.ReviewThreads
				existing.Teams = existing.Teams || req.AuxData.Teams
				existing.Reactions = existing.Reactions || req.AuxData.Reactions
				prRequirements[key] = existing
			}
		}
	}

	db := config.C().DB
	applyOpenPRRequirements(db, prObjects, prRequirements)
	warmed := applyCacheWarmRequirements(db, prObjects, prRequirements)
	// In a webhook cycle, covered PRs whose caches are current are read from
	// them instead of fetched; the rest of the covered ones are fetched in full.
	fromCache, warmed := planWebhookRefresh(db, prObjects, prRequirements, warmed)
	for key, req := range fromCache {
		store.Set(key, loadCachedAuxData(db, key, prObjects[key], req))
	}

	// Fetch aux data in parallel, but bounded (see prefetchConcurrency).
	var wg sync.WaitGroup
	sem := make(chan struct{}, prefetchConcurrency)
	for key, auxReq := range prRequirements {
		// Skip if no aux data is needed
		if !auxReq.Comments && !auxReq.CIStatus && !auxReq.Diff && !auxReq.Reviews &&
			!auxReq.Commits && !auxReq.ReviewThreads && !auxReq.Teams && !auxReq.Reactions {
			continue
		}

		wg.Add(1)
		go func(key PRKey, auxReq AuxDataRequirement, pr *github.PullRequest, f forge.Forge, workflowName string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			auxData := fetchAuxDataForPR(f, apiCalls, workflowName, key, auxReq, pr)
			fillCachedCIStatus(db, key, auxData)
			store.Set(key, auxData)
		}(key, auxReq, prObjects[key], prForges[key], strings.Join(prWorkflows[key], ","))
	}
	wg.Wait()

	slog.Info("Pre-fetched auxiliary data", "pr_count", len(prRequirements), "from_webhook_caches", len(fromCache))
	notifyPRsUpdated(warmed)
	return store
}

// notifyPRsUpdated fires the registered PR-updated hook for each PR this cycle
// warmed. It runs after the aux fetches have finished, so the hook finds the
// diff, comments and metadata it needs already in the DB.
//
// Each hook call gets its own goroutine and the cycle does not wait for them:
// the hooks fan out to plugin subprocesses and LLM calls, which are slow by
// nature and must not hold up the next workflow run.
func notifyPRsUpdated(warmed []PRKey) {
	hook := prUpdatedHook.Load()
	if hook == nil || len(warmed) == 0 {
		return
	}
	slog.Info("Dispatching post-update hooks for updated PRs", "pr_count", len(warmed))
	for _, key := range warmed {
		go (*hook)(key.Owner, key.Repo, key.Number)
	}
}

// applyOpenPRRequirements turns on the aux fields a cycle refreshes for open PRs
// whether or not anything was pushed to them: their reviews, so Details() can
// display who has approved / requested changes / commented, and their
// required-team standing, which is derived from those same reviews and shown on
// every row of the review list — a team that approves without anything being
// pushed still turns green. Fetching anything about a PR refreshes its CI too.
func applyOpenPRRequirements(db *database.DB,
	prObjects map[PRKey]*github.PullRequest,
	prRequirements map[PRKey]AuxDataRequirement) {

	// Webhook cycles read the PRs they cover from the caches the last polling
	// cycle left, so with webhooks on, that one leaves no draft out.
	var covered *webhookCoverage
	if cfg := config.C(); cfg.WebhooksConfigured() {
		covered = newWebhookCoverage(cfg.WebhookRepos())
	}
	for key, pr := range prObjects {
		if pr.GetState() != "open" {
			continue
		}
		if pr.GetDraft() && !covered.covers(key.Owner, key.Repo) && !draftNeedsRefresh(db, key, pr) {
			continue
		}
		req := prRequirements[key]
		req.Reviews = true
		req.Teams = true
		prRequirements[key] = req
	}
}

// draftNeedsRefresh reports whether a cycle should refresh an open draft nobody
// pushed to: one the dashboard shows, every cycle; any other, only once its
// updated_at says something has happened to it since its reviews were last
// fetched. A busy repository can have as many drafts as PRs ready for review and
// hardly any on the dashboard, and refreshing them all every cycle, at three
// requests or more each, can use up the hourly rate limit.
func draftNeedsRefresh(db *database.DB, key PRKey, pr *github.PullRequest) bool {
	shown, err := onDashboard(db, key, pr)
	if err != nil || shown {
		return true // on a lookup error, err on the side of refreshing
	}
	asOf, err := db.GetPRTeamReviewsAsOf(key.Number, key.Repo)
	return err != nil || asOf == "" || asOf != timestampString(pr.UpdatedAt)
}

// onDashboard reports whether the review list has a row for pr: a section holds
// it, or it is pinned.
func onDashboard(db *database.DB, key PRKey, pr *github.PullRequest) (bool, error) {
	// Items are named by the repository as GitHub spells it (see
	// PRToOrgBridge.Identifier).
	repo := pr.GetBase().GetRepo().GetFullName()
	if repo == "" {
		repo = key.Owner + "/" + key.Repo
	}
	listed, err := db.HasItem(fmt.Sprintf("%s-%d", repo, key.Number))
	if err != nil || listed {
		return listed, err
	}
	return db.IsPRPinned(key.Owner, key.Repo, key.Number)
}

// applyCacheWarmRequirements turns on the aux fields a reviewer needs to open a
// PR for every PR that was newly added or just pushed to. Those fields all go
// stale on a push (the diff is keyed to the head SHA) and all of them are read
// by GetPRDetails, so if we only fetched what a section's filters strictly
// require, a freshly added or just-updated PR would be a guaranteed cache miss
// the moment the user opened it. The warm is gated on an actual change — we do
// NOT pre-fetch for unchanged PRs we may never look at.
//
// Reviews and comments are included even though applyOpenPRRequirements
// separately forces Reviews on for open PRs: that override skips closed PRs and
// most drafts, so without this pass those PRs never get a PRReviews row written
// by a workflow and every open of one logs a "reviews" cache miss.
//
// It returns the PRs it turned the warm on for. Those are exactly the ones
// whose plugin results and AI feature results are stale too, so the caller
// fires the PR-updated hook for them once the fetches land.
func applyCacheWarmRequirements(db *database.DB,
	prObjects map[PRKey]*github.PullRequest,
	prRequirements map[PRKey]AuxDataRequirement) []PRKey {

	warmed := []PRKey{}
	for key, pr := range prObjects {
		if !prNeedsCacheWarm(db, key, pr) {
			continue
		}
		prRequirements[key] = warmRequirement(prRequirements[key])
		warmed = append(warmed, key)
	}
	return warmed
}

// warmRequirement adds to req every field the cache warm fetches: everything
// GetPRDetails reads.
func warmRequirement(req AuxDataRequirement) AuxDataRequirement {
	req.Diff = true
	req.Commits = true
	req.Reviews = true
	req.Comments = true
	// Resolution state is only ever read by the review view, so nothing else
	// would populate it; without warming it here the first person to open the
	// PR pays for the GraphQL call.
	req.ReviewThreads = true
	// Same story for who reacted to each comment.
	req.Reactions = true
	// A closed PR is skipped by applyOpenPRRequirements, so without this it
	// would never get its required teams resolved at all.
	req.Teams = true
	return req
}

// prNeedsCacheWarm reports whether we should proactively warm the caches for a
// PR because it was just added or updated. It returns true when:
//   - the PR is brand new to us (no diff row cached yet),
//   - its head SHA changed since we last cached it (new commits pushed), or
//   - we only have a SHA-only placeholder row with no real diff body (e.g. an
//     earlier fetch failed).
//
// In all three cases the diff/commits a reviewer needs are missing or stale, so
// warming them now turns the next review open into a cache hit. For an unchanged
// PR whose current-SHA diff is already cached, it returns false so we don't pull
// data we may never use.
func prNeedsCacheWarm(db *database.DB, key PRKey, pr *github.PullRequest) bool {
	if pr == nil || pr.Head == nil || pr.Head.SHA == nil {
		return false
	}
	body, cachedSHA, err := db.GetPullRequest(key.Number, key.Repo)
	if err != nil {
		// On a lookup error, err on the side of warming.
		return true
	}
	return cachedSHA != *pr.Head.SHA || body == ""
}

// applyAuxImplications turns on the aux fields another requested field is
// derived from, so each caller asks for what it wants rather than for what
// that happens to need.
func applyAuxImplications(req AuxDataRequirement) AuxDataRequirement {
	// Required-team standing is computed from who has reviewed, so asking for
	// the teams is asking for the reviews.
	if req.Teams {
		req.Reviews = true
	}
	// Reactions are metadata about the comments, and they move on their own —
	// a thumbs-up leaves the head SHA alone, so the push-triggered cache warm
	// would never refresh them. Refetching them whenever a workflow refetches
	// the comments keeps them as current as the comments they hang off.
	if req.Comments {
		req.Reactions = true
	}
	return req
}

// fetchAuxDataForPR fetches the requested auxiliary data for a single PR
// and persists it to the DB cache so that GetPRDetails can find it.
// workflowName identifies who asked for the fetch; it is recorded in
// WorkflowActionLog alongside the fields that actually landed. f is the forge
// the PR is on.
func fetchAuxDataForPR(f forge.Forge,
	apiCalls *apiCallCounter,
	workflowName string,
	key PRKey, req AuxDataRequirement, pr *github.PullRequest) *PRAuxData {

	auxData := &PRAuxData{}

	// Held from the first fetch until the caches are written, so a webhook
	// delivery about this PR lands on top of what the fetch read rather than
	// being overwritten by it (see lockPR).
	defer lockPR(key)()

	req = applyAuxImplications(req)

	headSHA := ""
	if pr != nil && pr.Head != nil && pr.Head.SHA != nil {
		auxData.HeadSHA = *pr.Head.SHA
		headSHA = *pr.Head.SHA
	}
	if pr != nil && pr.Base != nil && pr.Base.SHA != nil {
		auxData.BaseSHA = *pr.Base.SHA
	}

	var wg sync.WaitGroup

	// Data collected by goroutines for DB caching
	var (
		allCommentsForDB []*github.PullRequestComment // PR + Issue comments for DB
		ghReviews        []*github.PullRequestReview
		ghCommits        []*github.RepositoryCommit
		combinedStatus   *github.CombinedStatus
		checkRunsResult  *github.ListCheckRunsResults
	)

	// 1. Comments (PR review comments + Issue comments)
	if req.Comments {
		wg.Add(1)
		go func() {
			defer wg.Done()
			prComments, err := f.ReviewComments(context.Background(), key.Owner, key.Repo, key.Number)
			apiCalls.Comments.Add(1)
			if err != nil {
				slog.Warn("Failed to fetch comments for pre-fetch", "pr", key.Number, "repo", key.Repo, "error", err)
				return
			}

			// Store PR review comments only for workflow display (issue comments
			// would cause nil panics in formatComments due to nil DiffHunk)
			auxData.Comments = prComments
			auxData.CommentsCount = len(prComments)

			// Also fetch issue comments for DB cache (GetPRDetails expects
			// both). Without them the cache is left as it is: the review
			// comments alone would drop the conversation from the review view.
			apiCalls.IssueComments.Add(1)
			issueComments, err := f.IssueComments(context.Background(), key.Owner, key.Repo, key.Number)
			if err != nil {
				slog.Warn("Failed to fetch conversation comments; keeping the cached comments", "pr", key.Number, "repo", key.Repo, "error", err)
				return
			}
			allCommentsForDB = combineComments(prComments, issueComments)
		}()
	}

	// 2. CI Status for workflow display (on GitHub, the Actions API)
	if req.CIStatus && pr != nil && pr.Head != nil && pr.Head.Label != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			apiCalls.CIStatus.Add(1)
			ciInfo := f.CIStatus(key.Owner, key.Repo, *pr.Head.Label)
			auxData.CIStatus = &ciInfo
		}()
	}

	// 3. Diff
	if req.Diff {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := context.Background()
			apiCalls.Diff.Add(1)
			diffResp, err := f.Diff(ctx, key.Owner, key.Repo, key.Number)
			if err != nil {
				slog.Warn("Failed to fetch diff for pre-fetch", "pr", key.Number, "repo", key.Repo, "error", err)
				return
			}
			auxData.Diff = diffResp
			auxData.DiffLines = []string{"*** Diff\n", diffResp}
		}()
	}

	// 4. Reviews (for metadata: approved_by, changes_requested_by, etc.)
	if req.Reviews {
		wg.Add(1)
		go func() {
			defer wg.Done()
			apiCalls.Reviews.Add(1)
			reviews, err := f.Reviews(context.Background(), key.Owner, key.Repo, key.Number)
			if err != nil {
				// Nothing gets written to PRReviews when this fails, so the next
				// time the UI opens this PR it logs a "reviews" cache miss.
				slog.Warn("Failed to fetch reviews for pre-fetch, PRReviews cache left unwritten",
					"pr", key.Number, "repo", key.Repo, "error", err)
				return
			}
			if reviews == nil {
				// Nobody has reviewed; nil is for not knowing.
				reviews = []*github.PullRequestReview{}
			}
			ghReviews = reviews
			auxData.Reviews = reviews
		}()
	}

	// 5. Commit Status + Check Runs (for metadata CI status)
	if headSHA != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			apiCalls.CombinedStatus.Add(1)
			status, err := f.CombinedStatus(key.Owner, key.Repo, headSHA)
			if err == nil {
				combinedStatus = status
			}
			apiCalls.CheckRuns.Add(1)
			cr, err := f.CheckRuns(key.Owner, key.Repo, headSHA)
			if err == nil {
				checkRunsResult = cr
			}
		}()
	}

	// 6. Commits
	if req.Commits {
		wg.Add(1)
		go func() {
			defer wg.Done()
			apiCalls.Commits.Add(1)
			commits, err := f.Commits(context.Background(), key.Owner, key.Repo, key.Number)
			if err != nil {
				slog.Warn("Failed to fetch commits for pre-fetch", "pr", key.Number, "error", err)
				return
			}
			ghCommits = commits
		}()
	}

	// 7. Review threads (on GitHub, GraphQL — resolution state has no REST
	// equivalent).
	// Nothing in the workflow filters reads this; it is fetched purely so the
	// review view opens against a warm cache.
	if req.ReviewThreads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			apiCalls.ReviewThreads.Add(1)
			threads, err := f.ReviewThreads(key.Owner, key.Repo, key.Number)
			if err != nil {
				slog.Warn("Failed to fetch review threads for pre-fetch", "pr", key.Number, "repo", key.Repo, "error", err)
				return
			}
			auxData.ReviewThreads = threads
		}()
	}

	// 8. Reactions (who reacted, where the comments above only total up each
	// emoji). Like review threads, only the review view reads these, so
	// nothing else would fill the cache.
	if req.Reactions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			apiCalls.Reactions.Add(1)
			reactions, err := f.Reactions(key.Owner, key.Repo, key.Number)
			if err != nil {
				slog.Warn("Failed to fetch reactions for pre-fetch", "pr", key.Number, "repo", key.Repo, "error", err)
				return
			}
			auxData.Reactions = reactions
		}()
	}

	wg.Wait()

	// Resolved after the wait rather than alongside the fetches above: it reads
	// the reviews one of them just returned.
	if req.Teams {
		auxData.TeamReviews = resolvePRTeamReviews(f, apiCalls, key, pr, knownReviews(key, ghReviews))
	}

	// Persist all fetched data to DB so GetPRDetails finds it cached
	persistPRCacheData(workflowName, key, pr, auxData, allCommentsForDB, ghReviews, ghCommits, combinedStatus, checkRunsResult)

	return auxData
}

// knownReviews is the reviews a fetch returned or, when it failed or wasn't
// asked for them, the cached ones. A PR's metadata and required-team statuses
// worked out without any would say that nobody has approved it.
func knownReviews(key PRKey, fetched []*github.PullRequestReview) []*github.PullRequestReview {
	if fetched != nil {
		return fetched
	}
	cached, _ := loadCachedReviews(config.C().DB, key)
	return cached
}

// convertIssueToPRComment converts a github.IssueComment to a PullRequestComment
// for unified storage in the DB cache.
func convertIssueToPRComment(ic *github.IssueComment) *github.PullRequestComment {
	return &github.PullRequestComment{
		ID:        ic.ID,
		Body:      ic.Body,
		User:      ic.User,
		CreatedAt: ic.CreatedAt,
		UpdatedAt: ic.UpdatedAt,
		URL:       ic.URL,
		HTMLURL:   ic.HTMLURL,
	}
}

// persistPRCacheData stores all pre-fetched PR data to the DB cache
// so that server.GetPRDetails can use it without making API calls.
//
// Every cache field that lands is recorded in WorkflowActionLog together with
// the workflow name and head SHA. A field that was requested but failed to
// fetch (or failed to write) is deliberately absent from that list, which is
// what makes the log useful when explaining a later cache miss.
func persistPRCacheData(workflowName string, key PRKey, pr *github.PullRequest,
	auxData *PRAuxData,
	allComments []*github.PullRequestComment,
	reviews []*github.PullRequestReview,
	commits []*github.RepositoryCommit,
	combinedStatus *github.CombinedStatus,
	checkRuns *github.ListCheckRunsResults) {

	db := config.C().DB
	var written []string

	// 1. Comments
	if allComments != nil {
		if j, err := json.Marshal(allComments); err == nil {
			if err := db.UpsertPRComments(key.Number, key.Repo, string(j)); err != nil {
				slog.Error("Failed to cache PR comments", "pr", key.Number, "repo", key.Repo, "error", err)
			} else {
				written = append(written, "comments")
			}
		}
	}

	// 2. Diff + SHA
	if auxData.Diff != "" {
		if err := db.UpsertPullRequest(key.Number, key.Repo, auxData.HeadSHA, auxData.BaseSHA, auxData.Diff); err != nil {
			slog.Error("Failed to cache PR diff", "pr", key.Number, "repo", key.Repo, "error", err)
		} else {
			written = append(written, "diff")
		}
	} else if auxData.HeadSHA != "" {
		// Store SHA even without diff so GetPRDetails can look up CI status
		if err := db.UpsertPullRequest(key.Number, key.Repo, auxData.HeadSHA, auxData.BaseSHA, ""); err != nil {
			slog.Error("Failed to cache PR SHA", "pr", key.Number, "repo", key.Repo, "error", err)
		} else {
			written = append(written, "sha")
		}
	}

	// 3. Reviews (stored in same JSON format as server.ReviewJSON)
	if reviews != nil {
		if err := cacheReviews(db, key, reviews); err != nil {
			slog.Error("Failed to cache PR reviews", "pr", key.Number, "repo", key.Repo, "error", err)
		} else {
			written = append(written, "reviews")
		}
	}

	// 4. CI Status (commit status + check runs, same format as server.CombinedPRStatus)
	if (combinedStatus != nil || checkRuns != nil) && auxData.HeadSHA != "" {
		if err := cacheCI(db, key, auxData.HeadSHA, combinedStatus, checkRuns); err != nil {
			slog.Error("Failed to cache CI status", "pr", key.Number, "repo", key.Repo, "error", err)
		} else {
			written = append(written, "ci_status")
		}
	}

	// 5. Requested Reviewers (from PR object, no extra API call needed)
	if pr != nil {
		if err := cacheRequestedReviewers(db, key, pr); err != nil {
			slog.Error("Failed to cache requested reviewers", "pr", key.Number, "repo", key.Repo, "error", err)
		} else {
			written = append(written, "requested_reviewers")
		}
	}

	// 6. Commits (stored in same JSON format as server.CommitJSON)
	if commits != nil {
		var cms []cachedCommit
		for _, c := range commits {
			commit := cachedCommit{
				SHA:     c.GetSHA(),
				Message: c.Commit.GetMessage(),
				Author:  c.Commit.Author.GetName(),
				Date:    c.Commit.Author.GetDate().Format(time.RFC3339),
				URL:     c.GetHTMLURL(),
				Parents: git_tools.ParentSHAs(c),
			}
			if committed := c.Commit.GetCommitter().GetDate(); !committed.IsZero() {
				commit.CommittedAt = committed.Format(time.RFC3339)
			}
			cms = append(cms, commit)
		}
		if j, err := json.Marshal(cms); err == nil {
			if err := db.UpsertPRCommits(key.Number, key.Repo, string(j)); err != nil {
				slog.Error("Failed to cache PR commits", "pr", key.Number, "repo", key.Repo, "error", err)
			} else {
				written = append(written, "commits")
			}
		}
	}

	// 6b. Review threads (resolution state; same JSON shape GetPRReviewThreads
	// reads). Nil means the fetch was not requested or failed, in which case the
	// previously cached row is left alone rather than being blanked.
	if auxData.ReviewThreads != nil {
		if j, err := json.Marshal(auxData.ReviewThreads); err == nil {
			if err := db.UpsertPRReviewThreads(key.Number, key.Repo, string(j)); err != nil {
				slog.Error("Failed to cache PR review threads", "pr", key.Number, "repo", key.Repo, "error", err)
			} else {
				written = append(written, "review_threads")
			}
		}
	}

	// 6c. Required-team review status (what the review list's rows show). Nil
	// means the resolution was not requested or could not be completed, so the
	// previously cached row stands rather than being blanked.
	if auxData.TeamReviews != nil {
		asOf := ""
		if pr != nil && reviews != nil {
			asOf = timestampString(pr.UpdatedAt)
		}
		if j, err := json.Marshal(auxData.TeamReviews); err == nil {
			if err := db.UpsertPRTeamReviews(key.Number, key.Repo, string(j), asOf); err != nil {
				slog.Error("Failed to cache PR team reviews", "pr", key.Number, "repo", key.Repo, "error", err)
			} else {
				written = append(written, "team_reviews")
			}
		}
	}

	// 6d. Reactions (who reacted to each comment and review; same JSON shape
	// GetPRReactions reads). Nil means the fetch was not requested or failed,
	// so the cached row stands rather than being blanked.
	if auxData.Reactions != nil {
		if j, err := json.Marshal(auxData.Reactions); err == nil {
			if err := db.UpsertPRReactions(key.Number, key.Repo, string(j)); err != nil {
				slog.Error("Failed to cache PR reactions", "pr", key.Number, "repo", key.Repo, "error", err)
			} else {
				written = append(written, "reactions")
			}
		}
	}

	// 7. PR Metadata (constructed from PR object + fetched data)
	if pr != nil {
		if buildAndCacheMetadata(db, key, pr, knownReviews(key, reviews), combinedStatus, checkRuns) {
			written = append(written, "metadata")
		}
	}

	logWorkflowAction(database.WorkflowAction{
		WorkflowName:  workflowName,
		Action:        database.WorkflowActionCacheWrite,
		Owner:         key.Owner,
		Repo:          key.Repo,
		PRNumber:      key.Number,
		SHA:           auxData.HeadSHA,
		FieldsWritten: written,
		Detail:        describeAuxRequest(auxData, written),
	})
}

// cachedReview is a review as the PRReviews cache stores it — the JSON shape
// server.ReviewJSON reads.
type cachedReview struct {
	ID          int64     `json:"id"`
	User        string    `json:"user"`
	Body        string    `json:"body"`
	State       string    `json:"state"`
	SubmittedAt time.Time `json:"submitted_at"`
	HTMLURL     string    `json:"html_url"`
	// CommitID is the commit the review was submitted against, which the
	// since-last-review filtered diff starts from (filtereddiff).
	CommitID string `json:"commit_id,omitempty"`
}

// cachedCommit is a commit as the PRCommits cache stores it — the JSON shape
// server.CommitJSON reads, plus CommittedAt, which only the workflow layer
// reads (see latestCachedCommitTime). Date is when the commit was authored,
// which a rebase leaves alone; CommittedAt moves with it.
type cachedCommit struct {
	SHA         string   `json:"sha"`
	Message     string   `json:"message"`
	Author      string   `json:"author"`
	Date        string   `json:"date"`
	URL         string   `json:"url"`
	CommittedAt string   `json:"committed_at,omitempty"`
	Parents     []string `json:"parents,omitempty"`
}

// cachedCIRow is a commit's CI as the CIStatus cache stores it — the JSON shape
// server.CombinedPRStatus reads.
type cachedCIRow struct {
	Status    *github.CombinedStatus       `json:"status"`
	CheckRuns *github.ListCheckRunsResults `json:"check_runs"`
}

// cacheReviews writes a PR's whole review list to the PRReviews cache.
func cacheReviews(db *database.DB, key PRKey, reviews []*github.PullRequestReview) error {
	// Start from an empty (non-nil) slice so a PR with no reviews caches as
	// "[]" rather than "null". Readers unmarshal "null" back into a nil
	// slice, which is indistinguishable from "not loaded yet".
	rvs := []cachedReview{}
	for _, r := range reviews {
		var submittedAt time.Time
		if r.SubmittedAt != nil {
			submittedAt = r.SubmittedAt.Time
		}
		rvs = append(rvs, cachedReview{
			ID:          r.GetID(),
			User:        r.User.GetLogin(),
			Body:        r.GetBody(),
			State:       r.GetState(),
			SubmittedAt: submittedAt,
			HTMLURL:     r.GetHTMLURL(),
			CommitID:    r.GetCommitID(),
		})
	}
	j, err := json.Marshal(rvs)
	if err != nil {
		return err
	}
	return db.UpsertPRReviews(key.Number, key.Repo, string(j))
}

// cacheCI writes a commit's statuses and check runs to the CIStatus cache.
func cacheCI(db *database.DB, key PRKey, sha string, status *github.CombinedStatus, checkRuns *github.ListCheckRunsResults) error {
	j, err := json.Marshal(cachedCIRow{Status: status, CheckRuns: checkRuns})
	if err != nil {
		return err
	}
	return db.UpsertCIStatus(key.Number, key.Repo, sha, string(j))
}

// cacheRequestedReviewers writes who the PR object says is still asked to
// review it to the RequestedReviewers cache.
func cacheRequestedReviewers(db *database.DB, key PRKey, pr *github.PullRequest) error {
	reviewers := &github.Reviewers{
		Users: pr.RequestedReviewers,
		Teams: pr.RequestedTeams,
	}
	j, err := json.Marshal(reviewers)
	if err != nil {
		return err
	}
	return db.UpsertRequestedReviewers(key.Number, key.Repo, string(j))
}

// describeAuxRequest notes anything worth knowing about a cache write beyond
// the field list, so a later cache-miss report can say *why* a field is absent
// rather than only that it is.
func describeAuxRequest(auxData *PRAuxData, written []string) string {
	if len(written) == 0 {
		return "no cache fields written (all requested fetches failed or returned nothing)"
	}
	if auxData.HeadSHA == "" {
		return "head SHA unknown; SHA-keyed caches (diff, CI status) could not be written"
	}
	return ""
}

// logWorkflowAction records one workflow action, downgrading failures to a warn:
// the log is diagnostic, and losing a row must never fail a workflow cycle.
func logWorkflowAction(action database.WorkflowAction) {
	db := config.C().DB
	if db == nil {
		return
	}
	if _, err := db.LogWorkflowAction(action); err != nil {
		slog.Warn("Failed to record workflow action",
			"workflow", action.WorkflowName, "action", action.Action,
			"pr", action.PRNumber, "repo", action.Repo, "error", err)
	}
}

// buildAndCacheMetadata constructs a PRMetadata-compatible JSON from the PR object
// and fetched review/CI data, then stores it in the metadata cache. It reports
// whether the metadata row was actually written, so the caller can log the
// field as written only when it landed.
func buildAndCacheMetadata(db *database.DB, key PRKey,
	pr *github.PullRequest,
	reviews []*github.PullRequestReview,
	combinedStatus *github.CombinedStatus,
	checkRuns *github.ListCheckRunsResults) bool {

	// Labels
	labels := []string{}
	for _, l := range pr.Labels {
		labels = append(labels, l.GetName())
	}

	// Assignees
	assignees := []string{}
	for _, u := range pr.Assignees {
		assignees = append(assignees, u.GetLogin())
	}

	// Requested Reviewers
	reviewerLogins := []string{}
	for _, r := range pr.RequestedReviewers {
		reviewerLogins = append(reviewerLogins, r.GetLogin())
	}
	teamLogins := []string{}
	for _, t := range pr.RequestedTeams {
		teamLogins = append(teamLogins, t.GetName())
	}

	// Process reviews for approval state
	approvedBy := []string{}
	changesRequestedBy := []string{}
	commentedBy := []string{}
	latestReviewState := make(map[string]string)
	for _, r := range reviews {
		latestReviewState[r.User.GetLogin()] = r.GetState()
	}
	for user, state := range latestReviewState {
		switch state {
		case "APPROVED":
			approvedBy = append(approvedBy, user)
		case "CHANGES_REQUESTED":
			changesRequestedBy = append(changesRequestedBy, user)
		case "COMMENTED":
			commentedBy = append(commentedBy, user)
		}
	}

	ciStatus, ciFailures := ciSummary(combinedStatus, checkRuns)

	milestone := ""
	if pr.Milestone != nil {
		milestone = pr.Milestone.GetTitle()
	}

	// WorktreePath from DB if it exists
	worktreePath, _ := db.GetWorktree(key.Number, key.Repo, key.Owner)

	// Look up existing release status from DB so it's preserved in the metadata cache
	existingReleaseStatus, _ := db.GetReleaseStatus(key.Owner, key.Repo, key.Number)

	// Construct metadata matching server.PRMetadata JSON field names
	metadata := struct {
		Number             int      `json:"number"`
		Title              string   `json:"title"`
		Author             string   `json:"author"`
		BaseRef            string   `json:"base_ref"`
		HeadRef            string   `json:"head_ref"`
		State              string   `json:"state"`
		Milestone          string   `json:"milestone"`
		Labels             []string `json:"labels"`
		Assignees          []string `json:"assignees"`
		Reviewers          []string `json:"reviewers"`
		RequestedTeams     []string `json:"requested_teams"`
		ApprovedBy         []string `json:"approved_by"`
		ChangesRequestedBy []string `json:"changes_requested_by"`
		CommentedBy        []string `json:"commented_by"`
		Draft              bool     `json:"draft"`
		CIStatus           string   `json:"ci_status"`
		CIFailures         []string `json:"ci_failures"`
		Body               string   `json:"body"`
		URL                string   `json:"url"`
		WorktreePath       string   `json:"worktree_path"`
		ReleaseStatus      string   `json:"release_status"`
		CreatedAt          string   `json:"created_at,omitempty"`
		MergedAt           string   `json:"merged_at,omitempty"`
		ClosedAt           string   `json:"closed_at,omitempty"`
		MergedBy           string   `json:"merged_by,omitempty"`
	}{
		Number:             pr.GetNumber(),
		Title:              pr.GetTitle(),
		Author:             pr.User.GetLogin(),
		BaseRef:            pr.Base.GetRef(),
		HeadRef:            pr.Head.GetRef(),
		State:              pr.GetState(),
		Milestone:          milestone,
		Labels:             labels,
		Assignees:          assignees,
		Reviewers:          reviewerLogins,
		RequestedTeams:     teamLogins,
		ApprovedBy:         approvedBy,
		ChangesRequestedBy: changesRequestedBy,
		CommentedBy:        commentedBy,
		Draft:              pr.GetDraft(),
		CIStatus:           ciStatus,
		CIFailures:         ciFailures,
		Body:               pr.GetBody(),
		URL:                pr.GetHTMLURL(),
		WorktreePath:       worktreePath,
		ReleaseStatus:      existingReleaseStatus,
		CreatedAt:          timestampString(pr.CreatedAt),
		MergedAt:           timestampString(pr.MergedAt),
		ClosedAt:           timestampString(pr.ClosedAt),
		MergedBy:           pr.GetMergedBy().GetLogin(),
	}

	metadataWritten := false
	if j, err := json.Marshal(metadata); err == nil {
		if err := db.UpsertPRMetadataCache(key.Owner, key.Repo, key.Number, string(j)); err != nil {
			slog.Error("Failed to cache PR metadata", "pr", key.Number, "repo", key.Repo, "error", err)
		} else {
			metadataWritten = true
		}
	}

	// Run release check for closed PRs
	if pr.GetState() == "closed" {
		repoFullName := fmt.Sprintf("%s/%s", key.Owner, key.Repo)
		releaseCheckCmd := config.C().GetReleaseCheckCommand(repoFullName)
		if releaseCheckCmd != "" {
			mergeCommitSHA := pr.GetMergeCommitSHA()
			if mergeCommitSHA != "" {
				status, err := GetReleaseStatus(releaseCheckCmd, key.Owner, key.Repo, mergeCommitSHA)
				if err != nil {
					slog.Warn("Release check failed", "pr", key.Number, "repo", repoFullName, "error", err)
				} else {
					slog.Debug("Release check result", "pr", key.Number, "repo", repoFullName, "status", status)
					if err := db.UpsertReleaseStatus(key.Owner, key.Repo, key.Number, status); err != nil {
						slog.Error("Failed to store release status", "pr", key.Number, "repo", key.Repo, "error", err)
					}
				}
			}
		}
	}

	return metadataWritten
}

// timestampString is a GitHub timestamp as RFC 3339, or "" when there is none,
// as server.PRMetadata keeps them.
func timestampString(t *github.Timestamp) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// ciSummary is the metadata's CI status line — "failure (3/5 checks passed)",
// the format GetPRDetails writes — and the checks that failed. Both are empty
// when there is nothing to summarize.
func ciSummary(combinedStatus *github.CombinedStatus, checkRuns *github.ListCheckRunsResults) (string, []string) {
	if combinedStatus == nil && checkRuns == nil {
		return "", nil
	}
	var ciFailures []string
	total := 0
	success := 0
	overallState := "success"
	if combinedStatus != nil {
		if combinedStatus.GetState() != "success" && combinedStatus.GetState() != "" {
			overallState = combinedStatus.GetState()
		}
		total += combinedStatus.GetTotalCount()
		for _, s := range combinedStatus.Statuses {
			if s.GetState() == "success" {
				success++
			} else if s.GetState() == "failure" {
				ciFailures = append(ciFailures, fmt.Sprintf("%s: %s", s.GetContext(), s.GetDescription()))
			}
		}
	}
	if checkRuns != nil {
		total += checkRuns.GetTotal()
		for _, cr := range checkRuns.CheckRuns {
			if cr.GetConclusion() == "success" {
				success++
			} else if cr.GetConclusion() != "" && cr.GetConclusion() != "neutral" && cr.GetConclusion() != "skipped" {
				overallState = "failure"
				ciFailures = append(ciFailures, fmt.Sprintf("%s: %s", cr.GetName(), cr.GetConclusion()))
			}
		}
	}
	if total == 0 && overallState == "success" {
		overallState = "pending"
	}
	return fmt.Sprintf("%s (%d/%d checks passed)", overallState, success, total), ciFailures
}
