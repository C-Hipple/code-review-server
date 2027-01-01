package pluginkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// scripted is a conversation whose model side is a list of turns. A turn
// past the end of the script is an error, as a failing API is.
type scripted struct {
	system   string
	tools    []ChatTool
	turns    []ChatTurn
	fails    []error // what the requests fail with, before the first turn
	users    []string
	results  [][]ToolResult
	requires []string
}

func (s *scripted) AddUser(text string) { s.users = append(s.users, text) }
func (s *scripted) AddToolResults(results []ToolResult) {
	s.results = append(s.results, results)
}
func (s *scripted) Next(_ context.Context, require string) (ChatTurn, error) {
	s.requires = append(s.requires, require)
	if len(s.fails) > 0 {
		err := s.fails[0]
		s.fails = s.fails[1:]
		return ChatTurn{}, err
	}
	if len(s.turns) == 0 {
		return ChatTurn{}, errors.New("the API is down")
	}
	turn := s.turns[0]
	s.turns = s.turns[1:]
	return turn, nil
}

// scriptedModel hands out its conversations in order.
type scriptedModel struct {
	convs []*scripted
}

func (m *scriptedModel) StartChat(system string, tools []ChatTool) Conversation {
	if len(m.convs) == 0 {
		return &scripted{system: system, tools: tools}
	}
	c := m.convs[0]
	m.convs = m.convs[1:]
	c.system, c.tools = system, tools
	return c
}

func call(name, args string) ChatTurn {
	return ChatTurn{ToolCalls: []ToolCall{{ID: name + "-id", Name: name, Args: json.RawMessage(args)}}}
}

func echoTool() Tool {
	return Tool{
		ChatTool: ChatTool{Name: "echo", Description: "Echo."},
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			return "echo " + string(args), nil
		},
	}
}

func TestAgentAnswersInTextAfterUsingTools(t *testing.T) {
	conv := &scripted{turns: []ChatTurn{
		call("echo", `{"x":1}`),
		{Text: "  the answer  "},
	}}
	var log bytes.Buffer
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, System: "be useful", Tools: []Tool{echoTool()}, Log: &log}
	res, err := agent.Run(context.Background(), Task{Prompt: "go"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Answer != "the answer" || res.Turns != 2 || len(res.Calls) != 1 || res.Calls[0].Name != "echo" || res.Calls[0].Turn != 1 {
		t.Errorf("result = %+v", res)
	}
	if conv.system != "be useful" || len(conv.tools) != 1 || conv.tools[0].Name != "echo" {
		t.Errorf("chat started with %q, %v", conv.system, conv.tools)
	}
	if len(conv.users) != 1 || conv.users[0] != "go" {
		t.Errorf("users = %q", conv.users)
	}
	if len(conv.results) != 1 || conv.results[0][0].Content != `echo {"x":1}` {
		t.Errorf("results = %+v", conv.results)
	}
	if conv.requires[0] != "" || conv.requires[1] != "" {
		t.Errorf("requires = %q", conv.requires)
	}
	if res.Stats() != "2 turns, 1 tool call" {
		t.Errorf("Stats = %q", res.Stats())
	}
	if !strings.Contains(log.String(), "[agent] turn 1: 1 tool call(s)") || !strings.Contains(log.String(), "echo") {
		t.Errorf("log = %q", log.String())
	}
}

func TestAgentMakesTheModelAnswerInTextOnTheLastTurn(t *testing.T) {
	conv := &scripted{turns: []ChatTurn{call("echo", `{}`), call("echo", `{}`)}}
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, Tools: []Tool{echoTool()}, MaxTurns: 2}
	_, err := agent.Run(context.Background(), Task{Prompt: "go"})
	if !errors.Is(err, ErrNoAnswer) || !strings.Contains(err.Error(), "still calling tools after 2 turns") {
		t.Errorf("Run = %v", err)
	}
	if conv.requires[1] != NoTool {
		t.Errorf("the last turn should forbid tools: %q", conv.requires)
	}
}

