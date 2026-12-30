package server

import (
	"context"
	"crs/config"
	"crs/database"
	"crs/decisions"
	"crs/ranking"
	"crs/workflows"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"
)

// rankMu serializes RankSections and RankSection so an on-demand section
// re-run overlapping the end of a background cycle doesn't rank the same
// section concurrently and emit duplicate rank-move notifications.
var rankMu sync.Mutex

// rankingTimeout bounds one section's ranking: the decisions call and what
// surrounds it. The next cycle waits on RankSections, so a slow API must not
// hold it up for long.
const rankingTimeout = 2 * time.Minute

// RankingEvent is the PRChange event a re-ranking announces each moved PR
// with. Its only change is workflows.ChangeSections: the PR's row moved, the
// PR itself didn't change.
const RankingEvent = "ranking"

// newRankingClient builds the decisions client a ranking asks: the
// configured decisions API (decisionsProvider). A variable so tests can answer
// for the API.
var newRankingClient = func(cfg config.Config) (decisions.Client, error) {
	return decisions.New(decisionsProvider(cfg), "")
}

// decisionsProvider is the decisions API the server is configured to ask: the
// [AI] table's DefaultProvider when that provider has one, and Gemini's
// (which needs GEMINI_API_KEY) otherwise — a command, or a provider without a
// decisions driver, can't answer one. Section rankings ask it, and every
// plugin is told it (pluginEnv), so a plugin's decisions go to the same place.
func decisionsProvider(cfg config.Config) string {
	provider := cfg.AIProviderFor(config.AIFeature{}).Provider
	if !decisions.Supports(provider) {
		provider = decisions.ProviderGemini
	}
	return provider
}

// rankingNow is the clock the ranking's "today" comes from.
var rankingNow = time.Now

// RankSections ranks every section a workflow's RankPrompt asks for (see
// config.SectionRankPrompts), storing each order for the renderer to list the
// section in, and announcing each PR whose place changed. Registered as the
// workflow manager's cycle-end hook, so it runs once each cycle has written
// its sections. A section whose PRs and prompt are as they were when last
// ranked is left alone, so an unchanged list costs no call; one that can't be
// ranked keeps its last order.
func RankSections() {
	rankMu.Lock()
	defer rankMu.Unlock()
	cfg := config.C()
	db := cfg.DB
	if db == nil {
		return
	}
	prompts := cfg.SectionRankPrompts()
	if _, err := db.DeleteSectionRankingsNotIn(slices.Collect(maps.Keys(prompts))); err != nil {
		slog.Error("Failed to drop rankings of sections no longer ranked", "error", err)
	}
	if len(prompts) == 0 {
		return
	}
	views, err := NewOrgRenderer(db).collectSections()
	if err != nil {
		slog.Error("Failed to read the sections to rank", "error", err)
		return
	}
	var client decisions.Client
	var clientErr error
	clientBuilt := false
	for _, view := range views {
		prompt, ok := prompts[view.section.SectionName]
		if !ok {
			continue
		}
		if !rankSectionView(cfg, db, view, prompt, &client, &clientErr, &clientBuilt) {
			return
		}
	}
}

// RankSection ranks one section when a workflow writing into it sets
// RankPrompt, storing the new order and announcing each PR whose place moved.
// Called after an on-demand section re-run so a ranked section reflects what
// the re-run wrote without touching any other section.
func RankSection(sectionName string) {
	rankMu.Lock()
	defer rankMu.Unlock()
	cfg := config.C()
	db := cfg.DB
	if db == nil {
		return
	}
	prompt, ok := cfg.SectionRankPrompts()[sectionName]
	if !ok {
		return
	}
	views, err := NewOrgRenderer(db).collectSections()
	if err != nil {
		slog.Error("Failed to read the section to rank", "section", sectionName, "error", err)
		return
	}
	var client decisions.Client
	var clientErr error
	clientBuilt := false
	for _, view := range views {
		if view.section.SectionName != sectionName {
			continue
		}
		rankSectionView(cfg, db, view, prompt, &client, &clientErr, &clientBuilt)
		return
	}
}

