package server

import (
	"testing"
	"time"
)

func listItem(section, repo string, number int, title string) ReviewItem {
	return ReviewItem{Section: section, Owner: "acme", Repo: repo, Number: number, Title: title}
}

type fakeReviewList struct {
	content string
	items   []ReviewItem
	sent    []ReviewsChanged
	deliver bool
}

func (f *fakeReviewList) watch() *reviewListWatch {
	w := newReviewListWatch()
	w.render = func() (string, []ReviewItem, error) { return f.content, f.items, nil }
	w.notify = func(c ReviewsChanged) bool {
		if !f.deliver {
			return false
		}
		f.sent = append(f.sent, c)
		return true
	}
	w.now = func() time.Time { return time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC) }
	w.listening = func() bool { return false }
	return w
}

func TestReviewListWatchUnreadListIsNotAnnounced(t *testing.T) {
	f := &fakeReviewList{deliver: true, items: []ReviewItem{listItem("Mine", "app", 1, "Fix")}}
	w := f.watch()
	if w.check() {
		t.Fatal("announced a list no client has read")
	}
	if len(f.sent) != 0 {
		t.Fatalf("sent %d notifications", len(f.sent))
	}
}

func TestReviewListWatchAnnouncesAddedRemovedAndChanged(t *testing.T) {
	f := &fakeReviewList{deliver: true, content: "* Mine", items: []ReviewItem{
		listItem("Mine", "app", 1, "Fix"),
		listItem("Mine", "app", 2, "Feature"),
	}}
	w := f.watch()
	w.served(f.content, f.items)

	if w.check() {
		t.Fatal("announced a list that hadn't changed")
	}

	f.items = []ReviewItem{
		listItem("Mine", "app", 1, "Fix the bug"),
		listItem("Team", "lib", 3, "Docs"),
	}
	if !w.check() {
		t.Fatal("didn't announce a changed list")
	}
	got := f.sent[0]
	if len(got.Added) != 1 || got.Added[0].Repo != "lib" || got.Added[0].Number != 3 || got.Added[0].Section != "Team" {
		t.Errorf("Added = %+v", got.Added)
	}
	if len(got.Removed) != 1 || got.Removed[0].Number != 2 {
		t.Errorf("Removed = %+v", got.Removed)
	}
	if len(got.Changed) != 1 || got.Changed[0].Number != 1 || got.Changed[0].Title != "Fix the bug" {
		t.Errorf("Changed = %+v", got.Changed)
	}
	if got.Count != 2 || got.Time != "2026-12-15T12:00:00Z" {
		t.Errorf("Count, Time = %d, %q", got.Count, got.Time)
	}

	// Announced once: the next check compares against what was announced.
	if w.check() {
		t.Error("announced the same change twice")
	}
}

func TestReviewListWatchOrgTextChangeIsAnnounced(t *testing.T) {
	f := &fakeReviewList{deliver: true, content: "* Mine\n  CI: pending", items: []ReviewItem{listItem("Mine", "app", 1, "Fix")}}
	w := f.watch()
	w.served(f.content, f.items)
	f.content = "* Mine\n  CI: success"
	if !w.check() {
		t.Fatal("didn't announce a change to the org text's details")
	}
	if c := f.sent[0]; len(c.Added)+len(c.Removed)+len(c.Changed) != 0 {
		t.Errorf("named rows for a details-only change: %+v", c)
	}
}

func TestReviewListWatchOneClientsReadDoesNotSilenceAnother(t *testing.T) {
	f := &fakeReviewList{deliver: true, items: []ReviewItem{listItem("Mine", "app", 1, "Fix")}}
	w := f.watch()
	w.served(f.content, f.items)

	// One tab reads the list mid-cycle, with #2 already in it; another still
	// shows the list without it.
	f.items = append(f.items, listItem("Mine", "app", 2, "New"))
	w.served(f.content, f.items)
	if !w.check() {
		t.Fatal("a read silenced the change for the client that hadn't read it")
	}
	if a := f.sent[0].Added; len(a) != 1 || a[0].Number != 2 {
		t.Errorf("Added = %+v", a)
	}
	if w.check() {
		t.Error("announced the same change twice")
	}
}

func TestReviewListWatchReadOfALaterUndoneChangeIsAnnounced(t *testing.T) {
	f := &fakeReviewList{deliver: true, items: []ReviewItem{listItem("Mine", "app", 1, "Fix")}}
	w := f.watch()
	w.served(f.content, f.items)

	// A client reads #2 in the list; by the check it has gone again.
	w.served(f.content, append(append([]ReviewItem{}, f.items...), listItem("Mine", "app", 2, "Brief")))
	if !w.check() {
		t.Fatal("left the client showing a PR the list no longer has")
	}
	if c := f.sent[0]; len(c.Added)+len(c.Removed)+len(c.Changed) != 0 {
		t.Errorf("named rows against the unchanged baseline: %+v", c)
	}
	if w.check() {
		t.Error("announced again with nothing read since")
	}
}

