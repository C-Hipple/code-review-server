package workflows

import (
	"crs/config"
	"crs/database"
	"crs/git_tools"
	"sync"
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
)

// reprocessTestPR builds an open, non-draft PR with every field Details()
// dereferences, so section writes during a reprocess don't panic.
func reprocessTestPR(owner, repo string, number int) *github.PullRequest {
	return &github.PullRequest{
		Number: github.Int(number),
		State:  github.String("open"),
		Draft:  github.Bool(false),
		Title:  github.String("Add a thing"),
		Body:   github.String("body"),
		User:   &github.User{Login: github.String("author")},
		Base: &github.PullRequestBranch{
			Repo: &github.Repository{
				FullName: github.String(owner + "/" + repo),
				Name:     github.String(repo),
				Owner:    &github.User{Login: github.String(owner)},
			},
			SHA: github.String("base-sha"),
		},
		Head: &github.PullRequestBranch{
			Label: github.String("author:feature"),
			SHA:   github.String("head-sha"),
			Repo:  &github.Repository{Name: github.String(repo)},
		},
	}
}

// reprocessAuxData is empty-but-present aux data, as a fetch that found
// nothing would return, so Details() takes its cached branches instead of
// calling GitHub.
func reprocessAuxData() *PRAuxData {
	return &PRAuxData{
		Comments: []*github.PullRequestComment{},
		CIStatus: &git_tools.CIStatusInfo{},
		Reviews:  []*github.PullRequestReview{},
		HeadSHA:  "head-sha",
	}
}

// seedReprocessAuxData puts reprocessAuxData in the global store, for code
// that reads it there.
func seedReprocessAuxData(t *testing.T, owner, repo string, number int) {
	t.Helper()
	store := NewAuxDataStore()
	store.Set(PRKey{Owner: owner, Repo: repo, Number: number}, reprocessAuxData())
	SetCurrentAuxDataStore(store)
	t.Cleanup(func() { SetCurrentAuxDataStore(nil) })
}

// reprocess runs applyReprocessedPR for pr as a reprocess of it would, with
// nothing found about it.
func reprocess(db *database.DB, wfs []Workflow, pr *github.PullRequest) sectionSync {
	key := PRKey{Owner: pr.GetBase().GetRepo().GetOwner().GetLogin(), Repo: pr.GetBase().GetRepo().GetName(), Number: pr.GetNumber()}
	return applyReprocessedPR(db, wfs, key, pr, reprocessAuxData(), reprocessSource)
}

func matchAllFilter(prs []*github.PullRequest) []*github.PullRequest {
	return prs
}

func matchNoneFilter([]*github.PullRequest) []*github.PullRequest {
	return []*github.PullRequest{}
}

func seedItem(t *testing.T, db *database.DB, sectionName, identifier, workflowName string) *database.Section {
	t.Helper()
	section, err := db.GetOrCreateSection(sectionName, 0)
	if err != nil {
		t.Fatalf("GetOrCreateSection(%q): %v", sectionName, err)
	}
	if _, err := db.UpsertItemWithWorkflow(section.ID, identifier, "TODO", "Add a thing",
		[]string{"detail"}, []string{"tag"}, 0, workflowName); err != nil {
		t.Fatalf("UpsertItemWithWorkflow: %v", err)
	}
	return section
}

func itemInSection(t *testing.T, db *database.DB, sectionName, identifier string) *database.Item {
	t.Helper()
	section, err := db.GetSection(sectionName)
	if err != nil {
		return nil
	}
	item, err := db.GetItem(section.ID, identifier)
	if err != nil {
		return nil
	}
	return item
}

