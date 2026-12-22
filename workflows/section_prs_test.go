package workflows

import (
	"crs/config"
	"crs/database"
	"crs/forge"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePR is acme/widgets#7, a draft, as a test's GitHub has it.
type fakePR struct {
	mu    sync.Mutex
	head  string
	state string
	down  bool
	// ready is a PR no longer a draft.
	ready bool
	// forkGone is a PR whose head repository was deleted.
	forkGone bool
	// renamed is the repository's new name, once it has one. GitHub goes on
	// answering to the old one.
	renamed string
}

func (f *fakePR) set(change func(*fakePR)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakePR) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	repo := "widgets"
	if f.renamed != "" {
		repo = f.renamed
		r.URL.Path = strings.Replace(r.URL.Path, "/acme/"+f.renamed, "/acme/widgets", 1)
	}
	switch {
	case f.down:
		http.Error(w, `{"message": "unavailable"}`, http.StatusBadGateway)
	case strings.EqualFold(r.URL.Path, "/repos/acme/widgets/pulls/7") && strings.Contains(r.Header.Get("Accept"), "diff"):
		fmt.Fprintf(w, "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+%s\n", f.head)
	case strings.EqualFold(r.URL.Path, "/repos/acme/widgets/pulls/7"):
		headRepo := `{"name": "widgets"}`
		if f.forkGone {
			headRepo = "null"
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{
		  "number": 7, "title": "Try a thing", "state": %q, "draft": %t, "mergeable": true, "mergeable_state": "draft",
		  "user": {"login": "agent"}, "html_url": "https://github.com/acme/widgets/pull/7",
		  "head": {"sha": %q, "ref": "thing", "label": "acme:thing", "repo": %s},
		  "base": {"sha": "base-sha", "ref": "main", "repo": {"name": %q, "full_name": %q, "owner": {"login": "acme"}}}
		}`, f.state, !f.ready, f.head, headRepo, repo, "acme/"+repo)
	case strings.HasSuffix(r.URL.Path, "/pulls/7/reviews"), strings.HasSuffix(r.URL.Path, "/comments"),
		strings.HasSuffix(r.URL.Path, "/commits"), strings.HasSuffix(r.URL.Path, "/widgets/pulls"):
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[]`))
	default:
		http.NotFound(w, r)
	}
}

// sectionPRTestSetup serves acme/widgets#7 and configures two sections whose
// workflows list only ready PRs, so neither takes the draft in by itself. It
// returns the DB, the PR, and the PRs the post-update hook was called for.
func sectionPRTestSetup(t *testing.T) (*database.DB, *fakePR, chan PRKey) {
	t.Helper()
	db := warmTestDB(t)
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")
	pr := &fakePR{head: "head1", state: "open"}
	old := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		pr.serve(rec, r)
		resp := rec.Result()
		resp.Request = r
		return resp, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })

	config.SetC(config.Config{
		DB: db, GithubUsername: "me", SleepDuration: 10 * time.Minute,
		RawWorkflows: []config.RawWorkflow{
			{WorkflowType: "SyncReviewRequestsWorkflow", Name: "ready", Repos: []string{"acme/widgets"}, Filters: []string{"FilterNotDraft"}, SectionTitle: "Agents"},
			{WorkflowType: "SyncReviewRequestsWorkflow", Name: "others", Repos: []string{"acme/widgets"}, Filters: []string{"FilterNotDraft"}, SectionTitle: "Others"},
		},
	})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	hooked := make(chan PRKey, 10)
	SetPRUpdatedHook(func(owner, repo string, number int) { hooked <- PRKey{owner, repo, number} })
	t.Cleanup(func() { SetPRUpdatedHook(nil) })
	return db, pr, hooked
}

// cycle runs a whole cycle, sweeps included.
func cycle() {
	cfg := config.C()
	runCycle(ManagerService{Workflows: MatchWorkflows(cfg.RawWorkflows, &cfg.Repos, "")})
	releaseStaleWorkflowOwnership()
	pruneOrphanedItems()
	pruneRetiredSections()
}

