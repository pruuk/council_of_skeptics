package review

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestSemanticValidationErrorTaxonomy(t *testing.T) {
	err := &SemanticValidationError{
		Stage: "stage4",
		Cause: errors.New("missing F-001"),
	}
	if !errors.Is(err, ErrSemanticValidation) {
		t.Fatalf("expected errors.Is(err, ErrSemanticValidation) == true")
	}
	if errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("SemanticValidationError must NOT wrap secerr.ErrValidation")
	}
	if errors.Is(err, provider.ErrSchemaValidation) {
		t.Fatalf("SemanticValidationError must NOT match provider.ErrSchemaValidation")
	}
	if got := secerr.ExitCode(err); got != 1 {
		t.Fatalf("expected ExitCode(SemanticValidationError) == 1, got %d", got)
	}
}

func TestPortableMinifiedSchemas(t *testing.T) {
	schemas := map[string][]byte{
		"stage2": Stage2Schema(),
		"stage3": Stage3Schema(),
		"stage4": Stage4Schema(),
	}

	forbiddenKeywords := []string{"$ref", "oneOf", "anyOf", "if", "then", "$defs", "definitions", "allOf"}

	for name, raw := range schemas {
		t.Run(name, func(t *testing.T) {
			if len(raw) == 0 {
				t.Fatalf("%s schema is empty", name)
			}
			if !json.Valid(raw) {
				t.Fatalf("%s schema is not valid JSON", name)
			}

			var compact bytes.Buffer
			if err := json.Compact(&compact, raw); err != nil {
				t.Fatalf("compact %s schema: %v", name, err)
			}
			if !bytes.Equal(raw, compact.Bytes()) {
				t.Fatalf("%s schema is not already minified", name)
			}

			var parsed any
			if err := json.Unmarshal(raw, &parsed); err != nil {
				t.Fatalf("unmarshal %s schema: %v", name, err)
			}
			assertNoForbiddenKeys(t, name, parsed, forbiddenKeywords)
		})
	}

	// Stage2Schema must omit minLength on no_findings_rationale so "" passes ValidateJSON.
	var s2 map[string]any
	if err := json.Unmarshal(Stage2Schema(), &s2); err != nil {
		t.Fatalf("unmarshal stage2: %v", err)
	}
	s2Props := s2["properties"].(map[string]any)
	nfr := s2Props["no_findings_rationale"].(map[string]any)
	if _, hasMin := nfr["minLength"]; hasMin {
		t.Fatalf("Stage2Schema no_findings_rationale must omit minLength, got %v", nfr)
	}

	// Stage4Schema must use a distinct item schema for observations omitting minLength on failure_scenario,
	// while findings and concerns keep minLength: 1 on failure_scenario.
	var s4 map[string]any
	if err := json.Unmarshal(Stage4Schema(), &s4); err != nil {
		t.Fatalf("unmarshal stage4: %v", err)
	}
	s4Props := s4["properties"].(map[string]any)
	obsItemProps := s4Props["observations"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	if _, hasMin := obsItemProps["failure_scenario"].(map[string]any)["minLength"]; hasMin {
		t.Fatalf("Stage4Schema observations.items.properties.failure_scenario must omit minLength")
	}
	for _, tier := range []string{"findings", "concerns"} {
		itemProps := s4Props[tier].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
		fs := itemProps["failure_scenario"].(map[string]any)
		if minLen, ok := fs["minLength"]; !ok || minLen != float64(1) {
			t.Fatalf("Stage4Schema %s.items.properties.failure_scenario must have minLength: 1, got %v", tier, fs)
		}
	}
}

func assertNoForbiddenKeys(t *testing.T, schemaName string, node any, forbidden []string) {
	t.Helper()
	switch v := node.(type) {
	case map[string]any:
		for k, child := range v {
			for _, bad := range forbidden {
				if k == bad {
					t.Fatalf("%s schema contains forbidden JSON Schema keyword %q", schemaName, bad)
				}
			}
			assertNoForbiddenKeys(t, schemaName, child, forbidden)
		}
	case []any:
		for _, child := range v {
			assertNoForbiddenKeys(t, schemaName, child, forbidden)
		}
	}
}

func sampleFinding() Finding {
	return Finding{
		Finding:         "Unhandled nil pointer in request handler",
		Location:        "internal/api/handler.go:42",
		Severity:        SeverityHigh,
		Category:        "correctness",
		Evidence:        "handler.go:42 dereferences req.User without checking nil",
		FailureScenario: "Unauthenticated caller sends POST /items and crashes the server with a nil panic",
		Impact:          "Service crash and denial of service for concurrent requests",
		Recommendation:  "Check req.User == nil and return HTTP 401 before dereferencing",
		Confidence:      ConfidenceHigh,
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal test fixture: %v", err)
	}
	return b
}

func TestValidateStage2(t *testing.T) {
	t.Run("valid findings with empty no_findings_rationale", func(t *testing.T) {
		raw := mustJSON(t, Stage2Output{
			NoFindings:          false,
			NoFindingsRationale: "",
			Findings:            []Finding{sampleFinding()},
		})
		out, err := ValidateStage2(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.NoFindings || len(out.Findings) != 1 {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("valid no_findings true with rationale", func(t *testing.T) {
		raw := mustJSON(t, Stage2Output{
			NoFindings:          true,
			NoFindingsRationale: "Verified all error paths and boundary conditions; no defects found.",
			Findings:            []Finding{},
		})
		out, err := ValidateStage2(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !out.NoFindings || len(out.Findings) != 0 {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("invalid JSON returns SchemaValidationError", func(t *testing.T) {
		_, err := ValidateStage2([]byte(`{"no_findings": "nope"}`))
		if !errors.Is(err, provider.ErrSchemaValidation) {
			t.Fatalf("expected ErrSchemaValidation, got %v", err)
		}
	})

	t.Run("no_findings true with non-empty findings rejected", func(t *testing.T) {
		raw := mustJSON(t, Stage2Output{
			NoFindings:          true,
			NoFindingsRationale: "Nothing found despite returning a finding.",
			Findings:            []Finding{sampleFinding()},
		})
		_, err := ValidateStage2(raw)
		assertSemanticError(t, err)
	})

	t.Run("no_findings true with blank or placeholder rationale rejected", func(t *testing.T) {
		for _, bad := range []string{"", "   ", "n/a", "NA", "None", "TBD", "todo", "-", "...", "unknown"} {
			raw := mustJSON(t, Stage2Output{
				NoFindings:          true,
				NoFindingsRationale: bad,
				Findings:            []Finding{},
			})
			_, err := ValidateStage2(raw)
			assertSemanticError(t, err)
		}
	})

	t.Run("no_findings false with empty findings rejected", func(t *testing.T) {
		raw := mustJSON(t, Stage2Output{
			NoFindings:          false,
			NoFindingsRationale: "",
			Findings:            []Finding{},
		})
		_, err := ValidateStage2(raw)
		assertSemanticError(t, err)
	})

	t.Run("placeholder or blank finding fields rejected", func(t *testing.T) {
		placeholders := []string{"   ", "n/a", "NA", "none", "TBD", "todo", "-", "...", "Unknown"}
		for _, ph := range placeholders {
			f := sampleFinding()
			f.Evidence = ph
			raw := mustJSON(t, Stage2Output{Findings: []Finding{f}})
			_, err := ValidateStage2(raw)
			assertSemanticError(t, err)
		}

		// Test every text field for placeholder rejection.
		mutators := map[string]func(*Finding){
			"finding":          func(f *Finding) { f.Finding = "n/a" },
			"location":         func(f *Finding) { f.Location = "unknown" },
			"category":         func(f *Finding) { f.Category = "TBD" },
			"evidence":         func(f *Finding) { f.Evidence = "none" },
			"failure_scenario": func(f *Finding) { f.FailureScenario = "..." },
			"impact":           func(f *Finding) { f.Impact = "-" },
			"recommendation":   func(f *Finding) { f.Recommendation = "todo" },
		}
		for field, mutate := range mutators {
			f := sampleFinding()
			mutate(&f)
			raw := mustJSON(t, Stage2Output{Findings: []Finding{f}})
			_, err := ValidateStage2(raw)
			if !errors.Is(err, ErrSemanticValidation) || errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("field %s: expected ErrSemanticValidation (non-secerr), got %v", field, err)
			}
		}
	})

	t.Run("field exceeding 8 KiB rejected", func(t *testing.T) {
		f := sampleFinding()
		f.Evidence = strings.Repeat("a", (8<<10)+1)
		raw := mustJSON(t, Stage2Output{Findings: []Finding{f}})
		_, err := ValidateStage2(raw)
		assertSemanticError(t, err)

		rawRat := mustJSON(t, Stage2Output{
			NoFindings:          true,
			NoFindingsRationale: strings.Repeat("b", (8<<10)+1),
			Findings:            []Finding{},
		})
		_, err = ValidateStage2(rawRat)
		assertSemanticError(t, err)
	})

	t.Run("more than 50 findings rejected", func(t *testing.T) {
		findings := make([]Finding, 51)
		for i := range findings {
			findings[i] = sampleFinding()
		}
		raw := mustJSON(t, Stage2Output{Findings: findings})
		_, err := ValidateStage2(raw)
		assertSemanticError(t, err)
	})
}

func TestValidateStage3(t *testing.T) {
	validIDs := map[string]struct{}{
		"F-001": {},
		"F-002": {},
		"F-003": {},
	}

	t.Run("valid challenges", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{
			Challenges: []Challenge{
				{
					TargetFindingID:   "F-001",
					Stance:            StanceSupport,
					Argument:          "Confirmed nil dereference on unauthenticated path.",
					Evidence:          "handler.go:42 accesses req.User.ID directly",
					RelatedFindingIDs: []string{},
				},
				{
					TargetFindingID:   "F-002",
					Stance:            StanceSharedRootCause,
					Argument:          "Both findings stem from missing auth middleware.",
					Evidence:          "router.go:18 mounts /items outside auth group",
					RelatedFindingIDs: []string{"F-001"},
				},
			},
		})
		out, err := ValidateStage3(raw, validIDs)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.Challenges) != 2 {
			t.Fatalf("expected 2 challenges, got %d", len(out.Challenges))
		}
	})

	t.Run("empty challenges array valid", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{Challenges: []Challenge{}})
		out, err := ValidateStage3(raw, validIDs)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.Challenges) != 0 {
			t.Fatalf("expected 0 challenges, got %d", len(out.Challenges))
		}
	})

	t.Run("unknown target_finding_id rejected", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{
			Challenges: []Challenge{{
				TargetFindingID:   "F-999",
				Stance:            StanceChallenge,
				Argument:          "Not actually reachable.",
				Evidence:          "guard at line 10",
				RelatedFindingIDs: []string{},
			}},
		})
		_, err := ValidateStage3(raw, validIDs)
		assertSemanticError(t, err)
	})

	t.Run("unknown related_finding_ids rejected", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{
			Challenges: []Challenge{{
				TargetFindingID:   "F-001",
				Stance:            StanceExtend,
				Argument:          "Also affects admin endpoint.",
				Evidence:          "admin.go:12",
				RelatedFindingIDs: []string{"F-999"},
			}},
		})
		_, err := ValidateStage3(raw, validIDs)
		assertSemanticError(t, err)
	})

	t.Run("shared_root_cause with empty related_finding_ids rejected", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{
			Challenges: []Challenge{{
				TargetFindingID:   "F-001",
				Stance:            StanceSharedRootCause,
				Argument:          "Shares root cause.",
				Evidence:          "router.go:18",
				RelatedFindingIDs: []string{},
			}},
		})
		_, err := ValidateStage3(raw, validIDs)
		assertSemanticError(t, err)
	})

	t.Run("self-reference in related_finding_ids rejected", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{
			Challenges: []Challenge{{
				TargetFindingID:   "F-001",
				Stance:            StanceSharedRootCause,
				Argument:          "Self-referencing.",
				Evidence:          "router.go:18",
				RelatedFindingIDs: []string{"F-001"},
			}},
		})
		_, err := ValidateStage3(raw, validIDs)
		assertSemanticError(t, err)
	})

	t.Run("duplicate related_finding_ids rejected", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{
			Challenges: []Challenge{{
				TargetFindingID:   "F-001",
				Stance:            StanceSharedRootCause,
				Argument:          "Duplicate related IDs.",
				Evidence:          "router.go:18",
				RelatedFindingIDs: []string{"F-002", "F-002"},
			}},
		})
		_, err := ValidateStage3(raw, validIDs)
		assertSemanticError(t, err)
	})

	t.Run("blank or placeholder argument or evidence rejected", func(t *testing.T) {
		for _, tc := range []struct{ arg, ev string }{
			{"   ", "handler.go:42"},
			{"n/a", "handler.go:42"},
			{"valid argument", "   "},
			{"valid argument", "none"},
		} {
			raw := mustJSON(t, Stage3Output{
				Challenges: []Challenge{{
					TargetFindingID:   "F-001",
					Stance:            StanceSupport,
					Argument:          tc.arg,
					Evidence:          tc.ev,
					RelatedFindingIDs: []string{},
				}},
			})
			_, err := ValidateStage3(raw, validIDs)
			assertSemanticError(t, err)
		}
	})

	t.Run("field over 8 KiB rejected", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{
			Challenges: []Challenge{{
				TargetFindingID:   "F-001",
				Stance:            StanceSupport,
				Argument:          strings.Repeat("x", (8<<10)+1),
				Evidence:          "handler.go:42",
				RelatedFindingIDs: []string{},
			}},
		})
		_, err := ValidateStage3(raw, validIDs)
		assertSemanticError(t, err)
	})

	t.Run("more than 100 challenges rejected", func(t *testing.T) {
		challenges := make([]Challenge, 101)
		for i := range challenges {
			challenges[i] = Challenge{
				TargetFindingID:   "F-001",
				Stance:            StanceSupport,
				Argument:          "Confirmed.",
				Evidence:          "handler.go:42",
				RelatedFindingIDs: []string{},
			}
		}
		raw := mustJSON(t, Stage3Output{Challenges: challenges})
		_, err := ValidateStage3(raw, validIDs)
		assertSemanticError(t, err)
	})
}

