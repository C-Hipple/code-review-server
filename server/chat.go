package server

import (
	"context"
	"crs/chat"
	"crs/config"
	"crs/database"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// --- Review chat ---
//
// A reviewer can chat with a local agent about the PR they're reviewing; the
// chat package runs it. The agents are the config's: Claude Code,
// Antigravity, or any agent that speaks ACP ([Chat.Agents.<id>]). A new chat
// talks to the one its client names, else to the config's default ([Chat]
// Agent), and a fork can carry a conversation to another. The server
// holds the conversations: StartChat opens one and SendChatMessage continues
// it, each returning as soon as the reviewer's message is stored while the
// agent answers in the background, and GetChat reads a chat back. A
// subscribed client hears Server.ChatChanged as each step lands and reads
// GetChat again, as it does for plugin and AI output.
//
// A PR holds any number of chats — sessions, to the clients — each a context
// of its own: ListChats lists them for a client to switch between, a new
// StartChat clears the context, ForkChat carries one into a new context (and
// the PR's latest diff), and RenameChat titles one.
//
// A message can attach images (a screenshot pasted into the chat): StartChat
// and SendChatMessage take their bytes, the chat keeps them in its working
// directory, each message lists its own, and GetChatImage says where one is
// for a client to show it.

// chatManager runs the chats for the RPCs, with the agents the config
// defines. Tests swap it.
var chatManager = newChatManager(chat.NewConfigSource())

// stopChatAgentsOnSignal stops the review chats' agents when the server is
// told to stop (Ctrl-C in its terminal, a SIGTERM), then exits as the signal
// would have had it: each agent runs in a process group of its own, which
// neither the signal nor the server's exit reaches. A second signal while the
// agents stop ends the server at once.
func stopChatAgentsOnSignal() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		sig := <-signals
		signal.Reset(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		slog.Info("Stopping the review chats' agents", "signal", sig.String())
		chat.StopAgents()
		code := 1
		if s, ok := sig.(syscall.Signal); ok {
			code = 128 + int(s)
		}
		os.Exit(code)
	}()
}

// newChatManager is the chat manager for the agents source lists, keeping
// chats in the server's database and reading PRs from its caches.
func newChatManager(source chat.Source) *chat.Manager {
	m := chat.NewManager(source)
	m.Store = func() chat.Store {
		if db := config.C().DB; db != nil {
			return db
		}
		return nil
	}
	m.Dir = chatsDir
	m.LoadPR = loadChatPR
	return m
}

// chatsDir is where the chats' working directories go: $CRS_HOME/chats.
func chatsDir() (string, error) {
	home, err := config.GetCRSHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "chats"), nil
}

// loadChatPR reads what a chat attaches about its PR from the same caches
// GetPR serves (reaching GitHub only on a miss), and the checkout the agent may read: the PR's worktree when
// there is one, else the local clone.
func loadChatPR(_ context.Context, owner, repo string, number int) (chat.PRContext, error) {
	details, err := GetPRDetails(owner, repo, number, false)
	if err != nil {
		return chat.PRContext{}, err
	}
	md := details.Metadata
	pr := chat.PRContext{
		Owner:   owner,
		Repo:    repo,
		Number:  number,
		Title:   md.Title,
		Author:  md.Author,
		URL:     md.URL,
		BaseRef: md.BaseRef,
		HeadRef: md.HeadRef,
		State:   md.State,
		Body:    md.Body,
		Diff:    details.Diff,
	}
	// The diff as GitHub sent it, which GetPRDetails has just made sure is
	// cached: an agent reads a plain unified diff best, and pr.diff should
	// be one. The rendered one stands in when there is none.
	if db := config.C().DB; db != nil {
		raw, sha, err := db.GetPullRequest(number, repo)
		if err == nil {
			pr.HeadSHA = sha
			if strings.TrimSpace(raw) != "" {
				pr.Diff = raw
			}
		}
	}
	switch {
	case md.WorktreePath != "":
		pr.Checkout, pr.AtHead = md.WorktreePath, true
	case md.RepoPath != "":
		pr.Checkout = md.RepoPath
	}
	return pr, nil
}

// ChatChangedMethod is the method a notification names when what GetChat
// returns for a chat changes: a message lands, the reply being written grows,
// a turn starts or ends, the chat is deleted.
const ChatChangedMethod = "Server.ChatChanged"

