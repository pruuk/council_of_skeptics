package review

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func testCharters(t *testing.T, ids ...string) []charter.Charter {
	t.Helper()
	builtins, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins: %v", err)
	}
	if len(ids) == 0 {
		return builtins[:3]
	}
	selected, err := charter.Select(builtins, string(evidence.ModeCAR), ids)
	if err != nil {
		t.Fatalf("Select(%v): %v", ids, err)
	}
	return selected
}

func stageBARWorkspace(t *testing.T) *evidence.StagedWorkspace {
	t.Helper()
	dir := t.TempDir()
	target := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(target, []byte("# Design Spec\n\nAll endpoints require authentication.\n"), 0o600); err != nil {
		t.Fatalf("write spec.md: %v", err)
	}
	ws, err := evidence.Stage(context.Background(), evidence.StageRequest{
		Mode:    evidence.ModeBAR,
		Targets: []string{target},
		Task:    "Review the spec for security and requirements gaps.",
	})
	if err != nil {
		t.Fatalf("evidence.Stage(BAR): %v", err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	return ws
}

func stageCARWorkspace(t *testing.T, caps evidence.Caps, extraFiles map[string]string) *evidence.StagedWorkspace {
	t.Helper()
	repo := t.TempDir()
	mainFile := filepath.Join(repo, "main.go")
	if err := os.WriteFile(mainFile, []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	for rel, content := range extraFiles {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	ws, err := evidence.Stage(context.Background(), evidence.StageRequest{
		Mode:     evidence.ModeCAR,
		RepoRoot: repo,
		Targets:  []string{mainFile},
		Task:     "Review the code for correctness.",
		Caps:     caps,
	})
	if err != nil {
		t.Fatalf("evidence.Stage(CAR): %v", err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	return ws
}

func charterIDFromSystemPrompt(sys string) string {
	re := regexp.MustCompile(`Charter: [^\n]+\(([a-z0-9-]+)\)`)
	m := re.FindStringSubmatch(sys)
	if len(m) == 2 {
		return m[1]
	}
	return ""
}

func isRepairPrompt(sys string) bool {
	return strings.Contains(sys, "You are repairing a malformed")
}

func mustJSONString(t *testing.T, v any) string {
	t.Helper()
	return string(mustJSON(t, v))
}

func makeValidFinding(title, loc string, sev Severity, conf Confidence, cat string) Finding {
	return Finding{
		Finding:          title,
		Location:         loc,
		Severity:         sev,
		Category:         cat,
		Evidence:         fmt.Sprintf("Observed concrete defect at %s in staged artifact.", loc),
		FailureScenario:  fmt.Sprintf("Under load at %s, invalid state causes silent data corruption.", loc),
		Impact:           "Users experience silent corruption and failed audit checks.",
		Recommendation:   "Validate input strictly and fail closed before persisting.",
		Confidence:       conf,
		EvidenceBasis:    EvidenceBasisVerifiedSource,
		VerificationHint: fmt.Sprintf("Inspect %s in the staged artifact to verify the boundary check.", loc),
	}
}

func makeAdjudicatedItem(title, loc string, sev Severity, conf Confidence, sources []string) AdjudicatedItem {
	return AdjudicatedItem{
		Title:                 title,
		Finding:               title,
		Location:              loc,
		Severity:              sev,
		Category:              "correctness",
		Evidence:              fmt.Sprintf("Verified evidence at %s.", loc),
		FailureScenario:       fmt.Sprintf("Failure triggers at %s when malformed input arrives.", loc),
		Impact:                "Service returns incorrect results.",
		Recommendation:        "Enforce explicit validation guard.",
		Confidence:            conf,
		EvidenceBasis:         EvidenceBasisVerifiedSource,
		VerificationHint:      fmt.Sprintf("Inspect %s to confirm the validation guard.", loc),
		SourceFindingIDs:      sources,
		AdjudicationRationale: "Upheld based on direct evidence in staged target.",
	}
}

func makeCoverageAudit(charters []string, statusOverrides map[string]CoverageStatus) CoverageAudit {
	cc := make([]CharterCoverage, 0, len(charters))
	for _, id := range charters {
		st := CoverageCovered
		if ov, ok := statusOverrides[id]; ok {
			st = ov
		}
		cc = append(cc, CharterCoverage{
			CharterID: id,
			Status:    st,
			Notes:     "Charter completed inspection of staged artifacts.",
		})
	}
	return CoverageAudit{
		OverallAssessment:    "All selected charters were audited against staged evidence.",
		CharterCoverage:      cc,
		BlindSpots:           []string{"Runtime load behavior was not benchmarked."},
		RecommendedFollowups: []string{"Add integration benchmark under load."},
	}
}

func extractAllNonces(text string) []string {
	re := regexp.MustCompile(`(?m)^<<<UNTRUSTED_(?:EVIDENCE|REVIEW_DATA)_([0-9a-f]{32})>>>$`)
	matches := re.FindAllStringSubmatch(text, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) == 2 {
			out = append(out, m[1])
		}
	}
	return out
}

func TestRun_InputGuards(t *testing.T) {
	ws := stageBARWorkspace(t)
	prov := provider.NewMockProvider(provider.MockConfig{})
	charters := testCharters(t, "intent-requirements", "ruleset-compliance")

	dupCharters := []charter.Charter{charters[0], charters[0]}

	tests := []struct {
		name string
		req  Request
	}{
		{
			name: "nil workspace",
			req: Request{
				Mode:     evidence.ModeBAR,
				Provider: prov,
				Charters: charters,
			},
		},
		{
			name: "nil provider",
			req: Request{
				Mode:      evidence.ModeBAR,
				Workspace: ws,
				Charters:  charters,
			},
		},
		{
			name: "empty charters",
			req: Request{
				Mode:      evidence.ModeBAR,
				Workspace: ws,
				Provider:  prov,
				Charters:  nil,
			},
		},
		{
			name: "duplicate charter IDs",
			req: Request{
				Mode:      evidence.ModeBAR,
				Workspace: ws,
				Provider:  prov,
				Charters:  dupCharters,
			},
		},
		{
			name: "invalid mode",
			req: Request{
				Mode:      evidence.Mode("invalid"),
				Workspace: ws,
				Provider:  prov,
				Charters:  charters,
			},
		},
		{
			name: "negative max concurrency",
			req: Request{
				Mode:           evidence.ModeBAR,
				Workspace:      ws,
				Provider:       prov,
				Charters:       charters,
				MaxConcurrency: -1,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Run(context.Background(), tc.req)
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("expected secerr.ErrValidation, got %v", err)
			}
		})
	}

	// Verify Stderr == nil defaults to io.Discard without panic.
	t.Run("nil stderr does not panic", func(t *testing.T) {
		single := testCharters(t, "intent-requirements")
		mockProv := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, Stage2Schema()):
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Verified all sections of spec.md; no defects found.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, Stage4Schema()):
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema call")
				}
			},
		})
		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  mockProv,
			Charters:  single,
			Stderr:    nil,
		})
		if err != nil {
			t.Fatalf("Run with nil Stderr failed: %v", err)
		}
		if len(res.Charters) != 1 || res.Charters[0] != "intent-requirements" {
			t.Fatalf("unexpected charters: %v", res.Charters)
		}
	})
}

func TestRun_FullPipeline_BARAndCAR_DeterministicNormalization(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	t.Run("BAR inline mode", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "ruleset-compliance")
		var stderr bytes.Buffer
		var stage2Calls, stage3Calls, stage4Calls atomic.Int32

		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: false,
			Model:                 "mock-v1",
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				if req.ToolPolicy != provider.ToolPolicyNone {
					return "", fmt.Errorf("BAR mode must use ToolPolicyNone, got %s", req.ToolPolicy)
				}
				if req.WorkspaceDir != ws.Dir {
					return "", fmt.Errorf("WorkspaceDir = %q, want %q", req.WorkspaceDir, ws.Dir)
				}
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					stage2Calls.Add(1)
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == "intent-requirements" {
						return mustJSONString(t, Stage2Output{
							NoFindings: false,
							Findings: []Finding{
								makeValidFinding("Low severity spec ambiguity", "spec.md:10", SeverityLow, ConfidenceMedium, "requirements"),
								makeValidFinding("Critical auth bypass in spec", "spec.md:3", SeverityCritical, ConfidenceHigh, "security"),
							},
						}), nil
					}
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("High missing rate limit", "spec.md:7", SeverityHigh, ConfidenceHigh, "rules"),
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					stage3Calls.Add(1)
					return mustJSONString(t, Stage3Output{
						Challenges: []Challenge{
							{
								TargetFindingID:   "F-001",
								Stance:            StanceSupport,
								Argument:          "Confirmed critical auth gap in spec.md:3.",
								Evidence:          "spec.md:3 omits token validation requirements.",
								RelatedFindingIDs: []string{},
							},
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					stage4Calls.Add(1)
					// Intentionally return items out of canonical sort order to test NormalizeResult.
					return mustJSONString(t, Stage4Output{
						Findings: []AdjudicatedItem{
							makeAdjudicatedItem("High missing rate limit", "spec.md:7", SeverityHigh, ConfidenceHigh, []string{"F-002"}),
							makeAdjudicatedItem("Critical auth bypass in spec", "spec.md:3", SeverityCritical, ConfidenceHigh, []string{"F-001"}),
						},
						Concerns: []AdjudicatedItem{},
						Observations: []AdjudicatedItem{
							{
								Title:                 "Low severity spec ambiguity",
								Finding:               "Low severity spec ambiguity",
								Location:              "spec.md:10",
								Severity:              SeverityLow,
								Category:              "requirements",
								Evidence:              "spec.md:10 phrasing is ambiguous.",
								FailureScenario:       "",
								Impact:                "Implementers may interpret wording differently.",
								Recommendation:        "Clarify wording.",
								Confidence:            ConfidenceMedium,
								EvidenceBasis:         EvidenceBasisVerifiedSource,
								VerificationHint:      "Inspect spec.md:10 wording for ambiguity.",
								SourceFindingIDs:      []string{"F-003"},
								AdjudicationRationale: "Informational clarity improvement.",
							},
						},
						Dismissed: []DismissedItem{},
						// Intentionally reversed charter coverage order to verify NormalizeResult reorders by req.Charters.
						CoverageAudit: makeCoverageAudit([]string{"ruleset-compliance", "intent-requirements"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:          evidence.ModeBAR,
			TargetSummary: "spec.md",
			Workspace:     ws,
			Provider:      prov,
			Charters:      charters,
			Stderr:        &stderr,
		})
		if err != nil {
			t.Fatalf("Run BAR failed: %v", err)
		}
		if stage2Calls.Load() != 2 || stage3Calls.Load() != 2 || stage4Calls.Load() != 1 {
			t.Fatalf("unexpected call counts: s2=%d s3=%d s4=%d", stage2Calls.Load(), stage3Calls.Load(), stage4Calls.Load())
		}
		if len(res.Findings) != 2 {
			t.Fatalf("expected 2 findings, got %d", len(res.Findings))
		}
		// Critical must be sorted before High, with sequential A-001, A-002, A-003 across tiers.
		if res.Findings[0].ID != "A-001" || res.Findings[0].Severity != SeverityCritical {
			t.Fatalf("expected Findings[0] A-001 critical, got %+v", res.Findings[0])
		}
		if res.Findings[1].ID != "A-002" || res.Findings[1].Severity != SeverityHigh {
			t.Fatalf("expected Findings[1] A-002 high, got %+v", res.Findings[1])
		}
		if len(res.Observations) != 1 || res.Observations[0].ID != "A-003" {
			t.Fatalf("expected Observations[0] A-003, got %+v", res.Observations)
		}
		// CharterCoverage must match req.Charters order.
		if len(res.CoverageAudit.CharterCoverage) != 2 ||
			res.CoverageAudit.CharterCoverage[0].CharterID != "intent-requirements" ||
			res.CoverageAudit.CharterCoverage[1].CharterID != "ruleset-compliance" {
			t.Fatalf("unexpected charter coverage order: %+v", res.CoverageAudit.CharterCoverage)
		}
		// NormalizeResult must be idempotent.
		normAgain := NormalizeResult(res)
		if !reflect.DeepEqual(res, normAgain) {
			t.Fatalf("NormalizeResult is not idempotent")
		}
	})

	t.Run("CAR tool-capable mode propagates Manifest.Truncations", func(t *testing.T) {
		ws := stageCARWorkspace(t, evidence.Caps{
			MaxStagedFiles: 2, // Force truncation when extra repo files exist
		}, map[string]string{
			"a.go": "package main\nfunc a() {}\n",
			"b.go": "package main\nfunc b() {}\n",
			"c.go": "package main\nfunc c() {}\n",
		})
		if len(ws.Manifest.Truncations) == 0 {
			t.Fatalf("expected ws.Manifest.Truncations to be non-empty for CAR truncation test")
		}
		charters := testCharters(t, "intent-requirements", "test-integrity")
		var stderr bytes.Buffer
		var stage4UserPrompt string

		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: true,
			Model:                 "claude-sonnet",
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				if req.ToolPolicy != provider.ToolPolicyReadOnly {
					return "", fmt.Errorf("CAR tool-capable mode must use ToolPolicyReadOnly, got %s", req.ToolPolicy)
				}
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Inspected staged workspace; no defects.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					stage4UserPrompt = req.UserPrompt
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "test-integrity"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema call in 0-finding CAR run")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeCAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
			Stderr:    &stderr,
		})
		if err != nil {
			t.Fatalf("Run CAR failed: %v", err)
		}
		truncMsg := ws.Manifest.Truncations[0]
		foundInRes := false
		for _, w := range res.Warnings {
			if strings.Contains(w, truncMsg) {
				foundInRes = true
				break
			}
		}
		if !foundInRes {
			t.Fatalf("expected Manifest.Truncations %q in Result.Warnings, got %v", truncMsg, res.Warnings)
		}
		if !strings.Contains(stderr.String(), truncMsg) {
			t.Fatalf("expected Manifest.Truncations %q in stderr, got %q", truncMsg, stderr.String())
		}
		if !strings.Contains(stage4UserPrompt, truncMsg) {
			t.Fatalf("expected Manifest.Truncations %q in Stage 4 prompt", truncMsg)
		}
	})
}

func TestRun_IsolationFramingAndInlineTruncationPropagation(t *testing.T) {
	// Stage CAR workspace with a small MaxInlineBytes so lower-priority repo files truncate on InlinePack(0).
	ws := stageCARWorkspace(t, evidence.Caps{
		MaxInlineBytes: 900,
	}, map[string]string{
		"extra1.go": "package main\n// " + strings.Repeat("x", 600) + "\n",
		"extra2.go": "package main\n// " + strings.Repeat("y", 600) + "\n",
	})
	charters := testCharters(t, "intent-requirements", "ruleset-compliance")
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	var mu sync.Mutex
	var stage2Prompts []string
	var stage3Prompts []string
	var stage4Prompt string
	allNonces := make(map[string]int)

	prov := provider.NewMockProvider(provider.MockConfig{
		SupportsReadOnlyTools: false, // Force inline pack in CAR mode to test InlinePack truncation propagation
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			mu.Lock()
			for _, n := range extractAllNonces(req.UserPrompt) {
				allNonces[n]++
			}
			mu.Unlock()

			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				mu.Lock()
				stage2Prompts = append(stage2Prompts, req.UserPrompt)
				mu.Unlock()
				if cid == "intent-requirements" {
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Alpha defect from intent", "a.go:10", SeverityHigh, ConfidenceHigh, "secret-cat-intent"),
							makeValidFinding("Zeta defect from intent", "z.go:99", SeverityLow, ConfidenceMedium, "secret-cat-intent"),
						},
					}), nil
				}
				return mustJSONString(t, Stage2Output{
					NoFindings: false,
					Findings: []Finding{
						makeValidFinding("Middle defect from ruleset", "m.go:20", SeverityHigh, ConfidenceHigh, "secret-cat-ruleset"),
					},
				}), nil

			case bytes.Equal(req.JSONSchema, s3Schema):
				mu.Lock()
				stage3Prompts = append(stage3Prompts, req.UserPrompt)
				mu.Unlock()
				return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil

			case bytes.Equal(req.JSONSchema, s4Schema):
				mu.Lock()
				stage4Prompt = req.UserPrompt
				mu.Unlock()
				return mustJSONString(t, Stage4Output{
					Findings: []AdjudicatedItem{
						makeAdjudicatedItem("Alpha defect", "a.go:10", SeverityHigh, ConfidenceHigh, []string{"F-001"}),
						makeAdjudicatedItem("Middle defect", "m.go:20", SeverityHigh, ConfidenceHigh, []string{"F-002"}),
						makeAdjudicatedItem("Zeta defect", "z.go:99", SeverityLow, ConfidenceMedium, []string{"F-003"}),
					},
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance"}, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	var stderr bytes.Buffer
	res, err := Run(context.Background(), Request{
		Mode:      evidence.ModeCAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
		Stderr:    &stderr,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	// 1. Stage 2 isolation: zero cross-reviewer output in Stage 2 prompts.
	for _, p := range stage2Prompts {
		if strings.Contains(p, "Alpha defect") || strings.Contains(p, "Middle defect") {
			t.Fatalf("Stage 2 prompt leaked cross-reviewer output")
		}
	}

	// 2. Stage 3 anonymization & interleaving:
	//    F-001 = a.go:10 (High, intent-requirements)
	//    F-002 = m.go:20 (High, ruleset-compliance)  <-- interleaved between intent's two findings!
	//    F-003 = z.go:99 (Low, intent-requirements)
	if len(stage3Prompts) != 2 {
		t.Fatalf("expected 2 Stage 3 prompts, got %d", len(stage3Prompts))
	}
	for _, p := range stage3Prompts {
		for _, forbidden := range []string{"intent-requirements", "ruleset-compliance", "secret-cat-intent", "secret-cat-ruleset", `"charter_id"`, `"category"`} {
			if strings.Contains(p, forbidden) {
				t.Fatalf("Stage 3 prompt leaked forbidden metadata %q", forbidden)
			}
		}
		idxA := strings.Index(p, `"id":"F-001"`)
		idxM := strings.Index(p, `"id":"F-002"`)
		idxZ := strings.Index(p, `"id":"F-003"`)
		if !(idxA >= 0 && idxM > idxA && idxZ > idxM) {
			t.Fatalf("expected interleaved F-001, F-002, F-003 in Stage 3 prompt")
		}
		if !strings.Contains(p, `"location":"a.go:10"`) || !strings.Contains(p, `"location":"m.go:20"`) || !strings.Contains(p, `"location":"z.go:99"`) {
			t.Fatalf("missing expected finding locations in Stage 3 prompt")
		}
		// Verify F-002 is m.go:20 (ruleset) interleaved before F-003 z.go:99 (intent).
		if strings.Index(p, `"location":"m.go:20"`) < strings.Index(p, `"location":"a.go:10"`) ||
			strings.Index(p, `"location":"z.go:99"`) < strings.Index(p, `"location":"m.go:20"`) {
			t.Fatalf("findings not interleaved in deterministic order")
		}
	}

	// 3. Distinct per-call nonces across all invocations and framed blocks.
	if len(allNonces) < 8 {
		// 2 Stage 2 inline packs + 2 Stage 3 (inline pack + findings) + 1 Stage 4 (inline pack + packet) = 8 framed blocks
		t.Fatalf("expected at least 8 distinct nonces, got %d", len(allNonces))
	}
	for n, count := range allNonces {
		if count != 1 {
			t.Fatalf("nonce %s was reused %d times", n, count)
		}
	}

	// 4. InlinePack truncation warning propagation to Result.Warnings, stderr, and Stage 4 prompt.
	foundInlineWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "inline pack truncated") {
			foundInlineWarn = true
			break
		}
	}
	if !foundInlineWarn {
		t.Fatalf("expected InlinePack truncation warning in Result.Warnings, got %v", res.Warnings)
	}
	if !strings.Contains(stderr.String(), "inline pack truncated") {
		t.Fatalf("expected InlinePack truncation warning in stderr, got %q", stderr.String())
	}
	if !strings.Contains(stage4Prompt, "inline pack truncated") {
		t.Fatalf("expected InlinePack truncation warning in Stage 4 prompt")
	}
}

func TestRun_NoFindingsShortCircuitAndRejectInventedStage4(t *testing.T) {
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "ruleset-compliance")
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	var stage3Calls atomic.Int32
	var stage4Calls atomic.Int32

	prov := provider.NewMockProvider(provider.MockConfig{
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				return mustJSONString(t, Stage2Output{
					NoFindings:          true,
					NoFindingsRationale: "Verified all requirements in spec.md; no defects found.",
					Findings:            []Finding{},
				}), nil
			case bytes.Equal(req.JSONSchema, s3Schema):
				stage3Calls.Add(1)
				return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				stage4Calls.Add(1)
				// Stage 4 tries to invent a finding on a 0-finding run (both initial and repair).
				return mustJSONString(t, Stage4Output{
					Findings: []AdjudicatedItem{
						makeAdjudicatedItem("Invented finding", "spec.md:1", SeverityHigh, ConfidenceHigh, []string{"F-001"}),
					},
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance"}, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	var stderr bytes.Buffer
	_, err := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
		Stderr:    &stderr,
	})
	if err == nil {
		t.Fatalf("expected error when Stage 4 invents findings on 0-finding run")
	}
	if errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("Stage 4 unrepairable failure must NOT wrap secerr.ErrValidation (exit 2), got %v", err)
	}
	if secerr.ExitCode(err) != 1 {
		t.Fatalf("expected exit code 1, got %d (%v)", secerr.ExitCode(err), err)
	}
	if stage3Calls.Load() != 0 {
		t.Fatalf("expected 0 Stage 3 calls on 0-finding short-circuit, got %d", stage3Calls.Load())
	}
	// Initial Stage 4 + 1 repair retry = 2 calls.
	if stage4Calls.Load() != 2 {
		t.Fatalf("expected 2 Stage 4 calls (initial + 1 repair), got %d", stage4Calls.Load())
	}
	if !strings.Contains(stderr.String(), "skipped") {
		t.Fatalf("expected Stage 3 skip log in stderr, got %q", stderr.String())
	}
}

func TestRun_RepairMatrix(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	t.Run("repair succeeds on Claude envelope SchemaValidationError and semantic error; CAR repair enforces ToolPolicyNone and Stage 3/4 context", func(t *testing.T) {
		ws := stageCARWorkspace(t, evidence.DefaultCaps(), nil)
		charters := testCharters(t, "intent-requirements", "ruleset-compliance")

		var mu sync.Mutex
		var repairPolicies []provider.ToolPolicy
		var repairWorkspaces []string
		var stage3RepairPrompt string
		var stage4RepairPrompt string
		var s2IntentAttempts, s3IntentAttempts, s4Attempts atomic.Int32

		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: true,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				if isRepairPrompt(req.SystemPrompt) {
					mu.Lock()
					repairPolicies = append(repairPolicies, req.ToolPolicy)
					repairWorkspaces = append(repairWorkspaces, req.WorkspaceDir)
					mu.Unlock()
				}

				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					if isRepairPrompt(req.SystemPrompt) {
						return mustJSONString(t, Stage2Output{
							NoFindings: false,
							Findings: []Finding{
								makeValidFinding("Repaired intent finding", "main.go:3", SeverityHigh, ConfidenceHigh, "intent"),
							},
						}), nil
					}
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == "intent-requirements" {
						if s2IntentAttempts.Add(1) == 1 {
							// Simulate ClaudeProvider returning *SchemaValidationError with Claude envelope RawOutput.
							return "", &provider.SchemaValidationError{
								RawOutput: `{"type":"result","subtype":"error_max_structured_output_retries","result":"broken json payload","structured_output":null}`,
								Cause:     errors.New("missing required property findings"),
							}
						}
					}
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Ruleset finding", "main.go:1", SeverityMedium, ConfidenceMedium, "rules"),
						},
					}), nil

				case bytes.Equal(req.JSONSchema, s3Schema):
					if isRepairPrompt(req.SystemPrompt) {
						mu.Lock()
						stage3RepairPrompt = req.UserPrompt
						mu.Unlock()
						return mustJSONString(t, Stage3Output{
							Challenges: []Challenge{
								{
									TargetFindingID:   "F-001",
									Stance:            StanceSupport,
									Argument:          "Repaired challenge referencing valid F-001.",
									Evidence:          "main.go:3 confirms the issue.",
									RelatedFindingIDs: []string{},
								},
							},
						}), nil
					}
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == "intent-requirements" && s3IntentAttempts.Add(1) == 1 {
						// Valid JSON Schema, but semantic error: bogus target_finding_id F-999.
						return mustJSONString(t, Stage3Output{
							Challenges: []Challenge{
								{
									TargetFindingID:   "F-999",
									Stance:            StanceSupport,
									Argument:          "References nonexistent finding ID.",
									Evidence:          "main.go:3",
									RelatedFindingIDs: []string{},
								},
							},
						}), nil
					}
					return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil

				case bytes.Equal(req.JSONSchema, s4Schema):
					if isRepairPrompt(req.SystemPrompt) {
						mu.Lock()
						stage4RepairPrompt = req.UserPrompt
						mu.Unlock()
						return mustJSONString(t, Stage4Output{
							Findings: []AdjudicatedItem{
								makeAdjudicatedItem("Repaired intent finding", "main.go:3", SeverityHigh, ConfidenceHigh, []string{"F-001"}),
								makeAdjudicatedItem("Ruleset finding", "main.go:1", SeverityMedium, ConfidenceMedium, []string{"F-002"}),
							},
							Concerns:      []AdjudicatedItem{},
							Observations:  []AdjudicatedItem{},
							Dismissed:     []DismissedItem{},
							CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance"}, nil),
						}), nil
					}
					if s4Attempts.Add(1) == 1 {
						// Semantic error: silently drops F-002.
						return mustJSONString(t, Stage4Output{
							Findings: []AdjudicatedItem{
								makeAdjudicatedItem("Repaired intent finding", "main.go:3", SeverityHigh, ConfidenceHigh, []string{"F-001"}),
							},
							Concerns:      []AdjudicatedItem{},
							Observations:  []AdjudicatedItem{},
							Dismissed:     []DismissedItem{},
							CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance"}, nil),
						}), nil
					}
					return "", fmt.Errorf("unexpected extra Stage 4 call")
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		var stderr bytes.Buffer
		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeCAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
			Stderr:    &stderr,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if len(res.Findings) != 2 {
			t.Fatalf("expected 2 findings after repairs, got %d", len(res.Findings))
		}
		if len(repairPolicies) != 3 {
			t.Fatalf("expected 3 repair calls (Stage 2, Stage 3, Stage 4), got %d", len(repairPolicies))
		}
		for i, pol := range repairPolicies {
			if pol != provider.ToolPolicyNone {
				t.Fatalf("repair[%d] used ToolPolicy %q, want ToolPolicyNone", i, pol)
			}
			if repairWorkspaces[i] != ws.Dir {
				t.Fatalf("repair[%d] WorkspaceDir = %q, want %q", i, repairWorkspaces[i], ws.Dir)
			}
		}
		if !strings.Contains(stage3RepairPrompt, "F-001") || !strings.Contains(stage3RepairPrompt, "F-002") {
			t.Fatalf("Stage 3 repair UserPrompt missing framed Stage 2 context")
		}
		if !strings.Contains(stage4RepairPrompt, "F-001") || !strings.Contains(stage4RepairPrompt, "F-002") || !strings.Contains(stage4RepairPrompt, "Repaired challenge") {
			t.Fatalf("Stage 4 repair UserPrompt missing framed Stage 2/3 context")
		}
	})

	t.Run("Stage 2 unrepairable flagged with 2 KiB UTF-8-safe excerpt and excluded from Stage 3", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "ruleset-compliance", "architecture-anti-sprawl")

		// Build > 2 KiB multi-byte UTF-8 broken output.
		hugeUTF8 := strings.Repeat("é", 2000) // 4000 bytes
		var mu sync.Mutex
		var stage3CharterIDs []string

		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					if isRepairPrompt(req.SystemPrompt) {
						return "", &provider.SchemaValidationError{
							RawOutput: hugeUTF8,
							Cause:     errors.New("still invalid json"),
						}
					}
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == "ruleset-compliance" {
						return "", &provider.SchemaValidationError{
							RawOutput: hugeUTF8,
							Cause:     errors.New("invalid json"),
						}
					}
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Defect from "+cid, "spec.md:1", SeverityMedium, ConfidenceHigh, "cat"),
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					mu.Lock()
					stage3CharterIDs = append(stage3CharterIDs, cid)
					mu.Unlock()
					return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings: []AdjudicatedItem{
							makeAdjudicatedItem("Merged defects", "spec.md:1", SeverityMedium, ConfidenceHigh, []string{"F-001", "F-002"}),
						},
						Concerns:     []AdjudicatedItem{},
						Observations: []AdjudicatedItem{},
						Dismissed:    []DismissedItem{},
						CoverageAudit: makeCoverageAudit(
							[]string{"intent-requirements", "ruleset-compliance", "architecture-anti-sprawl"},
							map[string]CoverageStatus{"ruleset-compliance": CoverageUnrepairable},
						),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if len(res.Flagged) != 1 || res.Flagged[0].Stage != "stage2" || res.Flagged[0].CharterID != "ruleset-compliance" {
			t.Fatalf("expected 1 Stage 2 flagged output for ruleset-compliance, got %+v", res.Flagged)
		}
		if len(res.Flagged[0].RawExcerpt) > ExcerptMaxBytes {
			t.Fatalf("RawExcerpt exceeded %d bytes: %d", ExcerptMaxBytes, len(res.Flagged[0].RawExcerpt))
		}
		if len(stage3CharterIDs) != 2 {
			t.Fatalf("expected 2 Stage 3 participants, got %v", stage3CharterIDs)
		}
		for _, cid := range stage3CharterIDs {
			if cid == "ruleset-compliance" {
				t.Fatalf("unrepairable Stage 2 charter ruleset-compliance must be excluded from Stage 3")
			}
		}
	})

	t.Run("all Stage 3 unrepairable proceeds cleanly to Stage 4 with 0 challenges and flagged records", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "ruleset-compliance")

		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Defect from "+cid, "spec.md:1", SeverityMedium, ConfidenceHigh, "cat"),
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					// Both initial and repair fail schema validation.
					return `{"challenges":"not-an-array"}`, nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings: []AdjudicatedItem{
							makeAdjudicatedItem("Upheld defects", "spec.md:1", SeverityMedium, ConfidenceHigh, []string{"F-001", "F-002"}),
						},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("expected clean Stage 4 completion when all Stage 3 are unrepairable, got %v", err)
		}
		if len(res.Flagged) != 2 {
			t.Fatalf("expected 2 Stage 3 FlaggedOutput records, got %+v", res.Flagged)
		}
		if res.Flagged[0].Stage != "stage3" || res.Flagged[1].Stage != "stage3" {
			t.Fatalf("expected stage3 flagged records, got %+v", res.Flagged)
		}
	})

	t.Run("timeout during Stage 2 repair degrades to FlaggedOutput preserving RawExcerpt", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "ruleset-compliance")
		s4Schema := Stage4Schema()

		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				if isRepairPrompt(req.SystemPrompt) {
					return "", fmt.Errorf("%w: repair timed out", provider.ErrTimeout)
				}
				if bytes.Equal(req.JSONSchema, s4Schema) {
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance"}, nil),
					}), nil
				}
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "intent-requirements" {
					return `{"bad":"json"}`, nil
				}
				return mustJSONString(t, Stage2Output{
					NoFindings:          true,
					NoFindingsRationale: "Clean.",
					Findings:            []Finding{},
				}), nil
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
			Timeout:   2 * time.Minute,
		})
		if err != nil {
			t.Fatalf("expected repair timeout to degrade gracefully, got error: %v", err)
		}
		if len(res.Flagged) != 1 {
			t.Fatalf("expected 1 FlaggedOutput, got %+v", res.Flagged)
		}
		f := res.Flagged[0]
		if f.Stage != "stage2" || f.CharterID != "intent-requirements" {
			t.Fatalf("unexpected flagged metadata: %+v", f)
		}
		if !strings.Contains(f.Error, "provider timeout") || !strings.Contains(f.Error, "2m0s") {
			t.Fatalf("expected timeout details in FlaggedOutput.Error, got %q", f.Error)
		}
		if !strings.Contains(f.RawExcerpt, `{"bad":"json"}`) {
			t.Fatalf("expected repair timeout to preserve RawExcerpt, got %q", f.RawExcerpt)
		}
		for _, cc := range res.CoverageAudit.CharterCoverage {
			if cc.CharterID == "intent-requirements" && cc.Status != CoverageGap {
				t.Fatalf("expected intent-requirements coverage status gap, got %q", cc.Status)
			}
		}
	})

	t.Run("fatal ErrAuth during repair fails fast and is never swallowed as FlaggedOutput", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "ruleset-compliance")

		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				if isRepairPrompt(req.SystemPrompt) {
					return "", fmt.Errorf("%w: invalid api key during repair", provider.ErrAuth)
				}
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "intent-requirements" {
					return `{"bad":"json"}`, nil
				}
				return mustJSONString(t, Stage2Output{
					NoFindings:          true,
					NoFindingsRationale: "Clean.",
					Findings:            []Finding{},
				}), nil
			},
		})

		_, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if !errors.Is(err, provider.ErrAuth) {
			t.Fatalf("expected provider.ErrAuth from repair failure, got %v", err)
		}
	})

	t.Run("all Stage 2 unrepairable fails run with exit code 1 (not ErrValidation)", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "ruleset-compliance")

		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				return `{"bad":"stage2"}`, nil
			},
		})

		_, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err == nil {
			t.Fatalf("expected error when all Stage 2 reviewers are unrepairable")
		}
		if errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("all-Stage-2-unrepairable must NOT wrap secerr.ErrValidation, got %v", err)
		}
		if secerr.ExitCode(err) != 1 {
			t.Fatalf("expected exit code 1, got %d (%v)", secerr.ExitCode(err), err)
		}
	})
}

