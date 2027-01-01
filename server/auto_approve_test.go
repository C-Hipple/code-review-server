package server

import (
	"context"
	"crs/ai"
	"crs/config"
	"crs/database"
	"crs/decisions"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// verdictDecider answers every auto-approve decision with one verdict and
// records what it was asked.
type verdictDecider struct {
	verdict string
	mu      sync.Mutex
	inputs  []string
}

func (d *verdictDecider) Name() string  { return "fake-decisions" }
func (d *verdictDecider) Model() string { return "fake-decision-model" }
func (d *verdictDecider) Decide(_ context.Context, req decisions.Request) (*decisions.Response, error) {
	d.mu.Lock()
	d.inputs = append(d.inputs, req.Input[0].Text)
	d.mu.Unlock()
	return &decisions.Response{Answers: map[string]decisions.Answer{
		"auto_approve": {Type: decisions.Choice, Choice: d.verdict, Confidence: 0.8,
			Probabilities: map[string]float64{d.verdict: 0.8}},
		"review_ease": {Type: decisions.Score, Score: 0, Confidence: 0.9, Probabilities: map[string]float64{"0": 0.9, "1": 0.1}},
	}}, nil
}

func (d *verdictDecider) asked() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.inputs...)
}

// autoApproveConfig turns auto-approve on for the "Team" section, reading the
// plugins "security", which runs on its own, and "lint", which only runs on
// demand, and leaves "Mine" alone.
func autoApproveConfig(db *database.DB, security, lint string, features ...config.AIFeature) config.Config {
	return config.Config{
		DB:            db,
		SleepDuration: 10 * time.Minute,
		AIFeatures:    features,
		Plugins: []config.Plugin{
			{Name: "security", Command: security},
			{Name: "lint", Command: lint, OnlyOnDemand: true},
		},
		RawWorkflows: []config.RawWorkflow{
			{WorkflowType: "SyncReviewRequestsWorkflow", Name: "Team workflow", SectionTitle: "Team",
				AutoApprove: true, AutoApprovePlugins: []string{"security", "lint"}, AutoApprovePrompt: "Docs changes are fine."},
			{WorkflowType: "SyncReviewRequestsWorkflow", Name: "Mine workflow", SectionTitle: "Mine"},
		},
	}
}

// alwaysRunningChecks is cfg with the Team section always running its checks.
func alwaysRunningChecks(cfg config.Config) config.Config {
	cfg.RawWorkflows = slices.Clone(cfg.RawWorkflows)
	cfg.RawWorkflows[0].AlwaysRunPlugins = cfg.RawWorkflows[0].AutoApprovePlugins
	return cfg
}

// useAutoApproveRunner swaps in a runner with the real auto-approve and
// review-ease features, answered by decider.
func useAutoApproveRunner(t *testing.T, decider ai.Decider) *ai.Runner {
	t.Helper()
	r := useAIRunner(t, ai.ReviewEase{}, ai.AutoApprove{})
	r.NewDecider = func(config.AIProviderChoice) (ai.Decider, error) { return decider, nil }
	r.NewProvider = func(config.AIProviderChoice) (ai.Provider, error) { return &recordingProvider{}, nil }
	return r
}