// A review makes the "needs review" filters stop matching and can make another
// section's filters start matching. Both have to land in the same pass: the PR
// leaves the section it no longer belongs to, and joins the one it now does —
// even though no workflow held it there before.
func TestApplyReprocessedPRMovesPRBetweenSections(t *testing.T) {
	const (
		owner      = "C-hipple"
		repo       = "code-review-server"
		number     = 211
		identifier = owner + "/" + repo + "-211"
	)
	db := warmTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	needsReview := SyncReviewRequestsWorkflow{
		Name:         "needs_review",
		Repos:        []string{owner + "/" + repo},
		Filters:      []git_tools.PRFilter{matchNoneFilter},
		SectionTitle: "Needs Review",
	}
	waitingOnAuthor := SyncReviewRequestsWorkflow{
		Name:         "waiting_on_author",
		Repos:        []string{owner + "/" + repo},
		Filters:      []git_tools.PRFilter{matchAllFilter},
		SectionTitle: "Waiting on Author",
	}

	// Before the review: the PR sits in Needs Review only.
	seedItem(t, db, needsReview.SectionTitle, identifier, needsReview.Name)

	reprocess(db, []Workflow{needsReview, waitingOnAuthor}, reprocessTestPR(owner, repo, number))

	if item := itemInSection(t, db, needsReview.SectionTitle, identifier); item != nil {
		t.Errorf("PR still in %q after its filters stopped matching (workflows: %v)",
			needsReview.SectionTitle, item.GetWorkflows())
	}
	item := itemInSection(t, db, waitingOnAuthor.SectionTitle, identifier)
	if item == nil {
		t.Fatalf("PR was not added to %q by the workflow whose filters now match", waitingOnAuthor.SectionTitle)
	}
	if got := item.GetWorkflows(); len(got) != 1 || got[0] != waitingOnAuthor.Name {
		t.Errorf("item workflows = %v, want [%s]", got, waitingOnAuthor.Name)
	}
}

// Dropping out of one workflow must not evict the row while another workflow
// still claims it — ownership is per workflow, and the prune only removes rows
// with no owners left.
func TestApplyReprocessedPRKeepsItemClaimedByAnotherWorkflow(t *testing.T) {
	const (
		owner      = "C-hipple"
		repo       = "code-review-server"
		number     = 211
		identifier = owner + "/" + repo + "-211"
		section    = "Shared Section"
	)
	db := warmTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	dropping := SyncReviewRequestsWorkflow{
		Name:         "dropping",
		Repos:        []string{owner + "/" + repo},
		Filters:      []git_tools.PRFilter{matchNoneFilter},
		SectionTitle: section,
	}
	seedItem(t, db, section, identifier, dropping.Name)
	seedItem(t, db, section, identifier, "other_workflow")

	reprocess(db, []Workflow{dropping}, reprocessTestPR(owner, repo, number))

	item := itemInSection(t, db, section, identifier)
	if item == nil {
		t.Fatal("item was pruned even though another workflow still claims it")
	}
	if got := item.GetWorkflows(); len(got) != 1 || got[0] != "other_workflow" {
		t.Errorf("item workflows = %v, want [other_workflow]", got)
	}
}

// A workflow whose PRs come from Jira can narrow its section on a reprocess but
// must not adopt a PR the epic never listed.
func TestApplyReprocessedPRLeavesProjectListAdditionsToTheCycle(t *testing.T) {
	const (
		owner      = "C-hipple"
		repo       = "code-review-server"
		number     = 211
		identifier = owner + "/" + repo + "-211"
	)
	db := warmTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	project := ProjectListWorkflow{
		Name:         "project",
		Repos:        []string{owner + "/" + repo},
		Filters:      []git_tools.PRFilter{matchAllFilter},
		SectionTitle: "Project",
		JiraEpics:    []string{"ABC-1"},
	}

	reprocess(db, []Workflow{project}, reprocessTestPR(owner, repo, number))

	if item := itemInSection(t, db, project.SectionTitle, identifier); item != nil {
		t.Fatal("project list section adopted a PR that the Jira epic never listed")
	}

	// Once the epic has put it there, a reprocess keeps it while the filters
	// still match and drops it when they stop.
	seedItem(t, db, project.SectionTitle, identifier, project.Name)
	reprocess(db, []Workflow{project}, reprocessTestPR(owner, repo, number))
	if itemInSection(t, db, project.SectionTitle, identifier) == nil {
		t.Fatal("project list dropped a PR that still passes its filters")
	}

	project.Filters = []git_tools.PRFilter{matchNoneFilter}
	reprocess(db, []Workflow{project}, reprocessTestPR(owner, repo, number))
	if itemInSection(t, db, project.SectionTitle, identifier) != nil {
		t.Fatal("project list kept a PR that no longer passes its filters")
	}
}

