package server

import (
	"context"
	"crs/config"
	"crs/database"
	"crs/internal/pluginkit"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const mcpTestPR = "acme/widgets#42"

// mcpSession connects an MCP client over the transport.
func mcpSession(t *testing.T, transport mcp.Transport) *mcp.ClientSession {
	t.Helper()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

// mcpInMemory is a client of a new MCP server in this process.
func mcpInMemory(t *testing.T) *mcp.ClientSession {
	t.Helper()
	serverSide, clientSide := mcp.NewInMemoryTransports()
	if _, err := newMCPServer().Connect(t.Context(), serverSide, nil); err != nil {
		t.Fatal(err)
	}
	return mcpSession(t, clientSide)
}

// callMCP calls a tool, giving the text it answered and whether that is an
// error.
func callMCP(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (text string, isError bool) {
	t.Helper()
	res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	for _, c := range res.Content {
		text += c.(*mcp.TextContent).Text
	}
	return text, res.IsError
}

func mustCallMCP(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	text, isError := callMCP(t, s, name, args)
	if isError {
		t.Fatalf("%s %v failed: %s", name, args, text)
	}
	return text
}

// mustRefuseMCP calls a tool that should fail, saying why.
func mustRefuseMCP(t *testing.T, s *mcp.ClientSession, name string, args map[string]any, wants ...string) {
	t.Helper()
	text, isError := callMCP(t, s, name, args)
	if !isError {
		t.Errorf("%s %v succeeded: %s", name, args, text)
	}
	mustContain(t, fmt.Sprintf("%s %v", name, args), text, wants...)
}

func TestMCPToolsSayWhatTheyTakeAndDo(t *testing.T) {
	// Listing them reads nothing: it needs no database.
	config.SetC(config.Config{})
	s := mcpInMemory(t)
	if got := s.InitializeResult(); got.ServerInfo.Name != "crs" || !strings.Contains(got.Instructions, "Nothing here posts to GitHub") {
		t.Errorf("initialize = %+v", got)
	}
	list, err := s.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string][]string{}
	for _, tool := range list.Tools {
		kind := "destructive"
		switch {
		case tool.Annotations.ReadOnlyHint:
			kind = "read-only"
		case tool.Annotations.DestructiveHint != nil && !*tool.Annotations.DestructiveHint:
			kind = "additive"
		}
		kinds[kind] = append(kinds[kind], tool.Name)
		if tool.Description == "" {
			t.Errorf("%s has no description", tool.Name)
		}

		schema := tool.InputSchema.(map[string]any)
		required, _ := schema["required"].([]any)
		properties, _ := schema["properties"].(map[string]any)
		if schema["type"] != "object" {
			t.Errorf("%s's schema is no object: %v", tool.Name, schema)
		}
		for _, name := range required {
			if _, ok := properties[name.(string)]; !ok {
				t.Errorf("%s requires %v, which it doesn't describe", tool.Name, name)
			}
		}
		if tool.Name != "list_reviews" && tool.Name != "list_local_comments" && !slices.Contains(required, any("pr")) {
			t.Errorf("%s doesn't require the PR: %v", tool.Name, required)
		}
	}
	for kind, want := range map[string][]string{
		"read-only": {"get_ai_feature_output", "get_plugin_output", "get_pr", "list_ai_features", "list_local_comments",
			"list_plugins", "list_pr_files", "list_reviews", "read_pr_diff"},
		"additive":    {"add_local_comment", "reply_to_comment", "run_plugin", "sync_pr"},
		"destructive": {"delete_local_comment", "edit_local_comment", "set_review_summary"},
	} {
		if got := slices.Sorted(slices.Values(kinds[kind])); !slices.Equal(got, want) {
			t.Errorf("%s tools = %v, want %v", kind, got, want)
		}
	}
}

func TestMCPReadsAPR(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	addLocalComment(t, db, "src/main.ts", 2, "Why drop the log?", 0)
	s := mcpInMemory(t)

	for _, pr := range []string{mcpTestPR, "ACME/Widgets/42", "https://github.com/acme/widgets/pull/42/files"} {
		mustContain(t, "get_pr "+pr, mustCallMCP(t, s, "get_pr", map[string]any{"pr": pr}),
			"Size: +", "in 0 test files",
			"# acme/widgets#42: Add greeting helper", "State: open, by @alice, alice/greeting into main, at sha-1",
			"Local comments, not on GitHub: 1",
			"@bob commented, ", "  A question.",
			"@dave, ", "  Please mention the new flag in the README.",
			"### src/greet.ts:3 (resolved)", "Comment 5001, @bob, ", "  Should punctuation have a default?", "Comment 5002, @alice, ",
			"### src/main.ts:2\n")
	}
	if out := mustCallMCP(t, s, "get_pr", map[string]any{"pr": mcpTestPR}); strings.Contains(out, "Why drop the log?") {
		t.Errorf("get_pr passes a local comment for one on GitHub:\n%s", out)
	}

	mustContain(t, "list_pr_files", mustCallMCP(t, s, "list_pr_files", map[string]any{"pr": mcpTestPR}), "src/greet.ts", "src/main.ts")
	mustContain(t, "read_pr_diff", mustCallMCP(t, s, "read_pr_diff", map[string]any{"pr": mcpTestPR, "path": "src/greet.ts"}), "punctuation: string;")

	mustRefuseMCP(t, s, "get_pr", map[string]any{"pr": "widgets 42"}, "owner/repo")
	mustRefuseMCP(t, s, "get_pr", nil, "owner/repo")
}

func TestMCPListsTheReviews(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	s := mcpInMemory(t)
	mustContain(t, "an empty list", mustCallMCP(t, s, "list_reviews", nil), "The review list is empty")

	putPRInSection(t, db, "Needs Review")
	putPRInSection(t, db, "Mine")
	out := mustCallMCP(t, s, "list_reviews", nil)
	mustContain(t, "list_reviews", out, "## Needs Review (1)", "## Mine (1)", "- acme/widgets#42: Add greeting helper\n", "open")

	out = mustCallMCP(t, s, "list_reviews", map[string]any{"section": "needs review"})
	mustContain(t, "one section", out, "## Needs Review (1)", "acme/widgets#42")
	if strings.Contains(out, "Mine") {
		t.Errorf("another section is listed:\n%s", out)
	}
	mustRefuseMCP(t, s, "list_reviews", map[string]any{"section": "Later"}, `no section "Later"`, "Needs Review", "Mine")
}

func TestMCPWritesLocalComments(t *testing.T) {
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
	announced := func(want string) {
		t.Helper()
		var n struct {
			Method string      `json:"method"`
			Params []PRUpdated `json:"params"`
		}
		line := nextLine(t, notes, time.Second)
		if err := json.Unmarshal([]byte(line), &n); err != nil || n.Method != PRUpdatedMethod || len(n.Params) != 1 {
			t.Fatalf("notification = %s (%v)", line, err)
		}
		if got := n.Params[0]; got.Number != aiNumber || got.Event != MCPLocalCommentEvent ||
			!slices.Equal(got.Changes, []string{ChangeLocalComments}) || !strings.Contains(got.Summary, want) {
			t.Errorf("PRUpdated = %+v, want its summary to say %q", got, want)
		}
	}
	stored := func(id int64) database.LocalComment {
		t.Helper()
		all, err := db.GetLocalCommentsForPR(aiOwner, aiRepo, aiNumber)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(all, func(c database.LocalComment) bool { return c.ID == id })
		if i < 0 {
			t.Fatalf("no local comment %d in %+v", id, all)
		}
		return all[i]
	}
	s := mcpInMemory(t)
	call := func(name string, args map[string]any) string {
		t.Helper()
		args["pr"] = "acme/Widgets#42" // stored under the names the PR has
		return mustCallMCP(t, s, name, args)
	}
	mustContain(t, "none", mustCallMCP(t, s, "list_local_comments", nil), "No local comments on any PR")

	out := call("add_local_comment", map[string]any{"path": "src/greet.ts", "line": 5, "body": "Should this be optional?"})
	mustContain(t, "add_local_comment", out, "Added pending comment #1 on src/greet.ts:5")
	announced("An MCP client added a pending comment on src/greet.ts:5")

	// A reply is on the row, and at the head, of what it answers.
	mustContain(t, "a reply to a local comment", call("reply_to_comment", map[string]any{"comment_id": 1, "body": "Yes."}), "pending reply #2 to comment 1")
	announced("reply on src/greet.ts")
	if r := stored(2); r.Filename != "src/greet.ts" || r.Position != stored(1).Position || r.HeadSHA != stored(1).HeadSHA || r.ReplyToID == nil || *r.ReplyToID != 1 {
		t.Errorf("reply = %+v to %+v", r, stored(1))
	}
	call("reply_to_comment", map[string]any{"comment_id": 6001, "body": "Done."})
	announced("reply on src/main.ts")
	if r := stored(3); r.Filename != "src/main.ts" || r.Position != 2 || r.ReplyToID == nil || *r.ReplyToID != 6001 {
		t.Errorf("reply to a GitHub thread = %+v", r)
	}
	mustRefuseMCP(t, s, "reply_to_comment", map[string]any{"pr": mcpTestPR, "comment_id": 9001, "body": "x"}, "conversation")
	mustRefuseMCP(t, s, "reply_to_comment", map[string]any{"pr": mcpTestPR, "comment_id": 77, "body": "x"}, "no comment 77")
	mustRefuseMCP(t, s, "reply_to_comment", map[string]any{"pr": mcpTestPR, "comment_id": 1, "body": " "}, "empty")

	mustContain(t, "edit_local_comment", call("edit_local_comment", map[string]any{"comment_id": 1, "body": "Make it optional."}),
		"Edited pending comment #1", "  Should this be optional?")
	announced("edited pending comment 1")

	mustContain(t, "set_review_summary", call("set_review_summary", map[string]any{"body": "Close."}), "(nothing)")
	announced("review summary")
	mustContain(t, "a summary replaced", call("set_review_summary", map[string]any{"body": "Nearly there."}), "  Close.")
	announced("review summary")

	for _, args := range []map[string]any{nil, {"pr": mcpTestPR}} {
		mustContain(t, "list_local_comments", mustCallMCP(t, s, "list_local_comments", args),
			"Make it optional.", "Yes.", "Log the formatted message, not a constant.", "Done.", "Nearly there.")
	}

	// Its reply would be left answering nothing.
	mustRefuseMCP(t, s, "delete_local_comment", map[string]any{"pr": mcpTestPR, "comment_id": 1}, "local comment 2 replies to it")
	mustContain(t, "delete_local_comment", call("delete_local_comment", map[string]any{"comment_id": 2}), "Deleted pending comment #2", "  Yes.")
	announced("deleted pending comment 2")
	call("delete_local_comment", map[string]any{"comment_id": 1})
	announced("deleted pending comment 1")
	if all, _ := db.GetLocalCommentsForPR(aiOwner, aiRepo, aiNumber); len(all) != 1 || all[0].ID != 3 {
		t.Errorf("left = %+v, want the reply to 6001", all)
	}

	// Not one of the PR's: another PR's, and one on GitHub.
	other := "Elsewhere."
	elsewhere, err := db.InsertLocalComment(aiOwner, aiRepo, 7, "a.go", 1, &other, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{elsewhere.ID, 6001} {
		mustRefuseMCP(t, s, "delete_local_comment", map[string]any{"pr": mcpTestPR, "comment_id": id}, fmt.Sprintf("no local comment %d", id))
		mustRefuseMCP(t, s, "edit_local_comment", map[string]any{"pr": mcpTestPR, "comment_id": id, "body": "x"}, fmt.Sprintf("no local comment %d", id))
	}
	expectSilence(t, notes, 20*time.Millisecond)
}

// What is written locally is stored under the names the client that wrote it
// had for the PR, which may be in another case than the PR is cached under.
// Every tool finds what list_local_comments shows.
func TestMCPFindsLocalCommentsWhateverTheCaseOfThePRsName(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	body, summary := "Why drop the log?", "Close."
	question, err := db.InsertLocalComment("Acme", "Widgets", aiNumber, "src/main.ts", 2, &body, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.InsertFeedback("Acme", "Widgets", aiNumber, &summary); err != nil {
		t.Fatal(err)
	}
	s := mcpInMemory(t)
	mustContain(t, "list_local_comments", mustCallMCP(t, s, "list_local_comments", map[string]any{"pr": mcpTestPR}), "Why drop the log?", "Close.")
	mustContain(t, "get_pr", mustCallMCP(t, s, "get_pr", map[string]any{"pr": mcpTestPR}), "Local comments, not on GitHub: 1")

	id := question.ID
	mustContain(t, "edit_local_comment", mustCallMCP(t, s, "edit_local_comment", map[string]any{"pr": mcpTestPR, "comment_id": id, "body": "Keep the log."}), "Why drop the log?")
	// The reply is stored with what it answers: submitting reads one spelling.
	mustCallMCP(t, s, "reply_to_comment", map[string]any{"pr": mcpTestPR, "comment_id": id, "body": "Kept."})
	if all, err := db.GetLocalCommentsForPR("Acme", "Widgets", aiNumber); err != nil || len(all) != 2 || *all[0].Body != "Keep the log." || *all[1].Body != "Kept." {
		t.Errorf("stored with the comment = %+v, %v", all, err)
	}
	mustRefuseMCP(t, s, "delete_local_comment", map[string]any{"pr": mcpTestPR, "comment_id": id}, "replies to it")

	// The summary is replaced where it is, not joined by a second one.
	mustContain(t, "set_review_summary", mustCallMCP(t, s, "set_review_summary", map[string]any{"pr": mcpTestPR, "body": "Nearly there."}), "  Close.")
	all, err := db.GetAllFeedback()
	if err != nil || len(all) != 1 || all[0].Owner != "Acme" || all[0].Body != "Nearly there." {
		t.Errorf("summaries = %+v, %v", all, err)
	}
}

func TestMCPRunsAPluginAgainOnlyWhenTold(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	script := filepath.Join(dir, "check.sh")
	os.WriteFile(script, []byte("#!/bin/sh\necho run >> "+runs+"\necho 'Fine.'\n"), 0o755)
	cfg := config.C()
	cfg.Plugins = []config.Plugin{{Name: "check", Command: script, OnlyOnDemand: true}}
	config.SetC(cfg)
	s := mcpInMemory(t)
	run := func(want int, args map[string]any, says ...string) {
		t.Helper()
		args["pr"], args["plugin"] = mcpTestPR, "check"
		mustContain(t, "run_plugin", mustCallMCP(t, s, "run_plugin", args), says...)
		raw, _ := os.ReadFile(runs)
		if got := strings.Count(string(raw), "run"); got != want {
			t.Errorf("after run_plugin %v: %d runs, want %d", args, got, want)
		}
	}
	mustContain(t, "list_plugins", mustCallMCP(t, s, "list_plugins", map[string]any{"pr": mcpTestPR}), "- check: not run")
	run(1, map[string]any{}, "check: success", "Fine.")
	run(1, map[string]any{}, "wasn't run again", "Fine.")
	run(2, map[string]any{"rerun": true}, "check: success", "Fine.")
	mustContain(t, "get_plugin_output", mustCallMCP(t, s, "get_plugin_output", map[string]any{"pr": mcpTestPR, "plugin": "check"}), "Fine.")

	// One still running there isn't started a second time.
	if _, err := db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, "check", "", "pending", "sha-1", "explicit"); err != nil {
		t.Fatal(err)
	}
	run(2, map[string]any{"rerun": true}, "already running")
}

// A tool that panics mustn't take the server the dashboard runs in with it.
func TestAPanickingMCPToolIsAnError(t *testing.T) {
	tool := mcpTool{Tool: pluginkit.Tool{
		ChatTool: pluginkit.ChatTool{Name: "boom"},
		Run:      func(context.Context, json.RawMessage) (string, error) { panic("oh no") },
	}}
	res, err := tool.call(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}})
	if err != nil || !res.IsError {
		t.Fatalf("result = %+v, %v", res, err)
	}
	mustContain(t, "the result", res.Content[0].(*mcp.TextContent).Text, "boom failed: oh no")
}

func TestMCPOverHTTP(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	srv := httptest.NewServer(mcpHTTPHandler())
	defer srv.Close()

	s := mcpSession(t, &mcp.StreamableClientTransport{Endpoint: srv.URL + config.MCPPath})
	mustContain(t, "get_pr over HTTP", mustCallMCP(t, s, "get_pr", map[string]any{"pr": mcpTestPR}), "Add greeting helper")

	// A page a browser on this machine has open gets nowhere: neither from
	// another site, nor with that site's name pointed here.
	post := func(change func(*http.Request)) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+config.MCPPath, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		change(req)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		io.Copy(io.Discard, res.Body)
		return res.StatusCode
	}
	for _, c := range []struct {
		name   string
		change func(*http.Request)
		want   int
	}{
		{"an agent", func(*http.Request) {}, http.StatusOK},
		{"another site's page", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, http.StatusForbidden},
		{"a page of another port here", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }, http.StatusForbidden},
		{"a rebound name", func(r *http.Request) { r.Host = "evil.example" }, http.StatusForbidden},
		{"a form", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, http.StatusUnsupportedMediaType},
	} {
		if got := post(c.change); got != c.want {
			t.Errorf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
}

// freeAddress is a loopback address nothing listens on.
func freeAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func TestMCPListensAsTheConfigSays(t *testing.T) {
	config.SetC(config.Config{})
	serves := func(addr string) bool {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	}
	var one, two mcpListener
	t.Cleanup(func() {
		one.sync(config.MCPSettings{})
		two.sync(config.MCPSettings{})
	})
	first, second := freeAddress(t), freeAddress(t)
	on := func(addr string) config.MCPSettings { return config.MCPSettings{Enabled: true, Address: addr} }

	one.sync(config.MCPSettings{Address: first})
	if serves(first) {
		t.Fatal("it listens though it isn't enabled")
	}
	one.sync(on(first))
	if !serves(first) {
		t.Fatal("it doesn't listen though it is enabled")
	}
	mcpSession(t, &mcp.StreamableClientTransport{Endpoint: "http://" + first + config.MCPPath})

	// A second server leaves the address to the first, until it lets go.
	two.sync(on(first))
	if two.server != nil || two.warned == "" {
		t.Errorf("the second server = %+v, want it waiting", &two)
	}
	one.sync(on(second))
	if serves(first) || !serves(second) {
		t.Errorf("after a move: old address %v, new %v", serves(first), serves(second))
	}
	two.sync(on(first))
	if !serves(first) || two.warned != "" {
		t.Error("the second server didn't take over the address")
	}

	one.sync(config.MCPSettings{})
	if serves(second) {
		t.Error("it listens though it was switched off")
	}
	one.sync(on("0.0.0.0:0"))
	if one.server != nil {
		t.Error("it listens beyond this machine")
	}
}

func TestMCPOverStdioNeedsTheConfigAndAToken(t *testing.T) {
	path := useTempConfig(t, testConfigTOML)
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")
	if err := CheckMCPStdio(); err == nil || !strings.Contains(err.Error(), "Enabled = true under [MCP] in "+path) {
		t.Errorf("without [MCP]: %v", err)
	}
	if err := os.WriteFile(path, []byte(testConfigTOML+"\n[MCP]\nEnabled = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckMCPStdio(); err != nil {
		t.Errorf("with it on: %v", err)
	}
	t.Setenv("CRS_GITHUB_TOKEN", "")
	if err := CheckMCPStdio(); err == nil || !strings.Contains(err.Error(), "CRS_GITHUB_TOKEN") {
		t.Errorf("without a token: %v", err)
	}
}
