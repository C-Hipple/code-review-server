package git_tools

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// gitOrFail runs git in dir and fails the test on error.
func gitOrFail(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := runGit(dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return out
}

// setupOriginAndClone builds a bare origin with a main branch and a
// feature/thing branch, then clones only main locally — mirroring a repo
// where the PR branch was never fetched or checked out.
func setupOriginAndClone(t *testing.T) (originDir, localDir string) {
	t.Helper()
	if _, err := runGit(t.TempDir(), "version"); err != nil {
		t.Skip("git not available")
	}
	base := t.TempDir()

	originDir = filepath.Join(base, "origin.git")
	gitOrFail(t, base, "init", "--bare", "-b", "main", originDir)

	seed := filepath.Join(base, "seed")
	gitOrFail(t, base, "clone", originDir, seed)
	gitOrFail(t, seed, "config", "user.email", "test@test")
	gitOrFail(t, seed, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(seed, "f.txt"), []byte("a\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitOrFail(t, seed, "add", ".")
	gitOrFail(t, seed, "commit", "-m", "init")
	gitOrFail(t, seed, "push", "origin", "HEAD:main")
	gitOrFail(t, seed, "checkout", "-b", "feature/thing")
	if err := os.WriteFile(filepath.Join(seed, "f.txt"), []byte("a\nb\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitOrFail(t, seed, "commit", "-am", "feat")
	gitOrFail(t, seed, "push", "origin", "feature/thing")

	localDir = filepath.Join(base, "local")
	gitOrFail(t, base, "clone", "--branch", "main", "--single-branch", originDir, localDir)
	gitOrFail(t, localDir, "config", "user.email", "test@test")
	gitOrFail(t, localDir, "config", "user.name", "test")
	return originDir, localDir
}

func headOf(t *testing.T, dir, ref string) string {
	t.Helper()
	return gitOrFail(t, dir, "rev-parse", ref)
}

func TestCreateWorktreeFetchesUnknownBranch(t *testing.T) {
	_, local := setupOriginAndClone(t)

	// The single-branch clone has no knowledge of feature/thing at all.
	wt := filepath.Join(filepath.Dir(local), "wt_feature")
	if err := CreateWorktree(local, "feature/thing", wt, 1, gitHubPRHeadRef(1)); err != nil {
		t.Fatalf("CreateWorktree failed for unfetched branch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt, "f.txt")); err != nil {
		t.Fatalf("worktree missing checked out file: %v", err)
	}
	if headOf(t, wt, "HEAD") != headOf(t, local, "origin/feature/thing") {
		t.Fatal("worktree is not at the PR head")
	}
}

func TestCreateWorktreeBranchCheckedOutInMainRepo(t *testing.T) {
	_, local := setupOriginAndClone(t)

	// Check the PR branch out in the main repo; a plain worktree add of the
	// same branch fails, so we expect the detached fallback to kick in.
	gitOrFail(t, local, "fetch", "origin", "+refs/heads/feature/thing:refs/remotes/origin/feature/thing")
	gitOrFail(t, local, "checkout", "-b", "feature/thing", "origin/feature/thing")

	wt := filepath.Join(filepath.Dir(local), "wt_checked_out")
	if err := CreateWorktree(local, "feature/thing", wt, 1, gitHubPRHeadRef(1)); err != nil {
		t.Fatalf("CreateWorktree failed when branch is checked out elsewhere: %v", err)
	}
	if headOf(t, wt, "HEAD") != headOf(t, local, "origin/feature/thing") {
		t.Fatal("detached worktree is not at the PR head")
	}
}

func TestUpdateWorktreeFollowsNewCommits(t *testing.T) {
	origin, local := setupOriginAndClone(t)

	wt := filepath.Join(filepath.Dir(local), "wt_update")
	if err := CreateWorktree(local, "feature/thing", wt, 1, gitHubPRHeadRef(1)); err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}

	// Push a new commit to the PR branch from another clone.
	pusher := filepath.Join(filepath.Dir(local), "pusher")
	gitOrFail(t, filepath.Dir(local), "clone", "--branch", "feature/thing", origin, pusher)
	gitOrFail(t, pusher, "config", "user.email", "test@test")
	gitOrFail(t, pusher, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(pusher, "f.txt"), []byte("a\nb\nc\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitOrFail(t, pusher, "commit", "-am", "more")
	gitOrFail(t, pusher, "push", "origin", "feature/thing")

	if err := UpdateWorktree(local, "feature/thing", wt, 1, gitHubPRHeadRef(1)); err != nil {
		t.Fatalf("UpdateWorktree failed: %v", err)
	}
	if headOf(t, wt, "HEAD") != headOf(t, pusher, "HEAD") {
		t.Fatal("worktree was not updated to the new PR head")
	}
}

func TestUpdateWorktreeLeavesDirtyWorktreeAlone(t *testing.T) {
	_, local := setupOriginAndClone(t)

	wt := filepath.Join(filepath.Dir(local), "wt_dirty")
	if err := CreateWorktree(local, "feature/thing", wt, 1, gitHubPRHeadRef(1)); err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	before := headOf(t, wt, "HEAD")
	if err := os.WriteFile(filepath.Join(wt, "f.txt"), []byte("local edit\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := UpdateWorktree(local, "feature/thing", wt, 1, gitHubPRHeadRef(1)); err != nil {
		t.Fatalf("UpdateWorktree failed: %v", err)
	}
	if headOf(t, wt, "HEAD") != before {
		t.Fatal("dirty worktree should not have been moved")
	}
	content, err := os.ReadFile(filepath.Join(wt, "f.txt"))
	if err != nil || string(content) != "local edit\n" {
		t.Fatalf("local edit was clobbered: %q err=%v", content, err)
	}
}

// Untracked files (build output, an editor's scratch file) aren't local
// changes a pull could lose: git never touches them on a fast-forward or
// reset. They mustn't pin the worktree to an old head, or the language
// servers keep reading code the PR has moved past.
func TestUpdateWorktreeIgnoresUntrackedFiles(t *testing.T) {
	origin, local := setupOriginAndClone(t)

	wt := filepath.Join(filepath.Dir(local), "wt_untracked")
	if err := CreateWorktree(local, "feature/thing", wt, 1, gitHubPRHeadRef(1)); err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, "scratch.txt"), []byte("mine\n"), 0644); err != nil {
		t.Fatal(err)
	}

	pusher := filepath.Join(filepath.Dir(local), "pusher")
	gitOrFail(t, filepath.Dir(local), "clone", "--branch", "feature/thing", origin, pusher)
	gitOrFail(t, pusher, "config", "user.email", "test@test")
	gitOrFail(t, pusher, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(pusher, "f.txt"), []byte("a\nb\nc\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitOrFail(t, pusher, "commit", "-am", "more")
	gitOrFail(t, pusher, "push", "origin", "feature/thing")

	if err := UpdateWorktree(local, "feature/thing", wt, 1, gitHubPRHeadRef(1)); err != nil {
		t.Fatalf("UpdateWorktree failed: %v", err)
	}
	if headOf(t, wt, "HEAD") != headOf(t, pusher, "HEAD") {
		t.Fatal("an untracked file kept the worktree from moving to the new PR head")
	}
	if content, err := os.ReadFile(filepath.Join(wt, "scratch.txt")); err != nil || string(content) != "mine\n" {
		t.Fatalf("untracked file was disturbed: %q err=%v", content, err)
	}
}

// deleteBranchKeepingPullRef does what GitHub does when a merged PR's branch
// is deleted: the branch goes, refs/pull/<number>/head stays.
func deleteBranchKeepingPullRef(t *testing.T, origin string, number int) string {
	t.Helper()
	head := headOf(t, origin, "refs/heads/feature/thing")
	gitOrFail(t, origin, "update-ref", fmt.Sprintf("refs/pull/%d/head", number), head)
	gitOrFail(t, origin, "update-ref", "-d", "refs/heads/feature/thing")
	return head
}

func TestCreateWorktreeFallsBackToPullRefForDeletedBranch(t *testing.T) {
	origin, local := setupOriginAndClone(t)
	head := deleteBranchKeepingPullRef(t, origin, 7)

	wt := filepath.Join(filepath.Dir(local), "wt_deleted")
	if err := CreateWorktree(local, "feature/thing", wt, 7, gitHubPRHeadRef(7)); err != nil {
		t.Fatalf("CreateWorktree failed for a PR whose branch was deleted: %v", err)
	}
	if headOf(t, wt, "HEAD") != head {
		t.Fatal("worktree is not at the PR head")
	}
}

func TestUpdateWorktreeOnBranchFollowsPullRefForDeletedBranch(t *testing.T) {
	origin, local := setupOriginAndClone(t)

	// Created while the branch existed, so it's on a local branch.
	wt := filepath.Join(filepath.Dir(local), "wt_on_branch")
	if err := CreateWorktree(local, "feature/thing", wt, 7, gitHubPRHeadRef(7)); err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}

	pusher := filepath.Join(filepath.Dir(local), "pusher")
	gitOrFail(t, filepath.Dir(local), "clone", "--branch", "feature/thing", origin, pusher)
	gitOrFail(t, pusher, "config", "user.email", "test@test")
	gitOrFail(t, pusher, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(pusher, "f.txt"), []byte("a\nb\nc\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitOrFail(t, pusher, "commit", "-am", "more")
	gitOrFail(t, pusher, "push", "origin", "feature/thing")
	head := deleteBranchKeepingPullRef(t, origin, 7)

	if err := UpdateWorktree(local, "feature/thing", wt, 7, gitHubPRHeadRef(7)); err != nil {
		t.Fatalf("UpdateWorktree failed: %v", err)
	}
	if headOf(t, wt, "HEAD") != head {
		t.Fatal("worktree did not move to the PR head from the pull ref")
	}
}

func TestCreateWorktreeErrorsWhenPRHeadIsUnreachable(t *testing.T) {
	origin, local := setupOriginAndClone(t)
	gitOrFail(t, origin, "update-ref", "-d", "refs/heads/feature/thing")

	wt := filepath.Join(filepath.Dir(local), "wt_missing")
	if err := CreateWorktree(local, "feature/thing", wt, 7, gitHubPRHeadRef(7)); err == nil {
		t.Fatal("CreateWorktree succeeded with no branch and no pull ref")
	}
	if _, err := os.Stat(wt); err == nil {
		t.Fatal("a failed CreateWorktree left a directory behind")
	}
}

// forcePushFeature rewrites feature/thing on origin from a fresh clone: the
// PR's commit is amended, as a rebase or Renovate's rebasing would.
func forcePushFeature(t *testing.T, origin, base string) string {
	t.Helper()
	pusher := filepath.Join(base, "force_pusher")
	gitOrFail(t, base, "clone", "--branch", "feature/thing", origin, pusher)
	gitOrFail(t, pusher, "config", "user.email", "test@test")
	gitOrFail(t, pusher, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(pusher, "f.txt"), []byte("a\nB\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitOrFail(t, pusher, "commit", "-a", "--amend", "-m", "feat, rewritten")
	gitOrFail(t, pusher, "push", "--force", "origin", "feature/thing")
	return headOf(t, pusher, "HEAD")
}

// createBranchWorktree checks the PR out on a local branch, as CreateWorktree
// does in a full clone; the single-branch test clone's refspec would leave it
// detached.
func createBranchWorktree(t *testing.T, local, wt string) {
	t.Helper()
	gitOrFail(t, local, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	if err := CreateWorktree(local, "feature/thing", wt, 1, gitHubPRHeadRef(1)); err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	if branch := gitOrFail(t, wt, "symbolic-ref", "--short", "HEAD"); branch != "feature/thing" {
		t.Fatalf("worktree is on %q, not the PR branch", branch)
	}
}

// The PR's old commits, left on the worktree's branch by a force-push, were
// the author's, not local work: the worktree moves to the new head.
func TestUpdateWorktreeFollowsForcePush(t *testing.T) {
	origin, local := setupOriginAndClone(t)

	wt := filepath.Join(filepath.Dir(local), "wt_force")
	createBranchWorktree(t, local, wt)
	head := forcePushFeature(t, origin, filepath.Dir(local))

	if err := UpdateWorktree(local, "feature/thing", wt, 1, gitHubPRHeadRef(1)); err != nil {
		t.Fatalf("UpdateWorktree failed: %v", err)
	}
	if headOf(t, wt, "HEAD") != head {
		t.Fatal("worktree was not moved to the force-pushed PR head")
	}
}

// A commit made in the worktree itself was never on origin: a force-push
// mustn't throw it away.
func TestUpdateWorktreeKeepsLocalCommitsOverForcePush(t *testing.T) {
	origin, local := setupOriginAndClone(t)

	wt := filepath.Join(filepath.Dir(local), "wt_local_commit")
	createBranchWorktree(t, local, wt)
	if err := os.WriteFile(filepath.Join(wt, "mine.txt"), []byte("mine\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitOrFail(t, wt, "add", "mine.txt")
	gitOrFail(t, wt, "commit", "-m", "local work")
	mine := headOf(t, wt, "HEAD")
	forcePushFeature(t, origin, filepath.Dir(local))

	if err := UpdateWorktree(local, "feature/thing", wt, 1, gitHubPRHeadRef(1)); err != nil {
		t.Fatalf("UpdateWorktree failed: %v", err)
	}
	if headOf(t, wt, "HEAD") != mine {
		t.Fatal("a local commit was thrown away by the force-push reset")
	}
}
