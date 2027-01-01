package pluginkit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
)

// GeminiDefaultModel is the Gemini model a plugin calls unless its [[Plugins]]
// entry (ModelFromEnv) or the plugin itself (NewModel) names another.
const GeminiDefaultModel = "gemini-flash-latest"

const geminiModelsURL = "https://generativelanguage.googleapis.com/v1beta/models/"

// geminiEndpoint is the generateContent endpoint of GeminiDefaultModel.
var geminiEndpoint = geminiEndpointFor(GeminiDefaultModel)

// geminiEndpointFor is model's generateContent endpoint.
func geminiEndpointFor(model string) string {
	return geminiModelsURL + model + ":generateContent"
}

// geminiRequestTo builds a POST of body to a Gemini endpoint, carrying the key
// in a header rather than the URL: a failed request's error quotes its URL,
// and a plugin's error ends up in its output.
func geminiRequestTo(ctx context.Context, endpoint, apiKey string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)
	return req, nil
}

type geminiPart struct {
	Text string `json:"text"`
}

type geminiContent struct {
	Parts []geminiPart `json:"parts"`
}

// Schema is the subset of the OpenAPI schema dialect Gemini accepts as a
// response schema. JSONSchema renders it for OpenRouter.
type Schema struct {
	Type             string             `json:"type"`
	Description      string             `json:"description,omitempty"`
	Enum             []string           `json:"enum,omitempty"`
	Items            *Schema            `json:"items,omitempty"`
	Properties       map[string]*Schema `json:"properties,omitempty"`
	PropertyOrdering []string           `json:"propertyOrdering,omitempty"`
	Required         []string           `json:"required,omitempty"`
}

type geminiGenerationConfig struct {
	ResponseMimeType string  `json:"responseMimeType,omitempty"`
	ResponseSchema   *Schema `json:"responseSchema,omitempty"`
}

type geminiRequest struct {
	Contents         []geminiContent         `json:"contents"`
	GenerationConfig *geminiGenerationConfig `json:"generationConfig,omitempty"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
}

// AnnotationsSchema describes an annotations array constrained to the fields
// of Annotation, for a plugin asking Gemini for structured output.
func AnnotationsSchema(max int) *Schema {
	return &Schema{
		Type:        "ARRAY",
		Description: "Line-level remarks, at most " + strconv.Itoa(max) + ".",
		Items: &Schema{
			Type: "OBJECT",
			Properties: map[string]*Schema{
				"filename": {
					Type:        "STRING",
					Description: "Path of the annotated file, copied exactly from the diff.",
				},
				"line": {
					Type:        "INTEGER",
					Description: "Head-side line number shown beside the annotated line.",
				},
				"severity": {
					Type: "STRING",
					Enum: []string{SeverityInfo, SeverityWarning, SeverityError},
				},
				"content": {
					Type:        "STRING",
					Description: "One or two sentences about that line.",
				},
			},
			PropertyOrdering: []string{"filename", "line", "severity", "content"},
			Required:         []string{"filename", "line", "severity", "content"},
		},
	}
}

// generateGemini sends a prompt to the Gemini model at endpoint and returns the text of the first candidate. A non-nil schema asks for a
// JSON reply matching it.
func generateGemini(endpoint, apiKey, prompt string, schema *Schema) (string, error) {
	reqBody := geminiRequest{
		Contents: []geminiContent{
			{Parts: []geminiPart{{Text: prompt}}},
		},
	}
	if schema != nil {
		reqBody.GenerationConfig = &geminiGenerationConfig{
			ResponseMimeType: "application/json",
			ResponseSchema:   schema,
		}
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	req, err := geminiRequestTo(context.Background(), endpoint, apiKey, jsonData)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("API request failed with status %d: %s", resp.StatusCode, string(body))
	}

	var geminiResp geminiResponse
	if err := json.NewDecoder(resp.Body).Decode(&geminiResp); err != nil {
		return "", err
	}

	if len(geminiResp.Candidates) > 0 && len(geminiResp.Candidates[0].Content.Parts) > 0 {
		return geminiResp.Candidates[0].Content.Parts[0].Text, nil
	}

	return "", fmt.Errorf("no content in response")
}
