package decisions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// fakeGemini serves POST /decisions with reply, recording the last request.
type fakeGemini struct {
	status int
	reply  string

	path   string
	apiKey string
	body   map[string]any
}

func (f *fakeGemini) client(t *testing.T) *Gemini {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.path = r.Method + " " + r.URL.Path
		f.apiKey = r.Header.Get("x-goog-api-key")
		data, _ := io.ReadAll(r.Body)
		f.body = nil
		if err := json.Unmarshal(data, &f.body); err != nil {
			t.Errorf("request body isn't JSON: %v\n%s", err, data)
		}
		status := f.status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		io.WriteString(w, f.reply)
	}))
	t.Cleanup(srv.Close)
	return &Gemini{APIKey: "test-key", ModelName: GeminiDefaultModel, BaseURL: srv.URL, HTTP: srv.Client()}
}

// The reply from Gemini's docs for the three question types in one request.
const geminiThreeAnswers = `{
  "answers": {
    "is_bug": {"type": "noul", "noul": 0.94, "confidence": 0.94},
    "team": {"type": "choice", "choice": "web", "probabilities": {"web": 0.76, "api": 0.24}, "confidence": 0.76},
    "severity": {
      "type": "score", "score": 1.12,
      "legend": {"0": "Cosmetic", "1": "Workaround available", "2": "Fully blocked"},
      "probabilities": {"0": 0.03, "1": 0.83, "2": 0.15},
      "confidence": 0.83
    }
  },
  "usage": {
    "total_input_tokens": 324,
    "input_tokens_by_modality": [{"modality": "text", "tokens": 324}],
    "total_output_tokens": 0,
    "total_tokens": 324
  }
}`

func TestGeminiDecide(t *testing.T) {
	fake := &fakeGemini{reply: geminiThreeAnswers}
	g := fake.client(t)
	req := validRequest()
	yesNo := NewYesNo("Is this a bug report?")
	yesNo.TrueDescription = "Something is broken."
	req.Questions["is_bug"] = yesNo

	resp, err := g.Decide(context.Background(), req)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}

	// What went out: the model, the input as a plain string, and each question
	// in Gemini's shape — an option with no description kept as "".
	if fake.path != "POST /decisions" || fake.apiKey != "test-key" {
		t.Errorf("sent %s with key %q", fake.path, fake.apiKey)
	}
	want := map[string]any{
		"model": "gemini-decision-1",
		"input": "Export fails in Safari but works in Chrome.",
		"questions": map[string]any{
			"is_bug": map[string]any{"type": "noul", "instructions": "Is this a bug report?",
				"criteria": map[string]any{"true_description": "Something is broken."}},
			"team": map[string]any{"type": "choice", "instructions": "Which team owns it?",
				"criteria": map[string]any{"web": "The browser app.", "api": ""}},
			"severity": map[string]any{"type": "score", "instructions": "How severe is it?",
				"criteria": []any{"Cosmetic", "Workaround available", "Fully blocked"}},
		},
	}
	if got, _ := json.Marshal(fake.body); string(got) != mustJSON(t, want) {
		t.Errorf("request body:\n got %s\nwant %s", got, mustJSON(t, want))
	}

	// What came back.
	if resp.Provider != ProviderGemini || resp.Model != GeminiDefaultModel || resp.Usage.InputTokens != 324 {
		t.Errorf("response = %+v", resp)
	}
	if a, err := resp.Answer("is_bug", YesNo); err != nil || a.Yes != 0.94 || a.Confidence != 0.94 {
		t.Errorf("is_bug = %+v, %v", a, err)
	}
	if a, err := resp.Answer("team", Choice); err != nil || a.Choice != "web" || a.Probabilities["api"] != 0.24 {
		t.Errorf("team = %+v, %v", a, err)
	}
	a, err := resp.Answer("severity", Score)
	if err != nil || a.Score != 1.12 || a.Legend["2"] != "Fully blocked" || a.Confidence != 0.83 {
		t.Errorf("severity = %+v, %v", a, err)
	}
	if level, ok := a.Level(); !ok || level != 1 {
		t.Errorf("severity level = %d, %v", level, ok)
	}
}

