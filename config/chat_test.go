package config

import (
	"slices"
	"strings"
	"testing"
)

func TestParseConfigReadsChatSettings(t *testing.T) {
	cfg, err := parseConfig([]byte(`
[Chat.Claude]
Command = "/opt/bin/claude"
Models = ["opus", "sonnet"]
DefaultModel = "sonnet"
`))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	got := cfg.ChatBackend(ChatBackendClaude)
	if got.Command != "/opt/bin/claude" || got.DefaultModel != "sonnet" || got.Disabled ||
		!slices.Equal(got.Models, []string{"opus", "sonnet"}) {
		t.Errorf("unexpected [Chat.Claude]: %+v", got)
	}
	if other := cfg.ChatBackend("codex"); other.Command != "" || other.Disabled {
		t.Errorf("an unknown backend should get the zero settings, got %+v", other)
	}
}

func TestParseConfigReadsTheAntigravityTable(t *testing.T) {
	cfg, err := parseConfig([]byte(`
[Chat]
Agent = "antigravity"

[Chat.Antigravity]
Command = "/home/me/.local/bin/agy acp"
Models = ["gemini-3-pro", "claude-sonnet-4-5"]
DefaultModel = "gemini-3-pro"
Mode = "plan"
`))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if cfg.ChatAgent() != ChatBackendAntigravity {
		t.Errorf("ChatAgent() = %q", cfg.ChatAgent())
	}
	got := cfg.ChatBackend(ChatBackendAntigravity)
	if got.Protocol != ChatProtocolAntigravity || got.Command != "/home/me/.local/bin/agy acp" || got.DefaultModel != "gemini-3-pro" ||
		got.Mode != "plan" || !slices.Equal(got.Models, []string{"gemini-3-pro", "claude-sonnet-4-5"}) {
		t.Errorf("[Chat.Antigravity] = %+v", got)
	}
	if problems := Validate(withChat(cfg.Chat)); len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	// Without the table it is there all the same, at its defaults.
	if got := (Config{}).ChatBackend(ChatBackendAntigravity); got.Protocol != ChatProtocolAntigravity || got.Command != "" {
		t.Errorf("the preset Antigravity agent = %+v", got)
	}
	// The built-in agent first, then the fallbacks.
	if ids := (Config{}).ChatAgentIDs(); !slices.Equal(ids, []string{ChatBackendBuiltin, ChatBackendClaude, ChatBackendAntigravity}) {
		t.Errorf("ChatAgentIDs() = %v", ids)
	}
}

func TestChatSettingsDefaultToNothing(t *testing.T) {
	cfg, err := parseConfig([]byte(`Repos = ["acme/widgets"]`))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if got := cfg.ChatBackend(ChatBackendClaude); got.Disabled || got.Command != "" || len(got.Models) != 0 {
		t.Errorf("a config without [Chat] should leave Claude at its defaults, got %+v", got)
	}
}

func TestUpdateRenderKeepsChatSettings(t *testing.T) {
	// The config RPCs don't model [Chat]; saving anything else carries it over.
	useTempConfig(t, sampleConfig+`
[Chat.Claude]
Disabled = true
Models = ["haiku"]
`)
	sleep := 15
	_, cfg, err := Update{SleepDuration: &sleep}.Render()
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got := cfg.ChatBackend(ChatBackendClaude); !got.Disabled || !slices.Equal(got.Models, []string{"haiku"}) {
		t.Errorf("[Chat.Claude] lost in the round trip: %+v", got)
	}
}

