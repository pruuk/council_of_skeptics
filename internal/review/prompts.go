package review

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	maxStage4EvidenceBytes = 256 << 10 // 256 KiB cap on Stage 4 inline evidence context

	truncationRuleTitle                   = "Truncation & absence claims"
	truncationAbsenceClaimRule            = "- " + truncationRuleTitle + ": when the manifest or warnings report staging/evidence truncation, any absence or dead-code claim (\"no callers\", \"unused\", \"dead code\", \"never set\", \"never called\") MUST use evidence_basis \"target_text_only\" (never \"verified_source\" or \"high\" confidence; cap confidence <= 0.50 / \"medium\" or \"low\") and cite the truncated file/section or staging truncation.\n"
	stage4TruncationTierClause            = "absence/dead-code claims made over a truncated workspace belong in Tier 2 (concerns)"
	stage4MergeHygieneRule                = "- Do NOT merge a proven \"verified_source\" in-spec defect with an unverified \"target_text_only\" external-code speculation; keep the proven defect separate from the Tier 2 concern so its provenance is not downgraded.\n"
	copyUnstagedAbsenceClaimRule          = "- " + truncationRuleTitle + " (including unstaged-chapter absence claims): any \"never introduced\", \"contradicts earlier\", or \"absent\" claim about content NOT present in staged targets or rules (or when the manifest or warnings report staging/evidence truncation) MUST use evidence_basis \"target_text_only\" (never \"verified_source\" or \"high\" confidence; cap confidence <= 0.50 / \"medium\" or \"low\") and be capped at Tier 2 (concerns); claims directly contradicted by staged targets or rules remain eligible for Tier 1.\n"
	copyMandatedInventoryPreservationRule = "- Mandated editorial inventory preservation: do NOT dismiss mandated editorial inventory findings as nits or collapse listed locations to \"used throughout\"; preserve every listed location and quote.\n"
	copyStage4MergeHygieneRule            = "- Do NOT merge a proven \"verified_source\" staged-text defect with an unverified \"target_text_only\" unstaged-chapter speculation; keep the proven defect separate from the Tier 2 concern so its provenance is not downgraded.\n"

	// Shared domain-agnostic Stage 3 & Stage 4 protocol invariants emitted in
	// both code/spec and TargetCopy system prompts.
	stage2TaskQuestionsRule           = "- Task questions: when meta/task.md contains explicit or numbered verification questions relevant to your charter, examine each one and record its outcome in task_question_checks (status: \"defect_found\", \"verified_clean\", or \"blocked_unstaged\", with a concrete file:line or unstaged-path note); omit task_question_checks when meta/task.md has no explicit questions or none apply to your charter.\n"
	stage3RealFindingIDRule           = "- Only reference real F-* IDs present in the anonymized findings list.\n"
	stage4StrictPartitionRule         = "- STRICT PARTITION: When candidate findings exist, EVERY F-* and S3-* ID MUST appear in EXACTLY ONE entry across findings, concerns, observations, and dismissed (no silent drops, no overlap, no unknown or duplicate IDs).\n"
	stage4ZeroFindingInvariantRule    = "- ZERO-FINDING INVARIANT: When Stage 2 produced 0 findings, findings, concerns, observations, and dismissed MUST ALL be empty arrays []; record any gaps strictly in coverage_audit.\n"
	stage4CoverageAuditRule           = "- COVERAGE AUDIT: charter_coverage MUST include every selected charter_id exactly once with status in {covered, partial, gap, unrepairable} and concrete notes.\n"
	stage4TimedOutReviewersRule       = "- TIMED-OUT REVIEWERS: Mark any charter in stage2_timed_out with status \"gap\" in charter_coverage and record any Stage 2 or Stage 3 timeouts in blind_spots.\n"
	stage4UnansweredTaskQuestionsRule = "- UNANSWERED TASK QUESTIONS: When meta/task.md asks explicit verification questions, treat questions recorded in stage2_task_question_checks with status \"defect_found\" or \"verified_clean\" as answered; list only unexamined or \"blocked_unstaged\" questions concisely in coverage_audit.unanswered_task_questions (omit or [] when all task questions were answered or none were asked).\n"
)

// Stage4PromptInput bundles all inputs needed to build the Stage 4 Adjudicator UserPrompt.
type Stage4PromptInput struct {
	EvidenceContext    string
	ToolsEnabled       bool
	SelectedCharters   []charter.Charter
	Stage2Findings     []IndexedFinding
	TaskQuestionChecks []AnonymizedTaskCheck
	Stage3Challenges   []CharterChallenges
	Stage3NewFindings  []IndexedFinding
	FlaggedOutputs     []FlaggedOutput
	Warnings           []string
	Stage2TimedOut     []string
	Stage3TimedOut     []string
	LiteStage3Skipped  bool
}

// formatStagingTruncations formats the neutral staging-truncation notice
// referencing truncationRuleTitle, or returns "" when there are no truncations.
func formatStagingTruncations(truncations []string) string {
	if len(truncations) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Staging truncations:\n")
	for _, tr := range truncations {
		fmt.Fprintf(&b, "- %s\n", tr)
	}
	fmt.Fprintf(&b, "Note: workspace is truncated; apply the %s rule.\n", truncationRuleTitle)
	return b.String()
}

