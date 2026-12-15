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
	// ends the run, and on the last turn the model is made to call it. Nil
	// takes the model's first turn that calls no tool as the answer, its text
	// in Result.Answer; on the last turn the model is made to answer in text.
	Submit *Submit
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
	// Log, when set, gets a line per turn and per tool call — os.Stderr,
	// which the server logs, is the usual place. Stdout is the plugin's
	// answer, so never that.
	Log io.Writer

	// logPrefix tells a subagent's lines (DelegateTool) from its parent's.
	logPrefix string
}

const (
	DefaultMaxTurns      = 20
	DefaultMaxToolOutput = 30000
	DefaultToolTimeout   = 2 * time.Minute
	DefaultFinishReserve = 45 * time.Second
)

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
	maxTurns := orDefault(a.MaxTurns, DefaultMaxTurns)
	reserve := orDefault(a.FinishReserve, DefaultFinishReserve)

	byName := make(map[string]Tool, len(a.Tools))
	specs := make([]ChatTool, 0, len(a.Tools)+1)
	for _, tl := range a.Tools {
		byName[tl.Name] = tl
		specs = append(specs, tl.ChatTool)
	}
	if task.Submit != nil {
		specs = append(specs, task.Submit.ChatTool)
	}

	conv := a.Model.StartChat(a.System, specs)
	conv.AddUser(task.Prompt)

	var res Result
	var rejected error
	for turn := 1; turn <= maxTurns; turn++ {
		res.Turns = turn
		last := turn == maxTurns
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < reserve {
			last = true
		}

		reply, last, err := a.next(ctx, conv, task, last, reserve)
		if err != nil {
			return res, fmt.Errorf("turn %d: %w", turn, err)
		}
		a.logf("turn %d: %d tool call(s), %d bytes of text", turn, len(reply.ToolCalls), len(reply.Text))
		// The answer is the text of the turn that ends the run, not
		// what the model said along the way.
		res.Answer = strings.TrimSpace(reply.Text)

		if len(reply.ToolCalls) == 0 {
			if task.Submit == nil {
				return res, nil
			}
			if last {
				break
			}
			conv.AddUser(fmt.Sprintf("Only a call to %s is read as your answer. Keep working with the tools, or call %s now.",
				task.Submit.Name, task.Submit.Name))
			continue
		}

		results := make([]ToolResult, 0, len(reply.ToolCalls))
		for _, call := range reply.ToolCalls {
			if task.Submit != nil && call.Name == task.Submit.Name {
				record := CallRecord{Turn: turn, Name: call.Name, Args: call.Args}
				err := task.Submit.Accept(call.Args, last)
				if err == nil {
					res.Calls = append(res.Calls, record)
					res.Submitted = call.Args
					a.logf("turn %d: %s accepted", turn, call.Name)
					return res, nil
				}
				record.Err = err.Error()
				res.Calls = append(res.Calls, record)
				rejected = err
				a.logf("turn %d: %s rejected: %v", turn, call.Name, err)
				results = append(results, ToolResult{Call: call, Content: fmt.Sprintf(
					"Error: the answer was not accepted: %v\nFix it and call %s again.", err, task.Submit.Name)})
				continue
			}
			content, record := a.runTool(ctx, byName, call, reserve)
			record.Turn = turn
			res.Calls = append(res.Calls, record)
			results = append(results, ToolResult{Call: call, Content: content})
		}
		if last {
			break
		}
		conv.AddToolResults(results)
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

// next asks the model for a turn, the last one when last is set: one that
// must answer, by calling the submit tool, or in text. Any other turn runs
// only until the deadline less the reserve; a model still thinking then is
// asked again for its answer, so the last turn always has the reserve. It
// says whether the turn was the last.
func (a Agent) next(ctx context.Context, conv Conversation, task Task, last bool, reserve time.Duration) (ChatTurn, bool, error) {
	if !last {
		turnCtx, cancel := untilReserve(ctx, reserve)
		reply, err := conv.Next(turnCtx, "")
		cancel()
		if err == nil || ctx.Err() != nil || turnCtx.Err() == nil {
			return reply, false, err
		}
		a.logf("the deadline is near and the model hasn't answered; asking it to")
	}
	require := NoTool
	if task.Submit != nil {
		require = task.Submit.Name
	}
	reply, err := conv.Next(ctx, require)
	return reply, true, err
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
	return truncateOutput(out, orDefault(a.MaxToolOutput, DefaultMaxToolOutput)), record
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
