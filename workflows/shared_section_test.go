package workflows

import (
	"crs/config"
	"crs/database"
	"crs/forge"
	"crs/git_tools"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
)

// Several workflows may write into one section — three Jira epics feeding one
// "Project" section, say. Each row records which workflows claim it, and a
// workflow only ever gives up its own claim: a row goes once no workflow
// claims it.

const sharedSection = "Project"

// epicRun is one workflow's run in a cycle, as a ProjectListWorkflow ends
// one: the PRs its epic links, handed to ProcessPRsDB.
type epicRun struct {
	name string
	prs  []int
	// partial: the Jira lookup failed partway, so the PRs held stay
	// (ProcessPartialPRsDB).
	partial bool
	notify  bool
}

func sharedSectionPR(number int) *github.PullRequest {
	pr := mergeabilityTestPR(number, "open", github.Ptr(true))
	pr.Title = github.Ptr(fmt.Sprintf("PR %d", number))
	return pr
}

// sharedSectionEnv is a database whose config defines the workflows named,
// all writing into sharedSection, with aux data for PRs 1-9 so writing their
// rows asks GitHub nothing. The notifications sent are recorded in the
// returned slice, by PR title.
func sharedSectionEnv(t *testing.T, workflowNames ...string) (*database.DB, *database.Section, *[]string) {
	t.Helper()
	db := warmTestDB(t)
	raws := make([]config.RawWorkflow, 0, len(workflowNames))
	for _, name := range workflowNames {
		raws = append(raws, config.RawWorkflow{WorkflowType: "ProjectListWorkflow", Name: name, SectionTitle: sharedSection, JiraEpic: name})
	}
	config.SetC(config.Config{DB: db, RawWorkflows: raws})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	fakeMergeabilityLookup(t, answerAll(git_tools.MergeabilityMergeable))

	store := NewAuxDataStore()
	for number := 1; number <= 9; number++ {
		store.Set(PRKey{Owner: "acme", Repo: "widgets", Number: number}, reprocessAuxData())
	}
	SetCurrentAuxDataStore(store)
	t.Cleanup(func() { SetCurrentAuxDataStore(nil) })

	var mu sync.Mutex
	notified := []string{}
	old := notifyPRAdded
	notifyPRAdded = func(section, title string) {
		mu.Lock()
		defer mu.Unlock()
		notified = append(notified, title)
	}
	t.Cleanup(func() { notifyPRAdded = old })

	section, err := db.GetOrCreateSection(sharedSection, 0)
	if err != nil {
		t.Fatalf("GetOrCreateSection: %v", err)
	}
	return db, section, &notified
}

// runSharedSectionCycle runs the workflows concurrently and applies what they
// send, then ends the cycle as ManagerService.Run does.
func runSharedSectionCycle(t *testing.T, db *database.DB, section *database.Section, runs ...epicRun) {
	t.Helper()
	var applied sync.WaitGroup
	applied.Add(1)
	changes := make(chan FileChanges)
	go ListenChanges(changes, &applied)

	var running sync.WaitGroup
	for _, run := range runs {
		running.Add(1)
		go func() {
			defer running.Done()
			prs := make([]*github.PullRequest, 0, len(run.prs))
			for _, number := range run.prs {
				prs = append(prs, sharedSectionPR(number))
			}
			process := ProcessPRsDB
			if run.partial {
				process = ProcessPartialPRsDB
			}
			process(run.name, prs, changes, db, section, &applied, false, run.notify)
		}()
	}
	running.Wait()
	close(changes)
	applied.Done()
	if waitTimeout(&applied, 30*time.Second) {
		t.Fatal("the cycle's changes weren't applied")
	}
	releaseStaleWorkflowOwnership()
	pruneOrphanedItems()
}

// claims maps each PR in the section to the workflows claiming it, sorted.
func claims(t *testing.T, db *database.DB, section *database.Section) map[int][]string {
	t.Helper()
	items, err := db.GetItemsBySection(section.ID)
	if err != nil {
		t.Fatalf("GetItemsBySection: %v", err)
	}
	out := map[int][]string{}
	for _, item := range items {
		_, _, number, ok := parsePRIdentifier(item.Identifier)
		if !ok {
			t.Fatalf("unexpected identifier %q", item.Identifier)
		}
		owners := item.GetWorkflows()
		slices.Sort(owners)
		out[number] = owners
	}
	return out
}

func checkClaims(t *testing.T, step string, got, want map[int][]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: section holds %v, want %v", step, got, want)
		return
	}
	for number, owners := range want {
		if !slices.Equal(got[number], owners) {
			t.Errorf("%s: section holds %v, want %v", step, got, want)
			return
		}
	}
}