// writePluginScript writes a plugin that prints output whatever it is given.
func writePluginScript(t *testing.T, output string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "output"), []byte(output), 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "plugin.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat '"+filepath.Join(dir, "output")+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func waitForAutoApprove(t *testing.T, db *database.DB) database.AIResult {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		stored, ok, _ := db.GetAIResult(aiOwner, aiRepo, aiNumber, ai.AutoApproveID)
		if ok && !aiRunner.Running(aiOwner, aiRepo, aiNumber, ai.AutoApproveID) {
			return stored
		}
		if time.Now().After(deadline) {
			t.Fatal("no auto-approve verdict after 10s")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAutoApproveDecidesOnceTheSectionsChecksHaveRun(t *testing.T) {
	t.Setenv("CRS_HOME", t.TempDir())
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")
	db := setupTestDB(t)
	security, securityLog := runLogScript(t, "security")
	lint, lintLog := runLogScript(t, "lint")
	config.SetC(alwaysRunningChecks(autoApproveConfig(db, security, lint)))
	t.Cleanup(func() { config.SetC(config.Config{}) })
	decider := &verdictDecider{verdict: ai.VerdictYes}
	useAutoApproveRunner(t, decider)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(true))
	putPRInSection(t, db, "Team")

	// Nothing has run at the head yet: nothing to decide.
	checkAutoApprove(aiOwner, aiRepo, aiNumber)
	if len(decider.asked()) != 0 {
		t.Fatal("decided before the checks ran")
	}
	if badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber); badge == nil || badge.Status != ai.StatusNotRun || badge.Verdict != "" {
		t.Errorf("badge before any verdict = %+v", badge)
	}

	// The workflow writes the PR into the section: it always runs the checks,
	// the deferred one included, and the decision follows them.
	RunSectionPlugins(aiOwner, aiRepo, aiNumber)
	if len(runs(t, securityLog)) != 1 || len(runs(t, lintLog)) != 1 {
		t.Fatalf("checks ran %q and %q", runs(t, securityLog), runs(t, lintLog))
	}
	stored := waitForAutoApprove(t, db)
	report, ok := ai.StoredAutoApprove(stored.Result)
	if stored.Status != ai.StatusSuccess || !ok || report.Verdict != ai.VerdictYes || stored.SHA != "sha-1" {
		t.Fatalf("stored = %+v (%+v)", stored, report)
	}
	asked := decider.asked()
	if len(asked) != 1 {
		t.Fatalf("%d decisions, want 1", len(asked))
	}
	for _, want := range []string{"Docs changes are fine.", "=== Check 1: security — ran ===\nreport", "=== Check 2: lint — ran ===\nreport"} {
		if !strings.Contains(asked[0], want) {
			t.Errorf("the decision's input is missing %q:\n%s", want, asked[0])
		}
	}

	// Its result covers what it read, so looking again decides nothing.
	checkAutoApprove(aiOwner, aiRepo, aiNumber)
	RunSectionPlugins(aiOwner, aiRepo, aiNumber)
	time.Sleep(50 * time.Millisecond)
	if n := len(decider.asked()); n != 1 {
		t.Errorf("%d decisions for unchanged checks, want 1", n)
	}

	// The verdict shows in the list, the org headline and the PR's metadata.
	items, err := NewOrgRenderer(db).GetAllReviewItems()
	if err != nil || len(items) != 1 || items[0].AutoApprove == nil || items[0].AutoApprove.Verdict != ai.VerdictYes ||
		items[0].AutoApprove.Label != "Yes — direct approve" || items[0].AutoApprove.Stale {
		t.Fatalf("items = %+v (%v)", items, err)
	}
	org, _, _ := NewOrgRenderer(db).RenderAndGetItems(RenderOptions{})
	if !strings.Contains(org, ":auto_yes:") {
		t.Errorf("org headline has no verdict tag:\n%s", org)
	}
	details, err := GetPRDetails(aiOwner, aiRepo, aiNumber, false)
	if err != nil || details.Metadata.AutoApprove == nil || details.Metadata.AutoApprove.Verdict != ai.VerdictYes {
		t.Errorf("metadata badge = %+v (%v)", details.Metadata.AutoApprove, err)
	}
	if out, _ := aiFeatureOutput(aiOwner, aiRepo, aiNumber, ai.AutoApprove{}); out.Stale || out.Status != ai.StatusSuccess {
		t.Errorf("GetAIOutput = %+v", out)
	}

	// A rerun check with new output makes the verdict stale until it is
	// decided again.
	if _, err := db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, "lint", "1 warning", "success", "sha-1", "rerun"); err != nil {
		t.Fatal(err)
	}
	if out, _ := aiFeatureOutput(aiOwner, aiRepo, aiNumber, ai.AutoApprove{}); !out.Stale {
		t.Error("a check's new output should make the verdict stale")
	}
	checkAutoApprove(aiOwner, aiRepo, aiNumber)
	waitForAutoApprove(t, db)
	if asked := decider.asked(); len(asked) != 2 || !strings.Contains(asked[1], "1 warning") {
		t.Errorf("decisions = %d, the last reading %q", len(asked), asked[len(asked)-1])
	}

	// A push: the verdict is for an older commit, and leaves the headline.
	if err := db.UpsertPullRequest(aiNumber, aiRepo, "sha-2", "base-1", aiTestDiff); err != nil {
		t.Fatal(err)
	}
	if badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber); badge == nil || !badge.Stale || badge.Verdict != ai.VerdictYes {
		t.Errorf("badge after a push = %+v", badge)
	}
	if org, _, _ := NewOrgRenderer(db).RenderAndGetItems(RenderOptions{}); strings.Contains(org, ":auto_") {
		t.Errorf("a stale verdict stays in the headline:\n%s", org)
	}
}

