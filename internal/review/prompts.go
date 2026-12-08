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

// Stage4PromptInput bundles all inputs needed to build the Stage 4 Adjudicator UserPrompt.
type Stage4PromptInput struct {
	EvidenceContext  string
	ToolsEnabled     bool
	SelectedCharters []charter.Charter
	Stage2Findings   []IndexedFinding
	Stage3Challenges []CharterChallenges
	FlaggedOutputs   []FlaggedOutput
	Warnings         []string
	Stage2TimedOut   []string
	Stage3TimedOut   []string
}

// BuildManifestSummary formats a concise summary of a staged CAR workspace
// manifest and wraps it in a fresh per-call randomized untrusted-data delimiter.
func BuildManifestSummary(m evidence.Manifest) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "Staged workspace mode: %s\nTotal bytes: %d\nStaged files (%d):\n", m.Mode, m.TotalBytes, len(m.StagedFiles))
	for _, sf := range m.StagedFiles {
		if sf.Redactions > 0 {
			fmt.Fprintf(&b, "- %s (role=%s, bytes=%d, redactions=%d)\n", sf.RelPath, sf.Role, sf.Bytes, sf.Redactions)
		} else {
			fmt.Fprintf(&b, "- %s (role=%s, bytes=%d)\n", sf.RelPath, sf.Role, sf.Bytes)
		}
	}
	if len(m.Excluded) > 0 {
		fmt.Fprintf(&b, "Excluded items: %d\n", len(m.Excluded))
	}
	if len(m.Truncations) > 0 {
		b.WriteString("Staging truncations:\n")
		for _, tr := range m.Truncations {
			fmt.Fprintf(&b, "- %s\n", tr)
		}
	}
	return WrapUntrustedData("staged workspace manifest", b.String())
}

// AnonymizeFindings converts indexed Stage 2 findings into charter-blind Stage 3
// findings by stripping charter_id, charter name, and category.
func AnonymizeFindings(findings []IndexedFinding) []AnonymizedFinding {
	out := make([]AnonymizedFinding, len(findings))
	for i, f := range findings {
		out[i] = AnonymizedFinding{
			ID:              f.ID,
			Finding:         f.Finding.Finding,
			Location:        f.Location,
			Severity:        f.Severity,
			Evidence:        f.Evidence,
			FailureScenario: f.FailureScenario,
			Impact:          f.Impact,
			Recommendation:  f.Recommendation,
			Confidence:      f.Confidence,
		}
	}
	return out
}

