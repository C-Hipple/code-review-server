package main

import (
	"context"
	"crs/ai"
	"crs/server"
	"fmt"
	"os"
	"strings"
	"time"
)

// judgment is what the plugins and the decision made of one pull request.
type judgment struct {
	pr      pullRequest
	label   *labeledPR      // what its review found; nil when nobody said
	problem *plantedProblem // what is wrong with it, for a planted one
	// runs and checks are the plugins' answers, in the runner's order: as they
	// came, and as the decision reads them.
	runs    []pluginRun
	checks  []ai.PluginCheck
	verdict ai.AutoApproveReport
	err     error // why there is no verdict
}

// judge has every plugin look at the pull request, then asks for the verdict.
// Without all of the plugins' answers it doesn't: once they are there the
// question would be another.
func (r runner) judge(ctx context.Context, j *judgment, say func(format string, args ...any)) {
	checkedOut := r.checkOut(ctx, j.pr)
	defer checkedOut.remove()

	var failed []string
	for _, p := range r.plugins {
		kept := r.answered(p, j.pr)
		run, status := pluginRun{err: checkedOut.err}, ai.StatusSuccess
		if kept || checkedOut.err == nil {
			run = r.run(p, j.pr)
		}
		if run.err != nil {
			failed, status = append(failed, p.name), ai.StatusError
		}
		check := server.PluginCheck(p.name, status, run.Result)
		j.runs, j.checks = append(j.runs, run), append(j.checks, check)
		switch {
		case run.err != nil:
			say("%s failed: %v", p.name, run.err)
		case !kept:
			say("%s: %s, in %s", p.name, ratingOr(check, "no rating"), time.Duration(run.Seconds*float64(time.Second)).Round(time.Second))
		}
	}
	if len(failed) > 0 {
		j.err = fmt.Errorf("%s failed", strings.Join(failed, " and "))
		return
	}
	if j.verdict, j.err = r.decide(ctx, j.pr, j.checks); j.err != nil {
		say("no verdict: %v", j.err)
		return
	}
	say("verdict: %s", j.verdict.Verdict)
}

func ratingOr(check ai.PluginCheck, none string) string {
	if check.Rating == "" {
		return none
	}
	return check.Rating
}

// checkout is a pull request's code on disk.
type checkout struct {
	dir string // "" when nothing needs it
	err error
}

// checkOut puts the pull request's code where its plugins are told it is,
// unless each of them has answered before.
func (r runner) checkOut(ctx context.Context, pr pullRequest) checkout {
	needed := false
	for _, p := range r.plugins {
		needed = needed || !r.answered(p, pr)
	}
	if !needed {
		return checkout{}
	}
	dir := r.input(pr).Metadata.WorktreePath
	return checkout{dir: dir, err: r.repo.checkOut(ctx, dir, pr.Head)}
}

// remove takes the code away again: a checkout is tens of megabytes.
func (c checkout) remove() {
	if c.dir != "" {
		_ = os.RemoveAll(c.dir)
	}
}
