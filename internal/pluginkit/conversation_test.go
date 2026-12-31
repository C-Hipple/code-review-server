package pluginkit

import (
	"context"
	"crs/openrouter"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestAgentTellsOnStepEachStepInOrder(t *testing.T) {
	conv := &scripted{turns: []ChatTurn{
		{Text: "Looking.", ToolCalls: []ToolCall{
			{ID: "same", Name: "echo", Args: json.RawMessage(`{"a":1}`)},
			{ID: "same", Name: "missing", Args: json.RawMessage(`{}`)},
		}},
		{Text: "Done."},
	}}
	var steps []Step
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, Tools: []Tool{echoTool()},
		OnStep: func(s Step) { steps = append(steps, s) }}
	if _, err := agent.Run(context.Background(), Task{Prompt: "go"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var got []string
	for _, s := range steps {
		switch s.Kind {
		case StepText:
			got = append(got, "text "+s.Text)
		case StepToolCall:
			got = append(got, "call "+s.CallID+" "+s.Call.Name)
		case StepToolResult:
			got = append(got, "result "+s.CallID+" "+s.Result+" err="+s.Err)
		}
	}
	want := []string{
		"text Looking.",
		"call 1.1 echo",
		`result 1.1 echo {"a":1} err=`,
		"call 1.2 missing",
		`result 1.2 Error: there is no tool named "missing". err=there is no tool named "missing"`,
		"text Done.",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("steps:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestConverseCarriesOnOneConversation(t *testing.T) {
	conv := &scripted{turns: []ChatTurn{
		call("echo", `{"n":1}`),
		{Text: "first answer"},
		{Text: "second answer"},
	}}
	agent := Agent{Model: &scriptedModel{convs: []*scripted{conv}}, System: "be useful", Tools: []Tool{echoTool()}}
	started, err := agent.Start()
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if started != Conversation(conv) || conv.system != "be useful" || len(conv.tools) != 1 {
		t.Fatalf("Start didn't frame the conversation: %+v", conv)
	}
	res, err := agent.Converse(context.Background(), started, Task{Prompt: "one"})
	if err != nil || res.Answer != "first answer" {
		t.Fatalf("first Converse = %+v, %v", res, err)
	}
	res, err = agent.Converse(context.Background(), started, Task{Prompt: "two"})
	if err != nil || res.Answer != "second answer" || res.Turns != 1 {
		t.Fatalf("second Converse = %+v, %v", res, err)
	}
	if !reflect.DeepEqual(conv.users, []string{"one", "two"}) || len(conv.results) != 1 {
		t.Errorf("conversation = users %v, results %v", conv.users, conv.results)
	}
}

func TestConverseRefusesASubmitAndANilConversation(t *testing.T) {
	agent := Agent{Model: &scriptedModel{}}
	conv, _ := agent.Start()
	submit := SubmitJSON(ChatTool{Name: "submit"}, new(map[string]any), nil)
	if _, err := agent.Converse(context.Background(), conv, Task{Prompt: "x", Submit: submit}); err == nil {
		t.Error("a Submit the conversation doesn't offer should be refused")
	}
	if _, err := agent.Converse(context.Background(), nil, Task{Prompt: "x"}); err == nil {
		t.Error("a nil conversation should be refused")
	}
	if _, err := (Agent{}).Start(); err == nil {
		t.Error("Start without a model should fail")
	}
}

func TestImagesNeedAConversationThatTakesThem(t *testing.T) {
	agent := Agent{Model: &scriptedModel{convs: []*scripted{{turns: []ChatTurn{{Text: "x"}}}}}}
	_, err := agent.Run(context.Background(), Task{Prompt: "look", Images: []Image{{MIMEType: "image/png", Data: []byte("png")}}})
	if err == nil || !strings.Contains(err.Error(), "images") {
		t.Errorf("Run with images on a text-only conversation = %v", err)
	}
}

func TestChatSendsImagesToGemini(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&body)
		w.Write([]byte(`{"candidates": [{"content": {"role": "model", "parts": [{"text": "a cat"}]}}]}`))
	}))
	defer srv.Close()
	m := &Model{provider: ProviderGemini, geminiEndpoint: srv.URL, geminiKey: "k"}
	chat := m.NewChat("", nil)
	chat.AddUserImages("what is this?", []Image{{MIMEType: "image/png", Data: []byte("PNGDATA")}})
	if _, err := chat.Next(context.Background(), ""); err != nil {
		t.Fatalf("Next: %v", err)
	}
	parts := body["contents"].([]any)[0].(map[string]any)["parts"].([]any)
	if len(parts) != 2 || parts[0].(map[string]any)["text"] != "what is this?" {
		t.Fatalf("parts = %v", parts)
	}
	inline := parts[1].(map[string]any)["inlineData"].(map[string]any)
	if inline["mimeType"] != "image/png" || inline["data"] != base64.StdEncoding.EncodeToString([]byte("PNGDATA")) {
		t.Errorf("inlineData = %v", inline)
	}
}

