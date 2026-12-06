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
		Finding:         title,
		Location:        loc,
		Severity:        sev,
		Category:        cat,
		Evidence:        fmt.Sprintf("Observed concrete defect at %s in staged artifact.", loc),
		FailureScenario: fmt.Sprintf("Under load at %s, invalid state causes silent data corruption.", loc),
		Impact:          "Users experience silent corruption and failed audit checks.",
		Recommendation:  "Validate input strictly and fail closed before persisting.",
		Confidence:      conf,
	}
}

func makeAdjudicatedItem(title, loc string, sev Severity, conf Confidence, sources []string) AdjudicatedItem {
	return AdjudicatedItem{
		Finding:               title,
		Location:              loc,
		Severity:              sev,
		Category:              "correctness",
		Evidence:              fmt.Sprintf("Verified evidence at %s.", loc),
		FailureScenario:       fmt.Sprintf("Failure triggers at %s when malformed input arrives.", loc),
		Impact:                "Service returns incorrect results.",
		Recommendation:        "Enforce explicit validation guard.",
		Confidence:            conf,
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
								Finding:               "Low severity spec ambiguity",
								Location:              "spec.md:10",
								Severity:              SeverityLow,
								Category:              "requirements",
								Evidence:              "spec.md:10 phrasing is ambiguous.",
								FailureScenario:       "",
								Impact:                "Implementers may interpret wording differently.",
								Recommendation:        "Clarify wording.",
								Confidence:            ConfidenceMedium,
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

	t.Run("runtime timeout during repair fails fast and is never swallowed as FlaggedOutput", func(t *testing.T) {
		ws := stageBARWorkspace(t)
		charters := testCharters(t, "intent-requirements", "ruleset-compliance")

		prov := provider.NewMockProvider(provider.MockConfig{
			ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
				if isRepairPrompt(req.SystemPrompt) {
					return "", fmt.Errorf("%w: repair timed out", provider.ErrTimeout)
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
		if !errors.Is(err, provider.ErrTimeout) {
			t.Fatalf("expected provider.ErrTimeout from repair failure, got %v", err)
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

			// First launched worker waits briefly for a sibling to enter, then fails with ErrTimeout.
			// Siblings block on <-ctx.Done() so we can prove they cancel and join before Run returns.
			if n == 1 {
				select {
				case <-blockerStarted:
				case <-time.After(2 * time.Second):
				}
				return "", fmt.Errorf("%w: simulated provider timeout", provider.ErrTimeout)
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
	if !errors.Is(err, provider.ErrTimeout) {
		t.Fatalf("expected root-cause provider.ErrTimeout, got %v", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("returned error must be root cause ErrTimeout, not context.Canceled: %v", err)
	}
	// With MaxConcurrency: 2 and 4 charters, the 2 queued charters should never launch after cancellation.
	if launched := launchedCount.Load(); launched > 2 {
		t.Fatalf("expected semaphore post-acquire guard to prevent launching >2 workers, launched %d", launched)
	}
	if !strings.Contains(stderr.String(), "canceled_by_sibling") {
		t.Fatalf("expected canceled_by_sibling in stderr diagnostics, got %q", stderr.String())
	}
}
