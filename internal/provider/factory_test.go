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
