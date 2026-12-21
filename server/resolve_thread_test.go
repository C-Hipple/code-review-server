package server

import (
	"context"
	"crs/config"
	"crs/database"
	"crs/forge"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
)

const resolveTestForgeKind = "resolve-test-forge"

type resolveTestCall struct {
	owner    string
	repo     string
	number   int
	threadID string
	resolved bool
}

type resolveTestForge struct {
	forge.Forge
	id           string
	calls        *[]resolveTestCall
	threads      *[]forge.ReviewThread
	resolveErr   error
	syncRequests *int
}

func (f resolveTestForge) ID() string              { return f.id }
func (f resolveTestForge) Kind() string            { return resolveTestForgeKind }
func (f resolveTestForge) Configured() bool        { return true }
func (f resolveTestForge) AuthenticatedLogin() string { return "reviewer" }
func (f resolveTestForge) MyTeamRefs() []string    { return nil }

func (f resolveTestForge) SetReviewThreadResolved(owner, repo string, number int, threadID string, resolved bool) error {
	cur := activeResolveTestForge
	*cur.calls = append(*cur.calls, resolveTestCall{
		owner: owner, repo: repo, number: number, threadID: threadID, resolved: resolved,
	})
	if cur.resolveErr != nil {
		return cur.resolveErr
	}
	for i := range *cur.threads {
		if (*cur.threads)[i].ID == threadID {
			(*cur.threads)[i].IsResolved = resolved
			if resolved {
				(*cur.threads)[i].ResolvedBy = "reviewer"
			} else {
				(*cur.threads)[i].ResolvedBy = ""
			}
		}
	}
	return nil
}