func TestWorkflowsSharingASectionOnlyReleaseTheirOwnPRs(t *testing.T) {
	db, section, notified := sharedSectionEnv(t, "epic-a", "epic-b", "epic-c")

	// PR 2 is linked to two epics.
	runSharedSectionCycle(t, db, section,
		epicRun{name: "epic-a", prs: []int{1, 2}, notify: true},
		epicRun{name: "epic-b", prs: []int{2, 3}, notify: true},
		epicRun{name: "epic-c", prs: []int{4}},
	)
	checkClaims(t, "first cycle", claims(t, db, section), map[int][]string{
		1: {"epic-a"},
		2: {"epic-a", "epic-b"},
		3: {"epic-b"},
		4: {"epic-c"},
	})
	// PR 2 joined the section once, though two epics added it.
	slices.Sort(*notified)
	if want := []string{"PR 1", "PR 2", "PR 3"}; !slices.Equal(*notified, want) {
		t.Errorf("notified %v, want %v", *notified, want)
	}
	*notified = nil

	// epic-a lets go of PR 2, which epic-b still links; epic-b lets go of
	// PR 3, which nothing else does; epic-c's Jira lookup fails partway.
	runSharedSectionCycle(t, db, section,
		epicRun{name: "epic-a", prs: []int{1}},
		epicRun{name: "epic-b", prs: []int{2}},
		epicRun{name: "epic-c", partial: true},
	)
	checkClaims(t, "second cycle", claims(t, db, section), map[int][]string{
		1: {"epic-a"},
		2: {"epic-b"},
		4: {"epic-c"},
	})

	// epic-b doesn't run (its fetch failed): what it holds stays, while the
	// others empty out.
	runSharedSectionCycle(t, db, section,
		epicRun{name: "epic-a"},
		epicRun{name: "epic-c"},
	)
	checkClaims(t, "third cycle", claims(t, db, section), map[int][]string{
		2: {"epic-b"},
	})
	if len(*notified) != 0 {
		t.Errorf("notified %v after the first cycle, want nothing: no PR joined the section", *notified)
	}
}

// A PR's row has one TTL, refreshed by whichever workflow wrote it last. A
// workflow whose lookup keeps failing lets its claims expire with it — only
// its own.
func TestAnExpiredRowLosesOnlyTheClaimsOfTheWorkflowsThatStoppedListingIt(t *testing.T) {
	db, section, _ := sharedSectionEnv(t, "epic-a", "epic-b")
	identifier := PRToOrgBridge{PR: sharedSectionPR(5)}.Identifier()
	expired := time.Now().Add(-time.Minute).Unix()
	for _, name := range []string{"epic-a", "epic-b"} {
		if _, err := db.UpsertItemWithWorkflow(section.ID, identifier, "TODO", "PR 5", nil, nil, expired, name); err != nil {
			t.Fatalf("UpsertItemWithWorkflow: %v", err)
		}
	}

	runSharedSectionCycle(t, db, section, epicRun{name: "epic-a", partial: true})

	checkClaims(t, "after epic-a's partial run", claims(t, db, section), map[int][]string{5: {"epic-b"}})
}

