package chat

import (
	"bytes"
	"context"
	"crs/config"
	"crs/internal/pluginkit"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// BuiltinBackend is the server's own chat agent, the preferred one
// (config.ChatProtocolBuiltin): the plugin kit's tool loop (pluginkit.Agent)
// on an LLM API, running in the server. The API is Gemini or OpenRouter: the
// one its table's Provider names, or for a model that names its own
// (config.SplitChatModel) that one, so an agent can offer models of both. It
// needs nothing installed, only the API key of a provider it has a model on,
// and its tools reach where no agent outside the server can: beside the
// PR's diff and checkout (the kit's standard tools, read-only), the server
// hands it its own (Tools): the PR's plugins and their output, its AI
// features' results, and the reviewer's pending local comments, which it can
// add to. The other protocols run an agent installed on this machine as a
// fallback.
//
// Each turn is one pluginkit.Agent.Converse on the chat's conversation. The
// conversation is the agent's transcript in the provider's own shape, which
// the backend saves in the chat's working directory after each turn
// (TranscriptDir) and resumes on the next, so a chat survives the server
// restarting. A turn that fails saves nothing: the next carries on from the
// last turn that finished. A transcript that can't be carried on — missing,
// written by another provider or model, grown past transcriptBudget, or
// refused by the provider (RequestRejected, as one longer than the model's
// context is) — fails the turn before it answers, and the Manager starts a
// new conversation that carries the chat's history.
type BuiltinBackend struct {
	// AgentID is the agent's ID; empty means config.ChatBackendBuiltin.
	AgentID string
	// Settings returns the agent's table ([Chat.Builtin]) as config has it
	// now, its Provider resolved (config.ChatBackend).
	Settings func() config.ChatBackendSettings
	// Tools returns the tools a turn offers beyond the standard ones, for the
	// chat's PR: the server's. Nil offers the standard ones alone.
	Tools func(ctx context.Context, pr PRContext) []pluginkit.Tool
	// NewModel builds the model a turn talks to; nil means pluginkit.NewModel.
	// Tests replace it.
	NewModel func(provider, model string) (BuiltinModel, error)
	// Getenv reads the server's environment, for the API key Info checks
	// for; nil means os.Getenv.
	Getenv func(string) string
}

// BuiltinModel is the model a BuiltinBackend talks to: a *pluginkit.Model, or
// a stand-in in tests.
type BuiltinModel interface {
	pluginkit.ChatModel
	// ResumeChat carries on a conversation a Transcript saved; it fails for
	// one this model can't carry on.
	ResumeChat(system string, tools []pluginkit.ChatTool, transcript []byte) (pluginkit.Conversation, error)
	// String names the model for messages.
	String() string
}

// transcriber is a conversation that can be saved, as a *pluginkit.Chat can.
type transcriber interface {
	Transcript() ([]byte, error)
}

// builtinName is what clients call the built-in agent unless its table names
// it.
const builtinName = "Built-in agent"

// TranscriptDir is the directory of a chat's working directory the built-in
// agent keeps its conversations in, one file per conversation.
const TranscriptDir = "agent"

// Bounds on one turn of the built-in agent. A reviewer's question can take a
// fair amount of reading; the Manager's turn timeout bounds the whole of it.
const (
	builtinMaxTurns    = 40
	builtinToolTimeout = 5 * time.Minute
)

// builtinKeyEnv are the variables the providers' API keys are read from.
var builtinKeyEnv = map[string]string{
	config.AIProviderGemini:     "GEMINI_API_KEY",
	config.AIProviderOpenRouter: "OPENROUTER_API_KEY",
}

// NewBuiltinBackend is a built-in agent with the given ID, reading its
// settings from settings and offering tools beside the standard ones.
func NewBuiltinBackend(id string, settings func() config.ChatBackendSettings,
	tools func(ctx context.Context, pr PRContext) []pluginkit.Tool) *BuiltinBackend {
	return &BuiltinBackend{AgentID: id, Settings: settings, Tools: tools}
}

func (b *BuiltinBackend) ID() string {
	if b.AgentID != "" {
		return b.AgentID
	}
	return config.ChatBackendBuiltin
}

func (b *BuiltinBackend) settings() config.ChatBackendSettings {
	if b.Settings == nil {
		return config.ChatBackendSettings{Protocol: config.ChatProtocolBuiltin, Provider: config.AIProviderGemini}
	}
	return b.Settings()
}

func (b *BuiltinBackend) getenv(key string) string {
	if b.Getenv != nil {
		return b.Getenv(key)
	}
	return os.Getenv(key)
}

// provider is the LLM API of the agent's models that name none: the table's,
// as config resolved it, else Gemini.
func provider(s config.ChatBackendSettings) string {
	if p := strings.TrimSpace(s.Provider); p != "" {
		return p
	}
	return config.AIProviderGemini
}

// defaultModel is the model a chat that names none runs, and the provider it
// is on: the table's DefaultModel, else Gemini's default model, else
// (OpenRouter, which has none) the first of Models there, or failing that the
// first of them at all; the model is empty when there is none.
func defaultModel(s config.ChatBackendSettings) (string, string) {
	own := provider(s)
	if p, model := config.SplitChatModel(s.DefaultModel, own); model != "" {
		return p, model
	}
	if own == config.AIProviderGemini {
		return own, pluginkit.GeminiDefaultModel
	}
	var first [2]string
	for _, id := range s.Models {
		p, model := config.SplitChatModel(id, own)
		switch {
		case model == "":
		case p == own:
			return p, model
		case first[1] == "":
			first = [2]string{p, model}
		}
	}
	if first[1] != "" {
		return first[0], first[1]
	}
	return own, ""
}

// Info says what the agent offers. It can run when any of its models can:
// each is on one provider, whose API key may be missing while the other's is
// set. The model a new chat starts with is the agent's default, or when that
// one can't run the first that can.
func (b *BuiltinBackend) Info() BackendInfo {
	s := b.settings()
	info := BackendInfo{ID: b.ID(), Name: agentName(s, builtinName), Builtin: true, Models: b.models(s)}
	if s.Disabled {
		info.Reason = "it is disabled in the config (" + config.ChatTable(b.ID()) + " Disabled)"
		info.Disabled = true
		return info
	}
	runs := slices.IndexFunc(info.Models, func(m Model) bool { return m.Unavailable == "" })
	if runs < 0 {
		info.Reason = info.Models[0].Unavailable
		return info
	}
	info.Available = true
	info.DefaultModel = info.Models[runs].ID
	return info
}

// providerName names a provider for messages.
func providerName(p string) string {
	switch p {
	case config.AIProviderGemini:
		return "Gemini"
	case config.AIProviderOpenRouter:
		return "OpenRouter"
	}
	return p
}

// models are the models the built-in agent offers: its default first, named
// for the model it runs, then the configured ones, each with its provider and
// why it can't run when it can't.
func (b *BuiltinBackend) models(s config.ChatBackendSettings) []Model {
	type key struct{ provider, model string }
	p, model := defaultModel(s)
	def := Model{Name: "Default", Provider: providerName(p), Unavailable: b.modelProblem(p, model)}
	if model != "" {
		def.Name = "Default (" + model + ")"
	}
	models := []Model{def}
	seen := map[key]bool{{p, model}: true}
	for _, id := range s.Models {
		p, model := config.SplitChatModel(id, provider(s))
		if model == "" || seen[key{p, model}] {
			continue
		}
		seen[key{p, model}] = true
		models = append(models, Model{ID: strings.TrimSpace(id), Name: model,
			Provider: providerName(p), Unavailable: b.modelProblem(p, model)})
	}
	return models
}

// modelProblem is why the agent can't run model on provider p, as far as can
// be told without asking the provider; empty when it can.
func (b *BuiltinBackend) modelProblem(p, model string) string {
	table := config.ChatTable(b.ID())
	key, known := builtinKeyEnv[p]
	switch {
	case !known:
		return fmt.Sprintf("its provider %q is none it can call (%s Provider: %q or %q)",
			p, table, config.AIProviderGemini, config.AIProviderOpenRouter)
	case strings.TrimSpace(b.getenv(key)) == "":
		return fmt.Sprintf("%s isn't set in the server's environment (it calls %s; %s Provider and Models pick the API)",
			key, providerName(p), table)
	case model == "":
		return fmt.Sprintf("OpenRouter needs a model: set %s DefaultModel, or [AI] DefaultModel", table)
	case p == config.AIProviderGemini && strings.Contains(strings.TrimPrefix(model, "models/"), "/"):
		return fmt.Sprintf("it isn't a Gemini model ID (for one on OpenRouter, write \"%s:%s\" in %s)",
			config.AIProviderOpenRouter, model, table)
	}
	return ""
}

// ModelProblem is why the agent can't run the model a chat names, listed or
// not: a chat keeps the one it started with whatever the config has done
// since, and an ID that names no provider moves with the table's.
func (b *BuiltinBackend) ModelProblem(picked string) string {
	return b.modelProblem(pickedModel(b.settings(), picked))
}

// pickedModel is the provider and model of a chat that names picked: that
// one, else the default.
func pickedModel(s config.ChatBackendSettings, picked string) (string, string) {
	if p, model := config.SplitChatModel(picked, provider(s)); model != "" {
		return p, model
	}
	return defaultModel(s)
}

// model builds the model a turn talks to: the one the chat picked, else the
// default.
func (b *BuiltinBackend) model(s config.ChatBackendSettings, picked string) (BuiltinModel, error) {
	p, name := pickedModel(s, picked)
	newModel := b.NewModel
	if newModel == nil {
		newModel = func(provider, model string) (BuiltinModel, error) {
			m, err := pluginkit.NewModel(provider, model)
			if err != nil {
				return nil, err
			}
			return m, nil
		}
	}
	return newModel(p, name)
}

// sessionIDPattern is the form of the conversation IDs the Manager hands out,
// which name the transcripts' files.
var sessionIDPattern = regexp.MustCompile(`^[0-9A-Za-z-]{1,64}$`)

// transcriptPath is where the conversation id of the chat whose working
// directory is workDir is saved.
func transcriptPath(workDir, id string) (string, error) {
	if !sessionIDPattern.MatchString(id) {
		return "", fmt.Errorf("%q can't name a conversation", id)
	}
	return filepath.Join(workDir, TranscriptDir, id+".json"), nil
}

// ErrNoConversation means the built-in agent has no saved conversation to
// carry on, or none it should: the Manager then starts a new one carrying the
// chat's history.
var ErrNoConversation = errors.New("the built-in agent's conversation isn't saved")

// transcriptBudget is how big a saved conversation may grow, less its images
// (transcriptWeight), before the next turn starts a new one carrying the
// chat's history rather than resending it all: about 64k tokens, which leaves
// a model with a 128k context room for the system prompt, the tools and a
// turn's own reading. Every request resends the whole conversation, tool
// results included, so one that kept growing would end up refused on every
// turn.
const transcriptBudget = 256 << 10

// imageWeight is what an image in a saved conversation counts for against
// transcriptBudget, in place of its encoded bytes: about the thousand tokens
// a model takes one for.
const imageWeight = 4 << 10

// encodedImage matches an image's bytes in a saved conversation: a long run of
// base64, as Gemini's inlineData and OpenRouter's data URLs carry them.
var encodedImage = regexp.MustCompile(`[A-Za-z0-9+/]{1000,}={0,2}`)

// transcriptWeight is how much of a model's context a saved conversation
// takes, in bytes: its size with each image counted as imageWeight.
func transcriptWeight(transcript []byte) int {
	weight := len(transcript)
	for _, m := range encodedImage.FindAllIndex(transcript, -1) {
		weight += imageWeight - (m[1] - m[0])
	}
	return weight
}

func (b *BuiltinBackend) Turn(ctx context.Context, t Turn, emit func(Event)) (TurnResult, error) {
	s := b.settings()
	if info := b.Info(); !info.Available {
		return TurnResult{Resumed: t.Resume}, fmt.Errorf("%s isn't available: %s", info.Name, info.Reason)
	}
	path, err := transcriptPath(t.WorkDir, t.SessionID)
	if err != nil {
		return TurnResult{}, err
	}
	model, err := b.model(s, t.Model)
	if err != nil {
		// Starting over wouldn't help a model that can't be built.
		return TurnResult{Resumed: t.Resume}, err
	}

	var pr PRContext
	if t.PR != nil {
		pr = *t.PR
	}
	tools, workspace := b.tools(ctx, pr)
	agent := pluginkit.Agent{
		Model:       model,
		System:      builtinSystemPrompt(pr, workspace, tools),
		Tools:       tools,
		MaxTurns:    builtinMaxTurns,
		ToolTimeout: builtinToolTimeout,
		Log:         &slogWriter{chat: filepath.Base(t.WorkDir)},
	}

	var result TurnResult
	var conv pluginkit.Conversation
	if t.Resume {
		saved, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return result, ErrNoConversation
		}
		if err != nil {
			return result, fmt.Errorf("reading the built-in agent's conversation: %w", err)
		}
		if weight := transcriptWeight(saved); weight > transcriptBudget {
			slog.Info("The built-in chat agent's conversation is too long to carry on; starting a new one",
				"chat", filepath.Base(t.WorkDir), "bytes", weight)
			return result, fmt.Errorf("%w: it outgrew %d KB", ErrNoConversation, transcriptBudget>>10)
		}
		conv, err = model.ResumeChat(agent.System, agent.ToolSpecs(), saved)
		if err != nil {
			return result, fmt.Errorf("carrying on the built-in agent's conversation: %w", err)
		}
		result.SessionID, result.Resumed = t.SessionID, true
	} else if conv, err = agent.Start(); err != nil {
		return result, err
	}

	images, err := readTurnImages(t.Images)
	if err != nil {
		return result, err
	}

	agent.OnStep = func(step pluginkit.Step) {
		if !result.Answered {
			result.Answered = true
			if !t.Resume {
				// The conversation is the agent's once the model has taken its
				// first message.
				result.SessionID = t.SessionID
				emit(Event{Kind: EventSession, SessionID: t.SessionID})
			}
		}
		switch step.Kind {
		case pluginkit.StepText:
			emit(Event{Kind: EventText, Text: step.Text})
		case pluginkit.StepToolCall:
			emit(Event{Kind: EventToolUse, ToolUseID: step.CallID, Tool: step.Call.Name, Detail: describeCall(step.Call.Args)})
		case pluginkit.StepToolResult:
			emit(Event{Kind: EventToolResult, ToolUseID: step.CallID, IsError: step.Err != ""})
		}
	}
	if _, err := agent.Converse(ctx, conv, pluginkit.Task{Prompt: t.Prompt, Images: images}); err != nil {
		if t.Resume && !result.Answered && pluginkit.RequestRejected(err) {
			// The provider refused the conversation itself before the model
			// said anything (most likely it outgrew the model's context), so
			// it would refuse it on every turn: start a new one instead.
			slog.Info("The built-in chat agent's conversation was refused; starting a new one",
				"chat", filepath.Base(t.WorkDir), "error", err)
			result.Resumed = false
		}
		if t.Resume && result.Answered {
			forgetTranscript(path, filepath.Base(t.WorkDir))
		}
		return result, fmt.Errorf("%s: %w", model, err)
	}
	if result.SessionID == "" {
		// The model never took the conversation's first message, so nothing
		// will resume it: the next turn starts a new one.
		return result, nil
	}
	if err := saveTranscript(path, conv); err != nil {
		// The next turn starts a new conversation carrying the chat's
		// history, which is all a reply needs.
		slog.Warn("Could not save the built-in chat agent's conversation", "path", path, "error", err)
	}
	return result, nil
}