// ChatChanged is a Server.ChatChanged notification's params. Like the other
// change notifications it names what changed, not the messages: a client
// showing the chat reads GetChat again.
type ChatChanged struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	ChatID string `json:"chat_id"`
	// Status is "running" while the agent is answering and "idle" once it is
	// done (or stopped, or the chat deleted).
	Status string `json:"status"`
}

// notifyChatChanged tells a subscribed client that a chat changed. It is the
// chat manager's OnChange in server mode.
func notifyChatChanged(s database.ChatSession, status string) {
	n := notifier
	if n == nil {
		return
	}
	n.Notify(ChatChangedMethod, ChatChanged{Owner: s.Owner, Repo: s.Repo, Number: s.Number, ChatID: s.ID, Status: status})
}

// ChatSummary is a chat as a list shows it.
type ChatSummary struct {
	ID      string `json:"id"`
	Owner   string `json:"owner"`
	Repo    string `json:"repo"`
	Number  int    `json:"number"`
	Backend string `json:"backend"`
	// Model is the model asked for; empty means the backend's default.
	Model string `json:"model"`
	Title string `json:"title"`
	// HeadSHA is the PR head whose description and diff the chat attached;
	// empty for a fork whose first turn hasn't yet.
	HeadSHA string  `json:"head_sha"`
	CostUSD float64 `json:"cost_usd"`
	// Status is "running" while the agent is answering, else "idle".
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	// ForkedFrom is the chat this one was forked from; empty for one started
	// afresh (or whose original is gone, when it names nothing ListChats has).
	ForkedFrom string `json:"forked_from,omitempty"`
	// Turns counts the reviewer's messages.
	Turns int `json:"turns"`
	// Preview is the start of the agent's last reply (else of the reviewer's
	// last message) on one line, for a list of chats.
	Preview string `json:"preview"`
}

// ChatMessageJSON is one message of a chat.
type ChatMessageJSON struct {
	ID int64 `json:"id"`
	// Role is "user" (the reviewer), "assistant" (the agent's reply, in
	// Markdown), "tool" (a tool the agent used; Content says on what),
	// "error" or "notice".
	Role      string `json:"role"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
	// Tool and ToolStatus describe a tool message: the tool's name, and
	// "running", "done" or "error".
	Tool       string `json:"tool,omitempty"`
	ToolStatus string `json:"tool_status,omitempty"`
	// Attached lists what a reviewer's message carried to the agent beside
	// their words ("description", "diff"), as the first message of a
	// conversation does; DiffTruncated says the diff was cut to fit, and
	// HeadSHA is the head they came from.
	Attached      []string `json:"attached,omitempty"`
	DiffTruncated bool     `json:"diff_truncated,omitempty"`
	HeadSHA       string   `json:"head_sha,omitempty"`
	// Images are the images a reviewer's message attached, in order.
	Images []ChatImageJSON `json:"images,omitempty"`
}

// ChatImageJSON is an image a reviewer's message attached.
type ChatImageJSON struct {
	// File names it in the chat, for GetChatImage: "images/<hash>.png".
	File string `json:"file"`
	// Name is what the reviewer called it, the file's name; empty for an
	// image pasted from the clipboard.
	Name     string `json:"name,omitempty"`
	MIMEType string `json:"mime_type"`
	Size     int64  `json:"size"`
	// Path is the image's file on the server's machine, for a client there
	// to show it from; empty when the server has nowhere for chats.
	Path string `json:"path,omitempty"`
}

// ChatImageArg is an image a reviewer attaches to a message.
type ChatImageArg struct {
	// Name is the image's file name, when it has one; empty for one pasted
	// from the clipboard.
	Name string `json:"Name"`
	// Data is the image itself, base64 (standard, padded): a PNG, JPEG, GIF
	// or WebP, which the server tells by its bytes. At most 20 MB each, ten
	// to a message, and 40 MB together.
	Data []byte `json:"Data"`
}

func chatImages(args []ChatImageArg) []chat.Image {
	if len(args) == 0 {
		return nil
	}
	images := make([]chat.Image, len(args))
	for i, a := range args {
		images[i] = chat.Image{Name: a.Name, Data: a.Data}
	}
	return images
}

// ChatJSON is a chat with its messages.
type ChatJSON struct {
	ChatSummary
	Messages []ChatMessageJSON `json:"messages"`
	// Draft is the reply the agent is writing right now, not yet a message;
	// empty between replies.
	Draft string `json:"draft"`
	// StartedAt is when the running turn started (RFC 3339); empty when idle.
	StartedAt string `json:"started_at,omitempty"`
	// CurrentSHA is the PR's head now, as the caches have it; a HeadSHA that
	// differs means the PR has moved on since the chat attached it.
	CurrentSHA string `json:"current_sha"`
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func chatSummary(s database.ChatSession) ChatSummary {
	status := chat.StatusIdle
	if chatManager.Running(s.ID) {
		status = chat.StatusRunning
	}
	return ChatSummary{
		ID:         s.ID,
		Owner:      s.Owner,
		Repo:       s.Repo,
		Number:     s.Number,
		Backend:    s.Backend,
		Model:      s.Model,
		Title:      s.Title,
		HeadSHA:    s.HeadSHA,
		CostUSD:    s.CostUSD,
		Status:     status,
		CreatedAt:  formatTime(s.CreatedAt),
		UpdatedAt:  formatTime(s.UpdatedAt),
		ForkedFrom: s.ForkedFrom,
		Turns:      s.Turns,
		Preview:    chatPreview(s.Preview),
	}
}

// maxChatPreview is how many characters of a message a chat's preview keeps.
const maxChatPreview = 140

// previewMarkup is the Markdown a preview leaves out: emphasis and code spans.
var previewMarkup = strings.NewReplacer("**", "", "__", "", "`", "")

// chatPreview is a message as plain text on one line, cut to maxChatPreview
// characters: code fences, headings', quotes' and list items' markers, and
// emphasis left out.
func chatPreview(text string) string {
	var words []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			continue
		}
		line = strings.TrimLeft(line, "> ")
		if hashes := strings.TrimLeft(line, "#"); hashes != line && strings.HasPrefix(hashes, " ") {
			line = hashes // a heading
		}
		for _, marker := range []string{"- ", "* ", "+ "} {
			if rest, ok := strings.CutPrefix(line, marker); ok {
				line = rest
				break
			}
		}
		words = append(words, strings.Fields(previewMarkup.Replace(line))...)
	}
	line := []rune(strings.Join(words, " "))
	if len(line) <= maxChatPreview {
		return string(line)
	}
	return strings.TrimSpace(string(line[:maxChatPreview-1])) + "…"
}

