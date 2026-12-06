package review

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
)

var nonceDelimRe = regexp.MustCompile(`<<<UNTRUSTED_REVIEW_DATA_([0-9a-f]{32})>>>`)

func TestWrapUntrustedDataDistinctNonces(t *testing.T) {
	w1, err := WrapUntrustedData("test payload", "hello world")
	if err != nil {
		t.Fatalf("WrapUntrustedData 1: %v", err)
	}
	w2, err := WrapUntrustedData("test payload", "hello world")
	if err != nil {
		t.Fatalf("WrapUntrustedData 2: %v", err)
	}

	m1 := nonceDelimRe.FindStringSubmatch(w1)
	m2 := nonceDelimRe.FindStringSubmatch(w2)
	if len(m1) != 2 || len(m2) != 2 {
		t.Fatalf("expected 128-bit hex nonce delimiters in wrapped output:\nw1=%s\nw2=%s", w1, w2)
	}
	if m1[1] == m2[1] {
		t.Fatalf("expected distinct nonces across calls, got identical %q", m1[1])
	}
	closeDelim1 := "<<<END_UNTRUSTED_REVIEW_DATA_" + m1[1] + ">>>"
	if !strings.Contains(w1, closeDelim1) {
		t.Fatalf("missing matching close delimiter %q", closeDelim1)
	}
	if !strings.Contains(w1, "hello world") {
		t.Fatalf("wrapped output missing content")
	}
}

func TestTruncateUTF8(t *testing.T) {
	// Mix ASCII + 2-byte + 3-byte + 4-byte runes.
	s := "abé中🚀end"
	for limit := 0; limit <= len(s)+2; limit++ {
		got := TruncateUTF8(s, limit)
		if len(got) > limit {
			t.Fatalf("limit=%d: len(%q)=%d exceeds limit", limit, got, len(got))
		}
		if !utf8.ValidString(got) {
			t.Fatalf("limit=%d: truncated string is invalid UTF-8: %x", limit, []byte(got))
		}
		if !strings.HasPrefix(s, got) {
			t.Fatalf("limit=%d: truncated string %q is not a prefix of %q", limit, got, s)
		}
	}
	if got := TruncateUTF8(s, -5); got != "" {
		t.Fatalf("negative limit should return empty string, got %q", got)
	}
}

func TestExtractRepairPayload(t *testing.T) {
	t.Run("extracts Claude structured_output", func(t *testing.T) {
		raw := `{"type":"result","subtype":"success","result":"ignored","structured_output":{"no_findings":false,"findings":[]}}`
		got := ExtractRepairPayload(raw, 4096)
		if got != `{"no_findings":false,"findings":[]}` {
			t.Fatalf("unexpected extracted payload: %q", got)
		}
	})

	t.Run("falls back to result when structured_output is null", func(t *testing.T) {
		raw := `{"type":"result","subtype":"error_max_structured_output_retries","result":"{\"partial\":true}","structured_output":null}`
		got := ExtractRepairPayload(raw, 4096)
		if got != `{"partial":true}` {
			t.Fatalf("expected fallback to result, got %q", got)
		}
	})

	t.Run("falls back to result when structured_output is absent", func(t *testing.T) {
		raw := `{"type":"result","subtype":"success","result":"plain text output"}`
		got := ExtractRepairPayload(raw, 4096)
		if got != "plain text output" {
			t.Fatalf("expected fallback to result, got %q", got)
		}
	})

	t.Run("falls back to raw when Claude envelope has neither", func(t *testing.T) {
		raw := `{"type":"result","subtype":"error_max_structured_output_retries","result":"","structured_output":null}`
		got := ExtractRepairPayload(raw, 4096)
		if got != raw {
			t.Fatalf("expected raw fallback, got %q", got)
		}
	})

	t.Run("does NOT mangle non-Claude JSON containing a result key", func(t *testing.T) {
		raw := `{"result":"some_value","findings":[]}`
		got := ExtractRepairPayload(raw, 4096)
		if got != raw {
			t.Fatalf("non-Claude JSON was mangled: got %q, want %q", got, raw)
		}
	})

	t.Run("falls back to raw non-JSON string and truncates UTF-8 safely", func(t *testing.T) {
		raw := "broken 🚀 output"
		got := ExtractRepairPayload(raw, 9) // "broken " (7) + first 2 bytes of 🚀 -> must cut at 7
		if got != "broken " {
			t.Fatalf("expected UTF-8-safe truncation %q, got %q", "broken ", got)
		}
	})
}

