package server

import (
	"context"
	"crs/chat"
	"crs/config"
	"crs/internal/pluginkit"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// chatTools are the server's tools the built-in chat agent gets for
// acme/widgets#42, by name.
func chatTools(t *testing.T) map[string]pluginkit.Tool {
	t.Helper()
	tools := map[string]pluginkit.Tool{}
	for _, tool := range chatReviewTools(context.Background(), chat.PRContext{Owner: aiOwner, Repo: aiRepo, Number: aiNumber, Diff: aiTestDiff}) {
		tools[tool.Name] = tool
	}
	return tools
}

func callChatTool(t *testing.T, tools map[string]pluginkit.Tool, name string, args any) (string, error) {
	t.Helper()
	tool, ok := tools[name]
	if !ok {
		t.Fatalf("no tool %s", name)
	}
	raw, _ := json.Marshal(args)
	return tool.Run(context.Background(), raw)
}

func mustContain(t *testing.T, what, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("%s doesn't say %q:\n%s", what, want, got)
		}
	}
}

func TestTheBuiltinChatAgentGetsTheReviewTools(t *testing.T) {
	aiTestSetup(t, nil)
	var names []string
	for name := range chatTools(t) {
		names = append(names, name)
	}
	slices.Sort(names)
	want := []string{"add_local_comment", "get_ai_feature_output", "get_plugin_output", "list_ai_features",
		"list_local_comments", "list_plugins", "run_plugin"}
	if !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}

	// The protocol the config's [Chat.Builtin] names is the server's.
	p, ok := chat.LookupProtocol(config.ChatProtocolBuiltin)
	if !ok {
		t.Fatal("no builtin protocol registered")
	}
	b, ok := p("builtin", func() config.ChatBackendSettings { return config.ChatBackendSettings{} }).(*chat.BuiltinBackend)
	if !ok || b.Tools == nil {
		t.Fatalf("the builtin protocol's backend has no server tools: %#v", b)
	}

	config.SetC(config.Config{})
	if tools := chatReviewTools(context.Background(), chat.PRContext{Owner: aiOwner, Repo: aiRepo, Number: aiNumber}); tools != nil {
		t.Errorf("tools without a database = %d, want none", len(tools))
	}
}

func TestChatPluginToolsSayWhereEachResultStands(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	cfg := config.C()
	cfg.Plugins = []config.Plugin{
		{Name: "lint", Command: "true"},
		{Name: "summary", Command: "true"},
		{Name: "deep-review", Command: "true", OnlyOnDemand: true},
		{Name: "licenses", Command: "true"},
		{Name: "slow-scan", Command: "true"},
	}
	config.SetC(cfg)
	lint := `{"body": {"body_type": "markdown", "body_content": "Two warnings."},
		"annotations": [{"filename": "src/main.ts", "line": 2, "severity": "warning", "content": "unused import"},
		                {"filename": "src/greet.ts", "line": 5, "severity": "error", "content": "missing doc"}]}`
	for _, r := range []struct{ name, result, status, sha string }{
		{"lint", lint, "success", "sha-1"},
		{"summary", "An older summary.", "success", "sha-0"},
		{"deep-review", "", "deferred", "sha-1"},
		{"slow-scan", "", "pending", "sha-1"},
	} {
		if _, err := db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, r.name, r.result, r.status, r.sha, "automatic"); err != nil {
			t.Fatal(err)
		}
	}
	tools := chatTools(t)

	list, err := callChatTool(t, tools, "list_plugins", nil)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "list_plugins", list,
		"- lint: success", "(2 annotations)",
		"- summary: success, for an older head (sha-0; the PR is at sha-1)",
		"- deep-review: not run: it runs only when asked (run_plugin)",
		"- licenses: not run yet",
		"- slow-scan: running")

	out, err := callChatTool(t, tools, "get_plugin_output", map[string]string{"plugin": "LINT"})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "get_plugin_output", out, "lint: success", "Two warnings.",
		"- src/greet.ts:5 [error]: missing doc", "- src/main.ts:2 [warning]: unused import")
	if strings.Index(out, "src/greet.ts:5") > strings.Index(out, "src/main.ts:2") {
		t.Errorf("annotations aren't in file order:\n%s", out)
	}

	out, _ = callChatTool(t, tools, "get_plugin_output", map[string]string{"plugin": "licenses"})
	mustContain(t, "a plugin never run", out, "not run yet", "run_plugin runs it")
	out, _ = callChatTool(t, tools, "get_plugin_output", map[string]string{"plugin": "slow-scan"})
	mustContain(t, "a running plugin", out, "still running")

	if _, err := callChatTool(t, tools, "get_plugin_output", map[string]string{"plugin": "nope"}); err == nil ||
		!strings.Contains(err.Error(), "lint, summary, deep-review, licenses, slow-scan") {
		t.Errorf("an unknown plugin: err = %v, want the plugins named", err)
	}
}

