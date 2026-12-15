package estimator

import (
	"fmt"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	charterCommercialViability = "copy-commercial-viability"
	charterContinuityCanon     = "copy-continuity-canon"
	charterNarrativeCoherence  = "copy-narrative-coherence"

	defaultSectionedTimeoutRetries = 1
	defaultSectionedRepairRetries  = 2
)

// SectionedPlanOptions configures zero-LLM deterministic work-breakdown
// planning and pre-launch admission for large-manuscript TargetCopy reviews.
type SectionedPlanOptions struct {
	Sections             []evidence.CopySection
	SectionMaxBytes      int64
	TotalManuscriptBytes int64
	SelectedCharters     []charter.Charter
	TaskBytes            int64
	RulesBytes           int64
	// MaxInlineBytes defaults to evidence.DefaultCaps().MaxInlineBytes if <= 0.
	MaxInlineBytes int64
	// MaxTimeoutRetries defaults to 1 if < 0; used for WorstCaseAttempts.
	MaxTimeoutRetries int
	// MaxRepairRetries defaults to 2 if < 0; used for WorstCaseAttempts.
	MaxRepairRetries int
	// ActivationReason describes why sectioned copy mode activated (e.g.,
	// oversized target file, combined primary inline overflow, or explicit
	// section_bytes override) and is included in Plan.Guidance when non-empty.
	ActivationReason string
	// SkipStage3 omits global Stage 3 passes (len(SelectedCharters)) from
	// WorstCaseAttempts when Stage 3 cross-challenge is skipped (e.g., --lite mode).
	SkipStage3 bool
}

