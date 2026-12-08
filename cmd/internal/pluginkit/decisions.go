package pluginkit

import (
	"crs/decisions"
	"errors"
	"fmt"
	"os"
	"strings"
)

// DecisionsFromEnv builds the decisions client for the provider the server
// named in ProviderEnv — Gemini's Decisions API (gemini-decision-1) when it
// names none — with the provider's API key from the environment. A decision
// plugin asks it typed questions about the PR (see the decisions package)
// rather than prompting a Model and parsing the reply:
//
//	client, err := pluginkit.DecisionsFromEnv()
//	...
//	resp, err := client.Decide(ctx, decisions.Request{
//		Input:     []decisions.Part{decisions.Text(diff)},
//		Questions: map[string]decisions.Question{"touches_auth": decisions.NewYesNo("Does this diff change authentication or authorization?")},
//	})
//	answer, err := resp.Answer("touches_auth", decisions.YesNo) // fails closed
//
// Gemini's decisions model is pinned, as its generative model is: ModelEnv
// reaches only a provider whose decisions models are picked by name. Its
// error is a sentence to show the user.
func DecisionsFromEnv() (decisions.Client, error) {
	provider := strings.TrimSpace(os.Getenv(ProviderEnv))
	if provider == "" {
		provider = ProviderGemini
	}
	model := ""
	if provider != ProviderGemini {
		model = os.Getenv(ModelEnv)
	}
	client, err := decisions.New(provider, model)
	var missing *decisions.MissingKeyError
	switch {
	case errors.As(err, &missing):
		return nil, errors.New(missing.Env + " environment variable not set")
	case errors.Is(err, decisions.ErrUnsupportedProvider):
		return nil, fmt.Errorf("%s %q has no decisions API (decisions run on: %s)",
			ProviderEnv, provider, strings.Join(decisions.Providers(), ", "))
	case err != nil:
		return nil, err
	}
	return client, nil
}