// The webhook re-evaluation and the reprocess after a review count what a PR
// did to the sections — joined, left — not what each workflow did to its
// claim.
func TestSyncSectionsCountsSectionsJoinedAndLeftNotClaims(t *testing.T) {
	const (
		owner      = "C-hipple"
		repo       = "code-review-server"
		identifier = owner + "/" + repo + "-211"
	)
	db := warmTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	notified := 0
	old := notifyPRAdded
	notifyPRAdded = func(string, string) { notified++ }
	t.Cleanup(func() { notifyPRAdded = old })

	notify := true
	workflow := func(name string, filter git_tools.PRFilter) SyncReviewRequestsWorkflow {
		return SyncReviewRequestsWorkflow{
			Name:                 name,
			Repos:                []string{owner + "/" + repo},
			Filters:              []git_tools.PRFilter{filter},
			SectionTitle:         sharedSection,
			DesktopNotifications: &notify,
		}
	}

	// Both take the PR: it joins the section once, with one notification,
	// and both claim it.
	first, second := workflow("first", matchAllFilter), workflow("second", matchAllFilter)
	result := reprocess(db, []Workflow{first, second}, reprocessTestPR(owner, repo, 211))
	if result.added != 1 || result.dropped != 0 || !result.changed {
		t.Errorf("both taking a new PR: result = %+v, want it added once", result)
	}
	if notified != 1 {
		t.Errorf("notified %d times, want once", notified)
	}
	item := itemInSection(t, db, sharedSection, identifier)
	if item == nil {
		t.Fatal("the PR didn't join the section")
	}
	if got := item.GetWorkflows(); len(got) != 2 {
		t.Errorf("claims = %v, want both workflows", got)
	}

	// One lets go: the PR stays, and has left no section.
	first = workflow("first", matchNoneFilter)
	result = reprocess(db, []Workflow{first, second}, reprocessTestPR(owner, repo, 211))
	if result.added != 0 || result.dropped != 0 || !result.changed {
		t.Errorf("one releasing it: result = %+v, want nothing joined or left", result)
	}
	item = itemInSection(t, db, sharedSection, identifier)
	if item == nil {
		t.Fatal("the row went though another workflow still claims it")
	}
	if got := item.GetWorkflows(); !slices.Equal(got, []string{"second"}) {
		t.Errorf("claims = %v, want [second]", got)
	}

	// The other lets go: now it leaves.
	second = workflow("second", matchNoneFilter)
	result = reprocess(db, []Workflow{first, second}, reprocessTestPR(owner, repo, 211))
	if result.added != 0 || result.dropped != 1 {
		t.Errorf("the last releasing it: result = %+v, want it dropped once", result)
	}
	if itemInSection(t, db, sharedSection, identifier) != nil {
		t.Error("the row stayed with no workflow claiming it")
	}
	if notified != 1 {
		t.Errorf("notified %d times in all, want once", notified)
	}
}

func TestNotifyOncePerRowKeepsAnyWorkflowsWish(t *testing.T) {
	quiet := &FileChanges{ChangeType: "Addition", SectionID: 1, Identifier: "acme/widgets-1", WorkflowName: "quiet"}
	loud := &FileChanges{ChangeType: "Addition", SectionID: 1, Identifier: "acme/widgets-1", WorkflowName: "loud", NotifyOnAdd: true}
	elsewhere := &FileChanges{ChangeType: "Addition", SectionID: 2, Identifier: "acme/widgets-1", NotifyOnAdd: true}
	update := &FileChanges{ChangeType: "Update", SectionID: 1, Identifier: "acme/widgets-1", NotifyOnAdd: true}

	notifyOncePerRow([]*FileChanges{quiet, update, loud, elsewhere})

	if !quiet.NotifyOnAdd || loud.NotifyOnAdd {
		t.Errorf("quiet = %v, loud = %v; want the first Addition to notify, for the workflow that asked", quiet.NotifyOnAdd, loud.NotifyOnAdd)
	}
	if !elsewhere.NotifyOnAdd {
		t.Error("the same PR joining another section lost its notification")
	}
	if !update.NotifyOnAdd {
		t.Error("an Update was touched; only Additions notify")
	}
}

func TestIncludeDiffBelongsToTheSection(t *testing.T) {
	t.Cleanup(func() { forge.SetListedRepos(nil) })
	raws := []config.RawWorkflow{
		{WorkflowType: "ProjectListWorkflow", Name: "epic-a", SectionTitle: sharedSection, JiraEpic: "A-1", Repos: []string{"acme/widgets"}},
		{WorkflowType: "SyncReviewRequestsWorkflow", Name: "reviews", SectionTitle: sharedSection, Repos: []string{"acme/widgets"}},
		{WorkflowType: "ProjectListWorkflow", Name: "epic-b", SectionTitle: sharedSection, JiraEpic: "B-1", Repos: []string{"acme/widgets"}, IncludeDiff: true},
		{WorkflowType: "SyncReviewRequestsWorkflow", Name: "elsewhere", SectionTitle: "Reviews", Repos: []string{"acme/widgets"}},
	}
	built := MatchWorkflows(raws, &[]string{}, "")
	if len(built) != len(raws) {
		t.Fatalf("built %d workflows, want %d", len(built), len(raws))
	}
	for _, wf := range built {
		member, ok := wf.(sectionMember)
		if !ok {
			t.Fatalf("%s judges no membership", wf.GetName())
		}
		want := wf.GetOrgSectionName() == sharedSection
		if member.includesDiff() != want {
			t.Errorf("%s: IncludeDiff = %v, want %v", wf.GetName(), member.includesDiff(), want)
		}
		// The diff is fetched for the rows that carry it, and only for them.
		if listing, ok := wf.(SyncReviewRequestsWorkflow); ok {
			if got := listing.GetPRRequirements()[0].AuxData.Diff; got != want {
				t.Errorf("%s fetches diffs: %v, want %v", wf.GetName(), got, want)
			}
		}
	}
}
