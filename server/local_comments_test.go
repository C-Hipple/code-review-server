package server

import (
	"crs/config"
	"crs/database"
	"crs/forge"
	"strings"
	"testing"

	"github.com/google/go-github/v74/github"
)

var localTestPR = forge.PRRef{Owner: aiOwner, Repo: aiRepo, Number: aiNumber}

func addLocalComment(t *testing.T, db *database.DB, path string, position int64, body string, replyTo int64) int64 {
	t.Helper()
	var to *int64
	if replyTo != 0 {
		to = &replyTo
	}
	c, err := db.InsertLocalComment(aiOwner, aiRepo, aiNumber, path, position, &body, to)
	if err != nil {
		t.Fatal(err)
	}
	return c.ID
}

// onlyThread is the one thread of the test PR's local review.
func onlyThread(t *testing.T) LocalThread {
	t.Helper()
	reviews, err := LocalReviews(&localTestPR)
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 1 || len(reviews[0].Threads) != 1 {
		t.Fatalf("reviews = %+v, want one thread on one PR", reviews)
	}
	return reviews[0].Threads[0]
}

func localReviewText(t *testing.T, reviews []LocalReview) string {
	t.Helper()
	var b strings.Builder
	if err := WriteLocalReviews(&b, reviews); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestLocalReviewsPrintEveryLocalCommentInItsThread(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	question := addLocalComment(t, db, "src/main.ts", 2, "Why drop the log?\n\n## Really", 0)
	addLocalComment(t, db, "src/greet.ts", 1, "Agreed, default it to '!'.", 5002)
	addLocalComment(t, db, "src/main.ts", 2, "Never mind, it moved.", question)
	addLocalComment(t, db, "src/main.ts", 1, "  \n", 0) // says nothing
	summary := "Close.\nTwo things."
	if err := db.InsertFeedback(aiOwner, aiRepo, aiNumber, &summary); err != nil {
		t.Fatal(err)
	}
	other := "On another PR"
	if _, err := db.InsertLocalComment(aiOwner, aiRepo, aiNumber+1, "a.go", 1, &other, nil); err != nil {
		t.Fatal(err)
	}

	reviews, err := LocalReviews(&localTestPR)
	if err != nil {
		t.Fatal(err)
	}
	want := `# acme/widgets#42: Add greeting helper
The dashboard has alice/greeting at sha-1.

## Review summary

  Close.
  Two things.

## src/greet.ts:3

    > 3   export interface Greeting {
      4       name: string;
      5 +     punctuation: string;
      6   }

@bob, on GitHub:
  Should punctuation have a default?

@alice, on GitHub:
  Callers always pass one.

Local reply 2:
  Agreed, default it to '!'.

## src/main.ts:2 (removed line)

      1   import { formatGreeting } from './greet';
    > 2 - console.log('hello');
      2 + const message = formatGreeting({ name: 'world', punctuation: '!' });
      3 + console.log(message);

Local comment 1:
  Why drop the log?

  ## Really

Local reply 3:
  Never mind, it moved.
`
	if got := localReviewText(t, reviews); got != want {
		t.Errorf("text =\n%s\nwant\n%s", got, want)
	}

	all, err := LocalReviews(nil)
	if err != nil || len(all) != 2 || all[1].Number != aiNumber+1 {
		t.Errorf("every PR's = %+v, %v; want both PRs, in order", all, err)
	}
}

// The agent the comments are for pushes between them, and a comment's position
// counts rows of the diff it was written on.
func TestALocalCommentKeepsItsLineWhenTheHeadMoves(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, nil, "[]")
	addLocalComment(t, db, "src/greet.ts", 3, "Should this be optional?", 0)
	moved := strings.Replace(aiTestDiff, "@@ -3,7 +3,8 @@\n", "@@ -3,7 +3,9 @@\n+// A greeting.\n", 1)
	if err := db.UpsertPullRequest(aiNumber, aiRepo, "sha-2", "base-1", moved); err != nil {
		t.Fatal(err)
	}

	got := onlyThread(t)
	if got.Line != 5 || got.Side != "RIGHT" || got.Commit != "sha-1" || !got.Outdated || !strings.Contains(got.Excerpt, "> 5 +     punctuation: string;") {
		t.Errorf("thread = %+v, want line 5 of sha-1, outdated", got)
	}

	addLocalComment(t, db, "src/main.ts", 3, "On the new head", 0)
	reviews, err := LocalReviews(&localTestPR)
	if err != nil || len(reviews[0].Threads) != 2 {
		t.Fatalf("reviews = %+v, %v", reviews, err)
	}
	if got := reviews[0].Threads[1]; got.Commit != "sha-2" || got.Outdated {
		t.Errorf("thread = %+v, want it on sha-2, current", got)
	}
}

