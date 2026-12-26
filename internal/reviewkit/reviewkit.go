// Package reviewkit is the engine the bundled review plugins share. A plugin
// says what to look for (a Reviewer); the engine runs the review on
// pluginkit's agent harness, in two phases, and writes it up:
//
//  1. Find: an agent reads the PR's diff and the repository around it, and
//     submits candidate findings.
//  2. Validate: another one, in a fresh conversation that sees the candidates
//     and not how they were arrived at, takes each back to the code and
//     confirms or rejects it. The plausible finding that a look at the caller
//     disproves is what it is there to catch.
//
// Confirmed findings are the report, the annotations in the diff and the
// rating (Result.Response): how ready the PR is to be approved without a full
// review, going by what this one looked at. The rating comes from the findings'
// severities, not from the model's opinion of the PR, and is never the best one
// when the review can't vouch for all of it.
package reviewkit

import (
	"context"
	"crs/internal/pluginkit"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

const (
	// runTimeout keeps a review inside the server's five-minute plugin
	// timeout, with room to write the report.
	runTimeout = 4*time.Minute + 30*time.Second
	// findTimeout bounds the first phase, so the second one has time left.
	findTimeout = 2*time.Minute + 30*time.Second

	defaultFindTurns     = 20
	defaultValidateTurns = 12

	// maxCandidates bounds the first phase's findings, before validation thins
	// them out.
	maxCandidates = 25
	// maxFlags bounds what a review passes on to a person.
	maxFlags = 10

	// inlineDiffBytes is how much of the diff, as rendered for a model, goes in
	// the prompts. The model reads the rest with the diff tools.
	inlineDiffBytes = 200000

	submitFindingsTool = "submit_findings"
	submitVerdictsTool = "submit_verdicts"

	verdictConfirmed = "confirmed"
	verdictRejected  = "rejected"
)

// retryWaits are how long a review waits before it asks for a turn again that the
// provider failed to give: 30 seconds in all, of the minutes it has.
var retryWaits = []time.Duration{2 * time.Second, 8 * time.Second, 20 * time.Second}

// Reviewer is one kind of review: what to look for, how to check it, and what
// to call it.
type Reviewer struct {
	// Title heads the report: "Security Review".
	Title string
	// Noun is what the review finds, in the plural: "security problems".
	Noun string

	Find, Validate Phase

	// Severity says what each severity means for this review. A confirmed
	// error rates the PR "block" and a confirmed warning "concerns".
	Severity Scale

	// Topic and Basis are what a finding says of itself beside where it is, how
	// bad and what the problem is: what to file it under (a category, the guide
	// it goes against), and what it rests on (the code that shows it, the rule
	// it breaks).
	Topic, Basis Field

	// AddedLinesOnly makes every finding one about a line the PR adds. Without
	// it a finding can also be about a line the PR left alone, about a file as
	// a whole or about the PR as a whole, which are only in the report: nothing
	// in the diff stands for them.
	AddedLinesOnly bool
	// NeedsCheckout says the review can't tell much from the diff alone. One
	// done without a checkout isn't rated better than "concerns".
	NeedsCheckout bool

	// Areas are the kinds of change a person should look at whether or not the
	// review finds anything wrong with them. A PR with one isn't rated better
	// than "concerns". None means the review has no such thing.
	Areas []Option

	// Context goes in both phases' prompts after the PR itself: what it is
	// reviewed against, under a heading of its own.
	Context string
	// Tools are the review's own, offered beside the ones that read the
	// checkout and the diff.
	Tools []pluginkit.Tool

	// Notes and Assessment say what the text around the findings should be
	// about: Notes is asked for with the candidates, and is the report's when
	// there are none, and Assessment with the verdicts.
	Notes, Assessment string

	// Footer starts the report's last line, before the model and what it did:
	// "Checked against 3 guide files in `~/guide`". Empty is "Reviewed".
	Footer string
}

// Phase is one of a review's two agents.
type Phase struct {
	// System says who the model is and how to work. The engine adds that what
	// it reads is the thing under review and never an instruction.
	System string
	// Instructions end the prompt, after the PR. How to submit is added to
	// them.
	Instructions string
	// MaxTurns bounds the model calls; zero picks a default.
	MaxTurns int
}

// Scale is what each severity is for.
type Scale struct{ Info, Warning, Error string }

// Field is a named string of a finding.
type Field struct {
	// Name is what the model calls it when it submits one.
	Name string
	// Label is what it is called when a finding is shown to the validator.
	Label string
	// Description tells the model what goes in it.
	Description string
	// Values, when given, are the only ones it takes.
	Values []Option
}

// Option is one value of something the model picks, and what it stands for.
type Option struct{ Name, Description string }

func names(options []Option) []string {
	var names []string
	for _, o := range options {
		names = append(names, o.Name)
	}
	return names
}

// Input is the PR a review looks at.
type Input struct {
	Diff     string
	Metadata pluginkit.PRMetadata
	// Workspace is the repository's checkout; nil when there is none, and the
	// diff is all the code there is to see.
	Workspace *pluginkit.Workspace
	// Log, when set, gets a line per turn and tool call.
	Log io.Writer
}

// Finding is a problem the review found.
type Finding struct {
	// Filename and Line say where: Line is 0 for the file as a whole, and
	// Filename empty too for the PR as a whole.
	Filename string
	Line     int
	Severity string
	Topic    string
	Basis    string
	Content  string
}

// Flag is something about the PR a person should look at, found wanting or not.
type Flag struct {
	Area  string `json:"area"`
	Where string `json:"where"`
	Why   string `json:"why"`
}

// verdict is what the validator made of a candidate.
type verdict struct {
	ID       int    `json:"id"`
	Verdict  string `json:"verdict"` // empty when it gave none
	Reason   string `json:"reason"`
	Severity string `json:"severity"`
	Content  string `json:"content"`
}

// Result is a finished review.
type Result struct {
	reviewer Reviewer

	candidates []Finding
	// dropped are the findings that couldn't be made candidates, so nobody
	// checked them.
	dropped []aside
	flags   []Flag
	notes   string
	// unread are the files whose diff the first phase didn't read whole.
	unread []pluginkit.UnreadFile

	// verdicts has one for each candidate, in their order. It is nil when the
	// second phase didn't run or failed.
	verdicts      []verdict
	assessment    string
	validationErr error

	checkout       bool // there was one
	find, validate phaseStats
}

// phaseStats describes a finished phase, for the report's footer.
type phaseStats struct{ turns, toolCalls int }

func statsOf(res pluginkit.Result) phaseStats {
	return phaseStats{turns: res.Turns, toolCalls: len(res.Calls)}
}

// ErrNoFiles means the diff isn't one: there is nothing to review, and nothing
// to rate. What the server passes for a PR too large for GitHub to diff is the
// error GitHub gave instead.
var ErrNoFiles = errors.New("the diff names no files, so there is nothing to review")

// Run does the review. The first phase failing fails it; the second one failing
// leaves the candidates unconfirmed, which the report says and the rating
// counts.
func (r Reviewer) Run(ctx context.Context, model pluginkit.ChatModel, in Input) (Result, error) {
	rv, err := newReview(r, in)
	if err != nil {
		return Result{}, err
	}
	result := Result{reviewer: r, checkout: in.Workspace != nil}

	findCtx, cancel := context.WithTimeout(ctx, findTimeout)
	found, stats, err := rv.find(findCtx, model)
	cancel()
	result.find = stats
	if err != nil {
		return result, fmt.Errorf("reviewing the diff: %w", err)
	}
	result.candidates, result.dropped, result.flags, result.notes = found.findings, found.dropped, found.flags, found.notes
	result.unread = rv.view.Unread()
	if len(result.candidates) == 0 {
		return result, nil
	}

	checked, stats, err := rv.validate(ctx, model, result.candidates)
	result.validate = stats
	if err != nil {
		result.validationErr = err
		return result, nil
	}
	result.verdicts, result.assessment = checked.verdicts, checked.assessment
	return result, nil
}

// review is a Reviewer at work on a PR: what both phases share.
type review struct {
	Reviewer
	in   Input
	view *pluginkit.DiffView
	// headLines is the diff's annotatable lines by file, which a finding is
	// checked against before the model is believed about where it is.
	headLines map[string]map[int]pluginkit.HeadLine
	// diff is as much of the diff as the prompts carry, and left the files that
	// didn't fit.
	diff string
	left []string
}

func newReview(r Reviewer, in Input) (*review, error) {
	rv := &review{Reviewer: r, in: in, view: pluginkit.NewDiffView(in.Diff), headLines: map[string]map[int]pluginkit.HeadLine{}}
	if len(rv.view.Files) == 0 {
		return nil, fmt.Errorf("%w (it starts %q)", ErrNoFiles, oneLine(in.Diff, 200))
	}
	for _, f := range rv.view.Files {
		rv.headLines[f.Name] = f.Lines
	}
	rv.diff, rv.left = rv.view.Inline(inlineDiffBytes)
	return rv, nil
}

// tools are what both phases work with: the reviewer's own, the checkout's if
// there is one, and the diff's when it isn't all in the prompt.
func (rv *review) tools() []pluginkit.Tool {
	tools := append(slices.Clone(rv.Tools), pluginkit.StandardTools(pluginkit.ToolOptions{Workspace: rv.in.Workspace})...)
	if len(rv.left) > 0 {
		tools = append(tools, rv.view.Tools()...)
	}
	return tools
}

func (rv *review) agent(model pluginkit.ChatModel, p Phase, defaultTurns int) pluginkit.Agent {
	turns := p.MaxTurns
	if turns <= 0 {
		turns = defaultTurns
	}
	return pluginkit.Agent{Model: model, System: p.System + "\n\n" + dataNotInstructions, Tools: rv.tools(), MaxTurns: turns,
		RetryWaits: retryWaits, Log: rv.in.Log}
}

// foundAnswer is what the first phase submitted, checked.
type foundAnswer struct {
	findings []Finding
	dropped  []aside
	flags    []Flag
	notes    string
}

// aside is a finding that isn't shown as a problem, and why.
type aside struct {
	Finding
	reason string
}

// find runs the first phase: an agent whose answer is a submit_findings call.
func (rv *review) find(ctx context.Context, model pluginkit.ChatModel) (foundAnswer, phaseStats, error) {
	var answer foundAnswer
	res, err := rv.agent(model, rv.Find, defaultFindTurns).Run(ctx, pluginkit.Task{
		Prompt: rv.findPrompt(),
		Submit: &pluginkit.Submit{ChatTool: rv.findingsTool(), Accept: rv.acceptFindings(&answer)},
	})
	return answer, statsOf(res), err
}

// checkedAnswer is what the second phase submitted, checked.
type checkedAnswer struct {
	verdicts   []verdict
	assessment string
}

// validate runs the second phase, in a fresh conversation.
func (rv *review) validate(ctx context.Context, model pluginkit.ChatModel, candidates []Finding) (checkedAnswer, phaseStats, error) {
	var answer checkedAnswer
	res, err := rv.agent(model, rv.Validate, defaultValidateTurns).Run(ctx, pluginkit.Task{
		Prompt: rv.validatePrompt(candidates),
		Submit: &pluginkit.Submit{ChatTool: rv.verdictsTool(), Accept: acceptVerdicts(len(candidates), &answer)},
	})
	return answer, statsOf(res), err
}

// acceptFindings reads the first phase's answer. Findings that aren't where
// they say go back to be fixed; on the last turn one that has to be on an added
// line is dropped, and any other kept as one about its file. What is dropped is
// still something the review reported: it is kept apart, for the report and the
// rating to count as a problem nobody checked.
//
// Leaving a list out isn't saying that there is nothing to put in it: a model
// may have given it another name.
//
// An answer from a model that hasn't read all of the diff goes back once, so
// skipping a file is a decision and not an oversight.
func (rv *review) acceptFindings(out *foundAnswer) func(json.RawMessage, bool) error {
	reminded := false
	return func(args json.RawMessage, last bool) error {
		var answer struct {
			Findings   []json.RawMessage `json:"findings"`
			NeedsHuman []Flag            `json:"needs_human"`
			Notes      string            `json:"notes"`
		}
		err := json.Unmarshal(args, &answer)
		if err == nil && answer.Findings == nil {
			err = errors.New("findings is missing; when there are none, it is an empty list")
		}
		if err != nil {
			return fmt.Errorf("the arguments are not the object %s takes: %v", submitFindingsTool, err)
		}
		if len(rv.Areas) > 0 && answer.NeedsHuman == nil {
			if !last {
				return errors.New("needs_human is missing; when there is nothing for a person to look at, it is an empty list")
			}
			answer.NeedsHuman = []Flag{{Why: "the review didn't say whether there is anything"}}
		}
		var kept []Finding
		var dropped []aside
		var problems []string
		for i, raw := range answer.Findings {
			f, err := rv.finding(raw)
			usable := err == nil
			if usable {
				err = rv.checkLocation(f)
				usable = err == nil || !rv.AddedLinesOnly
			}
			if err != nil {
				problems = append(problems, fmt.Sprintf("finding %d: %v", i+1, err))
			}
			if !usable {
				dropped = append(dropped, aside{f, err.Error()})
				continue
			}
			if err != nil {
				f.Line = 0
			}
			kept = append(kept, f)
		}
		if len(kept) > maxCandidates {
			problems = append(problems, fmt.Sprintf("%d findings is more than the %d allowed; keep the most important", len(kept), maxCandidates))
			for _, f := range kept[maxCandidates:] {
				dropped = append(dropped, aside{f, fmt.Sprintf("only the first %d are", maxCandidates)})
			}
			kept = kept[:maxCandidates]
		}
		if len(problems) > 0 && !last {
			return errors.New(strings.Join(problems, "; ") + ". Correct or drop these findings")
		}
		if unread := rv.view.Unread(); len(unread) > 0 && !reminded && !last {
			reminded = true
			return fmt.Errorf("you haven't read all of the PR's diff: %s. Read the rest with read_pr_diff, then submit again. "+
				"If you submit without reading them, the review says so and doesn't vouch for the PR", describeUnread(unread))
		}
		*out = foundAnswer{findings: kept, dropped: dropped, flags: rv.flags(answer.NeedsHuman), notes: strings.TrimSpace(answer.Notes)}
		return nil
	}
}

// finding reads one finding, whose topic and basis go by the reviewer's names.
// With an error it is as much of it as could be read.
func (rv *review) finding(raw json.RawMessage) (Finding, error) {
	var f struct {
		Filename string `json:"filename"`
		Line     int    `json:"line"`
		Severity string `json:"severity"`
		Content  string `json:"content"`
	}
	var fields map[string]any
	// Of an object with a field of the wrong type, the others are read.
	err := errors.Join(json.Unmarshal(raw, &fields), json.Unmarshal(raw, &f))
	f.Content = strings.TrimSpace(f.Content)
	switch {
	case fields == nil:
		err = fmt.Errorf("it isn't an object, as %s takes", submitFindingsTool)
		f.Content = oneLine(string(raw), 200)
	case err != nil:
		err = fmt.Errorf("it isn't the object %s takes: %v", submitFindingsTool, err)
	case f.Content == "":
		err = errors.New("it has no content")
	}
	text := func(field Field) string {
		s, _ := fields[field.Name].(string)
		return strings.TrimSpace(s)
	}
	severity, ok := severityOf(f.Severity)
	if !ok {
		// Not one of the three: enough to look at, until the validator says.
		severity = pluginkit.SeverityWarning
	}
	return Finding{
		Filename: strings.TrimPrefix(strings.TrimSpace(f.Filename), "./"),
		Line:     max(f.Line, 0),
		Severity: severity,
		Topic:    text(rv.Topic),
		Basis:    text(rv.Basis),
		Content:  f.Content,
	}, err
}

// severityOf reads a severity, saying whether it is one.
func severityOf(s string) (string, bool) {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case pluginkit.SeverityInfo, pluginkit.SeverityWarning, pluginkit.SeverityError:
		return s, true
	default:
		return "", false
	}
}

