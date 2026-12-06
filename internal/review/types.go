// Package review implements Stages 2–4 of the Skeptics' Room protocol:
// portable JSON Schemas, semantic validation, untrusted-data framing, prompt
// construction, repair retry, and parallel orchestration.
package review

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
)

// ErrSemanticValidation indicates that a provider response passed JSON Schema
// validation but violated domain/semantic invariants (such as placeholders,
// unknown finding IDs, silent drops, or cross-tier overlap).
//
// It intentionally does NOT wrap secerr.ErrValidation so unrepairable Stage 4
// or all-Stage-2 failures exit 1 (never 2) and repair retries trigger strictly
// on provider.ErrSchemaValidation or ErrSemanticValidation.
var ErrSemanticValidation = errors.New("semantic validation failed")

// SemanticValidationError carries the stage name and underlying semantic cause.
type SemanticValidationError struct {
	Stage string
	Cause error
}

func (e *SemanticValidationError) Error() string {
	if e.Cause == nil {
		if e.Stage == "" {
			return ErrSemanticValidation.Error()
		}
		return fmt.Sprintf("%s (%s)", ErrSemanticValidation.Error(), e.Stage)
	}
	if e.Stage == "" {
		return fmt.Sprintf("%s: %v", ErrSemanticValidation.Error(), e.Cause)
	}
	return fmt.Sprintf("%s (%s): %v", ErrSemanticValidation.Error(), e.Stage, e.Cause)
}

// Is enables errors.Is(err, ErrSemanticValidation).
func (e *SemanticValidationError) Is(target error) bool {
	return target == ErrSemanticValidation
}

// Unwrap returns the underlying semantic validation cause.
func (e *SemanticValidationError) Unwrap() error {
	return e.Cause
}

// Severity represents a finding's impact severity.
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityHigh     Severity = "high"
	SeverityMedium   Severity = "medium"
	SeverityLow      Severity = "low"
)

// SeverityRank returns a deterministic sort rank (lower is more severe).
func SeverityRank(s Severity) int {
	switch s {
	case SeverityCritical:
		return 0
	case SeverityHigh:
		return 1
	case SeverityMedium:
		return 2
	case SeverityLow:
		return 3
	default:
		return 4
	}
}

// Confidence represents the reviewer's confidence in a finding.
type Confidence string

const (
	ConfidenceHigh   Confidence = "high"
	ConfidenceMedium Confidence = "medium"
	ConfidenceLow    Confidence = "low"
)

// ConfidenceRank returns a deterministic sort rank (lower is higher confidence).
func ConfidenceRank(c Confidence) int {
	switch c {
	case ConfidenceHigh:
		return 0
	case ConfidenceMedium:
		return 1
	case ConfidenceLow:
		return 2
	default:
		return 3
	}
}

// ChallengeStance classifies a Stage 3 Challenge Round response.
type ChallengeStance string

const (
	StanceSupport         ChallengeStance = "support"
	StanceChallenge       ChallengeStance = "challenge"
	StanceExtend          ChallengeStance = "extend"
	StanceSharedRootCause ChallengeStance = "shared_root_cause"
)

// CoverageStatus classifies a charter's review coverage in Stage 4.
type CoverageStatus string

const (
	CoverageCovered      CoverageStatus = "covered"
	CoveragePartial      CoverageStatus = "partial"
	CoverageGap          CoverageStatus = "gap"
	CoverageUnrepairable CoverageStatus = "unrepairable"
)

// Finding is the canonical 9-field Stage 2 finding schema.
type Finding struct {
	Finding         string     `json:"finding"`
	Location        string     `json:"location"`
	Severity        Severity   `json:"severity"`
	Category        string     `json:"category"`
	Evidence        string     `json:"evidence"`
	FailureScenario string     `json:"failure_scenario"`
	Impact          string     `json:"impact"`
	Recommendation  string     `json:"recommendation"`
	Confidence      Confidence `json:"confidence"`
}

// Stage2Output is the validated JSON response from a Stage 2 independent reviewer.
type Stage2Output struct {
	NoFindings          bool      `json:"no_findings"`
	NoFindingsRationale string    `json:"no_findings_rationale"`
	Findings            []Finding `json:"findings"`
}

// IndexedFinding binds a Stage 2 Finding to its deterministic anonymized ID
// (F-001, F-002, ...) and originating charter ID.
type IndexedFinding struct {
	ID        string `json:"id"`
	CharterID string `json:"charter_id"`
	Finding
}

