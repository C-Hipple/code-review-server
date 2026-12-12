package git_tools

import "github.com/google/go-github/v74/github"

// A commit's CI as SummarizeCI sums it up, the review list's ci_status.
const (
	// CIStateFailure: at least one check or status failed.
	CIStateFailure = "failure"
	// CIStatePending: nothing failed, and something hasn't finished yet.
	CIStatePending = "pending"
	// CIStateSuccess: everything finished, and nothing failed.
	CIStateSuccess = "success"
)

// CheckRunFailed reports whether a check run's conclusion is one GitHub's PR
// page marks as failing. A run with no conclusion yet hasn't finished, and
// neutral, skipped and stale runs aren't failures.
func CheckRunFailed(conclusion string) bool {
	switch conclusion {
	case "failure", "timed_out", "cancelled", "action_required", "startup_failure":
		return true
	}
	return false
}

// CommitStatusFailed reports whether a commit status's state is a failure.
func CommitStatusFailed(state string) bool {
	return state == "failure" || state == "error"
}

// CISummary is where a commit's CI stands.
type CISummary struct {
	// State is CIStateFailure, CIStatePending or CIStateSuccess, or "" when
	// the commit has no checks or statuses at all.
	State string
	// Failed names the statuses and checks that failed, statuses first, in
	// the order GitHub listed them.
	Failed []string
}

// SummarizeCI sums up a commit's statuses and check runs, both as the CI
// cache holds them (checkRuns already narrowed by LatestCheckRunResults). A
// single failure makes the whole commit a failure even while other checks are
// still running, so a broken build shows as soon as the first check reports
// it.
//
// It reads each status rather than the combined state, which GitHub reports
// as "pending" for a commit with no statuses at all, as on a repo whose CI is
// only Actions check runs.
func SummarizeCI(status *github.CombinedStatus, checkRuns *github.ListCheckRunsResults) CISummary {
	var s CISummary
	seen, running := false, false
	if status != nil {
		for _, st := range status.Statuses {
			if st == nil {
				continue
			}
			seen = true
			switch state := st.GetState(); {
			case CommitStatusFailed(state):
				s.Failed = append(s.Failed, st.GetContext())
			case state != "success":
				running = true
			}
		}
	}
	if checkRuns != nil {
		for _, run := range checkRuns.CheckRuns {
			if run == nil {
				continue
			}
			seen = true
			switch conclusion := run.GetConclusion(); {
			case CheckRunFailed(conclusion):
				s.Failed = append(s.Failed, run.GetName())
			case conclusion == "":
				running = true
			}
		}
	}
	switch {
	case len(s.Failed) > 0:
		s.State = CIStateFailure
	case running:
		s.State = CIStatePending
	case seen:
		s.State = CIStateSuccess
	}
	return s
}