func TestChatSendsImagesToOpenRouter(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&body)
		w.Write([]byte(`{"choices": [{"message": {"role": "assistant", "content": "a cat"}}]}`))
	}))
	defer srv.Close()
	m := &Model{provider: ProviderOpenRouter, name: "vendor/model", openrouter: &openrouter.Client{
		APIKey: "k", Model: "vendor/model", BaseURL: srv.URL, HTTP: srv.Client(),
	}}
	chat := m.NewChat("", nil)
	chat.AddUserImages("what is this?", []Image{{MIMEType: "image/jpeg", Data: []byte("JPG")}})
	if _, err := chat.Next(context.Background(), ""); err != nil {
		t.Fatalf("Next: %v", err)
	}
	content := body["messages"].([]any)[0].(map[string]any)["content"].([]any)
	if len(content) != 2 || content[0].(map[string]any)["text"] != "what is this?" {
		t.Fatalf("content = %v", content)
	}
	url := content[1].(map[string]any)["image_url"].(map[string]any)["url"]
	if url != "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString([]byte("JPG")) {
		t.Errorf("image_url = %v", url)
	}
}

// replay answers each request with the next of its replies, recording the
// requests.
func replay(t *testing.T, replies ...string) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var requests []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decoding the request: %v", err)
		}
		requests = append(requests, body)
		if len(replies) == 0 {
			http.Error(w, "no more replies", http.StatusInternalServerError)
			return
		}
		w.Write([]byte(replies[0]))
		replies = replies[1:]
	}))
	t.Cleanup(srv.Close)
	return srv, &requests
}

func TestGeminiTranscriptResumes(t *testing.T) {
	srv, requests := replay(t,
		`{"candidates": [{"content": {"parts": [{"text": "hi"}], "role": "model"}}]}`,
		`{"candidates": [{"content": {"parts": [{"text": "again"}], "role": "model"}}]}`)
	m := &Model{provider: ProviderGemini, name: "gemini-x", geminiEndpoint: srv.URL, geminiKey: "k"}
	chat := m.NewChat("old system", []ChatTool{readTool})
	chat.AddUser("hello")
	if _, err := chat.Next(context.Background(), ""); err != nil {
		t.Fatalf("Next: %v", err)
	}
	saved, err := chat.Transcript()
	if err != nil {
		t.Fatalf("Transcript: %v", err)
	}

	resumed, err := m.ResumeChat("new system", nil, saved)
	if err != nil {
		t.Fatalf("ResumeChat: %v", err)
	}
	resumed.AddUser("once more")
	if turn, err := resumed.Next(context.Background(), ""); err != nil || turn.Text != "again" {
		t.Fatalf("resumed Next = %+v, %v", turn, err)
	}
	second := (*requests)[1]
	contents := second["contents"].([]any)
	if len(contents) != 3 || contents[1].(map[string]any)["role"] != "model" ||
		contents[2].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"] != "once more" {
		t.Errorf("contents = %v", contents)
	}
	if sys := second["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"]; sys != "new system" {
		t.Errorf("a resumed conversation takes the system prompt it is given: %v", sys)
	}
	if _, ok := second["tools"]; ok {
		t.Errorf("a resumed conversation offers the tools it is given: %v", second["tools"])
	}

	other := &Model{provider: ProviderGemini, name: "gemini-y", geminiEndpoint: srv.URL, geminiKey: "k"}
	if _, err := other.ResumeChat("", nil, saved); err == nil {
		t.Error("another model shouldn't carry on the conversation")
	}
	if _, err := m.ResumeChat("", nil, []byte("not json")); err == nil {
		t.Error("an unreadable transcript should fail")
	}
}