// tools are the tools a turn offers: the PR's diff, its checkout when there
// is one (with the workspace, nil without), and the server's.
func (b *BuiltinBackend) tools(ctx context.Context, pr PRContext) ([]pluginkit.Tool, *pluginkit.Workspace) {
	var workspace *pluginkit.Workspace
	if pr.Checkout != "" {
		ws, err := pluginkit.NewWorkspace(pr.Checkout, pr.AtHead)
		if err != nil {
			slog.Warn("The built-in chat agent can't read the PR's checkout", "checkout", pr.Checkout, "error", err)
		} else {
			workspace = ws
		}
	}
	tools := pluginkit.StandardTools(pluginkit.ToolOptions{Workspace: workspace, Diff: pr.Diff})
	if b.Tools != nil {
		tools = append(tools, b.Tools(ctx, pr)...)
	}
	return tools, workspace
}

// forgetTranscript drops the saved conversation of a resumed turn that failed
// once the model had answered: cut off, stopped, or a request failing partway.
// What it saved ends before that turn, which the reviewer still sees, along
// with what the agent did in it (comments added, plugins run); carried on from
// there, the agent would have forgotten all of that, and might do it again.
// Without it the next turn starts a new conversation carrying the chat's
// history, this turn's included.
func forgetTranscript(path, chat string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("Could not drop the built-in chat agent's conversation after a failed turn", "chat", chat, "error", err)
	}
}

