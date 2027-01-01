package server

import (
	"context"
	"crs/ai"
	"crs/chat"
	"crs/config"
	"crs/database"
	"crs/forge"
	"crs/git_tools"
	"crs/workflows"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/rpc"
	"net/rpc/jsonrpc"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v74/github"
)

// testing mutable state
// RPC handler is recreated for each request, it's not stateful across requests
// simulate a db lol
var CurrentCount int

func RunServer() {
	server := rpc.NewServer()
	handler := &RPCHandler{}
	if err := server.Register(handler); err != nil {
		slog.Error("Error registering RPC handler", "error", err)
		return
	}

	// Replies and notifications share stdout; out keeps their lines whole.
	out := &syncWriter{w: os.Stdout}
	notifier = newNotifier(out)
	// A subscribed client hears each AI run start and land, and auto-approve
	// follows the runs it waits on.
	aiRunner.OnChange = onAIOutputChanged
	// And each step of a review chat.
	chatManager.OnChange = notifyChatChanged
	stopChatAgentsOnSignal()
	// Pick up the polls of plugins still working on a long job that the last
	// server left behind.
	go ResumePluginPolls()
	// Agents on this machine reach the server's MCP tools while [MCP] has
	// them on.
	go serveMCP()
	// Put PRs into sections as crs -add-pr asks.
	go serveSectionPRs()
	server.ServeCodec(jsonrpc.NewServerCodec(&Stdio{out: out}))
	// Stdin closed: the client has gone, and the server goes with it, taking
	// the chats' agents along.
	chat.StopAgents()
}

type Stdio struct {
	out io.Writer
}

func (s *Stdio) Read(p []byte) (n int, err error) {
	return os.Stdin.Read(p)
}

func (s *Stdio) Write(p []byte) (n int, err error) {
	return s.out.Write(p)
}

func (s *Stdio) Close() error {
	return nil
}

type RPCHandler struct{}

type HelloArgs struct{}
type HelloReply struct {
	Count   int
	Content string
}

func (h *RPCHandler) Hello(args *HelloArgs, reply *HelloReply) error {
	var count int
	err := config.C().DB.QueryRow("SELECT COUNT(*) FROM sections").Scan(&count)
	if err != nil {
		slog.Error("Error counting items", "error", err)
		return err
	}
	CurrentCount += count
	reply.Content = fmt.Sprintf("hello %d", CurrentCount)
	reply.Count = count

	return nil
}

// GetReviewsArgs lets a client opt in to the heavy per-PR detail subtrees in
// the rendered org content. Both default to false: the dashboard only needs
// headlines and metadata, and a client showing a full PR fetches it with
// GetPR, which returns the diff and comments as structured fields.
type GetReviewsArgs struct {
	IncludeDiff     bool `json:"IncludeDiff"`
	IncludeComments bool `json:"IncludeComments"`
	// Peek reads the list without counting as a client showing it: the
	// baseline Server.ReviewsChanged is measured from stays where it was
	// (review_list_watch.go). For tools that read the list (the bridge's
	// GET /api/prs) beside a client that shows it.
	Peek bool `json:"Peek"`
}

type GetReviewsReply struct {
	Content string       `json:"content"` // Kept for simplicity on org-mode clients
	Items   []ReviewItem `json:"items"`
}

// prStatusOrder returns the sort order for a ReviewItem's status.
// Open PRs sort first (0), then draft (1), then merged (2), then closed (3).
func prStatusOrder(item ReviewItem) int {
	switch item.Status {
	case "TODO":
		return 0 // open
	case "WAITING":
		return 1 // draft
	case "DONE":
		if strings.Contains(item.Tags, "merged") {
			return 2 // merged
		}
		return 3 // closed
	default:
		return 4
	}
}

