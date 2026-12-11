// Package estimator implements the pure deterministic upfront Estimator for
// Council of Skeptics: Phase A pre-stage input classification (ClassifyInputs)
// and Phase B post-stage scope scoring, activation-signal matching, and
// 3-tier priority panel selection (Estimate).
package estimator

import (
	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
)

// ScopeTier classifies the size of the staged review target.
type ScopeTier string

const (
	ScopeSmall    ScopeTier = "small"
	ScopeStandard ScopeTier = "standard"
	ScopeLarge    ScopeTier = "large"
)

// InputClassification is the Phase A pre-stage classification derived solely
// from trusted CLI arguments (targets and diff spec).
type InputClassification struct {
	TargetKind      charter.TargetKind
	RecommendedMode evidence.Mode
}

// ScopeMetrics summarizes the size and shape of staged review inputs.
type ScopeMetrics struct {
	TargetFiles int
	DiffFiles   int
	TotalFiles  int
	TotalBytes  int64
	HasRules    bool
	HasDiff     bool
	ScanBytes   int64
}

// SignalMatch records a single matched activation signal along with whether it
// matched a path or file content and a concise, single-line redacted snippet.
type SignalMatch struct {
	Signal  string `json:"signal"`
	Kind    string `json:"kind"`    // "path" or "content"
	Context string `json:"context"` // single-line, <= 120 runes
}

// Selection describes why a charter was selected or skipped by the Estimator.
type Selection struct {
	CharterID      string
	Group          charter.Group
	Source         charter.Source
	Reason         string
	MatchedSignals []string
	SignalContexts []SignalMatch
}

// Request provides the post-stage inputs to Estimate.
type Request struct {
	Workspace        *evidence.StagedWorkspace
	OriginalTargets  []string
	RepoRoot         string
	Mode             evidence.Mode
	RecommendedMode  evidence.Mode
	TargetKind       charter.TargetKind
	Catalog          []charter.Charter
	MaxReviewers     int
	ExplicitCharters []string
}

// Result is the deterministic output of Phase B Estimate.
type Result struct {
	RecommendedMode evidence.Mode
	EffectiveMode   evidence.Mode
	TargetKind      charter.TargetKind
	ScopeTier       ScopeTier
	Metrics         ScopeMetrics
	MaxReviewers    int
	MatchedSignals  []string
	SignalContexts  []SignalMatch
	Selected        []Selection
	Skipped         []Selection
}
