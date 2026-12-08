package decisions

import (
	"errors"
	"strings"
	"testing"
)

func validRequest() Request {
	return Request{
		Input: []Part{Text("Export fails in Safari but works in Chrome.")},
		Questions: map[string]Question{
			"is_bug": NewYesNo("Is this a bug report?"),
			"team":   NewChoice("Which team owns it?", map[string]string{"web": "The browser app.", "api": ""}),
			"severity": NewScore("How severe is it?",
				"Cosmetic", "Workaround available", "Fully blocked"),
		},
	}
}

func TestValidateAcceptsAWellFormedRequest(t *testing.T) {
	if err := validRequest().Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	req := validRequest()
	req.Input = []Part{Text("A screenshot:\n"), File("image/png", []byte{1, 2, 3}), FileURI("application/pdf", "https://example.com/a.pdf")}
	if err := req.Validate(); err != nil {
		t.Fatalf("Validate with files: %v", err)
	}
}

func TestValidateRejects(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Request)
		want   string
	}{
		{"no input", func(r *Request) { r.Input = nil }, "the input is empty"},
		{"blank text", func(r *Request) { r.Input = []Part{Text("  \n")} }, "the input is empty"},
		{"file without a type", func(r *Request) { r.Input = []Part{{Data: []byte{1}}} }, "has no MIME type"},
		{"file with data and a URI", func(r *Request) {
			r.Input = []Part{{MIMEType: "image/png", Data: []byte{1}, URI: "https://example.com/a.png"}}
		}, "either data or a URI"},
		{"file with neither", func(r *Request) { r.Input = []Part{{MIMEType: "image/png"}} }, "either data or a URI"},
		{"no questions", func(r *Request) { r.Questions = nil }, "no questions"},
		{"bad key", func(r *Request) { r.Questions["has space"] = NewYesNo("Is it?") }, `question key "has space"`},
		{"long key", func(r *Request) { r.Questions[strings.Repeat("k", 65)] = NewYesNo("Is it?") }, "question key"},
		{"no instructions", func(r *Request) { r.Questions["is_bug"] = NewYesNo(" ") }, `"is_bug" has no instructions`},
		{"unknown type", func(r *Request) { r.Questions["x"] = Question{Type: "maybe", Instructions: "?"} }, `unknown type "maybe"`},
		{"one option", func(r *Request) { r.Questions["team"] = NewChoice("Which?", map[string]string{"web": ""}) }, "has 1 options"},
		{"padded option", func(r *Request) {
			r.Questions["team"] = NewChoice("Which?", map[string]string{" web": "", "api": ""})
		}, `option " web"`},
		{"one level", func(r *Request) { r.Questions["severity"] = NewScore("How?", "only") }, "has 1 levels"},
		{"empty level", func(r *Request) { r.Questions["severity"] = NewScore("How?", "low", " ") }, "level 1 is empty"},
		{"levels on a choice", func(r *Request) {
			q := NewChoice("Which?", map[string]string{"a": "", "b": ""})
			q.Levels = []string{"x", "y"}
			r.Questions["team"] = q
		}, "only a score question takes levels"},
		{"descriptions on a score", func(r *Request) {
			q := NewScore("How?", "low", "high")
			q.TrueDescription = "yes"
			r.Questions["severity"] = q
		}, "only a yes/no question takes true and false descriptions"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := validRequest()
			tt.mutate(&req)
			err := req.Validate()
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("Validate = %v, want ErrInvalidRequest", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q doesn't mention %q", err, tt.want)
			}
		})
	}
}

func TestAnswerFailsClosed(t *testing.T) {
	resp := &Response{Answers: map[string]Answer{
		"is_bug":  {Type: YesNo, Yes: 0.9, Confidence: 0.9},
		"refused": {Type: Refusal},
		"team":    {Type: Choice, Choice: "web"},
	}}
	if a, err := resp.Answer("is_bug", YesNo); err != nil || a.Yes != 0.9 {
		t.Fatalf("Answer(is_bug) = %+v, %v", a, err)
	}
	for _, tc := range []struct {
		key  string
		want QuestionType
		msg  string
	}{
		{"missing", YesNo, "missing from the response"},
		{"refused", YesNo, "refused"},
		{"team", Score, "came back as a choice answer, not score"},
	} {
		_, err := resp.Answer(tc.key, tc.want)
		if !errors.Is(err, ErrNotAnswered) || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("Answer(%q) = %v, want ErrNotAnswered mentioning %q", tc.key, err, tc.msg)
		}
	}
	var none *Response
	if _, err := none.Answer("is_bug", YesNo); !errors.Is(err, ErrNotAnswered) {
		t.Errorf("a nil response answers nothing: %v", err)
	}
}

func TestLevel(t *testing.T) {
	tests := []struct {
		name   string
		answer Answer
		want   int
		ok     bool
	}{
		{"likeliest level", Answer{Type: Score, Score: 1.12, Probabilities: map[string]float64{"0": 0.03, "1": 0.83, "2": 0.15}}, 1, true},
		{"split between the ends", Answer{Type: Score, Score: 1.0, Probabilities: map[string]float64{"0": 0.5, "1": 0, "2": 0.5}}, 0, true},
		{"expected value past the likeliest", Answer{Type: Score, Score: 1.6, Probabilities: map[string]float64{"0": 0.1, "1": 0.2, "2": 0.7}}, 2, true},
		{"no probabilities", Answer{Type: Score, Score: 1.6}, 2, true},
		{"not a score", Answer{Type: YesNo, Yes: 0.4}, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.answer.Level()
			if got != tt.want || ok != tt.ok {
				t.Errorf("Level() = %d, %v; want %d, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestNewPicksTheDriver(t *testing.T) {
	t.Setenv(GeminiAPIKeyEnv, "test-key")
	c, err := New(ProviderGemini, "")
	if err != nil {
		t.Fatalf("New(gemini): %v", err)
	}
	if c.Provider() != ProviderGemini || c.Model() != GeminiDefaultModel {
		t.Errorf("client = %s/%s", c.Provider(), c.Model())
	}
	if c, _ := New(ProviderGemini, "gemini-decision-2"); c.Model() != "gemini-decision-2" {
		t.Errorf("a named model is asked for: %s", c.Model())
	}

	for _, provider := range []string{ProviderOpenRouter, "command", ""} {
		if _, err := New(provider, ""); !errors.Is(err, ErrUnsupportedProvider) {
			t.Errorf("New(%q) = %v, want ErrUnsupportedProvider", provider, err)
		}
		if Supports(provider) {
			t.Errorf("Supports(%q)", provider)
		}
	}
	if !Supports(ProviderGemini) || strings.Join(Providers(), ",") != ProviderGemini {
		t.Errorf("providers = %v", Providers())
	}

	t.Setenv(GeminiAPIKeyEnv, "")
	_, err = New(ProviderGemini, "")
	if !errors.Is(err, ErrNoAPIKey) || err.Error() != "GEMINI_API_KEY not set" {
		t.Errorf("New without a key = %v", err)
	}
}