// chatMessageJSON reads a stored message's meta into its fields.
func chatMessageJSON(m database.ChatMessage) ChatMessageJSON {
	out := ChatMessageJSON{ID: m.ID, Role: m.Role, Content: m.Content, CreatedAt: formatTime(m.CreatedAt)}
	if m.Meta == "" {
		return out
	}
	var meta struct {
		Tool          string   `json:"tool"`
		Status        string   `json:"status"`
		Attached      []string `json:"attached"`
		DiffTruncated bool     `json:"diff_truncated"`
		HeadSHA       string   `json:"head_sha"`
	}
	if err := json.Unmarshal([]byte(m.Meta), &meta); err != nil {
		return out
	}
	out.Tool, out.ToolStatus = meta.Tool, meta.Status
	out.Attached, out.DiffTruncated, out.HeadSHA = meta.Attached, meta.DiffTruncated, meta.HeadSHA
	for _, img := range chat.MessageImages(m.Meta) {
		image := ChatImageJSON{File: img.File, Name: img.Name, MIMEType: img.MIMEType, Size: img.Size}
		// Where the manager keeps it, which is where GetChatImage reads it.
		if path, err := chatManager.ImageFile(m.SessionID, img.File); err == nil {
			image.Path = path
		}
		out.Images = append(out.Images, image)
	}
	return out
}

func chatJSON(v chat.View) ChatJSON {
	out := ChatJSON{
		ChatSummary: chatSummary(v.Session),
		Messages:    make([]ChatMessageJSON, 0, len(v.Messages)),
		Draft:       v.Draft,
		StartedAt:   formatTime(v.StartedAt),
	}
	if v.Running {
		out.Status = chat.StatusRunning
	}
	out.CurrentSHA, _ = currentAIInputs(v.Session.Repo, v.Session.Number)
	for _, m := range v.Messages {
		out.Messages = append(out.Messages, chatMessageJSON(m))
	}
	return out
}

type ListChatBackendsArgs struct{}