func TestRun_FailFastConcurrencyAndSiblingJoin(t *testing.T) {
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "ruleset-compliance", "architecture-anti-sprawl", "hostile-generalist")

	var activeWorkers atomic.Int32
	var launchedCount atomic.Int32
	blockerStarted := make(chan struct{}, 4)

	prov := provider.NewMockProvider(provider.MockConfig{
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			activeWorkers.Add(1)
			defer activeWorkers.Add(-1)
			n := launchedCount.Add(1)

			// First launched worker waits briefly for a sibling to enter, then fails with fatal ErrAuth.
			// Siblings block on <-ctx.Done() so we can prove they cancel and join before Run returns.
			if n == 1 {
				select {
				case <-blockerStarted:
				case <-time.After(2 * time.Second):
				}
				return "", fmt.Errorf("%w: simulated provider auth failure", provider.ErrAuth)
			}

			blockerStarted <- struct{}{}
			<-ctx.Done()
			// Small delay after cancel to catch any missing wg.Wait()!
			time.Sleep(40 * time.Millisecond)
			return "", ctx.Err()
		},
	})

	var stderr bytes.Buffer
	_, err := Run(context.Background(), Request{
		Mode:           evidence.ModeBAR,
		Workspace:      ws,
		Provider:       prov,
		Charters:       charters,
		MaxConcurrency: 2,
		Stderr:         &stderr,
	})

	// Must have joined all sibling goroutines BEFORE Run() returned.
	if rem := activeWorkers.Load(); rem != 0 {
		t.Fatalf("leaked %d active sibling goroutine(s) after Run() returned", rem)
	}
	if !errors.Is(err, provider.ErrAuth) {
		t.Fatalf("expected root-cause provider.ErrAuth, got %v", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("returned error must be root cause ErrAuth, not context.Canceled: %v", err)
	}
	// With MaxConcurrency: 2 and 4 charters, the 2 queued charters should never launch after cancellation.
	if launched := launchedCount.Load(); launched > 2 {
		t.Fatalf("expected semaphore post-acquire guard to prevent launching >2 workers, launched %d", launched)
	}
	if !strings.Contains(stderr.String(), "canceled_by_sibling") {
		t.Fatalf("expected canceled_by_sibling in stderr diagnostics, got %q", stderr.String())
	}
}

func TestParseAccessPolicy(t *testing.T) {
	valid := []struct {
		in   string
		want AccessPolicy
	}{
		{"auto", AccessAuto},
		{"inline", AccessInline},
		{"read-only", AccessReadOnly},
	}
	for _, tc := range valid {
		got, err := ParseAccessPolicy(tc.in)
		if err != nil {
			t.Errorf("ParseAccessPolicy(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("ParseAccessPolicy(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{"", " ", "AUTO", "Inline", "READ-ONLY", " auto", "inline ", "readonly", "tools"}
	for _, raw := range invalid {
		if _, err := ParseAccessPolicy(raw); !errors.Is(err, secerr.ErrValidation) {
			t.Errorf("ParseAccessPolicy(%q) error = %v, want secerr.ErrValidation", raw, err)
		}
	}
}

func TestResolveToolPolicy(t *testing.T) {
	tests := []struct {
		name     string
		mode     evidence.Mode
		access   AccessPolicy
		supports bool
		want     provider.ToolPolicy
		wantErr  error
		wantExit int
	}{
		{
			name:     "empty defaults to auto in CAR tool-capable",
			mode:     evidence.ModeCAR,
			access:   "",
			supports: true,
			want:     provider.ToolPolicyReadOnly,
		},
		{
			name:     "auto in CAR tool-capable",
			mode:     evidence.ModeCAR,
			access:   AccessAuto,
			supports: true,
			want:     provider.ToolPolicyReadOnly,
		},
		{
			name:     "auto in CAR non-tool",
			mode:     evidence.ModeCAR,
			access:   AccessAuto,
			supports: false,
			want:     provider.ToolPolicyNone,
		},
		{
			name:     "auto in BAR tool-capable",
			mode:     evidence.ModeBAR,
			access:   AccessAuto,
			supports: true,
			want:     provider.ToolPolicyNone,
		},
		{
			name:     "inline forces none in CAR tool-capable",
			mode:     evidence.ModeCAR,
			access:   AccessInline,
			supports: true,
			want:     provider.ToolPolicyNone,
		},
		{
			name:     "inline in BAR",
			mode:     evidence.ModeBAR,
			access:   AccessInline,
			supports: false,
			want:     provider.ToolPolicyNone,
		},
		{
			name:     "read-only in CAR tool-capable",
			mode:     evidence.ModeCAR,
			access:   AccessReadOnly,
			supports: true,
			want:     provider.ToolPolicyReadOnly,
		},
		{
			name:     "read-only in BAR forbidden with ErrIsolation",
			mode:     evidence.ModeBAR,
			access:   AccessReadOnly,
			supports: true,
			wantErr:  secerr.ErrIsolation,
			wantExit: 3,
		},
		{
			name:     "read-only in BAR non-tool still ErrIsolation",
			mode:     evidence.ModeBAR,
			access:   AccessReadOnly,
			supports: false,
			wantErr:  secerr.ErrIsolation,
			wantExit: 3,
		},
		{
			name:     "read-only in CAR non-tool fails ErrValidation",
			mode:     evidence.ModeCAR,
			access:   AccessReadOnly,
			supports: false,
			wantErr:  secerr.ErrValidation,
			wantExit: 2,
		},
		{
			name:     "invalid access policy",
			mode:     evidence.ModeCAR,
			access:   AccessPolicy("AUTO"),
			supports: true,
			wantErr:  secerr.ErrValidation,
			wantExit: 2,
		},
		{
			name:     "invalid mode",
			mode:     evidence.Mode("bogus"),
			access:   AccessAuto,
			supports: true,
			wantErr:  secerr.ErrValidation,
			wantExit: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveToolPolicy(tc.mode, tc.access, tc.supports)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("ResolveToolPolicy(%s, %q, %v) err = %v, want %v", tc.mode, tc.access, tc.supports, err, tc.wantErr)
				}
				if tc.wantExit != 0 && secerr.ExitCode(err) != tc.wantExit {
					t.Fatalf("ExitCode(%v) = %d, want %d", err, secerr.ExitCode(err), tc.wantExit)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveToolPolicy(%s, %q, %v) unexpected err: %v", tc.mode, tc.access, tc.supports, err)
			}
			if got != tc.want {
				t.Fatalf("ResolveToolPolicy(%s, %q, %v) = %q, want %q", tc.mode, tc.access, tc.supports, got, tc.want)
			}
		})
	}
}

func TestRun_AccessPolicyMatrix(t *testing.T) {
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()
	single := testCharters(t, "intent-requirements")

	t.Run("AccessInline forces ToolPolicyNone and InlinePack in CAR on tool-capable provider", func(t *testing.T) {
		ws := stageCARWorkspace(t, evidence.DefaultCaps(), nil)
		var observedPolicies []provider.ToolPolicy
		var observedPrompts []string
		var mu sync.Mutex

		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: true,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				mu.Lock()
				observedPolicies = append(observedPolicies, req.ToolPolicy)
				observedPrompts = append(observedPrompts, req.UserPrompt)
				mu.Unlock()
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Verified inline code in main.go; no defects.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		_, err := Run(context.Background(), Request{
			Mode:         evidence.ModeCAR,
			AccessPolicy: AccessInline,
			Workspace:    ws,
			Provider:     prov,
			Charters:     single,
		})
		if err != nil {
			t.Fatalf("Run(AccessInline) failed: %v", err)
		}
		if len(observedPolicies) != 2 {
			t.Fatalf("expected 2 provider calls, got %d", len(observedPolicies))
		}
		for i, pol := range observedPolicies {
			if pol != provider.ToolPolicyNone {
				t.Fatalf("call[%d] ToolPolicy = %q, want ToolPolicyNone", i, pol)
			}
		}
		// InlinePack includes actual main.go content, not just manifest summary.
		if !strings.Contains(observedPrompts[0], "func main()") {
			t.Fatalf("expected InlinePack file contents in Stage 2 UserPrompt under AccessInline, got:\n%s", observedPrompts[0])
		}
	})

	t.Run("AccessReadOnly in BAR fails closed with ErrIsolation and zero provider calls", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		var calls atomic.Int32
		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: true,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				calls.Add(1)
				return "", fmt.Errorf("should not be called")
			},
		})
		_, err := Run(context.Background(), Request{
			Mode:         evidence.ModeBAR,
			AccessPolicy: AccessReadOnly,
			Workspace:    ws,
			Provider:     prov,
			Charters:     single,
		})
		if !errors.Is(err, secerr.ErrIsolation) {
			t.Fatalf("expected secerr.ErrIsolation, got %v", err)
		}
		if secerr.ExitCode(err) != 3 {
			t.Fatalf("expected exit code 3, got %d", secerr.ExitCode(err))
		}
		if calls.Load() != 0 {
			t.Fatalf("expected 0 provider calls, got %d", calls.Load())
		}
	})

	t.Run("AccessReadOnly on non-tool provider in CAR fails closed with ErrValidation and zero provider calls", func(t *testing.T) {
		ws := stageCARWorkspace(t, evidence.DefaultCaps(), nil)
		var calls atomic.Int32
		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: false,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				calls.Add(1)
				return "", fmt.Errorf("should not be called")
			},
		})
		_, err := Run(context.Background(), Request{
			Mode:         evidence.ModeCAR,
			AccessPolicy: AccessReadOnly,
			Workspace:    ws,
			Provider:     prov,
			Charters:     single,
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation, got %v", err)
		}
		if secerr.ExitCode(err) != 2 {
			t.Fatalf("expected exit code 2, got %d", secerr.ExitCode(err))
		}
		if calls.Load() != 0 {
			t.Fatalf("expected 0 provider calls, got %d", calls.Load())
		}
	})

	t.Run("invalid AccessPolicy in Request fails closed with ErrValidation", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		prov := provider.NewMockProvider(provider.MockConfig{})
		_, err := Run(context.Background(), Request{
			Mode:         evidence.ModeBAR,
			AccessPolicy: AccessPolicy("invalid-policy"),
			Workspace:    ws,
			Provider:     prov,
			Charters:     single,
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation, got %v", err)
		}
	})
}

func TestRun_RuntimeCharterPromptBudgetGuard(t *testing.T) {
	ws := stageCARWorkspace(t, evidence.DefaultCaps(), nil)

	t.Run("rejects oversized synthetic repo charter via Stage 2 Mission overflow", func(t *testing.T) {
		var calls atomic.Int32
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				calls.Add(1)
				return "", fmt.Errorf("should not be invoked")
			},
		})
		oversized := charter.Charter{
			ID:          "custom-huge-mission",
			Name:        "Custom Huge Mission",
			Group:       charter.GroupSpecialist,
			Targets:     charter.TargetBoth,
			Source:      charter.SourceRepo,
			Mission:     strings.Repeat("M", provider.MaxClaudeFlagBytes),
			KeyQuestion: "Does it overflow Stage 2?",
			Checklist:   []string{"Check overflow"},
			Exclusions:  []string{"None"},
		}
		_, err := Run(context.Background(), Request{
			Mode:      evidence.ModeCAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  []charter.Charter{oversized},
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation for Stage 2 Mission overflow, got %v", err)
		}
		if calls.Load() != 0 {
			t.Fatalf("expected 0 provider calls on budget overflow, got %d", calls.Load())
		}
	})

	t.Run("rejects oversized synthetic repo charter via Stage 3 Stage3Guidance overflow", func(t *testing.T) {
		var calls atomic.Int32
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				calls.Add(1)
				return "", fmt.Errorf("should not be invoked")
			},
		})
		oversizedS3 := charter.Charter{
			ID:             "custom-huge-stage3",
			Name:           "Custom Huge Stage3",
			Group:          charter.GroupSpecialist,
			Targets:        charter.TargetBoth,
			Source:         charter.SourceRepo,
			Mission:        "Small mission that fits Stage 2 easily.",
			KeyQuestion:    "Does Stage 3 overflow?",
			Checklist:      []string{"Check Stage 3"},
			Exclusions:     []string{"None"},
			Stage3Guidance: strings.Repeat("G", provider.MaxClaudeFlagBytes),
		}
		// Sanity-check that Stage 2 itself fits under the budget so this strictly tests Stage 3!
		if s2Len := len(BuildStage2SystemPrompt(oversizedS3, evidence.ModeCAR, true, charter.TargetCode)) + len(Stage2Schema()); s2Len > provider.MaxClaudeFlagBytes {
			t.Fatalf("test setup error: Stage 2 already exceeded budget (%d)", s2Len)
		}
		_, err := Run(context.Background(), Request{
			Mode:      evidence.ModeCAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  []charter.Charter{oversizedS3},
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation for Stage 3 Stage3Guidance overflow, got %v", err)
		}
		if calls.Load() != 0 {
			t.Fatalf("expected 0 provider calls on Stage 3 budget overflow, got %d", calls.Load())
		}
	})
}

