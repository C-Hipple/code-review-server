package workflows

import (
	"crs/config"
	"crs/git_tools"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunSectionRunsOnlyTargetSectionWorkflows(t *testing.T) {
	db := warmTestDB(t)
	requested := fakeGitHub(t)

	// Stub mergeability lookup so tests never hit GitHub GraphQL/REST beyond fakeGitHub.
	oldLookup := lookupMergeability
	lookupMergeability = func(refs []git_tools.PRRef) (map[git_tools.PRRef]git_tools.Mergeability, error) {
		return map[git_tools.PRRef]git_tools.Mergeability{}, nil
	}
	t.Cleanup(func() { lookupMergeability = oldLookup })

	cfg := config.Config{
		DB:             db,
		GithubUsername: "me",
		SleepDuration:  10 * time.Minute,
		RawWorkflows: []config.RawWorkflow{
			{
				WorkflowType: "SyncReviewRequestsWorkflow",
				Name:         "alpha_wf",
				Repos:        []string{"acme/widgets"},
				SectionTitle: "Alpha",
			},
			{
				WorkflowType: "SyncReviewRequestsWorkflow",
				Name:         "beta_wf",
				Repos:        []string{"acme/other"},
				SectionTitle: "Beta",
			},
		},
	}
	config.SetC(cfg)
	t.Cleanup(func() { config.SetC(config.Config{}) })

	// Seed an item in Beta (including a retired workflow name) to verify
	// RunSection("Alpha") does not touch Beta at all.
	seedItem(t, db, "Beta", "acme/other-99", "retired_beta_wf")

	res, err := RunSection("Alpha")
	if err != nil {
		t.Fatalf("RunSection(Alpha) error: %v", err)
	}
	if res.Section != "Alpha" || res.WorkflowsRun != 1 || res.Added != 1 {
		t.Fatalf("unexpected SectionRunResult: %+v", res)
	}

	paths := requested()
	if !slices.Contains(paths, "/repos/acme/widgets/pulls") {
		t.Errorf("expected Alpha's repo to be fetched; got %v", paths)
	}
	for _, p := range paths {
		if strings.Contains(p, "acme/other") {
			t.Errorf("RunSection(Alpha) should not fetch Beta's repo; got %v", paths)
		}
	}

	if item := itemInSection(t, db, "Alpha", "acme/widgets-1"); item == nil {
		t.Error("expected PR #1 to be added to Alpha")
	}
	betaItem := itemInSection(t, db, "Beta", "acme/other-99")
	if betaItem == nil {
		t.Fatal("expected Beta's item to remain untouched")
	}
	if got := betaItem.GetWorkflows(); len(got) != 1 || got[0] != "retired_beta_wf" {
		t.Errorf("expected Beta item's ownership to stay intact, got %v", got)
	}
}

func TestRunSectionSkipsHistoryCheckAndLeavesCycleTimerUntouched(t *testing.T) {
	db := warmTestDB(t)
	_ = fakeGitHub(t)

	oldLookup := lookupMergeability
	lookupMergeability = func(refs []git_tools.PRRef) (map[git_tools.PRRef]git_tools.Mergeability, error) {
		return map[git_tools.PRRef]git_tools.Mergeability{}, nil
	}
	t.Cleanup(func() { lookupMergeability = oldLookup })

	cfg := config.Config{
		DB:             db,
		GithubUsername: "me",
		SleepDuration:  10 * time.Minute,
		RawWorkflows: []config.RawWorkflow{
			{
				WorkflowType: "SyncReviewRequestsWorkflow",
				Name:         "alpha_wf",
				Repos:        []string{"acme/widgets"},
				SectionTitle: "Alpha",
			},
		},
	}
	config.SetC(cfg)
	t.Cleanup(func() { config.SetC(config.Config{}) })

	// Record a cycle completion right now so a normal scheduled run would skip
	// because elapsed < sleepTime/2.
	if err := db.LogWorkflowCycle(); err != nil {
		t.Fatalf("LogWorkflowCycle: %v", err)
	}
	lastBefore, err := db.GetLastWorkflowCycleTime()
	if err != nil {
		t.Fatalf("GetLastWorkflowCycleTime: %v", err)
	}
	var cycleRowsBefore int
	if err := db.QueryRow("SELECT COUNT(*) FROM WorkflowCycleLog").Scan(&cycleRowsBefore); err != nil {
		t.Fatalf("count WorkflowCycleLog: %v", err)
	}

	// Set a known webhook lastFullRefresh timestamp and verify RunSection does
	// not modify it.
	knownRefresh := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	lastFullRefresh.mu.Lock()
	prevRefresh := lastFullRefresh.at
	lastFullRefresh.at = knownRefresh
	lastFullRefresh.mu.Unlock()
	t.Cleanup(func() {
		lastFullRefresh.mu.Lock()
		lastFullRefresh.at = prevRefresh
		lastFullRefresh.mu.Unlock()
	})

	res, err := RunSection("Alpha")
	if err != nil {
		t.Fatalf("RunSection(Alpha) error: %v", err)
	}
	if res.WorkflowsRun != 1 || res.Added != 1 {
		t.Fatalf("expected RunSection to run despite recent cycle log, got %+v", res)
	}

	// WorkflowCycleLog must not have a new row.
	var cycleRowsAfter int
	if err := db.QueryRow("SELECT COUNT(*) FROM WorkflowCycleLog").Scan(&cycleRowsAfter); err != nil {
		t.Fatalf("count WorkflowCycleLog after: %v", err)
	}
	if cycleRowsAfter != cycleRowsBefore {
		t.Errorf("WorkflowCycleLog row count changed from %d to %d", cycleRowsBefore, cycleRowsAfter)
	}
	lastAfter, err := db.GetLastWorkflowCycleTime()
	if err != nil {
		t.Fatalf("GetLastWorkflowCycleTime after: %v", err)
	}
	if !lastAfter.Equal(lastBefore) {
		t.Errorf("last workflow cycle time changed from %v to %v", lastBefore, lastAfter)
	}

	// Webhook full-refresh timer must be untouched.
	lastFullRefresh.mu.Lock()
	afterRefresh := lastFullRefresh.at
	lastFullRefresh.mu.Unlock()
	if !afterRefresh.Equal(knownRefresh) {
		t.Errorf("lastFullRefresh changed from %v to %v", knownRefresh, afterRefresh)
	}

	// APICallStats (cycle-cadence history) must not record an extra cycle row.
	var statsRows int
	if err := db.QueryRow("SELECT COUNT(*) FROM APICallStats").Scan(&statsRows); err != nil {
		t.Fatalf("count APICallStats: %v", err)
	}
	if statsRows != 0 {
		t.Errorf("expected 0 APICallStats rows from on-demand section run, got %d", statsRows)
	}
}

func TestRunSectionBypassesWebhookCacheWithoutAlteringCoverage(t *testing.T) {
	env := newWebhookTestEnv(t)
	requested := fakeGitHub(t)

	cfg := config.C()
	cfg.Repos = []string{"acme/widgets"}
	cfg.GithubUsername = "me"
	cfg.SleepDuration = 10 * time.Minute
	cfg.RawWorkflows = []config.RawWorkflow{
		{
			WorkflowType: "SyncReviewRequestsWorkflow",
			Name:         "all",
			SectionTitle: "Reviews",
		},
	}
	config.SetC(cfg)

	key := whKey(1)
	seedCachedPR(t, env.db, key, "head1")
	trackItem(t, env.db, key)
	env.db.RecordPRMergeability(1, whRepo, "head1", git_tools.MergeabilityMergeable)
	markMergeabilityChecked(git_tools.PRRef{Owner: whOwner, Repo: whRepo, Number: 1}, time.Now())
	t.Cleanup(func() { pruneWebhookMemory(time.Now().Add(time.Hour)) })

	asked := 0
	oldLookup := lookupMergeability
	lookupMergeability = func(refs []git_tools.PRRef) (map[git_tools.PRRef]git_tools.Mergeability, error) {
		asked += len(refs)
		return map[git_tools.PRRef]git_tools.Mergeability{}, nil
	}
	t.Cleanup(func() { lookupMergeability = oldLookup })

	// Trust webhooks for acme/widgets before RunSection.
	cov := newWebhookCoverage([]string{"acme/widgets"})
	activeCoverage.Store(cov)
	t.Cleanup(func() { activeCoverage.Store(nil) })

	if _, err := RunSection("Reviews"); err != nil {
		t.Fatalf("RunSection(Reviews) error: %v", err)
	}

	paths := requested()
	if !slices.Contains(paths, "/repos/acme/widgets/pulls/1/reviews") {
		t.Errorf("expected RunSection to bypass webhook cache and fetch reviews fresh; got %v", paths)
	}
	if asked == 0 {
		t.Error("expected RunSection to re-check mergeability rather than using webhook memo")
	}
	if activeCoverage.Load() != cov {
		t.Error("RunSection altered activeCoverage")
	}
	if bypassWebhookCache.Load() {
		t.Error("bypassWebhookCache was not cleared after RunSection")
	}
}

func TestRunSectionPrunesRemovedPRsInSection(t *testing.T) {
	db := warmTestDB(t)
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")

	// Fake GitHub returning an empty PR list for acme/widgets.
	var mu sync.Mutex
	var hits int
	old := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		hits++
		mu.Unlock()
		rec := httptest.NewRecorder()
		rec.Header().Set("Content-Type", "application/json")
		rec.Write([]byte(`[]`))
		resp := rec.Result()
		resp.Request = r
		return resp, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })

	cfg := config.Config{
		DB:             db,
		GithubUsername: "me",
		SleepDuration:  10 * time.Minute,
		RawWorkflows: []config.RawWorkflow{
			{
				WorkflowType: "SyncReviewRequestsWorkflow",
				Name:         "alpha_wf",
				Repos:        []string{"acme/widgets"},
				SectionTitle: "Alpha",
			},
		},
	}
	config.SetC(cfg)
	t.Cleanup(func() { config.SetC(config.Config{}) })

	// Seed an item previously claimed by alpha_wf and one claimed by a deleted
	// workflow in the same section.
	seedItem(t, db, "Alpha", "acme/widgets-42", "alpha_wf")
	seedItem(t, db, "Alpha", "acme/widgets-43", "old_removed_wf")

	res, err := RunSection("Alpha")
	if err != nil {
		t.Fatalf("RunSection(Alpha) error: %v", err)
	}
	if res.Deleted != 1 {
		t.Errorf("expected 1 deleted item from alpha_wf, got %+v", res)
	}
	if itemInSection(t, db, "Alpha", "acme/widgets-42") != nil {
		t.Error("expected acme/widgets-42 to be pruned from Alpha")
	}
	if itemInSection(t, db, "Alpha", "acme/widgets-43") != nil {
		t.Error("expected stale workflow item acme/widgets-43 to be pruned from Alpha")
	}
}

func TestRunSectionValidationErrors(t *testing.T) {
	db := warmTestDB(t)
	config.SetC(config.Config{
		DB: db,
		RawWorkflows: []config.RawWorkflow{
			{
				WorkflowType: "SyncReviewRequestsWorkflow",
				Name:         "alpha_wf",
				Repos:        []string{"acme/widgets"},
				SectionTitle: "Alpha",
			},
		},
	})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	if _, err := RunSection("   "); err == nil {
		t.Error("expected error for blank section name")
	}
	if _, err := RunSection("Does Not Exist"); err == nil {
		t.Error("expected error for section with no configured workflows")
	}
}