func TestSyncWorkflowMembershipFollowsPRState(t *testing.T) {
	pr := reprocessTestPR("C-hipple", "code-review-server", 211)
	closed := reprocessTestPR("C-hipple", "code-review-server", 212)
	closed.State = github.String("closed")
	repos := []string{"C-hipple/code-review-server"}

	open := SyncReviewRequestsWorkflow{Repos: repos, Filters: []git_tools.PRFilter{matchAllFilter}}
	if got := open.membershipOf(pr, false); got != memberYes {
		t.Errorf("open workflow, open PR passing its filters: %v", got)
	}
	if got := open.membershipOf(closed, true); got != memberNo {
		t.Errorf("open workflow, closed PR it already lists: %v, want no", got)
	}

	all := SyncReviewRequestsWorkflow{Repos: repos, PRState: "all", Filters: []git_tools.PRFilter{matchAllFilter}}
	if got := all.membershipOf(closed, false); got != memberYes {
		t.Errorf(`PRState "all", closed PR: %v`, got)
	}

	filtered := SyncReviewRequestsWorkflow{Repos: repos, Filters: []git_tools.PRFilter{matchNoneFilter}}
	if got := filtered.membershipOf(pr, true); got != memberNo {
		t.Errorf("a PR its filters reject, already listed: %v, want no", got)
	}

	// The repository is compared without case: a client names it as typed.
	elsewhere := SyncReviewRequestsWorkflow{Repos: []string{"c-hipple/Code-Review-Server"}, Filters: []git_tools.PRFilter{matchAllFilter}}
	if got := elsewhere.membershipOf(pr, false); got != memberYes {
		t.Errorf("repository spelled in another case: %v", got)
	}
	other := SyncReviewRequestsWorkflow{Repos: []string{"C-hipple/gtdbot"}, Filters: []git_tools.PRFilter{matchAllFilter}}
	if got := other.membershipOf(pr, false); got != memberNo {
		t.Errorf("a workflow listing another repository: %v", got)
	}
}

func TestReprocessAuxRequirementsUnionsWorkflowNeeds(t *testing.T) {
	const owner, repo = "C-hipple", "code-review-server"
	ci := SyncReviewRequestsWorkflow{
		Name:       "ci",
		Repos:      []string{owner + "/" + repo},
		AuxDataReq: AuxDataRequirement{CIStatus: true},
	}
	interaction := SyncReviewRequestsWorkflow{
		Name:          "interaction",
		Repos:         []string{owner + "/" + repo},
		PostFilterAux: AuxDataRequirement{Commits: true},
		IncludeDiff:   true,
	}
	// A workflow on some other repo contributes nothing.
	elsewhere := SyncReviewRequestsWorkflow{
		Name:          "elsewhere",
		Repos:         []string{"multimediallc/chaturbate"},
		AuxDataReq:    AuxDataRequirement{Comments: true},
		PostFilterAux: AuxDataRequirement{Reactions: true},
		IncludeDiff:   true,
	}

	got := reprocessAuxRequirements([]Workflow{ci, interaction, elsewhere}, owner, repo)
	want := AuxDataRequirement{Comments: true, Reviews: true, Teams: true, CIStatus: true, Diff: true, Commits: true}
	if got != want {
		t.Errorf("reprocessAuxRequirements = %+v, want %+v", got, want)
	}

	// A search can find a PR in any repository, so it always contributes.
	search := SearchWorkflow{Name: "search", Mode: ModeWaitingOnMe, Login: "me", PostFilterAux: AuxDataRequirement{Commits: true}}
	got = reprocessAuxRequirements([]Workflow{search}, owner, repo)
	want = AuxDataRequirement{Comments: true, Reviews: true, Teams: true, Commits: true}
	if got != want {
		t.Errorf("reprocessAuxRequirements(search) = %+v, want %+v", got, want)
	}
}

