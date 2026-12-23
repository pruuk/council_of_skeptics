package review

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pruuk/council_of_skeptics/internal/provider"
)

const (
	// MaxTitleRunes is the single canonical rune limit for Stage 4 AdjudicatedItem.Title
	// and fallback report headlines.
	MaxTitleRunes             = 120
	maxFieldBytes             = 8 << 10 // 8 KiB per text field
	maxStage2Findings         = 50
	maxStage3Challenges       = 100
	maxStage3NewFindings      = 10
	maxStage3RawNewFindings   = 50
	maxTotalStage3NewFindings = 15
	maxWarningTitles          = 5
	maxWarningTitleBytes      = 80
	maxStage4Verdicts              = 250
	maxBlindSpots                  = 50
	maxFollowups                   = 20
	maxUnansweredTaskQuestions     = 20
	maxUnansweredTaskQuestionRunes = 500
	maxTaskQuestionChecks          = 20
	maxTaskQuestionCheckRunes      = 500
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

func isTrailingCombiningOrFormat(r rune) bool {
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r)
}

func hasVisibleTitleRune(s string) bool {
	for _, r := range s {
		if !unicode.IsSpace(r) && !isTrailingCombiningOrFormat(r) && r != '…' {
			return true
		}
	}
	return false
}

func truncateTitleWordBoundary(s string, maxRunes int) (string, bool) {
	trimmed := strings.Trim(s, " ")
	if maxRunes <= 0 {
		return "", trimmed != ""
	}
	if utf8.RuneCountInString(trimmed) <= maxRunes {
		return trimmed, false
	}

	runes := []rune(trimmed)
	limit := maxRunes - 1 // reserve 1 rune for '…' (U+2026)
	cut := limit
	minWordCut := maxRunes / 2
	for i := limit; i >= minWordCut; i-- {
		if runes[i] == ' ' {
			cut = i
			break
		}
	}

	prefix := runes[:cut]
	for len(prefix) > 0 && isTrailingCombiningOrFormat(prefix[len(prefix)-1]) {
		prefix = prefix[:len(prefix)-1]
	}

	cleaned := prefix
	for len(cleaned) > 0 {
		r := cleaned[len(cleaned)-1]
		if r == ' ' || r == ',' || r == ';' || r == ':' || r == '-' || isTrailingCombiningOrFormat(r) {
			cleaned = cleaned[:len(cleaned)-1]
			continue
		}
		break
	}
	if len(cleaned) > 0 {
		prefix = cleaned
	}

	return string(prefix) + "…", true
}

func normalizeAndValidateTitle(stage, field, val string) (string, bool, error) {
	if err := validateRequiredText(stage, field, val); err != nil {
		return "", false, err
	}
	for _, r := range val {
		if isDisallowedControlRune(r) {
			return "", false, semanticErr(stage, "%s must be single-line without control characters", field)
		}
	}
	if !hasVisibleTitleRune(val) {
		return "", false, semanticErr(stage, "%s must contain at least one visible character", field)
	}
	normalized, truncated := truncateTitleWordBoundary(val, MaxTitleRunes)
	if truncated {
		if err := validateRequiredText(stage, field, normalized); err != nil {
			return "", false, err
		}
		if !hasVisibleTitleRune(strings.TrimSuffix(normalized, "…")) {
			return "", false, semanticErr(stage, "%s contains no visible characters before truncation boundary", field)
		}
	}
	return normalized, truncated, nil
}

func validateFindingFields(stage, prefix string, f Finding, allowEmptyFailureScenario bool) error {
	if err := f.Severity.Validate(); err != nil {
		return semanticErr(stage, "%s.severity: %v", prefix, err)
	}
	if err := f.Confidence.Validate(); err != nil {
		return semanticErr(stage, "%s.confidence: %v", prefix, err)
	}
	if err := f.EvidenceBasis.Validate(); err != nil {
		return semanticErr(stage, "%s.evidence_basis: %v", prefix, err)
	}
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
		{"verification_hint", f.VerificationHint},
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
	if err := validateStage2Output("stage2", &out); err != nil {
		return Stage2Output{}, err
	}
	return out, nil
}