func TestChatRunPluginRunsItAtTheHeadAndReadsItsOutput(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	dir := t.TempDir()
	script := filepath.Join(dir, "lint.sh")
	argsFile := filepath.Join(dir, "args")
	os.WriteFile(script, []byte(`#!/bin/sh
echo "$@" > `+argsFile+`
echo '{"body": {"body_type": "markdown", "body_content": "Looks tidy."}, "annotations": [{"filename": "src/main.ts", "line": 3, "severity": "info", "content": "fine"}]}'
`), 0o755)
	cfg := config.C()
	cfg.Plugins = []config.Plugin{{Name: "lint", Command: script, OnlyOnDemand: true}}
	config.SetC(cfg)

	out, err := callChatTool(t, chatTools(t), "run_plugin", map[string]string{"plugin": "lint"})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "run_plugin", out, "lint: success", "Looks tidy.", "- src/main.ts:3 [info]: fine")
	if strings.Contains(out, "older head") {
		t.Errorf("the run isn't at the head:\n%s", out)
	}
	args, _ := os.ReadFile(argsFile)
	mustContain(t, "the plugin's command line", string(args), "--number 42", "--call-type explicit")

	row, ok, err := db.GetPluginResultRow(aiOwner, aiRepo, aiNumber, "lint")
	if err != nil || !ok || row.SHA != "sha-1" || row.Status != "success" {
		t.Errorf("stored result = %+v (found %v, %v)", row, ok, err)
	}
}

func TestChatRunPluginRunsEachPluginOnceAndAFewATurn(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	script := filepath.Join(dir, "check.sh")
	os.WriteFile(script, []byte("#!/bin/sh\necho run >> "+runs+"\necho 'Fine.'\n"), 0o755)
	cfg := config.C()
	for _, name := range []string{"one", "two", "three", "four"} {
		cfg.Plugins = append(cfg.Plugins, config.Plugin{Name: name, Command: script})
	}
	config.SetC(cfg)
	ran := func() int {
		raw, _ := os.ReadFile(runs)
		return strings.Count(string(raw), "run")
	}

	turn := chatTools(t)
	if _, err := callChatTool(t, turn, "run_plugin", map[string]string{"plugin": "one"}); err != nil {
		t.Fatal(err)
	}
	out, err := callChatTool(t, turn, "run_plugin", map[string]string{"plugin": "one"})
	if err != nil || ran() != 1 {
		t.Fatalf("a second run of one in a turn: %d runs, %v", ran(), err)
	}
	mustContain(t, "a plugin asked for again", out, "wasn't run again", "Fine.")
	for _, name := range []string{"two", "three"} {
		if _, err := callChatTool(t, turn, "run_plugin", map[string]string{"plugin": name}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := callChatTool(t, turn, "run_plugin", map[string]string{"plugin": "four"}); err == nil ||
		!strings.Contains(err.Error(), "ask the reviewer") || ran() != 3 {
		t.Errorf("a fourth plugin in a turn: %d runs, err = %v", ran(), err)
	}

	// The next turn may run them again.
	if _, err := callChatTool(t, chatTools(t), "run_plugin", map[string]string{"plugin": "one"}); err != nil || ran() != 4 {
		t.Errorf("the next turn: %d runs, %v", ran(), err)
	}
}

func TestChatAIFeatureToolsReadWhatEachFeatureFound(t *testing.T) {
	db := aiTestSetup(t, []config.AIFeature{{ID: "stub", Enabled: true}})
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	useAIRunner(t, &stubFeature{id: "stub"}, &stubFeature{id: "idle"})
	var run RunAIFeatureReply
	if err := (&RPCHandler{}).RunAIFeature(&RunAIFeatureArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber, Feature: "stub"}, &run); err != nil {
		t.Fatal(err)
	}
	waitForAIRun(t, "stub")
	tools := chatTools(t)

	list, err := callChatTool(t, tools, "list_ai_features", nil)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "list_ai_features", list, "- stub (Stub stub), enabled: success", "- idle (Stub idle), not enabled: not run for this PR")

	out, err := callChatTool(t, tools, "get_ai_feature_output", map[string]string{"feature": "Stub stub"})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "get_ai_feature_output", out, "Stub stub (stub): success", "report for sha-1", "- src/main.ts:2 [warning]: look here")

	out, _ = callChatTool(t, tools, "get_ai_feature_output", map[string]string{"feature": "idle"})
	mustContain(t, "a feature not run", out, "not run for this PR")
	if _, err := callChatTool(t, tools, "get_ai_feature_output", map[string]string{"feature": "nope"}); err == nil ||
		!strings.Contains(err.Error(), "stub, idle") {
		t.Errorf("an unknown feature: err = %v, want the features named", err)
	}
}