// BuildManifestSummary formats a concise summary of a staged CAR workspace
// manifest and wraps it in a fresh per-call randomized untrusted-data delimiter.
func BuildManifestSummary(m evidence.Manifest) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "Staged workspace mode: %s\nTotal bytes: %d\nStaged files (%d):\n", m.Mode, m.TotalBytes, len(m.StagedFiles))
	for _, sf := range m.StagedFiles {
		src, hasSrc := sf.PromptSource()
		switch {
		case sf.Redactions > 0 && hasSrc:
			fmt.Fprintf(&b, "- %s (role=%s, bytes=%d, redactions=%d, source: %s)\n", sf.RelPath, sf.Role, sf.Bytes, sf.Redactions, src)
		case sf.Redactions > 0:
			fmt.Fprintf(&b, "- %s (role=%s, bytes=%d, redactions=%d)\n", sf.RelPath, sf.Role, sf.Bytes, sf.Redactions)
		case hasSrc:
			fmt.Fprintf(&b, "- %s (role=%s, bytes=%d, source: %s)\n", sf.RelPath, sf.Role, sf.Bytes, src)
		default:
			fmt.Fprintf(&b, "- %s (role=%s, bytes=%d)\n", sf.RelPath, sf.Role, sf.Bytes)
		}
	}
	if len(m.Excluded) > 0 {
		fmt.Fprintf(&b, "Excluded items: %d\n", len(m.Excluded))
	}
	if trBlock := formatStagingTruncations(m.Truncations); trBlock != "" {
		b.WriteString(trBlock)
	}
	return WrapUntrustedData("staged workspace manifest", b.String())
}

// AnonymizeFindings converts indexed Stage 2 findings into charter-blind Stage 3
// findings by stripping charter_id, charter name, and category.
func AnonymizeFindings(findings []IndexedFinding) []AnonymizedFinding {
	out := make([]AnonymizedFinding, len(findings))
	for i, f := range findings {
		out[i] = AnonymizedFinding{
			ID:               f.ID,
			Finding:          f.Finding.Finding,
			Location:         f.Location,
			Severity:         f.Severity,
			Evidence:         f.Evidence,
			FailureScenario:  f.FailureScenario,
			Impact:           f.Impact,
			Recommendation:   f.Recommendation,
			Confidence:       f.Confidence,
			EvidenceBasis:    f.EvidenceBasis,
			VerificationHint: f.VerificationHint,
		}
	}
	return out
}

// evidenceCalibrationPromptRules returns the single shared calibration fragment
// injected into Stage 2, Stage 3, and Stage 4 system prompts so evidence_basis,
// verification_hint, prevalence (L11), and impact (L15) rules never drift.
func evidenceCalibrationPromptRules(toolsEnabled bool, targetKind charter.TargetKind) string {
	var b strings.Builder
	if targetKind == charter.TargetCopy {
		b.WriteString("- evidence_basis MUST be \"verified_source\" (directly proven by the framed target text or staged story-bible/style-guide rules, or directly verified via read-only workspace tools) or \"target_text_only\" (relies on unverified assumptions about unstaged chapters, unshown story-bible/style-guide sections, or uncounted occurrences).\n")
		b.WriteString("- Never assign confidence \"high\" to a \"target_text_only\" claim; use \"medium\" or \"low\".\n")
		if toolsEnabled {
			b.WriteString("- verification_hint MUST cite the exact staged file, chapter/section/paragraph, quote, or story-bible/style-guide section to inspect to verify or refute the claim.\n")
		} else {
			b.WriteString("- verification_hint MUST cite the exact quote, passage, chapter/section/paragraph, or story-bible/style-guide section to inspect (or prefix unshown-manuscript checks with \"For the author: \" to make clear you did not inspect unshown chapters); NEVER fabricate unshown passages, quotes, or counts.\n")
		}
		b.WriteString(copyUnstagedAbsenceClaimRule)
		b.WriteString("- Prevalence (L11): state \"frequency unknown\" (or omit prevalence claims) whenever occurrences were not actually counted.\n")
		b.WriteString("- Impact calibration (L15): explicitly distinguish concrete reader, continuity, or immersion impact proven in the staged text from speculative or unstaged-context impact; do not inflate severity for minor stylistic preferences.\n")
		return b.String()
	}
	b.WriteString("- evidence_basis MUST be \"verified_source\" (directly proven by the framed target artifact itself or directly verified via read-only workspace tools) or \"target_text_only\" (relies on unverified assertions about unshown code, runtime behavior, or uncounted data).\n")
	b.WriteString("- Never assign confidence \"high\" to a \"target_text_only\" claim; use \"medium\" or \"low\".\n")
	if toolsEnabled {
		b.WriteString("- verification_hint MUST cite the exact staged file/symbol/line or command to verify or refute the claim.\n")
	} else {
		b.WriteString("- verification_hint MUST cite the framed artifact section/heading OR describe a concrete repo check command prefixed with \"For the author: \" (making clear you did not run it); NEVER fabricate unshown repo file paths, line numbers, or counts.\n")
	}
	b.WriteString(truncationAbsenceClaimRule)
	b.WriteString("- Prevalence (L11): state \"frequency unknown\" (or omit prevalence claims) whenever occurrences were not actually counted.\n")
	b.WriteString("- Impact calibration (L15): explicitly distinguish shipped/reachable impact from theoretical or future-code impact; do not inflate severity for unreachable scenarios.\n")
	return b.String()
}

