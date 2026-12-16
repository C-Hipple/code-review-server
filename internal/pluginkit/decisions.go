package pluginkit

import (
	"crs/decisions"
	"errors"
	"fmt"
	"os"
	"strings"
)

// The decisions API a plugin asks. The server sets DecisionsProviderEnv for
// every plugin to the provider it asks itself (its [AI] table's when that has
// a decisions API, else Gemini's), whatever LLM the plugin's own Provider
// picks; DecisionsModelEnv, which the server leaves to its environment, names
// a decisions model other than the provider's default.
const (
	DecisionsProviderEnv = "CRS_DECISIONS_PROVIDER"
	DecisionsModelEnv    = "CRS_DECISIONS_MODEL"
)

// DecisionsFromEnv builds the client for the decisions API the server is
// configured to ask, named in DecisionsProviderEnv (and DecisionsModelEnv),
// with the provider's API key from the environment. A decision plugin asks it
// typed questions about the PR (see the decisions package) rather than
// prompting a Model and parsing the reply:
//
//	client, err := pluginkit.DecisionsFromEnv()
//	...
//	resp, err := client.Decide(ctx, decisions.Request{
//		Input:     []decisions.Part{decisions.Text(diff)},
//		Questions: map[string]decisions.Question{"touches_auth": decisions.NewYesNo("Does this diff change authentication or authorization?")},
//	})
//	answer, err := resp.Answer("touches_auth", decisions.YesNo) // fails closed
//
// An agentic plugin can ask it about what its Agent found, too: the report
// is the input, and the answer a calibrated probability rather than prose.
//
// Run without the server's DecisionsProviderEnv — by hand, or by an older
// server — it asks the plugin's own provider (ProviderEnv) instead, Gemini's
// when that names none; Gemini's decisions model is pinned there, as its
// generative model is, since ModelEnv names an OpenRouter model. Its error is
// a sentence to show the user.
func DecisionsFromEnv() (decisions.Client, error) {
	model := strings.TrimSpace(os.Getenv(DecisionsModelEnv))
	if provider := strings.TrimSpace(os.Getenv(DecisionsProviderEnv)); provider != "" {
		return newDecisions(provider, model, DecisionsProviderEnv+" ")
	}
	provider := strings.TrimSpace(os.Getenv(ProviderEnv))
	if provider == "" {
		provider = ProviderGemini
	}
	if model == "" && provider != ProviderGemini {
		model = os.Getenv(ModelEnv)
	}
	return newDecisions(provider, model, ProviderEnv+" ")
}

// NewDecisions builds the client for a decisions API a plugin picks for
// itself, over the one the server configured (DecisionsFromEnv): provider is
// one of decisions.Providers(), and an empty model is its default
// (gemini-decision-1 on Gemini). The API key comes from the environment. Its
// error is a sentence to show the user.
func NewDecisions(provider, model string) (decisions.Client, error) {
	return newDecisions(strings.TrimSpace(provider), strings.TrimSpace(model), "provider ")
}

// newDecisions builds the client, its errors naming the provider as from
// says it was chosen.
func newDecisions(provider, model, from string) (decisions.Client, error) {
	client, err := decisions.New(provider, model)
	var missing *decisions.MissingKeyError
	switch {
	case errors.As(err, &missing):
		return nil, errors.New(missing.Env + " environment variable not set")
	case errors.Is(err, decisions.ErrUnsupportedProvider):
		return nil, fmt.Errorf("%s%q has no decisions API (decisions run on: %s)",
			from, provider, strings.Join(decisions.Providers(), ", "))
	case err != nil:
		return nil, err
	}
	return client, nil
}