func TestRun_EstimateSummaryPropagationAndStderrDiag(t *testing.T) {
	ws := stageBARWorkspace(t)
	single := testCharters(t, "intent-requirements")
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()

	prov := provider.NewMockProvider(provider.MockConfig{
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				return mustJSONString(t, Stage2Output{
					NoFindings:          true,
					NoFindingsRationale: "Verified spec.md; no defects found.",
					Findings:            []Finding{},
				}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				return mustJSONString(t, Stage4Output{
					Findings:      []AdjudicatedItem{},
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	est := &EstimateSummary{
		RecommendedMode: "bar",
		EffectiveMode:   "bar",
		TargetKind:      "spec",
		ScopeTier:       "small",
		MaxReviewers:    6,
		MatchedSignals:  []string{"auth", "token"},
		Selected: []EstimateSelection{
			{
				CharterID:      "intent-requirements",
				Group:          "core",
				Source:         "builtin",
				Reason:         "core baseline",
				MatchedSignals: nil, // intentionally nil to verify normalization
			},
		},
	}

	var stderr bytes.Buffer
	res, err := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  single,
		Estimate:  est,
		Stderr:    &stderr,
	})
	if err != nil {
		t.Fatalf("Run with Estimate failed: %v", err)
	}
	if res.Estimate == nil {
		t.Fatalf("expected res.Estimate to be populated")
	}
	if res.Estimate.Selected[0].MatchedSignals == nil {
		t.Fatalf("expected Estimate.Selected[0].MatchedSignals to be normalized to non-nil []")
	}
	// Verify deep clone: mutating input est must not affect res.Estimate.
	est.MatchedSignals[0] = "MUTATED"
	est.Selected[0].Reason = "MUTATED"
	if res.Estimate.MatchedSignals[0] != "auth" || res.Estimate.Selected[0].Reason != "core baseline" {
		t.Fatalf("res.Estimate was not deep-cloned from req.Estimate: %+v", res.Estimate)
	}
	if !strings.Contains(stderr.String(), "stage=estimate") {
		t.Fatalf("expected stage=estimate diagnostic line in stderr, got:\n%s", stderr.String())
	}
}

func TestNormalizeResult_EstimateDeepCloneAndNonNilSlices(t *testing.T) {
	// 1. Nil Estimate stays nil.
	nilRes := NormalizeResult(Result{})
	if nilRes.Estimate != nil {
		t.Fatalf("expected nil Estimate to remain nil, got %+v", nilRes.Estimate)
	}

	// 2. Non-nil Estimate with nil slices normalizes all slices to non-nil [].
	in := Result{
		Estimate: &EstimateSummary{
			RecommendedMode: "car",
			EffectiveMode:   "car",
			TargetKind:      "code",
			ScopeTier:       "standard",
			MaxReviewers:    6,
			MatchedSignals:  nil,
			Selected:        nil,
		},
	}
	out := NormalizeResult(in)
	if out.Estimate == nil {
		t.Fatalf("expected non-nil Estimate")
	}
	if out.Estimate.MatchedSignals == nil || len(out.Estimate.MatchedSignals) != 0 {
		t.Fatalf("expected non-nil empty MatchedSignals, got %#v", out.Estimate.MatchedSignals)
	}
	if out.Estimate.Selected == nil || len(out.Estimate.Selected) != 0 {
		t.Fatalf("expected non-nil empty Selected, got %#v", out.Estimate.Selected)
	}

	// 3. Nested Selected[i].MatchedSignals normalized and deep-cloned.
	in2 := Result{
		Estimate: &EstimateSummary{
			RecommendedMode: "car",
			EffectiveMode:   "car",
			TargetKind:      "code",
			ScopeTier:       "large",
			MaxReviewers:    6,
			MatchedSignals:  []string{"sql"},
			Selected: []EstimateSelection{
				{
					CharterID:      "state-data-integrity",
					Group:          "specialist",
					Source:         "builtin",
					Reason:         "matched signals",
					MatchedSignals: []string{"sql"},
				},
				{
					CharterID:      "intent-requirements",
					Group:          "core",
					Source:         "builtin",
					Reason:         "core baseline",
					MatchedSignals: nil,
				},
			},
		},
	}
	out2 := NormalizeResult(in2)
	if out2.Estimate.Selected[1].MatchedSignals == nil {
		t.Fatalf("expected nested Selected[1].MatchedSignals to be non-nil []")
	}
	in2.Estimate.MatchedSignals[0] = "MUTATED"
	in2.Estimate.Selected[0].MatchedSignals[0] = "MUTATED"
	in2.Estimate.Selected[0].CharterID = "MUTATED"
	if out2.Estimate.MatchedSignals[0] != "sql" ||
		out2.Estimate.Selected[0].MatchedSignals[0] != "sql" ||
		out2.Estimate.Selected[0].CharterID != "state-data-integrity" {
		t.Fatalf("NormalizeResult did not deep-clone EstimateSummary: %+v", out2.Estimate)
	}
}

type namedProvider struct {
	name string
	provider.Provider
}

func (n *namedProvider) Name() string { return n.name }

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func intPtr(v int) *int { return &v }

func TestRun_Stage4InputGuards(t *testing.T) {
	wsCAR := stageCARWorkspace(t, evidence.DefaultCaps(), nil)
	wsBAR := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "ruleset-compliance")

	var calls atomic.Int32
	toolProv := &namedProvider{
		name: "claude",
		Provider: provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: true,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				calls.Add(1)
				return "", fmt.Errorf("should not be invoked")
			},
		}),
	}
	inlineProv := &namedProvider{
		name: "ollama",
		Provider: provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: false,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				calls.Add(1)
				return "", fmt.Errorf("should not be invoked")
			},
		}),
	}

	tests := []struct {
		name string
		req  Request
	}{
		{
			name: "negative RoleProvider timeout",
			req: Request{
				Mode:      evidence.ModeBAR,
				Workspace: wsBAR,
				Provider:  toolProv,
				Charters:  charters,
				RoleProviders: map[string]RoleProvider{
					"intent-requirements": {Provider: inlineProv, Timeout: -1 * time.Second},
				},
			},
		},
		{
			name: "MaxRepairRetries negative",
			req: Request{
				Mode:             evidence.ModeBAR,
				Workspace:        wsBAR,
				Provider:         toolProv,
				Charters:         charters,
				MaxRepairRetries: intPtr(-1),
			},
		},
		{
			name: "MaxRepairRetries above max 3",
			req: Request{
				Mode:             evidence.ModeBAR,
				Workspace:        wsBAR,
				Provider:         toolProv,
				Charters:         charters,
				MaxRepairRetries: intPtr(4),
			},
		},
		{
			name: "AccessReadOnly fails when only adjudicator lacks read-only tools",
			req: Request{
				Mode:         evidence.ModeCAR,
				AccessPolicy: AccessReadOnly,
				Workspace:    wsCAR,
				Provider:     toolProv,
				Charters:     charters,
				RoleProviders: map[string]RoleProvider{
					"adjudicator": {Provider: inlineProv, Model: "qwen2.5"},
				},
			},
		},
		{
			name: "AccessReadOnly fails when only one active charter lacks read-only tools",
			req: Request{
				Mode:         evidence.ModeCAR,
				AccessPolicy: AccessReadOnly,
				Workspace:    wsCAR,
				Provider:     toolProv,
				Charters:     charters,
				RoleProviders: map[string]RoleProvider{
					"ruleset-compliance": {Provider: inlineProv, Model: "qwen2.5"},
				},
			},
		},
		{
			name: "ValidateCharterPromptBudget remains unconditional across non-claude RoleProviders",
			req: Request{
				Mode:      evidence.ModeCAR,
				Workspace: wsCAR,
				Provider:  inlineProv,
				Charters: []charter.Charter{
					{
						ID:          "oversized-ollama-charter",
						Name:        "Oversized Ollama Charter",
						Group:       charter.GroupSpecialist,
						Targets:     charter.TargetBoth,
						Source:      charter.SourceRepo,
						Mission:     strings.Repeat("M", provider.MaxClaudeFlagBytes),
						KeyQuestion: "Does budget remain unconditional?",
						Checklist:   []string{"Check budget"},
						Exclusions:  []string{"None"},
					},
				},
				RoleProviders: map[string]RoleProvider{
					"oversized-ollama-charter": {Provider: inlineProv, Model: "qwen2.5"},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls.Store(0)
			_, err := Run(context.Background(), tc.req)
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("expected secerr.ErrValidation, got %v", err)
			}
			if calls.Load() != 0 {
				t.Fatalf("expected 0 provider invocations on validation guard, got %d", calls.Load())
			}
		})
	}
}

func TestRun_RoleProvidersRouting_Stages2_3_4_AndMixedMetadata(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	t.Run("distinct providers per charter and adjudicator across stages 2, 3, 4 plus fallback", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "ruleset-compliance", "architecture-anti-sprawl")

		var mu sync.Mutex
		callsByRole := map[string][]string{}
		observedModels := map[string]string{}
		observedTimeouts := map[string]time.Duration{}

		record := func(provName, stage string, req provider.InvokeRequest) {
			mu.Lock()
			defer mu.Unlock()
			callsByRole[provName] = append(callsByRole[provName], stage)
			observedModels[provName] = req.Model
			observedTimeouts[provName] = req.Timeout
		}

		// Default provider ("claude") serves intent-requirements (absent from RoleProviders)
		// and architecture-anti-sprawl (present with nil Provider -> fallback).
		claudeProv := &namedProvider{
			name: "claude",
			Provider: provider.NewMockProvider(provider.MockConfig{
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					switch {
					case bytes.Equal(req.JSONSchema, s2Schema):
						cid := charterIDFromSystemPrompt(req.SystemPrompt)
						record("claude", "stage2:"+cid, req)
						return mustJSONString(t, Stage2Output{
							NoFindings: false,
							Findings: []Finding{
								makeValidFinding("Defect from "+cid, "spec.md:1", SeverityHigh, ConfidenceHigh, "cat"),
							},
						}), nil
					case bytes.Equal(req.JSONSchema, s3Schema):
						cid := charterIDFromSystemPrompt(req.SystemPrompt)
						record("claude", "stage3:"+cid, req)
						return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
					default:
						return "", fmt.Errorf("claude received unexpected schema")
					}
				},
			}),
		}

		ollamaProv := &namedProvider{
			name: "ollama",
			Provider: provider.NewMockProvider(provider.MockConfig{
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					switch {
					case bytes.Equal(req.JSONSchema, s2Schema):
						cid := charterIDFromSystemPrompt(req.SystemPrompt)
						record("ollama", "stage2:"+cid, req)
						return mustJSONString(t, Stage2Output{
							NoFindings: false,
							Findings: []Finding{
								makeValidFinding("Defect from "+cid, "spec.md:2", SeverityMedium, ConfidenceHigh, "cat"),
							},
						}), nil
					case bytes.Equal(req.JSONSchema, s3Schema):
						cid := charterIDFromSystemPrompt(req.SystemPrompt)
						record("ollama", "stage3:"+cid, req)
						return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
					default:
						return "", fmt.Errorf("ollama received unexpected schema")
					}
				},
			}),
		}

		geminiProv := &namedProvider{
			name: "gemini",
			Provider: provider.NewMockProvider(provider.MockConfig{
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					if !bytes.Equal(req.JSONSchema, s4Schema) {
						return "", fmt.Errorf("gemini adjudicator received unexpected schema")
					}
					record("gemini", "stage4:adjudicator", req)
					return mustJSONString(t, Stage4Output{
						Findings: []AdjudicatedItem{
							makeAdjudicatedItem("Upheld defects", "spec.md:1", SeverityHigh, ConfidenceHigh, []string{"F-001", "F-002", "F-003"}),
						},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance", "architecture-anti-sprawl"}, nil),
					}), nil
				},
			}),
		}

		var stderr syncBuffer
		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  claudeProv,
			Model:     "claude-sonnet",
			Timeout:   2 * time.Minute,
			Charters:  charters,
			RoleProviders: map[string]RoleProvider{
				"ruleset-compliance":       {Provider: ollamaProv, Model: "qwen2.5", Timeout: 5 * time.Minute},
				"architecture-anti-sprawl": {Provider: nil, Model: "ignored-nil-provider"},
				"adjudicator":              {Provider: geminiProv, Model: "gemini-2.5-pro", Timeout: 3 * time.Minute},
			},
			Stderr: &stderr,
		})
		if err != nil {
			t.Fatalf("Run mixed failed: %v", err)
		}

		if res.Provider != "mixed (claude, gemini, ollama)" {
			t.Fatalf("Result.Provider = %q, want %q", res.Provider, "mixed (claude, gemini, ollama)")
		}
		if res.Model != "" {
			t.Fatalf("Result.Model = %q, want empty string on multi-model run", res.Model)
		}

		if observedModels["claude"] != "claude-sonnet" || observedTimeouts["claude"] != 2*time.Minute {
			t.Fatalf("claude got model=%q timeout=%v", observedModels["claude"], observedTimeouts["claude"])
		}
		if observedModels["ollama"] != "qwen2.5" || observedTimeouts["ollama"] != 5*time.Minute {
			t.Fatalf("ollama got model=%q timeout=%v", observedModels["ollama"], observedTimeouts["ollama"])
		}
		if observedModels["gemini"] != "gemini-2.5-pro" || observedTimeouts["gemini"] != 3*time.Minute {
			t.Fatalf("gemini got model=%q timeout=%v", observedModels["gemini"], observedTimeouts["gemini"])
		}
		// Verify Stage 2 & Stage 3 routed to both claude (2 charters) and ollama (1 charter), and Stage 4 to gemini.
		if len(callsByRole["claude"]) != 4 {
			t.Fatalf("expected 4 calls to claude (2 s2 + 2 s3), got %v", callsByRole["claude"])
		}
		if len(callsByRole["ollama"]) != 2 {
			t.Fatalf("expected 2 calls to ollama (1 s2 + 1 s3), got %v", callsByRole["ollama"])
		}
		if len(callsByRole["gemini"]) != 1 {
			t.Fatalf("expected 1 call to gemini (s4), got %v", callsByRole["gemini"])
		}

		// Verify per-role diagLogger attribution in stderr.
		diagOut := stderr.String()
		for _, want := range []string{
			`charter=intent-requirements provider=claude model="claude-sonnet"`,
			`charter=ruleset-compliance provider=ollama model="qwen2.5"`,
			`charter=adjudicator provider=gemini model="gemini-2.5-pro"`,
		} {
			if !strings.Contains(diagOut, want) {
				t.Errorf("expected stderr diagnostics to contain %q, got:\n%s", want, diagOut)
			}
		}
	})

	t.Run("single-provider multi-model clears Result.Model", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "ruleset-compliance")

		claudeProv := &namedProvider{
			name: "claude",
			Provider: provider.NewMockProvider(provider.MockConfig{
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					switch {
					case bytes.Equal(req.JSONSchema, s2Schema):
						return mustJSONString(t, Stage2Output{
							NoFindings:          true,
							NoFindingsRationale: "Clean.",
							Findings:            []Finding{},
						}), nil
					case bytes.Equal(req.JSONSchema, s4Schema):
						return mustJSONString(t, Stage4Output{
							Findings:      []AdjudicatedItem{},
							Concerns:      []AdjudicatedItem{},
							Observations:  []AdjudicatedItem{},
							Dismissed:     []DismissedItem{},
							CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance"}, nil),
						}), nil
					default:
						return "", fmt.Errorf("unexpected schema")
					}
				},
			}),
		}

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  claudeProv,
			Model:     "claude-sonnet",
			Charters:  charters,
			RoleProviders: map[string]RoleProvider{
				"adjudicator": {Provider: claudeProv, Model: "claude-opus"},
			},
		})
		if err != nil {
			t.Fatalf("Run single-provider multi-model failed: %v", err)
		}
		if res.Provider != "claude" {
			t.Fatalf("Result.Provider = %q, want %q", res.Provider, "claude")
		}
		if res.Model != "" {
			t.Fatalf("Result.Model = %q, want empty string for single-provider multi-model run", res.Model)
		}
	})

	t.Run("uniform run with empty req.Model preserves runtime-observed resp.Model", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements")

		prov := &namedProvider{
			name: "claude",
			Provider: provider.NewMockProvider(provider.MockConfig{
				Model: "claude-sonnet-4-observed",
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					switch {
					case bytes.Equal(req.JSONSchema, s2Schema):
						return mustJSONString(t, Stage2Output{
							NoFindings:          true,
							NoFindingsRationale: "Clean.",
							Findings:            []Finding{},
						}), nil
					case bytes.Equal(req.JSONSchema, s4Schema):
						return mustJSONString(t, Stage4Output{
							Findings:      []AdjudicatedItem{},
							Concerns:      []AdjudicatedItem{},
							Observations:  []AdjudicatedItem{},
							Dismissed:     []DismissedItem{},
							CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
						}), nil
					default:
						return "", fmt.Errorf("unexpected schema")
					}
				},
			}),
		}

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Model:     "",
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run uniform empty model failed: %v", err)
		}
		if res.Provider != "claude" {
			t.Fatalf("Result.Provider = %q, want %q", res.Provider, "claude")
		}
		if res.Model != "claude-sonnet-4-observed" {
			t.Fatalf("Result.Model = %q, want %q", res.Model, "claude-sonnet-4-observed")
		}
	})

	t.Run("all Stage 2 unrepairable on mixed providers logs aggregate provider summary", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "ruleset-compliance")

		badClaude := &namedProvider{
			name: "claude",
			Provider: provider.NewMockProvider(provider.MockConfig{
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					return `{"bad":"claude"}`, nil
				},
			}),
		}
		badOllama := &namedProvider{
			name: "ollama",
			Provider: provider.NewMockProvider(provider.MockConfig{
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					return `{"bad":"ollama"}`, nil
				},
			}),
		}

		var stderr syncBuffer
		_, err := Run(context.Background(), Request{
			Mode:             evidence.ModeBAR,
			Workspace:        ws,
			Provider:         badClaude,
			Model:            "sonnet",
			Charters:         charters,
			MaxRepairRetries: intPtr(0),
			RoleProviders: map[string]RoleProvider{
				"ruleset-compliance": {Provider: badOllama, Model: "qwen2.5"},
			},
			Stderr: &stderr,
		})
		if err == nil {
			t.Fatalf("expected all-Stage-2-unrepairable error")
		}
		if !strings.Contains(stderr.String(), "provider=mixed (claude, ollama)") {
			t.Fatalf("expected aggregate provider summary in stderr, got:\n%s", stderr.String())
		}
	})
}

func TestRun_MixedCapabilityCAR_InlinePreCheckAndWarnings(t *testing.T) {
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()

	ws := stageCARWorkspace(t, evidence.Caps{
		MaxInlineBytes: 900,
	}, map[string]string{
		"extra1.go": "package main\n// " + strings.Repeat("x", 600) + "\n",
		"extra2.go": "package main\n// " + strings.Repeat("y", 600) + "\n",
	})
	charters := testCharters(t, "intent-requirements", "ruleset-compliance")

	var mu sync.Mutex
	policies := map[string]provider.ToolPolicy{}
	var stage4Prompt string

	toolProv := &namedProvider{
		name: "claude",
		Provider: provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: true,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					mu.Lock()
					policies[cid] = req.ToolPolicy
					mu.Unlock()
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Inspected via tools; clean.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					mu.Lock()
					policies["adjudicator"] = req.ToolPolicy
					stage4Prompt = req.UserPrompt
					mu.Unlock()
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		}),
	}

	inlineProv := &namedProvider{
		name: "ollama",
		Provider: provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: false,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				if bytes.Equal(req.JSONSchema, s2Schema) {
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					mu.Lock()
					policies[cid] = req.ToolPolicy
					mu.Unlock()
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Inspected inline; clean.",
						Findings:            []Finding{},
					}), nil
				}
				return "", fmt.Errorf("unexpected schema on inlineProv")
			},
		}),
	}

	var stderr syncBuffer
	res, err := Run(context.Background(), Request{
		Mode:         evidence.ModeCAR,
		AccessPolicy: AccessAuto,
		Workspace:    ws,
		Provider:     toolProv,
		Charters:     charters,
		RoleProviders: map[string]RoleProvider{
			"ruleset-compliance": {Provider: inlineProv, Model: "qwen2.5"},
		},
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Run mixed-capability CAR failed: %v", err)
	}

	if policies["intent-requirements"] != provider.ToolPolicyReadOnly {
		t.Fatalf("intent-requirements ToolPolicy = %q, want read-only", policies["intent-requirements"])
	}
	if policies["ruleset-compliance"] != provider.ToolPolicyNone {
		t.Fatalf("ruleset-compliance ToolPolicy = %q, want none", policies["ruleset-compliance"])
	}
	if policies["adjudicator"] != provider.ToolPolicyReadOnly {
		t.Fatalf("adjudicator ToolPolicy = %q, want read-only", policies["adjudicator"])
	}

	foundInlineWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "inline pack truncated") {
			foundInlineWarn = true
			break
		}
	}
	if !foundInlineWarn {
		t.Fatalf("expected upfront InlinePack truncation warning in Result.Warnings, got %v", res.Warnings)
	}
	if !strings.Contains(stderr.String(), "inline pack truncated") {
		t.Fatalf("expected inline truncation warning in stderr, got:\n%s", stderr.String())
	}
	if !strings.Contains(stage4Prompt, "inline pack truncated") {
		t.Fatalf("expected inline truncation warning in Stage 4 prompt")
	}
}

func TestRun_MultiAttemptRepairLoop(t *testing.T) {
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()

	t.Run("MaxRepairRetries=0 skips repair cleanly without repair_retry log or after-repair-retry text", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements")

		var s4Calls atomic.Int32
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				if isRepairPrompt(req.SystemPrompt) {
					return "", fmt.Errorf("repair must not be invoked when MaxRepairRetries=0")
				}
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Clean.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					s4Calls.Add(1)
					return `{"bad":"stage4"}`, nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		var stderr syncBuffer
		_, err := Run(context.Background(), Request{
			Mode:             evidence.ModeBAR,
			Workspace:        ws,
			Provider:         prov,
			Charters:         charters,
			MaxRepairRetries: intPtr(0),
			Stderr:           &stderr,
		})
		if err == nil {
			t.Fatalf("expected error on invalid Stage 4 output with MaxRepairRetries=0")
		}
		if s4Calls.Load() != 1 {
			t.Fatalf("expected 1 Stage 4 call, got %d", s4Calls.Load())
		}
		if strings.Contains(err.Error(), "after repair retry") {
			t.Fatalf("error must not say 'after repair retry' when MaxRepairRetries=0, got: %v", err)
		}
		if strings.Contains(stderr.String(), "repair_retry") {
			t.Fatalf("stderr must not log repair_retry when MaxRepairRetries=0, got:\n%s", stderr.String())
		}
	})

	t.Run("MaxRepairRetries=2 feeds attempt #1 error and raw output into attempt #2 prompt", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements")

		var s2Calls atomic.Int32
		var mu sync.Mutex
		var repairPrompts []string

		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					n := s2Calls.Add(1)
					if isRepairPrompt(req.SystemPrompt) {
						mu.Lock()
						repairPrompts = append(repairPrompts, req.UserPrompt)
						mu.Unlock()
					}
					switch n {
					case 1:
						// Initial call fails with distinct raw & error.
						return "", &provider.SchemaValidationError{
							RawOutput: `{"initial_broken":"marker-attempt-0"}`,
							Cause:     errors.New("error-from-attempt-0"),
						}
					case 2:
						// Repair #1 fails with DIFFERENT raw & error.
						return "", &provider.SchemaValidationError{
							RawOutput: `{"repair1_broken":"marker-attempt-1"}`,
							Cause:     errors.New("error-from-attempt-1"),
						}
					case 3:
						// Repair #2 succeeds.
						return mustJSONString(t, Stage2Output{
							NoFindings:          true,
							NoFindingsRationale: "Repaired on attempt 2.",
							Findings:            []Finding{},
						}), nil
					default:
						return "", fmt.Errorf("unexpected call #%d", n)
					}
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		_, err := Run(context.Background(), Request{
			Mode:             evidence.ModeBAR,
			Workspace:        ws,
			Provider:         prov,
			Charters:         charters,
			MaxRepairRetries: intPtr(2),
		})
		if err != nil {
			t.Fatalf("Run with MaxRepairRetries=2 failed: %v", err)
		}
		if s2Calls.Load() != 3 {
			t.Fatalf("expected 3 Stage 2 calls (initial + 2 repairs), got %d", s2Calls.Load())
		}
		if len(repairPrompts) != 2 {
			t.Fatalf("expected 2 repair prompts, got %d", len(repairPrompts))
		}
		if !strings.Contains(repairPrompts[0], "error-from-attempt-0") || !strings.Contains(repairPrompts[0], "marker-attempt-0") {
			t.Fatalf("repair #1 prompt missing attempt 0 error/raw:\n%s", repairPrompts[0])
		}
		if !strings.Contains(repairPrompts[1], "error-from-attempt-1") || !strings.Contains(repairPrompts[1], "marker-attempt-1") {
			t.Fatalf("repair #2 prompt missing attempt 1 error/raw:\n%s", repairPrompts[1])
		}
	})

	t.Run("runtime error on repair attempt #2 fails fast immediately", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements")

		var s2Calls atomic.Int32
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				n := s2Calls.Add(1)
				if n <= 2 {
					return `{"bad":"still-invalid"}`, nil
				}
				return "", fmt.Errorf("%w: transport error on repair #2", provider.ErrTimeout)
			},
		})

		_, err := Run(context.Background(), Request{
			Mode:             evidence.ModeBAR,
			Workspace:        ws,
			Provider:         prov,
			Charters:         charters,
			MaxRepairRetries: intPtr(2),
		})
		if !errors.Is(err, provider.ErrTimeout) {
			t.Fatalf("expected provider.ErrTimeout, got %v", err)
		}
	})
}