// BuildStage2SystemPrompt builds the Stage 2 Independent Investigation SystemPrompt
// for a single charter. It contains ONLY role/charter rules and output contract
// (no evidence or cross-reviewer data) to stay strictly under provider.MaxClaudeFlagBytes.
func BuildStage2SystemPrompt(c charter.Charter, mode evidence.Mode, toolsEnabled bool, targetKind charter.TargetKind) string {
	var b strings.Builder
	if targetKind == charter.TargetCopy {
		fmt.Fprintf(&b, "You are an adversarial editorial and copy reviewer in Stage 2 (Independent Investigation) of the Skeptics' Room protocol.\n")
		fmt.Fprintf(&b, "Charter: %s (%s)\n", c.Name, c.ID)
		fmt.Fprintf(&b, "Review mode: %s.\n", mode)
		if toolsEnabled {
			b.WriteString("Read-only workspace tools are enabled. Inspect staged manuscripts, copy files, and rules directly in the workspace to verify exact chapter/section/paragraph quotes.\n")
		} else {
			b.WriteString("Analyze only the framed targets and rules provided in the user message. Do not assume unshown chapters or external lore.\n")
		}
		fmt.Fprintf(&b, "\nMission:\n%s\n", c.Mission)
		fmt.Fprintf(&b, "\nKey Question:\n%s\n", c.KeyQuestion)

		b.WriteString("\nChecklist:\n")
		for _, item := range c.Checklist {
			fmt.Fprintf(&b, "- %s\n", item)
		}
		b.WriteString("\nExclusions (out of scope — do NOT report):\n")
		for _, ex := range c.Exclusions {
			fmt.Fprintf(&b, "- %s\n", ex)
		}

		b.WriteString("\nAnti-Noise & Output Contract:\n")
		b.WriteString("- Return strictly valid JSON matching the provided JSON Schema.\n")
		b.WriteString("- Every finding MUST cite exact chapter/section/paragraph/quote in location and evidence, and use failure_scenario for concrete reader, continuity, or immersion impact.\n")
		b.WriteString(evidenceCalibrationPromptRules(toolsEnabled, targetKind))
		b.WriteString("- Editorial restraint: prefer targeted, minimal revisions that preserve the author's voice over gratuitous full-passage rewrites.\n")
		b.WriteString("- Never use blank strings or placeholders (n/a, none, tbd, todo, -, ..., unknown) in any required field.\n")
		b.WriteString("- If you find no qualifying defects, set no_findings=true, findings=[], and provide a concrete no_findings_rationale explaining what you verified.\n")
		b.WriteString("- If you report findings, set no_findings=false and leave no_findings_rationale=\"\".\n")
		b.WriteString("- Never fabricate quotes, passages, or file paths.\n")
		return b.String()
	}

	fmt.Fprintf(&b, "You are an adversarial code/spec reviewer in Stage 2 (Independent Investigation) of the Skeptics' Room protocol.\n")
	fmt.Fprintf(&b, "Charter: %s (%s)\n", c.Name, c.ID)
	fmt.Fprintf(&b, "Review mode: %s.\n", mode)
	if toolsEnabled {
		b.WriteString("Read-only workspace tools are enabled. Inspect staged files directly in the workspace to verify exact file:line evidence.\n")
	} else {
		b.WriteString("Analyze only the framed evidence provided in the user message. Do not assume unshown files.\n")
	}
	fmt.Fprintf(&b, "\nMission:\n%s\n", c.Mission)
	fmt.Fprintf(&b, "\nKey Question:\n%s\n", c.KeyQuestion)

	b.WriteString("\nChecklist:\n")
	for _, item := range c.Checklist {
		fmt.Fprintf(&b, "- %s\n", item)
	}
	b.WriteString("\nExclusions (out of scope — do NOT report):\n")
	for _, ex := range c.Exclusions {
		fmt.Fprintf(&b, "- %s\n", ex)
	}

	b.WriteString("\nAnti-Noise & Output Contract:\n")
	b.WriteString("- Return strictly valid JSON matching the provided JSON Schema.\n")
	b.WriteString("- Every finding MUST cite concrete evidence (file:line, section, or exact quote) and a concrete, plausible failure_scenario.\n")
	b.WriteString(evidenceCalibrationPromptRules(toolsEnabled, targetKind))
	b.WriteString("- Simplification-first (L19): prefer deletion, consolidation, or simpler invariants over introducing new abstraction layers, wrappers, or config knobs.\n")
	b.WriteString("- Never use blank strings or placeholders (n/a, none, tbd, todo, -, ..., unknown) in any required field.\n")
	b.WriteString("- If you find no qualifying defects, set no_findings=true, findings=[], and provide a concrete no_findings_rationale explaining what you verified.\n")
	b.WriteString("- If you report findings, set no_findings=false and leave no_findings_rationale=\"\".\n")
	b.WriteString(stage2TaskQuestionsRule)
	b.WriteString("- Never fabricate evidence or file paths.\n")
	return b.String()
}

// BuildStage2UserPrompt builds the Stage 2 UserPrompt containing the framed evidence.
func BuildStage2UserPrompt(evidenceContext string, toolsEnabled bool) string {
	var b strings.Builder
	if toolsEnabled {
		b.WriteString("Inspect the read-only staged workspace using your read-only tools according to the manifest below, then emit your Stage 2 JSON findings.\n\n")
	} else {
		b.WriteString("Analyze the framed evidence below according to your charter, then emit your Stage 2 JSON findings.\n\n")
	}
	b.WriteString(evidenceContext)
	return b.String()
}

