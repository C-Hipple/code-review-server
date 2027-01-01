package server

import (
	"crs/ai"
	"crs/config"
	"crs/database"
	"crs/git_tools"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-github/v74/github"
)

// setPRState writes the caches a PR's approval state is read from, for
// acme/widgets#42 at sha-1.
type prStateSeed struct {
	statuses  map[string]string // context → state
	checkRuns map[string]string // name → conclusion, empty while it runs
	reviews   []ReviewJSON
	threads   []git_tools.ReviewThread
	mergeable string
}

func (s prStateSeed) write(t *testing.T, db *database.DB) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	marshal := func(v any) string {
		t.Helper()
		raw, err := json.Marshal(v)
		must(err)
		return string(raw)
	}
	ci := CombinedPRStatus{Status: &github.CombinedStatus{}, CheckRuns: &github.ListCheckRunsResults{}}
	for context, state := range s.statuses {
		ci.Status.Statuses = append(ci.Status.Statuses, &github.RepoStatus{Context: github.Ptr(context), State: github.Ptr(state)})
	}
	for name, conclusion := range s.checkRuns {
		run := &github.CheckRun{Name: github.Ptr(name), Status: github.Ptr("in_progress")}
		if conclusion != "" {
			run.Status, run.Conclusion = github.Ptr("completed"), github.Ptr(conclusion)
		}
		ci.CheckRuns.CheckRuns = append(ci.CheckRuns.CheckRuns, run)
	}
	must(db.UpsertCIStatus(aiNumber, aiRepo, "sha-1", marshal(ci)))
	must(db.UpsertPRReviews(aiNumber, aiRepo, marshal(s.reviews)))
	must(db.UpsertPRReviewThreads(aiNumber, aiRepo, marshal(s.threads)))
	must(db.RecordPRMergeability(aiNumber, aiRepo, "sha-1", s.mergeable))
}

func TestApprovalStateReadsTheCaches(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(true))
	if got := approvalState(aiOwner, aiRepo, 7); !reflect.DeepEqual(got, ai.PRState{}) {
		t.Errorf("a PR nothing is cached for = %+v, want nothing held against it", got)
	}
	if got := approvalState(aiOwner, aiRepo, aiNumber); !reflect.DeepEqual(got, ai.PRState{}) {
		t.Errorf("no CI, one comment review, threads resolved = %+v", got)
	}

	for _, tc := range []struct {
		name string
		seed prStateSeed
		want ai.PRState
	}{
		{"all green", prStateSeed{
			statuses:  map[string]string{"build": "success"},
			checkRuns: map[string]string{"test": "success", "docs": "skipped"},
			reviews:   []ReviewJSON{{User: "bob", State: "APPROVED"}},
			threads:   []git_tools.ReviewThread{{ID: "T1", IsResolved: true}},
			mergeable: git_tools.MergeabilityMergeable,
		}, ai.PRState{}},
		{"a failed check run", prStateSeed{checkRuns: map[string]string{"test": "failure"}}, ai.PRState{CIFailed: []string{"test"}}},
		{"a failed status", prStateSeed{statuses: map[string]string{"build": "error"}}, ai.PRState{CIFailed: []string{"build"}}},
		{"checks still running", prStateSeed{checkRuns: map[string]string{"test": "", "lint": "success"}}, ai.PRState{CIRunning: true}},
		{"conflicts", prStateSeed{mergeable: git_tools.MergeabilityConflicting}, ai.PRState{Conflicts: true}},
		{"open threads", prStateSeed{threads: []git_tools.ReviewThread{{ID: "T1"}, {ID: "T2", IsResolved: true}, {ID: "T3"}}}, ai.PRState{OpenThreads: 2}},
		// A reviewer is named once, by their standing review: a comment after
		// it changes nothing, an approval or a dismissal takes it back.
		{"changes requested", prStateSeed{reviews: []ReviewJSON{
			{User: "bob", State: "CHANGES_REQUESTED"}, {User: "carol", State: "CHANGES_REQUESTED"}, {User: "dave", State: "CHANGES_REQUESTED"},
			{User: "Bob", State: "CHANGES_REQUESTED"}, {User: "bob", State: "COMMENTED"}, {User: "carol", State: "APPROVED"}, {User: "dave", State: "DISMISSED"},
		}}, ai.PRState{ChangesRequested: []string{"bob"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.seed.write(t, db)
			if got := approvalState(aiOwner, aiRepo, aiNumber); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("state = %+v, want %+v", got, tc.want)
			}
		})
	}

	// CI is the head commit's: the last one's says nothing about a new one.
	prStateSeed{checkRuns: map[string]string{"test": "failure"}}.write(t, db)
	if err := db.UpsertPullRequest(aiNumber, aiRepo, "sha-2", "base-1", aiTestDiff); err != nil {
		t.Fatal(err)
	}
	if got := approvalState(aiOwner, aiRepo, aiNumber); !reflect.DeepEqual(got, ai.PRState{}) {
		t.Errorf("state after a push = %+v, want the old commit's CI left out", got)
	}
}

