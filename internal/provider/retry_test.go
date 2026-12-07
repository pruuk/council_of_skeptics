package provider

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

type stubRetryInner struct {
	name     string
	caps     Capabilities
	invokeFn func(ctx context.Context, req InvokeRequest) (InvokeResponse, error)
}

func (s *stubRetryInner) Name() string               { return s.name }
func (s *stubRetryInner) Capabilities() Capabilities { return s.caps }
func (s *stubRetryInner) Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error) {
	return s.invokeFn(ctx, req)
}

func TestNewRetryProvider_Validation(t *testing.T) {
	inner := NewMockProvider(MockConfig{})

	invalid := []struct {
		name  string
		inner Provider
		cfg   RetryConfig
	}{
		{"nil_inner", nil, RetryConfig{MaxRetries: 1, InitialBackoff: time.Second, MaxBackoff: time.Second}},
		{"negative_max_retries", inner, RetryConfig{MaxRetries: -1, InitialBackoff: time.Second, MaxBackoff: time.Second}},
		{"max_retries_gt_10", inner, RetryConfig{MaxRetries: 11, InitialBackoff: time.Second, MaxBackoff: time.Second}},
		{"zero_initial_backoff", inner, RetryConfig{MaxRetries: 1, InitialBackoff: 0, MaxBackoff: time.Second}},
		{"negative_initial_backoff", inner, RetryConfig{MaxRetries: 1, InitialBackoff: -time.Second, MaxBackoff: time.Second}},
		{"max_lt_initial", inner, RetryConfig{MaxRetries: 1, InitialBackoff: 5 * time.Second, MaxBackoff: 2 * time.Second}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewRetryProvider(tc.inner, tc.cfg)
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("expected secerr.ErrValidation for %s, got: %v", tc.name, err)
			}
		})
	}

	t.Run("explicit_zero_max_retries_preserved", func(t *testing.T) {
		var calls atomic.Int32
		rp, err := NewRetryProvider(&stubRetryInner{
			name: "stub",
			caps: Capabilities{SupportsReadOnlyTools: true},
			invokeFn: func(context.Context, InvokeRequest) (InvokeResponse, error) {
				calls.Add(1)
				return InvokeResponse{}, fmt.Errorf("%w: 429", ErrRateLimited)
			},
		}, RetryConfig{
			MaxRetries:     0,
			InitialBackoff: time.Millisecond,
			MaxBackoff:     time.Second,
		})
		if err != nil {
			t.Fatalf("NewRetryProvider(MaxRetries: 0): %v", err)
		}
		if rp.Name() != "stub" || !rp.Capabilities().SupportsReadOnlyTools {
			t.Fatalf("metadata not preserved: name=%q caps=%+v", rp.Name(), rp.Capabilities())
		}
		_, err = rp.Invoke(context.Background(), InvokeRequest{})
		if !errors.Is(err, ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited, got: %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("expected exactly 1 attempt with MaxRetries=0, got %d", calls.Load())
		}
	})
}

func TestRetryProvider_RetriesTransientAndInvokesObserver(t *testing.T) {
	var attempts atomic.Int32
	var observed []int
	var sleepDelays []time.Duration

	inner := &stubRetryInner{
		name: "gemini",
		invokeFn: func(context.Context, InvokeRequest) (InvokeResponse, error) {
			n := attempts.Add(1)
			switch n {
			case 1:
				return InvokeResponse{}, fmt.Errorf("%w: 429", ErrRateLimited)
			case 2:
				return InvokeResponse{}, fmt.Errorf("%w: 503", ErrUnavailable)
			default:
				return InvokeResponse{Content: `{"ok":true}`, Provider: "gemini"}, nil
			}
		},
	}

	rp, err := NewRetryProvider(inner, RetryConfig{
		MaxRetries:     3,
		InitialBackoff: 100 * time.Millisecond,
		MaxBackoff:     500 * time.Millisecond,
		OnRetry: func(attempt, maxRetries int, delay time.Duration, err error) {
			if maxRetries != 3 {
				t.Errorf("maxRetries = %d, want 3", maxRetries)
			}
			observed = append(observed, attempt)
		},
		sleep: func(_ context.Context, d time.Duration) error {
			sleepDelays = append(sleepDelays, d)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewRetryProvider: %v", err)
	}

	resp, err := rp.Invoke(context.Background(), InvokeRequest{})
	if err != nil {
		t.Fatalf("Invoke failed: %v", err)
	}
	if resp.Content != `{"ok":true}` {
		t.Fatalf("Content = %q, want ok", resp.Content)
	}
	if attempts.Load() != 3 {
		t.Fatalf("attempts = %d, want 3", attempts.Load())
	}
	if len(observed) != 2 || observed[0] != 1 || observed[1] != 2 {
		t.Fatalf("observed attempts = %v, want [1 2]", observed)
	}
	if len(sleepDelays) != 2 {
		t.Fatalf("sleepDelays = %v, want 2 sleeps", sleepDelays)
	}
	// Attempt 1 delay in [50ms, 100ms], Attempt 2 delay in [100ms, 200ms]
	if sleepDelays[0] < 50*time.Millisecond || sleepDelays[0] > 100*time.Millisecond {
		t.Fatalf("sleepDelays[0] = %v, out of [50ms, 100ms]", sleepDelays[0])
	}
	if sleepDelays[1] < 100*time.Millisecond || sleepDelays[1] > 200*time.Millisecond {
		t.Fatalf("sleepDelays[1] = %v, out of [100ms, 200ms]", sleepDelays[1])
	}
}

func TestRetryProvider_FailsFastOnNonRetryableErrors(t *testing.T) {
	nonRetryable := []struct {
		name string
		err  error
	}{
		{"non_retryable_unavailable", markNonRetryable(fmt.Errorf("%w: missing bin", ErrUnavailable))},
		{"auth", fmt.Errorf("%w: 401", ErrAuth)},
		{"timeout", fmt.Errorf("%w: deadline", ErrTimeout)},
		{"validation", fmt.Errorf("%w: bad", secerr.ErrValidation)},
		{"isolation", fmt.Errorf("%w: no ws", secerr.ErrIsolation)},
		{"schema_validation", &SchemaValidationError{RawOutput: "bad", Cause: errors.New("mismatch")}},
	}

	for _, tc := range nonRetryable {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			rp, err := NewRetryProvider(&stubRetryInner{
				name: "stub",
				invokeFn: func(context.Context, InvokeRequest) (InvokeResponse, error) {
					attempts.Add(1)
					return InvokeResponse{}, tc.err
				},
			}, RetryConfig{
				MaxRetries:     3,
				InitialBackoff: time.Millisecond,
				MaxBackoff:     10 * time.Millisecond,
				sleep:          func(context.Context, time.Duration) error { return nil },
			})
			if err != nil {
				t.Fatalf("NewRetryProvider: %v", err)
			}
			_, err = rp.Invoke(context.Background(), InvokeRequest{})
			if err == nil {
				t.Fatal("expected error")
			}
			if attempts.Load() != 1 {
				t.Fatalf("%s: expected 1 attempt (fail fast), got %d", tc.name, attempts.Load())
			}
		})
	}
}