// TestAutoApproveFollowsAChecksOwnRating runs a check that rates the PR block
// against a decision that would approve it: the verdict is no everywhere it
// shows, without the decision's confidence, and a rerun that passes the PR
// asks again.
func TestAutoApproveFollowsAChecksOwnRating(t *testing.T) {
	t.Setenv("CRS_HOME", t.TempDir())
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")
	db := setupTestDB(t)
	security := writePluginScript(t, `{"body": {"body_type": "markdown", "body_content": "Report"},
		"auto_approve": {"rating": "block", "notes": "GET /admin has no guard."}}`)
	lint, _ := runLogScript(t, "lint")
	config.SetC(alwaysRunningChecks(autoApproveConfig(db, security, lint)))
	t.Cleanup(func() { config.SetC(config.Config{}) })
	decider := &verdictDecider{verdict: ai.VerdictYes}
	useAutoApproveRunner(t, decider)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(true))
	putPRInSection(t, db, "Team")

	RunSectionPlugins(aiOwner, aiRepo, aiNumber)
	stored := waitForAutoApprove(t, db)
	report, ok := ai.StoredAutoApprove(stored.Result)
	if !ok || report.Verdict != ai.VerdictNo || report.LoweredFrom != ai.VerdictYes || report.Lowered != "rated block by security" {
		t.Fatalf("report = %+v", report)
	}
	want := []ai.CheckSummary{
		{Name: "security", Status: ai.StatusSuccess, Rating: "block", Notes: "GET /admin has no guard."},
		{Name: "lint", Status: ai.StatusSuccess},
	}
	if !slices.Equal(report.Checks, want) {
		t.Errorf("checks = %+v, want %+v", report.Checks, want)
	}
	if asked := decider.asked(); len(asked) != 1 || !strings.Contains(asked[0], "Its own rating: block — GET /admin has no guard.") {
		t.Errorf("the decision read %q", asked)
	}
	badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber)
	if badge == nil || badge.Verdict != ai.VerdictNo || badge.Label != "No — don't approve" || badge.Confidence != nil {
		t.Errorf("badge = %+v, want a no without the confidence in a yes", badge)
	}
	if org, _, _ := NewOrgRenderer(db).RenderAndGetItems(RenderOptions{}); !strings.Contains(org, ":auto_no:") {
		t.Errorf("org headline:\n%s", org)
	}

	// The same report with another rating is another input: decided again.
	if _, err := db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, "security", `{"body": {"body_type": "markdown", "body_content": "Report"},
		"auto_approve": {"rating": "pass", "notes": "The route is behind the admin guard."}}`, "success", "sha-1", "rerun"); err != nil {
		t.Fatal(err)
	}
	if out, _ := aiFeatureOutput(aiOwner, aiRepo, aiNumber, ai.AutoApprove{}); !out.Stale {
		t.Error("a check's new rating should make the verdict stale")
	}
	checkAutoApprove(aiOwner, aiRepo, aiNumber)
	waitForAutoApprove(t, db)
	badge = prAutoApproveBadge(aiOwner, aiRepo, aiNumber)
	if badge == nil || badge.Verdict != ai.VerdictYes || badge.Confidence == nil {
		t.Errorf("badge once the check passes = %+v", badge)
	}
}