// reprocessEnv is a database and config for a reprocess as user "me", with
// the PR changes it announces collected.
func reprocessEnv(t *testing.T) (*database.DB, *[]PRChange) {
	t.Helper()
	db := warmTestDB(t)
	config.SetC(config.Config{DB: db, GithubUsername: "me"})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	var mu sync.Mutex
	changes := &[]PRChange{}
	SetPRChangedHook(func(c PRChange) {
		mu.Lock()
		defer mu.Unlock()
		*changes = append(*changes, c)
	})
	t.Cleanup(func() { SetPRChangedHook(nil) })
	return db, changes
}

// The case that started this: approving a PR found through the review-request
// search takes it out of "Review Requested" and "Waiting on me" — sections
// that list no repositories — and the review list is told.
func TestApprovingTakesThePROutOfTheSearchSections(t *testing.T) {
	const (
		owner      = "C-hipple"
		repo       = "code-review-server"
		number     = 211
		identifier = owner + "/" + repo + "-211"
	)
	db, changes := reprocessEnv(t)
	// The interaction prefilter's search found nothing of mine, so the
	// waiting-on-me filter decides without fetching anything.
	git_tools.GlobalCache.Set("open_interactions:me", git_tools.InteractionSet{}, time.Minute)
	t.Cleanup(func() { git_tools.GlobalCache.Delete("open_interactions:me") })

	requested := SearchWorkflow{Name: "review-requested", SectionTitle: "Review Requested", Mode: ModeReviewRequested, Login: "me"}
	waiting := SearchWorkflow{Name: "waiting-on-me", SectionTitle: "Waiting on me", Mode: ModeWaitingOnMe, Login: "me"}
	seedItem(t, db, requested.SectionTitle, identifier, requested.Name)
	seedItem(t, db, waiting.SectionTitle, identifier, waiting.Name)

	// As GitHub has it once I've approved: my review request is gone.
	result := reprocess(db, []Workflow{requested, waiting}, reprocessTestPR(owner, repo, number))

	for _, wf := range []SearchWorkflow{requested, waiting} {
		if item := itemInSection(t, db, wf.SectionTitle, identifier); item != nil {
			t.Errorf("PR still in %q after I approved it", wf.SectionTitle)
		}
	}
	if result.dropped != 2 || result.added != 0 {
		t.Errorf("result = %+v, want 2 dropped", result)
	}
	if len(*changes) != 1 {
		t.Fatalf("announced %d changes, want 1: %+v", len(*changes), *changes)
	}
	got := (*changes)[0]
	if got.Key != (PRKey{Owner: owner, Repo: repo, Number: number}) || got.Event != ChangeSections ||
		len(got.Changes) != 1 || got.Changes[0] != ChangeSections {
		t.Errorf("announced %+v, want a sections change for the PR", got)
	}

	// Asked again, the PR is still requested of me: it stays, rewritten.
	pr := reprocessTestPR(owner, repo, number)
	pr.RequestedReviewers = []*github.User{{Login: github.String("me")}}
	result = reprocess(db, []Workflow{requested}, pr)
	if itemInSection(t, db, requested.SectionTitle, identifier) == nil || result.added != 1 {
		t.Errorf("a PR whose review is requested of me isn't in Review Requested (result %+v)", result)
	}
}

// Nothing changed, nothing announced: a PR no section holds or wants.
func TestReprocessAnnouncesNothingWhenNoSectionChanges(t *testing.T) {
	db, changes := reprocessEnv(t)
	requested := SearchWorkflow{Name: "review-requested", SectionTitle: "Review Requested", Mode: ModeReviewRequested, Login: "me"}
	result := reprocess(db, []Workflow{requested}, reprocessTestPR("C-hipple", "code-review-server", 211))
	if result.changed || len(*changes) != 0 {
		t.Errorf("result = %+v, announced %+v", result, *changes)
	}
}

