package server

import (
	"context"
	"crs/chat"
	"crs/database"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// stubChatBackend answers every turn with a fixed reply, after a read of the
// diff, and records what it was asked. With hold set, a turn waits for a
// value on it before answering. Its ID is "stub" unless id says another.
type stubChatBackend struct {
	id    string
	mu    sync.Mutex
	turns []chat.Turn
	hold  chan struct{}
}

func (b *stubChatBackend) ID() string {
	if b.id != "" {
		return b.id
	}
	return "stub"
}

func (b *stubChatBackend) Info() chat.BackendInfo {
	name := "Stub agent"
	if b.id != "" {
		name = "Stub " + b.id
	}
	return chat.BackendInfo{ID: b.ID(), Name: name, Available: true,
		Models: []chat.Model{{ID: "", Name: "Default"}, {ID: "big", Name: "Big"}}}
}

func (b *stubChatBackend) Turn(ctx context.Context, t chat.Turn, emit func(chat.Event)) (chat.TurnResult, error) {
	b.mu.Lock()
	b.turns = append(b.turns, t)
	b.mu.Unlock()
	emit(chat.Event{Kind: chat.EventSession, SessionID: t.SessionID})
	if b.hold != nil {
		select {
		case <-b.hold:
		case <-ctx.Done():
			return chat.TurnResult{SessionID: t.SessionID}, ctx.Err()
		}
	}
	emit(chat.Event{Kind: chat.EventToolUse, ToolUseID: "t1", Tool: "Read", Detail: chat.DiffFile})
	emit(chat.Event{Kind: chat.EventToolResult, ToolUseID: "t1"})
	emit(chat.Event{Kind: chat.EventText, Text: "It adds a **punctuation** field."})
	return chat.TurnResult{SessionID: t.SessionID, CostUSD: 0.01, Answered: true}, nil
}

func (b *stubChatBackend) recorded() []chat.Turn {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]chat.Turn(nil), b.turns...)
}

// useChatBackend swaps the chat manager the RPCs use for one running the
// given backends, the first the default, for the rest of the test.
func useChatBackend(t *testing.T, b ...chat.Backend) {
	t.Helper()
	m := newChatManager(chat.Fixed(b))
	m.OnChange = notifyChatChanged
	orig := chatManager
	chatManager = m
	t.Cleanup(func() { chatManager = orig })
}

// chatChange reads the next line written as a Server.ChatChanged.
func chatChange(t *testing.T, out <-chan string) ChatChanged {
	t.Helper()
	line := nextLine(t, out, 5*time.Second)
	var n struct {
		Method string        `json:"method"`
		Params []ChatChanged `json:"params"`
		ID     any           `json:"id"`
	}
	if err := json.Unmarshal([]byte(line), &n); err != nil {
		t.Fatalf("not JSON: %s: %v", line, err)
	}
	if n.Method != ChatChangedMethod || n.ID != nil || len(n.Params) != 1 {
		t.Fatalf("not a %s notification: %s", ChatChangedMethod, line)
	}
	return n.Params[0]
}

// untilIdle reads chat notifications until one says the chat went idle.
func untilIdle(t *testing.T, out <-chan string, id string) {
	t.Helper()
	for {
		c := chatChange(t, out)
		if c.ChatID != id {
			t.Fatalf("a notification for another chat: %+v", c)
		}
		if c.Status == chat.StatusIdle {
			return
		}
	}
}