// reviewItemLess is the canonical ordering used for review items across the
// RPC surface: primary key is status, then most-recently-created first, with
// repo and PR number as tie-breakers.
func reviewItemLess(a, b ReviewItem) bool {
	si, sj := prStatusOrder(a), prStatusOrder(b)
	if si != sj {
		return si < sj
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	if a.Repo != b.Repo {
		return a.Repo < b.Repo
	}
	return a.Number < b.Number
}

func (h *RPCHandler) GetAllReviews(args *GetReviewsArgs, reply *GetReviewsReply) error {
	if err := config.Reload(); err != nil {
		slog.Error("Error reloading config", "error", err)
	}

	renderer := NewOrgRenderer(config.C().DB)
	content, items, err := renderer.RenderAndGetItems(RenderOptions{
		IncludeDiff:     args.IncludeDiff,
		IncludeComments: args.IncludeComments,
	})
	if err != nil {
		slog.Error("Error rendering org files", "error", err)
		return err
	}
	reply.Content = content
	if !args.Peek {
		// What a client now holds: a later check announces only what differs
		// from it (review_list_watch.go). The baseline is always the list as
		// served without diffs or comments, whatever this read included.
		baseline := content
		if args.IncludeDiff || args.IncludeComments {
			baseline, _, err = renderReviewList()
		}
		if err == nil {
			reviewList.served(baseline, items)
		} else {
			slog.Warn("Could not render the review list's baseline", "error", err)
		}
	}
	if items == nil {
		reply.Items = []ReviewItem{}
	} else {
		reply.Items = items
	}
	return nil
}

type GetPRstructArgs struct {
	Repo        string `json:"Repo"`
	Owner       string `json:"Owner"`
	Number      int    `json:"Number"`
	SkipCache   bool   `json:"SkipCache"`
	OmitContent bool   `json:"OmitContent"`
}

// PRPayload is the shared body of every RPC reply that returns a PR's full
// state. Reply structs embed it so all methods expose the same fields, and
// populate() is the single place they get filled in and normalized.
type PRPayload struct {
	Okay     bool        `json:"okay"`
	Content  string      `json:"content"`
	Metadata *PRMetadata `json:"metadata"`
	Diff     string      `json:"diff"`
	// HeadSHA is the head Diff is of, for a client to send back with a
	// comment on it (AddCommentArgs). Empty when it isn't known.
	HeadSHA          string         `json:"head_sha"`
	Comments         []CommentJSON  `json:"comments"`
	OutdatedComments []CommentJSON  `json:"outdated_comments"`
	Reviews          []ReviewJSON   `json:"reviews"`
	Commits          []CommitJSON   `json:"commits"`
	Feedback         string         `json:"feedback"`
	Annotations      []PRAnnotation `json:"annotations"`
	// Images maps every image embedded in the text above to the copy the
	// server downloaded, so clients can render screenshots without holding a
	// GitHub token of their own. See ImageJSON.
	Images []ImageJSON `json:"images"`
}

// populate fills the payload from fetched PR details, normalizing nil slices
// to empty ones so JSON clients always see [] instead of null.
func (p *PRPayload) populate(details *PRDetails, content string, owner, repo string, number int) {
	p.Okay = true
	p.Content = content
	if len(details.Metadata.DismissedBy) == 0 && len(details.Reviews) > 0 {
		details.Metadata.DismissedBy = dismissedReviewers(details.Reviews)
	}
	details.Metadata.DiffBreakdown = diffBreakdown(details.Diff)
	details.Metadata.ReviewerTeams = reviewerTeams(owner, repo, number, details.Metadata, details.Reviews)
	if db := config.C().DB; db != nil {
		if pinned, err := db.IsPRPinned(owner, repo, number); err == nil {
			details.Metadata.Pinned = pinned
		} else {
			slog.Warn("Error loading pinned state for PR reply", "repo", repo, "pr", number, "error", err)
		}
	}
	p.Metadata = &details.Metadata
	p.Diff = details.Diff
	p.HeadSHA = details.headSHA
	p.Comments = details.Comments
	p.OutdatedComments = details.OutdatedComments
	p.Reviews = details.Reviews
	p.Commits = details.Commits
	if p.Comments == nil {
		p.Comments = []CommentJSON{}
	}
	if p.OutdatedComments == nil {
		p.OutdatedComments = []CommentJSON{}
	}
	if p.Reviews == nil {
		p.Reviews = []ReviewJSON{}
	}
	if p.Commits == nil {
		p.Commits = []CommitJSON{}
	}

	feedback, err := config.C().DB.GetFeedback(owner, repo, number)
	if err != nil {
		slog.Warn("Error loading feedback for PR reply", "repo", repo, "pr", number, "error", err)
	}
	p.Feedback = feedback

	annotations, err := collectPluginAnnotations(owner, repo, number)
	if err != nil {
		slog.Warn("Error loading plugin annotations for PR reply", "repo", repo, "pr", number, "error", err)
	}
	if annotations == nil {
		annotations = []PRAnnotation{}
	}
	p.Annotations = annotations

	p.Images = imagesForPR(details)
}

type GetPRReply struct {
	PRPayload
}

func (h *RPCHandler) GetPR(args *GetPRstructArgs, reply *GetPRReply) error {
	details, content, err := h.fetchPR(args.Owner, args.Repo, args.Number, args.SkipCache, args.OmitContent)
	if err != nil {
		return err
	}
	ensurePostUpdateHooks(args.Owner, args.Repo, args.Number, details)
	reply.populate(details, content, args.Owner, args.Repo, args.Number)
	if reply.Metadata != nil && reply.Metadata.Pinned {
		// Opening an uncached pinned PR populates PRMetadataCache; refresh the
		// review list watch so the "pinned" row picks up its title/state.
		NoteReviewListMayHaveChanged()
	}
	return nil
}

// fetchPR fetches PR details plus the fully formatted content string (unless
// omitContent is set, for clients that render from the structured fields and
// would otherwise receive the diff twice). It is a pure query: it reads caches
// (or GitHub on a miss) but never dispatches plugins or AI features — callers
// that want those side effects invoke ensurePostUpdateHooks explicitly.
func (h *RPCHandler) fetchPR(owner, repo string, number int, skipCache, omitContent bool) (*PRDetails, string, error) {
	fetchStart := time.Now()
	details, err := GetPRDetails(owner, repo, number, skipCache)
	if err != nil {
		slog.Error("Error fetching PR details", "error", err)
		return nil, "", err
	}
	fetchMS := time.Since(fetchStart).Milliseconds()

	var content string
	renderStart := time.Now()
	if !omitContent {
		// Get the full formatted response for clients (e.g. TUI) that display it.
		// We pass the already fetched details to avoid redundant API calls.
		content, err = GetFullPRResponse(owner, repo, number, false, details)
		if err != nil {
			slog.Error("Error building formatted PR response", "repo", repo, "pr", number, "error", err)
		}
	}

	// Timed because this is what a reviewer waits on when opening a PR: a slow
	// open shows up here as either fetch time (a cache miss going to GitHub) or
	// render time, rather than having to be guessed at from surrounding logs.
	slog.Info("Served PR", "repo", repo, "pr", number, "skip_cache", skipCache, "omit_content", omitContent,
		"fetch_ms", fetchMS, "render_ms", time.Since(renderStart).Milliseconds())

	return details, content, nil
}

// hookDispatchTTL is how long a (PR, head SHA) pair is considered recently
// dispatched. Within this window repeated reads of the same PR revision skip
// re-dispatching the post-update hooks entirely; the per-plugin SHA check in
// executePlugin remains the durable guard against duplicate work.
const hookDispatchTTL = time.Minute

var recentHookDispatches sync.Map // "owner/repo#number@sha" -> time.Time

// shouldDispatchHooks debounces post-update hook dispatches per PR head SHA.
func shouldDispatchHooks(owner, repo string, number int, sha string) bool {
	key := fmt.Sprintf("%s/%s#%d@%s", owner, repo, number, sha)
	now := time.Now()
	if v, ok := recentHookDispatches.Load(key); ok {
		if last, ok := v.(time.Time); ok && now.Sub(last) < hookDispatchTTL {
			return false
		}
	}
	// Keys are per revision and every workflow cycle mints new ones, so drop
	// the expired entries rather than letting the map grow for the life of the
	// process. Anything past the TTL can no longer debounce anything.
	recentHookDispatches.Range(func(k, v any) bool {
		if last, ok := v.(time.Time); ok && now.Sub(last) >= hookDispatchTTL {
			recentHookDispatches.Delete(k)
		}
		return true
	})
	recentHookDispatches.Store(key, now)
	return true
}

// ensurePostUpdateHooks dispatches the async post-update hooks (plugins and
// AI features) for a PR a client is looking at, reading the hooks' inputs from
// the DB caches. RPC methods that represent "the client is looking at fresh PR
// content" call this; local-comment mutations do not, since they never change
// the PR's head SHA.
//
// Beyond the hooks a workflow runs (WarmPRAnalysis), it asks for the applied
// AI features on the client's behalf — ahead of the SHA debounce, so a run
// that failed is retried the next time the PR is opened.
func ensurePostUpdateHooks(owner, repo string, number int, details *PRDetails) {
	requestAppliedAIFeatures(owner, repo, number)
	dispatchPostUpdateHooks(owner, repo, number, details)
}

// dispatchPostUpdateHooks runs the post-update hooks for a PR once per head
// SHA per hookDispatchTTL, and prefetches its images and warms its filtered
// diffs every time.
func dispatchPostUpdateHooks(owner, repo string, number int, details *PRDetails) {
	// Deliberately ahead of the SHA debounce below: a new comment carrying a
	// screenshot doesn't change the head SHA, and it is exactly the case where
	// an image is missing from the cache.
	prefetchPRImages(repo, number, details)

	// Also ahead of it: a review or comment moves a filter's baseline without
	// moving the head. Only a commit pair not stored yet costs a request.
	go warmFilteredDiffs(owner, repo, number)

	// And the auto-approve decision, should its checks have all landed while
	// nothing was watching: a stored result that covers them ends it there.
	go checkAutoApprove(owner, repo, number)

	sha, _, err := config.C().DB.GetPullRequestSHAs(number, repo)
	if err != nil {
		slog.Warn("Error reading cached PR SHA for hook dispatch", "repo", repo, "pr", number, "error", err)
	}
	if !shouldDispatchHooks(owner, repo, number, sha) {
		return
	}

	commentsJSON := "[]"
	rawComments, err := config.C().DB.GetPRComments(number, repo)
	if err != nil {
		slog.Warn("Error reading cached PR comments for hook dispatch", "repo", repo, "pr", number, "error", err)
	}
	if rawComments != "" {
		commentsJSON = rawComments
	}

	metadataJSON, err := pluginMetadataJSON(details.Metadata)
	if err != nil {
		slog.Warn("Error marshaling PR metadata for hook dispatch", "repo", repo, "pr", number, "error", err)
		metadataJSON = []byte("{}")
	}

	// Each hook runs in its own goroutine so this returns immediately.
	RunPostUpdatePRHooks(owner, repo, number, sha, details.Diff, commentsJSON, string(metadataJSON), details.Metadata.HeadRef)
}

type GetAdjacentPRArgs struct {
	Repo        string `json:"Repo"`
	Owner       string `json:"Owner"`
	Number      int    `json:"Number"`
	SkipCache   bool   `json:"SkipCache"`
	Previous    bool   `json:"Previous"` // true = previous PR, false = next PR
	OmitContent bool   `json:"OmitContent"`
}

// GetAdjacentPRReply extends the standard PR reply with the adjacent PR's identity,
// so clients don't need to parse the GitHub URL to know where to navigate next.
type GetAdjacentPRReply struct {
	GetPRReply
	AdjacentOwner  string `json:"adjacent_owner"`
	AdjacentRepo   string `json:"adjacent_repo"`
	AdjacentNumber int    `json:"adjacent_number"`
}

func (h *RPCHandler) GetAdjacentPR(args *GetAdjacentPRArgs, reply *GetAdjacentPRReply) error {
	renderer := NewOrgRenderer(config.C().DB)
	// Adjacency only needs the ordered items; skip rendering the org text.
	rawItems, err := renderer.GetAllReviewItems()
	if err != nil {
		return err
	}

	// Deduplicate by PR identity (preserving first occurrence) so a PR listed
	// in both "pinned" and a workflow section does not navigate to itself.
	items := make([]ReviewItem, 0, len(rawItems))
	seen := make(map[prLookupKey]bool, len(rawItems))
	for _, item := range rawItems {
		if item.Number > 0 {
			key := makePRLookupKey(item.Owner, item.Repo, item.Number)
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		items = append(items, item)
	}

	// Find the current PR in the review list
	currentKey := makePRLookupKey(args.Owner, args.Repo, args.Number)
	currentIdx := -1
	for i, item := range items {
		if makePRLookupKey(item.Owner, item.Repo, item.Number) == currentKey {
			currentIdx = i
			break
		}
	}

	if len(items) == 0 {
		return fmt.Errorf("no PRs in the review list")
	}

	var adjacentIdx int
	if currentIdx == -1 {
		// Current PR is no longer in the list (e.g. after submitting a review);
		// navigate to the first item instead of blocking the user.
		adjacentIdx = 0
	} else if len(items) == 1 {
		return fmt.Errorf("only one PR in the review list")
	} else {
		// Get adjacent index, wrapping around at both ends
		adjacentIdx = (currentIdx + 1) % len(items)
		if args.Previous {
			adjacentIdx = (currentIdx - 1 + len(items)) % len(items)
		}
	}

	adjacent := items[adjacentIdx]
	slog.Info("GetAdjacentPR returning", "owner", adjacent.Owner, "repo", adjacent.Repo, "number", adjacent.Number)
	details, content, err := h.fetchPR(adjacent.Owner, adjacent.Repo, adjacent.Number, args.SkipCache, args.OmitContent)
	if err != nil {
		return err
	}
	ensurePostUpdateHooks(adjacent.Owner, adjacent.Repo, adjacent.Number, details)

	reply.AdjacentOwner = adjacent.Owner
	reply.AdjacentRepo = adjacent.Repo
	reply.AdjacentNumber = adjacent.Number
	reply.populate(details, content, adjacent.Owner, adjacent.Repo, adjacent.Number)
	return nil
}

type AddCommentArgs struct {
	Owner     string `json:"Owner"`
	Repo      string `json:"Repo"`
	Number    int    `json:"Number"`
	Filename  string
	Position  int64
	Body      string
	ReplyToID *int64
	// HeadSHA is the head_sha of the payload whose diff Position counts rows
	// of. Without it the comment is taken to be on the diff cached now, which
	// a push may have replaced since the client was sent its own.
	HeadSHA     string `json:"HeadSHA"`
	OmitContent bool   `json:"OmitContent"`
}

type AddCommentReply struct {
	PRPayload
	ID int64 `json:"id"`
}

func (h *RPCHandler) AddComment(args *AddCommentArgs, reply *AddCommentReply) error {
	db := config.C().DB
	var comment database.LocalComment
	var err error
	if args.HeadSHA != "" {
		comment, err = db.InsertLocalCommentAt(args.Owner, args.Repo, args.Number, args.Filename, args.Position, &args.Body, args.ReplyToID, args.HeadSHA)
	} else {
		comment, err = db.InsertLocalComment(args.Owner, args.Repo, args.Number, args.Filename, args.Position, &args.Body, args.ReplyToID)
	}
	if err != nil {
		slog.Error("Error inserting local comment", "error", err)
		return err
	}
	reply.ID = comment.ID

	details, content, err := h.fetchPR(args.Owner, args.Repo, args.Number, false, args.OmitContent)
	if err != nil {
		return err
	}
	reply.populate(details, content, args.Owner, args.Repo, args.Number)
	return nil
}

type EditCommentArgs struct {
	Owner       string `json:"Owner"`
	Repo        string `json:"Repo"`
	Number      int    `json:"Number"`
	ID          int64  `json:"ID"`
	Body        string `json:"Body"`
	OmitContent bool   `json:"OmitContent"`
}

type EditCommentReply struct {
	PRPayload
}

func (h *RPCHandler) EditComment(args *EditCommentArgs, reply *EditCommentReply) error {
	err := config.C().DB.UpdateLocalComment(args.ID, args.Body)
	if err != nil {
		slog.Error("Error updating local comment", "error", err)
		return err
	}

	details, content, err := h.fetchPR(args.Owner, args.Repo, args.Number, false, args.OmitContent)
	if err != nil {
		return err
	}
	reply.populate(details, content, args.Owner, args.Repo, args.Number)
	return nil
}

type DeleteCommentArgs struct {
	Owner       string `json:"Owner"`
	Repo        string `json:"Repo"`
	Number      int    `json:"Number"`
	ID          int64  `json:"ID"`
	OmitContent bool   `json:"OmitContent"`
}

type DeleteCommentReply struct {
	PRPayload
}

func (h *RPCHandler) DeleteComment(args *DeleteCommentArgs, reply *DeleteCommentReply) error {
	err := config.C().DB.DeleteLocalComment(args.ID)
	if err != nil {
		slog.Error("Error deleting local comment", "error", err)
		return err
	}

	details, content, err := h.fetchPR(args.Owner, args.Repo, args.Number, false, args.OmitContent)
	if err != nil {
		return err
	}
	reply.populate(details, content, args.Owner, args.Repo, args.Number)
	return nil
}

type SetFeedbackArgs struct {
	Owner       string `json:"Owner"`
	Repo        string `json:"Repo"`
	Number      int    `json:"Number"`
	Body        string
	OmitContent bool `json:"OmitContent"`
}

type SetFeedbackReply struct {
	PRPayload
	ID int64 `json:"id"`
}

func (h *RPCHandler) SetFeedback(args *SetFeedbackArgs, reply *SetFeedbackReply) error {
	err := config.C().DB.InsertFeedback(args.Owner, args.Repo, args.Number, &args.Body)
	if err != nil {
		slog.Error("Error inserting feedback", "error", err)
		return err
	}

	details, content, err := h.fetchPR(args.Owner, args.Repo, args.Number, false, args.OmitContent)
	if err != nil {
		return err
	}
	reply.populate(details, content, args.Owner, args.Repo, args.Number)
	return nil
}

type RemovePRCommentsArgs struct {
	Repo        string `json:"Repo"`
	Owner       string `json:"Owner"`
	Number      int    `json:"Number"`
	OmitContent bool   `json:"OmitContent"`
}

type RemovePRCommentsReply struct {
	PRPayload
}

func (h *RPCHandler) RemovePRComments(args *RemovePRCommentsArgs, reply *RemovePRCommentsReply) error {
	err := config.C().DB.DeleteLocalCommentsForPR(args.Owner, args.Repo, args.Number)
	if err != nil {
		slog.Error("Error removing local comments", "error", err)
		return err
	}

	details, content, err := h.fetchPR(args.Owner, args.Repo, args.Number, false, args.OmitContent)
	if err != nil {
		return err
	}
	reply.populate(details, content, args.Owner, args.Repo, args.Number)
	return nil
}

type SubmitReviewArgs struct {
	Owner       string `json:"Owner"`
	Repo        string `json:"Repo"`
	Number      int    `json:"Number"`
	Event       string `json:"Event"` // APPROVE, REQUEST_CHANGES, or COMMENT
	Body        string `json:"Body"`  // Top-level review body (optional)
	OmitContent bool   `json:"OmitContent"`
}

type SubmitReviewReply struct {
	PRPayload
	// Replies GitHub refused. The local comments behind them are kept rather
	// than deleted with the rest, so the reviewer still has the text and can
	// retry; the client surfaces this list instead of reporting a clean submit.
	FailedReplies []string `json:"failed_replies,omitempty"`
}

// resolveReplyAnchor finds the GitHub comment a pending local reply should be
// posted against.
//
// A reply stores whatever comment the reviewer clicked, and that can itself be
// another pending local comment — replying to a thread targets its last
// message, which is a local one as soon as the reviewer has answered it once in
// this sitting. A local id is a row id in our own database and means nothing to
// GitHub, so walk up the chain of local comments until the trail leaves the
// pending set: that id is the real comment on the PR.
//
// Returns false when the chain ends on a local comment with nothing above it —
// the conversation being answered has not been submitted yet, so there is no
// GitHub comment to reply to and the caller has to send the text another way.
func resolveReplyAnchor(c database.LocalComment, pending map[int64]database.LocalComment) (int64, bool) {
	if c.ReplyToID == nil {
		return 0, false
	}
	target := *c.ReplyToID
	seen := map[int64]bool{c.ID: true}
	for {
		local, isLocal := pending[target]
		if !isLocal {
			// Not one of ours: it is a comment GitHub knows about.
			return target, true
		}
		if seen[target] || local.ReplyToID == nil {
			return 0, false
		}
		seen[target] = true
		target = *local.ReplyToID
	}
}

func (h *RPCHandler) SubmitReview(args *SubmitReviewArgs, reply *SubmitReviewReply) error {
	// 1. Fetch Local Comments
	comments, err := config.C().DB.GetLocalCommentsForPR(args.Owner, args.Repo, args.Number)
	if err != nil {
		slog.Error("Error fetching local comments", "error", err)
		return err
	}
	pending := make(map[int64]database.LocalComment, len(comments))
	for _, c := range comments {
		pending[c.ID] = c
	}

	// 2. Construct Review Request
	//
	// Replies cannot ride along in the review: GitHub's create-review endpoint
	// takes a path and a position per comment and has no notion of answering an
	// existing one, so each reply is posted on its own against the comment it
	// answers. Everything else goes out as part of the review below.
	f := forge.ForRepo(args.Owner, args.Repo)
	var reviewComments []*github.DraftReviewComment
	// Local rows riding along with the review, deleted once GitHub has it.
	var reviewCommentIDs []int64
	// Whether anything reached GitHub: a reply, or the review itself.
	submitted := false
	for _, c := range comments {
		if c.Body == nil {
			// Nothing to submit, and nothing worth keeping: an empty row would
			// sit in the pending list forever.
			if err := config.C().DB.DeleteLocalComment(c.ID); err != nil {
				slog.Error("Error deleting empty local comment", "id", c.ID, "error", err)
			}
			continue
		}
		if anchor, ok := resolveReplyAnchor(c, pending); ok {
			if err := f.SubmitReply(args.Owner, args.Repo, args.Number, *c.Body, anchor); err != nil {
				// Keep the local comment. Deleting it here is what used to make
				// a failed reply vanish from both the PR and the dashboard,
				// with only a server log to say it ever existed.
				slog.Error("Error submitting reply", "id", c.ID, "in_reply_to", anchor, "error", err)
				reply.FailedReplies = append(reply.FailedReplies, fmt.Sprintf("reply to comment %d: %v", anchor, err))
				continue
			}
			submitted = true
			// Already on GitHub, so drop it now rather than after the review
			// call below: if that call fails and the reviewer submits again,
			// this reply must not be posted a second time.
			if err := config.C().DB.DeleteLocalComment(c.ID); err != nil {
				slog.Error("Error deleting submitted reply", "id", c.ID, "error", err)
			}
			continue
		}
		if c.ReplyToID != nil {
			// A reply to a comment that is itself still pending, so there is
			// nothing on GitHub to answer yet. Send it with the review as an
			// ordinary comment on the line it was written against — the same
			// conversation, just not nested — provided it has a line to point
			// at. Without one GitHub would reject the whole review, so keep it
			// pending and report it rather than taking the rest down with it.
			if c.Filename == "" || c.Position <= 0 {
				slog.Error("Reply targets an unsubmitted comment and has no diff position to fall back on",
					"id", c.ID, "reply_to", *c.ReplyToID)
				reply.FailedReplies = append(reply.FailedReplies,
					fmt.Sprintf("reply to comment %d: the comment it answers has not been submitted yet", *c.ReplyToID))
				continue
			}
			slog.Warn("Reply targets an unsubmitted comment; posting it with the review instead",
				"id", c.ID, "reply_to", *c.ReplyToID)
		}
		pos := int(c.Position)
		body := *c.Body
		reviewComments = append(reviewComments, &github.DraftReviewComment{
			Path:     &c.Filename,
			Position: &pos,
			Body:     &body,
		})
		reviewCommentIDs = append(reviewCommentIDs, c.ID)
	}

	// 3. Submit to GitHub
	//
	// A plain COMMENT review with no body and no comments left to carry is not
	// something GitHub accepts, and there is nothing to say: the replies above
	// were the whole submission. A verdict (APPROVE / REQUEST_CHANGES) still
	// goes out on its own.
	if args.Event == "COMMENT" && args.Body == "" && len(reviewComments) == 0 {
		slog.Info("Nothing left to submit as a review; replies were posted on their own",
			"owner", args.Owner, "repo", args.Repo, "pr", args.Number)
	} else {
		reviewRequest := &github.PullRequestReviewRequest{
			Event:    &args.Event,
			Comments: reviewComments,
		}
		if args.Body != "" {
			reviewRequest.Body = &args.Body
		}

		if err := f.SubmitReview(args.Owner, args.Repo, args.Number, reviewRequest); err != nil {
			// The comments that would have ridden along are still in the
			// database, so a retry sends exactly what did not make it.
			slog.Error("Error submitting review to GitHub", "error", err)
			if submitted {
				// The replies before it did go out.
				h.afterSubmit(args.Owner, args.Repo, args.Number)
			}
			return err
		}
		submitted = true

		// 4. Clean up the Local Comments GitHub now has
		for _, id := range reviewCommentIDs {
			if err := config.C().DB.DeleteLocalComment(id); err != nil {
				slog.Error("Error deleting local comment after submission", "id", id, "error", err)
			}
		}
	}

	// 5. Re-run the PR through the workflows' filters (afterSubmit).
	if submitted {
		h.afterSubmit(args.Owner, args.Repo, args.Number)
	}

	details, content, err := h.fetchPR(args.Owner, args.Repo, args.Number, true, args.OmitContent)
	if err != nil {
		return err
	}
	// Kept from the sync the client used to run after submitting: the hooks
	// dispatch in goroutines and are debounced per head SHA, so on the usual
	// path — a review that changes no commits — this costs nothing.
	ensurePostUpdateHooks(args.Owner, args.Repo, args.Number, details)
	reply.populate(details, content, args.Owner, args.Repo, args.Number)
	if reply.Metadata != nil && reply.Metadata.Pinned {
		// Submitting a review refreshes PRMetadataCache; update the review list
		// watch if this pinned PR's details changed.
		NoteReviewListMayHaveChanged()
	}
	return nil
}

// afterSubmit brings the dashboard up to date with something just submitted
// on a PR — a review, or replies — well before the next cycle, up to ten
// minutes away.
//
// The submission is my interaction with the PR, which the waiting-on filters'
// prefilter only learns of from a search that lags (NoteOpenInteraction).
// Then the PR is run through every workflow's filters again, so it leaves the
// sections it no longer belongs in ("needs review", now that the request is
// gone) and joins the ones it now does ("waiting on author"); the review list
// is told once the sections are written.
//
// Dispatched, not awaited. It is a second GitHub fan-out over the same PR, and
// may wait out a workflow cycle in progress; the reply is built from a fresh
// fetch of its own rather than from anything the reprocess writes, so waiting
// for it only delays the submit the reviewer is sitting in front of.
func (h *RPCHandler) afterSubmit(owner, repo string, number int) {
	git_tools.NoteOpenInteraction(config.C().GithubUsername, owner, repo, number)
	workflows.ReprocessPRAsync(owner, repo, number)
}

type MergePRArgs struct {
	Owner       string `json:"Owner"`
	Repo        string `json:"Repo"`
	Number      int    `json:"Number"`
	MergeMethod string `json:"MergeMethod"` // Optional: "merge", "squash", or "rebase". Defaults to "squash" if empty.
}

type MergePRReply struct {
	Merged  bool   `json:"merged"`
	SHA     string `json:"sha"`
	Message string `json:"message"`
}

// MergePR asks GitHub to merge the given pull request and returns GitHub's
// verdict verbatim. The merge method defaults to "squash" if the caller does
// not specify one. We deliberately do not second-guess merge state here:
// clients should rely on `merged` and `message` from the response.
func (h *RPCHandler) MergePR(args *MergePRArgs, reply *MergePRReply) error {
	method := args.MergeMethod
	if method == "" {
		method = "squash"
	}

	result, err := forge.ForRepo(args.Owner, args.Repo).MergePR(args.Owner, args.Repo, args.Number, method)
	if err != nil {
		slog.Error("Error merging PR", "owner", args.Owner, "repo", args.Repo, "number", args.Number, "method", method, "error", err)
		if result != nil {
			reply.Merged = result.GetMerged()
			reply.SHA = result.GetSHA()
			reply.Message = result.GetMessage()
		}
		return err
	}

	reply.Merged = result.GetMerged()
	reply.SHA = result.GetSHA()
	reply.Message = result.GetMessage()
	return nil
}

type ResolveThreadArgs struct {
	Owner       string `json:"Owner"`
	Repo        string `json:"Repo"`
	Number      int    `json:"Number"`
	ThreadID    string `json:"ThreadID"`
	Unresolve   bool   `json:"Unresolve"`
	OmitContent bool   `json:"OmitContent"`
}

type ResolveThreadReply struct {
	PRPayload
}

// ResolveThread resolves (or, when Unresolve is true, unresolves) a review
// thread on the PR's forge, then syncs the PR so the caches and reply reflect
// the updated state.
func (h *RPCHandler) ResolveThread(args *ResolveThreadArgs, reply *ResolveThreadReply) error {
	if args.ThreadID == "" {
		return fmt.Errorf("thread ID is required")
	}

	resolved := !args.Unresolve
	if err := forge.ForRepo(args.Owner, args.Repo).SetReviewThreadResolved(args.Owner, args.Repo, args.Number, args.ThreadID, resolved); err != nil {
		slog.Error("Error updating review thread resolution", "owner", args.Owner, "repo", args.Repo, "number", args.Number, "thread_id", args.ThreadID, "resolved", resolved, "error", err)
		return err
	}

	details, content, err := h.fetchPR(args.Owner, args.Repo, args.Number, true, args.OmitContent)
	if err != nil {
		return err
	}
	ensurePostUpdateHooks(args.Owner, args.Repo, args.Number, details)
	workflows.SyncPRWorktree(config.C().DB, args.Owner, args.Repo, args.Number)
	NoteReviewListMayHaveChanged()

	reply.populate(details, content, args.Owner, args.Repo, args.Number)
	return nil
}

type SyncPRArgs struct {
	Owner       string `json:"Owner"`
	Repo        string `json:"Repo"`
	Number      int    `json:"Number"`
	OmitContent bool   `json:"OmitContent"`
}

type SyncPRReply struct {
	PRPayload
	Updated bool `json:"updated"`
}

func (h *RPCHandler) SyncPR(args *SyncPRArgs, reply *SyncPRReply) error {
	// Snapshot the cached state so we can tell the client whether the sync
	// actually pulled in anything new. The fresh fetch below overwrites these
	// cache entries.
	before := readSyncSnapshot(args.Repo, args.Number)

	details, content, err := h.fetchPR(args.Owner, args.Repo, args.Number, true, args.OmitContent)
	if err != nil {
		return err
	}
	ensurePostUpdateHooks(args.Owner, args.Repo, args.Number, details)
	// The diff just refetched may be for a newer head than the review
	// worktree, which otherwise only moves on the next workflow cycle.
	// diff-lsp reads the worktree, so bring it along before replying.
	workflows.SyncPRWorktree(config.C().DB, args.Owner, args.Repo, args.Number)

	reply.Updated = syncDetectedChanges(before, readSyncSnapshot(args.Repo, args.Number))
	if reply.Updated {
		// A fresh title or CI state reads differently in the list.
		NoteReviewListMayHaveChanged()
	}

	reply.populate(details, content, args.Owner, args.Repo, args.Number)
	return nil
}

// syncSnapshot is the cached state of a PR at a single moment. Grouping the
// fields keeps the before/after pair from becoming a run of same-typed string
// arguments that is easy to transpose at the call site.
type syncSnapshot struct {
	sha          string
	commentsJSON string
	reviewsJSON  string
}

func readSyncSnapshot(repo string, number int) syncSnapshot {
	sha, _, _ := config.C().DB.GetPullRequestSHAs(number, repo)
	commentsJSON, _ := config.C().DB.GetPRComments(number, repo)
	reviewsJSON, _ := config.C().DB.GetPRReviews(number, repo)
	return syncSnapshot{sha: sha, commentsJSON: commentsJSON, reviewsJSON: reviewsJSON}
}

// syncDetectedChanges reports whether a sync brought in a new head SHA, a new
// comment, or a new or changed review.
//
// Reviews have to be checked in their own right. A review is not a comment: an
// approval carries no inline comment and usually no body at all, so it adds no
// entry to the PRComments cache and, on a PR whose head has not moved, leaves
// every other input to this function identical. Checking only the SHA and the
// comment IDs meant the two approvals that landed on an active PR were reported
// to the client as "already up to date".
func syncDetectedChanges(before, after syncSnapshot) bool {
	if before.sha != after.sha {
		return true
	}
	oldIDs := cachedCommentIDs(before.commentsJSON)
	for id := range cachedCommentIDs(after.commentsJSON) {
		if _, ok := oldIDs[id]; !ok {
			return true
		}
	}
	// Compare state as well as identity. A dismissal rewrites a review in
	// place, keeping its ID, and that is exactly the case where the PR is
	// waiting on the reviewer again — an ID-only check would call it unchanged.
	oldReviews := cachedReviewStates(before.reviewsJSON)
	for id, state := range cachedReviewStates(after.reviewsJSON) {
		if prev, ok := oldReviews[id]; !ok || prev != state {
			return true
		}
	}
	return false
}

// cachedReviewStates maps review ID to state from a raw PRReviews cache entry.
// Returns an empty set for empty or malformed JSON.
func cachedReviewStates(reviewsJSON string) map[int64]string {
	states := make(map[int64]string)
	if reviewsJSON == "" {
		return states
	}
	var reviews []ReviewJSON
	if err := json.Unmarshal([]byte(reviewsJSON), &reviews); err != nil {
		return states
	}
	for _, r := range reviews {
		states[r.ID] = r.State
	}
	return states
}

// cachedCommentIDs extracts the GitHub comment IDs from a raw PRComments cache
// entry. Returns an empty set for empty or malformed JSON.
func cachedCommentIDs(commentsJSON string) map[int64]struct{} {
	ids := make(map[int64]struct{})
	if commentsJSON == "" {
		return ids
	}
	var comments []*github.PullRequestComment
	if err := json.Unmarshal([]byte(commentsJSON), &comments); err != nil {
		return ids
	}
	for _, c := range comments {
		if c != nil {
			ids[c.GetID()] = struct{}{}
		}
	}
	return ids
}

type ListPluginsArgs struct{}
type ListPluginsReply struct {
	Plugins []config.Plugin `json:"plugins"`
}

func (h *RPCHandler) ListPlugins(args *ListPluginsArgs, reply *ListPluginsReply) error {
	reply.Plugins = config.C().Plugins
	return nil
}

// --- AI features ---
//
// AI features are registered in the ai package, switched on per feature in
// config ([[AIFeatures]]), and served here. Each keeps one stored result per
// PR, keyed by the head SHA plus a digest of the PR's discussion (the head SHA
// alone for a feature that reads only the code, see ai.KeyDigest). A client
// lists the features, asks for a run — which happens in the background, like a
// plugin rerun — and reads GetAIOutput again when a Server.AIOutputChanged
// notification says the run started or landed.

type ListAIFeaturesArgs struct{}

type ListAIFeaturesReply struct {
	// Features lists every registered feature, enabled or not, as config
	// currently sets it up.
	Features []ai.Info `json:"features"`
}

func (h *RPCHandler) ListAIFeatures(args *ListAIFeaturesArgs, reply *ListAIFeaturesReply) error {
	reply.Features = aiRunner.Registry().Describe(config.C())
	return nil
}

type RunAIFeatureArgs struct {
	Owner   string `json:"Owner"`
	Repo    string `json:"Repo"`
	Number  int    `json:"Number"`
	Feature string `json:"Feature"`
	// Force runs the feature even when its stored result already covers the
	// PR's current inputs.
	Force bool `json:"Force"`
}

type RunAIFeatureReply struct {
	// Okay is false when the feature can't run: unknown, or not enabled.
	Okay bool `json:"okay"`
	// Outcome is what happened: started, up-to-date, already-running,
	// disabled or unknown-feature.
	Outcome string `json:"outcome"`
	Message string `json:"message"`
	// Output is the feature's output right after the dispatch: "pending" when
	// a run started, the stored result when it was already up to date.
	Output *AIFeatureOutput `json:"output"`
}

// RunAIFeature asks for an AI feature to run for a PR and returns at once. A
// stored result that already covers the PR's current head SHA and discussion
// answers without a run unless Force is set; results arrive through
// GetAIOutput.
func (h *RPCHandler) RunAIFeature(args *RunAIFeatureArgs, reply *RunAIFeatureReply) error {
	trigger := ai.TriggerExplicit
	if args.Force {
		trigger = ai.TriggerRerun
	}
	outcome := aiRunner.Dispatch(aiJob(args.Owner, args.Repo, args.Number, args.Feature, trigger))
	reply.Outcome = string(outcome)

	feature, known := aiRunner.Registry().Get(args.Feature)
	switch outcome {
	case ai.OutcomeUnknown:
		reply.Message = fmt.Sprintf("There is no AI feature named %q", args.Feature)
		return nil
	case ai.OutcomeDisabled:
		reply.Message = fmt.Sprintf("%s is not enabled; turn it on with an [[AIFeatures]] entry in the config", feature.Name())
	case ai.OutcomeUpToDate:
		reply.Okay = true
		reply.Message = fmt.Sprintf("%s is already up to date for PR %d", feature.Name(), args.Number)
	case ai.OutcomeAlreadyRunning:
		reply.Okay = true
		reply.Message = fmt.Sprintf("%s is already running for PR %d", feature.Name(), args.Number)
	default:
		reply.Okay = true
		reply.Message = fmt.Sprintf("Running %s for PR %d", feature.Name(), args.Number)
	}
	if known {
		output, err := aiFeatureOutput(args.Owner, args.Repo, args.Number, feature)
		if err != nil {
			return err
		}
		reply.Output = &output
	}
	return nil
}

type GetAIOutputArgs struct {
	Owner  string `json:"Owner"`
	Repo   string `json:"Repo"`
	Number int    `json:"Number"`
	// Feature limits the reply to one feature, enabled or not. Empty returns
	// every enabled feature.
	Feature string `json:"Feature"`
}

type GetAIOutputReply struct {
	Output map[string]AIFeatureOutput `json:"output"`
}

// AIFeatureOutput is one AI feature's result for a PR as clients see it: the
// plugin response contract (body and annotations) plus the typed report, and
// enough about the result's key to say whether it still describes the PR.
type AIFeatureOutput struct {
	Feature string `json:"feature"`
	Name    string `json:"name"`
	// Status is "pending" while a run is in flight, "not-run" before the first
	// one, and otherwise the stored result's: success, error or
	// insufficient-input. A pending output still carries the previous result.
	Status      string         `json:"status"`
	Body        PluginBody     `json:"body"`
	Annotations []PRAnnotation `json:"annotations"`
	// Report and Outstanding are the feature's typed payload (see the ai
	// package; comments-addressed and feature-flags document their shapes);
	// null when absent.
	Report      json.RawMessage `json:"report"`
	Outstanding json.RawMessage `json:"outstanding"`
	// CoversSHA and CoversDigest are the inputs the stored result was computed
	// from, CurrentSHA and CurrentDigest the PR's inputs now. Stale is true
	// when a stored result no longer matches them.
	CoversSHA     string `json:"covers_sha"`
	CoversDigest  string `json:"covers_digest"`
	CurrentSHA    string `json:"current_sha"`
	CurrentDigest string `json:"current_digest"`
	Stale         bool   `json:"stale"`
	// Truncated is set when the result was computed from input cut to fit.
	Truncated bool `json:"truncated"`
	// UpdatedAt is when the stored result was written (RFC 3339), empty when
	// there is none.
	UpdatedAt string `json:"updated_at"`
	// Waiting is what auto-approve's decision is waiting for, which Body says
	// too: absent when it waits for nothing, and for every other feature.
	Waiting *AutoApproveWait `json:"waiting,omitempty"`
}

// GetAIOutput returns stored AI feature results for a PR. It is a pure read:
// it never starts a run, so a client can read it whenever a
// Server.AIOutputChanged notification names the PR.
func (h *RPCHandler) GetAIOutput(args *GetAIOutputArgs, reply *GetAIOutputReply) error {
	var features []ai.Feature
	if args.Feature != "" {
		f, ok := aiRunner.Registry().Get(args.Feature)
		if !ok {
			return fmt.Errorf("there is no AI feature named %q", args.Feature)
		}
		features = append(features, f)
	} else {
		cfg := config.C()
		for _, f := range aiRunner.Registry().Features() {
			if entry, _ := cfg.AIFeatureSettings(f.ID()); entry.Enabled {
				features = append(features, f)
			}
		}
	}

	reply.Output = make(map[string]AIFeatureOutput, len(features))
	for _, f := range features {
		output, err := aiFeatureOutput(args.Owner, args.Repo, args.Number, f)
		if err != nil {
			return err
		}
		reply.Output[f.ID()] = output
	}
	return nil
}

// aiFeatureOutput reads one feature's stored result for a PR and sets it
// against the PR's current inputs.
func aiFeatureOutput(owner, repo string, number int, f ai.Feature) (AIFeatureOutput, error) {
	out := AIFeatureOutput{
		Feature:     f.ID(),
		Name:        f.Name(),
		Status:      ai.StatusNotRun,
		Body:        PluginBody{BodyType: BodyTypeMarkdown},
		Annotations: []PRAnnotation{},
	}
	sha, digest := currentAIInputs(repo, number)
	out.CurrentSHA, out.CurrentDigest = sha, ai.KeyDigest(f, digest)

	stored, ok, err := config.C().DB.GetAIResult(owner, repo, number, f.ID())
	if err != nil {
		return out, fmt.Errorf("reading the stored %s result: %w", f.ID(), err)
	}
	if f.ID() == ai.AutoApproveID {
		out.CurrentDigest = autoApproveDigest(owner, repo, number)
		out.Waiting = autoApproveWait(owner, repo, number)
		// What was stored while no section held the PR says nothing about it
		// now that one does (storedAutoApprove).
		if stored.InputHash == ai.NoAutoApproveDigest && out.CurrentDigest != ai.NoAutoApproveDigest {
			ok = false
		}
	}
	if ok {
		parsed := ParsePluginOutput(stored.Result)
		doc := ai.DecodeDocument(stored.Result)
		out.Status = stored.Status
		out.Body = parsed.Body
		for _, a := range parsed.Annotations {
			out.Annotations = append(out.Annotations, PRAnnotation{PluginAnnotation: a, Source: AnnotationSourceAI, Feature: f.ID()})
		}
		out.Report = doc.Report
		if f.ID() == ai.AutoApproveID {
			if report, ok := storedVerdict(owner, repo, number, stored.Result); ok {
				if held, err := json.Marshal(report); err == nil {
					body := report.Body()
					out.Report, out.Body = held, PluginBody{BodyType: body.BodyType, BodyContent: body.BodyContent}
				}
			}
		}
		out.Outstanding = doc.Outstanding
		out.Truncated = doc.Truncated
		out.CoversSHA = stored.SHA
		out.CoversDigest = stored.InputHash
		out.Stale = stored.SHA != out.CurrentSHA || stored.InputHash != out.CurrentDigest
		if !stored.UpdatedAt.IsZero() {
			out.UpdatedAt = stored.UpdatedAt.Format(time.RFC3339)
		}
	}
	if out.Waiting != nil {
		out.Body = out.Waiting.body(out.Body)
	}
	if aiRunner.Running(owner, repo, number, f.ID()) {
		out.Status = ai.StatusPending
	}
	return out, nil
}

// --- Configuration ---
//
// Clients read and edit the server's TOML config (~/.config/codereviewserver.toml)
// through GetConfig and UpdateConfig. GetConfig also hands back the workflow
// type, filter and AI feature registries so a client can build its pickers from
// what this server actually supports rather than hard-coding them.

// ConfigView is the client-facing view of the configuration file. SleepDuration
// is expressed in minutes, matching the TOML field rather than the
// time.Duration the server keeps in memory.
type ConfigView struct {
	Repos                []string             `json:"Repos"`
	SleepDuration        int                  `json:"SleepDuration"`
	JiraDomain           string               `json:"JiraDomain"`
	GithubUsername       string               `json:"GithubUsername"`
	RepoLocation         string               `json:"RepoLocation"`
	AutoWorktree         bool                 `json:"AutoWorktree"`
	DesktopNotifications bool                 `json:"DesktopNotifications"`
	SectionPriority      map[string]int       `json:"SectionPriority"`
	SectionSorting       map[string]string    `json:"SectionSorting"`
	Workflows            []config.RawWorkflow `json:"Workflows"`
	Plugins              []config.Plugin      `json:"Plugins"`
	// AI and AIFeatures are the [AI] table and the [[AIFeatures]] entries the
	// file has. A feature a legacy root-level flag switches on has no entry
	// here; the ai_features registry in the reply says which.
	AI         config.AISettings  `json:"AI"`
	AIFeatures []config.AIFeature `json:"AIFeatures"`
}

// newConfigView builds the view from a loaded config, normalizing nil maps and
// slices to empty ones so JSON clients always see {} / [] instead of null.
func newConfigView(cfg config.Config) ConfigView {
	view := ConfigView{
		Repos:                cfg.Repos,
		SleepDuration:        int(cfg.SleepDuration.Minutes()),
		JiraDomain:           cfg.JiraDomain,
		GithubUsername:       cfg.GithubUsername,
		RepoLocation:         cfg.RepoLocation,
		AutoWorktree:         cfg.AutoWorktree,
		DesktopNotifications: cfg.DesktopNotifications,
		SectionPriority:      cfg.SectionPriority,
		SectionSorting:       cfg.SectionSorting,
		Workflows:            cfg.RawWorkflows,
		Plugins:              cfg.Plugins,
		AI:                   cfg.AI,
		AIFeatures:           cfg.AIFeatures,
	}
	if view.Repos == nil {
		view.Repos = []string{}
	}
	if view.SectionPriority == nil {
		view.SectionPriority = map[string]int{}
	}
	if view.SectionSorting == nil {
		view.SectionSorting = map[string]string{}
	}
	if view.Workflows == nil {
		view.Workflows = []config.RawWorkflow{}
	}
	if view.Plugins == nil {
		view.Plugins = []config.Plugin{}
	}
	if view.AIFeatures == nil {
		view.AIFeatures = []config.AIFeature{}
	}
	return view
}

// ConfigPayload is the shared body of the config replies, so GetConfig and
// UpdateConfig hand back the same shape and a client can render either one.
type ConfigPayload struct {
	Okay    bool       `json:"okay"`
	Message string     `json:"message"`
	Path    string     `json:"path"`
	Config  ConfigView `json:"config"`
	// UsingDefaults is true when no file exists at Path and the server is
	// running the built-in defaults. Saving any change writes the file, at
	// which point what a client shows becomes what is on disk.
	UsingDefaults bool                         `json:"using_defaults"`
	WorkflowTypes []workflows.WorkflowTypeInfo `json:"workflow_types"`
	Filters       []workflows.FilterInfo       `json:"filters"`
	// AIFeatureTypes lists the AI features an [[AIFeatures]] entry can name.
	AIFeatureTypes []ai.TypeInfo `json:"ai_features"`
}

func (p *ConfigPayload) populate(cfg config.Config) {
	p.Okay = true
	p.Config = newConfigView(cfg)
	p.UsingDefaults = cfg.UsingDefaults
	p.WorkflowTypes = workflows.WorkflowTypes()
	p.Filters = workflows.FilterTypes()
	p.AIFeatureTypes = aiRunner.Registry().Types(cfg)

	path, err := config.ConfigPath()
	if err != nil {
		slog.Error("Error resolving config path", "error", err)
	}
	p.Path = path
}

type GetConfigArgs struct{}
type GetConfigReply struct {
	ConfigPayload
}

// GetConfig returns the current configuration, re-read from disk so clients
// see edits made outside the server.
func (h *RPCHandler) GetConfig(args *GetConfigArgs, reply *GetConfigReply) error {
	reloadErr := config.Reload()
	if reloadErr != nil {
		// A config file that no longer parses shouldn't hide the running
		// configuration; report the problem and return what's in memory.
		slog.Error("Error reloading config", "error", reloadErr)
	}
	reply.populate(config.C())
	if reloadErr != nil {
		reply.Okay = false
		reply.Message = fmt.Sprintf("Showing the configuration currently in memory; reloading from disk failed: %v", reloadErr)
	}
	return nil
}

// UpdateConfigArgs is a partial update: every field is optional and a field
// left out (null) keeps whatever is on disk. Sending Workflows, Plugins or
// AIFeatures replaces the whole list, which is how a client removes or reorders
// entries, and sending AI replaces the whole [AI] table.
type UpdateConfigArgs struct {
	Repos                *[]string             `json:"Repos"`
	SleepDuration        *int                  `json:"SleepDuration"`
	JiraDomain           *string               `json:"JiraDomain"`
	GithubUsername       *string               `json:"GithubUsername"`
	RepoLocation         *string               `json:"RepoLocation"`
	AutoWorktree         *bool                 `json:"AutoWorktree"`
	DesktopNotifications *bool                 `json:"DesktopNotifications"`
	SectionPriority      *map[string]int       `json:"SectionPriority"`
	SectionSorting       *map[string]string    `json:"SectionSorting"`
	Workflows            *[]config.RawWorkflow `json:"Workflows"`
	Plugins              *[]config.Plugin      `json:"Plugins"`
	AI                   *config.AISettings    `json:"AI"`
	AIFeatures           *[]config.AIFeature   `json:"AIFeatures"`
}

// UpdateConfigReply carries the same body as GetConfig plus any validation
// problems. A rejected update is reported as okay=false with a populated
// errors list — not as an RPC error — so clients can attach each message to the
// field that caused it. The config in the reply is then the unchanged one still
// on disk.
type UpdateConfigReply struct {
	ConfigPayload
	Errors []config.ValidationError `json:"errors"`
}

// UpdateConfig validates a partial change against the configuration it would
// produce, writes the merged TOML file (keeping the previous contents in
// <path>.bak), and reloads the running config. Settings and keys the update
// doesn't mention are preserved; comments in the file are not.
//
// Nothing is written unless validation passes. The background workflow manager
// re-derives its workflows from the config at the top of each cycle, so a saved
// workflow change takes effect on the next sync. Plugins and AI features read
// the running config whenever they run, so a change to them applies to the
// next run.
func (h *RPCHandler) UpdateConfig(args *UpdateConfigArgs, reply *UpdateConfigReply) error {
	reply.Errors = []config.ValidationError{}

	update := config.Update{
		Repos:                normalizeRepos(args.Repos),
		SleepDuration:        args.SleepDuration,
		JiraDomain:           args.JiraDomain,
		GithubUsername:       args.GithubUsername,
		RepoLocation:         args.RepoLocation,
		AutoWorktree:         args.AutoWorktree,
		DesktopNotifications: args.DesktopNotifications,
		SectionPriority:      args.SectionPriority,
		SectionSorting:       args.SectionSorting,
		Workflows:            normalizeWorkflows(args.Workflows),
		Plugins:              normalizePlugins(args.Plugins),
		AI:                   normalizeAISettings(args.AI),
		AIFeatures:           normalizeAIFeatures(args.AIFeatures),
	}

	if update.IsEmpty() {
		reply.populate(config.C())
		reply.Message = "No changes requested"
		return nil
	}

	problems, err := config.Apply(update, validateConfig)
	if err != nil {
		slog.Error("Error applying config update", "error", err)
		return err
	}

	reply.populate(config.C())
	if len(problems) > 0 {
		reply.Okay = false
		reply.Errors = problems
		reply.Message = fmt.Sprintf("Configuration not saved: found %s", pluralize(len(problems), "problem", "problems"))
		return nil
	}
	// What a row says can depend on the config alone: whether its section turns
	// auto-approve on, and which checks run there by themselves.
	NoteReviewListMayHaveChanged()
	reply.Message = fmt.Sprintf("Configuration saved to %s", reply.Path)
	return nil
}

// validateConfig runs every part of validation: the root-level and
// always-required workflow fields owned by the config package, the workflow
// types and filters owned by the workflows package, and the AI feature IDs and
// modes owned by the ai package's registry.
func validateConfig(cfg *config.Config) []config.ValidationError {
	problems := config.Validate(cfg)
	problems = append(problems, workflows.ValidateWorkflows(cfg.RawWorkflows, cfg.Repos)...)
	problems = append(problems, workflows.ValidateRepoForges(cfg)...)
	return append(problems, aiRunner.Registry().Validate(cfg.AIFeatures)...)
}

func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

// normalizeRepos trims each entry and drops the blank ones, so a trailing empty
// line in a client's textarea doesn't become a validation error.
func normalizeRepos(repos *[]string) *[]string {
	if repos == nil {
		return nil
	}
	cleaned := trimList(*repos)
	return &cleaned
}

// normalizeWorkflows trims the string fields of each submitted workflow. Values
// arrive from text inputs, and a stray space in a section title would otherwise
// create a section distinct from the one the user meant.
func normalizeWorkflows(wfs *[]config.RawWorkflow) *[]config.RawWorkflow {
	if wfs == nil {
		return nil
	}
	cleaned := make([]config.RawWorkflow, 0, len(*wfs))
	for _, wf := range *wfs {
		wf.WorkflowType = strings.TrimSpace(wf.WorkflowType)
		wf.Name = strings.TrimSpace(wf.Name)
		wf.Owner = strings.TrimSpace(wf.Owner)
		wf.Repo = strings.TrimSpace(wf.Repo)
		wf.JiraEpic = strings.TrimSpace(wf.JiraEpic)
		wf.JiraEpics = trimList(wf.JiraEpics)
		wf.SectionTitle = strings.TrimSpace(wf.SectionTitle)
		wf.PRState = strings.TrimSpace(wf.PRState)
		wf.GithubUsername = strings.TrimSpace(wf.GithubUsername)
		wf.Repos = trimList(wf.Repos)
		wf.Filters = trimList(wf.Filters)
		wf.Teams = trimList(wf.Teams)
		wf.AlwaysRunPlugins = trimList(wf.AlwaysRunPlugins)
		wf.RankPrompt = strings.TrimSpace(wf.RankPrompt)
		wf.AutoApprovePlugins = trimList(wf.AutoApprovePlugins)
		wf.AutoApprovePrompt = strings.TrimSpace(wf.AutoApprovePrompt)
		cleaned = append(cleaned, wf)
	}
	return &cleaned
}

// normalizePlugins trims the string fields of each submitted plugin, as
// normalizeWorkflows does for workflows: a stray space in a name would key its
// results apart from the plugin's, and one in a command would fail to run.
func normalizePlugins(plugins *[]config.Plugin) *[]config.Plugin {
	if plugins == nil {
		return nil
	}
	cleaned := make([]config.Plugin, 0, len(*plugins))
	for _, p := range *plugins {
		p.Name = strings.TrimSpace(p.Name)
		p.Command = strings.TrimSpace(p.Command)
		p.Provider = strings.TrimSpace(p.Provider)
		p.Model = strings.TrimSpace(p.Model)
		cleaned = append(cleaned, p)
	}
	return &cleaned
}

// normalizeAISettings trims the [AI] defaults.
func normalizeAISettings(settings *config.AISettings) *config.AISettings {
	if settings == nil {
		return nil
	}
	cleaned := config.AISettings{
		DefaultProvider: strings.TrimSpace(settings.DefaultProvider),
		DefaultCommand:  strings.TrimSpace(settings.DefaultCommand),
		DefaultModel:    strings.TrimSpace(settings.DefaultModel),
	}
	return &cleaned
}

// normalizeAIFeatures trims the string fields of each submitted [[AIFeatures]]
// entry, keeping their order so validation problems still index what the
// client sent.
func normalizeAIFeatures(features *[]config.AIFeature) *[]config.AIFeature {
	if features == nil {
		return nil
	}
	cleaned := make([]config.AIFeature, 0, len(*features))
	for _, f := range *features {
		f.ID = strings.TrimSpace(f.ID)
		f.Mode = strings.TrimSpace(f.Mode)
		f.Provider = strings.TrimSpace(f.Provider)
		f.Command = strings.TrimSpace(f.Command)
		f.Model = strings.TrimSpace(f.Model)
		cleaned = append(cleaned, f)
	}
	return &cleaned
}

// trimList trims every entry of a string list and drops the ones left empty.
// Returns nil for an all-empty list so the field is omitted from the TOML file.
func trimList(values []string) []string {
	var cleaned []string
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	return cleaned
}

type GetRateLimitStatusArgs struct{}
type GetRateLimitStatusReply struct {
	Remaining        int    `json:"remaining"`
	Limit            int    `json:"limit"`
	ResetAt          string `json:"reset_at"`
	TotalRequests    int64  `json:"total_requests"`
	ThrottledCount   int64  `json:"throttled_count"`
	RateLimitedCount int64  `json:"rate_limited_count"`
}

func (h *RPCHandler) GetRateLimitStatus(args *GetRateLimitStatusArgs, reply *GetRateLimitStatusReply) error {
	status := git_tools.GetRateLimitStatus()
	reply.Remaining = status.Remaining
	reply.Limit = status.Limit
	reply.ResetAt = status.ResetAt.Format("2006-01-02 15:04:05 MST")
	reply.TotalRequests = status.TotalRequests
	reply.ThrottledCount = status.ThrottledCount
	reply.RateLimitedCount = status.RateLimitedCount
	return nil
}

// defaultRateLimitHistoryHours is the lookback used when a client asks for the
// history without naming a window.
const defaultRateLimitHistoryHours = 3.0

// maxRateLimitHistoryHours caps the lookback. A month of cycles is already far
// more than any chart can usefully draw, and the cap keeps a bad client
// parameter from pulling the whole table into memory.
const maxRateLimitHistoryHours = 24 * 30.0

type GetRateLimitHistoryArgs struct {
	// HoursBack is how far back to look. Zero or negative means the default.
	HoursBack float64 `json:"hours_back"`
}

// RateLimitHistoryPoint is one workflow cycle: what it spent, and what was left
// of the hourly budget when it finished.
type RateLimitHistoryPoint struct {
	RecordedAt     string `json:"recorded_at"`
	PRList         int64  `json:"pr_list"`
	PRSpecific     int64  `json:"pr_specific"`
	Comments       int64  `json:"comments"`
	IssueComments  int64  `json:"issue_comments"`
	CIStatus       int64  `json:"ci_status"`
	Diff           int64  `json:"diff"`
	Reviews        int64  `json:"reviews"`
	CombinedStatus int64  `json:"combined_status"`
	CheckRuns      int64  `json:"check_runs"`
	Commits        int64  `json:"commits"`
	ReviewThreads  int64  `json:"review_threads"`
	TeamReviews    int64  `json:"team_reviews"`
	Reactions      int64  `json:"reactions"`
	Total          int64  `json:"total"`
	// Remaining and Limit are -1 when the cycle recorded no usable budget
	// reading, so a client can leave a gap rather than plotting a zero.
	Remaining int    `json:"remaining"`
	Limit     int    `json:"limit"`
	ResetAt   string `json:"reset_at"`
	// GapMinutes is the wall-clock distance from the previous cycle in the
	// window, and CallsPerMinute is Total spread over it. Both are 0 for the
	// first point, which has no predecessor to measure against.
	GapMinutes     float64 `json:"gap_minutes"`
	CallsPerMinute float64 `json:"calls_per_minute"`

	// Mode is the kind of cycle — "polling", "full_refresh" or "webhook" (see
	// database.CycleMode*), empty for cycles from before it was recorded.
	Mode string `json:"mode"`
	// Requests, NotModified, SearchRequests and GraphQLRequests are what the
	// server sent GitHub since the previous cycle, counted on the wire — the
	// cycle's own calls, including those the per-type counts miss, plus
	// webhook deliveries' and the review view's in between. NotModified are
	// the Requests GitHub answered 304 and didn't charge for. RequestsPerMinute
	// is Requests spread over GapMinutes. All -1 for cycles from before they
	// were recorded.
	Requests          int64   `json:"requests"`
	NotModified       int64   `json:"not_modified"`
	SearchRequests    int64   `json:"search_requests"`
	GraphQLRequests   int64   `json:"graphql_requests"`
	RequestsPerMinute float64 `json:"requests_per_minute"`
	// WebhookDeliveries and WebhookAPICalls are the webhook deliveries applied
	// since the previous cycle and the API calls applying them took.
	WebhookDeliveries int64 `json:"webhook_deliveries"`
	WebhookAPICalls   int64 `json:"webhook_api_calls"`
	// GraphQLRemaining and GraphQLLimit are the GraphQL budget after the
	// cycle, -1 when unknown.
	GraphQLRemaining int `json:"graphql_remaining"`
	GraphQLLimit     int `json:"graphql_limit"`
}

type GetRateLimitHistoryReply struct {
	// HoursBack echoes the window actually used, after defaulting and clamping.
	HoursBack float64                 `json:"hours_back"`
	Since     string                  `json:"since"`
	Points    []RateLimitHistoryPoint `json:"points"`
}

// GetRateLimitHistory returns the per-cycle GitHub API spend and the rate limit
// budget left after each cycle, oldest first, for the requested lookback.
//
// The workflow manager writes one APICallStats row per completed cycle, so the
// resolution of this series is the configured sleep duration — there is no
// sampling here beyond what the cycles themselves record.
func (h *RPCHandler) GetRateLimitHistory(args *GetRateLimitHistoryArgs, reply *GetRateLimitHistoryReply) error {
	hours := defaultRateLimitHistoryHours
	if args != nil && args.HoursBack > 0 {
		hours = args.HoursBack
	}
	if hours > maxRateLimitHistoryHours {
		hours = maxRateLimitHistoryHours
	}

	since := time.Now().UTC().Add(-time.Duration(hours * float64(time.Hour)))
	rows, err := config.C().DB.GetAPICallStatsSince(since)
	if err != nil {
		return fmt.Errorf("reading API call stats: %w", err)
	}

	reply.HoursBack = hours
	reply.Since = since.Format(time.RFC3339)
	reply.Points = make([]RateLimitHistoryPoint, 0, len(rows))

	var prev time.Time
	for _, row := range rows {
		point := RateLimitHistoryPoint{
			RecordedAt:     row.RecordedAt.Format(time.RFC3339),
			PRList:         row.PRList,
			PRSpecific:     row.PRSpecific,
			Comments:       row.Comments,
			IssueComments:  row.IssueComments,
			CIStatus:       row.CIStatus,
			Diff:           row.Diff,
			Reviews:        row.Reviews,
			CombinedStatus: row.CombinedStatus,
			CheckRuns:      row.CheckRuns,
			Commits:        row.Commits,
			ReviewThreads:  row.ReviewThreads,
			TeamReviews:    row.TeamReviews,
			Reactions:      row.Reactions,
			Total:          row.Total,
			Remaining:      row.RateLimitRemaining,
			Limit:          row.RateLimitLimit,
			ResetAt:        row.RateLimitResetAt,

			Mode:              row.Mode,
			Requests:          row.Requests,
			NotModified:       row.NotModified,
			SearchRequests:    row.SearchRequests,
			GraphQLRequests:   row.GraphQLRequests,
			WebhookDeliveries: row.WebhookDeliveries,
			WebhookAPICalls:   row.WebhookAPICalls,
			GraphQLRemaining:  row.GraphQLRemaining,
			GraphQLLimit:      row.GraphQLLimit,
		}
		// A cycle that recorded no usable budget reading is reported as
		// unknown, not as an exhausted one: pre-migration rows already carry
		// -1, and a failed post-cycle lookup with nothing cached leaves 0.
		if point.Limit <= 0 {
			point.Remaining = -1
			point.Limit = -1
		}
		if point.GraphQLLimit <= 0 {
			point.GraphQLRemaining = -1
			point.GraphQLLimit = -1
		}
		if !prev.IsZero() && !row.RecordedAt.IsZero() {
			gap := row.RecordedAt.Sub(prev).Minutes()
			if gap > 0 {
				point.GapMinutes = gap
				point.CallsPerMinute = float64(row.Total) / gap
				if row.Requests >= 0 {
					point.RequestsPerMinute = float64(row.Requests) / gap
				}
			}
		}
		if !row.RecordedAt.IsZero() {
			prev = row.RecordedAt
		}
		reply.Points = append(reply.Points, point)
	}
	return nil
}

// getFileContentLocal reads a file at a given git ref from the local clone
// using "git show <ref>:<path>". Returns an error if the repo isn't cloned
// locally or the ref/path doesn't exist.
func getFileContentLocal(repo, ref, filePath string) (string, error) {
	repoPath, err := GetLocalRepoPath(repo)
	if err != nil {
		return "", err
	}
	// Check the repo directory actually exists before shelling out.
	if _, err := os.Stat(repoPath); err != nil {
		return "", fmt.Errorf("local repo not found at %s: %w", repoPath, err)
	}
	cmd := exec.Command("git", "-C", repoPath, "show", fmt.Sprintf("%s:%s", ref, filePath))
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git show %s:%s in %s failed: %w", ref, filePath, repoPath, err)
	}
	return string(out), nil
}

// GetLocalRepoPath returns the expected location of a local repository.
// It does NOT check if the directory actually exists.
func GetLocalRepoPath(repo string) (string, error) {
	repoLocation := config.C().RepoLocation
	if len(repoLocation) > 0 && repoLocation[:2] == "~/" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		repoLocation = fmt.Sprintf("%s/%s", home, repoLocation[2:])
	}

	repoPath := fmt.Sprintf("%s/%s", repoLocation, repo)
	// Clean path to remove double slashes if any
	return filepath.Clean(repoPath), nil
}

