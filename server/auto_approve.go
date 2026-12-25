package server

import (
	"context"
	"crs/ai"
	"crs/config"
	"crs/workflows"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
)

// Auto-approve (ai.AutoApprove) suggests whether a PR can be approved without a
// full review. The sections a workflow's AutoApprove names switch it on, and it
// runs on their PRs, never on others unasked: once every check the sections
// name (AutoApprovePlugins, which run there as AlwaysRunPlugins do) has a
// settled result at the PR's head, and review-ease — when it is on — has rated
// that head. checkAutoApprove is what notices: it is called as a check's
// result lands (storePluginResult), as review-ease's lands (the runner's
// OnChange), as a workflow writes the PR into such a section
// (RunSectionPlugins), and whenever the post-update hooks run for the PR. Its
// result is keyed by the head SHA and the digest of what it read
// (ai.AutoApproveInput.Digest), so a new commit or a rerun check asks again and
// nothing else does. Nothing is approved on GitHub: the verdict is served as a
// badge (AutoApproveBadge) on the review list's rows, in the org headlines and
// in the PR's metadata, for the reviewer to act on.

// AutoApproveEvent is the PRChange event a new verdict is announced with. Its
// only change is workflows.ChangeSections: the PR's row reads differently, the
// PR itself didn't change.
const AutoApproveEvent = "auto-approve"

// autoApproveState is where a PR stands for the auto-approve decision.
type autoApproveState struct {
	head  string
	input ai.AutoApproveInput
	// ready is set once every check has a settled result at the head — a run
	// the section asked for, or a rerun — and review-ease, when it is on, has
	// rated the head (or failed to).
	ready bool
	// easeDue is set when review-ease is on and has neither a result for the
	// head nor a run in flight.
	easeDue bool
}

// digest keys the decision's result: the input's digest.
func (s autoApproveState) digest() string { return s.input.Digest() }

// prSections returns the sections holding a PR.
func prSections(owner, repo string, number int) ([]string, error) {
	db := config.C().DB
	if db == nil {
		return nil, nil
	}
	// The identifier the workflows give a PR's item: its base repo's full
	// name and its number.
	return db.SectionsHoldingItem(fmt.Sprintf("%s/%s-%d", owner, repo, number))
}

// readAutoApproveState reads what the auto-approve decision would read for a
// PR now, all from the DB. ok is false when the PR is in no section that turns
// auto-approve on.
func readAutoApproveState(owner, repo string, number int) (st autoApproveState, ok bool) {
	cfg := config.C()
	db := cfg.DB
	if db == nil || !cfg.AutoApproveOn() {
		return st, false
	}
	sections, err := prSections(owner, repo, number)
	if err != nil {
		slog.Warn("Failed to look up the sections holding a PR for auto-approve", "repo", repo, "pr", number, "error", err)
		return st, false
	}
	settings, ok := cfg.AutoApproveFor(sections)
	if !ok {
		return st, false
	}
	st.input.Sections = settings.Sections
	st.input.Prompts = settings.Prompts
	st.head, _, _ = db.GetPullRequestSHAs(number, repo)
	st.ready = st.head != ""

	rows, err := db.GetPluginResultRows(owner, repo, number)
	if err != nil {
		slog.Warn("Failed to read plugin results for auto-approve", "repo", repo, "pr", number, "error", err)
		st.ready = false
	}
	for _, name := range settings.Plugins {
		if !slices.ContainsFunc(cfg.Plugins, func(p config.Plugin) bool { return p.Name == name }) {
			continue // validation reports it; a check that can't run is no check
		}
		check := ai.PluginCheck{Name: name, Status: ai.CheckNotRun}
		row, stored := rows[name]
		if stored && st.head != "" && row.SHA == st.head {
			switch row.Status {
			case ai.StatusSuccess, ai.StatusError:
				check.Status = row.Status
				parsed := ParsePluginOutput(row.Result)
				check.BodyType, check.Body = parsed.Body.BodyType, parsed.Body.BodyContent
				for _, a := range parsed.Annotations {
					check.Annotations = append(check.Annotations, ai.Annotation(a))
				}
				if rating := pluginRating(row.Status, parsed); rating != nil {
					check.Rating, check.Notes = rating.Rating, rating.Notes
				}
				// The section replaces an automatic result with a run of its own
				// (RunSectionPlugins); the decision waits for that one.
				if row.CallType == string(PluginCallAutomatic) {
					st.ready = false
				}
			case "pending":
				// A run lost with its process (a restart mid-run) left this
				// row behind: the check counts as not run, and the section
				// runs it again (runSettled).
				if !pendingRunLost(row) {
					check.Status = ai.CheckPending
				}
			}
		}
		if check.Status != ai.StatusSuccess && check.Status != ai.StatusError {
			st.ready = false
		}
		st.input.Checks = append(st.input.Checks, check)
	}

	if entry, _ := cfg.AIFeatureSettings(ai.ReviewEaseID); entry.Enabled {
		stored, found, err := db.GetAIResult(owner, repo, number, ai.ReviewEaseID)
		if err != nil {
			slog.Warn("Failed to read review-ease for auto-approve", "repo", repo, "pr", number, "error", err)
		}
		running := aiRunner.Running(owner, repo, number, ai.ReviewEaseID)
		switch {
		case found && st.head != "" && stored.SHA == st.head && !running:
			if stored.Status == ai.StatusSuccess {
				st.input.ReviewEase = ai.StoredReviewEase(stored.Result)
			}
		default:
			st.ready = false
			st.easeDue = !running && st.head != ""
		}
	}
	return st, true
}