func sampleAdjudicatedItem(sourceIDs ...string) AdjudicatedItem {
	f := sampleFinding()
	return AdjudicatedItem{
		Finding:               f.Finding,
		Location:              f.Location,
		Severity:              f.Severity,
		Category:              f.Category,
		Evidence:              f.Evidence,
		FailureScenario:       f.FailureScenario,
		Impact:                f.Impact,
		Recommendation:        f.Recommendation,
		Confidence:            f.Confidence,
		SourceFindingIDs:      sourceIDs,
		AdjudicationRationale: "Upheld based on direct code evidence and unrefuted failure scenario.",
	}
}

func sampleStage4Valid(charters []string) Stage4Output {
	cov := make([]CharterCoverage, 0, len(charters))
	for _, id := range charters {
		cov = append(cov, CharterCoverage{
			CharterID: id,
			Status:    CoverageCovered,
			Notes:     "Reviewed target thoroughly with evidence.",
		})
	}
	obs := sampleAdjudicatedItem("F-003")
	obs.FailureScenario = "" // explicitly permitted on observations
	return Stage4Output{
		Findings:     []AdjudicatedItem{sampleAdjudicatedItem("F-001")},
		Concerns:     []AdjudicatedItem{sampleAdjudicatedItem("F-002")},
		Observations: []AdjudicatedItem{obs},
		Dismissed: []DismissedItem{
			{
				SourceFindingIDs: []string{"F-004"},
				Reason:           "Contradicted by guard at handler.go:10 which already validates non-nil.",
			},
		},
		CoverageAudit: CoverageAudit{
			OverallAssessment:    "Core risk surfaces were audited with strong evidence.",
			CharterCoverage:      cov,
			BlindSpots:           []string{"Runtime load behavior under high concurrency was not tested."},
			RecommendedFollowups: []string{"Add fuzz test for malformed JSON payloads."},
		},
	}
}

