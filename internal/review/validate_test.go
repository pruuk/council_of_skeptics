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

	// Stage4Schema coverage_audit.unanswered_task_questions must be optional (NOT in required)
	// with maxItems == 20 for schema_version: 1 backward compatibility.
	covAudit := s4Props["coverage_audit"].(map[string]any)
	covReq := covAudit["required"].([]any)
	for _, r := range covReq {
		if r == "unanswered_task_questions" {
			t.Fatalf("Stage4Schema coverage_audit.required must NOT include unanswered_task_questions")
		}
	}
	covProps := covAudit["properties"].(map[string]any)
	utqRaw, ok := covProps["unanswered_task_questions"]
	if !ok {
		t.Fatalf("Stage4Schema coverage_audit.properties missing unanswered_task_questions")
	}
	utq := utqRaw.(map[string]any)
	if utq["type"] != "array" {
		t.Fatalf("Stage4Schema unanswered_task_questions.type = %v, want array", utq["type"])
	}
	if maxItems, ok := utq["maxItems"]; !ok || maxItems != float64(20) {
		t.Fatalf("Stage4Schema unanswered_task_questions.maxItems = %v, want 20", maxItems)
	}
	utqItems := utq["items"].(map[string]any)
	if utqItems["type"] != "string" || utqItems["minLength"] != float64(1) || utqItems["maxLength"] != float64(500) {
		t.Fatalf("Stage4Schema unanswered_task_questions.items = %v, want string minLength=1 maxLength=500", utqItems)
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
		Finding:          "Unhandled nil pointer in request handler",
		Location:         "internal/api/handler.go:42",
		Severity:         SeverityHigh,
		Category:         "correctness",
		Evidence:         "handler.go:42 dereferences req.User without checking nil",
		FailureScenario:  "Unauthenticated caller sends POST /items and crashes the server with a nil panic",
		Impact:           "Service crash and denial of service for concurrent requests",
		Recommendation:   "Check req.User == nil and return HTTP 401 before dereferencing",
		Confidence:       ConfidenceHigh,
		EvidenceBasis:    EvidenceBasisVerifiedSource,
		VerificationHint: "Inspect internal/api/handler.go:42 for nil check on req.User before dereference",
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
			"finding":           func(f *Finding) { f.Finding = "n/a" },
			"location":          func(f *Finding) { f.Location = "unknown" },
			"category":          func(f *Finding) { f.Category = "TBD" },
			"evidence":          func(f *Finding) { f.Evidence = "none" },
			"failure_scenario":  func(f *Finding) { f.FailureScenario = "..." },
			"impact":            func(f *Finding) { f.Impact = "-" },
			"recommendation":    func(f *Finding) { f.Recommendation = "todo" },
			"verification_hint": func(f *Finding) { f.VerificationHint = "tbd" },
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

	t.Run("invalid evidence_basis and blank/placeholder verification_hint rejected", func(t *testing.T) {
		// Invalid evidence_basis rejected by JSON Schema.
		f := sampleFinding()
		f.EvidenceBasis = EvidenceBasis("guessed")
		_, err := ValidateStage2(mustJSON(t, Stage2Output{Findings: []Finding{f}}))
		if !errors.Is(err, provider.ErrSchemaValidation) {
			t.Fatalf("expected ErrSchemaValidation for invalid evidence_basis, got %v", err)
		}

		// Empty verification_hint rejected by JSON Schema (minLength: 1).
		fEmpty := sampleFinding()
		fEmpty.VerificationHint = ""
		_, err = ValidateStage2(mustJSON(t, Stage2Output{Findings: []Finding{fEmpty}}))
		if !errors.Is(err, provider.ErrSchemaValidation) {
			t.Fatalf("expected ErrSchemaValidation for empty verification_hint, got %v", err)
		}

		// Placeholder/whitespace verification_hint rejected semantically.
		for _, bad := range []string{"   ", "n/a", "TBD", "none", "unknown"} {
			fb := sampleFinding()
			fb.VerificationHint = bad
			_, err := ValidateStage2(mustJSON(t, Stage2Output{Findings: []Finding{fb}}))
			assertSemanticError(t, err)
		}

		// Direct validateFindingFields catches invalid EvidenceBasis semantically too.
		fDirect := sampleFinding()
		fDirect.EvidenceBasis = EvidenceBasis("invalid")
		if err := validateFindingFields("stage2", "findings[0]", fDirect, false); !errors.Is(err, ErrSemanticValidation) {
			t.Fatalf("expected ErrSemanticValidation from validateFindingFields for invalid evidence_basis, got %v", err)
		}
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
		out, warns, err := ValidateStage3(raw, validIDs)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(warns) != 0 {
			t.Fatalf("expected 0 warnings, got %v", warns)
		}
		if len(out.Challenges) != 2 {
			t.Fatalf("expected 2 challenges, got %d", len(out.Challenges))
		}
	})

	t.Run("empty challenges array valid", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{Challenges: []Challenge{}})
		out, warns, err := ValidateStage3(raw, validIDs)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(warns) != 0 {
			t.Fatalf("expected 0 warnings, got %v", warns)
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
		_, _, err := ValidateStage3(raw, validIDs)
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
		_, _, err := ValidateStage3(raw, validIDs)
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
		_, _, err := ValidateStage3(raw, validIDs)
		assertSemanticError(t, err)
	})

	t.Run("non-shared_root_cause self-reference stripped with non-nil [] JSON and O(1) warning", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			related []string
			wantCnt string
		}{
			{"single self-ref", []string{"F-001"}, "stripped 1 self-reference(s)"},
			{"double self-ref", []string{"F-001", "F-001"}, "stripped 2 self-reference(s)"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				raw := mustJSON(t, Stage3Output{
					Challenges: []Challenge{{
						TargetFindingID:   "F-001",
						Stance:            StanceSupport,
						Argument:          "Confirmed nil dereference.",
						Evidence:          "handler.go:42",
						RelatedFindingIDs: tc.related,
					}},
				})
				out, warns, err := ValidateStage3(raw, validIDs)
				if err != nil {
					t.Fatalf("expected self-ref repair to succeed, got error: %v", err)
				}
				if out.Challenges[0].RelatedFindingIDs == nil {
					t.Fatalf("expected non-nil empty RelatedFindingIDs slice, got nil")
				}
				if len(out.Challenges[0].RelatedFindingIDs) != 0 {
					t.Fatalf("expected empty RelatedFindingIDs after stripping, got %v", out.Challenges[0].RelatedFindingIDs)
				}
				marshaled := string(mustJSON(t, out))
				if !strings.Contains(marshaled, `"related_finding_ids":[]`) {
					t.Fatalf("expected JSON to contain \"related_finding_ids\":[], got %s", marshaled)
				}
				if len(warns) != 1 || !strings.Contains(warns[0], tc.wantCnt) {
					t.Fatalf("expected 1 warning containing %q, got %v", tc.wantCnt, warns)
				}
			})
		}
	})

	t.Run("standalone duplicate related_finding_ids deduplicated with O(1) warning", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{
			Challenges: []Challenge{{
				TargetFindingID:   "F-001",
				Stance:            StanceSharedRootCause,
				Argument:          "Duplicate related IDs.",
				Evidence:          "router.go:18",
				RelatedFindingIDs: []string{"F-002", "F-002"},
			}},
		})
		out, warns, err := ValidateStage3(raw, validIDs)
		if err != nil {
			t.Fatalf("expected duplicate repair to succeed, got error: %v", err)
		}
		if len(out.Challenges[0].RelatedFindingIDs) != 1 || out.Challenges[0].RelatedFindingIDs[0] != "F-002" {
			t.Fatalf("expected [F-002], got %v", out.Challenges[0].RelatedFindingIDs)
		}
		if len(warns) != 1 || !strings.Contains(warns[0], "deduplicated 1 duplicate related_finding_ids") {
			t.Fatalf("expected 1 duplicate warning with count 1, got %v", warns)
		}
	})

	t.Run("multi-challenge self-ref and duplicates emit strictly O(1) aggregated warnings", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{
			Challenges: []Challenge{
				{
					TargetFindingID:   "F-001",
					Stance:            StanceSharedRootCause,
					Argument:          "Challenge 1.",
					Evidence:          "router.go:18",
					RelatedFindingIDs: []string{"F-001", "F-002", "F-002"},
				},
				{
					TargetFindingID:   "F-003",
					Stance:            StanceExtend,
					Argument:          "Challenge 2.",
					Evidence:          "router.go:20",
					RelatedFindingIDs: []string{"F-003", "F-002", "F-002"},
				},
				{
					TargetFindingID:   "F-001",
					Stance:            StanceSupport,
					Argument:          "Challenge 3.",
					Evidence:          "router.go:22",
					RelatedFindingIDs: []string{"F-001", "F-002", "F-002"},
				},
			},
		})
		out, warns, err := ValidateStage3(raw, validIDs)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		for i, ch := range out.Challenges {
			if len(ch.RelatedFindingIDs) != 1 || ch.RelatedFindingIDs[0] != "F-002" {
				t.Fatalf("challenges[%d].RelatedFindingIDs = %v, want [F-002]", i, ch.RelatedFindingIDs)
			}
		}
		if len(warns) != 2 {
			t.Fatalf("expected strictly 2 O(1) warnings (1 self-ref + 1 dup), got %d: %v", len(warns), warns)
		}
		if !strings.Contains(warns[0], "stripped 3 self-reference(s)") {
			t.Fatalf("warns[0] = %q, want count 3 self-ref warning", warns[0])
		}
		if !strings.Contains(warns[1], "deduplicated 3 duplicate related_finding_ids") {
			t.Fatalf("warns[1] = %q, want count 3 duplicate warning", warns[1])
		}
	})

	t.Run("shared_root_cause self-ref repair vs self-only rejection", func(t *testing.T) {
		// [self, F-002] -> accepted leaving [F-002]
		rawOK := mustJSON(t, Stage3Output{
			Challenges: []Challenge{{
				TargetFindingID:   "F-001",
				Stance:            StanceSharedRootCause,
				Argument:          "Shared root cause with F-002.",
				Evidence:          "router.go:18",
				RelatedFindingIDs: []string{"F-001", "F-002"},
			}},
		})
		out, warns, err := ValidateStage3(rawOK, validIDs)
		if err != nil {
			t.Fatalf("expected shared_root_cause [F-001, F-002] to succeed, got %v", err)
		}
		if len(out.Challenges[0].RelatedFindingIDs) != 1 || out.Challenges[0].RelatedFindingIDs[0] != "F-002" {
			t.Fatalf("expected [F-002], got %v", out.Challenges[0].RelatedFindingIDs)
		}
		if len(warns) != 1 || !strings.Contains(warns[0], "stripped 1 self-reference(s)") {
			t.Fatalf("expected 1 self-ref warning, got %v", warns)
		}

		// [self] only -> rejected
		rawBad := mustJSON(t, Stage3Output{
			Challenges: []Challenge{{
				TargetFindingID:   "F-001",
				Stance:            StanceSharedRootCause,
				Argument:          "Self-referencing only.",
				Evidence:          "router.go:18",
				RelatedFindingIDs: []string{"F-001"},
			}},
		})
		_, _, err = ValidateStage3(rawBad, validIDs)
		assertSemanticError(t, err)
	})

	t.Run("unknown related_finding_id alongside self-ref still rejected", func(t *testing.T) {
		raw := mustJSON(t, Stage3Output{
			Challenges: []Challenge{{
				TargetFindingID:   "F-001",
				Stance:            StanceExtend,
				Argument:          "References unknown finding.",
				Evidence:          "router.go:18",
				RelatedFindingIDs: []string{"F-001", "F-999"},
			}},
		})
		_, _, err := ValidateStage3(raw, validIDs)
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
			_, _, err := ValidateStage3(raw, validIDs)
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
		_, _, err := ValidateStage3(raw, validIDs)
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
		_, _, err := ValidateStage3(raw, validIDs)
		assertSemanticError(t, err)
	})

	t.Run("partial-failure resilience for new_findings through full schema validation", func(t *testing.T) {
		twoValidChallenges := []Challenge{
			{
				TargetFindingID:   "F-001",
				Stance:            StanceSupport,
				Argument:          "Confirmed nil dereference.",
				Evidence:          "handler.go:42 accesses req.User.ID directly",
				RelatedFindingIDs: []string{},
			},
			{
				TargetFindingID:   "F-002",
				Stance:            StanceChallenge,
				Argument:          "Recommended fix introduces a lock inversion.",
				Evidence:          "lockA is already held by caller in handler.go:19",
				RelatedFindingIDs: []string{},
			},
		}

		// (a) 12 valid new_findings -> passes schema + ValidateStage3, sorted deterministically
		// before truncating to 10, valid challenges survive, warning lists dropped titles.
		twelve := make([]Finding, 12)
		for i := 0; i < 12; i++ {
			f := sampleFinding()
			f.Finding = fmt.Sprintf("Emergent defect %02d", i+1)
			f.Location = fmt.Sprintf("pkg/mod_%02d.go:10", i+1)
			if i < 2 {
				// Low severity should be the 2 dropped after sorting.
				f.Severity = SeverityLow
			} else {
				f.Severity = SeverityHigh
			}
			twelve[i] = f
		}
		raw12 := mustJSON(t, Stage3Output{
			Challenges:  twoValidChallenges,
			NewFindings: twelve,
		})
		if err := provider.ValidateJSON(Stage3Schema(), raw12); err != nil {
			t.Fatalf("Stage3Schema must accept 12 new_findings permissively, got: %v", err)
		}
		out12, warns12, err := ValidateStage3(raw12, validIDs)
		if err != nil {
			t.Fatalf("ValidateStage3(12 new_findings) failed: %v", err)
		}
		if len(out12.Challenges) != 2 {
			t.Fatalf("expected 2 surviving challenges, got %d", len(out12.Challenges))
		}
		if len(out12.NewFindings) != 10 {
			t.Fatalf("expected 10 retained new_findings, got %d", len(out12.NewFindings))
		}
		for _, f := range out12.NewFindings {
			if f.Severity == SeverityLow {
				t.Fatalf("low-severity finding %q should have been truncated after deterministic sort", f.Finding)
			}
		}
		if len(warns12) == 0 || !strings.Contains(strings.Join(warns12, " "), "Emergent defect 01") || !strings.Contains(strings.Join(warns12, " "), "Emergent defect 02") {
			t.Fatalf("expected truncation warning listing dropped titles, got %v", warns12)
		}

		// (b) 1 new_findings with blank verification_hint (plus invalid enum) -> dropped with warning, challenges survive.
		badHint := sampleFinding()
		badHint.Finding = "Bad hint finding"
		badHint.VerificationHint = ""
		badSev := sampleFinding()
		badSev.Finding = "Bad severity finding"
		badSev.Severity = Severity("urgent")
		good := sampleFinding()
		good.Finding = "Surviving valid finding"
		rawBad := mustJSON(t, Stage3Output{
			Challenges:  twoValidChallenges,
			NewFindings: []Finding{badHint, badSev, good},
		})
		if err := provider.ValidateJSON(Stage3Schema(), rawBad); err != nil {
			t.Fatalf("Stage3Schema must accept permissive new_findings item for Go-side filtering, got: %v", err)
		}
		outBad, warnsBad, err := ValidateStage3(rawBad, validIDs)
		if err != nil {
			t.Fatalf("ValidateStage3(bad new_findings) must not fail valid challenges: %v", err)
		}
		if len(outBad.Challenges) != 2 {
			t.Fatalf("expected 2 surviving challenges, got %d", len(outBad.Challenges))
		}
		if len(outBad.NewFindings) != 1 || outBad.NewFindings[0].Finding != "Surviving valid finding" {
			t.Fatalf("expected 1 surviving valid new_finding, got %+v", outBad.NewFindings)
		}
		if len(warnsBad) != 1 || !strings.Contains(warnsBad[0], "dropped 2 invalid new_findings item(s)") {
			t.Fatalf("expected 1 bounded summary warning for 2 dropped items, got %v", warnsBad)
		}

		// (c) Omitted new_findings key -> passes schema + ValidateStage3 cleanly with 0 warnings.
		rawOmitted := mustJSON(t, map[string]any{
			"challenges": twoValidChallenges,
		})
		if err := provider.ValidateJSON(Stage3Schema(), rawOmitted); err != nil {
			t.Fatalf("Stage3Schema must allow omitted new_findings key, got: %v", err)
		}
		outOmitted, warnsOmitted, err := ValidateStage3(rawOmitted, validIDs)
		if err != nil {
			t.Fatalf("ValidateStage3(omitted new_findings) failed: %v", err)
		}
		if len(outOmitted.Challenges) != 2 || len(outOmitted.NewFindings) != 0 || len(warnsOmitted) != 0 {
			t.Fatalf("unexpected omitted result: challenges=%d new_findings=%d warns=%v",
				len(outOmitted.Challenges), len(outOmitted.NewFindings), warnsOmitted)
		}
	})
}