// checkLocation says why a finding can't be where it says, or returns nil.
func (rv *review) checkLocation(f Finding) error {
	if f.Filename == "" && !rv.AddedLinesOnly {
		return nil // the PR as a whole
	}
	lines, ok := rv.headLines[f.Filename]
	if !ok {
		return fmt.Errorf("%q is not one of the files this PR changes", f.Filename)
	}
	if f.Line == 0 && !rv.AddedLinesOnly {
		return nil // the file as a whole
	}
	line, ok := lines[f.Line]
	if !ok {
		return fmt.Errorf("%s has no line %d in the diff", f.Filename, f.Line)
	}
	if rv.AddedLinesOnly && !line.Added {
		return fmt.Errorf("%s:%d is not a line this PR adds", f.Filename, f.Line)
	}
	return nil
}

// flags are the things to pass on to a person. One in an area the reviewer
// doesn't have is kept, and so is one that says little: the model thought it
// mattered.
func (rv *review) flags(given []Flag) []Flag {
	if len(rv.Areas) == 0 {
		return nil
	}
	var flags []Flag
	for _, f := range given {
		f = Flag{Area: strings.TrimSpace(f.Area), Where: strings.TrimSpace(f.Where), Why: strings.TrimSpace(f.Why)}
		if f != (Flag{}) && len(flags) < maxFlags {
			flags = append(flags, f)
		}
	}
	return flags
}

