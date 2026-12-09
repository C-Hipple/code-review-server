package database

import (
	"testing"
)

func TestSectionRankingRoundTrip(t *testing.T) {
	db := newTestDB(t)

	if _, ok, err := db.GetSectionRanking("Mine"); ok || err != nil {
		t.Fatalf("empty table: ok=%v err=%v", ok, err)
	}

	first := SectionRanking{Section: "Mine", Digest: "d1", Provider: "gemini", Model: "gemini-decision-1",
		PRs: []RankedPR{{Owner: "o", Repo: "r", Number: 2, Score: 3.5, Confidence: 0.7}, {Owner: "o", Repo: "r", Number: 1, Score: 1}}}
	if err := db.UpsertSectionRanking(first); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	got, ok, err := db.GetSectionRanking("Mine")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if got.Digest != "d1" || got.Model != "gemini-decision-1" || len(got.PRs) != 2 || got.PRs[0] != first.PRs[0] {
		t.Errorf("got %+v", got)
	}
	if got.RankedAt.IsZero() {
		t.Error("RankedAt not read back")
	}

	// A new ranking replaces the old one whole.
	if err := db.UpsertSectionRanking(SectionRanking{Section: "Mine", Digest: "d2", PRs: []RankedPR{{Owner: "o", Repo: "r", Number: 9}}}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if err := db.UpsertSectionRanking(SectionRanking{Section: "Team", Digest: "t"}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	all, err := db.GetSectionRankings()
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	if len(all) != 2 || all["Mine"].Digest != "d2" || len(all["Mine"].PRs) != 1 || all["Mine"].PRs[0].Number != 9 {
		t.Errorf("all = %+v", all)
	}
	if all["Team"].PRs == nil || len(all["Team"].PRs) != 0 {
		t.Errorf("a ranking of nothing reads back as %#v", all["Team"].PRs)
	}

	if n, err := db.DeleteSectionRankingsNotIn([]string{"Team"}); err != nil || n != 1 {
		t.Fatalf("DeleteNotIn = %d, %v", n, err)
	}
	if _, ok, _ := db.GetSectionRanking("Mine"); ok {
		t.Error("Mine survived")
	}
	if n, err := db.DeleteSectionRankingsNotIn(nil); err != nil || n != 1 {
		t.Fatalf("DeleteNotIn(nil) = %d, %v", n, err)
	}
}
