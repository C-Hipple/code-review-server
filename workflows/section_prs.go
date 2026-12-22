package workflows

// PRs put into a section by name.
//
// A section's workflows find its PRs by listing repositories or searching.
// AddPRToSection puts one in without them — a draft an agent has just opened,
// say, which no filter would let through or no cycle has seen yet — and does
// everything for it that a cycle does for a PR it finds: the caches are
// filled, the row written, the desktop notification sent, the worktree made,
// and the plugins and AI features run.
//
// Such a PR is recorded in the database (database.SectionPR) and held in its
// section by a workflow of its own, SectionPRsWorkflow, that no config names:
// a claim on the row like any other workflow's, so the section's own
// workflows can list the PR, or stop listing it, without either getting in
// the other's way. Being a workflow, it is also what keeps the PR current,
// each cycle and with each webhook delivery. The record is what counts: a
// claim without one is released at a cycle's end.

import (
	"crs/config"
	"crs/database"
	"crs/forge"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v74/github"
)

// sectionPRSource names an addition in the logs and the workflow action log.
const sectionPRSource = "added to the section"

// sectionPRsWorkflowName is the name the PRs put into section are claimed
// under, in its rows and in the workflow action log.
func sectionPRsWorkflowName(section string) string {
	return "crs -add-pr: " + section
}

// SectionPRsWorkflow keeps the PRs someone put into a section there, until
// they close or are taken out, or stop being the drafts they were added as in a
// section for drafts.
type SectionPRsWorkflow struct {
	SectionTitle string
	IncludeDiff  bool
	// Notify is whether a PR joining the section is worth a desktop
	// notification: it is when it would be for any workflow writing into it.
	Notify bool
	// DraftsOnly is whether every configured workflow writing into the
	// section takes only drafts. A PR added to such a section as a draft
	// leaves it once it is ready for review, as one they list does.
	DraftsOnly bool
}

// outgrown reports whether pr, on record as added, was added as a draft to a
// section for drafts and is ready for review now.
func (w SectionPRsWorkflow) outgrown(added database.SectionPR, pr *github.PullRequest) bool {
	return w.DraftsOnly && added.Draft && !pr.GetDraft()
}

// sectionPRsWorkflows returns a workflow for each section of cfg that PRs
// were put into. They are built where they are needed rather than with the
// configured ones, as a PR can be added at any time.
func sectionPRsWorkflows(cfg config.Config) []Workflow {
	if cfg.DB == nil {
		return nil
	}
	prs, err := cfg.DB.GetSectionPRs()
	if err != nil {
		slog.Error("Failed to read the PRs added to sections", "error", err)
		return nil
	}
	var workflows []Workflow
	seen := map[string]bool{}
	for _, pr := range prs {
		if seen[pr.Section] {
			continue
		}
		seen[pr.Section] = true
		if wf, ok := sectionPRsWorkflow(cfg, pr.Section); ok {
			workflows = append(workflows, wf)
		}
	}
	return workflows
}

// sectionPRsWorkflow is the workflow for the PRs put into one section; ok is
// false when no configured workflow writes into the section.
func sectionPRsWorkflow(cfg config.Config, section string) (wf SectionPRsWorkflow, ok bool) {
	wf.SectionTitle = section
	wf.DraftsOnly = true
	for _, raw := range cfg.RawWorkflows {
		if raw.SectionTitle != section {
			continue
		}
		ok = true
		wf.IncludeDiff = wf.IncludeDiff || raw.IncludeDiff
		wf.DraftsOnly = wf.DraftsOnly && slices.Contains(raw.Filters, "FilterIsDraft")
		if raw.DesktopNotifications != nil {
			wf.Notify = wf.Notify || *raw.DesktopNotifications
		} else {
			wf.Notify = wf.Notify || cfg.DesktopNotifications
		}
	}
	return wf, ok
}

func (w SectionPRsWorkflow) GetName() string           { return sectionPRsWorkflowName(w.SectionTitle) }
func (w SectionPRsWorkflow) GetOrgSectionName() string { return w.SectionTitle }
func (w SectionPRsWorkflow) ShouldNotify() bool        { return w.Notify }
func (w SectionPRsWorkflow) includesDiff() bool        { return w.IncludeDiff }

// GetPRRequirements is empty: the PRs are fetched one at a time in Run, so
// that one that can't be costs only itself.
func (w SectionPRsWorkflow) GetPRRequirements() []PRRequirement { return nil }

