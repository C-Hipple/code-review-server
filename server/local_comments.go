package server

import (
	"cmp"
	"crs/config"
	"crs/database"
	"crs/forge"
	"crs/utils"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-github/v74/github"
)

// --- Local reviews ---
//
// What a reviewer has written on a PR in the dashboard and not sent to its
// forge: the pending comments and replies, and the review summary. `crs
// -local-comments` and the MCP server's list_local_comments print them, so an
// agent working on the PR can take a review that never leaves the machine.
// Everything is read from the database; nothing here asks the forge, or
// changes a row.

// LocalReview is what is written on one PR and not on its forge.
type LocalReview struct {
	Owner   string `json:"owner"`
	Repo    string `json:"repo"`
	Number  int    `json:"number"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	HeadRef string `json:"head_ref"`
	// HeadSHA is the PR's head as the dashboard last fetched it, which the
	// branch may have moved past since.
	HeadSHA string `json:"head_sha"`
	// Summary is the review's top-level text, saved but not submitted.
	Summary string        `json:"summary"`
	Threads []LocalThread `json:"threads"`
}

// LocalThread is a conversation holding at least one local comment.
type LocalThread struct {
	Path string `json:"path"` // empty when it isn't on a file
	// Line is the line it is on, 0 when that isn't known: of the file after
	// the PR when Side is RIGHT, of the file before it when LEFT (a removed
	// line), as GitHub names them.
	Line int    `json:"line"`
	Side string `json:"side"`
	// Commit is the head whose diff Line was read from. Outdated is set when
	// the PR's head has moved since, so the line may have too.
	Commit   string `json:"commit"`
	Outdated bool   `json:"outdated"`
	// Excerpt is the diff around the line, for a person or an agent to read.
	Excerpt string `json:"excerpt"`
	// GitHubComments are the comments already on the forge that the local
	// ones answer, oldest first.
	GitHubComments []GitHubThreadComment `json:"github_comments"`
	LocalComments  []LocalThreadComment  `json:"local_comments"`

	position int64
}

// GitHubThreadComment is a comment of a thread that is on the forge.
type GitHubThreadComment struct {
	ID        int64     `json:"id"`
	Author    string    `json:"author"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	URL       string    `json:"url"`
}

// LocalThreadComment is a comment only the dashboard has.
type LocalThreadComment struct {
	ID int64 `json:"id"`
	// ReplyTo is the comment it was written in reply to, on the forge or
	// local; 0 for one that starts a thread.
	ReplyTo int64  `json:"reply_to,omitempty"`
	Body    string `json:"body"`
}

// LocalReviews collects what is written locally on every PR, or on just the
// one named. Naming a PR the dashboard has never loaded is an error rather
// than an empty answer: a mistyped name, or another machine's database, would
// otherwise read as a review with nothing to say.
func LocalReviews(only *forge.PRRef) ([]LocalReview, error) {
	db := config.C().DB
	comments, err := db.GetAllLocalComments()
	if err != nil {
		return nil, fmt.Errorf("reading the local comments: %w", err)
	}
	feedback, err := db.GetAllFeedback()
	if err != nil {
		return nil, fmt.Errorf("reading the review summaries: %w", err)
	}

	type prRows struct {
		ref      forge.PRRef
		comments []database.LocalComment
		summary  string
	}
	// Rows are stored under the names the client sent, so the same PR may be
	// there in more than one case.
	byPR := map[prLookupKey]*prRows{}
	rowsFor := func(owner, repo string, number int) *prRows {
		key := makePRLookupKey(owner, repo, number)
		if only != nil && key != makePRLookupKey(only.Owner, only.Repo, only.Number) {
			return nil
		}
		if byPR[key] == nil {
			byPR[key] = &prRows{ref: forge.PRRef{Owner: owner, Repo: repo, Number: number}}
		}
		return byPR[key]
	}
	for _, c := range comments {
		// SubmitReview drops a comment that says nothing, too.
		if c.Body == nil || strings.TrimSpace(*c.Body) == "" {
			continue
		}
		if pr := rowsFor(c.Owner, c.Repo, c.Number); pr != nil {
			pr.comments = append(pr.comments, c)
		}
	}
	for _, f := range feedback {
		if strings.TrimSpace(f.Body) == "" || summarySubmitted(db, f) {
			continue
		}
		if pr := rowsFor(f.Owner, f.Repo, f.Number); pr != nil {
			pr.summary = strings.TrimSpace(f.Body)
		}
	}

	if only != nil && len(byPR) == 0 {
		raw, err := db.GetPRMetadataCacheCaseInsensitive(only.Owner, only.Repo, only.Number)
		if err != nil {
			return nil, fmt.Errorf("looking up %s: %w", only, err)
		}
		if raw == "" {
			return nil, fmt.Errorf("the dashboard has never loaded %s: check the name and number, and that this is the machine (and CRS_HOME) the dashboard runs on", only)
		}
	}

	reviews := []LocalReview{}
	for _, pr := range byPR {
		review, err := localReview(db, pr.ref, pr.comments)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", pr.ref, err)
		}
		review.Summary = pr.summary
		reviews = append(reviews, review)
	}
	slices.SortFunc(reviews, func(a, b LocalReview) int {
		return cmp.Or(cmp.Compare(a.Owner, b.Owner), cmp.Compare(a.Repo, b.Repo), cmp.Compare(a.Number, b.Number))
	})
	return reviews, nil
}