type ListChatBackendsReply struct {
	// Backends lists every chat agent the config defines, available or not,
	// for a client to offer the ones that are.
	Backends []chat.BackendInfo `json:"backends"`
	// Agent is the ID of the default agent ([Chat] Agent): the one a new chat
	// talks to when its client names none, and the one to preselect.
	Agent string `json:"agent"`
}

// ListChatBackends lists the chat agents and the models each offers, and says
// which one is the default.
func (h *RPCHandler) ListChatBackends(args *ListChatBackendsArgs, reply *ListChatBackendsReply) error {
	reply.Backends = chatManager.Backends()
	reply.Agent = chatManager.Agent()
	return nil
}

type ListChatsArgs struct {
	Owner  string `json:"Owner"`
	Repo   string `json:"Repo"`
	Number int    `json:"Number"`
}

type ListChatsReply struct {
	// Chats are the PR's chats, the most recently active first.
	Chats []ChatSummary `json:"chats"`
}

// ListChats lists a PR's chats, without their messages.
func (h *RPCHandler) ListChats(args *ListChatsArgs, reply *ListChatsReply) error {
	sessions, err := chatManager.List(args.Owner, args.Repo, args.Number)
	if err != nil {
		return err
	}
	reply.Chats = make([]ChatSummary, 0, len(sessions))
	for _, s := range sessions {
		reply.Chats = append(reply.Chats, chatSummary(s))
	}
	return nil
}

type StartChatArgs struct {
	Owner  string `json:"Owner"`
	Repo   string `json:"Repo"`
	Number int    `json:"Number"`
	// Agent is the ID of the agent to talk to, one of ListChatBackends'
	// backends; empty takes the default ([Chat] Agent).
	Agent string `json:"Agent"`
	// Model is one of the agent's models; empty takes its default.
	Model   string `json:"Model"`
	Message string `json:"Message"`
	// Images are images the message attaches; with them the message may be
	// empty.
	Images []ChatImageArg `json:"Images"`
}

// ChatReply answers StartChat and SendChatMessage.
type ChatReply struct {
	// Okay is false when the message was refused (empty, the agent still
	// answering or unavailable); Message says why.
	Okay    bool   `json:"okay"`
	Message string `json:"message"`
	// Chat is the chat right after the message was stored, already running;
	// null when the message was refused before a chat existed.
	Chat *ChatJSON `json:"chat"`
}

// StartChat opens a chat about a PR with the reviewer's first message. The
// agent is told we're reviewing the PR and given the message, then the PR's
// description and diff; it answers in the background.
func (h *RPCHandler) StartChat(args *StartChatArgs, reply *ChatReply) error {
	session, err := chatManager.Start(context.Background(), chat.StartRequest{
		Owner: args.Owner, Repo: args.Repo, Number: args.Number,
		Agent: args.Agent, Model: args.Model, Message: args.Message, Images: chatImages(args.Images),
	})
	if err != nil {
		reply.Message = err.Error()
		slog.Warn("Could not start a chat", "repo", args.Repo, "pr", args.Number, "error", err)
		return nil
	}
	reply.Okay = true
	return fillChatReply(session.ID, reply)
}

type SendChatMessageArgs struct {
	ChatID  string `json:"ChatID"`
	Message string `json:"Message"`
	// Images are images the message attaches, as StartChat's.
	Images []ChatImageArg `json:"Images"`
}

// SendChatMessage continues a chat with the reviewer's next message, which
// the agent answers in the background. A chat whose agent is still answering
// refuses it.
func (h *RPCHandler) SendChatMessage(args *SendChatMessageArgs, reply *ChatReply) error {
	err := chatManager.Send(context.Background(), args.ChatID, args.Message, chatImages(args.Images)...)
	if errors.Is(err, chat.ErrNotFound) {
		return fmt.Errorf("there is no chat %q", args.ChatID)
	}
	if err != nil {
		reply.Message = err.Error()
	} else {
		reply.Okay = true
	}
	return fillChatReply(args.ChatID, reply)
}

func fillChatReply(id string, reply *ChatReply) error {
	v, err := chatManager.Get(id)
	if err != nil {
		return err
	}
	c := chatJSON(v)
	reply.Chat = &c
	return nil
}

type ForkChatArgs struct {
	ChatID string `json:"ChatID"`
	// Agent is the ID of the agent the fork talks to; empty takes the forked
	// chat's while it can run, else the default ([Chat] Agent). Naming
	// another is how a conversation moves to another agent.
	Agent string `json:"Agent"`
	// Model is one of that agent's models, how a conversation moves to
	// another model. Empty with an Agent takes that agent's default; with
	// neither, the fork keeps the forked chat's model while it can run.
	Model string `json:"Model"`
}

