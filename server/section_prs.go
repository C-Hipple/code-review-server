package server

import (
	"crs/config"
	"crs/database"
	"crs/forge"
	"crs/workflows"
	"fmt"
	"io"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

// --- Putting a PR into a section from the command line ---
//
// crs -add-pr hands the work to a running server rather than doing it: only a
// server that stays around can see the PR's plugins and AI features through,
// and only it can tell its client to show the PR. The two share nothing but
// the database, so the command leaves a request there
// (database.SectionPRRequest) and every running server looks for one each
// second; whichever claims it does the work (workflows.AddPRToSection) and
// writes down how it went for the command to print. With no server running
// the request waits for the next one to start.

// Variables so tests can shorten them.
var (
	// sectionPRPollInterval is how often a server looks for requests.
	sectionPRPollInterval = time.Second
	// sectionPRPickupWait is how long the command waits for a server to claim
	// its request before taking it that none is running.
	sectionPRPickupWait = 10 * time.Second
	// sectionPRResultWait is how long it then waits for the outcome. A server
	// in the middle of a workflow cycle finishes that first, which can take
	// longer; it is kept under the two minutes agents commonly give a command.
	sectionPRResultWait = 90 * time.Second
	// sectionPRStatusInterval is how often the command looks.
	sectionPRStatusInterval = 200 * time.Millisecond
)

// sectionPRErrorDelay is how long a server leaves the queue alone after
// failing to read it.
const sectionPRErrorDelay = 30 * time.Second

// sectionPRSlots caps how many requests a server works on at once. Each one
// fetches a PR whole.
var sectionPRSlots = make(chan struct{}, 4)

// Seams for tests; production always points them at config.Reload and
// the workflow layer.
var (
	reloadConfigForSectionPR = config.Reload
	addPRToSection           = workflows.AddPRToSection
	removePRFromSection      = workflows.RemovePRFromSection
)

// serveSectionPRs carries out the requests the command line leaves, for as
// long as the server runs.
func serveSectionPRs() {
	db := config.C().DB
	if db == nil {
		return
	}
	// What finished before this server started is in the list its client reads.
	seen, err := db.LastSectionPRRequestFinish()
	for {
		if err == nil {
			seen, err = pollSectionPRs(db, seen)
		}
		if err != nil {
			slog.Error("Could not read the requests to add PRs to sections", "error", err)
			time.Sleep(sectionPRErrorDelay)
			err = nil
			continue
		}
		time.Sleep(sectionPRPollInterval)
	}
}

// pollSectionPRs starts on every request waiting. seen is when a request had
// last finished as of the poll before, and it returns when one has now: if
// another server finished one since, this one's client is told about the
// list too.
func pollSectionPRs(db *database.DB, seen string) (string, error) {
	for {
		req, err := db.ClaimSectionPRRequest()
		if err != nil {
			return seen, err
		}
		if req == nil {
			break
		}
		go carryOutSectionPR(db, *req)
	}
	last, err := db.LastSectionPRRequestFinish()
	if err != nil {
		return seen, err
	}
	if last != seen {
		NoteReviewListMayHaveChanged()
	}
	return last, nil
}

// carryOutSectionPR does what a claimed request asks and records how it went.
func carryOutSectionPR(db *database.DB, req database.SectionPRRequest) {
	sectionPRSlots <- struct{}{}
	defer func() { <-sectionPRSlots }()

	message, err := runSectionPRRequest(req)
	if err != nil {
		slog.Error("Could not carry out a request about a section's PRs", "action", req.Action, "section", req.Section,
			"owner", req.Owner, "repo", req.Repo, "pr", req.Number, "error", err)
		message = err.Error()
	}
	if err := db.FinishSectionPRRequest(req.ID, err != nil, message); err != nil {
		slog.Error("Could not record how a request about a section's PRs went", "request", req.ID, "error", err)
	}
	// As at a cycle's end. Ranking asks an API, so the command doesn't wait
	// for it.
	RankSection(req.Section)
	NoteReviewListMayHaveChanged()
}

func runSectionPRRequest(req database.SectionPRRequest) (message string, err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("Panic carrying out a request about a section's PRs", "panic", p, "stack", string(debug.Stack()))
			err = fmt.Errorf("the server failed: %v", p)
		}
	}()
	// The command checked the section against the config file as it is now.
	if err := reloadConfigForSectionPR(); err != nil {
		slog.Error("Error reloading config before a request about a section's PRs", "error", err)
	}

	ref := forge.PRRef{Owner: req.Owner, Repo: req.Repo, Number: req.Number}
	switch req.Action {
	case database.SectionPRAdd:
		pr, err := addPRToSection(req.Section, ref)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s is in %q at %s. Its plugins and automatic AI features run in the background.",
			ref, req.Section, shortSHA(pr.GetHead().GetSHA())), nil
	case database.SectionPRRemove:
		kept, err := removePRFromSection(req.Section, ref)
		if err != nil {
			return "", err
		}
		if len(kept) > 0 {
			return fmt.Sprintf("%s is no longer added to %q, but stays there while its workflows list it: %s.",
				ref, req.Section, strings.Join(kept, ", ")), nil
		}
		return fmt.Sprintf("%s is out of %q.", ref, req.Section), nil
	}
	return "", fmt.Errorf("unknown request %q", req.Action)
}

