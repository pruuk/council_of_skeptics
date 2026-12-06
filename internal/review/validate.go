package review

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/provider"
)

const (
	maxFieldBytes       = 8 << 10 // 8 KiB per text field
	maxStage2Findings   = 50
	maxStage3Challenges = 100
	maxStage4Verdicts   = 250
	maxBlindSpots       = 50
	maxFollowups        = 20
)

func semanticErr(stage, format string, args ...any) error {
	return &SemanticValidationError{
		Stage: stage,
		Cause: fmt.Errorf(format, args...),
	}
}

func isBlankOrPlaceholder(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return true
	}
	switch strings.ToLower(trimmed) {
	case "n/a", "na", "none", "tbd", "todo", "-", "...", "unknown":
		return true
	default:
		return false
	}
}

func validateRequiredText(stage, field, val string) error {
	if len(val) > maxFieldBytes {
		return semanticErr(stage, "%s exceeds %d byte limit (%d bytes)", field, maxFieldBytes, len(val))
	}
	if isBlankOrPlaceholder(val) {
		return semanticErr(stage, "%s must not be blank or a placeholder (%q)", field, val)
	}
	return nil
}

func validateOptionalText(stage, field, val string) error {
	if len(val) > maxFieldBytes {
		return semanticErr(stage, "%s exceeds %d byte limit (%d bytes)", field, maxFieldBytes, len(val))
	}
	if val != "" && isBlankOrPlaceholder(val) {
		return semanticErr(stage, "%s must be empty or a concrete value, not a placeholder (%q)", field, val)
	}
	return nil
}

func validateFindingFields(stage, prefix string, f Finding, allowEmptyFailureScenario bool) error {
	requiredFields := []struct {
		name string
		val  string
	}{
		{"finding", f.Finding},
		{"location", f.Location},
		{"category", f.Category},
		{"evidence", f.Evidence},
		{"impact", f.Impact},
		{"recommendation", f.Recommendation},
	}
	for _, rf := range requiredFields {
		if err := validateRequiredText(stage, prefix+"."+rf.name, rf.val); err != nil {
			return err
		}
	}
	if allowEmptyFailureScenario {
		if err := validateOptionalText(stage, prefix+".failure_scenario", f.FailureScenario); err != nil {
			return err
		}
	} else {
		if err := validateRequiredText(stage, prefix+".failure_scenario", f.FailureScenario); err != nil {
			return err
		}
	}
	return nil
}

func validateSourceIDs(stage, entryLabel string, ids []string, validFindingIDs map[string]struct{}, seenGlobal map[string]string) error {
	if len(ids) == 0 {
		return semanticErr(stage, "%s.source_finding_ids must not be empty", entryLabel)
	}
	seenLocal := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := validFindingIDs[id]; !ok {
			return semanticErr(stage, "%s references unknown source_finding_id %q", entryLabel, id)
		}
		if _, dup := seenLocal[id]; dup {
			return semanticErr(stage, "%s contains duplicate source_finding_id %q", entryLabel, id)
		}
		seenLocal[id] = struct{}{}
		if prev, exists := seenGlobal[id]; exists {
			return semanticErr(stage, "%s duplicates source_finding_id %q already claimed by %s", entryLabel, id, prev)
		}
		seenGlobal[id] = entryLabel
	}
	return nil
}

// ValidateStage2 validates raw JSON against Stage2Schema and Stage 2 semantic invariants.
func ValidateStage2(raw []byte) (Stage2Output, error) {
	if err := provider.ValidateJSON(Stage2Schema(), raw); err != nil {
		return Stage2Output{}, err
	}

	var out Stage2Output
	if err := json.Unmarshal(raw, &out); err != nil {
		return Stage2Output{}, semanticErr("stage2", "unmarshal validated JSON: %v", err)
	}

	if len(out.Findings) > maxStage2Findings {
		return Stage2Output{}, semanticErr("stage2", "findings count %d exceeds limit %d", len(out.Findings), maxStage2Findings)
	}

	if out.NoFindings {
		if len(out.Findings) > 0 {
			return Stage2Output{}, semanticErr("stage2", "no_findings is true but %d finding(s) were returned", len(out.Findings))
		}
		if err := validateRequiredText("stage2", "no_findings_rationale", out.NoFindingsRationale); err != nil {
			return Stage2Output{}, err
		}
		return out, nil
	}

	if len(out.Findings) == 0 {
		return Stage2Output{}, semanticErr("stage2", "no_findings is false but findings array is empty")
	}
	if len(out.NoFindingsRationale) > maxFieldBytes {
		return Stage2Output{}, semanticErr("stage2", "no_findings_rationale exceeds %d byte limit", maxFieldBytes)
	}

	for i, f := range out.Findings {
		if err := validateFindingFields("stage2", fmt.Sprintf("findings[%d]", i), f, false); err != nil {
			return Stage2Output{}, err
		}
	}

	return out, nil
}