func TestGeminiSendsFilesAsContentBlocks(t *testing.T) {
	fake := &fakeGemini{reply: `{"answers": {"shows_ui": {"type": "noul", "noul": 0.2, "confidence": 0.8}}}`}
	g := fake.client(t)
	_, err := g.Decide(context.Background(), Request{
		Input: []Part{
			Text("A screenshot from the PR description:\n"),
			File("image/png", []byte("png bytes")),
			FileURI("application/pdf", "https://example.com/spec.pdf"),
		},
		Questions: map[string]Question{"shows_ui": NewYesNo("Does the screenshot show a UI change?")},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	want := []any{
		map[string]any{"type": "text", "text": "A screenshot from the PR description:\n"},
		map[string]any{"type": "image", "data": "cG5nIGJ5dGVz", "mime_type": "image/png"},
		map[string]any{"type": "document", "uri": "https://example.com/spec.pdf", "mime_type": "application/pdf"},
	}
	if got, _ := json.Marshal(fake.body["input"]); string(got) != mustJSON(t, want) {
		t.Errorf("input:\n got %s\nwant %s", got, mustJSON(t, want))
	}
	if _, ok := fake.body["questions"].(map[string]any)["shows_ui"].(map[string]any)["criteria"]; ok {
		t.Error("a yes/no question without descriptions sends no criteria")
	}
}

func TestGeminiRefusesWhatItCantAnswer(t *testing.T) {
	fake := &fakeGemini{reply: `{}`}
	g := fake.client(t)
	for name, req := range map[string]Request{
		"box question": {Input: []Part{Text("x")}, Questions: map[string]Question{"where": NewBox("Find the dent.")}},
		"zip file":     {Input: []Part{File("application/zip", []byte{1})}, Questions: map[string]Question{"ok": NewYesNo("Is it?")}},
		"invalid":      {Input: []Part{Text("x")}},
	} {
		if _, err := g.Decide(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: Decide = %v, want ErrInvalidRequest", name, err)
		}
	}
	if fake.path != "" {
		t.Errorf("an invalid request was sent: %s", fake.path)
	}
}

func TestGeminiErrors(t *testing.T) {
	t.Run("decisions error code", func(t *testing.T) {
		fake := &fakeGemini{status: 400, reply: `{"error": {"code": "safety", "message": "Request blocked due to safety violations."}}`}
		_, err := fake.client(t).Decide(context.Background(), validRequest())
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 400 || apiErr.Code != "safety" {
			t.Fatalf("Decide = %v", err)
		}
		if err.Error() != "gemini decisions request failed with status 400 (safety): Request blocked due to safety violations." {
			t.Errorf("message = %q", err)
		}
	})
	t.Run("google api error", func(t *testing.T) {
		fake := &fakeGemini{status: 429, reply: `{"error": {"code": 429, "message": "Quota exceeded.", "status": "RESOURCE_EXHAUSTED"}}`}
		_, err := fake.client(t).Decide(context.Background(), validRequest())
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "RESOURCE_EXHAUSTED" || apiErr.Message != "Quota exceeded." {
			t.Fatalf("Decide = %v", err)
		}
	})
	t.Run("not json", func(t *testing.T) {
		fake := &fakeGemini{status: 502, reply: "<html>bad gateway</html>"}
		_, err := fake.client(t).Decide(context.Background(), validRequest())
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Message != "<html>bad gateway</html>" {
			t.Fatalf("Decide = %v", err)
		}
	})
	t.Run("blocked in a 200", func(t *testing.T) {
		fake := &fakeGemini{reply: `{"answers": {}, "prompt_feedback": {"block_reason": "prohibited_content", "block_reason_message": "No."}}`}
		_, err := fake.client(t).Decide(context.Background(), validRequest())
		if !errors.Is(err, ErrBlocked) || err.Error() != "the decisions input was blocked (prohibited_content): No." {
			t.Fatalf("Decide = %v", err)
		}
	})
	t.Run("malformed body", func(t *testing.T) {
		fake := &fakeGemini{reply: `{"answers": [`}
		if _, err := fake.client(t).Decide(context.Background(), validRequest()); !errors.Is(err, ErrDecode) {
			t.Fatalf("Decide = %v, want ErrDecode", err)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer srv.Close()
		defer close(release) // before Close, which waits for the handler
		g := &Gemini{APIKey: "k", ModelName: GeminiDefaultModel, BaseURL: srv.URL, HTTP: srv.Client()}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		if _, err := g.Decide(ctx, validRequest()); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Decide = %v, want the deadline", err)
		}
	})
}

func TestGeminiKeepsItsKeyOutOfErrors(t *testing.T) {
	g := &Gemini{APIKey: "secret-key", ModelName: GeminiDefaultModel, BaseURL: "http://127.0.0.1:1", HTTP: &http.Client{Timeout: time.Second}}
	_, err := g.Decide(context.Background(), validRequest())
	if err == nil || strings.Contains(err.Error(), "secret-key") {
		t.Fatalf("Decide = %v", err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestRealGemini asks Gemini's real Decisions API one question of each type,
// with GEMINI_API_KEY. Opt-in: CRS_DECISIONS_REAL_GEMINI=1.
func TestRealGemini(t *testing.T) {
	if os.Getenv("CRS_DECISIONS_REAL_GEMINI") == "" {
		t.Skip("set CRS_DECISIONS_REAL_GEMINI=1 (and GEMINI_API_KEY) to call the real API")
	}
	g, err := NewGemini("")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	resp, err := g.Decide(ctx, Request{
		Input: []Part{Text("diff --git a/README.md b/README.md\n-Teh quick brown fox\n+The quick brown fox\n")},
		Questions: map[string]Question{
			"typo_fix": NewYesNo("Does this diff only fix a typo?"),
			"area":     NewChoice("What does the diff change?", map[string]string{"docs": "Documentation.", "code": "Program code."}),
			"ease": NewScore("How hard is this diff to review?",
				"Easy: small, mechanical changes", "Medium: needs a careful read", "Hard: subtle or risky changes"),
		},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	yes, err := resp.Answer("typo_fix", YesNo)
	if err != nil || yes.Yes < 0.5 {
		t.Errorf("typo_fix = %+v, %v", yes, err)
	}
	if area, err := resp.Answer("area", Choice); err != nil || area.Choice != "docs" {
		t.Errorf("area = %+v, %v", area, err)
	}
	ease, err := resp.Answer("ease", Score)
	if level, ok := ease.Level(); err != nil || !ok || level != 0 {
		t.Errorf("ease = %+v, %v", ease, err)
	}
	t.Logf("usage: %+v", resp.Usage)
}