func TestParseConfigReadsChatAgents(t *testing.T) {
	cfg, err := parseConfig([]byte(`
[Chat]
Agent = "gemini"

[Chat.Agents.gemini]
Name = "Gemini CLI"
Command = "gemini --experimental-acp"
Env = { GEMINI_API_KEY = "k" }
Models = ["gemini-2.5-pro"]
Mode = "plan"
AuthMethod = "gemini-api-key"

[Chat.Agents.wrapped]
Protocol = "claude-code"
Command = "my-claude"
`))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if cfg.ChatAgent() != "gemini" {
		t.Errorf("ChatAgent() = %q", cfg.ChatAgent())
	}
	if ids := cfg.ChatAgentIDs(); !slices.Equal(ids, []string{"builtin", "claude", "antigravity", "gemini", "wrapped"}) {
		t.Errorf("ChatAgentIDs() = %v", ids)
	}
	g := cfg.ChatBackend("gemini")
	if g.Protocol != ChatProtocolACP || g.Name != "Gemini CLI" || g.Command != "gemini --experimental-acp" || g.Env["GEMINI_API_KEY"] != "k" ||
		g.Mode != "plan" || g.AuthMethod != "gemini-api-key" || !slices.Equal(g.Models, []string{"gemini-2.5-pro"}) {
		t.Errorf("gemini = %+v (an agent naming no protocol speaks ACP)", g)
	}
	if w := cfg.ChatBackend("wrapped"); w.Protocol != ChatProtocolClaudeCode {
		t.Errorf("wrapped = %+v", w)
	}
	if c := cfg.ChatBackend(ChatBackendClaude); c.Protocol != ChatProtocolClaudeCode {
		t.Errorf("[Chat.Claude] is always Claude Code: %+v", c)
	}
	if problems := Validate(withChat(cfg.Chat)); len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
}

func TestChatAgentIsEmptyUnlessTheConfigNamesOne(t *testing.T) {
	// Empty: new chats talk to the first agent that can run, the built-in
	// one first.
	if got := (Config{}).ChatAgent(); got != "" {
		t.Errorf("ChatAgent() = %q", got)
	}
	if got := (Config{Chat: ChatSettings{Agent: " claude "}}).ChatAgent(); got != ChatBackendClaude {
		t.Errorf("ChatAgent() = %q", got)
	}
}

func TestParseConfigReadsTheBuiltinTable(t *testing.T) {
	cfg, err := parseConfig([]byte(`
[Chat]
Agent = "builtin"

[Chat.Builtin]
Name = "Reviewer"
Provider = "openrouter"
Models = ["anthropic/claude-sonnet-4.5", "openai/gpt-5"]
DefaultModel = "openai/gpt-5"

[Chat.Agents.fast]
Protocol = "builtin"
Provider = "gemini"
DefaultModel = "gemini-flash-lite-latest"
`))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	got := cfg.ChatBackend(ChatBackendBuiltin)
	if got.Protocol != ChatProtocolBuiltin || got.Name != "Reviewer" || got.Provider != AIProviderOpenRouter ||
		got.DefaultModel != "openai/gpt-5" || !slices.Equal(got.Models, []string{"anthropic/claude-sonnet-4.5", "openai/gpt-5"}) {
		t.Errorf("[Chat.Builtin] = %+v", got)
	}
	if fast := cfg.ChatBackend("fast"); fast.Protocol != ChatProtocolBuiltin || fast.Provider != AIProviderGemini {
		t.Errorf("[Chat.Agents.fast] = %+v", fast)
	}
	if problems := Validate(withChat(cfg.Chat)); len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	// Without the table it is there all the same, on Gemini.
	if got := (Config{}).ChatBackend(ChatBackendBuiltin); got.Protocol != ChatProtocolBuiltin || got.Provider != AIProviderGemini {
		t.Errorf("the built-in agent = %+v", got)
	}
}

