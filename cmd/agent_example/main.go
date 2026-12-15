// agent_example is the worked example of the plugin kit's agent harness
// (pluginkit.Agent): an agentic check that needs an LLM API key and nothing
// else — no Claude Code, no other CLI agent. It checks a PR's impact, which
// a diff alone can't show: the model reads the PR's diff, then follows what it
// changes into the rest of the checkout with the standard tools (the callers
// of a changed function, the tests around it, the history of a file), and
// submits the places the PR is likely to break, each anchored to a line it
// adds. Then it asks the decisions API the server is configured with how
// likely the PR is to break something, as a calibrated probability.
//
// It emits the response contract (docs/plugins.md): a markdown report, plus
// an annotation on each finding.
package main

import (
	"context"
	"crs/cmd/internal/pluginkit"
	"crs/decisions"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const (
	// runTimeout keeps the run inside the server's five-minute plugin
	// timeout, with room to write the report.
	runTimeout = 4*time.Minute + 15*time.Second
	// decideTimeout bounds the decision after the agent is done; the agent
	// stops this much short of the run's deadline to leave it the time.
	decideTimeout = 30 * time.Second

	automaticTurns = 15
	requestedTurns = 30

	// inlineDiffBytes is the largest diff put in the prompt whole; a larger
	// one is read with read_pr_diff.
	inlineDiffBytes = 60000
	maxFindings     = 10

	submitTool  = "submit_impact"
	breaksKey   = "breaks_something"
	breaksQuest = "Going by this review of a pull request, is the pull request likely to break code, tests or behavior that depend on what it changes?"
)

const system = `You are a senior engineer checking the impact of a pull request: what else in
the codebase depends on what it changes, and whether the PR keeps those
dependents working. The diff alone doesn't show that; the tools let you read
the repository, search it, and look at its history. Investigate before you
judge, then submit with the submit_impact tool. Only that call is read as your
answer.`

func main() {
	diff := flag.String("diff", "", "PR diff content")
	headersJSON := flag.String("headers", "", "PR metadata JSON")
	flag.String("owner", "", "PR owner")
	flag.String("repo", "", "PR repo")
	flag.Int("number", 0, "PR number")
	flag.String("comments", "", "PR comments JSON")
	flag.String("branch", "", "PR head branch name")
	verbose := flag.Bool("verbose", false, "log each turn and tool call to stderr")
	callType := pluginkit.RegisterCallTypeFlag()
	flag.Parse()

	var metadata pluginkit.PRMetadata
	if *headersJSON != "" {
		if err := json.Unmarshal([]byte(*headersJSON), &metadata); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to parse headers: %v\n", err)
		}
	}
	if *diff == "" {
		fmt.Println("Error: No diff provided (set IncludeDiff = true)")
		os.Exit(1)
	}
	model, err := pluginkit.ModelFromEnv()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
	// The decisions API is optional: without one the report just leaves the
	// probability out.
	decider, err := pluginkit.DecisionsFromEnv()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: no decisions API, so no breakage probability: %v\n", err)
		decider = nil
	}
	// Without a checkout the agent still has the diff tools.
	workspace, err := pluginkit.WorkspaceFor(metadata)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v; reviewing the diff alone\n", err)
		workspace = nil
	}

	in := input{diff: *diff, metadata: metadata, workspace: workspace, turns: automaticTurns}
	if callType().Requested() {
		// Someone asked for this run: spend more on it.
		in.turns = requestedTurns
	}
	if *verbose {
		in.log = os.Stderr
	}

	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	response, err := check(ctx, model, model.String(), decider, in)
	if err != nil {
		fmt.Printf("Error calling %s: %v\n", model, err)
		os.Exit(1)
	}
	if err := pluginkit.EncodeResponse(os.Stdout, response); err != nil {
		fmt.Printf("Error encoding plugin response: %v\n", err)
		os.Exit(1)
	}
}

// input is what a check looks at.
type input struct {
	diff      string
	metadata  pluginkit.PRMetadata
	workspace *pluginkit.Workspace // nil without a checkout
	turns     int
	log       io.Writer
}

