package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-github/v74/github"
)

// pullRequest is a past pull request as its reviewer first saw it.
type pullRequest struct {
	Number int `json:"number"`
	// Name is what a planted problem's pull request has for a number.
	Name string `json:"name,omitempty"`
	// Title and Body, the description, are as they read when Head was the pull
	// request's last commit (asItRead).
	Title   string `json:"title"`
	Body    string `json:"body"`
	Author  string `json:"author"`
	URL     string `json:"url"`
	BaseRef string `json:"base_ref"`
	HeadRef string `json:"head_ref"`
	Created string `json:"created_at"`
	// Head is the commit to judge, and Base where it left the branch it was
	// to be merged into. Diff goes from one to the other.
	Head      string `json:"head"`
	Base      string `json:"base"`
	Diff      string `json:"diff"`
	Files     int    `json:"files"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

func (pr pullRequest) String() string { return cmp.Or(pr.Name, fmt.Sprintf("#%d", pr.Number)) }

// id names the pull request's files.
func (pr pullRequest) id() string { return cmp.Or(pr.Name, strconv.Itoa(pr.Number)) }

// repository is where the pull requests come from: GitHub for what they say,
// and git for their code.
type repository struct {
	owner, name string
	github      *github.Client
	// clone is the user's own clone, which is only read; url is where its
	// remote for the repository points; and dir is this program's copy, which
	// the pull requests' commits are fetched into.
	clone, url, dir string
}

func (r repository) String() string { return r.owner + "/" + r.name }

var remoteURL = regexp.MustCompile(`[:/]([^/:]+)/([^/:]+?)(?:\.git)?/?$`)

// openRepository finds the repository in the clone at dir: the one named, or
// the one its origin points to.
func openRepository(ctx context.Context, dir, named string) (repository, error) {
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return repository{}, fmt.Errorf("%s is not a clone (--clone names one): %w", dir, err)
	}
	remotes, err := git(ctx, top, "remote", "-v")
	if err != nil {
		return repository{}, err
	}
	for _, line := range strings.Split(remotes, "\n") {
		fields := strings.Fields(line) // "origin", URL, "(fetch)"
		if len(fields) < 2 {
			continue
		}
		m := remoteURL.FindStringSubmatch(fields[1])
		if m == nil || named == "" && fields[0] != "origin" || named != "" && !strings.EqualFold(named, m[1]+"/"+m[2]) {
			continue
		}
		return repository{owner: m[1], name: m[2], clone: top, url: fields[1]}, nil
	}
	if named == "" {
		return repository{}, fmt.Errorf("the clone at %s has no origin that names a repository: say which with --repo", top)
	}
	return repository{}, fmt.Errorf("no remote of the clone at %s is %s: name a clone of it with --clone", top, named)
}

// copyTo makes the copy that commits are fetched into, unless an earlier run
// has, so that the user's clone never changes.
func (r *repository) copyTo(ctx context.Context, dir string) error {
	r.dir = dir
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	making := dir + ".new"
	if err := os.RemoveAll(making); err != nil {
		return err
	}
	if _, err := git(ctx, "", "clone", "--quiet", "--bare", "--no-tags", r.clone, making); err != nil {
		return err
	}
	// A shallow clone may not reach back to where a pull request began.
	if shallow, err := git(ctx, making, "rev-parse", "--is-shallow-repository"); err != nil {
		return err
	} else if shallow == "true" {
		if _, err := git(ctx, making, "fetch", "--quiet", "--no-tags", "--unshallow", r.url); err != nil {
			return err
		}
	}
	return os.Rename(making, dir)
}

// recent are the numbers of the latest pull requests, newest first, leaving out
// drafts and those closed without being merged.
func (r repository) recent(ctx context.Context, count int) ([]int, error) {
	var numbers []int
	opts := &github.PullRequestListOptions{State: "all", Sort: "created", Direction: "desc", ListOptions: github.ListOptions{PerPage: 100}}
	for {
		prs, resp, err := r.github.PullRequests.List(ctx, r.owner, r.name, opts)
		if err != nil {
			return nil, err
		}
		for _, pr := range prs {
			if pr.GetDraft() || pr.GetState() == "closed" && pr.MergedAt == nil {
				continue
			}
			if numbers = append(numbers, pr.GetNumber()); len(numbers) == count {
				return numbers, nil
			}
		}
		if opts.Page = resp.NextPage; opts.Page == 0 {
			return numbers, nil
		}
	}
}

// pullRequest reads a pull request and its diff at head, or, when head is
// empty, at the commit its first review looked at.
func (r repository) pullRequest(ctx context.Context, number int, head string) (pullRequest, error) {
	found, _, err := r.github.PullRequests.Get(ctx, r.owner, r.name, number)
	if err != nil {
		return pullRequest{}, err
	}
	pr := pullRequest{
		Number: number, Title: found.GetTitle(), Body: found.GetBody(), Author: found.GetUser().GetLogin(),
		URL: found.GetHTMLURL(), BaseRef: found.GetBase().GetRef(), HeadRef: found.GetHead().GetRef(),
		Created: found.GetCreatedAt().UTC().Format(time.RFC3339), Head: head,
	}
	if pr.Head == "" {
		if pr.Head, err = r.firstReviewed(ctx, found); err != nil {
			return pullRequest{}, err
		}
	}

	// A merged pull request left the branch as it was just before the merge.
	base := found.GetMergeCommitSHA()
	if found.MergedAt == nil {
		base = "refs/heads/" + pr.BaseRef
	}
	if _, err := git(ctx, r.dir, "fetch", "--quiet", "--no-tags", r.url, pr.Head, "+"+base+":refs/validate/base"); err != nil {
		return pullRequest{}, err
	}
	base = "refs/validate/base"
	if found.MergedAt != nil {
		base += "^1"
	}
	if pr.Base, err = git(ctx, r.dir, "merge-base", base, pr.Head); err != nil {
		return pullRequest{}, fmt.Errorf("finding where it began: %w", err)
	}
	if err := r.asItRead(ctx, &pr); err != nil {
		return pullRequest{}, fmt.Errorf("finding what it said of itself then: %w", err)
	}
	return pr, r.diff(ctx, &pr)
}

// earlierText asks for what a pull request's description and title have been.
// Each edit has the description as it left it, in a field called diff, and the
// first one is how it began; one that was never edited has none.
const earlierText = `query($owner: String!, $name: String!, $number: Int!) {
	repository(owner: $owner, name: $name) { pullRequest(number: $number) {
		userContentEdits(first: 100) { nodes { editedAt diff } }
		timelineItems(first: 100, itemTypes: [RENAMED_TITLE_EVENT]) { nodes { ... on RenamedTitleEvent { createdAt previousTitle } } }
	} }
}`

// asItRead puts back the title and the description the pull request had when its
// head was made, or when it was opened if that came after. Authors bring both up
// to date with what a review had them change, so as they read now they can give
// away what it found.
//
// Only GitHub's GraphQL API has them, and that one wants a token.
func (r repository) asItRead(ctx context.Context, pr *pullRequest) error {
	committed, err := git(ctx, r.dir, "show", "--no-patch", "--format=%cI", pr.Head)
	if err != nil {
		return err
	}
	then, err := time.Parse(time.RFC3339, committed)
	if err != nil {
		return err
	}
	if opened, err := time.Parse(time.RFC3339, pr.Created); err == nil && opened.After(then) {
		then = opened
	}

	req, err := r.github.NewRequest(http.MethodPost, "graphql", map[string]any{
		"query": earlierText, "variables": map[string]any{"owner": r.owner, "name": r.name, "number": pr.Number},
	})
	if err != nil {
		return err
	}
	var answer struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					Edits struct {
						Nodes []struct {
							At   time.Time `json:"editedAt"`
							Body *string   `json:"diff"` // null for an edit somebody deleted
						} `json:"nodes"`
					} `json:"userContentEdits"`
					Renames struct {
						Nodes []struct {
							At  time.Time `json:"createdAt"`
							Was string    `json:"previousTitle"`
						} `json:"nodes"`
					} `json:"timelineItems"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	resp, err := r.github.Do(ctx, req, &answer)
	switch {
	case err != nil && resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden):
		return fmt.Errorf("GitHub only says so to a token it knows (CRS_GITHUB_TOKEN): %w", err)
	case err != nil:
		return err
	case len(answer.Errors) > 0:
		return errors.New(answer.Errors[0].Message)
	}

	// The description as it began, and as each edit up to then left it.
	edits := answer.Data.Repository.PullRequest.Edits.Nodes
	slices.Reverse(edits) // they come newest first
	for i, edit := range edits {
		if edit.Body != nil && (i == 0 || !edit.At.After(then)) {
			pr.Body = *edit.Body
		}
	}
	// The title the first renaming since then took away.
	for _, rename := range answer.Data.Repository.PullRequest.Renames.Nodes {
		if rename.At.After(then) {
			pr.Title = rename.Was
			break
		}
	}
	return nil
}

