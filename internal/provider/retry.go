package provider

import (
	"context"
	"fmt"
	randv2 "math/rand/v2"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// RetryObserver is invoked before sleeping for a retry attempt.
type RetryObserver func(attempt, maxRetries int, delay time.Duration, err error)

// RetryConfig configures RetryProvider backoff and retry limits.
type RetryConfig struct {
	MaxRetries     int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	OnRetry        RetryObserver

	// Unexported test seams.
	sleep  func(ctx context.Context, d time.Duration) error
	jitter func(delay time.Duration) time.Duration
}

// RetryProvider wraps a Provider with bounded jittered exponential backoff for
// transient retryable failures (ErrRateLimited and retryable ErrUnavailable).
type RetryProvider struct {
	inner          Provider
	maxRetries     int
	initialBackoff time.Duration
	maxBackoff     time.Duration
	onRetry        RetryObserver
	sleepFn        func(ctx context.Context, d time.Duration) error
	jitterFn       func(delay time.Duration) time.Duration
}

var _ Provider = (*RetryProvider)(nil)

// NewRetryProvider validates cfg and wraps inner in a RetryProvider.
func NewRetryProvider(inner Provider, cfg RetryConfig) (*RetryProvider, error) {
	if inner == nil {
		return nil, fmt.Errorf("%w: RetryProvider requires a non-nil inner Provider", secerr.ErrValidation)
	}
	if cfg.MaxRetries < 0 || cfg.MaxRetries > 10 {
		return nil, fmt.Errorf("%w: retry max_retries %d out of valid range [0, 10]", secerr.ErrValidation, cfg.MaxRetries)
	}
	if cfg.InitialBackoff <= 0 {
		return nil, fmt.Errorf("%w: retry initial_backoff must be > 0, got %v", secerr.ErrValidation, cfg.InitialBackoff)
	}
	if cfg.MaxBackoff < cfg.InitialBackoff {
		return nil, fmt.Errorf("%w: retry max_backoff (%v) must be >= initial_backoff (%v)", secerr.ErrValidation, cfg.MaxBackoff, cfg.InitialBackoff)
	}

	sleepFn := cfg.sleep
	if sleepFn == nil {
		sleepFn = sleepWithContext
	}
	jitterFn := cfg.jitter
	if jitterFn == nil {
		jitterFn = equalJitter
	}

	return &RetryProvider{
		inner:          inner,
		maxRetries:     cfg.MaxRetries,
		initialBackoff: cfg.InitialBackoff,
		maxBackoff:     cfg.MaxBackoff,
		onRetry:        cfg.OnRetry,
		sleepFn:        sleepFn,
		jitterFn:       jitterFn,
	}, nil
}

func (p *RetryProvider) Name() string {
	return p.inner.Name()
}

func (p *RetryProvider) Capabilities() Capabilities {
	return p.inner.Capabilities()
}

func (p *RetryProvider) Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error) {
	delay := p.initialBackoff

	for attempt := 0; ; attempt++ {
		resp, err := p.inner.Invoke(ctx, req)
		if err == nil {
			return resp, nil
		}
		if attempt >= p.maxRetries || !IsRetryable(err) || ctx.Err() != nil {
			return InvokeResponse{}, err
		}

		wait := p.jitterFn(delay)
		if wait > p.maxBackoff {
			wait = p.maxBackoff
		}
		if wait < 0 {
			wait = 0
		}

		if p.onRetry != nil {
			p.onRetry(attempt+1, p.maxRetries, wait, err)
		}
		if sleepErr := p.sleepFn(ctx, wait); sleepErr != nil {
			return InvokeResponse{}, sleepErr
		}

		if delay >= p.maxBackoff/2 {
			delay = p.maxBackoff
		} else {
			delay *= 2
		}
	}
}

func equalJitter(delay time.Duration) time.Duration {
	if delay <= 0 {
		return 0
	}
	half := delay / 2
	span := int64(delay - half)
	if span <= 0 {
		return delay
	}
	return half + time.Duration(randv2.Int64N(span))
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
