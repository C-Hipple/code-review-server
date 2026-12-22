package database

import (
	"path/filepath"
	"testing"
	"time"
)

func sectionPRTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := NewDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func claimSectionPR(t *testing.T, db *DB) *SectionPRRequest {
	t.Helper()
	req, err := db.ClaimSectionPRRequest()
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestSectionPRRequestsAreClaimedOnceAndInOrder(t *testing.T) {
	db := sectionPRTestDB(t)
	pr := SectionPR{Section: "Agents", Owner: "acme", Repo: "widgets", Number: 7}
	other := SectionPR{Section: "Agents", Owner: "acme", Repo: "widgets", Number: 8}
	var ids []int64
	for _, r := range []struct {
		action string
		pr     SectionPR
	}{{SectionPRAdd, pr}, {SectionPRRemove, SectionPR{Section: "Agents", Owner: "ACME", Repo: "Widgets", Number: 7}}, {SectionPRAdd, other}} {
		id, err := db.RequestSectionPR(r.action, r.pr)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}

	first := claimSectionPR(t, db)
	if first == nil || first.ID != ids[0] || first.Action != SectionPRAdd || first.SectionPR != pr || !first.Claimed || first.Finished {
		t.Fatalf("first claim = %+v", first)
	}
	// The removal waits for the addition of the same PR; the other PR doesn't.
	if next := claimSectionPR(t, db); next == nil || next.ID != ids[2] {
		t.Fatalf("second claim = %+v, want the other PR's", next)
	}
	if next := claimSectionPR(t, db); next != nil {
		t.Fatalf("claimed %+v while the PR's earlier request runs", next)
	}

	if err := db.FinishSectionPRRequest(ids[0], true, "not found"); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetSectionPRRequest(ids[0]); err != nil || !got.Finished || !got.Failed || got.Message != "not found" {
		t.Errorf("finished request = %+v, %v", got, err)
	}
	if next := claimSectionPR(t, db); next == nil || next.ID != ids[1] || next.Action != SectionPRRemove {
		t.Errorf("claim after it finished = %+v, want the removal", next)
	}
}

func TestSectionPRRequestOfAServerThatWentAwayIsClaimedAgain(t *testing.T) {
	db := sectionPRTestDB(t)
	id, err := db.RequestSectionPR(SectionPRAdd, SectionPR{Section: "Agents", Owner: "acme", Repo: "widgets", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	claimSectionPR(t, db)
	if _, err := db.Exec(`UPDATE SectionPRRequests SET claimed_at = ?`, sectionPRTime(time.Now().Add(-sectionPRClaimExpiry-time.Second))); err != nil {
		t.Fatal(err)
	}
	if req := claimSectionPR(t, db); req == nil || req.ID != id {
		t.Errorf("claim = %+v, want the abandoned request", req)
	}
}