func TestAutoApproveReadinessFollowsTheChecksAtTheHead(t *testing.T) {
	db := aiTestSetup(t, nil)
	config.SetC(autoApproveConfig(db, "true", "true"))
	useAIRunner(t, ai.ReviewEase{}, ai.AutoApprove{})
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))

	if _, ok := readAutoApproveState(aiOwner, aiRepo, aiNumber); ok {
		t.Fatal("a PR in no section has no auto-approve state")
	}
	putInSection(t, db, "Mine", aiOwner, aiRepo, aiNumber)
	if _, ok := readAutoApproveState(aiOwner, aiRepo, aiNumber); ok {
		t.Fatal("Mine doesn't turn auto-approve on")
	}
	if prAutoApproveBadge(aiOwner, aiRepo, aiNumber) != nil {
		t.Error("no badge outside an auto-approve section")
	}
	putInSection(t, db, "Team", aiOwner, aiRepo, aiNumber)

	store := func(plugin, result, status, sha, callType string) {
		t.Helper()
		if _, err := db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, plugin, result, status, sha, callType); err != nil {
			t.Fatal(err)
		}
	}
	state := func() autoApproveState {
		t.Helper()
		st, ok := readAutoApproveState(aiOwner, aiRepo, aiNumber)
		if !ok {
			t.Fatal("no state for a PR in Team")
		}
		return st
	}
	statuses := func(st autoApproveState) string {
		var out []string
		for _, c := range st.input.Checks {
			out = append(out, c.Name+"="+c.Status)
		}
		return strings.Join(out, ",")
	}

	if st := state(); st.ready || statuses(st) != "security=not-run,lint=not-run" || st.input.Sections[0] != "Team" {
		t.Errorf("nothing run: ready %v, %s", st.ready, statuses(st))
	}
	// An automatic result is as good as one someone asked for.
	store("security", "clean", "success", "sha-1", "automatic")
	store("lint", "clean", "success", "sha-1", "explicit")
	if st := state(); !st.ready || statuses(st) != "security=success,lint=success" {
		t.Errorf("both clean: ready %v, %s", st.ready, statuses(st))
	}
	// Unless the section always runs the plugin: its own run replaces the
	// automatic one, so the decision waits for that.
	checksOnly := config.C()
	config.SetC(alwaysRunningChecks(checksOnly))
	if st := state(); st.ready || statuses(st) != "security=success,lint=success" {
		t.Errorf("automatic result the section replaces: ready %v, %s", st.ready, statuses(st))
	}
	store("security", "clean", "success", "sha-1", "explicit")
	if st := state(); !st.ready {
		t.Error("the section's own run should settle the check")
	}
	config.SetC(checksOnly)
	store("lint", "", "pending", "sha-1", "explicit")
	if st := state(); st.ready || statuses(st) != "security=success,lint=pending" {
		t.Errorf("one running: ready %v, %s", st.ready, statuses(st))
	}
	// A failed run settles a check as much as a clean one.
	store("lint", "boom", "error", "sha-1", "explicit")
	st := state()
	if !st.ready || statuses(st) != "security=success,lint=error" || st.input.Checks[1].Body != "boom" {
		t.Errorf("both settled: ready %v, %s", st.ready, statuses(st))
	}
	settled := st.digest()

	// With review-ease on, the decision also waits for its rating of the head,
	// asking for one when none is in flight.
	cfg := config.C()
	cfg.AIFeatures = []config.AIFeature{{ID: ai.ReviewEaseID, Enabled: true}}
	config.SetC(cfg)
	if st := state(); st.ready || !st.easeDue {
		t.Errorf("unrated: ready %v, ease due %v", st.ready, st.easeDue)
	}
	encoded, _ := ai.Result{Report: ai.ReviewEaseReport{Rating: ai.EaseHard}}.Encode()
	if err := db.UpsertAIResult(aiOwner, aiRepo, aiNumber, ai.ReviewEaseID, encoded, ai.StatusSuccess, "sha-1", ai.CodeOnlyDigest); err != nil {
		t.Fatal(err)
	}
	if st := state(); !st.ready || st.easeDue || st.input.ReviewEase != ai.EaseHard || st.digest() == settled {
		t.Errorf("rated: ready %v, ease due %v, ease %q", st.ready, st.easeDue, st.input.ReviewEase)
	}

	// Results for another head say nothing about this one.
	if err := db.UpsertPullRequest(aiNumber, aiRepo, "sha-2", "base-1", aiTestDiff); err != nil {
		t.Fatal(err)
	}
	if st := state(); st.ready || !st.easeDue || statuses(st) != "security=not-run,lint=not-run" || st.input.ReviewEase != "" {
		t.Errorf("new head: ready %v, %s", st.ready, statuses(st))
	}
}

