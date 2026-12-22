package workflows

import (
	"crs/config"
	"crs/database"
	"crs/forge"
	"crs/git_tools"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/go-github/v74/github"
)

// A delivery can change which sections a PR belongs in, not only what its rows
// say: a review I submit clears my review request, which takes the PR out of
// "Review Requested"; a reply to my thread puts it into "Waiting on me". A
// cycle would catch up when it next lists PRs, but with webhooks on there is
// no need to wait: after a delivery is applied, the PR is checked against each
// workflow again, from the caches the delivery just updated, and its section
// rows are added, updated or dropped to match.
//
// That check runs only while webhooks are trusted for the PR (webhookHandles)
// and its caches hold its current head (cacheServes), which is what lets the
// filters and the row's details be worked out without asking GitHub. It waits
// for any cycle in progress to finish writing sections first (membershipMu),
// so a cycle working from a listing older than the delivery can't undo it.

// membershipMu is held by a cycle from the start of its run until its section
// changes are written and pruned, and by each round of re-evaluation.
var membershipMu sync.Mutex

// WaitForSectionWrites waits for no cycle to be writing sections: it returns
// true at once when none is running, else when the running one has written
// and pruned them, or false once limit has passed first. A PR's post-update
// hooks run mid-cycle, before the cycle writes the PR into its sections, so
// the server calls this before deciding how to run a plugin that a section
// the PR may be joining always runs (see server.RunPluginsForce): it then
// runs once, as the section's run, rather than automatically and again for
// the section.
func WaitForSectionWrites(limit time.Duration) bool {
	if membershipMu.TryLock() {
		membershipMu.Unlock()
		return true
	}
	done := make(chan struct{})
	go func() {
		membershipMu.Lock()
		membershipMu.Unlock() //nolint:staticcheck // only waiting for the holder
		close(done)
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// membership is a workflow's verdict on whether a PR belongs in its section.
type membership int

const (
	// memberUnknown: the PR alone can't tell — a Jira epic, or a team lookup
	// that failed. The section is left as it is.
	memberUnknown membership = iota
	memberYes
	memberNo
)

// sectionMember is a workflow that can judge, from a PR alone, whether the PR
// belongs in its section — the way its Run would if its listing turned up just
// that PR. listed says whether the workflow lists the PR now. Both a webhook
// delivery's re-evaluation and the reprocess after a submitted review
// (reprocess.go) ask it, through syncSections.
type sectionMember interface {
	Workflow
	membershipOf(pr *github.PullRequest, listed bool) membership
	includesDiff() bool
	ShouldNotify() bool
}

func (w SyncReviewRequestsWorkflow) membershipOf(pr *github.PullRequest, _ bool) membership {
	repo := pr.GetBase().GetRepo()
	for _, req := range w.GetPRRequirements() {
		if strings.EqualFold(req.Owner, repo.GetOwner().GetLogin()) && strings.EqualFold(req.Repo, repo.GetName()) &&
			prStateMatches(req.State, pr) {
			return filtersMembership(pr, w.Filters)
		}
	}
	// Not a repository and state this workflow lists.
	return memberNo
}

func (w SyncReviewRequestsWorkflow) includesDiff() bool { return w.IncludeDiff }

func (w SearchWorkflow) membershipOf(pr *github.PullRequest, _ bool) membership {
	login := strings.TrimSpace(w.Login)
	if login == "" {
		return memberUnknown
	}
	// Both searches are for open PRs.
	if pr.GetState() != "open" {
		return memberNo
	}
	switch w.Mode {
	case ModeReviewRequested:
		// The search is what admits a PR here; ask what it asks.
		if verdict := reviewRequestedOf(pr, login); verdict != memberYes {
			return verdict
		}
	case ModeWaitingOnMe:
		// Its filter decides on its own: every PR it lets through is one
		// the searches would have found (see candidateRefs).
	default:
		return memberUnknown
	}
	return filtersMembership(pr, w.filters(login))
}

func (w SearchWorkflow) includesDiff() bool { return w.IncludeDiff }

// A project list's PRs are the ones its Jira epics link, which a PR can't
// say: one it lists is kept while it passes the filters and dropped when it
// stops, and one it doesn't is left for the next cycle's Jira lookup.
func (w ProjectListWorkflow) membershipOf(pr *github.PullRequest, listed bool) membership {
	if filtersMembership(pr, w.Filters) == memberNo {
		return memberNo
	}
	if listed {
		return memberYes
	}
	return memberUnknown
}

func (w ProjectListWorkflow) includesDiff() bool { return w.IncludeDiff }

// prStateMatches reports whether pr is in the state a workflow lists PRs in.
func prStateMatches(state string, pr *github.PullRequest) bool {
	return state == "all" || pr.GetState() == state
}

func filtersMembership(pr *github.PullRequest, filters []git_tools.PRFilter) membership {
	if len(git_tools.ApplyPRFilters([]*github.PullRequest{pr}, filters)) == 0 {
		return memberNo
	}
	return memberYes
}

// reviewRequestedOf reports whether pr's review is requested of login,
// personally or through one of their teams — what ReviewRequestedRefs'
// searches find.
func reviewRequestedOf(pr *github.PullRequest, login string) membership {
	if userInRequestedReviewers(pr, login) {
		return memberYes
	}
	if len(pr.RequestedTeams) == 0 {
		return memberNo
	}
	mine := forge.ForPR(pr).MyTeamRefs()
	if mine == nil {
		// The lookup failed; nil is never what it returns for no teams.
		return memberUnknown
	}
	owner := pr.GetBase().GetRepo().GetOwner().GetLogin()
	for _, team := range pr.RequestedTeams {
		org := team.GetOrganization().GetLogin()
		if org == "" {
			org = owner
		}
		key := org + "/" + team.GetSlug()
		if slices.ContainsFunc(mine, func(ref string) bool { return strings.EqualFold(ref, key) }) {
			return memberYes
		}
	}
	return memberNo
}

// activeWorkflows is the manager's current workflows, as of its last config
// load.
var activeWorkflows atomic.Pointer[[]Workflow]

func setActiveWorkflows(workflows []Workflow) {
	snapshot := slices.Clone(workflows)
	activeWorkflows.Store(&snapshot)
}

func activeWorkflowsSnapshot() []Workflow {
	if p := activeWorkflows.Load(); p != nil {
		return *p
	}
	return nil
}

// rememberedPRs holds the latest PR object seen for each PR, from a cycle's
// listing or a delivery, for re-evaluating PRs after a delivery that carries
// none — a conversation comment, a check run, a commit status.
var rememberedPRs sync.Map // rememberedKey -> rememberedPR

type rememberedPR struct {
	pr *github.PullRequest
	at time.Time
}

// rememberedKey ignores case: a cycle keys PRs by the repository as the config
// spells it, a delivery as GitHub does.
func rememberedKey(key PRKey) PRKey {
	return PRKey{Owner: strings.ToLower(key.Owner), Repo: strings.ToLower(key.Repo), Number: key.Number}
}

// rememberPR records pr as the latest seen for key, unless what is held
// already is newer — a listing taken at the start of a cycle can arrive after
// a delivery that came in while it ran.
func rememberPR(key PRKey, pr *github.PullRequest) {
	if pr == nil {
		return
	}
	k := rememberedKey(key)
	if v, ok := rememberedPRs.Load(k); ok {
		held := v.(rememberedPR).pr
		if held.UpdatedAt != nil && pr.UpdatedAt != nil && held.UpdatedAt.After(pr.UpdatedAt.Time) {
			pr = held
		}
	}
	rememberedPRs.Store(k, rememberedPR{pr: pr, at: time.Now()})
}

func rememberedPRFor(key PRKey) *github.PullRequest {
	if v, ok := rememberedPRs.Load(rememberedKey(key)); ok {
		return v.(rememberedPR).pr
	}
	return nil
}

// pruneRememberedPRs forgets the PRs no listing or delivery has mentioned
// since before.
func pruneRememberedPRs(before time.Time) {
	rememberedPRs.Range(func(k, v any) bool {
		if v.(rememberedPR).at.Before(before) {
			rememberedPRs.Delete(k)
		}
		return true
	})
}

// reevaluations is the PRs waiting to be re-evaluated. Deliveries arrive in
// bursts — a push sets off a check run delivery per check — so a PR waiting
// already is re-evaluated once.
var reevaluations struct {
	mu      sync.Mutex
	pending map[PRKey]struct{}
}

// reevaluationWake tells runReevaluations there is work.
var reevaluationWake = make(chan struct{}, 1)

// scheduleReevaluation queues key to be checked against the workflows again.
// Whether webhooks are trusted for it is decided when the check runs, not now:
// a delivery that lands while a cycle refreshes everything — when they aren't
// — is checked once that cycle has finished and they are again. Without that,
// a server set to refresh everything every cycle would lose every delivery
// that arrived mid-cycle.
func scheduleReevaluation(key PRKey) {
	reevaluations.mu.Lock()
	if reevaluations.pending == nil {
		reevaluations.pending = map[PRKey]struct{}{}
	}
	reevaluations.pending[key] = struct{}{}
	reevaluations.mu.Unlock()
	select {
	case reevaluationWake <- struct{}{}:
	default:
	}
}

// runReevaluations works through the queue whenever something is added to it.
func runReevaluations() {
	for range reevaluationWake {
		drainReevaluations()
	}
}

// drainReevaluations re-evaluates every PR waiting, once no cycle is writing
// sections.
func drainReevaluations() {
	membershipMu.Lock()
	defer membershipMu.Unlock()
	reevaluations.mu.Lock()
	pending := reevaluations.pending
	reevaluations.pending = nil
	reevaluations.mu.Unlock()

	// Each PR is judged as most recently seen — by this delivery, a later one,
	// or the listing of a cycle that ran while it waited — so a check that
	// waited out a cycle can't put back what the cycle's newer listing changed.
	db := config.C().DB
	for key := range pending {
		if pr := rememberedPRFor(key); pr != nil {
			reevaluateMembershipSafely(db, key, pr)
		}
	}
}

// reevaluateMembershipSafely keeps a panic on one PR from taking the worker
// down with it.
func reevaluateMembershipSafely(db *database.DB, key PRKey, pr *github.PullRequest) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("Panic re-evaluating a PR's sections after a webhook", "pr", key.Number, "repo", key.Repo, "panic", p)
		}
	}()
	reevaluateMembership(db, key, pr)
}