// RequestSectionPR is the command's side: it asks a running server to put a
// PR into a section or take it out (action is database.SectionPRAdd or
// SectionPRRemove), waits for it, and writes how it went to w. A request that
// fails is an error; one that is still waiting for a server isn't.
func RequestSectionPR(w io.Writer, action, prArg, section string) error {
	ref, err := forge.ParsePRRef(prArg)
	if err != nil {
		return err
	}
	if ref.Number <= 0 {
		return fmt.Errorf("invalid PR number %d", ref.Number)
	}
	cfg := config.C()
	section, err = findSection(cfg, section)
	if err != nil {
		return err
	}
	id, err := cfg.DB.RequestSectionPR(action, database.SectionPR{
		Section: section, Owner: ref.Owner, Repo: ref.Repo, Number: ref.Number,
	})
	if err != nil {
		return err
	}

	start := time.Now()
	for {
		req, err := cfg.DB.GetSectionPRRequest(id)
		if err != nil {
			return err
		}
		waited := time.Since(start)
		switch {
		case req == nil:
			return fmt.Errorf("the request about %s is gone from the database", ref)
		case req.Failed:
			return fmt.Errorf("%s", req.Message)
		case req.Finished:
			_, err := fmt.Fprintln(w, req.Message)
			return err
		case !req.Claimed && waited > sectionPRPickupWait:
			_, err := fmt.Fprintf(w, "Queued: no crs server took the request. The next one to start (the web client's or Emacs') will carry it out for %s. If one is running, it is an older version: restart it.\n", ref)
			return err
		case waited > sectionPRPickupWait+sectionPRResultWait:
			_, err := fmt.Fprintf(w, "Still working on %s: a server took the request and carries on, probably once its current workflow cycle ends.\n", ref)
			return err
		}
		time.Sleep(sectionPRStatusInterval)
	}
}

// findSection is the configured section called name, in any case.
func findSection(cfg config.Config, name string) (string, error) {
	var titles []string
	for _, wf := range cfg.RawWorkflows {
		if wf.SectionTitle != "" && !slices.Contains(titles, wf.SectionTitle) {
			titles = append(titles, wf.SectionTitle)
		}
	}
	name = strings.TrimSpace(name)
	if slices.Contains(titles, name) {
		return name, nil
	}
	for _, title := range titles {
		if strings.EqualFold(title, name) {
			return title, nil
		}
	}
	quoted := make([]string, len(titles))
	for i, title := range titles {
		quoted[i] = fmt.Sprintf("%q", title)
	}
	return "", fmt.Errorf("no workflow in the config writes into a section %q; the sections are: %s", name, strings.Join(quoted, ", "))
}