type finding struct {
	Filename string `json:"filename"`
	Line     int    `json:"line"`
	Severity string `json:"severity"`
	Content  string `json:"content"`
	Evidence string `json:"evidence"`
}

type answer struct {
	Summary  string    `json:"summary"`
	Findings []finding `json:"findings"`
}

func submitSchema() pluginkit.ChatTool {
	return pluginkit.ChatTool{
		Name:        submitTool,
		Description: "Submit the impact review. Call it once, when you are done; an empty findings list is a valid answer.",
		Parameters: &pluginkit.Schema{
			Type: "OBJECT",
			Properties: map[string]*pluginkit.Schema{
				"summary": {Type: "STRING", Description: "A short markdown summary: what the PR changes that others depend on, and what you checked."},
				"findings": {
					Type:        "ARRAY",
					Description: fmt.Sprintf("Places the PR is likely to break something, at most %d, worst first.", maxFindings),
					Items: &pluginkit.Schema{
						Type: "OBJECT",
						Properties: map[string]*pluginkit.Schema{
							"filename": {Type: "STRING", Description: "A file the PR changes, copied exactly from list_pr_files."},
							"line":     {Type: "INTEGER", Description: "The number read_pr_diff shows beside a line the PR adds."},
							"severity": {Type: "STRING", Enum: []string{pluginkit.SeverityInfo, pluginkit.SeverityWarning, pluginkit.SeverityError}},
							"content":  {Type: "STRING", Description: "What breaks and why, in one or two sentences."},
							"evidence": {Type: "STRING", Description: "Where you saw it: the dependent's file:line, a test, a commit."},
						},
						PropertyOrdering: []string{"filename", "line", "severity", "content", "evidence"},
						Required:         []string{"filename", "line", "severity", "content", "evidence"},
					},
				},
			},
			PropertyOrdering: []string{"summary", "findings"},
			Required:         []string{"summary", "findings"},
		},
	}
}

func (in input) prompt() string {
	var b strings.Builder
	b.WriteString("## Pull request\n\n")
	b.WriteString(in.metadata.Context())
	if in.workspace != nil {
		b.WriteString("\n" + in.workspace.Describe() + "\n")
	} else {
		b.WriteString("\nThere is no checkout of the repository: only the diff tools are available.\n")
	}
	if len(in.diff) <= inlineDiffBytes {
		rendered, files := pluginkit.PromptDiff(in.diff)
		fmt.Fprintf(&b, "\n## Files\n\n%s\n\n## Diff\n\n%s\n\n%s\n", files, rendered, pluginkit.DiffLegend)
	} else {
		b.WriteString("\nThe diff is too large to show here: list its files with list_pr_files and read it with read_pr_diff.\n")
	}
	fmt.Fprintf(&b, `
## Instructions

1. Find what the PR changes that other code relies on: signatures, return
   values, error behavior, defaults, config keys, schemas, wire formats.
2. For each, find the dependents in the repository (search_code, find_files,
   read_file) and check whether they still work: were they updated, or do
   they now get something they don't expect? Look at the tests too.
3. Submit the places the PR is likely to break something. Anchor each to the
   line the PR adds that causes it, and say where the breakage shows.
   Only lines marked "+" can be anchored. Don't report style, naming or
   anything you didn't confirm in the code; an empty list is a fine answer
   for a PR whose dependents are all in order.

At most %d findings. severity: %s for a risk worth a look, %s for a likely
break, %s for a certain one.
`, maxFindings, pluginkit.SeverityInfo, pluginkit.SeverityWarning, pluginkit.SeverityError)
	return b.String()
}

// accept checks each finding is anchored to a line the PR adds, sending the
// rest back to be fixed, or on the last turn dropping them.
func (in input) accept(headLines map[string]map[int]pluginkit.HeadLine) func(*answer, bool) error {
	return func(a *answer, last bool) error {
		var kept []finding
		var problems []string
		for i, f := range a.Findings {
			f.Filename = strings.TrimPrefix(strings.TrimSpace(f.Filename), "./")
			if line, ok := headLines[f.Filename][f.Line]; len(headLines) > 0 && (!ok || !line.Added) {
				problems = append(problems, fmt.Sprintf("finding %d: %s:%d is not a line the PR adds", i+1, f.Filename, f.Line))
				continue
			}
			kept = append(kept, f)
		}
		if len(kept) > maxFindings {
			kept = kept[:maxFindings]
		}
		if len(problems) > 0 && !last {
			return errors.New(strings.Join(problems, "; ") + ". Anchor each finding to a line marked \"+\" in read_pr_diff, or drop it")
		}
		a.Findings = kept
		return nil
	}
}