type GetHunkContextArgs struct {
	Owner    string `json:"Owner"`
	Repo     string `json:"Repo"`
	Number   int    `json:"Number"`
	Filename string `json:"Filename"` // File path within the repo
	Side     string `json:"Side"`     // "old" or "new" — which version of the file to read from
	// Anchor line number in the file (not the diff position).
	// For Direction "before": lines *above* this line are returned.
	// For Direction "after":  lines *below* this line are returned.
	AnchorLine int    `json:"AnchorLine"`
	Direction  string `json:"Direction"` // "before" or "after"
	Count      int    `json:"Count"`     // Number of extra lines to fetch (capped at 100)

	// Current hunk range — used to compute the updated hunk header after expansion.
	OrigStart  int    `json:"OrigStart"` // Current @@ -OrigStart,OrigLength
	OrigLength int    `json:"OrigLength"`
	NewStart   int    `json:"NewStart"` // Current @@ +NewStart,NewLength
	NewLength  int    `json:"NewLength"`
	HunkHeader string `json:"HunkHeader"` // Optional text after @@ (e.g. function name)
}

type GetHunkContextReply struct {
	Lines       []string `json:"lines"`        // The extra context lines
	StartLine   int      `json:"start_line"`   // 1-based line number of the first returned line
	EndLine     int      `json:"end_line"`     // 1-based line number of the last returned line
	RangeHeader string   `json:"range_header"` // Updated @@ -a,b +c,d @@ header for the expanded hunk
}