func (f resolveTestForge) GetPR(_ context.Context, owner, repo string, number int) (*github.PullRequest, error) {
	*activeResolveTestForge.syncRequests++
	now := github.Timestamp{Time: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	return &github.PullRequest{
		Number:    github.Ptr(number),
		Title:     github.Ptr("Test PR"),
		State:     github.Ptr("open"),
		Body:      github.Ptr("PR body"),
		HTMLURL:   github.Ptr("https://github.com/" + owner + "/" + repo + "/pull/42"),
		CreatedAt: &now,
		UpdatedAt: &now,
		User:      &github.User{Login: github.Ptr("author")},
		Head:      &github.PullRequestBranch{SHA: github.Ptr("headsha"), Ref: github.Ptr("feat")},
		Base:      &github.PullRequestBranch{SHA: github.Ptr("basesha"), Ref: github.Ptr("main")},
	}, nil
}

func (f resolveTestForge) Diff(_ context.Context, _, _ string, _ int) (string, error) {
	return "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,1 +1,2 @@\n package a\n+var x = 1\n", nil
}

func (f resolveTestForge) ReviewComments(_ context.Context, _, _ string, _ int) ([]*github.PullRequestComment, error) {
	now := github.Timestamp{Time: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	return []*github.PullRequestComment{
		{
			ID:        github.Ptr(int64(101)),
			Path:      github.Ptr("a.go"),
			Position:  github.Ptr(2),
			Body:      github.Ptr("Please rename x"),
			User:      &github.User{Login: github.Ptr("alice")},
			CreatedAt: &now,
		},
	}, nil
}

func (f resolveTestForge) IssueComments(_ context.Context, _, _ string, _ int) ([]*github.IssueComment, error) {
	return []*github.IssueComment{}, nil
}

func (f resolveTestForge) Reviews(_ context.Context, _, _ string, _ int) ([]*github.PullRequestReview, error) {
	return []*github.PullRequestReview{}, nil
}

func (f resolveTestForge) Commits(_ context.Context, _, _ string, _ int) ([]*github.RepositoryCommit, error) {
	return []*github.RepositoryCommit{}, nil
}

func (f resolveTestForge) RequestedReviewers(_ context.Context, _, _ string, _ int) (*github.Reviewers, error) {
	return &github.Reviewers{}, nil
}

func (f resolveTestForge) ReviewThreads(_, _ string, _ int) ([]forge.ReviewThread, error) {
	threads := *activeResolveTestForge.threads
	out := make([]forge.ReviewThread, len(threads))
	copy(out, threads)
	return out, nil
}

func (f resolveTestForge) Reactions(_, _ string, _ int) (*forge.PRReactions, error) {
	return &forge.PRReactions{}, nil
}

func (f resolveTestForge) CombinedStatus(_, _, _ string) (*github.CombinedStatus, error) {
	return &github.CombinedStatus{}, nil
}

func (f resolveTestForge) CheckRuns(_, _, _ string) (*github.ListCheckRunsResults, error) {
	return &github.ListCheckRunsResults{}, nil
}

func (f resolveTestForge) TeamMembers(_ []forge.TeamRef) map[string][]string {
	return map[string][]string{}
}

var activeResolveTestForge *resolveTestForge

func init() {
	forge.Register(resolveTestForgeKind, func(id string, _ config.ForgeSettings) (forge.Forge, error) {
		f := *activeResolveTestForge
		f.id = id
		return f, nil
	})
}

func setupResolveThreadTest(t *testing.T, resolveErr error) (*[]resolveTestCall, *int) {
	t.Helper()
	db, err := database.NewDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	calls := &[]resolveTestCall{}
	syncRequests := new(int)
	threads := &[]forge.ReviewThread{
		{
			ID:         "PRRT_101",
			IsResolved: false,
			Path:       "a.go",
			CommentIDs: []int64{101},
		},
	}
	activeResolveTestForge = &resolveTestForge{
		calls:        calls,
		threads:      threads,
		resolveErr:   resolveErr,
		syncRequests: syncRequests,
	}

	old := config.C()
	cfg := old
	cfg.DB = db
	cfg.Forges = map[string]config.ForgeSettings{"resolve-lab": {Kind: resolveTestForgeKind}}
	config.SetC(cfg)
	forge.Remember("o", "r", "resolve-lab")
	t.Cleanup(func() {
		forge.Remember("o", "r", config.ForgeGitHub)
		config.SetC(old)
	})
	return calls, syncRequests
}

func TestResolveThreadResolvesAndSyncsPR(t *testing.T) {
	calls, syncRequests := setupResolveThreadTest(t, nil)
	h := &RPCHandler{}

	var reply ResolveThreadReply
	err := h.ResolveThread(&ResolveThreadArgs{
		Owner:       "o",
		Repo:        "r",
		Number:      42,
		ThreadID:    "PRRT_101",
		OmitContent: true,
	}, &reply)
	if err != nil {
		t.Fatalf("ResolveThread: %v", err)
	}

	if len(*calls) != 1 || (*calls)[0] != (resolveTestCall{
		owner: "o", repo: "r", number: 42, threadID: "PRRT_101", resolved: true,
	}) {
		t.Fatalf("unexpected forge calls: %+v", *calls)
	}
	if *syncRequests != 1 {
		t.Fatalf("expected 1 PR sync after resolve, got %d", *syncRequests)
	}
	if len(reply.Comments) != 1 {
		t.Fatalf("got %d comments, want 1", len(reply.Comments))
	}
	if !reply.Comments[0].Resolved || reply.Comments[0].ResolvedBy != "reviewer" {
		t.Errorf("comment resolution = (%v, %q), want (true, reviewer)", reply.Comments[0].Resolved, reply.Comments[0].ResolvedBy)
	}

	// Now unresolve the same thread and confirm the synced reply reflects it.
	var unresolveReply ResolveThreadReply
	err = h.ResolveThread(&ResolveThreadArgs{
		Owner:       "o",
		Repo:        "r",
		Number:      42,
		ThreadID:    "PRRT_101",
		Unresolve:   true,
		OmitContent: true,
	}, &unresolveReply)
	if err != nil {
		t.Fatalf("ResolveThread(unresolve): %v", err)
	}
	if len(*calls) != 2 || (*calls)[1].resolved {
		t.Fatalf("expected second call with resolved=false, got %+v", *calls)
	}
	if *syncRequests != 2 {
		t.Fatalf("expected 2 PR syncs, got %d", *syncRequests)
	}
	if unresolveReply.Comments[0].Resolved || unresolveReply.Comments[0].ResolvedBy != "" {
		t.Errorf("after unresolve, comment resolution = (%v, %q), want (false, \"\")",
			unresolveReply.Comments[0].Resolved, unresolveReply.Comments[0].ResolvedBy)
	}
}

func TestResolveThreadRejectsEmptyThreadID(t *testing.T) {
	calls, syncRequests := setupResolveThreadTest(t, nil)
	var reply ResolveThreadReply
	if err := (&RPCHandler{}).ResolveThread(&ResolveThreadArgs{
		Owner: "o", Repo: "r", Number: 42,
	}, &reply); err == nil {
		t.Fatal("expected error for empty ThreadID, got nil")
	}
	if len(*calls) != 0 || *syncRequests != 0 {
		t.Errorf("expected no forge calls or syncs, got calls=%d syncs=%d", len(*calls), *syncRequests)
	}
}

func TestResolveThreadReturnsForgeErrorWithoutSyncing(t *testing.T) {
	_, syncRequests := setupResolveThreadTest(t, errors.New("forbidden"))
	var reply ResolveThreadReply
	if err := (&RPCHandler{}).ResolveThread(&ResolveThreadArgs{
		Owner: "o", Repo: "r", Number: 42, ThreadID: "PRRT_101",
	}, &reply); err == nil {
		t.Fatal("expected error from forge, got nil")
	}
	if *syncRequests != 0 {
		t.Errorf("expected no PR sync when forge fails, got %d", *syncRequests)
	}
}
