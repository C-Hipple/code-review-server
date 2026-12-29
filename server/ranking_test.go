package server

import (
	"context"
	"crs/config"
	"crs/database"
	"crs/decisions"
	"crs/workflows"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRanker answers ranking requests, scoring each PR by its number through
// scores (a PR it has no score for gets none), and records what it was asked.
type fakeRanker struct {
	mu     sync.Mutex
	scores map[int]float64
	err    error
	asked  []decisions.Request
}

func (f *fakeRanker) Provider() string { return "fake" }
func (f *fakeRanker) Model() string    { return "fake-decision-1" }

func (f *fakeRanker) Decide(_ context.Context, req decisions.Request) (*decisions.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, req)
	if f.err != nil {
		return nil, f.err
	}
	resp := &decisions.Response{Answers: map[string]decisions.Answer{}}
	for key, q := range req.Questions {
		for number, score := range f.scores {
			if strings.Contains(q.Instructions, fmt.Sprintf("#%d,", number)) {
				resp.Answers[key] = decisions.Answer{Type: decisions.Score, Score: score, Confidence: 0.8}
			}
		}
	}
	return resp, nil
}

func (f *fakeRanker) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

// rankingFixture sets up a config whose "Mine" section is ranked by prompt,
// holding open PRs 1-3 and merged PR 4 of acme/widgets, and a fake decisions
// API answering for it.
func rankingFixture(t *testing.T, prompt string) (*database.DB, *fakeRanker) {
	t.Helper()
	db := setupTestDB(t)
	setRankingConfig(t, db, prompt)
	section, err := db.GetOrCreateSection("Mine", 0)
	if err != nil {
		t.Fatalf("GetOrCreateSection: %v", err)
	}
	for _, pr := range []struct {
		number int
		status string
		tags   []string
	}{{1, "TODO", nil}, {2, "TODO", nil}, {3, "WAITING", nil}, {4, "DONE", []string{"merged"}}} {
		details := []string{
			fmt.Sprint(pr.number),
			"Repo: acme/widgets",
			fmt.Sprintf("https://github.com/acme/widgets/pull/%d", pr.number),
		}
		if _, err := db.UpsertItem(section.ID, fmt.Sprint(pr.number), pr.status, fmt.Sprintf("PR %d", pr.number), details, pr.tags, 0); err != nil {
			t.Fatalf("UpsertItem: %v", err)
		}
	}

	fake := &fakeRanker{scores: map[int]float64{1: 0.5, 2: 3.5, 3: 2}}
	savedClient, savedNow := newRankingClient, rankingNow
	newRankingClient = func(config.Config) (decisions.Client, error) { return fake, nil }
	rankingNow = func() time.Time { return time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { newRankingClient, rankingNow = savedClient, savedNow })
	return db, fake
}

func setRankingConfig(t *testing.T, db *database.DB, prompt string) {
	t.Helper()
	config.SetC(config.Config{DB: db, RawWorkflows: []config.RawWorkflow{
		{Name: "mine", WorkflowType: "SyncReviewRequestsWorkflow", SectionTitle: "Mine", RankPrompt: prompt},
		{Name: "other", WorkflowType: "SyncReviewRequestsWorkflow", SectionTitle: "Other"},
	}})
	t.Cleanup(func() { config.SetC(config.Config{}) })
}

func listOrder(t *testing.T, db *database.DB) (string, []ReviewItem) {
	t.Helper()
	items, err := NewOrgRenderer(db).GetAllReviewItems()
	if err != nil {
		t.Fatalf("GetAllReviewItems: %v", err)
	}
	var order []string
	for _, it := range items {
		order = append(order, fmt.Sprint(it.Number))
	}
	return strings.Join(order, " "), items
}

