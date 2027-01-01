package pluginkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// The agent harness: a tool loop on any Model, so a plugin that wants an
// agentic check needs an LLM API key and nothing else — no Claude Code, no
// other CLI agent. The plugin gives the Agent a prompt and tools (its own, the
// standard ones in tools.go, or both); the Agent asks the model for a turn,
// runs the tools it calls, hands back their results and asks again, until the
// model answers. A plugin picks the model per Agent, so one run can use a
// cheap model for a first pass and a stronger one to check it.

// Conversation is the part of a Chat an Agent drives. A Next that fails
// leaves the conversation as it was, so it can be asked again.
type Conversation interface {
	AddUser(text string)
	AddToolResults(results []ToolResult)
	Next(ctx context.Context, require string) (ChatTurn, error)
}

// ChatModel starts the conversations an Agent drives: a *Model, or a stand-in
// that scripts the model's side in a test.
type ChatModel interface {
	StartChat(system string, tools []ChatTool) Conversation
}

// StartChat is NewChat as a Conversation, so a *Model is a ChatModel.
func (m *Model) StartChat(system string, tools []ChatTool) Conversation {
	return m.NewChat(system, tools)
}

// Tool is a tool an Agent runs for the model.
type Tool struct {
	ChatTool
	// Run does the work and returns what the model sees. An error goes back
	// to the model as the call's result ("Error: ..."), so it can correct the
	// call; it never ends the run.
	Run func(ctx context.Context, args json.RawMessage) (string, error)
}

// Submit is the tool whose call is a task's answer, for a task that wants a
// structured one: findings with a file and line each, a verdict, a score.
type Submit struct {
	ChatTool
	// Accept takes the call's arguments. An error goes back to the model as
	// the call's result, so it can fix the answer and submit again. last says
	// it can't any more — the turn budget is spent, or the deadline near — and
	// Accept should then keep what it can and return nil; an error then fails
	// the run.
	Accept func(args json.RawMessage, last bool) error
}

// SubmitJSON is a Submit that decodes its arguments into a T and, once check
// passes (nil checks nothing), stores it in *out. check may normalize the
// value in place; its error goes back to the model, as Accept's does.
func SubmitJSON[T any](tool ChatTool, out *T, check func(v *T, last bool) error) *Submit {
	return &Submit{ChatTool: tool, Accept: func(args json.RawMessage, last bool) error {
		var v T
		if err := json.Unmarshal(args, &v); err != nil {
			return fmt.Errorf("the arguments are not the object %s takes: %v", tool.Name, err)
		}
		if check != nil {
			if err := check(&v, last); err != nil {
				return err
			}
		}
		*out = v
		return nil
	}}
}

// Task is one job for an Agent: a fresh conversation.
type Task struct {
	// Prompt is the job: what to find out, the inputs (the PR's description,
	// its diff or a part of it), and what the answer should look like.
	Prompt string
	// Submit, when set, is how the model answers: only an accepted call to it
	// ends the run, and on the last turn the model is made to call it. It is
	// told when few turns are left, and which is the last. Nil takes the
	// model's first turn that calls no tool as the answer, its text in
	// Result.Answer; on the last turn the model is made to answer in text.
	Submit *Submit
	// Images are shown to the model with the Prompt (a screenshot, say). The
	// conversation has to take them (ImageConversation, as a *Chat does).
	Images []Image
}

// ImageConversation is a Conversation that can show the model images with a
// message. *Chat is one.
type ImageConversation interface {
	AddUserImages(text string, images []Image)
}

// Agent runs Tasks on a model with a set of tools. The zero value of each
// limit picks a default, so an Agent needs only a Model.
type Agent struct {
	Model ChatModel
	// System frames every conversation: who the model is, how to work.
	// Empty sends none.
	System string
	Tools  []Tool
	// MaxTurns bounds the model calls of one Task; zero means
	// DefaultMaxTurns.
	MaxTurns int
	// MaxToolOutput caps, in bytes, what one tool call hands the model: the
	// whole conversation is resent each turn. Zero means
	// DefaultMaxToolOutput.
	MaxToolOutput int
	// ToolTimeout bounds one tool call; zero means DefaultToolTimeout.
	ToolTimeout time.Duration
	// FinishReserve is the time a Task keeps back to answer: once the
	// context's deadline is closer than this, the model is made to answer on
	// the next turn. Tool calls and the turns before the last stop at the
	// deadline less the reserve, so the answer always has it. Zero means
	// DefaultFinishReserve.
	FinishReserve time.Duration
	// RetryWaits has a turn the model failed to give asked for again, after
	// each of these waits in turn, when the failure may pass (Transient). A run
	// is many requests, and without it one that meets a rate limit or an
	// overloaded server ends them all. None is for a run somebody is watching,
	// who can ask again.
	RetryWaits []time.Duration
	// Log, when set, gets a line per turn and per tool call — os.Stderr,
	// which the server logs, is the usual place. Stdout is the plugin's
	// answer, so never that.
	Log io.Writer
	// OnStep, when set, is told each step of a run as it is taken: what the
	// model wrote each turn, each tool call as it starts and as it ends. It
	// is called on the run's goroutine, in order, and must not block for
	// long: a chat shows the steps as they come.
	OnStep func(Step)

	// logPrefix tells a subagent's lines (DelegateTool) from its parent's.
	logPrefix string
}

