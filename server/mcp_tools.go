package server

import (
	"cmp"
	"context"
	"crs/config"
	"crs/database"
	"crs/forge"
	"crs/internal/pluginkit"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// --- The MCP server's tools ---
//
// What an agent outside the server can do with a PR (mcp.go serves them): the
// tools the review chat's built-in agent has (chat_tools.go), each taking the
// PR it is about as an argument, since an MCP client isn't tied to one; and a
// few of its own, for the review list, the PR itself, and the reviewer's local
// comments, which it can also answer, edit and delete. What they write is
// written locally: none of them posts to the forge.

// MCPLocalCommentEvent is the event a Server.PRUpdated names when an MCP
// client changed what is written locally on a PR.
const MCPLocalCommentEvent = "mcp.local_comment"

// mcpTool is one tool as the MCP server lists it. What it does to its
// environment is said the way MCP's annotations do.
type mcpTool struct {
	pluginkit.Tool
	// readOnly says it changes nothing, additive that it only adds.
	readOnly, additive bool
}

// prParameter is the argument that says which PR a tool is about.
const prParameter = "pr"

const prParameterHelp = "The pull request: owner/repo#number, owner/repo/number or its URL."

// onPR makes a PR's tool one that takes the PR as an argument.
func onPR(tool func(c toolPR) pluginkit.Tool) pluginkit.Tool {
	t := tool(toolPR{})
	own := t.Parameters
	if own == nil {
		own = &pluginkit.Schema{}
	}
	t.Parameters = &pluginkit.Schema{
		Type:             "OBJECT",
		Properties:       map[string]*pluginkit.Schema{prParameter: {Type: "STRING", Description: prParameterHelp}},
		PropertyOrdering: append([]string{prParameter}, own.PropertyOrdering...),
		Required:         append([]string{prParameter}, own.Required...),
	}
	maps.Copy(t.Parameters.Properties, own.Properties)
	t.Run = func(ctx context.Context, args json.RawMessage) (string, error) {
		in, err := argsOf[struct {
			PR string `json:"pr"`
		}](args)
		if err != nil {
			return "", err
		}
		c, err := openToolPR(in.PR)
		if err != nil {
			return "", err
		}
		return tool(c).Run(ctx, args)
	}
	return t
}

// openToolPR finds the PR an MCP client named, under the names the dashboard
// has it by, fetching one the dashboard has never loaded.
func openToolPR(name string) (toolPR, error) {
	ref, err := forge.ParsePRRef(name)
	if err != nil {
		return toolPR{}, err
	}
	db := config.C().DB
	owner, repo, cached, err := db.FindPRNames(ref.Owner, ref.Repo, ref.Number)
	if err != nil {
		return toolPR{}, fmt.Errorf("looking up %s: %w", ref, err)
	}
	c := toolPR{owner: owner, repo: repo, number: ref.Number, event: MCPLocalCommentEvent, actor: "An MCP client"}
	diff, _, err := db.GetPullRequest(c.number, c.repo)
	if err != nil {
		return toolPR{}, fmt.Errorf("reading %s: %w", ref, err)
	}
	if !cached || diff == "" {
		if _, err := GetPRDetails(c.owner, c.repo, c.number, false); err != nil {
			return toolPR{}, fmt.Errorf("loading %s: %w", ref, err)
		}
	}
	return c, nil
}

// mcpTools are the tools the MCP server offers.
func mcpTools() []mcpTool {
	// The kit's diff tools read the diff they are made with; there is none
	// until a call names a PR.
	diffTool := func(i int) func(toolPR) pluginkit.Tool {
		return func(c toolPR) pluginkit.Tool {
			if c.number == 0 {
				return pluginkit.DiffTools("")[i]
			}
			return pluginkit.DiffTools(c.rawDiff())[i]
		}
	}
	return []mcpTool{
		{Tool: listReviewsTool(), readOnly: true},
		{Tool: onPR(toolPR.overviewTool), readOnly: true},
		{Tool: onPR(diffTool(0)), readOnly: true},
		{Tool: onPR(diffTool(1)), readOnly: true},
		{Tool: onPR(toolPR.syncTool), additive: true},

		{Tool: onPR(toolPR.listPluginsTool), readOnly: true},
		{Tool: onPR(toolPR.pluginOutputTool), readOnly: true},
		{Tool: onPR(func(c toolPR) pluginkit.Tool { return c.runPluginTool(true) }), additive: true},
		{Tool: onPR(toolPR.listAIFeaturesTool), readOnly: true},
		{Tool: onPR(toolPR.aiOutputTool), readOnly: true},

		{Tool: listLocalCommentsTool(), readOnly: true},
		{Tool: onPR(toolPR.addCommentTool), additive: true},
		{Tool: onPR(toolPR.replyTool), additive: true},
		{Tool: onPR(toolPR.editCommentTool)},
		{Tool: onPR(toolPR.deleteCommentTool)},
		{Tool: onPR(toolPR.setSummaryTool)},
	}
}

// --- The review list ---

func listReviewsTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "list_reviews",
			Description: "List the pull requests in the user's review dashboard, by section (\"needs my review\", \"my PRs\", ...), " +
				"in the order the dashboard shows them, with each one's state, CI and conflicts.",
			Parameters: &pluginkit.Schema{
				Type: "OBJECT",
				Properties: map[string]*pluginkit.Schema{
					"section": {Type: "STRING", Description: "Only this section, by name; omit for all of them."},
				},
			},
		},
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			in, err := argsOf[struct {
				Section string `json:"section"`
			}](args)
			if err != nil {
				return "", err
			}
			// Peek: reading the list here isn't a client showing it.
			var list GetReviewsReply
			if err := new(RPCHandler).GetAllReviews(&GetReviewsArgs{Peek: true}, &list); err != nil {
				return "", fmt.Errorf("reading the review list: %w", err)
			}
			return reviewListText(list.Items, strings.TrimSpace(in.Section))
		},
	}
}

