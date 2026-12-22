package database

import "testing"

func TestPinnedPRsRoundTrip(t *testing.T) {
	db := newTestDB(t)

	pinned, err := db.IsPRPinned("C-Hipple", "code-review-server", 42)
	if err != nil || pinned {
		t.Fatalf("empty table IsPRPinned = (%v, %v), want (false, nil)", pinned, err)
	}

	if err := db.PinPR("C-Hipple", "code-review-server", 42); err != nil {
		t.Fatalf("PinPR(42): %v", err)
	}
	if err := db.PinPR("acme", "widgets", 7); err != nil {
		t.Fatalf("PinPR(7): %v", err)
	}

	// Case-insensitive lookup and idempotent re-pin.
	pinned, err = db.IsPRPinned("c-hipple", "CODE-REVIEW-SERVER", 42)
	if err != nil || !pinned {
		t.Fatalf("IsPRPinned case-insensitive = (%v, %v), want (true, nil)", pinned, err)
	}
	if err := db.PinPR("c-hipple", "code-review-server", 42); err != nil {
		t.Fatalf("idempotent PinPR(42): %v", err)
	}

	all, err := db.GetPinnedPRs()
	if err != nil {
		t.Fatalf("GetPinnedPRs: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("GetPinnedPRs len = %d, want 2: %+v", len(all), all)
	}
	// Most recently pinned first (rowid DESC tiebreaker within same second).
	if all[0].Number != 7 || all[1].Number != 42 {
		t.Errorf("order = [%d, %d], want [7, 42]", all[0].Number, all[1].Number)
	}
	if all[1].Owner != "C-Hipple" {
		t.Errorf("original owner casing lost: got %q, want %q", all[1].Owner, "C-Hipple")
	}
	if all[0].PinnedAt.IsZero() {
		t.Error("PinnedAt not populated")
	}

	// Unpin with different casing.
	if err := db.UnpinPR("c-hipple", "code-review-server", 42); err != nil {
		t.Fatalf("UnpinPR(42): %v", err)
	}
	pinned, err = db.IsPRPinned("C-Hipple", "code-review-server", 42)
	if err != nil || pinned {
		t.Fatalf("after UnpinPR, IsPRPinned = (%v, %v), want (false, nil)", pinned, err)
	}

	// Unpinning a non-pinned PR is a no-op.
	if err := db.UnpinPR("C-Hipple", "code-review-server", 42); err != nil {
		t.Fatalf("UnpinPR non-existent: %v", err)
	}

	all, err = db.GetPinnedPRs()
	if err != nil {
		t.Fatalf("GetPinnedPRs after unpin: %v", err)
	}
	if len(all) != 1 || all[0].Number != 7 {
		t.Fatalf("remaining = %+v, want only #7", all)
	}
}

func TestGetPRMetadataCacheCaseInsensitive(t *testing.T) {
	db := newTestDB(t)

	if err := db.UpsertPRMetadataCache("C-Hipple", "Code-Review-Server", 99, `{"title":"Hello"}`); err != nil {
		t.Fatalf("UpsertPRMetadataCache: %v", err)
	}

	got, err := db.GetPRMetadataCacheCaseInsensitive("c-hipple", "code-review-server", 99)
	if err != nil {
		t.Fatalf("GetPRMetadataCacheCaseInsensitive: %v", err)
	}
	if got != `{"title":"Hello"}` {
		t.Errorf("got %q, want %q", got, `{"title":"Hello"}`)
	}

	miss, err := db.GetPRMetadataCacheCaseInsensitive("c-hipple", "code-review-server", 100)
	if err != nil || miss != "" {
		t.Errorf("miss = (%q, %v), want (\"\", nil)", miss, err)
	}
}

func TestFindPRNamesGivesTheNamesThePRIsCachedUnder(t *testing.T) {
	db := newTestDB(t)
	for _, repo := range []string{"Widgets", "widgets"} {
		if err := db.UpsertPRMetadataCache("Acme", repo, 7, "{}"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertPRMetadataCache("Acme", "Gadgets", 7, "{}"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		owner, repo         string
		number              int
		wantOwner, wantRepo string
		wantOK              bool
	}{
		{"acme", "gadgets", 7, "Acme", "Gadgets", true},
		{"Acme", "widgets", 7, "Acme", "widgets", true}, // as spelled, of the two
		{"Acme", "Widgets", 7, "Acme", "Widgets", true},
		{"acme", "gadgets", 8, "acme", "gadgets", false},
	} {
		owner, repo, ok, err := db.FindPRNames(c.owner, c.repo, c.number)
		if err != nil || owner != c.wantOwner || repo != c.wantRepo || ok != c.wantOK {
			t.Errorf("FindPRNames(%s, %s, %d) = %s, %s, %v, %v; want %s, %s, %v",
				c.owner, c.repo, c.number, owner, repo, ok, err, c.wantOwner, c.wantRepo, c.wantOK)
		}
	}
}