const (
	DefaultMaxTurns      = 20
	DefaultMaxToolOutput = 30000
	DefaultToolTimeout   = 2 * time.Minute
	DefaultFinishReserve = 45 * time.Second
)

// StepKind says what a Step was.
type StepKind string

const (
	// StepText is what the model wrote in a turn, beside any tool calls.
	StepText StepKind = "text"
	// StepToolCall is a tool call about to run.
	StepToolCall StepKind = "tool_call"
	// StepToolResult is how a tool call ended: what went back to the model.
	StepToolResult StepKind = "tool_result"
)

// Step is one step of a run, as Agent.OnStep is told it.
type Step struct {
	Kind StepKind
	Turn int
	// Text is the model's text (StepText).
	Text string
	// CallID tells the run's tool calls apart, pairing a StepToolCall with
	// its StepToolResult: the model's own IDs can be missing (Gemini's older
	// models give none) or repeat.
	CallID string
	// Call is the tool call (StepToolCall, StepToolResult).
	Call ToolCall
	// Result is what went back to the model (StepToolResult), and Err why
	// the call failed; empty when it didn't.
	Result string
	Err    string
}

// Result is what a Task produced.
type Result struct {
	// Answer is the model's written answer: in a Task without Submit, the
	// text of its last turn; with one, any text it wrote beside the accepted
	// call (often none).
	Answer string
	// Submitted is the accepted Submit call's arguments.
	Submitted json.RawMessage
	Turns     int
	Calls     []CallRecord
}

// CallRecord is one tool call the model made.
type CallRecord struct {
	Turn     int
	Name     string
	Args     json.RawMessage
	Err      string // why the call failed; empty when it didn't
	Duration time.Duration
}