func TestTheBuiltinAgentTakesItsProviderFromAI(t *testing.T) {
	for _, tt := range []struct {
		name               string
		ai                 AISettings
		table              ChatBackendSettings
		provider, defModel string
	}{
		{"nothing set", AISettings{}, ChatBackendSettings{}, AIProviderGemini, ""},
		{"a command provider isn't an API", AISettings{DefaultProvider: AIProviderCommand}, ChatBackendSettings{}, AIProviderGemini, ""},
		{"[AI] OpenRouter, with its model", AISettings{DefaultProvider: AIProviderOpenRouter, DefaultModel: "vendor/m"}, ChatBackendSettings{},
			AIProviderOpenRouter, "vendor/m"},
		{"the table's own model wins", AISettings{DefaultProvider: AIProviderOpenRouter, DefaultModel: "vendor/m"},
			ChatBackendSettings{DefaultModel: "vendor/other"}, AIProviderOpenRouter, "vendor/other"},
		{"a list of models leaves the default to the agent", AISettings{DefaultProvider: AIProviderOpenRouter, DefaultModel: "vendor/m"},
			ChatBackendSettings{Models: []string{"vendor/a"}}, AIProviderOpenRouter, ""},
		{"models of the other provider leave [AI]'s", AISettings{DefaultProvider: AIProviderOpenRouter, DefaultModel: "vendor/m"},
			ChatBackendSettings{Models: []string{"gemini:gemini-x", "openrouter:"}}, AIProviderOpenRouter, "vendor/m"},
		{"the table's provider wins", AISettings{DefaultProvider: AIProviderOpenRouter, DefaultModel: "vendor/m"},
			ChatBackendSettings{Provider: AIProviderGemini}, AIProviderGemini, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := Config{AI: tt.ai, Chat: ChatSettings{Builtin: tt.table}}.ChatBackend(ChatBackendBuiltin)
			if got.Provider != tt.provider || got.DefaultModel != tt.defModel {
				t.Errorf("Provider, DefaultModel = %q, %q; want %q, %q", got.Provider, got.DefaultModel, tt.provider, tt.defModel)
			}
		})
	}
}

func TestSplitChatModel(t *testing.T) {
	for _, tt := range []struct{ id, provider, wantProvider, wantModel string }{
		{"gemini-2.5-pro", AIProviderGemini, AIProviderGemini, "gemini-2.5-pro"},
		{" openrouter: vendor/m ", AIProviderGemini, AIProviderOpenRouter, "vendor/m"},
		{"gemini:gemini-x", AIProviderOpenRouter, AIProviderGemini, "gemini-x"},
		// A colon of the model's own, and OpenRouter's own vendor.
		{"vendor/m:free", AIProviderOpenRouter, AIProviderOpenRouter, "vendor/m:free"},
		{"openrouter:vendor/m:free", AIProviderGemini, AIProviderOpenRouter, "vendor/m:free"},
		{"openrouter/auto", AIProviderOpenRouter, AIProviderOpenRouter, "openrouter/auto"},
		{"", AIProviderGemini, AIProviderGemini, ""},
		{"openrouter:", AIProviderGemini, AIProviderOpenRouter, ""},
	} {
		if p, m := SplitChatModel(tt.id, tt.provider); p != tt.wantProvider || m != tt.wantModel {
			t.Errorf("SplitChatModel(%q, %q) = %q, %q; want %q, %q", tt.id, tt.provider, p, m, tt.wantProvider, tt.wantModel)
		}
	}
}

func TestChatTable(t *testing.T) {
	for id, want := range map[string]string{
		ChatBackendBuiltin:     "[Chat.Builtin]",
		ChatBackendClaude:      "[Chat.Claude]",
		ChatBackendAntigravity: "[Chat.Antigravity]",
		"gemini":               "[Chat.Agents.gemini]",
		"my-agent_2":           "[Chat.Agents.my-agent_2]",
		"my agent":             `[Chat.Agents."my agent"]`,
	} {
		if got := ChatTable(id); got != want {
			t.Errorf("ChatTable(%q) = %q, want %q", id, got, want)
		}
	}
}

func withChat(chat ChatSettings) *Config {
	cfg := validConfig()
	cfg.Chat = chat
	return cfg
}

