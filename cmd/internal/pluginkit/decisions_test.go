package pluginkit

import (
	"crs/decisions"
	"testing"
)

func TestDecisionsFromEnv(t *testing.T) {
	t.Run("gemini by default, its model pinned", func(t *testing.T) {
		t.Setenv(ProviderEnv, "")
		t.Setenv(ModelEnv, "anthropic/claude-sonnet-4.5")
		t.Setenv("GEMINI_API_KEY", "test-key")
		client, err := DecisionsFromEnv()
		if err != nil {
			t.Fatalf("DecisionsFromEnv: %v", err)
		}
		if client.Provider() != decisions.ProviderGemini || client.Model() != decisions.GeminiDefaultModel {
			t.Errorf("client = %s (%s)", client.Provider(), client.Model())
		}
	})
	t.Run("missing key", func(t *testing.T) {
		t.Setenv(ProviderEnv, ProviderGemini)
		t.Setenv("GEMINI_API_KEY", "")
		if _, err := DecisionsFromEnv(); err == nil || err.Error() != "GEMINI_API_KEY environment variable not set" {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("provider without a decisions API", func(t *testing.T) {
		t.Setenv(ProviderEnv, ProviderOpenRouter)
		t.Setenv(ModelEnv, "typesafe/jev-1.14")
		_, err := DecisionsFromEnv()
		if err == nil || err.Error() != `CRS_LLM_PROVIDER "openrouter" has no decisions API (decisions run on: gemini)` {
			t.Errorf("err = %v", err)
		}
	})
}