// Stats sums the run up for a report's footer, e.g. "6 turns, 14 tool calls".
func (r Result) Stats() string {
	return fmt.Sprintf("%s, %s", plural(r.Turns, "turn"), plural(len(r.Calls), "tool call"))
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// ErrNoAnswer means the model didn't answer within the Task's turns: it was
// still calling tools, or its last submission wasn't accepted.
var ErrNoAnswer = errors.New("the model gave no answer")

// Run does the Task in a fresh conversation. It fails when the model can't be
// reached or gives no answer (ErrNoAnswer); a tool's failure only goes back
// to the model.
func (a Agent) Run(ctx context.Context, task Task) (Result, error) {
	if a.Model == nil {
		return Result{}, errors.New("the agent has no model")
	}
	specs := a.ToolSpecs()
	if task.Submit != nil {
		specs = append(specs, task.Submit.ChatTool)
	}
	return a.run(ctx, a.Model.StartChat(a.System, specs), task)
}

// ToolSpecs are the agent's tools as a conversation offers them to the
// model: what to give ResumeChat, to carry on a conversation with them.
func (a Agent) ToolSpecs() []ChatTool {
	specs := make([]ChatTool, 0, len(a.Tools)+1)
	for _, tl := range a.Tools {
		specs = append(specs, tl.ChatTool)
	}
	return specs
}

// Start begins a conversation for Converse: framed by the agent's System,
// offering its Tools.
func (a Agent) Start() (Conversation, error) {
	if a.Model == nil {
		return nil, errors.New("the agent has no model")
	}
	return a.Model.StartChat(a.System, a.ToolSpecs()), nil
}

// Converse carries on conv — one Start began, or one resumed from a
// Transcript (Model.ResumeChat) — with the Task's prompt as the next message,
// and runs until the model answers it, the way Run does. It is how a chat
// works: each message the user sends is a Converse on the same conversation,
// which keeps everything said and every tool result before it. The Task can't
// have a Submit, which the conversation doesn't offer. A Converse that fails
// can leave the conversation waiting on tool results: carry on from a
// Transcript saved before it.
func (a Agent) Converse(ctx context.Context, conv Conversation, task Task) (Result, error) {
	if conv == nil {
		return Result{}, errors.New("there is no conversation to carry on")
	}
	if task.Submit != nil {
		return Result{}, errors.New("a conversation's tasks can't have a Submit: it offers only the agent's tools")
	}
	return a.run(ctx, conv, task)
}

// run does the Task on conv, which offers the agent's tools and the task's
// Submit, if it has one.
func (a Agent) run(ctx context.Context, conv Conversation, task Task) (Result, error) {
	maxTurns := orDefault(a.MaxTurns, DefaultMaxTurns)
	reserve := orDefault(a.FinishReserve, DefaultFinishReserve)

	byName := make(map[string]Tool, len(a.Tools))
	for _, tl := range a.Tools {
		byName[tl.Name] = tl
	}

	if len(task.Images) > 0 {
		ic, ok := conv.(ImageConversation)
		if !ok {
			return Result{}, errors.New("the conversation can't show the model images")
		}
		ic.AddUserImages(task.Prompt, task.Images)
	} else {
		conv.AddUser(task.Prompt)
	}

	var res Result
	var rejected error
	started, warned := time.Now(), false
	// extra is a turn past the last one, for a Submit whose answer was no good:
	// that is once more, rather than have the whole run be for nothing.
	extra := false
	for turn := 1; turn <= maxTurns || extra; turn++ {
		res.Turns = turn
		last := turn >= maxTurns
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < reserve {
			last = true
		}

		reply, last, err := a.next(ctx, conv, task, last || extra, reserve)
		if err != nil && extra {
			a.logf("turn %d: %v", turn, err)
			break // what was wrong with the answer there was says more
		}
		if err != nil {
			return res, fmt.Errorf("turn %d: %w", turn, err)
		}
		a.logf("turn %d: %d tool call(s), %d bytes of text", turn, len(reply.ToolCalls), len(reply.Text))
		// The answer is the text of the turn that ends the run, not
		// what the model said along the way.
		res.Answer = strings.TrimSpace(reply.Text)
		if res.Answer != "" {
			a.step(Step{Kind: StepText, Turn: turn, Text: res.Answer})
		}

		if len(reply.ToolCalls) == 0 {
			if task.Submit == nil {
				return res, nil
			}
			if extra {
				break
			}
			if extra = last; !extra {
				conv.AddUser(fmt.Sprintf("Only a call to %s is read as your answer. Keep working with the tools, or call %s now.",
					task.Submit.Name, task.Submit.Name))
			}
			continue
		}

		results := make([]ToolResult, 0, len(reply.ToolCalls))
		for i, call := range reply.ToolCalls {
			callID := fmt.Sprintf("%d.%d", turn, i+1)
			a.step(Step{Kind: StepToolCall, Turn: turn, CallID: callID, Call: call})
			if task.Submit != nil && call.Name == task.Submit.Name {
				record := CallRecord{Turn: turn, Name: call.Name, Args: call.Args}
				err := task.Submit.Accept(call.Args, last)
				if err == nil {
					res.Calls = append(res.Calls, record)
					res.Submitted = call.Args
					a.logf("turn %d: %s accepted", turn, call.Name)
					a.step(Step{Kind: StepToolResult, Turn: turn, CallID: callID, Call: call, Result: "Accepted."})
					return res, nil
				}
				record.Err = err.Error()
				res.Calls = append(res.Calls, record)
				rejected = err
				a.logf("turn %d: %s rejected: %v", turn, call.Name, err)
				content := fmt.Sprintf("Error: the answer was not accepted: %v\nFix it and call %s again.", err, task.Submit.Name)
				a.step(Step{Kind: StepToolResult, Turn: turn, CallID: callID, Call: call, Result: content, Err: record.Err})
				results = append(results, ToolResult{Call: call, Content: content})
				continue
			}
			content, record := a.runTool(ctx, byName, call, reserve)
			record.Turn = turn
			res.Calls = append(res.Calls, record)
			a.step(Step{Kind: StepToolResult, Turn: turn, CallID: callID, Call: call, Result: content, Err: record.Err})
			results = append(results, ToolResult{Call: call, Content: content})
		}
		if last && (extra || task.Submit == nil) {
			break
		}
		conv.AddToolResults(results)
		if extra = last; extra {
			continue
		}
		if left := turnsLeft(ctx, started, turn, maxTurns, reserve); task.Submit != nil && !warned && left > 1 && left <= fewTurns {
			warned = true
			conv.AddUser(fmt.Sprintf("You have about %d turns left, and the last is for your answer. "+
				"Use them for what matters most, and call %s before they run out.", left, task.Submit.Name))
		}
	}

	switch {
	case task.Submit == nil:
		return res, fmt.Errorf("%w: it was still calling tools after %s", ErrNoAnswer, plural(res.Turns, "turn"))
	case rejected != nil:
		return res, fmt.Errorf("%w: its last call to %s was not accepted: %v", ErrNoAnswer, task.Submit.Name, rejected)
	default:
		return res, fmt.Errorf("%w: it did not call %s within %s", ErrNoAnswer, task.Submit.Name, plural(res.Turns, "turn"))
	}
}

// fewTurns is how many turns before the end of a run with a Submit the model is
// told that it is near. One that isn't told goes on reading until it is cut off,
// and then has nothing ready to submit.
const fewTurns = 4

// turnsLeft is about how many turns the run has after this one: as many as
// maxTurns leaves or, when that is fewer, as there is time for if they take as
// long as the ones so far did.
func turnsLeft(ctx context.Context, started time.Time, turn, maxTurns int, reserve time.Duration) int {
	left := maxTurns - turn
	if deadline, ok := ctx.Deadline(); ok {
		pace := max(time.Since(started)/time.Duration(turn), time.Millisecond)
		left = min(left, int((time.Until(deadline)-reserve)/pace)+1) // the last is on the reserve
	}
	return max(left, 1)
}

// next asks the model for a turn, the last one when last is set: one that
// must answer, by calling the submit tool, or in text. Any other turn runs
// only until the deadline less the reserve; a model still thinking then is
// asked again for its answer, so the last turn always has the reserve. It
// says whether the turn was the last.
func (a Agent) next(ctx context.Context, conv Conversation, task Task, last bool, reserve time.Duration) (ChatTurn, bool, error) {
	if !last {
		turnCtx, cancel := untilReserve(ctx, reserve)
		reply, err := a.ask(turnCtx, conv, "")
		// Read before cancel, which would end turnCtx whatever happened: only
		// a turn the reserve cut short is asked again.
		cutShort := turnCtx.Err() != nil
		cancel()
		if err == nil || ctx.Err() != nil || !cutShort {
			return reply, false, err
		}
		a.logf("the deadline is near and the model hasn't answered; asking it to")
	}
	require := NoTool
	if task.Submit != nil {
		require = task.Submit.Name
		conv.AddUser(fmt.Sprintf("This is your last turn: call %s now, with everything you have so far.", require))
	}
	reply, err := a.ask(ctx, conv, require)
	return reply, true, err
}

// ask is conv.Next, asked again after a failure that may pass, as RetryWaits
// says.
func (a Agent) ask(ctx context.Context, conv Conversation, require string) (ChatTurn, error) {
	for _, wait := range a.RetryWaits {
		reply, err := conv.Next(ctx, require)
		if err == nil || ctx.Err() != nil || !Transient(err) {
			return reply, err
		}
		a.logf("asking again in %s: %v", wait, err)
		select {
		case <-ctx.Done():
			return ChatTurn{}, err
		case <-time.After(wait):
		}
	}
	return conv.Next(ctx, require)
}

// untilReserve is ctx ending reserve before its deadline, when it has one.
func untilReserve(ctx context.Context, reserve time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok {
		return context.WithDeadline(ctx, deadline.Add(-reserve))
	}
	return context.WithCancel(ctx)
}

// runTool runs one call, returning what goes back to the model. The call
// stops at its timeout, or at the deadline less the reserve if that is
// sooner.
func (a Agent) runTool(ctx context.Context, byName map[string]Tool, call ToolCall, reserve time.Duration) (string, CallRecord) {
	record := CallRecord{Name: call.Name, Args: call.Args}
	tl, ok := byName[call.Name]
	if !ok {
		record.Err = fmt.Sprintf("there is no tool named %q", call.Name)
		a.logf("  %s %s: %s", call.Name, clip(string(call.Args), 200), record.Err)
		return "Error: " + record.Err + ".", record
	}

	timeout := orDefault(a.ToolTimeout, DefaultToolTimeout)
	start := time.Now()
	stopAt := start.Add(timeout)
	stopped := fmt.Sprintf("the call took longer than %s and was stopped", timeout)
	if deadline, ok := ctx.Deadline(); ok && deadline.Add(-reserve).Before(stopAt) {
		stopAt = deadline.Add(-reserve)
		stopped = "the call was stopped to leave time for your answer: the run is nearly out of time"
	}
	callCtx, cancel := context.WithDeadline(ctx, stopAt)
	defer cancel()
	// The tool runs on a goroutine of its own, so one that ignores its
	// context — blocked on a read, say — can't hold the run past its
	// timeout: it is left behind, and its answer, if one comes, dropped.
	type outcome struct {
		out string
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		out, err := runSafely(callCtx, tl, call.Args)
		done <- outcome{out, err}
	}()
	var out string
	var err error
	select {
	case o := <-done:
		out, err = o.out, o.err
	case <-callCtx.Done():
		err = callCtx.Err()
	}
	record.Duration = time.Since(start)
	if err != nil && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		err = errors.New(stopped)
	}
	if err != nil {
		record.Err = err.Error()
		a.logf("  %s %s: error after %s: %v", call.Name, clip(string(call.Args), 200), record.Duration.Round(time.Millisecond), err)
		return "Error: " + err.Error(), record
	}
	a.logf("  %s %s: %d bytes in %s", call.Name, clip(string(call.Args), 200), len(out), record.Duration.Round(time.Millisecond))
	return truncateOutput(ShowHidden(out), orDefault(a.MaxToolOutput, DefaultMaxToolOutput)), record
}

