package report

import (
	"encoding/json"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/review"
)

// SchemaVersion is the version of the structured JSON report artifact emitted
// by RenderJSON.
const SchemaVersion = 1

// JSONReport is the versioned, deterministic top-level JSON artifact contract.
type JSONReport struct {
	SchemaVersion  int                      `json:"schema_version"`
	Mode           string                   `json:"mode"`
	TargetSummary  string                   `json:"target_summary"`
	Provider       string                   `json:"provider"`
	Model          string                   `json:"model"`
	Lite           bool                     `json:"lite,omitempty"`
	Charters       []string                 `json:"charters"`
	Estimate       *review.EstimateSummary  `json:"estimate,omitempty"`
	DurationMs     int64                    `json:"duration_ms"`
	CompletedAt    string                   `json:"completed_at,omitempty"`
	Warnings       []string                 `json:"warnings"`
	Findings       []review.AdjudicatedItem `json:"findings"`
	Concerns       []review.AdjudicatedItem `json:"concerns"`
	Observations   []review.AdjudicatedItem `json:"observations"`
	Dismissed      []review.DismissedItem   `json:"dismissed"`
	CoverageAudit  review.CoverageAudit     `json:"coverage_audit"`
	FlaggedOutputs []review.FlaggedOutput   `json:"flagged_outputs"`
	SourceCharters map[string]string        `json:"source_charters,omitempty"`
	RuleAliases    map[string]string        `json:"rule_aliases,omitempty"`
}

// RenderJSON serializes res as a deterministic, schema_version: 1 JSON artifact.
// It defensively calls review.NormalizeResult so all slices (including nested
// coverage_audit slices) serialize as [] (never null) and items carry canonical
// ordering and sequential A-001.. IDs.
func RenderJSON(res review.Result) ([]byte, error) {
	norm := review.NormalizeResult(res)

	payload := JSONReport{
		SchemaVersion:  SchemaVersion,
		Mode:           string(norm.Mode),
		TargetSummary:  norm.TargetSummary,
		Provider:       norm.Provider,
		Model:          norm.Model,
		Lite:           norm.Lite,
		Charters:       norm.Charters,
		Estimate:       norm.Estimate,
		DurationMs:     norm.Duration.Milliseconds(),
		Warnings:       norm.Warnings,
		Findings:       norm.Findings,
		Concerns:       norm.Concerns,
		Observations:   norm.Observations,
		Dismissed:      norm.Dismissed,
		CoverageAudit:  norm.CoverageAudit,
		FlaggedOutputs: norm.Flagged,
		SourceCharters: norm.SourceCharterByID,
		RuleAliases:    norm.RuleAliases,
	}
	if !norm.CompletedAt.IsZero() {
		payload.CompletedAt = norm.CompletedAt.UTC().Format(time.RFC3339)
	}

	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
