package decisions

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Gemini's Decisions API: POST /v1beta/decisions on the Generative Language
// API, answered by Gemini Decision 1. It answers YesNo, Choice and Score
// questions about text, images, audio, video and PDFs.
const (
	// GeminiAPIKeyEnv is the environment variable the API key is read from.
	GeminiAPIKeyEnv = "GEMINI_API_KEY"
	// GeminiDefaultModel is the model NewGemini asks for when none is named.
	GeminiDefaultModel = "gemini-decision-1"
	// GeminiBaseURL is the API's root.
	GeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	// GeminiTimeout bounds one HTTP call. A decision writes no text, so it is
	// quick; the input is what takes time, and a caller with a tighter
	// deadline passes it in the context.
	GeminiTimeout = 2 * time.Minute
)

// Gemini is the Client for Gemini's Decisions API.
type Gemini struct {
	APIKey string
	// ModelName is the decisions model asked for, e.g. "gemini-decision-1".
	ModelName string
	// BaseURL is the API's root; tests point it at a fake.
	BaseURL string
	HTTP    *http.Client
}

// NewGemini builds a client for model (GeminiDefaultModel when empty) with the
// key in GEMINI_API_KEY, failing with ErrNoAPIKey when it isn't set.
func NewGemini(model string) (*Gemini, error) {
	apiKey := strings.TrimSpace(os.Getenv(GeminiAPIKeyEnv))
	if apiKey == "" {
		return nil, &MissingKeyError{Env: GeminiAPIKeyEnv}
	}
	if model = strings.TrimSpace(model); model == "" {
		model = GeminiDefaultModel
	}
	return &Gemini{
		APIKey:    apiKey,
		ModelName: model,
		BaseURL:   GeminiBaseURL,
		HTTP:      &http.Client{Timeout: GeminiTimeout},
	}, nil
}

func (g *Gemini) Provider() string { return ProviderGemini }
func (g *Gemini) Model() string    { return g.ModelName }

// geminiRequest is the body of POST /decisions. Input is a string when the
// input is a single text part, else an array of content blocks.
type geminiRequest struct {
	Model     string                    `json:"model"`
	Input     any                       `json:"input"`
	Questions map[string]geminiQuestion `json:"questions"`
}

type geminiContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	URI      string `json:"uri,omitempty"`
	MIMEType string `json:"mime_type,omitempty"`
}

type geminiQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	// Criteria is a geminiYesNoCriteria, the options map or the levels.
	Criteria any `json:"criteria,omitempty"`
}

type geminiYesNoCriteria struct {
	TrueDescription  string `json:"true_description,omitempty"`
	FalseDescription string `json:"false_description,omitempty"`
}

type geminiResponse struct {
	Answers map[string]geminiAnswer `json:"answers"`
	Usage   struct {
		TotalInputTokens  int `json:"total_input_tokens"`
		TotalOutputTokens int `json:"total_output_tokens"`
	} `json:"usage"`
	PromptFeedback *struct {
		BlockReason        string `json:"block_reason"`
		BlockReasonMessage string `json:"block_reason_message"`
	} `json:"prompt_feedback"`
}

type geminiAnswer struct {
	Type          string             `json:"type"`
	Noul          float64            `json:"noul"`
	Choice        string             `json:"choice"`
	Score         float64            `json:"score"`
	Probabilities map[string]float64 `json:"probabilities"`
	Legend        map[string]string  `json:"legend"`
	Confidence    float64            `json:"confidence"`
}