// ValidateStage3 validates raw JSON against Stage3Schema and Stage 3 semantic invariants.
func ValidateStage3(raw []byte, validFindingIDs map[string]struct{}) (Stage3Output, error) {
	if err := provider.ValidateJSON(Stage3Schema(), raw); err != nil {
		return Stage3Output{}, err
	}

	var out Stage3Output
	if err := json.Unmarshal(raw, &out); err != nil {
		return Stage3Output{}, semanticErr("stage3", "unmarshal validated JSON: %v", err)
	}

	if len(out.Challenges) > maxStage3Challenges {
		return Stage3Output{}, semanticErr("stage3", "challenges count %d exceeds limit %d", len(out.Challenges), maxStage3Challenges)
	}

	for i, ch := range out.Challenges {
		prefix := fmt.Sprintf("challenges[%d]", i)
		if _, ok := validFindingIDs[ch.TargetFindingID]; !ok {
			return Stage3Output{}, semanticErr("stage3", "%s references unknown target_finding_id %q", prefix, ch.TargetFindingID)
		}
		if err := validateRequiredText("stage3", prefix+".argument", ch.Argument); err != nil {
			return Stage3Output{}, err
		}
		if err := validateRequiredText("stage3", prefix+".evidence", ch.Evidence); err != nil {
			return Stage3Output{}, err
		}
		if ch.Stance == StanceSharedRootCause && len(ch.RelatedFindingIDs) == 0 {
			return Stage3Output{}, semanticErr("stage3", "%s has stance %q but related_finding_ids is empty", prefix, ch.Stance)
		}
		seenRelated := make(map[string]struct{}, len(ch.RelatedFindingIDs))
		for _, relID := range ch.RelatedFindingIDs {
			if relID == ch.TargetFindingID {
				return Stage3Output{}, semanticErr("stage3", "%s related_finding_ids must not self-reference target_finding_id %q", prefix, relID)
			}
			if _, ok := validFindingIDs[relID]; !ok {
				return Stage3Output{}, semanticErr("stage3", "%s references unknown related_finding_id %q", prefix, relID)
			}
			if _, dup := seenRelated[relID]; dup {
				return Stage3Output{}, semanticErr("stage3", "%s contains duplicate related_finding_id %q", prefix, relID)
			}
			seenRelated[relID] = struct{}{}
		}
	}

	return out, nil
}

// ValidateStage4 validates raw JSON against Stage4Schema and Stage 4 semantic invariants.
func ValidateStage4(raw []byte, validFindingIDs map[string]struct{}, selectedCharters []string) (Stage4Output, error) {
	if err := provider.ValidateJSON(Stage4Schema(), raw); err != nil {
		return Stage4Output{}, err
	}

	var out Stage4Output
	if err := json.Unmarshal(raw, &out); err != nil {
		return Stage4Output{}, semanticErr("stage4", "unmarshal validated JSON: %v", err)
	}

	totalVerdicts := len(out.Findings) + len(out.Concerns) + len(out.Observations) + len(out.Dismissed)
	if totalVerdicts > maxStage4Verdicts {
		return Stage4Output{}, semanticErr("stage4", "total verdict count %d exceeds limit %d", totalVerdicts, maxStage4Verdicts)
	}
	if len(out.CoverageAudit.BlindSpots) > maxBlindSpots {
		return Stage4Output{}, semanticErr("stage4", "coverage_audit.blind_spots count %d exceeds limit %d", len(out.CoverageAudit.BlindSpots), maxBlindSpots)
	}
	if len(out.CoverageAudit.RecommendedFollowups) > maxFollowups {
		return Stage4Output{}, semanticErr("stage4", "coverage_audit.recommended_followups count %d exceeds limit %d", len(out.CoverageAudit.RecommendedFollowups), maxFollowups)
	}

	if len(validFindingIDs) == 0 {
		if totalVerdicts > 0 {
			return Stage4Output{}, semanticErr("stage4", "no Stage 2 findings exist, but adjudicator emitted %d verdict item(s)", totalVerdicts)
		}
	} else {
		seenGlobal := make(map[string]string, len(validFindingIDs))

		if err := validateAdjudicatedTier("findings", out.Findings, false, validFindingIDs, seenGlobal); err != nil {
			return Stage4Output{}, err
		}
		if err := validateAdjudicatedTier("concerns", out.Concerns, false, validFindingIDs, seenGlobal); err != nil {
			return Stage4Output{}, err
		}
		if err := validateAdjudicatedTier("observations", out.Observations, true, validFindingIDs, seenGlobal); err != nil {
			return Stage4Output{}, err
		}

		for i, d := range out.Dismissed {
			label := fmt.Sprintf("dismissed[%d]", i)
			if err := validateRequiredText("stage4", label+".reason", d.Reason); err != nil {
				return Stage4Output{}, err
			}
			if err := validateSourceIDs("stage4", label, d.SourceFindingIDs, validFindingIDs, seenGlobal); err != nil {
				return Stage4Output{}, err
			}
		}

		if len(seenGlobal) < len(validFindingIDs) {
			missing := make([]string, 0, len(validFindingIDs)-len(seenGlobal))
			for id := range validFindingIDs {
				if _, ok := seenGlobal[id]; !ok {
					missing = append(missing, id)
				}
			}
			sort.Strings(missing)
			return Stage4Output{}, semanticErr("stage4", "Stage 2 finding(s) silently dropped: %s", strings.Join(missing, ", "))
		}
	}

	if err := validateCoverageAudit(out.CoverageAudit, selectedCharters); err != nil {
		return Stage4Output{}, err
	}

	return out, nil
}

