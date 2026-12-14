package database

import (
	"reflect"
	"testing"
	"time"
)

func TestTeamMembersRoundTrip(t *testing.T) {
	db := newTestDB(t)

	if _, ok, err := db.GetTeamMembers("acme", "frontend"); ok || err != nil {
		t.Fatalf("empty table: ok=%v err=%v", ok, err)
	}

	fetched := time.Date(2026, 12, 14, 9, 30, 15, 0, time.UTC)
	if err := db.UpsertTeamMembers("Acme", "Frontend", []string{"alice", "Bob"}, fetched); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	// Org and slug match without regard to case, as GitHub matches them.
	got, ok, err := db.GetTeamMembers("acme", "FRONTEND")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if got.Org != "acme" || got.Slug != "frontend" || !reflect.DeepEqual(got.Members, []string{"alice", "Bob"}) {
		t.Errorf("got %+v", got)
	}
	if !got.FetchedAt.Equal(fetched) {
		t.Errorf("FetchedAt = %v, want %v", got.FetchedAt, fetched)
	}

	// A new list replaces the old one whole, and an empty team reads back as
	// empty rather than absent.
	if err := db.UpsertTeamMembers("acme", "frontend", nil, fetched.Add(time.Hour)); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	got, ok, err = db.GetTeamMembers("Acme", "frontend")
	if err != nil || !ok {
		t.Fatalf("Get after replace: ok=%v err=%v", ok, err)
	}
	if got.Members == nil || len(got.Members) != 0 {
		t.Errorf("an empty team reads back as %#v", got.Members)
	}
	if !got.FetchedAt.Equal(fetched.Add(time.Hour)) {
		t.Errorf("FetchedAt after replace = %v", got.FetchedAt)
	}
}

func TestDeleteTeamMembersFetchedBefore(t *testing.T) {
	db := newTestDB(t)

	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	if err := db.UpsertTeamMembers("acme", "old", []string{"alice"}, now.Add(-5*time.Hour)); err != nil {
		t.Fatalf("Upsert old: %v", err)
	}
	if err := db.UpsertTeamMembers("acme", "new", []string{"alice"}, now.Add(-time.Hour)); err != nil {
		t.Fatalf("Upsert new: %v", err)
	}

	n, err := db.DeleteTeamMembersFetchedBefore(now.Add(-4 * time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("Delete = %d, %v; want 1", n, err)
	}
	if _, ok, _ := db.GetTeamMembers("acme", "old"); ok {
		t.Error("the stale list survived")
	}
	if _, ok, _ := db.GetTeamMembers("acme", "new"); !ok {
		t.Error("the fresh list was dropped")
	}
}