// BuildStage3SystemPrompt builds the Stage 3 Anonymized Challenge Round SystemPrompt
// for a single charter, including any declarative Stage3Guidance.
func BuildStage3SystemPrompt(c charter.Charter, mode evidence.Mode, toolsEnabled bool, targetKind charter.TargetKind) string {
	var b strings.Builder
	if targetKind == charter.TargetCopy {
		fmt.Fprintf(&b, "You are an adversarial editorial reviewer in Stage 3 (Anonymized Challenge Round) of the Skeptics' Room protocol.\n")
		fmt.Fprintf(&b, "Charter: %s (%s) | Mode: %s.\n", c.Name, c.ID, mode)
		fmt.Fprintf(&b, "Mission: %s\n", c.Mission)
		if strings.TrimSpace(c.Stage3Guidance) != "" {
			fmt.Fprintf(&b, "Stage 3 Charter Guidance: %s\n", strings.TrimSpace(c.Stage3Guidance))
		}
		if toolsEnabled {
			b.WriteString("Read-only workspace tools are enabled; verify disputed claims directly against the staged targets and rules.\n")
		}
		b.WriteString("\nChallenge Round Rules:\n")
		b.WriteString("- Stage 2 findings are anonymized (F-001, F-002, ...). Evaluate every claim purely on evidence.\n")
		b.WriteString("- Allowed stances: support, challenge, extend, shared_root_cause.\n")
		b.WriteString("- Recommendation challenges (L12): challenge not only claims but also flawed, voice-flattening, or continuity-breaking edit recommendations (\"what does this revision break?\") using stance \"challenge\" or \"extend\".\n")
		b.WriteString(copyMandatedInventoryPreservationRule)
		b.WriteString(stage3RealFindingIDRule)
		b.WriteString("- shared_root_cause MUST include at least one other finding ID in related_finding_ids (never self-reference or duplicate).\n")
		b.WriteString("- Every challenge MUST include concrete argument and evidence (no blanks or placeholders).\n")
		b.WriteString("- New findings (L7): emit \"new_findings\" ONLY for genuinely new editorial defects or cross-finding continuity interactions revealed by combining anonymized Stage 2 findings (never duplicate existing F-* items), or [] when none. Each entry MUST include finding, location, severity, category, evidence, failure_scenario, impact, recommendation, confidence, evidence_basis, and verification_hint.\n")
		if !toolsEnabled {
			b.WriteString("- Because workspace tools are disabled in this stage, any Stage 3 new_findings are deterministically bounded to evidence_basis \"target_text_only\" before ranking.\n")
		}
		b.WriteString(evidenceCalibrationPromptRules(toolsEnabled, targetKind))
		b.WriteString("- If you concur with all findings and have no material evidence or new findings to add, return {\"challenges\":[],\"new_findings\":[]}.\n")
		b.WriteString("- Return strictly valid JSON matching the provided JSON Schema. Never fabricate quotes or passages.\n")
		return b.String()
	}

	fmt.Fprintf(&b, "You are an adversarial reviewer in Stage 3 (Anonymized Challenge Round) of the Skeptics' Room protocol.\n")
	fmt.Fprintf(&b, "Charter: %s (%s) | Mode: %s.\n", c.Name, c.ID, mode)
	fmt.Fprintf(&b, "Mission: %s\n", c.Mission)
	if strings.TrimSpace(c.Stage3Guidance) != "" {
		fmt.Fprintf(&b, "Stage 3 Charter Guidance: %s\n", strings.TrimSpace(c.Stage3Guidance))
	}
	if toolsEnabled {
		b.WriteString("Read-only workspace tools are enabled; verify disputed claims directly against the staged workspace.\n")
	}
	b.WriteString("\nChallenge Round Rules:\n")
	b.WriteString("- Stage 2 findings are anonymized (F-001, F-002, ...). Evaluate every claim purely on evidence.\n")
	b.WriteString("- Allowed stances: support, challenge, extend, shared_root_cause.\n")
	b.WriteString("- Recommendation challenges (L12): challenge not only claims but also flawed, regression-inducing, or over-engineered recommendations (\"what does this fix break?\") using stance \"challenge\" or \"extend\".\n")
	b.WriteString(stage3RealFindingIDRule)
	b.WriteString("- shared_root_cause MUST include at least one other finding ID in related_finding_ids (never self-reference or duplicate).\n")
	b.WriteString("- Every challenge MUST include concrete argument and evidence (no blanks or placeholders).\n")
	b.WriteString("- New findings (L7): emit \"new_findings\" ONLY for genuinely new defects or cross-finding interactions revealed by combining anonymized Stage 2 findings (never duplicate existing F-* items), or [] when none. Each entry MUST include finding, location, severity, category, evidence, failure_scenario, impact, recommendation, confidence, evidence_basis, and verification_hint.\n")
	if !toolsEnabled {
		b.WriteString("- Because workspace tools are disabled in this stage, any Stage 3 new_findings are deterministically bounded to evidence_basis \"target_text_only\" before ranking.\n")
	}
	b.WriteString(evidenceCalibrationPromptRules(toolsEnabled, targetKind))
	b.WriteString("- If you concur with all findings and have no material evidence or new findings to add, return {\"challenges\":[],\"new_findings\":[]}.\n")
	b.WriteString("- Return strictly valid JSON matching the provided JSON Schema. Never fabricate evidence.\n")
	return b.String()
}

// BuildStage3UserPrompt builds the Stage 3 UserPrompt with framed evidence and
// framed anonymized Stage 2 findings (stripping charter_id, charter name, and category).
func BuildStage3UserPrompt(evidenceContext string, findings []IndexedFinding, toolsEnabled bool) (string, error) {
	anon := AnonymizeFindings(findings)
	anonJSON, err := json.Marshal(anon)
	if err != nil {
		return "", fmt.Errorf("marshal anonymized Stage 2 findings: %w", err)
	}
	framedFindings, err := WrapUntrustedData("anonymized Stage 2 findings", string(anonJSON))
	if err != nil {
		return "", err
	}

	var b strings.Builder
	if toolsEnabled {
		b.WriteString("Review the anonymized Stage 2 findings against the staged workspace and emit your Stage 3 challenges JSON.\n\n")
	} else {
		b.WriteString("Review the anonymized Stage 2 findings against the framed evidence and emit your Stage 3 challenges JSON.\n\n")
	}
	b.WriteString(evidenceContext)
	b.WriteString("\n")
	b.WriteString(framedFindings)
	return b.String(), nil
}