func TestRetryProvider_OverflowSafeBackoffAndHugeMaxBackoff(t *testing.T) {
	hugeMax := time.Duration(math.MaxInt64)
	var delays []time.Duration
	rp, err := NewRetryProvider(&stubRetryInner{
		name: "stub",
		invokeFn: func(context.Context, InvokeRequest) (InvokeResponse, error) {
			return InvokeResponse{}, fmt.Errorf("%w: 429", ErrRateLimited)
		},
	}, RetryConfig{
		MaxRetries:     10,
		InitialBackoff: hugeMax / 3,
		MaxBackoff:     hugeMax,
		sleep: func(_ context.Context, d time.Duration) error {
			delays = append(delays, d)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewRetryProvider: %v", err)
	}
	_, err = rp.Invoke(context.Background(), InvokeRequest{})
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited, got: %v", err)
	}
	if len(delays) != 10 {
		t.Fatalf("expected 10 sleeps, got %d", len(delays))
	}
	for i, d := range delays {
		if d < 0 || d > hugeMax {
			t.Fatalf("delay[%d] = %v overflowed or exceeded hugeMax", i, d)
		}
	}
}

func TestRetryProvider_AbortsSleepImmediatelyOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rp, err := NewRetryProvider(&stubRetryInner{
		name: "stub",
		invokeFn: func(context.Context, InvokeRequest) (InvokeResponse, error) {
			return InvokeResponse{}, fmt.Errorf("%w: 429", ErrRateLimited)
		},
	}, RetryConfig{
		MaxRetries:     3,
		InitialBackoff: 10 * time.Second,
		MaxBackoff:     30 * time.Second,
		OnRetry: func(int, int, time.Duration, error) {
			go func() {
				time.Sleep(20 * time.Millisecond)
				cancel()
			}()
		},
	})
	if err != nil {
		t.Fatalf("NewRetryProvider: %v", err)
	}

	start := time.Now()
	_, err = rp.Invoke(ctx, InvokeRequest{})
	elapsed := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("backoff sleep did not abort promptly on cancel (%v)", elapsed)
	}
}

func TestRetryProvider_ConcurrentSafe(t *testing.T) {
	rp, err := NewRetryProvider(&stubRetryInner{
		name: "stub",
		invokeFn: func(_ context.Context, req InvokeRequest) (InvokeResponse, error) {
			return InvokeResponse{Content: req.UserPrompt}, nil
		},
	}, RetryConfig{
		MaxRetries:     3,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRetryProvider: %v", err)
	}

	// Also exercise concurrent retries with shared jitter/backoff (deterministic per-request attempt count).
	var perReq sync.Map
	rpFlaky, err := NewRetryProvider(&stubRetryInner{
		name: "flaky",
		invokeFn: func(_ context.Context, req InvokeRequest) (InvokeResponse, error) {
			val, _ := perReq.LoadOrStore(req.UserPrompt, &atomic.Int32{})
			cnt := val.(*atomic.Int32).Add(1)
			if cnt <= 2 {
				return InvokeResponse{}, fmt.Errorf("%w: transient", ErrUnavailable)
			}
			return InvokeResponse{Content: req.UserPrompt}, nil
		},
	}, RetryConfig{
		MaxRetries:     3,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     4 * time.Millisecond,
		sleep:          func(context.Context, time.Duration) error { return nil },
	})
	if err != nil {
		t.Fatalf("NewRetryProvider(flaky): %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func(id int) {
			defer wg.Done()
			if _, err := rp.Invoke(context.Background(), InvokeRequest{UserPrompt: fmt.Sprintf("ok-%d", id)}); err != nil {
				t.Errorf("rp.Invoke(%d): %v", id, err)
			}
		}(i)
		go func(id int) {
			defer wg.Done()
			if _, err := rpFlaky.Invoke(context.Background(), InvokeRequest{UserPrompt: fmt.Sprintf("flaky-%d", id)}); err != nil {
				t.Errorf("rpFlaky.Invoke(%d): %v", id, err)
			}
		}(i)
	}
	wg.Wait()
}
