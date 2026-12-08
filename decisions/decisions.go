// Package decisions asks a decisions API typed questions about one input and
// reads back calibrated answers: the probability that a yes/no question holds,
// the option a choice question picks with the probability of every option, or
// where an input sits on a scale of ordered levels. A decisions model writes no
// text, so there is nothing to prompt-engineer into a shape and nothing to
// parse: code branches on the numbers.
//
// The request and answer types here are the package's own, not any
// provider's, and a Client speaks one provider's API. Gemini's (gemini.go,
// Gemini Decision 1) is the first; another provider — OpenRouter's
// /api/alpha/decisions, say — is a driver translating the same Request and
// Response, plus an entry in drivers.
//
// Like the openrouter package, it imports nothing else from the module, so the
// server's AI features (through ai.Decider) and plugin binaries (through
// cmd/internal/pluginkit) share it without a plugin linking the server's config
// and database.
package decisions

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Providers with a decisions driver. ProviderOpenRouter is named so callers
// can say which provider they asked for, but has no driver yet: New returns
// ErrUnsupportedProvider for it.
const (
	ProviderGemini     = "gemini"
	ProviderOpenRouter = "openrouter"
)

// Client asks one provider's decisions API.
type Client interface {
	// Provider names the API, e.g. "gemini".
	Provider() string
	// Model names the decisions model that answers, e.g. "gemini-decision-1".
	Model() string
	// Decide sends the request and returns the answers. The request is checked
	// first (Request.Validate, plus whatever the provider can't answer), so an
	// invalid one fails with ErrInvalidRequest before anything is sent.
	Decide(ctx context.Context, req Request) (*Response, error)
}

// drivers builds a Client per provider. model may be empty for the provider's
// default; the API key comes from the environment.
var drivers = map[string]func(model string) (Client, error){
	ProviderGemini: func(model string) (Client, error) { return NewGemini(model) },
}

// New builds the client for provider, asking for model (empty for the
// provider's default), with the provider's API key from the environment. A
// provider without a decisions driver fails with ErrUnsupportedProvider, a
// missing key with ErrNoAPIKey.
func New(provider, model string) (Client, error) {
	build, ok := drivers[provider]
	if !ok {
		return nil, fmt.Errorf("%w: %q (supported: %s)", ErrUnsupportedProvider, provider, strings.Join(Providers(), ", "))
	}
	return build(model)
}

// Supports reports whether provider has a decisions driver.
func Supports(provider string) bool {
	_, ok := drivers[provider]
	return ok
}