// ForkChat starts a new chat (a session) carrying a chat's messages, for the
// reviewer to continue with a fresh context, with the same agent or another:
// their next message starts a new conversation with it, which gets those
// messages and the PR's description and diff as they are then. Nothing runs
// until it. Refused (okay false) while the forked chat's agent is still
// answering, or when the agent asked for can't run.
func (h *RPCHandler) ForkChat(args *ForkChatArgs, reply *ChatReply) error {
	fork, err := chatManager.Fork(args.ChatID, args.Agent, args.Model)
	if errors.Is(err, chat.ErrNotFound) {
		return fmt.Errorf("there is no chat %q", args.ChatID)
	}
	if err != nil {
		reply.Message = err.Error()
		slog.Warn("Could not fork a chat", "chat", args.ChatID, "error", err)
		return nil
	}
	reply.Okay = true
	return fillChatReply(fork.ID, reply)
}

type RenameChatArgs struct {
	ChatID string `json:"ChatID"`
	Title  string `json:"Title"`
}

// RenameChat sets a chat's title (on one line, at most 80 characters). An
// empty title is refused (okay false).
func (h *RPCHandler) RenameChat(args *RenameChatArgs, reply *ChatReply) error {
	_, err := chatManager.Rename(args.ChatID, args.Title)
	if errors.Is(err, chat.ErrNotFound) {
		return fmt.Errorf("there is no chat %q", args.ChatID)
	}
	if err != nil {
		reply.Message = err.Error()
		return fillChatReply(args.ChatID, reply)
	}
	reply.Okay = true
	return fillChatReply(args.ChatID, reply)
}

type GetChatArgs struct {
	ChatID string `json:"ChatID"`
}

type GetChatReply struct {
	Chat ChatJSON `json:"chat"`
}

// GetChat reads a chat: its messages, and the reply being written while the
// agent is answering. It is a pure read.
func (h *RPCHandler) GetChat(args *GetChatArgs, reply *GetChatReply) error {
	v, err := chatManager.Get(args.ChatID)
	if errors.Is(err, chat.ErrNotFound) {
		return fmt.Errorf("there is no chat %q", args.ChatID)
	}
	if err != nil {
		return err
	}
	reply.Chat = chatJSON(v)
	return nil
}

type GetChatImageArgs struct {
	ChatID string `json:"ChatID"`
	// File is the image's file, as a message's images name it.
	File string `json:"File"`
}

type GetChatImageReply struct {
	// Okay is false when the chat has no such image; Error says why.
	Okay        bool   `json:"okay"`
	Path        string `json:"path"`
	ContentType string `json:"content_type"`
	Error       string `json:"error,omitempty"`
}

// GetChatImage says where one of the images a chat's messages attached is on
// the server's machine, and what kind it is, for a client to show it (the web
// client's bridge serves the file).
func (h *RPCHandler) GetChatImage(args *GetChatImageArgs, reply *GetChatImageReply) error {
	path, mime, err := chatManager.ImagePath(args.ChatID, args.File)
	if err != nil {
		reply.Error = err.Error()
		return nil
	}
	reply.Okay, reply.Path, reply.ContentType = true, path, mime
	return nil
}

type StopChatArgs struct {
	ChatID string `json:"ChatID"`
}

type StopChatReply struct {
	// Stopped is false when the chat had nothing running.
	Stopped bool `json:"stopped"`
}

// StopChat stops the agent answering in a chat. The chat notes it once the
// agent has exited, and goes idle.
func (h *RPCHandler) StopChat(args *StopChatArgs, reply *StopChatReply) error {
	reply.Stopped = chatManager.Stop(args.ChatID)
	return nil
}

type DeleteChatArgs struct {
	ChatID string `json:"ChatID"`
}

type DeleteChatReply struct {
	Okay bool `json:"okay"`
}

// DeleteChat removes a chat and its messages, stopping it first if it is
// running.
func (h *RPCHandler) DeleteChat(args *DeleteChatArgs, reply *DeleteChatReply) error {
	if err := chatManager.Delete(args.ChatID); err != nil {
		if errors.Is(err, chat.ErrNotFound) {
			return fmt.Errorf("there is no chat %q", args.ChatID)
		}
		return err
	}
	reply.Okay = true
	return nil
}