func TestValidateStage4(t *testing.T) {
	charters := []string{"intent-requirements", "hostile-generalist"}
	validIDs := map[string]struct{}{
		"F-001": {},
		"F-002": {},
		"F-003": {},
		"F-004": {},
	}

	t.Run("valid strict partition including empty observation failure_scenario", func(t *testing.T) {
		raw := mustJSON(t, sampleStage4Valid(charters))
		out, err := ValidateStage4(raw, validIDs, charters)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.Findings) != 1 || len(out.Concerns) != 1 || len(out.Observations) != 1 || len(out.Dismissed) != 1 {
			t.Fatalf("unexpected tier counts: %+v", out)
		}
	})

	t.Run("zero validFindingIDs accepts coverage_audit only", func(t *testing.T) {
		s4 := Stage4Output{
			Findings:     []AdjudicatedItem{},
			Concerns:     []AdjudicatedItem{},
			Observations: []AdjudicatedItem{},
			Dismissed:    []DismissedItem{},
			CoverageAudit: CoverageAudit{
				OverallAssessment: "No defects surfaced; coverage was complete.",
				CharterCoverage: []CharterCoverage{
					{CharterID: "intent-requirements", Status: CoverageCovered, Notes: "Checked all requirements."},
					{CharterID: "hostile-generalist", Status: CoverageCovered, Notes: "Checked failure paths."},
				},
				BlindSpots:           []string{},
				RecommendedFollowups: []string{},
			},
		}
		if _, err := ValidateStage4(mustJSON(t, s4), nil, charters); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("zero validFindingIDs rejects invented items in any tier or dismissed", func(t *testing.T) {
		base := func() Stage4Output {
			return Stage4Output{
				Findings:     []AdjudicatedItem{},
				Concerns:     []AdjudicatedItem{},
				Observations: []AdjudicatedItem{},
				Dismissed:    []DismissedItem{},
				CoverageAudit: CoverageAudit{
					OverallAssessment: "Clean run.",
					CharterCoverage: []CharterCoverage{
						{CharterID: "intent-requirements", Status: CoverageCovered, Notes: "Covered."},
						{CharterID: "hostile-generalist", Status: CoverageCovered, Notes: "Covered."},
					},
					BlindSpots:           []string{},
					RecommendedFollowups: []string{},
				},
			}
		}

		cases := map[string]func(*Stage4Output){
			"findings":     func(s *Stage4Output) { s.Findings = []AdjudicatedItem{sampleAdjudicatedItem("F-001")} },
			"concerns":     func(s *Stage4Output) { s.Concerns = []AdjudicatedItem{sampleAdjudicatedItem("F-001")} },
			"observations": func(s *Stage4Output) { s.Observations = []AdjudicatedItem{sampleAdjudicatedItem("F-001")} },
			"dismissed": func(s *Stage4Output) {
				s.Dismissed = []DismissedItem{{SourceFindingIDs: []string{"F-001"}, Reason: "Invented dismissal."}}
			},
		}
		for name, mutate := range cases {
			s := base()
			mutate(&s)
			_, err := ValidateStage4(mustJSON(t, s), map[string]struct{}{}, charters)
			if !errors.Is(err, ErrSemanticValidation) || errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("zero-finding %s: expected ErrSemanticValidation, got %v", name, err)
			}
		}
	})

	t.Run("silent drop rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Dismissed = []DismissedItem{} // F-004 silently dropped
		_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("cross-tier overlap rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Concerns[0].SourceFindingIDs = []string{"F-001", "F-002"} // F-001 in findings AND concerns
		_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("within-tier overlap rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Findings = append(s.Findings, sampleAdjudicatedItem("F-001"))
		_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("upheld and dismissed overlap rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Dismissed[0].SourceFindingIDs = []string{"F-001", "F-004"}
		_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("duplicate source_finding_ids within single entry rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Findings[0].SourceFindingIDs = []string{"F-001", "F-001"}
		_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("unknown source_finding_id rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Findings[0].SourceFindingIDs = []string{"F-001", "F-999"}
		_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("empty source_finding_ids rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		emptyItem := sampleAdjudicatedItem()
		emptyItem.SourceFindingIDs = []string{}
		s.Findings = append(s.Findings, emptyItem)
		_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("observation rejects placeholder failure_scenario", func(t *testing.T) {
		for _, bad := range []string{"n/a", "none", "   ", "TBD"} {
			s := sampleStage4Valid(charters)
			s.Observations[0].FailureScenario = bad
			_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
			assertSemanticError(t, err)
		}
	})

	t.Run("non-finding text fields reject placeholders and >8 KiB", func(t *testing.T) {
		big := strings.Repeat("z", (8<<10)+1)
		cases := map[string]func(*Stage4Output){
			"adjudication_rationale placeholder": func(s *Stage4Output) { s.Findings[0].AdjudicationRationale = "n/a" },
			"adjudication_rationale too big":     func(s *Stage4Output) { s.Findings[0].AdjudicationRationale = big },
			"dismissed.reason placeholder":       func(s *Stage4Output) { s.Dismissed[0].Reason = "none" },
			"dismissed.reason too big":           func(s *Stage4Output) { s.Dismissed[0].Reason = big },
			"overall_assessment placeholder":     func(s *Stage4Output) { s.CoverageAudit.OverallAssessment = "TBD" },
			"overall_assessment too big":         func(s *Stage4Output) { s.CoverageAudit.OverallAssessment = big },
			"charter_coverage.notes placeholder": func(s *Stage4Output) { s.CoverageAudit.CharterCoverage[0].Notes = "unknown" },
			"charter_coverage.notes too big":     func(s *Stage4Output) { s.CoverageAudit.CharterCoverage[0].Notes = big },
			"blind_spots placeholder":            func(s *Stage4Output) { s.CoverageAudit.BlindSpots = []string{"-"} },
			"blind_spots too big":                func(s *Stage4Output) { s.CoverageAudit.BlindSpots = []string{big} },
			"recommended_followups placeholder":  func(s *Stage4Output) { s.CoverageAudit.RecommendedFollowups = []string{"..."} },
			"recommended_followups too big":      func(s *Stage4Output) { s.CoverageAudit.RecommendedFollowups = []string{big} },
		}
		for name, mutate := range cases {
			s := sampleStage4Valid(charters)
			mutate(&s)
			_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
			if !errors.Is(err, ErrSemanticValidation) || errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("%s: expected ErrSemanticValidation, got %v", name, err)
			}
		}
	})

	t.Run("charter_coverage 1-to-1 set equality and status enum", func(t *testing.T) {
		// Missing charter
		s := sampleStage4Valid(charters)
		s.CoverageAudit.CharterCoverage = s.CoverageAudit.CharterCoverage[:1]
		_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)

		// Duplicate charter
		s = sampleStage4Valid(charters)
		s.CoverageAudit.CharterCoverage = append(s.CoverageAudit.CharterCoverage, s.CoverageAudit.CharterCoverage[0])
		_, err = ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)

		// Unknown charter
		s = sampleStage4Valid(charters)
		s.CoverageAudit.CharterCoverage[1].CharterID = "unknown-charter"
		_, err = ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)

		// Invalid status enum (rejected by JSON Schema -> ErrSchemaValidation)
		s = sampleStage4Valid(charters)
		s.CoverageAudit.CharterCoverage[0].Status = "bogus"
		_, err = ValidateStage4(mustJSON(t, s), validIDs, charters)
		if !errors.Is(err, provider.ErrSchemaValidation) {
			t.Fatalf("expected ErrSchemaValidation for invalid status enum, got %v", err)
		}
	})

	t.Run("sanity caps enforced", func(t *testing.T) {
		// > 250 verdicts
		manyIDs := make(map[string]struct{}, 251)
		dismissed := make([]DismissedItem, 251)
		for i := 0; i < 251; i++ {
			id := fmt.Sprintf("F-%03d", i+1)
			manyIDs[id] = struct{}{}
			dismissed[i] = DismissedItem{
				SourceFindingIDs: []string{id},
				Reason:           "Dismissed with concrete evidence.",
			}
		}
		s := sampleStage4Valid(charters)
		s.Findings = []AdjudicatedItem{}
		s.Concerns = []AdjudicatedItem{}
		s.Observations = []AdjudicatedItem{}
		s.Dismissed = dismissed
		_, err := ValidateStage4(mustJSON(t, s), manyIDs, charters)
		assertSemanticError(t, err)

		// > 50 blind spots
		s = sampleStage4Valid(charters)
		s.CoverageAudit.BlindSpots = make([]string, 51)
		for i := range s.CoverageAudit.BlindSpots {
			s.CoverageAudit.BlindSpots[i] = "Concrete blind spot item."
		}
		_, err = ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)

		// > 20 recommended followups
		s = sampleStage4Valid(charters)
		s.CoverageAudit.RecommendedFollowups = make([]string, 21)
		for i := range s.CoverageAudit.RecommendedFollowups {
			s.CoverageAudit.RecommendedFollowups[i] = "Concrete followup item."
		}
		_, err = ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})
}

func assertSemanticError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrSemanticValidation, got nil")
	}
	if !errors.Is(err, ErrSemanticValidation) {
		t.Fatalf("expected ErrSemanticValidation, got %v", err)
	}
	if errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("semantic validation error must NOT wrap secerr.ErrValidation: %v", err)
	}
}
