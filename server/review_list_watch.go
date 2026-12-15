package server

import (
	"crs/config"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// Telling a client the review list changed.
//
// Server.PRUpdated covers what a webhook delivery, a submitted review, a
// ranking or an auto-approve verdict changes, one PR at a time. A polling
// cycle rewrites the sections wholesale and announces none of it, and an
// applied AI feature landing (review-ease) changes a row without a PR
// change. So the server keeps a digest of the list as GetAllReviews last
// served it, and after anything that may have changed it (a cycle's end, an
// AI result, a SyncPR) renders the list again and compares: when it differs,
// a subscribed client gets a Server.ReviewsChanged naming the PRs that came,
// went or read differently, and a client showing the list reads it again.
//
// The baseline is the list as last announced (or, before the first
// announcement, as first read), shared by every client of the process —
// each tab behind the web bridge, say. A client's read doesn't move it,
// since another client may still show the older list: it only notes that
// the list was read in a state the baseline doesn't match, so the next
// check announces even if the list has since come back to the baseline. A
// client may so be told of a change it already read; it works out what it
// shows anew from its own list (the web client's toast names only PRs that
// came or went from what the page showed). A list nobody has read yet is
// never announced: no client holds one to update.

// ReviewsChangedMethod is the method a review-list-changed notification names.
const ReviewsChangedMethod = "Server.ReviewsChanged"

// reviewListCheckDelay is how long a check waits after the last thing that
// asked for one, so a burst (a cycle's AI results landing) renders the list
// once.
var reviewListCheckDelay = time.Second

// reviewListCheckMaxWait caps how long a burst can put a check off: past it,
// a new ask leaves the pending check to fire.
var reviewListCheckMaxWait = 10 * time.Second

// ReviewListPR names a PR in a Server.ReviewsChanged notification: one row of
// the list, so a PR listed in two sections is two rows.
type ReviewListPR struct {
	Owner   string `json:"owner"`
	Repo    string `json:"repo"`
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Section string `json:"section"`
}

// ReviewsChanged is a Server.ReviewsChanged notification's params: the review
// list GetAllReviews serves is no longer the one it last served. It names
// what changed rather than carrying the list; a client showing it reads
// GetAllReviews again.
type ReviewsChanged struct {
	// Added are the rows the list has now that it didn't.
	Added []ReviewListPR `json:"added"`
	// Removed are the rows it had that are gone.
	Removed []ReviewListPR `json:"removed"`
	// Changed are the rows on both that read differently (title, CI, tags,
	// rank, ...). All three can be empty when only the org text's details or
	// the order changed.
	Changed []ReviewListPR `json:"changed"`
	// Count is how many rows the list has now.
	Count int `json:"count"`
	// Time is the server's clock when it was sent (RFC 3339).
	Time string `json:"time"`
}

// reviewListState is what the list read as when last served or announced.
type reviewListState struct {
	digest [sha256.Size]byte
	// rows maps each row's key (rowKey) to the row and the digest of its item.
	rows map[string]reviewListRow
}

type reviewListRow struct {
	pr     ReviewListPR
	digest [sha256.Size]byte
}

func rowKey(item ReviewItem) string {
	return fmt.Sprintf("%s\x00%s/%s#%d", item.Section, item.Owner, item.Repo, item.Number)
}

// reviewListStateOf digests the list as GetAllReviews serves it: the org text
// without diffs or comments, and the items.
func reviewListStateOf(content string, items []ReviewItem) reviewListState {
	h := sha256.New()
	h.Write([]byte(content))
	state := reviewListState{rows: make(map[string]reviewListRow, len(items))}
	for _, item := range items {
		raw, err := json.Marshal(item)
		if err != nil {
			raw = []byte(rowKey(item))
		}
		h.Write(raw)
		h.Write([]byte{'\n'})
		state.rows[rowKey(item)] = reviewListRow{
			pr: ReviewListPR{
				Owner:   item.Owner,
				Repo:    item.Repo,
				Number:  item.Number,
				Title:   item.Title,
				Section: item.Section,
			},
			digest: sha256.Sum256(raw),
		}
	}
	copy(state.digest[:], h.Sum(nil))
	return state
}

// diffReviewLists says how next differs from prev, each list in a stable
// order (section, then repo, then number).
func diffReviewLists(prev, next reviewListState, now time.Time) ReviewsChanged {
	change := ReviewsChanged{
		Added:   []ReviewListPR{},
		Removed: []ReviewListPR{},
		Changed: []ReviewListPR{},
		Count:   len(next.rows),
		Time:    now.Format(time.RFC3339),
	}
	for key, row := range next.rows {
		old, ok := prev.rows[key]
		switch {
		case !ok:
			change.Added = append(change.Added, row.pr)
		case old.digest != row.digest:
			change.Changed = append(change.Changed, row.pr)
		}
	}
	for key, row := range prev.rows {
		if _, ok := next.rows[key]; !ok {
			change.Removed = append(change.Removed, row.pr)
		}
	}
	for _, list := range [][]ReviewListPR{change.Added, change.Removed, change.Changed} {
		sort.Slice(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if a.Section != b.Section {
				return a.Section < b.Section
			}
			if a.Owner+"/"+a.Repo != b.Owner+"/"+b.Repo {
				return a.Owner+"/"+a.Repo < b.Owner+"/"+b.Repo
			}
			return a.Number < b.Number
		})
	}
	return change
}