func TestNormalizeResult_EstimateAdjudicatorAndRoleFields(t *testing.T) {
	// 1. Adjudicator MUST be cloned even when Selected is empty.
	inEmptySel := Result{
		Estimate: &EstimateSummary{
			RecommendedMode: "car",
			EffectiveMode:   "car",
			TargetKind:      "code",
			ScopeTier:       "small",
			MaxReviewers:    3,
			Selected:        nil,
			Adjudicator: &EstimateSelection{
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

	outEmptySel := NormalizeResult(inEmptySel)
	if outEmptySel.Estimate == nil || outEmptySel.Estimate.Adjudicator == nil {
		t.Fatalf("expected Adjudicator to be cloned even when Selected is empty")
	}
	if outEmptySel.Estimate.Selected == nil || len(outEmptySel.Estimate.Selected) != 0 {
		t.Fatalf("expected non-nil empty Selected, got %#v", outEmptySel.Estimate.Selected)
	}
	adj := outEmptySel.Estimate.Adjudicator
	if adj.Provider != "claude" || adj.Model != "claude-opus" || adj.Access != "read-only" {
		t.Fatalf("Adjudicator role fields not copied: %+v", adj)
	}
	if adj.MatchedSignals == nil || len(adj.MatchedSignals) != 0 {
		t.Fatalf("Adjudicator.MatchedSignals must be normalized to non-nil [], got %#v", adj.MatchedSignals)
	}
	// Mutating input must not affect cloned output.
	inEmptySel.Estimate.Adjudicator.Provider = "MUTATED"
	if outEmptySel.Estimate.Adjudicator.Provider != "claude" {
		t.Fatalf("Adjudicator was not deep-cloned")
	}

	// 2. Selected entries copy Provider/Model/Access cleanly.
	inFull := Result{
		Estimate: &EstimateSummary{
			RecommendedMode: "car",
			EffectiveMode:   "car",
			TargetKind:      "code",
			ScopeTier:       "standard",
			MaxReviewers:    6,
			Selected: []EstimateSelection{
				{
					CharterID:      "security-abuse",
					Group:          "specialist",
					Source:         "builtin",
					Reason:         "matched auth",
					MatchedSignals: []string{"auth"},
					Provider:       "ollama",
					Model:          "qwen2.5",
					Access:         "inline",
				},
			},
		},
	}
	outFull := NormalizeResult(inFull)
	sel := outFull.Estimate.Selected[0]
	if sel.Provider != "ollama" || sel.Model != "qwen2.5" || sel.Access != "inline" {
		t.Fatalf("Selected[0] role fields not copied: %+v", sel)
	}
}

func TestRun_ConcurrentRetryProviderWithSharedSyncStderr(t *testing.T) {
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "ruleset-compliance", "architecture-anti-sprawl")
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()

	var stderr syncBuffer
	var s2Attempts sync.Map

	baseProv := &namedProvider{
		name: "gemini",
		Provider: provider.NewMockProvider(provider.MockConfig{
			Model: "gemini-2.5-flash",
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					val, _ := s2Attempts.LoadOrStore(cid, new(atomic.Int32))
					counter := val.(*atomic.Int32)
					if counter.Add(1) == 1 {
						return "", fmt.Errorf("%w: 429 rate limited", provider.ErrRateLimited)
					}
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Clean after retry.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance", "architecture-anti-sprawl"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		}),
	}

	retryProv, err := provider.NewRetryProvider(baseProv, provider.RetryConfig{
		MaxRetries:     2,
		InitialBackoff: 1 * time.Millisecond,
		MaxBackoff:     5 * time.Millisecond,
		OnRetry: func(attempt, maxRetries int, delay time.Duration, err error) {
			fmt.Fprintf(&stderr, "[skeptics] stage=retry provider=%s attempt=%d/%d delay_ms=%d error=%q\n",
				baseProv.Name(), attempt, maxRetries, delay.Milliseconds(), err.Error())
		},
	})
	if err != nil {
		t.Fatalf("NewRetryProvider: %v", err)
	}

	res, err := Run(context.Background(), Request{
		Mode:           evidence.ModeBAR,
		Workspace:      ws,
		Provider:       retryProv,
		Charters:       charters,
		MaxConcurrency: 3,
		Stderr:         &stderr,
	})
	if err != nil {
		t.Fatalf("Run with concurrent RetryProvider failed: %v", err)
	}
	if res.Provider != "gemini" || res.Model != "gemini-2.5-flash" {
		t.Fatalf("unexpected Result provider/model: %q / %q", res.Provider, res.Model)
	}
	diagOut := stderr.String()
	if !strings.Contains(diagOut, "[skeptics] stage=retry provider=gemini") {
		t.Fatalf("expected retry diagnostic lines in shared stderr, got:\n%s", diagOut)
	}
	if !strings.Contains(diagOut, "[skeptics] stage=stage2") {
		t.Fatalf("expected stage2 diagnostic lines in shared stderr, got:\n%s", diagOut)
	}
}

func TestRun_OnProgressOrderAndSkipAndNilSafe(t *testing.T) {
	ws := stageBARWorkspace(t)
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	t.Run("full_stage2_stage3_stage4", func(t *testing.T) {
		charters := testCharters(t, "intent-requirements", "ruleset-compliance")
		prov := provider.NewMockProvider(provider.MockConfig{
			Model: "mock-progress",
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Gap in "+cid, "spec.md:1", SeverityHigh, ConfidenceHigh, "requirements"),
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					return mustJSONString(t, Stage3Output{
						Challenges: []Challenge{
							{
								TargetFindingID:   "F-001",
								Stance:            StanceSupport,
								Argument:          "Confirmed concrete ambiguity in the spec.",
								Evidence:          "spec.md:1 omits error-handling requirements.",
								RelatedFindingIDs: []string{},
							},
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings: []AdjudicatedItem{
							{
								Title:                 "Consolidated spec gap",
								Finding:               "Consolidated spec gap",
								Location:              "spec.md:1",
								Severity:              SeverityHigh,
								Category:              "requirements",
								Evidence:              "Observed concrete defect at spec.md:1 in staged artifact.",
								FailureScenario:       "Under load at spec.md:1, invalid state causes silent data corruption.",
								Impact:                "Users experience silent corruption and failed audit checks.",
								Recommendation:        "Validate input strictly and fail closed before persisting.",
								Confidence:            ConfidenceHigh,
								EvidenceBasis:         EvidenceBasisVerifiedSource,
								VerificationHint:      "Inspect spec.md:1 for input validation requirements.",
								SourceFindingIDs:      []string{"F-001", "F-002"},
								AdjudicationRationale: "Supported across both independent reviewers.",
							},
						},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		var events []ProgressEvent
		var stages []string
		_, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
			OnProgress: func(ev ProgressEvent) {
				if strings.TrimSpace(ev.Message) == "" {
					t.Errorf("empty progress message for stage %q", ev.Stage)
				}
				events = append(events, ev)
				if len(stages) == 0 || stages[len(stages)-1] != ev.Stage {
					stages = append(stages, ev.Stage)
				}
			},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		want := []string{"stage2", "stage3", "stage4"}
		if !reflect.DeepEqual(stages, want) {
			t.Fatalf("deduplicated OnProgress stages = %v, want %v", stages, want)
		}
		// Verify per-reviewer monotonic counts in stage2 and stage3.
		var s2Completed, s3Completed []int
		for _, ev := range events {
			if ev.Total == 0 {
				continue
			}
			if ev.Total != 2 || ev.TimedOut != 0 {
				t.Fatalf("unexpected event counts: %+v", ev)
			}
			switch ev.Stage {
			case "stage2":
				s2Completed = append(s2Completed, ev.Completed)
			case "stage3":
				s3Completed = append(s3Completed, ev.Completed)
			}
		}
		if !reflect.DeepEqual(s2Completed, []int{1, 2}) {
			t.Fatalf("stage2 completed sequence = %v, want [1 2]", s2Completed)
		}
		if !reflect.DeepEqual(s3Completed, []int{1, 2}) {
			t.Fatalf("stage3 completed sequence = %v, want [1 2]", s3Completed)
		}
	})

	t.Run("skip_stage3_on_zero_findings", func(t *testing.T) {
		charters := testCharters(t, "intent-requirements", "ruleset-compliance")
		prov := provider.NewMockProvider(provider.MockConfig{
			Model: "mock-progress",
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "No concrete issues found.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		var stages []string
		_, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
			OnProgress: func(ev ProgressEvent) {
				if len(stages) == 0 || stages[len(stages)-1] != ev.Stage {
					stages = append(stages, ev.Stage)
				}
			},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		want := []string{"stage2", "stage4"}
		if !reflect.DeepEqual(stages, want) {
			t.Fatalf("OnProgress stages = %v, want %v", stages, want)
		}
	})

	t.Run("skip_stage3_on_single_charter", func(t *testing.T) {
		charters := testCharters(t, "intent-requirements")
		prov := provider.NewMockProvider(provider.MockConfig{
			Model: "mock-progress",
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Single charter finding", "spec.md:1", SeverityMedium, ConfidenceHigh, "requirements"),
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings: []AdjudicatedItem{
							{
								Title:                 "Single charter finding",
								Finding:               "Single charter finding",
								Location:              "spec.md:1",
								Severity:              SeverityMedium,
								Category:              "requirements",
								Evidence:              "Observed concrete defect at spec.md:1 in staged artifact.",
								FailureScenario:       "Under load at spec.md:1, invalid state causes silent data corruption.",
								Impact:                "Users experience silent corruption and failed audit checks.",
								Recommendation:        "Validate input strictly and fail closed before persisting.",
								Confidence:            ConfidenceHigh,
								EvidenceBasis:         EvidenceBasisVerifiedSource,
								VerificationHint:      "Inspect spec.md:1 for single-charter finding.",
								SourceFindingIDs:      []string{"F-001"},
								AdjudicationRationale: "Valid single-charter finding.",
							},
						},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		var stages []string
		_, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
			OnProgress: func(ev ProgressEvent) {
				if len(stages) == 0 || stages[len(stages)-1] != ev.Stage {
					stages = append(stages, ev.Stage)
				}
			},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		want := []string{"stage2", "stage4"}
		if !reflect.DeepEqual(stages, want) {
			t.Fatalf("OnProgress stages = %v, want %v", stages, want)
		}
	})

	t.Run("nil_on_progress_safe", func(t *testing.T) {
		charters := testCharters(t, "intent-requirements")
		prov := provider.NewMockProvider(provider.MockConfig{
			Model: "mock-progress",
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Clean.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		if _, err := Run(context.Background(), Request{
			Mode:       evidence.ModeBAR,
			Workspace:  ws,
			Provider:   prov,
			Charters:   charters,
			OnProgress: nil,
		}); err != nil {
			t.Fatalf("Run with nil OnProgress failed: %v", err)
		}
	})
}

func TestRun_SingleStage2TimeoutDegradesAndEnforcesCoverageGap(t *testing.T) {
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "ruleset-compliance", "hostile-generalist")
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	var stage4UserPrompt string
	prov := provider.NewMockProvider(provider.MockConfig{
		Model: "mock-degrade",
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "ruleset-compliance" {
					return "", fmt.Errorf("%w: reviewer timed out", provider.ErrTimeout)
				}
				return mustJSONString(t, Stage2Output{
					NoFindings: false,
					Findings: []Finding{
						makeValidFinding("Defect from "+cid, "spec.md:1", SeverityHigh, ConfidenceHigh, "requirements"),
					},
				}), nil
			case bytes.Equal(req.JSONSchema, s3Schema):
				return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				stage4UserPrompt = req.UserPrompt
				// Mock Adjudicator intentionally mislabels timed-out charter as "covered".
				return mustJSONString(t, Stage4Output{
					Findings: []AdjudicatedItem{
						{
							Title:                 "Consolidated defect from surviving reviewers",
							Finding:               "Consolidated defect from surviving reviewers",
							Location:              "spec.md:1",
							Severity:              SeverityHigh,
							Category:              "requirements",
							Evidence:              "Observed concrete defect at spec.md:1 in staged artifact.",
							FailureScenario:       "Under load at spec.md:1, invalid state causes silent data corruption.",
							Impact:                "Users experience silent corruption and failed audit checks.",
							Recommendation:        "Validate input strictly and fail closed before persisting.",
							Confidence:            ConfidenceHigh,
							EvidenceBasis:         EvidenceBasisVerifiedSource,
							VerificationHint:      "Inspect spec.md:1 for missing validation guard.",
							SourceFindingIDs:      []string{"F-001", "F-002"},
							AdjudicationRationale: "Supported by both surviving Stage 2 reviewers.",
						},
					},
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance", "hostile-generalist"}, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	var events []ProgressEvent
	res, err := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
		Timeout:   5 * time.Minute,
		OnProgress: func(ev ProgressEvent) {
			events = append(events, ev)
		},
	})
	if err != nil {
		t.Fatalf("expected degraded Stage 2 run to succeed, got error: %v", err)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("expected 1 surviving adjudicated finding, got %d", len(res.Findings))
	}
	if len(res.Flagged) != 1 {
		t.Fatalf("expected 1 FlaggedOutput, got %+v", res.Flagged)
	}
	if res.Flagged[0].Stage != "stage2" || res.Flagged[0].CharterID != "ruleset-compliance" {
		t.Fatalf("unexpected FlaggedOutput: %+v", res.Flagged[0])
	}
	if res.Flagged[0].RawExcerpt != "" {
		t.Fatalf("initial-call timeout must have empty RawExcerpt, got %q", res.Flagged[0].RawExcerpt)
	}
	if !strings.Contains(res.Flagged[0].Error, "5m0s") || !strings.Contains(res.Flagged[0].Error, "raise timeout to allow more time") {
		t.Fatalf("unexpected FlaggedOutput.Error: %q", res.Flagged[0].Error)
	}
	if !strings.Contains(stage4UserPrompt, `"stage2_timed_out":["ruleset-compliance"]`) {
		t.Fatalf("expected stage2_timed_out in Stage 4 user prompt, got:\n%s", stage4UserPrompt)
	}

	// Deterministic overwrite: ruleset-compliance MUST be "gap" despite Adjudicator returning "covered".
	foundGap := false
	for _, cc := range res.CoverageAudit.CharterCoverage {
		if cc.CharterID == "ruleset-compliance" {
			foundGap = true
			if cc.Status != CoverageGap {
				t.Fatalf("expected ruleset-compliance status to be overwritten to gap, got %q", cc.Status)
			}
		}
	}
	if !foundGap {
		t.Fatalf("ruleset-compliance missing from CharterCoverage: %+v", res.CoverageAudit.CharterCoverage)
	}

	foundBlindSpot := false
	for _, bs := range res.CoverageAudit.BlindSpots {
		if bs == "Charter ruleset-compliance timed out in Stage 2" {
			foundBlindSpot = true
		}
	}
	if !foundBlindSpot {
		t.Fatalf("expected Stage 2 timeout blind spot, got %+v", res.CoverageAudit.BlindSpots)
	}

	// Verify ProgressEvent.TimedOut == 1 and Completed == 2 at end of Stage 2.
	var lastS2 ProgressEvent
	for _, ev := range events {
		if ev.Stage == "stage2" && ev.Total > 0 {
			lastS2 = ev
		}
	}
	if lastS2.Completed != 2 || lastS2.TimedOut != 1 || lastS2.Total != 3 {
		t.Fatalf("last stage2 progress event = %+v, want Completed=2 TimedOut=1 Total=3", lastS2)
	}

	// Direct unit check of enforceDegradationAudit when Adjudicator omits the charter entry or audit is nil.
	t.Run("enforceDegradationAudit_inserts_missing_and_nil_safe", func(t *testing.T) {
		enforceDegradationAudit(nil, []string{"x"}, []string{"y"}) // must not panic

		audit := CoverageAudit{
			OverallAssessment: "Partial.",
			CharterCoverage: []CharterCoverage{
				{CharterID: "intent-requirements", Status: CoverageCovered, Notes: "Complete."},
			},
		}
		enforceDegradationAudit(&audit, []string{"ruleset-compliance"}, []string{"hostile-generalist"})
		if len(audit.CharterCoverage) != 2 {
			t.Fatalf("expected missing charter entry to be inserted, got %+v", audit.CharterCoverage)
		}
		inserted := audit.CharterCoverage[1]
		if inserted.CharterID != "ruleset-compliance" || inserted.Status != CoverageGap || strings.TrimSpace(inserted.Notes) == "" {
			t.Fatalf("unexpected inserted CharterCoverage: %+v", inserted)
		}
		wantBS := []string{
			"Charter ruleset-compliance timed out in Stage 2",
			"Charter hostile-generalist timed out in Stage 3",
		}
		if !reflect.DeepEqual(audit.BlindSpots, wantBS) {
			t.Fatalf("BlindSpots = %v, want %v", audit.BlindSpots, wantBS)
		}
	})
}

func TestRun_Stage2QuorumFailure(t *testing.T) {
	ws := stageBARWorkspace(t)
	s2Schema := Stage2Schema()

	cases := []struct {
		name           string
		charterIDs     []string
		timedOutIDs    map[string]bool
		wantMinQuorum  int
		wantValidCount int
	}{
		{
			name: "5_of_6_stage2_timeouts_fails_quorum",
			charterIDs: []string{
				"intent-requirements",
				"ruleset-compliance",
				"architecture-anti-sprawl",
				"hostile-generalist",
				"security-abuse",
				"concurrency-distributed",
			},
			timedOutIDs: map[string]bool{
				"ruleset-compliance":       true,
				"architecture-anti-sprawl": true,
				"hostile-generalist":       true,
				"security-abuse":           true,
				"concurrency-distributed":        true,
			},
			wantMinQuorum:  3,
			wantValidCount: 1,
		},
		{
			name:       "2_of_3_stage2_timeouts_fails_quorum",
			charterIDs: []string{"intent-requirements", "ruleset-compliance", "hostile-generalist"},
			timedOutIDs: map[string]bool{
				"ruleset-compliance": true,
				"hostile-generalist": true,
			},
			wantMinQuorum:  2,
			wantValidCount: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			charters := testCharters(t, tc.charterIDs...)
			prov := provider.NewMockProvider(provider.MockConfig{
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					if !bytes.Equal(req.JSONSchema, s2Schema) {
						return "", fmt.Errorf("unexpected non-stage2 call when quorum failed")
					}
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if tc.timedOutIDs[cid] {
						return "", fmt.Errorf("%w: simulated timeout for %s", provider.ErrTimeout, cid)
					}
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Clean.",
						Findings:            []Finding{},
					}), nil
				},
			})

			_, err := Run(context.Background(), Request{
				Mode:      evidence.ModeBAR,
				Workspace: ws,
				Provider:  prov,
				Charters:  charters,
				Timeout:   3 * time.Minute,
			})
			if !errors.Is(err, provider.ErrTimeout) {
				t.Fatalf("expected wrapped provider.ErrTimeout on quorum failure, got %v", err)
			}
			msg := err.Error()
			wantQuorumStr := fmt.Sprintf("(%d/%d valid, need >= %d)", tc.wantValidCount, len(tc.charterIDs), tc.wantMinQuorum)
			for _, substr := range []string{"stage2", wantQuorumStr, "timed_out=[", "3m0s", "raise timeout to allow more time"} {
				if !strings.Contains(msg, substr) {
					t.Errorf("quorum error missing %q: %s", substr, msg)
				}
			}
			for id := range tc.timedOutIDs {
				if !strings.Contains(msg, id) {
					t.Errorf("quorum error missing timed-out charter %q: %s", id, msg)
				}
			}
		})
	}
}

func TestRun_Stage2AllFailedMixed(t *testing.T) {
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "ruleset-compliance")
	zeroRetries := 0

	prov := provider.NewMockProvider(provider.MockConfig{
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			cid := charterIDFromSystemPrompt(req.SystemPrompt)
			if cid == "intent-requirements" {
				return "", fmt.Errorf("%w: timed out", provider.ErrTimeout)
			}
			return `{"broken":"output"}`, nil
		},
	})

	_, err := Run(context.Background(), Request{
		Mode:             evidence.ModeBAR,
		Workspace:        ws,
		Provider:         prov,
		Charters:         charters,
		Timeout:          4 * time.Minute,
		MaxRepairRetries: &zeroRetries,
	})
	if !errors.Is(err, provider.ErrTimeout) {
		t.Fatalf("expected mixed all-failed Stage 2 to wrap provider.ErrTimeout, got %v", err)
	}
	msg := err.Error()
	for _, substr := range []string{
		"stage2",
		"(0/2 valid, need >= 1)",
		"timed_out=[intent-requirements]",
		"unrepairable=[ruleset-compliance]",
		"4m0s",
		"raise timeout to allow more time",
	} {
		if !strings.Contains(msg, substr) {
			t.Errorf("mixed Stage 2 error missing %q: %s", substr, msg)
		}
	}
}

func TestRun_Stage3SingleAndAllTimeoutsCompleteStage4(t *testing.T) {
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "ruleset-compliance", "hostile-generalist")
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	runCase := func(t *testing.T, s3Timeouts map[string]bool) Result {
		t.Helper()
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Issue from "+cid, "spec.md:1", SeverityHigh, ConfidenceHigh, "requirements"),
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if s3Timeouts[cid] {
						return "", fmt.Errorf("%w: stage3 timeout for %s", provider.ErrTimeout, cid)
					}
					return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings: []AdjudicatedItem{
							{
								Title:                 "Consolidated Stage 2 findings",
								Finding:               "Consolidated Stage 2 findings",
								Location:              "spec.md:1",
								Severity:              SeverityHigh,
								Category:              "requirements",
								Evidence:              "Observed concrete defect at spec.md:1 in staged artifact.",
								FailureScenario:       "Under load at spec.md:1, invalid state causes silent data corruption.",
								Impact:                "Users experience silent corruption and failed audit checks.",
								Recommendation:        "Validate input strictly and fail closed before persisting.",
								Confidence:            ConfidenceHigh,
								EvidenceBasis:         EvidenceBasisVerifiedSource,
								VerificationHint:      "Inspect spec.md:1 for consolidated Stage 2 defect.",
								SourceFindingIDs:      []string{"F-001", "F-002", "F-003"},
								AdjudicationRationale: "Preserved from Stage 2.",
							},
						},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance", "hostile-generalist"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
			Timeout:   3 * time.Minute,
		})
		if err != nil {
			t.Fatalf("expected Stage 3 timeout(s) to still complete Stage 4, got error: %v", err)
		}
		return res
	}

	t.Run("single_stage3_timeout", func(t *testing.T) {
		res := runCase(t, map[string]bool{"hostile-generalist": true})
		if len(res.Findings) != 1 {
			t.Fatalf("expected 1 finding preserved, got %d", len(res.Findings))
		}
		if len(res.Flagged) != 1 || res.Flagged[0].Stage != "stage3" || res.Flagged[0].CharterID != "hostile-generalist" {
			t.Fatalf("unexpected Flagged: %+v", res.Flagged)
		}
		foundBS := false
		for _, bs := range res.CoverageAudit.BlindSpots {
			if bs == "Charter hostile-generalist timed out in Stage 3" {
				foundBS = true
			}
		}
		if !foundBS {
			t.Fatalf("expected Stage 3 blind spot, got %+v", res.CoverageAudit.BlindSpots)
		}
		for _, w := range res.Warnings {
			if strings.Contains(w, "all Stage 3 challengers timed out") {
				t.Fatalf("unexpected all-timed-out warning on single timeout: %v", res.Warnings)
			}
		}
	})

	t.Run("all_stage3_timeouts", func(t *testing.T) {
		res := runCase(t, map[string]bool{
			"intent-requirements": true,
			"ruleset-compliance":  true,
			"hostile-generalist":  true,
		})
		if len(res.Findings) != 1 {
			t.Fatalf("expected Stage 2 findings preserved when all Stage 3 time out, got %d", len(res.Findings))
		}
		if len(res.Flagged) != 3 {
			t.Fatalf("expected 3 Stage 3 FlaggedOutputs, got %d", len(res.Flagged))
		}
		foundWarn := false
		for _, w := range res.Warnings {
			if w == "all Stage 3 challengers timed out; challenge round skipped" {
				foundWarn = true
			}
		}
		if !foundWarn {
			t.Fatalf("expected prominent all-Stage-3-timed-out warning, got %+v", res.Warnings)
		}
		foundAllBS := false
		for _, bs := range res.CoverageAudit.BlindSpots {
			if bs == "All Stage 3 challengers timed out" {
				foundAllBS = true
			}
		}
		if !foundAllBS {
			t.Fatalf("expected 'All Stage 3 challengers timed out' in BlindSpots, got %+v", res.CoverageAudit.BlindSpots)
		}
	})
}

func TestRun_Stage4TimeoutRichError(t *testing.T) {
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements")
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()

	prov := provider.NewMockProvider(provider.MockConfig{
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				return mustJSONString(t, Stage2Output{
					NoFindings:          true,
					NoFindingsRationale: "Clean.",
					Findings:            []Finding{},
				}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				return "", fmt.Errorf("%w: adjudicator deadline exceeded", provider.ErrTimeout)
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	_, err := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
		Timeout:   6 * time.Minute,
	})
	if !errors.Is(err, provider.ErrTimeout) {
		t.Fatalf("expected wrapped provider.ErrTimeout from Stage 4, got %v", err)
	}
	msg := err.Error()
	for _, substr := range []string{"stage=stage4", "charter=adjudicator", "6m0s", "raise timeout to allow more time"} {
		if !strings.Contains(msg, substr) {
			t.Errorf("Stage 4 timeout error missing %q: %s", substr, msg)
		}
	}
}

func TestRun_OuterCancelDoesNotDegrade(t *testing.T) {
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "ruleset-compliance", "hostile-generalist")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	prov := provider.NewMockProvider(provider.MockConfig{
		ResponseFunc: func(reqCtx context.Context, req provider.InvokeRequest) (string, error) {
			cid := charterIDFromSystemPrompt(req.SystemPrompt)
			if cid == "intent-requirements" {
				// Cancel outer ctx right before returning ErrTimeout; must fail fast, never degrade.
				cancel()
				return "", fmt.Errorf("%w: canceled by outer context", provider.ErrTimeout)
			}
			<-reqCtx.Done()
			return "", reqCtx.Err()
		},
	})

	_, err := Run(ctx, Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled when outer ctx is canceled, got %v", err)
	}
}

func TestABDegradedPanelWorkRetention(t *testing.T) {
	ws := stageBARWorkspace(t)
	charterIDs := []string{
		"intent-requirements",
		"ruleset-compliance",
		"architecture-anti-sprawl",
		"hostile-generalist",
		"security-abuse",
		"concurrency-distributed",
	}
	charters := testCharters(t, charterIDs...)
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	buildProvider := func(failErr error) provider.Provider {
		return provider.NewMockProvider(provider.MockConfig{
			Model: "mock-ab",
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == "concurrency-distributed" {
						return "", failErr
					}
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Defect from "+cid, "spec.md:"+cid, SeverityHigh, ConfidenceHigh, "requirements"),
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					items := make([]AdjudicatedItem, 0, 5)
					for idx := 1; idx <= 5; idx++ {
						fid := fmt.Sprintf("F-%03d", idx)
						items = append(items, AdjudicatedItem{
							Title:                 "Retained finding " + fid,
							Finding:               "Retained finding " + fid,
							Location:              fmt.Sprintf("spec.md:%d", idx),
							Severity:              SeverityHigh,
							Category:              "requirements",
							Evidence:              "Observed concrete defect at spec.md in staged artifact.",
							FailureScenario:       "Under load, invalid state causes silent data corruption.",
							Impact:                "Users experience silent corruption and failed audit checks.",
							Recommendation:        "Validate input strictly and fail closed before persisting.",
							Confidence:            ConfidenceHigh,
							EvidenceBasis:         EvidenceBasisVerifiedSource,
							VerificationHint:      fmt.Sprintf("Inspect spec.md:%d for retained defect.", idx),
							SourceFindingIDs:      []string{fid},
							AdjudicationRationale: "Confirmed by surviving reviewer.",
						})
					}
					return mustJSONString(t, Stage4Output{
						Findings:      items,
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit(charterIDs, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})
	}

	// Arm A (Degraded single timeout): 5/6 (83.3%) findings retained + deterministic gap.
	resTimeout, err := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  buildProvider(fmt.Errorf("%w: single reviewer timeout", provider.ErrTimeout)),
		Charters:  charters,
		Timeout:   3 * time.Minute,
	})
	if err != nil {
		t.Fatalf("Arm A (single timeout) should succeed with degraded panel, got error: %v", err)
	}
	retainedTimeout := len(resTimeout.Findings)
	if retainedTimeout != 5 {
		t.Fatalf("Arm A retained %d/6 findings, want 5/6", retainedTimeout)
	}
	gapRecorded := false
	for _, cc := range resTimeout.CoverageAudit.CharterCoverage {
		if cc.CharterID == "concurrency-distributed" && cc.Status == CoverageGap {
			gapRecorded = true
		}
	}
	if !gapRecorded {
		t.Fatalf("Arm A expected deterministic gap for concurrency-distributed, got %+v", resTimeout.CoverageAudit.CharterCoverage)
	}

	// Arm B (Fatal ErrAuth): fail-fast, 0/6 retained.
	resAuth, errAuth := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  buildProvider(fmt.Errorf("%w: invalid credentials", provider.ErrAuth)),
		Charters:  charters,
		Timeout:   3 * time.Minute,
	})
	if !errors.Is(errAuth, provider.ErrAuth) {
		t.Fatalf("Arm B (fatal ErrAuth) expected provider.ErrAuth, got %v", errAuth)
	}
	retainedAuth := len(resAuth.Findings)
	if retainedAuth != 0 {
		t.Fatalf("Arm B retained %d/6 findings, want 0/6", retainedAuth)
	}

	// Arm C (M7.1 Transient Timeout + 1 bounded retry): recovers to 6/6 (100.0%), 0 gaps!
	var transientCalls atomic.Int32
	transientProv := provider.NewMockProvider(provider.MockConfig{
		Model: "mock-ab",
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "concurrency-distributed" && transientCalls.Add(1) == 1 {
					return "", fmt.Errorf("%w: transient single reviewer stall", provider.ErrTimeout)
				}
				return mustJSONString(t, Stage2Output{
					NoFindings: false,
					Findings: []Finding{
						makeValidFinding("Defect from "+cid, "spec.md:"+cid, SeverityHigh, ConfidenceHigh, "requirements"),
					},
				}), nil
			case bytes.Equal(req.JSONSchema, s3Schema):
				return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				items := make([]AdjudicatedItem, 0, 6)
				for idx := 1; idx <= 6; idx++ {
					fid := fmt.Sprintf("F-%03d", idx)
					items = append(items, AdjudicatedItem{
						Title:                 "Recovered finding " + fid,
						Finding:               "Recovered finding " + fid,
						Location:              fmt.Sprintf("spec.md:%d", idx),
						Severity:              SeverityHigh,
						Category:              "requirements",
						Evidence:              "Observed concrete defect at spec.md in staged artifact.",
						FailureScenario:       "Under load, invalid state causes silent data corruption.",
						Impact:                "Users experience silent corruption and failed audit checks.",
						Recommendation:        "Validate input strictly and fail closed before persisting.",
						Confidence:            ConfidenceHigh,
						EvidenceBasis:         EvidenceBasisVerifiedSource,
						VerificationHint:      fmt.Sprintf("Inspect spec.md:%d for recovered defect.", idx),
						SourceFindingIDs:      []string{fid},
						AdjudicationRationale: "Confirmed after bounded timeout retry.",
					})
				}
				return mustJSONString(t, Stage4Output{
					Findings:      items,
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit(charterIDs, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})
	resRecovered, errRecovered := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  transientProv,
		Charters:  charters,
		Timeout:   3 * time.Minute,
	})
	if errRecovered != nil {
		t.Fatalf("Arm C (transient timeout + 1 retry) should recover cleanly, got error: %v", errRecovered)
	}
	if len(resRecovered.Findings) != 6 || len(resRecovered.Flagged) != 0 {
		t.Fatalf("Arm C got findings=%d flagged=%d, want 6 findings and 0 flagged", len(resRecovered.Findings), len(resRecovered.Flagged))
	}
	if gotCalls := transientCalls.Load(); gotCalls != 2 {
		t.Fatalf("Arm C expected 2 Stage 2 attempts (1 timeout + 1 retry) for concurrency-distributed, got %d", gotCalls)
	}

	// Arm D (MaxTimeoutRetries = 0): disables retry, calls once and degrades immediately to 5/6.
	var noRetryCalls atomic.Int32
	noRetryProv := provider.NewMockProvider(provider.MockConfig{
		Model: "mock-ab",
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "concurrency-distributed" {
					noRetryCalls.Add(1)
					return "", fmt.Errorf("%w: single timeout with retries disabled", provider.ErrTimeout)
				}
				return mustJSONString(t, Stage2Output{
					NoFindings: false,
					Findings: []Finding{
						makeValidFinding("Defect from "+cid, "spec.md:"+cid, SeverityHigh, ConfidenceHigh, "requirements"),
					},
				}), nil
			case bytes.Equal(req.JSONSchema, s3Schema):
				return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				items := make([]AdjudicatedItem, 0, 5)
				for idx := 1; idx <= 5; idx++ {
					fid := fmt.Sprintf("F-%03d", idx)
					items = append(items, AdjudicatedItem{
						Title:                 "Retained finding " + fid,
						Finding:               "Retained finding " + fid,
						Location:              fmt.Sprintf("spec.md:%d", idx),
						Severity:              SeverityHigh,
						Category:              "requirements",
						Evidence:              "Observed concrete defect at spec.md in staged artifact.",
						FailureScenario:       "Under load, invalid state causes silent data corruption.",
						Impact:                "Users experience silent corruption and failed audit checks.",
						Recommendation:        "Validate input strictly and fail closed before persisting.",
						Confidence:            ConfidenceHigh,
						EvidenceBasis:         EvidenceBasisVerifiedSource,
						VerificationHint:      fmt.Sprintf("Inspect spec.md:%d for retained defect.", idx),
						SourceFindingIDs:      []string{fid},
						AdjudicationRationale: "Confirmed despite retries disabled.",
					})
				}
				return mustJSONString(t, Stage4Output{
					Findings:      items,
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit(charterIDs, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})
	zeroTimeoutRetries := 0
	resNoRetry, errNoRetry := Run(context.Background(), Request{
		Mode:              evidence.ModeBAR,
		Workspace:         ws,
		Provider:          noRetryProv,
		Charters:          charters,
		Timeout:           3 * time.Minute,
		MaxTimeoutRetries: &zeroTimeoutRetries,
	})
	if errNoRetry != nil {
		t.Fatalf("Arm D (MaxTimeoutRetries=0) should degrade cleanly, got error: %v", errNoRetry)
	}
	if len(resNoRetry.Findings) != 5 || noRetryCalls.Load() != 1 {
		t.Fatalf("Arm D got findings=%d attempts=%d, want 5 findings and 1 attempt", len(resNoRetry.Findings), noRetryCalls.Load())
	}

	// Guard checks: MaxTimeoutRetries out of range [0, 1] fails validation.
	for _, badRetries := range []int{-1, 2} {
		v := badRetries
		if _, err := Run(context.Background(), Request{
			Mode:              evidence.ModeBAR,
			Workspace:         ws,
			Provider:          transientProv,
			Charters:          charters,
			MaxTimeoutRetries: &v,
		}); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for MaxTimeoutRetries=%d, got %v", v, err)
		}
	}

	t.Logf("A/B Work Retention (6-reviewer panel): fatal_baseline=%d/6 (%.1f%%) | persistent_timeout_degraded=%d/6 (%.1f%%, gap=%v) | transient_timeout_retry=%d/6 (%.1f%%, attempts=%d)",
		retainedAuth, float64(retainedAuth)/6.0*100.0,
		retainedTimeout, float64(retainedTimeout)/6.0*100.0, gapRecorded,
		len(resRecovered.Findings), float64(len(resRecovered.Findings))/6.0*100.0, transientCalls.Load())
}

func TestRun_Stage2PartialUnrepairableWithoutTimeoutStillCompletes(t *testing.T) {
	ws := stageBARWorkspace(t)
	charterIDs := []string{"intent-requirements", "ruleset-compliance", "hostile-generalist"}
	charters := testCharters(t, charterIDs...)
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()

	prov := provider.NewMockProvider(provider.MockConfig{
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "intent-requirements" {
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Valid surviving finding", "spec.md:10", SeverityHigh, ConfidenceHigh, "requirements"),
						},
					}), nil
				}
				// 2 of 3 charters return unrepairable garbage with ZERO timeouts.
				return "not valid json at all", nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				return mustJSONString(t, Stage4Output{
					Findings: []AdjudicatedItem{
						{
							Title:                 "Valid surviving finding",
							Finding:               "Valid surviving finding",
							Location:              "spec.md:10",
							Severity:              SeverityHigh,
							Category:              "requirements",
							Evidence:              "Observed concrete defect at spec.md:10 in staged artifact.",
							FailureScenario:       "Under load at spec.md:10, invalid state causes silent corruption.",
							Impact:                "Users experience silent corruption and failed audit checks.",
							Recommendation:        "Validate input strictly and fail closed before persisting.",
							Confidence:            ConfidenceHigh,
							EvidenceBasis:         EvidenceBasisVerifiedSource,
							VerificationHint:      "Inspect spec.md:10 for missing validation guard.",
							SourceFindingIDs:      []string{"F-001"},
							AdjudicationRationale: "Upheld from surviving reviewer.",
						},
					},
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit(charterIDs, map[string]CoverageStatus{"ruleset-compliance": CoverageUnrepairable, "hostile-generalist": CoverageUnrepairable}),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	zeroRetries := 0
	res, err := Run(context.Background(), Request{
		Mode:             evidence.ModeBAR,
		Workspace:        ws,
		Provider:         prov,
		Charters:         charters,
		MaxRepairRetries: &zeroRetries,
	})
	if err != nil {
		t.Fatalf("expected 1/3 valid + 2/3 unrepairable (0 timeouts) to complete, got error: %v", err)
	}
	if len(res.Findings) != 1 || len(res.Flagged) != 2 {
		t.Fatalf("got findings=%d flagged=%d, want 1 finding and 2 flagged", len(res.Findings), len(res.Flagged))
	}
}

func TestRun_BARProvenanceUpgradeAndMixedMerge(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	t.Run("single target_text_only source cannot be upgraded to verified_source/high in BAR", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements")
		charterIDs := []string{"intent-requirements"}
		originalRationale := "Original adjudicator rationale must remain untouched."

		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: false,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					f := makeValidFinding("Unverified external claim", "spec.md:12", SeverityHigh, ConfidenceHigh, "correctness")
					f.EvidenceBasis = EvidenceBasisTargetTextOnly
					f.VerificationHint = "Run git grep for authMiddleware in the repo to verify."
					return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					item := makeAdjudicatedItem("Unverified external claim", "spec.md:12", SeverityHigh, ConfidenceHigh, []string{"F-001"})
					item.EvidenceBasis = EvidenceBasisVerifiedSource // attempted upgrade in BAR!
					item.AdjudicationRationale = originalRationale
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{item},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit(charterIDs, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if len(res.Findings) != 1 {
			t.Fatalf("expected 1 finding, got %d", len(res.Findings))
		}
		got := res.Findings[0]
		if got.ID != "A-001" {
			t.Fatalf("expected ID A-001, got %q", got.ID)
		}
		if got.EvidenceBasis != EvidenceBasisTargetTextOnly {
			t.Fatalf("expected BAR provenance guard to force target_text_only, got %q", got.EvidenceBasis)
		}
		if got.Confidence != ConfidenceMedium {
			t.Fatalf("expected deterministic cap to medium, got %q", got.Confidence)
		}
		if got.AdjudicationRationale != originalRationale {
			t.Fatalf("AdjudicationRationale must remain untouched, got %q", got.AdjudicationRationale)
		}
		capWarnings := 0
		for _, w := range res.Warnings {
			if strings.Contains(w, "A-001") && strings.Contains(strings.ToLower(w), "target_text_only") {
				capWarnings++
			}
		}
		if capWarnings != 1 {
			t.Fatalf("expected exactly 1 cap warning naming A-001, got %d; warnings=%v", capWarnings, res.Warnings)
		}
	})

	t.Run("mixed-basis merge in BAR downgrades to target_text_only/medium", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "hostile-generalist")
		charterIDs := []string{"intent-requirements", "hostile-generalist"}

		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: false,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == "intent-requirements" {
						f := makeValidFinding("Spec contract gap", "spec.md:10", SeverityHigh, ConfidenceHigh, "requirements")
						f.EvidenceBasis = EvidenceBasisVerifiedSource
						return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
					}
					f := makeValidFinding("External caller assumption", "spec.md:20", SeverityHigh, ConfidenceMedium, "correctness")
					f.EvidenceBasis = EvidenceBasisTargetTextOnly
					return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					// Stage 4 merges F-001 (verified_source) + F-002 (target_text_only) and attempts verified_source/high.
					item := makeAdjudicatedItem("Merged claim", "spec.md:10", SeverityHigh, ConfidenceHigh, []string{"F-001", "F-002"})
					item.EvidenceBasis = EvidenceBasisVerifiedSource
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{item},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit(charterIDs, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if len(res.Findings) != 1 {
			t.Fatalf("expected 1 merged finding, got %d", len(res.Findings))
		}
		if res.Findings[0].EvidenceBasis != EvidenceBasisTargetTextOnly {
			t.Fatalf("expected mixed-basis BAR merge to be forced to target_text_only, got %q", res.Findings[0].EvidenceBasis)
		}
		if res.Findings[0].Confidence != ConfidenceMedium {
			t.Fatalf("expected mixed-basis BAR merge to be capped at medium, got %q", res.Findings[0].Confidence)
		}
	})

	t.Run("A-007: mixed-basis provenance guard catches target_text_only in first, middle, last, and S3-* positions", func(t *testing.T) {
		sourceBasis := map[string]EvidenceBasis{
			"F-001":  EvidenceBasisTargetTextOnly,
			"F-002":  EvidenceBasisVerifiedSource,
			"F-003":  EvidenceBasisVerifiedSource,
			"S3-001": EvidenceBasisTargetTextOnly,
		}
		cases := []struct {
			name string
			ids  []string
		}{
			{"first", []string{"F-001", "F-002", "F-003"}},
			{"middle", []string{"F-002", "F-001", "F-003"}},
			{"last", []string{"F-002", "F-003", "F-001"}},
			{"with_S3", []string{"F-002", "S3-001"}},
		}
		for _, tc := range cases {
			item := makeAdjudicatedItem("Merged "+tc.name, "spec.md:10", SeverityHigh, ConfidenceHigh, tc.ids)
			item.EvidenceBasis = EvidenceBasisVerifiedSource
			out := Stage4Output{Findings: []AdjudicatedItem{item}}
			enforceEvidenceBasisProvenance(&out, sourceBasis, false)
			if out.Findings[0].EvidenceBasis != EvidenceBasisTargetTextOnly {
				t.Fatalf("case %s (%v): expected target_text_only, got %q", tc.name, tc.ids, out.Findings[0].EvidenceBasis)
			}
		}
	})
}

func TestRun_CARToolsEnabledAdjudicatorPromotion(t *testing.T) {
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()

	ws := stageCARWorkspace(t, evidence.DefaultCaps(), nil)
	charters := testCharters(t, "intent-requirements")
	charterIDs := []string{"intent-requirements"}

	prov := provider.NewMockProvider(provider.MockConfig{
		SupportsReadOnlyTools: true,
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				f := makeValidFinding("Suspected missing guard", "main.go:3", SeverityHigh, ConfidenceMedium, "correctness")
				f.EvidenceBasis = EvidenceBasisTargetTextOnly
				return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				// CAR tools-enabled adjudicator verifies source and promotes to verified_source/high.
				item := makeAdjudicatedItem("Verified missing guard", "main.go:3", SeverityHigh, ConfidenceHigh, []string{"F-001"})
				item.EvidenceBasis = EvidenceBasisVerifiedSource
				return mustJSONString(t, Stage4Output{
					Findings:      []AdjudicatedItem{item},
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit(charterIDs, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	res, err := Run(context.Background(), Request{
		Mode:      evidence.ModeCAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(res.Findings))
	}
	if res.Findings[0].EvidenceBasis != EvidenceBasisVerifiedSource || res.Findings[0].Confidence != ConfidenceHigh {
		t.Fatalf("expected CAR tools-enabled promotion to preserve verified_source/high, got %q/%q",
			res.Findings[0].EvidenceBasis, res.Findings[0].Confidence)
	}
	for _, w := range res.Warnings {
		if strings.Contains(strings.ToLower(w), "target_text_only") {
			t.Fatalf("expected 0 cap warnings for CAR verified promotion, got warning: %q", w)
		}
	}
}

func TestRun_InSpecBARDefectHighConfidencePreserved(t *testing.T) {
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()

	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements")
	charterIDs := []string{"intent-requirements"}

	prov := provider.NewMockProvider(provider.MockConfig{
		SupportsReadOnlyTools: false,
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				f := makeValidFinding("Internal spec contradiction", "spec.md:3", SeverityHigh, ConfidenceHigh, "requirements")
				f.EvidenceBasis = EvidenceBasisVerifiedSource
				return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				item := makeAdjudicatedItem("Internal spec contradiction", "spec.md:3", SeverityHigh, ConfidenceHigh, []string{"F-001"})
				item.EvidenceBasis = EvidenceBasisVerifiedSource
				return mustJSONString(t, Stage4Output{
					Findings:      []AdjudicatedItem{item},
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit(charterIDs, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	res, err := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(res.Findings))
	}
	if res.Findings[0].EvidenceBasis != EvidenceBasisVerifiedSource || res.Findings[0].Confidence != ConfidenceHigh {
		t.Fatalf("expected in-spec BAR verified_source/high to remain uncapped, got %q/%q",
			res.Findings[0].EvidenceBasis, res.Findings[0].Confidence)
	}
	for _, w := range res.Warnings {
		if strings.Contains(strings.ToLower(w), "target_text_only") {
			t.Fatalf("expected 0 cap warnings for verified_source BAR defect, got: %q", w)
		}
	}
}

func TestNormalizeResult_ConfidenceCapReorderingAndIdempotency(t *testing.T) {
	itemA := makeAdjudicatedItem("Item A (target text only)", "a.md:1", SeverityHigh, ConfidenceHigh, []string{"F-001"})
	itemA.EvidenceBasis = EvidenceBasisTargetTextOnly

	itemB := makeAdjudicatedItem("Item B (verified source)", "z.md:99", SeverityHigh, ConfidenceHigh, []string{"F-002"})
	itemB.EvidenceBasis = EvidenceBasisVerifiedSource

	in := Result{
		Mode:     evidence.ModeBAR,
		Charters: []string{"intent-requirements"},
		Findings: []AdjudicatedItem{itemA, itemB},
	}

	norm, cappedIDs := normalizeResult(in)
	if len(norm.Findings) != 2 {
		t.Fatalf("expected 2 findings, got %d", len(norm.Findings))
	}
	// Item B (high) must now sort ahead of Item A (capped to medium), even though "a.md:1" < "z.md:99".
	if norm.Findings[0].Finding != "Item B (verified source)" || norm.Findings[0].ID != "A-001" || norm.Findings[0].Confidence != ConfidenceHigh {
		t.Fatalf("expected Item B as A-001 (high), got %+v", norm.Findings[0])
	}
	if norm.Findings[1].Finding != "Item A (target text only)" || norm.Findings[1].ID != "A-002" || norm.Findings[1].Confidence != ConfidenceMedium {
		t.Fatalf("expected Item A as A-002 (medium), got %+v", norm.Findings[1])
	}
	if !reflect.DeepEqual(cappedIDs, []string{"A-002"}) {
		t.Fatalf("expected post-sort capped IDs [A-002], got %v", cappedIDs)
	}

	// Idempotency: NormalizeResult(NormalizeResult(in)) must be byte-identical.
	once := NormalizeResult(in)
	twice := NormalizeResult(once)
	if !bytes.Equal(mustJSON(t, once), mustJSON(t, twice)) {
		t.Fatalf("NormalizeResult is not idempotent:\nonce=%s\ntwice=%s", mustJSON(t, once), mustJSON(t, twice))
	}

	// End-to-end Run() warning must also report post-sort ID A-002.
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "hostile-generalist")
	charterIDs := []string{"intent-requirements", "hostile-generalist"}
	prov := provider.NewMockProvider(provider.MockConfig{
		SupportsReadOnlyTools: false,
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "intent-requirements" {
					f := makeValidFinding("Item A (target text only)", "a.md:1", SeverityHigh, ConfidenceHigh, "correctness")
					f.EvidenceBasis = EvidenceBasisTargetTextOnly
					return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
				}
				f := makeValidFinding("Item B (verified source)", "z.md:99", SeverityHigh, ConfidenceHigh, "correctness")
				f.EvidenceBasis = EvidenceBasisVerifiedSource
				return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
			case bytes.Equal(req.JSONSchema, s3Schema):
				return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				// Under calibrated Stage 2 indexing, verified_source/high (Item B) is F-001
				// and target_text_only/high (Item A, calibrated medium) is F-002.
				runItemA := itemA
				runItemA.SourceFindingIDs = []string{"F-002"}
				runItemB := itemB
				runItemB.SourceFindingIDs = []string{"F-001"}
				return mustJSONString(t, Stage4Output{
					Findings:      []AdjudicatedItem{runItemA, runItemB},
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit(charterIDs, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})
	runRes, err := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	foundPostSortWarning := false
	for _, w := range runRes.Warnings {
		if strings.Contains(w, "A-002") && !strings.Contains(w, "A-001") {
			foundPostSortWarning = true
		}
	}
	if !foundPostSortWarning {
		t.Fatalf("expected Run() warning to name post-sort ID A-002 (not A-001), got warnings=%v", runRes.Warnings)
	}
}

func TestRun_Stage3NewFindingsHappyPathAndBARNoToolsBound(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	t.Run("CAR tools-enabled verified S3-001 promoted and adjudicated", func(t *testing.T) {
		ws := stageCARWorkspace(t, evidence.DefaultCaps(), nil)
		charters := testCharters(t, "intent-requirements", "hostile-generalist")
		charterIDs := []string{"intent-requirements", "hostile-generalist"}

		var capturedStage4Prompt string
		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: true,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					f := makeValidFinding("Stage 2 defect from "+cid, "main.go:3", SeverityHigh, ConfidenceHigh, "correctness")
					return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == "hostile-generalist" {
						nf := makeValidFinding("Emergent cross-finding deadlock", "main.go:3", SeverityHigh, ConfidenceHigh, "concurrency")
						nf.EvidenceBasis = EvidenceBasisVerifiedSource
						return mustJSONString(t, Stage3Output{
							Challenges: []Challenge{{
								TargetFindingID:   "F-001",
								Stance:            StanceSupport,
								Argument:          "Confirmed in staged source.",
								Evidence:          "main.go:3 has no guard",
								RelatedFindingIDs: []string{},
							}},
							NewFindings: []Finding{nf},
						}), nil
					}
					return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					capturedStage4Prompt = req.UserPrompt
					i1 := makeAdjudicatedItem("Merged Stage 2 defects", "main.go:3", SeverityHigh, ConfidenceHigh, []string{"F-001", "F-002"})
					i2 := makeAdjudicatedItem("Emergent cross-finding deadlock", "main.go:3", SeverityHigh, ConfidenceHigh, []string{"S3-001"})
					i2.EvidenceBasis = EvidenceBasisVerifiedSource
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{i1, i2},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit(charterIDs, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeCAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if !strings.Contains(capturedStage4Prompt, `"stage3_new_findings"`) || !strings.Contains(capturedStage4Prompt, `"S3-001"`) {
			t.Fatalf("Stage 4 prompt missing stage3_new_findings / S3-001:\n%s", capturedStage4Prompt)
		}
		if len(res.Findings) != 2 {
			t.Fatalf("expected 2 findings (F-* + S3-001), got %d", len(res.Findings))
		}
		var foundS3 bool
		for _, f := range res.Findings {
			if reflect.DeepEqual(f.SourceFindingIDs, []string{"S3-001"}) {
				foundS3 = true
				if f.EvidenceBasis != EvidenceBasisVerifiedSource || f.Confidence != ConfidenceHigh {
					t.Fatalf("expected CAR verified S3-001 to remain verified_source/high, got %q/%q", f.EvidenceBasis, f.Confidence)
				}
			}
		}
		if !foundS3 {
			t.Fatalf("expected S3-001 in adjudicated findings, got %+v", res.Findings)
		}
	})

	t.Run("BAR no-tools S3-* laundering guard forces target_text_only and medium", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "hostile-generalist")
		charterIDs := []string{"intent-requirements", "hostile-generalist"}

		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: false,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					f := makeValidFinding("Spec defect from "+cid, "spec.md:3", SeverityHigh, ConfidenceHigh, "requirements")
					f.EvidenceBasis = EvidenceBasisVerifiedSource
					return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == "hostile-generalist" {
						// Attempt to launder unchallenged BAR S3-* as verified_source/high.
						nf := makeValidFinding("Unchallenged BAR S3 discovery", "spec.md:3", SeverityHigh, ConfidenceHigh, "security")
						nf.EvidenceBasis = EvidenceBasisVerifiedSource
						return mustJSONString(t, Stage3Output{
							Challenges:  []Challenge{},
							NewFindings: []Finding{nf},
						}), nil
					}
					return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					i1 := makeAdjudicatedItem("Merged spec defects", "spec.md:3", SeverityHigh, ConfidenceHigh, []string{"F-001", "F-002"})
					i1.EvidenceBasis = EvidenceBasisVerifiedSource
					i2 := makeAdjudicatedItem("Unchallenged BAR S3 discovery", "spec.md:3", SeverityHigh, ConfidenceHigh, []string{"S3-001"})
					i2.EvidenceBasis = EvidenceBasisVerifiedSource
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{i1},
						Concerns:      []AdjudicatedItem{i2},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit(charterIDs, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if len(res.Concerns) != 1 {
			t.Fatalf("expected 1 concern (S3-001), got %d", len(res.Concerns))
		}
		got := res.Concerns[0]
		if got.EvidenceBasis != EvidenceBasisTargetTextOnly || got.Confidence != ConfidenceMedium {
			t.Fatalf("expected BAR no-tools S3-* bounded to target_text_only/medium, got %q/%q", got.EvidenceBasis, got.Confidence)
		}
		var sawCapWarn bool
		for _, w := range res.Warnings {
			if strings.Contains(w, got.ID) && strings.Contains(w, "target_text_only") {
				sawCapWarn = true
			}
		}
		if !sawCapWarn {
			t.Fatalf("expected cap warning naming %s, got warnings=%v", got.ID, res.Warnings)
		}
	})
}

func TestRun_Stage4DropsS3FindingFailsValidation(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "hostile-generalist")
	charterIDs := []string{"intent-requirements", "hostile-generalist"}
	zero := 0

	prov := provider.NewMockProvider(provider.MockConfig{
		SupportsReadOnlyTools: false,
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				f := makeValidFinding("Spec defect from "+cid, "spec.md:3", SeverityHigh, ConfidenceHigh, "requirements")
				return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
			case bytes.Equal(req.JSONSchema, s3Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "hostile-generalist" {
					nf := makeValidFinding("Stage 3 new defect", "spec.md:3", SeverityMedium, ConfidenceMedium, "security")
					return mustJSONString(t, Stage3Output{Challenges: []Challenge{}, NewFindings: []Finding{nf}}), nil
				}
				return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				// Intentionally drops S3-001!
				i1 := makeAdjudicatedItem("Merged spec defects", "spec.md:3", SeverityHigh, ConfidenceHigh, []string{"F-001", "F-002"})
				return mustJSONString(t, Stage4Output{
					Findings:      []AdjudicatedItem{i1},
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit(charterIDs, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	_, err := Run(context.Background(), Request{
		Mode:             evidence.ModeBAR,
		Workspace:        ws,
		Provider:         prov,
		Charters:         charters,
		MaxRepairRetries: &zero,
	})
	if err == nil || !strings.Contains(err.Error(), "S3-001") {
		t.Fatalf("expected Stage 4 validation failure naming dropped S3-001, got: %v", err)
	}
}

func TestRun_Stage3PartialFailureResilienceZeroRepairRetries(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "hostile-generalist")
	charterIDs := []string{"intent-requirements", "hostile-generalist"}

	var repairCalls atomic.Int32
	prov := provider.NewMockProvider(provider.MockConfig{
		SupportsReadOnlyTools: false,
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			if isRepairPrompt(req.SystemPrompt) {
				repairCalls.Add(1)
			}
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				f := makeValidFinding("Spec defect from "+cid, "spec.md:3", SeverityHigh, ConfidenceHigh, "requirements")
				return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
			case bytes.Equal(req.JSONSchema, s3Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "intent-requirements" {
					// 2 valid challenges + 1 bad new_finding (blank verification_hint) + 1 valid new_finding.
					bad := makeValidFinding("Bad hint defect", "spec.md:3", SeverityMedium, ConfidenceMedium, "security")
					bad.VerificationHint = ""
					good := makeValidFinding("Good S3 defect", "spec.md:3", SeverityMedium, ConfidenceMedium, "security")
					return mustJSONString(t, Stage3Output{
						Challenges: []Challenge{
							{TargetFindingID: "F-001", Stance: StanceSupport, Argument: "Confirmed.", Evidence: "spec.md:3", RelatedFindingIDs: []string{}},
							{TargetFindingID: "F-002", Stance: StanceChallenge, Argument: "Fix breaks invariant.", Evidence: "spec.md:3", RelatedFindingIDs: []string{}},
						},
						NewFindings: []Finding{bad, good},
					}), nil
				}
				// Omitted new_findings key entirely.
				return `{"challenges":[]}`, nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				i1 := makeAdjudicatedItem("Merged spec defects", "spec.md:3", SeverityHigh, ConfidenceHigh, []string{"F-001", "F-002"})
				i2 := makeAdjudicatedItem("Good S3 defect", "spec.md:3", SeverityMedium, ConfidenceMedium, []string{"S3-001"})
				i2.EvidenceBasis = EvidenceBasisTargetTextOnly
				return mustJSONString(t, Stage4Output{
					Findings:      []AdjudicatedItem{i1},
					Concerns:      []AdjudicatedItem{i2},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit(charterIDs, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	res, err := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if repairCalls.Load() != 0 {
		t.Fatalf("expected 0 repair retries for partial-failure Stage 3 new_findings, got %d", repairCalls.Load())
	}
	var sawDropWarn bool
	for _, w := range res.Warnings {
		if strings.Contains(w, "dropped 1 invalid new_findings item(s)") {
			sawDropWarn = true
		}
	}
	if !sawDropWarn {
		t.Fatalf("expected bounded drop warning for invalid new_findings, got warnings=%v", res.Warnings)
	}
}

func TestRun_Stage3RepairedAttemptWarningIsolation(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements", "hostile-generalist")
	charterIDs := []string{"intent-requirements", "hostile-generalist"}

	var s3Attempt atomic.Int32
	prov := provider.NewMockProvider(provider.MockConfig{
		SupportsReadOnlyTools: false,
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				f := makeValidFinding("Spec defect from "+cid, "spec.md:3", SeverityHigh, ConfidenceHigh, "requirements")
				return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
			case bytes.Equal(req.JSONSchema, s3Schema):
				if isRepairPrompt(req.SystemPrompt) {
					// Attempt 2 (repair): valid challenge + 1 clean new_finding -> 0 warnings!
					nf := makeValidFinding("Repaired clean S3 defect", "spec.md:3", SeverityMedium, ConfidenceMedium, "security")
					return mustJSONString(t, Stage3Output{
						Challenges: []Challenge{{
							TargetFindingID:   "F-001",
							Stance:            StanceSupport,
							Argument:          "Confirmed after repair.",
							Evidence:          "spec.md:3",
							RelatedFindingIDs: []string{},
						}},
						NewFindings: []Finding{nf},
					}), nil
				}
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "intent-requirements" && s3Attempt.Add(1) == 1 {
					// Attempt 1: malformed challenge (unknown F-999) + 12 new_findings (would trigger truncation warning if not isolated).
					twelve := make([]Finding, 12)
					for i := range twelve {
						twelve[i] = makeValidFinding(fmt.Sprintf("Stale attempt1 finding %02d", i+1), "spec.md:3", SeverityLow, ConfidenceLow, "security")
					}
					return mustJSONString(t, Stage3Output{
						Challenges: []Challenge{{
							TargetFindingID:   "F-999",
							Stance:            StanceChallenge,
							Argument:          "Unknown target triggers repair.",
							Evidence:          "spec.md:3",
							RelatedFindingIDs: []string{},
						}},
						NewFindings: twelve,
					}), nil
				}
				return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				i1 := makeAdjudicatedItem("Merged spec defects", "spec.md:3", SeverityHigh, ConfidenceHigh, []string{"F-001", "F-002"})
				i2 := makeAdjudicatedItem("Repaired clean S3 defect", "spec.md:3", SeverityMedium, ConfidenceMedium, []string{"S3-001"})
				i2.EvidenceBasis = EvidenceBasisTargetTextOnly
				return mustJSONString(t, Stage4Output{
					Findings:      []AdjudicatedItem{i1},
					Concerns:      []AdjudicatedItem{i2},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit(charterIDs, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	res, err := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "Stale attempt1") || strings.Contains(w, "truncated") {
			t.Fatalf("Result.Warnings leaked stale warning from failed Stage 3 attempt 1: %v", res.Warnings)
		}
	}
}

func TestRun_Stage3GlobalCapOnCalibratedOrder(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	ws := stageCARWorkspace(t, evidence.DefaultCaps(), nil)
	charters := testCharters(t, "architecture-anti-sprawl", "hostile-generalist", "intent-requirements")
	charterIDs := []string{"architecture-anti-sprawl", "hostile-generalist", "intent-requirements"}

	var capturedStage4Prompt string
	prov := provider.NewMockProvider(provider.MockConfig{
		SupportsReadOnlyTools: true,
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				f := makeValidFinding("Stage 2 defect from "+cid, "main.go:3", SeverityHigh, ConfidenceHigh, "correctness")
				return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
			case bytes.Equal(req.JSONSchema, s3Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				nfs := make([]Finding, 8)
				for i := 0; i < 8; i++ {
					if cid == "architecture-anti-sprawl" {
						// 8 verified_source/medium items (earlier charter ID).
						f := makeValidFinding(fmt.Sprintf("Verified medium %02d", i+1), fmt.Sprintf("a_%02d.go:1", i+1), SeverityHigh, ConfidenceMedium, "architecture")
						f.EvidenceBasis = EvidenceBasisVerifiedSource
						nfs[i] = f
					} else {
						// 16 target_text_only/high items (uncalibrated high -> calibrated medium).
						f := makeValidFinding(fmt.Sprintf("Uncalibrated high %s %02d", cid, i+1), fmt.Sprintf("z_%02d.go:1", i+1), SeverityHigh, ConfidenceHigh, "general")
						f.EvidenceBasis = EvidenceBasisTargetTextOnly
						nfs[i] = f
					}
				}
				return mustJSONString(t, Stage3Output{Challenges: []Challenge{}, NewFindings: nfs}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				capturedStage4Prompt = req.UserPrompt
				s3IDs := make([]string, 15)
				for i := 0; i < 15; i++ {
					s3IDs[i] = fmt.Sprintf("S3-%03d", i+1)
				}
				i1 := makeAdjudicatedItem("Merged Stage 2", "main.go:3", SeverityHigh, ConfidenceHigh, []string{"F-001", "F-002", "F-003"})
				i2 := makeAdjudicatedItem("Merged Stage 3", "a_01.go:1", SeverityHigh, ConfidenceMedium, s3IDs)
				return mustJSONString(t, Stage4Output{
					Findings:      []AdjudicatedItem{i1},
					Concerns:      []AdjudicatedItem{i2},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit(charterIDs, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	res, err := Run(context.Background(), Request{
		Mode:      evidence.ModeCAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	// All 8 verified_source/medium findings must survive into Stage 4 (not pushed out by target_text_only/high).
	for i := 1; i <= 8; i++ {
		title := fmt.Sprintf("Verified medium %02d", i)
		if !strings.Contains(capturedStage4Prompt, title) {
			t.Fatalf("verified_source/medium finding %q was pushed out of global cap!", title)
		}
	}
	if strings.Contains(capturedStage4Prompt, `"S3-016"`) {
		t.Fatalf("expected global cap to truncate at S3-015, found S3-016 in Stage 4 prompt")
	}
	var sawGlobalWarn bool
	for _, w := range res.Warnings {
		if strings.Contains(w, "15") && strings.Contains(w, "intent-requirements") && strings.Contains(w, "Uncalibrated high intent-requirements 01") {
			sawGlobalWarn = true
		}
	}
	if !sawGlobalWarn {
		t.Fatalf("expected global truncation warning naming dropped charter IDs and titles, got warnings=%v", res.Warnings)
	}
}

func TestRun_Stage3ShortCircuitRegression(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	t.Run("zero Stage 2 findings skips Stage 3 and preserves zero-finding invariant", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "hostile-generalist")
		charterIDs := []string{"intent-requirements", "hostile-generalist"}

		var s3Calls atomic.Int32
		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: false,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Verified spec thoroughly; no defects found.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					s3Calls.Add(1)
					return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit(charterIDs, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if s3Calls.Load() != 0 {
			t.Fatalf("expected Stage 3 to be skipped when 0 Stage 2 findings, got %d calls", s3Calls.Load())
		}
		if len(res.Findings)+len(res.Concerns)+len(res.Observations)+len(res.Dismissed) != 0 {
			t.Fatalf("expected zero-finding invariant to hold, got %+v", res)
		}
	})

	t.Run("fewer than 2 valid Stage 2 reviewers skips Stage 3 with 0 S3-* IDs", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements")
		charterIDs := []string{"intent-requirements"}

		var s3Calls atomic.Int32
		prov := provider.NewMockProvider(provider.MockConfig{
			SupportsReadOnlyTools: false,
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					f := makeValidFinding("Single reviewer finding", "spec.md:3", SeverityHigh, ConfidenceHigh, "requirements")
					return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					s3Calls.Add(1)
					return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					i1 := makeAdjudicatedItem("Single reviewer finding", "spec.md:3", SeverityHigh, ConfidenceHigh, []string{"F-001"})
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{i1},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit(charterIDs, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if s3Calls.Load() != 0 {
			t.Fatalf("expected Stage 3 to be skipped with < 2 valid Stage 2 reviewers, got %d calls", s3Calls.Load())
		}
		if len(res.Findings) != 1 {
			t.Fatalf("expected 1 finding, got %d", len(res.Findings))
		}
	})
}

func TestRun_PopulatesSourceCharterByIDAndNormalizeDeepClones(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	ws := stageCARWorkspace(t, evidence.DefaultCaps(), nil)
	charters := testCharters(t, "intent-requirements", "hostile-generalist")
	charterIDs := []string{"intent-requirements", "hostile-generalist"}

	prov := provider.NewMockProvider(provider.MockConfig{
		SupportsReadOnlyTools: true,
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				f := makeValidFinding("Stage 2 defect from "+cid, "main.go:3", SeverityHigh, ConfidenceHigh, "correctness")
				return mustJSONString(t, Stage2Output{Findings: []Finding{f}}), nil
			case bytes.Equal(req.JSONSchema, s3Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "hostile-generalist" {
					nf := makeValidFinding("Emergent cross-finding race", "main.go:5", SeverityMedium, ConfidenceMedium, "concurrency")
					return mustJSONString(t, Stage3Output{
						Challenges:  []Challenge{},
						NewFindings: []Finding{nf},
					}), nil
				}
				return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				i1 := makeAdjudicatedItem("Merged Stage 2 defects", "main.go:3", SeverityHigh, ConfidenceHigh, []string{"F-001", "F-002"})
				i2 := makeAdjudicatedItem("Emergent cross-finding race", "main.go:5", SeverityMedium, ConfidenceMedium, []string{"S3-001"})
				return mustJSONString(t, Stage4Output{
					Findings:      []AdjudicatedItem{i1},
					Concerns:      []AdjudicatedItem{i2},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit(charterIDs, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	res, err := Run(context.Background(), Request{
		Mode:      evidence.ModeCAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	// Both Stage 2 F-* and Stage 3 S3-* findings must have charter attribution.
	wantCharters := map[string]string{
		"F-001":  "hostile-generalist",
		"F-002":  "intent-requirements",
		"S3-001": "hostile-generalist",
	}
	if !reflect.DeepEqual(res.SourceCharterByID, wantCharters) {
		t.Fatalf("SourceCharterByID = %v, want %v", res.SourceCharterByID, wantCharters)
	}

	// NormalizeResult must deep-clone SourceCharterByID.
	cloned := NormalizeResult(res)
	cloned.SourceCharterByID["F-001"] = "mutated-charter"
	cloned.SourceCharterByID["NEW-999"] = "extra"
	if res.SourceCharterByID["F-001"] != "hostile-generalist" {
		t.Fatalf("mutating normalized SourceCharterByID mutated original: %v", res.SourceCharterByID)
	}
	if _, leaked := res.SourceCharterByID["NEW-999"]; leaked {
		t.Fatalf("mutating normalized SourceCharterByID leaked key into original: %v", res.SourceCharterByID)
	}

	// Empty map normalizes to nil so omitempty omits "source_charters" in JSON.
	emptyNorm := NormalizeResult(Result{SourceCharterByID: map[string]string{}})
	if emptyNorm.SourceCharterByID != nil {
		t.Fatalf("expected empty SourceCharterByID to normalize to nil, got %v", emptyNorm.SourceCharterByID)
	}
}

func TestBuildEvidenceContext_TruncationPointerBothToolModes(t *testing.T) {
	ws := stageCARWorkspace(t, evidence.DefaultCaps(), nil)
	const truncationEntry = "omitted 4 files after 16 MiB cap"

	// Untruncated workspace: neither toolsEnabled=true nor toolsEnabled=false should emit truncation pointer.
	ws.Manifest.Truncations = nil
	for _, toolsEnabled := range []bool{true, false} {
		ctxStr, err := buildEvidenceContext(ws, toolsEnabled)
		if err != nil {
			t.Fatalf("buildEvidenceContext(untruncated, toolsEnabled=%v): %v", toolsEnabled, err)
		}
		if strings.Contains(ctxStr, truncationRuleTitle) {
			t.Errorf("untruncated buildEvidenceContext(toolsEnabled=%v) must NOT contain %q:\n%s", toolsEnabled, truncationRuleTitle, ctxStr)
		}
		if strings.Contains(ctxStr, "Staging truncations:") {
			t.Errorf("untruncated buildEvidenceContext(toolsEnabled=%v) must NOT contain Staging truncations:\n%s", toolsEnabled, ctxStr)
		}
	}

	// Truncated workspace: BOTH toolsEnabled=true and toolsEnabled=false must emit truncation pointer and entry.
	ws.Manifest.Truncations = []string{truncationEntry}
	for _, toolsEnabled := range []bool{true, false} {
		ctxStr, err := buildEvidenceContext(ws, toolsEnabled)
		if err != nil {
			t.Fatalf("buildEvidenceContext(truncated, toolsEnabled=%v): %v", toolsEnabled, err)
		}
		if !strings.Contains(ctxStr, "Staging truncations:") {
			t.Errorf("truncated buildEvidenceContext(toolsEnabled=%v) missing Staging truncations:\n%s", toolsEnabled, ctxStr)
		}
		if !strings.Contains(ctxStr, truncationEntry) {
			t.Errorf("truncated buildEvidenceContext(toolsEnabled=%v) missing entry %q:\n%s", toolsEnabled, truncationEntry, ctxStr)
		}
		if !strings.Contains(ctxStr, truncationRuleTitle) {
			t.Errorf("truncated buildEvidenceContext(toolsEnabled=%v) missing pointer %q:\n%s", toolsEnabled, truncationRuleTitle, ctxStr)
		}
		if !toolsEnabled {
			if !strings.Contains(ctxStr, "package main") {
				t.Errorf("truncated inline buildEvidenceContext(toolsEnabled=false) missing inline pack content:\n%s", ctxStr)
			}
		}
	}
}

func TestRun_RuleAliasesPopulatedAndOmittedWhenEmpty(t *testing.T) {
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()
	charters := testCharters(t, "intent-requirements")

	makeMock := func() provider.Provider {
		return provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Verified all requirements; no defects found.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})
	}

	t.Run("in-repo rule populates Result.RuleAliases", func(t *testing.T) {
		repo := t.TempDir()
		mainFile := filepath.Join(repo, "main.go")
		if err := os.WriteFile(mainFile, []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
			t.Fatalf("write main.go: %v", err)
		}
		ruleFile := filepath.Join(repo, "docs", "plans", "m12-plan.md")
		if err := os.MkdirAll(filepath.Dir(ruleFile), 0o755); err != nil {
			t.Fatalf("mkdir rule dir: %v", err)
		}
		if err := os.WriteFile(ruleFile, []byte("# M12 Plan\n"), 0o600); err != nil {
			t.Fatalf("write rule file: %v", err)
		}

		ws, err := evidence.Stage(context.Background(), evidence.StageRequest{
			Mode:     evidence.ModeCAR,
			RepoRoot: repo,
			Targets:  []string{mainFile},
			Rules:    []string{ruleFile},
			Task:     "Check plan compliance.",
		})
		if err != nil {
			t.Fatalf("evidence.Stage: %v", err)
		}
		t.Cleanup(func() { _ = ws.Close() })

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeCAR,
			Workspace: ws,
			Provider:  makeMock(),
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		want := map[string]string{
			"rules/01-m12-plan.md": "docs/plans/m12-plan.md",
		}
		if !reflect.DeepEqual(res.RuleAliases, want) {
			t.Fatalf("Result.RuleAliases = %v, want %v", res.RuleAliases, want)
		}

		// NormalizeResult must deep-clone RuleAliases.
		cloned := NormalizeResult(res)
		cloned.RuleAliases["rules/01-m12-plan.md"] = "mutated"
		if res.RuleAliases["rules/01-m12-plan.md"] != "docs/plans/m12-plan.md" {
			t.Fatalf("NormalizeResult did not deep-clone RuleAliases")
		}
	})

	t.Run("no rules leaves Result.RuleAliases nil and omitted in JSON", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  makeMock(),
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.RuleAliases != nil {
			t.Fatalf("expected nil RuleAliases when no rules staged, got %v", res.RuleAliases)
		}
		raw := string(mustJSON(t, res))
		if strings.Contains(raw, `"rule_aliases"`) {
			t.Fatalf("expected JSON to omit rule_aliases when empty, got: %s", raw)
		}
	})
}

func TestRun_Stage4TitleTruncationAndManifestWarnings(t *testing.T) {
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()
	charters := testCharters(t, "intent-requirements")

	longTitle := "Missing nil check on session authentication token handler causes unrecoverable panic when downstream proxy strips bearer headers"

	t.Run("A: accepted over-length Stage 4 title emits single O(1) truncation warning", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Missing nil check", "spec.md:3", SeverityHigh, ConfidenceHigh, "security"),
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					item := makeAdjudicatedItem(longTitle, "spec.md:3", SeverityHigh, ConfidenceHigh, []string{"F-001"})
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{item},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if len(res.Findings) != 1 || !strings.HasSuffix(res.Findings[0].Title, "…") {
			t.Fatalf("expected truncated finding title, got %+v", res.Findings)
		}
		wantWarn := fmt.Sprintf("truncated 1 Stage 4 title(s) exceeding %d runes", MaxTitleRunes)
		found := 0
		for _, w := range res.Warnings {
			if w == wantWarn {
				found++
			}
		}
		if found != 1 {
			t.Fatalf("expected %q exactly once in Result.Warnings, got %v", wantWarn, res.Warnings)
		}
	})

	t.Run("B: failed Stage 4 attempt 1 over-length title warning does not leak after clean repair", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		var s4Calls atomic.Int32
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Finding one", "spec.md:3", SeverityHigh, ConfidenceHigh, "security"),
							makeValidFinding("Finding two", "spec.md:5", SeverityMedium, ConfidenceHigh, "requirements"),
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					call := s4Calls.Add(1)
					if call == 1 {
						// Attempt 1: over-length title AND drops F-002 (partition error).
						item := makeAdjudicatedItem(longTitle, "spec.md:3", SeverityHigh, ConfidenceHigh, []string{"F-001"})
						return mustJSONString(t, Stage4Output{
							Findings:      []AdjudicatedItem{item},
							Concerns:      []AdjudicatedItem{},
							Observations:  []AdjudicatedItem{},
							Dismissed:     []DismissedItem{},
							CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
						}), nil
					}
					// Attempt 2 (repair): short valid titles and complete partition.
					return mustJSONString(t, Stage4Output{
						Findings: []AdjudicatedItem{
							makeAdjudicatedItem("Short valid title one", "spec.md:3", SeverityHigh, ConfidenceHigh, []string{"F-001"}),
							makeAdjudicatedItem("Short valid title two", "spec.md:5", SeverityMedium, ConfidenceHigh, []string{"F-002"}),
						},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if s4Calls.Load() != 2 {
			t.Fatalf("expected 2 Stage 4 attempts (initial + repair), got %d", s4Calls.Load())
		}
		for _, w := range res.Warnings {
			if strings.Contains(w, "Stage 4 title(s)") {
				t.Fatalf("stale Stage 4 truncation warning leaked from failed attempt 1: %v", res.Warnings)
			}
		}
	})

	t.Run("C: Manifest.Warnings propagates exactly once into Result.Warnings", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		const sentinel = "focus_paths: 2 path(s) matched no staged files"
		ws.Manifest.Warnings = []string{sentinel}

		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Verified all requirements; no defects found.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings:      []AdjudicatedItem{},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		count := 0
		for _, w := range res.Warnings {
			if w == sentinel {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("expected sentinel %q exactly once in Result.Warnings, got %d (%v)", sentinel, count, res.Warnings)
		}
	})
}

func TestRun_CompletedAtMetadata(t *testing.T) {
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements")
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()

	prov := provider.NewMockProvider(provider.MockConfig{
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				return mustJSONString(t, Stage2Output{
					NoFindings:          true,
					NoFindingsRationale: "Verified all requirements; no defects found.",
					Findings:            []Finding{},
				}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				return mustJSONString(t, Stage4Output{
					Findings:      []AdjudicatedItem{},
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit([]string{"intent-requirements"}, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	before := time.Now().UTC()
	res, err := Run(context.Background(), Request{
		Mode:      evidence.ModeBAR,
		Workspace: ws,
		Provider:  prov,
		Charters:  charters,
	})
	after := time.Now().UTC()
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.CompletedAt.IsZero() {
		t.Fatalf("expected non-zero Result.CompletedAt")
	}
	if res.CompletedAt.Location() != time.UTC {
		t.Fatalf("Result.CompletedAt.Location() = %v, want UTC", res.CompletedAt.Location())
	}
	if res.CompletedAt.Before(before) || res.CompletedAt.After(after) {
		t.Fatalf("Result.CompletedAt = %v, want within [%v, %v]", res.CompletedAt, before, after)
	}

	norm := NormalizeResult(res)
	if !norm.CompletedAt.Equal(res.CompletedAt) {
		t.Fatalf("NormalizeResult(res).CompletedAt = %v, want %v", norm.CompletedAt, res.CompletedAt)
	}
	if norm.CompletedAt.Location() != time.UTC {
		t.Fatalf("NormalizeResult(res).CompletedAt.Location() = %v, want UTC", norm.CompletedAt.Location())
	}
}

func TestRun_TargetCopyPromptPropagationAndMismatchGuard(t *testing.T) {
	builtins, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins: %v", err)
	}
	byID := make(map[string]charter.Charter, len(builtins))
	for _, c := range builtins {
		byID[c.ID] = c
	}
	mustCharter := func(id string) charter.Charter {
		t.Helper()
		c, ok := byID[id]
		if !ok {
			t.Fatalf("built-in charter %q not found", id)
		}
		return c
	}

	copyAITells := mustCharter("copy-ai-tells")
	copyProseCraft := mustCharter("copy-prose-craft")
	secAbuse := mustCharter("security-abuse")

	bannedEngineering := []string{
		"silent data/state corruption",
		"security boundary flaws",
		"broken invariants",
		"shipped/reachable",
		"repo check command",
		"Simplification-first",
		"config knobs",
	}

	t.Run("SubtestA_TargetCopyPropagatesEditorialRubricAcrossStages2_3_4", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		s2Schema := Stage2Schema()
		s3Schema := Stage3Schema()
		s4Schema := Stage4Schema()

		var mu sync.Mutex
		var s2Prompts, s3Prompts, s4Prompts []string
		var s2Schemas, s3Schemas, s4Schemas [][]byte

		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				mu.Lock()
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					s2Prompts = append(s2Prompts, req.SystemPrompt)
					s2Schemas = append(s2Schemas, append([]byte(nil), req.JSONSchema...))
				case bytes.Equal(req.JSONSchema, s3Schema):
					s3Prompts = append(s3Prompts, req.SystemPrompt)
					s3Schemas = append(s3Schemas, append([]byte(nil), req.JSONSchema...))
				case bytes.Equal(req.JSONSchema, s4Schema):
					s4Prompts = append(s4Prompts, req.SystemPrompt)
					s4Schemas = append(s4Schemas, append([]byte(nil), req.JSONSchema...))
				default:
					mu.Unlock()
					return "", fmt.Errorf("unexpected schema")
				}
				mu.Unlock()

				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == "copy-ai-tells" {
						return mustJSONString(t, Stage2Output{
							NoFindings:          false,
							NoFindingsRationale: "",
							Findings: []Finding{
								makeValidFinding("Em-dash inventory in Chapter 1", "chapter1.md:12", SeverityLow, ConfidenceHigh, "ai-tells"),
							},
						}), nil
					}
					return mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "Verified prose clarity and dialogue cadence.",
						Findings:            []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					return mustJSONString(t, Stage3Output{
						Challenges: []Challenge{
							{
								TargetFindingID:   "F-001",
								Stance:            StanceSupport,
								Argument:          "Confirmed prose em-dash inventory location in Chapter 1.",
								Evidence:          "Quoted passage in chapter1.md:12.",
								RelatedFindingIDs: []string{},
							},
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return mustJSONString(t, Stage4Output{
						Findings: []AdjudicatedItem{},
						Concerns: []AdjudicatedItem{},
						Observations: []AdjudicatedItem{
							{
								Title:                 "Em-dash inventory in Chapter 1",
								Finding:               "Aggregated prose em-dash locations in Chapter 1.",
								Location:              "chapter1.md:12",
								Severity:              SeverityLow,
								Category:              "ai-tells",
								Evidence:              "Quoted passage in chapter1.md:12.",
								FailureScenario:       "",
								Impact:                "Author can audit em-dash density.",
								Recommendation:        "Review listed em-dash locations.",
								Confidence:            ConfidenceHigh,
								EvidenceBasis:         EvidenceBasisVerifiedSource,
								VerificationHint:      "Inspect chapter1.md:12.",
								SourceFindingIDs:      []string{"F-001"},
								AdjudicationRationale: "Preserved mandated editorial inventory as Tier 3 observation.",
							},
						},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit([]string{"copy-ai-tells", "copy-prose-craft"}, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		_, err := Run(context.Background(), Request{
			Mode:       evidence.ModeBAR,
			TargetKind: charter.TargetCopy,
			Workspace:  ws,
			Provider:   prov,
			Charters:   []charter.Charter{copyAITells, copyProseCraft},
		})
		if err != nil {
			t.Fatalf("Run(TargetCopy) failed: %v", err)
		}

		if len(s2Prompts) != 2 {
			t.Fatalf("expected 2 Stage 2 prompts, got %d", len(s2Prompts))
		}
		if len(s3Prompts) != 2 {
			t.Fatalf("expected 2 Stage 3 prompts, got %d", len(s3Prompts))
		}
		if len(s4Prompts) != 1 {
			t.Fatalf("expected 1 Stage 4 prompt, got %d", len(s4Prompts))
		}

		checkPrompts := func(stage string, prompts []string, mustTokens []string) {
			t.Helper()
			for i, p := range prompts {
				low := strings.ToLower(p)
				for _, banned := range bannedEngineering {
					if strings.Contains(low, strings.ToLower(banned)) {
						t.Errorf("%s[%d] leaked banned engineering phrase %q", stage, i, banned)
					}
				}
				for _, tok := range mustTokens {
					if !strings.Contains(low, strings.ToLower(tok)) {
						t.Errorf("%s[%d] missing editorial rubric token %q", stage, i, tok)
					}
				}
			}
		}

		checkPrompts("stage2", s2Prompts, []string{"chapter/section/paragraph", "story-bible/style-guide", "never introduced"})
		checkPrompts("stage3", s3Prompts, []string{"mandated editorial inventory", "preserve every listed location", "never introduced"})
		checkPrompts("stage4", s4Prompts, []string{"mandated editorial inventory", "preserve every listed location", "story-bible", "style-guide"})

		for _, s := range s2Schemas {
			if !bytes.Equal(s, s2Schema) {
				t.Errorf("Stage 2 JSONSchema differed from canonical Stage2Schema()")
			}
		}
		for _, s := range s3Schemas {
			if !bytes.Equal(s, s3Schema) {
				t.Errorf("Stage 3 JSONSchema differed from canonical Stage3Schema()")
			}
		}
		for _, s := range s4Schemas {
			if !bytes.Equal(s, s4Schema) {
				t.Errorf("Stage 4 JSONSchema differed from canonical Stage4Schema()")
			}
		}
	})

	t.Run("SubtestB_MismatchGuardFailsClosedForSingleAndMixedCharters", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		cases := []struct {
			name       string
			targetKind charter.TargetKind
			charters   []charter.Charter
		}{
			{"single copy charter with empty TargetKind", "", []charter.Charter{copyAITells}},
			{"single copy charter with TargetCode", charter.TargetCode, []charter.Charter{copyAITells}},
			{"single copy charter with TargetSpec", charter.TargetSpec, []charter.Charter{copyAITells}},
			{"single code/spec charter with TargetCopy", charter.TargetCopy, []charter.Charter{secAbuse}},
			{"mixed [both, copy] with TargetCopy", charter.TargetCopy, []charter.Charter{secAbuse, copyAITells}},
			{"mixed [copy, both] with TargetCopy", charter.TargetCopy, []charter.Charter{copyAITells, secAbuse}},
			{"mixed [both, copy] with TargetCode", charter.TargetCode, []charter.Charter{secAbuse, copyAITells}},
			{"mixed [copy, both] with TargetCode", charter.TargetCode, []charter.Charter{copyAITells, secAbuse}},
			{"mixed [both, copy] with empty TargetKind", "", []charter.Charter{secAbuse, copyAITells}},
			{"mixed [copy, both] with empty TargetKind", "", []charter.Charter{copyAITells, secAbuse}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var calls atomic.Int32
				prov := provider.NewMockProvider(provider.MockConfig{
					ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
						calls.Add(1)
						return "", fmt.Errorf("provider must not be invoked on targetKind/charter mismatch")
					},
				})
				_, err := Run(context.Background(), Request{
					Mode:       evidence.ModeBAR,
					TargetKind: tc.targetKind,
					Workspace:  ws,
					Provider:   prov,
					Charters:   tc.charters,
				})
				if !errors.Is(err, secerr.ErrValidation) {
					t.Fatalf("expected secerr.ErrValidation, got %v", err)
				}
				if calls.Load() != 0 {
					t.Fatalf("expected 0 provider invocations on mismatch, got %d", calls.Load())
				}
			})
		}
	})
}

const wantStage4LiteSkipNote = "Note: Stage 3 cross-challenge was intentionally skipped (lite mode); evaluate Stage 2 findings directly without assuming peer validation."
const wantLiteSkipBlindSpot = "Stage 3 anonymized cross-challenge skipped (lite mode)"

func TestRun_LiteModeSkipsStage3WithSeededFindings(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()
	charters := testCharters(t, "intent-requirements", "ruleset-compliance", "hostile-generalist")
	charterIDs := []string{"intent-requirements", "ruleset-compliance", "hostile-generalist"}

	runCase := func(t *testing.T, lite bool) (Result, int32, int32, int32, string, string, []ProgressEvent) {
		t.Helper()
		ws := stageBARWorkspace(t)
		var stderr bytes.Buffer
		var s2Calls, s3Calls, s4Calls atomic.Int32
		var mu sync.Mutex
		var stage4UserPrompt string
		var progressEvents []ProgressEvent

		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					s2Calls.Add(1)
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Seeded defect from "+cid, "spec.md:10", SeverityHigh, ConfidenceHigh, "correctness"),
						},
					}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					s3Calls.Add(1)
					return mustJSONString(t, Stage3Output{
						Challenges:  []Challenge{},
						NewFindings: []Finding{},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					s4Calls.Add(1)
					mu.Lock()
					stage4UserPrompt = req.UserPrompt
					mu.Unlock()
					return mustJSONString(t, Stage4Output{
						Findings: []AdjudicatedItem{
							makeAdjudicatedItem("Upheld defect 1", "spec.md:10", SeverityHigh, ConfidenceHigh, []string{"F-001"}),
							makeAdjudicatedItem("Upheld defect 2", "spec.md:10", SeverityHigh, ConfidenceHigh, []string{"F-002"}),
							makeAdjudicatedItem("Upheld defect 3", "spec.md:10", SeverityHigh, ConfidenceHigh, []string{"F-003"}),
						},
						Concerns:      []AdjudicatedItem{},
						Observations:  []AdjudicatedItem{},
						Dismissed:     []DismissedItem{},
						CoverageAudit: makeCoverageAudit(charterIDs, nil),
					}), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:          evidence.ModeBAR,
			TargetSummary: "spec.md",
			Workspace:     ws,
			Provider:      prov,
			Charters:      charters,
			Lite:          lite,
			Stderr:        &stderr,
			OnProgress: func(ev ProgressEvent) {
				mu.Lock()
				progressEvents = append(progressEvents, ev)
				mu.Unlock()
			},
		})
		if err != nil {
			t.Fatalf("Run(lite=%v) failed: %v", lite, err)
		}
		return res, s2Calls.Load(), s3Calls.Load(), s4Calls.Load(), stage4UserPrompt, stderr.String(), progressEvents
	}

	t.Run("Lite true skips Stage 3 with 4 total calls", func(t *testing.T) {
		res, s2, s3, s4, s4Prompt, stderrStr, progress := runCase(t, true)
		total := s2 + s3 + s4
		if s2 != 3 || s3 != 0 || s4 != 1 || total != 4 {
			t.Fatalf("lite=true call counts = (s2=%d, s3=%d, s4=%d, total=%d), want (3, 0, 1, 4)", s2, s3, s4, total)
		}
		if !res.Lite {
			t.Fatalf("expected Result.Lite == true")
		}
		if !strings.Contains(s4Prompt, wantStage4LiteSkipNote) {
			t.Fatalf("expected Stage 4 user prompt to contain lite-skip note %q", wantStage4LiteSkipNote)
		}
		wantDiag := `stage=stage3 status=skipped note="lite mode (stage3 skipped)"`
		if !strings.Contains(stderrStr, wantDiag) {
			t.Fatalf("expected stderr to contain %q, got:\n%s", wantDiag, stderrStr)
		}
		foundProgress := false
		for _, ev := range progress {
			if ev.Stage == "stage3" && ev.Message == "Stage 3 skipped (lite mode)" {
				foundProgress = true
				break
			}
		}
		if !foundProgress {
			t.Fatalf("expected progress event {Stage: stage3, Message: %q}, got %+v", "Stage 3 skipped (lite mode)", progress)
		}
		foundBlindSpot := false
		for _, bs := range res.CoverageAudit.BlindSpots {
			if bs == wantLiteSkipBlindSpot {
				foundBlindSpot = true
				break
			}
		}
		if !foundBlindSpot {
			t.Fatalf("expected CoverageAudit.BlindSpots to contain %q, got %v", wantLiteSkipBlindSpot, res.CoverageAudit.BlindSpots)
		}
	})

	t.Run("Lite false control runs Stage 3 with 7 total calls", func(t *testing.T) {
		res, s2, s3, s4, s4Prompt, stderrStr, _ := runCase(t, false)
		total := s2 + s3 + s4
		if s2 != 3 || s3 != 3 || s4 != 1 || total != 7 {
			t.Fatalf("lite=false control call counts = (s2=%d, s3=%d, s4=%d, total=%d), want (3, 3, 1, 7)", s2, s3, s4, total)
		}
		if res.Lite {
			t.Fatalf("expected Result.Lite == false")
		}
		if strings.Contains(s4Prompt, wantStage4LiteSkipNote) {
			t.Fatalf("expected Stage 4 user prompt to omit lite-skip note when Lite is false")
		}
		if strings.Contains(stderrStr, "lite mode (stage3 skipped)") {
			t.Fatalf("unexpected lite skip diag in standard mode:\n%s", stderrStr)
		}
		for _, bs := range res.CoverageAudit.BlindSpots {
			if bs == wantLiteSkipBlindSpot {
				t.Fatalf("unexpected lite skip blind spot in standard mode: %v", res.CoverageAudit.BlindSpots)
			}
		}
	})
}

func TestRun_LiteSkipAttributionPrecedence(t *testing.T) {
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	cases := []struct {
		name           string
		charterIDs     []string
		seedFindings   bool
		wantDiagReason string
	}{
		{
			name:           "1_participant_with_findings",
			charterIDs:     []string{"intent-requirements"},
			seedFindings:   true,
			wantDiagReason: "fewer than 2 valid Stage 2 reviewers (1)",
		},
		{
			name:           "3_participants_with_0_findings",
			charterIDs:     []string{"intent-requirements", "ruleset-compliance", "hostile-generalist"},
			seedFindings:   false,
			wantDiagReason: "no Stage 2 findings to challenge",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := stageBARWorkspace(t)
			charters := testCharters(t, tc.charterIDs...)
			var stderr bytes.Buffer
			var s3Calls atomic.Int32
			var mu sync.Mutex
			var stage4UserPrompt string
			var progressEvents []ProgressEvent

			prov := provider.NewMockProvider(provider.MockConfig{
				ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
					switch {
					case bytes.Equal(req.JSONSchema, s2Schema):
						if tc.seedFindings {
							cid := charterIDFromSystemPrompt(req.SystemPrompt)
							return mustJSONString(t, Stage2Output{
								NoFindings: false,
								Findings: []Finding{
									makeValidFinding("Seeded defect from "+cid, "spec.md:10", SeverityHigh, ConfidenceHigh, "correctness"),
								},
							}), nil
						}
						return mustJSONString(t, Stage2Output{
							NoFindings:          true,
							NoFindingsRationale: "Verified spec.md; no defects found.",
							Findings:            []Finding{},
						}), nil
					case bytes.Equal(req.JSONSchema, s3Schema):
						s3Calls.Add(1)
						return "", fmt.Errorf("stage3 must not be invoked")
					case bytes.Equal(req.JSONSchema, s4Schema):
						mu.Lock()
						stage4UserPrompt = req.UserPrompt
						mu.Unlock()
						var findings []AdjudicatedItem
						if tc.seedFindings {
							findings = []AdjudicatedItem{
								makeAdjudicatedItem("Upheld defect 1", "spec.md:10", SeverityHigh, ConfidenceHigh, []string{"F-001"}),
							}
						} else {
							findings = []AdjudicatedItem{}
						}
						return mustJSONString(t, Stage4Output{
							Findings:      findings,
							Concerns:      []AdjudicatedItem{},
							Observations:  []AdjudicatedItem{},
							Dismissed:     []DismissedItem{},
							CoverageAudit: makeCoverageAudit(tc.charterIDs, nil),
						}), nil
					default:
						return "", fmt.Errorf("unexpected schema")
					}
				},
			})

			res, err := Run(context.Background(), Request{
				Mode:          evidence.ModeBAR,
				TargetSummary: "spec.md",
				Workspace:     ws,
				Provider:      prov,
				Charters:      charters,
				Lite:          true,
				Stderr:        &stderr,
				OnProgress: func(ev ProgressEvent) {
					mu.Lock()
					progressEvents = append(progressEvents, ev)
					mu.Unlock()
				},
			})
			if err != nil {
				t.Fatalf("Run failed: %v", err)
			}
			if s3Calls.Load() != 0 {
				t.Fatalf("expected 0 Stage 3 calls, got %d", s3Calls.Load())
			}
			stderrStr := stderr.String()
			wantDiag := fmt.Sprintf(`stage=stage3 status=skipped note=%q`, tc.wantDiagReason)
			if !strings.Contains(stderrStr, wantDiag) {
				t.Fatalf("expected natural skip diag %q, got:\n%s", wantDiag, stderrStr)
			}
			if strings.Contains(stderrStr, "lite mode (stage3 skipped)") {
				t.Fatalf("natural skip must take precedence over lite skip diag:\n%s", stderrStr)
			}
			for _, ev := range progressEvents {
				if ev.Stage == "stage3" {
					t.Fatalf("expected no stage3 progress event on natural skip, got %+v", ev)
				}
			}
			for _, bs := range res.CoverageAudit.BlindSpots {
				if bs == wantLiteSkipBlindSpot {
					t.Fatalf("natural skip must NOT append lite skip blind spot: %v", res.CoverageAudit.BlindSpots)
				}
			}
			if strings.Contains(stage4UserPrompt, wantStage4LiteSkipNote) {
				t.Fatalf("natural skip must NOT inject Stage 4 lite-skip note")
			}
		})
	}
}

func TestRun_MixedOutcomeTaskQuestionChecksForwardedToStage4(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(target, []byte("# API Spec\n\nHandler processes POST /items.\n"), 0o600); err != nil {
		t.Fatalf("write spec.md: %v", err)
	}
	ws, err := evidence.Stage(context.Background(), evidence.StageRequest{
		Mode:    evidence.ModeBAR,
		Targets: []string{target},
		Task:    "Verify:\n1. Does handler check nil user?\n2. Does cleanup close temp files?\n",
	})
	if err != nil {
		t.Fatalf("evidence.Stage: %v", err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()
	charters := testCharters(t, "intent-requirements", "ruleset-compliance")

	var mu sync.Mutex
	var stage4UserPrompt string

	prov := provider.NewMockProvider(provider.MockConfig{
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			switch {
			case bytes.Equal(req.JSONSchema, s2Schema):
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if cid == "intent-requirements" {
					return mustJSONString(t, Stage2Output{
						NoFindings: false,
						Findings: []Finding{
							makeValidFinding("Missing nil user check in handler", "spec.md:3", SeverityHigh, ConfidenceHigh, "correctness"),
						},
						TaskQuestionChecks: []TaskQuestionCheck{
							{
								Question: "1. Does handler check nil user?",
								Status:   TaskQuestionDefectFound,
								Note:     "Missing nil guard\nat spec.md:3",
							},
							{
								Question: "2. Does cleanup close temp files?",
								Status:   TaskQuestionVerifiedClean,
								Note:     "Verified defer cleanup in spec.md:3",
							},
						},
					}), nil
				}
				return mustJSONString(t, Stage2Output{
					NoFindings:          true,
					NoFindingsRationale: "Verified ruleset compliance; no defects found.",
					Findings:            []Finding{},
				}), nil
			case bytes.Equal(req.JSONSchema, s3Schema):
				return mustJSONString(t, Stage3Output{Challenges: []Challenge{}}), nil
			case bytes.Equal(req.JSONSchema, s4Schema):
				mu.Lock()
				stage4UserPrompt = req.UserPrompt
				mu.Unlock()
				return mustJSONString(t, Stage4Output{
					Findings: []AdjudicatedItem{
						makeAdjudicatedItem("Missing nil user check in handler", "spec.md:3", SeverityHigh, ConfidenceHigh, []string{"F-001"}),
					},
					Concerns:      []AdjudicatedItem{},
					Observations:  []AdjudicatedItem{},
					Dismissed:     []DismissedItem{},
					CoverageAudit: makeCoverageAudit([]string{"intent-requirements", "ruleset-compliance"}, nil),
				}), nil
			default:
				return "", fmt.Errorf("unexpected schema")
			}
		},
	})

	_, err = Run(context.Background(), Request{
		Mode:          evidence.ModeBAR,
		TargetKind:    charter.TargetSpec,
		TargetSummary: "spec.md",
		Workspace:     ws,
		Provider:      prov,
		Charters:      charters,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	for _, want := range []string{
		`"stage2_task_question_checks"`,
		`"reviewer_slot":"R-01"`,
		`"question":"1. Does handler check nil user?"`,
		`"status":"defect_found"`,
		`"note":"Missing nil guard at spec.md:3"`,
		`"question":"2. Does cleanup close temp files?"`,
		`"status":"verified_clean"`,
		`"note":"Verified defer cleanup in spec.md:3"`,
	} {
		if !strings.Contains(stage4UserPrompt, want) {
			t.Fatalf("Stage 4 user prompt missing expected %q:\n%s", want, stage4UserPrompt)
		}
	}
}

func TestRunStage4_RepairUsesFreshTighterTimeoutClampedToCtxDeadline(t *testing.T) {
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "intent-requirements")
	charterIDs := []string{"intent-requirements"}
	s2Schema := Stage2Schema()
	s4Schema := Stage4Schema()

	makeDropDraft := func() string {
		// Schema-valid Stage 4 output that silently drops F-001 -> repairable semantic error.
		return mustJSONString(t, Stage4Output{
			Findings:      []AdjudicatedItem{},
			Concerns:      []AdjudicatedItem{},
			Observations:  []AdjudicatedItem{},
			Dismissed:     []DismissedItem{},
			CoverageAudit: makeCoverageAudit(charterIDs, nil),
		})
	}
	makeValidStage4 := func() string {
		return mustJSONString(t, Stage4Output{
			Findings: []AdjudicatedItem{
				makeAdjudicatedItem("Missing validation", "spec.md:10", SeverityHigh, ConfidenceHigh, []string{"F-001"}),
			},
			Concerns:      []AdjudicatedItem{},
			Observations:  []AdjudicatedItem{},
			Dismissed:     []DismissedItem{},
			CoverageAudit: makeCoverageAudit(charterIDs, nil),
		})
	}

	t.Run("no ctx deadline: initial gets rc.Timeout and repair gets rc.RepairTimeout", func(t *testing.T) {
		var mu sync.Mutex
		var s4Timeouts []time.Duration
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						Findings: []Finding{makeValidFinding("Missing validation", "spec.md:10", SeverityHigh, ConfidenceHigh, "correctness")},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					mu.Lock()
					attempt := len(s4Timeouts)
					s4Timeouts = append(s4Timeouts, req.Timeout)
					mu.Unlock()
					if attempt == 0 {
						return makeDropDraft(), nil
					}
					return makeValidStage4(), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		_, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
			Timeout:   8 * time.Minute,
			RoleProviders: map[string]RoleProvider{
				adjudicatorRoleID: {
					Provider:      prov,
					Timeout:       12 * time.Minute,
					RepairTimeout: 8 * time.Minute,
				},
			},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if len(s4Timeouts) != 2 {
			t.Fatalf("expected 2 Stage 4 calls (initial + repair), got %d (%v)", len(s4Timeouts), s4Timeouts)
		}
		if s4Timeouts[0] != 12*time.Minute {
			t.Errorf("initial Stage 4 Timeout = %s, want 12m0s", s4Timeouts[0])
		}
		if s4Timeouts[1] != 8*time.Minute {
			t.Errorf("repair Stage 4 Timeout = %s, want 8m0s", s4Timeouts[1])
		}
	})

	t.Run("tight ctx deadline (45s left): repair Timeout clamped to remaining - 15s", func(t *testing.T) {
		var mu sync.Mutex
		var s4Timeouts []time.Duration
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					return mustJSONString(t, Stage2Output{
						Findings: []Finding{makeValidFinding("Missing validation", "spec.md:10", SeverityHigh, ConfidenceHigh, "correctness")},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					mu.Lock()
					attempt := len(s4Timeouts)
					s4Timeouts = append(s4Timeouts, req.Timeout)
					mu.Unlock()
					if attempt == 0 {
						return makeDropDraft(), nil
					}
					return makeValidStage4(), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()

		_, err := Run(ctx, Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
			Timeout:   8 * time.Minute,
			RoleProviders: map[string]RoleProvider{
				adjudicatorRoleID: {
					Provider:      prov,
					Timeout:       12 * time.Minute,
					RepairTimeout: 8 * time.Minute,
				},
			},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if len(s4Timeouts) != 2 {
			t.Fatalf("expected 2 Stage 4 calls, got %d (%v)", len(s4Timeouts), s4Timeouts)
		}
		if s4Timeouts[0] != 12*time.Minute {
			t.Errorf("initial Stage 4 Timeout = %s, want 12m0s", s4Timeouts[0])
		}
		if s4Timeouts[1] <= 20*time.Second || s4Timeouts[1] > 31*time.Second {
			t.Errorf("clamped repair Timeout = %s, want ~30s (remaining 45s - 15s)", s4Timeouts[1])
		}
	})

	t.Run("boundary remaining deadlines (15s and 20s): clampRepairTimeout returns (0, false) and invokeWithRepair skips doomed repair", func(t *testing.T) {
		for _, remaining := range []time.Duration{15 * time.Second, 20 * time.Second} {
			t.Run(remaining.String(), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), remaining)
				defer cancel()

				if gotDur, ok := clampRepairTimeout(ctx, 8*time.Minute, stage4RepairDeadlineReserve); ok || gotDur != 0 {
					t.Fatalf("clampRepairTimeout(remaining=%s, reserve=%s) = (%s, %v), want (0, false)", remaining, stage4RepairDeadlineReserve, gotDur, ok)
				}

				var s4Calls int32
				prov := provider.NewMockProvider(provider.MockConfig{
					ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
						switch {
						case bytes.Equal(req.JSONSchema, s2Schema):
							return mustJSONString(t, Stage2Output{
								Findings: []Finding{makeValidFinding("Missing validation", "spec.md:10", SeverityHigh, ConfidenceHigh, "correctness")},
							}), nil
						case bytes.Equal(req.JSONSchema, s4Schema):
							atomic.AddInt32(&s4Calls, 1)
							return makeDropDraft(), nil
						default:
							return "", fmt.Errorf("unexpected schema")
						}
					},
				})

				_, err := Run(ctx, Request{
					Mode:      evidence.ModeBAR,
					Workspace: ws,
					Provider:  prov,
					Charters:  charters,
					Timeout:   8 * time.Minute,
					RoleProviders: map[string]RoleProvider{
						adjudicatorRoleID: {
							Provider:      prov,
							Timeout:       12 * time.Minute,
							RepairTimeout: 8 * time.Minute,
						},
					},
				})
				if !errors.Is(err, provider.ErrTimeout) {
					t.Fatalf("expected local provider.ErrTimeout when skipping doomed repair, got: %v", err)
				}
				if ctx.Err() != nil {
					t.Fatalf("expected ctx.Err() == nil after skipped repair, got: %v", ctx.Err())
				}
				if got := atomic.LoadInt32(&s4Calls); got != 1 {
					t.Fatalf("expected doomed repair attempt to be skipped (1 Stage 4 call), got %d calls", got)
				}
			})
		}
	})

	t.Run("Stage 2 repair with 15s remaining on ctx.Deadline dispatches normally (repairReserve == 0)", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		if gotDur, ok := clampRepairTimeout(ctx, 8*time.Minute, 0); !ok || gotDur != 8*time.Minute {
			t.Fatalf("clampRepairTimeout(remaining=15s, reserve=0) = (%s, %v), want (8m0s, true)", gotDur, ok)
		}

		var s2Calls int32
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					if atomic.AddInt32(&s2Calls, 1) == 1 {
						// Trigger Stage 2 schema/semantic repair.
						return `{"broken":"output"}`, nil
					}
					return mustJSONString(t, Stage2Output{
						Findings: []Finding{makeValidFinding("Missing validation", "spec.md:10", SeverityHigh, ConfidenceHigh, "correctness")},
					}), nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					return makeValidStage4(), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(ctx, Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
			Timeout:   8 * time.Minute,
		})
		if err != nil {
			t.Fatalf("expected Stage 2 repair with 15s remaining to dispatch and succeed, got error: %v", err)
		}
		if got := atomic.LoadInt32(&s2Calls); got != 2 {
			t.Fatalf("expected 2 Stage 2 calls (initial + repair), got %d", got)
		}
		if len(res.Findings) != 1 {
			t.Fatalf("expected 1 adjudicated finding, got %d", len(res.Findings))
		}
	})
}

func TestRunStage4_DegradedFallbackOnRepairTimeoutAndUnrepairable(t *testing.T) {
	ws := stageBARWorkspace(t)
	charters := testCharters(t, "security-abuse", "intent-requirements")
	charterIDs := []string{charters[0].ID, charters[1].ID}
	s2Schema := Stage2Schema()
	s3Schema := Stage3Schema()
	s4Schema := Stage4Schema()

	f1 := makeValidFinding("Auth bypass on admin route", "api.go:10", SeverityHigh, ConfidenceHigh, "security")
	f2 := makeValidFinding("Unchecked nil pointer in cache", "cache.go:42", SeverityCritical, ConfidenceMedium, "correctness")
	f2.Recommendation = "Add nil guard before dereferencing entry."
	f2.EvidenceBasis = EvidenceBasisTargetTextOnly
	f2.VerificationHint = "For the author: inspect cache.go:42."
	f3 := makeValidFinding("Minor logging typo", "log.go:8", SeverityLow, ConfidenceLow, "correctness")
	f4 := makeValidFinding("Missing timeout on HTTP client", "client.go:25", SeverityMedium, ConfidenceMedium, "correctness")

	makeStage4WithIDs := func(ids ...string) string {
		items := make([]AdjudicatedItem, 0, len(ids))
		for _, id := range ids {
			items = append(items, makeAdjudicatedItem("Upheld "+id, "file.go:1", SeverityLow, ConfidenceMedium, []string{id}))
		}
		return mustJSONString(t, Stage4Output{
			Findings:      items,
			Concerns:      []AdjudicatedItem{},
			Observations:  []AdjudicatedItem{},
			Dismissed:     []DismissedItem{},
			CoverageAudit: makeCoverageAudit(charterIDs, nil),
		})
	}

	t.Run("drops F-002 (1 of 3) and repair times out with ctx alive -> degraded fallback succeeds", func(t *testing.T) {
		var s4Attempt int32
		prov := &multiModelMockProvider{
			name: "fake-degraded",
			invokeFn: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == charters[0].ID {
						return provider.InvokeResponse{
							Content: mustJSONString(t, Stage2Output{Findings: []Finding{f1, f3}}),
							Model:   "model-s2",
						}, nil
					}
					return provider.InvokeResponse{
						Content: mustJSONString(t, Stage2Output{Findings: []Finding{f2}}),
						Model:   "model-s2",
					}, nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`, Model: "model-s3"}, nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					att := atomic.AddInt32(&s4Attempt, 1)
					if att == 1 {
						// Sorted order by severity: F-001 = f2 (critical), F-002 = f1 (high), F-003 = f3 (low).
						// Drop F-002 (high severity).
						return provider.InvokeResponse{
							Content: makeStage4WithIDs("F-001", "F-003"),
							Model:   "model-draft-0",
						}, nil
					}
					return provider.InvokeResponse{Model: "model-timeout"}, fmt.Errorf("repair hung: %w", provider.ErrTimeout)
				default:
					return provider.InvokeResponse{}, fmt.Errorf("unexpected schema")
				}
			},
		}

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("expected degraded Stage 4 fallback to succeed, got error: %v", err)
		}

		// Verify synthetic A-DEGRADED-001 Tier 2 concern preserves F-002 (f1: high).
		var degraded *AdjudicatedItem
		for i := range res.Concerns {
			if res.Concerns[i].ID == "A-DEGRADED-001" {
				degraded = &res.Concerns[i]
				break
			}
		}
		if degraded == nil {
			t.Fatalf("expected synthetic concern A-DEGRADED-001, got concerns: %+v", res.Concerns)
		}
		if degraded.Severity != f1.Severity ||
			degraded.Location != f1.Location ||
			degraded.Finding != f1.Finding ||
			degraded.Evidence != f1.Evidence ||
			degraded.Recommendation != f1.Recommendation ||
			degraded.Confidence != f1.Confidence ||
			degraded.EvidenceBasis != f1.EvidenceBasis ||
			degraded.VerificationHint != f1.VerificationHint ||
			!reflect.DeepEqual(degraded.SourceFindingIDs, []string{"F-002"}) {
			t.Errorf("synthetic A-DEGRADED-001 fields mismatch:\ngot:  %+v\nwant: %+v", *degraded, f1)
		}

		// Verify single-line DEGRADED STAGE 4 warning.
		foundWarn := false
		for _, w := range res.Warnings {
			if strings.Contains(w, "DEGRADED STAGE 4") && strings.Contains(w, "F-002") {
				if strings.ContainsAny(w, "\r\n") {
					t.Errorf("DEGRADED STAGE 4 warning must be single-line, got %q", w)
				}
				foundWarn = true
			}
		}
		if !foundWarn {
			t.Errorf("expected DEGRADED STAGE 4 warning citing F-002, got %v", res.Warnings)
		}

		// Verify Result.DegradedDroppedSeverities populated.
		if !reflect.DeepEqual(res.DegradedDroppedSeverities, []Severity{SeverityHigh}) {
			t.Errorf("DegradedDroppedSeverities = %v, want [high]", res.DegradedDroppedSeverities)
		}
	})

	t.Run("repair exhaustion (err == nil && flaggedOut != nil) recovers without panic", func(t *testing.T) {
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == charters[0].ID {
						return mustJSONString(t, Stage2Output{Findings: []Finding{f1, f3}}), nil
					}
					return mustJSONString(t, Stage2Output{Findings: []Finding{f2}}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					return `{"challenges":[],"new_findings":[]}`, nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					// Both initial and repair drop F-002 -> repair exhausts with flaggedOut != nil, err == nil.
					return makeStage4WithIDs("F-001", "F-003"), nil
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("expected degraded recovery on repair exhaustion, got: %v", err)
		}
		if len(res.Concerns) != 1 || res.Concerns[0].ID != "A-DEGRADED-001" {
			t.Fatalf("expected 1 synthetic concern A-DEGRADED-001, got %+v", res.Concerns)
		}
		if !reflect.DeepEqual(res.DegradedDroppedSeverities, []Severity{SeverityHigh}) {
			t.Errorf("DegradedDroppedSeverities = %v, want [high]", res.DegradedDroppedSeverities)
		}
	})

	t.Run("dropped Stage 3 candidate S3-001 maps cleanly into A-DEGRADED-001 and DegradedDroppedSeverities", func(t *testing.T) {
		s3Finding := makeValidFinding("Cross-module lock inversion", "lock.go:99", SeverityCritical, ConfidenceMedium, "concurrency")
		s3Finding.EvidenceBasis = EvidenceBasisTargetTextOnly
		var s4Attempt int32
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == charters[0].ID {
						return mustJSONString(t, Stage2Output{Findings: []Finding{f1}}), nil
					}
					return mustJSONString(t, Stage2Output{Findings: []Finding{f3}}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == charters[0].ID {
						return mustJSONString(t, Stage3Output{
							Challenges:  []Challenge{},
							NewFindings: []Finding{s3Finding},
						}), nil
					}
					return `{"challenges":[],"new_findings":[]}`, nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					if atomic.AddInt32(&s4Attempt, 1) == 1 {
						// Drop S3-001 (1 of 3 candidates: F-001, F-002, S3-001).
						return makeStage4WithIDs("F-001", "F-002"), nil
					}
					return "", fmt.Errorf("repair timeout: %w", provider.ErrTimeout)
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		res, err := Run(context.Background(), Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if err != nil {
			t.Fatalf("expected degraded recovery for dropped S3-001, got: %v", err)
		}
		if len(res.Concerns) != 1 || res.Concerns[0].ID != "A-DEGRADED-001" {
			t.Fatalf("expected A-DEGRADED-001 concern, got %+v", res.Concerns)
		}
		got := res.Concerns[0]
		if got.Finding != s3Finding.Finding || got.Location != s3Finding.Location || got.Severity != SeverityCritical || !reflect.DeepEqual(got.SourceFindingIDs, []string{"S3-001"}) {
			t.Errorf("S3-001 synthetic concern mismatch: %+v", got)
		}
		if !reflect.DeepEqual(res.DegradedDroppedSeverities, []Severity{SeverityCritical}) {
			t.Errorf("DegradedDroppedSeverities = %v, want [critical]", res.DegradedDroppedSeverities)
		}
	})

	t.Run("evidenceTruncated warning propagates on both normal and degraded Stage 4 paths", func(t *testing.T) {
		dir := t.TempDir()
		bigTarget := filepath.Join(dir, "big.md")
		if err := os.WriteFile(bigTarget, []byte(strings.Repeat("line of spec content\n", 15000)), 0o600); err != nil {
			t.Fatalf("write big.md: %v", err)
		}
		bigWS, err := evidence.Stage(context.Background(), evidence.StageRequest{
			Mode:    evidence.ModeBAR,
			Targets: []string{bigTarget},
			Task:    "Review big spec.",
		})
		if err != nil {
			t.Fatalf("evidence.Stage: %v", err)
		}
		defer func() { _ = bigWS.Close() }()

		for _, degrade := range []bool{false, true} {
			name := "normal"
			if degrade {
				name = "degraded"
			}
			t.Run(name, func(t *testing.T) {
				var s4Attempt int32
				prov := provider.NewMockProvider(provider.MockConfig{
					ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
						switch {
						case bytes.Equal(req.JSONSchema, s2Schema):
							cid := charterIDFromSystemPrompt(req.SystemPrompt)
							if cid == charters[0].ID {
								return mustJSONString(t, Stage2Output{Findings: []Finding{f1}}), nil
							}
							return mustJSONString(t, Stage2Output{Findings: []Finding{f3}}), nil
						case bytes.Equal(req.JSONSchema, s3Schema):
							return `{"challenges":[],"new_findings":[]}`, nil
						case bytes.Equal(req.JSONSchema, s4Schema):
							if !degrade {
								return makeStage4WithIDs("F-001", "F-002"), nil
							}
							if atomic.AddInt32(&s4Attempt, 1) == 1 {
								return makeStage4WithIDs("F-001"), nil
							}
							return "", fmt.Errorf("timeout: %w", provider.ErrTimeout)
						default:
							return "", fmt.Errorf("unexpected schema")
						}
					},
				})

				res, err := Run(context.Background(), Request{
					Mode:      evidence.ModeBAR,
					Workspace: bigWS,
					Provider:  prov,
					Charters:  charters,
				})
				if err != nil {
					t.Fatalf("Run(%s) failed: %v", name, err)
				}
				foundTruncWarn := false
				for _, w := range res.Warnings {
					if strings.Contains(strings.ToLower(w), "stage4") && strings.Contains(strings.ToLower(w), "truncat") {
						foundTruncWarn = true
						break
					}
				}
				if !foundTruncWarn {
					t.Errorf("Run(%s): expected Stage 4 evidence truncation warning in Result.Warnings, got %v", name, res.Warnings)
				}
			})
		}
	})

	t.Run("multi-attempt best-draft selection picks attempt 1 with model m2", func(t *testing.T) {
		var s4Attempt int32
		retries := 2
		prov := &multiModelMockProvider{
			name: "fake-multi-attempt",
			invokeFn: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == charters[0].ID {
						return provider.InvokeResponse{
							Content: mustJSONString(t, Stage2Output{Findings: []Finding{f1, f3}}),
							Model:   "m2",
						}, nil
					}
					return provider.InvokeResponse{
						Content: mustJSONString(t, Stage2Output{Findings: []Finding{f2, f4}}),
						Model:   "m2",
					}, nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`, Model: "m2"}, nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					switch atomic.AddInt32(&s4Attempt, 1) {
					case 1:
						// Attempt 0: drops 2 of 4 (F-003, F-004).
						return provider.InvokeResponse{
							Content: makeStage4WithIDs("F-001", "F-002"),
							Model:   "m1",
						}, nil
					case 2:
						// Repair attempt 1: drops only 1 of 4 (F-004), model "m2".
						return provider.InvokeResponse{
							Content: makeStage4WithIDs("F-001", "F-002", "F-003"),
							Model:   "m2",
						}, nil
					default:
						// Repair attempt 2: times out.
						return provider.InvokeResponse{Model: "m3"}, fmt.Errorf("timeout: %w", provider.ErrTimeout)
					}
				default:
					return provider.InvokeResponse{}, fmt.Errorf("unexpected schema")
				}
			},
		}

		res, err := Run(context.Background(), Request{
			Mode:             evidence.ModeBAR,
			Workspace:        ws,
			Provider:         prov,
			Charters:         charters,
			MaxRepairRetries: &retries,
		})
		if err != nil {
			t.Fatalf("expected best-draft recovery from attempt 1, got: %v", err)
		}
		if len(res.Findings) != 3 {
			t.Fatalf("expected 3 findings from attempt 1's draft, got %d", len(res.Findings))
		}
		if len(res.Concerns) != 1 || !reflect.DeepEqual(res.Concerns[0].SourceFindingIDs, []string{"F-004"}) {
			t.Fatalf("expected only F-004 preserved as A-DEGRADED-001, got %+v", res.Concerns)
		}
		if res.Model != "m2" {
			t.Errorf("expected producing attempt 1's model %q to be preserved in Result.Model, got %q", "m2", res.Model)
		}
	})

	t.Run("completeness bound fail-closed: 2 of 2 dropped and 2 of 3 dropped both fail", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			s2Charter0   []Finding
			s2Charter1   []Finding
			s4KeptIDs    []string
		}{
			{
				name:       "all dropped (2 of 2)",
				s2Charter0: []Finding{f1},
				s2Charter1: []Finding{f2},
				s4KeptIDs:  nil,
			},
			{
				name:       "over 50 percent dropped (2 of 3)",
				s2Charter0: []Finding{f1, f3},
				s2Charter1: []Finding{f2},
				s4KeptIDs:  []string{"F-001"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var s4Attempt int32
				prov := provider.NewMockProvider(provider.MockConfig{
					ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
						switch {
						case bytes.Equal(req.JSONSchema, s2Schema):
							if charterIDFromSystemPrompt(req.SystemPrompt) == charters[0].ID {
								return mustJSONString(t, Stage2Output{Findings: tc.s2Charter0}), nil
							}
							return mustJSONString(t, Stage2Output{Findings: tc.s2Charter1}), nil
						case bytes.Equal(req.JSONSchema, s3Schema):
							return `{"challenges":[],"new_findings":[]}`, nil
						case bytes.Equal(req.JSONSchema, s4Schema):
							if atomic.AddInt32(&s4Attempt, 1) == 1 {
								return makeStage4WithIDs(tc.s4KeptIDs...), nil
							}
							return "", fmt.Errorf("timeout: %w", provider.ErrTimeout)
						default:
							return "", fmt.Errorf("unexpected schema")
						}
					},
				})

				_, err := Run(context.Background(), Request{
					Mode:      evidence.ModeBAR,
					Workspace: ws,
					Provider:  prov,
					Charters:  charters,
				})
				if err == nil {
					t.Fatalf("%s: expected fail-closed error, got nil", tc.name)
				}
			})
		}
	})

	t.Run("outer ctx cancellation fails closed with no degraded fallback", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var s4Attempt int32
		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				switch {
				case bytes.Equal(req.JSONSchema, s2Schema):
					if charterIDFromSystemPrompt(req.SystemPrompt) == charters[0].ID {
						return mustJSONString(t, Stage2Output{Findings: []Finding{f1, f3}}), nil
					}
					return mustJSONString(t, Stage2Output{Findings: []Finding{f2}}), nil
				case bytes.Equal(req.JSONSchema, s3Schema):
					return `{"challenges":[],"new_findings":[]}`, nil
				case bytes.Equal(req.JSONSchema, s4Schema):
					if atomic.AddInt32(&s4Attempt, 1) == 1 {
						return makeStage4WithIDs("F-001", "F-003"), nil
					}
					cancel()
					return "", context.Canceled
				default:
					return "", fmt.Errorf("unexpected schema")
				}
			},
		})

		_, err := Run(ctx, Request{
			Mode:      evidence.ModeBAR,
			Workspace: ws,
			Provider:  prov,
			Charters:  charters,
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled on outer ctx cancel, got: %v", err)
		}
	})

	t.Run("fabricated ID or malformed JSON initial draft fails closed", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			initial string
		}{
			{
				name:    "fabricated ID F-999",
				initial: makeStage4WithIDs("F-001", "F-999"),
			},
			{
				name:    "malformed JSON",
				initial: `{"findings": [broken`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var s4Attempt int32
				prov := provider.NewMockProvider(provider.MockConfig{
					ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
						switch {
						case bytes.Equal(req.JSONSchema, s2Schema):
							if charterIDFromSystemPrompt(req.SystemPrompt) == charters[0].ID {
								return mustJSONString(t, Stage2Output{Findings: []Finding{f1, f3}}), nil
							}
							return mustJSONString(t, Stage2Output{Findings: []Finding{f2}}), nil
						case bytes.Equal(req.JSONSchema, s3Schema):
							return `{"challenges":[],"new_findings":[]}`, nil
						case bytes.Equal(req.JSONSchema, s4Schema):
							if atomic.AddInt32(&s4Attempt, 1) == 1 {
								return tc.initial, nil
							}
							return "", fmt.Errorf("timeout: %w", provider.ErrTimeout)
						default:
							return "", fmt.Errorf("unexpected schema")
						}
					},
				})

				_, err := Run(context.Background(), Request{
					Mode:      evidence.ModeBAR,
					Workspace: ws,
					Provider:  prov,
					Charters:  charters,
				})
				if err == nil {
					t.Fatalf("%s: expected fail-closed error, got nil", tc.name)
				}
			})
		}
	})
}

type multiModelMockProvider struct {
	name     string
	invokeFn func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error)
}

func (m *multiModelMockProvider) Name() string { return m.name }
func (m *multiModelMockProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{SupportsReadOnlyTools: false}
}
func (m *multiModelMockProvider) Invoke(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
	return m.invokeFn(ctx, req)
}