// saveTranscript writes the conversation to path, whole or not at all.
func saveTranscript(path string, conv pluginkit.Conversation) error {
	t, ok := conv.(transcriber)
	if !ok {
		return errors.New("the conversation can't be saved")
	}
	data, err := t.Transcript()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".transcript-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// readTurnImages reads the images a turn's message attached, to show the
// model.
func readTurnImages(images []TurnImage) ([]pluginkit.Image, error) {
	if len(images) == 0 {
		return nil, nil
	}
	out := make([]pluginkit.Image, 0, len(images))
	for _, img := range images {
		data, err := os.ReadFile(img.Path)
		if err != nil {
			return nil, fmt.Errorf("reading an attached image: %w", err)
		}
		out = append(out, pluginkit.Image{MIMEType: img.MIMEType, Data: data})
	}
	return out, nil
}

// detailKeys are the arguments a tool call is described by, in the order to
// look for them: what it searches for, then what it reads.
var detailKeys = []string{"pattern", "path", "plugin", "feature", "revision", "task"}

// describeCall is what a chat shows a tool call to be on: the path it reads
// (with its line), the pattern it searches for, the plugin it runs, ...; else
// its arguments, cut short.
func describeCall(args json.RawMessage) string {
	var fields map[string]any
	if err := json.Unmarshal(args, &fields); err != nil || len(fields) == 0 {
		return ""
	}
	for _, key := range detailKeys {
		value, ok := fields[key].(string)
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		detail := strings.TrimSpace(value)
		if key == "pattern" {
			if p, ok := fields["path"].(string); ok && p != "" {
				detail += " in " + p
			}
		}
		for _, lineKey := range []string{"line", "start_line"} {
			if line, ok := fields[lineKey].(float64); ok && line > 0 {
				detail += fmt.Sprintf(":%d", int(line))
				break
			}
		}
		return clipDetail(detail)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, args); err != nil {
		return ""
	}
	return clipDetail(compact.String())
}

// clipDetail cuts a tool call's detail to one short line.
func clipDetail(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const max = 120
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max-1]) + "…"
}