func TestValidateChecksTheChatAgents(t *testing.T) {
	for _, tt := range []struct {
		name  string
		chat  ChatSettings
		field string
		want  string
	}{
		{"an unknown agent", ChatSettings{Agent: "codex"}, "Chat.Agent", `there is no agent "codex": define it in [Chat.Agents.codex]`},
		{"claude's table reused", ChatSettings{Agents: map[string]ChatBackendSettings{"claude": {Command: "claude-code-acp"}}},
			"Chat.Agents.claude", "a preset agent: configure it in [Chat.Claude]"},
		{"the built-in agent's table reused", ChatSettings{Agents: map[string]ChatBackendSettings{"builtin": {Protocol: "builtin"}}},
			"Chat.Agents.builtin", "a preset agent: configure it in [Chat.Builtin]"},
		{"antigravity's table reused", ChatSettings{Agents: map[string]ChatBackendSettings{"antigravity": {Command: "agy acp"}}},
			"Chat.Agents.antigravity", "a preset agent: configure it in [Chat.Antigravity]"},
		{"an unknown protocol", ChatSettings{Agents: map[string]ChatBackendSettings{"x": {Command: "x", Protocol: "smoke"}}},
			"Chat.Agents.x.Protocol", `unknown protocol "smoke" (expected one of: acp, antigravity, builtin, claude-code)`},
		{"an ACP agent without a command", ChatSettings{Agents: map[string]ChatBackendSettings{"x": {}}},
			"Chat.Agents.x.Command", "is required"},
		{"a command that won't split", ChatSettings{Agents: map[string]ChatBackendSettings{"x": {Command: `"open`}}},
			"Chat.Agents.x.Command", ""},
		{"a protocol for [Chat.Claude]", ChatSettings{Claude: ChatBackendSettings{Protocol: "acp"}},
			"Chat.Claude.Protocol", "always Claude Code"},
		{"a protocol for [Chat.Antigravity]", ChatSettings{Antigravity: ChatBackendSettings{Protocol: "acp"}},
			"Chat.Antigravity.Protocol", "always Antigravity"},
		{"a preset agent's command that won't split", ChatSettings{Antigravity: ChatBackendSettings{Command: `"agy`}},
			"Chat.Antigravity.Command", ""},
		{"a protocol for [Chat.Builtin]", ChatSettings{Builtin: ChatBackendSettings{Protocol: "acp"}},
			"Chat.Builtin.Protocol", "always the built-in agent"},
		{"a command for the built-in agent", ChatSettings{Builtin: ChatBackendSettings{Command: "claude"}},
			"Chat.Builtin.Command", "takes no command"},
		{"an environment for the built-in agent", ChatSettings{Builtin: ChatBackendSettings{Env: map[string]string{"GEMINI_API_KEY": "k"}}},
			"Chat.Builtin.Env", "the server's environment"},
		{"an unknown provider", ChatSettings{Builtin: ChatBackendSettings{Provider: "command"}},
			"Chat.Builtin.Provider", `unknown provider "command"`},
		{"OpenRouter without a model", ChatSettings{Builtin: ChatBackendSettings{Provider: "openrouter"}},
			"Chat.Builtin.DefaultModel", "OpenRouter needs a model"},
		{"a model on an unknown provider", ChatSettings{Builtin: ChatBackendSettings{Models: []string{"gemini-x", "anthropic:claude"}}},
			"Chat.Builtin.Models", `entry 1: "anthropic:claude" names an unknown provider "anthropic"`},
		{"a provider without a model", ChatSettings{Builtin: ChatBackendSettings{DefaultModel: "openrouter:"}},
			"Chat.Builtin.DefaultModel", "names a provider but no model"},
		{"a built-in-protocol agent with a command", ChatSettings{Agents: map[string]ChatBackendSettings{"x": {Protocol: "builtin", Command: "x"}}},
			"Chat.Agents.x.Command", "takes no command"},
		{"a provider for Claude Code", ChatSettings{Claude: ChatBackendSettings{Provider: "gemini"}},
			"Chat.Claude.Provider", "only the built-in agent calls an LLM API itself"},
		{"a provider for an ACP agent", ChatSettings{Agents: map[string]ChatBackendSettings{"x": {Command: "x", Provider: "gemini"}}},
			"Chat.Agents.x.Provider", "only the built-in agent"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			problems := Validate(withChat(tt.chat))
			if len(problems) != 1 || problems[0].Field != tt.field || !strings.Contains(problems[0].Message, tt.want) {
				t.Errorf("problems = %v, want one for %s mentioning %q", problems, tt.field, tt.want)
			}
		})
	}
	// A Claude Code or Antigravity agent of [Chat.Agents] may leave Command to
	// the default.
	if problems := Validate(withChat(ChatSettings{Agent: "c2", Agents: map[string]ChatBackendSettings{"c2": {Protocol: ChatProtocolClaudeCode}}})); len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	if problems := Validate(withChat(ChatSettings{Agent: "work", Agents: map[string]ChatBackendSettings{"work": {Protocol: ChatProtocolAntigravity}}})); len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	// The preset agents need no table.
	for _, agent := range []string{ChatBackendBuiltin, ChatBackendAntigravity} {
		if problems := Validate(withChat(ChatSettings{Agent: agent})); len(problems) != 0 {
			t.Errorf("problems = %v", problems)
		}
	}
	// The built-in agent offers models of both providers; another agent's
	// model IDs are its own.
	if problems := Validate(withChat(ChatSettings{
		Builtin: ChatBackendSettings{DefaultModel: "openrouter:vendor/m:free", Models: []string{"gemini-x", "gemini:gemini-y", "openrouter:vendor/n"}},
		Claude:  ChatBackendSettings{Models: []string{"us.anthropic:claude"}},
	})); len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	// OpenRouter takes its model from [AI] DefaultModel.
	cfg := withChat(ChatSettings{Builtin: ChatBackendSettings{Provider: AIProviderOpenRouter}})
	cfg.AI.DefaultModel = "vendor/m"
	if problems := Validate(cfg); len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	// What the built-in agent only inherits from [AI] isn't held against
	// the config: OpenRouter there with no model, each feature naming its
	// own, was fine before the agent and still is.
	for _, chat := range []ChatSettings{
		{},
		{Builtin: ChatBackendSettings{Name: "Reviewer"}},
		{Agents: map[string]ChatBackendSettings{"x": {Protocol: ChatProtocolBuiltin}}},
	} {
		cfg := withChat(chat)
		cfg.AI.DefaultProvider = AIProviderOpenRouter
		cfg.AIFeatures = []AIFeature{{ID: "review-ease", Enabled: true, Model: "vendor/m"}}
		if problems := Validate(cfg); len(problems) != 0 {
			t.Errorf("an agent inheriting OpenRouter from [AI] (%+v): problems = %v", chat, problems)
		}
	}
	// Nor are a disabled agent's provider and models.
	for _, builtin := range []ChatBackendSettings{
		{Disabled: true, Provider: AIProviderOpenRouter},
		{Disabled: true, Provider: "command"},
		{Disabled: true, Models: []string{"anthropic:claude"}},
	} {
		if problems := Validate(withChat(ChatSettings{Builtin: builtin})); len(problems) != 0 {
			t.Errorf("a disabled agent (%+v): problems = %v", builtin, problems)
		}
	}
}

func TestUpdateRenderKeepsChatAgents(t *testing.T) {
	useTempConfig(t, sampleConfig+`
[Chat]
Agent = "gemini"

[Chat.Agents.gemini]
Command = "gemini --experimental-acp"
Env = { GEMINI_API_KEY = "k" }
`)
	sleep := 15
	_, cfg, err := Update{SleepDuration: &sleep}.Render()
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if g := cfg.ChatBackend("gemini"); cfg.ChatAgent() != "gemini" || g.Command != "gemini --experimental-acp" || g.Env["GEMINI_API_KEY"] != "k" {
		t.Errorf("[Chat] lost in the round trip: %+v", cfg.Chat)
	}
}