// GetHunkContext returns extra context lines before or after a hunk boundary,
// allowing clients to expand the visible context around a diff without visiting the full file.
func (h *RPCHandler) GetHunkContext(args *GetHunkContextArgs, reply *GetHunkContextReply) error {
	if args.Direction != "before" && args.Direction != "after" {
		return fmt.Errorf("Direction must be \"before\" or \"after\", got %q", args.Direction)
	}
	if args.Side != "old" && args.Side != "new" {
		return fmt.Errorf("Side must be \"old\" or \"new\", got %q", args.Side)
	}
	if args.AnchorLine < 1 {
		return fmt.Errorf("AnchorLine must be >= 1, got %d", args.AnchorLine)
	}

	// Determine the ref to use.
	// For "new" side, use the PR's head SHA; for "old" side, use the base SHA.
	// Both are cached in the DB from workflow/renderer fetches.
	headSHA, baseSHA, _ := config.C().DB.GetPullRequestSHAs(args.Number, args.Repo)

	var ref string
	if args.Side == "new" {
		ref = headSHA
	} else {
		ref = baseSHA
	}
	// Fall back to the forge's API only if the cached SHA is missing.
	f := forge.ForRepo(args.Owner, args.Repo)
	if ref == "" {
		pr, err := f.GetPR(context.Background(), args.Owner, args.Repo, args.Number)
		if err != nil {
			return fmt.Errorf("error fetching PR: %w", err)
		}
		if args.Side == "new" {
			ref = pr.GetHead().GetSHA()
		} else {
			ref = pr.GetBase().GetSHA()
		}
	}

	// Try reading from the local repo first via "git show <ref>:<path>".
	// Falls back to the forge's API only if the local repo isn't available.
	content, err := getFileContentLocal(args.Repo, ref, args.Filename)
	if err != nil {
		slog.Info("Local git show failed, falling back to the forge's API", "file", args.Filename, "forge", f.ID(), "error", err)
		content, err = f.FileContent(args.Owner, args.Repo, args.Filename, ref)
		if err != nil {
			slog.Error("Error fetching file content for hunk context", "file", args.Filename, "ref", ref, "error", err)
			return err
		}
	}

	*reply = hunkContext(content, args)
	return nil
}