// summarySubmitted reports whether a saved review summary already went out:
// submitting a review leaves the saved text where it is, so the reviews cached
// from the forge are what tells.
func summarySubmitted(db *database.DB, f database.Feedback) bool {
	raw, err := db.GetPRReviews(f.Number, f.Repo)
	if err != nil || raw == "" {
		return false
	}
	var reviews []ReviewJSON
	if json.Unmarshal([]byte(raw), &reviews) != nil {
		return false
	}
	text := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	me := config.C().GithubUsername
	return slices.ContainsFunc(reviews, func(r ReviewJSON) bool {
		return text(r.Body) == text(f.Body) && (me == "" || strings.EqualFold(r.User, me))
	})
}

// localReview groups a PR's local comments into the threads they belong to.
func localReview(db *database.DB, ref forge.PRRef, comments []database.LocalComment) (LocalReview, error) {
	review := LocalReview{Owner: ref.Owner, Repo: ref.Repo, Number: ref.Number, Threads: []LocalThread{}}
	if raw, err := db.GetPRMetadataCacheCaseInsensitive(ref.Owner, ref.Repo, ref.Number); err != nil {
		return review, fmt.Errorf("reading the PR's metadata: %w", err)
	} else if raw != "" {
		var m PRMetadata
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return review, fmt.Errorf("reading the PR's metadata: %w", err)
		}
		review.Title, review.URL, review.HeadRef = m.Title, m.URL, m.HeadRef
	}
	head, _, err := db.GetPullRequestSHAs(ref.Number, ref.Repo)
	if err != nil {
		return review, fmt.Errorf("reading the PR's head: %w", err)
	}
	review.HeadSHA = head

	published, err := publishedThreads(db, ref)
	if err != nil {
		return review, err
	}
	pending := make(map[int64]database.LocalComment, len(comments))
	for _, c := range comments {
		pending[c.ID] = c
	}
	diffs := map[string]*utils.Diff{}

	type threadKey struct {
		id    int64
		local bool
	}
	threads := map[threadKey]*LocalThread{}
	slices.SortFunc(comments, func(a, b database.LocalComment) int { return cmp.Compare(a.ID, b.ID) })
	for _, c := range comments {
		key := threadKey{id: localThreadRoot(c, pending), local: true}
		var onForge []*github.PullRequestComment
		if anchor, ok := resolveReplyAnchor(c, pending); ok {
			key = threadKey{id: anchor}
			if thread := published[anchor]; len(thread) > 0 {
				onForge = thread
				key.id = thread[0].GetID()
			}
		}
		t := threads[key]
		if t == nil {
			t = &LocalThread{Path: c.Filename, position: c.Position, GitHubComments: []GitHubThreadComment{}}
			for _, g := range onForge {
				t.GitHubComments = append(t.GitHubComments, GitHubThreadComment{
					ID: g.GetID(), Author: g.GetUser().GetLogin(), Body: strings.TrimSpace(g.GetBody()),
					CreatedAt: g.GetCreatedAt().Time, URL: g.GetHTMLURL(),
				})
			}
			if len(onForge) > 0 {
				t.placeOnForgeComment(onForge[0])
			}
			threads[key] = t
		}
		// The latest comment to have a line places the thread: the diff it was
		// written on is the nearest to the PR as it is now.
		if err := t.placeOnDiff(db, ref, c, head, diffs); err != nil {
			return review, err
		}
		local := LocalThreadComment{ID: c.ID, Body: strings.TrimSpace(*c.Body)}
		if c.ReplyToID != nil {
			local.ReplyTo = *c.ReplyToID
		}
		t.LocalComments = append(t.LocalComments, local)
	}

	for _, t := range threads {
		review.Threads = append(review.Threads, *t)
	}
	slices.SortFunc(review.Threads, func(a, b LocalThread) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.position, b.position),
			cmp.Compare(a.LocalComments[0].ID, b.LocalComments[0].ID))
	})
	return review, nil
}

