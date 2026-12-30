// Package chat lets a reviewer talk to a local coding agent about the PR they
// are reviewing. A chat is a conversation with one agent (a Backend), held by
// the server: the conversation and its messages are stored in the
// ChatSessions and ChatMessages tables, so a client can leave and come back to
// it, and each turn runs the agent headless in a working directory of the
// chat's own.
//
// A new chat talks to the agent its client names, else to the config's
// default ([Chat] Agent), else to the first agent that can run; each chat
// keeps the agent it started with. Each agent is run over a Protocol
// (agents.go). The preferred one is the server's own agent (builtin.go): the
// plugin kit's tool loop on an LLM API, in the server, whose tools reach the
// server's plugins, AI features and local comments as well as the PR's code.
// The fallbacks run a coding agent installed on this machine: Claude Code's
// own CLI (claude.go), or any agent that speaks the Agent Client Protocol
// (acp.go, antigravity.go). A Source lists the agents, the built-in one
// first; ConfigSource reads them from config.
//
// The first message of a conversation tells the agent we're reviewing the PR,
// carries what the reviewer asked, then the PR's description and diff, so the
// agent starts with them in context; the same are written to files in the
// working directory, where it can read them again. A message can attach
// images too (images.go): a screenshot, say. Later turns resume the
// agent's own session, which keeps the full transcript. The agent can read
// and search files but not change anything or run commands.
//
// A PR can have any number of chats, each a conversation of its own, so the
// reviewer can clear the context by starting another and go back to an older
// one later. Fork starts a new conversation that carries an old one's
// messages: the agent gets them, and the PR as it is now, with the next
// message. The fork may talk to another agent, or another of its models, which
// is how a reviewer switches partway through a conversation. Rename titles a
// chat.
//
// Nothing here waits on the agent: Start and Send store the reviewer's
// message and return, the turn runs in the background, and the Manager's
// OnChange announces each step so clients read the chat again (GetChat)
// rather than poll. Whether a turn is running is kept in memory, so a restart
// can never leave a chat claiming to be busy.
package chat

import (
	"cmp"
	"context"
	"crs/database"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Backend is a chat agent the server can drive.
type Backend interface {
	// ID is the stable identifier clients and config use, e.g. "claude".
	ID() string
	// Info describes the backend as config sets it up right now.
	Info() BackendInfo
	// Turn runs one turn of a conversation: it sends t.Prompt, calls emit with
	// each step as the agent takes it, and returns when the agent has
	// answered, failed, or ctx ended. emit is never called concurrently, nor
	// after Turn returns.
	Turn(ctx context.Context, t Turn, emit func(Event)) (TurnResult, error)
}

// BackendInfo is what a client is told about a backend.
type BackendInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Available is false when the backend can't run here — its program isn't
	// installed, or config disables it — and Reason says why.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// Disabled is true when the config turned the agent off (its table's
	// Disabled): the reviewer chose not to use it, so clients needn't keep
	// suggesting it.
	Disabled bool `json:"disabled,omitempty"`
	// Models are the models to offer, the backend's own default first (its ID
	// empty). DefaultModel is the ID of the one to pick when a chat names
	// none.
	Models       []Model `json:"models"`
	DefaultModel string  `json:"default_model"`
	// Builtin is true for the server's own agent (BuiltinBackend), the
	// preferred one, whose tools reach the server's plugins, AI features
	// and local comments. Every other agent is a fallback: one installed on
	// this machine, which the server runs as it is.
	Builtin bool `json:"builtin"`
}

// Model is one model a backend can run.
type Model struct {
	// ID is what the backend is asked for; empty leaves the choice to it.
	ID   string `json:"id"`
	Name string `json:"name"`
	// Provider is the LLM API the model is on ("Gemini", "OpenRouter"), for
	// the built-in agent, which can offer models of both; empty for an agent
	// that reaches its models itself.
	Provider string `json:"provider,omitempty"`
	// Unavailable says why the model can't run here (its provider's API key
	// isn't set, say); empty when it can, as far as the server knows.
	Unavailable string `json:"unavailable,omitempty"`
}

// ModelChecker is a Backend that can tell whether a model it doesn't list
// would run: one taken out of the config since a chat started with it, say.
type ModelChecker interface {
	// ModelProblem is why the model a chat names can't run, in the terms of
	// Model.Unavailable; empty when it can, as far as the server knows.
	ModelProblem(model string) string
}