// BuildSectionedPlan computes ONE deterministic work-breakdown plan shared by
// Estimate and Review, enforcing zero-assigned-section and pre-launch budget
// admission guards before any LLM call is made.
//
// Returns (nil, nil) when len(opts.Sections) <= 1 (single-pass mode).
//
// WorstCaseAttempts formula:
//
//	retryFactor := 1 + maxTimeoutRetries + maxRepairRetries
//	stage3Passes := len(SelectedCharters) // 0 when SkipStage3 is true
//	WorstCaseAttempts = (TotalStage2Invocations + stage3Passes + 1) * retryFactor
//
// accounting for all Stage 2A + 2B invocations, global Stage 3 (1 pass per
// selected charter, omitted when SkipStage3 is true), and Stage 4 (1 pass).
func BuildSectionedPlan(opts SectionedPlanOptions) (*evidence.SectionedPlan, error) {
	k := len(opts.Sections)
	if k <= 1 {
		return nil, nil
	}
	if k > evidence.MaxSections {
		return nil, fmt.Errorf(
			"%w: section count %d exceeds max_sections (%d)",
			secerr.ErrValidation, k, evidence.MaxSections,
		)
	}
	if len(opts.SelectedCharters) == 0 {
		return nil, fmt.Errorf("%w: selected charters must not be empty", secerr.ErrValidation)
	}
	if opts.TaskBytes < 0 || opts.RulesBytes < 0 {
		return nil, fmt.Errorf(
			"%w: task/rules bytes must be non-negative (task=%d, rules=%d)",
			secerr.ErrValidation, opts.TaskBytes, opts.RulesBytes,
		)
	}

	maxInlineBytes := opts.MaxInlineBytes
	if maxInlineBytes <= 0 {
		maxInlineBytes = evidence.DefaultCaps().MaxInlineBytes
	}
	maxTimeoutRetries := opts.MaxTimeoutRetries
	if maxTimeoutRetries < 0 {
		maxTimeoutRetries = defaultSectionedTimeoutRetries
	}
	maxRepairRetries := opts.MaxRepairRetries
	if maxRepairRetries < 0 {
		maxRepairRetries = defaultSectionedRepairRetries
	}

	sectionsCopy := make([]evidence.CopySection, k)
	allSectionIDs := make([]string, k)
	sectionInlineBytes := make(map[string]int64, k)
	var summedManuscriptBytes int64
	for i, sec := range opts.Sections {
		if sec.ID == "" {
			sec.ID = fmt.Sprintf("S%d", i+1)
		}
		sectionsCopy[i] = sec
		allSectionIDs[i] = sec.ID
		inlineBytes := sec.SerializedInlineBytes
		if inlineBytes == 0 && sec.TotalBytes > 0 {
			inlineBytes = sec.TotalBytes
		}
		sectionInlineBytes[sec.ID] = inlineBytes
		summedManuscriptBytes += sec.TotalBytes
	}

	totalManuscriptBytes := opts.TotalManuscriptBytes
	if totalManuscriptBytes <= 0 {
		totalManuscriptBytes = summedManuscriptBytes
	}

	bookendIDs := allSectionIDs
	if k > 2 {
		bookendIDs = []string{allSectionIDs[0], allSectionIDs[k-1]}
	}

	assignments := make([]evidence.SectionAssignment, 0, len(opts.SelectedCharters))
	synthesisCharters := make([]string, 0, 2)
	assignedCount := make(map[string]int, k)

	var stage2AInvocations int
	var stage2AInputBytes int64
	perCallOverhead := evidence.WorstCaseSynthesisOverheadBytes(0, 0, 0)

	for _, c := range opts.SelectedCharters {
		var assigned []string
		if c.ID == charterCommercialViability {
			assigned = append([]string(nil), bookendIDs...)
		} else {
			assigned = append([]string(nil), allSectionIDs...)
		}

		includesSynthesis := c.ID == charterContinuityCanon || c.ID == charterNarrativeCoherence
		if includesSynthesis {
			synthesisCharters = append(synthesisCharters, c.ID)
		}

		assignments = append(assignments, evidence.SectionAssignment{
			CharterID:                     c.ID,
			SectionIDs:                    assigned,
			IncludesCrossSectionSynthesis: includesSynthesis,
		})

		stage2AInvocations += len(assigned)
		for _, sid := range assigned {
			assignedCount[sid]++
			stage2AInputBytes += perCallOverhead + opts.TaskBytes + opts.RulesBytes + sectionInlineBytes[sid]
		}
	}

	// Zero-assigned-section guard (BAR A-006): every section S1..SK must have >= 1 charter.
	var unassigned []string
	for _, sid := range allSectionIDs {
		if assignedCount[sid] == 0 {
			unassigned = append(unassigned, sid)
		}
	}
	if len(unassigned) > 0 {
		return nil, fmt.Errorf(
			"%w: sections with zero assigned charters: %s (include at least one full-coverage copy charter)",
			secerr.ErrValidation, strings.Join(unassigned, ", "),
		)
	}

	totalStage2Invocations := stage2AInvocations + len(synthesisCharters)

	stage2BPerCallBytes := opts.TaskBytes + opts.RulesBytes + evidence.WorstCaseSynthesisOverheadBytes(
		k, evidence.MaxLedgerBytesPerSection, 0,
	)
	totalPlannedInputBytes := stage2AInputBytes + int64(len(synthesisCharters))*stage2BPerCallBytes

	// Pre-launch admission guard 1: invocation cap.
	if totalStage2Invocations > evidence.MaxSectionedInvocations {
		return nil, fmt.Errorf(
			"%w: sectioned plan requires %d Stage 2 invocations, exceeding invocation limit (%d)",
			secerr.ErrValidation, totalStage2Invocations, evidence.MaxSectionedInvocations,
		)
	}

	// Pre-launch admission guard 2: total planned input bytes cap.
	if totalPlannedInputBytes > evidence.MaxSectionedInputBytes {
		return nil, fmt.Errorf(
			"%w: sectioned plan requires %d bytes, exceeding planned input bytes limit (%d bytes)",
			secerr.ErrValidation, totalPlannedInputBytes, evidence.MaxSectionedInputBytes,
		)
	}

	// Pre-launch admission guard 3: Stage 2B/3/4 inline budget (shared worst-case measurement).
	synthesisAdmissionBytes := opts.TaskBytes + opts.RulesBytes + evidence.WorstCaseSynthesisOverheadBytes(
		k, evidence.MaxLedgerBytesPerSection, evidence.Stage34FindingsReserveBytes,
	)
	if synthesisAdmissionBytes > maxInlineBytes {
		return nil, fmt.Errorf(
			"%w: sectioned plan requires %d bytes for synthesis/Stage 3/4 inline budget (limit %d bytes; reduce --rules size or increase --section-bytes)",
			secerr.ErrValidation, synthesisAdmissionBytes, maxInlineBytes,
		)
	}

	retryFactor := 1 + maxTimeoutRetries + maxRepairRetries
	stage3Passes := len(opts.SelectedCharters)
	if opts.SkipStage3 {
		stage3Passes = 0
	}
	worstCaseAttempts := (totalStage2Invocations + stage3Passes + 1) * retryFactor

	activationPrefix := "Sectioned copy review activated"
	if reason := strings.TrimSpace(opts.ActivationReason); reason != "" {
		activationPrefix = fmt.Sprintf("Sectioned copy review activated (%s)", reason)
	}
	guidance := fmt.Sprintf(
		"%s: manuscript (%d bytes) split into %d sections (target <= %d bytes/section) "+
			"requiring %d Stage 2 invocations (%d Stage 2A + %d Stage 2B synthesis), %d planned input bytes, and up to %d worst-case attempts. "+
			"Override panel or chunking with --charters, --section-bytes, or targeted per-section dispatch.",
		activationPrefix,
		totalManuscriptBytes,
		k,
		opts.SectionMaxBytes,
		totalStage2Invocations,
		stage2AInvocations,
		len(synthesisCharters),
		totalPlannedInputBytes,
		worstCaseAttempts,
	)

	return &evidence.SectionedPlan{
		Sections:               sectionsCopy,
		SectionMaxBytes:        opts.SectionMaxBytes,
		TotalManuscriptBytes:   totalManuscriptBytes,
		Assignments:            assignments,
		SynthesisCharters:      synthesisCharters,
		TotalStage2Invocations: totalStage2Invocations,
		WorstCaseAttempts:      worstCaseAttempts,
		TotalPlannedInputBytes: totalPlannedInputBytes,
		Guidance:               guidance,
	}, nil
}
