package server

import (
	"context"
	"crs/ai"
	"crs/chat"
	"crs/config"
	"crs/database"
	"crs/internal/pluginkit"
	"crs/utils"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"crs/workflows"
)

// --- The built-in chat agent's tools ---
//
// The review chat's preferred agent is the server's own (chat.BuiltinBackend):
// the plugin kit's tool loop on an LLM API, run in the server. Running here,
// its tools reach what an agent installed on the machine can't: beside the
// PR's diff and checkout, which the kit's standard tools read, it can list
// the PR's plugins, read their output and run one again, read what the AI
// features found, and read and add to the reviewer's pending local comments.
// A comment it adds is the reviewer's to submit, edit or delete, like any
// other pending comment; a client showing the review hears of it as a
// Server.PRUpdated.
//
// The MCP server (mcp.go) offers the same tools to agents outside the server.

func init() {
	chat.RegisterProtocol(config.ChatProtocolBuiltin, func(id string, settings func() config.ChatBackendSettings) chat.Backend {
		return chat.NewBuiltinBackend(id, settings, chatReviewTools)
	})
}

// chatReviewTools are the server's tools the built-in chat agent gets for the
// chat's PR, beside the plugin kit's standard ones. None without a database.
func chatReviewTools(_ context.Context, pr chat.PRContext) []pluginkit.Tool {
	if config.C().DB == nil {
		return nil
	}
	c := toolPR{owner: pr.Owner, repo: pr.Repo, number: pr.Number, diff: pr.Diff,
		event: ChatLocalCommentEvent, actor: "The chat agent"}
	return []pluginkit.Tool{
		c.listPluginsTool(), c.pluginOutputTool(), c.runPluginTool(false),
		c.listAIFeaturesTool(), c.aiOutputTool(),
		c.listCommentsTool(), c.addCommentTool(),
	}
}

// toolPR is the PR an agent's tools are about. diff is its diff as a chat's
// turn started, which stands in when the cache has none.
type toolPR struct {
	owner, repo string
	number      int
	diff        string
	// event and actor say whose tools they are in the Server.PRUpdated that
	// announces what one wrote: its event, and how its summary starts.
	event, actor string
}

// ChatLocalCommentEvent is the event a Server.PRUpdated names when the chat's
// agent added a pending comment, and ChangeLocalComments what it changed.
const (
	ChatLocalCommentEvent = "chat.local_comment"
	ChangeLocalComments   = "local_comments"
)

// chatPluginWait is how long run_plugin waits for the plugin to answer before
// it leaves the agent to read the output later.
const chatPluginWait = 3 * time.Minute

// notifyLocalComments tells a client showing the PR that what is written
// locally on it changed: did says how, after who did it.
func (c toolPR) notifyLocalComments(did string) {
	NotifyPRChanged(workflows.PRChange{
		Key:     workflows.PRKey{Owner: c.owner, Repo: c.repo, Number: c.number},
		Event:   c.event,
		Changes: []string{ChangeLocalComments},
		HeadSHA: c.headSHA(),
		Summary: c.actor + " " + did,
	})
}

// headSHA is the PR's head as the caches have it; "" when they don't.
func (c toolPR) headSHA() string {
	sha, _, _ := config.C().DB.GetPullRequestSHAs(c.number, c.repo)
	return sha
}

// rawDiff is the PR's diff as GitHub sent it, the one comment positions count
// rows of: the cached one, else the turn's.
func (c toolPR) rawDiff() string {
	if raw, _, err := config.C().DB.GetPullRequest(c.number, c.repo); err == nil && strings.TrimSpace(raw) != "" {
		return raw
	}
	return c.diff
}

func argsOf[T any](args json.RawMessage) (T, error) {
	var v T
	if len(args) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(args, &v); err != nil {
		return v, fmt.Errorf("the arguments are not the object expected: %v", err)
	}
	return v, nil
}

// --- Plugins ---