// firstReviewed is the commit the first review by anyone but the author looked
// at. What a review found is usually fixed before the merge, so a later commit
// would no longer have it. Without a review it is the last commit.
func (r repository) firstReviewed(ctx context.Context, pr *github.PullRequest) (string, error) {
	reviews, _, err := r.github.PullRequests.ListReviews(ctx, r.owner, r.name, pr.GetNumber(), &github.ListOptions{PerPage: 100})
	if err != nil {
		return "", err
	}
	head, first := pr.GetHead().GetSHA(), time.Time{}
	for _, review := range reviews {
		at := review.GetSubmittedAt().Time
		if at.IsZero() || review.GetCommitID() == "" || review.GetUser().GetLogin() == pr.GetUser().GetLogin() {
			continue
		}
		if first.IsZero() || at.Before(first) {
			head, first = review.GetCommitID(), at
		}
	}
	return head, nil
}

// diff fills in the pull request's diff, which git makes as GitHub does, and
// its size.
func (r repository) diff(ctx context.Context, pr *pullRequest) error {
	out, err := plainGit(ctx, r.dir, "diff", "--no-ext-diff", "--find-renames", pr.Base, pr.Head)
	if err != nil {
		return err
	}
	if out == "" {
		return errors.New("it changes nothing")
	}
	pr.Diff = out
	stats, err := plainGit(ctx, r.dir, "diff", "--no-ext-diff", "--find-renames", "--numstat", pr.Base, pr.Head)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(stats, "\n") {
		counts := strings.SplitN(line, "\t", 3) // "-" for a binary file
		if len(counts) < 3 {
			continue
		}
		added, _ := strconv.Atoi(counts[0])
		deleted, _ := strconv.Atoi(counts[1])
		pr.Files, pr.Additions, pr.Deletions = pr.Files+1, pr.Additions+added, pr.Deletions+deleted
	}
	return nil
}