// runSafely runs a tool, turning a panic into an error the model sees rather
// than a crashed plugin.
func runSafely(ctx context.Context, tl Tool, args json.RawMessage) (out string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("the tool failed: %v", r)
		}
	}()
	if tl.Run == nil {
		return "", errors.New("the tool does nothing")
	}
	return tl.Run(ctx, args)
}

// truncateOutput keeps the first max bytes of a tool's output, whole runes
// only, saying how much was left out.
func truncateOutput(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n... [%d more bytes left out: narrow the request, or read on from where this stops]", len(s)-cut)
}

// clip shortens s to one line of at most max bytes, for a log line.
func clip(s string, max int) string {
	return cutLine(strings.Join(strings.Fields(s), " "), max)
}

// cutLine shortens s to max bytes, whole runes only, marking the cut.
func cutLine(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// step tells OnStep about a step, when it is set.
func (a Agent) step(s Step) {
	if a.OnStep != nil {
		a.OnStep(s)
	}
}

func (a Agent) logf(format string, args ...any) {
	if a.Log == nil {
		return
	}
	fmt.Fprintf(a.Log, "[agent%s] "+format+"\n", append([]any{a.logPrefix}, args...)...)
}

func orDefault[T int | time.Duration](v, def T) T {
	if v <= 0 {
		return def
	}
	return v
}

// DelegateTool is a tool that hands a self-contained question to a subagent:
// a fresh conversation with the same model and the agent's tools as they are
// now (so add it after the others, and a subagent can't delegate in turn),
// whose written answer comes back as the call's result. It keeps a long
// investigation — every caller of a function, how a package is tested — out
// of the main conversation, which then carries only the conclusion. maxTurns
// bounds each subagent; zero means half the agent's own.
func (a Agent) DelegateTool(maxTurns int) Tool {
	sub := a
	sub.Tools = append([]Tool(nil), a.Tools...)
	sub.logPrefix = a.logPrefix + "/sub"
	// The subagent's steps are its own; the parent's are its call to
	// delegate.
	sub.OnStep = nil
	if maxTurns <= 0 {
		maxTurns = max(orDefault(a.MaxTurns, DefaultMaxTurns)/2, 2)
	}
	sub.MaxTurns = maxTurns
	return Tool{
		ChatTool: ChatTool{
			Name: "delegate",
			Description: "Hand a self-contained question to a subagent with the same tools, and get back its written answer. " +
				"Use it for an investigation that would take many tool calls (find every caller of a function and how each uses it, " +
				"say), so only its conclusion lands here. The subagent sees nothing of this conversation: say everything it needs.",
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"task": {Type: "STRING", Description: "The question, with the context the subagent needs and what its answer should contain."},
				},
				Required: []string{"task"},
			},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Task string `json:"task"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return "", fmt.Errorf("arguments are not the object expected: %v", err)
			}
			if strings.TrimSpace(in.Task) == "" {
				return "", errors.New("task is empty")
			}
			res, err := sub.Run(ctx, Task{Prompt: in.Task + "\n\nInvestigate with the tools, then answer in text: what you found, " +
				"citing file:line for each claim. Your answer is all the asker sees."})
			if err != nil {
				return "", fmt.Errorf("the subagent failed: %v", err)
			}
			return res.Answer, nil
		},
	}
}