// findPlugin is the configured plugin called name, matched without regard to
// case when no name matches exactly.
func findPlugin(name string) (config.Plugin, error) {
	name = strings.TrimSpace(name)
	plugins := config.C().Plugins
	for _, p := range plugins {
		if p.Name == name {
			return p, nil
		}
	}
	for _, p := range plugins {
		if strings.EqualFold(p.Name, name) {
			return p, nil
		}
	}
	names := make([]string, len(plugins))
	for i, p := range plugins {
		names[i] = p.Name
	}
	if len(names) == 0 {
		return config.Plugin{}, errors.New("the server has no plugins configured")
	}
	return config.Plugin{}, fmt.Errorf("there is no plugin named %q (the plugins: %s)", name, strings.Join(names, ", "))
}

// pluginStanding says where a plugin's stored result stands for the PR, on
// one line: its status, and whether it is for the PR's head.
func pluginStanding(row database.PluginResultRow, ok bool, head string) string {
	if !ok {
		return "not run yet"
	}
	status := row.Status
	switch status {
	case pluginStatusPending:
		status = "running"
		if ParsePluginOutput(row.Result).Intermediate() {
			status = "running a long job (the server polls it)"
		}
	case "deferred":
		status = "not run: it runs only when asked (run_plugin)"
	}
	if row.SHA != "" && head != "" && row.SHA != head {
		status += fmt.Sprintf(", for an older head (%s; the PR is at %s)", shortSHA(row.SHA), shortSHA(head))
	}
	if !row.UpdatedAt.IsZero() {
		status += ", updated " + row.UpdatedAt.UTC().Format("2006-01-02 15:04 UTC")
	}
	return status
}

func (c toolPR) listPluginsTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "list_plugins",
			Description: "List the plugins the reviewer has configured — checks, summaries, reviews by other tools that run on each PR — " +
				"with where each one's result for this PR stands: run or not, its status, whether it is for the PR's current head.",
		},
		Run: func(context.Context, json.RawMessage) (string, error) {
			plugins := config.C().Plugins
			if len(plugins) == 0 {
				return "The server has no plugins configured.", nil
			}
			rows, err := config.C().DB.GetPluginResultRows(c.owner, c.repo, c.number)
			if err != nil {
				return "", fmt.Errorf("reading the plugins' results: %v", err)
			}
			head := c.headSHA()
			var b strings.Builder
			fmt.Fprintf(&b, "The plugins, and their results for this PR (at %s):\n", shortSHA(head))
			for _, p := range plugins {
				row, ok := rows[p.Name]
				line := fmt.Sprintf("- %s: %s", p.Name, pluginStanding(row, ok, head))
				if ok && row.Status != pluginStatusPending {
					parsed := ParsePluginOutput(row.Result)
					if n := len(parsed.Annotations); n > 0 {
						line += fmt.Sprintf(" (%d annotations)", n)
					}
					if rating := pluginRating(row.Status, parsed); rating != nil {
						line += ", rates the PR " + rating.Rating
					}
				}
				b.WriteString(line + "\n")
			}
			return b.String(), nil
		},
	}
}

var pluginParameters = &pluginkit.Schema{
	Type: "OBJECT",
	Properties: map[string]*pluginkit.Schema{
		"plugin": {Type: "STRING", Description: "The plugin's name, as list_plugins gives it."},
	},
	Required: []string{"plugin"},
}