// reviewListWatch holds the list as last served or announced, and the
// pending check.
type reviewListWatch struct {
	mu    sync.Mutex
	known *reviewListState
	timer *time.Timer
	// pendingSince is when the pending check was first asked for.
	pendingSince time.Time
	// timerSeq numbers the timers set, so a timer that fires only clears
	// w.timer when it is still the one there.
	timerSeq uint64
	// generation counts the changes announced, so a check can tell another
	// moved the baseline while it rendered.
	generation uint64
	// readOff is set when a client read the list in a state other than the
	// baseline, and cleared by the next announcement.
	readOff bool

	// render reads the list as GetAllReviews would serve it; notify sends the
	// notification and reports whether it went out. Swapped by tests.
	render func() (string, []ReviewItem, error)
	notify func(ReviewsChanged) bool
	now    func() time.Time
	// listening says whether anyone could hear a notification.
	listening func() bool
}

func newReviewListWatch() *reviewListWatch {
	return &reviewListWatch{
		render: renderReviewList,
		notify: func(c ReviewsChanged) bool {
			n := notifier
			return n != nil && n.Notify(ReviewsChangedMethod, c)
		},
		now:       time.Now,
		listening: func() bool { n := notifier; return n != nil && n.Subscribed() },
	}
}

// reviewList is the server's watch on the review list.
var reviewList = newReviewListWatch()

func renderReviewList() (string, []ReviewItem, error) {
	db := config.C().DB
	if db == nil {
		return "", nil, fmt.Errorf("no database")
	}
	return NewOrgRenderer(db).RenderAndGetItems(RenderOptions{})
}

// served notes the list a client was just given: the baseline, if there is
// none yet, else whether it differs from it.
func (w *reviewListWatch) served(content string, items []ReviewItem) {
	state := reviewListStateOf(content, items)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.known == nil {
		w.known = &state
		return
	}
	if state.digest != w.known.digest {
		w.readOff = true
	}
}

// schedule asks for a check once things have been quiet for
// reviewListCheckDelay. Without a subscribed client's stdio connection
// there's nobody to tell, so it does nothing.
func (w *reviewListWatch) schedule() {
	if !w.listening() {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.known == nil {
		// Nobody has read the list: there's nothing to update.
		return
	}
	now := w.now()
	if w.timer != nil {
		if now.Sub(w.pendingSince) >= reviewListCheckMaxWait {
			// Put off long enough: let the pending check fire.
			return
		}
		if w.timer.Stop() {
			w.startTimerLocked()
			return
		}
	}
	w.pendingSince = now
	w.startTimerLocked()
}

// startTimerLocked sets the timer for a check. Called with w.mu held.
func (w *reviewListWatch) startTimerLocked() {
	w.timerSeq++
	seq := w.timerSeq
	w.timer = time.AfterFunc(reviewListCheckDelay, func() { w.fire(seq) })
}

// fire runs the check timer seq set, clearing it, if it is still the
// pending one, so the next ask schedules anew. A timer that fired as a new
// one was set leaves that one tracked.
func (w *reviewListWatch) fire(seq uint64) {
	w.mu.Lock()
	if w.timerSeq == seq {
		w.timer = nil
	}
	w.mu.Unlock()
	w.check()
}

// check renders the list and, when it differs from the one last announced
// (or a client read it as it was in between), tells the clients. It reports whether it announced a change.
func (w *reviewListWatch) check() bool {
	w.mu.Lock()
	generation := w.generation
	w.mu.Unlock()

	content, items, err := w.render()
	if err != nil {
		slog.Warn("Could not render the review list to look for changes", "error", err)
		return false
	}
	next := reviewListStateOf(content, items)

	w.mu.Lock()
	if w.generation != generation {
		// Another check announced while this rendered: its baseline may be
		// newer than this render, and announcing the difference could tell
		// the reverse of what happened. Look again from the new baseline.
		w.mu.Unlock()
		w.schedule()
		return false
	}
	defer w.mu.Unlock()
	if w.known == nil || (w.known.digest == next.digest && !w.readOff) {
		return false
	}
	change := diffReviewLists(*w.known, next, w.now())
	// Held across the send, so a read noted meanwhile is measured against
	// the baseline this announcement sets.
	if !w.notify(change) {
		// Nobody heard it: keep the old baseline, so the client is told once
		// it subscribes and something else asks for a check.
		return false
	}
	w.known = &next
	w.readOff = false
	// A check rendering alongside this one compares against what it saw
	// before; make it look again from here rather than announce backwards.
	w.generation++
	slog.Info("Review list changed", "added", len(change.Added), "removed", len(change.Removed),
		"changed", len(change.Changed), "count", change.Count)
	return true
}

// NoteReviewListMayHaveChanged asks for a check of the review list, telling a
// subscribed client (Server.ReviewsChanged) if it changed since a client last
// read it. Cheap to call: checks are debounced.
func NoteReviewListMayHaveChanged() {
	reviewList.schedule()
}

// CycleEnded is the workflow manager's cycle-end hook in server mode: it
// ranks the sections (RankSections), then looks for a change to the list the
// cycle may have written.
func CycleEnded() {
	RankSections()
	NoteReviewListMayHaveChanged()
}