// checkModel is an error when backend, which says info of itself, can't run
// model: it lists it as Unavailable or, for one it doesn't list, says so as a
// ModelChecker. An unlisted model of any other backend is the agent's to
// refuse.
func checkModel(backend Backend, info BackendInfo, model string) error {
	var problem string
	if i := slices.IndexFunc(info.Models, func(m Model) bool { return m.ID == model }); i >= 0 {
		problem = info.Models[i].Unavailable
	} else if c, ok := backend.(ModelChecker); ok {
		problem = c.ModelProblem(model)
	}
	if problem == "" {
		return nil
	}
	return fmt.Errorf("%s isn't available: %s", info.modelLabel(model), problem)
}

// modelLabel is what clients call model: its name in the backend's list, else
// the ID asked for.
func (info BackendInfo) modelLabel(model string) string {
	for _, m := range info.Models {
		if m.ID == model {
			return m.Name
		}
	}
	return cmp.Or(model, "Default")
}

// Turn is one turn of a conversation, as a Backend runs it.
type Turn struct {
	// WorkDir is the chat's working directory, which holds DescriptionFile
	// and DiffFile. The agent's sessions are tied to it, so it never changes
	// for a chat.
	WorkDir string
	// ReadDirs are further directories the agent may read: a checkout of the
	// repository.
	ReadDirs []string
	Model    string
	Prompt   string
	// Images are the images the reviewer attached to this message, in the
	// working directory; Prompt says where. A backend that can hand them to
	// the agent with the prompt does.
	Images []TurnImage
	// SystemPrompt is appended to the agent's own system prompt. An agent
	// that takes none is given it ahead of a new conversation's first prompt.
	SystemPrompt string
	// SessionID is the agent's handle on the conversation: the one to resume
	// when Resume is set, otherwise the one to give the new conversation (an
	// agent that names its own reports that one with EventSession).
	SessionID string
	Resume    bool
	// PR is the chat's PR as the server has it now — its current diff, its
	// checkout — for a backend whose own tools read it (BuiltinBackend); nil
	// when the server can't read PRs.
	PR *PRContext
}

// TurnImage is an image a turn's prompt attaches.
type TurnImage struct {
	// Path is the image's file, in the chat's working directory.
	Path     string
	MIMEType string
	// Name is what the reviewer called it; empty for one pasted.
	Name string
}

// EventKind says what a step of a turn was.
type EventKind string

const (
	// EventSession reports the agent's handle on the conversation, as soon as
	// the agent says it.
	EventSession EventKind = "session"
	// EventTextDelta is a piece of the reply being written.
	EventTextDelta EventKind = "text_delta"
	// EventText is a finished block of the reply.
	EventText EventKind = "text"
	// EventToolUse is the agent calling a tool. Another for a call still
	// running (its ToolUseID) updates it: the agent said more about it.
	EventToolUse EventKind = "tool_use"
	// EventToolResult is a tool call's outcome.
	EventToolResult EventKind = "tool_result"
)

// Event is one step of a turn.
type Event struct {
	Kind      EventKind
	Text      string
	SessionID string
	// ToolUseID pairs a tool call with its result; Tool and Detail describe
	// the call ("Read", "server/chat.go").
	ToolUseID string
	Tool      string
	Detail    string
	IsError   bool
}

// TurnResult is what a finished turn reports.
type TurnResult struct {
	// SessionID is the agent's handle on the conversation, to resume next
	// turn; empty when it never said.
	SessionID string
	CostUSD   float64
	// Answered is true once the agent produced any reply or tool call, so a
	// failure after it is not a failure to resume.
	Answered bool
	// Resumed is true when the backend knows it picked the conversation up
	// again, so a failure after that is not a failure to resume either; a
	// backend that can't tell leaves it false.
	Resumed bool
}

// Roles of a chat's messages.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
	RoleError     = "error"
	RoleNotice    = "notice"
)

// Statuses of a tool call.
const (
	ToolRunning = "running"
	ToolDone    = "done"
	ToolError   = "error"
)

// Statuses of a chat, as OnChange and clients see them.
const (
	StatusIdle    = "idle"
	StatusRunning = "running"
)

// DefaultTurnTimeout bounds one turn. An agent reading its way around a large
// change can take a while; the reviewer can stop it sooner.
const DefaultTurnTimeout = 20 * time.Minute

// notifyInterval is the most often a reply being written is announced.
const notifyInterval = 200 * time.Millisecond

