package pluginkit

import (
	"crs/decisions"
	"testing"
)

func TestDecisionsFromEnv(t *testing.T) {
	t.Setenv(DecisionsProviderEnv, "")
	t.Setenv(DecisionsModelEnv, "")
	t.Run("the server's decisions API, whatever the plugin's provider", func(t *testing.T) {
		t.Setenv(DecisionsProviderEnv, "gemini")
		t.Setenv(ProviderEnv, ProviderOpenRouter)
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
	t.Run("a decisions model named", func(t *testing.T) {
		t.Setenv(DecisionsProviderEnv, "gemini")
		t.Setenv(DecisionsModelEnv, "gemini-decision-2")
		t.Setenv("GEMINI_API_KEY", "test-key")
		client, err := DecisionsFromEnv()
		if err != nil || client.Model() != "gemini-decision-2" {
			t.Fatalf("DecisionsFromEnv = %v, %v", client, err)
		}
	})
	t.Run("the server names a provider without a decisions API", func(t *testing.T) {
		t.Setenv(DecisionsProviderEnv, "openrouter")
		if _, err := DecisionsFromEnv(); err == nil || err.Error() != `CRS_DECISIONS_PROVIDER "openrouter" has no decisions API (decisions run on: gemini)` {
			t.Errorf("err = %v", err)
		}
	})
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

func TestNewDecisions(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "test-key")
	client, err := NewDecisions(" gemini ", "")
	if err != nil || client.Provider() != decisions.ProviderGemini || client.Model() != decisions.GeminiDefaultModel {
		t.Fatalf("NewDecisions = %v, %v", client, err)
	}
	if _, err := NewDecisions("command", ""); err == nil || err.Error() != `provider "command" has no decisions API (decisions run on: gemini)` {
		t.Errorf("err = %v", err)
	}
	t.Setenv("GEMINI_API_KEY", "")
	if _, err := NewDecisions("gemini", ""); err == nil || err.Error() != "GEMINI_API_KEY environment variable not set" {
		t.Errorf("err = %v", err)
	}
}
