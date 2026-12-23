package report

import (
	"errors"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestCheckFailOn_DegradedDroppedSeverities(t *testing.T) {
	res := review.Result{
		Findings: []review.AdjudicatedItem{
			{
				ID:       "A-001",
				Title:    "Minor nit",
				Severity: review.SeverityLow,
			},
		},
		DegradedDroppedSeverities: []review.Severity{review.SeverityHigh},
	}

	if err := CheckFailOn(res, review.SeverityHigh); !errors.Is(err, secerr.ErrFindingsThreshold) {
		t.Fatalf("CheckFailOn(high) = %v, want wrapped secerr.ErrFindingsThreshold", err)
	}
	if err := CheckFailOn(res, review.SeverityMedium); !errors.Is(err, secerr.ErrFindingsThreshold) {
		t.Fatalf("CheckFailOn(medium) = %v, want wrapped secerr.ErrFindingsThreshold", err)
	}
	if err := CheckFailOn(res, review.SeverityCritical); err != nil {
		t.Fatalf("CheckFailOn(critical) = %v, want nil when highest dropped severity is high", err)
	}

	// Even with zero Tier 1 findings, a dropped critical candidate must fail --fail-on=critical.
	onlyDropped := review.Result{
		DegradedDroppedSeverities: []review.Severity{review.SeverityCritical},
	}
	if err := CheckFailOn(onlyDropped, review.SeverityCritical); !errors.Is(err, secerr.ErrFindingsThreshold) {
		t.Fatalf("CheckFailOn(critical) with only dropped critical = %v, want wrapped secerr.ErrFindingsThreshold", err)
	}
}
