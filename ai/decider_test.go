package ai

import (
	"context"
	"crs/config"
	"crs/decisions"
	"crs/llm"
	"errors"
	"testing"
)

// scriptedDecider answers each Decide with the next of answers (or err),
// recording the requests.
type scriptedDecider struct {
	t        *testing.T
	answers  []*decisions.Response
	err      error
	requests []decisions.Request
}

func (d *scriptedDecider) Name() string  { return "fake-decisions" }
func (d *scriptedDecider) Model() string { return "fake-decision-model" }
func (d *scriptedDecider) Decide(_ context.Context, req decisions.Request) (*decisions.Response, error) {
	d.requests = append(d.requests, req)
	if d.err != nil {
		return nil, d.err
	}
	if len(d.answers) == 0 {
		d.t.Fatalf("unexpected decisions call #%d", len(d.requests))
	}
	resp := d.answers[0]
	d.answers = d.answers[1:]
	return resp, nil
}

// noDecisions is a decider whose provider has no decisions API, as
// NewDecider builds for the command provider.
func noDecisions() Decider {
	return &lazyDecider{build: func() (Decider, error) {
		return NewDecider(config.AIProviderChoice{Provider: config.AIProviderCommand})
	}}
}

func TestNewDecider(t *testing.T) {
	for _, provider := range []string{config.AIProviderCommand, config.AIProviderOpenRouter} {
		_, err := NewDecider(config.AIProviderChoice{Provider: provider, Command: "claude -p", Model: "openai/gpt-5"})
		wantStage(t, err, llm.StageClientInit)
		if !errors.Is(err, decisions.ErrUnsupportedProvider) {
			t.Errorf("%s: %v should say the provider has no decisions API", provider, err)
		}
	}

	t.Setenv("GEMINI_API_KEY", "")
	_, err := NewDecider(config.AIProviderChoice{Provider: config.AIProviderGemini})
	wantStage(t, err, llm.StageClientInit)
	if errors.Is(err, decisions.ErrUnsupportedProvider) || err.Error() != "GEMINI_API_KEY not set" {
		t.Errorf("a missing key is not a missing API: %v", err)
	}

	t.Setenv("GEMINI_API_KEY", "test-key")
	d, err := NewDecider(config.AIProviderChoice{Provider: config.AIProviderGemini, Model: "anthropic/claude-sonnet-4.5"})
	if err != nil {
		t.Fatalf("NewDecider(gemini): %v", err)
	}
	if d.Name() != "gemini" || d.Model() != "gemini-decision-1" {
		t.Errorf("decider = %s (%s); a generative Model must not reach the decisions model", d.Name(), d.Model())
	}
}

// failingClient is a decisions.Client failing every call with err.
type failingClient struct{ err error }

func (failingClient) Provider() string { return "fake" }
func (failingClient) Model() string    { return "fake-model" }
func (c failingClient) Decide(context.Context, decisions.Request) (*decisions.Response, error) {
	return nil, c.err
}

func TestClientDeciderAttributesFailures(t *testing.T) {
	tests := []struct {
		name  string
		err   error
		stage string
	}{
		{"invalid request", decisions.ErrInvalidRequest, StageFeature},
		{"api error", &decisions.APIError{Provider: "gemini", StatusCode: 429, Message: "quota"}, llm.StageHTTPStatus},
		{"blocked", &decisions.BlockedError{Reason: "safety"}, llm.StageEmptyResponse},
		{"decode", decisions.ErrDecode, llm.StageDecode},
		{"transport", errors.New("connection refused"), llm.StageRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := (&clientDecider{client: failingClient{tt.err}}).Decide(context.Background(), decisions.Request{})
			wantStage(t, err, tt.stage)
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (&clientDecider{client: failingClient{context.Canceled}}).Decide(ctx, decisions.Request{})
	wantStage(t, err, llm.StageTimeout)
}

func TestLazyDeciderBuildsOnFirstUseAndCounts(t *testing.T) {
	builds := 0
	fake := &scriptedDecider{t: t, answers: []*decisions.Response{
		{Usage: decisions.Usage{InputTokens: 100}},
		{Usage: decisions.Usage{InputTokens: 24}},
	}}
	d := &lazyDecider{build: func() (Decider, error) { builds++; return fake, nil }}
	if d.Name() != "" || builds != 0 {
		t.Fatal("naming the decider must not build it")
	}
	for range 2 {
		if _, err := d.Decide(context.Background(), decisions.Request{}); err != nil {
			t.Fatal(err)
		}
	}
	if builds != 1 || d.calls != 2 || d.inputTokens != 124 || d.Name() != "fake-decisions" {
		t.Errorf("builds %d, calls %d, tokens %d, name %q", builds, d.calls, d.inputTokens, d.Name())
	}
}