func wantHooked(t *testing.T, hooked chan PRKey, want bool) {
	t.Helper()
	select {
	case key := <-hooked:
		if !want {
			t.Errorf("the post-update hook ran for %v", key)
		} else if key != (PRKey{"acme", "widgets", 7}) {
			t.Errorf("the post-update hook ran for %v", key)
		}
	case <-time.After(map[bool]time.Duration{true: 5 * time.Second, false: 50 * time.Millisecond}[want]):
		if want {
			t.Error("the post-update hook didn't run")
		}
	}
}

func headCached(t *testing.T, db *database.DB) string {
	t.Helper()
	diff, sha, err := db.GetPullRequest(7, "widgets")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "+"+sha) {
		t.Errorf("cached diff isn't the one at %s:\n%s", sha, diff)
	}
	return sha
}

const agentPR = "acme/widgets-7"

func TestAddPRToSectionProcessesItAndKeepsItThere(t *testing.T) {
	db, pr, hooked := sectionPRTestSetup(t)

	// Typed in another case, as anyone might.
	if _, err := AddPRToSection("Agents", forge.PRRef{Owner: "Acme", Repo: "Widgets", Number: 7}); err != nil {
		t.Fatal(err)
	}
	item := itemInSection(t, db, "Agents", agentPR)
	if item == nil || item.Status != "WAITING" || item.Title != "Try a thing" {
		t.Fatalf("row = %+v, want the draft", item)
	}
	if itemInSection(t, db, "Others", agentPR) != nil {
		t.Error("the PR joined a section whose filters turn it away")
	}
	if got := headCached(t, db); got != "head1" {
		t.Errorf("cached head = %q", got)
	}
	wantHooked(t, hooked, true)

	// The section's own workflow doesn't list it, and its row outlives that.
	cycle()
	if itemInSection(t, db, "Agents", agentPR) == nil {
		t.Fatal("a cycle took the PR out of the section")
	}
	wantHooked(t, hooked, false)

	// A push is picked up by the next cycle, hooks and all...
	pr.set(func(f *fakePR) { f.head = "head2" })
	cycle()
	if got := headCached(t, db); got != "head2" {
		t.Errorf("cached head after a push = %q", got)
	}
	wantHooked(t, hooked, true)

	// ...or at once, by adding it again.
	pr.set(func(f *fakePR) { f.head = "head3" })
	if _, err := AddPRToSection("Agents", forge.PRRef{Owner: "acme", Repo: "widgets", Number: 7}); err != nil {
		t.Fatal(err)
	}
	if got := headCached(t, db); got != "head3" {
		t.Errorf("cached head after adding it again = %q", got)
	}
	wantHooked(t, hooked, true)

	// A cycle that can't fetch it leaves it be, even long after its last write.
	if _, err := db.Exec(`UPDATE items SET ttl = 1`); err != nil {
		t.Fatal(err)
	}
	pr.set(func(f *fakePR) { f.down = true })
	cycle()
	if itemInSection(t, db, "Agents", agentPR) == nil {
		t.Fatal("a failed fetch took the PR out of the section")
	}

	pr.set(func(f *fakePR) { f.down, f.state = false, "closed" })
	cycle()
	if item := itemInSection(t, db, "Agents", agentPR); item != nil {
		t.Errorf("the PR is still in the section once closed: %v", item.GetWorkflows())
	}
	if prs, _ := db.GetSectionPRs(); len(prs) != 0 {
		t.Errorf("the closed PR is still on record: %+v", prs)
	}
}