// AnonymizedFinding is the charter-blind Stage 3 view of a Stage 2 finding,
// stripping charter_id, charter name, and category.
type AnonymizedFinding struct {
	ID              string     `json:"id"`
	Finding         string     `json:"finding"`
	Location        string     `json:"location"`
	Severity        Severity   `json:"severity"`
	Evidence        string     `json:"evidence"`
	FailureScenario string     `json:"failure_scenario"`
	Impact          string     `json:"impact"`
	Recommendation  string     `json:"recommendation"`
	Confidence      Confidence `json:"confidence"`
}

// Challenge is a single Stage 3 Challenge Round entry referencing a Stage 2 finding.
type Challenge struct {
	TargetFindingID   string          `json:"target_finding_id"`
	Stance            ChallengeStance `json:"stance"`
	Argument          string          `json:"argument"`
	Evidence          string          `json:"evidence"`
	RelatedFindingIDs []string        `json:"related_finding_ids"`
}

// Stage3Output is the validated JSON response from a Stage 3 challenger.
type Stage3Output struct {
	Challenges []Challenge `json:"challenges"`
}

// CharterChallenges associates a charter ID with its validated Stage 3 challenges
// for Stage 4 adjudication input.
type CharterChallenges struct {
	CharterID  string      `json:"charter_id"`
	Challenges []Challenge `json:"challenges"`
}

// AdjudicatedItem is a Stage 4 Tier 1 (Finding), Tier 2 (Concern), or Tier 3 (Observation).
type AdjudicatedItem struct {
	ID                    string     `json:"id,omitempty"`
	Finding               string     `json:"finding"`
	Location              string     `json:"location"`
	Severity              Severity   `json:"severity"`
	Category              string     `json:"category"`
	Evidence              string     `json:"evidence"`
	FailureScenario       string     `json:"failure_scenario"`
	Impact                string     `json:"impact"`
	Recommendation        string     `json:"recommendation"`
	Confidence            Confidence `json:"confidence"`
	SourceFindingIDs      []string   `json:"source_finding_ids"`
	AdjudicationRationale string     `json:"adjudication_rationale"`
}

// DismissedItem records Stage 2 findings rejected with evidence in Stage 4.
type DismissedItem struct {
	SourceFindingIDs []string `json:"source_finding_ids"`
	Reason           string   `json:"reason"`
}

// CharterCoverage records per-charter audit status in Stage 4.
type CharterCoverage struct {
	CharterID string         `json:"charter_id"`
	Status    CoverageStatus `json:"status"`
	Notes     string         `json:"notes"`
}

// CoverageAudit is the Stage 4 Coverage & Blind-Spot Audit section.
type CoverageAudit struct {
	OverallAssessment    string            `json:"overall_assessment"`
	CharterCoverage      []CharterCoverage `json:"charter_coverage"`
	BlindSpots           []string          `json:"blind_spots"`
	RecommendedFollowups []string          `json:"recommended_followups"`
}

// Stage4Output is the validated JSON response from the Stage 4 Adjudicator.
type Stage4Output struct {
	Findings      []AdjudicatedItem `json:"findings"`
	Concerns      []AdjudicatedItem `json:"concerns"`
	Observations  []AdjudicatedItem `json:"observations"`
	Dismissed     []DismissedItem   `json:"dismissed"`
	CoverageAudit CoverageAudit     `json:"coverage_audit"`
}

// FlaggedOutput records an unrepairable Stage 2 or Stage 3 output surfaced in
// Stage 4 Coverage Audit and the Stage 5 report.
type FlaggedOutput struct {
	Stage      string `json:"stage"`
	CharterID  string `json:"charter_id"`
	Error      string `json:"error"`
	RawExcerpt string `json:"raw_excerpt"`
}

// Request configures an end-to-end Stages 2–4 review execution.
type Request struct {
	Mode           evidence.Mode
	TargetSummary  string
	Workspace      *evidence.StagedWorkspace
	Provider       provider.Provider
	Model          string
	Timeout        time.Duration
	Charters       []charter.Charter
	MaxConcurrency int // 0 = all selected charters (reserved for M4)
	Stderr         io.Writer
}

// Result is the canonical normalized output of a completed review run.
type Result struct {
	Mode          evidence.Mode
	TargetSummary string
	Provider      string
	Model         string
	Charters      []string
	Duration      time.Duration
	Warnings      []string
	Findings      []AdjudicatedItem
	Concerns      []AdjudicatedItem
	Observations  []AdjudicatedItem
	Dismissed     []DismissedItem
	CoverageAudit CoverageAudit
	Flagged       []FlaggedOutput
}