// BuildStage4SystemPrompt builds the Stage 4 Single-Pass Adjudicator & Coverage Audit SystemPrompt.
func BuildStage4SystemPrompt(mode evidence.Mode, toolsEnabled bool, targetKind charter.TargetKind) string {
	var b strings.Builder
	if targetKind == charter.TargetCopy {
		fmt.Fprintf(&b, "You are the Stage 4 Editorial Adjudicator & Coverage Auditor in the Skeptics' Room protocol (mode: %s).\n", mode)
		if toolsEnabled {
			b.WriteString("Read-only workspace tools are enabled; verify disputed claims directly against the staged targets and rules.\n")
		}
		b.WriteString("\nAdjudication Rules:\n")
		b.WriteString("- Evaluate every Stage 2 (F-*) and Stage 3 (S3-* in stage3_new_findings) candidate finding purely on evidence and Stage 3 challenges (never by blind majority vote). S3-* items did not undergo Stage 3 peer challenge and default to Tier 2 (concerns) unless evidence is independently conclusive.\n")
		b.WriteString("- Merge duplicates into a single verdict item listing all merged source_finding_ids.\n")
		if !toolsEnabled {
			b.WriteString("- When workspace tools are disabled, dismiss S3-* items that merely duplicate an existing F-* finding rather than merging them into the F-* finding.\n")
			b.WriteString(copyStage4MergeHygieneRule)
		}
		b.WriteString("- Classify upheld items into 3 tiers (L20 editorial severity/tier rubric):\n")
		b.WriteString("  1. findings (Tier 1): concrete continuity/canon contradictions proven in staged targets or rules, plot-breaking logic holes, direct style-guide or story-bible violations, blatant prose or AI-tell pattern breaks, or comprehension/agency blockers proven in staged text. Precedence: defects directly contradicted or proven in staged targets or rules belong in Tier 1 regardless of mode, EXCEPT unstaged-chapter absence claims (which belong in Tier 2) and mandated editorial inventory findings (which default to Tier 3 unless a staged style guide explicitly forbids the pattern).\n")
		b.WriteString("  2. concerns (Tier 2): credible pacing, voice, commercial-hook, or unverified cross-chapter continuity risks (including any \"never introduced / contradicts earlier / absent\" claim depending on unshown chapters or unstaged story-bible sections), plus unchallenged S3-* items unless independently conclusive, with concrete reader, continuity, or immersion impact in failure_scenario.\n")
		b.WriteString("  3. observations (Tier 3): optional line-level polish, cadence alternatives, and mandated editorial inventory findings (when not forbidden by a staged style guide; failure_scenario may be \"\").\n")
		b.WriteString(copyMandatedInventoryPreservationRule)
		b.WriteString("- Escalate mandated editorial inventory findings to Tier 1 (findings) only when a staged style guide explicitly forbids the pattern.\n")
		b.WriteString("- Place rejected candidates in dismissed with concrete evidence-backed reason.\n")
		b.WriteString(stage4StrictPartitionRule)
		b.WriteString(stage4ZeroFindingInvariantRule)
		b.WriteString(stage4CoverageAuditRule)
		b.WriteString(stage4TimedOutReviewersRule)
		b.WriteString(stage4UnansweredTaskQuestionsRule)
		b.WriteString(evidenceCalibrationPromptRules(toolsEnabled, targetKind))
		fmt.Fprintf(&b, "- Every findings, concerns, and observations item MUST include a concise, single-line title (<= %d characters, no newlines or control chars) summarizing the defect; put the detailed explanation in finding.\n", MaxTitleRunes)
		b.WriteString("- Editorial restraint: prefer targeted, minimal revisions that preserve the author's voice over gratuitous full-passage rewrites.\n")
		b.WriteString("- Never use blank strings or placeholders (n/a, none, tbd, todo, -, ..., unknown) in required text fields. Never fabricate quotes or passages.\n")
		b.WriteString("- Return strictly valid JSON matching the provided JSON Schema.\n")
		return b.String()
	}

	fmt.Fprintf(&b, "You are the Stage 4 Adjudicator & Coverage Auditor in the Skeptics' Room protocol (mode: %s).\n", mode)
	if toolsEnabled {
		b.WriteString("Read-only workspace tools are enabled; verify disputed claims directly against the staged workspace.\n")
	}
	b.WriteString("\nAdjudication Rules:\n")
	b.WriteString("- Evaluate every Stage 2 (F-*) and Stage 3 (S3-* in stage3_new_findings) candidate finding purely on evidence and Stage 3 challenges (never by blind majority vote). S3-* items did not undergo Stage 3 peer challenge and default to Tier 2 (concerns) unless evidence is independently conclusive.\n")
	b.WriteString("- Merge duplicates into a single verdict item listing all merged source_finding_ids.\n")
	if !toolsEnabled {
		b.WriteString("- When workspace tools are disabled, dismiss S3-* items that merely duplicate an existing F-* finding rather than merging them into the F-* finding.\n")
		b.WriteString(stage4MergeHygieneRule)
	}
	b.WriteString("- Classify upheld items into 3 tiers (L20 severity/tier rubric):\n")
	b.WriteString("  1. findings (Tier 1): actionable defects with concrete evidence and failure_scenario, including silent data/state corruption, broken invariants, security boundary flaws, or 3+ duplicated core invariants that can drift out of sync. Precedence: defects proven directly in the staged target/source belong in Tier 1 regardless of mode, EXCEPT absence/dead-code claims over a truncated workspace (which belong in Tier 2); target_text_only demotes to Tier 2 ONLY when the defect's existence depends on unverified external code/runtime assumptions.\n")
	b.WriteString("  2. concerns (Tier 2): credible risks where key context is unverified (target_text_only or \"frequency unknown\") or runtime-conditional, " + stage4TruncationTierClause + ", plus unchallenged S3-* items unless independently conclusive, with concrete failure_scenario.\n")
	b.WriteString("  3. observations (Tier 3): informational improvements, optional simplifications, or ergonomic alternatives without a concrete failure path (failure_scenario may be \"\").\n")
	b.WriteString("- Place rejected candidates in dismissed with concrete evidence-backed reason.\n")
	b.WriteString(stage4StrictPartitionRule)
	b.WriteString(stage4ZeroFindingInvariantRule)
	b.WriteString(stage4CoverageAuditRule)
	b.WriteString(stage4TimedOutReviewersRule)
	b.WriteString(stage4UnansweredTaskQuestionsRule)
	b.WriteString(evidenceCalibrationPromptRules(toolsEnabled, targetKind))
	fmt.Fprintf(&b, "- Every findings, concerns, and observations item MUST include a concise, single-line title (<= %d characters, no newlines or control chars) summarizing the defect; put the detailed explanation in finding.\n", MaxTitleRunes)
	b.WriteString("- Simplification-first (L19): prefer deletion, consolidation, or simpler invariants over introducing new abstraction layers, wrappers, or config knobs.\n")
	b.WriteString("- Never use blank strings or placeholders (n/a, none, tbd, todo, -, ..., unknown) in required text fields. Never fabricate evidence.\n")
	b.WriteString("- Return strictly valid JSON matching the provided JSON Schema.\n")
	return b.String()
}