func TestChatRPCs(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	backend := &stubChatBackend{hold: make(chan struct{})}
	useChatBackend(t, backend)
	out := subscribedNotifier(t)
	h := &RPCHandler{}

	var backends ListChatBackendsReply
	if err := h.ListChatBackends(&ListChatBackendsArgs{}, &backends); err != nil {
		t.Fatal(err)
	}
	if len(backends.Backends) != 1 || backends.Backends[0].ID != "stub" || len(backends.Backends[0].Models) != 2 ||
		backends.Agent != "stub" {
		t.Fatalf("backends = %+v", backends)
	}

	var started ChatReply
	if err := h.StartChat(&StartChatArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber, Model: "big",
		Message: "What does the new field do?"}, &started); err != nil {
		t.Fatalf("StartChat: %v", err)
	}
	if !started.Okay || started.Chat == nil {
		t.Fatalf("StartChat = %+v", started)
	}
	c := started.Chat
	if c.Status != chat.StatusRunning || c.Backend != "stub" || c.Model != "big" || c.HeadSHA != "sha-1" || c.CurrentSHA != "sha-1" {
		t.Errorf("a started chat = %+v", c.ChatSummary)
	}
	if len(c.Messages) != 1 || c.Messages[0].Role != chat.RoleUser || c.Messages[0].Content != "What does the new field do?" ||
		strings.Join(c.Messages[0].Attached, ",") != "description,diff" {
		t.Errorf("the first message should carry the PR: %+v", c.Messages)
	}
	if got := chatChange(t, out); got != (ChatChanged{Owner: aiOwner, Repo: aiRepo, Number: aiNumber, ChatID: c.ID, Status: chat.StatusRunning}) {
		t.Errorf("first announcement = %+v", got)
	}

	// A second message while the agent is answering is refused, and says why.
	var busy ChatReply
	if err := h.SendChatMessage(&SendChatMessageArgs{ChatID: c.ID, Message: "Hello?"}, &busy); err != nil {
		t.Fatal(err)
	}
	if busy.Okay || !strings.Contains(busy.Message, "still answering") {
		t.Errorf("a message while busy = %+v", busy)
	}

	backend.hold <- struct{}{}
	untilIdle(t, out, c.ID)

	turns := backend.recorded()
	if len(turns) != 1 {
		t.Fatalf("expected one turn, got %d", len(turns))
	}
	first := turns[0]
	for _, want := range []string{`We're reviewing pull request acme/widgets#42: "Add greeting helper" by @alice`,
		"What does the new field do?", "## PR description", "+    punctuation: string;"} {
		if !strings.Contains(first.Prompt, want) {
			t.Errorf("the opening prompt lacks %q:\n%s", want, first.Prompt)
		}
	}
	if first.Resume || first.Model != "big" || !strings.Contains(first.SystemPrompt, "acme/widgets#42") {
		t.Errorf("first turn = %+v", first)
	}

	var got GetChatReply
	if err := h.GetChat(&GetChatArgs{ChatID: c.ID}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Chat.Status != chat.StatusIdle || got.Chat.Draft != "" || got.Chat.CostUSD != 0.01 {
		t.Errorf("an answered chat = %+v", got.Chat.ChatSummary)
	}
	var roles []string
	for _, m := range got.Chat.Messages {
		roles = append(roles, m.Role)
	}
	if strings.Join(roles, ",") != "user,tool,assistant" {
		t.Fatalf("messages = %q", roles)
	}
	if tool := got.Chat.Messages[1]; tool.Tool != "Read" || tool.ToolStatus != chat.ToolDone || tool.Content != chat.DiffFile {
		t.Errorf("tool message = %+v", tool)
	}

	// The next message resumes the conversation.
	backend.hold = nil
	var sent ChatReply
	if err := h.SendChatMessage(&SendChatMessageArgs{ChatID: c.ID, Message: "Does it need a default?"}, &sent); err != nil {
		t.Fatal(err)
	}
	if !sent.Okay || len(sent.Chat.Messages) != 4 || len(sent.Chat.Messages[3].Attached) != 0 {
		t.Errorf("SendChatMessage = %+v", sent)
	}
	untilIdle(t, out, c.ID)
	if turns := backend.recorded(); len(turns) != 2 || !turns[1].Resume || turns[1].SessionID != first.SessionID ||
		turns[1].Prompt != "Does it need a default?" {
		t.Errorf("second turn = %+v", turns[len(turns)-1])
	}

	var list ListChatsReply
	if err := h.ListChats(&ListChatsArgs{Owner: "ACME", Repo: aiRepo, Number: aiNumber}, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Chats) != 1 || list.Chats[0].ID != c.ID || list.Chats[0].Title != "What does the new field do?" {
		t.Errorf("ListChats = %+v", list.Chats)
	}

	var deleted DeleteChatReply
	if err := h.DeleteChat(&DeleteChatArgs{ChatID: c.ID}, &deleted); err != nil || !deleted.Okay {
		t.Fatalf("DeleteChat = %+v, %v", deleted, err)
	}
	if err := h.GetChat(&GetChatArgs{ChatID: c.ID}, &got); err == nil {
		t.Error("GetChat after DeleteChat should fail")
	}
}

