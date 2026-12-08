package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/review"
)

// DefaultReviewMockConfig returns a stateless, concurrency-safe MockConfig for
// `--profile ci` / `--provider mock` review runs. It scales cleanly for any
// N = len(selectedCharters()) >= 1 by matching req.JSONSchema bytes against
// Stage2Schema, Stage3Schema, and Stage4Schema. selectedCharters is invoked
// strictly at response time so callers can construct the provider upfront
// before dynamic Estimator panel selection completes.
func DefaultReviewMockConfig(selectedCharters func() []string) *provider.MockConfig {
	stage2Schema := review.Stage2Schema()
	stage3Schema := review.Stage3Schema()
	stage4Schema := review.Stage4Schema()

	return &provider.MockConfig{
		SupportsReadOnlyTools: false,
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, stage2Schema):
				out := review.Stage2Output{
					NoFindings:          false,
					NoFindingsRationale: "",
					Findings: []review.Finding{
						{
							Finding:         "Input boundary check is missing before state mutation",
							Location:        "targets/01-input:1",
							Severity:        review.SeverityHigh,
							Category:        "validation",
							Evidence:        "Staged target accepts caller input without an explicit boundary check.",
							FailureScenario: "Malformed input bypasses validation and triggers an unexpected state transition.",
							Impact:          "Callers can induce invalid state or runtime errors under untrusted input.",
							Recommendation:   "Validate input preconditions upfront and fail closed with a typed validation error.",
							Confidence:       review.ConfidenceHigh,
							EvidenceBasis:    review.EvidenceBasisVerifiedSource,
							VerificationHint: "Inspect targets/01-input:1 to verify input boundary checks precede state mutation.",
						},
					},
				}
				b, err := json.Marshal(out)
				if err != nil {
					return "", err
				}
				return string(b), nil

			case bytes.Equal(req.JSONSchema, stage3Schema):
				out := review.Stage3Output{
					Challenges: []review.Challenge{
						{
							TargetFindingID:   "F-001",
							Stance:            review.StanceSupport,
							Argument:          "F-001 cites a concrete missing boundary check that should be enforced before mutation.",
							Evidence:          "Confirmed against the staged target evidence without counter-mitigation.",
							RelatedFindingIDs: []string{},
						},
					},
				}
				b, err := json.Marshal(out)
				if err != nil {
					return "", err
				}
				return string(b), nil

			case bytes.Equal(req.JSONSchema, stage4Schema):
				var charters []string
				if selectedCharters != nil {
					charters = append([]string(nil), selectedCharters()...)
				}
				n := len(charters)

				findings := make([]review.AdjudicatedItem, 0, 1)
				concerns := make([]review.AdjudicatedItem, 0)
				observations := make([]review.AdjudicatedItem, 0)
				dismissed := make([]review.DismissedItem, 0)

				if n >= 1 {
					findings = append(findings, review.AdjudicatedItem{
						Title:                 "Missing input boundary check before state mutation",
						Finding:               "Input boundary check is missing before state mutation",
						Location:              "targets/01-input:1",
						Severity:              review.SeverityHigh,
						Category:              "validation",
						Evidence:              "Staged target accepts caller input without an explicit boundary check.",
						FailureScenario:       "Malformed input bypasses validation and triggers an unexpected state transition.",
						Impact:                "Callers can induce invalid state or runtime errors under untrusted input.",
						Recommendation:        "Validate input preconditions upfront and fail closed with a typed validation error.",
						Confidence:            review.ConfidenceHigh,
						EvidenceBasis:         review.EvidenceBasisVerifiedSource,
						VerificationHint:      "Inspect targets/01-input:1 to verify input boundary checks precede state mutation.",
						SourceFindingIDs:      []string{"F-001"},
						AdjudicationRationale: "Upheld as an actionable high-severity finding supported by staged evidence.",
					})
				}

				for i := 2; i <= n; i++ {
					fid := fmt.Sprintf("F-%03d", i)
					switch (i - 2) % 3 {
					case 0:
						concerns = append(concerns, review.AdjudicatedItem{
							Title:                 fmt.Sprintf("Follow-up boundary verification needed (%s)", fid),
							Finding:               fmt.Sprintf("Follow-up boundary verification needed (%s)", fid),
							Location:              fmt.Sprintf("targets/01-input:%d", i),
							Severity:              review.SeverityMedium,
							Category:              "reliability",
							Evidence:              fmt.Sprintf("Candidate %s indicates a potential edge case requiring caller-side verification.", fid),
							FailureScenario:       "Edge-case inputs under concurrent load could surface inconsistent behavior.",
							Impact:                "Potential degraded reliability or unexpected fallback behavior.",
							Recommendation:        "Verify caller invariants and add targeted regression coverage.",
							Confidence:            review.ConfidenceMedium,
							EvidenceBasis:         review.EvidenceBasisTargetTextOnly,
							VerificationHint:      fmt.Sprintf("Inspect callers around targets/01-input:%d to confirm boundary invariants.", i),
							SourceFindingIDs:      []string{fid},
							AdjudicationRationale: "Classified as a concern pending verification against surrounding callers.",
						})
					case 1:
						observations = append(observations, review.AdjudicatedItem{
							Title:                 fmt.Sprintf("Clarify contract documentation for %s", fid),
							Finding:               fmt.Sprintf("Clarify contract documentation for %s", fid),
							Location:              fmt.Sprintf("targets/01-input:%d", i),
							Severity:              review.SeverityLow,
							Category:              "maintainability",
							Evidence:              fmt.Sprintf("Candidate %s notes implicit assumptions that could be documented explicitly.", fid),
							FailureScenario:       "",
							Impact:                "Future maintainers may misread intended constraints.",
							Recommendation:        "Document preconditions and error-handling expectations concisely.",
							Confidence:            review.ConfidenceLow,
							EvidenceBasis:         review.EvidenceBasisVerifiedSource,
							VerificationHint:      fmt.Sprintf("Review documentation around targets/01-input:%d for explicit precondition notes.", i),
							SourceFindingIDs:      []string{fid},
							AdjudicationRationale: "Retained as an informational observation for maintainability.",
						})
					case 2:
						dismissed = append(dismissed, review.DismissedItem{
							SourceFindingIDs: []string{fid},
							Reason:           fmt.Sprintf("Candidate %s duplicates the primary boundary finding without distinct impact.", fid),
						})
					}
				}

				coverage := make([]review.CharterCoverage, 0, len(charters))
				for _, cid := range charters {
					coverage = append(coverage, review.CharterCoverage{
						CharterID: cid,
						Status:    review.CoverageCovered,
						Notes:     fmt.Sprintf("Charter %s completed deterministic CI mock evaluation.", cid),
					})
				}

				out := review.Stage4Output{
					Findings:     findings,
					Concerns:     concerns,
					Observations: observations,
					Dismissed:    dismissed,
					CoverageAudit: review.CoverageAudit{
						OverallAssessment:    "All selected charters completed deterministic CI mock review with full finding partition.",
						CharterCoverage:      coverage,
						BlindSpots:           []string{"CI mock provider does not execute live static or semantic analysis."},
						RecommendedFollowups: []string{"Run with a live provider profile (daytime or overnight) for real evidence review."},
					},
				}
				b, err := json.Marshal(out)
				if err != nil {
					return "", err
				}
				return string(b), nil

			default:
				return "", fmt.Errorf("mock review provider received unrecognized JSON schema")
			}
		},
	}
}
