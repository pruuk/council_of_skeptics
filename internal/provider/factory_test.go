package provider

import (
	"errors"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestFactory_NewAllProviders(t *testing.T) {
	t.Run("mock", func(t *testing.T) {
		p, err := New(ProviderConfig{
			Provider: "mock",
			Timeout:  10 * time.Second,
		})
		if err != nil {
			t.Fatalf("New(mock) failed: %v", err)
		}
		if p.Name() != "mock" {
			t.Fatalf("Name() = %q, want mock", p.Name())
		}
	})

	t.Run("ollama", func(t *testing.T) {
		p, err := New(ProviderConfig{
			Provider:   "ollama",
			Model:      "qwen3.5:9b",
			OllamaHost: "localhost:11434",
			Timeout:    30 * time.Second,
		})
		if err != nil {
			t.Fatalf("New(ollama) failed: %v", err)
		}
		if p.Name() != "ollama" {
			t.Fatalf("Name() = %q, want ollama", p.Name())
		}
		if p.Capabilities().SupportsReadOnlyTools {
			t.Fatal("ollama must report SupportsReadOnlyTools == false")
		}
	})

	t.Run("claude", func(t *testing.T) {
		p, err := New(ProviderConfig{
			Provider:     "claude",
			Model:        "claude-sonnet-4-6",
			ClaudeEffort: "high",
			Timeout:      3 * time.Minute,
		})
		if err != nil {
			t.Fatalf("New(claude) failed: %v", err)
		}
		if p.Name() != "claude" {
			t.Fatalf("Name() = %q, want claude", p.Name())
		}
		if !p.Capabilities().SupportsReadOnlyTools {
			t.Fatal("claude must report SupportsReadOnlyTools == true")
		}
	})

	t.Run("gemini", func(t *testing.T) {
		p, err := New(ProviderConfig{
			Provider:     "gemini",
			Model:        "gemini-2.5-pro",
			GeminiBinary: "gemini",
			Timeout:      3 * time.Minute,
		})
		if err != nil {
			t.Fatalf("New(gemini) failed: %v", err)
		}
		if p.Name() != "gemini" {
			t.Fatalf("Name() = %q, want gemini", p.Name())
		}
		if !p.Capabilities().SupportsReadOnlyTools {
			t.Fatal("gemini must report SupportsReadOnlyTools == true")
		}
	})

	t.Run("agy", func(t *testing.T) {
		p, err := New(ProviderConfig{
			Provider:  "agy",
			Model:     "gemini-4-neon-medium",
			AgyBinary: "agy",
			Timeout:   3 * time.Minute,
		})
		if err != nil {
			t.Fatalf("New(agy) failed: %v", err)
		}
		if p.Name() != "agy" {
			t.Fatalf("Name() = %q, want agy", p.Name())
		}
		if !p.Capabilities().SupportsReadOnlyTools {
			t.Fatal("agy must report SupportsReadOnlyTools == true")
		}
	})

	t.Run("cli", func(t *testing.T) {
		p, err := New(ProviderConfig{
			Provider: "cli",
			Model:    "gpt-5-codex",
			Timeout:  2 * time.Minute,
			CLI: &CustomCLIConfig{
				Binary:                "codex",
				Args:                  []string{"exec"},
				ModelFlag:             "--model",
				SupportsReadOnlyTools: true,
			},
		})
		if err != nil {
			t.Fatalf("New(cli) failed: %v", err)
		}
		if p.Name() != "cli" {
			t.Fatalf("Name() = %q, want cli", p.Name())
		}
		if !p.Capabilities().SupportsReadOnlyTools {
			t.Fatal("cli must report SupportsReadOnlyTools == true when configured")
		}
	})

	t.Run("cli_nil_config_rejected", func(t *testing.T) {
		_, err := New(ProviderConfig{Provider: "cli"})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation for cli with nil CLI config, got: %v", err)
		}
	})

	t.Run("cli_invalid_config_rejected", func(t *testing.T) {
		_, err := New(ProviderConfig{
			Provider: "cli",
			CLI:      &CustomCLIConfig{Binary: ""},
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation for invalid cli config, got: %v", err)
		}
	})

	t.Run("unknown", func(t *testing.T) {
		_, err := New(ProviderConfig{Provider: "bogus"})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation for unknown provider, got: %v", err)
		}
	})
}

func TestToolPolicy_Validate(t *testing.T) {
	if err := ToolPolicyNone.Validate(); err != nil {
		t.Fatalf("ToolPolicyNone should be valid: %v", err)
	}
	if err := ToolPolicyReadOnly.Validate(); err != nil {
		t.Fatalf("ToolPolicyReadOnly should be valid: %v", err)
	}
	if err := ToolPolicy("write").Validate(); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("invalid tool policy should return secerr.ErrValidation, got: %v", err)
	}
}
