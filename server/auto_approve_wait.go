package server

import (
	"crs/ai"
	"crs/config"
	"crs/database"
	"fmt"
	"log/slog"
	"slices"
	"strings"
)

// Why a PR has no auto-approve verdict. The decision waits for every check its
// sections name to have run at the PR's head, and auto-approve runs none of
// them: a check runs when its plugin does — on its own, with the section
// (AlwaysRunPlugins), or only when someone asks (OnlyOnDemand). One of the last
// kind may never run, so the PR says what it is waiting for, and how to have
// that check run by itself from now on: on the badge in the review list and on
// the PR (AutoApproveBadge.Waiting), and with the feature's output
// (AIFeatureOutput.Waiting, and at the top of its body).

// checkStanding is where one of the checks a PR's sections name stands at the
// PR's head.
type checkStanding struct {
	name string
	// status is the stored result's when it is for the head and its run is over
	// (success or error); else ai.CheckPending while it runs, or ai.CheckNotRun.
	status string
	// inSection is set when a section holding the PR always runs the plugin,
	// and onDemand when nothing runs it on this PR unless someone asks.
	inSection bool
	onDemand  bool
	// again is set when the result is an automatic run's that a section holding
	// the PR replaces with a run of its own (RunSectionPlugins).
	again bool
}

// ran reports whether the check has a result at the head, clean or failed.
func (c checkStanding) ran() bool {
	return c.status == ai.StatusSuccess || c.status == ai.StatusError
}

// settled reports whether the decision can go by the check's result.
func (c checkStanding) settled() bool { return c.ran() && !c.again }

// checkStandings says where each of the named checks stands for a PR at head,
// held by sections, going by its stored plugin results. A check with no
// [[Plugins]] entry is left out: validation reports it, and one that can't run
// is no check.
func checkStandings(cfg config.Config, names, sections []string, head string, rows map[string]database.PluginResultRow) []checkStanding {
	always := alwaysRunIn(cfg, sections)
	var out []checkStanding
	for _, name := range names {
		i := slices.IndexFunc(cfg.Plugins, func(p config.Plugin) bool { return p.Name == name })
		if i < 0 {
			continue
		}
		c := checkStanding{
			name: name, status: ai.CheckNotRun,
			inSection: always[name], onDemand: cfg.Plugins[i].OnlyOnDemand && !always[name],
		}
		if row, stored := rows[name]; stored && head != "" && row.SHA == head {
			switch row.Status {
			case ai.StatusSuccess, ai.StatusError:
				c.status = row.Status
				c.again = always[name] && row.CallType == string(PluginCallAutomatic)
			case pluginStatusPending:
				// A run lost with its process (a restart mid-run) left this row
				// behind: the check hasn't run, and whatever runs it runs it
				// again (runSettled).
				if !pendingRunLost(row) {
					c.status = ai.CheckPending
				}
			}
		}
		out = append(out, c)
	}
	return out
}

// easeStanding is where review-ease stands for a PR's auto-approve decision.
type easeStanding struct {
	// rating is its rating of the head: empty when the feature is off or its
	// run failed.
	rating string
	// settled is set once there is nothing to wait for: the head is rated, or
	// its run failed, or the feature is off.
	settled bool
	// due is set when it is on and has neither a result for the head nor a run
	// in flight.
	due bool
}

func readEaseStanding(cfg config.Config, owner, repo string, number int, head string) easeStanding {
	if entry, _ := cfg.AIFeatureSettings(ai.ReviewEaseID); !entry.Enabled {
		return easeStanding{settled: true}
	}
	stored, found, err := cfg.DB.GetAIResult(owner, repo, number, ai.ReviewEaseID)
	if err != nil {
		slog.Warn("Failed to read review-ease for auto-approve", "repo", repo, "pr", number, "error", err)
	}
	running := aiRunner.Running(owner, repo, number, ai.ReviewEaseID)
	if !found || head == "" || stored.SHA != head || running {
		return easeStanding{due: !running && head != ""}
	}
	ease := easeStanding{settled: true}
	if stored.Status == ai.StatusSuccess {
		ease.rating = ai.StoredReviewEase(stored.Result)
	}
	return ease
}

// AutoApproveWait is what a PR's auto-approve decision is waiting for, and so
// why the PR has no verdict on its head commit. Its texts are written here,
// so that every client says the same.
type AutoApproveWait struct {
	// Reason says what hasn't happened yet, in whole sentences.
	Reason string `json:"reason"`
	// Suggestion says what to do about a check that won't run by itself: run
	// it, or set it to auto-run in the section. Absent when none is missing.
	Suggestion string `json:"suggestion,omitempty"`
	// Checks are the checks the decision can't go by yet, in the order the
	// sections name them. Empty when only the review-ease rating is missing.
	Checks []AutoApproveWaitingCheck `json:"checks"`
	// Sections are the sections Suggestion is about, in file order: those
	// holding the PR whose AutoApprovePlugins name a check that won't run by
	// itself.
	Sections []string `json:"sections,omitempty"`
}