func TestRankSectionsOrdersTheSection(t *testing.T) {
	db, fake := rankingFixture(t, "Releases first.")
	if err := db.UpsertPRMetadataCache("acme", "widgets", 2,
		`{"number":2,"title":"Cut the release","author":"alice","labels":["release"],"body":"Ships 2.0.","ci_status":"success","additions":5,"deletions":1,"changed_files":2,"reviewers":["me"]}`); err != nil {
		t.Fatalf("seeding metadata: %v", err)
	}

	// Unranked: the usual order (open, then drafts, then merged).
	if got, _ := listOrder(t, db); got != "1 2 3 4" && got != "2 1 3 4" {
		t.Fatalf("before ranking: %s", got)
	}

	RankSections()
	if fake.calls() != 1 {
		t.Fatalf("decisions calls = %d, want 1", fake.calls())
	}
	req := fake.asked[0]
	if len(req.Questions) != 3 {
		t.Errorf("asked about %d PRs, want the 3 open ones (not the merged one)", len(req.Questions))
	}
	input := req.Input[0].Text
	for _, want := range []string{"> Releases first.", "Today is 2026-12-09.", "Cut the release", "- Labels: release",
		"> Ships 2.0.", "- Review still requested from: me", "- State: draft"} {
		if !strings.Contains(input, want) {
			t.Errorf("the input lacks %q:\n%s", want, input)
		}
	}
	if strings.Contains(input, "acme/widgets#4") {
		t.Errorf("the merged PR was asked about:\n%s", input)
	}

	got, items := listOrder(t, db)
	if got != "2 3 1 4" {
		t.Errorf("ranked order = %s, want 2 3 1 4", got)
	}
	if items[0].Rank != 1 || items[0].RankScore == nil || *items[0].RankScore != 3.5 || items[2].Rank != 3 {
		t.Errorf("ranks = %d/%v, %d", items[0].Rank, items[0].RankScore, items[2].Rank)
	}
	if items[3].Rank != 0 || items[3].RankScore != nil {
		t.Errorf("the merged PR has rank %d", items[3].Rank)
	}

	stored, ok, _ := db.GetSectionRanking("Mine")
	if !ok || stored.Model != "fake-decision-1" || stored.Provider != "fake" || len(stored.PRs) != 3 {
		t.Errorf("stored = %+v", stored)
	}
}

func TestRankSectionsReadsThePRSizeFromItsDiff(t *testing.T) {
	db, fake := rankingFixture(t, "Small ones first.")
	// As a workflow cycle caches a PR it listed: metadata with no size.
	if err := db.UpsertPRMetadataCache("acme", "widgets", 1, `{"number":1,"title":"Add a greeting"}`); err != nil {
		t.Fatalf("seeding metadata: %v", err)
	}
	if err := db.UpsertPullRequest(1, "widgets", "sha-1", "base-1", aiTestDiff); err != nil {
		t.Fatalf("seeding the diff: %v", err)
	}
	// No diff cached: the size the metadata has.
	if err := db.UpsertPRMetadataCache("acme", "widgets", 2, `{"number":2,"title":"Cut it","additions":9,"deletions":8,"changed_files":7}`); err != nil {
		t.Fatalf("seeding metadata: %v", err)
	}

	RankSections()
	if fake.calls() != 1 {
		t.Fatalf("decisions calls = %d, want 1", fake.calls())
	}
	input := fake.asked[0].Input[0].Text
	for _, want := range []string{"- Size: +3 −1 across 2 files", "- Size: +9 −8 across 7 files"} {
		if !strings.Contains(input, want) {
			t.Errorf("the input lacks %q:\n%s", want, input)
		}
	}
}

func TestRankSectionsAsksAgainOnlyWhenSomethingChanged(t *testing.T) {
	db, fake := rankingFixture(t, "Releases first.")
	RankSections()
	RankSections()
	if fake.calls() != 1 {
		t.Fatalf("an unchanged section was ranked %d times", fake.calls())
	}

	// A new PR in the section.
	section, _ := db.GetOrCreateSection("Mine", 0)
	if _, err := db.UpsertItem(section.ID, "5", "TODO", "PR 5", []string{"5", "Repo: acme/widgets"}, nil, 0); err != nil {
		t.Fatalf("UpsertItem: %v", err)
	}
	RankSections()
	if fake.calls() != 2 {
		t.Fatalf("calls after a new PR = %d, want 2", fake.calls())
	}

	// A new prompt.
	setRankingConfig(t, db, "Small ones first.")
	RankSections()
	if fake.calls() != 3 {
		t.Fatalf("calls after a new prompt = %d, want 3", fake.calls())
	}

	// A new day.
	rankingNow = func() time.Time { return time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC) }
	RankSections()
	if fake.calls() != 4 {
		t.Fatalf("calls on a new day = %d, want 4", fake.calls())
	}
}