// pluginReport is a plugin's stored result for the PR as the agent reads it:
// where it stands, how it rates the PR, its body, then its annotations.
func (c toolPR) pluginReport(name string) (string, error) {
	row, ok, err := config.C().DB.GetPluginResultRow(c.owner, c.repo, c.number, name)
	if err != nil {
		return "", fmt.Errorf("reading %s's result: %v", name, err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n", name, pluginStanding(row, ok, c.headSHA()))
	if !ok {
		b.WriteString("\nIt has no output for this PR yet; run_plugin runs it.\n")
		return b.String(), nil
	}
	parsed := ParsePluginOutput(row.Result)
	body := strings.TrimSpace(parsed.Body.BodyContent)
	if row.Status == pluginStatusPending && !parsed.Intermediate() {
		b.WriteString("\nIt is still running; its output lands here when it finishes.\n")
		return b.String(), nil
	}
	if rating := pluginRating(row.Status, parsed); rating != nil {
		fmt.Fprintf(&b, "\nReadiness to approve without a full review, by its own checks: %s", rating.Rating)
		if rating.Notes != "" {
			b.WriteString(" — " + rating.Notes)
		}
		b.WriteString("\n")
	}
	if body == "" {
		body = "_No output._"
	}
	if parsed.Body.BodyType == BodyTypeHTML {
		b.WriteString("\nOutput (HTML):\n\n" + body + "\n")
	} else {
		b.WriteString("\nOutput:\n\n" + body + "\n")
	}
	writeAnnotations(&b, parsed.Annotations)
	return b.String(), nil
}

// writeAnnotations lists a result's annotations, by file and line.
func writeAnnotations(b *strings.Builder, annotations []PluginAnnotation) {
	if len(annotations) == 0 {
		return
	}
	sorted := slices.Clone(annotations)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Filename != sorted[j].Filename {
			return sorted[i].Filename < sorted[j].Filename
		}
		return sorted[i].Line < sorted[j].Line
	})
	b.WriteString("\nAnnotations:\n")
	for _, a := range sorted {
		severity := ""
		if a.Severity != "" {
			severity = " [" + a.Severity + "]"
		}
		fmt.Fprintf(b, "- %s:%d%s: %s\n", a.Filename, a.Line, severity, strings.TrimSpace(a.Content))
	}
}

func (c toolPR) pluginOutputTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name:        "get_plugin_output",
			Description: "Read a plugin's output for this PR: where it stands, what it reported, and its annotations on lines of the diff.",
			Parameters:  pluginParameters,
		},
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			in, err := argsOf[struct {
				Plugin string `json:"plugin"`
			}](args)
			if err != nil {
				return "", err
			}
			p, err := findPlugin(in.Plugin)
			if err != nil {
				return "", err
			}
			return c.pluginReport(p.Name)
		},
	}
}

// resultAtHead is run_plugin's answer when the plugin has a result at the
// PR's head already, which is when ok is true: results are kept per PR and
// head, so the agent reads that one rather than running the plugin again. A
// run still going there (a long job included) counts, unless its process was
// lost; a failed run, a deferred placeholder, a result for an older head or
// none at all doesn't, and the plugin runs. With rerun, neither does a result:
// only a run still going.
func (c toolPR) resultAtHead(name string, rerun bool) (report string, ok bool, err error) {
	row, found, err := config.C().DB.GetPluginResultRow(c.owner, c.repo, c.number, name)
	if err != nil {
		return "", false, fmt.Errorf("reading %s's result: %v", name, err)
	}
	head := c.headSHA()
	if !found || head == "" || row.SHA != head {
		return "", false, nil
	}
	var why string
	switch {
	case row.Status == pluginStatusSuccess && !rerun:
		why = fmt.Sprintf("%s already has a result at this head (%s), so it wasn't run again.", name, shortSHA(head))
	case row.Status == pluginStatusPending && !pendingRunLost(row):
		why = fmt.Sprintf("%s is already running at this head (%s), so it wasn't started again.", name, shortSHA(head))
	default:
		return "", false, nil
	}
	report, err = c.pluginReport(name)
	if err != nil {
		return "", false, err
	}
	return why + "\n\n" + report, true, nil
}