// reviewListText is the review list, or one section of it, a line per PR.
func reviewListText(items []ReviewItem, only string) (string, error) {
	var sections []string
	bySection := map[string][]ReviewItem{}
	for _, item := range items {
		if bySection[item.Section] == nil {
			sections = append(sections, item.Section)
		}
		bySection[item.Section] = append(bySection[item.Section], item)
	}
	if only != "" {
		i := slices.IndexFunc(sections, func(s string) bool { return strings.EqualFold(s, only) })
		if i < 0 {
			return "", fmt.Errorf("no section %q holds a PR (the ones that do: %s)", only, cmp.Or(strings.Join(sections, ", "), "none"))
		}
		sections = sections[i : i+1]
	}
	if len(sections) == 0 {
		return "The review list is empty.\n", nil
	}
	var b strings.Builder
	for i, section := range sections {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "## %s (%d)\n\n", section, len(bySection[section]))
		for _, item := range bySection[section] {
			fmt.Fprintf(&b, "- %s/%s#%d: %s\n  %s\n", item.Owner, item.Repo, item.Number, item.Title, strings.Join(reviewItemFacts(item), "; "))
		}
	}
	return b.String(), nil
}

// reviewItemFacts is what a row of the review list says besides its title.
func reviewItemFacts(item ReviewItem) []string {
	var facts []string
	if item.Author != "" {
		facts = append(facts, "by @"+strings.TrimPrefix(item.Author, "@"))
	}
	if order := prStatusOrder(item); order < 4 {
		facts = append(facts, []string{"open", "draft", "merged", "closed"}[order])
	}
	if item.CIStatus != "" {
		ci := "CI " + item.CIStatus
		if len(item.CIFailedChecks) > 0 {
			ci += " (" + strings.Join(item.CIFailedChecks, ", ") + ")"
		}
		facts = append(facts, ci)
	}
	if item.MergeConflicts {
		facts = append(facts, "merge conflicts")
	}
	if item.CommentCount > 0 {
		facts = append(facts, fmt.Sprintf("%d comment(s)", item.CommentCount))
	}
	if item.ReviewEase != "" {
		facts = append(facts, "review ease: "+item.ReviewEase)
	}
	if item.Rank > 0 {
		facts = append(facts, fmt.Sprintf("ranked %d to review", item.Rank))
	}
	if a := item.AutoApprove; a != nil {
		if a.Verdict != "" {
			verdict := "auto-approve: " + a.Verdict
			if a.Stale {
				verdict += " (for an older head)"
			}
			facts = append(facts, verdict)
		}
		if a.Waiting != nil {
			facts = append(facts, "auto-approve is waiting: "+strings.TrimSuffix(a.Waiting.Reason, "."))
		}
	}
	return facts
}