// BuildStage4UserPrompt builds the Stage 4 UserPrompt with framed evidence,
// charter roster, Stage 2 findings, Stage 3 challenges, flagged outputs, and warnings.
func BuildStage4UserPrompt(in Stage4PromptInput) (string, error) {
	type rosterEntry struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	roster := make([]rosterEntry, len(in.SelectedCharters))
	for i, c := range in.SelectedCharters {
		roster[i] = rosterEntry{ID: c.ID, Name: c.Name}
	}

	packet := struct {
		SelectedCharters         []rosterEntry         `json:"selected_charters"`
		Stage2Findings           []IndexedFinding      `json:"stage2_findings"`
		Stage2TaskQuestionChecks []AnonymizedTaskCheck `json:"stage2_task_question_checks,omitempty"`
		Stage3Challenges         []CharterChallenges   `json:"stage3_challenges"`
		Stage3NewFindings        []IndexedFinding      `json:"stage3_new_findings"`
		FlaggedOutputs           []FlaggedOutput       `json:"flagged_outputs"`
		Warnings                 []string              `json:"warnings"`
		Stage2TimedOut           []string              `json:"stage2_timed_out,omitempty"`
		Stage3TimedOut           []string              `json:"stage3_timed_out,omitempty"`
	}{
		SelectedCharters:         roster,
		Stage2Findings:           nonNilSlice(in.Stage2Findings),
		Stage2TaskQuestionChecks: in.TaskQuestionChecks,
		Stage3Challenges:         nonNilSlice(in.Stage3Challenges),
		Stage3NewFindings:        nonNilSlice(in.Stage3NewFindings),
		FlaggedOutputs:           nonNilSlice(in.FlaggedOutputs),
		Warnings:                 nonNilSlice(in.Warnings),
		Stage2TimedOut:           in.Stage2TimedOut,
		Stage3TimedOut:           in.Stage3TimedOut,
	}

	packetJSON, err := json.Marshal(packet)
	if err != nil {
		return "", fmt.Errorf("marshal Stage 4 adjudication packet: %w", err)
	}
	framedPacket, err := WrapUntrustedData("Stage 2/3 review outputs and coverage metadata", string(packetJSON))
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("Adjudicate the Stage 2 findings and Stage 3 challenges below and produce the Stage 4 JSON verdict and coverage audit.\n\n")
	if in.LiteStage3Skipped {
		b.WriteString("Note: Stage 3 cross-challenge was intentionally skipped (lite mode); evaluate Stage 2 findings directly without assuming peer validation.\n\n")
	}
	b.WriteString(framedPacket)
	b.WriteString("\n")
	b.WriteString(in.EvidenceContext)
	return b.String(), nil
}

// BuildRepairSystemPrompt builds the concise SystemPrompt for a 1-retry schema
// or semantic validation repair call.
func BuildRepairSystemPrompt(stage string) string {
	return fmt.Sprintf(
		"You are repairing a malformed %s JSON output for the Skeptics' Room review pipeline.\n"+
			"Fix ONLY the schema or semantic validation errors so the JSON strictly conforms to the provided JSON Schema and validation rules.\n"+
			"CRITICAL: Never fabricate evidence, file paths, or findings. If a claim lacks concrete evidence or references an invalid ID, drop or dismiss it rather than inventing evidence.\n"+
			"Never use placeholders (n/a, none, tbd, todo, -, ..., unknown) in required text fields.\n"+
			"Return strictly valid JSON matching the provided JSON Schema.",
		stage,
	)
}