func TestAutoApproveLeavesAClosedPRAlone(t *testing.T) {
	t.Setenv("CRS_HOME", t.TempDir())
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")
	db := setupTestDB(t)
	config.SetC(autoApproveConfig(db, "true", "true"))
	t.Cleanup(func() { config.SetC(config.Config{}) })
	decider := &verdictDecider{verdict: ai.VerdictYes}
	useAutoApproveRunner(t, decider)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	putInSection(t, db, "Team", aiOwner, aiRepo, aiNumber)
	for _, plugin := range []string{"security", "lint"} {
		if _, err := db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, plugin, "clean", "success", "sha-1", "explicit"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertPRMetadataCache(aiOwner, aiRepo, aiNumber, `{"state":"merged"}`); err != nil {
		t.Fatal(err)
	}
	checkAutoApprove(aiOwner, aiRepo, aiNumber)
	time.Sleep(50 * time.Millisecond)
	if len(decider.asked()) != 0 {
		t.Error("decided on a merged PR")
	}

	// Reopened, it is decided like any other.
	if err := db.UpsertPRMetadataCache(aiOwner, aiRepo, aiNumber, `{"state":"open"}`); err != nil {
		t.Fatal(err)
	}
	checkAutoApprove(aiOwner, aiRepo, aiNumber)
	if stored := waitForAutoApprove(t, db); stored.Status != ai.StatusSuccess {
		t.Errorf("stored = %+v", stored)
	}
}

func TestAutoApproveChangeNamesTheVerdict(t *testing.T) {
	db := aiTestSetup(t, nil)
	if c := autoApproveChange(aiOwner, aiRepo, aiNumber, ai.StatusError); c.Event != AutoApproveEvent ||
		len(c.Changes) != 1 || c.Changes[0] != "sections" || c.Summary != "" {
		t.Errorf("change = %+v", c)
	}
	encoded, _ := ai.Result{Report: ai.AutoApproveReport{Verdict: ai.VerdictMaybe, Label: ai.AutoApproveLabels[ai.VerdictMaybe]}}.Encode()
	if err := db.UpsertAIResult(aiOwner, aiRepo, aiNumber, ai.AutoApproveID, encoded, ai.StatusSuccess, "sha-1", "d"); err != nil {
		t.Fatal(err)
	}
	if c := autoApproveChange(aiOwner, aiRepo, aiNumber, ai.StatusSuccess); c.Summary != "auto-approve: Maybe — give it a once-over" || c.HeadSHA != "sha-1" {
		t.Errorf("change = %+v", c)
	}
}

// putPRInSection is putInSection with the detail lines a workflow writes, so
// the review list reads the item as acme/widgets#42.
func putPRInSection(t *testing.T, db *database.DB, section string) {
	t.Helper()
	s, err := db.GetOrCreateSection(section, 0)
	if err != nil {
		t.Fatal(err)
	}
	identifier := fmt.Sprintf("%s/%s-%d", aiOwner, aiRepo, aiNumber)
	details := []string{fmt.Sprintf("%d", aiNumber), fmt.Sprintf("Repo: %s/%s", aiOwner, aiRepo)}
	if _, err := db.UpsertItemWithWorkflow(s.ID, identifier, "TODO", "Add greeting helper", details, nil, 0, section+" workflow"); err != nil {
		t.Fatal(err)
	}
}

// A check whose run was lost with its process (a restart mid-run) leaves its
// row "pending" for good. Once the plugin timeout has passed, the row settles
// nothing: the check reads as not run, and a section that always runs it does
// so again, so the decision isn't held up until the next push.
func TestAutoApproveRerunsAChecksLostRun(t *testing.T) {
	t.Setenv("CRS_HOME", t.TempDir())
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")
	db := setupTestDB(t)
	security, securityLog := runLogScript(t, "security")
	lint, lintLog := runLogScript(t, "lint")
	config.SetC(alwaysRunningChecks(autoApproveConfig(db, security, lint)))
	t.Cleanup(func() { config.SetC(config.Config{}) })
	decider := &verdictDecider{verdict: ai.VerdictYes}
	useAutoApproveRunner(t, decider)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(true))
	putPRInSection(t, db, "Team")

	if _, err := db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, "security", "clean", "success", "sha-1", "explicit"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, "lint", "", "pending", "sha-1", "explicit"); err != nil {
		t.Fatal(err)
	}
	checks := func() string {
		t.Helper()
		st, ok := readAutoApproveState(aiOwner, aiRepo, aiNumber)
		if !ok {
			t.Fatal("no state for a PR in Team")
		}
		var out []string
		for _, c := range st.input.Checks {
			out = append(out, c.Name+"="+c.Status)
		}
		return strings.Join(out, ",")
	}

	// Within the plugin timeout the run may still be going: it settles the
	// check, and the section waits for it.
	if got := checks(); got != "security=success,lint=pending" {
		t.Errorf("a running check: %s", got)
	}
	RunSectionPlugins(aiOwner, aiRepo, aiNumber)
	if n := len(runs(t, lintLog)); n != 0 {
		t.Fatalf("lint ran %d times while its run could still be going", n)
	}

	// Past it, the run is lost.
	saved := lostPendingAfter
	lostPendingAfter = time.Millisecond
	t.Cleanup(func() { lostPendingAfter = saved })
	time.Sleep(10 * time.Millisecond)
	if got := checks(); got != "security=success,lint=not-run" {
		t.Errorf("a lost run: %s", got)
	}
	RunSectionPlugins(aiOwner, aiRepo, aiNumber)
	if len(runs(t, lintLog)) != 1 || len(runs(t, securityLog)) != 0 {
		t.Fatalf("checks ran %q and %q, want lint alone", runs(t, securityLog), runs(t, lintLog))
	}
	if stored := waitForAutoApprove(t, db); stored.Status != ai.StatusSuccess {
		t.Errorf("stored = %+v", stored)
	}
}