// A cache that can't be read holds nothing back and breaks nothing: the rest
// of the state still counts.
func TestApprovalStateOutlivesABrokenCache(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	for _, err := range []error{db.UpsertCIStatus(aiNumber, aiRepo, "sha-1", "{"), db.UpsertPRReviews(aiNumber, aiRepo, "{")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := approvalState(aiOwner, aiRepo, aiNumber); !reflect.DeepEqual(got, ai.PRState{OpenThreads: 1}) {
		t.Errorf("state = %+v, want carol's open thread alone", got)
	}
}

// The stored verdict is what was decided about the commit. What a client is
// shown is held to the PR's state as it is now, everywhere it shows, and comes
// back by itself, with no model asked again, once the state allows it.
func TestTheVerdictFollowsThePRsState(t *testing.T) {
	db := aiTestSetup(t, nil)
	config.SetC(autoApproveConfig(db, "true", "true"))
	useAIRunner(t, ai.AutoApprove{})
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(true))
	putPRInSection(t, db, "Team")
	confidence := 0.9
	encoded, err := ai.Result{Report: ai.AutoApproveReport{Verdict: ai.VerdictYes, Label: ai.AutoApproveLabels[ai.VerdictYes], Confidence: &confidence}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertAIResult(aiOwner, aiRepo, aiNumber, ai.AutoApproveID, encoded, ai.StatusSuccess, "sha-1", "d"); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name             string
		seed             prStateSeed
		verdict, lowered string
		tag              string
	}{
		{"green", prStateSeed{checkRuns: map[string]string{"test": "success"}}, ai.VerdictYes, "", ":auto_yes:"},
		{"running", prStateSeed{checkRuns: map[string]string{"test": ""}}, ai.VerdictMaybe, "CI is still running", ":auto_maybe:"},
		{"failed", prStateSeed{checkRuns: map[string]string{"test": "failure"}}, ai.VerdictNo, "CI failed: test", ":auto_no:"},
		{"green again", prStateSeed{checkRuns: map[string]string{"test": "success"}}, ai.VerdictYes, "", ":auto_yes:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.seed.write(t, db)
			label := ai.AutoApproveLabels[tc.verdict]

			badge := prAutoApproveBadge(aiOwner, aiRepo, aiNumber)
			if badge == nil || badge.Verdict != tc.verdict || badge.Label != label || badge.Lowered != tc.lowered {
				t.Fatalf("badge = %+v, want %q lowered by %q", badge, tc.verdict, tc.lowered)
			}
			// How sure the decision was is about its own verdict.
			if (badge.Confidence != nil) != (tc.lowered == "") {
				t.Errorf("badge confidence = %v", badge.Confidence)
			}
			if org, _, _ := NewOrgRenderer(db).RenderAndGetItems(RenderOptions{}); !strings.Contains(org, tc.tag) {
				t.Errorf("org headline without %s:\n%s", tc.tag, org)
			}
			if c := autoApproveChange(aiOwner, aiRepo, aiNumber, ai.StatusSuccess); c.Summary != "auto-approve: "+label {
				t.Errorf("change = %q", c.Summary)
			}

			// The report a client opens says the same as the badge.
			out, err := aiFeatureOutput(aiOwner, aiRepo, aiNumber, ai.AutoApprove{})
			if err != nil {
				t.Fatal(err)
			}
			var report ai.AutoApproveReport
			if err := json.Unmarshal(out.Report, &report); err != nil || report.Verdict != tc.verdict || report.Lowered != tc.lowered {
				t.Errorf("report = %+v (%v)", report, err)
			}
			if !strings.Contains(out.Body.BodyContent, label) || !strings.Contains(out.Body.BodyContent, tc.lowered) {
				t.Errorf("body = %q", out.Body.BodyContent)
			}
		})
	}

	// A closed PR isn't waiting for anyone's approval: nothing holds what was
	// decided about it.
	prStateSeed{checkRuns: map[string]string{"test": "failure"}}.write(t, db)
	metadata, _ := json.Marshal(PRMetadata{Number: aiNumber, Title: "Add greeting helper", State: "closed"})
	if err := db.UpsertPRMetadataCache(aiOwner, aiRepo, aiNumber, string(metadata)); err != nil {
		t.Fatal(err)
	}
	if report, ok := storedVerdict(aiOwner, aiRepo, aiNumber, encoded); !ok || report.Verdict != ai.VerdictYes {
		t.Errorf("a closed PR's verdict = %+v", report)
	}
}