// GitHub leaves out the head repository of a PR whose fork was deleted. A cycle
// that panicked on one would take the server down, again on every start.
func TestAnAddedPRWhoseForkWasDeleted(t *testing.T) {
	db, pr, _ := sectionPRTestSetup(t)
	pr.set(func(f *fakePR) { f.forkGone = true })
	if _, err := AddPRToSection("Agents", forge.PRRef{Owner: "acme", Repo: "widgets", Number: 7}); err != nil {
		t.Fatal(err)
	}
	cycle()
	item := itemInSection(t, db, "Agents", agentPR)
	if item == nil {
		t.Fatal("the PR isn't in the section")
	}
	if tags, _ := item.GetTags(); !slices.Equal(tags, []string{"widgets", "draft"}) {
		t.Errorf("tags = %v, want the base repository's name", tags)
	}
}

// A renamed repository's PR moves to a row under the new name, once.
func TestAnAddedPRWhoseRepositoryIsRenamed(t *testing.T) {
	db, pr, _ := sectionPRTestSetup(t)
	if _, err := AddPRToSection("Agents", forge.PRRef{Owner: "acme", Repo: "widgets", Number: 7}); err != nil {
		t.Fatal(err)
	}
	pr.set(func(f *fakePR) { f.renamed = "gadgets" })
	var rowID int64
	for i := range 3 {
		cycle()
		if itemInSection(t, db, "Agents", agentPR) != nil {
			t.Errorf("cycle %d: the row under the old name is still there", i)
		}
		item := itemInSection(t, db, "Agents", "acme/gadgets-7")
		if item == nil {
			t.Fatalf("cycle %d: no row under the new name", i)
		}
		if rowID != 0 && item.ID != rowID {
			t.Errorf("cycle %d: the row was dropped and added again", i)
		}
		rowID = item.ID
	}
	if _, err := RemovePRFromSection("Agents", forge.PRRef{Owner: "acme", Repo: "gadgets", Number: 7}); err != nil {
		t.Error(err)
	}
}

// A single section's rerun and a reprocess after a review go by the same
// record.
func TestAnAddedPRStaysThroughARerunAndAReprocess(t *testing.T) {
	db, _, _ := sectionPRTestSetup(t)
	if _, err := AddPRToSection("Agents", forge.PRRef{Owner: "acme", Repo: "widgets", Number: 7}); err != nil {
		t.Fatal(err)
	}
	if _, err := RunSection("Agents"); err != nil {
		t.Fatal(err)
	}
	if itemInSection(t, db, "Agents", agentPR) == nil {
		t.Error("rerunning the section took the PR out")
	}
	if err := ReprocessPR("acme", "widgets", 7); err != nil {
		t.Fatal(err)
	}
	if itemInSection(t, db, "Agents", agentPR) == nil {
		t.Error("reprocessing the PR took it out")
	}
}

func TestAddPRToSectionRefuses(t *testing.T) {
	db, pr, _ := sectionPRTestSetup(t)
	ref := forge.PRRef{Owner: "acme", Repo: "widgets", Number: 7}
	if _, err := AddPRToSection("Nowhere", ref); err == nil || !strings.Contains(err.Error(), `"Nowhere"`) {
		t.Errorf("an unknown section: %v", err)
	}
	if _, err := AddPRToSection("Agents", forge.PRRef{Owner: "acme", Repo: "widgets", Number: 8}); err == nil {
		t.Error("a PR that doesn't exist was added")
	}
	pr.set(func(f *fakePR) { f.state = "closed" })
	if _, err := AddPRToSection("Agents", ref); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("a closed PR: %v", err)
	}
	if prs, _ := db.GetSectionPRs(); len(prs) != 0 {
		t.Errorf("a refused PR is on record: %+v", prs)
	}
}