// Providers lists the providers with a decisions driver, sorted.
func Providers() []string {
	names := make([]string, 0, len(drivers))
	for name := range drivers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

var (
	// ErrUnsupportedProvider means the provider has no decisions driver.
	ErrUnsupportedProvider = errors.New("no decisions API for this provider")
	// ErrNoAPIKey means the provider's API key is not in the environment (see
	// MissingKeyError).
	ErrNoAPIKey = errors.New("API key not set")
	// ErrInvalidRequest means the request breaks a rule of the API, or asks
	// the provider for something it can't answer. Nothing was sent.
	ErrInvalidRequest = errors.New("invalid decisions request")
	// ErrDecode wraps a response body that isn't the JSON the API sends.
	ErrDecode = errors.New("malformed decisions response")
	// ErrBlocked means the provider's input filters blocked the request, so no
	// question was answered (see BlockedError).
	ErrBlocked = errors.New("decisions input blocked")
	// ErrNotAnswered means a question has no usable answer: it is missing
	// from the response, was refused, or came back as another type (see
	// Response.Answer).
	ErrNotAnswered = errors.New("question not answered")
)

// MissingKeyError names the environment variable a provider's API key is
// missing from. It matches ErrNoAPIKey.
type MissingKeyError struct {
	Env string
}

func (e *MissingKeyError) Error() string        { return e.Env + " not set" }
func (e *MissingKeyError) Is(target error) bool { return target == ErrNoAPIKey }

// APIError is an error the provider answered with: a non-2xx status.
type APIError struct {
	Provider   string
	StatusCode int
	// Code is the provider's own error code when it gave one, e.g. Gemini's
	// "safety" for a request its input filters blocked.
	Code    string
	Message string
}

func (e *APIError) Error() string {
	code := ""
	if e.Code != "" {
		code = " (" + e.Code + ")"
	}
	return fmt.Sprintf("%s decisions request failed with status %d%s: %s", e.Provider, e.StatusCode, code, e.Message)
}

// BlockedError is a request the provider's input filters blocked in a
// successful response: no question was answered. It matches ErrBlocked.
type BlockedError struct {
	Reason  string
	Message string
}

func (e *BlockedError) Error() string {
	s := "the decisions input was blocked"
	if e.Reason != "" {
		s += " (" + e.Reason + ")"
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

func (e *BlockedError) Is(target error) bool { return target == ErrBlocked }

// QuestionType is the kind of answer a question asks for.
type QuestionType string

const (
	// YesNo asks whether a statement holds (the APIs call it "noul"). Its
	// answer is the probability of yes.
	YesNo QuestionType = "noul"
	// Choice picks one option from a fixed set. Its answer is the likeliest
	// option and the probability of each.
	Choice QuestionType = "choice"
	// Score places the input on a scale of ordered levels. Its answer is the
	// expected level and the probability of each.
	Score QuestionType = "score"
	// Box locates something in an image of the input. Not every provider
	// answers it; Gemini doesn't.
	Box QuestionType = "box"
)

// Refusal is the type of an answer the provider declined to give.
const Refusal QuestionType = "refusal"

// Question is one typed question about the request's input. Build one with
// NewYesNo, NewChoice, NewScore or NewBox.
type Question struct {
	Type QuestionType
	// Instructions is the question in full. The model never sees the
	// question's key, so it has to stand on its own.
	Instructions string

	// TrueDescription and FalseDescription optionally say what yes and no
	// mean, for a YesNo question.
	TrueDescription  string
	FalseDescription string
	// Options maps each option key of a Choice question to when it applies;
	// an empty description is fine when the key says it. Keys are what the
	// answer names. Providers may order options by key, so avoid keys that
	// only make sense in a position ("none_of_the_above").
	Options map[string]string
	// Levels are a Score question's levels, lowest first. The answer's levels
	// are their indexes.
	Levels []string
}

// NewYesNo is a yes/no question.
func NewYesNo(instructions string) Question {
	return Question{Type: YesNo, Instructions: instructions}
}

// NewChoice is a question picking one of options (key → when it applies).
func NewChoice(instructions string, options map[string]string) Question {
	return Question{Type: Choice, Instructions: instructions, Options: options}
}

// NewScore is a question placing the input on levels, lowest first.
func NewScore(instructions string, levels ...string) Question {
	return Question{Type: Score, Instructions: instructions, Levels: levels}
}

// NewBox is a question locating something in an image of the input.
func NewBox(instructions string) Question {
	return Question{Type: Box, Instructions: instructions}
}

// Part is one piece of the input every question is asked about: text, or a
// file (an image, audio, video or a PDF) given inline or by URI.
type Part struct {
	Text string

	// MIMEType is the file's real type, e.g. "image/png" or
	// "application/pdf"; generic types like application/octet-stream are
	// refused. Which types a provider takes varies.
	MIMEType string
	// Data is the file's bytes; URI where to fetch it from instead.
	Data []byte
	URI  string
}

// Text is a text part. Text parts are read in order with nothing between
// them, so end one with a newline when the next shouldn't run on.
func Text(s string) Part { return Part{Text: s} }

// File is a file part holding data.
func File(mimeType string, data []byte) Part { return Part{MIMEType: mimeType, Data: data} }

// FileURI is a file part the provider fetches from uri.
func FileURI(mimeType, uri string) Part { return Part{MIMEType: mimeType, URI: uri} }

// IsText reports whether the part is text rather than a file.
func (p Part) IsText() bool { return p.MIMEType == "" && p.Data == nil && p.URI == "" }

// Request is one decisions call: an input and the questions asked about it.
// Every question sees the whole input and none sees the others, so asking
// several in one call costs the input once.
type Request struct {
	Input     []Part
	Questions map[string]Question
}

// Limits every provider accepts, so a request Validate passes is one no
// driver refuses for its shape.
const (
	MaxQuestions   = 1000
	MaxOptions     = 255
	MaxLevels      = 255
	MaxOptionChars = 128
)

// questionKey is a key every provider accepts: Gemini allows exactly these,
// and OpenRouter's strictest models no more.
var questionKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Validate checks the request against the rules every provider shares. Its
// errors match ErrInvalidRequest and name the question at fault.
func (r Request) Validate() error {
	if len(r.Input) == 0 {
		return invalid("the input is empty")
	}
	empty := true
	for i, p := range r.Input {
		if p.IsText() {
			if strings.TrimSpace(p.Text) != "" {
				empty = false
			}
			continue
		}
		empty = false
		switch {
		case p.Text != "":
			return invalid("input part %d has both text and a file", i)
		case p.MIMEType == "":
			return invalid("input part %d has no MIME type", i)
		case (len(p.Data) == 0) == (p.URI == ""):
			return invalid("input part %d needs either data or a URI", i)
		}
	}
	if empty {
		return invalid("the input is empty")
	}
	if len(r.Questions) == 0 {
		return invalid("no questions")
	}
	if len(r.Questions) > MaxQuestions {
		return invalid("%d questions, at most %d", len(r.Questions), MaxQuestions)
	}
	for _, key := range sortedKeys(r.Questions) {
		if err := r.Questions[key].validate(key); err != nil {
			return err
		}
	}
	return nil
}

func (q Question) validate(key string) error {
	if !questionKey.MatchString(key) {
		return invalid("question key %q: use 1 to 64 letters, digits, '_' or '-'", key)
	}
	if strings.TrimSpace(q.Instructions) == "" {
		return invalid("question %q has no instructions", key)
	}
	switch q.Type {
	case YesNo, Box:
	case Choice:
		if len(q.Options) < 2 || len(q.Options) > MaxOptions {
			return invalid("choice question %q has %d options, needs 2 to %d", key, len(q.Options), MaxOptions)
		}
		for option := range q.Options {
			if option == "" || option != strings.TrimSpace(option) || len([]rune(option)) > MaxOptionChars {
				return invalid("choice question %q: option %q must be 1 to %d characters with no space at either end",
					key, option, MaxOptionChars)
			}
		}
	case Score:
		if len(q.Levels) < 2 || len(q.Levels) > MaxLevels {
			return invalid("score question %q has %d levels, needs 2 to %d", key, len(q.Levels), MaxLevels)
		}
		for i, level := range q.Levels {
			if strings.TrimSpace(level) == "" {
				return invalid("score question %q: level %d is empty", key, i)
			}
		}
	default:
		return invalid("question %q has unknown type %q", key, q.Type)
	}
	if q.Type != YesNo && (q.TrueDescription != "" || q.FalseDescription != "") {
		return invalid("question %q: only a yes/no question takes true and false descriptions", key)
	}
	if q.Type != Choice && q.Options != nil {
		return invalid("question %q: only a choice question takes options", key)
	}
	if q.Type != Score && q.Levels != nil {
		return invalid("question %q: only a score question takes levels", key)
	}
	return nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidRequest, fmt.Sprintf(format, args...))
}

// Response holds the answers to a request's questions, under the same keys.
type Response struct {
	Answers map[string]Answer
	// Provider and Model say what answered.
	Provider string
	Model    string
	Usage    Usage
}

// Usage is what a call cost, as far as the provider says.
type Usage struct {
	InputTokens  int
	OutputTokens int
	// Cost is in the provider's billing unit (OpenRouter's credits); 0 when the
	// provider doesn't say.
	Cost float64
}

// Answer is the answer to one question. Which fields mean something depends on
// Type, the question's type, or Refusal.
type Answer struct {
	Type QuestionType

	// Yes is the probability that a YesNo question's answer is yes.
	Yes float64
	// Choice is the option a Choice question picked: the likeliest.
	Choice string
	// Score is a Score question's expected level: the probability-weighted
	// mean of the level indexes, so it can fall between levels (see Level).
	Score float64
	// Probabilities maps each option of a Choice question, or each level index
	// of a Score question ("0", "1", ...), to its probability.
	Probabilities map[string]float64
	// Legend maps a Score question's level indexes to the levels' text.
	Legend map[string]string
	// Box is where a Box question's target is.
	Box *Rect
	// Confidence is the probability that the top answer is right: the
	// likeliest option's or level's, or max(Yes, 1-Yes).
	Confidence float64
}

// Rect is a box in an image, each edge as a fraction of the image's size from
// its top-left corner.
type Rect struct {
	Top    float64
	Bottom float64
	Left   float64
	Right  float64
}

// Answer returns the answer to the question under key when it is an answer of
// type want. A question missing from the response, refused, or answered as
// another type fails with ErrNotAnswered — never a default answer — so a
// decision that gates something fails closed.
func (r *Response) Answer(key string, want QuestionType) (Answer, error) {
	if r == nil {
		return Answer{}, fmt.Errorf("%w: %q: no response", ErrNotAnswered, key)
	}
	a, ok := r.Answers[key]
	switch {
	case !ok:
		return Answer{}, fmt.Errorf("%w: %q is missing from the response", ErrNotAnswered, key)
	case a.Type == Refusal:
		return Answer{}, fmt.Errorf("%w: the provider refused %q", ErrNotAnswered, key)
	case a.Type != want:
		return Answer{}, fmt.Errorf("%w: %q came back as a %s answer, not %s", ErrNotAnswered, key, a.Type, want)
	}
	return a, nil
}

// Level is the likeliest level of a Score answer, by index, and false when
// the answer carries none. The expected Score can sit between levels, or on
// one the input is unlikely to be at (an even split of 0 and 2 averages 1), so
// code that needs a discrete level reads this. A tie goes to the lower level;
// without probabilities, the Score rounded stands in.
func (a Answer) Level() (int, bool) {
	best, bestP := -1, -1.0
	for key, p := range a.Probabilities {
		i, err := strconv.Atoi(key)
		if err != nil || i < 0 {
			continue
		}
		if p > bestP || (p == bestP && i < best) {
			best, bestP = i, p
		}
	}
	if best >= 0 {
		return best, true
	}
	if a.Type == Score && !math.IsNaN(a.Score) && a.Score >= 0 {
		return int(math.Round(a.Score)), true
	}
	return 0, false
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