// autoApproveDigest is the digest a PR's auto-approve result is keyed by now.
func autoApproveDigest(owner, repo string, number int) string {
	st, ok := readAutoApproveState(owner, repo, number)
	if !ok {
		return ai.NoAutoApproveDigest
	}
	return st.digest()
}

// autoApproveJob is a runner job for the auto-approve decision on a PR. Its
// request carries the PR's auto-approve input, read again once the run has its
// slot so the result is keyed by what it read.
func autoApproveJob(owner, repo string, number int, trigger ai.Trigger) ai.Job {
	sha, _ := currentAIInputs(repo, number)
	return ai.Job{
		Owner:   owner,
		Repo:    repo,
		Number:  number,
		Feature: ai.AutoApproveID,
		Trigger: trigger,
		SHA:     sha,
		Digest:  autoApproveDigest(owner, repo, number),
		Build: func(context.Context) (ai.Request, error) {
			req, err := buildAIRequest(owner, repo, number)
			if err != nil {
				return req, err
			}
			st, ok := readAutoApproveState(owner, repo, number)
			if !ok {
				req.Digest = ai.NoAutoApproveDigest
				return req, nil
			}
			in := st.input
			req.AutoApprove = &in
			req.Digest = st.digest()
			return req, nil
		},
	}
}

// checkAutoApprove starts the auto-approve decision for a PR in a section that
// turns it on, once what it reads has landed at the PR's head, unless its
// stored result already covers that. It asks review-ease to rate the head
// first when that feature is on and hasn't. A closed or merged PR is left
// alone: there is nothing left to approve. Cheap when nothing is due: a few DB
// reads, and no call at all when no section turns auto-approve on.
func checkAutoApprove(owner, repo string, number int) {
	if !config.C().AutoApproveOn() || owner == "" || repo == "" || number <= 0 {
		return
	}
	st, ok := readAutoApproveState(owner, repo, number)
	if !ok || st.head == "" || prClosed(owner, repo, number) {
		return
	}
	if st.easeDue {
		aiRunner.Dispatch(aiJob(owner, repo, number, ai.ReviewEaseID, ai.TriggerSection))
	}
	if st.ready {
		aiRunner.Dispatch(autoApproveJob(owner, repo, number, ai.TriggerSection))
	}
}

// prClosed reports whether the PR's cached metadata says it is closed or
// merged. A PR with no metadata cached counts as open.
func prClosed(owner, repo string, number int) bool {
	raw, err := config.C().DB.GetPRMetadataCache(owner, repo, number)
	if err != nil || raw == "" {
		return false
	}
	var md struct {
		State string `json:"state"`
	}
	if json.Unmarshal([]byte(raw), &md) != nil {
		return false
	}
	return md.State == "closed" || md.State == "merged"
}

// onAIOutputChanged is the runner's OnChange: it tells subscribed clients, and
// follows what auto-approve depends on. A review-ease rating landing may be
// the last thing a decision waited for; a decision landing may have read
// checks that have changed since (a rerun landing mid-run), so it looks again
// — a result that covers the inputs ends it there. A decision starting and a
// new verdict are announced as a PR change too, so a review list showing the
// PR reads its row again: its badge shows the decision running, then the
// verdict.
func onAIOutputChanged(owner, repo string, number int, feature, status string) {
	notifyAIOutputChanged(owner, repo, number, feature, status)
	if status == ai.StatusPending {
		if feature == ai.AutoApproveID {
			NotifyPRChanged(autoApproveChange(owner, repo, number, status))
		}
		return
	}
	// A result may change a row of the list: review-ease's rating, say.
	NoteReviewListMayHaveChanged()
	switch feature {
	case ai.ReviewEaseID:
		go checkAutoApprove(owner, repo, number)
	case ai.AutoApproveID:
		NotifyPRChanged(autoApproveChange(owner, repo, number, status))
		go checkAutoApprove(owner, repo, number)
	}
}