func TestStartChatRefusesAnEmptyMessage(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	useChatBackend(t, &stubChatBackend{})
	var reply ChatReply
	if err := (&RPCHandler{}).StartChat(&StartChatArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber, Message: "  "}, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Okay || reply.Chat != nil || reply.Message == "" {
		t.Errorf("StartChat with no message = %+v", reply)
	}
}

func TestStopChatStopsARunningAgent(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	useChatBackend(t, &stubChatBackend{hold: make(chan struct{})})
	out := subscribedNotifier(t)
	h := &RPCHandler{}

	var started ChatReply
	if err := h.StartChat(&StartChatArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber, Message: "Slow one"}, &started); err != nil || !started.Okay {
		t.Fatalf("StartChat = %+v, %v", started, err)
	}
	var stop StopChatReply
	if err := h.StopChat(&StopChatArgs{ChatID: started.Chat.ID}, &stop); err != nil || !stop.Stopped {
		t.Fatalf("StopChat = %+v, %v", stop, err)
	}
	untilIdle(t, out, started.Chat.ID)
	var got GetChatReply
	if err := h.GetChat(&GetChatArgs{ChatID: started.Chat.ID}, &got); err != nil {
		t.Fatal(err)
	}
	if n := len(got.Chat.Messages); n != 2 || got.Chat.Messages[1].Role != chat.RoleNotice {
		t.Errorf("a stopped chat should say so: %+v", got.Chat.Messages)
	}
	if err := h.StopChat(&StopChatArgs{ChatID: started.Chat.ID}, &stop); err != nil || stop.Stopped {
		t.Errorf("stopping an idle chat = %+v, %v", stop, err)
	}
}

func TestChatMessageJSONReadsTheMeta(t *testing.T) {
	got := chatMessageJSON(databaseMessage(`{"attached":["description","diff"],"diff_truncated":true,"head_sha":"abc"}`))
	if strings.Join(got.Attached, ",") != "description,diff" || !got.DiffTruncated || got.HeadSHA != "abc" {
		t.Errorf("user meta = %+v", got)
	}
	if got := chatMessageJSON(databaseMessage(`not json`)); got.Tool != "" || got.Content != "x" {
		t.Errorf("a broken meta should still give the message: %+v", got)
	}
}

func databaseMessage(meta string) database.ChatMessage {
	return database.ChatMessage{ID: 1, Role: chat.RoleUser, Content: "x", Meta: meta}
}

