// Package secerr defines shared sentinel errors and deterministic CLI exit-code
// mapping for Council of Skeptics.
package secerr

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Sentinel errors shared across internal packages.
var (
	// ErrValidation indicates invalid CLI usage, configuration, or user input.
	ErrValidation = errors.New("validation error")
	// ErrTrustBoundary indicates an untrusted input attempted to cross a security boundary.
	ErrTrustBoundary = errors.New("trust boundary violation")
	// ErrIsolation indicates a workspace or execution isolation invariant was violated.
	ErrIsolation = errors.New("isolation violation")
	// ErrInterrupted indicates execution was terminated by an OS interrupt signal (SIGINT/SIGTERM).
	ErrInterrupted = errors.New("interrupted")
	// ErrFindingsThreshold indicates review findings met or exceeded the configured --fail-on severity threshold.
	ErrFindingsThreshold = errors.New("findings threshold exceeded")
)

// ExitCode maps an error to a deterministic CLI exit code using strict precedence:
//   - nil -> 0
//   - ErrInterrupted -> 130 (never mapped from raw context.Canceled)
//   - ErrTrustBoundary or ErrIsolation -> 3
//   - ErrValidation -> 2
//   - ErrFindingsThreshold -> 4
//   - any other non-nil error -> 1
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, ErrInterrupted) {
		return 130
	}
	if errors.Is(err, ErrTrustBoundary) || errors.Is(err, ErrIsolation) {
		return 3
	}
	if errors.Is(err, ErrValidation) {
		return 2
	}
	if errors.Is(err, ErrFindingsThreshold) {
		return 4
	}
	return 1
}

const (
	maxTrustBoundaryViolations = 10
	maxTrustBoundaryEntryRunes = 160
)

// FormatTrustBoundaryViolations formats one or more trust-boundary violations
// into a single bounded, sanitized error wrapping ErrTrustBoundary.
//
// Each displayed violation has Unicode control characters (Cc), format
// characters (Cf, including bidi controls, zero-width U+200B, and TAG
// characters U+E0000..U+E007F), and line/paragraph separators (U+2028/U+2029)
// stripped, whitespace runs collapsed to single spaces and trimmed, and its
// length bounded to 160 runes (157 runes + "..." when exceeding 160 runes).
// At most 10 violations are displayed, appending "; ... (+N more)" when
// additional violations are omitted. When hint is non-empty, it is appended.
func FormatTrustBoundaryViolations(prefix string, violations []string, hint string) error {
	cleanPrefix := sanitizeTrustBoundaryText(prefix)
	cleanHint := sanitizeTrustBoundaryText(hint)

	limit := len(violations)
	if limit > maxTrustBoundaryViolations {
		limit = maxTrustBoundaryViolations
	}

	items := make([]string, 0, limit)
	for _, v := range violations[:limit] {
		cleaned := sanitizeTrustBoundaryText(v)
		cleaned = truncateRunes(cleaned, maxTrustBoundaryEntryRunes)
		items = append(items, cleaned)
	}

	var b strings.Builder
	if cleanPrefix != "" {
		b.WriteString(cleanPrefix)
	}
	if len(items) > 0 {
		if b.Len() > 0 {
			b.WriteString(": ")
		}
		b.WriteString(strings.Join(items, "; "))
		if extra := len(violations) - limit; extra > 0 {
			fmt.Fprintf(&b, "; ... (+%d more)", extra)
		}
	}
	if cleanHint != "" {
		if b.Len() > 0 {
			b.WriteString(". ")
		}
		b.WriteString(cleanHint)
	}

	if b.Len() == 0 {
		return fmt.Errorf("%w", ErrTrustBoundary)
	}
	return fmt.Errorf("%w: %s", ErrTrustBoundary, b.String())
}

func sanitizeTrustBoundaryText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	pendingSpace := false
	wroteAny := false
	for _, r := range s {
		if unicode.IsSpace(r) || r == '\u2028' || r == '\u2029' {
			if wroteAny {
				pendingSpace = true
			}
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
		wroteAny = true
	}
	return b.String()
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes-3]) + "..."
}