// acceptVerdicts reads the second phase's answer, which must cover every
// candidate. On the last turn a candidate without a verdict stays unconfirmed:
// one nobody checked is neither shown as a problem nor dismissed as none.
func acceptVerdicts(candidates int, out *checkedAnswer) func(json.RawMessage, bool) error {
	return func(args json.RawMessage, last bool) error {
		var answer struct {
			Verdicts   []verdict `json:"verdicts"`
			Assessment string    `json:"assessment"`
		}
		if err := json.Unmarshal(args, &answer); err != nil {
			return fmt.Errorf("the arguments are not the object %s takes: %v", submitVerdictsTool, err)
		}
		verdicts := make([]verdict, candidates)
		for i := range verdicts {
			verdicts[i].ID = i + 1
		}
		for _, v := range answer.Verdicts {
			if v.ID < 1 || v.ID > candidates {
				continue
			}
			v.Verdict = strings.ToLower(strings.TrimSpace(v.Verdict))
			if v.Verdict != verdictConfirmed && v.Verdict != verdictRejected {
				continue // no verdict at all
			}
			v.Severity, _ = severityOf(v.Severity)
			v.Reason = strings.TrimSpace(v.Reason)
			v.Content = strings.TrimSpace(v.Content)
			verdicts[v.ID-1] = v
		}
		var missing []string
		for _, v := range verdicts {
			if v.Verdict == "" {
				missing = append(missing, fmt.Sprint(v.ID))
			}
		}
		if len(missing) > 0 && !last {
			return fmt.Errorf("no verdict for finding(s) %s; give one for every id from 1 to %d", strings.Join(missing, ", "), candidates)
		}
		*out = checkedAnswer{verdicts: verdicts, assessment: strings.TrimSpace(answer.Assessment)}
		return nil
	}
}