// builtinSystemPrompt frames every turn of the built-in agent: where it is,
// what its tools reach, and what it may do with them.
func builtinSystemPrompt(pr PRContext, workspace *pluginkit.Workspace, tools []pluginkit.Tool) string {
	has := map[string]bool{}
	for _, t := range tools {
		has[t.Name] = true
	}
	var b strings.Builder
	b.WriteString("You are the review assistant built into Code Review Server, a review dashboard, helping a code reviewer review the GitHub pull request " +
		pr.ref() + ". The reviewer talks to you in a chat panel beside the PR's diff.\n\n")
	b.WriteString("What your tools reach:\n")
	if has["read_pr_diff"] {
		b.WriteString("- The PR's diff as it is now: list_pr_files, then read_pr_diff. Its line numbers are the lines of the files after the PR, the ones comments anchor to.\n")
	}
	switch {
	case workspace != nil && workspace.AtHead:
		b.WriteString("- The repository, checked out at the PR's head: read_file, list_directory, find_files, search_code, and the git tools for its history.\n")
	case workspace != nil:
		b.WriteString("- A local clone of the repository, which may not be at the PR's head: read_file, list_directory, find_files, search_code, and the git tools. Trust the diff for what the PR changes and the clone for the code around it.\n")
	default:
		b.WriteString("- There is no local checkout of the repository, so you can read the PR's diff but not the code around it.\n")
	}
	if has["list_plugins"] {
		b.WriteString("- The plugins the reviewer runs on PRs (checks, summaries, reviews by other tools): list_plugins, get_plugin_output, and run_plugin to run one again.\n")
	}
	if has["list_ai_features"] {
		b.WriteString("- The server's AI features and what each found for this PR: list_ai_features, get_ai_feature_output.\n")
	}
	if has["list_local_comments"] {
		b.WriteString("- The reviewer's pending review comments, which they haven't submitted yet: list_local_comments, and add_local_comment to add one.\n")
	}
	b.WriteString("\nHow to work:\n")
	b.WriteString("- Look before you answer: read the code and the tools' output rather than guess, and say so when something is beyond what you can see.\n")
	b.WriteString("- You can read files but not change them, and you can't run commands. Never claim to have edited, run or tested something.\n")
	if has["add_local_comment"] {
		b.WriteString("- A comment you add is pending: it stays in this dashboard until the reviewer submits their review, and they can edit or delete it first. Add comments only when the reviewer asks for them, each on a line of the diff, written as the reviewer would post it.\n")
	}
	if has["run_plugin"] {
		b.WriteString("- Running a plugin takes time and can cost the reviewer money; run one when they ask, or when you need output that is missing or out of date.\n")
	}
	b.WriteString("- The first message carries the PR's description and its diff when the conversation started; the tools read the PR as it is now. Files the messages say are in your working directory (pr.md, pr.diff, images/…) are not for your tools: the description and diff are above, images come with the message that attached them.\n")
	b.WriteString("- Answer concisely in GitHub-flavored Markdown, and cite code as path:line.\n")
	return b.String()
}

// slogWriter logs the agent's lines at debug level, one per line.
type slogWriter struct {
	chat string
}

func (w *slogWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line != "" {
			slog.Debug("Built-in chat agent", "chat", w.chat, "step", line)
		}
	}
	return len(p), nil
}