func TestReviewListWatchUndeliveredChangeIsKept(t *testing.T) {
	f := &fakeReviewList{items: []ReviewItem{listItem("Mine", "app", 1, "Fix")}}
	w := f.watch()
	w.served(f.content, f.items)

	f.items = nil
	if w.check() {
		t.Fatal("reported a change nobody heard as announced")
	}
	f.deliver = true
	if !w.check() {
		t.Fatal("dropped a change that wasn't delivered")
	}
	if len(f.sent[0].Removed) != 1 {
		t.Errorf("Removed = %+v", f.sent[0].Removed)
	}
}

func TestReviewListWatchSameRowInTwoSections(t *testing.T) {
	f := &fakeReviewList{deliver: true, items: []ReviewItem{listItem("Mine", "app", 1, "Fix")}}
	w := f.watch()
	w.served(f.content, f.items)
	f.items = append(f.items, listItem("Team", "app", 1, "Fix"))
	if !w.check() {
		t.Fatal("didn't announce a PR joining a second section")
	}
	if a := f.sent[0].Added; len(a) != 1 || a[0].Section != "Team" {
		t.Errorf("Added = %+v", a)
	}
}

func TestReviewListWatchOverlappingChecksNeverGoBackwards(t *testing.T) {
	f := &fakeReviewList{deliver: true, items: []ReviewItem{listItem("Mine", "app", 1, "Fix")}}
	w := f.watch()
	w.served(f.content, f.items)

	// Check A renders the old list; while it does, check B renders a newer
	// one and announces it.
	old := f.items
	newer := append(append([]ReviewItem{}, f.items...), listItem("Mine", "app", 2, "New"))
	w.render = func() (string, []ReviewItem, error) {
		w.render = func() (string, []ReviewItem, error) { return "", newer, nil }
		if !w.check() {
			t.Fatal("check B didn't announce the new PR")
		}
		return "", old, nil
	}
	if w.check() {
		t.Fatal("check A announced its older render after B")
	}
	if len(f.sent) != 1 || len(f.sent[0].Added) != 1 {
		t.Fatalf("sent %+v", f.sent)
	}
}

func TestReviewListWatchBurstCannotPutTheCheckOffForever(t *testing.T) {
	f := &fakeReviewList{deliver: true}
	w := f.watch()
	w.listening = func() bool { return true }
	w.served("", nil)
	clock := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return clock }
	saved := reviewListCheckDelay
	reviewListCheckDelay = time.Hour
	defer func() { reviewListCheckDelay = saved }()

	w.schedule()
	first := w.timer
	defer func() { w.mu.Lock(); w.timer.Stop(); w.mu.Unlock() }()

	// Asks within the cap put the check off.
	clock = clock.Add(5 * time.Second)
	w.schedule()
	if w.timer == first {
		t.Fatal("an ask within the cap didn't put the check off")
	}
	putOff := w.timer

	// Past the cap, the pending check is left to fire.
	clock = clock.Add(6 * time.Second)
	w.schedule()
	if w.timer != putOff {
		t.Error("an ask past the cap put the check off again")
	}
}

func TestReviewListWatchStaleTimerLeavesTheNewOneTracked(t *testing.T) {
	f := &fakeReviewList{deliver: true}
	w := f.watch()
	w.listening = func() bool { return true }
	w.served("", nil)
	saved := reviewListCheckDelay
	reviewListCheckDelay = time.Hour
	defer func() { reviewListCheckDelay = saved }()

	w.schedule()
	w.mu.Lock()
	staleSeq := w.timerSeq
	w.mu.Unlock()
	// The first timer has fired (Stop can't cancel it) as a new one is set.
	w.mu.Lock()
	w.timer.Stop()
	w.startTimerLocked()
	current := w.timer
	w.mu.Unlock()
	defer current.Stop()

	w.fire(staleSeq)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer != current {
		t.Error("a stale timer firing dropped the pending one")
	}
}

// listChecks stands in for the server's review list watch, rendering nothing,
// and returns whether anything has asked for a check of the list since it was
// last called.
func listChecks(t *testing.T) func() bool {
	t.Helper()
	w := newReviewListWatch()
	w.known = &reviewListState{}
	w.listening = func() bool { return true }
	w.render = func() (string, []ReviewItem, error) { return "", nil, nil }
	savedList, savedDelay := reviewList, reviewListCheckDelay
	reviewList, reviewListCheckDelay = w, time.Hour
	checked := func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.timer == nil {
			return false
		}
		w.timer.Stop()
		w.timer = nil
		return true
	}
	t.Cleanup(func() {
		checked()
		reviewList, reviewListCheckDelay = savedList, savedDelay
	})
	return checked
}
