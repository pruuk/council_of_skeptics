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
	"github.com/pruuk/council_of_skeptics/internal/secerr"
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

// Validate checks that s is a valid Severity wire enum value.
func (s Severity) Validate() error {
	switch s {
	case SeverityCritical, SeverityHigh, SeverityMedium, SeverityLow:
		return nil
	default:
		return fmt.Errorf("invalid severity %q (must be critical, high, medium, or low)", s)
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

// Validate checks that c is a valid Confidence wire enum value.
func (c Confidence) Validate() error {
	switch c {
	case ConfidenceHigh, ConfidenceMedium, ConfidenceLow:
		return nil
	default:
		return fmt.Errorf("invalid confidence %q (must be high, medium, or low)", c)
	}
}

// EvidenceBasis classifies whether a claim is directly proven by staged/inspected
// source evidence or rests on unverified assertions about unshown code/data.
type EvidenceBasis string

const (
	EvidenceBasisVerifiedSource EvidenceBasis = "verified_source"
	EvidenceBasisTargetTextOnly EvidenceBasis = "target_text_only"
)

// Validate checks that b is a valid EvidenceBasis wire enum value.
func (b EvidenceBasis) Validate() error {
	switch b {
	case EvidenceBasisVerifiedSource, EvidenceBasisTargetTextOnly:
		return nil
	default:
		return fmt.Errorf("invalid evidence_basis %q (must be %q or %q)", b, EvidenceBasisVerifiedSource, EvidenceBasisTargetTextOnly)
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

// TaskQuestionStatus classifies the outcome of a Stage 2 reviewer's check of an
// explicit verification question in meta/task.md.
type TaskQuestionStatus string

const (
	TaskQuestionDefectFound     TaskQuestionStatus = "defect_found"
	TaskQuestionVerifiedClean   TaskQuestionStatus = "verified_clean"
	TaskQuestionBlockedUnstaged TaskQuestionStatus = "blocked_unstaged"
)

// Validate checks that s is a valid TaskQuestionStatus wire enum value.
func (s TaskQuestionStatus) Validate() error {
	switch s {
	case TaskQuestionDefectFound, TaskQuestionVerifiedClean, TaskQuestionBlockedUnstaged:
		return nil
	default:
		return fmt.Errorf(
			"invalid task_question_checks status %q (must be %q, %q, or %q)",
			s, TaskQuestionDefectFound, TaskQuestionVerifiedClean, TaskQuestionBlockedUnstaged,
		)
	}
}

// TaskQuestionCheck records a Stage 2 reviewer's explicit check of a question
// in meta/task.md so mixed-outcome runs (findings + verified-clean or
// blocked-unstaged checks) are reported cleanly to Stage 4.
type TaskQuestionCheck struct {
	Question string             `json:"question"`
	Status   TaskQuestionStatus `json:"status"`
	Note     string             `json:"note"`
}

// AnonymizedTaskCheck is the charter-blind Stage 4 view of a Stage 2
// task_question_checks entry, tagged only with a deterministic reviewer slot
// (e.g. "R-01") rather than charter identity.
type AnonymizedTaskCheck struct {
	ReviewerSlot string             `json:"reviewer_slot"`
	Question     string             `json:"question"`
	Status       TaskQuestionStatus `json:"status"`
	Note         string             `json:"note"`
}

// Finding is the canonical Stage 2 finding schema.
type Finding struct {
	Finding          string        `json:"finding"`
	Location         string        `json:"location"`
	Severity         Severity      `json:"severity"`
	Category         string        `json:"category"`
	Evidence         string        `json:"evidence"`
	FailureScenario  string        `json:"failure_scenario"`
	Impact           string        `json:"impact"`
	Recommendation   string        `json:"recommendation"`
	Confidence       Confidence    `json:"confidence"`
	EvidenceBasis    EvidenceBasis `json:"evidence_basis"`
	VerificationHint string        `json:"verification_hint"`
}

// Stage2Output is the validated JSON response from a Stage 2 independent reviewer.
type Stage2Output struct {
	NoFindings          bool                `json:"no_findings"`
	NoFindingsRationale string              `json:"no_findings_rationale"`
	Findings            []Finding           `json:"findings"`
	TaskQuestionChecks  []TaskQuestionCheck `json:"task_question_checks,omitempty"`
}

// IndexedFinding binds a Stage 2 Finding to its deterministic anonymized ID
// (F-001, F-002, ...) and originating charter ID.
type IndexedFinding struct {
	ID          string `json:"id"`
	CharterID   string `json:"charter_id"`
	Finding
	fromStage2B bool
}

// AnonymizedFinding is the charter-blind Stage 3 view of a Stage 2 finding,
// stripping charter_id, charter name, and category.
type AnonymizedFinding struct {
	ID               string        `json:"id"`
	Finding          string        `json:"finding"`
	Location         string        `json:"location"`
	Severity         Severity      `json:"severity"`
	Evidence         string        `json:"evidence"`
	FailureScenario  string        `json:"failure_scenario"`
	Impact           string        `json:"impact"`
	Recommendation   string        `json:"recommendation"`
	Confidence       Confidence    `json:"confidence"`
	EvidenceBasis    EvidenceBasis `json:"evidence_basis"`
	VerificationHint string        `json:"verification_hint"`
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
	Challenges  []Challenge `json:"challenges"`
	NewFindings []Finding   `json:"new_findings,omitempty"`
}

// CharterChallenges associates a charter ID with its validated Stage 3 challenges
// for Stage 4 adjudication input.
type CharterChallenges struct {
	CharterID  string      `json:"charter_id"`
	Challenges []Challenge `json:"challenges"`
}

// AdjudicatedItem is a Stage 4 Tier 1 (Finding), Tier 2 (Concern), or Tier 3 (Observation).
type AdjudicatedItem struct {
	ID                    string        `json:"id,omitempty"`
	Title                 string        `json:"title"`
	Finding               string        `json:"finding"`
	Location              string        `json:"location"`
	Severity              Severity      `json:"severity"`
	Category              string        `json:"category"`
	Evidence              string        `json:"evidence"`
	FailureScenario       string        `json:"failure_scenario"`
	Impact                string        `json:"impact"`
	Recommendation        string        `json:"recommendation"`
	Confidence            Confidence    `json:"confidence"`
	EvidenceBasis         EvidenceBasis `json:"evidence_basis"`
	VerificationHint      string        `json:"verification_hint"`
	SourceFindingIDs      []string      `json:"source_finding_ids"`
	AdjudicationRationale string        `json:"adjudication_rationale"`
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
	OverallAssessment       string            `json:"overall_assessment"`
	CharterCoverage         []CharterCoverage `json:"charter_coverage"`
	BlindSpots              []string          `json:"blind_spots"`
	RecommendedFollowups    []string          `json:"recommended_followups"`
	UnansweredTaskQuestions []string          `json:"unanswered_task_questions,omitempty"`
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

// AccessPolicy controls whether reviewers inspect staged workspaces via
// read-only tools or strictly via inlined evidence packs.
type AccessPolicy string

const (
	AccessAuto     AccessPolicy = "auto"
	AccessInline   AccessPolicy = "inline"
	AccessReadOnly AccessPolicy = "read-only"
)

// ParseAccessPolicy validates an exact lowercase access policy value.
func ParseAccessPolicy(raw string) (AccessPolicy, error) {
	switch AccessPolicy(raw) {
	case AccessAuto, AccessInline, AccessReadOnly:
		return AccessPolicy(raw), nil
	default:
		return "", fmt.Errorf("%w: invalid access policy %q (must be auto, inline, or read-only)", secerr.ErrValidation, raw)
	}
}

// ResolveToolPolicy resolves the effective provider.ToolPolicy from review mode,
// access policy, and provider tool capability. Empty access defaults to AccessAuto.
func ResolveToolPolicy(mode evidence.Mode, access AccessPolicy, supportsReadOnlyTools bool) (provider.ToolPolicy, error) {
	if err := mode.Validate(); err != nil {
		return "", err
	}
	if access == "" {
		access = AccessAuto
	}
	if _, err := ParseAccessPolicy(string(access)); err != nil {
		return "", err
	}

	switch access {
	case AccessReadOnly:
		if mode == evidence.ModeBAR {
			return "", fmt.Errorf("%w: access policy %q is forbidden in BAR mode", secerr.ErrIsolation, access)
		}
		if !supportsReadOnlyTools {
			return "", fmt.Errorf("%w: access policy %q requires a provider that supports read-only tools", secerr.ErrValidation, access)
		}
		return provider.ToolPolicyReadOnly, nil
	case AccessInline:
		return provider.ToolPolicyNone, nil
	case AccessAuto:
		if mode == evidence.ModeCAR && supportsReadOnlyTools {
			return provider.ToolPolicyReadOnly, nil
		}
		return provider.ToolPolicyNone, nil
	default:
		return "", fmt.Errorf("%w: invalid access policy %q", secerr.ErrValidation, access)
	}
}

// EstimateSelection records why a single charter was selected by the Estimator.
type EstimateSelection struct {
	CharterID      string   `json:"charter_id"`
	Group          string   `json:"group"`
	Source         string   `json:"source"`
	Reason         string   `json:"reason"`
	MatchedSignals []string `json:"matched_signals"`
	Provider       string   `json:"provider,omitempty"`
	Model          string   `json:"model,omitempty"`
	Access         string   `json:"access,omitempty"`
}

// EstimateSummary captures the Estimator's routing and panel selection metadata
// for diagnostics and Stage 5 Markdown/JSON reports.
type EstimateSummary struct {
	RecommendedMode string              `json:"recommended_mode"`
	EffectiveMode   string              `json:"effective_mode"`
	TargetKind      string              `json:"target_kind"`
	ScopeTier       string              `json:"scope_tier"`
	MaxReviewers    int                 `json:"max_reviewers"`
	MatchedSignals  []string            `json:"matched_signals"`
	Selected        []EstimateSelection `json:"selected"`
	Adjudicator     *EstimateSelection  `json:"adjudicator,omitempty"`
}

// RoleProvider configures a per-role (charter ID or "adjudicator") provider,
// model, and timeout override for Stages 2–4 execution.
type RoleProvider struct {
	Provider      provider.Provider
	Model         string
	Timeout       time.Duration
	RepairTimeout time.Duration
}

// ProgressEvent describes a stage transition or per-reviewer completion update
// emitted via Request.OnProgress.
type ProgressEvent struct {
	Stage     string
	Message   string
	Completed int // reviewers completed cleanly (valid or flagged, excluding timed-out)
	Total     int // total reviewers in current stage (0 for stage transitions)
	TimedOut  int // reviewers timed out in current stage
}

// Request configures an end-to-end Stages 2–4 review execution.
type Request struct {
	Mode             evidence.Mode
	TargetKind       charter.TargetKind
	AccessPolicy     AccessPolicy
	TargetSummary    string
	Workspace        *evidence.StagedWorkspace
	Provider         provider.Provider
	Model            string
	Timeout          time.Duration
	RoleProviders    map[string]RoleProvider
	Charters         []charter.Charter
	Estimate          *EstimateSummary
	SectionedPlan     *evidence.SectionedPlan
	Lite              bool
	MaxConcurrency    int  // 0 = all selected charters
	MaxRepairRetries  *int // nil defaults to 1; valid range [0, 3]
	MaxTimeoutRetries *int // nil defaults to 1; valid range [0, 1] (Stage 2/3 single-reviewer timeout retry)
	InitialWarnings   []string
	Stderr           io.Writer
	// OnProgress is an optional callback invoked with mutex-serialized stage
	// transitions ("stage2", "stage3" when not skipped, and "stage4") and
	// per-reviewer completion updates during Stage 2 and Stage 3.
	OnProgress func(ProgressEvent)
}

// Result is the canonical normalized output of a completed review run.
type Result struct {
	Mode          evidence.Mode
	Lite          bool `json:"lite,omitempty"`
	TargetSummary string
	Provider      string
	Model         string
	Charters      []string
	Estimate      *EstimateSummary
	Duration      time.Duration
	CompletedAt   time.Time `json:"completed_at,omitempty"`
	Warnings      []string
	Findings      []AdjudicatedItem
	Concerns      []AdjudicatedItem
	Observations  []AdjudicatedItem
	Dismissed     []DismissedItem
	CoverageAudit             CoverageAudit
	Flagged                   []FlaggedOutput
	SourceCharterByID         map[string]string `json:"source_charters,omitempty"`
	RuleAliases               map[string]string `json:"rule_aliases,omitempty"`
	DegradedDroppedSeverities []Severity        `json:"degraded_dropped_severities,omitempty"`
}
