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
//
// On a hosted server one delivery serves every dashboard the cycles do: the
// workflows checked are the last cycle's run set — the config file's, on the
// server's own dashboard, and those of every user active then, each on its
// user's — and each judges the PR as its own run would, by its own login. An
// idle user's dashboard is left to their next cycle, as it is by the cycles.

// membershipMu is held by a cycle from the start of its run until its section
// changes are written and pruned, and by each round of re-evaluation.
var membershipMu sync.Mutex

// membership is a workflow's verdict on whether a PR belongs in its section.
type membership int

const (
	// memberUnknown: the PR alone can't tell — a Jira epic, or a team lookup
	// that failed. The section is left as it is.
	memberUnknown membership = iota
	memberYes
	memberNo
)

// webhookMember is a workflow that can judge, from a PR alone, whether the PR
// belongs in its section — the way its Run would if its listing turned up just
// that PR.
type webhookMember interface {
	Workflow
	webhookMembership(pr *github.PullRequest) membership
	includesDiff() bool
	ShouldNotify() bool
}

func (w SyncReviewRequestsWorkflow) webhookMembership(pr *github.PullRequest) membership {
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

func (w SearchWorkflow) webhookMembership(pr *github.PullRequest) membership {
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
		if verdict := reviewRequestedOf(pr, login, w.searchesTokenTeams()); verdict != memberYes {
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

// A project list's PRs are the ones its Jira epic links, which a PR can't
// say; only its filters can be applied again, to drop one that fails them.
func (w ProjectListWorkflow) webhookMembership(pr *github.PullRequest) membership {
	if filtersMembership(pr, w.Filters) == memberNo {
		return memberNo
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

// reviewRequestedOf reports whether pr's review is requested of login: by
// name, or with tokenTeams through one of the token's teams — what the
// workflow's own searches find (SearchWorkflow.searchesTokenTeams).
func reviewRequestedOf(pr *github.PullRequest, login string, tokenTeams bool) membership {
	if userInRequestedReviewers(pr, login) {
		return memberYes
	}
	if !tokenTeams || len(pr.RequestedTeams) == 0 {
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

// activeWorkflows is the run set of the manager's latest cycle (RunSet): the
// config file's workflows and those of every user active when it began. It
// is replaced at the start of each cycle, so a user who registers, changes
// their workflows or comes back between cycles is followed from the next one
// — which is also when their sections are created and filled — and a user who
// goes idle is followed until then. Deletions don't wait: see
// followedWorkflows.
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

// followedWorkflows is the run set a round of re-evaluation works from: the
// snapshot less each user workflow that is no longer stored as it was — its
// user deleted since, by an administrator or by the retention sweep that ends
// a cycle, or the workflow removed, renamed or pointed at another section.
// Their rows are released when the next cycle ends; until then a delivery
// must not add to them. The server's own workflows are followed as they are,
// as they always were. Should the users fail to load, theirs are left out of
// this round rather than followed blind.
func followedWorkflows(db *database.DB, snapshot []Workflow) []Workflow {
	if !slices.ContainsFunc(snapshot, func(wf Workflow) bool { return wf.GetUser() != "" }) {
		return snapshot
	}
	stored, err := storedUserSections(db)
	if err != nil {
		slog.Error("Failed to load users; re-checking only the server's own sections after webhook deliveries", "error", err)
	}
	return slices.DeleteFunc(slices.Clone(snapshot), func(wf Workflow) bool {
		if wf.GetUser() == "" {
			return false
		}
		section, ok := stored[ownershipKey(wf)]
		return !ok || section != (database.SectionRef{User: wf.GetUser(), Name: wf.GetOrgSectionName()})
	})
}

// storedUserSections maps the ownership key of every registered user's stored
// workflow to the section it writes into. It runs for every round of
// re-evaluation, so a stored workflow that doesn't decode is passed over
// quietly: no run set holds it, and the cycles log it.
func storedUserSections(db *database.DB) (map[string]database.SectionRef, error) {
	users, err := db.ListUsers()
	if err != nil {
		return nil, err
	}
	stored, err := db.GetAllUserWorkflows()
	if err != nil {
		return nil, err
	}
	sections := map[string]database.SectionRef{}
	for _, u := range users {
		// Rows are keyed by the login as the user registered it, which is
		// the case ListUsers returns and RunSet builds workflows under.
		for _, row := range stored[u.Login] {
			raw, _ := DecodeUserWorkflow(row)
			sections[config.OwnershipKey(u.Login, row.Name)] = database.SectionRef{User: u.Login, Name: raw.SectionTitle}
		}
	}
	return sections, nil
}

// rememberedPRs holds the latest PR object seen for each PR, from a cycle's
// listing or a delivery, for re-evaluating PRs after a delivery that carries
// none — a conversation comment, a check run, a commit status. It is keyed by
// the folded key: a cycle knows a PR by the repository as the config spells
// it, a delivery as GitHub does.
var rememberedPRs sync.Map // folded PRKey -> rememberedPR

type rememberedPR struct {
	pr *github.PullRequest
	at time.Time
}

// rememberPR records pr as the latest seen for key, unless what is held
// already is newer — a listing taken at the start of a cycle can arrive after
// a delivery that came in while it ran.
func rememberPR(key PRKey, pr *github.PullRequest) {
	if pr == nil {
		return
	}
	k := key.folded()
	if v, ok := rememberedPRs.Load(k); ok {
		held := v.(rememberedPR).pr
		if held.UpdatedAt != nil && pr.UpdatedAt != nil && held.UpdatedAt.After(pr.UpdatedAt.Time) {
			pr = held
		}
	}
	rememberedPRs.Store(k, rememberedPR{pr: pr, at: time.Now()})
}

func rememberedPRFor(key PRKey) *github.PullRequest {
	if v, ok := rememberedPRs.Load(key.folded()); ok {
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
	if len(pending) == 0 || db == nil {
		return
	}
	workflows := followedWorkflows(db, activeWorkflowsSnapshot())
	for key := range pending {
		if pr := rememberedPRFor(key); pr != nil {
			reevaluateMembershipSafely(db, workflows, key, pr)
		}
	}
}

// reevaluateMembershipSafely keeps a panic on one PR from taking the worker
// down with it.
func reevaluateMembershipSafely(db *database.DB, workflows []Workflow, key PRKey, pr *github.PullRequest) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("Panic re-evaluating a PR's sections after a webhook", "pr", key.Number, "repo", key.Repo, "panic", p)
		}
	}()
	reevaluateMembership(db, workflows, key, pr)
}

// reevaluateMembership checks pr against each of workflows and brings its
// section rows in line, on every dashboard they fill: added where it now
// belongs, rewritten — details included, from the caches — where it still
// does, and dropped where it no longer does. A section that doesn't exist is
// skipped, never created: a cycle creates its workflows' sections, and one
// that is gone was pruned with a deleted user or workflow. A client is then
// told the rows changed (ChangeSections), so a review list on screen can fetch
// them again. The caller holds membershipMu.
func reevaluateMembership(db *database.DB, workflows []Workflow, key PRKey, pr *github.PullRequest) {
	if db == nil || len(workflows) == 0 || !webhookHandles(key) || !cacheServes(db, key, pr) || pr.Number == nil {
		return
	}
	fullName := pr.GetBase().GetRepo().GetFullName()
	if fullName == "" {
		return
	}
	identifier := fmt.Sprintf("%s-%d", fullName, pr.GetNumber())
	prName := fmt.Sprintf("%s#%d", fullName, pr.GetNumber())

	// The filters and Details() read the aux store, as they do in a cycle.
	store := NewAuxDataStore()
	store.Set(key, loadCachedAuxData(db, key, pr, AuxDataRequirement{Diff: true}))
	SetCurrentAuxDataStore(store)
	defer SetCurrentAuxDataStore(nil)

	ttl := time.Now().Add(2 * time.Hour).Unix()
	dropped, changed := false, false
	prForge := key.Forge().ID()
	for _, wf := range workflows {
		member, ok := wf.(webhookMember)
		if !ok {
			continue
		}
		verdict := member.webhookMembership(pr)
		// A workflow on another forge never lists this PR, whatever its
		// filters would say of it. Two names for one service (two forges of
		// kind github, say) are the same forge here: a search on either finds
		// the PR.
		if !forge.Same(workflowForgeID(wf), prForge) {
			verdict = memberNo
		}
		if verdict == memberUnknown {
			continue
		}
		section, err := db.GetSection(wf.GetUser(), wf.GetOrgSectionName())
		if err != nil || section == nil {
			continue
		}
		claim := ownershipKey(wf)
		item, _ := db.GetItem(section.ID, identifier)
		listed := item != nil && slices.Contains(item.GetWorkflows(), claim)

		switch {
		case verdict == memberNo && listed:
			applyChange(SerializedFileChange{FileChange: &FileChanges{
				ChangeType:   "Delete",
				Identifier:   item.Identifier,
				Status:       item.Status,
				Title:        item.Title,
				SectionID:    section.ID,
				SectionName:  section.SectionName,
				WorkflowName: claim,
				HeadSHA:      pr.GetHead().GetSHA(),
			}}, "webhook: no longer matches the workflow")
			webhookActivity.sectionDrops.Add(1)
			dropped, changed = true, true
			slog.Info("Webhook took a PR out of a section", "pr", prName, "section", section.SectionName, "workflow", wf.GetName(), "user", wf.GetUser())

		case verdict == memberYes:
			change := SyncTODOToSectionDB(db, claim, pr, section, member.includesDiff())
			if change.ChangeType == "No Change" {
				continue
			}
			change.TTL = ttl
			change.NotifyOnAdd = member.ShouldNotify()
			applyChange(SerializedFileChange{FileChange: &change, Lines: change.GetLines(2)}, "webhook: matches the workflow")
			changed = true
			if !listed {
				webhookActivity.sectionAdds.Add(1)
				slog.Info("Webhook put a PR into a section", "pr", prName, "section", section.SectionName, "workflow", wf.GetName(), "user", wf.GetUser())
			}
		}
	}
	if dropped {
		pruneOrphanedItems()
	}
	if changed {
		notifyPRChanged(PRChange{
			Key:     key,
			Event:   ChangeSections,
			Changes: []string{ChangeSections},
			HeadSHA: pr.GetHead().GetSHA(),
		})
	}
}