// Store is where chats are kept; *database.DB is one.
type Store interface {
	CreateChatSession(s database.ChatSession) error
	GetChatSession(id string) (database.ChatSession, bool, error)
	ListChatSessions(owner, repo string, number int) ([]database.ChatSession, error)
	RecordChatTurn(id, backendSessionID string, costUSD float64) error
	RenameChatSession(id, title string) error
	SetChatHeadSHA(id, sha string) error
	ForkChatSession(fork database.ChatSession, roles []string) error
	DeleteChatSession(id string) error
	AddChatMessage(m database.ChatMessage) (int64, error)
	UpdateChatMessage(id int64, content, meta string) error
	GetChatMessages(sessionID string) ([]database.ChatMessage, error)
}

// Errors the Manager's methods return for a client to show.
var (
	ErrNotFound    = errors.New("there is no such chat")
	ErrBusy        = errors.New("the agent is still answering; wait for it, or stop it")
	ErrEmpty       = errors.New("the message is empty: write something, or attach an image")
	ErrEmptyTitle  = errors.New("the title is empty")
	ErrNoStore     = errors.New("chats need the server's database, which isn't open")
	ErrUnavailable = errors.New("no chat agent is configured")
)

// Manager holds the chats: it starts them, runs their turns, and tracks which
// are running.
type Manager struct {
	source Source

	// Store returns where chats are kept, nil when there is nowhere.
	Store func() Store
	// Dir returns the directory the chats' working directories go in.
	Dir func() (string, error)
	// LoadPR reads what a conversation attaches about a PR.
	LoadPR func(ctx context.Context, owner, repo string, number int) (PRContext, error)
	// OnChange, when set, is told each time what GetChat returns for a chat
	// changes: a message is added or updated, the reply being written grows,
	// a turn starts or ends. It is called on the turn's goroutine or the
	// caller's, and must not block.
	OnChange func(s database.ChatSession, status string)
	// TurnTimeout bounds each turn; zero means DefaultTurnTimeout.
	TurnTimeout time.Duration

	mu      sync.Mutex
	running map[string]*turnState
}

// turnState is a running turn, as GetChat reports it and StopChat ends it.
type turnState struct {
	cancel    context.CancelFunc
	startedAt time.Time
	draft     strings.Builder
	stopped   bool
}

// NewManager makes a manager for the agents source lists.
func NewManager(source Source) *Manager {
	return &Manager{source: source, running: map[string]*turnState{}}
}

func (m *Manager) backends() []Backend {
	if m.source == nil {
		return nil
	}
	return m.source.Backends()
}

// Backends describes every agent a chat may talk to, in order.
func (m *Manager) Backends() []BackendInfo {
	backends := m.backends()
	infos := make([]BackendInfo, 0, len(backends))
	for _, b := range backends {
		infos = append(infos, b.Info())
	}
	return infos
}

// Agent is the ID of the agent new chats talk to when they name none: the
// source's default, else the first available agent — in the order the source
// lists them, the built-in agent before the fallbacks — else the first; empty
// when there are none.
func (m *Manager) Agent() string {
	if m.source != nil {
		if id := m.source.Default(); id != "" {
			return id
		}
	}
	backends := m.backends()
	for _, b := range backends {
		if b.Info().Available {
			return b.ID()
		}
	}
	if len(backends) > 0 {
		return backends[0].ID()
	}
	return ""
}

// agentName is what clients call agent id: its name while it is listed,
// else its ID.
func (m *Manager) agentName(id string) string {
	if b, ok := m.backend(id); ok {
		if name := b.Info().Name; name != "" {
			return name
		}
	}
	return id
}

func (m *Manager) backend(id string) (Backend, bool) {
	for _, b := range m.backends() {
		if b.ID() == id {
			return b, true
		}
	}
	return nil, false
}

func (m *Manager) store() (Store, error) {
	if m.Store == nil {
		return nil, ErrNoStore
	}
	s := m.Store()
	if s == nil {
		return nil, ErrNoStore
	}
	return s, nil
}

// StartRequest asks for a new chat about a PR.
type StartRequest struct {
	Owner  string
	Repo   string
	Number int
	// Agent is the ID of the agent to talk to, one of Backends; empty takes
	// Agent's, the config's default.
	Agent string
	// Model is the model to run; empty takes the agent's default.
	Model   string
	Message string
	// Images are the images the message attaches; it may be images alone.
	Images []Image
}

