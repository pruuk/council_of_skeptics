package secerr_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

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
			name: "bare ErrFindingsThreshold",
			err:  secerr.ErrFindingsThreshold,
			want: 4,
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
			name: "wrapped ErrFindingsThreshold",
			err:  fmt.Errorf("fail-on high triggered: %w", secerr.ErrFindingsThreshold),
			want: 4,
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
		// Explicit precedence: ErrInterrupted (130) > ErrTrustBoundary/ErrIsolation (3) > ErrValidation (2) > ErrFindingsThreshold (4) > default (1)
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
			name: "precedence ErrInterrupted over ErrFindingsThreshold",
			err:  errors.Join(secerr.ErrInterrupted, secerr.ErrFindingsThreshold),
			want: 130,
		},
		{
			name: "precedence ErrTrustBoundary over ErrFindingsThreshold",
			err:  errors.Join(secerr.ErrTrustBoundary, secerr.ErrFindingsThreshold),
			want: 3,
		},
		{
			name: "precedence ErrIsolation over ErrFindingsThreshold",
			err:  errors.Join(secerr.ErrIsolation, secerr.ErrFindingsThreshold),
			want: 3,
		},
		{
			name: "precedence ErrValidation over ErrFindingsThreshold (validation first)",
			err:  errors.Join(secerr.ErrValidation, secerr.ErrFindingsThreshold),
			want: 2,
		},
		{
			name: "precedence ErrValidation over ErrFindingsThreshold (threshold first)",
			err:  errors.Join(secerr.ErrFindingsThreshold, secerr.ErrValidation),
			want: 2,
		},
		{
			name: "precedence ErrFindingsThreshold over generic error",
			err:  errors.Join(otherErr, secerr.ErrFindingsThreshold),
			want: 4,
		},
		{
			name: "precedence ErrFindingsThreshold over context.Canceled",
			err:  errors.Join(context.Canceled, secerr.ErrFindingsThreshold),
			want: 4,
		},
		{
			name: "precedence all sentinels combined",
			err:  errors.Join(otherErr, secerr.ErrFindingsThreshold, secerr.ErrValidation, secerr.ErrIsolation, secerr.ErrTrustBoundary, secerr.ErrInterrupted),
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
		secerr.ErrFindingsThreshold,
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

func TestFormatTrustBoundaryViolations(t *testing.T) {
	t.Parallel()

	makeItems := func(n int) []string {
		out := make([]string, n)
		for i := range n {
			out[i] = fmt.Sprintf("violation-%02d", i+1)
		}
		return out
	}

	t.Run("single item with hint wraps ErrTrustBoundary", func(t *testing.T) {
		t.Parallel()
		err := secerr.FormatTrustBoundaryViolations(
			"forbidden git config",
			[]string{"core.fsmonitor in config"},
			"remove forbidden directives",
		)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("expected errors.Is(err, ErrTrustBoundary), got %v", err)
		}
		if got := secerr.ExitCode(err); got != 3 {
			t.Fatalf("expected ExitCode 3, got %d", got)
		}
		msg := err.Error()
		for _, want := range []string{
			"forbidden git config",
			"core.fsmonitor in config",
			"remove forbidden directives",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("error %q missing %q", msg, want)
			}
		}
		if strings.Contains(msg, "more)") {
			t.Errorf("unexpected overflow suffix in %q", msg)
		}
	})

	t.Run("empty hint omits trailing hint", func(t *testing.T) {
		t.Parallel()
		err := secerr.FormatTrustBoundaryViolations(
			"forbidden git config",
			[]string{"core.fsmonitor in config"},
			"",
		)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("expected ErrTrustBoundary, got %v", err)
		}
		if strings.HasSuffix(err.Error(), ".") || strings.HasSuffix(err.Error(), " ") {
			t.Errorf("unexpected trailing punctuation/space in %q", err.Error())
		}
	})

	t.Run("exact 10 items has no overflow suffix", func(t *testing.T) {
		t.Parallel()
		err := secerr.FormatTrustBoundaryViolations("violations", makeItems(10), "fix all")
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("expected ErrTrustBoundary, got %v", err)
		}
		msg := err.Error()
		for i := 1; i <= 10; i++ {
			want := fmt.Sprintf("violation-%02d", i)
			if !strings.Contains(msg, want) {
				t.Errorf("error %q missing %q", msg, want)
			}
		}
		if strings.Contains(msg, "more)") {
			t.Errorf("exact 10 items must not include overflow suffix, got %q", msg)
		}
	})

	t.Run("11 items caps at 10 with (+1 more)", func(t *testing.T) {
		t.Parallel()
		err := secerr.FormatTrustBoundaryViolations("violations", makeItems(11), "fix all")
		msg := err.Error()
		if !strings.Contains(msg, "violation-10") {
			t.Errorf("expected violation-10 in %q", msg)
		}
		if strings.Contains(msg, "violation-11") {
			t.Errorf("did not expect violation-11 in %q", msg)
		}
		if !strings.Contains(msg, "; ... (+1 more)") {
			t.Errorf("expected '; ... (+1 more)' in %q", msg)
		}
	})

	t.Run("15 items caps at 10 with (+5 more)", func(t *testing.T) {
		t.Parallel()
		err := secerr.FormatTrustBoundaryViolations("violations", makeItems(15), "")
		msg := err.Error()
		if !strings.Contains(msg, "violation-10") {
			t.Errorf("expected violation-10 in %q", msg)
		}
		if strings.Contains(msg, "violation-11") || strings.Contains(msg, "violation-15") {
			t.Errorf("did not expect items > 10 in %q", msg)
		}
		if !strings.Contains(msg, "; ... (+5 more)") {
			t.Errorf("expected '; ... (+5 more)' in %q", msg)
		}
	})

	t.Run("exact 160 runes kept intact without ellipsis", func(t *testing.T) {
		t.Parallel()
		exact160 := strings.Repeat("é", 160)
		if utf8.RuneCountInString(exact160) != 160 {
			t.Fatalf("test setup error: rune count = %d", utf8.RuneCountInString(exact160))
		}
		err := secerr.FormatTrustBoundaryViolations("cap", []string{exact160}, "")
		msg := err.Error()
		if !strings.Contains(msg, exact160) {
			t.Errorf("expected exact 160-rune entry to be preserved intact, got %q", msg)
		}
		if strings.Contains(msg, "...") {
			t.Errorf("did not expect ellipsis for exact 160-rune entry, got %q", msg)
		}
	})

	t.Run("161 runes truncated to 157 runes plus ellipsis", func(t *testing.T) {
		t.Parallel()
		over161 := strings.Repeat("é", 161)
		wantTrunc := strings.Repeat("é", 157) + "..."
		err := secerr.FormatTrustBoundaryViolations("cap", []string{over161}, "")
		msg := err.Error()
		if !strings.Contains(msg, wantTrunc) {
			t.Errorf("expected truncated 157-rune + '...' entry in %q", msg)
		}
		if strings.Contains(msg, strings.Repeat("é", 158)) {
			t.Errorf("entry exceeded 157 runes before ellipsis in %q", msg)
		}
	})

	t.Run("whitespace collapse and control/Cf stripping", func(t *testing.T) {
		t.Parallel()
		dirty := "  alpha\r\nbeta\t\t  gamma\x1b[31m\x7f\u009bdelta\u2028epsilon\u2029zeta\u200b\u202e\U000E0041omega  "
		err := secerr.FormatTrustBoundaryViolations("sanitize", []string{dirty}, "")
		msg := err.Error()
		for _, forbidden := range []string{
			"\r", "\n", "\t", "\x1b", "\x7f", "\u009b", "\u2028", "\u2029", "\u200b", "\u202e", "\U000E0041", "  ",
		} {
			if strings.Contains(msg, forbidden) {
				t.Errorf("sanitized message %q still contains forbidden sequence %q", msg, forbidden)
			}
		}
		want := "alpha beta gamma[31mdelta epsilon zetaomega"
		if !strings.Contains(msg, want) {
			t.Errorf("expected sanitized content %q in %q", want, msg)
		}
	})
}
