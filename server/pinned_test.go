package server

import (
	"crs/config"
	"crs/database"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupPinnedTestDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.NewDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	config.SetC(config.Config{DB: db, SectionSorting: map[string]string{}})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	return db
}

func seedSectionItem(t *testing.T, db *database.DB, sectionName string, priority int, owner, repo string, number int, status, title string, tags []string) {
	t.Helper()
	sec, err := db.GetOrCreateSection(sectionName, priority)
	if err != nil {
		t.Fatalf("GetOrCreateSection(%s): %v", sectionName, err)
	}
	details := []string{
		intToString(number),
		"Repo: " + owner + "/" + repo,
		"https://github.com/" + owner + "/" + repo + "/pull/" + intToString(number) + "\n",
		"Title: " + title + "\n",
		"Author: alice\n",
	}
	if _, err := db.UpsertItem(sec.ID, owner+"/"+repo+"-"+intToString(number), status, title, details, tags, 0); err != nil {
		t.Fatalf("UpsertItem: %v", err)
	}
}

func intToString(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestPinnedPRsInAndOutOfSections(t *testing.T) {
	db := setupPinnedTestDB(t)

	// Give the first configured section a negative priority to prove "pinned"
	// still sorts strictly above it.
	seedSectionItem(t, db, "Urgent", -10, "acme", "widgets", 10, "TODO", "Fix widget", []string{"widgets"})
	seedSectionItem(t, db, "Later", 5, "acme", "gadgets", 20, "TODO", "Tune gadget", []string{"gadgets"})

	renderer := NewOrgRenderer(db)

	// Nothing pinned -> no "pinned" section.
	content, items, err := renderer.RenderAndGetItems(RenderOptions{})
	if err != nil {
		t.Fatalf("RenderAndGetItems: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2", len(items))
	}
	if items[0].Section != "Urgent" {
		t.Fatalf("first section = %q, want Urgent", items[0].Section)
	}
	if strings.Contains(content, "* TODO pinned") {
		t.Fatalf("unexpected pinned section in org output:\n%s", content)
	}

	// Cache metadata for a PR that is NOT in any workflow section (merged).
	mergedMeta := PRMetadata{
		Number:    99,
		Title:     "Off-section merged PR",
		Author:    "bob",
		HeadRef:   "feat/off-section",
		State:     "merged",
		URL:       "https://github.com/acme/other/pull/99",
		CreatedAt: "2026-12-01T10:00:00Z",
		MergedAt:  "2026-12-02T12:00:00Z",
	}
	metaBytes, _ := json.Marshal(mergedMeta)
	if err := db.UpsertPRMetadataCache("acme", "other", 99, string(metaBytes)); err != nil {
		t.Fatalf("UpsertPRMetadataCache: %v", err)
	}

	h := &RPCHandler{}
	// Pin: (1) a PR in a section, (2) a cached PR not in any section, (3) an uncached PR not in any section.
	for _, arg := range []PinPRArgs{
		{Owner: "acme", Repo: "gadgets", Number: 20},
		{Owner: "acme", Repo: "other", Number: 99},
		{Owner: "acme", Repo: "unknown", Number: 555},
	} {
		var reply PinPRReply
		if err := h.PinPR(&arg, &reply); err != nil {
			t.Fatalf("PinPR(%+v): %v", arg, err)
		}
		if !reply.Okay || !reply.Pinned {
			t.Fatalf("PinPR reply = %+v, want okay=true pinned=true", reply)
		}
	}

	content, items, err = renderer.RenderAndGetItems(RenderOptions{})
	if err != nil {
		t.Fatalf("RenderAndGetItems after pin: %v", err)
	}

	// Expect 3 items in "pinned" + 1 in "Urgent" + 1 in "Later" = 5 rows.
	if len(items) != 5 {
		t.Fatalf("len(items) = %d, want 5: %+v", len(items), items)
	}
	for i := 0; i < 3; i++ {
		if items[i].Section != PinnedSectionName {
			t.Errorf("items[%d].Section = %q, want %q", i, items[i].Section, PinnedSectionName)
		}
		if !items[i].Pinned {
			t.Errorf("items[%d].Pinned = false, want true", i)
		}
		if items[i].Priority >= -10 {
			t.Errorf("items[%d].Priority = %d, want < -10", i, items[i].Priority)
		}
	}
	if items[3].Section != "Urgent" || items[3].Pinned {
		t.Errorf("items[3] = %+v, want Urgent unpinned", items[3])
	}
	if items[4].Section != "Later" || !items[4].Pinned {
		t.Errorf("items[4] = %+v, want Later pinned=true", items[4])
	}

	// Verify the off-section cached PR was hydrated cleanly.
	var found99, found555 *ReviewItem
	for i := 0; i < 3; i++ {
		switch items[i].Number {
		case 99:
			found99 = &items[i]
		case 555:
			found555 = &items[i]
		}
	}
	if found99 == nil {
		t.Fatalf("PR #99 missing from pinned section")
	}
	if found99.Title != "Off-section merged PR" || found99.Author != "bob" || found99.Status != "DONE" || !strings.Contains(found99.Tags, "merged") {
		t.Errorf("PR #99 hydrated poorly: %+v", found99)
	}
	if found555 == nil {
		t.Fatalf("PR #555 missing from pinned section")
	}
	if found555.URL != "https://github.com/acme/unknown/pull/555" || found555.Status != "TODO" {
		t.Errorf("PR #555 fallback unexpected: %+v", found555)
	}

	// Org output must put "* TODO pinned [1/3]" before "* TODO Urgent [0/1]".
	pinnedIdx := strings.Index(content, "* TODO pinned [1/3]")
	urgentIdx := strings.Index(content, "* TODO Urgent [0/1]")
	if pinnedIdx == -1 || urgentIdx == -1 || pinnedIdx >= urgentIdx {
		t.Fatalf("org ordering wrong (pinnedIdx=%d urgentIdx=%d):\n%s", pinnedIdx, urgentIdx, content)
	}
	if !strings.Contains(content, ":pinned:") {
		t.Errorf("expected :pinned: tag in org content:\n%s", content)
	}

	// Unpin all three -> "pinned" section disappears.
	for _, arg := range []UnpinPRArgs{
		{Owner: "ACME", Repo: "GADGETS", Number: 20},
		{Owner: "acme", Repo: "other", Number: 99},
		{Owner: "acme", Repo: "unknown", Number: 555},
	} {
		var reply UnpinPRReply
		if err := h.UnpinPR(&arg, &reply); err != nil {
			t.Fatalf("UnpinPR(%+v): %v", arg, err)
		}
		if !reply.Okay || reply.Pinned {
			t.Fatalf("UnpinPR reply = %+v, want okay=true pinned=false", reply)
		}
	}

	_, items, err = renderer.RenderAndGetItems(RenderOptions{})
	if err != nil {
		t.Fatalf("RenderAndGetItems after unpin: %v", err)
	}
	if len(items) != 2 || items[0].Section != "Urgent" || items[1].Pinned {
		t.Fatalf("after unpin items = %+v", items)
	}
}

func TestPinPRValidation(t *testing.T) {
	setupPinnedTestDB(t)
	h := &RPCHandler{}
	var pinReply PinPRReply
	if err := h.PinPR(&PinPRArgs{Owner: "", Repo: "r", Number: 1}, &pinReply); err == nil {
		t.Error("expected error for empty owner")
	}
	if err := h.PinPR(&PinPRArgs{Owner: "o", Repo: "r", Number: 0}, &pinReply); err == nil {
		t.Error("expected error for zero number")
	}
	var unpinReply UnpinPRReply
	if err := h.UnpinPR(&UnpinPRArgs{Owner: "o", Repo: "", Number: 1}, &unpinReply); err == nil {
		t.Error("expected error for empty repo")
	}
}

func TestPRPayloadPopulateAndPluginMetadataPinned(t *testing.T) {
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")
	db := setupPinnedTestDB(t)
	if err := db.UpsertRequestedReviewers(42, "widgets", `{}`); err != nil {
		t.Fatalf("UpsertRequestedReviewers: %v", err)
	}
	if err := db.PinPR("acme", "widgets", 42); err != nil {
		t.Fatalf("PinPR: %v", err)
	}

	details := &PRDetails{
		Metadata: PRMetadata{
			Number: 42,
			Title:  "Test",
			State:  "open",
		},
	}
	var payload PRPayload
	payload.populate(details, "", "acme", "widgets", 42)
	if !payload.Metadata.Pinned {
		t.Fatal("PRPayload.populate did not set Metadata.Pinned = true")
	}

	raw, err := pluginMetadataJSON(*payload.Metadata)
	if err != nil {
		t.Fatalf("pluginMetadataJSON: %v", err)
	}
	if strings.Contains(string(raw), `"pinned"`) {
		t.Errorf("pluginMetadataJSON leaked pinned field: %s", string(raw))
	}
}

func TestPinnedDraftOffSectionHydration(t *testing.T) {
	db := setupPinnedTestDB(t)
	draftMeta := PRMetadata{
		Number:    77,
		Title:     "WIP draft",
		Author:    "carol",
		State:     "open",
		Draft:     true,
		URL:       "https://github.com/acme/repo/pull/77",
		CreatedAt: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC).Format(time.RFC3339),
	}
	b, _ := json.Marshal(draftMeta)
	if err := db.UpsertPRMetadataCache("acme", "repo", 77, string(b)); err != nil {
		t.Fatalf("UpsertPRMetadataCache: %v", err)
	}
	if err := db.PinPR("acme", "repo", 77); err != nil {
		t.Fatalf("PinPR: %v", err)
	}

	items, err := NewOrgRenderer(db).GetAllReviewItems()
	if err != nil {
		t.Fatalf("GetAllReviewItems: %v", err)
	}
	if len(items) != 1 || items[0].Section != PinnedSectionName || items[0].Status != "WAITING" || !strings.Contains(items[0].Tags, "draft") {
		t.Fatalf("got %+v, want pinned WAITING draft item", items)
	}
}
