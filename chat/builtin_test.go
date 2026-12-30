package chat

import (
	"bytes"
	"context"
	"crs/config"
	"crs/database"
	"crs/internal/pluginkit"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeLLM is the model side of the built-in agent's conversations: its
// replies are handed out in order, whichever conversation asks, and a
// conversation saves what was said in it.
type fakeLLM struct {
	mu      sync.Mutex
	name    string
	replies []pluginkit.ChatTurn
	// failNext, when set, is what the next request fails with.
	failNext error
	started  []*fakeConv
	resumed  []*fakeConv
}

type fakeEntry struct {
	Role   string   `json:"role"`
	Text   string   `json:"text,omitempty"`
	Images []string `json:"images,omitempty"`
	Calls  []string `json:"calls,omitempty"`
}

type fakeConv struct {
	llm     *fakeLLM
	system  string
	tools   []string
	History []fakeEntry `json:"history"`
}

func (l *fakeLLM) String() string { return "Fake (" + l.name + ")" }

func toolNames(tools []pluginkit.ChatTool) []string {
	var names []string
	for _, t := range tools {
		names = append(names, t.Name)
	}
	return names
}

func (l *fakeLLM) StartChat(system string, tools []pluginkit.ChatTool) pluginkit.Conversation {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := &fakeConv{llm: l, system: system, tools: toolNames(tools)}
	l.started = append(l.started, c)
	return c
}

func (l *fakeLLM) ResumeChat(system string, tools []pluginkit.ChatTool, transcript []byte) (pluginkit.Conversation, error) {
	var saved struct {
		Model   string      `json:"model"`
		History []fakeEntry `json:"history"`
	}
	if err := json.Unmarshal(transcript, &saved); err != nil {
		return nil, err
	}
	if saved.Model != l.name {
		return nil, fmt.Errorf("the conversation is with %s", saved.Model)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	c := &fakeConv{llm: l, system: system, tools: toolNames(tools), History: saved.History}
	l.resumed = append(l.resumed, c)
	return c, nil
}

func (c *fakeConv) AddUser(text string) { c.AddUserImages(text, nil) }

func (c *fakeConv) AddUserImages(text string, images []pluginkit.Image) {
	e := fakeEntry{Role: "user", Text: text}
	for _, img := range images {
		e.Images = append(e.Images, fmt.Sprintf("%s:%d", img.MIMEType, len(img.Data)))
	}
	c.History = append(c.History, e)
}

func (c *fakeConv) AddToolResults(results []pluginkit.ToolResult) {
	for _, r := range results {
		c.History = append(c.History, fakeEntry{Role: "tool", Text: r.Call.Name + ": " + r.Content})
	}
}

func (c *fakeConv) Next(context.Context, string) (pluginkit.ChatTurn, error) {
	c.llm.mu.Lock()
	defer c.llm.mu.Unlock()
	if err := c.llm.failNext; err != nil {
		c.llm.failNext = nil
		return pluginkit.ChatTurn{}, err
	}
	if len(c.llm.replies) == 0 {
		return pluginkit.ChatTurn{}, errors.New("the API is down")
	}
	turn := c.llm.replies[0]
	c.llm.replies = c.llm.replies[1:]
	e := fakeEntry{Role: "model", Text: turn.Text}
	for _, call := range turn.ToolCalls {
		e.Calls = append(e.Calls, call.Name)
	}
	c.History = append(c.History, e)
	return turn, nil
}

func (c *fakeConv) Transcript() ([]byte, error) {
	return json.Marshal(map[string]any{"model": c.llm.name, "history": c.History})
}

func (c *fakeConv) users() []string {
	var texts []string
	for _, e := range c.History {
		if e.Role == "user" {
			texts = append(texts, e.Text)
		}
	}
	return texts
}

func llmCall(name, args string) pluginkit.ToolCall {
	return pluginkit.ToolCall{ID: name, Name: name, Args: json.RawMessage(args)}
}

// newBuiltinHarness is a harness whose one agent is the built-in one, on
// llm, offering a list_plugins tool of the server's.
func newBuiltinHarness(t *testing.T, llm *fakeLLM) (*harness, *BuiltinBackend, *[]PRContext) {
	t.Helper()
	h := newHarness(t, "ok")
	var toolPRs []PRContext
	var mu sync.Mutex
	b := &BuiltinBackend{
		Settings: func() config.ChatBackendSettings {
			return config.ChatBackendSettings{Protocol: config.ChatProtocolBuiltin, Provider: config.AIProviderGemini}
		},
		Getenv: func(key string) string { return "key-for-" + key },
		NewModel: func(provider, model string) (BuiltinModel, error) {
			if provider != config.AIProviderGemini || model != pluginkit.GeminiDefaultModel {
				return nil, fmt.Errorf("asked for %s %s", provider, model)
			}
			return llm, nil
		},
		Tools: func(_ context.Context, pr PRContext) []pluginkit.Tool {
			mu.Lock()
			toolPRs = append(toolPRs, pr)
			mu.Unlock()
			return []pluginkit.Tool{{
				ChatTool: pluginkit.ChatTool{Name: "list_plugins", Description: "List the plugins."},
				Run: func(context.Context, json.RawMessage) (string, error) {
					return "Security Check: success", nil
				},
			}}
		},
	}
	h.m = NewManager(Fixed{b})
	h.m.Store = func() Store { return h.db }
	h.m.Dir = func() (string, error) { return h.dir, nil }
	checkout := t.TempDir()
	if err := os.WriteFile(filepath.Join(checkout, "greet.go"), []byte("package greet\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.m.LoadPR = func(_ context.Context, owner, repo string, number int) (PRContext, error) {
		pr := testPR
		pr.Owner, pr.Repo, pr.Number = owner, repo, number
		pr.Checkout = checkout
		return pr, nil
	}
	h.m.OnChange = func(s database.ChatSession, status string) {
		if status == StatusIdle {
			h.idle <- s.ID
		}
	}
	return h, b, &toolPRs
}

func TestBuiltinInfo(t *testing.T) {
	settings := config.ChatBackendSettings{Protocol: config.ChatProtocolBuiltin, Provider: config.AIProviderGemini}
	env := map[string]string{}
	b := &BuiltinBackend{
		Settings: func() config.ChatBackendSettings { return settings },
		Getenv:   func(key string) string { return env[key] },
	}
	info := b.Info()
	if info.ID != config.ChatBackendBuiltin || info.Name != "Built-in agent" || !info.Builtin || info.Available ||
		!strings.Contains(info.Reason, "GEMINI_API_KEY isn't set") {
		t.Errorf("without a key: %+v", info)
	}
	env["GEMINI_API_KEY"] = "k"
	info = b.Info()
	if !info.Available || info.DefaultModel != "" || len(info.Models) != 1 || info.Models[0] != (Model{ID: "", Name: "Default (gemini-flash-latest)", Provider: "Gemini"}) {
		t.Errorf("with a key: %+v", info)
	}

	settings.Models = []string{"gemini-flash-latest", " gemini-x ", "gemini-x", ""}
	if got := b.Info().Models; !slices.Equal(got, []Model{{ID: "", Name: "Default (gemini-flash-latest)", Provider: "Gemini"},
		{ID: "gemini-x", Name: "gemini-x", Provider: "Gemini"}}) {
		t.Errorf("models = %+v", got)
	}

	settings = config.ChatBackendSettings{Protocol: config.ChatProtocolBuiltin, Provider: config.AIProviderOpenRouter, Name: "Reviewer"}
	env["OPENROUTER_API_KEY"] = "k"
	if info := b.Info(); info.Available || info.Name != "Reviewer" || !strings.Contains(info.Reason, "OpenRouter needs a model") {
		t.Errorf("OpenRouter without a model: %+v", info)
	}
	settings.DefaultModel = "vendor/model"
	if info := b.Info(); !info.Available || info.Models[0].Name != "Default (vendor/model)" {
		t.Errorf("OpenRouter with a model: %+v", info)
	}

	settings.Disabled = true
	if info := b.Info(); info.Available || !info.Disabled || !strings.Contains(info.Reason, "[Chat.Builtin] Disabled") {
		t.Errorf("disabled: %+v", info)
	}
	settings = config.ChatBackendSettings{Provider: "command"}
	if info := b.Info(); info.Available || info.Disabled || !strings.Contains(info.Reason, `its provider "command"`) {
		t.Errorf("an unknown provider: %+v", info)
	}
}

func TestBuiltinOffersModelsOfBothProviders(t *testing.T) {
	settings := config.ChatBackendSettings{Protocol: config.ChatProtocolBuiltin, Provider: config.AIProviderGemini,
		Models: []string{"gemini-2.5-pro", " openrouter:anthropic/claude-sonnet-4.5 ", "openrouter:vendor/m:free",
			"gemini:gemini-flash-latest", "gemini:gemini-2.5-pro", "anthropic/claude-sonnet-4.5", "openrouter:"}}
	env := map[string]string{"GEMINI_API_KEY": "k", "OPENROUTER_API_KEY": "k"}
	b := &BuiltinBackend{
		Settings: func() config.ChatBackendSettings { return settings },
		Getenv:   func(key string) string { return env[key] },
	}
	info := b.Info()
	// The default and the pro model again, spelled with their provider, are
	// the ones already there; an entry naming no model is passed over.
	want := []Model{
		{ID: "", Name: "Default (gemini-flash-latest)", Provider: "Gemini"},
		{ID: "gemini-2.5-pro", Name: "gemini-2.5-pro", Provider: "Gemini"},
		{ID: "openrouter:anthropic/claude-sonnet-4.5", Name: "anthropic/claude-sonnet-4.5", Provider: "OpenRouter"},
		{ID: "openrouter:vendor/m:free", Name: "vendor/m:free", Provider: "OpenRouter"},
	}
	if !info.Available || info.DefaultModel != "" || len(info.Models) != 5 || !slices.Equal(info.Models[:4], want) {
		t.Errorf("info = %+v", info)
	}
	// An OpenRouter ID without its provider can't run on Gemini, and says how
	// to write it.
	if m := info.Models[4]; m.Provider != "Gemini" || !strings.Contains(m.Unavailable, `write "openrouter:anthropic/claude-sonnet-4.5"`) {
		t.Errorf("an OpenRouter model on Gemini = %+v", m)
	}

	// One provider's key missing takes its models out, not the agent.
	delete(env, "OPENROUTER_API_KEY")
	info = b.Info()
	if !info.Available || info.DefaultModel != "" || info.Models[1].Unavailable != "" ||
		!strings.Contains(info.Models[2].Unavailable, "OPENROUTER_API_KEY isn't set") {
		t.Errorf("without OpenRouter's key: %+v", info)
	}
	// Without the default's, a new chat starts with the first that can run.
	env = map[string]string{"OPENROUTER_API_KEY": "k"}
	info = b.Info()
	if !info.Available || info.DefaultModel != "openrouter:anthropic/claude-sonnet-4.5" ||
		!strings.Contains(info.Models[0].Unavailable, "GEMINI_API_KEY isn't set") {
		t.Errorf("without Gemini's key: %+v", info)
	}
	env = nil
	if info = b.Info(); info.Available || !strings.Contains(info.Reason, "GEMINI_API_KEY isn't set") {
		t.Errorf("without a key: %+v", info)
	}
}

func TestBuiltinDefaultModel(t *testing.T) {
	const gemini, openrouter = config.AIProviderGemini, config.AIProviderOpenRouter
	for _, tt := range []struct {
		name            string
		settings        config.ChatBackendSettings
		provider, model string
	}{
		{"nothing set", config.ChatBackendSettings{}, gemini, pluginkit.GeminiDefaultModel},
		{"another provider's", config.ChatBackendSettings{Provider: gemini, DefaultModel: "openrouter:vendor/m"}, openrouter, "vendor/m"},
		{"Gemini's from an agent on OpenRouter", config.ChatBackendSettings{Provider: openrouter, DefaultModel: "gemini:gemini-x"}, gemini, "gemini-x"},
		{"the first on OpenRouter", config.ChatBackendSettings{Provider: openrouter, Models: []string{"gemini:gemini-x", "", "vendor/a", "vendor/b"}}, openrouter, "vendor/a"},
		{"none on OpenRouter", config.ChatBackendSettings{Provider: openrouter, Models: []string{"gemini:gemini-x"}}, gemini, "gemini-x"},
		{"none at all", config.ChatBackendSettings{Provider: openrouter}, openrouter, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if p, m := defaultModel(tt.settings); p != tt.provider || m != tt.model {
				t.Errorf("defaultModel = %q, %q; want %q, %q", p, m, tt.provider, tt.model)
			}
		})
	}
}

// A chat runs the model it picked on that model's provider, and a fork moves
// the conversation to a model of the other.
func TestBuiltinChatsMoveBetweenProviders(t *testing.T) {
	llm := &fakeLLM{name: "any", replies: []pluginkit.ChatTurn{{Text: "From Claude."}, {Text: "From Gemini."}}}
	h, b, _ := newBuiltinHarness(t, llm)
	env := map[string]string{"GEMINI_API_KEY": "k", "OPENROUTER_API_KEY": "k"}
	b.Getenv = func(key string) string { return env[key] }
	b.Settings = func() config.ChatBackendSettings {
		return config.ChatBackendSettings{Protocol: config.ChatProtocolBuiltin, Provider: config.AIProviderGemini,
			Models: []string{"openrouter:anthropic/claude-sonnet-4.5"}}
	}
	var asked []string
	b.NewModel = func(provider, model string) (BuiltinModel, error) {
		asked = append(asked, provider+" "+model)
		return llm, nil
	}
	const claude = "openrouter:anthropic/claude-sonnet-4.5"
	session, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Model: claude, Message: "Hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	h.waitIdle(t, session.ID)

	// Naming the agent and no model asks for its default; naming neither
	// keeps the chat's.
	kept, err := h.m.Fork(session.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	h.waitIdle(t, kept.ID)
	if kept.Model != claude {
		t.Errorf("a plain fork = %+v", kept)
	}
	fork, err := h.m.Fork(session.ID, config.ChatBackendBuiltin, "")
	if err != nil {
		t.Fatal(err)
	}
	h.waitIdle(t, fork.ID)
	if fork.Backend != config.ChatBackendBuiltin || fork.Model != "" {
		t.Errorf("a fork to the default model = %+v", fork)
	}
	messages := h.view(t, fork.ID).Messages
	if notice := messages[len(messages)-1].Content; !strings.Contains(notice, "a conversation with anthropic/claude-sonnet-4.5.") ||
		!strings.Contains(notice, "a new conversation with Built-in agent on Default (gemini-flash-latest),") {
		t.Errorf("notice = %q", notice)
	}
	if err := h.m.Send(context.Background(), fork.ID, "And you?"); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(t, fork.ID)
	if want := []string{"openrouter anthropic/claude-sonnet-4.5", "gemini gemini-flash-latest"}; !slices.Equal(asked, want) {
		t.Errorf("asked for %q, want %q", asked, want)
	}
	if opening := llm.started[1].users()[0]; !strings.Contains(opening, "**You:** From Claude.") {
		t.Errorf("the fork should carry the conversation:\n%s", opening)
	}

	// With OpenRouter's key gone its model is refused before anything is
	// stored, and a fork that names nothing moves to one that runs.
	delete(env, "OPENROUTER_API_KEY")
	if _, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Model: claude, Message: "Hi"}); err == nil ||
		!strings.Contains(err.Error(), "anthropic/claude-sonnet-4.5 isn't available: OPENROUTER_API_KEY isn't set") {
		t.Errorf("Start = %v", err)
	}
	if err := h.m.Send(context.Background(), session.ID, "More?"); err == nil || !strings.Contains(err.Error(), "fork the session") {
		t.Errorf("Send = %v", err)
	}
	if got := roles(h.view(t, session.ID).Messages); got != "user,assistant" {
		t.Errorf("a refused message was stored: %s", got)
	}
	if _, err := h.m.Fork(session.ID, config.ChatBackendBuiltin, claude); err == nil {
		t.Error("a fork to a model that can't run should be refused")
	}
	moved, err := h.m.Fork(session.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	h.waitIdle(t, moved.ID)
	if moved.Model != "" {
		t.Errorf("a fork of a chat whose model can't run = %+v", moved)
	}
}

// A chat keeps its model when the config stops listing it. One that can't run
// as the config stands now is refused before anything is stored, like a
// listed one, and a plain fork leaves it behind.
func TestBuiltinRefusesAnUnlistedModelThatCannotRun(t *testing.T) {
	const claude = "anthropic/claude-sonnet-4.5"
	table := func(provider, model string, models ...string) config.ChatBackendSettings {
		return config.ChatBackendSettings{Protocol: config.ChatProtocolBuiltin, Provider: provider, DefaultModel: model, Models: models}
	}
	for name, tc := range map[string]struct {
		now     config.ChatBackendSettings
		noKey   string
		problem string // empty: it still runs
	}{
		"its provider was the table's, now another": {
			now:     table(config.AIProviderGemini, "", "openrouter:"+claude),
			problem: claude + " isn't available: it isn't a Gemini model ID",
		},
		"it is the default now, its key gone": {
			now:     table(config.AIProviderOpenRouter, claude, "gemini:gemini-2.5-pro"),
			noKey:   "OPENROUTER_API_KEY",
			problem: claude + " isn't available: OPENROUTER_API_KEY isn't set",
		},
		"only taken off the list": {now: table(config.AIProviderOpenRouter, "vendor/other")},
	} {
		t.Run(name, func(t *testing.T) {
			llm := &fakeLLM{name: "any", replies: []pluginkit.ChatTurn{{Text: "One."}, {Text: "Two."}}}
			h, b, _ := newBuiltinHarness(t, llm)
			env := map[string]string{"GEMINI_API_KEY": "k", "OPENROUTER_API_KEY": "k"}
			b.Getenv = func(key string) string { return env[key] }
			b.NewModel = func(string, string) (BuiltinModel, error) { return llm, nil }
			settings := table(config.AIProviderOpenRouter, "vendor/other", claude)
			b.Settings = func() config.ChatBackendSettings { return settings }
			session, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Model: claude, Message: "Hi"})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			h.waitIdle(t, session.ID)

			settings = tc.now
			delete(env, tc.noKey)
			err = h.m.Send(context.Background(), session.ID, "More?")
			if err == nil {
				h.waitIdle(t, session.ID)
			}
			fork, forkErr := h.m.Fork(session.ID, "", "")
			if forkErr != nil {
				t.Fatalf("Fork: %v", forkErr)
			}
			h.waitIdle(t, fork.ID)
			stored := roles(h.view(t, session.ID).Messages)
			if tc.problem == "" {
				if err != nil || stored != "user,assistant,user,assistant" || fork.Model != claude {
					t.Errorf("Send = %v, messages %s, fork on %q", err, stored, fork.Model)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.problem) || !strings.Contains(err.Error(), "fork the session") {
				t.Errorf("Send = %v", err)
			}
			if stored != "user,assistant" {
				t.Errorf("a refused message was stored: %s", stored)
			}
			if want := b.Info().DefaultModel; fork.Model != want {
				t.Errorf("the fork is on %q, want %q", fork.Model, want)
			}
			if _, err := h.m.Fork(session.ID, config.ChatBackendBuiltin, claude); err == nil {
				t.Error("a fork to it should be refused")
			}
			if _, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Model: claude, Message: "Hi"}); err == nil {
				t.Error("a new chat with it should be refused")
			}
		})
	}
}