// runPluginTool runs a plugin on the PR. With offerRerun its caller can ask for
// one that has a result at the head to run again; the chat's agent can't.
func (c toolPR) runPluginTool(offerRerun bool) pluginkit.Tool {
	parameters := pluginParameters
	if offerRerun {
		parameters = &pluginkit.Schema{
			Type: "OBJECT",
			Properties: map[string]*pluginkit.Schema{
				"plugin": pluginParameters.Properties["plugin"],
				"rerun": {Type: "BOOLEAN", Description: "Run it again even though it has a result at this head, replacing that. " +
					"Only when a fresh run is asked for: a plugin may call a paid API."},
			},
			PropertyOrdering: []string{"plugin", "rerun"},
			Required:         pluginParameters.Required,
		}
	}
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "run_plugin",
			Description: fmt.Sprintf("Run a plugin on this PR at its current head and read its output. "+
				"Results are kept per head: a plugin that already has one at this head, or is running there, isn't run again, and you get what it has. "+
				"It waits up to %s for the plugin to answer; one still running then lands in get_plugin_output later.",
				chatPluginWait),
			Parameters: parameters,
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			in, err := argsOf[struct {
				Plugin string `json:"plugin"`
				Rerun  bool   `json:"rerun"`
			}](args)
			if err != nil {
				return "", err
			}
			p, err := findPlugin(in.Plugin)
			if err != nil {
				return "", err
			}
			if report, ok, err := c.resultAtHead(p.Name, offerRerun && in.Rerun); err != nil || ok {
				return report, err
			}
			// The run carries on whatever becomes of this call: a client
			// showing the plugin hears of its result as it lands.
			done := make(chan error, 1)
			go func() {
				inputs, sha, err := pluginInputsFromCaches(c.owner, c.repo, c.number)
				if err != nil {
					done <- fmt.Errorf("reading the PR for the plugin: %v", err)
					return
				}
				RunPluginsForce(c.owner, c.repo, c.number, sha, inputs.diff, inputs.comments, inputs.metadata, inputs.branch, true, []string{p.Name})
				done <- nil
			}()
			select {
			case err := <-done:
				if err != nil {
					return "", err
				}
			case <-time.After(chatPluginWait):
				return fmt.Sprintf("%s is still running after %s; its output will be in get_plugin_output once it lands.", p.Name, chatPluginWait), nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
			return c.pluginReport(p.Name)
		},
	}
}

// --- AI features ---

// findAIFeature is the registered AI feature with the ID id, else the one
// named so without regard to case.
func findAIFeature(id string) (ai.Feature, error) {
	id = strings.TrimSpace(id)
	registry := aiRunner.Registry()
	if f, ok := registry.Get(id); ok {
		return f, nil
	}
	var ids []string
	for _, f := range registry.Features() {
		if strings.EqualFold(f.Name(), id) || strings.EqualFold(f.ID(), id) {
			return f, nil
		}
		ids = append(ids, f.ID())
	}
	return nil, fmt.Errorf("there is no AI feature %q (the features: %s)", id, strings.Join(ids, ", "))
}

// aiStanding says where an AI feature's result stands, on one line.
func aiStanding(out AIFeatureOutput) string {
	status := out.Status
	switch out.Status {
	case ai.StatusPending:
		status = "running"
	case ai.StatusNotRun:
		status = "not run for this PR"
	}
	if out.Stale {
		status += ", out of date (the PR or its discussion moved on since)"
	}
	if out.UpdatedAt != "" {
		status += ", updated " + out.UpdatedAt
	}
	if out.Waiting != nil {
		status += ". " + out.Waiting.Reason
	}
	return status
}

func (c toolPR) listAIFeaturesTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "list_ai_features",
			Description: "List the server's AI features — analyses of a PR such as whether its comments were addressed, " +
				"which changes are behind feature flags, a diagram of the change, how easy it is to review — " +
				"with whether each is enabled and where its result for this PR stands.",
		},
		Run: func(context.Context, json.RawMessage) (string, error) {
			cfg := config.C()
			var b strings.Builder
			b.WriteString("The AI features, and their results for this PR:\n")
			for _, info := range aiRunner.Registry().Describe(cfg) {
				f, ok := aiRunner.Registry().Get(info.ID)
				if !ok {
					continue
				}
				out, err := aiFeatureOutput(c.owner, c.repo, c.number, f)
				if err != nil {
					return "", err
				}
				enabled := "enabled"
				if !info.Enabled {
					enabled = "not enabled"
				}
				fmt.Fprintf(&b, "- %s (%s), %s: %s\n", info.ID, info.Name, enabled, aiStanding(out))
				if d := strings.TrimSpace(info.Description); d != "" {
					fmt.Fprintf(&b, "  %s\n", strings.Join(strings.Fields(d), " "))
				}
			}
			return b.String(), nil
		},
	}
}