// rankSectionView ranks one section view, lazily building the decisions client
// on first use. Returns false when no decisions client can be constructed so a
// caller ranking several sections can stop early.
func rankSectionView(cfg config.Config, db *database.DB, view sectionView, prompt string, client *decisions.Client, clientErr *error, clientBuilt *bool) bool {
	section := view.section.SectionName
	candidates := rankingCandidates(db, view)
	today := rankingNow().Format("2006-01-02")
	digest := ranking.Digest(ranking.Request(prompt, today, candidates))
	previous, hadPrevious, err := db.GetSectionRanking(section)
	if err != nil {
		slog.Warn("Failed to read a section's last ranking", "section", section, "error", err)
	}
	if hadPrevious && previous.Digest == digest {
		return true
	}

	var ranked []ranking.Ranked
	provider, model := "", ""
	if len(candidates) > 0 {
		if !*clientBuilt {
			*clientBuilt = true
			*client, *clientErr = newRankingClient(cfg)
		}
		if *clientErr != nil {
			slog.Warn("Can't rank sections: no decisions API", "section", section, "error", *clientErr)
			return false
		}
		provider, model = (*client).Provider(), (*client).Model()
		ctx, cancel := context.WithTimeout(context.Background(), rankingTimeout)
		ranked, err = ranking.Rank(ctx, *client, prompt, today, candidates)
		cancel()
		if err != nil {
			slog.Warn("Failed to rank a section; it keeps its last order", "section", section, "prs", len(candidates), "error", err)
			return true
		}
	}

	next := database.SectionRanking{Section: section, Digest: digest, Provider: provider, Model: model,
		PRs: rankedPRs(ranked, candidates)}
	if err := db.UpsertSectionRanking(next); err != nil {
		slog.Error("Failed to store a section's ranking", "section", section, "error", err)
		return true
	}
	slog.Info("Ranked section", "section", section, "prs", len(candidates), "ranked", len(next.PRs), "model", model)
	for _, change := range rankMoves(previous.PRs, next.PRs) {
		NotifyPRChanged(change)
	}
	return true
}

// rankingCandidates are the section's PRs to rank: the open ones and the
// drafts, since a closed or merged PR has nothing left to review. They are
// taken in a fixed order (repo, then number), not the section's current one,
// which a ranking sets: otherwise each ranking would change what the next is
// asked, and the section would be ranked again every cycle.
func rankingCandidates(db *database.DB, view sectionView) []ranking.Candidate {
	var items []ReviewItem
	for _, e := range view.entries {
		it := e.review
		if (it.Status != "TODO" && it.Status != "WAITING") || it.Repo == "" || it.Number <= 0 {
			continue
		}
		items = append(items, it)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Owner != items[j].Owner {
			return items[i].Owner < items[j].Owner
		}
		if items[i].Repo != items[j].Repo {
			return items[i].Repo < items[j].Repo
		}
		return items[i].Number < items[j].Number
	})

	candidates := make([]ranking.Candidate, 0, len(items))
	for _, it := range items {
		c := ranking.Candidate{
			Key:            rankKey(it.Owner, it.Repo, it.Number),
			Owner:          it.Owner,
			Repo:           it.Repo,
			Number:         it.Number,
			Title:          it.Title,
			Author:         it.Author,
			Draft:          it.Status == "WAITING",
			ReviewEase:     it.ReviewEase,
			MergeConflicts: it.MergeConflicts,
			CommentCount:   it.CommentCount,
		}
		if !it.CreatedAt.IsZero() {
			c.ListedSince = it.CreatedAt.Format("2006-01-02")
		}
		// The PR's metadata as the last fetch cached it. Without it the
		// candidate still has what the list row shows.
		if raw, err := db.GetPRMetadataCache(it.Owner, it.Repo, it.Number); err == nil && raw != "" {
			var md PRMetadata
			if json.Unmarshal([]byte(raw), &md) == nil {
				if md.Title != "" {
					c.Title = md.Title
				}
				if md.Author != "" {
					c.Author = md.Author
				}
				c.Draft = c.Draft || md.Draft
				c.Labels = md.Labels
				if diff, _, err := db.GetPullRequest(it.Number, it.Repo); err == nil {
					md.setSize(diff)
				}
				c.Additions, c.Deletions, c.ChangedFiles = md.Additions, md.Deletions, md.ChangedFiles
				c.CIStatus = md.CIStatus
				c.ApprovedBy = md.ApprovedBy
				c.ChangesRequestedBy = md.ChangesRequestedBy
				c.ReviewersRequested = append(append([]string{}, md.Reviewers...), md.RequestedTeams...)
				c.Description = md.Body
			}
		}
		candidates = append(candidates, c)
	}
	return candidates
}

