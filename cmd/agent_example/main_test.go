package main

import (
	"bytes"
	"context"
	"crs/cmd/internal/pluginkit"
	"crs/decisions"
	"crs/server"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const diff = `diff --git a/lib/greet.go b/lib/greet.go
--- a/lib/greet.go
+++ b/lib/greet.go
@@ -1,3 +1,3 @@
 package lib

-func Greet() string { return "hi" }
+func Greet(name string) string { return "hi " + name }
`

// conv scripts the model's side of a conversation.
type conv struct {
	turns     []pluginkit.ChatTurn
	results   [][]pluginkit.ToolResult
	users     []string
	deadlines []time.Time
}

func (c *conv) AddUser(text string)                           { c.users = append(c.users, text) }
func (c *conv) AddToolResults(results []pluginkit.ToolResult) { c.results = append(c.results, results) }
func (c *conv) Next(ctx context.Context, _ string) (pluginkit.ChatTurn, error) {
	if deadline, ok := ctx.Deadline(); ok {
		c.deadlines = append(c.deadlines, deadline)
	}
	if len(c.turns) == 0 {
		return pluginkit.ChatTurn{}, errors.New("script exhausted")
	}
	turn := c.turns[0]
	c.turns = c.turns[1:]
	return turn, nil
}

type model struct {
	c     *conv
	tools []string
}

func (m *model) StartChat(_ string, tools []pluginkit.ChatTool) pluginkit.Conversation {
	for _, t := range tools {
		m.tools = append(m.tools, t.Name)
	}
	return m.c
}

func call(name, args string) pluginkit.ChatTurn {
	return pluginkit.ChatTurn{ToolCalls: []pluginkit.ToolCall{{ID: name, Name: name, Args: json.RawMessage(args)}}}
}

// decider answers every question yes with probability yes.
type decider struct {
	yes       float64
	asked     []decisions.Request
	deadlines []time.Time
}

func (d *decider) Provider() string { return "gemini" }
func (d *decider) Model() string    { return "gemini-decision-1" }
func (d *decider) Decide(ctx context.Context, req decisions.Request) (*decisions.Response, error) {
	d.asked = append(d.asked, req)
	if deadline, ok := ctx.Deadline(); ok {
		d.deadlines = append(d.deadlines, deadline)
	}
	answers := map[string]decisions.Answer{}
	for key := range req.Questions {
		answers[key] = decisions.Answer{Type: decisions.YesNo, Yes: d.yes}
	}
	return &decisions.Response{Answers: answers}, nil
}

func TestCheckInvestigatesSubmitsAndDecides(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "cmd"), 0o755)
	os.WriteFile(filepath.Join(dir, "cmd", "main.go"), []byte("package main\n\nfunc main() { println(lib.Greet()) }\n"), 0o644)
	ws, err := pluginkit.NewWorkspace(dir, true)
	if err != nil {
		t.Fatal(err)
	}

	c := &conv{turns: []pluginkit.ChatTurn{
		call("search_code", `{"pattern": "Greet\\("}`),
		// Anchored to a context line: sent back.
		call(submitTool, `{"summary": "Greet takes a name now.", "findings": [{"filename": "lib/greet.go", "line": 1, "severity": "error", "content": "x", "evidence": "y"}]}`),
		call(submitTool, `{"summary": "Greet takes a name now.", "findings": [{"filename": "lib/greet.go", "line": 3, "severity": "error", "content": "cmd/main.go still calls Greet() with no argument.", "evidence": "cmd/main.go:3"}]}`),
	}}
	m := &model{c: c}
	d := &decider{yes: 0.83}
	in := input{diff: diff, metadata: pluginkit.PRMetadata{Title: "Greet by name"}, workspace: ws, turns: 10}

	response, err := check(context.Background(), m, "Gemini", d, in)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !strings.Contains(c.results[0][0].Content, "cmd/main.go:3: func main() { println(lib.Greet()) }") {
		t.Errorf("search result = %q", c.results[0][0].Content)
	}
	if !strings.Contains(c.results[1][0].Content, "lib/greet.go:1 is not a line the PR adds") {
		t.Errorf("rejection = %q", c.results[1][0].Content)
	}
	for _, want := range []string{"read_file", "search_code", "read_pr_diff", "delegate", submitTool} {
		found := false
		for _, name := range m.tools {
			found = found || name == want
		}
		if !found {
			t.Errorf("tools %v lack %s", m.tools, want)
		}
	}
	if !strings.Contains(c.users[0], "PR Title: Greet by name") || !strings.Contains(c.users[0], "+     3 | func Greet(name string)") {
		t.Errorf("prompt = %q", c.users[0])
	}

	if len(d.asked) != 1 || !strings.Contains(d.asked[0].Input[0].Text, "cmd/main.go still calls Greet()") {
		t.Errorf("decisions asked %+v", d.asked)
	}

	var out bytes.Buffer
	if err := pluginkit.EncodeResponse(&out, response); err != nil {
		t.Fatal(err)
	}
	parsed := server.ParsePluginOutput(out.String())
	want := []server.PluginAnnotation{{Filename: "lib/greet.go", Line: 3, Severity: "error", Content: "cmd/main.go still calls Greet() with no argument."}}
	if !reflect.DeepEqual(parsed.Annotations, want) {
		t.Errorf("annotations = %+v", parsed.Annotations)
	}
	for _, want := range []string{
		"## Impact Check", "Greet takes a name now.", "### Likely breakage (1)", "_cmd/main.go:3_",
		"**Likelihood of breaking something: 83%** (gemini-decision-1)", "_Gemini, 3 turns, 3 tool calls._",
	} {
		if !strings.Contains(parsed.Body.BodyContent, want) {
			t.Errorf("report lacks %q:\n%s", want, parsed.Body.BodyContent)
		}
	}
}