func TestOpenRouterTranscriptResumesWithoutItsSystemMessage(t *testing.T) {
	srv, requests := replay(t,
		`{"choices": [{"message": {"role": "assistant", "content": null, "reasoning": "hmm", "tool_calls": [
			{"id": "c1", "type": "function", "function": {"name": "read", "arguments": "{}"}}]}}]}`,
		`{"choices": [{"message": {"role": "assistant", "content": "done"}}]}`,
		`{"choices": [{"message": {"role": "assistant", "content": "again"}}]}`)
	m := &Model{provider: ProviderOpenRouter, name: "vendor/model", openrouter: &openrouter.Client{
		APIKey: "k", Model: "vendor/model", BaseURL: srv.URL, HTTP: srv.Client(),
	}}
	chat := m.NewChat("old system", []ChatTool{readTool})
	chat.AddUser("hello")
	turn, err := chat.Next(context.Background(), "")
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	chat.AddToolResults([]ToolResult{{Call: turn.ToolCalls[0], Content: "contents"}})
	if _, err := chat.Next(context.Background(), ""); err != nil {
		t.Fatalf("Next: %v", err)
	}
	saved, err := chat.Transcript()
	if err != nil {
		t.Fatalf("Transcript: %v", err)
	}

	resumed, err := m.ResumeChat("new system", []ChatTool{readTool}, saved)
	if err != nil {
		t.Fatalf("ResumeChat: %v", err)
	}
	resumed.AddUser("once more")
	if turn, err := resumed.Next(context.Background(), ""); err != nil || turn.Text != "again" {
		t.Fatalf("resumed Next = %+v, %v", turn, err)
	}
	messages := (*requests)[2]["messages"].([]any)
	var roles []string
	for _, msg := range messages {
		roles = append(roles, msg.(map[string]any)["role"].(string))
	}
	if !reflect.DeepEqual(roles, []string{"system", "user", "assistant", "tool", "assistant", "user"}) {
		t.Fatalf("roles = %v", roles)
	}
	if messages[0].(map[string]any)["content"] != "new system" {
		t.Errorf("system = %v", messages[0])
	}
	// The model's own message goes back as it came, reasoning and all.
	if messages[2].(map[string]any)["reasoning"] != "hmm" {
		t.Errorf("assistant message = %v", messages[2])
	}

	gemini := &Model{provider: ProviderGemini, name: "vendor/model"}
	if _, err := gemini.ResumeChat("", nil, saved); err == nil {
		t.Error("another backend shouldn't carry on the conversation")
	}
}