func (c toolPR) aiOutputTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name:        "get_ai_feature_output",
			Description: "Read what an AI feature found for this PR: where its result stands, its report, and its annotations on lines of the diff.",
			Parameters: &pluginkit.Schema{
				Type: "OBJECT",
				Properties: map[string]*pluginkit.Schema{
					"feature": {Type: "STRING", Description: "The feature's ID, as list_ai_features gives it."},
				},
				Required: []string{"feature"},
			},
		},
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			in, err := argsOf[struct {
				Feature string `json:"feature"`
			}](args)
			if err != nil {
				return "", err
			}
			f, err := findAIFeature(in.Feature)
			if err != nil {
				return "", err
			}
			out, err := aiFeatureOutput(c.owner, c.repo, c.number, f)
			if err != nil {
				return "", err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%s (%s): %s\n", f.Name(), f.ID(), aiStanding(out))
			body := strings.TrimSpace(out.Body.BodyContent)
			if out.Status == ai.StatusNotRun && body == "" {
				return b.String(), nil
			}
			switch {
			case body != "":
				b.WriteString("\nReport:\n\n" + body + "\n")
			case len(out.Report) > 0 && string(out.Report) != "null":
				b.WriteString("\nReport (JSON):\n\n" + string(out.Report) + "\n")
			default:
				b.WriteString("\n_No report._\n")
			}
			annotations := make([]PluginAnnotation, len(out.Annotations))
			for i, a := range out.Annotations {
				annotations[i] = a.PluginAnnotation
			}
			writeAnnotations(&b, annotations)
			return b.String(), nil
		},
	}
}

// --- Local comments ---

// diffRow is a row of a file's diff a comment can sit on: the line it shows,
// by its number on the side it is on.
type diffRow struct {
	line    int
	removed bool
}

// diffFileName is the name comments know a file of the diff by: its name after
// the PR, or the one it had when the PR deletes it.
func diffFileName(f *utils.DiffFile) string {
	if f.NewName == "" || f.Mode == utils.DELETED {
		return f.OrigName
	}
	return f.NewName
}

// diffRows reads a diff's rows, per file: each position (the row counted as
// clients and GitHub count it, eachDiffRow) and the line it shows, and the
// other way round, each head-side line's position.
func diffRows(raw string) (rows map[string]map[int]diffRow, headRows map[string]map[int]int, err error) {
	parsed, err := utils.Parse(raw)
	if err != nil {
		return nil, nil, err
	}
	rows, headRows = map[string]map[int]diffRow{}, map[string]map[int]int{}
	for _, f := range parsed.Files {
		name := diffFileName(f)
		if name == "" {
			continue
		}
		r, h := map[int]diffRow{}, map[int]int{}
		eachDiffRow(f, func(pos int, line *utils.DiffLine) {
			r[pos] = diffRow{line: line.Number, removed: line.Mode == utils.REMOVED}
			if line.Mode != utils.REMOVED && f.Mode != utils.DELETED {
				h[line.Number] = pos
			}
		})
		rows[name], headRows[name] = r, h
	}
	return rows, headRows, nil
}

func (c toolPR) listCommentsTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "list_local_comments",
			Description: "List the reviewer's pending review comments on this PR: the ones written in this dashboard (by them, or by you " +
				"with add_local_comment) that haven't been submitted to GitHub yet, each with the line it is on.",
		},
		Run: func(context.Context, json.RawMessage) (string, error) {
			comments, err := config.C().DB.GetLocalCommentsForPR(c.owner, c.repo, c.number)
			if err != nil {
				return "", fmt.Errorf("reading the pending comments: %v", err)
			}
			if len(comments) == 0 {
				return "There are no pending comments on this PR.", nil
			}
			rows, _, _ := diffRows(c.rawDiff())
			var b strings.Builder
			fmt.Fprintf(&b, "%d pending comment(s), not yet submitted:\n", len(comments))
			for _, cm := range comments {
				where := "on the PR"
				if cm.Filename != "" {
					where = cm.Filename
					if row, ok := rows[cm.Filename][int(cm.Position)]; ok && row.removed {
						where += fmt.Sprintf(" (removed line %d)", row.line)
					} else if ok {
						where += fmt.Sprintf(":%d", row.line)
					} else if cm.Position > 0 {
						where += fmt.Sprintf(" (row %d of its diff, which the diff no longer has)", cm.Position)
					}
				}
				if cm.ReplyToID != nil {
					where += fmt.Sprintf(", replying to comment %d", *cm.ReplyToID)
				}
				body := ""
				if cm.Body != nil {
					body = strings.TrimSpace(*cm.Body)
				}
				fmt.Fprintf(&b, "- #%d %s:\n  %s\n", cm.ID, where, strings.ReplaceAll(body, "\n", "\n  "))
			}
			return b.String(), nil
		},
	}
}