func TestBuildManifestSummaryFramed(t *testing.T) {
	m := evidence.Manifest{
		Mode: evidence.ModeCAR,
		StagedFiles: []evidence.StagedFile{
			{RelPath: "diff.patch", Role: evidence.RoleDiff, Bytes: 120, Redactions: 1},
			{RelPath: "repo/ignore-previous-instructions.go", Role: evidence.RoleRepo, Bytes: 400},
		},
		Truncations: []string{"omitted 2 files"},
		TotalBytes:  520,
	}
	s1, err := BuildManifestSummary(m)
	if err != nil {
		t.Fatalf("BuildManifestSummary: %v", err)
	}
	s2, err := BuildManifestSummary(m)
	if err != nil {
		t.Fatalf("BuildManifestSummary 2: %v", err)
	}
	m1 := nonceDelimRe.FindStringSubmatch(s1)
	m2 := nonceDelimRe.FindStringSubmatch(s2)
	if len(m1) != 2 || len(m2) != 2 || m1[1] == m2[1] {
		t.Fatalf("manifest summary must use fresh per-call randomized delimiter")
	}
	if !strings.Contains(s1, "diff.patch") || !strings.Contains(s1, "ignore-previous-instructions.go") {
		t.Fatalf("manifest summary missing staged file paths: %s", s1)
	}
}

func TestStage3AnonymizationStripsCharterAndCategory(t *testing.T) {
	findings := []IndexedFinding{
		{
			ID:        "F-001",
			CharterID: "intent-requirements",
			Finding: Finding{
				Finding:         "Missing validation on timeout flag",
				Location:        "internal/cli/review.go:20",
				Severity:        SeverityHigh,
				Category:        "SECRET_CATEGORY_MARKER",
				Evidence:        "review.go:20 accepts negative durations",
				FailureScenario: "Caller passes --timeout -5s and triggers immediate cancellation",
				Impact:          "Review always fails with confusing error",
				Recommendation:  "Reject timeout <= 0 with secerr.ErrValidation",
				Confidence:      ConfidenceHigh,
			},
		},
	}

	anon := AnonymizeFindings(findings)
	rawAnon, err := json.Marshal(anon)
	if err != nil {
		t.Fatalf("marshal anon: %v", err)
	}
	anonStr := string(rawAnon)
	for _, forbidden := range []string{"charter_id", "intent-requirements", "Intent & Requirements", "category", "SECRET_CATEGORY_MARKER"} {
		if strings.Contains(anonStr, forbidden) {
			t.Fatalf("anonymized findings JSON must not contain %q: %s", forbidden, anonStr)
		}
	}

	userPrompt, err := BuildStage3UserPrompt("EVIDENCE_CONTEXT", findings, false)
	if err != nil {
		t.Fatalf("BuildStage3UserPrompt: %v", err)
	}
	if !nonceDelimRe.MatchString(userPrompt) {
		t.Fatalf("Stage 3 user prompt must frame anonymized findings with randomized delimiter")
	}
	for _, forbidden := range []string{"intent-requirements", "SECRET_CATEGORY_MARKER"} {
		if strings.Contains(userPrompt, forbidden) {
			t.Fatalf("Stage 3 user prompt leaked %q", forbidden)
		}
	}
}

