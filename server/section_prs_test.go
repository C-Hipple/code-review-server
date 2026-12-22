package server

import (
	"crs/config"
	"crs/database"
	"crs/forge"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
)

// sectionPRQueueSetup configures two sections, shortens the command's waits,
// and stands in for the workflow layer with add and remove.
func sectionPRQueueSetup(t *testing.T,
	add func(string, forge.PRRef) (*github.PullRequest, error),
	remove func(string, forge.PRRef) ([]string, error)) *database.DB {
	t.Helper()
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db, RawWorkflows: []config.RawWorkflow{
		{Name: "mine", SectionTitle: "My PRs"},
		{Name: "agents", SectionTitle: "Agents"},
		{Name: "more", SectionTitle: "Agents"},
	}})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	pickup, result, status := sectionPRPickupWait, sectionPRResultWait, sectionPRStatusInterval
	reload, oldAdd, oldRemove := reloadConfigForSectionPR, addPRToSection, removePRFromSection
	sectionPRPickupWait, sectionPRResultWait, sectionPRStatusInterval = 5*time.Second, 5*time.Second, time.Millisecond
	reloadConfigForSectionPR = func() error { return nil }
	addPRToSection, removePRFromSection = add, remove
	t.Cleanup(func() {
		// A request still being carried out reads the seams.
		for range cap(sectionPRSlots) {
			sectionPRSlots <- struct{}{}
		}
		for range cap(sectionPRSlots) {
			<-sectionPRSlots
		}
		sectionPRPickupWait, sectionPRResultWait, sectionPRStatusInterval = pickup, result, status
		reloadConfigForSectionPR, addPRToSection, removePRFromSection = reload, oldAdd, oldRemove
	})
	return db
}

// serve polls for requests, as a running server does, until the test ends.
func servePolls(t *testing.T, db *database.DB) {
	t.Helper()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				if _, err := pollSectionPRs(db, ""); err != nil {
					t.Error(err)
				}
			}
		}
	}()
	t.Cleanup(func() { close(stop); <-done })
}

func TestTheCommandHandsAPRToARunningServer(t *testing.T) {
	var asked []string
	db := sectionPRQueueSetup(t,
		func(section string, ref forge.PRRef) (*github.PullRequest, error) {
			asked = append(asked, "add "+ref.String()+" to "+section)
			switch ref.Number {
			case 8:
				return nil, errors.New("acme/widgets#8 is closed")
			case 9:
				panic("boom")
			}
			return &github.PullRequest{Head: &github.PullRequestBranch{SHA: github.Ptr("0123456789abcdef")}}, nil
		},
		func(section string, ref forge.PRRef) ([]string, error) {
			asked = append(asked, "remove "+ref.String()+" from "+section)
			return []string{"agents"}, nil
		})
	servePolls(t, db)

	run := func(action, pr, section string) (string, error) {
		var out strings.Builder
		err := RequestSectionPR(&out, action, pr, section)
		return out.String(), err
	}
	// The PR as `gh pr create` prints it, the section in another case.
	out, err := run(database.SectionPRAdd, "https://github.com/acme/widgets/pull/7\n", "agents")
	if err != nil || !strings.Contains(out, `acme/widgets#7 is in "Agents" at 0123456`) {
		t.Errorf("adding = %q, %v", out, err)
	}
	if out, err := run(database.SectionPRAdd, "acme/widgets/8", "Agents"); err == nil || err.Error() != "acme/widgets#8 is closed" || out != "" {
		t.Errorf("adding a closed PR = %q, %v", out, err)
	}
	if _, err := run(database.SectionPRAdd, "acme/widgets/9", "Agents"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("a panic in the server = %v", err)
	}
	if out, err := run(database.SectionPRRemove, "acme/widgets#7", "Agents"); err != nil || !strings.Contains(out, "stays there while its workflows list it: agents") {
		t.Errorf("removing = %q, %v", out, err)
	}
	want := []string{"add acme/widgets#7 to Agents", "add acme/widgets#8 to Agents", "add acme/widgets#9 to Agents", "remove acme/widgets#7 from Agents"}
	if !slices.Equal(asked, want) {
		t.Errorf("the server was asked to %q, want %q", asked, want)
	}
}

func TestTheCommandLeavesTheRequestWhenNoServerRuns(t *testing.T) {
	added := make(chan forge.PRRef, 1)
	db := sectionPRQueueSetup(t, func(_ string, ref forge.PRRef) (*github.PullRequest, error) {
		added <- ref
		return &github.PullRequest{}, nil
	}, nil)
	sectionPRPickupWait = 10 * time.Millisecond

	var out strings.Builder
	if err := RequestSectionPR(&out, database.SectionPRAdd, "acme/widgets/7", "Agents"); err != nil || !strings.HasPrefix(out.String(), "Queued: no crs server") {
		t.Fatalf("with no server running = %q, %v", out.String(), err)
	}
	// One starting later finds it.
	servePolls(t, db)
	select {
	case ref := <-added:
		if ref.Number != 7 {
			t.Errorf("added %s", ref)
		}
	case <-time.After(5 * time.Second):
		t.Error("the queued request was never carried out")
	}
}

func TestTheCommandRefusesASectionOrPRItCantPlace(t *testing.T) {
	db := sectionPRQueueSetup(t, nil, nil)
	for _, c := range []struct{ pr, section, says string }{
		{"acme/widgets/7", "Agnets", `the sections are: "My PRs", "Agents"`},
		{"acme/widgets", "Agents", "expected owner/repo/number"},
		{"acme/widgets/0", "Agents", "invalid PR number"},
	} {
		if err := RequestSectionPR(&strings.Builder{}, database.SectionPRAdd, c.pr, c.section); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("adding %q to %q: %v, want it to say %q", c.pr, c.section, err, c.says)
		}
	}
	if req, err := db.ClaimSectionPRRequest(); req != nil || err != nil {
		t.Errorf("a refused command left a request: %+v, %v", req, err)
	}
}

// Another server may be the one that adds the PR; this one's client shows the
// same list.
func TestAServerNoticesWhatAnotherFinished(t *testing.T) {
	db := sectionPRQueueSetup(t, nil, nil)
	id, err := db.RequestSectionPR(database.SectionPRAdd, database.SectionPR{Section: "Agents", Owner: "acme", Repo: "widgets", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimSectionPRRequest(); err != nil {
		t.Fatal(err)
	}
	seen, err := pollSectionPRs(db, "")
	if err != nil || seen != "" {
		t.Fatalf("poll before it finished = %q, %v", seen, err)
	}

	w := newReviewListWatch()
	w.known = &reviewListState{}
	w.listening = func() bool { return true }
	w.render = func() (string, []ReviewItem, error) { return "", nil, nil }
	old := reviewList
	reviewList = w
	t.Cleanup(func() {
		w.mu.Lock()
		if w.timer != nil {
			w.timer.Stop()
		}
		w.mu.Unlock()
		reviewList = old
	})
	checking := func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.timer != nil
	}

	if err := db.FinishSectionPRRequest(id, false, "done"); err != nil {
		t.Fatal(err)
	}
	if seen, err = pollSectionPRs(db, seen); err != nil || seen == "" || !checking() {
		t.Errorf("poll after it finished = %q, %v; checking the list: %v", seen, err, checking())
	}
}