// geminiErrorBody is an error reply. Decisions' own errors carry a string
// code ("safety", ...), Google's API errors a numeric one beside a status.
type geminiErrorBody struct {
	Error struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

// Decide sends the request to Gemini's Decisions API. Its failures match the
// package's errors: ErrInvalidRequest before sending, an *APIError for a
// non-2xx reply, ErrBlocked when the input filters stopped it, ErrDecode for a
// body that doesn't parse; anything else is the transport's, or the context's.
func (g *Gemini) Decide(ctx context.Context, req Request) (*Response, error) {
	body, err := g.encode(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(g.BaseURL, "/")+"/decisions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	// The key goes in a header rather than the URL: a failed request's error
	// quotes its URL, and errors end up in results and logs.
	httpReq.Header.Set("x-goog-api-key", g.APIKey)
	client := g.HTTP
	if client == nil {
		client = &http.Client{Timeout: GeminiTimeout}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, geminiAPIError(resp.StatusCode, data)
	}

	var decoded geminiResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecode, err)
	}
	if fb := decoded.PromptFeedback; fb != nil && fb.BlockReason != "" {
		return nil, &BlockedError{Reason: fb.BlockReason, Message: fb.BlockReasonMessage}
	}
	out := &Response{
		Answers:  make(map[string]Answer, len(decoded.Answers)),
		Provider: ProviderGemini,
		Model:    g.ModelName,
		Usage:    Usage{InputTokens: decoded.Usage.TotalInputTokens, OutputTokens: decoded.Usage.TotalOutputTokens},
	}
	for key, a := range decoded.Answers {
		out.Answers[key] = Answer{
			Type:          QuestionType(a.Type),
			Yes:           a.Noul,
			Choice:        a.Choice,
			Score:         a.Score,
			Probabilities: a.Probabilities,
			Legend:        a.Legend,
			Confidence:    a.Confidence,
		}
	}
	return out, nil
}

// encode validates the request and renders it as Gemini's JSON.
func (g *Gemini) encode(req Request) ([]byte, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	body := geminiRequest{Model: g.ModelName, Questions: make(map[string]geminiQuestion, len(req.Questions))}
	if len(req.Input) == 1 && req.Input[0].IsText() {
		body.Input = req.Input[0].Text
	} else {
		blocks := make([]geminiContent, 0, len(req.Input))
		for i, p := range req.Input {
			if p.IsText() {
				blocks = append(blocks, geminiContent{Type: "text", Text: p.Text})
				continue
			}
			kind := geminiBlockType(p.MIMEType)
			if kind == "" {
				return nil, invalid("input part %d: Gemini takes no %q files (images, audio, video and PDFs only)", i, p.MIMEType)
			}
			block := geminiContent{Type: kind, URI: p.URI, MIMEType: p.MIMEType}
			if len(p.Data) > 0 {
				block.Data = base64.StdEncoding.EncodeToString(p.Data)
			}
			blocks = append(blocks, block)
		}
		body.Input = blocks
	}
	for key, q := range req.Questions {
		gq := geminiQuestion{Type: string(q.Type), Instructions: q.Instructions}
		switch q.Type {
		case YesNo:
			if q.TrueDescription != "" || q.FalseDescription != "" {
				gq.Criteria = geminiYesNoCriteria{TrueDescription: q.TrueDescription, FalseDescription: q.FalseDescription}
			}
		case Choice:
			gq.Criteria = q.Options
		case Score:
			gq.Criteria = q.Levels
		default:
			return nil, invalid("question %q: Gemini doesn't answer %s questions", key, q.Type)
		}
		body.Questions[key] = gq
	}
	return json.Marshal(body)
}

// geminiBlockType is the content block a file of mimeType goes in, or "" when
// Gemini takes none.
func geminiBlockType(mimeType string) string {
	mt := strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.HasPrefix(mt, "image/"):
		return "image"
	case strings.HasPrefix(mt, "audio/"):
		return "audio"
	case strings.HasPrefix(mt, "video/"):
		return "video"
	case mt == "application/pdf":
		return "document"
	}
	return ""
}

// geminiAPIError reads an error reply, falling back to the raw body (cut
// short) when it isn't the JSON the API sends.
func geminiAPIError(status int, body []byte) *APIError {
	e := &APIError{Provider: ProviderGemini, StatusCode: status}
	var parsed geminiErrorBody
	if json.Unmarshal(body, &parsed) == nil && parsed.Error.Message != "" {
		e.Message = parsed.Error.Message
		switch code := parsed.Error.Code.(type) {
		case string:
			e.Code = code
		default:
			e.Code = parsed.Error.Status
		}
		return e
	}
	msg := strings.TrimSpace(string(body))
	if len(msg) > 1000 {
		msg = msg[:1000] + "..."
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	e.Message = msg
	return e
}
