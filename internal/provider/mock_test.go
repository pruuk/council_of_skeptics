package provider

import (
	"context"
	"errors"
	"testing"
)

func TestMockProvider_DeterministicAndCapabilities(t *testing.T) {
	schema := []byte(`{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`)

	m := NewMockProvider(MockConfig{
		SupportsReadOnlyTools: true,
		Response:              `{"status":"ok"}`,
	})
	if m.Name() != "mock" {
		t.Fatalf("Name() = %q, want mock", m.Name())
	}
	if !m.Capabilities().SupportsReadOnlyTools {
		t.Fatal("expected SupportsReadOnlyTools == true")
	}

	resp, err := m.Invoke(context.Background(), InvokeRequest{
		UserPrompt: "ping",
		JSONSchema: schema,
		ToolPolicy: ToolPolicyNone,
	})
	if err != nil {
		t.Fatalf("Invoke failed: %v", err)
	}
	if resp.Content != `{"status":"ok"}` {
		t.Fatalf("Content = %q, want %q", resp.Content, `{"status":"ok"}`)
	}
	if resp.Provider != "mock" {
		t.Fatalf("Provider = %q, want mock", resp.Provider)
	}
}

func TestMockProvider_InjectableSentinelErrors(t *testing.T) {
	sentinels := []error{
		ErrRateLimited,
		ErrAuth,
		ErrUnavailable,
		ErrTimeout,
		ErrSchemaValidation,
	}
	for _, want := range sentinels {
		m := NewMockProvider(MockConfig{Err: want})
		_, err := m.Invoke(context.Background(), InvokeRequest{
			UserPrompt: "ping",
			ToolPolicy: ToolPolicyNone,
		})
		if !errors.Is(err, want) {
			t.Fatalf("expected errors.Is(err, %v), got: %v", want, err)
		}
	}
}

func TestMockProvider_SchemaValidationFailure(t *testing.T) {
	schema := []byte(`{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`)
	m := NewMockProvider(MockConfig{Response: `{"wrong":"field"}`})
	_, err := m.Invoke(context.Background(), InvokeRequest{
		UserPrompt: "ping",
		JSONSchema: schema,
		ToolPolicy: ToolPolicyNone,
	})
	if !errors.Is(err, ErrSchemaValidation) {
		t.Fatalf("expected ErrSchemaValidation, got: %v", err)
	}
}