// --- The PR ---

func (c toolPR) overviewTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "get_pr",
			Description: "Read a pull request as the dashboard has it: its description, state, CI, reviewers, commits, reviews, and " +
				"every comment and review thread on GitHub, with their IDs. Its diff is in read_pr_diff, and the comments not yet on GitHub in list_local_comments.",
		},
		Run: func(context.Context, json.RawMessage) (string, error) {
			details, err := GetPRDetails(c.owner, c.repo, c.number, false)
			if err != nil {
				return "", err
			}
			raw, err := config.C().DB.GetPRComments(c.number, c.repo)
			if err != nil {
				return "", fmt.Errorf("reading the PR's comments: %w", err)
			}
			local, err := c.localComments()
			if err != nil {
				return "", err
			}
			// One that says nothing isn't listed, either.
			local = slices.DeleteFunc(local, func(o database.LocalComment) bool { return strings.TrimSpace(bodyOf(o)) == "" })
			return c.overview(details, raw, len(local)), nil
		},
	}
}

// overview is the PR as text, local being how many comments on it are only
// here. What people wrote is indented under who wrote it, as
// WriteLocalReviews does, so it can't pass for the overview's own.
func (c toolPR) overview(details *PRDetails, rawComments string, local int) string {
	md := details.Metadata
	d := aiDiscussion(details, rawComments)
	var b strings.Builder
	fmt.Fprintf(&b, "# %s/%s#%d: %s\n", c.owner, c.repo, c.number, md.Title)
	if md.URL != "" {
		b.WriteString(md.URL + "\n")
	}
	state := md.State
	if md.Draft && state == "open" {
		state = "draft"
	}
	fmt.Fprintf(&b, "\nState: %s, by @%s, %s into %s, at %s\n", state, md.Author, md.HeadRef, md.BaseRef, cmp.Or(shortSHA(details.headSHA), "an unknown head"))
	if s := diffBreakdown(details.Diff); s != nil {
		fmt.Fprintf(&b, "Size: +%d -%d in %d code files, +%d -%d in %d test files\n",
			s.Code.Additions, s.Code.Deletions, s.Code.Files, s.Tests.Additions, s.Tests.Deletions, s.Tests.Files)
	}
	for _, f := range []struct {
		name   string
		values []string
	}{
		{"CI", append([]string{md.CIStatus}, md.CIFailures...)},
		{"Labels", md.Labels},
		{"Review requested from", append(slices.Clone(md.Reviewers), md.RequestedTeams...)},
		{"Approved by", md.ApprovedBy},
		{"Changes requested by", md.ChangesRequestedBy},
		{"Checkout", []string{md.WorktreePath}},
	} {
		if values := slices.DeleteFunc(slices.Clone(f.values), func(v string) bool { return v == "" }); len(values) > 0 {
			fmt.Fprintf(&b, "%s: %s\n", f.name, strings.Join(values, ", "))
		}
	}
	if local > 0 {
		fmt.Fprintf(&b, "Local comments, not on GitHub: %d (list_local_comments)\n", local)
	}

	b.WriteString("\n## Description\n\n")
	writeIndented(&b, "  ", cmp.Or(strings.TrimSpace(md.Body), "(none)"))

	fmt.Fprintf(&b, "\n## Commits (%d)\n\n", len(details.Commits))
	for _, commit := range details.Commits {
		subject, _, _ := strings.Cut(commit.Message, "\n")
		fmt.Fprintf(&b, "  %s %s\n", shortSHA(commit.SHA), subject)
	}

	said := func(who, body string, at time.Time) {
		fmt.Fprintf(&b, "\n%s, %s:\n", who, at.UTC().Format("2006-01-02 15:04 UTC"))
		writeIndented(&b, "  ", strings.TrimSpace(body))
	}
	if len(d.Reviews) > 0 {
		b.WriteString("\n## Reviews\n")
		for _, r := range d.Reviews {
			said(fmt.Sprintf("@%s %s", r.User, strings.ToLower(strings.ReplaceAll(r.State, "_", " "))), cmp.Or(r.Body, "(no text)"), r.SubmittedAt)
		}
	}
	if len(d.Conversation) > 0 {
		b.WriteString("\n## Conversation\n")
		for _, comment := range d.Conversation {
			said("@"+comment.Author, comment.Body, comment.CreatedAt)
		}
	}
	if len(d.Threads) > 0 {
		b.WriteString("\n## Review threads\n")
		for _, t := range d.Threads {
			where := t.Path
			if t.Line > 0 {
				where += fmt.Sprintf(":%d", t.Line)
			}
			if t.Outdated {
				where += " (outdated)"
			}
			if t.Resolved {
				where += " (resolved)"
			}
			fmt.Fprintf(&b, "\n### %s\n", where)
			for _, comment := range t.Comments {
				said(fmt.Sprintf("Comment %s, @%s", comment.ID, comment.Author), comment.Body, comment.CreatedAt)
			}
		}
	}
	return b.String()
}