func TestRemovePRFromSection(t *testing.T) {
	db, _, _ := sectionPRTestSetup(t)
	ref := forge.PRRef{Owner: "acme", Repo: "widgets", Number: 7}
	if _, err := RemovePRFromSection("Agents", ref); err == nil {
		t.Error("removing a PR that wasn't added succeeded")
	}
	if _, err := AddPRToSection("Agents", ref); err != nil {
		t.Fatal(err)
	}
	if kept, err := RemovePRFromSection("Agents", forge.PRRef{Owner: "ACME", Repo: "Widgets", Number: 7}); err != nil || len(kept) > 0 {
		t.Errorf("RemovePRFromSection = %v, %v", kept, err)
	}
	if itemInSection(t, db, "Agents", agentPR) != nil {
		t.Error("the PR is still in the section")
	}

	// One a workflow lists too stays for as long as it does.
	if _, err := AddPRToSection("Agents", ref); err != nil {
		t.Fatal(err)
	}
	seedItem(t, db, "Agents", agentPR, "ready")
	kept, err := RemovePRFromSection("Agents", ref)
	if err != nil || !slices.Equal(kept, []string{"ready"}) {
		t.Errorf("RemovePRFromSection = %v, %v; want the workflow that lists it", kept, err)
	}
	if item := itemInSection(t, db, "Agents", agentPR); item == nil || !slices.Equal(item.GetWorkflows(), []string{"ready"}) {
		t.Errorf("row = %+v, want it left to the workflow", item)
	}
}

// A draft added to a section for drafts leaves it once it is ready for review.
func TestAnAddedDraftLeavesADraftsSectionOnceReady(t *testing.T) {
	ref := forge.PRRef{Owner: "acme", Repo: "widgets", Number: 7}
	draftsWorkflow := func(name string, filters ...string) config.RawWorkflow {
		return config.RawWorkflow{WorkflowType: "SyncReviewRequestsWorkflow", Name: name, Repos: []string{"acme/widgets"}, Filters: filters, SectionTitle: "Drafts"}
	}
	setup := func(t *testing.T, more ...config.RawWorkflow) (*database.DB, *fakePR) {
		db, pr, _ := sectionPRTestSetup(t)
		cfg := config.C()
		cfg.RawWorkflows = append(cfg.RawWorkflows, append(more, draftsWorkflow("drafts", "FilterIsDraft"))...)
		config.SetC(cfg)
		return db, pr
	}
	add := func(t *testing.T, db *database.DB) {
		t.Helper()
		if _, err := AddPRToSection("Drafts", ref); err != nil {
			t.Fatal(err)
		}
		if itemInSection(t, db, "Drafts", agentPR) == nil {
			t.Fatal("the PR isn't in the section once added")
		}
	}
	ready := func(f *fakePR) { f.ready = true }

	t.Run("at the next cycle", func(t *testing.T) {
		db, pr := setup(t)
		add(t, db)
		cycle()
		if itemInSection(t, db, "Drafts", agentPR) == nil {
			t.Fatal("a cycle took the draft out")
		}
		pr.set(ready)
		cycle()
		if item := itemInSection(t, db, "Drafts", agentPR); item != nil {
			t.Errorf("the ready PR is still in the section: %v", item.GetWorkflows())
		}
		if prs, _ := db.GetSectionPRs(); len(prs) != 0 {
			t.Errorf("the ready PR is still on record: %+v", prs)
		}
	})
	t.Run("when it is judged on its own", func(t *testing.T) {
		db, pr := setup(t)
		add(t, db)
		pr.set(ready)
		if err := ReprocessPR("acme", "widgets", 7); err != nil {
			t.Fatal(err)
		}
		if item := itemInSection(t, db, "Drafts", agentPR); item != nil {
			t.Errorf("the ready PR is still in the section: %v", item.GetWorkflows())
		}
	})
	t.Run("but not one added when ready", func(t *testing.T) {
		db, pr := setup(t)
		add(t, db)
		pr.set(ready)
		add(t, db)
		cycle()
		if itemInSection(t, db, "Drafts", agentPR) == nil {
			t.Error("a PR added when ready was taken out")
		}
	})
	t.Run("nor from a section that takes others too", func(t *testing.T) {
		db, pr := setup(t, draftsWorkflow("labelled", "FilterByLabel:x"))
		add(t, db)
		pr.set(ready)
		cycle()
		if itemInSection(t, db, "Drafts", agentPR) == nil {
			t.Error("the ready PR was taken out")
		}
	})
}