// The waiting-on filters memoize a PR's interaction state for ten minutes; a
// reprocess judging by it would judge by the state before the review.
func TestReprocessForgetsTheMemoizedInteractionState(t *testing.T) {
	db, _ := reprocessEnv(t)
	const key = "interaction_state:C-hipple/code-review-server:211"
	git_tools.GlobalCache.Set(key, git_tools.InteractionState{HasUnrespondedComments: true}, time.Minute)
	t.Cleanup(func() { git_tools.GlobalCache.Delete(key) })

	reprocess(db, nil, reprocessTestPR("C-hipple", "code-review-server", 211))
	if _, found := git_tools.GlobalCache.Get(key); found {
		t.Error("the interaction state from before the review is still memoized")
	}
}

// A cycle that listed the PR before the review would put back what the
// reprocess takes out, so the reprocess waits for it to finish.
func TestReprocessWaitsForACycleInProgress(t *testing.T) {
	const identifier = "C-hipple/code-review-server-211"
	db, _ := reprocessEnv(t)
	requested := SearchWorkflow{Name: "review-requested", SectionTitle: "Review Requested", Mode: ModeReviewRequested, Login: "me"}
	seedItem(t, db, requested.SectionTitle, identifier, requested.Name)

	membershipMu.Lock()
	done := make(chan struct{})
	go func() {
		reprocess(db, []Workflow{requested}, reprocessTestPR("C-hipple", "code-review-server", 211))
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("reprocessed while a cycle held the sections")
	case <-time.After(50 * time.Millisecond):
	}
	if itemInSection(t, db, requested.SectionTitle, identifier) == nil {
		t.Fatal("the row changed while a cycle held the sections")
	}
	membershipMu.Unlock()
	<-done
	if itemInSection(t, db, requested.SectionTitle, identifier) != nil {
		t.Error("not dropped once the cycle finished")
	}
}

// A second review submitted while the first one's reprocess runs — waiting out
// a cycle, say — gets a run of its own once that finishes, since what the
// first fetched may predate it. Any number of asks meanwhile make one run.
func TestReprocessPRAsyncRunsAgainForAnAskWhileRunning(t *testing.T) {
	release := make(chan struct{})
	ran := make(chan int, 10)
	runs := 0
	old := reprocessRun
	reprocessRun = func(owner, repo string, number int) error {
		runs++
		ran <- runs
		if runs == 1 {
			<-release
		}
		return nil
	}
	t.Cleanup(func() { reprocessRun = old })

	ReprocessPRAsync("C-hipple", "code-review-server", 211)
	<-ran
	ReprocessPRAsync("C-hipple", "code-review-server", 211)
	ReprocessPRAsync("C-hipple", "code-review-server", 211)
	close(release)
	if n := <-ran; n != 2 {
		t.Fatalf("run %d, want the second", n)
	}

	// Done: the next ask starts a run of its own.
	deadline := time.After(2 * time.Second)
	for {
		reprocessRuns.Lock()
		_, running := reprocessRuns.again["C-hipple/code-review-server#211"]
		reprocessRuns.Unlock()
		if !running {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the reprocess never finished")
		case <-time.After(5 * time.Millisecond):
		}
	}
	select {
	case n := <-ran:
		t.Fatalf("an extra run %d", n)
	default:
	}
	ReprocessPRAsync("C-hipple", "code-review-server", 211)
	if n := <-ran; n != 3 {
		t.Fatalf("run %d, want the third", n)
	}
}

// A search for review requests lags GitHub: a PR I approved a moment ago can
// still turn up, and a cycle mustn't put it back in Review Requested.
func TestStillReviewRequestedDropsWhatThePRNoLongerAsks(t *testing.T) {
	mine := reprocessTestPR("C-hipple", "code-review-server", 1)
	mine.RequestedReviewers = []*github.User{{Login: github.String("Me")}}
	reviewed := reprocessTestPR("C-hipple", "code-review-server", 2)
	someoneElse := reprocessTestPR("C-hipple", "code-review-server", 3)
	someoneElse.RequestedReviewers = []*github.User{{Login: github.String("alice")}}

	got := stillReviewRequested([]*github.PullRequest{mine, reviewed, nil, someoneElse}, "me")
	if len(got) != 1 || got[0] != mine {
		numbers := []int{}
		for _, pr := range got {
			numbers = append(numbers, pr.GetNumber())
		}
		t.Errorf("kept %v, want [1]", numbers)
	}
}
