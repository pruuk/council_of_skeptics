// Package provider defines the pluggable LLM provider abstraction, JSON Schema
// validation helper, and concrete adapters (claude, gemini, agy, ollama, cli, mock)
// for Council of Skeptics.
package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const defaultMaxResponseBytes int64 = 8 << 20 // 8 MiB

// ToolPolicy controls whether a provider invocation may use read-only workspace
// exploration tools (CAR) or must run with zero tools (BAR).
type ToolPolicy string

const (
	// ToolPolicyNone disables all tools (BAR mode and inline-only invocations).
	ToolPolicyNone ToolPolicy = "none"
	// ToolPolicyReadOnly permits read-only exploration tools confined to WorkspaceDir (CAR mode).
	ToolPolicyReadOnly ToolPolicy = "read_only"
)

// Validate checks that ToolPolicy is a known policy value.
func (p ToolPolicy) Validate() error {
	switch p {
	case ToolPolicyNone, ToolPolicyReadOnly:
		return nil
	default:
		return fmt.Errorf("%w: invalid tool policy %q (must be %q or %q)", secerr.ErrValidation, p, ToolPolicyNone, ToolPolicyReadOnly)
	}
}

// Capabilities describes optional features supported by a Provider.
type Capabilities struct {
	// SupportsReadOnlyTools indicates whether the provider can inspect a staged
	// read-only workspace directly (e.g. Claude CLI in CAR mode).
	SupportsReadOnlyTools bool
}

// InvokeRequest is the canonical provider-agnostic invocation payload.
type InvokeRequest struct {
	SystemPrompt string
	UserPrompt   string
	JSONSchema   []byte
	ToolPolicy   ToolPolicy
	WorkspaceDir string
	Model        string
	Timeout      time.Duration
}

// InvokeResponse is the canonical provider-agnostic invocation result.
type InvokeResponse struct {
	Content   string
	RawOutput string
	Provider  string
	Model     string
	Duration  time.Duration
}

// Provider is the unified interface implemented by all LLM backends.
type Provider interface {
	Name() string
	Capabilities() Capabilities
	Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error)
}

// Typed sentinel errors for deterministic retry, repair, and CLI reporting.
var (
	ErrRateLimited      = errors.New("provider rate limited")
	ErrAuth             = errors.New("provider authentication error")
	ErrUnavailable      = errors.New("provider unavailable")
	ErrTimeout          = errors.New("provider timeout")
	ErrSchemaValidation = errors.New("schema validation failed")
)

type nonRetryableError struct {
	err error
}

func (e *nonRetryableError) Error() string {
	return e.err.Error()
}

func (e *nonRetryableError) Unwrap() error {
	return e.err
}

// markNonRetryable wraps a permanent local setup error (such as a missing
// binary, unrecognized shim, or Ollama HTTP 404 model-not-found) so it still
// matches errors.Is(err, ErrUnavailable) while failing IsRetryable(err).
func markNonRetryable(err error) error {
	if err == nil {
		return nil
	}
	return &nonRetryableError{err: err}
}

// IsRetryable reports whether err represents a transient provider failure that
// is safe to retry with backoff. Returns true ONLY for ErrRateLimited or
// retryable ErrUnavailable, and false for permanent local errors, auth,
// timeout, validation, isolation, schema, trust-boundary, or cancellation errors.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	var nr *nonRetryableError
	if errors.As(err, &nr) {
		return false
	}
	if errors.Is(err, ErrAuth) ||
		errors.Is(err, ErrTimeout) ||
		errors.Is(err, ErrSchemaValidation) ||
		errors.Is(err, secerr.ErrValidation) ||
		errors.Is(err, secerr.ErrIsolation) ||
		errors.Is(err, secerr.ErrTrustBoundary) ||
		errors.Is(err, secerr.ErrInterrupted) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return errors.Is(err, ErrRateLimited) || errors.Is(err, ErrUnavailable)
}

// SchemaValidationError reports a structured-output JSON or schema mismatch
// while preserving the full raw provider output for repair loops.
type SchemaValidationError struct {
	RawOutput string
	Cause     error
}

func (e *SchemaValidationError) Error() string {
	if e.Cause == nil {
		return ErrSchemaValidation.Error()
	}
	return fmt.Sprintf("%s: %v", ErrSchemaValidation.Error(), e.Cause)
}

// Is enables errors.Is(err, ErrSchemaValidation).
func (e *SchemaValidationError) Is(target error) bool {
	return target == ErrSchemaValidation
}

// Unwrap returns the underlying parse or schema validation cause.
func (e *SchemaValidationError) Unwrap() error {
	return e.Cause
}

// effectiveDeadline returns a derived context whose deadline is the earliest of
// ctx's existing deadline and reqTimeout (falling back to defaultTimeout when
// reqTimeout <= 0).
func effectiveDeadline(ctx context.Context, reqTimeout, defaultTimeout time.Duration) (context.Context, context.CancelFunc) {
	t := reqTimeout
	if t <= 0 {
		t = defaultTimeout
	}
	if t <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, t)
}