// BuildStage2SystemPrompt builds the Stage 2 Independent Investigation SystemPrompt
// for a single charter. It contains ONLY role/charter rules and output contract
// (no evidence or cross-reviewer data) to stay strictly under provider.MaxClaudeFlagBytes.
func BuildStage2SystemPrompt(c charter.Charter, mode evidence.Mode, toolsEnabled bool) string {
	var b strings.Builder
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
	b.WriteString("- Never use blank strings or placeholders (n/a, none, tbd, todo, -, ..., unknown) in any required field.\n")
	b.WriteString("- If you find no qualifying defects, set no_findings=true, findings=[], and provide a concrete no_findings_rationale explaining what you verified.\n")
	b.WriteString("- If you report findings, set no_findings=false and leave no_findings_rationale=\"\".\n")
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
func BuildStage3SystemPrompt(c charter.Charter, mode evidence.Mode, toolsEnabled bool) string {
	var b strings.Builder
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
	b.WriteString("- Only reference real F-* IDs present in the anonymized findings list.\n")
	b.WriteString("- shared_root_cause MUST include at least one other finding ID in related_finding_ids (never self-reference or duplicate).\n")
	b.WriteString("- Every challenge MUST include concrete argument and evidence (no blanks or placeholders).\n")
	b.WriteString("- If you concur with all findings and have no material evidence to add, return {\"challenges\":[]}.\n")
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
func BuildStage4SystemPrompt(mode evidence.Mode, toolsEnabled bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are the Stage 4 Adjudicator & Coverage Auditor in the Skeptics' Room protocol (mode: %s).\n", mode)
	if toolsEnabled {
		b.WriteString("Read-only workspace tools are enabled; verify disputed claims directly against the staged workspace.\n")
	}
	b.WriteString("\nAdjudication Rules:\n")
	b.WriteString("- Evaluate every Stage 2 candidate finding purely on evidence and Stage 3 challenges (never by blind majority vote).\n")
	b.WriteString("- Merge duplicates into a single verdict item listing all merged source_finding_ids.\n")
	b.WriteString("- Classify upheld items into 3 tiers:\n")
	b.WriteString("  1. findings: actionable, evidence-backed defects with concrete failure_scenario.\n")
	b.WriteString("  2. concerns: credible risks needing investigation, with concrete failure_scenario.\n")
	b.WriteString("  3. observations: informational improvements or design alternatives (failure_scenario may be \"\").\n")
	b.WriteString("- Place rejected candidates in dismissed with concrete evidence-backed reason.\n")
	b.WriteString("- STRICT PARTITION: When Stage 2 findings exist, EVERY F-* ID MUST appear in EXACTLY ONE entry across findings, concerns, observations, and dismissed (no silent drops, no overlap, no unknown or duplicate IDs).\n")
	b.WriteString("- ZERO-FINDING INVARIANT: When Stage 2 produced 0 findings, findings, concerns, observations, and dismissed MUST ALL be empty arrays []; record any gaps strictly in coverage_audit.\n")
	b.WriteString("- COVERAGE AUDIT: charter_coverage MUST include every selected charter_id exactly once with status in {covered, partial, gap, unrepairable} and concrete notes.\n")
	b.WriteString("- TIMED-OUT REVIEWERS: Mark any charter in stage2_timed_out with status \"gap\" in charter_coverage and record any Stage 2 or Stage 3 timeouts in blind_spots.\n")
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
		SelectedCharters []rosterEntry       `json:"selected_charters"`
		Stage2Findings   []IndexedFinding    `json:"stage2_findings"`
		Stage3Challenges []CharterChallenges `json:"stage3_challenges"`
		FlaggedOutputs   []FlaggedOutput     `json:"flagged_outputs"`
		Warnings         []string            `json:"warnings"`
		Stage2TimedOut   []string            `json:"stage2_timed_out,omitempty"`
		Stage3TimedOut   []string            `json:"stage3_timed_out,omitempty"`
	}{
		SelectedCharters: roster,
		Stage2Findings:   nonNilSlice(in.Stage2Findings),
		Stage3Challenges: nonNilSlice(in.Stage3Challenges),
		FlaggedOutputs:   nonNilSlice(in.FlaggedOutputs),
		Warnings:         nonNilSlice(in.Warnings),
		Stage2TimedOut:   in.Stage2TimedOut,
		Stage3TimedOut:   in.Stage3TimedOut,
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
	b.WriteString(in.EvidenceContext)
	b.WriteString("\n")
	b.WriteString(framedPacket)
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
func ValidateCharterPromptBudget(c charter.Charter, mode evidence.Mode) error {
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
		p2 := BuildStage2SystemPrompt(c, mode, usesTools)
		if total := len(p2) + len(s2Schema); total > provider.MaxClaudeFlagBytes {
			return fmt.Errorf(
				"%w: charter %q stage2 system prompt + schema (%d bytes) exceeds max flag budget (%d bytes)",
				secerr.ErrValidation, c.ID, total, provider.MaxClaudeFlagBytes,
			)
		}
		p3 := BuildStage3SystemPrompt(c, mode, usesTools)
		if total := len(p3) + len(s3Schema); total > provider.MaxClaudeFlagBytes {
			return fmt.Errorf(
				"%w: charter %q stage3 system prompt + schema (%d bytes) exceeds max flag budget (%d bytes)",
				secerr.ErrValidation, c.ID, total, provider.MaxClaudeFlagBytes,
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