// autoApproveChange is the PR change a stored auto-approve result is announced
// with, its summary naming the verdict.
func autoApproveChange(owner, repo string, number int, status string) workflows.PRChange {
	change := workflows.PRChange{
		Key:     workflows.PRKey{Owner: owner, Repo: repo, Number: number},
		Event:   AutoApproveEvent,
		Changes: []string{workflows.ChangeSections},
	}
	if status != ai.StatusSuccess || config.C().DB == nil {
		return change
	}
	if stored, ok, err := config.C().DB.GetAIResult(owner, repo, number, ai.AutoApproveID); err == nil && ok {
		if report, ok := ai.StoredAutoApprove(stored.Result); ok {
			change.HeadSHA = stored.SHA
			change.Summary = "auto-approve: " + report.Label
		}
	}
	return change
}

// AutoApproveBadge is the auto-approve verdict on a PR in a section that turns
// auto-approve on, as the review list's rows and the PR's metadata carry it.
// Clients show it as a badge: a suggestion for the reviewer, never an
// approval.
type AutoApproveBadge struct {
	// Verdict is yes, maybe or no, and Label says it in words; both empty
	// until there is one.
	Verdict string `json:"verdict"`
	Label   string `json:"label"`
	// Status is the stored result's status (success, error or
	// insufficient-input), "pending" while a decision is in flight, or
	// "not-run" before the first one — while the checks are still landing.
	Status string `json:"status"`
	// Stale is set when the verdict is for an older head commit; a new one
	// follows once the checks have run at the new head.
	Stale bool `json:"stale"`
	// Confidence is the decision's probability for Verdict: absent when a
	// model's line gave it, and when a check's rating did, holding the
	// decision's own verdict back (ai.AutoApproveReport.LoweredFrom).
	Confidence *float64 `json:"confidence,omitempty"`
	// ReviewEase is the rating the decision weighed.
	ReviewEase string `json:"review_ease,omitempty"`
}

// autoApproveBadge reads the badge for a PR held by sections, or nil when none
// of them turns auto-approve on. It never starts a run.
func autoApproveBadge(owner, repo string, number int, sections []string) *AutoApproveBadge {
	cfg := config.C()
	if cfg.DB == nil || repo == "" || number <= 0 || !cfg.AutoApproveOn() {
		return nil
	}
	if _, ok := cfg.AutoApproveFor(sections); !ok {
		return nil
	}
	badge := &AutoApproveBadge{Status: ai.StatusNotRun}
	stored, found, err := cfg.DB.GetAIResult(owner, repo, number, ai.AutoApproveID)
	if err != nil {
		slog.Warn("Error reading the stored auto-approve verdict", "repo", repo, "pr", number, "error", err)
	}
	// A result keyed by NoAutoApproveDigest was stored while no section held
	// the PR, so it judged nothing; the PR is in one now, and that says
	// nothing about it there.
	if found && stored.InputHash != ai.NoAutoApproveDigest {
		badge.Status = stored.Status
		if report, ok := ai.StoredAutoApprove(stored.Result); ok && stored.Status == ai.StatusSuccess {
			badge.Verdict, badge.Label = report.Verdict, report.Label
			if report.Lowered == "" {
				badge.Confidence = report.Confidence
			}
			badge.ReviewEase = report.ReviewEase
			head, _, _ := cfg.DB.GetPullRequestSHAs(number, repo)
			badge.Stale = head != "" && stored.SHA != head
		}
	}
	if aiRunner.Running(owner, repo, number, ai.AutoApproveID) {
		badge.Status = ai.StatusPending
	}
	return badge
}

// prAutoApproveBadge is autoApproveBadge for a PR whose sections aren't known
// yet: it looks them up.
func prAutoApproveBadge(owner, repo string, number int) *AutoApproveBadge {
	if !config.C().AutoApproveOn() {
		return nil
	}
	sections, err := prSections(owner, repo, number)
	if err != nil {
		slog.Warn("Failed to look up the sections holding a PR", "repo", repo, "pr", number, "error", err)
		return nil
	}
	return autoApproveBadge(owner, repo, number, sections)
}

// autoApproveOrgTag is the org headline tag for a badge: auto_yes, auto_maybe
// or auto_no, for a verdict on the PR's current head only — a verdict for an
// older commit says nothing about what is there now.
func autoApproveOrgTag(badge *AutoApproveBadge) string {
	if badge == nil || badge.Verdict == "" || badge.Stale {
		return ""
	}
	return "auto_" + badge.Verdict
}
