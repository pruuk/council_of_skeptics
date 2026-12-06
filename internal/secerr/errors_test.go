package secerr_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestExitCode(t *testing.T) {
	t.Parallel()

	otherErr := errors.New("unexpected runtime failure")

	tests := []struct {
		name string
		err  error
		want int
	}{
		{
			name: "nil error",
			err:  nil,
			want: 0,
		},
		{
			name: "bare ErrInterrupted",
			err:  secerr.ErrInterrupted,
			want: 130,
		},
		{
			name: "bare ErrTrustBoundary",
			err:  secerr.ErrTrustBoundary,
			want: 3,
		},
		{
			name: "bare ErrIsolation",
			err:  secerr.ErrIsolation,
			want: 3,
		},
		{
			name: "bare ErrValidation",
			err:  secerr.ErrValidation,
			want: 2,
		},
		{
			name: "wrapped ErrInterrupted",
			err:  fmt.Errorf("signal received: %w", secerr.ErrInterrupted),
			want: 130,
		},
		{
			name: "double wrapped ErrTrustBoundary",
			err:  fmt.Errorf("outer: %w", fmt.Errorf("repo config: %w", secerr.ErrTrustBoundary)),
			want: 3,
		},
		{
			name: "wrapped ErrIsolation",
			err:  fmt.Errorf("symlink escape: %w", secerr.ErrIsolation),
			want: 3,
		},
		{
			name: "wrapped ErrValidation",
			err:  fmt.Errorf("invalid flag: %w", secerr.ErrValidation),
			want: 2,
		},
		{
			name: "generic runtime error",
			err:  otherErr,
			want: 1,
		},
		{
			name: "raw context.Canceled maps to 1 not 130",
			err:  context.Canceled,
			want: 1,
		},
		{
			name: "wrapped context.Canceled maps to 1 not 130",
			err:  fmt.Errorf("request aborted: %w", context.Canceled),
			want: 1,
		},
		{
			name: "raw context.DeadlineExceeded maps to 1",
			err:  context.DeadlineExceeded,
			want: 1,
		},
		// Explicit precedence: ErrInterrupted (130) > ErrTrustBoundary/ErrIsolation (3) > ErrValidation (2) > default (1)
		{
			name: "precedence ErrInterrupted over ErrTrustBoundary (interrupted first)",
			err:  errors.Join(secerr.ErrInterrupted, secerr.ErrTrustBoundary),
			want: 130,
		},
		{
			name: "precedence ErrInterrupted over ErrTrustBoundary (trust boundary first)",
			err:  errors.Join(secerr.ErrTrustBoundary, secerr.ErrInterrupted),
			want: 130,
		},
		{
			name: "precedence ErrInterrupted over ErrIsolation (isolation first)",
			err:  fmt.Errorf("%w: %w", secerr.ErrIsolation, secerr.ErrInterrupted),
			want: 130,
		},
		{
			name: "precedence ErrInterrupted over ErrValidation (validation first)",
			err:  errors.Join(secerr.ErrValidation, secerr.ErrInterrupted),
			want: 130,
		},
		{
			name: "precedence ErrTrustBoundary over ErrValidation (validation first)",
			err:  errors.Join(secerr.ErrValidation, secerr.ErrTrustBoundary),
			want: 3,
		},
		{
			name: "precedence ErrTrustBoundary over ErrValidation (trust boundary first)",
			err:  fmt.Errorf("%w: %w", secerr.ErrTrustBoundary, secerr.ErrValidation),
			want: 3,
		},
		{
			name: "precedence ErrIsolation over ErrValidation (validation first)",
			err:  errors.Join(secerr.ErrValidation, secerr.ErrIsolation),
			want: 3,
		},
		{
			name: "precedence ErrTrustBoundary over context.Canceled",
			err:  errors.Join(context.Canceled, secerr.ErrTrustBoundary),
			want: 3,
		},
		{
			name: "precedence ErrValidation over generic error",
			err:  errors.Join(otherErr, secerr.ErrValidation),
			want: 2,
		},
		{
			name: "precedence ErrValidation over context.Canceled",
			err:  errors.Join(context.Canceled, secerr.ErrValidation),
			want: 2,
		},
		{
			name: "precedence all sentinels combined",
			err:  errors.Join(otherErr, secerr.ErrValidation, secerr.ErrIsolation, secerr.ErrTrustBoundary, secerr.ErrInterrupted),
			want: 130,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := secerr.ExitCode(tc.err); got != tc.want {
				t.Fatalf("ExitCode(%v) = %d, want %d", tc.err, got, tc.want)
			}
		})
	}
}

func TestSentinelsDistinct(t *testing.T) {
	t.Parallel()

	sentinels := []error{
		secerr.ErrValidation,
		secerr.ErrTrustBoundary,
		secerr.ErrIsolation,
		secerr.ErrInterrupted,
	}

	for i, a := range sentinels {
		if a == nil {
			t.Fatalf("sentinel[%d] is nil", i)
		}
		for j, b := range sentinels {
			if i != j && errors.Is(a, b) {
				t.Errorf("sentinel %q unexpectedly matches %q", a, b)
			}
		}
	}
}