// Start creates a chat, stores the reviewer's first message, and starts the
// agent on it in the background. The chat it returns is already running.
func (m *Manager) Start(ctx context.Context, req StartRequest) (database.ChatSession, error) {
	message := strings.TrimSpace(req.Message)
	if message == "" && len(req.Images) == 0 {
		return database.ChatSession{}, ErrEmpty
	}
	if err := checkImages(req.Images); err != nil {
		return database.ChatSession{}, err
	}
	store, err := m.store()
	if err != nil {
		return database.ChatSession{}, err
	}
	backend, info, err := m.agentBackend(req.Agent)
	if err != nil {
		return database.ChatSession{}, err
	}
	model := req.Model
	if model == "" {
		model = info.DefaultModel
	}
	if err := checkModel(backend, info, model); err != nil {
		return database.ChatSession{}, err
	}
	if m.LoadPR == nil {
		return database.ChatSession{}, fmt.Errorf("the server can't read PRs for chats")
	}
	pr, err := m.LoadPR(ctx, req.Owner, req.Repo, req.Number)
	if err != nil {
		return database.ChatSession{}, fmt.Errorf("reading the PR: %w", err)
	}

	session := database.ChatSession{
		ID:      newID(),
		Owner:   req.Owner,
		Repo:    req.Repo,
		Number:  req.Number,
		Backend: backend.ID(),
		Model:   model,
		HeadSHA: pr.HeadSHA,
		Title:   titleFor(message),
	}
	if session.Title == "" {
		session.Title = imagesTitle(req.Images)
	}
	if err := store.CreateChatSession(session); err != nil {
		return database.ChatSession{}, fmt.Errorf("storing the chat: %w", err)
	}
	if stored, ok, err := store.GetChatSession(session.ID); err == nil && ok {
		session = stored
	}
	if err := m.begin(store, session, backend, message, req.Images, &pr); err != nil {
		// Its first message never joined it (its images couldn't be stored,
		// say), so the chat goes too, rather than stay listed with nothing in it.
		m.discard(store, session.ID)
		return database.ChatSession{}, err
	}
	return session, nil
}

// discard removes a chat Start stored but couldn't begin, and anything it
// left in its working directory. Nothing announced it, so nothing announces
// that it's gone.
func (m *Manager) discard(store Store, id string) {
	if err := store.DeleteChatSession(id); err != nil {
		slog.Warn("Could not remove a chat that failed to start", "chat", id, "error", err)
	}
	if m.Dir == nil {
		return
	}
	if root, err := m.Dir(); err == nil {
		if err := os.RemoveAll(filepath.Join(root, id)); err != nil {
			slog.Warn("Could not remove the working directory of a chat that failed to start", "chat", id, "error", err)
		}
	}
}

// agentBackend is the agent called id, else (id empty) the one new chats
// talk to by default, when it can run.
func (m *Manager) agentBackend(id string) (Backend, BackendInfo, error) {
	if id == "" {
		id = m.Agent()
	}
	if id == "" {
		return nil, BackendInfo{}, ErrUnavailable
	}
	b, ok := m.backend(id)
	if !ok {
		return nil, BackendInfo{}, fmt.Errorf("there is no chat agent named %q", id)
	}
	info := b.Info()
	if !info.Available {
		return nil, BackendInfo{}, fmt.Errorf("%s isn't available: %s", info.Name, info.Reason)
	}
	return b, info, nil
}