// localThreadRoot is the local comment that opened the conversation c is in,
// as far up as the replies between local comments go.
func localThreadRoot(c database.LocalComment, pending map[int64]database.LocalComment) int64 {
	seen := map[int64]bool{}
	for c.ReplyToID != nil && !seen[c.ID] {
		seen[c.ID] = true
		parent, ok := pending[*c.ReplyToID]
		if !ok {
			break
		}
		c = parent
	}
	return c.ID
}

// publishedThreads reads the PR's comments from the cache: for each comment's
// ID, the thread it is in, oldest first.
func publishedThreads(db *database.DB, ref forge.PRRef) (map[int64][]*github.PullRequestComment, error) {
	raw, err := db.GetPRComments(ref.Number, ref.Repo)
	if err != nil {
		return nil, fmt.Errorf("reading the PR's comments: %w", err)
	}
	if raw == "" {
		return nil, nil
	}
	var comments []*github.PullRequestComment
	if err := json.Unmarshal([]byte(raw), &comments); err != nil {
		return nil, fmt.Errorf("reading the PR's comments: %w", err)
	}
	slices.SortStableFunc(comments, func(a, b *github.PullRequestComment) int {
		return a.GetCreatedAt().Compare(b.GetCreatedAt().Time)
	})
	// GitHub gives every reply its thread's first comment as the parent.
	rootOf := func(c *github.PullRequestComment) int64 { return cmp.Or(c.GetInReplyTo(), c.GetID()) }
	byRoot := map[int64][]*github.PullRequestComment{}
	for _, c := range comments {
		byRoot[rootOf(c)] = append(byRoot[rootOf(c)], c)
	}
	threads := make(map[int64][]*github.PullRequestComment, len(comments))
	for _, c := range comments {
		threads[c.GetID()] = byRoot[rootOf(c)]
	}
	return threads, nil
}

// placeOnForgeComment puts the thread where the comment that opened it is, for
// a reply that has no row of its own in the diff: one to an outdated comment.
func (t *LocalThread) placeOnForgeComment(root *github.PullRequestComment) {
	t.Path = root.GetPath()
	t.Side = root.GetSide()
	t.Line, t.Commit = root.GetLine(), root.GetCommitID()
	if t.Line == 0 {
		t.Line, t.Commit = root.GetOriginalLine(), root.GetOriginalCommitID()
		t.Outdated = t.Line > 0
	}
	// A comment's diff hunk ends on the line it is about.
	rows := strings.Split(strings.TrimRight(root.GetDiffHunk(), "\n"), "\n")
	t.Excerpt = strings.Join(rows[max(0, len(rows)-excerptRows-1):], "\n")
}

// excerptRows is how many of the diff's rows an excerpt shows on each side of
// the line a comment is on.
const excerptRows = 3

// placeOnDiff puts the thread on the row of the diff c was written on, when
// that diff is still cached and has it. diffs keeps the parsed ones.
func (t *LocalThread) placeOnDiff(db *database.DB, ref forge.PRRef, c database.LocalComment, head string, diffs map[string]*utils.Diff) error {
	if c.Filename == "" || c.Position <= 0 {
		return nil
	}
	sha := cmp.Or(c.HeadSHA, head)
	diff, ok := diffs[sha]
	if !ok {
		raw, err := db.GetPullRequestDiffAt(ref.Number, ref.Repo, sha)
		if err != nil {
			return fmt.Errorf("reading the PR's diff: %w", err)
		}
		if diff, err = utils.Parse(raw); err != nil {
			return fmt.Errorf("reading the PR's diff at %s: %w", shortSHA(sha), err)
		}
		diffs[sha] = diff
	}
	for _, f := range diff.Files {
		if diffFileName(f) != c.Filename {
			continue
		}
		rows := map[int]*utils.DiffLine{}
		eachDiffRow(f, func(pos int, line *utils.DiffLine) { rows[pos] = line })
		row, ok := rows[int(c.Position)]
		if !ok {
			return nil
		}
		t.Path, t.position = c.Filename, c.Position
		t.Line, t.Side = row.Number, "RIGHT"
		if row.Mode == utils.REMOVED {
			t.Side = "LEFT"
		}
		t.Commit, t.Outdated = sha, sha != head
		t.Excerpt = diffExcerpt(rows, int(c.Position))
	}
	return nil
}