func TestBuiltinAgentAnswersWithToolsAndCarriesOn(t *testing.T) {
	llm := &fakeLLM{name: "flash", replies: []pluginkit.ChatTurn{
		{Text: "Checking the plugins.", ToolCalls: []pluginkit.ToolCall{llmCall("list_plugins", `{}`)}},
		{Text: "The security check passed."},
		{Text: "Still fine."},
	}}
	h, _, toolPRs := newBuiltinHarness(t, llm)
	session, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Message: "Did the checks pass?"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	h.waitIdle(t, session.ID)

	v := h.view(t, session.ID)
	if got := roles(v.Messages); got != "user,assistant,tool,assistant" {
		t.Fatalf("roles = %s: %+v", got, v.Messages)
	}
	if v.Messages[1].Content != "Checking the plugins." || v.Messages[3].Content != "The security check passed." {
		t.Errorf("replies = %q, %q", v.Messages[1].Content, v.Messages[3].Content)
	}
	var meta map[string]string
	json.Unmarshal([]byte(v.Messages[2].Meta), &meta)
	if meta["tool"] != "list_plugins" || meta["status"] != ToolDone {
		t.Errorf("tool message = %+v", v.Messages[2])
	}
	if v.Session.BackendSessionID == "" {
		t.Fatal("the conversation should be recorded")
	}
	transcript := filepath.Join(h.dir, session.ID, TranscriptDir, v.Session.BackendSessionID+".json")
	if _, err := os.Stat(transcript); err != nil {
		t.Errorf("the conversation should be saved: %v", err)
	}

	first := llm.started[0]
	if !strings.Contains(first.system, "acme/widgets#42") || !strings.Contains(first.system, "list_plugins") ||
		!strings.Contains(first.system, "A local clone of the repository") {
		t.Errorf("system prompt = %s", first.system)
	}
	for _, want := range []string{"list_pr_files", "read_pr_diff", "read_file", "search_code", "list_plugins"} {
		if !slices.Contains(first.tools, want) {
			t.Errorf("tools = %v, want %s among them", first.tools, want)
		}
	}
	if opening := first.users()[0]; !strings.HasPrefix(opening, "We're reviewing pull request acme/widgets#42") ||
		!strings.Contains(opening, "Did the checks pass?") || !strings.Contains(opening, "+func Greet() {}") {
		t.Errorf("opening message = %s", opening)
	}
	if len(*toolPRs) != 1 || (*toolPRs)[0].Diff != testPR.Diff || (*toolPRs)[0].Number != 42 {
		t.Errorf("the server's tools should get the PR: %+v", *toolPRs)
	}

	// The next message carries on the saved conversation.
	if err := h.m.Send(context.Background(), session.ID, "And now?"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.waitIdle(t, session.ID)
	if len(llm.started) != 1 || len(llm.resumed) != 1 {
		t.Fatalf("started %d, resumed %d conversations", len(llm.started), len(llm.resumed))
	}
	resumed := llm.resumed[0]
	if users := resumed.users(); len(users) != 2 || users[1] != "And now?" {
		t.Errorf("resumed conversation users = %q", users)
	}
	if got := roles(h.view(t, session.ID).Messages); got != "user,assistant,tool,assistant,user,assistant" {
		t.Errorf("roles = %s", got)
	}
}

func TestBuiltinAgentStartsOverWithoutItsConversation(t *testing.T) {
	llm := &fakeLLM{name: "flash", replies: []pluginkit.ChatTurn{{Text: "Hello."}, {Text: "Hello again."}}}
	h, _, _ := newBuiltinHarness(t, llm)
	session, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Message: "Hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	h.waitIdle(t, session.ID)
	if err := os.RemoveAll(filepath.Join(h.dir, session.ID, TranscriptDir)); err != nil {
		t.Fatal(err)
	}
	// Another model can't carry it on either; the transcript going is the
	// simplest way to lose it.
	if err := h.m.Send(context.Background(), session.ID, "Still there?"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.waitIdle(t, session.ID)
	if len(llm.started) != 2 || len(llm.resumed) != 0 {
		t.Fatalf("started %d, resumed %d conversations", len(llm.started), len(llm.resumed))
	}
	opening := llm.started[1].users()[0]
	if !strings.Contains(opening, "This conversation started earlier") || !strings.Contains(opening, "**Reviewer:** Hi") ||
		!strings.Contains(opening, "**You:** Hello.") || !strings.Contains(opening, "Still there?") {
		t.Errorf("a new conversation should carry what was said:\n%s", opening)
	}
	if got := roles(h.view(t, session.ID).Messages); got != "user,assistant,user,assistant" {
		t.Errorf("roles = %s", got)
	}
}

// savedTranscript is the path of the one conversation the built-in agent
// saved for the chat.
func savedTranscript(t *testing.T, h *harness, chatID string) string {
	t.Helper()
	paths, _ := filepath.Glob(filepath.Join(h.dir, chatID, TranscriptDir, "*.json"))
	if len(paths) != 1 {
		t.Fatalf("saved conversations = %v, want one", paths)
	}
	return paths[0]
}

func TestBuiltinAgentStartsOverWhenTheConversationOutgrowsItsBudget(t *testing.T) {
	llm := &fakeLLM{name: "flash", replies: []pluginkit.ChatTurn{{Text: "Hello."}, {Text: "Hello again."}}}
	h, _, _ := newBuiltinHarness(t, llm)
	session, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Message: "Hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	h.waitIdle(t, session.ID)
	// A conversation that read a great deal: the tool results are resent with
	// every request.
	path := savedTranscript(t, h, session.ID)
	var saved map[string]any
	raw, _ := os.ReadFile(path)
	json.Unmarshal(raw, &saved)
	saved["history"] = append(saved["history"].([]any), map[string]any{"role": "tool", "text": strings.Repeat("func Greet() {}\n", transcriptBudget/16)})
	raw, _ = json.Marshal(saved)
	os.WriteFile(path, raw, 0o600)

	if err := h.m.Send(context.Background(), session.ID, "Still there?"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.waitIdle(t, session.ID)
	if len(llm.started) != 2 || len(llm.resumed) != 0 {
		t.Fatalf("started %d, resumed %d conversations", len(llm.started), len(llm.resumed))
	}
	if opening := llm.started[1].users()[0]; !strings.Contains(opening, "**You:** Hello.") || !strings.Contains(opening, "Still there?") {
		t.Errorf("a new conversation should carry what was said:\n%s", opening)
	}
	if got := roles(h.view(t, session.ID).Messages); got != "user,assistant,user,assistant" {
		t.Errorf("roles = %s", got)
	}
}

func TestTranscriptWeightCountsAnImageForAFewTokens(t *testing.T) {
	image := strings.Repeat("iVBORw0KGgo+/AAA", 64<<10) // 1 MB of base64
	gemini := []byte(`{"gemini": [{"role": "user", "parts": [{"text": "What is this?"}, {"inlineData": {"mimeType": "image/png", "data": "` + image + `=="}}]}]}`)
	if w := transcriptWeight(gemini); w > imageWeight+200 {
		t.Errorf("Gemini image weighs %d bytes", w)
	}
	openrouter := []byte(`{"openrouter": [{"role": "user", "content": [{"type": "image_url", "image_url": {"url": "data:image/png;base64,` + image + `"}}]}]}`)
	if w := transcriptWeight(openrouter); w > imageWeight+200 {
		t.Errorf("OpenRouter image weighs %d bytes", w)
	}
	text := []byte(strings.Repeat("a plain line of code, with spaces;\n", 1000))
	if w := transcriptWeight(text); w != len(text) {
		t.Errorf("text weighs %d bytes, want %d", w, len(text))
	}
}

func TestBuiltinAgentStartsOverWhenTheProviderRefusesTheConversation(t *testing.T) {
	llm := &fakeLLM{name: "flash", replies: []pluginkit.ChatTurn{{Text: "Hello."}}}
	h, _, _ := newBuiltinHarness(t, llm)
	session, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Message: "Hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	h.waitIdle(t, session.ID)

	// Refused as it stands (too long for the model, say): a new one carries on.
	llm.mu.Lock()
	llm.failNext = &pluginkit.APIError{StatusCode: 400, Message: "The input token count exceeds the maximum number of tokens allowed."}
	llm.replies = []pluginkit.ChatTurn{{Text: "Hello again."}}
	llm.mu.Unlock()
	if err := h.m.Send(context.Background(), session.ID, "Still there?"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.waitIdle(t, session.ID)
	if len(llm.started) != 2 || len(llm.resumed) != 1 {
		t.Fatalf("started %d, resumed %d conversations: %+v", len(llm.started), len(llm.resumed), h.view(t, session.ID).Messages)
	}
	if got := roles(h.view(t, session.ID).Messages); got != "user,assistant,user,assistant" {
		t.Errorf("roles = %s", got)
	}

	// A failure asking again may get past keeps the conversation.
	llm.mu.Lock()
	llm.failNext = &pluginkit.APIError{StatusCode: 429, Message: "Resource exhausted."}
	llm.mu.Unlock()
	if err := h.m.Send(context.Background(), session.ID, "And now?"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.waitIdle(t, session.ID)
	if len(llm.started) != 2 || len(llm.resumed) != 2 {
		t.Errorf("started %d, resumed %d conversations", len(llm.started), len(llm.resumed))
	}
	v := h.view(t, session.ID)
	if got := roles(v.Messages); got != "user,assistant,user,assistant,user,error" || !strings.Contains(v.Messages[5].Content, "Resource exhausted") {
		t.Errorf("messages = %+v", v.Messages)
	}
}

func TestBuiltinAgentStartsOverAfterATurnThatFailedPartway(t *testing.T) {
	llm := &fakeLLM{name: "flash", replies: []pluginkit.ChatTurn{{Text: "Hello."}}}
	h, _, _ := newBuiltinHarness(t, llm)
	session, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Message: "Hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	h.waitIdle(t, session.ID)

	// The model answers, calls a tool, and the next request fails: the saved
	// conversation would end before this turn, which the reviewer still sees.
	llm.mu.Lock()
	llm.replies = []pluginkit.ChatTurn{
		{Text: "Checking the plugins.", ToolCalls: []pluginkit.ToolCall{llmCall("list_plugins", `{}`)}},
	}
	llm.mu.Unlock()
	if err := h.m.Send(context.Background(), session.ID, "Did the lint pass?"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.waitIdle(t, session.ID)
	if got := roles(h.view(t, session.ID).Messages); got != "user,assistant,user,assistant,tool,error" {
		t.Fatalf("roles = %s", got)
	}

	// So the next turn starts a new conversation carrying the chat's history,
	// that turn's included, rather than carrying on from before it.
	llm.mu.Lock()
	llm.replies = []pluginkit.ChatTurn{{Text: "It passed."}}
	llm.mu.Unlock()
	if err := h.m.Send(context.Background(), session.ID, "Go on."); err != nil {
		t.Fatalf("Send: %v", err)
	}
	h.waitIdle(t, session.ID)
	if len(llm.started) != 2 || len(llm.resumed) != 1 {
		t.Fatalf("started %d, resumed %d conversations: %+v", len(llm.started), len(llm.resumed), h.view(t, session.ID).Messages)
	}
	opening := llm.started[1].users()[0]
	for _, want := range []string{"Did the lint pass?", "Checking the plugins.", "Go on."} {
		if !strings.Contains(opening, want) {
			t.Errorf("the new conversation's opening doesn't carry %q:\n%s", want, opening)
		}
	}
	if got := roles(h.view(t, session.ID).Messages); !strings.HasSuffix(got, ",user,assistant") {
		t.Errorf("roles = %s", got)
	}
}

func TestBuiltinAgentSavesNoConversationTheModelNeverTook(t *testing.T) {
	// A reply with nothing in it: the model never took the conversation, so
	// nothing would ever resume it.
	llm := &fakeLLM{name: "flash", replies: []pluginkit.ChatTurn{{Text: " "}}}
	h, _, _ := newBuiltinHarness(t, llm)
	session, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Message: "Hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	h.waitIdle(t, session.ID)
	if v := h.view(t, session.ID); v.Session.BackendSessionID != "" {
		t.Errorf("a conversation the model never took shouldn't be recorded: %q", v.Session.BackendSessionID)
	}
	if entries, _ := os.ReadDir(filepath.Join(h.dir, session.ID, TranscriptDir)); len(entries) != 0 {
		t.Errorf("nothing should be saved: %v", entries)
	}
}

func TestBuiltinAgentFailureSaysWhyAndSavesNothing(t *testing.T) {
	llm := &fakeLLM{name: "flash"}
	h, _, _ := newBuiltinHarness(t, llm)
	session, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Message: "Hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	h.waitIdle(t, session.ID)
	v := h.view(t, session.ID)
	if got := roles(v.Messages); got != "user,error" || !strings.Contains(v.Messages[1].Content, "the API is down") {
		t.Errorf("messages = %+v", v.Messages)
	}
	if v.Session.BackendSessionID != "" {
		t.Errorf("a conversation the model never took shouldn't be recorded: %q", v.Session.BackendSessionID)
	}
	if entries, _ := os.ReadDir(filepath.Join(h.dir, session.ID, TranscriptDir)); len(entries) != 0 {
		t.Errorf("nothing should be saved: %v", entries)
	}
}

func TestBuiltinAgentSeesTheImagesAttached(t *testing.T) {
	llm := &fakeLLM{name: "flash", replies: []pluginkit.ChatTurn{{Text: "A login form."}}}
	h, _, _ := newBuiltinHarness(t, llm)
	session, err := h.m.Start(context.Background(), StartRequest{
		Owner: "acme", Repo: "widgets", Number: 42, Message: "What is this?",
		Images: []Image{{Name: "login.png", Data: testPNG}},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	h.waitIdle(t, session.ID)
	got := llm.started[0].History[0].Images
	if want := []string{fmt.Sprintf("image/png:%d", len(testPNG))}; !slices.Equal(got, want) {
		t.Errorf("images = %v, want %v", got, want)
	}
}

func TestBuiltinAgentWithoutACheckoutReadsTheDiffAlone(t *testing.T) {
	b := &BuiltinBackend{}
	tools, ws := b.tools(context.Background(), PRContext{Owner: "acme", Repo: "widgets", Number: 1, Diff: testPR.Diff})
	if ws != nil || !slices.Equal(toolNames(specs(tools)), []string{"list_pr_files", "read_pr_diff"}) {
		t.Errorf("tools = %v", toolNames(specs(tools)))
	}
	prompt := builtinSystemPrompt(PRContext{Owner: "acme", Repo: "widgets", Number: 1}, nil, tools)
	if !strings.Contains(prompt, "no local checkout") || strings.Contains(prompt, "add_local_comment") {
		t.Errorf("system prompt = %s", prompt)
	}
}

func specs(tools []pluginkit.Tool) []pluginkit.ChatTool {
	out := make([]pluginkit.ChatTool, len(tools))
	for i, t := range tools {
		out[i] = t.ChatTool
	}
	return out
}

func TestDescribeCall(t *testing.T) {
	long := strings.Repeat("x", 200)
	for args, want := range map[string]string{
		`{"path": "server/chat.go", "start_line": 40}`:           "server/chat.go:40",
		`{"pattern": "func Greet", "path": "greet"}`:             "func Greet in greet",
		`{"plugin": "Security Check"}`:                           "Security Check",
		`{"path": "greet.go", "line": 3, "body": "Why export?"}`: "greet.go:3",
		`{}`:                       "",
		`not json`:                 "",
		`{"limit": 5}`:             `{"limit":5}`,
		`{"path": "` + long + `"}`: strings.Repeat("x", 119) + "…",
	} {
		if got := describeCall(json.RawMessage(args)); got != want {
			t.Errorf("describeCall(%s) = %q, want %q", args, got, want)
		}
	}
}

func TestSaveTranscriptReplacesTheFileWhole(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, TranscriptDir, "abc.json")
	llm := &fakeLLM{name: "m"}
	conv := &fakeConv{llm: llm, History: []fakeEntry{{Role: "user", Text: "one"}}}
	if err := saveTranscript(path, conv); err != nil {
		t.Fatalf("saveTranscript: %v", err)
	}
	conv.History = append(conv.History, fakeEntry{Role: "model", Text: "two"})
	if err := saveTranscript(path, conv); err != nil {
		t.Fatalf("saveTranscript: %v", err)
	}
	data, _ := os.ReadFile(path)
	if !bytes.Contains(data, []byte(`"two"`)) {
		t.Errorf("transcript = %s", data)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("only the transcript should be left: %v", entries)
	}
	if _, err := transcriptPath(dir, "../escape"); err == nil {
		t.Error("a session ID that isn't one shouldn't name a file")
	}
}