func validateStage2Output(stage string, out *Stage2Output) error {
	if len(out.Findings) > maxStage2Findings {
		return semanticErr(stage, "findings count %d exceeds limit %d", len(out.Findings), maxStage2Findings)
	}

	if out.NoFindings {
		if len(out.Findings) > 0 {
			return semanticErr(stage, "no_findings is true but %d finding(s) were returned", len(out.Findings))
		}
		if err := validateRequiredText(stage, "no_findings_rationale", out.NoFindingsRationale); err != nil {
			return err
		}
	} else {
		if len(out.Findings) == 0 {
			return semanticErr(stage, "no_findings is false but findings array is empty")
		}
		if len(out.NoFindingsRationale) > maxFieldBytes {
			return semanticErr(stage, "no_findings_rationale exceeds %d byte limit", maxFieldBytes)
		}

		for i, f := range out.Findings {
			if err := validateFindingFields(stage, fmt.Sprintf("findings[%d]", i), f, false); err != nil {
				return err
			}
		}
	}

	if err := validateTaskQuestionChecks(stage, out.TaskQuestionChecks); err != nil {
		return err
	}

	return nil
}

func validateTaskQuestionChecks(stage string, checks []TaskQuestionCheck) error {
	if len(checks) > maxTaskQuestionChecks {
		return semanticErr(stage, "task_question_checks count %d exceeds limit %d", len(checks), maxTaskQuestionChecks)
	}
	for i := range checks {
		label := fmt.Sprintf("task_question_checks[%d]", i)
		if err := checks[i].Status.Validate(); err != nil {
			return semanticErr(stage, "%s.status: %v", label, err)
		}
		checks[i].Question = SanitizeSingleLineRunes(checks[i].Question, maxTaskQuestionCheckRunes)
		if err := validateRequiredText(stage, label+".question", checks[i].Question); err != nil {
			return err
		}
		checks[i].Note = SanitizeSingleLineRunes(checks[i].Note, maxTaskQuestionCheckRunes)
		if err := validateRequiredText(stage, label+".note", checks[i].Note); err != nil {
			return err
		}
	}
	return nil
}

// ValidateStage3 validates raw JSON against Stage3Schema and Stage 3 semantic invariants.
// challenges is validated strictly (failing with ErrSemanticValidation on any error);
// new_findings is filtered independently per item with bounded O(1) warnings and
// deterministically capped at maxStage3NewFindings (10) per reviewer without
// discarding valid challenges.
func ValidateStage3(raw []byte, validFindingIDs map[string]struct{}) (Stage3Output, []string, error) {
	return validateStage3(raw, validFindingIDs, false)
}