// check runs the agent, then the decision, and builds the response.
func check(ctx context.Context, model pluginkit.ChatModel, modelName string, decider decisions.Client, in input) (pluginkit.Response, error) {
	tools := pluginkit.StandardTools(pluginkit.ToolOptions{Workspace: in.workspace, Diff: in.diff})
	agent := pluginkit.Agent{Model: model, System: system, Tools: tools, MaxTurns: in.turns, Log: in.log}
	// A subagent can chase the callers of one function without filling the
	// main conversation with every file it read.
	agent.Tools = append(agent.Tools, agent.DelegateTool(0))

	// The decision runs after the agent, so the agent finishes in time for it.
	agentCtx := ctx
	if deadline, ok := ctx.Deadline(); ok && decider != nil {
		var cancel context.CancelFunc
		agentCtx, cancel = context.WithDeadline(ctx, deadline.Add(-decideTimeout))
		defer cancel()
	}

	var got answer
	res, err := agent.Run(agentCtx, pluginkit.Task{
		Prompt: in.prompt(),
		Submit: pluginkit.SubmitJSON(submitSchema(), &got, in.accept(pluginkit.DiffHeadLines(in.diff))),
	})
	if err != nil {
		return pluginkit.Response{}, err
	}

	report := got.report()
	verdict := ""
	if decider != nil {
		verdict = decide(ctx, decider, report)
	}

	var b strings.Builder
	b.WriteString("## Impact Check\n\n" + report)
	if verdict != "" {
		b.WriteString("\n" + verdict + "\n")
	}
	fmt.Fprintf(&b, "\n---\n_%s, %s._\n", modelName, res.Stats())

	annotations := make([]pluginkit.Annotation, 0, len(got.Findings))
	for _, f := range got.Findings {
		annotations = append(annotations, pluginkit.Annotation{Filename: f.Filename, Line: f.Line, Severity: f.Severity, Content: f.Content})
	}
	return pluginkit.MarkdownResponse(strings.TrimSpace(b.String()), annotations), nil
}

func (a answer) report() string {
	var b strings.Builder
	if s := strings.TrimSpace(a.Summary); s != "" {
		b.WriteString(s + "\n\n")
	}
	if len(a.Findings) == 0 {
		b.WriteString("No breakage found.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "### Likely breakage (%d)\n\n", len(a.Findings))
	for _, f := range a.Findings {
		fmt.Fprintf(&b, "- `%s:%d` **%s**: %s\n", f.Filename, f.Line, f.Severity, strings.TrimSpace(f.Content))
		if e := strings.TrimSpace(f.Evidence); e != "" {
			fmt.Fprintf(&b, "  - _%s_\n", e)
		}
	}
	return b.String()
}

// decide asks the decisions API how likely the PR is to break something,
// going by the report: a line for the report, or none when it can't say. A
// failed decision is the report's footnote, never the run's failure.
func decide(ctx context.Context, client decisions.Client, report string) string {
	ctx, cancel := context.WithTimeout(ctx, decideTimeout)
	defer cancel()
	resp, err := client.Decide(ctx, decisions.Request{
		Input:     []decisions.Part{decisions.Text(report)},
		Questions: map[string]decisions.Question{breaksKey: decisions.NewYesNo(breaksQuest)},
	})
	if err == nil {
		var a decisions.Answer
		if a, err = resp.Answer(breaksKey, decisions.YesNo); err == nil {
			return fmt.Sprintf("**Likelihood of breaking something: %.0f%%** (%s)", a.Yes*100, client.Model())
		}
	}
	fmt.Fprintf(os.Stderr, "Warning: the decision failed: %v\n", err)
	return ""
}
