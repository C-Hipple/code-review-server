package server

import (
	"crs/ai"
	"crs/config"
	"crs/database"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// waitSetup seeds the test PR at sha-1, in the Team section of
// autoApproveConfig, with a decision that would say yes.
func waitSetup(t *testing.T) (*database.DB, *verdictDecider) {
	t.Helper()
	db := aiTestSetup(t, nil)
	config.SetC(autoApproveConfig(db, "true", "true"))
	decider := &verdictDecider{verdict: ai.VerdictYes}
	useAutoApproveRunner(t, decider)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(true))
	putPRInSection(t, db, "Team")
	return db, decider
}

func storeCheck(t *testing.T, db *database.DB, plugin, status, callType string) {
	t.Helper()
	if _, err := db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, plugin, "clean", status, "sha-1", callType); err != nil {
		t.Fatal(err)
	}
}

// Auto-approve runs none of its checks: a plugin that only runs on demand
// stays unrun in an auto-approve section, and the PR says that this is why it
// has no verdict, and what to do about it. Asked for, it runs, and the decision
// follows, going by the other check's automatic run as it is.
func TestAutoApproveWaitsForChecksItDoesNotRun(t *testing.T) {
	db, decider := waitSetup(t)
	security, securityLog := runLogScript(t, "security")
	lint, lintLog := runLogScript(t, "lint")
	config.SetC(autoApproveConfig(db, security, lint))

	// The workflow writes the PR into the section, and the post-update hooks
	// run the plugins that run on their own.
	RunSectionPlugins(aiOwner, aiRepo, aiNumber)
	if n := len(runs(t, securityLog)) + len(runs(t, lintLog)); n != 0 {
		t.Fatalf("auto-approve ran %d check(s) itself", n)
	}
	RunPlugins(aiOwner, aiRepo, aiNumber, "sha-1", aiTestDiff, "[]", "{}", "alice/greeting")
	if got := runs(t, securityLog); len(got) != 1 || !strings.Contains(got[0], "--call-type automatic") {
		t.Fatalf("security ran %q, want one automatic run", got)
	}
	RunSectionPlugins(aiOwner, aiRepo, aiNumber)
	if got := runs(t, lintLog); len(got) != 0 {
		t.Fatalf("lint ran %q without being asked for", got)
	}
	if len(decider.asked()) != 0 {
		t.Fatal("decided before every check had run")
	}

	want := &AutoApproveWait{
		Reason:     "lint hasn't run on this commit: it only runs on demand.",
		Suggestion: `Run it on this PR, or set it to auto-run in "Team" (AlwaysRunPlugins) to have it run on every PR there.`,
		Checks:     []AutoApproveWaitingCheck{{Name: "lint", Status: ai.CheckNotRun, OnDemand: true}},
		Sections:   []string{"Team"},
	}
	badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber)
	if badge == nil || badge.Status != ai.StatusNotRun || !reflect.DeepEqual(badge.Waiting, want) {
		t.Fatalf("badge = %+v, waiting for %+v", badge, badge.Waiting)
	}
	items, err := NewOrgRenderer(db).GetAllReviewItems()
	if err != nil || len(items) != 1 || items[0].AutoApprove == nil || !reflect.DeepEqual(items[0].AutoApprove.Waiting, want) {
		t.Errorf("items = %+v (%v)", items, err)
	}
	if facts := reviewItemFacts(items[0]); !slices.Contains(facts, "auto-approve is waiting: lint hasn't run on this commit: it only runs on demand") {
		t.Errorf("an agent's list says %q", facts)
	}
	out, err := aiFeatureOutput(aiOwner, aiRepo, aiNumber, ai.AutoApprove{})
	if err != nil || out.Status != ai.StatusNotRun || !reflect.DeepEqual(out.Waiting, want) ||
		out.Body.BodyContent != "**No verdict yet.** "+want.Reason+"\n\n"+want.Suggestion+"\n" {
		t.Errorf("GetAIOutput = %+v (%v)", out, err)
	}

	// Someone asks for it.
	RunPluginsForce(aiOwner, aiRepo, aiNumber, "sha-1", aiTestDiff, "[]", "{}", "alice/greeting", true, []string{"lint"})
	if stored := waitForAutoApprove(t, db); stored.Status != ai.StatusSuccess {
		t.Fatalf("stored = %+v", stored)
	}
	badge = prAutoApproveBadge(aiOwner, aiRepo, aiNumber)
	if badge == nil || badge.Verdict != ai.VerdictYes || badge.Waiting != nil {
		t.Errorf("badge once it ran = %+v", badge)
	}
	if out, _ := aiFeatureOutput(aiOwner, aiRepo, aiNumber, ai.AutoApprove{}); out.Waiting != nil || !strings.HasPrefix(out.Body.BodyContent, "**Auto-approve: Yes") {
		t.Errorf("GetAIOutput once it ran = %+v", out)
	}
	if len(runs(t, securityLog)) != 1 || len(decider.asked()) != 1 {
		t.Errorf("security ran %d times for %d decisions, want once for one", len(runs(t, securityLog)), len(decider.asked()))
	}
}