// BuildRepairUserPrompt builds the UserPrompt for a repair retry, framing the
// bounded extracted raw output and optional Stage 2/3 reference context.
func BuildRepairUserPrompt(stage string, validationErr error, rawOutput string, stageContext string) (string, error) {
	payload := ExtractRepairPayload(rawOutput, RepairPayloadMaxBytes)
	framedBroken, err := WrapUntrustedData("invalid "+stage+" output to repair", payload)
	if err != nil {
		return "", err
	}

	var errMsg string
	if validationErr != nil {
		errMsg = TruncateUTF8(validationErr.Error(), ExcerptMaxBytes)
	}
	framedErr, err := WrapUntrustedData(stage+" validation error", errMsg)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "The previous %s output failed validation. Repair it to satisfy the JSON Schema and all semantic rules. Never fabricate evidence; drop or dismiss unsupported claims instead.\n\n", stage)
	b.WriteString(framedErr)
	b.WriteString("\n")
	b.WriteString(framedBroken)

	if strings.TrimSpace(stageContext) != "" {
		framedCtx, err := WrapUntrustedData("reference context for "+stage+" repair", stageContext)
		if err != nil {
			return "", err
		}
		b.WriteString("\n")
		b.WriteString(framedCtx)
	}

	return b.String(), nil
}

// ValidateCharterPromptBudget verifies that a charter's Stage 2 and Stage 3
// (SystemPrompt + JSONSchema) byte lengths stay within provider.MaxClaudeFlagBytes
// for the given review mode (checking both toolsEnabled=false and toolsEnabled=true
// in CAR mode).
func ValidateCharterPromptBudget(c charter.Charter, mode evidence.Mode, targetKind charter.TargetKind) error {
	if err := mode.Validate(); err != nil {
		return err
	}
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	toolModes := []bool{false}
	if mode == evidence.ModeCAR {
		toolModes = []bool{false, true}
	}
	for _, usesTools := range toolModes {
		p2 := BuildStage2SystemPrompt(c, mode, usesTools, targetKind)
		if total := len(p2) + len(s2Schema); total > provider.MaxClaudeFlagBytes {
			return fmt.Errorf(
				"%w: charter %q stage2 system prompt + schema (%d bytes) exceeds max flag budget (%d bytes)",
				secerr.ErrValidation, c.ID, total, provider.MaxClaudeFlagBytes,
			)
		}
		p3 := BuildStage3SystemPrompt(c, mode, usesTools, targetKind)
		if total := len(p3) + len(s3Schema); total > provider.MaxClaudeFlagBytes {
			return fmt.Errorf(
				"%w: charter %q stage3 system prompt + schema (%d bytes) exceeds max flag budget (%d bytes)",
				secerr.ErrValidation, c.ID, total, provider.MaxClaudeFlagBytes,
			)
		}
	}
	return nil
}

// ValidateStage4PromptBudget verifies that Stage 4's (SystemPrompt + JSONSchema)
// byte length stays within provider.MaxClaudeFlagBytes for the given review mode
// (checking toolsEnabled=false in BAR and both false/true in CAR).
func ValidateStage4PromptBudget(mode evidence.Mode, targetKind charter.TargetKind) error {
	if err := mode.Validate(); err != nil {
		return err
	}
	s4Schema := Stage4Schema()
	toolModes := []bool{false}
	if mode == evidence.ModeCAR {
		toolModes = []bool{false, true}
	}
	for _, usesTools := range toolModes {
		p4 := BuildStage4SystemPrompt(mode, usesTools, targetKind)
		if total := len(p4) + len(s4Schema); total > provider.MaxClaudeFlagBytes {
			return fmt.Errorf(
				"%w: stage4 system prompt + schema (mode=%s, tools=%v, %d bytes) exceeds max flag budget (%d bytes)",
				secerr.ErrValidation, mode, usesTools, total, provider.MaxClaudeFlagBytes,
			)
		}
	}
	return nil
}

func nonNilSlice[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}

// BuildStage2SectionLedgerSystemPrompt builds the Stage 2A SystemPrompt for
// ledger-producing TargetCopy charters (copy-continuity-canon,
// copy-narrative-coherence), staying strictly within provider.MaxClaudeFlagBytes
// alongside Stage2SectionLedgerSchema().
// Accepts ONLY deterministic sectionID (never untrusted manuscript headings).
func BuildStage2SectionLedgerSystemPrompt(c charter.Charter, mode evidence.Mode, sectionID string) string {
	var b strings.Builder
	b.WriteString(BuildStage2SystemPrompt(c, mode, false, charter.TargetCopy))
	b.WriteString("\nSectioned Manuscript & Ledger Extraction Rules:\n")
	fmt.Fprintf(&b, "- You are inspecting ONLY assigned section %s. Prefix every finding location with [%s].\n", sectionID, sectionID)
	fmt.Fprintf(&b, "- Populate section_ledger with exact section_id=%q and concise, deduplicated facts directly stated in this section ONLY (never invent unshown chapters).\n", sectionID)
	fmt.Fprintf(&b, "- Strict ledger caps: characters<=%d, objects<=%d, locations<=%d, timeline_events<=%d, plot_threads<=%d; every entry MUST be non-empty and <=%d characters.\n",
		maxLedgerCharacters, maxLedgerObjects, maxLedgerLocations, maxLedgerTimelineEvents, maxLedgerPlotThreads, maxLedgerItemRunes)
	return b.String()
}

