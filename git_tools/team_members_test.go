package git_tools

import (
	"context"
	"crs/config"
	"crs/database"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// withTeamMembersFetcher answers fetchTeamMembers with answer, counting the
// calls, against a fresh database (or none, when withDB is false).
func withTeamMembersFetcher(t *testing.T, withDB bool, answer func(org, slug string) ([]string, error)) *atomic.Int32 {
	t.Helper()
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")

	prevCfg := config.C()
	cfg := prevCfg
	cfg.DB = nil
	if withDB {
		db, err := database.NewDB(filepath.Join(t.TempDir(), "test.db"))
		if err != nil {
			t.Fatalf("NewDB: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		cfg.DB = db
	}
	config.SetC(cfg)
	t.Cleanup(func() { config.SetC(prevCfg) })

	prevFetch, prevNow := fetchTeamMembers, teamMembersNow
	t.Cleanup(func() { fetchTeamMembers, teamMembersNow = prevFetch, prevNow })

	calls := &atomic.Int32{}
	fetchTeamMembers = func(_ context.Context, org, slug string) ([]string, error) {
		calls.Add(1)
		return answer(org, slug)
	}
	return calls
}

// forgetTeamMembersInMemory clears what GetTeamMembers keeps in memory for a
// team, as a restart would.
func forgetTeamMembersInMemory(t *testing.T, org, slug string) {
	t.Helper()
	GlobalCache.Delete(teamMembersMemoryKey(org, slug))
	GlobalCache.Delete("team_members_failed:" + org + "/" + slug)
	t.Cleanup(func() {
		GlobalCache.Delete(teamMembersMemoryKey(org, slug))
		GlobalCache.Delete("team_members_failed:" + org + "/" + slug)
	})
}

func TestGetTeamMembersKeepsListsInTheDatabaseForFourHours(t *testing.T) {
	calls := withTeamMembersFetcher(t, true, func(org, slug string) ([]string, error) {
		return []string{"alice", "bob"}, nil
	})
	forgetTeamMembersInMemory(t, "acme", "frontend")

	members, known := GetTeamMembers("acme", "frontend")
	if !known || !reflect.DeepEqual(members, []string{"alice", "bob"}) {
		t.Fatalf("first lookup = %v, %v", members, known)
	}
	if calls.Load() != 1 {
		t.Fatalf("fetches = %d, want 1", calls.Load())
	}

	// The list is in the database, not memory: a lookup spelled differently
	// reads it back without asking GitHub.
	stored, ok, err := config.C().DB.GetTeamMembers("acme", "frontend")
	if err != nil || !ok || !reflect.DeepEqual(stored.Members, []string{"alice", "bob"}) {
		t.Fatalf("stored = %+v, %v, %v", stored, ok, err)
	}
	if members, known := GetTeamMembers("Acme", "Frontend"); !known || len(members) != 2 {
		t.Fatalf("second lookup = %v, %v", members, known)
	}
	if calls.Load() != 1 {
		t.Fatalf("fetches after a stored hit = %d, want 1", calls.Load())
	}

	// Just short of four hours the list still serves; past them GitHub is
	// asked again.
	fetched := stored.FetchedAt
	teamMembersNow = func() time.Time { return fetched.Add(TeamMembersTTL - time.Minute) }
	GetTeamMembers("acme", "frontend")
	if calls.Load() != 1 {
		t.Fatalf("fetches inside the TTL = %d, want 1", calls.Load())
	}
	teamMembersNow = func() time.Time { return fetched.Add(TeamMembersTTL + time.Second) }
	GetTeamMembers("acme", "frontend")
	if calls.Load() != 2 {
		t.Fatalf("fetches past the TTL = %d, want 2", calls.Load())
	}
}

func TestGetTeamMembersDropsExpiredLists(t *testing.T) {
	withTeamMembersFetcher(t, true, func(org, slug string) ([]string, error) {
		return []string{"alice"}, nil
	})
	forgetTeamMembersInMemory(t, "acme", "old")
	forgetTeamMembersInMemory(t, "acme", "new")

	start := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	teamMembersNow = func() time.Time { return start }
	GetTeamMembers("acme", "old")

	// Storing another team's list five hours later drops the old one.
	teamMembersNow = func() time.Time { return start.Add(5 * time.Hour) }
	GetTeamMembers("acme", "new")
	if _, ok, _ := config.C().DB.GetTeamMembers("acme", "old"); ok {
		t.Error("a list past the TTL was kept")
	}
	if _, ok, _ := config.C().DB.GetTeamMembers("acme", "new"); !ok {
		t.Error("the list just fetched was dropped")
	}
}

func TestGetTeamMembersRemembersAFailureBriefly(t *testing.T) {
	calls := withTeamMembersFetcher(t, true, func(org, slug string) ([]string, error) {
		return nil, errors.New("403: needs read:org")
	})
	forgetTeamMembersInMemory(t, "acme", "secret")

	for i := 0; i < 3; i++ {
		if members, known := GetTeamMembers("acme", "secret"); known || members != nil {
			t.Fatalf("lookup %d = %v, %v; want unknown", i, members, known)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("fetches = %d, want 1: a failure isn't retried per PR", calls.Load())
	}
	if _, ok, _ := config.C().DB.GetTeamMembers("acme", "secret"); ok {
		t.Error("a failure was stored as a list")
	}
}

func TestGetTeamMembersSharesOneFetchBetweenConcurrentCallers(t *testing.T) {
	release := make(chan struct{})
	calls := withTeamMembersFetcher(t, true, func(org, slug string) ([]string, error) {
		<-release
		return []string{"alice"}, nil
	})
	forgetTeamMembersInMemory(t, "acme", "busy")

	var wg sync.WaitGroup
	results := make([]bool, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = GetTeamMembers("acme", "busy")
		}(i)
	}
	// Let every caller reach the fetch before it answers.
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()

	for i, known := range results {
		if !known {
			t.Errorf("caller %d got no answer", i)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("fetches = %d, want 1", calls.Load())
	}
}

func TestGetTeamMembersWithoutADatabaseKeepsListsInMemory(t *testing.T) {
	calls := withTeamMembersFetcher(t, false, func(org, slug string) ([]string, error) {
		return []string{"alice"}, nil
	})
	forgetTeamMembersInMemory(t, "acme", "nodb")

	for i := 0; i < 2; i++ {
		if members, known := GetTeamMembers("acme", "nodb"); !known || len(members) != 1 {
			t.Fatalf("lookup %d = %v, %v", i, members, known)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("fetches = %d, want 1", calls.Load())
	}
}