// membershipOf: a PR belongs while it is on record and open, and hasn't
// outgrown the section.
func (w SectionPRsWorkflow) membershipOf(pr *github.PullRequest, _ bool) membership {
	db := config.C().DB
	if db == nil {
		return memberUnknown
	}
	repo := pr.GetBase().GetRepo()
	added, err := db.GetSectionPR(database.SectionPR{
		Section: w.SectionTitle, Owner: repo.GetOwner().GetLogin(), Repo: repo.GetName(), Number: pr.GetNumber(),
	})
	switch {
	case err != nil:
		slog.Error("Failed to look up whether a PR was added to a section", "section", w.SectionTitle, "error", err)
		return memberUnknown
	case added != nil && pr.GetState() == "open" && !w.outgrown(*added, pr):
		return memberYes
	default:
		return memberNo
	}
}

// Run brings the section's added PRs up to date. One that has closed, or
// outgrown the section, is forgotten, which releases its claim when the cycle ends
// (releaseRemovedSectionPRs); one that couldn't be fetched keeps its row as
// it is.
func (w SectionPRsWorkflow) Run(_ []*github.PullRequest, c chan FileChanges, wg *sync.WaitGroup) (RunResult, error) {
	cfg := config.C()
	db := cfg.DB
	added, err := db.GetSectionPRs()
	if err != nil {
		return RunResult{}, fmt.Errorf("reading the PRs added to the section: %w", err)
	}
	section, err := db.GetOrCreateSection(w.SectionTitle, cfg.SectionPriority[w.SectionTitle])
	if err != nil {
		return RunResult{}, fmt.Errorf("getting section %q: %w", w.SectionTitle, err)
	}

	fetched := make([]*addedPR, len(added))
	var fetches sync.WaitGroup
	sem := make(chan struct{}, prefetchConcurrency)
	for i, ref := range added {
		if ref.Section != w.SectionTitle {
			continue
		}
		fetches.Add(1)
		go func() {
			defer fetches.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			fetched[i] = w.fetch(db, ref)
		}()
	}
	fetches.Wait()

	var prs []*github.PullRequest
	var moved []PRKey
	for _, f := range fetched {
		if f == nil {
			continue
		}
		prs = append(prs, f.pr)
		if f.moved {
			moved = append(moved, f.key)
		}
	}
	recordMergeability(db, prs)

	// Only the PRs in hand are written. Unlike ProcessPRsDB this releases
	// nothing, neither what prs leaves out nor what has expired: a PR stays
	// for as long as it is on record.
	var result RunResult
	ttl := time.Now().Add(2 * time.Hour).Unix()
	for _, pr := range prs {
		change := SyncTODOToSectionDB(db, w.GetName(), pr, section, w.IncludeDiff)
		change.TTL = ttl
		change.NotifyOnAdd = w.Notify
		result.Process(&change, c, wg)
	}
	for _, key := range moved {
		SyncPRWorktree(db, key.Owner, key.Repo, key.Number)
	}
	notifyPRsUpdated(moved)
	return result, nil
}

// addedPR is an added PR as a cycle fetched it.
type addedPR struct {
	pr  *github.PullRequest
	key PRKey
	// moved is whether it was new to the caches, or pushed to.
	moved bool
}