// hunkContext is the rest of GetHunkContext once the file's content is read:
// up to Count lines (default 20, at most 100) above or below AnchorLine, and
// the hunk header grown to take them in. When the file has none that way it
// returns no lines and no header.
func hunkContext(content string, args *GetHunkContextArgs) GetHunkContextReply {
	count := args.Count
	if count <= 0 {
		count = 20
	}
	if count > 100 {
		count = 100
	}

	fileLines := splitFileLines(content)

	var startLine, endLine int // 1-based, inclusive
	if args.Direction == "before" {
		startLine, endLine = args.AnchorLine-count, args.AnchorLine-1
	} else { // "after"
		startLine, endLine = args.AnchorLine+1, args.AnchorLine+count
	}
	// Keep to the lines the file has. A "before" anchor can lie past the end
	// too, when the client's diff predates the head the file was read at.
	startLine = max(startLine, 1)
	endLine = min(endLine, len(fileLines))
	if startLine > endLine {
		return GetHunkContextReply{Lines: []string{}}
	}

	// Compute the updated hunk header reflecting the expansion.
	// The extra lines are context (unchanged), so they increase both orig and new lengths equally.
	extraCount := endLine - startLine + 1
	origStart := args.OrigStart
	origLength := args.OrigLength
	newStart := args.NewStart
	newLength := args.NewLength

	if args.Direction == "before" {
		// Expanding upward: the hunk now starts earlier, length grows.
		origStart -= extraCount
		origLength += extraCount
		newStart -= extraCount
		newLength += extraCount
	} else {
		// Expanding downward: start stays the same, length grows.
		origLength += extraCount
		newLength += extraCount
	}

	headerSuffix := ""
	if args.HunkHeader != "" {
		headerSuffix = " " + args.HunkHeader
	}
	return GetHunkContextReply{
		Lines:       fileLines[startLine-1 : endLine],
		StartLine:   startLine,
		EndLine:     endLine,
		RangeHeader: fmt.Sprintf("@@ -%d,%d +%d,%d @@%s", origStart, origLength, newStart, newLength, headerSuffix),
	}
}

