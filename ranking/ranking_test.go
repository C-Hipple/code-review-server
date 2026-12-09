package ranking

import (
	"context"
	"errors"
	"strings"
	"testing"

	"crs/decisions"
)

func candidates() []Candidate {
	return []Candidate{
		{Key: "o/a#1", Owner: "o", Repo: "a", Number: 1, Title: "Fix login", Author: "alice", Labels: []string{"bug"},
			Additions: 10, Deletions: 2, ChangedFiles: 1, CIStatus: "success", Description: "Fixes the login redirect."},
		{Key: "o/a#2", Owner: "o", Repo: "a", Number: 2, Title: "Refactor  storage\nlayer", Author: "bob", Draft: true,
			MergeConflicts: true, ApprovedBy: []string{"carol"}, ReviewersRequested: []string{"me", "o/team"}},
		{Key: "o/b#3", Owner: "o", Repo: "b", Number: 3, Title: "Release 2.0", Author: "dave", ReviewEase: "easy",
			CommentCount: 4, Description: strings.Repeat("x", maxDescriptionChars+50)},
	}
}

func TestRequestAsksOneScoreQuestionPerPR(t *testing.T) {
	req := Request("Release work first.\nThen small PRs.", "2026-12-09", candidates())
	if err := req.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(req.Questions) != 3 {
		t.Fatalf("questions = %d, want 3", len(req.Questions))
	}
	for i, c := range candidates() {
		q, ok := req.Questions[questionKey(i)]
		if !ok {
			t.Fatalf("no question %s", questionKey(i))
		}
		if q.Type != decisions.Score || len(q.Levels) != len(Levels) {
			t.Errorf("question %d: type %s with %d levels", i, q.Type, len(q.Levels))
		}
		if !strings.Contains(q.Instructions, label(i)) || !strings.Contains(q.Instructions, oneLine(c.Title)) {
			t.Errorf("question %d doesn't name its PR: %s", i, q.Instructions)
		}
	}

	input := req.Input[0].Text
	for _, want := range []string{
		"Today is 2026-12-09.",
		"> Release work first.\n> Then small PRs.",
		"## PR 1: o/a#1 — Fix login",
		"## PR 2: o/a#2 — Refactor storage layer", // whitespace folded
		"- State: draft",
		"- Merge conflicts: yes",
		"- Review still requested from: me, o/team",
		"- Size: +10 −2 across 1 files",
		"- Review difficulty: easy",
		"- Comments: 4",
		"> Fixes the login redirect.",
		"…(cut)",
	} {
		if !strings.Contains(input, want) {
			t.Errorf("input lacks %q:\n%s", want, input)
		}
	}
	if strings.Contains(input, "o/a#1\n") || strings.Contains(input, "Key") {
		t.Errorf("input shows the caller's keys:\n%s", input)
	}
}

func TestRequestCapsTheCandidates(t *testing.T) {
	many := make([]Candidate, MaxCandidates+5)
	for i := range many {
		many[i] = Candidate{Key: "k", Owner: "o", Repo: "r", Number: i + 1, Title: "t"}
	}
	if got := len(Request("p", "", many).Questions); got != MaxCandidates {
		t.Errorf("questions = %d, want %d", got, MaxCandidates)
	}
}

func TestDigestFollowsWhatIsAsked(t *testing.T) {
	base := Digest(Request("p", "2026-12-09", candidates()))
	if base != Digest(Request("p", "2026-12-09", candidates())) {
		t.Error("the same request digests differently")
	}
	changed := candidates()
	changed[1].CIStatus = "failure"
	for name, req := range map[string]decisions.Request{
		"prompt":    Request("other", "2026-12-09", candidates()),
		"day":       Request("p", "2026-12-10", candidates()),
		"candidate": Request("p", "2026-12-09", changed),
		"order":     Request("p", "2026-12-09", []Candidate{candidates()[1], candidates()[0], candidates()[2]}),
	} {
		if Digest(req) == base {
			t.Errorf("a different %s digests the same", name)
		}
	}
}

type fakeDecider struct {
	resp *decisions.Response
	err  error
	got  decisions.Request
}

func (f *fakeDecider) Decide(_ context.Context, req decisions.Request) (*decisions.Response, error) {
	f.got = req
	return f.resp, f.err
}

func score(s, confidence float64) decisions.Answer {
	return decisions.Answer{Type: decisions.Score, Score: s, Confidence: confidence}
}

func TestRankOrdersByScoreThenConfidence(t *testing.T) {
	fake := &fakeDecider{resp: &decisions.Response{Answers: map[string]decisions.Answer{
		"pr_1": score(1.5, 0.6),
		"pr_2": score(3.2, 0.5),
		"pr_3": score(1.5, 0.9),
	}}}
	ranked, err := Rank(context.Background(), fake, "p", "", candidates())
	if err != nil {
		t.Fatalf("Rank: %v", err)
	}
	var keys []string
	for _, r := range ranked {
		keys = append(keys, r.Key)
	}
	if got, want := strings.Join(keys, " "), "o/a#2 o/b#3 o/a#1"; got != want {
		t.Errorf("order = %s, want %s", got, want)
	}
	if ranked[0].Score != 3.2 || ranked[0].Confidence != 0.5 {
		t.Errorf("first = %+v", ranked[0])
	}
	if len(fake.got.Questions) != 3 {
		t.Errorf("asked %d questions", len(fake.got.Questions))
	}
}

func TestRankKeepsTheGivenOrderOnTies(t *testing.T) {
	fake := &fakeDecider{resp: &decisions.Response{Answers: map[string]decisions.Answer{
		"pr_1": score(2, 0.5), "pr_2": score(2, 0.5), "pr_3": score(2, 0.5),
	}}}
	ranked, _ := Rank(context.Background(), fake, "p", "", candidates())
	if ranked[0].Key != "o/a#1" || ranked[1].Key != "o/a#2" || ranked[2].Key != "o/b#3" {
		t.Errorf("ties reordered: %+v", ranked)
	}
}

func TestRankLeavesUnansweredPRsOut(t *testing.T) {
	fake := &fakeDecider{resp: &decisions.Response{Answers: map[string]decisions.Answer{
		"pr_1": score(1, 0.5),
		"pr_2": {Type: decisions.Refusal},
		// pr_3 missing
	}}}
	ranked, err := Rank(context.Background(), fake, "p", "", candidates())
	if err != nil {
		t.Fatalf("Rank: %v", err)
	}
	if len(ranked) != 1 || ranked[0].Key != "o/a#1" {
		t.Errorf("ranked = %+v, want only o/a#1", ranked)
	}
}

func TestRankFailsWhenNothingIsAnswered(t *testing.T) {
	fake := &fakeDecider{resp: &decisions.Response{Answers: map[string]decisions.Answer{}}}
	if _, err := Rank(context.Background(), fake, "p", "", candidates()); !errors.Is(err, decisions.ErrNotAnswered) {
		t.Errorf("err = %v, want ErrNotAnswered", err)
	}

	boom := errors.New("boom")
	if _, err := Rank(context.Background(), &fakeDecider{err: boom}, "p", "", candidates()); !errors.Is(err, boom) {
		t.Errorf("err = %v, want the client's", err)
	}
}

func TestRankAsksNothingWithoutCandidates(t *testing.T) {
	fake := &fakeDecider{err: errors.New("should not be called")}
	ranked, err := Rank(context.Background(), fake, "p", "", nil)
	if err != nil || ranked != nil {
		t.Errorf("Rank(nil) = %v, %v", ranked, err)
	}
}