// diffExcerpt shows the rows around the one at position, numbered, that one
// marked. A hunk header takes a position of its own, so the gap it leaves
// keeps the excerpt inside the hunk.
func diffExcerpt(rows map[int]*utils.DiffLine, position int) string {
	first, last := position, position
	for rows[first-1] != nil && first > position-excerptRows {
		first--
	}
	for rows[last+1] != nil && last < position+excerptRows {
		last++
	}
	width := 0
	for pos := first; pos <= last; pos++ {
		width = max(width, len(strconv.Itoa(rows[pos].Number)))
	}
	var out []string
	for pos := first; pos <= last; pos++ {
		mark, change := " ", " "
		if pos == position {
			mark = ">"
		}
		switch rows[pos].Mode {
		case utils.ADDED:
			change = "+"
		case utils.REMOVED:
			change = "-"
		}
		out = append(out, strings.TrimRight(fmt.Sprintf("%s %*d %s %s", mark, width, rows[pos].Number, change, rows[pos].Content), " \r"))
	}
	return strings.Join(out, "\n")
}

// writeIndented writes each line of text after prefix.
func writeIndented(b *strings.Builder, prefix, text string) {
	for line := range strings.Lines(text) {
		b.WriteString(strings.TrimRight(prefix+strings.TrimRight(line, "\r\n"), " ") + "\n")
	}
}

// NoLocalReviews is what to print when LocalReviews found nothing.
func NoLocalReviews(only *forge.PRRef) string {
	if only == nil {
		return "No local comments on any PR.\n"
	}
	return fmt.Sprintf("No local comments on %s.\n", only)
}

// WriteLocalReviews writes the reviews as text: a heading per PR and per
// thread, with everything a person wrote indented under who wrote it, so a
// comment's own Markdown can't pass for the report's.
func WriteLocalReviews(w io.Writer, reviews []LocalReview) error {
	var b strings.Builder
	indent := func(prefix, text string) { writeIndented(&b, prefix, text) }
	for i, r := range reviews {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "# %s\n", strings.TrimSuffix(fmt.Sprintf("%s/%s#%d: %s", r.Owner, r.Repo, r.Number, r.Title), ": "))
		if r.URL != "" {
			b.WriteString(r.URL + "\n")
		}
		if r.HeadSHA != "" {
			fmt.Fprintf(&b, "The dashboard has %s at %s.\n", cmp.Or(r.HeadRef, "the PR"), shortSHA(r.HeadSHA))
		}
		if r.Summary != "" {
			b.WriteString("\n## Review summary\n\n")
			indent("  ", r.Summary)
		}
		for _, t := range r.Threads {
			fmt.Fprintf(&b, "\n## %s\n", t.where())
			if t.Outdated {
				fmt.Fprintf(&b, "Written on %s, an earlier head: the line may have moved.\n", cmp.Or(shortSHA(t.Commit), "an older commit"))
			}
			if t.Excerpt != "" {
				b.WriteString("\n")
				indent("    ", t.Excerpt)
			}
			for _, c := range t.GitHubComments {
				fmt.Fprintf(&b, "\n@%s, on GitHub:\n", c.Author)
				indent("  ", c.Body)
			}
			for _, c := range t.LocalComments {
				switch {
				case c.ReplyTo == 0:
					fmt.Fprintf(&b, "\nLocal comment %d:\n", c.ID)
				case len(t.GitHubComments) == 0 && !slices.ContainsFunc(t.LocalComments, func(o LocalThreadComment) bool { return o.ID == c.ReplyTo }):
					fmt.Fprintf(&b, "\nLocal reply %d, to comment %d (not in the dashboard's copy of the PR):\n", c.ID, c.ReplyTo)
				default:
					fmt.Fprintf(&b, "\nLocal reply %d:\n", c.ID)
				}
				indent("  ", c.Body)
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// where names the line a thread is on, as far as it is known.
func (t LocalThread) where() string {
	switch {
	case t.Path == "":
		return "On the PR"
	case t.Line > 0 && t.Side == "LEFT":
		return fmt.Sprintf("%s:%d (removed line)", t.Path, t.Line)
	case t.Line > 0:
		return fmt.Sprintf("%s:%d", t.Path, t.Line)
	case t.position > 0:
		return fmt.Sprintf("%s (row %d of its diff, which the dashboard no longer has)", t.Path, t.position)
	}
	return t.Path
}