// checkOut puts the code at commit in a new directory at dir. It is a
// repository whose history ends there, with no branches, tags or remote, so
// that nothing run in it can see how the pull request went on.
func (r repository) checkOut(ctx context.Context, dir, commit string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if _, err := plainGit(ctx, "", "init", "--quiet", dir); err != nil {
		return err
	}
	objects := filepath.Join(r.dir, "objects")
	if err := os.WriteFile(filepath.Join(dir, ".git", "objects", "info", "alternates"), []byte(objects+"\n"), 0o644); err != nil {
		return err
	}
	_, err := plainGit(ctx, dir, "checkout", "--quiet", "--detach", commit)
	return err
}

// git runs git in dir with the user's own git config, which says how to sign in
// to the remote, and returns what it printed without the space around it.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := runGit(ctx, dir, nil, args)
	return strings.TrimSpace(out), err
}

// plainGit runs git in dir as it comes, so that a diff or a checkout is the
// same on every machine.
func plainGit(ctx context.Context, dir string, args ...string) (string, error) {
	return runGit(ctx, dir, plainEnv, args)
}

var plainEnv = []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_LFS_SKIP_SMUDGE=1"}

func runGit(ctx context.Context, dir string, env, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), env...)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		err = errors.New(strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return string(out), nil
}