func validateStage3(raw []byte, validFindingIDs map[string]struct{}, forceTargetTextOnlyNewFindings bool) (Stage3Output, []string, error) {
	if err := provider.ValidateJSON(Stage3Schema(), raw); err != nil {
		return Stage3Output{}, nil, err
	}

	var wire struct {
		Challenges  []Challenge       `json:"challenges"`
		NewFindings []json.RawMessage `json:"new_findings"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return Stage3Output{}, nil, semanticErr("stage3", "unmarshal validated JSON: %v", err)
	}

	if len(wire.Challenges) > maxStage3Challenges {
		return Stage3Output{}, nil, semanticErr("stage3", "challenges count %d exceeds limit %d", len(wire.Challenges), maxStage3Challenges)
	}

	selfRefStripped := 0
	dupStripped := 0
	for i, ch := range wire.Challenges {
		prefix := fmt.Sprintf("challenges[%d]", i)
		if _, ok := validFindingIDs[ch.TargetFindingID]; !ok {
			return Stage3Output{}, nil, semanticErr("stage3", "%s references unknown target_finding_id %q", prefix, ch.TargetFindingID)
		}
		if err := validateRequiredText("stage3", prefix+".argument", ch.Argument); err != nil {
			return Stage3Output{}, nil, err
		}
		if err := validateRequiredText("stage3", prefix+".evidence", ch.Evidence); err != nil {
			return Stage3Output{}, nil, err
		}
		cleaned := make([]string, 0, len(ch.RelatedFindingIDs))
		seenRelated := make(map[string]struct{}, len(ch.RelatedFindingIDs))
		for _, relID := range ch.RelatedFindingIDs {
			if relID == ch.TargetFindingID {
				selfRefStripped++
				continue
			}
			if _, ok := validFindingIDs[relID]; !ok {
				return Stage3Output{}, nil, semanticErr("stage3", "%s references unknown related_finding_id %q", prefix, relID)
			}
			if _, dup := seenRelated[relID]; dup {
				dupStripped++
				continue
			}
			seenRelated[relID] = struct{}{}
			cleaned = append(cleaned, relID)
		}
		wire.Challenges[i].RelatedFindingIDs = cleaned
		if ch.Stance == StanceSharedRootCause && len(cleaned) == 0 {
			return Stage3Output{}, nil, semanticErr("stage3", "%s has stance %q but related_finding_ids is empty", prefix, ch.Stance)
		}
	}

	rawNew := wire.NewFindings
	var warnings []string
	if selfRefStripped > 0 {
		warnings = append(warnings, fmt.Sprintf("stripped %d self-reference(s) from Stage 3 related_finding_ids", selfRefStripped))
	}
	if dupStripped > 0 {
		warnings = append(warnings, fmt.Sprintf("deduplicated %d duplicate related_finding_ids entry/entries in Stage 3", dupStripped))
	}
	if len(rawNew) > maxStage3RawNewFindings {
		warnings = append(warnings, fmt.Sprintf(
			"ignored %d excess raw new_findings item(s) beyond pre-check cap %d",
			len(rawNew)-maxStage3RawNewFindings, maxStage3RawNewFindings,
		))
		rawNew = rawNew[:maxStage3RawNewFindings]
	}

	var validNew []Finding
	invalidCount := 0
	for i, itemRaw := range rawNew {
		var f Finding
		if err := json.Unmarshal(itemRaw, &f); err != nil {
			invalidCount++
			continue
		}
		if err := validateFindingFields("stage3", fmt.Sprintf("new_findings[%d]", i), f, false); err != nil {
			invalidCount++
			continue
		}
		if forceTargetTextOnlyNewFindings {
			f.EvidenceBasis = EvidenceBasisTargetTextOnly
		}
		validNew = append(validNew, f)
	}
	if invalidCount > 0 {
		warnings = append(warnings, fmt.Sprintf("dropped %d invalid new_findings item(s)", invalidCount))
	}

	if len(validNew) > 1 {
		sort.SliceStable(validNew, func(i, j int) bool {
			a, b := validNew[i], validNew[j]
			if ra, rb := SeverityRank(a.Severity), SeverityRank(b.Severity); ra != rb {
				return ra < rb
			}
			ca := ConfidenceRank(calibratedConfidence(a.EvidenceBasis, a.Confidence))
			cb := ConfidenceRank(calibratedConfidence(b.EvidenceBasis, b.Confidence))
			if ca != cb {
				return ca < cb
			}
			if a.Location != b.Location {
				return a.Location < b.Location
			}
			return a.Finding < b.Finding
		})
	}

	if len(validNew) > maxStage3NewFindings {
		dropped := validNew[maxStage3NewFindings:]
		validNew = validNew[:maxStage3NewFindings]
		shown := len(dropped)
		if shown > maxWarningTitles {
			shown = maxWarningTitles
		}
		titles := make([]string, 0, shown+1)
		for i := 0; i < shown; i++ {
			titles = append(titles, TruncateUTF8(dropped[i].Finding, maxWarningTitleBytes))
		}
		if len(dropped) > shown {
			titles = append(titles, fmt.Sprintf("... (+%d more)", len(dropped)-shown))
		}
		warnings = append(warnings, fmt.Sprintf(
			"truncated new_findings from %d to %d (dropped %d: %s)",
			len(validNew)+len(dropped), maxStage3NewFindings, len(dropped), strings.Join(titles, "; "),
		))
	}

	return Stage3Output{
		Challenges:  wire.Challenges,
		NewFindings: validNew,
	}, warnings, nil
}

func stage4TitleWarnings(truncatedCount int) []string {
	if truncatedCount <= 0 {
		return nil
	}
	return []string{fmt.Sprintf("truncated %d Stage 4 title(s) exceeding %d runes", truncatedCount, MaxTitleRunes)}
}

// ValidateStage4 validates raw JSON against Stage4Schema and Stage 4 semantic invariants.
func ValidateStage4(raw []byte, validFindingIDs map[string]struct{}, selectedCharters []string) (Stage4Output, []string, error) {
	out, warnings, missingIDs, err := validateStage4Draft(raw, validFindingIDs, selectedCharters)
	if err != nil {
		return Stage4Output{}, warnings, err
	}
	if len(missingIDs) > 0 {
		return Stage4Output{}, warnings, semanticErr("stage4", "candidate finding(s) silently dropped: %s", strings.Join(missingIDs, ", "))
	}
	return out, warnings, nil
}

// validateStage4Draft runs JSON Schema validation, structural/fabricated-ID
// checks, title normalization/truncation, and coverage_audit sanitization
// BEFORE computing silently dropped candidate IDs. Any structural, schema,
// fabricated-ID, duplicate-ID, or coverage-audit failure returns a non-nil err
// immediately (never recoverable).
func validateStage4Draft(raw []byte, validFindingIDs map[string]struct{}, selectedCharterIDs []string) (Stage4Output, []string, []string, error) {
	if err := provider.ValidateJSON(Stage4Schema(), raw); err != nil {
		return Stage4Output{}, nil, nil, err
	}

	var out Stage4Output
	if err := json.Unmarshal(raw, &out); err != nil {
		return Stage4Output{}, nil, nil, semanticErr("stage4", "unmarshal validated JSON: %v", err)
	}

	totalVerdicts := len(out.Findings) + len(out.Concerns) + len(out.Observations) + len(out.Dismissed)
	if totalVerdicts > maxStage4Verdicts {
		return Stage4Output{}, nil, nil, semanticErr("stage4", "total verdict count %d exceeds limit %d", totalVerdicts, maxStage4Verdicts)
	}
	if len(out.CoverageAudit.BlindSpots) > maxBlindSpots {
		return Stage4Output{}, nil, nil, semanticErr("stage4", "coverage_audit.blind_spots count %d exceeds limit %d", len(out.CoverageAudit.BlindSpots), maxBlindSpots)
	}
	if len(out.CoverageAudit.RecommendedFollowups) > maxFollowups {
		return Stage4Output{}, nil, nil, semanticErr("stage4", "coverage_audit.recommended_followups count %d exceeds limit %d", len(out.CoverageAudit.RecommendedFollowups), maxFollowups)
	}
	if len(out.CoverageAudit.UnansweredTaskQuestions) > maxUnansweredTaskQuestions {
		return Stage4Output{}, nil, nil, semanticErr("stage4", "coverage_audit.unanswered_task_questions count %d exceeds limit %d", len(out.CoverageAudit.UnansweredTaskQuestions), maxUnansweredTaskQuestions)
	}

	truncatedCount := 0
	var seenGlobal map[string]string
	if len(validFindingIDs) == 0 {
		if totalVerdicts > 0 {
			return Stage4Output{}, nil, nil, semanticErr("stage4", "no Stage 2 findings exist, but adjudicator emitted %d verdict item(s)", totalVerdicts)
		}
	} else {
		seenGlobal = make(map[string]string, len(validFindingIDs))

		n, err := validateAdjudicatedTier("findings", out.Findings, false, validFindingIDs, seenGlobal)
		truncatedCount += n
		if err != nil {
			return Stage4Output{}, stage4TitleWarnings(truncatedCount), nil, err
		}
		n, err = validateAdjudicatedTier("concerns", out.Concerns, false, validFindingIDs, seenGlobal)
		truncatedCount += n
		if err != nil {
			return Stage4Output{}, stage4TitleWarnings(truncatedCount), nil, err
		}
		n, err = validateAdjudicatedTier("observations", out.Observations, true, validFindingIDs, seenGlobal)
		truncatedCount += n
		if err != nil {
			return Stage4Output{}, stage4TitleWarnings(truncatedCount), nil, err
		}

		for i, d := range out.Dismissed {
			label := fmt.Sprintf("dismissed[%d]", i)
			if err := validateRequiredText("stage4", label+".reason", d.Reason); err != nil {
				return Stage4Output{}, stage4TitleWarnings(truncatedCount), nil, err
			}
			if err := validateSourceIDs("stage4", label, d.SourceFindingIDs, validFindingIDs, seenGlobal); err != nil {
				return Stage4Output{}, stage4TitleWarnings(truncatedCount), nil, err
			}
		}
	}

	if err := validateCoverageAudit(&out.CoverageAudit, selectedCharterIDs); err != nil {
		return Stage4Output{}, stage4TitleWarnings(truncatedCount), nil, err
	}

	var missingIDs []string
	if len(validFindingIDs) > 0 && len(seenGlobal) < len(validFindingIDs) {
		missingIDs = make([]string, 0, len(validFindingIDs)-len(seenGlobal))
		for id := range validFindingIDs {
			if _, ok := seenGlobal[id]; !ok {
				missingIDs = append(missingIDs, id)
			}
		}
		sort.Strings(missingIDs)
	}

	return out, stage4TitleWarnings(truncatedCount), missingIDs, nil
}

func validateAdjudicatedTier(tier string, items []AdjudicatedItem, allowEmptyFailureScenario bool, validFindingIDs map[string]struct{}, seenGlobal map[string]string) (int, error) {
	truncatedCount := 0
	for i := range items {
		label := fmt.Sprintf("%s[%d]", tier, i)
		normTitle, truncated, err := normalizeAndValidateTitle("stage4", label+".title", items[i].Title)
		if err != nil {
			return truncatedCount, err
		}
		items[i].Title = normTitle
		if truncated {
			truncatedCount++
		}
		item := items[i]
		f := Finding{
			Finding:          item.Finding,
			Location:         item.Location,
			Severity:         item.Severity,
			Category:         item.Category,
			Evidence:         item.Evidence,
			FailureScenario:  item.FailureScenario,
			Impact:           item.Impact,
			Recommendation:   item.Recommendation,
			Confidence:       item.Confidence,
			EvidenceBasis:    item.EvidenceBasis,
			VerificationHint: item.VerificationHint,
		}
		if err := validateFindingFields("stage4", label, f, allowEmptyFailureScenario); err != nil {
			return truncatedCount, err
		}
		if err := validateRequiredText("stage4", label+".adjudication_rationale", item.AdjudicationRationale); err != nil {
			return truncatedCount, err
		}
		if err := validateSourceIDs("stage4", label, item.SourceFindingIDs, validFindingIDs, seenGlobal); err != nil {
			return truncatedCount, err
		}
	}
	return truncatedCount, nil
}

func validateCoverageAudit(audit *CoverageAudit, selectedCharters []string) error {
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
	for i, rawQ := range audit.UnansweredTaskQuestions {
		sanitized := SanitizeSingleLineRunes(rawQ, maxUnansweredTaskQuestionRunes)
		audit.UnansweredTaskQuestions[i] = sanitized
		if err := validateRequiredText("stage4", fmt.Sprintf("coverage_audit.unanswered_task_questions[%d]", i), sanitized); err != nil {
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