// reevaluateMembership checks pr against every workflow, from the caches a
// delivery just updated, and brings its section rows in line (syncSections).
// A client is then told the rows changed (ChangeSections), so a review list on
// screen can fetch them again. The caller holds membershipMu.
func reevaluateMembership(db *database.DB, key PRKey, pr *github.PullRequest) {
	if db == nil || !webhookHandles(key) || !cacheServes(db, key, pr) || pr.Number == nil {
		return
	}
	workflows := activeWorkflowsSnapshot()
	if len(workflows) == 0 {
		return
	}

	workflows = append(slices.Clone(workflows), sectionPRsWorkflows(config.C())...)

	// The filters and Details() read the aux store, as they do in a cycle.
	store := NewAuxDataStore()
	store.Set(key, loadCachedAuxData(db, key, pr, AuxDataRequirement{Diff: true}))
	SetCurrentAuxDataStore(store)
	defer SetCurrentAuxDataStore(nil)

	result := syncSections(db, workflows, key, pr, "webhook")
	webhookActivity.sectionAdds.Add(int64(result.added))
	webhookActivity.sectionDrops.Add(int64(result.dropped))
	if result.changed {
		notifyPRChanged(PRChange{
			Key:     key,
			Event:   ChangeSections,
			Changes: []string{ChangeSections},
			HeadSHA: pr.GetHead().GetSHA(),
		})
	}
}