// The reviewer's page may still show the diff from before a push the server has
// already fetched: the head it sends back is the one the position is of.
func TestAddCommentIsPlacedOnTheDiffTheClientShows(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	if err := db.UpsertRequestedReviewers(aiNumber, aiRepo, `{"users": [], "teams": []}`); err != nil {
		t.Fatal(err)
	}
	h := &RPCHandler{}
	var opened GetPRReply
	if err := h.GetPR(&GetPRstructArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber}, &opened); err != nil || opened.HeadSHA != "sha-1" {
		t.Fatalf("GetPR head_sha = %q, %v; want sha-1", opened.HeadSHA, err)
	}
	moved := strings.Replace(aiTestDiff, "@@ -3,7 +3,8 @@\n", "@@ -3,7 +3,9 @@\n+// A greeting.\n", 1)
	if err := db.UpsertPullRequest(aiNumber, aiRepo, "sha-2", "base-1", moved); err != nil {
		t.Fatal(err)
	}

	args := AddCommentArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber, Filename: "src/greet.ts", Position: 3, Body: "Optional?", HeadSHA: opened.HeadSHA}
	var reply AddCommentReply
	if err := h.AddComment(&args, &reply); err != nil || reply.HeadSHA != "sha-2" {
		t.Fatalf("AddComment head_sha = %q, %v; want sha-2", reply.HeadSHA, err)
	}
	if got := onlyThread(t); got.Commit != "sha-1" || !got.Outdated || !strings.Contains(got.Excerpt, "> 5 +     punctuation: string;") {
		t.Errorf("thread = %+v, want sha-1's third row, outdated", got)
	}

	// A client that doesn't say is taken to show what the server has.
	if err := db.DeleteLocalComment(reply.ID); err != nil {
		t.Fatal(err)
	}
	args.HeadSHA = ""
	if err := h.AddComment(&args, &reply); err != nil {
		t.Fatal(err)
	}
	if got := onlyThread(t); got.Commit != "sha-2" || got.Outdated || !strings.Contains(got.Excerpt, "> 5       name: string;") {
		t.Errorf("thread = %+v, want sha-2's third row, current", got)
	}
}

// A row the cached diff can't place says so rather than naming a wrong line.
func TestALocalCommentWhoseDiffIsGoneNamesNoLine(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, nil, "[]")
	addLocalComment(t, db, "src/greet.ts", 40, "Lost", 0)
	got := onlyThread(t)
	if got.Line != 0 || got.Excerpt != "" || !strings.Contains(got.where(), "row 40") {
		t.Errorf("thread = %+v (%s)", got, got.where())
	}
}

