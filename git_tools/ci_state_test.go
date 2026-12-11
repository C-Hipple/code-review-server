package git_tools

import (
	"slices"
	"testing"

	"github.com/google/go-github/v74/github"
)

func runs(rs ...*github.CheckRun) *github.ListCheckRunsResults {
	return &github.ListCheckRunsResults{Total: github.Ptr(len(rs)), CheckRuns: rs}
}

func running(id int64, name string) *github.CheckRun {
	return &github.CheckRun{ID: github.Ptr(id), Name: github.Ptr(name), Status: github.Ptr("in_progress")}
}

func statuses(pairs ...string) *github.CombinedStatus {
	cs := &github.CombinedStatus{}
	for i := 0; i+1 < len(pairs); i += 2 {
		cs.Statuses = append(cs.Statuses, &github.RepoStatus{Context: github.Ptr(pairs[i]), State: github.Ptr(pairs[i+1])})
	}
	cs.TotalCount = github.Ptr(len(cs.Statuses))
	return cs
}

func TestSummarizeCI(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     *github.CombinedStatus
		checkRuns  *github.ListCheckRunsResults
		wantState  string
		wantFailed []string
	}{
		{name: "nothing cached", wantState: ""},
		{
			// GitHub's combined state for a commit with no statuses is
			// "pending"; with only check runs, those decide.
			name:      "no statuses, no runs",
			status:    &github.CombinedStatus{State: github.Ptr("pending"), TotalCount: github.Ptr(0)},
			checkRuns: runs(),
			wantState: "",
		},
		{
			name:      "check runs all green",
			status:    &github.CombinedStatus{State: github.Ptr("pending"), TotalCount: github.Ptr(0)},
			checkRuns: runs(checkRun(1, "lint", 1, 1, "success"), checkRun(2, "test", 1, 1, "success")),
			wantState: CIStateSuccess,
		},
		{
			name: "skipped, neutral and stale runs are finished, not failing",
			checkRuns: runs(checkRun(1, "lint", 1, 1, "success"), checkRun(2, "deploy", 1, 1, "skipped"),
				checkRun(3, "info", 1, 1, "neutral"), checkRun(4, "old", 1, 1, "stale")),
			wantState: CIStateSuccess,
		},
		{
			name:      "a run still going",
			checkRuns: runs(checkRun(1, "lint", 1, 1, "success"), running(2, "test")),
			wantState: CIStatePending,
		},
		{
			name:      "a pending status",
			status:    statuses("ci/jenkins", "pending"),
			checkRuns: runs(checkRun(1, "lint", 1, 1, "success")),
			wantState: CIStatePending,
		},
		{
			// A failure shows before the rest have finished.
			name:       "a failed run while another is still going",
			checkRuns:  runs(checkRun(1, "lint", 1, 1, "failure"), running(2, "test")),
			wantState:  CIStateFailure,
			wantFailed: []string{"lint"},
		},
		{
			name: "every failing conclusion",
			checkRuns: runs(
				checkRun(1, "a", 1, 1, "failure"),
				checkRun(2, "b", 1, 1, "timed_out"),
				checkRun(3, "c", 1, 1, "cancelled"),
				checkRun(4, "d", 1, 1, "action_required"),
				checkRun(5, "e", 1, 1, "startup_failure"),
				checkRun(6, "f", 1, 1, "success"),
			),
			wantState:  CIStateFailure,
			wantFailed: []string{"a", "b", "c", "d", "e"},
		},
		{
			name:       "failed and errored statuses, before the runs",
			status:     statuses("ci/jenkins", "failure", "ci/coverage", "error", "ci/docs", "success"),
			checkRuns:  runs(checkRun(1, "lint", 1, 1, "failure")),
			wantState:  CIStateFailure,
			wantFailed: []string{"ci/jenkins", "ci/coverage", "lint"},
		},
		{
			name:      "statuses only, all green",
			status:    statuses("ci/jenkins", "success"),
			wantState: CIStateSuccess,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := SummarizeCI(tc.status, tc.checkRuns)
			if got.State != tc.wantState {
				t.Errorf("state = %q, want %q", got.State, tc.wantState)
			}
			if !slices.Equal(got.Failed, tc.wantFailed) {
				t.Errorf("failed = %v, want %v", got.Failed, tc.wantFailed)
			}
		})
	}
}