// Setting the check to auto-run in the section, as the suggestion says, has the
// section run it at its next sync.
func TestAutoApproveSuggestionGetsTheCheckRun(t *testing.T) {
	db, _ := waitSetup(t)
	lint, lintLog := runLogScript(t, "lint")
	cfg := autoApproveConfig(db, "true", lint)
	cfg.RawWorkflows[0].AlwaysRunPlugins = []string{"lint"}
	config.SetC(cfg)
	storeCheck(t, db, "security", "success", "automatic")

	wait := autoApproveWait(aiOwner, aiRepo, aiNumber)
	if wait == nil || wait.Reason != "lint hasn't run on this commit yet: it runs with the next sync." || wait.Suggestion != "" || wait.Sections != nil {
		t.Errorf("before the sync, waiting for %+v", wait)
	}
	RunSectionPlugins(aiOwner, aiRepo, aiNumber)
	if got := runs(t, lintLog); len(got) != 1 || !strings.Contains(got[0], "--call-type explicit") {
		t.Fatalf("lint ran %q", got)
	}
	if stored := waitForAutoApprove(t, db); stored.Status != ai.StatusSuccess {
		t.Errorf("stored = %+v", stored)
	}
}

func TestAutoApproveSaysWhatItWaitsFor(t *testing.T) {
	type check struct{ plugin, status, callType string }
	const suggestion = `Run it on this PR, or set it to auto-run in "Team" (AlwaysRunPlugins) to have it run on every PR there.`
	for _, tc := range []struct {
		name       string
		configure  func(*config.Config)
		stored     []check
		reason     string // empty: waits for nothing
		suggestion string
		checks     string // name=status, with a * for an on-demand one
		sections   []string
	}{
		{
			name:       "nothing has run",
			reason:     "lint hasn't run on this commit: it only runs on demand. security hasn't run on this commit yet: it runs when the PR is opened or pushed to.",
			suggestion: suggestion,
			checks:     "security=not-run,lint=not-run*",
			sections:   []string{"Team"},
		},
		{
			name:       "the placeholder of one nobody asked for is no run",
			stored:     []check{{"security", "success", "automatic"}, {"lint", "deferred", ""}},
			reason:     "lint hasn't run on this commit: it only runs on demand.",
			suggestion: suggestion,
			checks:     "lint=not-run*",
			sections:   []string{"Team"},
		},
		{
			name:       "two that only run on demand",
			configure:  func(c *config.Config) { c.Plugins[0].OnlyOnDemand = true },
			reason:     "security and lint haven't run on this commit: they only run on demand.",
			suggestion: `Run them on this PR, or set them to auto-run in "Team" (AlwaysRunPlugins) to have them run on every PR there.`,
			checks:     "security=not-run*,lint=not-run*",
			sections:   []string{"Team"},
		},
		{
			name:   "one asked for is running: nothing to suggest",
			stored: []check{{"security", "error", "automatic"}, {"lint", "pending", "explicit"}},
			reason: "lint is still running.",
			checks: "lint=pending*",
		},
		{
			name: "three that run on their own",
			configure: func(c *config.Config) {
				c.Plugins[1].OnlyOnDemand = false
				c.Plugins = append(c.Plugins, config.Plugin{Name: "style", Command: "true"})
				c.RawWorkflows[0].AutoApprovePlugins = []string{"security", "lint", "style"}
			},
			reason: "security, lint and style haven't run on this commit yet: they run when the PR is opened or pushed to.",
			checks: "security=not-run,lint=not-run,style=not-run",
		},
		{
			name:      "the section's own runs",
			configure: func(c *config.Config) { *c = alwaysRunningChecks(*c) },
			stored:    []check{{"security", "success", "automatic"}},
			reason:    "lint hasn't run on this commit yet: it runs with the next sync. security runs again on this commit with the next sync.",
			checks:    "security=pending,lint=not-run",
		},
		{
			name:      "the rating of a review-ease that is on",
			configure: func(c *config.Config) { c.AIFeatures = []config.AIFeature{{ID: ai.ReviewEaseID, Enabled: true}} },
			stored:    []check{{"security", "success", "automatic"}, {"lint", "success", "explicit"}},
			reason:    "Review ease hasn't rated this commit yet.",
		},
		{
			name:   "every check has run, one of them failing",
			stored: []check{{"security", "error", "automatic"}, {"lint", "success", "explicit"}},
		},
		{
			name:      "no checks to run",
			configure: func(c *config.Config) { c.RawWorkflows[0].AutoApprovePlugins = nil },
		},
		{
			name: "a check that isn't configured is no check",
			configure: func(c *config.Config) {
				c.RawWorkflows[0].AutoApprovePlugins = []string{"security", "gone"}
			},
			stored: []check{{"security", "success", "automatic"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, _ := waitSetup(t)
			cfg := autoApproveConfig(db, "true", "true")
			if tc.configure != nil {
				tc.configure(&cfg)
			}
			config.SetC(cfg)
			for _, c := range tc.stored {
				storeCheck(t, db, c.plugin, c.status, c.callType)
			}

			got := autoApproveWait(aiOwner, aiRepo, aiNumber)
			st, ok := readAutoApproveState(aiOwner, aiRepo, aiNumber)
			if !ok || st.ready != (got == nil) {
				t.Errorf("ready to decide: %v, waiting for %+v", st.ready, got)
			}
			if tc.reason == "" {
				if got != nil {
					t.Errorf("waiting for %+v, want nothing", got)
				}
				return
			}
			if got == nil {
				t.Fatal("waits for nothing")
			}
			var checks []string
			for _, c := range got.Checks {
				on := ""
				if c.OnDemand {
					on = "*"
				}
				checks = append(checks, c.Name+"="+c.Status+on)
			}
			if got.Reason != tc.reason {
				t.Errorf("reason = %q\n    want %q", got.Reason, tc.reason)
			}
			if got.Suggestion != tc.suggestion {
				t.Errorf("suggestion = %q\n        want %q", got.Suggestion, tc.suggestion)
			}
			if strings.Join(checks, ",") != tc.checks || !slices.Equal(got.Sections, tc.sections) {
				t.Errorf("checks = %v, sections = %v", checks, got.Sections)
			}
			// Clients read a list, not null, even when only review-ease is missing.
			if raw, err := json.Marshal(got); err != nil || strings.Contains(string(raw), `"checks":null`) {
				t.Errorf("JSON = %s (%v)", raw, err)
			}
		})
	}
}

// A PR in several sections waits for all their checks, whichever row shows it,
// and the suggestion names the sections whose checks won't run by themselves.
func TestAutoApproveWaitsForEverySectionsChecks(t *testing.T) {
	db, _ := waitSetup(t)
	cfg := autoApproveConfig(db, "true", "true")
	cfg.Plugins = append(cfg.Plugins, config.Plugin{Name: "style", Command: "true", OnlyOnDemand: true})
	cfg.RawWorkflows[0].AutoApprovePlugins = []string{"security"}
	cfg.RawWorkflows[1].AutoApprove = true
	cfg.RawWorkflows[1].AutoApprovePlugins = []string{"lint", "style"}
	cfg.RawWorkflows = append(cfg.RawWorkflows,
		config.RawWorkflow{WorkflowType: "SyncReviewRequestsWorkflow", Name: "Third workflow", SectionTitle: "Third",
			AutoApprove: true, AutoApprovePlugins: []string{"style"}},
		config.RawWorkflow{WorkflowType: "SyncReviewRequestsWorkflow", Name: "Plain workflow", SectionTitle: "Plain",
			AlwaysRunPlugins: []string{"lint"}})
	config.SetC(cfg)
	storeCheck(t, db, "security", "success", "automatic")
	putPRInSection(t, db, "Mine")
	putPRInSection(t, db, "Third")

	team := autoApproveBadge(aiOwner, aiRepo, aiNumber, []string{"Team"})
	if team == nil || team.Waiting == nil {
		t.Fatalf("Team's row = %+v", team)
	}
	if want := "lint and style haven't run on this commit: they only run on demand."; team.Waiting.Reason != want {
		t.Errorf("reason = %q, want %q", team.Waiting.Reason, want)
	}
	if want := `set them to auto-run in "Mine" and "Third" (AlwaysRunPlugins)`; !strings.Contains(team.Waiting.Suggestion, want) ||
		!slices.Equal(team.Waiting.Sections, []string{"Mine", "Third"}) {
		t.Errorf("suggestion = %q for %v, want it to %s", team.Waiting.Suggestion, team.Waiting.Sections, want)
	}

	// A section that always runs one of them does so for every section, one
	// that doesn't turn auto-approve on included.
	putPRInSection(t, db, "Plain")
	wait := autoApproveWait(aiOwner, aiRepo, aiNumber)
	if want := "style hasn't run on this commit: it only runs on demand. lint hasn't run on this commit yet: it runs with the next sync."; wait == nil || wait.Reason != want {
		t.Errorf("waiting for %+v, want %q", wait, want)
	}
}

// A verdict for an older commit, or one asked for before every check had run,
// stays on show: what the decision is waiting for stands beside it.
func TestAutoApproveSaysWhatItWaitsForBesideAnOlderVerdict(t *testing.T) {
	db, _ := waitSetup(t)
	storeCheck(t, db, "security", "success", "automatic")
	encoded, err := ai.Result{
		Body:   ai.Body{BodyType: ai.BodyMarkdown, BodyContent: "As stored."},
		Report: ai.AutoApproveReport{Verdict: ai.VerdictYes, Label: ai.AutoApproveLabels[ai.VerdictYes]},
	}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertAIResult(aiOwner, aiRepo, aiNumber, ai.AutoApproveID, encoded, ai.StatusSuccess, "sha-0", "d"); err != nil {
		t.Fatal(err)
	}

	badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber)
	if badge == nil || badge.Verdict != ai.VerdictYes || !badge.Stale || badge.Waiting == nil || badge.Waiting.Suggestion == "" {
		t.Errorf("badge = %+v", badge)
	}
	out, err := aiFeatureOutput(aiOwner, aiRepo, aiNumber, ai.AutoApprove{})
	if err != nil || !out.Stale ||
		!strings.HasPrefix(out.Body.BodyContent, "> lint hasn't run on this commit: it only runs on demand.\n>\n> Run it on this PR, or ") ||
		!strings.Contains(out.Body.BodyContent, "there.\n\n**Auto-approve: Yes") {
		t.Errorf("GetAIOutput = %+v (%v)", out, err)
	}
	if facts := reviewItemFacts(ReviewItem{AutoApprove: badge}); !slices.Contains(facts, "auto-approve: yes (for an older head)") ||
		!slices.ContainsFunc(facts, func(f string) bool { return strings.HasPrefix(f, "auto-approve is waiting: lint hasn't run") }) {
		t.Errorf("an agent's list says %q", facts)
	}

	// A decision that failed on an older commit is marked the same way, so
	// that a client says what this commit is waiting for, not that it failed.
	if err := db.UpsertAIResult(aiOwner, aiRepo, aiNumber, ai.AutoApproveID, `{}`, ai.StatusError, "sha-0", "d"); err != nil {
		t.Fatal(err)
	}
	if badge = prAutoApproveBadge(aiOwner, aiRepo, aiNumber); badge == nil || badge.Verdict != "" || badge.Status != ai.StatusError ||
		!badge.Stale || badge.Waiting == nil {
		t.Errorf("badge after an older failure = %+v", badge)
	}
}