// AutoApproveWaitingCheck is a check an auto-approve decision is waiting for.
type AutoApproveWaitingCheck struct {
	// Name is the plugin's.
	Name string `json:"name"`
	// Status is not-run, or pending while it runs (or is about to run again for
	// its section).
	Status string `json:"status"`
	// OnDemand is set when the check runs on this PR only if someone asks: its
	// plugin is OnlyOnDemand, and no section holding the PR always runs it.
	OnDemand bool `json:"on_demand"`
}

// autoApproveWait says what a PR's auto-approve decision is waiting for, or nil
// when it waits for nothing: the PR is in no section that turns auto-approve
// on, it is closed, everything the decision reads has landed, or the PR hasn't
// been fetched yet, which leaves nothing to say about its checks. It only reads
// the DB.
func autoApproveWait(owner, repo string, number int) *AutoApproveWait {
	cfg := config.C()
	if cfg.DB == nil || !cfg.AutoApproveOn() {
		return nil
	}
	sections, err := prSections(owner, repo, number)
	if err != nil {
		slog.Warn("Failed to look up the sections holding a PR for auto-approve", "repo", repo, "pr", number, "error", err)
		return nil
	}
	settings, ok := cfg.AutoApproveFor(sections)
	if !ok || prClosed(owner, repo, number) {
		return nil
	}
	head, _, _ := cfg.DB.GetPullRequestSHAs(number, repo)
	if head == "" {
		return nil
	}
	rows, err := cfg.DB.GetPluginResultStates(owner, repo, number)
	if err != nil {
		slog.Warn("Failed to read plugin results for auto-approve", "repo", repo, "pr", number, "error", err)
		return nil
	}

	wait := AutoApproveWait{Checks: []AutoApproveWaitingCheck{}}
	// The missing checks by what it takes to get them, each kind a sentence.
	var onDemand, withSection, automatic, again, running []string
	for _, c := range checkStandings(cfg, settings.Plugins, sections, head, rows) {
		if c.settled() {
			continue
		}
		status := c.status
		switch {
		case c.again:
			again, status = append(again, c.name), ai.CheckPending
		case c.status == ai.CheckPending:
			running = append(running, c.name)
		case c.onDemand:
			onDemand = append(onDemand, c.name)
		case c.inSection:
			withSection = append(withSection, c.name)
		default:
			automatic = append(automatic, c.name)
		}
		wait.Checks = append(wait.Checks, AutoApproveWaitingCheck{Name: c.name, Status: status, OnDemand: c.onDemand})
	}

	var reasons []string
	say := func(names []string, one, many string) {
		switch len(names) {
		case 0:
		case 1:
			reasons = append(reasons, names[0]+" "+one)
		default:
			reasons = append(reasons, joinWords(names)+" "+many)
		}
	}
	say(onDemand, "hasn't run on this commit: it only runs on demand.",
		"haven't run on this commit: they only run on demand.")
	say(automatic, "hasn't run on this commit yet: it runs when the PR is opened or pushed to.",
		"haven't run on this commit yet: they run when the PR is opened or pushed to.")
	say(withSection, "hasn't run on this commit yet: it runs with the next sync.",
		"haven't run on this commit yet: they run with the next sync.")
	say(again, "runs again on this commit with the next sync.", "run again on this commit with the next sync.")
	say(running, "is still running.", "are still running.")
	if !readEaseStanding(cfg, owner, repo, number, head).settled {
		reasons = append(reasons, "Review ease hasn't rated this commit yet.")
	}
	if len(reasons) == 0 {
		return nil
	}
	wait.Reason = strings.Join(reasons, " ")

	if len(onDemand) > 0 {
		bySection := cfg.SectionAutoApprove()
		for _, section := range settings.Sections {
			if slices.ContainsFunc(bySection[section].Plugins, func(name string) bool { return slices.Contains(onDemand, name) }) {
				wait.Sections = append(wait.Sections, section)
			}
		}
		wait.Suggestion = suggestAutoRun(len(onDemand), wait.Sections)
	}
	return &wait
}

// suggestAutoRun is the suggestion for a number of checks that sections name
// and nothing runs by itself.
func suggestAutoRun(checks int, sections []string) string {
	it := "it"
	if checks > 1 {
		it = "them"
	}
	quoted := make([]string, len(sections))
	for i, section := range sections {
		quoted[i] = `"` + section + `"`
	}
	return fmt.Sprintf("Run %s on this PR, or set %s to auto-run in %s (AlwaysRunPlugins) to have %s run on every PR there.",
		it, it, joinWords(quoted), it)
}

// joinWords lists words as a sentence does: "a", "a and b", "a, b and c".
func joinWords(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// body is the feature's output body with what the decision is waiting for said
// first: all of it while there is no verdict, and above a report that is still
// shown — one for an older commit, or one asked for before every check had run.
func (w *AutoApproveWait) body(report PluginBody) PluginBody {
	lines := []string{w.Reason}
	if w.Suggestion != "" {
		lines = append(lines, w.Suggestion)
	}
	if strings.TrimSpace(report.BodyContent) == "" {
		return PluginBody{BodyType: BodyTypeMarkdown, BodyContent: "**No verdict yet.** " + strings.Join(lines, "\n\n") + "\n"}
	}
	if report.BodyType != BodyTypeMarkdown {
		return report
	}
	report.BodyContent = "> " + strings.Join(lines, "\n>\n> ") + "\n\n" + report.BodyContent
	return report
}