func TestAgentRunsToolsUntilTheSubmissionIsAccepted(t *testing.T) {
	conv := &scripted{turns: []ChatTurn{
		{Text: "thinking"}, // no call: nudged
		call("echo", `{}`),
		call("submit", `{"n": -1}`),
		call("submit", `{"n": 3}`),
	}}
	type answer struct {
		N int `json:"n"`
	}
	var got answer
	submit := SubmitJSON(ChatTool{Name: "submit"}, &got, func(a *answer, last bool) error {
		if a.N < 0 {
			return errors.New("n must not be negative")
		}
		a.N *= 2
		return nil
	})
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, Tools: []Tool{echoTool()}}
	res, err := agent.Run(context.Background(), Task{Prompt: "go", Submit: submit})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got.N != 6 || string(res.Submitted) != `{"n": 3}` || res.Turns != 4 || res.Answer != "" {
		t.Errorf("got %+v, result %+v", got, res)
	}
	if len(conv.tools) != 2 || conv.tools[1].Name != "submit" {
		t.Errorf("tools = %v", conv.tools)
	}
	if len(conv.users) != 2 || !strings.Contains(conv.users[1], "Only a call to submit is read as your answer") {
		t.Errorf("users = %q", conv.users)
	}
	rejected := conv.results[1][0].Content
	if !strings.Contains(rejected, "n must not be negative") || !strings.Contains(rejected, "call submit again") {
		t.Errorf("rejection = %q", rejected)
	}
	if len(res.Calls) != 3 || res.Calls[1].Err == "" || res.Calls[2].Err != "" {
		t.Errorf("calls = %+v", res.Calls)
	}
}

func TestAgentForcesTheSubmissionOnTheLastTurn(t *testing.T) {
	var lasts []bool
	submit := &Submit{ChatTool: ChatTool{Name: "submit"}, Accept: func(_ json.RawMessage, last bool) error {
		lasts = append(lasts, last)
		return errors.New("not good enough")
	}}
	// An answer that is refused is asked for once more, and no more than that.
	conv := &scripted{turns: []ChatTurn{call("echo", `{}`), call("submit", `{}`), call("submit", `{}`), call("submit", `{}`)}}
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, Tools: []Tool{echoTool()}, MaxTurns: 2}
	_, err := agent.Run(context.Background(), Task{Prompt: "go", Submit: submit})
	if !errors.Is(err, ErrNoAnswer) || !strings.Contains(err.Error(), "not good enough") {
		t.Errorf("Run = %v", err)
	}
	if strings.Join(conv.requires, ",") != ",submit,submit" {
		t.Errorf("requires = %q", conv.requires)
	}
	if !slices.Equal(lasts, []bool{true, true}) {
		t.Errorf("Accept saw last = %v", lasts)
	}
	if got := conv.results[1][0].Content; !strings.Contains(got, "not good enough") {
		t.Errorf("the model wasn't told what was wrong: %q", got)
	}

	// Without an answer to that, what was wrong with the first still says why.
	conv = &scripted{turns: []ChatTurn{call("echo", `{}`), call("submit", `{}`)}}
	agent.Model = &scriptedModel{convs: []*scripted{conv}}
	if _, err := agent.Run(context.Background(), Task{Prompt: "go", Submit: submit}); !errors.Is(err, ErrNoAnswer) || !strings.Contains(err.Error(), "not good enough") {
		t.Errorf("Run = %v", err)
	}

	// A model that never calls it at all.
	conv = &scripted{turns: []ChatTurn{call("echo", `{}`), {Text: "no"}, {Text: "no"}}}
	agent.Model = &scriptedModel{convs: []*scripted{conv}}
	if _, err := agent.Run(context.Background(), Task{Prompt: "go", Submit: submit}); !errors.Is(err, ErrNoAnswer) ||
		!strings.Contains(err.Error(), "did not call submit within 3 turns") {
		t.Errorf("Run = %v", err)
	}
	// And one that does when asked again.
	submit.Accept = func(json.RawMessage, bool) error { return nil }
	conv = &scripted{turns: []ChatTurn{call("echo", `{}`), {Text: "no"}, call("submit", `{"ok":true}`)}}
	agent.Model = &scriptedModel{convs: []*scripted{conv}}
	if res, err := agent.Run(context.Background(), Task{Prompt: "go", Submit: submit}); err != nil || string(res.Submitted) != `{"ok":true}` {
		t.Errorf("Run = %+v, %v", res, err)
	}
}