// A closed PR gets no verdict any more, so it waits for none: its badge goes,
// unless it has a verdict to show.
func TestAutoApproveBadgeOfAClosedPR(t *testing.T) {
	db, _ := waitSetup(t)
	if badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber); badge == nil || badge.Waiting == nil {
		t.Fatalf("an open PR's badge = %+v", badge)
	}
	if err := db.UpsertPRMetadataCache(aiOwner, aiRepo, aiNumber, `{"state":"merged"}`); err != nil {
		t.Fatal(err)
	}
	if badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber); badge != nil {
		t.Errorf("a merged PR without a verdict: badge = %+v", badge)
	}
	if out, _ := aiFeatureOutput(aiOwner, aiRepo, aiNumber, ai.AutoApprove{}); out.Waiting != nil || out.Body.BodyContent != "" {
		t.Errorf("a merged PR without a verdict: GetAIOutput = %+v", out)
	}

	encoded, _ := ai.Result{Report: ai.AutoApproveReport{Verdict: ai.VerdictMaybe, Label: ai.AutoApproveLabels[ai.VerdictMaybe]}}.Encode()
	if err := db.UpsertAIResult(aiOwner, aiRepo, aiNumber, ai.AutoApproveID, encoded, ai.StatusSuccess, "sha-1", "d"); err != nil {
		t.Fatal(err)
	}
	if badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber); badge == nil || badge.Verdict != ai.VerdictMaybe || badge.Waiting != nil {
		t.Errorf("a merged PR with a verdict: badge = %+v", badge)
	}
}