// fetch gets an added PR and what its row shows, or nil when it couldn't be
// fetched, or has left the section and was forgotten.
func (w SectionPRsWorkflow) fetch(db *database.DB, ref database.SectionPR) *addedPR {
	key := PRKey{Owner: ref.Owner, Repo: ref.Repo, Number: ref.Number}
	f := key.Forge()
	got, err := f.GetPRs(ref.Owner, ref.Repo, []int{ref.Number})
	if err != nil || len(got) == 0 || got[0] == nil {
		slog.Warn("Could not fetch a PR added to a section; keeping it as it is", "section", w.SectionTitle,
			"owner", ref.Owner, "repo", ref.Repo, "pr", ref.Number, "error", err)
		return nil
	}
	pr := got[0]
	if pr.GetState() != "open" {
		slog.Info("A PR added to a section has closed", "section", w.SectionTitle, "owner", ref.Owner, "repo", ref.Repo, "pr", ref.Number)
		if _, err := db.RemoveSectionPR(ref); err != nil {
			slog.Error("Failed to forget a closed PR added to a section", "section", w.SectionTitle, "pr", ref.Number, "error", err)
		}
		return nil
	}
	if w.outgrown(ref, pr) {
		slog.Info("A draft added to a section for drafts is ready for review", "section", w.SectionTitle, "owner", ref.Owner, "repo", ref.Repo, "pr", ref.Number)
		if err := db.RemoveDraftSectionPR(ref); err != nil {
			slog.Error("Failed to forget a PR added to a section as a draft", "section", w.SectionTitle, "pr", ref.Number, "error", err)
		}
		return nil
	}

	// The row goes by the repository's current name, and the record has to
	// match it. The row under the old name, left without a record, goes when
	// the cycle ends.
	if now := keyAsServed(key, pr); !strings.EqualFold(now.Owner, key.Owner) || !strings.EqualFold(now.Repo, key.Repo) {
		found, err := db.RenameSectionPR(ref, now.Owner, now.Repo)
		if err != nil {
			slog.Error("Failed to follow a renamed repository; keeping its PR as it is", "section", w.SectionTitle,
				"owner", ref.Owner, "repo", ref.Repo, "pr", ref.Number, "error", err)
			return nil
		}
		if !found {
			return nil // Taken out of the section since the records were read.
		}
		slog.Info("The repository of a PR added to a section was renamed", "section", w.SectionTitle,
			"owner", ref.Owner, "repo", ref.Repo, "new_owner", now.Owner, "new_repo", now.Repo, "pr", ref.Number)
		key = now
	}

	// The manager's prefetch warms a new or pushed PR's caches and runs its
	// hooks only for the PRs it lists, which these needn't be among.
	moved := prNeedsCacheWarm(db, key, pr)
	req := AuxDataRequirement{Comments: true, Reviews: true, Commits: true, Teams: true, Diff: w.IncludeDiff}
	if moved {
		req = warmRequirement(req)
	}
	prefetchAuxDataForPRs(f, w.GetName(), key.Owner, key.Repo, []*github.PullRequest{pr}, req)
	return &addedPR{pr: pr, key: key, moved: moved}
}

// keyAsServed is asked, the key pr was fetched by, with its repository named as
// the forge names it, which differs in case or after a rename.
func keyAsServed(asked PRKey, pr *github.PullRequest) PRKey {
	if repo := pr.GetBase().GetRepo(); repo.GetName() != "" && repo.GetOwner().GetLogin() != "" {
		asked.Owner, asked.Repo = repo.GetOwner().GetLogin(), repo.GetName()
	}
	return asked
}

// sectionPRClaims adds to owned, which maps each configured workflow to its
// section, the claims PRs added to those sections are held by, so that a
// sweep for workflows gone from the config leaves them alone.
func sectionPRClaims(owned map[string]string) {
	for _, section := range owned {
		owned[sectionPRsWorkflowName(section)] = section
	}
}

// releaseRemovedSectionPRs releases the claims on rows whose PR is no longer
// on record as added to the section.
func releaseRemovedSectionPRs(db *database.DB) {
	sections, err := db.GetAllSections()
	if err != nil {
		slog.Error("Failed to read the sections to release removed PRs from", "error", err)
		return
	}
	for _, section := range sections {
		items, err := db.GetItemsBySection(section.ID)
		if err != nil {
			slog.Error("Failed to read a section to release removed PRs from", "section", section.SectionName, "error", err)
			continue
		}
		for _, item := range items {
			if !slices.Contains(item.GetWorkflows(), sectionPRsWorkflowName(section.SectionName)) {
				continue
			}
			owner, repo, number, ok := parsePRIdentifier(item.Identifier)
			if !ok {
				continue
			}
			added, err := db.HasSectionPR(database.SectionPR{Section: section.SectionName, Owner: owner, Repo: repo, Number: number})
			if err != nil || added {
				continue
			}
			releaseSectionPR(section, item)
		}
	}
}

// releaseSectionPR takes the added-PR claim off item. The row goes with the
// next prune unless a workflow lists the PR too.
func releaseSectionPR(section *database.Section, item *database.Item) {
	applyChange(SerializedFileChange{FileChange: &FileChanges{
		ChangeType:   "Delete",
		Identifier:   item.Identifier,
		Status:       item.Status,
		Title:        item.Title,
		SectionID:    section.ID,
		SectionName:  section.SectionName,
		WorkflowName: sectionPRsWorkflowName(section.SectionName),
	}}, "closed, ready for review in a section for drafts, or taken out of the section")
}