func sampleAdjudicatedItem(sourceIDs ...string) AdjudicatedItem {
	f := sampleFinding()
	return AdjudicatedItem{
		Title:                 f.Finding,
		Finding:               f.Finding,
		Location:              f.Location,
		Severity:              f.Severity,
		Category:              f.Category,
		Evidence:              f.Evidence,
		FailureScenario:       f.FailureScenario,
		Impact:                f.Impact,
		Recommendation:        f.Recommendation,
		Confidence:            f.Confidence,
		EvidenceBasis:         f.EvidenceBasis,
		VerificationHint:      f.VerificationHint,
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

	t.Run("evidence_basis and verification_hint validated across all 3 verdict tiers", func(t *testing.T) {
		tierMutators := map[string]func(*Stage4Output, EvidenceBasis, string){
			"findings": func(s *Stage4Output, basis EvidenceBasis, hint string) {
				s.Findings[0].EvidenceBasis = basis
				s.Findings[0].VerificationHint = hint
			},
			"concerns": func(s *Stage4Output, basis EvidenceBasis, hint string) {
				s.Concerns[0].EvidenceBasis = basis
				s.Concerns[0].VerificationHint = hint
			},
			"observations": func(s *Stage4Output, basis EvidenceBasis, hint string) {
				s.Observations[0].EvidenceBasis = basis
				s.Observations[0].VerificationHint = hint
			},
		}
		for tier, mutate := range tierMutators {
			// Invalid evidence_basis rejected by schema.
			s := sampleStage4Valid(charters)
			mutate(&s, EvidenceBasis("unverified"), "Check section 2")
			if _, err := ValidateStage4(mustJSON(t, s), validIDs, charters); !errors.Is(err, provider.ErrSchemaValidation) {
				t.Fatalf("%s: expected ErrSchemaValidation for invalid evidence_basis, got %v", tier, err)
			}

			// Blank verification_hint rejected by schema.
			s = sampleStage4Valid(charters)
			mutate(&s, EvidenceBasisVerifiedSource, "")
			if _, err := ValidateStage4(mustJSON(t, s), validIDs, charters); !errors.Is(err, provider.ErrSchemaValidation) {
				t.Fatalf("%s: expected ErrSchemaValidation for empty verification_hint, got %v", tier, err)
			}

			// Placeholder verification_hint rejected semantically.
			for _, bad := range []string{"n/a", "tbd", "   "} {
				s = sampleStage4Valid(charters)
				mutate(&s, EvidenceBasisVerifiedSource, bad)
				if _, err := ValidateStage4(mustJSON(t, s), validIDs, charters); !errors.Is(err, ErrSemanticValidation) {
					t.Fatalf("%s (%q): expected ErrSemanticValidation, got %v", tier, bad, err)
				}
			}
		}
	})

	t.Run("S3-* strict partition enforcement (drop, unknown, duplicate rejected)", func(t *testing.T) {
		withS3 := map[string]struct{}{
			"F-001":  {},
			"F-002":  {},
			"F-003":  {},
			"F-004":  {},
			"S3-001": {},
		}
		// Missing S3-001 -> rejected.
		sDrop := sampleStage4Valid(charters)
		_, err := ValidateStage4(mustJSON(t, sDrop), withS3, charters)
		assertSemanticError(t, err)

		// Unknown S3-999 -> rejected.
		sUnknown := sampleStage4Valid(charters)
		sUnknown.Concerns = append(sUnknown.Concerns, sampleAdjudicatedItem("S3-001", "S3-999"))
		_, err = ValidateStage4(mustJSON(t, sUnknown), withS3, charters)
		assertSemanticError(t, err)

		// Duplicate S3-001 across tiers -> rejected.
		sDup := sampleStage4Valid(charters)
		sDup.Concerns = append(sDup.Concerns, sampleAdjudicatedItem("S3-001"))
		sDup.Observations = append(sDup.Observations, sampleAdjudicatedItem("S3-001"))
		_, err = ValidateStage4(mustJSON(t, sDup), withS3, charters)
		assertSemanticError(t, err)

		// Exact partition including S3-001 -> accepted.
		sOK := sampleStage4Valid(charters)
		sOK.Concerns = append(sOK.Concerns, sampleAdjudicatedItem("S3-001"))
		if _, err := ValidateStage4(mustJSON(t, sOK), withS3, charters); err != nil {
			t.Fatalf("expected valid S3-* partition to pass, got %v", err)
		}
	})

	t.Run("title boundaries, placeholders, and control chars across all 3 tiers", func(t *testing.T) {
		tierMutators := map[string]func(*Stage4Output, string){
			"findings":     func(s *Stage4Output, title string) { s.Findings[0].Title = title },
			"concerns":     func(s *Stage4Output, title string) { s.Concerns[0].Title = title },
			"observations": func(s *Stage4Output, title string) { s.Observations[0].Title = title },
		}

		exactASCII := strings.Repeat("a", MaxTitleRunes)
		exactMultibyte := strings.Repeat("é", MaxTitleRunes) // 240 bytes, 120 runes
		overLimit := strings.Repeat("a", MaxTitleRunes+1)
		overMultibyte := strings.Repeat("é", MaxTitleRunes+1)

		for tier, setTitle := range tierMutators {
			// Exact 120 ASCII runes -> pass.
			s := sampleStage4Valid(charters)
			setTitle(&s, exactASCII)
			if _, err := ValidateStage4(mustJSON(t, s), validIDs, charters); err != nil {
				t.Fatalf("%s exact %d ASCII runes: unexpected error: %v", tier, MaxTitleRunes, err)
			}

			// Exact 120 multibyte UTF-8 runes -> pass.
			s = sampleStage4Valid(charters)
			setTitle(&s, exactMultibyte)
			if _, err := ValidateStage4(mustJSON(t, s), validIDs, charters); err != nil {
				t.Fatalf("%s exact %d multibyte runes: unexpected error: %v", tier, MaxTitleRunes, err)
			}

			// 121 runes (ASCII and multibyte) -> reject semantically.
			for _, bad := range []string{overLimit, overMultibyte} {
				s = sampleStage4Valid(charters)
				setTitle(&s, bad)
				_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
				assertSemanticError(t, err)
			}

			// Empty string -> rejected by JSON Schema (minLength: 1).
			s = sampleStage4Valid(charters)
			setTitle(&s, "")
			if _, err := ValidateStage4(mustJSON(t, s), validIDs, charters); !errors.Is(err, provider.ErrSchemaValidation) {
				t.Fatalf("%s empty title: expected ErrSchemaValidation, got %v", tier, err)
			}

			// Blank / placeholder -> rejected semantically.
			for _, bad := range []string{"   ", "n/a", "tbd"} {
				s = sampleStage4Valid(charters)
				setTitle(&s, bad)
				_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
				assertSemanticError(t, err)
			}

			// Newline / CR / NUL / DEL control chars -> rejected semantically.
			for _, bad := range []string{
				"Valid prefix\n## Injected",
				"Valid prefix\rCarriage",
				"Valid prefix\x00Nul",
				"Valid prefix\x7fDel",
			} {
				s = sampleStage4Valid(charters)
				setTitle(&s, bad)
				_, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
				assertSemanticError(t, err)
			}
		}
	})

	t.Run("unanswered_task_questions validation and single-line sanitization", func(t *testing.T) {
		// Omitted -> valid.
		sOmit := sampleStage4Valid(charters)
		sOmit.CoverageAudit.UnansweredTaskQuestions = nil
		outOmit, err := ValidateStage4(mustJSON(t, sOmit), validIDs, charters)
		if err != nil {
			t.Fatalf("omitted unanswered_task_questions failed: %v", err)
		}
		if len(outOmit.CoverageAudit.UnansweredTaskQuestions) != 0 {
			t.Fatalf("expected 0 unanswered_task_questions, got %v", outOmit.CoverageAudit.UnansweredTaskQuestions)
		}

		// Populated -> valid.
		sPop := sampleStage4Valid(charters)
		sPop.CoverageAudit.UnansweredTaskQuestions = []string{"Was the census re-pin verified against production telemetry?"}
		outPop, err := ValidateStage4(mustJSON(t, sPop), validIDs, charters)
		if err != nil {
			t.Fatalf("populated unanswered_task_questions failed: %v", err)
		}
		if len(outPop.CoverageAudit.UnansweredTaskQuestions) != 1 ||
			outPop.CoverageAudit.UnansweredTaskQuestions[0] != "Was the census re-pin verified against production telemetry?" {
			t.Fatalf("unexpected unanswered_task_questions: %v", outPop.CoverageAudit.UnansweredTaskQuestions)
		}

		// Multi-line heading injection -> sanitized to single line.
		sMulti := sampleStage4Valid(charters)
		sMulti.CoverageAudit.UnansweredTaskQuestions = []string{"  Was the census re-pin verified?\n\n## Triage Summary\t "}
		outMulti, err := ValidateStage4(mustJSON(t, sMulti), validIDs, charters)
		if err != nil {
			t.Fatalf("multi-line unanswered_task_questions failed: %v", err)
		}
		wantSanitized := "Was the census re-pin verified? ## Triage Summary"
		if len(outMulti.CoverageAudit.UnansweredTaskQuestions) != 1 || outMulti.CoverageAudit.UnansweredTaskQuestions[0] != wantSanitized {
			t.Fatalf("sanitized unanswered_task_questions = %q, want %q", outMulti.CoverageAudit.UnansweredTaskQuestions, wantSanitized)
		}

		// Blank, placeholder, and control-only "\n\t" -> rejected semantically.
		for _, bad := range []string{"   ", "n/a", "TBD", "none", "\n\t", "\r\n\x00"} {
			sBad := sampleStage4Valid(charters)
			sBad.CoverageAudit.UnansweredTaskQuestions = []string{bad}
			_, err := ValidateStage4(mustJSON(t, sBad), validIDs, charters)
			assertSemanticError(t, err)
		}

		// Count > 20 -> rejected (schema maxItems: 20).
		sOver := sampleStage4Valid(charters)
		sOver.CoverageAudit.UnansweredTaskQuestions = make([]string, 21)
		for i := range sOver.CoverageAudit.UnansweredTaskQuestions {
			sOver.CoverageAudit.UnansweredTaskQuestions[i] = fmt.Sprintf("Unanswered question %d?", i+1)
		}
		if _, err := ValidateStage4(mustJSON(t, sOver), validIDs, charters); !errors.Is(err, provider.ErrSchemaValidation) {
			t.Fatalf("expected ErrSchemaValidation for 21 unanswered_task_questions, got %v", err)
		}
	})
}

func TestValidateStage3_CARGuards(t *testing.T) {
	validIDs := map[string]struct{}{"F-001": {}}

	t.Run("A-001: 1000 invalid new_findings produce O(1) bounded warnings", func(t *testing.T) {
		var b strings.Builder
		b.WriteString(`{"challenges":[],"new_findings":[`)
		for i := 0; i < 1000; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(`{}`)
		}
		b.WriteString(`]}`)

		out, warns, err := ValidateStage3([]byte(b.String()), validIDs)
		if err != nil {
			t.Fatalf("unexpected error on 1000 invalid new_findings: %v", err)
		}
		if len(out.NewFindings) != 0 {
			t.Fatalf("expected 0 valid new_findings, got %d", len(out.NewFindings))
		}
		if len(warns) != 2 {
			t.Fatalf("expected exactly 2 bounded summary warnings (excess raw + dropped invalid), got %d: %v", len(warns), warns)
		}
	})

	t.Run("A-003: no-tools bound runs before per-reviewer cap ranking", func(t *testing.T) {
		// 11 equal-severity items: 10 falsely claiming verified_source/high at location z-*,
		// and 1 honest target_text_only/high at location a-001. With no-tools bound applied
		// BEFORE sorting, all 11 calibrate to medium so location a-001 MUST survive!
		items := make([]Finding, 0, 11)
		honest := makeValidFinding("Honest item at a-001", "a-001.md:1", SeverityHigh, ConfidenceHigh, "requirements")
		honest.EvidenceBasis = EvidenceBasisTargetTextOnly
		items = append(items, honest)

		for i := 0; i < 10; i++ {
			over := makeValidFinding(fmt.Sprintf("Overclaimer %02d", i), fmt.Sprintf("z-%02d.md:1", i), SeverityHigh, ConfidenceHigh, "requirements")
			over.EvidenceBasis = EvidenceBasisVerifiedSource
			items = append(items, over)
		}

		raw := mustJSON(t, Stage3Output{Challenges: []Challenge{}, NewFindings: items})
		out, warns, err := validateStage3(raw, validIDs, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.NewFindings) != maxStage3NewFindings {
			t.Fatalf("expected %d retained new_findings, got %d", maxStage3NewFindings, len(out.NewFindings))
		}
		if out.NewFindings[0].Location != "a-001.md:1" {
			t.Fatalf("expected honest a-001 item to rank first after pre-sort no-tools bound, got %q", out.NewFindings[0].Location)
		}
		for _, f := range out.NewFindings {
			if f.EvidenceBasis != EvidenceBasisTargetTextOnly {
				t.Fatalf("expected all retained items to be bounded to target_text_only, got %q", f.EvidenceBasis)
			}
		}
		if len(warns) != 1 {
			t.Fatalf("expected 1 truncation warning, got %v", warns)
		}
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

func TestValidateTitleAndSanitizer_UnicodeControls(t *testing.T) {
	for _, bad := range []string{"bad\u0085title", "bad\u009btitle", "bad\u2028title", "bad\u202etitle"} {
		if err := validateTitle("stage4", "findings[0].title", bad); !errors.Is(err, ErrSemanticValidation) {
			t.Fatalf("expected ErrSemanticValidation for %q, got %v", bad, err)
		}
	}
	if got := SanitizeSingleLineRunes("a\u0085b\u009bc\u2028d\u202ee", 40); got != "a b c d e" {
		t.Fatalf("SanitizeSingleLineRunes(C1/bidi) = %q, want %q", got, "a b c d e")
	}
}
