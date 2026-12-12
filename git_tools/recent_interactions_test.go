package git_tools

import (
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
)

// The search behind the interaction set can't see a review submitted a moment
// ago, so a review submitted here is added to the set: the cached one at once,
// and one searched afresh while the index catches up.
func TestNoteOpenInteraction(t *testing.T) {
	const login = "note-user"
	cacheKey := interactionSetCacheKey(login)
	t.Cleanup(func() {
		GlobalCache.Delete(cacheKey)
		recentInteractions.Lock()
		delete(recentInteractions.byLogin, login)
		recentInteractions.Unlock()
	})
	pr := func(number int) *github.PullRequest {
		return &github.PullRequest{
			Number: github.Ptr(number),
			Base:   &github.PullRequestBranch{Repo: &github.Repository{Name: github.Ptr("Widgets"), Owner: &github.User{Login: github.Ptr("Acme")}}},
		}
	}

	cached := InteractionSet{interactionKey("acme", "widgets", 1): true}
	GlobalCache.Set(cacheKey, cached, time.Minute)
	NoteOpenInteraction("Note-User", "Acme", "Widgets", 2)

	set := SearchMyOpenInteractions(login)
	if !set.MayHaveInteracted(pr(1)) || !set.MayHaveInteracted(pr(2)) {
		t.Errorf("cached set after the note = %v, want PRs 1 and 2", set)
	}
	if cached[interactionKey("acme", "widgets", 2)] {
		t.Error("the note wrote to the set filters may be reading rather than a copy")
	}

	// Searched afresh, before the index has the review.
	GlobalCache.Delete(cacheKey)
	orig := fetchInteractionSet
	fetchInteractionSet = func(string) (InteractionSet, error) { return InteractionSet{}, nil }
	t.Cleanup(func() { fetchInteractionSet = orig })
	if set := SearchMyOpenInteractions(login); !set.MayHaveInteracted(pr(2)) || set.MayHaveInteracted(pr(1)) {
		t.Errorf("fresh set = %v, want PR 2 only", set)
	}

	// Long enough after, the search is trusted again.
	recentInteractions.Lock()
	recentInteractions.byLogin[login][interactionKey("acme", "widgets", 2)] = time.Now().Add(-recentInteractionTTL - time.Minute)
	recentInteractions.Unlock()
	GlobalCache.Delete(cacheKey)
	if set := SearchMyOpenInteractions(login); set.MayHaveInteracted(pr(2)) {
		t.Errorf("set = %v still has a note past recentInteractionTTL", set)
	}
}

// A failed search fails open; a note doesn't turn that into a set of one.
func TestNoteOpenInteractionLeavesAFailedSearchOpen(t *testing.T) {
	const login = "note-fail-user"
	cacheKey := interactionSetCacheKey(login)
	GlobalCache.Set(cacheKey, InteractionSet(nil), time.Minute)
	t.Cleanup(func() {
		GlobalCache.Delete(cacheKey)
		recentInteractions.Lock()
		delete(recentInteractions.byLogin, login)
		recentInteractions.Unlock()
	})
	NoteOpenInteraction(login, "acme", "widgets", 2)
	if set := SearchMyOpenInteractions(login); set != nil {
		t.Errorf("set = %v, want nil (unknown)", set)
	}
	NoteOpenInteraction("", "acme", "widgets", 2) // no login: nothing to note
}

func TestDataCacheUpdateAndDelete(t *testing.T) {
	c := NewDataCache()
	if c.Update("missing", func(v interface{}) interface{} { return 1 }) {
		t.Error("updated a missing entry")
	}
	if _, found := c.Get("missing"); found {
		t.Error("Update created an entry")
	}

	c.Set("k", 1, time.Minute)
	before := c.store["k"].Expiration
	if !c.Update("k", func(v interface{}) interface{} { return v.(int) + 1 }) {
		t.Fatal("didn't update a live entry")
	}
	if v, _ := c.Get("k"); v != 2 {
		t.Errorf("value = %v, want 2", v)
	}
	if c.store["k"].Expiration != before {
		t.Error("Update moved the expiration")
	}

	c.Set("old", 1, -time.Second)
	if c.Update("old", func(v interface{}) interface{} { return 2 }) {
		t.Error("updated an expired entry")
	}

	c.Delete("k")
	if _, found := c.Get("k"); found {
		t.Error("Get found a deleted entry")
	}
}

func TestForgetInteractionState(t *testing.T) {
	pr := &github.PullRequest{
		Number: github.Ptr(7),
		Base:   &github.PullRequestBranch{Repo: &github.Repository{Name: github.Ptr("widgets"), Owner: &github.User{Login: github.Ptr("Acme")}}},
	}
	key := "interaction_state:Acme/widgets:7"
	GlobalCache.Set(key, InteractionState{HasUnrespondedComments: true}, time.Minute)
	ForgetInteractionState(pr)
	if _, found := GlobalCache.Get(key); found {
		t.Error("the memoized state survived")
	}
	ForgetInteractionState(nil)
}