// splitFileLines splits a file's content into its lines. The newline most
// files end in ends their last line; it doesn't start an empty one past it.
// An empty last line the file really has ("a\n\n") is kept.
func splitFileLines(content string) []string {
	if content == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}

type GetPluginOutputArgs struct {
	Owner  string `json:"Owner"`
	Repo   string `json:"Repo"`
	Number int    `json:"Number"`
}

type GetPluginOutputReply struct {
	Output map[string]PluginOutput `json:"output"`
}

// GetPluginOutput returns all stored plugin outputs for the given PR
func (h *RPCHandler) GetPluginOutput(args *GetPluginOutputArgs, reply *GetPluginOutputReply) error {
	results, err := config.C().DB.GetPluginResults(args.Owner, args.Repo, args.Number)
	if err != nil {
		slog.Error("Error fetching plugin results", "error", err)
		return err
	}

	// If no results are stored yet, make sure the plugins have at least been
	// triggered once for this PR.
	if len(results) == 0 {
		slog.Info("No plugin results found, triggering async run", "pr", args.Number)
		go func() {
			details, err := GetPRDetails(args.Owner, args.Repo, args.Number, false)
			if err != nil {
				slog.Error("Error fetching PR details for plugin trigger", "repo", args.Repo, "pr", args.Number, "error", err)
				return
			}
			ensurePostUpdateHooks(args.Owner, args.Repo, args.Number, details)
		}()
	}

	reply.Output = parsePluginOutputs(results)
	return nil
}

