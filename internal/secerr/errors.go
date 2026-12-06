// Package secerr defines shared sentinel errors and deterministic CLI exit-code
// mapping for Council of Skeptics.
package secerr

import "errors"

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