func TestChatSessionRPCs(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	backend := &stubChatBackend{}
	useChatBackend(t, backend)
	out := subscribedNotifier(t)
	h := &RPCHandler{}

	var started ChatReply
	if err := h.StartChat(&StartChatArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber, Model: "big",
		Message: "What does the new field do?"}, &started); err != nil || !started.Okay {
		t.Fatalf("StartChat = %+v, %v", started, err)
	}
	first := started.Chat.ID
	untilIdle(t, out, first)

	var list ListChatsReply
	if err := h.ListChats(&ListChatsArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber}, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Chats) != 1 || list.Chats[0].Turns != 1 || list.Chats[0].Preview != "It adds a punctuation field." ||
		list.Chats[0].ForkedFrom != "" {
		t.Errorf("ListChats = %+v", list.Chats)
	}

	// A fork is a new session carrying the conversation; nothing runs yet.
	var forked ChatReply
	if err := h.ForkChat(&ForkChatArgs{ChatID: first}, &forked); err != nil || !forked.Okay || forked.Chat == nil {
		t.Fatalf("ForkChat = %+v, %v", forked, err)
	}
	fork := forked.Chat
	if fork.ID == first || fork.ForkedFrom != first || fork.Model != "big" || fork.Status != chat.StatusIdle ||
		fork.HeadSHA != "" || fork.Turns != 1 || fork.Title != "Fork: What does the new field do?" {
		t.Errorf("the fork = %+v", fork.ChatSummary)
	}
	if n := len(fork.Messages); n != 4 || fork.Messages[3].Role != chat.RoleNotice {
		t.Errorf("the fork's messages = %+v", fork.Messages)
	}
	if got := chatChange(t, out); got != (ChatChanged{Owner: aiOwner, Repo: aiRepo, Number: aiNumber, ChatID: fork.ID, Status: chat.StatusIdle}) {
		t.Errorf("the fork's announcement = %+v", got)
	}

	var sent ChatReply
	if err := h.SendChatMessage(&SendChatMessageArgs{ChatID: fork.ID, Message: "And with no default?"}, &sent); err != nil || !sent.Okay {
		t.Fatalf("SendChatMessage to the fork = %+v, %v", sent, err)
	}
	untilIdle(t, out, fork.ID)
	turns := backend.recorded()
	last := turns[len(turns)-1]
	if last.Resume || last.SessionID == turns[0].SessionID ||
		!strings.Contains(last.Prompt, "**Reviewer:** What does the new field do?") ||
		!strings.Contains(last.Prompt, "And with no default?") || !strings.Contains(last.Prompt, "## Diff") {
		t.Errorf("the fork's first turn should open a conversation carrying the old one: %+v", last)
	}
	var got GetChatReply
	if err := h.GetChat(&GetChatArgs{ChatID: fork.ID}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Chat.HeadSHA != "sha-1" || got.Chat.CurrentSHA != "sha-1" {
		t.Errorf("the fork attached the PR at %q (now %q)", got.Chat.HeadSHA, got.Chat.CurrentSHA)
	}

	// Renaming retitles it, and says so; an empty title is refused.
	var renamed ChatReply
	if err := h.RenameChat(&RenameChatArgs{ChatID: first, Title: " The new field "}, &renamed); err != nil || !renamed.Okay ||
		renamed.Chat.Title != "The new field" {
		t.Fatalf("RenameChat = %+v, %v", renamed, err)
	}
	if got := chatChange(t, out); got.ChatID != first || got.Status != chat.StatusIdle {
		t.Errorf("the rename's announcement = %+v", got)
	}
	var empty ChatReply
	if err := h.RenameChat(&RenameChatArgs{ChatID: first, Title: "  "}, &empty); err != nil || empty.Okay ||
		empty.Message == "" || empty.Chat.Title != "The new field" {
		t.Errorf("an empty title = %+v, %v", empty, err)
	}

	if err := h.ListChats(&ListChatsArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber}, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Chats) != 2 || list.Chats[0].ID != fork.ID || list.Chats[0].Turns != 2 || list.Chats[1].Title != "The new field" {
		t.Errorf("ListChats after the fork = %+v", list.Chats)
	}

	for _, err := range []error{
		h.ForkChat(&ForkChatArgs{ChatID: "nope"}, &ChatReply{}),
		h.RenameChat(&RenameChatArgs{ChatID: "nope", Title: "x"}, &ChatReply{}),
	} {
		if err == nil || !strings.Contains(err.Error(), `there is no chat "nope"`) {
			t.Errorf("a missing chat = %v", err)
		}
	}
}