type RerunPluginsArgs struct {
	Owner   string   `json:"Owner"`
	Repo    string   `json:"Repo"`
	Number  int      `json:"Number"`
	Plugins []string `json:"Plugins"` // Optional: specific plugins to rerun. If empty, all plugins rerun.
}

type RerunPluginsReply struct {
	Okay    bool                    `json:"okay"`
	Message string                  `json:"message"`
	Output  map[string]PluginOutput `json:"output"`
}

// RerunPlugins forces reexecution of plugins for a given PR, bypassing SHA cache checks.
// If Plugins array is specified, only those plugins are rerun; otherwise all are rerun.
func (h *RPCHandler) RerunPlugins(args *RerunPluginsArgs, reply *RerunPluginsReply) error {
	// Clear plugin results to force rerun
	if len(args.Plugins) == 0 {
		// Clear all plugin results for this PR
		err := config.C().DB.DeletePluginResultsForPR(args.Owner, args.Repo, args.Number, "")
		if err != nil {
			slog.Error("Error clearing plugin results", "error", err)
			return err
		}
		notifyPluginOutputChanged(args.Owner, args.Repo, args.Number, "", "")
		go followCheck(args.Owner, args.Repo, args.Number, "", "")
		slog.Info("Cleared all plugin results for PR, triggering rerun", "repo", args.Repo, "pr", args.Number)
	} else {
		// Clear only specified plugin results
		for _, pluginName := range args.Plugins {
			err := config.C().DB.DeletePluginResultsForPR(args.Owner, args.Repo, args.Number, pluginName)
			if err != nil {
				slog.Error("Error clearing plugin result", "plugin", pluginName, "error", err)
				return err
			}
			notifyPluginOutputChanged(args.Owner, args.Repo, args.Number, pluginName, "")
			go followCheck(args.Owner, args.Repo, args.Number, pluginName, "")
		}
		slog.Info("Cleared specific plugin results for PR, triggering rerun", "repo", args.Repo, "pr", args.Number, "plugins", args.Plugins)
	}

	// Gather the plugin inputs and run them, all in the background: fetching
	// the details can reach GitHub on a cache miss, and the caller only needs
	// to know the rerun was accepted. Each result is announced with a
	// Server.PluginOutputChanged notification as it lands; GetPluginOutput
	// serves it.
	go func() {
		inputs, sha, err := pluginInputsFromCaches(args.Owner, args.Repo, args.Number)
		if err != nil {
			slog.Error("Error fetching PR details for plugin rerun", "repo", args.Repo, "pr", args.Number, "error", err)
			return
		}
		RunPluginsForce(args.Owner, args.Repo, args.Number, sha, inputs.diff, inputs.comments, inputs.metadata, inputs.branch, true, args.Plugins)
	}()

	reply.Okay = true
	if len(args.Plugins) == 0 {
		reply.Message = fmt.Sprintf("Rerunning all plugins for PR %d", args.Number)
	} else {
		reply.Message = fmt.Sprintf("Rerunning %d plugin(s) for PR %d", len(args.Plugins), args.Number)
	}

	// Return empty output for now (plugins running async)
	reply.Output = make(map[string]PluginOutput)
	return nil
}