// sectionSync is what syncSections did to a PR's section rows.
type sectionSync struct {
	// added and dropped count the sections the PR joined and left. Several
	// workflows can write into one section, so a workflow claiming a row
	// another already holds joins nothing, and one releasing a row another
	// still holds leaves nothing.
	added, dropped int
	// changed: any row was written or removed, rewrites and claims included.
	changed bool
}

// syncSections checks pr against every workflow and brings its section rows
// in line: added where it now belongs, rewritten — details included — where it
// still does, and released where it no longer does; a row no workflow claims
// any more is pruned. source says what prompted it ("webhook", "review
// submitted", "added to the section"), for the logs and the workflow action log.
//
// Every workflow is judged before anything is written, as in a cycle, so
// workflows sharing a section all see it as it was: two that both take a new
// PR in both claim it, with one notification (notifyOncePerRow), and one
// dropping a PR another still lists only gives up its own claim.
//
// The caller holds membershipMu, so no cycle is writing sections meanwhile,
// and has put pr's aux data in the current aux store, which the filters and
// Details() read.
func syncSections(db *database.DB, workflows []Workflow, key PRKey, pr *github.PullRequest, source string) sectionSync {
	var result sectionSync
	if db == nil || pr == nil || pr.Number == nil {
		return result
	}
	fullName := pr.GetBase().GetRepo().GetFullName()
	if fullName == "" {
		return result
	}
	identifier := fmt.Sprintf("%s-%d", fullName, pr.GetNumber())
	prName := fmt.Sprintf("%s#%d", fullName, pr.GetNumber())

	// The sections these workflows write into, each once, and which of them
	// hold the PR now.
	var sectionNames []string
	for _, wf := range workflows {
		if _, ok := wf.(sectionMember); ok && !slices.Contains(sectionNames, wf.GetOrgSectionName()) {
			sectionNames = append(sectionNames, wf.GetOrgSectionName())
		}
	}
	before := sectionsHolding(db, sectionNames, identifier)

	ttl := time.Now().Add(2 * time.Hour).Unix()
	prForge := key.Forge().ID()
	var writes, releases []*FileChanges
	for _, wf := range workflows {
		member, ok := wf.(sectionMember)
		if !ok {
			continue
		}
		section, err := db.GetSection(wf.GetOrgSectionName())
		if err != nil {
			section = nil
		}
		var item *database.Item
		if section != nil {
			item, _ = db.GetItem(section.ID, identifier)
		}
		listed := item != nil && slices.Contains(item.GetWorkflows(), wf.GetName())

		verdict := member.membershipOf(pr, listed)
		// A workflow on another forge never lists this PR, whatever its
		// filters would say of it. Two names for one service (two forges of
		// kind github, say) are the same forge here: a search on either finds
		// the PR. A PR put into the section by name is there whichever forge it
		// is on.
		if _, byName := wf.(SectionPRsWorkflow); !byName && !forge.Same(workflowForgeID(wf), prForge) {
			verdict = memberNo
		}

		switch {
		case verdict == memberNo && listed:
			// Only this workflow's claim goes; the row stays while another
			// workflow writing into the section still claims it.
			releases = append(releases, &FileChanges{
				ChangeType:   "Delete",
				Identifier:   item.Identifier,
				Status:       item.Status,
				Title:        item.Title,
				SectionID:    section.ID,
				SectionName:  section.SectionName,
				WorkflowName: wf.GetName(),
				HeadSHA:      pr.GetHead().GetSHA(),
			})

		case verdict == memberYes:
			if section == nil {
				// The workflow hasn't run since it was configured.
				sectionName := wf.GetOrgSectionName()
				section, err = db.GetOrCreateSection(sectionName, config.C().SectionPriority[sectionName])
				if err != nil {
					slog.Error("Error creating a section for a PR that belongs in it", "section", sectionName, "workflow", wf.GetName(), "error", err)
					continue
				}
			}
			change := SyncTODOToSectionDB(db, wf.GetName(), pr, section, member.includesDiff())
			if change.ChangeType == "No Change" {
				continue
			}
			change.TTL = ttl
			change.NotifyOnAdd = member.ShouldNotify()
			writes = append(writes, &change)
		}
	}

	notifyOncePerRow(writes)
	for _, change := range writes {
		applyChange(SerializedFileChange{FileChange: change, Lines: change.GetLines(2)}, source+": matches the workflow")
	}
	for _, change := range releases {
		applyChange(SerializedFileChange{FileChange: change}, source+": no longer matches the workflow")
		slog.Debug("A workflow released its claim on a PR", "source", source, "pr", prName, "section", change.SectionName, "workflow", change.WorkflowName)
	}
	result.changed = len(writes) > 0 || len(releases) > 0

	after := sectionsHolding(db, sectionNames, identifier)
	for _, name := range sectionNames {
		switch {
		case after[name] && !before[name]:
			result.added++
			slog.Info("Put a PR into a section", "source", source, "pr", prName, "section", name)
		case before[name] && !after[name]:
			result.dropped++
			slog.Info("Took a PR out of a section", "source", source, "pr", prName, "section", name)
		}
	}
	if result.dropped > 0 {
		pruneOrphanedItems()
	}
	return result
}

// sectionsHolding reports which of the named sections hold identifier: have
// its row with some workflow still claiming it, which is what the prune keeps.
func sectionsHolding(db *database.DB, sectionNames []string, identifier string) map[string]bool {
	held := map[string]bool{}
	for _, name := range sectionNames {
		section, err := db.GetSection(name)
		if err != nil || section == nil {
			continue
		}
		if item, err := db.GetItem(section.ID, identifier); err == nil && item != nil && len(item.GetWorkflows()) > 0 {
			held[name] = true
		}
	}
	return held
}