func TestLocalRepliesWithNoRowOfTheirOwn(t *testing.T) {
	db := aiTestSetup(t, nil)
	outdated := reviewComment(7001, "bob", "src/old.ts", 0, "Rename this?", aiAt(0), 0)
	outdated.Line, outdated.Position = nil, nil
	outdated.OriginalLine = github.Int(12)
	outdated.OriginalCommitID = github.String("sha-0")
	outdated.DiffHunk = github.String("@@ -9,3 +9,4 @@\n a\n b\n c\n+d")
	seedAIPR(t, db, []*github.PullRequestComment{outdated}, "[]")

	id := addLocalComment(t, db, "", 0, "Yes please.", 7001)
	got := onlyThread(t)
	if got.Path != "src/old.ts" || got.Line != 12 || !got.Outdated || got.Commit != "sha-0" || got.Excerpt != " a\n b\n c\n+d" {
		t.Errorf("a reply to an outdated comment = %+v, want it where that comment was", got)
	}
	if err := db.DeleteLocalComment(id); err != nil {
		t.Fatal(err)
	}

	addLocalComment(t, db, "src/greet.ts", 3, "Same here", 8001)
	reviews, err := LocalReviews(&localTestPR)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "a reply to a comment we don't have", localReviewText(t, reviews),
		"## src/greet.ts:5\n", "to comment 8001 (not in the dashboard's copy of the PR):\n  Same here")
}

func TestASubmittedReviewSummaryIsNotLocal(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, nil, "[]") // bob reviewed with "A question."
	config.SetC(config.Config{DB: db, GithubUsername: "Bob"})
	for _, tt := range []struct {
		me, summary string
		want        int
	}{
		{"Bob", "A question.\n", 0},
		{"", "A question.", 0},
		{"carol", "A question.", 1}, // bob's words, not carol's review
		{"Bob", "Another question.", 1},
	} {
		config.SetC(config.Config{DB: db, GithubUsername: tt.me})
		if err := db.InsertFeedback(aiOwner, aiRepo, aiNumber, &tt.summary); err != nil {
			t.Fatal(err)
		}
		reviews, err := LocalReviews(&localTestPR)
		if err != nil || len(reviews) != tt.want {
			t.Errorf("%q saved by %q: reviews = %+v, %v; want %d", tt.summary, tt.me, reviews, err, tt.want)
		}
	}
}

func TestLocalReviewsTellNothingWrittenFromAnUnknownPR(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, nil, "[]")
	shouted := forge.PRRef{Owner: strings.ToUpper(aiOwner), Repo: strings.ToUpper(aiRepo), Number: aiNumber}
	if reviews, err := LocalReviews(&shouted); err != nil || reviews == nil || len(reviews) != 0 {
		t.Errorf("a PR with nothing written = %+v, %v; want an empty list", reviews, err)
	}
	addLocalComment(t, db, "src/greet.ts", 3, "Found in any case", 0)
	if reviews, err := LocalReviews(&shouted); err != nil || len(reviews) != 1 || reviews[0].Owner != aiOwner {
		t.Errorf("a PR named in another case = %+v, %v", reviews, err)
	}
	if _, err := LocalReviews(&forge.PRRef{Owner: aiOwner, Repo: aiRepo, Number: 999}); err == nil || !strings.Contains(err.Error(), "never loaded acme/widgets#999") {
		t.Errorf("an unknown PR: err = %v", err)
	}
}

func TestRemovePRCommentsDeletesOnlyThatPRsLocalComments(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	first := addLocalComment(t, db, "src/main.ts", 2, "Why?", 0)
	addLocalComment(t, db, "src/main.ts", 2, "Never mind.", first)
	addLocalComment(t, db, "src/greet.ts", 1, "Agreed.", 5002)
	other := "On another PR"
	if _, err := db.InsertLocalComment(aiOwner, aiRepo, aiNumber+1, "a.go", 1, &other, nil); err != nil {
		t.Fatal(err)
	}

	var reply RemovePRCommentsReply
	if err := (&RPCHandler{}).RemovePRComments(&RemovePRCommentsArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber}, &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Comments) == 0 {
		t.Error("the reply lost the PR's GitHub comments")
	}
	for _, c := range reply.Comments {
		if c.Author == "local" {
			t.Errorf("the reply still has local comment %+v", c)
		}
	}
	left, err := db.GetAllLocalComments()
	if err != nil || len(left) != 1 || left[0].Number != aiNumber+1 {
		t.Errorf("left = %+v, %v; want only the other PR's comment", left, err)
	}
}
