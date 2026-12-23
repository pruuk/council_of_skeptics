package review

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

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

	// Stage2Schema task_question_checks must be optional (NOT in required),
	// maxItems == 20, additionalProperties == false, status enum exact, and non-empty question/note.
	s2Req := s2["required"].([]any)
	for _, r := range s2Req {
		if r == "task_question_checks" {
			t.Fatalf("Stage2Schema required must NOT include task_question_checks")
		}
	}
	tqcRaw, ok := s2Props["task_question_checks"]
	if !ok {
		t.Fatalf("Stage2Schema properties missing task_question_checks")
	}
	tqc := tqcRaw.(map[string]any)
	if tqc["type"] != "array" {
		t.Fatalf("Stage2Schema task_question_checks.type = %v, want array", tqc["type"])
	}
	if maxItems, ok := tqc["maxItems"]; !ok || maxItems != float64(20) {
		t.Fatalf("Stage2Schema task_question_checks.maxItems = %v, want 20", maxItems)
	}
	tqcItems := tqc["items"].(map[string]any)
	if tqcItems["type"] != "object" {
		t.Fatalf("Stage2Schema task_question_checks.items.type = %v, want object", tqcItems["type"])
	}
	if ap, ok := tqcItems["additionalProperties"]; !ok || ap != false {
		t.Fatalf("Stage2Schema task_question_checks.items.additionalProperties = %v, want false", ap)
	}
	tqcItemProps := tqcItems["properties"].(map[string]any)
	for _, fld := range []string{"question", "note"} {
		fp := tqcItemProps[fld].(map[string]any)
		if fp["type"] != "string" || fp["minLength"] != float64(1) {
			t.Fatalf("Stage2Schema task_question_checks.items.properties.%s = %v, want string with minLength 1", fld, fp)
		}
	}
	statusProp := tqcItemProps["status"].(map[string]any)
	gotEnum, ok := statusProp["enum"].([]any)
	if !ok || len(gotEnum) != 3 || gotEnum[0] != "defect_found" || gotEnum[1] != "verified_clean" || gotEnum[2] != "blocked_unstaged" {
		t.Fatalf("Stage2Schema task_question_checks.items.properties.status.enum = %v, want [defect_found verified_clean blocked_unstaged]", statusProp["enum"])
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

func TestValidateStage2_TaskQuestionChecks(t *testing.T) {
	t.Run("omitted task_question_checks passes", func(t *testing.T) {
		raw := []byte(`{"no_findings":true,"no_findings_rationale":"Verified all invariants cleanly.","findings":[]}`)
		out, err := ValidateStage2(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.TaskQuestionChecks) != 0 {
			t.Fatalf("expected 0 task_question_checks, got %d", len(out.TaskQuestionChecks))
		}
	})

	t.Run("mixed-outcome populated checks alongside non-empty findings pass and sanitize multi-line text", func(t *testing.T) {
		raw := mustJSON(t, Stage2Output{
			NoFindings: false,
			Findings:   []Finding{sampleFinding()},
			TaskQuestionChecks: []TaskQuestionCheck{
				{
					Question: "1. Does handler check nil user?\nLine two",
					Status:   TaskQuestionDefectFound,
					Note:     "Missing nil guard\r\nat internal/api/handler.go:42",
				},
				{
					Question: "2. Are temp files cleaned up?",
					Status:   TaskQuestionVerifiedClean,
					Note:     "Verified defer os.RemoveAll in internal/api/handler.go:88",
				},
				{
					Question: "3. Does billing worker retry?",
					Status:   TaskQuestionBlockedUnstaged,
					Note:     "internal/billing/worker.go was not staged",
				},
			},
		})
		out, err := ValidateStage2(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.TaskQuestionChecks) != 3 {
			t.Fatalf("expected 3 task_question_checks, got %d", len(out.TaskQuestionChecks))
		}
		if out.TaskQuestionChecks[0].Question != "1. Does handler check nil user? Line two" {
			t.Fatalf("expected single-line sanitized question, got %q", out.TaskQuestionChecks[0].Question)
		}
		if out.TaskQuestionChecks[0].Note != "Missing nil guard at internal/api/handler.go:42" {
			t.Fatalf("expected single-line sanitized note, got %q", out.TaskQuestionChecks[0].Note)
		}
	})

	t.Run("no_findings true still validates and sanitizes task_question_checks", func(t *testing.T) {
		raw := mustJSON(t, Stage2Output{
			NoFindings:          true,
			NoFindingsRationale: "Verified all task questions cleanly.",
			Findings:            []Finding{},
			TaskQuestionChecks: []TaskQuestionCheck{
				{
					Question: "1. Does cleanup run?\nExtra",
					Status:   TaskQuestionVerifiedClean,
					Note:     "Checked handler.go:88\tclean",
				},
			},
		})
		out, err := ValidateStage2(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.TaskQuestionChecks) != 1 || out.TaskQuestionChecks[0].Question != "1. Does cleanup run? Extra" || out.TaskQuestionChecks[0].Note != "Checked handler.go:88 clean" {
			t.Fatalf("unexpected sanitized checks: %+v", out.TaskQuestionChecks)
		}
	})

	t.Run("more than 20 items rejected by schema and semantic validator", func(t *testing.T) {
		checks := make([]TaskQuestionCheck, 21)
		for i := range checks {
			checks[i] = TaskQuestionCheck{
				Question: fmt.Sprintf("Question %d?", i+1),
				Status:   TaskQuestionVerifiedClean,
				Note:     fmt.Sprintf("Verified at file.go:%d", i+1),
			}
		}
		raw := mustJSON(t, Stage2Output{
			NoFindings:          true,
			NoFindingsRationale: "All verified.",
			Findings:            []Finding{},
			TaskQuestionChecks:  checks,
		})
		if _, err := ValidateStage2(raw); !errors.Is(err, provider.ErrSchemaValidation) {
			t.Fatalf("expected ErrSchemaValidation for 21 checks, got %v", err)
		}
		s2 := Stage2Output{
			NoFindings:          true,
			NoFindingsRationale: "All verified.",
			Findings:            []Finding{},
			TaskQuestionChecks:  checks,
		}
		if err := validateStage2Output("stage2", &s2); !errors.Is(err, ErrSemanticValidation) {
			t.Fatalf("expected ErrSemanticValidation from validateStage2Output for 21 checks, got %v", err)
		}
	})

	t.Run("invalid status rejected by schema and semantic validator", func(t *testing.T) {
		raw := mustJSON(t, Stage2Output{
			NoFindings:          true,
			NoFindingsRationale: "Checked.",
			Findings:            []Finding{},
			TaskQuestionChecks: []TaskQuestionCheck{
				{
					Question: "1. Check auth?",
					Status:   TaskQuestionStatus("maybe"),
					Note:     "Not sure",
				},
			},
		})
		if _, err := ValidateStage2(raw); !errors.Is(err, provider.ErrSchemaValidation) {
			t.Fatalf("expected ErrSchemaValidation for invalid status, got %v", err)
		}
		s2 := Stage2Output{
			NoFindings:          true,
			NoFindingsRationale: "Checked.",
			Findings:            []Finding{},
			TaskQuestionChecks: []TaskQuestionCheck{
				{
					Question: "1. Check auth?",
					Status:   TaskQuestionStatus("maybe"),
					Note:     "Not sure",
				},
			},
		}
		if err := validateStage2Output("stage2", &s2); !errors.Is(err, ErrSemanticValidation) {
			t.Fatalf("expected ErrSemanticValidation from validateStage2Output for invalid status, got %v", err)
		}
	})

	t.Run("blank control-only or placeholder question and note rejected semantically", func(t *testing.T) {
		for _, bad := range []string{"   ", "\r\n\t", "n/a", "NA", "none", "TBD", "todo", "-", "...", "unknown"} {
			rawQ := mustJSON(t, Stage2Output{
				NoFindings: false,
				Findings:   []Finding{sampleFinding()},
				TaskQuestionChecks: []TaskQuestionCheck{
					{Question: bad, Status: TaskQuestionVerifiedClean, Note: "Verified at handler.go:10"},
				},
			})
			if _, err := ValidateStage2(rawQ); err == nil {
				t.Fatalf("expected rejection for bad question %q", bad)
			} else {
				assertSemanticError(t, err)
			}

			rawN := mustJSON(t, Stage2Output{
				NoFindings: false,
				Findings:   []Finding{sampleFinding()},
				TaskQuestionChecks: []TaskQuestionCheck{
					{Question: "1. Is handler safe?", Status: TaskQuestionVerifiedClean, Note: bad},
				},
			})
			if _, err := ValidateStage2(rawN); err == nil {
				t.Fatalf("expected rejection for bad note %q", bad)
			} else {
				assertSemanticError(t, err)
			}
		}
	})

	t.Run("additionalProperties rejected on task_question_checks item", func(t *testing.T) {
		raw := []byte(`{"no_findings":true,"no_findings_rationale":"All clean.","findings":[],"task_question_checks":[{"question":"Q1?","status":"verified_clean","note":"Checked a.go:1","extra":"nope"}]}`)
		if _, err := ValidateStage2(raw); !errors.Is(err, provider.ErrSchemaValidation) {
			t.Fatalf("expected ErrSchemaValidation for extra field, got %v", err)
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
		out, warns, err := ValidateStage4(raw, validIDs, charters)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(warns) != 0 {
			t.Fatalf("expected 0 warnings, got %v", warns)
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
		if _, warns, err := ValidateStage4(mustJSON(t, s4), nil, charters); err != nil {
			t.Fatalf("unexpected error: %v", err)
		} else if len(warns) != 0 {
			t.Fatalf("expected 0 warnings, got %v", warns)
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
			_, _, err := ValidateStage4(mustJSON(t, s), map[string]struct{}{}, charters)
			if !errors.Is(err, ErrSemanticValidation) || errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("zero-finding %s: expected ErrSemanticValidation, got %v", name, err)
			}
		}
	})

	t.Run("silent drop rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Dismissed = []DismissedItem{} // F-004 silently dropped
		_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("cross-tier overlap rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Concerns[0].SourceFindingIDs = []string{"F-001", "F-002"} // F-001 in findings AND concerns
		_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("within-tier overlap rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Findings = append(s.Findings, sampleAdjudicatedItem("F-001"))
		_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("upheld and dismissed overlap rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Dismissed[0].SourceFindingIDs = []string{"F-001", "F-004"}
		_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("duplicate source_finding_ids within single entry rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Findings[0].SourceFindingIDs = []string{"F-001", "F-001"}
		_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("unknown source_finding_id rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		s.Findings[0].SourceFindingIDs = []string{"F-001", "F-999"}
		_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("empty source_finding_ids rejected", func(t *testing.T) {
		s := sampleStage4Valid(charters)
		emptyItem := sampleAdjudicatedItem()
		emptyItem.SourceFindingIDs = []string{}
		s.Findings = append(s.Findings, emptyItem)
		_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)
	})

	t.Run("observation rejects placeholder failure_scenario", func(t *testing.T) {
		for _, bad := range []string{"n/a", "none", "   ", "TBD"} {
			s := sampleStage4Valid(charters)
			s.Observations[0].FailureScenario = bad
			_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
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
			_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
			if !errors.Is(err, ErrSemanticValidation) || errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("%s: expected ErrSemanticValidation, got %v", name, err)
			}
		}
	})

	t.Run("charter_coverage 1-to-1 set equality and status enum", func(t *testing.T) {
		// Missing charter
		s := sampleStage4Valid(charters)
		s.CoverageAudit.CharterCoverage = s.CoverageAudit.CharterCoverage[:1]
		_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)

		// Duplicate charter
		s = sampleStage4Valid(charters)
		s.CoverageAudit.CharterCoverage = append(s.CoverageAudit.CharterCoverage, s.CoverageAudit.CharterCoverage[0])
		_, _, err = ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)

		// Unknown charter
		s = sampleStage4Valid(charters)
		s.CoverageAudit.CharterCoverage[1].CharterID = "unknown-charter"
		_, _, err = ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)

		// Invalid status enum (rejected by JSON Schema -> ErrSchemaValidation)
		s = sampleStage4Valid(charters)
		s.CoverageAudit.CharterCoverage[0].Status = "bogus"
		_, _, err = ValidateStage4(mustJSON(t, s), validIDs, charters)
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
		_, _, err := ValidateStage4(mustJSON(t, s), manyIDs, charters)
		assertSemanticError(t, err)

		// > 50 blind spots
		s = sampleStage4Valid(charters)
		s.CoverageAudit.BlindSpots = make([]string, 51)
		for i := range s.CoverageAudit.BlindSpots {
			s.CoverageAudit.BlindSpots[i] = "Concrete blind spot item."
		}
		_, _, err = ValidateStage4(mustJSON(t, s), validIDs, charters)
		assertSemanticError(t, err)

		// > 20 recommended followups
		s = sampleStage4Valid(charters)
		s.CoverageAudit.RecommendedFollowups = make([]string, 21)
		for i := range s.CoverageAudit.RecommendedFollowups {
			s.CoverageAudit.RecommendedFollowups[i] = "Concrete followup item."
		}
		_, _, err = ValidateStage4(mustJSON(t, s), validIDs, charters)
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
			if _, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters); !errors.Is(err, provider.ErrSchemaValidation) {
				t.Fatalf("%s: expected ErrSchemaValidation for invalid evidence_basis, got %v", tier, err)
			}

			// Blank verification_hint rejected by schema.
			s = sampleStage4Valid(charters)
			mutate(&s, EvidenceBasisVerifiedSource, "")
			if _, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters); !errors.Is(err, provider.ErrSchemaValidation) {
				t.Fatalf("%s: expected ErrSchemaValidation for empty verification_hint, got %v", tier, err)
			}

			// Placeholder verification_hint rejected semantically.
			for _, bad := range []string{"n/a", "tbd", "   "} {
				s = sampleStage4Valid(charters)
				mutate(&s, EvidenceBasisVerifiedSource, bad)
				if _, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters); !errors.Is(err, ErrSemanticValidation) {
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
		_, _, err := ValidateStage4(mustJSON(t, sDrop), withS3, charters)
		assertSemanticError(t, err)

		// Unknown S3-999 -> rejected.
		sUnknown := sampleStage4Valid(charters)
		sUnknown.Concerns = append(sUnknown.Concerns, sampleAdjudicatedItem("S3-001", "S3-999"))
		_, _, err = ValidateStage4(mustJSON(t, sUnknown), withS3, charters)
		assertSemanticError(t, err)

		// Duplicate S3-001 across tiers -> rejected.
		sDup := sampleStage4Valid(charters)
		sDup.Concerns = append(sDup.Concerns, sampleAdjudicatedItem("S3-001"))
		sDup.Observations = append(sDup.Observations, sampleAdjudicatedItem("S3-001"))
		_, _, err = ValidateStage4(mustJSON(t, sDup), withS3, charters)
		assertSemanticError(t, err)

		// Exact partition including S3-001 -> accepted.
		sOK := sampleStage4Valid(charters)
		sOK.Concerns = append(sOK.Concerns, sampleAdjudicatedItem("S3-001"))
		if _, _, err := ValidateStage4(mustJSON(t, sOK), withS3, charters); err != nil {
			t.Fatalf("expected valid S3-* partition to pass, got %v", err)
		}
	})

	t.Run("title soft truncation, padded write-back, placeholders, control/bidi, and >8KiB across all 3 tiers", func(t *testing.T) {
		tierMutators := map[string]func(*Stage4Output, string){
			"findings":     func(s *Stage4Output, title string) { s.Findings[0].Title = title },
			"concerns":     func(s *Stage4Output, title string) { s.Concerns[0].Title = title },
			"observations": func(s *Stage4Output, title string) { s.Observations[0].Title = title },
		}
		tierGetters := map[string]func(Stage4Output) string{
			"findings":     func(s Stage4Output) string { return s.Findings[0].Title },
			"concerns":     func(s Stage4Output) string { return s.Concerns[0].Title },
			"observations": func(s Stage4Output) string { return s.Observations[0].Title },
		}

		exactASCII := strings.Repeat("a", MaxTitleRunes)
		exactMultibyte := strings.Repeat("é", MaxTitleRunes) // 240 bytes, 120 runes
		overLimit := strings.Repeat("a", MaxTitleRunes+1)
		overMultibyte := strings.Repeat("é", MaxTitleRunes+1)
		padded119 := "   " + strings.Repeat("b", MaxTitleRunes-1) + "   "
		over8KiB := strings.Repeat("x", maxFieldBytes+1)

		for tier, setTitle := range tierMutators {
			getTitle := tierGetters[tier]

			// Exact 120 ASCII runes -> pass with 0 warnings.
			s := sampleStage4Valid(charters)
			setTitle(&s, exactASCII)
			if out, warns, err := ValidateStage4(mustJSON(t, s), validIDs, charters); err != nil {
				t.Fatalf("%s exact %d ASCII runes: unexpected error: %v", tier, MaxTitleRunes, err)
			} else if len(warns) != 0 || getTitle(out) != exactASCII {
				t.Fatalf("%s exact ASCII: warns=%v title=%q", tier, warns, getTitle(out))
			}

			// Exact 120 multibyte UTF-8 runes -> pass with 0 warnings.
			s = sampleStage4Valid(charters)
			setTitle(&s, exactMultibyte)
			if out, warns, err := ValidateStage4(mustJSON(t, s), validIDs, charters); err != nil {
				t.Fatalf("%s exact %d multibyte runes: unexpected error: %v", tier, MaxTitleRunes, err)
			} else if len(warns) != 0 || getTitle(out) != exactMultibyte {
				t.Fatalf("%s exact multibyte: warns=%v title=%q", tier, warns, getTitle(out))
			}

			// Padded "   " + 119 runes -> accepted and written back trimmed (<= 120 runes, 0 warnings).
			s = sampleStage4Valid(charters)
			setTitle(&s, padded119)
			if out, warns, err := ValidateStage4(mustJSON(t, s), validIDs, charters); err != nil {
				t.Fatalf("%s padded 119 runes: unexpected error: %v", tier, err)
			} else if len(warns) != 0 {
				t.Fatalf("%s padded 119 runes: expected 0 warnings, got %v", tier, warns)
			} else if got := getTitle(out); got != strings.Repeat("b", MaxTitleRunes-1) {
				t.Fatalf("%s padded 119 runes: got %q (%d runes), want trimmed 119 runes", tier, got, utf8.RuneCountInString(got))
			}

			// 121 runes (ASCII and multibyte) -> soft-truncated with 1 O(1) warning.
			for _, longTitle := range []string{overLimit, overMultibyte} {
				s = sampleStage4Valid(charters)
				setTitle(&s, longTitle)
				out, warns, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
				if err != nil {
					t.Fatalf("%s over-length title: unexpected error: %v", tier, err)
				}
				got := getTitle(out)
				if !strings.HasSuffix(got, "…") || utf8.RuneCountInString(got) > MaxTitleRunes {
					t.Fatalf("%s over-length title: got %q (%d runes)", tier, got, utf8.RuneCountInString(got))
				}
				if len(warns) != 1 || warns[0] != fmt.Sprintf("truncated 1 Stage 4 title(s) exceeding %d runes", MaxTitleRunes) {
					t.Fatalf("%s over-length title: warns=%v", tier, warns)
				}
			}

			// Empty string -> rejected by JSON Schema (minLength: 1).
			s = sampleStage4Valid(charters)
			setTitle(&s, "")
			if _, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters); !errors.Is(err, provider.ErrSchemaValidation) {
				t.Fatalf("%s empty title: expected ErrSchemaValidation, got %v", tier, err)
			}

			// Blank / placeholder -> rejected semantically.
			for _, bad := range []string{"   ", "n/a", "tbd"} {
				s = sampleStage4Valid(charters)
				setTitle(&s, bad)
				_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
				assertSemanticError(t, err)
			}

			// Newline / CR / NUL / DEL / bidi control chars -> rejected semantically.
			for _, bad := range []string{
				"Valid prefix\n## Injected",
				"Valid prefix\rCarriage",
				"Valid prefix\x00Nul",
				"Valid prefix\x7fDel",
				"a\u202Eb",
			} {
				s = sampleStage4Valid(charters)
				setTitle(&s, bad)
				_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
				assertSemanticError(t, err)
			}

			// > 8 KiB title -> still rejected semantically.
			s = sampleStage4Valid(charters)
			setTitle(&s, over8KiB)
			_, _, err := ValidateStage4(mustJSON(t, s), validIDs, charters)
			assertSemanticError(t, err)
		}

		// 3 over-length titles across ALL 3 tiers -> accepted, all 3 truncated, strictly 1 O(1) warning carrying count 3.
		s3Tiers := sampleStage4Valid(charters)
		s3Tiers.Findings[0].Title = "  Missing nil check on session authentication token handler causes unrecoverable panic when downstream proxy strips bearer headers  "
		s3Tiers.Concerns[0].Title = "Stage 4 adjudicator drops valid security findings when parallel timeout recovery races with repair retry cancellation across all workers!"
		s3Tiers.Observations[0].Title = strings.Repeat("é", MaxTitleRunes+10)
		out3, warns3, err := ValidateStage4(mustJSON(t, s3Tiers), validIDs, charters)
		if err != nil {
			t.Fatalf("3-tier over-length titles: unexpected error: %v", err)
		}
		for label, got := range map[string]string{
			"findings[0]":     out3.Findings[0].Title,
			"concerns[0]":     out3.Concerns[0].Title,
			"observations[0]": out3.Observations[0].Title,
		} {
			if utf8.RuneCountInString(got) > MaxTitleRunes {
				t.Fatalf("%s: expected <= %d runes, got %d (%q)", label, MaxTitleRunes, utf8.RuneCountInString(got), got)
			}
			if !strings.HasSuffix(got, "…") {
				t.Fatalf("%s: expected trailing ellipsis, got %q", label, got)
			}
			if strings.HasPrefix(got, " ") || strings.HasSuffix(got, " ") {
				t.Fatalf("%s: expected no leading/trailing spaces, got %q", label, got)
			}
		}
		wantWarn3 := fmt.Sprintf("truncated 3 Stage 4 title(s) exceeding %d runes", MaxTitleRunes)
		if len(warns3) != 1 || warns3[0] != wantWarn3 {
			t.Fatalf("expected strictly 1 O(1) warning %q, got %v", wantWarn3, warns3)
		}

		// Over-length title PLUS partition error -> returns BOTH non-empty warnings AND ErrSemanticValidation.
		sErr := sampleStage4Valid(charters)
		sErr.Findings[0].Title = strings.Repeat("x", MaxTitleRunes+15)
		sErr.Dismissed = []DismissedItem{} // drops F-004 -> partition error
		_, warnsErr, err := ValidateStage4(mustJSON(t, sErr), validIDs, charters)
		assertSemanticError(t, err)
		wantWarn1 := fmt.Sprintf("truncated 1 Stage 4 title(s) exceeding %d runes", MaxTitleRunes)
		if len(warnsErr) != 1 || warnsErr[0] != wantWarn1 {
			t.Fatalf("expected error-path warning %q alongside partition error, got %v", wantWarn1, warnsErr)
		}
	})

	t.Run("unanswered_task_questions validation and single-line sanitization", func(t *testing.T) {
		// Omitted -> valid.
		sOmit := sampleStage4Valid(charters)
		sOmit.CoverageAudit.UnansweredTaskQuestions = nil
		outOmit, _, err := ValidateStage4(mustJSON(t, sOmit), validIDs, charters)
		if err != nil {
			t.Fatalf("omitted unanswered_task_questions failed: %v", err)
		}
		if len(outOmit.CoverageAudit.UnansweredTaskQuestions) != 0 {
			t.Fatalf("expected 0 unanswered_task_questions, got %v", outOmit.CoverageAudit.UnansweredTaskQuestions)
		}

		// Populated -> valid.
		sPop := sampleStage4Valid(charters)
		sPop.CoverageAudit.UnansweredTaskQuestions = []string{"Was the census re-pin verified against production telemetry?"}
		outPop, _, err := ValidateStage4(mustJSON(t, sPop), validIDs, charters)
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
		outMulti, _, err := ValidateStage4(mustJSON(t, sMulti), validIDs, charters)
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
			_, _, err := ValidateStage4(mustJSON(t, sBad), validIDs, charters)
			assertSemanticError(t, err)
		}

		// Count > 20 -> rejected (schema maxItems: 20).
		sOver := sampleStage4Valid(charters)
		sOver.CoverageAudit.UnansweredTaskQuestions = make([]string, 21)
		for i := range sOver.CoverageAudit.UnansweredTaskQuestions {
			sOver.CoverageAudit.UnansweredTaskQuestions[i] = fmt.Sprintf("Unanswered question %d?", i+1)
		}
		if _, _, err := ValidateStage4(mustJSON(t, sOver), validIDs, charters); !errors.Is(err, provider.ErrSchemaValidation) {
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
	for _, bad := range []string{
		"bad\u0085title",
		"bad\u009btitle",
		"bad\u2028title",
		"bad\u202etitle",
		strings.Repeat("\u200b", 5),
		strings.Repeat("\u200b", 130),
		strings.Repeat("\u200b", MaxTitleRunes-1) + "abc",
	} {
		if _, _, err := normalizeAndValidateTitle("stage4", "findings[0].title", bad); !errors.Is(err, ErrSemanticValidation) {
			t.Fatalf("expected ErrSemanticValidation for %q, got %v", bad, err)
		}
	}
	if got := SanitizeSingleLineRunes("a\u0085b\u009bc\u2028d\u202ee", 40); got != "a b c d e" {
		t.Fatalf("SanitizeSingleLineRunes(C1/bidi) = %q, want %q", got, "a b c d e")
	}
}

func TestTruncateTitleWordBoundary(t *testing.T) {
	input128 := "Missing nil check on session authentication token handler causes unrecoverable panic when downstream proxy strips bearer headers"
	if got := utf8.RuneCountInString(input128); got != 128 {
		t.Fatalf("fixture input128 rune count = %d, want 128", got)
	}
	want128 := "Missing nil check on session authentication token handler causes unrecoverable panic when downstream proxy strips…"

	input137 := "Stage 4 adjudicator drops valid security findings when parallel timeout recovery races with repair retry cancellation across all workers!"
	if got := utf8.RuneCountInString(input137); got != 137 {
		t.Fatalf("fixture input137 rune count = %d, want 137", got)
	}
	want137 := "Stage 4 adjudicator drops valid security findings when parallel timeout recovery races with repair retry cancellation…"

	tests := []struct {
		name      string
		in        string
		maxRunes  int
		wantOut   string
		wantTrunc bool
	}{
		{
			name:      "exact 120 ASCII runes unchanged",
			in:        strings.Repeat("a", MaxTitleRunes),
			maxRunes:  MaxTitleRunes,
			wantOut:   strings.Repeat("a", MaxTitleRunes),
			wantTrunc: false,
		},
		{
			name:      "128-rune ASCII word-boundary cut",
			in:        input128,
			maxRunes:  MaxTitleRunes,
			wantOut:   want128,
			wantTrunc: true,
		},
		{
			name:      "137-rune ASCII word-boundary cut",
			in:        input137,
			maxRunes:  MaxTitleRunes,
			wantOut:   want137,
			wantTrunc: true,
		},
		{
			name:      "padded 119 runes trimmed without truncation",
			in:        "   " + strings.Repeat("b", MaxTitleRunes-1) + "   ",
			maxRunes:  MaxTitleRunes,
			wantOut:   strings.Repeat("b", MaxTitleRunes-1),
			wantTrunc: false,
		},
		{
			name:      "121+ multibyte accented runes without spaces hard-cut",
			in:        strings.Repeat("é", MaxTitleRunes+5),
			maxRunes:  MaxTitleRunes,
			wantOut:   strings.Repeat("é", MaxTitleRunes-1) + "…",
			wantTrunc: true,
		},
		{
			name:      "121+ CJK without spaces hard-cut",
			in:        strings.Repeat("界", MaxTitleRunes+5),
			maxRunes:  MaxTitleRunes,
			wantOut:   strings.Repeat("界", MaxTitleRunes-1) + "…",
			wantTrunc: true,
		},
		{
			name:      "121+ CJK with space at >= maxRunes/2 word-boundary cut",
			in:        strings.Repeat("界", 100) + " " + strings.Repeat("測", 30),
			maxRunes:  MaxTitleRunes,
			wantOut:   strings.Repeat("界", 100) + "…",
			wantTrunc: true,
		},
		{
			name:      "combining mark Mn at cut boundary dropped before ellipsis",
			in:        strings.Repeat("a", MaxTitleRunes-3) + "e\u0301" + "zzz",
			maxRunes:  MaxTitleRunes,
			wantOut:   strings.Repeat("a", MaxTitleRunes-3) + "e…",
			wantTrunc: true,
		},
		{
			name:      "ZWJ Cf at cut boundary dropped before ellipsis",
			in:        strings.Repeat("a", MaxTitleRunes-3) + "x\u200d" + "zzz",
			maxRunes:  MaxTitleRunes,
			wantOut:   strings.Repeat("a", MaxTitleRunes-3) + "x…",
			wantTrunc: true,
		},
		{
			name:      "trailing comma cleaned before ellipsis",
			in:        strings.Repeat("a", 100) + ", " + strings.Repeat("b", 30),
			maxRunes:  MaxTitleRunes,
			wantOut:   strings.Repeat("a", 100) + "…",
			wantTrunc: true,
		},
		{
			name:      "trailing semicolon cleaned before ellipsis",
			in:        strings.Repeat("a", 100) + "; " + strings.Repeat("b", 30),
			maxRunes:  MaxTitleRunes,
			wantOut:   strings.Repeat("a", 100) + "…",
			wantTrunc: true,
		},
		{
			name:      "trailing colon cleaned before ellipsis",
			in:        strings.Repeat("a", 100) + ": " + strings.Repeat("b", 30),
			maxRunes:  MaxTitleRunes,
			wantOut:   strings.Repeat("a", 100) + "…",
			wantTrunc: true,
		},
		{
			name:      "trailing hyphen cleaned before ellipsis",
			in:        strings.Repeat("a", 100) + " - " + strings.Repeat("b", 30),
			maxRunes:  MaxTitleRunes,
			wantOut:   strings.Repeat("a", 100) + "…",
			wantTrunc: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, trunc := truncateTitleWordBoundary(tc.in, tc.maxRunes)
			if trunc != tc.wantTrunc {
				t.Fatalf("truncated = %v, want %v (out=%q)", trunc, tc.wantTrunc, got)
			}
			if got != tc.wantOut {
				t.Fatalf("out = %q (%d runes), want %q (%d runes)",
					got, utf8.RuneCountInString(got), tc.wantOut, utf8.RuneCountInString(tc.wantOut))
			}
			if !utf8.ValidString(got) {
				t.Fatalf("output is not valid UTF-8: %q", got)
			}
			if utf8.RuneCountInString(got) > tc.maxRunes {
				t.Fatalf("output rune count %d exceeds %d", utf8.RuneCountInString(got), tc.maxRunes)
			}
		})
	}
}

func FuzzTruncateTitleWordBoundary(f *testing.F) {
	f.Add("")
	f.Add("   ")
	f.Add("short title")
	f.Add(strings.Repeat("a", MaxTitleRunes))
	f.Add("   " + strings.Repeat("a", MaxTitleRunes-1) + "   ")
	f.Add(strings.Repeat("word ", 40))
	f.Add(strings.Repeat("é", MaxTitleRunes+10))
	f.Add(strings.Repeat("界", MaxTitleRunes+10))
	f.Add(strings.Repeat("a", MaxTitleRunes-3) + "e\u0301zzz")
	f.Add(strings.Repeat("a", MaxTitleRunes-3) + "x\u200dzzz")
	f.Add(strings.Repeat("-", MaxTitleRunes+10))
	f.Add(strings.Repeat("\u200b", 5))
	f.Add(strings.Repeat("\u200b", MaxTitleRunes+10))
	f.Add(strings.Repeat("\u200b", MaxTitleRunes-1) + "abc")

	f.Fuzz(func(t *testing.T, s string) {
		if !utf8.ValidString(s) {
			return
		}
		trimmed := strings.Trim(s, " ")
		out, truncated := truncateTitleWordBoundary(s, MaxTitleRunes)
		if !utf8.ValidString(out) {
			t.Fatalf("invalid UTF-8 output for input %q: %q", s, out)
		}
		if gotRunes := utf8.RuneCountInString(out); gotRunes > MaxTitleRunes {
			t.Fatalf("output exceeds %d runes (%d): %q", MaxTitleRunes, gotRunes, out)
		}
		if strings.TrimSpace(trimmed) != "" && strings.TrimSpace(out) == "" {
			t.Fatalf("non-blank input %q produced blank output %q", s, out)
		}
		if utf8.RuneCountInString(trimmed) <= MaxTitleRunes {
			if truncated {
				t.Fatalf("short input %q unexpectedly reported truncated=true", s)
			}
			if out != trimmed {
				t.Fatalf("short input %q: out=%q, want %q", s, out, trimmed)
			}
		} else {
			if !truncated {
				t.Fatalf("long input %q unexpectedly reported truncated=false", s)
			}
			if !strings.HasSuffix(out, "…") {
				t.Fatalf("truncated output %q missing ellipsis", out)
			}
			prefix := strings.TrimSuffix(out, "…")
			if !strings.HasPrefix(trimmed, prefix) {
				t.Fatalf("trimmed input %q does not have prefix %q", trimmed, prefix)
			}
		}

		// Also verify normalizeAndValidateTitle invariants: accepted titles always
		// contain at least one visible rune (before '…' if truncated).
		if norm, normTrunc, err := normalizeAndValidateTitle("stage4", "findings[0].title", s); err == nil {
			if !utf8.ValidString(norm) || utf8.RuneCountInString(norm) > MaxTitleRunes {
				t.Fatalf("normalizeAndValidateTitle(%q) returned invalid/overlong %q", s, norm)
			}
			if !hasVisibleTitleRune(norm) {
				t.Fatalf("normalizeAndValidateTitle(%q) accepted invisible title %q", s, norm)
			}
			if normTrunc && (!strings.HasSuffix(norm, "…") || !hasVisibleTitleRune(strings.TrimSuffix(norm, "…"))) {
				t.Fatalf("normalizeAndValidateTitle(%q) accepted invisible truncated prefix %q", s, norm)
			}
		}
	})
}

func TestValidateStage4AllowMissing(t *testing.T) {
	validIDs := map[string]struct{}{
		"F-001": {},
		"F-002": {},
	}
	charters := []string{"security-abuse"}

	t.Run("schema-valid draft missing F-002 returns sanitized draft and missingIDs", func(t *testing.T) {
		longTitle := strings.Repeat("word ", 40) // > 120 runes, triggers title truncation warning
		raw := mustJSON(t, Stage4Output{
			Findings: []AdjudicatedItem{{
				Title:                 longTitle,
				Finding:               "Missing auth check",
				Location:              "api.go:10",
				Severity:              SeverityHigh,
				Category:              "security",
				Evidence:              "api.go:10 skips auth middleware.",
				FailureScenario:       "Unauthenticated caller hits admin endpoint.",
				Impact:                "Privilege escalation.",
				Recommendation:        "Require auth middleware.",
				Confidence:            ConfidenceHigh,
				EvidenceBasis:         EvidenceBasisVerifiedSource,
				VerificationHint:      "Inspect api.go:10.",
				SourceFindingIDs:      []string{"F-001"},
				AdjudicationRationale: "Directly verified in staged diff.",
			}},
			Concerns:     []AdjudicatedItem{},
			Observations: []AdjudicatedItem{},
			Dismissed:    []DismissedItem{},
			CoverageAudit: CoverageAudit{
				OverallAssessment: "Reviewed api.go.",
				CharterCoverage: []CharterCoverage{{
					CharterID: "security-abuse",
					Status:    CoverageCovered,
					Notes:     "Checked auth paths.",
				}},
				BlindSpots:              []string{},
				RecommendedFollowups:    []string{},
				UnansweredTaskQuestions: []string{"Line 1\nLine 2"},
			},
		})

		out, warns, missingIDs, err := validateStage4Draft(raw, validIDs, charters)
		if err != nil {
			t.Fatalf("validateStage4Draft returned unexpected error: %v", err)
		}
		if len(missingIDs) != 1 || missingIDs[0] != "F-002" {
			t.Fatalf("missingIDs = %v, want [F-002]", missingIDs)
		}
		if len(warns) == 0 {
			t.Fatalf("expected title truncation warning to be returned")
		}
		if utf8.RuneCountInString(out.Findings[0].Title) > MaxTitleRunes {
			t.Fatalf("expected sanitized title <= %d runes, got %d", MaxTitleRunes, utf8.RuneCountInString(out.Findings[0].Title))
		}
		if out.CoverageAudit.UnansweredTaskQuestions[0] != "Line 1 Line 2" {
			t.Fatalf("expected sanitized single-line UnansweredTaskQuestions, got %q", out.CoverageAudit.UnansweredTaskQuestions[0])
		}

		// ValidateStage4 must still reject missingIDs with ErrSemanticValidation.
		_, _, strictErr := ValidateStage4(raw, validIDs, charters)
		assertSemanticError(t, strictErr)
	})

	t.Run("fabricated source_finding_ids returns immediate error", func(t *testing.T) {
		raw := mustJSON(t, Stage4Output{
			Findings: []AdjudicatedItem{{
				Title:                 "Fabricated ref",
				Finding:               "Fabricated finding",
				Location:              "api.go:10",
				Severity:              SeverityHigh,
				Category:              "security",
				Evidence:              "api.go:10",
				FailureScenario:       "Crash.",
				Impact:                "Downtime.",
				Recommendation:        "Fix it.",
				Confidence:            ConfidenceHigh,
				EvidenceBasis:         EvidenceBasisVerifiedSource,
				VerificationHint:      "Inspect api.go:10.",
				SourceFindingIDs:      []string{"F-999"},
				AdjudicationRationale: "Claimed.",
			}},
			Concerns:     []AdjudicatedItem{},
			Observations: []AdjudicatedItem{},
			Dismissed:    []DismissedItem{},
			CoverageAudit: CoverageAudit{
				OverallAssessment: "Reviewed.",
				CharterCoverage: []CharterCoverage{{
					CharterID: "security-abuse",
					Status:    CoverageCovered,
					Notes:     "Checked.",
				}},
				BlindSpots:           []string{},
				RecommendedFollowups: []string{},
			},
		})
		_, _, missingIDs, err := validateStage4Draft(raw, validIDs, charters)
		if err == nil {
			t.Fatalf("expected error for fabricated F-999, got nil (missingIDs=%v)", missingIDs)
		}
		assertSemanticError(t, err)
	})

	t.Run("malformed JSON returns immediate error", func(t *testing.T) {
		_, _, missingIDs, err := validateStage4Draft([]byte(`{"findings": [`), validIDs, charters)
		if err == nil {
			t.Fatalf("expected error for malformed JSON, got nil (missingIDs=%v)", missingIDs)
		}
	})
}