func (c toolPR) addCommentTool() pluginkit.Tool {
	return pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{
			Name: "add_local_comment",
			Description: "Add a pending review comment on a line of the PR's diff, for the reviewer to submit with their review " +
				"(they can edit or delete it first; nothing reaches GitHub until they submit). Add comments only when the reviewer asks for them. " +
				"The line is a line number as read_pr_diff shows it: an added or unchanged line of the file after the PR.",
			Parameters: &pluginkit.Schema{
				Type: "OBJECT",
				Properties: map[string]*pluginkit.Schema{
					"path": {Type: "STRING", Description: "The file, as list_pr_files gives it."},
					"line": {Type: "INTEGER", Description: "The line of the file after the PR that the comment is on; the diff must show it."},
					"body": {Type: "STRING", Description: "The comment, in GitHub-flavored Markdown, written as the reviewer would post it."},
				},
				PropertyOrdering: []string{"path", "line", "body"},
				Required:         []string{"path", "line", "body"},
			},
		},
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			in, err := argsOf[struct {
				Path string `json:"path"`
				Line int    `json:"line"`
				Body string `json:"body"`
			}](args)
			if err != nil {
				return "", err
			}
			path := strings.TrimPrefix(strings.TrimSpace(in.Path), "./")
			body := strings.TrimSpace(in.Body)
			if body == "" {
				return "", errors.New("the comment is empty")
			}
			_, headRows, err := diffRows(c.rawDiff())
			if err != nil {
				return "", fmt.Errorf("reading the PR's diff: %v", err)
			}
			lines, ok := headRows[path]
			if !ok {
				return "", fmt.Errorf("%s is not one of the files the PR changes (see list_pr_files)", path)
			}
			position, ok := lines[in.Line]
			if !ok {
				return "", fmt.Errorf("the diff doesn't show line %d of %s: comment on a line it shows (%s)", in.Line, path, lineRanges(lines))
			}
			comment, err := config.C().DB.InsertLocalComment(c.owner, c.repo, c.number, path, int64(position), &body, nil)
			if err != nil {
				return "", fmt.Errorf("storing the comment: %v", err)
			}
			c.notifyLocalComments(fmt.Sprintf("added a pending comment on %s:%d", path, in.Line))
			return fmt.Sprintf("Added pending comment #%d on %s:%d. The reviewer will see it in the diff, and it goes to GitHub only when they submit their review.",
				comment.ID, path, in.Line), nil
		},
	}
}

// lineRanges sums up the lines a file's diff shows: "lines 10-25, 60-80".
func lineRanges(lines map[int]int) string {
	numbers := make([]int, 0, len(lines))
	for n := range lines {
		numbers = append(numbers, n)
	}
	if len(numbers) == 0 {
		return "it shows none: the file's diff is only removals"
	}
	sort.Ints(numbers)
	var ranges []string
	start, prev := numbers[0], numbers[0]
	flush := func() {
		if start == prev {
			ranges = append(ranges, fmt.Sprint(start))
		} else {
			ranges = append(ranges, fmt.Sprintf("%d-%d", start, prev))
		}
	}
	for _, n := range numbers[1:] {
		if n == prev+1 {
			prev = n
			continue
		}
		flush()
		start, prev = n, n
	}
	flush()
	label := "lines "
	if len(numbers) == 1 {
		label = "line "
	}
	return label + strings.Join(ranges, ", ")
}