// AddPRToSection puts an open PR into a section and processes it as a cycle
// would one it had just found: fetched in full, checked against every
// workflow (so it also lands in whichever other sections it belongs in), and
// handed to the post-update hooks. Adding a PR that is there already fetches
// and processes it again, which is how to have a push picked up at once.
//
// It returns the PR as fetched. The hooks run on in the background; a cycle
// writing its sections is waited for.
func AddPRToSection(section string, ref forge.PRRef) (*github.PullRequest, error) {
	cfg := config.C()
	db := cfg.DB
	if db == nil {
		return nil, errors.New("database is not initialized")
	}
	added, ok := sectionPRsWorkflow(cfg, section)
	if !ok {
		return nil, fmt.Errorf("no workflow in the config writes into a section %q", section)
	}
	// Built first: building them records which forge each repository is on.
	configured := MatchWorkflows(cfg.RawWorkflows, &cfg.Repos, cfg.JiraDomain)

	prs, err := forge.ForRepo(ref.Owner, ref.Repo).GetPRs(ref.Owner, ref.Repo, []int{ref.Number})
	if err != nil {
		return nil, fmt.Errorf("fetching %s: %w", ref, err)
	}
	if len(prs) == 0 || prs[0] == nil {
		return nil, fmt.Errorf("%s not found", ref)
	}
	pr := prs[0]
	if pr.GetState() != "open" {
		return nil, fmt.Errorf("%s is %s; only an open PR can be added to a section", ref, pr.GetState())
	}

	// As the forge spells it, whatever was typed: the caches and the row are
	// looked up by these names.
	key := keyAsServed(PRKey{Owner: ref.Owner, Repo: ref.Repo, Number: ref.Number}, pr)
	if err := db.AddSectionPR(database.SectionPR{Section: section, Owner: key.Owner, Repo: key.Repo, Number: key.Number, Draft: pr.GetDraft()}); err != nil {
		return nil, fmt.Errorf("recording %s: %w", ref, err)
	}
	rememberPR(key, pr)

	workflows := append(configured, sectionPRsWorkflows(cfg)...)
	req := warmRequirement(reprocessAuxRequirements(workflows, key.Owner, key.Repo))
	data := fetchAuxDataForPR(key.Forge(), &apiCallCounter{}, added.GetName(), key, req, pr)
	fillCachedCIStatus(db, key, data)
	recordMergeability(db, []*github.PullRequest{pr})

	result := applyReprocessedPR(db, workflows, key, pr, data, sectionPRSource)
	identifier := PRToOrgBridge{PR: pr}.Identifier()
	if !sectionsHolding(db, []string{section}, identifier)[section] {
		return nil, fmt.Errorf("%s could not be written into %q; the server's log says why", ref, section)
	}
	slog.Info("Added a PR to a section", "section", section, "owner", key.Owner, "repo", key.Repo, "pr", key.Number,
		"sections_joined", result.added, "sections_left", result.dropped)

	// A draft's row is only rewritten when its state changes, so its worktree
	// may still be at the head before a push.
	SyncPRWorktree(db, key.Owner, key.Repo, key.Number)
	// After the section is written, so the plugins it always runs run once,
	// for the section.
	notifyPRsUpdated([]PRKey{key})
	return pr, nil
}

// RemovePRFromSection takes out a PR that AddPRToSection put into a section.
// kept names the workflows that list the PR there themselves, which keep it
// in the section. It is an error when the PR wasn't added to the section.
func RemovePRFromSection(section string, ref forge.PRRef) (kept []string, err error) {
	db := config.C().DB
	if db == nil {
		return nil, errors.New("database is not initialized")
	}
	membershipMu.Lock()
	defer membershipMu.Unlock()

	removed, err := db.RemoveSectionPR(database.SectionPR{Section: section, Owner: ref.Owner, Repo: ref.Repo, Number: ref.Number})
	if err != nil {
		return nil, err
	}
	if !removed {
		return nil, fmt.Errorf("%s was not added to %q", ref, section)
	}
	row, err := db.GetSection(section)
	if err != nil {
		// Never written, or retired from the config since.
		return nil, nil
	}
	items, err := db.GetItemsBySection(row.ID)
	if err != nil {
		return nil, err
	}
	identifier := fmt.Sprintf("%s/%s-%d", ref.Owner, ref.Repo, ref.Number)
	for _, item := range items {
		if !strings.EqualFold(item.Identifier, identifier) {
			continue
		}
		releaseSectionPR(row, item)
		for _, name := range item.GetWorkflows() {
			if name != sectionPRsWorkflowName(section) {
				kept = append(kept, name)
			}
		}
		pruneOrphanedItems()
		notifyPRChanged(PRChange{
			Key:     PRKey{Owner: ref.Owner, Repo: ref.Repo, Number: ref.Number},
			Event:   ChangeSections,
			Changes: []string{ChangeSections},
		})
	}
	return kept, nil
}