func TestRequestRejectedTellsARefusedRequestFromAFailedOne(t *testing.T) {
	status := http.StatusBadRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(`{"error": {"message": "The input token count exceeds the maximum number of tokens allowed."}}`))
	}))
	defer srv.Close()
	gemini := &Model{provider: ProviderGemini, name: "gemini-x", geminiEndpoint: srv.URL, geminiKey: "k"}
	or := &Model{provider: ProviderOpenRouter, name: "vendor/model", openrouter: &openrouter.Client{
		APIKey: "k", Model: "vendor/model", BaseURL: srv.URL, HTTP: srv.Client(),
	}}
	for _, c := range []struct {
		status int
		want   bool
	}{{http.StatusBadRequest, true}, {http.StatusRequestEntityTooLarge, true}, {http.StatusTooManyRequests, false}, {http.StatusServiceUnavailable, false}} {
		status = c.status
		for _, m := range []*Model{gemini, or} {
			_, err := m.NewChat("", nil).Next(context.Background(), "")
			if err == nil {
				t.Fatalf("%s answered %d without an error", m.provider, c.status)
			}
			// As the agent hands it back, wrapped.
			if got := RequestRejected(fmt.Errorf("turn 1: %w", err)); got != c.want {
				t.Errorf("%s, status %d: RequestRejected = %v, want %v (%v)", m.provider, c.status, got, c.want, err)
			}
		}
	}
	if RequestRejected(errors.New("connection refused")) || RequestRejected(nil) {
		t.Error("an error without a status was taken for a rejected request")
	}
}

// TestTransient goes through real replies: what each backend's failures look
// like by the time an agent sees them.
func TestTransient(t *testing.T) {
	var status int
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer srv.Close()
	gemini := &Model{provider: ProviderGemini, name: "gemini-x", geminiEndpoint: srv.URL, geminiKey: "k"}
	or := &Model{provider: ProviderOpenRouter, name: "vendor/model", openrouter: &openrouter.Client{
		APIKey: "k", Model: "vendor/model", BaseURL: srv.URL, HTTP: srv.Client(),
	}}
	for _, c := range []struct {
		name   string
		models []*Model
		status int
		body   string
		want   bool
	}{
		{"rate limit", []*Model{gemini, or}, 429, `{"error": {"message": "Resource exhausted"}}`, true},
		{"overloaded", []*Model{gemini, or}, 503, `{"error": {"message": "The model is overloaded"}}`, true},
		{"bad key", []*Model{gemini, or}, 401, `{"error": {"message": "invalid key"}}`, false},
		{"too long", []*Model{gemini, or}, 400, `{"error": {"message": "too many tokens"}}`, false},
		{"cut off", []*Model{gemini, or}, 200, `{"candidates": [{"content"`, true},
		{"malformed tool call", []*Model{gemini}, 200, `{"candidates": [{"content": {}, "finishReason": "MALFORMED_FUNCTION_CALL"}]}`, true},
		{"no candidate", []*Model{gemini}, 200, `{}`, true},
		{"blocked", []*Model{gemini}, 200, `{"promptFeedback": {"blockReason": "SAFETY"}}`, false},
		{"empty", []*Model{or}, 200, `{"choices": [{"message": {"content": ""}, "finish_reason": "stop"}]}`, true},
		{"upstream down", []*Model{or}, 200, `{"error": {"code": 502, "message": "upstream timeout"}}`, true},
		{"upstream down, no status", []*Model{or}, 200, `{"error": {"code": "provider_error", "message": "failed midway"}}`, true},
		{"upstream refused", []*Model{or}, 200, `{"error": {"code": 400, "message": "too many tokens"}}`, false},
	} {
		status, body = c.status, c.body
		for _, m := range c.models {
			_, err := m.NewChat("", nil).Next(context.Background(), "")
			if err == nil {
				t.Fatalf("%s from %s was no error", c.name, m.provider)
			}
			if got := Transient(fmt.Errorf("turn 1: %w", err)); got != c.want {
				t.Errorf("%s from %s: Transient = %v, want %v (%v)", c.name, m.provider, got, c.want, err)
			}
		}
	}

	// A connection dropped before any reply.
	drop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
	}))
	defer drop.Close()
	_, err := (&Model{provider: ProviderGemini, geminiEndpoint: drop.URL, geminiKey: "k"}).NewChat("", nil).Next(context.Background(), "")
	if !Transient(err) {
		t.Errorf("a dropped connection should be asked again: %v", err)
	}
	if Transient(nil) || Transient(errors.New("no such host")) || Transient(context.Canceled) {
		t.Error("an error asking again won't change was taken for a passing one")
	}
}