// BuildStage2BSynthesisSystemPrompt builds the Stage 2B cross-section synthesis
// SystemPrompt for TargetCopy continuity/narrative charters inspecting compact
// S1..SK section ledgers + staged rules (no raw prose).
func BuildStage2BSynthesisSystemPrompt(c charter.Charter, mode evidence.Mode, sectionCount int) string {
	var b strings.Builder
	b.WriteString(BuildStage2SystemPrompt(c, mode, false, charter.TargetCopy))
	b.WriteString("\nStage 2B (Cross-Section Continuity & Narrative Synthesis) Rules:\n")
	fmt.Fprintf(&b, "- You are comparing compact section ledgers across S1..S%d plus staged rules (raw chapter prose is omitted).\n", sectionCount)
	fmt.Fprintf(&b, "- Report ONLY concrete cross-section contradictions, broken plot threads, timeline impossibilities, or story-bible conflicts across distant sections; cite [Sa vs Sb] (1<=a,b<=%d, a!=b) or [Cross-Section] in every finding location.\n", sectionCount)
	b.WriteString("- If a section is marked [Si: LEDGER MISSING DUE TO TIMEOUT], treat that section as uninspected rather than asserting absence.\n")
	return b.String()
}

// BuildStage3SectionedSystemPrompt builds the Stage 3 SystemPrompt for sectioned
// TargetCopy mode (toolsEnabled=false), noting that Stage 2A findings were
// grounded against per-section prose while Stage 3 sees compact ledgers + rules.
func BuildStage3SectionedSystemPrompt(c charter.Charter, mode evidence.Mode) string {
	var b strings.Builder
	b.WriteString(BuildStage3SystemPrompt(c, mode, false, charter.TargetCopy))
	b.WriteString("\nSectioned Manuscript Addendum:\n")
	b.WriteString("- Stage 2A findings were deterministically grounded against per-section prose; Stage 3 receives compact S1..SK ledgers + rules rather than raw prose. Focus challenges on logical soundness, cross-section ledger/bible consistency, and merge hygiene while preserving every per-section [Si] em-dash inventory.\n")
	return b.String()
}

// BuildStage4SectionedSystemPrompt builds the Stage 4 SystemPrompt for sectioned
// TargetCopy mode (toolsEnabled=false), preserving every per-section em-dash
// inventory and surfacing sectioned coverage/compaction gaps in coverage_audit.
func BuildStage4SectionedSystemPrompt(mode evidence.Mode) string {
	var b strings.Builder
	b.WriteString(BuildStage4SystemPrompt(mode, false, charter.TargetCopy))
	b.WriteString("\nSectioned Manuscript Addendum:\n")
	b.WriteString("- Stage 2A findings were deterministically grounded against per-section prose; Stage 4 receives compact S1..SK ledgers + rules rather than raw prose. Preserve every per-section [Si] em-dash inventory and record any missing-section, ledger-truncation, compaction, or Stage 2B synthesis gaps in coverage_audit.\n")
	return b.String()
}

// ValidateSectionedPromptBudgets verifies that all sectioned-mode (SystemPrompt +
// JSONSchema) byte lengths (Stage 2A ledger, Stage 2B synthesis, Stage 3 sectioned,
// and Stage 4 sectioned) stay strictly within provider.MaxClaudeFlagBytes (24 KiB)
// before any Stage 2A call is dispatched.
func ValidateSectionedPromptBudgets(charters []charter.Charter, mode evidence.Mode, sectionCount int) error {
	if err := mode.Validate(); err != nil {
		return err
	}
	if sectionCount < 1 {
		sectionCount = 1
	}
	maxSecID := fmt.Sprintf("S%d", sectionCount)
	ledgerSchema := Stage2SectionLedgerSchema()
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	for _, c := range charters {
		if IsLedgerProducerCharter(c.ID) {
			pLedger := BuildStage2SectionLedgerSystemPrompt(c, mode, maxSecID)
			if total := len(pLedger) + len(ledgerSchema); total > provider.MaxClaudeFlagBytes {
				return fmt.Errorf(
					"%w: charter %q sectioned stage2a ledger system prompt + schema (%d bytes) exceeds max flag budget (%d bytes)",
					secerr.ErrValidation, c.ID, total, provider.MaxClaudeFlagBytes,
				)
			}
			pSynth := BuildStage2BSynthesisSystemPrompt(c, mode, sectionCount)
			if total := len(pSynth) + len(s2Schema); total > provider.MaxClaudeFlagBytes {
				return fmt.Errorf(
					"%w: charter %q sectioned stage2b synthesis system prompt + schema (%d bytes) exceeds max flag budget (%d bytes)",
					secerr.ErrValidation, c.ID, total, provider.MaxClaudeFlagBytes,
				)
			}
		}
		p3Sec := BuildStage3SectionedSystemPrompt(c, mode)
		if total := len(p3Sec) + len(s3Schema); total > provider.MaxClaudeFlagBytes {
			return fmt.Errorf(
				"%w: charter %q sectioned stage3 system prompt + schema (%d bytes) exceeds max flag budget (%d bytes)",
				secerr.ErrValidation, c.ID, total, provider.MaxClaudeFlagBytes,
			)
		}
	}
	p4Sec := BuildStage4SectionedSystemPrompt(mode)
	if total := len(p4Sec) + len(s4Schema); total > provider.MaxClaudeFlagBytes {
		return fmt.Errorf(
			"%w: sectioned stage4 system prompt + schema (mode=%s, %d bytes) exceeds max flag budget (%d bytes)",
			secerr.ErrValidation, mode, total, provider.MaxClaudeFlagBytes,
		)
	}
	return nil
}