func (c toolPR) syncTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "sync_pr",
			Description: "Fetch a pull request from GitHub again, for what the dashboard doesn't have yet: after pushing to it, say, " +
				"so that its diff, comments and plugins are for the new head. The plugins set to run on every push run on it.",
		},
		Run: func(context.Context, json.RawMessage) (string, error) {
			before := c.headSHA()
			var reply SyncPRReply
			if err := new(RPCHandler).SyncPR(&SyncPRArgs{Owner: c.owner, Repo: c.repo, Number: c.number, OmitContent: true}, &reply); err != nil {
				return "", err
			}
			head := c.headSHA()
			switch {
			case head != before:
				return fmt.Sprintf("Synced: the PR moved from %s to %s.", cmp.Or(shortSHA(before), "no known head"), shortSHA(head)), nil
			case reply.Updated:
				return fmt.Sprintf("Synced: new comments or reviews, and still at %s.", shortSHA(head)), nil
			}
			return fmt.Sprintf("Synced: nothing new, and still at %s.", shortSHA(head)), nil
		},
	}
}

// --- Local comments ---

// listLocalCommentsTool is `crs -local-comments` as a tool. The chat agent's
// tool of the same name lists one PR's comments without their threads.
func listLocalCommentsTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "list_local_comments",
			Description: "Read the review the user wrote in the dashboard and hasn't sent to GitHub: pending comments and replies, each with its ID, " +
				"file, line, the diff around it and the GitHub thread it answers, and the review summary. " +
				"It is the user's review of the PR, kept on this machine: don't repeat it on GitHub unless they ask.",
			Parameters: &pluginkit.Schema{
				Type: "OBJECT",
				Properties: map[string]*pluginkit.Schema{
					prParameter: {Type: "STRING", Description: prParameterHelp + " Omit for every PR that has local comments."},
				},
			},
		},
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			in, err := argsOf[struct {
				PR string `json:"pr"`
			}](args)
			if err != nil {
				return "", err
			}
			var only *forge.PRRef
			if strings.TrimSpace(in.PR) != "" {
				ref, err := forge.ParsePRRef(in.PR)
				if err != nil {
					return "", err
				}
				only = &ref
			}
			reviews, err := LocalReviews(only)
			if err != nil {
				return "", err
			}
			if len(reviews) == 0 {
				return NoLocalReviews(only), nil
			}
			var b strings.Builder
			err = WriteLocalReviews(&b, reviews)
			return b.String(), err
		},
	}
}

// localComments are the PR's local comments, as LocalReviews finds them:
// stored under the names the client that wrote each had for the PR, which may
// be in another case than the PR is cached under.
func (c toolPR) localComments() ([]database.LocalComment, error) {
	all, err := config.C().DB.GetAllLocalComments()
	if err != nil {
		return nil, fmt.Errorf("reading the pending comments: %w", err)
	}
	key := makePRLookupKey(c.owner, c.repo, c.number)
	return slices.DeleteFunc(all, func(o database.LocalComment) bool { return makePRLookupKey(o.Owner, o.Repo, o.Number) != key }), nil
}