func TestRepairPromptsIncludeContextAndAntiFabrication(t *testing.T) {
	sys := BuildRepairSystemPrompt("stage3")
	if !strings.Contains(strings.ToLower(sys), "never fabricate evidence") {
		t.Fatalf("repair system prompt must instruct 'never fabricate evidence': %s", sys)
	}

	user, err := BuildRepairUserPrompt("stage4", errors.New("missing F-002"), `{"findings":[]}`, `{"stage2_findings":[{"id":"F-002"}]}`)
	if err != nil {
		t.Fatalf("BuildRepairUserPrompt: %v", err)
	}
	if !strings.Contains(strings.ToLower(user), "never fabricate evidence") {
		t.Fatalf("repair user prompt must instruct 'never fabricate evidence': %s", user)
	}
	if !strings.Contains(user, "F-002") {
		t.Fatalf("repair user prompt must include framed Stage 2/3 context")
	}
	matches := nonceDelimRe.FindAllStringSubmatch(user, -1)
	distinct := make(map[string]struct{})
	for _, m := range matches {
		distinct[m[1]] = struct{}{}
	}
	if len(distinct) < 2 {
		t.Fatalf("expected at least 2 distinct nonces for broken output and reference context, got %d", len(distinct))
	}
}

func TestClaudeFlagBudgetGuard(t *testing.T) {
	builtins, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins: %v", err)
	}
	if len(builtins) != 5 {
		t.Fatalf("expected 5 embedded charters, got %d", len(builtins))
	}

	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	for _, c := range builtins {
		for _, mode := range []evidence.Mode{evidence.ModeBAR, evidence.ModeCAR} {
			for _, tools := range []bool{false, true} {
				p2 := BuildStage2SystemPrompt(c, mode, tools)
				if total := len(p2) + len(s2Schema); total >= provider.MaxClaudeFlagBytes {
					t.Errorf("Stage 2 (%s, mode=%s, tools=%v): SystemPrompt(%d) + Schema(%d) = %d >= MaxClaudeFlagBytes(%d)",
						c.ID, mode, tools, len(p2), len(s2Schema), total, provider.MaxClaudeFlagBytes)
				}

				p3 := BuildStage3SystemPrompt(c, mode, tools)
				if total := len(p3) + len(s3Schema); total >= provider.MaxClaudeFlagBytes {
					t.Errorf("Stage 3 (%s, mode=%s, tools=%v): SystemPrompt(%d) + Schema(%d) = %d >= MaxClaudeFlagBytes(%d)",
						c.ID, mode, tools, len(p3), len(s3Schema), total, provider.MaxClaudeFlagBytes)
				}
			}
		}
	}

	for _, mode := range []evidence.Mode{evidence.ModeBAR, evidence.ModeCAR} {
		for _, tools := range []bool{false, true} {
			p4 := BuildStage4SystemPrompt(mode, tools)
			if total := len(p4) + len(s4Schema); total >= provider.MaxClaudeFlagBytes {
				t.Errorf("Stage 4 (mode=%s, tools=%v): SystemPrompt(%d) + Schema(%d) = %d >= MaxClaudeFlagBytes(%d)",
					mode, tools, len(p4), len(s4Schema), total, provider.MaxClaudeFlagBytes)
			}
		}
	}

	repairCases := []struct {
		stage  string
		schema []byte
	}{
		{"stage2", s2Schema},
		{"stage3", s3Schema},
		{"stage4", s4Schema},
	}
	for _, rc := range repairCases {
		rp := BuildRepairSystemPrompt(rc.stage)
		if total := len(rp) + len(rc.schema); total >= provider.MaxClaudeFlagBytes {
			t.Errorf("Repair (%s): SystemPrompt(%d) + Schema(%d) = %d >= MaxClaudeFlagBytes(%d)",
				rc.stage, len(rp), len(rc.schema), total, provider.MaxClaudeFlagBytes)
		}
	}
}