func validateAdjudicatedTier(tier string, items []AdjudicatedItem, allowEmptyFailureScenario bool, validFindingIDs map[string]struct{}, seenGlobal map[string]string) error {
	for i, item := range items {
		label := fmt.Sprintf("%s[%d]", tier, i)
		f := Finding{
			Finding:         item.Finding,
			Location:        item.Location,
			Severity:        item.Severity,
			Category:        item.Category,
			Evidence:        item.Evidence,
			FailureScenario: item.FailureScenario,
			Impact:          item.Impact,
			Recommendation:  item.Recommendation,
			Confidence:      item.Confidence,
		}
		if err := validateFindingFields("stage4", label, f, allowEmptyFailureScenario); err != nil {
			return err
		}
		if err := validateRequiredText("stage4", label+".adjudication_rationale", item.AdjudicationRationale); err != nil {
			return err
		}
		if err := validateSourceIDs("stage4", label, item.SourceFindingIDs, validFindingIDs, seenGlobal); err != nil {
			return err
		}
	}
	return nil
}

func validateCoverageAudit(audit CoverageAudit, selectedCharters []string) error {
	if err := validateRequiredText("stage4", "coverage_audit.overall_assessment", audit.OverallAssessment); err != nil {
		return err
	}
	for i, bs := range audit.BlindSpots {
		if err := validateRequiredText("stage4", fmt.Sprintf("coverage_audit.blind_spots[%d]", i), bs); err != nil {
			return err
		}
	}
	for i, fu := range audit.RecommendedFollowups {
		if err := validateRequiredText("stage4", fmt.Sprintf("coverage_audit.recommended_followups[%d]", i), fu); err != nil {
			return err
		}
	}

	expected := make(map[string]struct{}, len(selectedCharters))
	for _, id := range selectedCharters {
		expected[id] = struct{}{}
	}
	seen := make(map[string]struct{}, len(audit.CharterCoverage))

	for i, cc := range audit.CharterCoverage {
		label := fmt.Sprintf("coverage_audit.charter_coverage[%d]", i)
		switch cc.Status {
		case CoverageCovered, CoveragePartial, CoverageGap, CoverageUnrepairable:
		default:
			return semanticErr("stage4", "%s has invalid status %q", label, cc.Status)
		}
		if err := validateRequiredText("stage4", label+".notes", cc.Notes); err != nil {
			return err
		}
		if _, ok := expected[cc.CharterID]; !ok {
			return semanticErr("stage4", "%s references unknown charter_id %q", label, cc.CharterID)
		}
		if _, dup := seen[cc.CharterID]; dup {
			return semanticErr("stage4", "%s duplicates charter_id %q", label, cc.CharterID)
		}
		seen[cc.CharterID] = struct{}{}
	}

	if len(seen) < len(expected) {
		missing := make([]string, 0, len(expected)-len(seen))
		for id := range expected {
			if _, ok := seen[id]; !ok {
				missing = append(missing, id)
			}
		}
		sort.Strings(missing)
		return semanticErr("stage4", "coverage_audit.charter_coverage missing charter_id(s): %s", strings.Join(missing, ", "))
	}

	return nil
}