// localComment is the PR's local comment id, with the others on the PR.
func (c toolPR) localComment(id int64) (comment database.LocalComment, all []database.LocalComment, ok bool, err error) {
	all, err = c.localComments()
	if err != nil {
		return comment, nil, false, err
	}
	if i := slices.IndexFunc(all, func(o database.LocalComment) bool { return o.ID == id }); i >= 0 {
		return all[i], all, true, nil
	}
	return comment, all, false, nil
}

func errNoLocalComment(id int64) error {
	return fmt.Errorf("the PR has no local comment %d (see list_local_comments); one on GitHub can't be changed from here", id)
}

// quoted is text a tool replaced or deleted, for its caller to put back.
func quoted(text string) string {
	var b strings.Builder
	writeIndented(&b, "  ", cmp.Or(strings.TrimSpace(text), "(nothing)"))
	return b.String()
}

func bodyOf(c database.LocalComment) string {
	if c.Body == nil {
		return ""
	}
	return *c.Body
}

type commentArgs struct {
	ID   int64  `json:"comment_id"`
	Body string `json:"body"`
}

func commentParameters(idHelp, bodyHelp string) *pluginkit.Schema {
	s := &pluginkit.Schema{
		Type:             "OBJECT",
		Properties:       map[string]*pluginkit.Schema{"comment_id": {Type: "INTEGER", Description: idHelp}},
		PropertyOrdering: []string{"comment_id"},
		Required:         []string{"comment_id"},
	}
	if bodyHelp != "" {
		s.Properties["body"] = &pluginkit.Schema{Type: "STRING", Description: bodyHelp}
		s.PropertyOrdering = append(s.PropertyOrdering, "body")
		s.Required = append(s.Required, "body")
	}
	return s
}

func (c toolPR) replyTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "reply_to_comment",
			Description: "Add a pending reply in a review thread: to a local comment, or to one on GitHub. It stays on this machine until the user " +
				"submits their review, which posts it under their name (they can edit or delete it first). Reply only when the user asks for it.",
			Parameters: commentParameters("The comment to reply to: a local one's ID from list_local_comments, or a review thread's from get_pr.",
				"The reply, in GitHub-flavored Markdown."),
		},
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			in, err := argsOf[commentArgs](args)
			if err != nil {
				return "", err
			}
			body := strings.TrimSpace(in.Body)
			if body == "" {
				return "", errors.New("the reply is empty")
			}
			db := config.C().DB
			// A reply sits on the row its thread is on, in the diff that row
			// was counted in, and under the names a local thread is stored
			// under: a client submits what is stored under one spelling.
			parent, _, ok, err := c.localComment(in.ID)
			if err != nil {
				return "", err
			}
			var reply database.LocalComment
			if ok {
				reply, err = db.InsertLocalCommentAt(parent.Owner, parent.Repo, parent.Number, parent.Filename, parent.Position, &body, &in.ID, parent.HeadSHA)
			} else {
				published, perr := publishedThreads(db, forge.PRRef{Owner: c.owner, Repo: c.repo, Number: c.number})
				if perr != nil {
					return "", perr
				}
				thread := published[in.ID]
				if len(thread) == 0 {
					return "", fmt.Errorf("the PR has no comment %d (see get_pr and list_local_comments)", in.ID)
				}
				root := thread[0]
				if root.GetPath() == "" {
					return "", fmt.Errorf("comment %d is in the PR's conversation, not a review thread, and GitHub takes no replies there", in.ID)
				}
				reply, err = db.InsertLocalComment(c.owner, c.repo, c.number, root.GetPath(), int64(root.GetPosition()), &body, &in.ID)
			}
			if err != nil {
				return "", fmt.Errorf("storing the reply: %w", err)
			}
			where := cmp.Or(reply.Filename, "the PR")
			c.notifyLocalComments("added a pending reply on " + where)
			return fmt.Sprintf("Added pending reply #%d to comment %d, on %s. It goes to GitHub only when the user submits their review.", reply.ID, in.ID, where), nil
		},
	}
}