func TestChatRPCsTalkToTheAgentAskedFor(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	stub, other := &stubChatBackend{}, &stubChatBackend{id: "other"}
	useChatBackend(t, stub, other)
	out := subscribedNotifier(t)
	h := &RPCHandler{}

	var backends ListChatBackendsReply
	if err := h.ListChatBackends(&ListChatBackendsArgs{}, &backends); err != nil {
		t.Fatal(err)
	}
	if len(backends.Backends) != 2 || backends.Agent != "stub" {
		t.Fatalf("backends = %+v", backends)
	}

	var started ChatReply
	if err := h.StartChat(&StartChatArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber, Agent: "other",
		Message: "What does the new field do?"}, &started); err != nil || !started.Okay {
		t.Fatalf("StartChat = %+v, %v", started, err)
	}
	if started.Chat.Backend != "other" {
		t.Errorf("a chat asking for other talks to %q", started.Chat.Backend)
	}
	untilIdle(t, out, started.Chat.ID)
	if len(stub.recorded()) != 0 || len(other.recorded()) != 1 {
		t.Errorf("turns: stub %d, other %d", len(stub.recorded()), len(other.recorded()))
	}

	// A fork can carry the conversation back to the default agent.
	var forked ChatReply
	if err := h.ForkChat(&ForkChatArgs{ChatID: started.Chat.ID, Agent: "stub", Model: "big"}, &forked); err != nil || !forked.Okay {
		t.Fatalf("ForkChat = %+v, %v", forked, err)
	}
	if forked.Chat.Backend != "stub" || forked.Chat.Model != "big" ||
		!strings.Contains(forked.Chat.Messages[len(forked.Chat.Messages)-1].Content, "a conversation with Stub other") {
		t.Errorf("the fork = %+v", forked.Chat)
	}
	untilIdle(t, out, forked.Chat.ID)
	var sent ChatReply
	if err := h.SendChatMessage(&SendChatMessageArgs{ChatID: forked.Chat.ID, Message: "Again?"}, &sent); err != nil || !sent.Okay {
		t.Fatalf("SendChatMessage = %+v, %v", sent, err)
	}
	untilIdle(t, out, forked.Chat.ID)
	if turns := stub.recorded(); len(turns) != 1 || turns[0].Resume ||
		!strings.Contains(turns[0].Prompt, "**Reviewer:** What does the new field do?") {
		t.Errorf("the default agent's first turn should carry the conversation: %+v", turns)
	}

	// An agent the server doesn't have is refused, and makes no chat.
	var refused ChatReply
	if err := h.StartChat(&StartChatArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber, Agent: "codex", Message: "hi"}, &refused); err != nil {
		t.Fatal(err)
	}
	if refused.Okay || refused.Chat != nil || !strings.Contains(refused.Message, `"codex"`) {
		t.Errorf("StartChat with an unknown agent = %+v", refused)
	}
	var refusedFork ChatReply
	if err := h.ForkChat(&ForkChatArgs{ChatID: started.Chat.ID, Agent: "codex"}, &refusedFork); err != nil {
		t.Fatal(err)
	}
	if refusedFork.Okay || !strings.Contains(refusedFork.Message, `"codex"`) {
		t.Errorf("ForkChat to an unknown agent = %+v", refusedFork)
	}
	var list ListChatsReply
	if err := h.ListChats(&ListChatsArgs{Owner: aiOwner, Repo: aiRepo, Number: aiNumber}, &list); err != nil || len(list.Chats) != 2 {
		t.Errorf("ListChats = %+v, %v", list.Chats, err)
	}
}

func TestChatPreviewIsOneShortLine(t *testing.T) {
	if got := chatPreview("  It adds\n\na field.  "); got != "It adds a field." {
		t.Errorf("chatPreview = %q", got)
	}
	if got := chatPreview("## Short answer\n\nIt adds a **punctuation** field:\n\n```ts\nconst x = 1;\n```\n\n- see `greet.ts`\n> quoted"); got != "Short answer It adds a punctuation field: const x = 1; see greet.ts quoted" {
		t.Errorf("chatPreview of Markdown = %q", got)
	}
	if got := chatPreview("#123 fixed it"); got != "#123 fixed it" {
		t.Errorf("a # that isn't a heading's stays: %q", got)
	}
	long := chatPreview(strings.Repeat("word ", 100))
	if n := len([]rune(long)); n != maxChatPreview || !strings.HasSuffix(long, "…") {
		t.Errorf("a long preview is cut to %d characters: %d %q", maxChatPreview, n, long)
	}
}