// A verdict stored while no section held the PR (asked for by name, say)
// judged nothing; once a section holds it, its badge waits for the checks
// rather than repeating that there wasn't enough to decide on.
func TestAutoApproveBadgeIgnoresAResultFromOutsideTheSections(t *testing.T) {
	db := aiTestSetup(t, nil)
	config.SetC(autoApproveConfig(db, "true", "true"))
	useAIRunner(t, ai.ReviewEase{}, ai.AutoApprove{})
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))

	encoded, _ := ai.Result{Body: ai.Body{BodyType: ai.BodyMarkdown, BodyContent: "Not in a section."}}.Encode()
	if err := db.UpsertAIResult(aiOwner, aiRepo, aiNumber, ai.AutoApproveID, encoded, ai.StatusInsufficientInput, "sha-1", ai.NoAutoApproveDigest); err != nil {
		t.Fatal(err)
	}
	putInSection(t, db, "Team", aiOwner, aiRepo, aiNumber)
	if badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber); badge == nil || badge.Status != ai.StatusNotRun {
		t.Errorf("badge = %+v, want not-run", badge)
	}

	// A result from inside the section is shown as it is.
	if err := db.UpsertAIResult(aiOwner, aiRepo, aiNumber, ai.AutoApproveID, encoded, ai.StatusInsufficientInput, "sha-1", "d"); err != nil {
		t.Fatal(err)
	}
	if badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber); badge == nil || badge.Status != ai.StatusInsufficientInput {
		t.Errorf("badge = %+v, want insufficient-input", badge)
	}
}

// A decision starting is announced as a change to the PR's row, so a review
// list shows its badge running; the review itself follows the AI output.
func TestAutoApproveAnnouncesADecisionStarting(t *testing.T) {
	aiTestSetup(t, nil)
	out := subscribedNotifier(t)

	onAIOutputChanged(aiOwner, aiRepo, aiNumber, ai.AutoApproveID, ai.StatusPending)
	onAIOutputChanged(aiOwner, aiRepo, aiNumber, ai.ReviewEaseID, ai.StatusPending)

	var updates []string
	deadline := time.After(2 * time.Second)
	for len(updates) < 1 {
		select {
		case line := <-out:
			if strings.Contains(line, `"method":"`+PRUpdatedMethod+`"`) {
				updates = append(updates, line)
			}
		case <-deadline:
			t.Fatal("no PR update for a decision starting")
		}
	}
	if !strings.Contains(updates[0], `"event":"`+AutoApproveEvent+`"`) || !strings.Contains(updates[0], `"sections"`) {
		t.Errorf("update = %s", updates[0])
	}
	select {
	case line := <-out:
		if strings.Contains(line, PRUpdatedMethod) {
			t.Errorf("review-ease starting announced a PR change: %s", line)
		}
	case <-time.After(100 * time.Millisecond):
	}
}

// Plugins and AI features aren't shown the PR's last auto-approve verdict:
// a check leaning on it would feed the next decision its own answer.
func TestPluginMetadataLeavesOutTheVerdict(t *testing.T) {
	md := PRMetadata{Title: "Add greeting helper", AutoApprove: &AutoApproveBadge{Verdict: ai.VerdictYes, Status: ai.StatusSuccess}}
	data, err := pluginMetadataJSON(md)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "auto_approve") || !strings.Contains(string(data), "Add greeting helper") {
		t.Errorf("metadata = %s", data)
	}
	if md.AutoApprove == nil {
		t.Error("the caller's metadata lost its verdict")
	}
}