func (c toolPR) editCommentTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "edit_local_comment",
			Description: "Replace the text of a pending comment or reply that isn't on GitHub yet. " +
				"The user may have written it: edit only your own, or one they ask you to.",
			Parameters: commentParameters("The local comment's ID, from list_local_comments.", "Its new text, in GitHub-flavored Markdown."),
		},
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			in, err := argsOf[commentArgs](args)
			if err != nil {
				return "", err
			}
			body := strings.TrimSpace(in.Body)
			if body == "" {
				return "", errors.New("the new text is empty; delete_local_comment deletes a comment")
			}
			comment, _, ok, err := c.localComment(in.ID)
			if err != nil {
				return "", err
			}
			if !ok {
				return "", errNoLocalComment(in.ID)
			}
			if err := config.C().DB.UpdateLocalComment(in.ID, body); err != nil {
				return "", fmt.Errorf("storing the comment: %w", err)
			}
			c.notifyLocalComments(fmt.Sprintf("edited pending comment %d", in.ID))
			return fmt.Sprintf("Edited pending comment #%d. It said:\n\n%s", in.ID, quoted(bodyOf(comment))), nil
		},
	}
}

func (c toolPR) deleteCommentTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "delete_local_comment",
			Description: "Delete a pending comment or reply that isn't on GitHub yet. " +
				"The user may have written it: delete only your own, or one they ask you to. Having addressed a comment is no reason to.",
			Parameters: commentParameters("The local comment's ID, from list_local_comments.", ""),
		},
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			in, err := argsOf[commentArgs](args)
			if err != nil {
				return "", err
			}
			comment, all, ok, err := c.localComment(in.ID)
			if err != nil {
				return "", err
			}
			if !ok {
				return "", errNoLocalComment(in.ID)
			}
			// A reply left behind would name a comment nothing has, and fail
			// when the review is submitted.
			for _, o := range all {
				if o.ReplyToID != nil && *o.ReplyToID == in.ID {
					return "", fmt.Errorf("local comment %d replies to it: delete that one first", o.ID)
				}
			}
			if err := config.C().DB.DeleteLocalComment(in.ID); err != nil {
				return "", fmt.Errorf("deleting the comment: %w", err)
			}
			c.notifyLocalComments(fmt.Sprintf("deleted pending comment %d", in.ID))
			return fmt.Sprintf("Deleted pending comment #%d. It said:\n\n%s", in.ID, quoted(bodyOf(comment))), nil
		},
	}
}

func (c toolPR) setSummaryTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "set_review_summary",
			Description: "Set the review summary saved for a PR, the text the user's review will open with when they submit it. " +
				"It replaces what is there, which the user may have written (list_local_comments shows it): set it only when they ask.",
			Parameters: &pluginkit.Schema{
				Type: "OBJECT",
				Properties: map[string]*pluginkit.Schema{
					"body": {Type: "STRING", Description: "The summary, in GitHub-flavored Markdown; empty clears it."},
				},
				Required: []string{"body"},
			},
		},
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			in, err := argsOf[commentArgs](args)
			if err != nil {
				return "", err
			}
			db := config.C().DB
			saved, err := db.GetAllFeedback()
			if err != nil {
				return "", fmt.Errorf("reading the review summary: %w", err)
			}
			// It replaces the one there is where that is stored, as with the
			// comments (localComments), rather than adding another beside it.
			key := makePRLookupKey(c.owner, c.repo, c.number)
			saved = slices.DeleteFunc(saved, func(f database.Feedback) bool { return makePRLookupKey(f.Owner, f.Repo, f.Number) != key })
			var before []string
			for _, f := range saved {
				if !slices.Contains(before, f.Body) {
					before = append(before, f.Body)
				}
			}
			if len(saved) == 0 {
				saved = []database.Feedback{{Owner: c.owner, Repo: c.repo, Number: c.number}}
			}
			body := strings.TrimSpace(in.Body)
			for _, f := range saved {
				if err := db.InsertFeedback(f.Owner, f.Repo, f.Number, &body); err != nil {
					return "", fmt.Errorf("storing the review summary: %w", err)
				}
			}
			c.notifyLocalComments("changed the review summary")
			return "Saved the review summary. Before, it said:\n\n" + quoted(strings.Join(before, "\n\n")), nil
		},
	}
}