func TestRankSectionsKeepsTheLastOrderWhenRankingFails(t *testing.T) {
	db, fake := rankingFixture(t, "Releases first.")
	RankSections()
	before, _ := listOrder(t, db)

	fake.err = errors.New("quota")
	setRankingConfig(t, db, "Something new.")
	RankSections()
	if got, _ := listOrder(t, db); got != before {
		t.Errorf("after a failed ranking: %s, want the last order %s", got, before)
	}
	// It tries again next cycle: nothing was stored for the new prompt.
	RankSections()
	if fake.calls() != 3 {
		t.Errorf("calls = %d, want a retry each cycle", fake.calls())
	}
}

func TestRankSectionsWithoutADecisionsAPI(t *testing.T) {
	db, fake := rankingFixture(t, "Releases first.")
	newRankingClient = func(config.Config) (decisions.Client, error) {
		return nil, &decisions.MissingKeyError{Env: "GEMINI_API_KEY"}
	}
	RankSections()
	if fake.calls() != 0 {
		t.Errorf("calls = %d", fake.calls())
	}
	if _, ok, _ := db.GetSectionRanking("Mine"); ok {
		t.Error("a ranking was stored without an API to ask")
	}
}

func TestUnrankedSectionsKeepTheirOrder(t *testing.T) {
	db, fake := rankingFixture(t, "Releases first.")
	RankSections()

	// The workflow stops asking: its ranking is ignored at once, and dropped
	// at the next cycle's end.
	setRankingConfig(t, db, "")
	if got, items := listOrder(t, db); got == "2 3 1 4" || items[0].Rank != 0 {
		t.Errorf("order without a prompt = %s (rank %d), want the usual one", got, items[0].Rank)
	}
	RankSections()
	if _, ok, _ := db.GetSectionRanking("Mine"); ok {
		t.Error("the ranking of a section no longer ranked survived the cycle")
	}
	if fake.calls() != 1 {
		t.Errorf("calls = %d, want only the first", fake.calls())
	}
}

func TestApplyRankingPutsUnrankedPRsAfterRankedOnes(t *testing.T) {
	entry := func(n int) sectionEntry {
		return sectionEntry{review: ReviewItem{Owner: "o", Repo: "r", Number: n}}
	}
	// Sorted as sortEntries left them: 9 and 8 aren't ranked (new since the
	// last ranking, say).
	entries := []sectionEntry{entry(9), entry(1), entry(8), entry(2)}
	applyRanking(entries, []database.RankedPR{
		{Owner: "o", Repo: "r", Number: 2, Score: 4},
		{Owner: "o", Repo: "r", Number: 7, Score: 3}, // no longer in the section
		{Owner: "o", Repo: "r", Number: 1, Score: 1},
	})
	var got []string
	for _, e := range entries {
		got = append(got, fmt.Sprintf("%d:%d", e.review.Number, e.review.Rank))
	}
	if strings.Join(got, " ") != "2:1 1:2 9:0 8:0" {
		t.Errorf("order = %s, want 2:1 1:2 9:0 8:0", strings.Join(got, " "))
	}
}

func TestRankMovesNamesThePRsThatMoved(t *testing.T) {
	pr := func(n int) database.RankedPR { return database.RankedPR{Owner: "o", Repo: "r", Number: n} }
	changes := rankMoves(
		[]database.RankedPR{pr(1), pr(2), pr(3)},
		[]database.RankedPR{pr(1), pr(3), pr(2), pr(4)},
	)
	var moved []int
	for _, c := range changes {
		moved = append(moved, c.Key.Number)
		if c.Event != RankingEvent || len(c.Changes) != 1 || c.Changes[0] != workflows.ChangeSections || c.Summary != "" {
			t.Errorf("change = %+v", c)
		}
	}
	if fmt.Sprint(moved) != "[3 2 4]" {
		t.Errorf("moved = %v, want [3 2 4]", moved)
	}
}
