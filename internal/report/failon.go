package report

import (
	"fmt"

	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// ParseFailOn validates an exact lowercase --fail-on severity threshold
// (critical|high|medium|low). Any other value returns secerr.ErrValidation.
func ParseFailOn(raw string) (review.Severity, error) {
	switch review.Severity(raw) {
	case review.SeverityCritical, review.SeverityHigh, review.SeverityMedium, review.SeverityLow:
		return review.Severity(raw), nil
	default:
		return "", fmt.Errorf("%w: invalid --fail-on severity %q (expected critical, high, medium, or low)", secerr.ErrValidation, raw)
	}
}

// CheckFailOn evaluates whether any Tier 1 Actionable Finding in res.Findings
// OR any degraded-Stage-4 dropped candidate severity in res.DegradedDroppedSeverities
// meets or exceeds threshold. Normal Concerns and Observations are excluded.
// Returns wrapped secerr.ErrFindingsThreshold if triggered, secerr.ErrValidation
// if threshold is invalid, or nil otherwise.
func CheckFailOn(res review.Result, threshold review.Severity) error {
	validThreshold, err := ParseFailOn(string(threshold))
	if err != nil {
		return err
	}

	thresholdRank := review.SeverityRank(validThreshold)
	count := 0
	highestRank := 999
	var highestSev review.Severity

	for _, f := range res.Findings {
		rank := review.SeverityRank(f.Severity)
		if rank <= thresholdRank {
			count++
			if rank < highestRank {
				highestRank = rank
				highestSev = f.Severity
			}
		}
	}

	droppedCount := 0
	for _, sev := range res.DegradedDroppedSeverities {
		rank := review.SeverityRank(sev)
		if rank <= thresholdRank {
			droppedCount++
			if rank < highestRank {
				highestRank = rank
				highestSev = sev
			}
		}
	}

	if count+droppedCount > 0 {
		if droppedCount > 0 && count == 0 {
			return fmt.Errorf("%w: %d degraded-Stage-4 dropped candidate(s) at or above %s (highest: %s)", secerr.ErrFindingsThreshold, droppedCount, validThreshold, highestSev)
		}
		if droppedCount > 0 {
			return fmt.Errorf("%w: %d actionable finding(s) and %d degraded-Stage-4 dropped candidate(s) at or above %s (highest: %s)", secerr.ErrFindingsThreshold, count, droppedCount, validThreshold, highestSev)
		}
		return fmt.Errorf("%w: %d actionable finding(s) at or above %s (highest: %s)", secerr.ErrFindingsThreshold, count, validThreshold, highestSev)
	}
	return nil
}
