package report

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestRenderNormalizationAndSequentialIDs(t *testing.T) {
	// Intentionally unsorted findings, concerns, observations, dismissed, and charter coverage.
	unsorted := review.Result{
		Mode:          evidence.ModeCAR,
		TargetSummary: "diff HEAD~1..HEAD",
		Provider:      "claude",
		Model:         "claude-sonnet-4",
		Charters:      []string{"intent-requirements", "hostile-generalist"},
		Duration:      2500 * time.Millisecond,
		Findings: []review.AdjudicatedItem{
			{
				ID:                    "WRONG-99",
				Finding:               "Low finding",
				Location:              "z.go:10",
				Severity:              review.SeverityLow,
				Category:              "cat",
				Evidence:              "ev low",
				FailureScenario:       "fs low",
				Impact:                "imp low",
				Recommendation:        "rec low",
				Confidence:            review.ConfidenceHigh,
				SourceFindingIDs:      []string{"F-003"},
				AdjudicationRationale: "rat low",
			},
			{
				ID:                    "WRONG-01",
				Finding:               "Critical medium-conf finding",
				Location:              "b.go:20",
				Severity:              review.SeverityCritical,
				Category:              "cat",
				Evidence:              "ev crit-med",
				FailureScenario:       "fs crit-med",
				Impact:                "imp crit-med",
				Recommendation:        "rec crit-med",
				Confidence:            review.ConfidenceMedium,
				SourceFindingIDs:      []string{"F-002"},
				AdjudicationRationale: "rat crit-med",
			},
			{
				ID:                    "WRONG-02",
				Finding:               "Critical high-conf finding",
				Location:              "a.go:5",
				Severity:              review.SeverityCritical,
				Category:              "cat",
				Evidence:              "ev crit-high",
				FailureScenario:       "fs crit-high",
				Impact:                "imp crit-high",
				Recommendation:        "rec crit-high",
				Confidence:            review.ConfidenceHigh,
				SourceFindingIDs:      []string{"F-005", "F-001"},
				AdjudicationRationale: "rat crit-high",
			},
		},
		Concerns: []review.AdjudicatedItem{
			{
				Finding:               "Medium concern",
				Location:              "c.go:12",
				Severity:              review.SeverityMedium,
				Category:              "cat",
				Evidence:              "ev concern",
				FailureScenario:       "fs concern",
				Impact:                "imp concern",
				Recommendation:        "rec concern",
				Confidence:            review.ConfidenceMedium,
				SourceFindingIDs:      []string{"F-004"},
				AdjudicationRationale: "rat concern",
			},
		},
		Observations: []review.AdjudicatedItem{
			{
				Finding:               "Low observation",
				Location:              "d.go:99",
				Severity:              review.SeverityLow,
				Category:              "cat",
				Evidence:              "ev obs",
				FailureScenario:       "",
				Impact:                "imp obs",
				Recommendation:        "rec obs",
				Confidence:            review.ConfidenceLow,
				SourceFindingIDs:      []string{"F-006"},
				AdjudicationRationale: "rat obs",
			},
		},
		CoverageAudit: review.CoverageAudit{
			OverallAssessment: "Solid coverage.",
			CharterCoverage: []review.CharterCoverage{
				{CharterID: "hostile-generalist", Status: review.CoverageCovered, Notes: "second charter"},
				{CharterID: "intent-requirements", Status: review.CoverageCovered, Notes: "first charter"},
			},
		},
	}

	md := RenderMarkdown(unsorted)

	idxA1 := strings.Index(md, "### A-001: Critical high-conf finding")
	idxA2 := strings.Index(md, "### A-002: Critical medium-conf finding")
	idxA3 := strings.Index(md, "### A-003: Low finding")
	idxA4 := strings.Index(md, "### A-004: Medium concern")
	idxA5 := strings.Index(md, "### A-005: Low observation")

	if idxA1 < 0 || idxA2 < 0 || idxA3 < 0 || idxA4 < 0 || idxA5 < 0 {
		t.Fatalf("missing expected sequential A-001..A-005 headings in markdown:\n%s", md)
	}
	if !(idxA1 < idxA2 && idxA2 < idxA3 && idxA3 < idxA4 && idxA4 < idxA5) {
		t.Fatalf("headings out of deterministic order: A1=%d A2=%d A3=%d A4=%d A5=%d", idxA1, idxA2, idxA3, idxA4, idxA5)
	}
	if strings.Contains(md, "WRONG-") {
		t.Fatalf("expected defensive NormalizeResult to overwrite pre-existing bogus IDs")
	}

	// Verify RenderJSON also normalizes defensively.
	raw, err := RenderJSON(unsorted)
	if err != nil {
		t.Fatalf("RenderJSON error: %v", err)
	}
	var decoded struct {
		Findings     []review.AdjudicatedItem `json:"findings"`
		Concerns     []review.AdjudicatedItem `json:"concerns"`
		Observations []review.AdjudicatedItem `json:"observations"`
		Coverage     review.CoverageAudit     `json:"coverage_audit"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal error: %v", err)
	}
	if len(decoded.Findings) != 3 || decoded.Findings[0].ID != "A-001" || decoded.Findings[1].ID != "A-002" || decoded.Findings[2].ID != "A-003" {
		t.Fatalf("unexpected JSON findings order/IDs: %+v", decoded.Findings)
	}
	if decoded.Findings[0].Finding != "Critical high-conf finding" {
		t.Fatalf("expected highest severity+confidence first, got %q", decoded.Findings[0].Finding)
	}
	if len(decoded.Concerns) != 1 || decoded.Concerns[0].ID != "A-004" {
		t.Fatalf("unexpected JSON concerns ID: %+v", decoded.Concerns)
	}
	if len(decoded.Observations) != 1 || decoded.Observations[0].ID != "A-005" {
		t.Fatalf("unexpected JSON observations ID: %+v", decoded.Observations)
	}
	if len(decoded.Coverage.CharterCoverage) != 2 || decoded.Coverage.CharterCoverage[0].CharterID != "intent-requirements" {
		t.Fatalf("expected charter coverage ordered by Charters slice, got %+v", decoded.Coverage.CharterCoverage)
	}
}

func TestRenderMarkdownFullSnapshotAndFlaggedOmission(t *testing.T) {
	base := review.Result{
		Mode:          evidence.ModeBAR,
		TargetSummary: "docs/spec.md",
		Provider:      "mock",
		Model:         "mock-v1",
		Charters:      []string{"intent-requirements", "hostile-generalist"},
		Duration:      1234 * time.Millisecond,
		Warnings:      []string{"secondary evidence truncated by 512 bytes"},
		Findings: []review.AdjudicatedItem{
			{
				Finding:               "Missing auth check on admin endpoint",
				Location:              "docs/spec.md:42",
				Severity:              review.SeverityHigh,
				Category:              "security",
				Evidence:              "Section 3 omits authorization requirement",
				FailureScenario:       "Unauthenticated caller invokes admin mutation",
				Impact:                "Privilege escalation",
				Recommendation:        "Require admin RBAC role before handler execution",
				Confidence:            review.ConfidenceHigh,
				SourceFindingIDs:      []string{"F-001", "F-002"},
				AdjudicationRationale: "Corroborated by two independent reviewers",
			},
		},
		Concerns: []review.AdjudicatedItem{
			{
				Finding:               "Unclear retry backoff cap",
				Location:              "docs/spec.md:88",
				Severity:              review.SeverityMedium,
				Category:              "reliability",
				Evidence:              "Retries specified without upper bound",
				FailureScenario:       "Retry storm during upstream outage",
				Impact:                "Cascading latency",
				Recommendation:        "Document explicit max backoff and jitter",
				Confidence:            review.ConfidenceMedium,
				SourceFindingIDs:      []string{"F-003"},
				AdjudicationRationale: "Needs clarification from author",
			},
		},
		Observations: []review.AdjudicatedItem{
			{
				Finding:               "Observation without failure scenario",
				Location:              "docs/spec.md:10",
				Severity:              review.SeverityLow,
				Category:              "clarity",
				Evidence:              "Acronym used before definition",
				FailureScenario:       "",
				Impact:                "Minor reader friction",
				Recommendation:        "Expand acronym on first use",
				Confidence:            review.ConfidenceHigh,
				SourceFindingIDs:      []string{"F-004"},
				AdjudicationRationale: "Informational polish",
			},
			{
				Finding:               "Observation with failure scenario",
				Location:              "docs/spec.md:120",
				Severity:              review.SeverityLow,
				Category:              "maintainability",
				Evidence:              "Two glossary sections exist",
				FailureScenario:       "Future edits update only one glossary causing drift",
				Impact:                "Inconsistent terminology",
				Recommendation:        "Consolidate into one glossary",
				Confidence:            review.ConfidenceMedium,
				SourceFindingIDs:      []string{"F-005"},
				AdjudicationRationale: "Non-blocking improvement",
			},
		},
		Dismissed: []review.DismissedItem{
			{
				SourceFindingIDs: []string{"F-006"},
				Reason:           "Contradicted by section 1.2 which explicitly defines the timeout.",
			},
		},
		CoverageAudit: review.CoverageAudit{
			OverallAssessment: "All active charters completed with high signal.",
			CharterCoverage: []review.CharterCoverage{
				{CharterID: "intent-requirements", Status: review.CoverageCovered, Notes: "Checked all requirements"},
				{CharterID: "hostile-generalist", Status: review.CoveragePartial, Notes: "Secondary context truncated"},
			},
			BlindSpots:           []string{"Runtime load behavior not visible in spec"},
			RecommendedFollowups: []string{"Add benchmark acceptance criteria"},
		},
	}

	// Without Flagged outputs, Flagged section must be omitted.
	mdNoFlagged := RenderMarkdown(base)
	mustContain := []string{
		"# Skeptics' Council Review Report",
		"docs/spec.md",
		"secondary evidence truncated by 512 bytes",
		"## Findings (Actionable)",
		"### A-001: Missing auth check on admin endpoint",
		"F-001, F-002",
		"## Concerns (Investigate)",
		"### A-002: Unclear retry backoff cap",
		"## Observations (Informational)",
		"### A-003: Observation without failure scenario",
		"### A-004: Observation with failure scenario",
		"Future edits update only one glossary causing drift",
		"## Coverage & Blind-Spot Audit",
		"All active charters completed with high signal.",
		"Runtime load behavior not visible in spec",
		"Add benchmark acceptance criteria",
		"## Dismissed Candidates",
		"Contradicted by section 1.2",
	}
	for _, want := range mustContain {
		if !strings.Contains(mdNoFlagged, want) {
			t.Errorf("expected markdown to contain %q\nfull output:\n%s", want, mdNoFlagged)
		}
	}
	if strings.Contains(mdNoFlagged, "## Flagged / Unrepairable Outputs") {
		t.Errorf("expected Flagged section to be omitted when Flagged is empty")
	}

	// Verify Failure Scenario is omitted for A-003 (empty) and present for A-004 (non-empty).
	a3Start := strings.Index(mdNoFlagged, "### A-003: Observation without failure scenario")
	a4Start := strings.Index(mdNoFlagged, "### A-004: Observation with failure scenario")
	covStart := strings.Index(mdNoFlagged, "## Coverage & Blind-Spot Audit")
	if a3Start < 0 || a4Start < 0 || covStart < 0 {
		t.Fatalf("missing observation/coverage markers")
	}
	a3Block := mdNoFlagged[a3Start:a4Start]
	a4Block := mdNoFlagged[a4Start:covStart]
	if strings.Contains(a3Block, "Failure Scenario") {
		t.Errorf("expected empty Failure Scenario to be omitted in Observation A-003:\n%s", a3Block)
	}
	if !strings.Contains(a4Block, "**Failure Scenario:** Future edits update only one glossary causing drift") {
		t.Errorf("expected non-empty Failure Scenario to be rendered in Observation A-004:\n%s", a4Block)
	}

	// With Flagged outputs present, Flagged section must render.
	withFlagged := base
	withFlagged.Flagged = []review.FlaggedOutput{
		{
			Stage:      "stage2",
			CharterID:  "ruleset-compliance",
			Error:      "schema validation failed: missing findings",
			RawExcerpt: `{"broken": true}`,
		},
	}
	mdWithFlagged := RenderMarkdown(withFlagged)
	if !strings.Contains(mdWithFlagged, "## Flagged / Unrepairable Outputs") {
		t.Fatalf("expected Flagged section when Flagged is non-empty")
	}
	if !strings.Contains(mdWithFlagged, "ruleset-compliance") || !strings.Contains(mdWithFlagged, `{"broken": true}`) {
		t.Fatalf("expected flagged charter and raw excerpt in markdown:\n%s", mdWithFlagged)
	}
}

func TestRenderMarkdownAdversarialEscapingAndDynamicFence(t *testing.T) {
	// Multi-byte excerpt exceeding 2 KiB plus quadruple backticks.
	longMultiByte := strings.Repeat("é", review.ExcerptMaxBytes) // 4 KiB of 2-byte UTF-8 runes

	res := review.Result{
		Mode:          evidence.ModeCAR,
		TargetSummary: "repo",
		Provider:      "mock",
		Model:         "mock",
		Charters:      []string{"hostile-generalist"},
		CoverageAudit: review.CoverageAudit{
			OverallAssessment: "Audit complete.",
			CharterCoverage: []review.CharterCoverage{
				{
					CharterID: "hostile-generalist",
					Status:    review.CoveragePartial,
					Notes:     "col1 | col2\r\nline2\nline3\rline4",
				},
			},
		},
		Dismissed: []review.DismissedItem{
			{
				SourceFindingIDs: []string{"F-001"},
				Reason:           "bad | pipe\nwith newline",
			},
		},
		Flagged: []review.FlaggedOutput{
			{
				Stage:      "stage2",
				CharterID:  "c1",
				Error:      "malformed",
				RawExcerpt: "before\n```\ninner triple\n```\nafter",
			},
			{
				Stage:      "stage3",
				CharterID:  "c2",
				Error:      "malformed quad",
				RawExcerpt: "before\n````json\n{\"a\":1}\n````\nafter",
			},
			{
				Stage:      "stage2",
				CharterID:  "c3",
				Error:      "oversized utf8",
				RawExcerpt: longMultiByte,
			},
		},
	}

	md := RenderMarkdown(res)

	// Table cell escaping: pipes escaped, CRLF/LF/CR collapsed to spaces.
	if !strings.Contains(md, `col1 \| col2 line2 line3 line4`) {
		t.Errorf("expected CharterCoverage Notes cell to escape '|' and collapse newlines:\n%s", md)
	}
	if !strings.Contains(md, `bad \| pipe with newline`) {
		t.Errorf("expected Dismissed Reason cell to escape '|' and collapse newlines:\n%s", md)
	}

	// Dynamic code fence for triple backticks must use at least 4 backticks.
	if !strings.Contains(md, "````text\nbefore\n```\ninner triple\n```\nafter\n````") {
		t.Errorf("expected 4-backtick dynamic fence around triple-backtick excerpt:\n%s", md)
	}

	// Dynamic code fence for quadruple backticks must use at least 5 backticks.
	if !strings.Contains(md, "`````text\nbefore\n````json\n{\"a\":1}\n````\nafter\n`````") {
		t.Errorf("expected 5-backtick dynamic fence around quadruple-backtick excerpt:\n%s", md)
	}

	// UTF-8 validity and truncation guard for oversized excerpt.
	if !utf8.ValidString(md) {
		t.Errorf("rendered markdown contains invalid UTF-8")
	}
	if strings.Contains(md, longMultiByte) {
		t.Errorf("expected oversized raw excerpt to be truncated to ExcerptMaxBytes")
	}
}

func TestRenderJSONContractAndNonNullEmptySlices(t *testing.T) {
	// Zero-value slices everywhere to verify [] serialization (never null).
	empty := review.Result{
		Mode:          evidence.ModeBAR,
		TargetSummary: "docs/prd.md",
		Provider:      "mock",
		Model:         "mock-v1",
		Duration:      42 * time.Millisecond,
	}

	raw, err := RenderJSON(empty)
	if err != nil {
		t.Fatalf("RenderJSON error: %v", err)
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("json.Unmarshal top-level error: %v", err)
	}

	requiredKeys := []string{
		"schema_version",
		"mode",
		"target_summary",
		"provider",
		"model",
		"charters",
		"duration_ms",
		"warnings",
		"findings",
		"concerns",
		"observations",
		"dismissed",
		"coverage_audit",
		"flagged_outputs",
	}
	for _, k := range requiredKeys {
		if _, ok := top[k]; !ok {
			t.Errorf("missing required top-level JSON key %q", k)
		}
	}
	if len(top) != len(requiredKeys) {
		t.Errorf("expected exactly %d top-level keys, got %d: %v", len(requiredKeys), len(top), top)
	}

	var version int
	if err := json.Unmarshal(top["schema_version"], &version); err != nil || version != 1 {
		t.Errorf("expected schema_version == 1, got %s (err=%v)", string(top["schema_version"]), err)
	}

	var durationMs int64
	if err := json.Unmarshal(top["duration_ms"], &durationMs); err != nil || durationMs != 42 {
		t.Errorf("expected duration_ms == 42, got %s (err=%v)", string(top["duration_ms"]), err)
	}

	// All top-level array fields must be literal "[]" (never "null").
	arrayKeys := []string{"charters", "warnings", "findings", "concerns", "observations", "dismissed", "flagged_outputs"}
	for _, k := range arrayKeys {
		if strings.TrimSpace(string(top[k])) != "[]" {
			t.Errorf("expected top-level %q to serialize as [], got %s", k, string(top[k]))
		}
	}

	// Nested coverage_audit arrays must also be literal "[]" (never "null").
	var cov map[string]json.RawMessage
	if err := json.Unmarshal(top["coverage_audit"], &cov); err != nil {
		t.Fatalf("unmarshal coverage_audit: %v", err)
	}
	for _, k := range []string{"charter_coverage", "blind_spots", "recommended_followups"} {
		if strings.TrimSpace(string(cov[k])) != "[]" {
			t.Errorf("expected coverage_audit.%s to serialize as [], got %s", k, string(cov[k]))
		}
	}
}

func TestParseFailOn(t *testing.T) {
	valid := []struct {
		in   string
		want review.Severity
	}{
		{"critical", review.SeverityCritical},
		{"high", review.SeverityHigh},
		{"medium", review.SeverityMedium},
		{"low", review.SeverityLow},
	}
	for _, tc := range valid {
		got, err := ParseFailOn(tc.in)
		if err != nil {
			t.Errorf("ParseFailOn(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("ParseFailOn(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{"", " ", "HIGH", "Critical", "medium ", " low", "urgent", "info"}
	for _, in := range invalid {
		_, err := ParseFailOn(in)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Errorf("ParseFailOn(%q) error = %v, want secerr.ErrValidation", in, err)
		}
	}
}

func TestCheckFailOnMatrixAndTierIsolation(t *testing.T) {
	severities := []review.Severity{
		review.SeverityCritical,
		review.SeverityHigh,
		review.SeverityMedium,
		review.SeverityLow,
	}

	for _, findingSev := range severities {
		res := review.Result{
			Findings: []review.AdjudicatedItem{
				{Severity: findingSev, Finding: "test"},
			},
		}
		for _, threshold := range severities {
			err := CheckFailOn(res, threshold)
			wantErr := review.SeverityRank(findingSev) <= review.SeverityRank(threshold)
			if wantErr && !errors.Is(err, secerr.ErrFindingsThreshold) {
				t.Errorf("CheckFailOn(finding=%s, threshold=%s) = %v, want ErrFindingsThreshold", findingSev, threshold, err)
			}
			if !wantErr && err != nil {
				t.Errorf("CheckFailOn(finding=%s, threshold=%s) = %v, want nil", findingSev, threshold, err)
			}
		}
	}

	// Critical Concerns and Critical Observations MUST NEVER trigger ErrFindingsThreshold.
	nonBlocking := review.Result{
		Concerns: []review.AdjudicatedItem{
			{Severity: review.SeverityCritical, Finding: "critical concern"},
		},
		Observations: []review.AdjudicatedItem{
			{Severity: review.SeverityCritical, Finding: "critical observation"},
		},
	}
	for _, threshold := range severities {
		if err := CheckFailOn(nonBlocking, threshold); err != nil {
			t.Errorf("CheckFailOn(concerns/observations only, threshold=%s) = %v, want nil", threshold, err)
		}
	}

	// Empty findings returns nil.
	if err := CheckFailOn(review.Result{}, review.SeverityLow); err != nil {
		t.Errorf("CheckFailOn(empty, low) = %v, want nil", err)
	}

	// Invalid threshold passed directly returns ErrValidation.
	if err := CheckFailOn(review.Result{}, review.Severity("HIGH")); !errors.Is(err, secerr.ErrValidation) {
		t.Errorf("CheckFailOn(invalid threshold) = %v, want ErrValidation", err)
	}
}

func TestRenderEstimateSummaryMarkdownAndJSON(t *testing.T) {
	base := review.Result{
		Mode:          evidence.ModeCAR,
		TargetSummary: "diff HEAD~1..HEAD",
		Provider:      "mock",
		Model:         "mock-v1",
		Charters:      []string{"intent-requirements", "security-abuse"},
		Duration:      100 * time.Millisecond,
	}

	// 1. Estimate == nil: Markdown has no Estimator metadata lines, JSON omits "estimate".
	mdNil := RenderMarkdown(base)
	for _, absent := range []string{"**Target Kind:**", "**Scope Tier:**", "**Panel Cap:**", "**Matched Signals:**"} {
		if strings.Contains(mdNil, absent) {
			t.Errorf("expected %q to be omitted when Estimate is nil:\n%s", absent, mdNil)
		}
	}
	rawNil, err := RenderJSON(base)
	if err != nil {
		t.Fatalf("RenderJSON(nil estimate): %v", err)
	}
	var topNil map[string]json.RawMessage
	if err := json.Unmarshal(rawNil, &topNil); err != nil {
		t.Fatalf("unmarshal nil estimate JSON: %v", err)
	}
	if _, exists := topNil["estimate"]; exists {
		t.Fatalf("expected 'estimate' key to be omitted when Estimate is nil")
	}

	// 2. Estimate != nil: Markdown renders target kind, scope tier, panel cap, matched signals;
	//    JSON emits additive "estimate" under schema_version: 1 with zero null slices.
	withEst := base
	withEst.Estimate = &review.EstimateSummary{
		RecommendedMode: "car",
		EffectiveMode:   "car",
		TargetKind:      "code",
		ScopeTier:       "standard",
		MaxReviewers:    6,
		MatchedSignals:  []string{"auth/", "jwt"},
		Selected: []review.EstimateSelection{
			{
				CharterID:      "intent-requirements",
				Group:          "core",
				Source:         "builtin",
				Reason:         "core baseline",
				MatchedSignals: nil, // intentionally nil to assert [] serialization
			},
			{
				CharterID:      "security-abuse",
				Group:          "specialist",
				Source:         "builtin",
				Reason:         "matched signals",
				MatchedSignals: []string{"auth/", "jwt"},
			},
		},
	}

	mdEst := RenderMarkdown(withEst)
	for _, want := range []string{
		"- **Target Kind:** `code`",
		"- **Scope Tier:** `standard`",
		"- **Panel Cap:** 6",
		"- **Matched Signals:** auth/, jwt",
	} {
		if !strings.Contains(mdEst, want) {
			t.Errorf("expected Markdown to contain %q\nfull output:\n%s", want, mdEst)
		}
	}

	rawEst, err := RenderJSON(withEst)
	if err != nil {
		t.Fatalf("RenderJSON(with estimate): %v", err)
	}
	var topEst map[string]json.RawMessage
	if err := json.Unmarshal(rawEst, &topEst); err != nil {
		t.Fatalf("unmarshal with estimate JSON: %v", err)
	}
	var schemaVer int
	if err := json.Unmarshal(topEst["schema_version"], &schemaVer); err != nil || schemaVer != 1 {
		t.Fatalf("expected schema_version == 1, got %s", string(topEst["schema_version"]))
	}
	estRaw, ok := topEst["estimate"]
	if !ok {
		t.Fatalf("expected additive 'estimate' key in JSON")
	}
	if strings.Contains(string(estRaw), ": null") || strings.Contains(string(estRaw), ":null") {
		t.Fatalf("estimate JSON must contain zero null slices, got:\n%s", string(estRaw))
	}

	// Verify nil EstimateSummary slices serialize as [] (never null).
	emptyEst := base
	emptyEst.Estimate = &review.EstimateSummary{
		RecommendedMode: "bar",
		EffectiveMode:   "bar",
		TargetKind:      "spec",
		ScopeTier:       "small",
		MaxReviewers:    6,
		MatchedSignals:  nil,
		Selected:        nil,
	}
	rawEmptyEst, err := RenderJSON(emptyEst)
	if err != nil {
		t.Fatalf("RenderJSON(empty estimate slices): %v", err)
	}
	var topEmpty map[string]json.RawMessage
	if err := json.Unmarshal(rawEmptyEst, &topEmpty); err != nil {
		t.Fatalf("unmarshal empty estimate JSON: %v", err)
	}
	var estObj map[string]json.RawMessage
	if err := json.Unmarshal(topEmpty["estimate"], &estObj); err != nil {
		t.Fatalf("unmarshal estimate object: %v", err)
	}
	for _, k := range []string{"matched_signals", "selected"} {
		if strings.TrimSpace(string(estObj[k])) != "[]" {
			t.Errorf("expected estimate.%s to serialize as [], got %s", k, string(estObj[k]))
		}
	}
}

func TestRenderMixedProviderAndEstimateRoleMetadata(t *testing.T) {
	res := review.Result{
		Mode:          evidence.ModeCAR,
		TargetSummary: "diff HEAD~1..HEAD",
		Provider:      "mixed (claude, ollama)",
		Model:         "",
		Charters:      []string{"intent-requirements", "security-abuse"},
		Duration:      250 * time.Millisecond,
		Estimate: &review.EstimateSummary{
			RecommendedMode: "car",
			EffectiveMode:   "car",
			TargetKind:      "code",
			ScopeTier:       "standard",
			MaxReviewers:    6,
			MatchedSignals:  []string{"auth/"},
			Selected: []review.EstimateSelection{
				{
					CharterID:      "intent-requirements",
					Group:          "core",
					Source:         "builtin",
					Reason:         "core baseline",
					MatchedSignals: nil,
					Provider:       "claude",
					Model:          "claude-sonnet",
					Access:         "read-only",
				},
				{
					CharterID:      "security-abuse",
					Group:          "specialist",
					Source:         "builtin",
					Reason:         "matched auth",
					MatchedSignals: []string{"auth/"},
					Provider:       "ollama",
					Model:          "qwen2.5",
					Access:         "inline",
				},
			},
			Adjudicator: &review.EstimateSelection{
				CharterID:      "adjudicator",
				Group:          "adjudicator",
				Source:         "builtin",
				Reason:         "stage4 adjudicator",
				MatchedSignals: nil,
				Provider:       "claude",
				Model:          "claude-opus",
				Access:         "read-only",
			},
		},
	}

	// 1. Markdown renders mixed provider cleanly without empty parens when Model == "".
	md := RenderMarkdown(res)
	wantLine := "- **Provider:** `mixed (claude, ollama)`\n"
	if !strings.Contains(md, wantLine) {
		t.Fatalf("expected Markdown to contain %q, got:\n%s", wantLine, md)
	}
	if strings.Contains(md, "(`") || strings.Contains(md, "()") {
		t.Fatalf("expected no model parens when Model is empty, got:\n%s", md)
	}

	// 2. JSON round-trips additive per-selection Provider/Model/Access and Adjudicator under schema_version: 1 with non-nil [].
	raw, err := RenderJSON(res)
	if err != nil {
		t.Fatalf("RenderJSON(mixed): %v", err)
	}
	var decoded JSONReport
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if decoded.SchemaVersion != 1 {
		t.Fatalf("SchemaVersion = %d, want 1", decoded.SchemaVersion)
	}
	if decoded.Provider != "mixed (claude, ollama)" || decoded.Model != "" {
		t.Fatalf("unexpected decoded provider/model: %q / %q", decoded.Provider, decoded.Model)
	}
	if decoded.Estimate == nil || decoded.Estimate.Adjudicator == nil {
		t.Fatalf("expected decoded.Estimate and Adjudicator to be non-nil")
	}
	if decoded.Estimate.Selected[0].Provider != "claude" || decoded.Estimate.Selected[0].Model != "claude-sonnet" || decoded.Estimate.Selected[0].Access != "read-only" {
		t.Fatalf("unexpected Selected[0] role fields: %+v", decoded.Estimate.Selected[0])
	}
	if decoded.Estimate.Selected[1].Provider != "ollama" || decoded.Estimate.Selected[1].Model != "qwen2.5" || decoded.Estimate.Selected[1].Access != "inline" {
		t.Fatalf("unexpected Selected[1] role fields: %+v", decoded.Estimate.Selected[1])
	}
	if decoded.Estimate.Adjudicator.Provider != "claude" || decoded.Estimate.Adjudicator.Model != "claude-opus" || decoded.Estimate.Adjudicator.Access != "read-only" {
		t.Fatalf("unexpected Adjudicator role fields: %+v", decoded.Estimate.Adjudicator)
	}
	if strings.Contains(string(raw), ": null") || strings.Contains(string(raw), ":null") {
		t.Fatalf("JSON output must contain zero null slices, got:\n%s", string(raw))
	}
}

func TestRenderMarkdown_FlaggedEmptyExcerptOmitsFence(t *testing.T) {
	res := review.Result{
		Mode:          evidence.ModeBAR,
		TargetSummary: "docs/spec.md",
		Provider:      "mock",
		Model:         "mock-v1",
		Charters:      []string{"intent-requirements", "ruleset-compliance", "hostile-generalist"},
		Duration:      100 * time.Millisecond,
		CoverageAudit: review.CoverageAudit{
			OverallAssessment: "Partial coverage due to timeout.",
			CharterCoverage: []review.CharterCoverage{
				{CharterID: "intent-requirements", Status: review.CoverageGap, Notes: "Timed out in Stage 2."},
				{CharterID: "ruleset-compliance", Status: review.CoverageGap, Notes: "Timed out in Stage 2."},
				{CharterID: "hostile-generalist", Status: review.CoverageUnrepairable, Notes: "Schema error."},
			},
		},
		Flagged: []review.FlaggedOutput{
			{
				Stage:      "stage2",
				CharterID:  "intent-requirements",
				Error:      "provider timeout after 3m0s (configured timeout 3m0s); raise timeout to allow more time",
				RawExcerpt: "",
			},
			{
				Stage:      "stage2",
				CharterID:  "ruleset-compliance",
				Error:      "provider timeout after 3m0s (configured timeout 3m0s); raise timeout to allow more time",
				RawExcerpt: "   \n\t  ",
			},
			{
				Stage:      "stage2",
				CharterID:  "hostile-generalist",
				Error:      "schema validation failed",
				RawExcerpt: `{"broken": true}`,
			},
		},
	}

	md := RenderMarkdown(res)

	idx1 := strings.Index(md, "### stage2 — intent-requirements")
	idx2 := strings.Index(md, "### stage2 — ruleset-compliance")
	idx3 := strings.Index(md, "### stage2 — hostile-generalist")
	idxEnd := strings.Index(md, "## Dismissed Candidates")
	if idx1 < 0 || idx2 < 0 || idx3 < 0 || idxEnd < 0 {
		t.Fatalf("missing expected flagged headings:\n%s", md)
	}

	block1 := md[idx1:idx2]
	block2 := md[idx2:idx3]
	block3 := md[idx3:idxEnd]

	if strings.Contains(block1, "```") {
		t.Errorf("empty RawExcerpt must omit fenced code block, got:\n%s", block1)
	}
	if !strings.Contains(block1, "- **Error:** provider timeout") {
		t.Errorf("empty RawExcerpt block must retain error line, got:\n%s", block1)
	}
	if strings.Contains(block2, "```") {
		t.Errorf("whitespace-only RawExcerpt must omit fenced code block, got:\n%s", block2)
	}
	if !strings.Contains(block3, "```text\n{\"broken\": true}\n```") {
		t.Errorf("non-empty RawExcerpt must still render fenced code block, got:\n%s", block3)
	}
}

func TestRenderEvidenceBasisVerificationHintAndCalibratedConsistency(t *testing.T) {
	// Include a degraded/timeout flagged output alongside an un-normalized target_text_only/high finding
	// and a verified_source/high concern to verify Result, RenderMarkdown, RenderJSON, and CheckFailOn
	// all agree on calibrated confidence and emit evidence_basis + verification_hint consistently.
	res := review.Result{
		Mode:          evidence.ModeBAR,
		TargetSummary: "docs/spec.md",
		Provider:      "mock",
		Model:         "mock-v1",
		Charters:      []string{"intent-requirements", "hostile-generalist"},
		Duration:      321 * time.Millisecond,
		Warnings:      []string{"stage2 charter hostile-generalist timed out after 5s; review continued without it"},
		Findings: []review.AdjudicatedItem{
			{
				Finding:               "Assumed unshown middleware omits rate limit",
				Location:              "docs/spec.md:40",
				Severity:              review.SeverityHigh,
				Category:              "security",
				Evidence:              "Spec assumes gateway enforces rate limit without citing code.",
				FailureScenario:       "If gateway lacks rate limiting, callers can flood /login.",
				Impact:                "Credential stuffing risk.",
				Recommendation:        "Verify gateway config or enforce rate limit in service.",
				Confidence:            review.ConfidenceHigh, // must calibrate to medium
				EvidenceBasis:         review.EvidenceBasisTargetTextOnly,
				VerificationHint:      "Run git grep RateLimit across internal/gateway/ to confirm.",
				SourceFindingIDs:      []string{"F-001"},
				AdjudicationRationale: "Upheld based on spec assumption.",
			},
		},
		Concerns: []review.AdjudicatedItem{
			{
				Finding:               "Empty basis/hint JSON key presence check",
				Location:              "docs/spec.md:50",
				Severity:              review.SeverityMedium,
				Category:              "clarity",
				Evidence:              "Section 4 leaves retry cap unspecified.",
				FailureScenario:       "Clients retry indefinitely.",
				Impact:                "Elevated load.",
				Recommendation:        "Specify max retries.",
				Confidence:            review.ConfidenceMedium,
				EvidenceBasis:         "",
				VerificationHint:      "",
				SourceFindingIDs:      []string{"F-002"},
				AdjudicationRationale: "Needs clarification.",
			},
		},
		CoverageAudit: review.CoverageAudit{
			OverallAssessment: "Degraded due to Stage 2 timeout.",
			CharterCoverage: []review.CharterCoverage{
				{CharterID: "intent-requirements", Status: review.CoverageCovered, Notes: "Completed."},
				{CharterID: "hostile-generalist", Status: review.CoverageGap, Notes: "Timed out in Stage 2."},
			},
			BlindSpots: []string{"Charter hostile-generalist timed out in Stage 2"},
		},
		Flagged: []review.FlaggedOutput{
			{
				Stage:     "stage2",
				CharterID: "hostile-generalist",
				Error:     "provider timeout after 5s",
			},
		},
	}

	norm := review.NormalizeResult(res)
	if norm.Findings[0].Confidence != review.ConfidenceMedium {
		t.Fatalf("NormalizeResult expected calibrated confidence=medium, got %q", norm.Findings[0].Confidence)
	}

	// 1. Markdown renders calibrated confidence, Evidence Basis, and Verification Hint directly under Location.
	md := RenderMarkdown(res)
	wantMeta := "- **Severity:** `high` | **Confidence:** `medium` | **Evidence Basis:** `target_text_only` | **Category:** `security`\n"
	if !strings.Contains(md, wantMeta) {
		t.Errorf("Markdown missing expected calibrated metadata line:\nwant: %q\ngot:\n%s", wantMeta, md)
	}
	wantLocHint := "- **Location:** `docs/spec.md:40`\n- **Verification Hint:** Run git grep RateLimit across internal/gateway/ to confirm.\n"
	if !strings.Contains(md, wantLocHint) {
		t.Errorf("Markdown must render Verification Hint directly under Location:\nwant: %q\ngot:\n%s", wantLocHint, md)
	}

	// 2. JSON (schema_version: 1) emits calibrated confidence AND always emits evidence_basis + verification_hint (no omitempty).
	raw, err := RenderJSON(res)
	if err != nil {
		t.Fatalf("RenderJSON error: %v", err)
	}
	var decoded struct {
		SchemaVersion int                         `json:"schema_version"`
		Findings      []map[string]json.RawMessage `json:"findings"`
		Concerns      []map[string]json.RawMessage `json:"concerns"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal error: %v", err)
	}
	if decoded.SchemaVersion != 1 {
		t.Fatalf("expected schema_version 1, got %d", decoded.SchemaVersion)
	}
	if strings.TrimSpace(string(decoded.Findings[0]["confidence"])) != `"medium"` {
		t.Fatalf("JSON finding confidence = %s, want \"medium\"", string(decoded.Findings[0]["confidence"]))
	}
	if strings.TrimSpace(string(decoded.Findings[0]["evidence_basis"])) != `"target_text_only"` {
		t.Fatalf("JSON finding evidence_basis = %s, want \"target_text_only\"", string(decoded.Findings[0]["evidence_basis"]))
	}
	if strings.TrimSpace(string(decoded.Findings[0]["verification_hint"])) != `"Run git grep RateLimit across internal/gateway/ to confirm."` {
		t.Fatalf("JSON finding verification_hint = %s", string(decoded.Findings[0]["verification_hint"]))
	}
	// Even when empty on Concern, both keys MUST be present (no omitempty).
	for _, key := range []string{"evidence_basis", "verification_hint"} {
		if _, ok := decoded.Concerns[0][key]; !ok {
			t.Errorf("JSON concern missing required key %q (must not use omitempty): %v", key, decoded.Concerns[0])
		}
	}

	// 3. CheckFailOn agrees with normalized Result on Tier 1 severity threshold (degraded run still evaluates Findings).
	if err := CheckFailOn(res, review.SeverityHigh); !errors.Is(err, secerr.ErrFindingsThreshold) {
		t.Fatalf("CheckFailOn(res, high) = %v, want ErrFindingsThreshold", err)
	}
	if err := CheckFailOn(norm, review.SeverityHigh); !errors.Is(err, secerr.ErrFindingsThreshold) {
		t.Fatalf("CheckFailOn(norm, high) = %v, want ErrFindingsThreshold", err)
	}
}

func TestFormatDurationBoundaries(t *testing.T) {
	cases := []struct {
		name string
		d    time.Duration
		want string
	}{
		{"negative clamped", -5 * time.Millisecond, "0ms"},
		{"zero", 0, "0ms"},
		{"320ms", 320 * time.Millisecond, "320ms"},
		{"999ms", 999 * time.Millisecond, "999ms"},
		{"999600us rounds to 1.0s", 999600 * time.Microsecond, "1.0s"},
		{"1s", 1 * time.Second, "1.0s"},
		{"48.2s", 48200 * time.Millisecond, "48.2s"},
		{"59.95s promotes to 1m 00s", 59950 * time.Millisecond, "1m 00s"},
		{"60s", 60 * time.Second, "1m 00s"},
		{"299.6s promotes to 5m 00s", 299600 * time.Millisecond, "5m 00s"},
		{"3599.9s promotes to 1h 00m 00s", 3599900 * time.Millisecond, "1h 00m 00s"},
		{"3600s", 3600 * time.Second, "1h 00m 00s"},
		{"1h 02m 05s", time.Hour + 2*time.Minute + 5*time.Second, "1h 02m 05s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatDuration(tc.d); got != tc.want {
				t.Fatalf("formatDuration(%v) = %q, want %q", tc.d, got, tc.want)
			}
		})
	}
}

func TestRenderMarkdownTriageSummaryAndOmission(t *testing.T) {
	// 0 items -> omit ## Triage Summary.
	empty := review.Result{
		Mode:          evidence.ModeBAR,
		TargetSummary: "docs/spec.md",
		Provider:      "mock",
		Charters:      []string{"intent-requirements"},
		Duration:      320 * time.Millisecond,
	}
	mdEmpty := RenderMarkdown(empty)
	if strings.Contains(mdEmpty, "## Triage Summary") {
		t.Fatalf("expected ## Triage Summary to be omitted when 0 items exist:\n%s", mdEmpty)
	}
	if !strings.Contains(mdEmpty, "- **Duration:** 320ms\n") {
		t.Fatalf("expected human-readable duration 320ms:\n%s", mdEmpty)
	}

	// >= 1 items -> render ## Triage Summary immediately after Run Metadata / Warnings.
	res := review.Result{
		Mode:          evidence.ModeCAR,
		TargetSummary: "docs/plan.md",
		Provider:      "mock",
		Charters:      []string{"intent-requirements", "security-abuse"},
		Duration:      307 * time.Second,
		Warnings:      []string{"sample warning"},
		Findings: []review.AdjudicatedItem{
			{
				Title:                 "Missing auth | guard",
				Finding:               "Detailed explanation of missing auth guard.",
				Location:              "api/handler.go:42",
				Severity:              review.SeverityHigh,
				Category:              "security",
				Evidence:              "No auth check",
				FailureScenario:       "Unauthorized access",
				Impact:                "Data leak",
				Recommendation:        "Add auth",
				Confidence:            review.ConfidenceHigh,
				EvidenceBasis:         review.EvidenceBasisVerifiedSource,
				VerificationHint:      "Inspect api/handler.go:42",
				SourceFindingIDs:      []string{"F-001"},
				AdjudicationRationale: "Upheld.",
			},
		},
		Concerns: []review.AdjudicatedItem{
			{
				Title:                 "Unbounded retry loop",
				Finding:               "Retries have no cap.",
				Location:              "client/retry.go:10",
				Severity:              review.SeverityMedium,
				Category:              "reliability",
				Evidence:              "No max attempts",
				FailureScenario:       "Retry storm",
				Impact:                "CPU exhaustion",
				Recommendation:        "Cap retries",
				Confidence:            review.ConfidenceMedium,
				EvidenceBasis:         review.EvidenceBasisTargetTextOnly,
				VerificationHint:      "Check client/retry.go:10",
				SourceFindingIDs:      []string{"S3-001"},
				AdjudicationRationale: "Concern.",
			},
		},
		Observations: []review.AdjudicatedItem{
			{
				Title:                 "Simplify helper name",
				Finding:               "Helper name is verbose.",
				Location:              "pkg/util.go:5",
				Severity:              review.SeverityLow,
				Category:              "clarity",
				Evidence:              "Long identifier",
				FailureScenario:       "",
				Impact:                "Readability",
				Recommendation:        "Rename helper",
				Confidence:            review.ConfidenceLow,
				EvidenceBasis:         review.EvidenceBasisVerifiedSource,
				VerificationHint:      "Check pkg/util.go:5",
				SourceFindingIDs:      []string{"F-002"},
				AdjudicationRationale: "Observation.",
			},
		},
	}

	md := RenderMarkdown(res)
	if !strings.Contains(md, "- **Duration:** 5m 07s\n") {
		t.Fatalf("expected human-readable duration 5m 07s:\n%s", md)
	}

	idxWarn := strings.Index(md, "### Warnings")
	idxTriage := strings.Index(md, "## Triage Summary")
	idxFindings := strings.Index(md, "## Findings (Actionable)")
	if idxWarn < 0 || idxTriage < 0 || idxFindings < 0 {
		t.Fatalf("missing expected section markers:\n%s", md)
	}
	if !(idxWarn < idxTriage && idxTriage < idxFindings) {
		t.Fatalf("expected ## Triage Summary between ### Warnings (%d) and ## Findings (%d), got %d", idxWarn, idxFindings, idxTriage)
	}

	wantHeader := "| ID | Tier | Severity | Confidence | Basis | Title | Location |"
	if !strings.Contains(md, wantHeader) {
		t.Fatalf("missing exact 7-column triage header %q:\n%s", wantHeader, md)
	}
	for _, wantRow := range []string{
		`| A-001 | Finding | high | high | verified_source | Missing auth \| guard | api/handler.go:42 |`,
		`| A-002 | Concern | medium | medium | target_text_only | Unbounded retry loop | client/retry.go:10 |`,
		`| A-003 | Observation | low | low | verified_source | Simplify helper name | pkg/util.go:5 |`,
	} {
		if !strings.Contains(md, wantRow) {
			t.Errorf("missing expected triage row %q:\n%s", wantRow, md)
		}
	}
}

func TestRenderMarkdownItemHeadlineAndInjectionSafety(t *testing.T) {
	res := review.Result{
		Mode:          evidence.ModeBAR,
		TargetSummary: "docs/spec.md",
		Provider:      "mock",
		Charters:      []string{"security-abuse"},
		Duration:      100 * time.Millisecond,
		Findings: []review.AdjudicatedItem{
			{
				Title:                 "Direct title\r\n## Injected | col",
				Finding:               "Full detailed finding body for A-001.",
				Location:              "spec.md:10",
				Severity:              review.SeverityCritical,
				Category:              "security",
				Evidence:              "ev",
				FailureScenario:       "fs",
				Impact:                "imp",
				Recommendation:        "rec",
				Confidence:            review.ConfidenceHigh,
				EvidenceBasis:         review.EvidenceBasisVerifiedSource,
				VerificationHint:      "hint",
				SourceFindingIDs:      []string{"F-001"},
				AdjudicationRationale: "rat",
			},
			{
				Title:                 "", // empty title -> fallback to Finding
				Finding:               "Fallback finding\r\n## Injected | col",
				Location:              "spec.md:20",
				Severity:              review.SeverityHigh,
				Category:              "security",
				Evidence:              "ev",
				FailureScenario:       "fs",
				Impact:                "imp",
				Recommendation:        "rec",
				Confidence:            review.ConfidenceHigh,
				EvidenceBasis:         review.EvidenceBasisVerifiedSource,
				VerificationHint:      "hint",
				SourceFindingIDs:      []string{"F-002"},
				AdjudicationRationale: "rat",
			},
		},
	}

	md := RenderMarkdown(res)

	// Zero injected "## Injected" heading lines anywhere in the rendered Markdown.
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "## Injected") {
			t.Fatalf("markdown heading injection occurred: line=%q\nfull:\n%s", line, md)
		}
	}

	// Both items render single-line headings via itemHeadline.
	if !strings.Contains(md, "### A-001: Direct title ## Injected | col\n") {
		t.Fatalf("expected sanitized single-line heading for A-001:\n%s", md)
	}
	if !strings.Contains(md, "### A-002: Fallback finding ## Injected | col\n") {
		t.Fatalf("expected sanitized single-line fallback heading for A-002:\n%s", md)
	}

	// Triage Summary table rows remain intact with escaped pipes.
	if !strings.Contains(md, `| A-001 | Finding | critical | high | verified_source | Direct title ## Injected \| col | spec.md:10 |`) {
		t.Fatalf("expected intact escaped triage row for A-001:\n%s", md)
	}
	if !strings.Contains(md, `| A-002 | Finding | high | high | verified_source | Fallback finding ## Injected \| col | spec.md:20 |`) {
		t.Fatalf("expected intact escaped triage row for A-002:\n%s", md)
	}

	// When Title != "" and VerificationHint != "", - **Verification Hint:** appears directly under - **Location:** followed by - **Finding:**.
	wantLocHintFinding := "- **Location:** `spec.md:10`\n- **Verification Hint:** hint\n- **Finding:** Full detailed finding body for A-001.\n"
	if !strings.Contains(md, wantLocHintFinding) {
		t.Fatalf("expected - **Verification Hint:** then - **Finding:** right after - **Location:** when Title is non-empty:\n%s", md)
	}

	// When Title == "", - **Finding:** is NOT duplicated.
	idxA2 := strings.Index(md, "### A-002:")
	idxConcerns := strings.Index(md, "## Concerns (Investigate)")
	a2Block := md[idxA2:idxConcerns]
	if strings.Contains(a2Block, "- **Finding:**") {
		t.Fatalf("expected no duplicate - **Finding:** when Title is empty:\n%s", a2Block)
	}
}

func TestRenderMarkdownCharterAttributionAndJSONContract(t *testing.T) {
	res := review.Result{
		Mode:          evidence.ModeCAR,
		TargetSummary: "docs/plan.md",
		Provider:      "mock",
		Charters:      []string{"security-abuse", "hostile-generalist"},
		Duration:      48200 * time.Millisecond,
		SourceCharterByID: map[string]string{
			"F-001":  "security-abuse",
			"S3-001": "hostile-generalist",
			"F-003":  "security-abuse",
		},
		Findings: []review.AdjudicatedItem{
			{
				Title:                 "Missing auth check",
				Finding:               "Full finding.",
				Location:              "api.go:10",
				Severity:              review.SeverityHigh,
				Category:              "security",
				Evidence:              "ev",
				FailureScenario:       "fs",
				Impact:                "imp",
				Recommendation:        "rec",
				Confidence:            review.ConfidenceHigh,
				EvidenceBasis:         review.EvidenceBasisVerifiedSource,
				VerificationHint:      "hint",
				SourceFindingIDs:      []string{"F-001", "F-002", "S3-001"},
				AdjudicationRationale: "rat",
			},
		},
		Dismissed: []review.DismissedItem{
			{
				SourceFindingIDs: []string{"F-003", "F-004"},
				Reason:           "Refuted by code.",
			},
		},
	}

	md := RenderMarkdown(res)
	if !strings.Contains(md, "- **Source Findings:** `F-001 (security-abuse), F-002, S3-001 (hostile-generalist)`\n") {
		t.Fatalf("expected charter attribution with bare fallback on Source Findings:\n%s", md)
	}
	if !strings.Contains(md, "| F-003 (security-abuse), F-004 | Refuted by code. |") {
		t.Fatalf("expected charter attribution with bare fallback on Dismissed Candidates:\n%s", md)
	}
	if strings.Contains(md, "()") {
		t.Fatalf("must never render empty parens () for missing charter:\n%s", md)
	}

	// JSON includes schema_version: 1, title on every AdjudicatedItem, and source_charters when non-empty.
	raw, err := RenderJSON(res)
	if err != nil {
		t.Fatalf("RenderJSON error: %v", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("unmarshal JSON: %v", err)
	}
	var ver int
	if err := json.Unmarshal(top["schema_version"], &ver); err != nil || ver != 1 {
		t.Fatalf("schema_version = %s, want 1", string(top["schema_version"]))
	}
	if _, ok := top["source_charters"]; !ok {
		t.Fatalf("expected source_charters key when non-empty")
	}
	var charters map[string]string
	if err := json.Unmarshal(top["source_charters"], &charters); err != nil {
		t.Fatalf("unmarshal source_charters: %v", err)
	}
	if charters["F-001"] != "security-abuse" || charters["S3-001"] != "hostile-generalist" {
		t.Fatalf("unexpected source_charters: %v", charters)
	}
	var findings []map[string]json.RawMessage
	if err := json.Unmarshal(top["findings"], &findings); err != nil {
		t.Fatalf("unmarshal findings: %v", err)
	}
	if strings.TrimSpace(string(findings[0]["title"])) != `"Missing auth check"` {
		t.Fatalf("expected title in JSON finding, got %s", string(findings[0]["title"]))
	}

	// Empty SourceCharterByID -> omits source_charters key completely.
	empty := res
	empty.SourceCharterByID = map[string]string{}
	rawEmpty, err := RenderJSON(empty)
	if err != nil {
		t.Fatalf("RenderJSON(empty charters): %v", err)
	}
	var topEmpty map[string]json.RawMessage
	if err := json.Unmarshal(rawEmpty, &topEmpty); err != nil {
		t.Fatalf("unmarshal empty JSON: %v", err)
	}
	if _, exists := topEmpty["source_charters"]; exists {
		t.Fatalf("expected source_charters key to be omitted when empty, got %s", string(topEmpty["source_charters"]))
	}
}

func TestRenderMarkdownVerificationHintDirectlyUnderLocation(t *testing.T) {
	res := review.Result{
		Mode:          evidence.ModeBAR,
		TargetSummary: "docs/spec.md",
		Provider:      "mock",
		Charters:      []string{"security-abuse"},
		Duration:      100 * time.Millisecond,
		Findings: []review.AdjudicatedItem{
			{
				Title:                 "Hinted finding with title",
				Finding:               "Detailed finding text.",
				Location:              "docs/spec.md:10",
				Severity:              review.SeverityHigh,
				Category:              "security",
				Evidence:              "Missing auth clause.",
				FailureScenario:       "Unauthorized call.",
				Impact:                "Data exposure.",
				Recommendation:        "Add auth clause.",
				Confidence:            review.ConfidenceMedium,
				EvidenceBasis:         review.EvidenceBasisTargetTextOnly,
				VerificationHint:      "For the author: grep AuthMiddleware internal/api/",
				SourceFindingIDs:      []string{"F-001"},
				AdjudicationRationale: "Upheld.",
			},
		},
		Concerns: []review.AdjudicatedItem{
			{
				Title:                 "Unhinted concern with title",
				Finding:               "Detailed concern text.",
				Location:              "docs/spec.md:20",
				Severity:              review.SeverityMedium,
				Category:              "clarity",
				Evidence:              "Ambiguous timeout.",
				FailureScenario:       "Timeout mismatch.",
				Impact:                "Retries fail.",
				Recommendation:        "Document timeout.",
				Confidence:            review.ConfidenceMedium,
				EvidenceBasis:         review.EvidenceBasisTargetTextOnly,
				VerificationHint:      "",
				SourceFindingIDs:      []string{"F-002"},
				AdjudicationRationale: "Concern.",
			},
		},
	}

	md := RenderMarkdown(res)

	idxA1 := strings.Index(md, "### A-001:")
	idxConcerns := strings.Index(md, "## Concerns (Investigate)")
	idxObs := strings.Index(md, "## Observations (Informational)")
	if idxA1 < 0 || idxConcerns < 0 || idxObs < 0 {
		t.Fatalf("missing expected section markers:\n%s", md)
	}

	a1Block := md[idxA1:idxConcerns]
	a2Block := md[idxConcerns:idxObs]

	// Hinted item: count == 1 and line immediately following Location is Verification Hint (before Finding and Evidence).
	if got := strings.Count(a1Block, "- **Verification Hint:**"); got != 1 {
		t.Fatalf("expected exactly 1 Verification Hint in hinted item, got %d:\n%s", got, a1Block)
	}
	wantA1Lines := "- **Location:** `docs/spec.md:10`\n- **Verification Hint:** For the author: grep AuthMiddleware internal/api/\n- **Finding:** Detailed finding text.\n- **Evidence:** Missing auth clause.\n"
	if !strings.Contains(a1Block, wantA1Lines) {
		t.Fatalf("hinted item lines out of order:\nwant:\n%s\ngot:\n%s", wantA1Lines, a1Block)
	}

	// Empty-hint item: count == 0 and Finding appears directly after Location.
	if got := strings.Count(a2Block, "- **Verification Hint:**"); got != 0 {
		t.Fatalf("expected 0 Verification Hint bullets when empty, got %d:\n%s", got, a2Block)
	}
	wantA2Lines := "- **Location:** `docs/spec.md:20`\n- **Finding:** Detailed concern text.\n"
	if !strings.Contains(a2Block, wantA2Lines) {
		t.Fatalf("empty-hint item must render Finding directly after Location:\nwant:\n%s\ngot:\n%s", wantA2Lines, a2Block)
	}
}

func TestRewriteRuleAliases_TwoSidedBoundaries(t *testing.T) {
	baseAliases := map[string]string{
		"rules/01-a.md": "docs/plans/a.md",
	}

	cases := []struct {
		name    string
		in      string
		aliases map[string]string
		want    string
	}{
		{
			name:    "colon line number",
			in:      "rules/01-a.md:42",
			aliases: baseAliases,
			want:    "docs/plans/a.md:42",
		},
		{
			name:    "trailing period at end of string",
			in:      "see rules/01-a.md.",
			aliases: baseAliases,
			want:    "see docs/plans/a.md.",
		},
		{
			name:    "mid-sentence period followed by space",
			in:      "rules/01-a.md. Next sentence",
			aliases: baseAliases,
			want:    "docs/plans/a.md. Next sentence",
		},
		{
			name:    "parenthesized with trailing period",
			in:      "(rules/01-a.md.)",
			aliases: baseAliases,
			want:    "(docs/plans/a.md.)",
		},
		{
			name:    "period followed by comma",
			in:      "rules/01-a.md., next",
			aliases: baseAliases,
			want:    "docs/plans/a.md., next",
		},
		{
			name:    "backticks",
			in:      "check `rules/01-a.md` now",
			aliases: baseAliases,
			want:    "check `docs/plans/a.md` now",
		},
		{
			name:    "bak suffix untouched",
			in:      "backup rules/01-a.md.bak kept",
			aliases: baseAliases,
			want:    "backup rules/01-a.md.bak kept",
		},
		{
			name:    "prefixed path untouched",
			in:      "see lint/rules/01-a.md:12",
			aliases: baseAliases,
			want:    "see lint/rules/01-a.md:12",
		},
		{
			name: "overlapping key pair longest-first",
			in:   "compare rules/01-a.md.txt and rules/01-a.md:10",
			aliases: map[string]string{
				"rules/01-a.md":     "docs/plans/a.md",
				"rules/01-a.md.txt": "docs/plans/a-notes.txt",
			},
			want: "compare docs/plans/a-notes.txt and docs/plans/a.md:10",
		},
		{
			name: "non-chaining single pass",
			in:   "see rules/01-a.md and rules/02-b.md",
			aliases: map[string]string{
				"rules/01-a.md": "rules/02-b.md",
				"rules/02-b.md": "docs/plans/final.md",
			},
			want: "see rules/02-b.md and docs/plans/final.md",
		},
		{
			name:    "empty aliases noop",
			in:      "rules/01-a.md:42",
			aliases: nil,
			want:    "rules/01-a.md:42",
		},
		{
			name:    "empty text noop",
			in:      "",
			aliases: baseAliases,
			want:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RewriteRuleAliases(tc.in, tc.aliases); got != tc.want {
				t.Fatalf("RewriteRuleAliases(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// 50-iteration determinism check with overlapping aliases.
	detAliases := map[string]string{
		"rules/01-a.md":     "docs/plans/a.md",
		"rules/01-a.md.txt": "docs/plans/a-notes.txt",
		"rules/02-b.md":     "docs/specs/b.md",
	}
	detIn := "see rules/01-a.md.txt, rules/01-a.md:42, rules/02-b.md., lint/rules/01-a.md:1, rules/01-a.md.bak"
	wantDet := "see docs/plans/a-notes.txt, docs/plans/a.md:42, docs/specs/b.md., lint/rules/01-a.md:1, rules/01-a.md.bak"
	for i := 0; i < 50; i++ {
		if got := RewriteRuleAliases(detIn, detAliases); got != wantDet {
			t.Fatalf("iteration %d: RewriteRuleAliases = %q, want %q", i, got, wantDet)
		}
	}
}

func TestRenderMarkdown_RuleAliasesAndJSONRawContract(t *testing.T) {
	res := review.Result{
		Mode:          evidence.ModeCAR,
		TargetSummary: "diff HEAD~1..HEAD",
		Provider:      "mock",
		Model:         "mock-v1",
		Charters:      []string{"ruleset-compliance"},
		Duration:      150 * time.Millisecond,
		RuleAliases: map[string]string{
			"rules/02-spec.md": "docs/specs/m12.md\n\n## Triage Summary",
			"rules/01-a.md":    "docs/plans/m12-plan.md",
		},
		Findings: []review.AdjudicatedItem{
			{
				Title:                 "Violation of rules/01-a.md requirement",
				Finding:               "Implementation diverges from rules/01-a.md section 3.",
				Location:              "rules/01-a.md:42",
				Severity:              review.SeverityHigh,
				Category:              "compliance",
				Evidence:              "Quoted line in rules/01-a.md:42 requires strict boundary.",
				FailureScenario:       "Ignoring rules/01-a.md allows bypass.",
				Impact:                "Contract violation against rules/01-a.md.",
				Recommendation:        "Align implementation with rules/01-a.md.",
				Confidence:            review.ConfidenceHigh,
				EvidenceBasis:         review.EvidenceBasisVerifiedSource,
				VerificationHint:      "Inspect rules/01-a.md:42 and compare with handler.",
				SourceFindingIDs:      []string{"F-001"},
				AdjudicationRationale: "Confirmed directly against rules/01-a.md.",
			},
		},
		Dismissed: []review.DismissedItem{
			{
				SourceFindingIDs: []string{"F-002"},
				Reason:           "Explicitly allowed by rules/01-a.md:10.",
			},
		},
		CoverageAudit: review.CoverageAudit{
			OverallAssessment: "Complete.",
		},
	}

	md := RenderMarkdown(res)

	// Deterministic - **Rules:** ordering (rules/01-a.md before rules/02-spec.md) with newline-sanitized display value.
	wantRulesLine := "- **Rules:** `docs/plans/m12-plan.md`, `docs/specs/m12.md ## Triage Summary`\n"
	if !strings.Contains(md, wantRulesLine) {
		t.Fatalf("expected deterministic sanitized Rules line %q in markdown:\n%s", wantRulesLine, md)
	}

	// Defense-in-depth: newline in alias value must NOT create a second line-anchored ## Triage Summary heading.
	triageRe := regexp.MustCompile(`(?m)^## Triage Summary$`)
	if matches := triageRe.FindAllStringIndex(md, -1); len(matches) != 1 {
		t.Fatalf("expected strictly 1 line-anchored '## Triage Summary' heading, got %d:\n%s", len(matches), md)
	}

	// Zero raw rules/01- may remain anywhere in Markdown.
	if strings.Contains(md, "rules/01-") {
		t.Fatalf("expected zero raw 'rules/01-' in rendered markdown, got:\n%s", md)
	}

	// Verify all rendered fields contain the rewritten display path.
	for _, want := range []string{
		"| A-001 | Finding | high | high | verified_source | Violation of docs/plans/m12-plan.md requirement | docs/plans/m12-plan.md:42 |",
		"### A-001: Violation of docs/plans/m12-plan.md requirement",
		"- **Location:** `docs/plans/m12-plan.md:42`",
		"- **Verification Hint:** Inspect docs/plans/m12-plan.md:42 and compare with handler.",
		"- **Finding:** Implementation diverges from docs/plans/m12-plan.md section 3.",
		"- **Evidence:** Quoted line in docs/plans/m12-plan.md:42 requires strict boundary.",
		"- **Failure Scenario:** Ignoring docs/plans/m12-plan.md allows bypass.",
		"- **Impact:** Contract violation against docs/plans/m12-plan.md.",
		"- **Recommendation:** Align implementation with docs/plans/m12-plan.md.",
		"- **Adjudication Rationale:** Confirmed directly against docs/plans/m12-plan.md.",
		"| F-002 | Explicitly allowed by docs/plans/m12-plan.md:10. |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("expected rewritten markdown to contain %q\nfull output:\n%s", want, md)
		}
	}

	// Calling RenderJSON on the SAME Result after RenderMarkdown must keep Location raw ("rules/01-a.md:42")
	// and include rule_aliases.
	raw, err := RenderJSON(res)
	if err != nil {
		t.Fatalf("RenderJSON error: %v", err)
	}
	var decoded struct {
		Findings    []review.AdjudicatedItem `json:"findings"`
		Dismissed   []review.DismissedItem   `json:"dismissed"`
		RuleAliases map[string]string        `json:"rule_aliases"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal error: %v", err)
	}
	if len(decoded.Findings) != 1 || decoded.Findings[0].Location != "rules/01-a.md:42" {
		t.Fatalf("JSON Location must remain raw rules/01-a.md:42, got %+v", decoded.Findings)
	}
	if len(decoded.Dismissed) != 1 || decoded.Dismissed[0].Reason != "Explicitly allowed by rules/01-a.md:10." {
		t.Fatalf("JSON Dismissed Reason must remain raw, got %+v", decoded.Dismissed)
	}
	if decoded.RuleAliases["rules/01-a.md"] != "docs/plans/m12-plan.md" {
		t.Fatalf("JSON rule_aliases missing expected mapping, got %v", decoded.RuleAliases)
	}

	// Empty RuleAliases -> rule_aliases omitted in JSON and - **Rules:** omitted in Markdown.
	empty := res
	empty.RuleAliases = nil
	mdEmpty := RenderMarkdown(empty)
	if strings.Contains(mdEmpty, "- **Rules:**") {
		t.Fatalf("expected - **Rules:** to be omitted when RuleAliases is empty:\n%s", mdEmpty)
	}
	rawEmpty, err := RenderJSON(empty)
	if err != nil {
		t.Fatalf("RenderJSON(empty aliases) error: %v", err)
	}
	var topEmpty map[string]json.RawMessage
	if err := json.Unmarshal(rawEmpty, &topEmpty); err != nil {
		t.Fatalf("unmarshal empty aliases JSON: %v", err)
	}
	if _, exists := topEmpty["rule_aliases"]; exists {
		t.Fatalf("expected rule_aliases to be omitted when empty, got %s", string(topEmpty["rule_aliases"]))
	}
}

func TestRenderMarkdown_UnansweredTaskQuestionsUpFront(t *testing.T) {
	triageRe := regexp.MustCompile(`(?m)^## Triage Summary$`)
	unansweredRe := regexp.MustCompile(`(?m)^## Unanswered Task Questions$`)
	metaRe := regexp.MustCompile(`(?m)^## Run Metadata$`)

	base := review.Result{
		Mode:          evidence.ModeCAR,
		TargetSummary: "diff HEAD~1..HEAD",
		Provider:      "mock",
		Model:         "mock-v1",
		Charters:      []string{"intent-requirements"},
		Duration:      100 * time.Millisecond,
		Findings: []review.AdjudicatedItem{
			{
				Title:                 "Sample finding",
				Finding:               "Detailed finding.",
				Location:              "pkg/a.go:10",
				Severity:              review.SeverityMedium,
				Category:              "correctness",
				Evidence:              "ev",
				FailureScenario:       "fs",
				Impact:                "imp",
				Recommendation:        "rec",
				Confidence:            review.ConfidenceHigh,
				EvidenceBasis:         review.EvidenceBasisVerifiedSource,
				SourceFindingIDs:      []string{"F-001"},
				AdjudicationRationale: "rat",
			},
		},
	}

	// 1. Empty -> section completely omitted.
	mdEmpty := RenderMarkdown(base)
	if strings.Contains(mdEmpty, "## Unanswered Task Questions") {
		t.Fatalf("expected ## Unanswered Task Questions to be omitted when empty:\n%s", mdEmpty)
	}

	// 2. Non-empty with embedded heading injection -> rendered between ## Run Metadata and line-anchored ## Triage Summary,
	//    with strictly 1 line-anchored ## Triage Summary heading.
	withQ := base
	withQ.CoverageAudit.UnansweredTaskQuestions = []string{
		"Was the census re-pin verified against production telemetry?",
		"Does retry jitter cap apply?\n\n## Triage Summary",
	}
	mdWithQ := RenderMarkdown(withQ)

	metaLoc := metaRe.FindStringIndex(mdWithQ)
	unansweredLoc := unansweredRe.FindStringIndex(mdWithQ)
	triageMatches := triageRe.FindAllStringIndex(mdWithQ, -1)
	if metaLoc == nil || unansweredLoc == nil || len(triageMatches) != 1 {
		t.Fatalf("expected Run Metadata, Unanswered Task Questions, and strictly 1 line-anchored Triage Summary (got %d):\n%s", len(triageMatches), mdWithQ)
	}
	if !(metaLoc[0] < unansweredLoc[0] && unansweredLoc[0] < triageMatches[0][0]) {
		t.Fatalf("expected ## Unanswered Task Questions (%d) between ## Run Metadata (%d) and ## Triage Summary (%d)",
			unansweredLoc[0], metaLoc[0], triageMatches[0][0])
	}
	if !strings.Contains(mdWithQ, "- Was the census re-pin verified against production telemetry?\n") {
		t.Fatalf("missing first unanswered question bullet:\n%s", mdWithQ)
	}
	if !strings.Contains(mdWithQ, "- Does retry jitter cap apply? ## Triage Summary\n") {
		t.Fatalf("expected sanitized single-line bullet for injected heading question:\n%s", mdWithQ)
	}
}

func TestRenderCompletedAtMetadata(t *testing.T) {
	completedAt := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	base := review.Result{
		Mode:          evidence.ModeBAR,
		TargetSummary: "docs/plan.md",
		Provider:      "mock",
		Model:         "mock-v1",
		Charters:      []string{"intent-requirements"},
		Duration:      1500 * time.Millisecond,
	}

	// 1. Non-zero CompletedAt -> Markdown renders directly after Duration; JSON emits "completed_at".
	withTS := base
	withTS.CompletedAt = completedAt

	mdWithTS := RenderMarkdown(withTS)
	wantSequence := "- **Duration:** 1.5s\n- **Completed At:** `2026-12-10T18:00:00Z`\n"
	if !strings.Contains(mdWithTS, wantSequence) {
		t.Fatalf("expected Markdown to contain %q directly after Duration:\n%s", wantSequence, mdWithTS)
	}

	rawWithTS, err := RenderJSON(withTS)
	if err != nil {
		t.Fatalf("RenderJSON(withTS) error: %v", err)
	}
	var topWithTS map[string]json.RawMessage
	if err := json.Unmarshal(rawWithTS, &topWithTS); err != nil {
		t.Fatalf("json.Unmarshal(withTS) error: %v", err)
	}
	rawCompletedAt, ok := topWithTS["completed_at"]
	if !ok {
		t.Fatalf("expected 'completed_at' key in JSON when CompletedAt is non-zero:\n%s", string(rawWithTS))
	}
	var gotCompletedAt string
	if err := json.Unmarshal(rawCompletedAt, &gotCompletedAt); err != nil {
		t.Fatalf("unmarshal completed_at: %v", err)
	}
	if gotCompletedAt != "2026-12-10T18:00:00Z" {
		t.Fatalf("JSON completed_at = %q, want %q", gotCompletedAt, "2026-12-10T18:00:00Z")
	}

	// 2. Zero CompletedAt -> omitted from both Markdown and JSON (schema_version: 1 compatibility).
	mdZero := RenderMarkdown(base)
	if strings.Contains(mdZero, "- **Completed At:**") {
		t.Fatalf("expected '- **Completed At:**' to be omitted when CompletedAt is zero:\n%s", mdZero)
	}

	rawZero, err := RenderJSON(base)
	if err != nil {
		t.Fatalf("RenderJSON(zero) error: %v", err)
	}
	var topZero map[string]json.RawMessage
	if err := json.Unmarshal(rawZero, &topZero); err != nil {
		t.Fatalf("json.Unmarshal(zero) error: %v", err)
	}
	if _, exists := topZero["completed_at"]; exists {
		t.Fatalf("expected 'completed_at' key to be omitted from JSON when CompletedAt is zero:\n%s", string(rawZero))
	}
}

func canonicalStandardPreM17Result() review.Result {
	return review.Result{
		Mode:          evidence.ModeBAR,
		TargetSummary: "docs/spec.md",
		Provider:      "claude",
		Model:         "opus",
		Charters:      []string{"intent-requirements", "hostile-generalist"},
		Duration:      2500 * time.Millisecond,
		CompletedAt:   time.Date(2026, 12, 15, 20, 0, 0, 0, time.UTC),
		Estimate: &review.EstimateSummary{
			RecommendedMode: "bar",
			EffectiveMode:   "bar",
			TargetKind:      "spec",
			ScopeTier:       "standard",
			MaxReviewers:    6,
			MatchedSignals:  []string{"auth"},
		},
		Findings: []review.AdjudicatedItem{
			{
				Title:                 "Missing authorization check",
				Finding:               "Section 3 omits authorization requirement for admin mutations.",
				Location:              "docs/spec.md:42",
				Severity:              review.SeverityHigh,
				Category:              "security",
				Evidence:              "Section 3 defines endpoint without role check.",
				FailureScenario:       "Unauthenticated caller invokes admin mutation.",
				Impact:                "Privilege escalation.",
				Recommendation:        "Require admin RBAC role before handler execution.",
				Confidence:            review.ConfidenceHigh,
				EvidenceBasis:         review.EvidenceBasisVerifiedSource,
				VerificationHint:      "Inspect docs/spec.md:42.",
				SourceFindingIDs:      []string{"F-001"},
				AdjudicationRationale: "Proven directly in staged spec.",
			},
		},
		CoverageAudit: review.CoverageAudit{
			OverallAssessment: "All active charters completed.",
			CharterCoverage: []review.CharterCoverage{
				{CharterID: "intent-requirements", Status: review.CoverageCovered, Notes: "Checked requirements."},
				{CharterID: "hostile-generalist", Status: review.CoverageCovered, Notes: "Checked edge cases."},
			},
			BlindSpots:           []string{"Runtime load behavior not visible in spec"},
			RecommendedFollowups: []string{"Add load test acceptance criteria"},
		},
		SourceCharterByID: map[string]string{"F-001": "intent-requirements"},
	}
}

func TestRenderMarkdown_LiteModeAndPreM17Golden(t *testing.T) {
	base := canonicalStandardPreM17Result()

	t.Run("Lite false is byte-identical to pre-M17 golden", func(t *testing.T) {
		goldenPath := filepath.Join("testdata", "markdown_standard_pre_m17.golden")
		wantBytes, err := os.ReadFile(goldenPath)
		if err != nil {
			t.Fatalf("read golden %s: %v", goldenPath, err)
		}
		got := RenderMarkdown(base)
		if got != string(wantBytes) {
			t.Fatalf("RenderMarkdown(Lite:false) drifted from pre-M17 golden %s\n--- GOT ---\n%s\n--- WANT ---\n%s", goldenPath, got, string(wantBytes))
		}
		if strings.Contains(got, "Lite Mode") {
			t.Fatalf("expected Lite Mode line to be omitted when Lite is false:\n%s", got)
		}
	})

	t.Run("Lite true renders Lite Mode line under Run Metadata", func(t *testing.T) {
		liteRes := base
		liteRes.Lite = true
		got := RenderMarkdown(liteRes)

		metaStart := strings.Index(got, "## Run Metadata\n")
		triageStart := strings.Index(got, "\n## Triage Summary")
		if metaStart < 0 || triageStart < 0 || triageStart <= metaStart {
			t.Fatalf("missing Run Metadata or Triage Summary section:\n%s", got)
		}
		metaBlock := got[metaStart:triageStart]
		wantLine := "- **Lite Mode:** true (Stage 3 skipped)\n"
		if !strings.Contains(metaBlock, wantLine) {
			t.Fatalf("expected Run Metadata to contain %q, got:\n%s", wantLine, metaBlock)
		}
	})
}

func TestRenderJSON_LiteField(t *testing.T) {
	base := canonicalStandardPreM17Result()

	t.Run("Lite false omits lite key", func(t *testing.T) {
		raw, err := RenderJSON(base)
		if err != nil {
			t.Fatalf("RenderJSON(Lite:false) error: %v", err)
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(raw, &top); err != nil {
			t.Fatalf("json.Unmarshal error: %v", err)
		}
		if _, exists := top["lite"]; exists {
			t.Fatalf("expected 'lite' key to be omitted when Lite is false:\n%s", string(raw))
		}
	})

	t.Run("Lite true emits lite true", func(t *testing.T) {
		liteRes := base
		liteRes.Lite = true
		raw, err := RenderJSON(liteRes)
		if err != nil {
			t.Fatalf("RenderJSON(Lite:true) error: %v", err)
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(raw, &top); err != nil {
			t.Fatalf("json.Unmarshal error: %v", err)
		}
		rawLite, exists := top["lite"]
		if !exists {
			t.Fatalf("expected 'lite' key when Lite is true:\n%s", string(raw))
		}
		var got bool
		if err := json.Unmarshal(rawLite, &got); err != nil {
			t.Fatalf("unmarshal lite: %v", err)
		}
		if !got {
			t.Fatalf("JSON lite = false, want true")
		}
	})
}

func extractMarkdownSection(md, heading string) (string, bool) {
	start := strings.Index(md, heading)
	if start < 0 {
		return "", false
	}
	rest := md[start+len(heading):]
	next := strings.Index(rest, "\n## ")
	if next < 0 {
		return md[start:], true
	}
	return md[start : start+len(heading)+next], true
}

func TestRenderMarkdown_PanelSnapshotOrderSanitizationAndLiteParity(t *testing.T) {
	t.Run("heading order strictly after Run Metadata and Warnings and before Unanswered and Triage", func(t *testing.T) {
		res := canonicalStandardPreM17Result()
		res.Warnings = []string{"secondary evidence truncated"}
		res.CoverageAudit.UnansweredTaskQuestions = []string{"Should admin mutations log audit trails?"}

		md := RenderMarkdown(res)

		idxMeta := strings.Index(md, "## Run Metadata")
		idxWarn := strings.Index(md, "### Warnings")
		idxSnap := strings.Index(md, "## Panel Snapshot")
		idxUnanswered := strings.Index(md, "## Unanswered Task Questions")
		idxTriage := strings.Index(md, "## Triage Summary")

		if idxMeta < 0 || idxWarn < 0 || idxSnap < 0 || idxUnanswered < 0 || idxTriage < 0 {
			t.Fatalf("missing expected headings: meta=%d warn=%d snap=%d unanswered=%d triage=%d\n%s",
				idxMeta, idxWarn, idxSnap, idxUnanswered, idxTriage, md)
		}
		if !(idxMeta < idxWarn && idxWarn < idxSnap && idxSnap < idxUnanswered && idxUnanswered < idxTriage) {
			t.Fatalf("heading order violation: meta=%d warn=%d snap=%d unanswered=%d triage=%d\n%s",
				idxMeta, idxWarn, idxSnap, idxUnanswered, idxTriage, md)
		}
	})

	t.Run("hostile charter_id status and notes sanitized to single bullet per charter with rule alias rewritten", func(t *testing.T) {
		res := review.Result{
			Mode:          evidence.ModeBAR,
			TargetSummary: "docs/spec.md",
			Provider:      "mock",
			Model:         "mock-v1",
			Charters:      []string{"hostile-generalist"},
			RuleAliases: map[string]string{
				"rules/01-spec.md": "docs/specs/m18.md",
			},
			CoverageAudit: review.CoverageAudit{
				OverallAssessment: "Complete.",
				CharterCoverage: []review.CharterCoverage{
					{
						CharterID: "intent-requirements\n## Fake `id`\u2028tail",
						Status:    review.CoverageStatus("`covered`\n## Fake"),
						Notes:     "Checked rules/01-spec.md\r\n## Fake\u2028| a | b |",
					},
					{
						CharterID: "hostile-generalist",
						Status:    review.CoveragePartial,
						Notes:     "Second charter notes.",
					},
				},
			},
		}

		md := RenderMarkdown(res)

		fakeHeadingRe := regexp.MustCompile(`(?m)^## Fake`)
		if fakeHeadingRe.MatchString(md) {
			t.Fatalf("hostile Panel Snapshot input injected a line-anchored '## Fake' heading:\n%s", md)
		}

		snapBlock, ok := extractMarkdownSection(md, "## Panel Snapshot\n\n")
		if !ok {
			t.Fatalf("missing '## Panel Snapshot' section:\n%s", md)
		}

		lines := strings.Split(strings.TrimSpace(snapBlock), "\n")
		// Expect header line, blank line, and strictly 2 bullet lines.
		var bullets []string
		for _, line := range lines[1:] {
			if line == "" {
				continue
			}
			if !strings.HasPrefix(line, "- **") {
				t.Fatalf("expected strictly bullet lines in Panel Snapshot, got %q in:\n%s", line, snapBlock)
			}
			bullets = append(bullets, line)
		}
		if len(bullets) != 2 {
			t.Fatalf("expected strictly 2 bullet lines in Panel Snapshot, got %d:\n%s", len(bullets), snapBlock)
		}

		// Find the hostile charter bullet (NormalizeResult orders by res.Charters, so hostile-generalist is first).
		var hostileBullet string
		for _, b := range bullets {
			if strings.Contains(b, "intent-requirements") {
				hostileBullet = b
				break
			}
		}
		if hostileBullet == "" {
			t.Fatalf("expected sanitized intent-requirements bullet in:\n%s", snapBlock)
		}
		wantHostile := "- **intent-requirements ## Fake id tail** (`covered ## Fake`): Checked docs/specs/m18.md ## Fake | a | b |"
		if hostileBullet != wantHostile {
			t.Fatalf("hostile bullet mismatch:\n got: %q\nwant: %q", hostileBullet, wantHostile)
		}
		if strings.Contains(hostileBullet, "rules/01-spec.md") {
			t.Fatalf("expected rule alias to be rewritten in Panel Snapshot notes, got %q", hostileBullet)
		}
		if strings.ContainsAny(hostileBullet, "\r\n\u2028\u2029") {
			t.Fatalf("expected no line-break runes in Panel Snapshot bullet, got %q", hostileBullet)
		}
	})

	t.Run("empty CharterCoverage omits Panel Snapshot", func(t *testing.T) {
		res := canonicalStandardPreM17Result()
		res.CoverageAudit.CharterCoverage = nil

		md := RenderMarkdown(res)
		if strings.Contains(md, "## Panel Snapshot") {
			t.Fatalf("expected '## Panel Snapshot' to be omitted when CharterCoverage is empty:\n%s", md)
		}
	})

	t.Run("Lite true and Lite false produce identical Panel Snapshot block", func(t *testing.T) {
		fullRes := canonicalStandardPreM17Result()
		fullRes.Lite = false
		liteRes := canonicalStandardPreM17Result()
		liteRes.Lite = true

		mdFull := RenderMarkdown(fullRes)
		mdLite := RenderMarkdown(liteRes)

		snapFull, okFull := extractMarkdownSection(mdFull, "## Panel Snapshot\n\n")
		snapLite, okLite := extractMarkdownSection(mdLite, "## Panel Snapshot\n\n")
		if !okFull || !okLite {
			t.Fatalf("expected Panel Snapshot in both full (ok=%v) and lite (ok=%v) renders", okFull, okLite)
		}
		if snapFull != snapLite {
			t.Fatalf("Panel Snapshot drifted between Lite:false and Lite:true:\n--- FULL ---\n%s\n--- LITE ---\n%s", snapFull, snapLite)
		}
	})
}

func TestRenderLeanSummary_BoundedWarningsAndTriageRows(t *testing.T) {
	t.Run("includes metadata warnings panel snapshot triage and omits verbose bodies", func(t *testing.T) {
		res := review.Result{
			Mode:          evidence.ModeCAR,
			TargetSummary: "diff HEAD~1..HEAD",
			Provider:      "mock",
			Model:         "mock-v1",
			Charters:      []string{"intent-requirements", "security-abuse"},
			Duration:      1500 * time.Millisecond,
			Warnings:      []string{"minor truncation warning"},
			Findings: []review.AdjudicatedItem{
				{
					Title:                 "Auth bypass on admin route",
					Finding:               "VERBOSE_FINDING_BODY_SHOULD_BE_OMITTED",
					Location:              "api/admin.go:42",
					Severity:              review.SeverityHigh,
					Category:              "security",
					Evidence:              "VERBOSE_EVIDENCE_BODY_SHOULD_BE_OMITTED",
					FailureScenario:       "VERBOSE_FAILURE_SCENARIO_SHOULD_BE_OMITTED",
					Impact:                "VERBOSE_IMPACT_SHOULD_BE_OMITTED",
					Recommendation:        "VERBOSE_RECOMMENDATION_SHOULD_BE_OMITTED",
					Confidence:            review.ConfidenceHigh,
					EvidenceBasis:         review.EvidenceBasisVerifiedSource,
					SourceFindingIDs:      []string{"F-001"},
					AdjudicationRationale: "VERBOSE_RATIONALE_SHOULD_BE_OMITTED",
				},
			},
			Concerns: []review.AdjudicatedItem{
				{
					Title:            "Retry backoff cap unclear",
					Finding:          "VERBOSE_CONCERN_BODY_SHOULD_BE_OMITTED",
					Location:         "api/client.go:88",
					Severity:         review.SeverityMedium,
					Category:         "reliability",
					Evidence:         "VERBOSE_CONCERN_EVIDENCE",
					Confidence:       review.ConfidenceMedium,
					SourceFindingIDs: []string{"F-002"},
				},
			},
			Observations: []review.AdjudicatedItem{
				{
					Title:            "Acronym unexpanded",
					Finding:          "VERBOSE_OBS_BODY_SHOULD_BE_OMITTED",
					Location:         "docs/spec.md:10",
					Severity:         review.SeverityLow,
					Category:         "clarity",
					Evidence:         "VERBOSE_OBS_EVIDENCE",
					Confidence:       review.ConfidenceLow,
					SourceFindingIDs: []string{"F-003"},
				},
			},
			CoverageAudit: review.CoverageAudit{
				OverallAssessment: "VERBOSE_COVERAGE_AUDIT_BODY",
				CharterCoverage: []review.CharterCoverage{
					{CharterID: "intent-requirements", Status: review.CoverageCovered, Notes: "Checked all requirements"},
					{CharterID: "security-abuse", Status: review.CoverageCovered, Notes: "Checked auth paths"},
				},
			},
		}

		out := RenderLeanSummary(res, 16<<10)
		if len(out) > 16<<10 {
			t.Fatalf("len(out) = %d, want <= %d", len(out), 16<<10)
		}
		if !utf8.ValidString(out) {
			t.Fatalf("RenderLeanSummary produced invalid UTF-8")
		}
		for _, want := range []string{
			"# Skeptics' Council Review Report",
			"## Run Metadata",
			"### Warnings",
			"minor truncation warning",
			"## Panel Snapshot",
			"intent-requirements",
			"## Triage Summary",
			"Auth bypass on admin route",
			"Retry backoff cap unclear",
			"Acronym unexpanded",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("expected lean summary to contain %q\ngot:\n%s", want, out)
			}
		}
		for _, absent := range []string{
			"## Findings (Actionable)",
			"## Concerns (Investigate)",
			"## Observations (Informational)",
			"## Coverage & Blind-Spot Audit",
			"## Dismissed Candidates",
			"VERBOSE_FINDING_BODY_SHOULD_BE_OMITTED",
			"VERBOSE_EVIDENCE_BODY_SHOULD_BE_OMITTED",
			"VERBOSE_CONCERN_BODY_SHOULD_BE_OMITTED",
			"VERBOSE_OBS_BODY_SHOULD_BE_OMITTED",
			"VERBOSE_COVERAGE_AUDIT_BODY",
		} {
			if strings.Contains(out, absent) {
				t.Errorf("expected lean summary to omit %q\ngot:\n%s", absent, out)
			}
		}
	})

	t.Run("multi-KB warnings and 100 triage rows strictly bounded under 4096", func(t *testing.T) {
		warnings := make([]string, 15)
		for i := range warnings {
			warnings[i] = fmt.Sprintf("warning-%02d: %s", i+1, strings.Repeat("éx", 400)) // ~1.2 KiB each
		}
		findings := make([]review.AdjudicatedItem, 100)
		for i := range findings {
			findings[i] = review.AdjudicatedItem{
				Title:            fmt.Sprintf("Finding %03d — 日本語 boundary check", i+1),
				Finding:          strings.Repeat("detailed prose body ", 40),
				Location:         fmt.Sprintf("internal/pkg%02d/file.go:%d", i%10, i+10),
				Severity:         review.SeverityHigh,
				Category:         "correctness",
				Evidence:         strings.Repeat("evidence ", 40),
				Confidence:       review.ConfidenceHigh,
				EvidenceBasis:    review.EvidenceBasisVerifiedSource,
				SourceFindingIDs: []string{fmt.Sprintf("F-%03d", i+1)},
			}
		}
		res := review.Result{
			Mode:          evidence.ModeCAR,
			TargetSummary: "diff main..HEAD",
			Provider:      "mock",
			Model:         "mock-v1",
			Charters:      []string{"intent-requirements", "hostile-generalist"},
			Duration:      5 * time.Second,
			Warnings:      warnings,
			Findings:      findings,
			CoverageAudit: review.CoverageAudit{
				CharterCoverage: []review.CharterCoverage{
					{CharterID: "intent-requirements", Status: review.CoverageCovered, Notes: "Reviewed thoroughly"},
					{CharterID: "hostile-generalist", Status: review.CoverageCovered, Notes: "Checked failure modes"},
				},
			},
		}

		const budget = 4096
		out := RenderLeanSummary(res, budget)
		if len(out) > budget {
			t.Fatalf("len(out) = %d, exceeds strict maxBytes budget %d", len(out), budget)
		}
		if !utf8.ValidString(out) {
			t.Fatalf("RenderLeanSummary produced invalid UTF-8 under 4096 budget")
		}
		for _, want := range []string{
			"## Run Metadata",
			"## Panel Snapshot",
			"## Triage Summary",
			"more in saved report)",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("expected lean summary under 4096 budget to contain %q\ngot:\n%s", want, out)
			}
		}
		if strings.Contains(out, "## Findings (Actionable)") {
			t.Errorf("expected verbose Findings section to be omitted")
		}
	})

	t.Run("oversized metadata and panel snapshot plus tiny and zero maxBytes", func(t *testing.T) {
		charters := make([]string, 30)
		coverage := make([]review.CharterCoverage, 30)
		for i := range charters {
			id := fmt.Sprintf("charter-%02d", i+1)
			charters[i] = id
			coverage[i] = review.CharterCoverage{
				CharterID: id,
				Status:    review.CoverageCovered,
				Notes:     fmt.Sprintf("Detailed coverage notes for %s: %s", id, strings.Repeat("日本語é", 40)),
			}
		}
		res := review.Result{
			Mode:          evidence.ModeBAR,
			TargetSummary: strings.Repeat("docs/very-long-spec-path-é/", 80) + "spec.md",
			Provider:      "mock",
			Model:         "mock-v1",
			Charters:      charters,
			Warnings:      []string{strings.Repeat("warn-é-", 500)},
			Findings: []review.AdjudicatedItem{
				{
					Title:            "Sample finding",
					Finding:          "Sample finding body",
					Location:         "spec.md:1",
					Severity:         review.SeverityCritical,
					Confidence:       review.ConfidenceHigh,
					SourceFindingIDs: []string{"F-001"},
				},
			},
			CoverageAudit: review.CoverageAudit{
				CharterCoverage: coverage,
			},
		}

		if got := RenderLeanSummary(res, 0); got != "" {
			t.Fatalf("RenderLeanSummary(res, 0) = %q, want empty string", got)
		}
		if got := RenderLeanSummary(res, -50); got != "" {
			t.Fatalf("RenderLeanSummary(res, -50) = %q, want empty string", got)
		}

		for _, budget := range []int{1, 10, 100, 512, 4096} {
			out := RenderLeanSummary(res, budget)
			if len(out) > budget {
				t.Errorf("RenderLeanSummary(res, %d): len(out) = %d > %d", budget, len(out), budget)
			}
			if !utf8.ValidString(out) {
				t.Errorf("RenderLeanSummary(res, %d): produced invalid UTF-8", budget)
			}
		}
	})
}