// Seams for tests; production always points them at config.Reload and
// workflows.RunSection.
var (
	reloadConfigForRerun = config.Reload
	runSectionWorkflows  = workflows.RunSection
)

type RerunSectionArgs struct {
	Section string `json:"Section"`
}

type RerunSectionReply struct {
	Okay         bool   `json:"okay"`
	Section      string `json:"section"`
	WorkflowsRun int    `json:"workflows_run"`
	Added        int    `json:"added"`
	Updated      int    `json:"updated"`
	Deleted      int    `json:"deleted"`
	Skipped      int    `json:"skipped"`
}

// RerunSection runs the configured workflows for one section on demand without
// consulting workflow cycle history or advancing the background refresh timer.
func (h *RPCHandler) RerunSection(args *RerunSectionArgs, reply *RerunSectionReply) error {
	section := strings.TrimSpace(args.Section)
	if section == "" {
		return fmt.Errorf("section is required")
	}
	if err := reloadConfigForRerun(); err != nil {
		slog.Error("Error reloading config before section rerun", "section", section, "error", err)
	}
	res, err := runSectionWorkflows(section)
	if err != nil {
		// If the section run actually executed (partial failure after some
		// workflows wrote changes or pruned items), still rank and notify
		// subscribed clients so they don't miss those updates.
		if res.Section != "" {
			RankSection(section)
			NoteReviewListMayHaveChanged()
		}
		return err
	}
	RankSection(section)
	NoteReviewListMayHaveChanged()

	reply.Okay = true
	reply.Section = res.Section
	reply.WorkflowsRun = res.WorkflowsRun
	reply.Added = res.Added
	reply.Updated = res.Updated
	reply.Deleted = res.Deleted
	reply.Skipped = res.Skipped
	return nil
}