// rankKey is how a ranking names a PR: the short repo name, as the caches
// key it.
func rankKey(owner, repo string, number int) string {
	return fmt.Sprintf("%s/%s#%d", owner, repo, number)
}

// rankedPRs turns a ranking's keys back into the PRs they name.
func rankedPRs(ranked []ranking.Ranked, candidates []ranking.Candidate) []database.RankedPR {
	byKey := make(map[string]ranking.Candidate, len(candidates))
	for _, c := range candidates {
		byKey[c.Key] = c
	}
	prs := make([]database.RankedPR, 0, len(ranked))
	for _, r := range ranked {
		c, ok := byKey[r.Key]
		if !ok {
			continue
		}
		prs = append(prs, database.RankedPR{Owner: c.Owner, Repo: c.Repo, Number: c.Number, Score: r.Score, Confidence: r.Confidence})
	}
	return prs
}

// rankMoves is the change to announce for each PR whose place in the ranking
// changed, so a list showing the section reads it again. Only its row moved,
// so the change is workflows.ChangeSections alone, which an open review of
// the PR ignores.
func rankMoves(before, after []database.RankedPR) []workflows.PRChange {
	was := make(map[string]int, len(before))
	for i, pr := range before {
		was[rankKey(pr.Owner, pr.Repo, pr.Number)] = i
	}
	var changes []workflows.PRChange
	for i, pr := range after {
		if j, ok := was[rankKey(pr.Owner, pr.Repo, pr.Number)]; ok && j == i {
			continue
		}
		changes = append(changes, workflows.PRChange{
			Key:     workflows.PRKey{Owner: pr.Owner, Repo: pr.Repo, Number: pr.Number},
			Event:   RankingEvent,
			Changes: []string{workflows.ChangeSections},
		})
	}
	return changes
}

// loadSectionRanks reads the stored order of each section that is ranked
// now; a section whose workflows no longer ask for it is left out, so it falls
// back to its usual order at once.
func loadSectionRanks(db *database.DB) map[string][]database.RankedPR {
	prompts := config.C().SectionRankPrompts()
	if len(prompts) == 0 || db == nil {
		return nil
	}
	stored, err := db.GetSectionRankings()
	if err != nil {
		slog.Warn("Failed to read section rankings; listing sections in their usual order", "error", err)
		return nil
	}
	ranks := map[string][]database.RankedPR{}
	for section := range prompts {
		if r, ok := stored[section]; ok {
			ranks[section] = r.PRs
		}
	}
	return ranks
}

// applyRanking orders a ranked section: its ranked PRs first, highest
// priority first, then the rest in the order sortEntries left them. It fills
// in each ranked entry's Rank and RankScore. order lists the ranked PRs in
// the stored order.
func applyRanking(entries []sectionEntry, order []database.RankedPR) {
	place := make(map[string]int, len(order))
	for i, pr := range order {
		place[rankKey(pr.Owner, pr.Repo, pr.Number)] = i
	}
	rankOf := func(e sectionEntry) (int, bool) {
		i, ok := place[rankKey(e.review.Owner, e.review.Repo, e.review.Number)]
		return i, ok
	}
	sort.SliceStable(entries, func(i, j int) bool {
		ri, oki := rankOf(entries[i])
		rj, okj := rankOf(entries[j])
		if oki != okj {
			return oki
		}
		return oki && ri < rj
	})
	n := 0
	for i := range entries {
		at, ok := rankOf(entries[i])
		if !ok {
			continue
		}
		n++
		score := order[at].Score
		entries[i].review.Rank = n
		entries[i].review.RankScore = &score
	}
}