func TestChatLocalCommentToolsCommentOnTheLinesTheDiffShows(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	w, notes := lines(t)
	saved := notifier
	notifier = newNotifier(w)
	notifier.Subscribe(time.Hour)
	drain(notes)
	t.Cleanup(func() {
		notifier.Unsubscribe()
		notifier = saved
	})
	tools := chatTools(t)

	if out, err := callChatTool(t, tools, "list_local_comments", nil); err != nil || !strings.Contains(out, "no pending comments") {
		t.Errorf("list_local_comments on none = %q, %v", out, err)
	}

	// The reviewer's own, on the removed line of src/main.ts (row 2).
	body := "Why drop the log?"
	if _, err := db.InsertLocalComment(aiOwner, aiRepo, aiNumber, "src/main.ts", 2, &body, nil); err != nil {
		t.Fatal(err)
	}
	// src/greet.ts's hunk starts at line 3: line 5, the added field, is its third row.
	out, err := callChatTool(t, tools, "add_local_comment", map[string]any{"path": "src/greet.ts", "line": 5, "body": "Should this be optional?\n"})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "add_local_comment", out, "on src/greet.ts:5", "only when they submit")
	comments, err := db.GetLocalCommentsForPR(aiOwner, aiRepo, aiNumber)
	if err != nil || len(comments) != 2 {
		t.Fatalf("comments = %+v, %v", comments, err)
	}
	added := comments[1]
	if added.Filename != "src/greet.ts" || added.Position != 3 || added.Body == nil || *added.Body != "Should this be optional?" || added.ReplyToID != nil {
		t.Errorf("stored comment = %+v", added)
	}
	var n struct {
		Method string      `json:"method"`
		Params []PRUpdated `json:"params"`
	}
	line := nextLine(t, notes, time.Second)
	if err := json.Unmarshal([]byte(line), &n); err != nil || n.Method != PRUpdatedMethod || len(n.Params) != 1 {
		t.Fatalf("notification = %s (%v)", line, err)
	}
	if got := n.Params[0]; got.Number != aiNumber || got.Event != ChatLocalCommentEvent ||
		!slices.Equal(got.Changes, []string{ChangeLocalComments}) || !strings.Contains(got.Summary, "src/greet.ts:5") {
		t.Errorf("PRUpdated = %+v", got)
	}

	out, err = callChatTool(t, tools, "list_local_comments", nil)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "list_local_comments", out, "2 pending comment(s)",
		"src/main.ts (removed line 2):\n  Why drop the log?", "src/greet.ts:5:\n  Should this be optional?")

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"path": "src/greet.ts", "line": 40, "body": "x"}, "lines 3-6"},
		{map[string]any{"path": "src/main.ts", "line": 9, "body": "x"}, "lines 1-3"},
		{map[string]any{"path": "README.md", "line": 1, "body": "x"}, "not one of the files the PR changes"},
		{map[string]any{"path": "src/greet.ts", "line": 5, "body": "  "}, "empty"},
	} {
		if _, err := callChatTool(t, tools, "add_local_comment", c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("add_local_comment %v: err = %v, want it to say %q", c.args, err, c.want)
		}
	}
	if comments, _ := db.GetLocalCommentsForPR(aiOwner, aiRepo, aiNumber); len(comments) != 2 {
		t.Errorf("a refused comment was stored: %d comments", len(comments))
	}
}

func TestLineRanges(t *testing.T) {
	for _, c := range []struct {
		lines []int
		want  string
	}{
		{[]int{7}, "line 7"},
		{[]int{3, 4, 5, 9, 11, 12}, "lines 3-5, 9, 11-12"},
		{nil, "it shows none: the file's diff is only removals"},
	} {
		m := map[int]int{}
		for i, n := range c.lines {
			m[n] = i
		}
		if got := lineRanges(m); got != c.want {
			t.Errorf("lineRanges(%v) = %q, want %q", c.lines, got, c.want)
		}
	}
}