// Send stores the reviewer's next message in a chat, with the images it
// attaches, and starts the agent on it in the background. A chat whose agent
// is still answering refuses it.
func (m *Manager) Send(ctx context.Context, id, message string, images ...Image) error {
	message = strings.TrimSpace(message)
	if message == "" && len(images) == 0 {
		return ErrEmpty
	}
	if err := checkImages(images); err != nil {
		return err
	}
	store, err := m.store()
	if err != nil {
		return err
	}
	session, ok, err := store.GetChatSession(id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	backend, ok := m.backend(session.Backend)
	if !ok {
		return fmt.Errorf("this chat's backend %q is no longer offered", session.Backend)
	}
	info := backend.Info()
	if !info.Available {
		return fmt.Errorf("%s isn't available: %s", info.Name, info.Reason)
	}
	if err := checkModel(backend, info, session.Model); err != nil {
		return fmt.Errorf("%w (fork the session to continue it with another model)", err)
	}
	// A conversation the agent never confirmed holding (its first turn failed
	// before it said) starts over, with the PR attached again.
	var pr *PRContext
	if session.BackendSessionID == "" {
		loaded, err := m.LoadPR(ctx, session.Owner, session.Repo, session.Number)
		if err != nil {
			return fmt.Errorf("reading the PR: %w", err)
		}
		pr = &loaded
	}
	return m.begin(store, session, backend, message, images, pr)
}

// forkedRoles are the messages a fork copies: the conversation and the tools
// the agent used along the way, not the errors and notices of the old turns.
var forkedRoles = []string{RoleUser, RoleAssistant, RoleTool}

// Fork starts a new chat that carries the messages of chat id: a fresh
// conversation with an agent that picks up where that one left off. Nothing
// runs yet. The reviewer's next message starts it, and the agent gets this
// chat's history with it, and the PR's description and diff as they are by
// then; so a fork is also how a chat follows a PR that has moved on, and how
// it moves to another agent or model. The new chat talks to agent, with model
// (empty: the agent's default). An empty agent keeps the old chat's, and with
// an empty model its model too, while they can run; an agent that can't gives
// way to the one new chats talk to by default, a model that can't to the
// agent's default. A chat whose agent is still answering can't be forked.
func (m *Manager) Fork(id, agent, model string) (database.ChatSession, error) {
	store, err := m.store()
	if err != nil {
		return database.ChatSession{}, err
	}
	from, ok, err := store.GetChatSession(id)
	if err != nil {
		return database.ChatSession{}, err
	}
	if !ok {
		return database.ChatSession{}, ErrNotFound
	}
	if m.Running(id) {
		return database.ChatSession{}, ErrBusy
	}
	keep := agent == ""
	if keep {
		if b, ok := m.backend(from.Backend); ok && b.Info().Available {
			agent = from.Backend
		}
	}
	backend, info, err := m.agentBackend(agent)
	if err != nil {
		return database.ChatSession{}, err
	}
	if model == "" {
		model = info.DefaultModel
		if keep && from.Backend == backend.ID() && checkModel(backend, info, from.Model) == nil {
			model = from.Model
		}
	}
	if err := checkModel(backend, info, model); err != nil {
		return database.ChatSession{}, err
	}
	fork := database.ChatSession{
		ID:         newID(),
		Owner:      from.Owner,
		Repo:       from.Repo,
		Number:     from.Number,
		Backend:    backend.ID(),
		Model:      model,
		Title:      forkTitle(from.Title),
		ForkedFrom: from.ID,
		// HeadSHA stays empty until the first turn attaches the PR.
	}
	if err := store.ForkChatSession(fork, forkedRoles); err != nil {
		return database.ChatSession{}, fmt.Errorf("storing the fork: %w", err)
	}
	// The messages it copied name their images, which it gets copies of.
	if m.Dir != nil {
		if root, err := m.Dir(); err == nil {
			if err := copyImages(filepath.Join(root, from.ID), filepath.Join(root, fork.ID)); err != nil {
				slog.Warn("Could not copy a chat's images into its fork", "chat", from.ID, "fork", fork.ID, "error", err)
			}
		}
	}
	origin, with := fmt.Sprintf("“%s”", from.Title), info.Name
	if from.Backend != backend.ID() {
		origin += ", a conversation with " + m.agentName(from.Backend)
	} else if from.Model != model {
		origin += ", a conversation with " + info.modelLabel(from.Model)
		with += " on " + info.modelLabel(model)
	}
	notice := fmt.Sprintf("Forked from %s. Your next message starts a new conversation with %s, "+
		"which gets the messages above and the PR's description and diff as they are then.", origin, with)
	if _, err := store.AddChatMessage(database.ChatMessage{SessionID: fork.ID, Role: RoleNotice, Content: notice}); err != nil {
		slog.Warn("Could not note a chat's fork", "chat", fork.ID, "error", err)
	}
	if stored, ok, err := store.GetChatSession(fork.ID); err == nil && ok {
		fork = stored
	}
	m.changed(fork, StatusIdle)
	return fork, nil
}

// Rename sets chat id's title, on one line and cut as a first message's is.
func (m *Manager) Rename(id, title string) (database.ChatSession, error) {
	title = titleFor(title)
	if title == "" {
		return database.ChatSession{}, ErrEmptyTitle
	}
	store, err := m.store()
	if err != nil {
		return database.ChatSession{}, err
	}
	session, ok, err := store.GetChatSession(id)
	if err != nil {
		return database.ChatSession{}, err
	}
	if !ok {
		return database.ChatSession{}, ErrNotFound
	}
	if err := store.RenameChatSession(id, title); err != nil {
		return database.ChatSession{}, err
	}
	session.Title = title
	status := StatusIdle
	if m.Running(id) {
		status = StatusRunning
	}
	m.changed(session, status)
	return session, nil
}

// begin claims the chat, stores the reviewer's message and its images, and
// runs the turn on a goroutine of its own. pr is set when the turn opens a new
// conversation with the agent, which attaches the PR.
func (m *Manager) begin(store Store, session database.ChatSession, backend Backend, message string, images []Image, pr *PRContext) error {
	timeout := m.TurnTimeout
	if timeout <= 0 {
		timeout = DefaultTurnTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	ts := &turnState{cancel: cancel, startedAt: time.Now()}

	m.mu.Lock()
	if _, busy := m.running[session.ID]; busy {
		m.mu.Unlock()
		cancel()
		return ErrBusy
	}
	m.running[session.ID] = ts
	m.mu.Unlock()

	var stored []StoredImage
	if len(images) > 0 {
		dir, err := m.workDir(session.ID)
		if err == nil {
			stored, err = saveImages(dir, images)
		}
		if err != nil {
			m.finish(session.ID)
			cancel()
			return fmt.Errorf("storing the images: %w", err)
		}
	}

	// The history a new conversation is given is read before the message
	// joins it.
	var history []historyEntry
	if pr != nil {
		history = m.history(store, session.ID)
	}
	if _, err := store.AddChatMessage(database.ChatMessage{
		SessionID: session.ID, Role: RoleUser, Content: message, Meta: userMeta(pr, stored),
	}); err != nil {
		m.finish(session.ID)
		cancel()
		return fmt.Errorf("storing the message: %w", err)
	}
	m.changed(session, StatusRunning)

	go func() {
		defer cancel()
		m.run(ctx, store, session, backend, ts, message, stored, pr, history)
	}()
	return nil
}

// userMeta is the meta of the reviewer's message: what it attached, the PR
// for a message that opens a conversation, and its images.
func userMeta(pr *PRContext, images []StoredImage) string {
	meta := map[string]any{}
	if pr != nil {
		meta["attached"] = []string{AttachedDescription, AttachedDiff}
		meta["head_sha"] = pr.HeadSHA
		if len(pr.Diff) > maxPromptDiffBytes {
			meta["diff_truncated"] = true
		}
	}
	if len(images) > 0 {
		meta["images"] = images
	}
	if len(meta) == 0 {
		return ""
	}
	data, _ := json.Marshal(meta)
	return string(data)
}

// history is what was said in a chat so far, for a conversation that has to
// start over: the reviewer's messages and the agent's replies.
func (m *Manager) history(store Store, id string) []historyEntry {
	messages, err := store.GetChatMessages(id)
	if err != nil {
		slog.Warn("Could not read a chat's history", "chat", id, "error", err)
		return nil
	}
	var history []historyEntry
	for _, msg := range messages {
		switch msg.Role {
		case RoleUser:
			history = append(history, historyEntry{reviewer: true, text: msg.Content, images: MessageImages(msg.Meta)})
		case RoleAssistant:
			history = append(history, historyEntry{text: msg.Content})
		}
	}
	return history
}

// run is one turn, from the agent's start to the chat going idle again.
func (m *Manager) run(ctx context.Context, store Store, session database.ChatSession, backend Backend,
	ts *turnState, message string, images []StoredImage, pr *PRContext, history []historyEntry) {
	defer func() {
		m.finish(session.ID)
		m.changed(session, StatusIdle)
	}()

	workDir, err := m.workDir(session.ID)
	if err != nil {
		m.addMessage(store, session, RoleError, "Could not set up the chat's working directory: "+err.Error(), "")
		return
	}

	// The PR context this turn's system prompt describes: what pr carries
	// when the turn opens a conversation, else read again (cheaply, from the
	// caches) for its checkout. A failure there only loses the checkout.
	promptPR := pr
	if promptPR == nil && m.LoadPR != nil {
		if loaded, err := m.LoadPR(ctx, session.Owner, session.Repo, session.Number); err == nil {
			promptPR = &loaded
		} else {
			promptPR = &PRContext{Owner: session.Owner, Repo: session.Repo, Number: session.Number}
		}
	}

	result, err := m.turn(ctx, store, session, backend, ts, workDir, message, images, pr, promptPR, history)
	// The agent no longer has the conversation (its transcript went, or it
	// never got going): start a new one that carries what was said.
	if err != nil && pr == nil && !result.Answered && !result.Resumed && ctx.Err() == nil && m.LoadPR != nil {
		slog.Info("Could not resume a chat's conversation; starting a new one", "chat", session.ID, "error", err)
		if loaded, loadErr := m.LoadPR(ctx, session.Owner, session.Repo, session.Number); loadErr == nil {
			history := m.history(store, session.ID)
			if n := len(history); n > 0 && history[n-1].reviewer {
				history = history[:n-1] // the message being answered
			}
			result, err = m.turn(ctx, store, session, backend, ts, workDir, message, images, &loaded, &loaded, history)
		}
	}

	m.mu.Lock()
	stopped := ts.stopped
	m.mu.Unlock()
	switch {
	case stopped:
		m.addMessage(store, session, RoleNotice, "Stopped.", "")
	case err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		m.addMessage(store, session, RoleError, fmt.Sprintf("The agent took longer than %s and was stopped.", m.timeout()), "")
	case err != nil:
		m.addMessage(store, session, RoleError, err.Error(), "")
	}
	if err := store.RecordChatTurn(session.ID, result.SessionID, result.CostUSD); err != nil {
		slog.Warn("Could not record a chat turn", "chat", session.ID, "error", err)
	}
}

func (m *Manager) timeout() time.Duration {
	if m.TurnTimeout > 0 {
		return m.TurnTimeout
	}
	return DefaultTurnTimeout
}

// turn runs the backend once. pr is set when the turn opens a new
// conversation; promptPR is what its system prompt describes.
func (m *Manager) turn(ctx context.Context, store Store, session database.ChatSession, backend Backend,
	ts *turnState, workDir, message string, images []StoredImage, pr, promptPR *PRContext, history []historyEntry) (TurnResult, error) {
	message = withImageNote(message, images)
	t := Turn{
		WorkDir:   workDir,
		Model:     session.Model,
		Prompt:    message,
		Images:    turnImages(workDir, images),
		SessionID: session.BackendSessionID,
		Resume:    true,
	}
	if promptPR != nil {
		t.PR = promptPR
		t.SystemPrompt = systemPrompt(*promptPR)
		if promptPR.Checkout != "" {
			t.ReadDirs = []string{promptPR.Checkout}
		}
	}
	if pr != nil {
		if err := writeContextFiles(workDir, *pr); err != nil {
			return TurnResult{}, fmt.Errorf("writing the PR into the chat's working directory: %w", err)
		}
		// The head this conversation attaches, which a fork's first turn or
		// one starting over may take further than the chat's first did.
		if pr.HeadSHA != "" && pr.HeadSHA != session.HeadSHA {
			if err := store.SetChatHeadSHA(session.ID, pr.HeadSHA); err != nil {
				slog.Warn("Could not record the head a chat attached", "chat", session.ID, "error", err)
			}
		}
		t.Prompt, _ = openingPrompt(*pr, history, message)
		t.SessionID = newID()
		t.Resume = false
	}

	// Tool calls in flight, by the ID that pairs each with its result.
	tools := map[string]*toolCall{}
	var lastNotify time.Time
	emit := func(e Event) {
		switch e.Kind {
		case EventSession:
			if e.SessionID != "" {
				// Kept at once, so a turn that dies later can still be resumed.
				if err := store.RecordChatTurn(session.ID, e.SessionID, 0); err != nil {
					slog.Warn("Could not record a chat's agent session", "chat", session.ID, "error", err)
				}
			}
			return
		case EventTextDelta:
			m.mu.Lock()
			ts.draft.WriteString(e.Text)
			m.mu.Unlock()
			if time.Since(lastNotify) < notifyInterval {
				return
			}
		case EventText:
			m.mu.Lock()
			ts.draft.Reset()
			m.mu.Unlock()
			if strings.TrimSpace(e.Text) == "" {
				return
			}
			m.addMessage(store, session, RoleAssistant, e.Text, "")
		case EventToolUse:
			if call, ok := tools[e.ToolUseID]; ok {
				if e.Tool != "" {
					call.tool = e.Tool
				}
				call.detail = e.Detail
				call.save(store, session.ID, ToolRunning)
				break
			}
			call := &toolCall{tool: e.Tool, useID: e.ToolUseID, detail: e.Detail}
			id, err := store.AddChatMessage(database.ChatMessage{
				SessionID: session.ID, Role: RoleTool, Content: call.detail, Meta: call.meta(ToolRunning),
			})
			if err != nil {
				slog.Warn("Could not store a chat's tool call", "chat", session.ID, "error", err)
				return
			}
			call.id = id
			tools[e.ToolUseID] = call
		case EventToolResult:
			call, ok := tools[e.ToolUseID]
			if !ok {
				return
			}
			status := ToolDone
			if e.IsError {
				status = ToolError
			}
			call.save(store, session.ID, status)
			delete(tools, e.ToolUseID)
		}
		lastNotify = time.Now()
		m.changed(session, StatusRunning)
	}

	result, err := backend.Turn(ctx, t, emit)
	m.mu.Lock()
	ts.draft.Reset()
	m.mu.Unlock()
	// A call the agent never saw the end of was cut off with the turn.
	for _, call := range tools {
		call.save(store, session.ID, ToolError)
	}
	if result.SessionID == "" && result.Answered {
		result.SessionID = t.SessionID
	}
	return result, err
}

// toolCall is a tool call stored as a chat message, until its result is in.
type toolCall struct {
	id     int64
	tool   string
	useID  string
	detail string
}

func (c *toolCall) meta(status string) string {
	data, _ := json.Marshal(map[string]string{"tool": c.tool, "tool_use_id": c.useID, "status": status})
	return string(data)
}

// save stores the call as it now stands: how it ended, or what it is on.
func (c *toolCall) save(store Store, chatID, status string) {
	if err := store.UpdateChatMessage(c.id, c.detail, c.meta(status)); err != nil {
		slog.Warn("Could not update a chat's tool call", "chat", chatID, "error", err)
	}
}

func (m *Manager) addMessage(store Store, session database.ChatSession, role, content, meta string) {
	if _, err := store.AddChatMessage(database.ChatMessage{
		SessionID: session.ID, Role: role, Content: content, Meta: meta,
	}); err != nil {
		slog.Warn("Could not store a chat message", "chat", session.ID, "role", role, "error", err)
		return
	}
	m.changed(session, StatusRunning)
}

// finish releases the chat's claim on a running turn.
func (m *Manager) finish(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.running, id)
}

func (m *Manager) changed(session database.ChatSession, status string) {
	if m.OnChange != nil {
		m.OnChange(session, status)
	}
}

// workDir is the chat's working directory, made when missing.
func (m *Manager) workDir(id string) (string, error) {
	if m.Dir == nil {
		return "", fmt.Errorf("no directory is configured for chats")
	}
	root, err := m.Dir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// writeContextFiles writes the PR into a chat's working directory.
func writeContextFiles(dir string, pr PRContext) error {
	if err := os.WriteFile(filepath.Join(dir, DescriptionFile), []byte(descriptionFile(pr)), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, DiffFile), []byte(pr.Diff), 0o644)
}

// View is a chat as a client reads it.
type View struct {
	Session  database.ChatSession
	Messages []database.ChatMessage
	Running  bool
	// Draft is the part of the reply the agent is writing right now, not yet
	// stored; empty between replies.
	Draft string
	// StartedAt is when the running turn started; zero when none is.
	StartedAt time.Time
}

// Get reads a chat: its messages, and what its running turn has written so
// far.
func (m *Manager) Get(id string) (View, error) {
	store, err := m.store()
	if err != nil {
		return View{}, err
	}
	session, ok, err := store.GetChatSession(id)
	if err != nil {
		return View{}, err
	}
	if !ok {
		return View{}, ErrNotFound
	}
	messages, err := store.GetChatMessages(id)
	if err != nil {
		return View{}, err
	}
	view := View{Session: session, Messages: messages}
	m.mu.Lock()
	if ts, ok := m.running[id]; ok {
		view.Running = true
		view.Draft = ts.draft.String()
		view.StartedAt = ts.startedAt
	}
	m.mu.Unlock()
	return view, nil
}

// List returns a PR's chats, the most recently active first.
func (m *Manager) List(owner, repo string, number int) ([]database.ChatSession, error) {
	store, err := m.store()
	if err != nil {
		return nil, err
	}
	return store.ListChatSessions(owner, repo, number)
}

// Stop ends the chat's running turn, if it has one, and reports whether it
// did. The turn notes that it was stopped once the agent has exited.
func (m *Manager) Stop(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	ts, ok := m.running[id]
	if !ok {
		return false
	}
	ts.stopped = true
	ts.cancel()
	return true
}

// Running reports whether a turn is running for the chat.
func (m *Manager) Running(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.running[id]
	return ok
}

// Delete removes a chat and its messages, and its working directory. A
// running chat is stopped first.
func (m *Manager) Delete(id string) error {
	store, err := m.store()
	if err != nil {
		return err
	}
	session, ok, err := store.GetChatSession(id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	m.Stop(id)
	if err := store.DeleteChatSession(id); err != nil {
		return err
	}
	if m.Dir != nil {
		if root, err := m.Dir(); err == nil {
			if b, ok := m.backend(session.Backend); ok {
				if r, ok := b.(Releaser); ok {
					r.Release(filepath.Join(root, id))
				}
			}
			if err := os.RemoveAll(filepath.Join(root, id)); err != nil {
				slog.Warn("Could not remove a chat's working directory", "chat", id, "error", err)
			}
		}
	}
	m.changed(session, StatusIdle)
	return nil
}

// newID is a random UUID (version 4), the form Claude Code takes for a
// session ID and a fine one for a chat's.
func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand doesn't fail on the platforms the server runs on
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