// TestCheckLeavesTheDecisionItsTime: the agent stops decideTimeout short of
// the run's deadline, so a run that takes all its time still gets a verdict.
func TestCheckLeavesTheDecisionItsTime(t *testing.T) {
	c := &conv{turns: []pluginkit.ChatTurn{call(submitTool, `{"summary": "", "findings": []}`)}}
	d := &decider{yes: 0.1}
	ctx, cancel := context.WithTimeout(context.Background(), decideTimeout+time.Minute)
	defer cancel()
	deadline, _ := ctx.Deadline()
	// One turn, so it is the last, which runs to the agent's deadline.
	response, err := check(ctx, &model{c: c}, "Gemini", d, input{diff: diff, turns: 1})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if len(c.deadlines) != 1 || c.deadlines[0].After(deadline.Add(-decideTimeout)) {
		t.Errorf("the agent ran until %v; the run ends at %v", c.deadlines, deadline)
	}
	if len(d.deadlines) != 1 || time.Until(d.deadlines[0]) < decideTimeout-5*time.Second {
		t.Errorf("the decision has until %v", d.deadlines)
	}
	if !strings.Contains(response.Body.BodyContent, "Likelihood of breaking something: 10%") {
		t.Errorf("body = %q", response.Body.BodyContent)
	}
}

func TestCheckWithoutACheckoutOrDecisions(t *testing.T) {
	c := &conv{turns: []pluginkit.ChatTurn{call(submitTool, `{"summary": "", "findings": []}`)}}
	m := &model{c: c}
	response, err := check(context.Background(), m, "Gemini", nil, input{diff: diff, turns: 5})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if strings.Contains(strings.Join(m.tools, " "), "read_file") || !strings.Contains(strings.Join(m.tools, " "), "read_pr_diff") {
		t.Errorf("tools = %v", m.tools)
	}
	if !strings.Contains(c.users[0], "There is no checkout") {
		t.Errorf("prompt = %q", c.users[0])
	}
	if body := response.Body.BodyContent; !strings.Contains(body, "No breakage found.") || strings.Contains(body, "Likelihood") {
		t.Errorf("body = %q", body)
	}
}