// A PR whose head isn't known yet has nothing to say about its checks.
func TestAutoApproveSaysNothingOfAPRNotFetchedYet(t *testing.T) {
	db := aiTestSetup(t, nil)
	config.SetC(autoApproveConfig(db, "true", "true"))
	useAIRunner(t, ai.ReviewEase{}, ai.AutoApprove{})
	putPRInSection(t, db, "Team")
	if badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber); badge == nil || badge.Status != ai.StatusNotRun || badge.Waiting != nil {
		t.Errorf("badge = %+v", badge)
	}
}

// What the decision is waiting for changes as a check starts and lands, and as
// a rerun clears it, so each is announced as a change to the feature's output:
// an open badge and report read it again. A plugin that is no check of the
// PR's sections says nothing about it.
func TestAutoApproveAnnouncesAChangedCheck(t *testing.T) {
	db, _ := waitSetup(t)
	cfg := autoApproveConfig(db, "true", "true")
	cfg.Plugins = append(cfg.Plugins, config.Plugin{Name: "summary", Command: "true"})
	config.SetC(cfg)
	out := subscribedNotifier(t)

	listChecked := listChecks(t)

	// announced returns the auto-approve statuses announced until it is quiet.
	announced := func() []string {
		t.Helper()
		var got []string
		for {
			select {
			case line := <-out:
				var n struct {
					Method string            `json:"method"`
					Params []AIOutputChanged `json:"params"`
				}
				if json.Unmarshal([]byte(line), &n) == nil && n.Method == AIOutputChangedMethod && n.Params[0].Feature == ai.AutoApproveID {
					got = append(got, n.Params[0].Status)
				}
			case <-time.After(150 * time.Millisecond):
				return got
			}
		}
	}
	store := func(plugin, status string) {
		t.Helper()
		if _, err := storePluginResult(aiOwner, aiRepo, aiNumber, plugin, "", status, "sha-1", PluginCallExplicit); err != nil {
			t.Fatal(err)
		}
	}

	store("lint", pluginStatusPending)
	if got := announced(); !slices.Equal(got, []string{ai.StatusNotRun}) || !listChecked() {
		t.Errorf("a check starting announced %q", got)
	}
	store("lint", pluginStatusSuccess)
	if got := announced(); !slices.Equal(got, []string{ai.StatusNotRun}) || !listChecked() {
		t.Errorf("a check landing announced %q", got)
	}
	store("summary", pluginStatusSuccess)
	if got := announced(); len(got) != 0 || listChecked() {
		t.Errorf("a plugin that is no check announced %q", got)
	}
	followCheck(aiOwner, aiRepo, aiNumber, "lint", "")
	followCheck(aiOwner, aiRepo, aiNumber, "", "")
	if got := announced(); !slices.Equal(got, []string{ai.StatusNotRun, ai.StatusNotRun}) || !listChecked() {
		t.Errorf("a cleared check announced %q", got)
	}
}