func TestAgentSubmitsWhenTheDeadlineIsNear(t *testing.T) {
	conv := &scripted{turns: []ChatTurn{call("submit", `{}`)}}
	submit := &Submit{ChatTool: ChatTool{Name: "submit"}, Accept: func(json.RawMessage, bool) error { return nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, FinishReserve: time.Minute}
	if _, err := agent.Run(ctx, Task{Prompt: "go", Submit: submit}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if conv.requires[0] != "submit" {
		t.Errorf("requires = %q", conv.requires)
	}
}

// TestAgentKeepsTheReserveFromASlowTool: a tool that would run past the
// deadline less the reserve is stopped there, so the answer still has it.
func TestAgentKeepsTheReserveFromASlowTool(t *testing.T) {
	slow := Tool{ChatTool: ChatTool{Name: "slow"}, Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}}
	conv := &scripted{turns: []ChatTurn{call("slow", `{}`), call("submit", `{}`)}}
	submit := &Submit{ChatTool: ChatTool{Name: "submit"}, Accept: func(json.RawMessage, bool) error { return nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, Tools: []Tool{slow}, FinishReserve: 2 * time.Second}
	if _, err := agent.Run(ctx, Task{Prompt: "go", Submit: submit}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ctx.Err() != nil {
		t.Error("the tool ran to the deadline")
	}
	if got := conv.results[0][0].Content; !strings.Contains(got, "stopped to leave time for your answer") {
		t.Errorf("tool result = %q", got)
	}
	if strings.Join(conv.requires, ",") != ",submit" {
		t.Errorf("requires = %q, want the second turn to be the last", conv.requires)
	}
}

// slowConversation's model takes until its context ends to choose a tool,
// and answers when made to.
type slowConversation struct{ scripted }

func (s *slowConversation) Next(ctx context.Context, require string) (ChatTurn, error) {
	if require == "" {
		s.requires = append(s.requires, require)
		<-ctx.Done()
		return ChatTurn{}, ctx.Err()
	}
	return s.scripted.Next(ctx, require)
}

type conversationModel struct{ conv Conversation }

func (m conversationModel) StartChat(string, []ChatTool) Conversation { return m.conv }

// TestAgentAsksForTheAnswerWhenATurnRunsIntoTheReserve: a turn the model is
// still on at the deadline less the reserve is asked again, as the last.
func TestAgentAsksForTheAnswerWhenATurnRunsIntoTheReserve(t *testing.T) {
	conv := &slowConversation{scripted{turns: []ChatTurn{call("submit", `{"ok":true}`)}}}
	submit := &Submit{ChatTool: ChatTool{Name: "submit"}, Accept: func(json.RawMessage, bool) error { return nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	agent := Agent{Model: conversationModel{conv}, FinishReserve: 2 * time.Second}
	res, err := agent.Run(ctx, Task{Prompt: "go", Submit: submit})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ctx.Err() != nil {
		t.Error("the turn ran to the deadline")
	}
	if string(res.Submitted) != `{"ok":true}` || res.Turns != 1 || strings.Join(conv.requires, ",") != ",submit" {
		t.Errorf("result = %+v, requires = %q", res, conv.requires)
	}
}

// TestAgentSaysWhenTheTurnsRunOut: a model that has to submit is told once that
// few turns are left, and on the last that it is the last.
func TestAgentSaysWhenTheTurnsRunOut(t *testing.T) {
	turns := []ChatTurn{}
	for range 6 {
		turns = append(turns, call("echo", `{}`))
	}
	conv := &scripted{turns: append(turns, call("submit", `{}`))}
	submit := &Submit{ChatTool: ChatTool{Name: "submit"}, Accept: func(json.RawMessage, bool) error { return nil }}
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, Tools: []Tool{echoTool()}, MaxTurns: 7}
	if _, err := agent.Run(context.Background(), Task{Prompt: "go", Submit: submit}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{
		"go",
		"You have about 4 turns left, and the last is for your answer. Use them for what matters most, and call submit before they run out.",
		"This is your last turn: call submit now, with everything you have so far.",
	}
	if !slices.Equal(conv.users, want) {
		t.Errorf("the model was told %q, want %q", conv.users, want)
	}

	// One that answers in text is only made to, as a chat's turn is.
	conv = &scripted{turns: []ChatTurn{call("echo", `{}`), {Text: "done"}}}
	agent.Model, agent.MaxTurns = &scriptedModel{convs: []*scripted{conv}}, 2
	if _, err := agent.Run(context.Background(), Task{Prompt: "go"}); err != nil || len(conv.users) != 1 {
		t.Errorf("without a submit tool: %v, told %q", err, conv.users)
	}
}

func TestTurnsLeft(t *testing.T) {
	reserve := time.Minute
	for _, tc := range []struct {
		name          string
		turn, max     int
		elapsed, left time.Duration // left is until the deadline; 0 for none
		want          int
	}{
		{"no deadline", 5, 20, 10 * time.Minute, 0, 15},
		{"time for all of them", 5, 20, 10 * time.Second, 5 * time.Minute, 15},
		{"slow turns", 4, 20, 2 * time.Minute, 3*time.Minute + 10*time.Second, 5}, // four of half a minute, and the answer
		{"into the reserve", 4, 20, 2 * time.Minute, 30 * time.Second, 1},
		{"the one before the last", 19, 20, time.Second, time.Hour, 1},
	} {
		ctx := context.Background()
		if tc.left > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, tc.left)
			defer cancel()
		}
		if got := turnsLeft(ctx, time.Now().Add(-tc.elapsed), tc.turn, tc.max, reserve); got != tc.want {
			t.Errorf("%s: %d turns left, want %d", tc.name, got, tc.want)
		}
	}
}

// TestAgentAnswerIsTheLastTurnsText: what the model says on the way to its
// answer isn't the answer.
func TestAgentAnswerIsTheLastTurnsText(t *testing.T) {
	thinking := call("echo", `{}`)
	thinking.Text = "Let me look first."
	conv := &scripted{turns: []ChatTurn{thinking, call("submit", `{}`)}}
	submit := &Submit{ChatTool: ChatTool{Name: "submit"}, Accept: func(json.RawMessage, bool) error { return nil }}
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, Tools: []Tool{echoTool()}}
	res, err := agent.Run(context.Background(), Task{Prompt: "go", Submit: submit})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Answer != "" {
		t.Errorf("Answer = %q, want none beside the submit call", res.Answer)
	}
}

func TestAgentHandsToolFailuresBackToTheModel(t *testing.T) {
	failing := Tool{ChatTool: ChatTool{Name: "fail"}, Run: func(context.Context, json.RawMessage) (string, error) {
		return "", errors.New("no such file")
	}}
	panicking := Tool{ChatTool: ChatTool{Name: "panic"}, Run: func(context.Context, json.RawMessage) (string, error) {
		panic("boom")
	}}
	big := Tool{ChatTool: ChatTool{Name: "big"}, Run: func(context.Context, json.RawMessage) (string, error) {
		return strings.Repeat("é", 100), nil
	}}
	conv := &scripted{turns: []ChatTurn{
		{ToolCalls: []ToolCall{{Name: "fail"}, {Name: "panic"}, {Name: "missing"}, {Name: "big"}}},
		{Text: "done"},
	}}
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, Tools: []Tool{failing, panicking, big}, MaxToolOutput: 51}
	res, err := agent.Run(context.Background(), Task{Prompt: "go"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := conv.results[0]
	if got[0].Content != "Error: no such file" {
		t.Errorf("fail = %q", got[0].Content)
	}
	if !strings.Contains(got[1].Content, "the tool failed: boom") {
		t.Errorf("panic = %q", got[1].Content)
	}
	if !strings.Contains(got[2].Content, `there is no tool named "missing"`) {
		t.Errorf("missing = %q", got[2].Content)
	}
	// Cut to whole runes: 50 bytes is 25 of them.
	if !strings.HasPrefix(got[3].Content, strings.Repeat("é", 25)+"\n... [150 more bytes left out") {
		t.Errorf("big = %q", got[3].Content)
	}
	if len(res.Calls) != 4 || res.Calls[0].Err == "" || res.Calls[3].Err != "" {
		t.Errorf("calls = %+v", res.Calls)
	}
}

func TestAgentTimesOutASlowTool(t *testing.T) {
	slow := Tool{ChatTool: ChatTool{Name: "slow"}, Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}}
	// One that ignores its context is left behind rather than waited for.
	stuck := make(chan struct{})
	defer close(stuck)
	deaf := Tool{ChatTool: ChatTool{Name: "deaf"}, Run: func(context.Context, json.RawMessage) (string, error) {
		<-stuck
		return "too late", nil
	}}
	conv := &scripted{turns: []ChatTurn{
		{ToolCalls: []ToolCall{{Name: "slow"}, {Name: "deaf"}}},
		{Text: "done"},
	}}
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, Tools: []Tool{slow, deaf}, ToolTimeout: 20 * time.Millisecond}
	start := time.Now()
	if _, err := agent.Run(context.Background(), Task{Prompt: "go"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("the run waited %s for a tool that ignores its context", elapsed)
	}
	for i, r := range conv.results[0] {
		if r.Content != "Error: the call took longer than 20ms and was stopped" {
			t.Errorf("result %d = %q", i, r.Content)
		}
	}
}

func TestAgentPassesModelErrorsThrough(t *testing.T) {
	agent := Agent{Model: &scriptedModel{convs: []*scripted{{}}}}
	if _, err := agent.Run(context.Background(), Task{Prompt: "go"}); err == nil || !strings.Contains(err.Error(), "turn 1: the API is down") {
		t.Errorf("Run = %v", err)
	}
	if _, err := (Agent{}).Run(context.Background(), Task{}); err == nil {
		t.Error("an agent without a model should fail")
	}
}

func TestDelegateToolRunsASubagent(t *testing.T) {
	main := &scripted{turns: []ChatTurn{
		call("delegate", `{"task": "who calls Foo?"}`),
		{Text: "Foo is called once."},
	}}
	sub := &scripted{turns: []ChatTurn{call("echo", `{}`), {Text: "bar.go:3 calls Foo"}}}
	model := &scriptedModel{convs: []*scripted{main, sub}}
	agent := Agent{Model: model, System: "sys", Tools: []Tool{echoTool()}, MaxTurns: 8}
	agent.Tools = append(agent.Tools, agent.DelegateTool(0))

	res, err := agent.Run(context.Background(), Task{Prompt: "go"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Answer != "Foo is called once." {
		t.Errorf("answer = %q", res.Answer)
	}
	if main.results[0][0].Content != "bar.go:3 calls Foo" {
		t.Errorf("delegate result = %q", main.results[0][0].Content)
	}
	if !strings.HasPrefix(sub.users[0], "who calls Foo?") || sub.system != "sys" {
		t.Errorf("subagent prompt = %q, system %q", sub.users, sub.system)
	}
	// The subagent has the tools but can't delegate again.
	if len(sub.tools) != 1 || sub.tools[0].Name != "echo" {
		t.Errorf("subagent tools = %v", sub.tools)
	}
	// It gets half the parent's turns, four, so neither of its two was its
	// last.
	if len(sub.requires) != 2 || sub.requires[1] != "" {
		t.Errorf("subagent requires = %q", sub.requires)
	}
}

func TestSubmitJSONRejectsArgumentsThatDontDecode(t *testing.T) {
	var out struct{ N int }
	submit := SubmitJSON(ChatTool{Name: "submit"}, &out, nil)
	if err := submit.Accept(json.RawMessage(`{"N": "x"}`), false); err == nil || !strings.Contains(err.Error(), "not the object submit takes") {
		t.Errorf("Accept = %v", err)
	}
	if err := submit.Accept(json.RawMessage(`{"N": 2}`), false); err != nil || out.N != 2 {
		t.Errorf("Accept = %v, out %+v", err, out)
	}
}

// TestAgentAsksOnceWhenTheModelFails checks that a request the model failed
// is not asked again as the last turn: only one the reserve cut short is.
func TestAgentAsksOnceWhenTheModelFails(t *testing.T) {
	for _, withDeadline := range []bool{false, true} {
		conv := &scripted{}
		ctx := context.Background()
		if withDeadline {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, time.Hour)
			defer cancel()
		}
		_, err := Agent{Model: &scriptedModel{convs: []*scripted{conv}}}.Run(ctx, Task{Prompt: "hi"})
		if err == nil || !strings.Contains(err.Error(), "the API is down") {
			t.Errorf("deadline %v: err = %v", withDeadline, err)
		}
		if len(conv.requires) != 1 {
			t.Errorf("deadline %v: asked %d times (%q), want once", withDeadline, len(conv.requires), conv.requires)
		}
	}
}

// TestAgentAsksAgainAfterAFailureThatMayPass: one overloaded server among a
// review's dozen requests shouldn't end the review.
func TestAgentAsksAgainAfterAFailureThatMayPass(t *testing.T) {
	overloaded := &APIError{StatusCode: 503, Message: "The model is overloaded."}
	run := func(ctx context.Context, waits []time.Duration, fails ...error) (Result, *scripted, error) {
		conv := &scripted{fails: fails, turns: []ChatTurn{{Text: "done"}}}
		res, err := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, RetryWaits: waits}.Run(ctx, Task{Prompt: "go"})
		return res, conv, err
	}
	soon := []time.Duration{time.Millisecond, time.Millisecond}

	res, conv, err := run(context.Background(), soon, overloaded, overloaded)
	if err != nil || res.Answer != "done" || res.Turns != 1 || len(conv.requires) != 3 {
		t.Errorf("after two failures: %+v, %v, %d requests", res, err, len(conv.requires))
	}
	if _, conv, err = run(context.Background(), soon, overloaded, overloaded, overloaded); !errors.Is(err, overloaded) || len(conv.requires) != 3 {
		t.Errorf("one failure too many: %v after %d requests", err, len(conv.requires))
	}
	if _, conv, err = run(context.Background(), soon, &APIError{StatusCode: 403, Message: "no such key"}); err == nil || len(conv.requires) != 1 {
		t.Errorf("a refused key: %v after %d requests", err, len(conv.requires))
	}
	if _, conv, err = run(context.Background(), nil, overloaded); !errors.Is(err, overloaded) || len(conv.requires) != 1 {
		t.Errorf("an agent that wasn't told to: %v after %d requests", err, len(conv.requires))
	}

	// A wait ends with the run, and the failure is what is reported.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, _, err = run(ctx, []time.Duration{time.Minute}, overloaded); !errors.Is(err, overloaded) || time.Since(start) > 10*time.Second {
		t.Errorf("a run out of time: %v after %s", err, time.Since(start))
	}
}