func TestChatRPCsCarryImages(t *testing.T) {
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))
	backend := &stubChatBackend{}
	useChatBackend(t, backend)
	// The chats kept somewhere other than $CRS_HOME/chats: the paths GetChat
	// gives are where the manager keeps them.
	chatsRoot := t.TempDir()
	chatManager.Dir = func() (string, error) { return chatsRoot, nil }
	out := subscribedNotifier(t)
	h := &RPCHandler{}

	png := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), make([]byte, 40)...)
	// As a client sends it: the image's bytes in base64.
	var args StartChatArgs
	raw := `{"Owner":"` + aiOwner + `","Repo":"` + aiRepo + `","Number":` + strconv.Itoa(aiNumber) +
		`,"Message":"Why is this red?","Images":[{"Name":"shot.png","Data":"` + base64.StdEncoding.EncodeToString(png) + `"}]}`
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatal(err)
	}
	var started ChatReply
	if err := h.StartChat(&args, &started); err != nil || !started.Okay {
		t.Fatalf("StartChat = %+v, %v", started, err)
	}
	untilIdle(t, out, started.Chat.ID)

	var got GetChatReply
	if err := h.GetChat(&GetChatArgs{ChatID: started.Chat.ID}, &got); err != nil {
		t.Fatal(err)
	}
	images := got.Chat.Messages[0].Images
	if len(images) != 1 || images[0].Name != "shot.png" || images[0].MIMEType != "image/png" || images[0].Size != int64(len(png)) ||
		!strings.HasPrefix(images[0].File, "images/") {
		t.Fatalf("the message's images = %+v", images)
	}
	if data, err := os.ReadFile(images[0].Path); err != nil || string(data) != string(png) {
		t.Errorf("the image's path should hold it: %v", err)
	}
	if want := filepath.Join(chatsRoot, started.Chat.ID, filepath.FromSlash(images[0].File)); images[0].Path != want {
		t.Errorf("the image's path = %q, want %q, in the manager's directory", images[0].Path, want)
	}
	turns := backend.recorded()
	if len(turns) != 1 || len(turns[0].Images) != 1 || turns[0].Images[0].Path != images[0].Path ||
		!strings.Contains(turns[0].Prompt, images[0].File) {
		t.Errorf("the agent's turn should attach the image and say where it is: %+v", turns)
	}

	var image GetChatImageReply
	if err := h.GetChatImage(&GetChatImageArgs{ChatID: started.Chat.ID, File: images[0].File}, &image); err != nil ||
		!image.Okay || image.Path != images[0].Path || image.ContentType != "image/png" {
		t.Errorf("GetChatImage = %+v, %v", image, err)
	}
	for _, bad := range []GetChatImageArgs{{ChatID: started.Chat.ID, File: "../../config.toml"}, {ChatID: "nope", File: images[0].File}} {
		image = GetChatImageReply{}
		if err := h.GetChatImage(&bad, &image); err != nil || image.Okay || image.Error == "" || image.Path != "" {
			t.Errorf("GetChatImage(%+v) = %+v, %v", bad, image, err)
		}
	}

	// A message whose image the server can't take is refused, the chat as it was.
	var sent ChatReply
	if err := h.SendChatMessage(&SendChatMessageArgs{ChatID: started.Chat.ID, Message: "And this?",
		Images: []ChatImageArg{{Name: "notes.txt", Data: []byte("plain text")}}}, &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Okay || !strings.Contains(sent.Message, "notes.txt isn't a PNG") || len(sent.Chat.Messages) != len(got.Chat.Messages) {
		t.Errorf("SendChatMessage with a text file = %+v", sent)
	}
}
