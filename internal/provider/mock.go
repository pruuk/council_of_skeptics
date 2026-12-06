package provider

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// MockConfig configures MockProvider for offline tests and CI.
type MockConfig struct {
	SupportsReadOnlyTools bool
	Model                 string
	DefaultTimeout        time.Duration
	Response              string
	ResponseFunc          func(ctx context.Context, req InvokeRequest) (string, error)
	Err                   error
}

// MockProvider is a deterministic test/CI provider implementation.
type MockProvider struct {
	cfg MockConfig
}

var _ Provider = (*MockProvider)(nil)

// NewMockProvider creates a MockProvider with the given configuration.
func NewMockProvider(cfg MockConfig) *MockProvider {
	if cfg.Response == "" {
		cfg.Response = `{"status":"ok"}`
	}
	return &MockProvider{cfg: cfg}
}

func (m *MockProvider) Name() string {
	return "mock"
}

func (m *MockProvider) Capabilities() Capabilities {
	return Capabilities{
		SupportsReadOnlyTools: m.cfg.SupportsReadOnlyTools,
	}
}

func (m *MockProvider) Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error) {
	start := time.Now()
	if err := req.ToolPolicy.Validate(); err != nil {
		return InvokeResponse{}, err
	}

	ctx, cancel := effectiveDeadline(ctx, req.Timeout, m.cfg.DefaultTimeout)
	defer cancel()

	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return InvokeResponse{}, fmt.Errorf("%w: %v", ErrTimeout, err)
		}
		return InvokeResponse{}, err
	}

	if m.cfg.Err != nil {
		return InvokeResponse{}, m.cfg.Err
	}

	content := m.cfg.Response
	if m.cfg.ResponseFunc != nil {
		var err error
		content, err = m.cfg.ResponseFunc(ctx, req)
		if err != nil {
			return InvokeResponse{}, err
		}
	}

	if len(req.JSONSchema) > 0 {
		if err := ValidateJSON(req.JSONSchema, []byte(content)); err != nil {
			return InvokeResponse{}, err
		}
	}

	model := req.Model
	if model == "" {
		model = m.cfg.Model
	}

	return InvokeResponse{
		Content:   content,
		RawOutput: content,
		Provider:  m.Name(),
		Model:     model,
		Duration:  time.Since(start),
	}, nil
}
