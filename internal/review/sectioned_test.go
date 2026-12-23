package review

import (
	"context"
	"encoding/json"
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

var untrustedEvidenceNonceRe = regexp.MustCompile(`<<<UNTRUSTED_EVIDENCE_([0-9a-f]{32})>>>`)

func copyTestCharters(t *testing.T, ids ...string) []charter.Charter {
	t.Helper()
	builtins, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins: %v", err)
	}
	byID := make(map[string]charter.Charter, len(builtins))
	for _, c := range builtins {
		byID[c.ID] = c
	}
	out := make([]charter.Charter, 0, len(ids))
	for _, id := range ids {
		c, ok := byID[id]
		if !ok {
			t.Fatalf("copy charter %q not found in builtins", id)
		}
		out = append(out, c)
	}
	return out
}

func stageSectionedCopyWorkspace(t *testing.T, sectionTexts []string) (*evidence.StagedWorkspace, []evidence.CopySection) {
	t.Helper()
	dir := t.TempDir()
	fullText := strings.Join(sectionTexts, "\n")
	target := filepath.Join(dir, "novel.md")
	if err := os.WriteFile(target, []byte(fullText), 0o600); err != nil {
		t.Fatalf("write novel.md: %v", err)
	}
	ws, err := evidence.Stage(context.Background(), evidence.StageRequest{
		Mode:    evidence.ModeBAR,
		Targets: []string{target},
		Task:    "Review this manuscript for editorial, continuity, and prose defects.",
	})
	if err != nil {
		t.Fatalf("evidence.Stage: %v", err)
	}
	t.Cleanup(func() { _ = ws.Close() })

	sections := make([]evidence.CopySection, len(sectionTexts))
	lineCursor := 1
	for i, txt := range sectionTexts {
		lineCount := strings.Count(txt, "\n") + 1
		sec := evidence.CopySection{
			Index: i + 1,
			ID:    fmt.Sprintf("S%d", i+1),
			Label: fmt.Sprintf("Chapter %d", i+1),
			Slices: []evidence.SectionSlice{
				{
					RelPath:   "novel.md",
					StartLine: lineCursor,
					EndLine:   lineCursor + lineCount - 1,
					ByteCount: int64(len(txt)),
					Content:   []byte(txt),
				},
			},
			TotalBytes: int64(len(txt)),
		}
		lineCursor += lineCount
		sections[i] = sec
	}
	staged, err := evidence.StageSections(ws, sections)
	if err != nil {
		t.Fatalf("StageSections: %v", err)
	}
	return ws, staged
}

func buildSimpleSectionedPlan(sections []evidence.CopySection, charters []charter.Charter) *evidence.SectionedPlan {
	allIDs := make([]string, len(sections))
	for i, s := range sections {
		allIDs[i] = s.ID
	}
	assignments := make([]evidence.SectionAssignment, 0, len(charters))
	var synth []string
	total2A := 0
	for _, c := range charters {
		incSynth := IsLedgerProducerCharter(c.ID)
		if incSynth && len(sections) >= 2 {
			synth = append(synth, c.ID)
		}
		assignments = append(assignments, evidence.SectionAssignment{
			CharterID:                     c.ID,
			SectionIDs:                    append([]string(nil), allIDs...),
			IncludesCrossSectionSynthesis: incSynth,
		})
		total2A += len(allIDs)
	}
	return &evidence.SectionedPlan{
		Sections:               sections,
		SectionMaxBytes:        evidence.DefaultSectionMaxBytes,
		Assignments:            assignments,
		SynthesisCharters:      synth,
		TotalStage2Invocations: total2A + len(synth),
	}
}

type recordedCall struct {
	Req provider.InvokeRequest
}

type sectionedFakeProvider struct {
	name          string
	supportsTools bool
	mu            sync.Mutex
	calls         []recordedCall
	handler       func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error)
}

func (p *sectionedFakeProvider) Name() string { return p.name }
func (p *sectionedFakeProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{SupportsReadOnlyTools: p.supportsTools}
}
func (p *sectionedFakeProvider) Invoke(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
	p.mu.Lock()
	p.calls = append(p.calls, recordedCall{Req: req})
	p.mu.Unlock()
	return p.handler(ctx, req)
}
func (p *sectionedFakeProvider) recorded() []recordedCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]recordedCall, len(p.calls))
	copy(out, p.calls)
	return out
}

func extractSectionIDFromPrompt(userPrompt string) string {
	re := regexp.MustCompile(`sections/S(\d+)\.txt`)
	m := re.FindStringSubmatch(userPrompt)
	if len(m) == 2 {
		var n int
		_, _ = fmt.Sscanf(m[1], "%d", &n)
		return fmt.Sprintf("S%d", n)
	}
	return ""
}

func isStage2BPrompt(sys string) bool {
	return strings.Contains(sys, "Stage 2B (Cross-Section")
}

func isStage3Prompt(sys string) bool {
	return strings.Contains(sys, "Stage 3 (Anonymized Challenge Round)")
}

func isStage4Prompt(sys string) bool {
	return strings.Contains(sys, "Stage 4 Editorial Adjudicator") || strings.Contains(sys, "Stage 4 Adjudicator")
}

func makeStage4PassThroughResponse(t *testing.T, userPrompt string, charters []charter.Charter) string {
	t.Helper()
	// Extract all F-NNN and S3-NNN IDs from the framed Stage 4 packet.
	re := regexp.MustCompile(`"id":"((?:F|S3)-\d{3})"`)
	matches := re.FindAllStringSubmatch(userPrompt, -1)
	seen := map[string]bool{}
	items := []AdjudicatedItem{}
	for _, m := range matches {
		id := m[1]
		if seen[id] {
			continue
		}
		seen[id] = true
		items = append(items, AdjudicatedItem{
			Title:                 "Upheld finding " + id,
			Finding:               "Upheld finding " + id,
			Location:              "[S1] Chapter 1",
			Severity:              SeverityMedium,
			Category:              "editorial",
			Evidence:              "Verified in section prose.",
			FailureScenario:       "Reader notices editorial defect.",
			Impact:                "Reduced manuscript quality.",
			Recommendation:        "Revise the cited line.",
			Confidence:            ConfidenceMedium,
			EvidenceBasis:         EvidenceBasisVerifiedSource,
			VerificationHint:      "Inspect cited chapter line.",
			SourceFindingIDs:      []string{id},
			AdjudicationRationale: "Upheld based on staged evidence.",
		})
	}
	cIDs := make([]string, len(charters))
	for i, c := range charters {
		cIDs[i] = c.ID
	}
	out := Stage4Output{
		Findings:      items,
		Concerns:      []AdjudicatedItem{},
		Observations:  []AdjudicatedItem{},
		Dismissed:     []DismissedItem{},
		CoverageAudit: makeCoverageAudit(cIDs, nil),
	}
	return mustJSONString(t, out)
}

// Test 1 (unit): Stage2SectionLedgerSchema validation & negative cases (mismatched section_id, oversized arrays).
func TestValidateStage2SectionLedgerOutput(t *testing.T) {
	validPayload := Stage2SectionLedgerOutput{
		NoFindings: false,
		Findings: []Finding{
			makeValidFinding("Continuity issue", "[S2] Chapter 2:4", SeverityHigh, ConfidenceHigh, "continuity"),
		},
		SectionLedger: SectionLedger{
			SectionID:      "S2",
			Characters:     []string{"Mara — courier with brass compass"},
			Objects:        []string{"brass compass"},
			Locations:      []string{"Ashford Station"},
			TimelineEvents: []string{"Day 2 dawn: train departs"},
			PlotThreads:    []string{"Encrypted letter delivery"},
		},
	}
	raw := mustJSON(t, validPayload)
	got, err := ValidateStage2SectionLedgerOutput(raw, "S2")
	if err != nil {
		t.Fatalf("ValidateStage2SectionLedgerOutput(valid): %v", err)
	}
	if got.SectionLedger.SectionID != "S2" {
		t.Fatalf("SectionID = %q, want S2", got.SectionLedger.SectionID)
	}

	// Negative: mismatched section_id must fail with ErrSemanticValidation (triggers repair!).
	wrongSec := validPayload
	wrongSec.SectionLedger.SectionID = "S9"
	_, err = ValidateStage2SectionLedgerOutput(mustJSON(t, wrongSec), "S2")
	if !errors.Is(err, ErrSemanticValidation) {
		t.Fatalf("mismatched section_id: want ErrSemanticValidation, got %v", err)
	}

	// Negative: oversized characters (> 12) must fail validation (repairable).
	overChars := validPayload
	overChars.SectionLedger.Characters = make([]string, 13)
	for i := range overChars.SectionLedger.Characters {
		overChars.SectionLedger.Characters[i] = fmt.Sprintf("Character %d", i+1)
	}
	_, err = ValidateStage2SectionLedgerOutput(mustJSON(t, overChars), "S2")
	if err == nil || !isRepairableValidationError(err) {
		t.Fatalf("oversized characters (>12): want repairable validation error, got %v", err)
	}

	// Negative: oversized locations (> 8) must fail validation (repairable).
	overLocs := validPayload
	overLocs.SectionLedger.Locations = make([]string, 9)
	for i := range overLocs.SectionLedger.Locations {
		overLocs.SectionLedger.Locations[i] = fmt.Sprintf("Location %d", i+1)
	}
	_, err = ValidateStage2SectionLedgerOutput(mustJSON(t, overLocs), "S2")
	if err == nil || !isRepairableValidationError(err) {
		t.Fatalf("oversized locations (>8): want repairable validation error, got %v", err)
	}

	// Negative: entry > 120 runes must fail with ErrSemanticValidation.
	longItem := validPayload
	longItem.SectionLedger.PlotThreads = []string{strings.Repeat("x", 121)}
	_, err = ValidateStage2SectionLedgerOutput(mustJSON(t, longItem), "S2")
	if !errors.Is(err, ErrSemanticValidation) {
		t.Fatalf("item > 120 runes: want ErrSemanticValidation, got %v", err)
	}
}

// Test 2: MergeSectionLedgers canonical order, priority truncation, and anti-spoofing provenance tags.
func TestMergeSectionLedgersAndProvenanceTags(t *testing.T) {
	t.Run("canonical order and case-insensitive dedup", func(t *testing.T) {
		byCharter := map[string]SectionLedger{
			"copy-narrative-coherence": {
				SectionID:   "S1",
				Characters:  []string{"mara", "Corin"},
				PlotThreads: []string{"Thread B"},
			},
			"copy-continuity-canon": {
				SectionID:   "S1",
				Characters:  []string{"Mara", "Vex"},
				PlotThreads: []string{"Thread A"},
			},
		}
		merged, warns := MergeSectionLedgers("S1", byCharter, int(evidence.MaxLedgerBytesPerSection))
		if len(warns) != 0 {
			t.Fatalf("unexpected warnings: %v", warns)
		}
		wantChars := []string{"Mara", "Vex", "Corin"}
		if !reflect.DeepEqual(merged.Characters, wantChars) {
			t.Fatalf("Characters = %v, want %v (continuity-canon first, case-insensitive dedup)", merged.Characters, wantChars)
		}
		wantThreads := []string{"Thread A", "Thread B"}
		if !reflect.DeepEqual(merged.PlotThreads, wantThreads) {
			t.Fatalf("PlotThreads = %v, want %v", merged.PlotThreads, wantThreads)
		}
	})

	t.Run("priority truncation preserves plot_threads over locations and reports dropped counts", func(t *testing.T) {
		pad := func(prefix string, n int) []string {
			out := make([]string, n)
			for i := 0; i < n; i++ {
				out[i] = fmt.Sprintf("%s-%02d-%s", prefix, i+1, strings.Repeat("a", 80))
			}
			return out
		}
		byCharter := map[string]SectionLedger{
			"copy-continuity-canon": {
				SectionID:      "S1",
				PlotThreads:    pad("PLOT", 4),
				Characters:     pad("CHAR", 4),
				Objects:        pad("OBJ", 4),
				TimelineEvents: pad("TIME", 4),
				Locations:      pad("LOC", 4),
			},
		}
		// Tight byte cap forces dropping locations (and possibly timeline_events) while preserving ALL plot_threads.
		merged, warns := MergeSectionLedgers("S1", byCharter, 1200)
		raw, err := json.Marshal(merged)
		if err != nil {
			t.Fatalf("marshal merged: %v", err)
		}
		if len(raw) > 1200 {
			t.Fatalf("merged ledger %d bytes exceeds cap 1200", len(raw))
		}
		if len(merged.PlotThreads) != 4 {
			t.Fatalf("priority truncation dropped plot_threads (got %d, want 4); locations=%d", len(merged.PlotThreads), len(merged.Locations))
		}
		if len(merged.Locations) != 0 {
			t.Fatalf("expected lowest-priority locations to be dropped first, got %d remaining", len(merged.Locations))
		}
		if len(warns) == 0 || !strings.Contains(warns[0], "dropped") || !strings.Contains(warns[0], "locations=4") {
			t.Fatalf("expected warning with exact dropped counts including locations=4, got %v", warns)
		}
	})

	t.Run("anti-spoofing Stage 2A and Stage 2B location normalization", func(t *testing.T) {
		// Spoofed [S1 vs S9] in S3 MUST be stripped and authoritatively tagged [S3].
		got2A := NormalizeStage2ALocation("S3", "[S1 vs S9] Chapter 1:12")
		if got2A != "[S3] Chapter 1:12" {
			t.Fatalf("NormalizeStage2ALocation spoofed = %q, want %q", got2A, "[S3] Chapter 1:12")
		}
		got2APlain := NormalizeStage2ALocation("S2", "Chapter 2, para 3")
		if got2APlain != "[S2] Chapter 2, para 3" {
			t.Fatalf("NormalizeStage2ALocation plain = %q, want %q", got2APlain, "[S2] Chapter 2, para 3")
		}

		// Valid Stage 2B tag preserved.
		got2BValid := NormalizeStage2BLocation(5, "[S1 vs S4] Mara's eye color changes")
		if got2BValid != "[S1 vs S4] Mara's eye color changes" {
			t.Fatalf("NormalizeStage2BLocation valid = %q", got2BValid)
		}
		// Out-of-range [S99 vs S1] replaced with [Cross-Section].
		got2BOutOfRange := NormalizeStage2BLocation(5, "[S99 vs S1] Fake chapter")
		if got2BOutOfRange != "[Cross-Section] Fake chapter" {
			t.Fatalf("NormalizeStage2BLocation out-of-range = %q, want %q", got2BOutOfRange, "[Cross-Section] Fake chapter")
		}
		// Self-pair [S2 vs S2] replaced with [Cross-Section].
		got2BSelf := NormalizeStage2BLocation(5, "[S2 vs S2] Same section")
		if got2BSelf != "[Cross-Section] Same section" {
			t.Fatalf("NormalizeStage2BLocation self-pair = %q, want %q", got2BSelf, "[Cross-Section] Same section")
		}
		// Missing tag normalized to [Cross-Section].
		got2BMissing := NormalizeStage2BLocation(5, "Timeline mismatch")
		if got2BMissing != "[Cross-Section] Timeline mismatch" {
			t.Fatalf("NormalizeStage2BLocation missing = %q, want %q", got2BMissing, "[Cross-Section] Timeline mismatch")
		}
	})
}

// Test 2b (end-to-end): Ledger truncation warning appears in BOTH Result.Warnings AND CoverageAudit.BlindSpots with err == nil.
func TestSectionedRun_LedgerTruncationAuditedInWarningsAndCoverageAudit(t *testing.T) {
	ws, sections := stageSectionedCopyWorkspace(t, []string{
		"# Chapter 1\nMara held the brass compass in Ashford Station.\n",
		"# Chapter 2\nCorin met Mara on the iron bridge.\n",
	})
	charters := copyTestCharters(t, "copy-continuity-canon", "copy-narrative-coherence")
	plan := buildSimpleSectionedPlan(sections, charters)

	bigItem := func(tag string, i int) string {
		// 115 runes each (<= 120 max), 12+12+8+8+8 = 48 items -> > 5 KiB (> 4 KiB cap!)
		return fmt.Sprintf("%s-%02d-%s", tag, i, strings.Repeat("z", 100))
	}
	makeLargeLedger := func(secID, prefix string) SectionLedger {
		mk := func(cat string, n int) []string {
			out := make([]string, n)
			for i := 0; i < n; i++ {
				out[i] = bigItem(prefix+cat, i)
			}
			return out
		}
		return SectionLedger{
			SectionID:      secID,
			Characters:     mk("C", 12),
			Objects:        mk("O", 12),
			Locations:      mk("L", 8),
			TimelineEvents: mk("T", 8),
			PlotThreads:    mk("P", 8),
		}
	}

	prov := &sectionedFakeProvider{
		name: "fake-trunc",
		handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
			switch {
			case isStage4Prompt(req.SystemPrompt):
				return provider.InvokeResponse{Content: makeStage4PassThroughResponse(t, req.UserPrompt, charters)}, nil
			case isStage3Prompt(req.SystemPrompt):
				return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`}, nil
			case isStage2BPrompt(req.SystemPrompt):
				return provider.InvokeResponse{Content: `{"no_findings":true,"no_findings_rationale":"No cross-section contradictions found.","findings":[]}`}, nil
			default:
				secID := extractSectionIDFromPrompt(req.UserPrompt)
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				out := Stage2SectionLedgerOutput{
					NoFindings:          true,
					NoFindingsRationale: "Clean section.",
					Findings:            []Finding{},
					SectionLedger:       makeLargeLedger(secID, cid[:6]),
				}
				return provider.InvokeResponse{Content: mustJSONString(t, out)}, nil
			}
		},
	}

	res, err := Run(context.Background(), Request{
		Mode:          evidence.ModeBAR,
		TargetKind:    charter.TargetCopy,
		AccessPolicy:  AccessInline,
		TargetSummary: "novel.md",
		Workspace:     ws,
		Provider:      prov,
		Charters:      charters,
		SectionedPlan: plan,
	})
	if err != nil {
		t.Fatalf("Run failed on large ledger (must truncate, NEVER ErrValidation): %v", err)
	}
	foundWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "ledger truncated") && strings.Contains(w, "dropped") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("expected ledger truncation warning in Result.Warnings, got %v", res.Warnings)
	}
	foundAudit := false
	for _, bs := range res.CoverageAudit.BlindSpots {
		if strings.Contains(bs, "ledger truncated") && strings.Contains(bs, "dropped") {
			foundAudit = true
			break
		}
	}
	if !foundAudit {
		t.Fatalf("expected ledger truncation note in CoverageAudit.BlindSpots, got %v", res.CoverageAudit.BlindSpots)
	}
}

// Test 3: Global findings cap saturation test (K=24 / saturated units).
func TestSectionedRun_K24FindingsCapSaturation(t *testing.T) {
	const k = 24
	texts := make([]string, k)
	for i := 0; i < k; i++ {
		texts[i] = fmt.Sprintf("# Chapter %d\nShe paused—and looked away.\n", i+1)
	}
	ws, sections := stageSectionedCopyWorkspace(t, texts)
	charters := copyTestCharters(t, "copy-ai-tells", "copy-prose-craft")
	plan := buildSimpleSectionedPlan(sections, charters)

	var mu sync.Mutex
	var stage3Prompts []string
	var stage4Prompts []string

	prov := &sectionedFakeProvider{
		name: "fake-k24",
		handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
			switch {
			case isStage4Prompt(req.SystemPrompt):
				mu.Lock()
				stage4Prompts = append(stage4Prompts, req.UserPrompt)
				mu.Unlock()
				return provider.InvokeResponse{Content: makeStage4PassThroughResponse(t, req.UserPrompt, charters)}, nil
			case isStage3Prompt(req.SystemPrompt):
				mu.Lock()
				stage3Prompts = append(stage3Prompts, req.UserPrompt)
				mu.Unlock()
				return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`}, nil
			default:
				secID := extractSectionIDFromPrompt(req.UserPrompt)
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				var findings []Finding
				if cid == "copy-ai-tells" {
					findings = append(findings, Finding{
						Finding:          fmt.Sprintf("Em-dash inventory for %s (1 em-dash)", secID),
						Location:         fmt.Sprintf("[%s] Chapter line 2", secID),
						Severity:         SeverityLow,
						Category:         "em-dash-inventory",
						Evidence:         `Total: 1 em-dash at line 2: "She paused—and looked away."`,
						FailureScenario:  "Overuse of em-dashes can create repetitive cadence.",
						Impact:           "Mild stylistic cadence repetition.",
						Recommendation:   "Preserve inventory for author review.",
						Confidence:       ConfidenceHigh,
						EvidenceBasis:    EvidenceBasisVerifiedSource,
						VerificationHint: fmt.Sprintf("Inspect %s line 2.", secID),
					})
				}
				// Add bulky non-inventory findings saturating MaxFindingsBytesPerUnit (16 KiB).
				for j := 0; j < 10; j++ {
					findings = append(findings, Finding{
						Finding:          fmt.Sprintf("Bulky prose issue %d in %s", j, secID),
						Location:         fmt.Sprintf("[%s] line %d", secID, j+1),
						Severity:         SeverityMedium,
						Category:         "prose",
						Evidence:         strings.Repeat("evidence-detail ", 90),
						FailureScenario:  strings.Repeat("reader-friction ", 30),
						Impact:           "Slows narrative momentum.",
						Recommendation:   "Tighten phrasing.",
						Confidence:       ConfidenceMedium,
						EvidenceBasis:    EvidenceBasisTargetTextOnly,
						VerificationHint: "Inspect paragraph.",
					})
				}
				out := Stage2Output{
					NoFindings: false,
					Findings:   findings,
				}
				return provider.InvokeResponse{Content: mustJSONString(t, out)}, nil
			}
		},
	}

	res, err := Run(context.Background(), Request{
		Mode:           evidence.ModeBAR,
		TargetKind:     charter.TargetCopy,
		AccessPolicy:   AccessInline,
		TargetSummary:  "novel24.md",
		Workspace:      ws,
		Provider:       prov,
		Charters:       charters,
		SectionedPlan:  plan,
		MaxConcurrency: 12,
	})
	if err != nil {
		t.Fatalf("K=24 Run failed: %v", err)
	}
	maxInline := int(evidence.DefaultCaps().MaxInlineBytes)
	if len(stage3Prompts) != len(charters) {
		t.Fatalf("expected %d Stage 3 prompts, got %d", len(charters), len(stage3Prompts))
	}
	for i, p := range stage3Prompts {
		if len(p) > maxInline {
			t.Fatalf("Stage 3 prompt %d size %d exceeds MaxInlineBytes %d", i, len(p), maxInline)
		}
		for s := 1; s <= k; s++ {
			want := fmt.Sprintf("Em-dash inventory for S%d", s)
			if !strings.Contains(p, want) {
				t.Fatalf("Stage 3 prompt %d missing per-section em-dash inventory %q", i, want)
			}
		}
	}
	if len(stage4Prompts) != 1 {
		t.Fatalf("expected 1 Stage 4 prompt, got %d", len(stage4Prompts))
	}
	if len(stage4Prompts[0]) > maxInline {
		t.Fatalf("Stage 4 prompt size %d exceeds MaxInlineBytes %d", len(stage4Prompts[0]), maxInline)
	}
	for s := 1; s <= k; s++ {
		want := fmt.Sprintf("Em-dash inventory for S%d", s)
		if !strings.Contains(stage4Prompts[0], want) {
			t.Fatalf("Stage 4 prompt missing per-section em-dash inventory %q", want)
		}
	}

	hasCompactionWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "compacted") && strings.Contains(w, "dropped") {
			hasCompactionWarn = true
			break
		}
	}
	if !hasCompactionWarn {
		t.Fatalf("expected compaction/dropped warning in Result.Warnings, got %v", res.Warnings)
	}
	hasCompactionAudit := false
	hasPerUnitAudit := false
	for _, bs := range res.CoverageAudit.BlindSpots {
		if strings.Contains(bs, "compacted") && strings.Contains(bs, "dropped") {
			hasCompactionAudit = true
		}
		if strings.Contains(bs, "per-unit cap") && strings.Contains(bs, "dropped") {
			hasPerUnitAudit = true
		}
	}
	if !hasCompactionAudit {
		t.Fatalf("expected compaction/dropped note in CoverageAudit.BlindSpots, got %v", res.CoverageAudit.BlindSpots)
	}
	if !hasPerUnitAudit {
		t.Fatalf("expected per-unit Stage 2A cap drop note in CoverageAudit.BlindSpots, got %v", res.CoverageAudit.BlindSpots)
	}
}

// Test 4: Determinism under concurrency (MaxConcurrency >= totalUnits) with reversed completion delays.
func TestSectionedRun_ConcurrencyDeterminism(t *testing.T) {
	ws, sections := stageSectionedCopyWorkspace(t, []string{
		"# Chapter 1\nMara carried a silver key.\n",
		"# Chapter 2\nCorin opened the oak door.\n",
		"# Chapter 3\nVex met Mara at the lighthouse.\n",
	})
	charters := copyTestCharters(t, "copy-continuity-canon", "copy-narrative-coherence", "copy-prose-craft")
	plan := buildSimpleSectionedPlan(sections, charters)

	runOnce := func(reverseDelays bool) (string, []string, []string) {
		var mu sync.Mutex
		var stage2BUserPrompt string
		var stage4FindingsOrder []string

		prov := &sectionedFakeProvider{
			name: "fake-det",
			handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				secID := extractSectionIDFromPrompt(req.UserPrompt)
				// Variable delays to reverse goroutine completion order across runs.
				if !isStage3Prompt(req.SystemPrompt) && !isStage4Prompt(req.SystemPrompt) && !isStage2BPrompt(req.SystemPrompt) {
					delay := 1 * time.Millisecond
					if cid == "copy-continuity-canon" {
						if reverseDelays {
							delay = 25 * time.Millisecond
						} else {
							delay = 2 * time.Millisecond
						}
					} else if cid == "copy-narrative-coherence" {
						if reverseDelays {
							delay = 2 * time.Millisecond
						} else {
							delay = 25 * time.Millisecond
						}
					}
					time.Sleep(delay)
				}
				switch {
				case isStage4Prompt(req.SystemPrompt):
					re := regexp.MustCompile(`"id":"(F-\d{3})","charter_id":"([^"]+)","finding":"([^"]+)"`)
					for _, m := range re.FindAllStringSubmatch(req.UserPrompt, -1) {
						mu.Lock()
						stage4FindingsOrder = append(stage4FindingsOrder, m[1]+":"+m[2]+":"+m[3])
						mu.Unlock()
					}
					return provider.InvokeResponse{Content: makeStage4PassThroughResponse(t, req.UserPrompt, charters)}, nil
				case isStage3Prompt(req.SystemPrompt):
					return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`}, nil
				case isStage2BPrompt(req.SystemPrompt):
					mu.Lock()
					if stage2BUserPrompt == "" {
						stage2BUserPrompt = req.UserPrompt
					}
					mu.Unlock()
					return provider.InvokeResponse{Content: `{"no_findings":true,"no_findings_rationale":"Consistent across sections.","findings":[]}`}, nil
				default:
					f := makeValidFinding(fmt.Sprintf("Issue by %s in %s", cid, secID), fmt.Sprintf("[%s] line 2", secID), SeverityMedium, ConfidenceMedium, "editorial")
					f.EvidenceBasis = EvidenceBasisTargetTextOnly
					if IsLedgerProducerCharter(cid) {
						out := Stage2SectionLedgerOutput{
							NoFindings: false,
							Findings:   []Finding{f},
							SectionLedger: SectionLedger{
								SectionID:      secID,
								Characters:     []string{fmt.Sprintf("%s-char-%s", cid, secID)},
								Objects:        []string{fmt.Sprintf("%s-obj-%s", cid, secID)},
								Locations:      []string{},
								TimelineEvents: []string{},
								PlotThreads:    []string{fmt.Sprintf("%s-plot-%s", cid, secID)},
							},
						}
						return provider.InvokeResponse{Content: mustJSONString(t, out)}, nil
					}
					out := Stage2Output{NoFindings: false, Findings: []Finding{f}}
					return provider.InvokeResponse{Content: mustJSONString(t, out)}, nil
				}
			},
		}

		res, err := Run(context.Background(), Request{
			Mode:           evidence.ModeBAR,
			TargetKind:     charter.TargetCopy,
			AccessPolicy:   AccessInline,
			TargetSummary:  "novel.md",
			Workspace:      ws,
			Provider:       prov,
			Charters:       charters,
			SectionedPlan:  plan,
			MaxConcurrency: plan.TotalStage2Invocations + 5, // >= totalUnits
		})
		if err != nil {
			t.Fatalf("Run(reverse=%v): %v", reverseDelays, err)
		}
		// Strip randomized nonce from stage2BUserPrompt before comparing merged ledger payload.
		clean2B := untrustedEvidenceNonceRe.ReplaceAllString(stage2BUserPrompt, "<<<UNTRUSTED_EVIDENCE_NONCE>>>")
		clean2B = regexp.MustCompile(`<<<END_UNTRUSTED_EVIDENCE_[0-9a-f]{32}>>>`).ReplaceAllString(clean2B, "<<<END_UNTRUSTED_EVIDENCE_NONCE>>>")
		return clean2B, res.Warnings, stage4FindingsOrder
	}

	ledgerA, warnsA, idsA := runOnce(false)
	ledgerB, warnsB, idsB := runOnce(true)
	if ledgerA != ledgerB {
		t.Fatalf("merged ledgers differed across reversed completion delays:\nA:\n%s\nB:\n%s", ledgerA, ledgerB)
	}
	if !reflect.DeepEqual(warnsA, warnsB) {
		t.Fatalf("warnings differed across reversed delays: A=%v B=%v", warnsA, warnsB)
	}
	if !reflect.DeepEqual(idsA, idsB) {
		t.Fatalf("F-NNN IDs differed across reversed delays:\nA=%v\nB=%v", idsA, idsB)
	}
}

// Test 5: Sentinel-based end-to-end recorded-prompt isolation & ToolPolicyNone test (3-section manuscript).
func TestSectionedRun_SentinelPromptIsolationAndToolPolicyNone(t *testing.T) {
	ws, sections := stageSectionedCopyWorkspace(t, []string{
		"# Chapter 1\nSENTINEL_PROSE_S1 — Mara arrived at dawn.\nGROUNDING_REAL_S1 Mara inspected the rusted harbor lock.\n",
		"# Chapter 2\nSENTINEL_PROSE_S2 — Corin crossed the river.\nGROUNDING_REAL_S2 Corin checked the lantern oil.\n",
		"# Chapter 3\nSENTINEL_PROSE_S3 — Vex lit the beacon.\nGROUNDING_REAL_S3 Vex climbed the stone stairs.\n",
	})
	charters := copyTestCharters(t, "copy-ai-tells", "copy-continuity-canon", "copy-narrative-coherence")
	plan := buildSimpleSectionedPlan(sections, charters)

	prov := &sectionedFakeProvider{
		name:          "fake-sentinel",
		supportsTools: true, // Even when provider supports tools + CAR mode, sectioned MUST force ToolPolicyNone!
		handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
			switch {
			case isStage4Prompt(req.SystemPrompt):
				return provider.InvokeResponse{Content: makeStage4PassThroughResponse(t, req.UserPrompt, charters)}, nil
			case isStage3Prompt(req.SystemPrompt):
				return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`}, nil
			case isStage2BPrompt(req.SystemPrompt):
				f := makeValidFinding("Cross-chapter compass contradiction", "[S1 vs S3] Mara's compass vanishes", SeverityHigh, ConfidenceHigh, "continuity")
				f.EvidenceBasis = EvidenceBasisVerifiedSource // MUST be forced to target_text_only by Stage 2B normalization!
				out := Stage2Output{NoFindings: false, Findings: []Finding{f}}
				return provider.InvokeResponse{Content: mustJSONString(t, out)}, nil
			default:
				secID := extractSectionIDFromPrompt(req.UserPrompt)
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if IsLedgerProducerCharter(cid) {
					findings := []Finding{}
					// S2 continuity-canon quotes S1's prose -> MUST be downgraded to target_text_only + audit note!
					if cid == "copy-continuity-canon" && secID == "S2" {
						crossF := makeValidFinding("Cross-section quoted defect in S2", "[S2] line 2", SeverityHigh, ConfidenceHigh, "continuity")
						crossF.Evidence = `In S2 the text repeats "GROUNDING_REAL_S1 Mara inspected the rusted harbor lock." verbatim.`
						crossF.EvidenceBasis = EvidenceBasisVerifiedSource
						findings = append(findings, crossF)
					}
					// S1 narrative-coherence quotes real S1 prose -> MUST stay verified_source!
					if cid == "copy-narrative-coherence" && secID == "S1" {
						realF := makeValidFinding("Real grounded defect in S1", "[S1] line 3", SeverityHigh, ConfidenceHigh, "narrative")
						realF.Evidence = `In S1 the text states "GROUNDING_REAL_S1 Mara inspected the rusted harbor lock." without setup.`
						realF.EvidenceBasis = EvidenceBasisVerifiedSource
						findings = append(findings, realF)
					}
					out := Stage2SectionLedgerOutput{
						NoFindings:          len(findings) == 0,
						NoFindingsRationale: "",
						Findings:            findings,
						SectionLedger: SectionLedger{
							SectionID:      secID,
							Characters:     []string{"SENTINEL_LEDGER_" + secID},
							Objects:        []string{},
							Locations:      []string{},
							TimelineEvents: []string{},
							PlotThreads:    []string{},
						},
					}
					if len(findings) == 0 {
						out.NoFindingsRationale = "No local defect."
					}
					return provider.InvokeResponse{Content: mustJSONString(t, out)}, nil
				}
				invFinding := Finding{
					Finding:          fmt.Sprintf("Em-dash inventory for %s (1 em-dash)", secID),
					Location:         fmt.Sprintf("[%s] line 2", secID),
					Severity:         SeverityLow,
					Category:         "em-dash-inventory",
					Evidence:         fmt.Sprintf(`Total: 1 em-dash: "SENTINEL_LEDGER_SAFE_%s"`, secID),
					FailureScenario:  "Cadence check.",
					Impact:           "Mild cadence effect.",
					Recommendation:   "Review em-dash density.",
					Confidence:       ConfidenceHigh,
					EvidenceBasis:    EvidenceBasisTargetTextOnly,
					VerificationHint: "Inspect line 2.",
				}
				return provider.InvokeResponse{Content: mustJSONString(t, Stage2Output{NoFindings: false, Findings: []Finding{invFinding}})}, nil
			}
		},
	}

	res, err := Run(context.Background(), Request{
		Mode:          evidence.ModeCAR,
		TargetKind:    charter.TargetCopy,
		AccessPolicy:  AccessAuto, // Would normally enable ReadOnly tools in CAR, MUST be forced to ToolPolicyNone!
		TargetSummary: "novel3.md",
		Workspace:     ws,
		Provider:      prov,
		Charters:      charters,
		SectionedPlan: plan,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	var stage2ACalls, stage2BCalls, stage3Calls, stage4Calls []recordedCall
	for _, c := range prov.recorded() {
		// EVERY invocation MUST have ToolPolicy == provider.ToolPolicyNone!
		if c.Req.ToolPolicy != provider.ToolPolicyNone {
			t.Fatalf("expected ToolPolicyNone on every sectioned invocation, got %q (sys=%q)", c.Req.ToolPolicy, c.Req.SystemPrompt[:60])
		}
		switch {
		case isStage4Prompt(c.Req.SystemPrompt):
			stage4Calls = append(stage4Calls, c)
		case isStage3Prompt(c.Req.SystemPrompt):
			stage3Calls = append(stage3Calls, c)
		case isStage2BPrompt(c.Req.SystemPrompt):
			stage2BCalls = append(stage2BCalls, c)
		default:
			stage2ACalls = append(stage2ACalls, c)
		}
	}

	if len(stage2ACalls) != 9 {
		t.Fatalf("expected 9 Stage 2A calls (3 charters x 3 sections), got %d", len(stage2ACalls))
	}
	for _, c := range stage2ACalls {
		secID := extractSectionIDFromPrompt(c.Req.UserPrompt)
		wantSentinel := "SENTINEL_PROSE_" + secID
		if !strings.Contains(c.Req.UserPrompt, wantSentinel) {
			t.Fatalf("Stage 2A prompt for %s missing %s", secID, wantSentinel)
		}
		for _, other := range []string{"S1", "S2", "S3"} {
			if other != secID && strings.Contains(c.Req.UserPrompt, "SENTINEL_PROSE_"+other) {
				t.Fatalf("Stage 2A prompt for %s leaked prose from %s!", secID, other)
			}
		}
	}

	if len(stage2BCalls) != 2 {
		t.Fatalf("expected 2 Stage 2B synthesis calls, got %d", len(stage2BCalls))
	}
	for _, c := range stage2BCalls {
		if !untrustedEvidenceNonceRe.MatchString(c.Req.UserPrompt) {
			t.Fatalf("Stage 2B prompt missing <<<UNTRUSTED_EVIDENCE_...>>> framing")
		}
		for _, sid := range []string{"S1", "S2", "S3"} {
			if !strings.Contains(c.Req.UserPrompt, "SENTINEL_LEDGER_"+sid) {
				t.Fatalf("Stage 2B prompt missing SENTINEL_LEDGER_%s", sid)
			}
			if strings.Contains(c.Req.UserPrompt, "SENTINEL_PROSE_"+sid) {
				t.Fatalf("Stage 2B prompt leaked raw prose SENTINEL_PROSE_%s!", sid)
			}
		}
	}

	if len(stage3Calls) != len(charters) {
		t.Fatalf("expected Stage 3 call count == len(selectedCharters) (%d), got %d", len(charters), len(stage3Calls))
	}
	for _, c := range stage3Calls {
		if !untrustedEvidenceNonceRe.MatchString(c.Req.UserPrompt) {
			t.Fatalf("Stage 3 prompt missing <<<UNTRUSTED_EVIDENCE_...>>> ledger framing")
		}
		for _, sid := range []string{"S1", "S2", "S3"} {
			if !strings.Contains(c.Req.UserPrompt, "SENTINEL_LEDGER_"+sid) {
				t.Fatalf("Stage 3 prompt missing SENTINEL_LEDGER_%s", sid)
			}
			if strings.Contains(c.Req.UserPrompt, "SENTINEL_PROSE_"+sid) {
				t.Fatalf("Stage 3 prompt leaked raw prose SENTINEL_PROSE_%s!", sid)
			}
			if !strings.Contains(c.Req.UserPrompt, fmt.Sprintf("Em-dash inventory for %s", sid)) {
				t.Fatalf("Stage 3 prompt missing em-dash inventory for %s", sid)
			}
		}
	}

	if len(stage4Calls) != 1 {
		t.Fatalf("expected 1 Stage 4 call, got %d", len(stage4Calls))
	}
	s4 := stage4Calls[0].Req.UserPrompt
	if !untrustedEvidenceNonceRe.MatchString(s4) {
		t.Fatalf("Stage 4 prompt missing <<<UNTRUSTED_EVIDENCE_...>>> ledger framing")
	}
	for _, sid := range []string{"S1", "S2", "S3"} {
		if !strings.Contains(s4, "SENTINEL_LEDGER_"+sid) {
			t.Fatalf("Stage 4 prompt missing SENTINEL_LEDGER_%s", sid)
		}
		if strings.Contains(s4, "SENTINEL_PROSE_"+sid) {
			t.Fatalf("Stage 4 prompt leaked raw prose SENTINEL_PROSE_%s!", sid)
		}
		if !strings.Contains(s4, fmt.Sprintf("Em-dash inventory for %s", sid)) {
			t.Fatalf("Stage 4 prompt missing em-dash inventory for %s", sid)
		}
	}

	// Verify end-to-end grounding & Stage 2B evidence_basis enforcement in final Result:
	// - Cross-section quoted Stage 2A finding in S2 -> downgraded to target_text_only + grounding audit note in BlindSpots.
	// - Real grounded Stage 2A finding in S1 -> stays verified_source.
	// - Stage 2B synthesis finding (even when emitted as verified_source) -> forced to target_text_only.
	reFindingID := regexp.MustCompile(`"id":"(F-\d{3})","charter_id":"([^"]+)","finding":"([^"]+)"`)
	idByTitle := make(map[string]string)
	for _, m := range reFindingID.FindAllStringSubmatch(s4, -1) {
		idByTitle[m[3]] = m[1]
	}
	basisBySourceID := make(map[string]EvidenceBasis)
	for _, item := range res.Findings {
		for _, srcID := range item.SourceFindingIDs {
			basisBySourceID[srcID] = item.EvidenceBasis
		}
	}
	if id := idByTitle["Cross-section quoted defect in S2"]; id == "" || basisBySourceID[id] != EvidenceBasisTargetTextOnly {
		t.Fatalf("cross-section quoted S2 finding (id=%q) basis = %q, want target_text_only", id, basisBySourceID[id])
	}
	if id := idByTitle["Real grounded defect in S1"]; id == "" || basisBySourceID[id] != EvidenceBasisVerifiedSource {
		t.Fatalf("real grounded S1 finding (id=%q) basis = %q, want verified_source", id, basisBySourceID[id])
	}
	if id := idByTitle["Cross-chapter compass contradiction"]; id == "" || basisBySourceID[id] != EvidenceBasisTargetTextOnly {
		t.Fatalf("Stage 2B synthesis finding (id=%q) basis = %q, want target_text_only", id, basisBySourceID[id])
	}
	foundGroundingAudit := false
	for _, bs := range res.CoverageAudit.BlindSpots {
		if strings.Contains(bs, "grounding downgraded finding") && strings.Contains(bs, "GROUNDING_REAL_S1") {
			foundGroundingAudit = true
			break
		}
	}
	if !foundGroundingAudit {
		t.Fatalf("expected grounding audit note naming GROUNDING_REAL_S1 in CoverageAudit.BlindSpots, got %v", res.CoverageAudit.BlindSpots)
	}
}

// Test 6: Zero-LLM grounding table test.
func TestGroundStage2AFindings(t *testing.T) {
	sec2Text := "# Chapter 2\n" +
		"Mara stepped onto the pier—cold spray stung her cheeks—and waited.\n" +
		"The harbor bell rang—once.\n" +
		"---\n" +
		"```txt\n" +
		"code -- ignored — inside fence\n" +
		"```\n" +
		"Use `--verbose` flag in `inline—code`.\n"
	// Actual prose em-dashes in sec2Text: 3 (two in line 2, one in line 3).

	if got := CountProseEmDashes(sec2Text); got != 3 {
		t.Fatalf("CountProseEmDashes(sec2Text) = %d, want 3", got)
	}

	cases := []struct {
		name          string
		finding       Finding
		wantBasis     EvidenceBasis
		wantAuditNote bool
	}{
		{
			name: "fabricated prose quote downgraded",
			finding: Finding{
				Finding:       "Melodramatic line",
				Location:      "[S2] line 2",
				Evidence:      `The chapter states "The obsidian sky wept crimson thunder" without setup.`,
				EvidenceBasis: EvidenceBasisVerifiedSource,
			},
			wantBasis:     EvidenceBasisTargetTextOnly,
			wantAuditNote: true,
		},
		{
			name: "cross-section S1 quote cited in S2 downgraded",
			finding: Finding{
				Finding:       "Repeated motif",
				Location:      "[S2] line 1",
				Evidence:      `S2 repeats "Mara arrived at Ashford Station before sunrise" verbatim.`,
				EvidenceBasis: EvidenceBasisVerifiedSource,
			},
			wantBasis:     EvidenceBasisTargetTextOnly,
			wantAuditNote: true,
		},
		{
			name: "inflated em-dash count downgraded",
			finding: Finding{
				Finding:       "Em-dash inventory for S2",
				Location:      "[S2] Chapter 2",
				Category:      "em-dash-inventory",
				Evidence:      `Found 40 em-dashes including "Mara stepped onto the pier".`,
				EvidenceBasis: EvidenceBasisVerifiedSource,
			},
			wantBasis:     EvidenceBasisTargetTextOnly,
			wantAuditNote: true,
		},
		{
			name: "positive control accurate quote and accurate em-dash count stays verified_source",
			finding: Finding{
				Finding:       "Em-dash inventory for S2",
				Location:      "[S2] Chapter 2",
				Category:      "em-dash-inventory",
				Evidence:      `Found 3 em-dashes including "Mara stepped onto the pier".`,
				EvidenceBasis: EvidenceBasisVerifiedSource,
			},
			wantBasis:     EvidenceBasisVerifiedSource,
			wantAuditNote: false,
		},
		{
			name: "real quote plus fabricated quote downgraded naming fabricated snippet",
			finding: Finding{
				Finding:       "Mixed real and fabricated quotes",
				Location:      "[S2] line 2",
				Evidence:      `The scene opens with "Mara stepped onto the pier" and ends with "the dragon burned the fortress down".`,
				EvidenceBasis: EvidenceBasisVerifiedSource,
			},
			wantBasis:     EvidenceBasisTargetTextOnly,
			wantAuditNote: true,
		},
		{
			name: "two real quotes stay verified_source",
			finding: Finding{
				Finding:       "Two verified quotes",
				Location:      "[S2] lines 2-3",
				Evidence:      `Both "Mara stepped onto the pier" and "The harbor bell rang—once." appear verbatim.`,
				EvidenceBasis: EvidenceBasisVerifiedSource,
			},
			wantBasis:     EvidenceBasisVerifiedSource,
			wantAuditNote: false,
		},
		{
			name: "real quote plus elided span and rewrite suggestion stays verified_source",
			finding: Finding{
				Finding:       "Grounded quote with elision and suggested rewrite",
				Location:      "[S2] line 2",
				Evidence:      `Line 2 says "Mara stepped onto the pier" (elided: "cold spray ... waited"); rewrite as "Mara walked onto the dock in the cold mist." or replace with "Cold spray stung as she waited."`,
				EvidenceBasis: EvidenceBasisVerifiedSource,
			},
			wantBasis:     EvidenceBasisVerifiedSource,
			wantAuditNote: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, notes := GroundStage2AFindings([]Finding{tc.finding}, sec2Text)
			if len(got) != 1 {
				t.Fatalf("expected 1 finding, got %d", len(got))
			}
			if got[0].EvidenceBasis != tc.wantBasis {
				t.Fatalf("EvidenceBasis = %q, want %q (notes=%v)", got[0].EvidenceBasis, tc.wantBasis, notes)
			}
			if tc.wantAuditNote && len(notes) == 0 {
				t.Fatalf("expected grounding audit note, got none")
			}
			if !tc.wantAuditNote && len(notes) != 0 {
				t.Fatalf("expected no grounding audit note, got %v", notes)
			}
			if tc.name == "real quote plus fabricated quote downgraded naming fabricated snippet" {
				if !strings.Contains(notes[0], "the dragon burned the fortress down") {
					t.Fatalf("expected audit note to name first unmatched snippet, got %q", notes[0])
				}
			}
		})
	}
}

func emptyLedger(secID string, chars ...string) SectionLedger {
	if chars == nil {
		chars = []string{}
	}
	return SectionLedger{
		SectionID:      secID,
		Characters:     chars,
		Objects:        []string{},
		Locations:      []string{},
		TimelineEvents: []string{},
		PlotThreads:    []string{},
	}
}

// Test 7: Quorum & failure-injection tests.
func TestSectionedRun_QuorumAndFailureInjection(t *testing.T) {
	sectionsText := []string{
		"# Chapter 1\nFirst chapter prose.\n",
		"# Chapter 2\nSecond chapter prose.\n",
		"# Chapter 3\nThird chapter prose.\n",
	}
	charters := copyTestCharters(t, "copy-ai-tells", "copy-prose-craft", "copy-continuity-canon", "copy-narrative-coherence")
	zeroRetries := 0

	t.Run("section at exact quorum succeeds with degradation audit", func(t *testing.T) {
		ws, sections := stageSectionedCopyWorkspace(t, sectionsText)
		plan := buildSimpleSectionedPlan(sections, charters)
		// 4 charters per section -> quorum = 2. Time out 2 non-ledger charters in S2 -> 2/4 valid == exact quorum!
		prov := &sectionedFakeProvider{
			name: "fake-exact-quorum",
			handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
				switch {
				case isStage4Prompt(req.SystemPrompt):
					return provider.InvokeResponse{Content: makeStage4PassThroughResponse(t, req.UserPrompt, charters)}, nil
				case isStage3Prompt(req.SystemPrompt):
					return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`}, nil
				case isStage2BPrompt(req.SystemPrompt):
					return provider.InvokeResponse{Content: `{"no_findings":true,"no_findings_rationale":"Clean.","findings":[]}`}, nil
				default:
					secID := extractSectionIDFromPrompt(req.UserPrompt)
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if secID == "S2" && (cid == "copy-ai-tells" || cid == "copy-prose-craft") {
						return provider.InvokeResponse{}, provider.ErrTimeout
					}
					if IsLedgerProducerCharter(cid) {
						return provider.InvokeResponse{Content: mustJSONString(t, Stage2SectionLedgerOutput{
							NoFindings:          true,
							NoFindingsRationale: "Clean.",
							Findings:            []Finding{},
							SectionLedger:       emptyLedger(secID, "Mara"),
						})}, nil
					}
					return provider.InvokeResponse{Content: `{"no_findings":true,"no_findings_rationale":"Clean.","findings":[]}`}, nil
				}
			},
		}
		res, err := Run(context.Background(), Request{
			Mode:              evidence.ModeBAR,
			TargetKind:        charter.TargetCopy,
			AccessPolicy:      AccessInline,
			TargetSummary:     "novel.md",
			Workspace:         ws,
			Provider:          prov,
			Charters:          charters,
			SectionedPlan:     plan,
			MaxTimeoutRetries: &zeroRetries,
		})
		if err != nil {
			t.Fatalf("expected exact quorum to succeed, got: %v", err)
		}
		if len(res.Flagged) != 2 {
			t.Fatalf("expected 2 flagged timed-out units, got %d", len(res.Flagged))
		}
		if len(res.CoverageAudit.BlindSpots) == 0 {
			t.Fatalf("expected degradation blind spot recorded")
		}
	})

	t.Run("section at quorum-1 fails run even when all other sections are 100% healthy", func(t *testing.T) {
		ws, sections := stageSectionedCopyWorkspace(t, sectionsText)
		plan := buildSimpleSectionedPlan(sections, charters)
		// 4 charters/section -> quorum = 2. In S2, 3 charters time out (1/4 valid < 2).
		// Global valid = 9/12 (75% >= global quorum 6!), so ONLY per-section quorum catches this!
		prov := &sectionedFakeProvider{
			name: "fake-quorum-minus-1",
			handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
				secID := extractSectionIDFromPrompt(req.UserPrompt)
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				if secID == "S2" && cid != "copy-ai-tells" {
					return provider.InvokeResponse{}, provider.ErrTimeout
				}
				if IsLedgerProducerCharter(cid) {
					return provider.InvokeResponse{Content: mustJSONString(t, Stage2SectionLedgerOutput{
						NoFindings:          true,
						NoFindingsRationale: "Clean.",
						Findings:            []Finding{},
						SectionLedger:       emptyLedger(secID),
					})}, nil
				}
				return provider.InvokeResponse{Content: `{"no_findings":true,"no_findings_rationale":"Clean.","findings":[]}`}, nil
			},
		}
		_, err := Run(context.Background(), Request{
			Mode:              evidence.ModeBAR,
			TargetKind:        charter.TargetCopy,
			AccessPolicy:      AccessInline,
			TargetSummary:     "novel.md",
			Workspace:         ws,
			Provider:          prov,
			Charters:          charters,
			SectionedPlan:     plan,
			MaxTimeoutRetries: &zeroRetries,
		})
		if err == nil {
			t.Fatalf("expected quorum-1 on S2 to fail the run")
		}
		if errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("quorum failure must NOT wrap secerr.ErrValidation, got: %v", err)
		}
		if !errors.Is(err, provider.ErrTimeout) {
			t.Fatalf("expected timeout quorum failure to wrap provider.ErrTimeout, got: %v", err)
		}
	})

	t.Run("quorum-met section with missing ledger records audit gap and injects LEDGER MISSING marker into Stage 2B", func(t *testing.T) {
		ws, sections := stageSectionedCopyWorkspace(t, sectionsText)
		plan := buildSimpleSectionedPlan(sections, charters)
		var mu sync.Mutex
		var stage2BPrompts []string
		prov := &sectionedFakeProvider{
			name: "fake-missing-ledger",
			handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
				switch {
				case isStage4Prompt(req.SystemPrompt):
					return provider.InvokeResponse{Content: makeStage4PassThroughResponse(t, req.UserPrompt, charters)}, nil
				case isStage3Prompt(req.SystemPrompt):
					return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`}, nil
				case isStage2BPrompt(req.SystemPrompt):
					mu.Lock()
					stage2BPrompts = append(stage2BPrompts, req.UserPrompt)
					mu.Unlock()
					return provider.InvokeResponse{Content: `{"no_findings":true,"no_findings_rationale":"Clean.","findings":[]}`}, nil
				default:
					secID := extractSectionIDFromPrompt(req.UserPrompt)
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					// Both ledger producers time out on S2; ai-tells & prose-craft succeed (2/4 == quorum).
					if secID == "S2" && IsLedgerProducerCharter(cid) {
						return provider.InvokeResponse{}, provider.ErrTimeout
					}
					if IsLedgerProducerCharter(cid) {
						return provider.InvokeResponse{Content: mustJSONString(t, Stage2SectionLedgerOutput{
							NoFindings:          true,
							NoFindingsRationale: "Clean.",
							Findings:            []Finding{},
							SectionLedger:       emptyLedger(secID, "Mara"),
						})}, nil
					}
					return provider.InvokeResponse{Content: `{"no_findings":true,"no_findings_rationale":"Clean.","findings":[]}`}, nil
				}
			},
		}
		res, err := Run(context.Background(), Request{
			Mode:              evidence.ModeBAR,
			TargetKind:        charter.TargetCopy,
			AccessPolicy:      AccessInline,
			TargetSummary:     "novel.md",
			Workspace:         ws,
			Provider:          prov,
			Charters:          charters,
			SectionedPlan:     plan,
			MaxTimeoutRetries: &zeroRetries,
		})
		if err != nil {
			t.Fatalf("expected quorum-met missing ledger to degrade gracefully, got: %v", err)
		}
		if len(stage2BPrompts) == 0 {
			t.Fatalf("expected Stage 2B to run")
		}
		for _, p := range stage2BPrompts {
			if !strings.Contains(p, "[S2: LEDGER MISSING DUE TO TIMEOUT]") {
				t.Fatalf("Stage 2B prompt missing [S2: LEDGER MISSING DUE TO TIMEOUT] marker:\n%s", p)
			}
		}
		foundGap := false
		for _, bs := range res.CoverageAudit.BlindSpots {
			if strings.Contains(bs, "S2") && strings.Contains(strings.ToLower(bs), "ledger") {
				foundGap = true
				break
			}
		}
		if !foundGap {
			t.Fatalf("expected coverage_audit gap naming S2 missing ledger, got %v", res.CoverageAudit.BlindSpots)
		}
	})

	t.Run("Stage 2B total failure degrades gracefully with coverage_audit gap and warning", func(t *testing.T) {
		ws, sections := stageSectionedCopyWorkspace(t, sectionsText)
		plan := buildSimpleSectionedPlan(sections, charters)
		prov := &sectionedFakeProvider{
			name: "fake-2b-fail",
			handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
				switch {
				case isStage4Prompt(req.SystemPrompt):
					return provider.InvokeResponse{Content: makeStage4PassThroughResponse(t, req.UserPrompt, charters)}, nil
				case isStage3Prompt(req.SystemPrompt):
					return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`}, nil
				case isStage2BPrompt(req.SystemPrompt):
					return provider.InvokeResponse{}, provider.ErrTimeout
				default:
					secID := extractSectionIDFromPrompt(req.UserPrompt)
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if IsLedgerProducerCharter(cid) {
						return provider.InvokeResponse{Content: mustJSONString(t, Stage2SectionLedgerOutput{
							NoFindings:          true,
							NoFindingsRationale: "Clean.",
							Findings:            []Finding{},
							SectionLedger:       SectionLedger{SectionID: secID},
						})}, nil
					}
					return provider.InvokeResponse{Content: `{"no_findings":true,"no_findings_rationale":"Clean.","findings":[]}`}, nil
				}
			},
		}
		res, err := Run(context.Background(), Request{
			Mode:              evidence.ModeBAR,
			TargetKind:        charter.TargetCopy,
			AccessPolicy:      AccessInline,
			TargetSummary:     "novel.md",
			Workspace:         ws,
			Provider:          prov,
			Charters:          charters,
			SectionedPlan:     plan,
			MaxTimeoutRetries: &zeroRetries,
		})
		if err != nil {
			t.Fatalf("Stage 2B total failure must degrade gracefully, got: %v", err)
		}
		hasWarn := false
		for _, w := range res.Warnings {
			if strings.Contains(strings.ToLower(w), "cross-section synthesis failed") {
				hasWarn = true
				break
			}
		}
		if !hasWarn {
			t.Fatalf("expected Stage 2B failure warning, got %v", res.Warnings)
		}
		hasGap := false
		for _, bs := range res.CoverageAudit.BlindSpots {
			if strings.Contains(strings.ToLower(bs), "cross-section synthesis failed") {
				hasGap = true
				break
			}
		}
		if !hasGap {
			t.Fatalf("expected Stage 2B failure gap in CoverageAudit.BlindSpots, got %v", res.CoverageAudit.BlindSpots)
		}
	})

	t.Run("Stage 2B non-timeout provider error degrades gracefully without aborting run", func(t *testing.T) {
		ws, sections := stageSectionedCopyWorkspace(t, sectionsText)
		plan := buildSimpleSectionedPlan(sections, charters)
		prov := &sectionedFakeProvider{
			name: "fake-2b-exit-err",
			handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
				switch {
				case isStage4Prompt(req.SystemPrompt):
					return provider.InvokeResponse{Content: makeStage4PassThroughResponse(t, req.UserPrompt, charters)}, nil
				case isStage3Prompt(req.SystemPrompt):
					return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`}, nil
				case isStage2BPrompt(req.SystemPrompt):
					return provider.InvokeResponse{}, errors.New("provider CLI exited with status 1")
				default:
					secID := extractSectionIDFromPrompt(req.UserPrompt)
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if IsLedgerProducerCharter(cid) {
						return provider.InvokeResponse{Content: mustJSONString(t, Stage2SectionLedgerOutput{
							NoFindings:          true,
							NoFindingsRationale: "Clean.",
							Findings:            []Finding{},
							SectionLedger:       emptyLedger(secID, "Mara"),
						})}, nil
					}
					f := makeValidFinding("Preserved Stage 2A finding in "+secID, "["+secID+"] line 2", SeverityMedium, ConfidenceMedium, "prose")
					f.EvidenceBasis = EvidenceBasisTargetTextOnly
					return provider.InvokeResponse{Content: mustJSONString(t, Stage2Output{NoFindings: false, Findings: []Finding{f}})}, nil
				}
			},
		}
		res, err := Run(context.Background(), Request{
			Mode:              evidence.ModeBAR,
			TargetKind:        charter.TargetCopy,
			AccessPolicy:      AccessInline,
			TargetSummary:     "novel.md",
			Workspace:         ws,
			Provider:          prov,
			Charters:          charters,
			SectionedPlan:     plan,
			MaxTimeoutRetries: &zeroRetries,
		})
		if err != nil {
			t.Fatalf("Stage 2B non-timeout provider error must degrade gracefully, got: %v", err)
		}
		if len(res.Findings) == 0 {
			t.Fatalf("expected Stage 2A findings to be preserved after Stage 2B failure")
		}
		hasWarn := false
		for _, w := range res.Warnings {
			if strings.Contains(strings.ToLower(w), "cross-section synthesis failed") {
				hasWarn = true
				break
			}
		}
		if !hasWarn {
			t.Fatalf("expected Stage 2B failure warning, got %v", res.Warnings)
		}
		hasGap := false
		for _, bs := range res.CoverageAudit.BlindSpots {
			if strings.Contains(strings.ToLower(bs), "cross-section synthesis failed") {
				hasGap = true
				break
			}
		}
		if !hasGap {
			t.Fatalf("expected Stage 2B failure gap in CoverageAudit.BlindSpots, got %v", res.CoverageAudit.BlindSpots)
		}
	})
}

// Test 8: Fail-closed guard: req.SectionedPlan != nil with TargetCode or TargetSpec returns ErrValidation with 0 provider calls.
func TestSectionedRun_RejectsNonCopyTargetKindWithZeroProviderCalls(t *testing.T) {
	ws := stageBARWorkspace(t)
	codeCharters := testCharters(t, "security-abuse", "intent-requirements")
	dummyPlan := &evidence.SectionedPlan{
		Sections: []evidence.CopySection{
			{Index: 1, ID: "S1", Label: "S1"},
			{Index: 2, ID: "S2", Label: "S2"},
		},
		Assignments: []evidence.SectionAssignment{
			{CharterID: "security-abuse", SectionIDs: []string{"S1", "S2"}},
		},
	}

	for _, tk := range []charter.TargetKind{charter.TargetCode, charter.TargetSpec, ""} {
		t.Run("targetKind="+string(tk), func(t *testing.T) {
			prov := &sectionedFakeProvider{
				name: "fake-never-called",
				handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
					t.Errorf("provider must NEVER be called when SectionedPlan is rejected")
					return provider.InvokeResponse{}, errors.New("unexpected call")
				},
			}
			_, err := Run(context.Background(), Request{
				Mode:          evidence.ModeBAR,
				TargetKind:    tk,
				AccessPolicy:  AccessInline,
				TargetSummary: "spec.md",
				Workspace:     ws,
				Provider:      prov,
				Charters:      codeCharters,
				SectionedPlan: dummyPlan,
			})
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("TargetKind=%q with SectionedPlan: want ErrValidation, got %v", tk, err)
			}
			if len(prov.recorded()) != 0 {
				t.Fatalf("expected 0 provider calls, got %d", len(prov.recorded()))
			}
		})
	}
}

// Test 9 (A-001 & A-002): CompactSectionedFindings strictly enforces maxReserveBytes
// even when 500 findings claim Category: "em-dash", and only Stage 2A copy-ai-tells
// (at most 1 per section) receives mandated inventory priority.
func TestCompactSectionedFindings_StrictReserveBoundAndTrustedInventoryOnly(t *testing.T) {
	const maxReserve = 65536
	findings := make([]IndexedFinding, 0, 505)

	// 1 legitimate Stage 2A copy-ai-tells inventory for S1.
	findings = append(findings, IndexedFinding{
		ID:        "F-001",
		CharterID: "copy-ai-tells",
		Finding: Finding{
			Finding:          "Em-dash inventory for S1",
			Location:         "[S1] novel.md:2",
			Severity:         SeverityLow,
			Category:         "em-dash-inventory",
			Evidence:         `novel.md:2: "She paused—and looked away across the harbor." ; novel.md:14: "He whispered—barely audible in the wind."`,
			FailureScenario:  "Overuse of em-dashes.",
			Impact:           "Mild cadence repetition.",
			Recommendation:   "Preserve inventory.",
			Confidence:       ConfidenceHigh,
			EvidenceBasis:    EvidenceBasisVerifiedSource,
			VerificationHint: "Inspect S1.",
		},
	})

	// Stage 2B synthesis finding masquerading as em-dash inventory -> must NOT get inventory priority.
	findings = append(findings, IndexedFinding{
		ID:          "F-002",
		CharterID:   "copy-ai-tells",
		fromStage2B: true,
		Finding: Finding{
			Finding:          "Em-dash inventory across chapters",
			Location:         "[S1 vs S2] novel.md",
			Severity:         SeverityLow,
			Category:         "em-dash",
			Evidence:         strings.Repeat("synthesis-pad ", 30),
			FailureScenario:  "Pad.",
			Impact:           "Pad.",
			Recommendation:   "Pad.",
			Confidence:       ConfidenceMedium,
			EvidenceBasis:    EvidenceBasisTargetTextOnly,
			VerificationHint: "Check.",
		},
	})

	// 500 findings tagged Category: "em-dash" (mix of non-copy-ai-tells charters and duplicate S1 copy-ai-tells).
	for i := 0; i < 500; i++ {
		cid := "copy-prose-craft"
		if i%3 == 0 {
			cid = "copy-ai-tells" // duplicate for S1 beyond the 1-per-unit cap
		}
		findings = append(findings, IndexedFinding{
			ID:        fmt.Sprintf("F-%03d", i+3),
			CharterID: cid,
			Finding: Finding{
				Finding:          fmt.Sprintf("Em-dash audit noise %d", i),
				Location:         "[S1] novel.md:10",
				Severity:         SeverityLow,
				Category:         "em-dash",
				Evidence:         fmt.Sprintf("novel.md:%d %s", i+1, strings.Repeat("verbose-evidence ", 25)),
				FailureScenario:  "Pad scenario.",
				Impact:           "Pad impact.",
				Recommendation:   "Pad rec.",
				Confidence:       ConfidenceMedium,
				EvidenceBasis:    EvidenceBasisTargetTextOnly,
				VerificationHint: "Inspect line.",
			},
		})
	}

	kept, _, dropped := CompactSectionedFindings(findings, maxReserve)
	raw, err := json.Marshal(kept)
	if err != nil {
		t.Fatalf("marshal kept: %v", err)
	}
	if len(raw) > maxReserve {
		t.Fatalf("marshaled kept size %d exceeds maxReserveBytes %d", len(raw), maxReserve)
	}
	if dropped == 0 {
		t.Fatalf("expected excess findings to be dropped, got dropped=0")
	}
	if len(kept) == 0 || kept[0].Finding.Finding != "Em-dash inventory for S1" {
		t.Fatalf("expected legitimate copy-ai-tells S1 inventory preserved first, got %+v", kept[:1])
	}

	// Verify compactInventoryFinding strips verbose prose quotes while keeping file:line list intact,
	// and reports exact dropped location count when bounded.
	inv := Finding{
		Finding:  "Em-dash inventory for S1",
		Category: "em-dash-inventory",
		Evidence: `novel.md:12: "She stepped onto the cold wooden pier—waiting for the ferry.", novel.md:45: "The lantern flickered—then died completely.", novel.md:88: "Corin spoke softly—almost a whisper."`,
	}
	stripped, changed, droppedLocs := compactInventoryFinding(inv, 0)
	if !changed || droppedLocs != 0 {
		t.Fatalf("expected quote stripping without location drop, changed=%v droppedLocs=%d", changed, droppedLocs)
	}
	for _, loc := range []string{"novel.md:12", "novel.md:45", "novel.md:88"} {
		if !strings.Contains(stripped.Evidence, loc) {
			t.Fatalf("compactInventoryFinding lost location %q: %q", loc, stripped.Evidence)
		}
	}
	if strings.Contains(stripped.Evidence, "cold wooden pier") {
		t.Fatalf("expected verbose prose quote to be stripped, got %q", stripped.Evidence)
	}
	bounded, _, dl := compactInventoryFinding(inv, 30)
	if len(bounded.Evidence) > 30 || dl == 0 {
		t.Fatalf("expected bounded evidence <= 30 bytes with droppedLocs > 0, got len=%d dl=%d ev=%q", len(bounded.Evidence), dl, bounded.Evidence)
	}
}

// Test 10 (A-004): Untrusted manuscript heading text MUST NEVER appear in any SystemPrompt.
func TestSectionedRun_HeadingInjectionAbsentFromAllSystemPrompts(t *testing.T) {
	const sentinel = "HEADING_INJECTION_SENTINEL"
	ws, sections := stageSectionedCopyWorkspace(t, []string{
		"# Chapter 1 " + sentinel + "\nMara arrived at dawn.\n",
		"# Chapter 2\nCorin crossed the bridge.\n",
	})
	sections[0].Label = "Chapter 1 " + sentinel
	charters := copyTestCharters(t, "copy-continuity-canon", "copy-narrative-coherence")
	plan := buildSimpleSectionedPlan(sections, charters)

	prov := &sectionedFakeProvider{
		name: "fake-heading-inj",
		handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
			switch {
			case isStage4Prompt(req.SystemPrompt):
				return provider.InvokeResponse{Content: makeStage4PassThroughResponse(t, req.UserPrompt, charters)}, nil
			case isStage3Prompt(req.SystemPrompt):
				return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`}, nil
			case isStage2BPrompt(req.SystemPrompt):
				return provider.InvokeResponse{Content: `{"no_findings":true,"no_findings_rationale":"Clean.","findings":[]}`}, nil
			default:
				secID := extractSectionIDFromPrompt(req.UserPrompt)
				return provider.InvokeResponse{Content: mustJSONString(t, Stage2SectionLedgerOutput{
					NoFindings:          true,
					NoFindingsRationale: "Clean.",
					Findings:            []Finding{},
					SectionLedger:       emptyLedger(secID, "Mara"),
				})}, nil
			}
		},
	}

	_, err := Run(context.Background(), Request{
		Mode:          evidence.ModeBAR,
		TargetKind:    charter.TargetCopy,
		AccessPolicy:  AccessInline,
		TargetSummary: "novel.md",
		Workspace:     ws,
		Provider:      prov,
		Charters:      charters,
		SectionedPlan: plan,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	calls := prov.recorded()
	if len(calls) == 0 {
		t.Fatal("expected provider calls")
	}
	for i, c := range calls {
		if strings.Contains(c.Req.SystemPrompt, sentinel) {
			t.Fatalf("call %d leaked untrusted heading sentinel %q into SystemPrompt!", i, sentinel)
		}
	}
}

// Test 11 (A-017): validateRequest checks sectioned prompt+schema budgets (<= 24 KiB) before any Stage 2A call.
func TestValidateRequest_SectionedPromptBudgetsEnforcedBeforeStage2A(t *testing.T) {
	ws, sections := stageSectionedCopyWorkspace(t, []string{
		"# Chapter 1\nMara arrived.\n",
		"# Chapter 2\nCorin left.\n",
	})
	// Construct a copy-continuity-canon charter whose standard Stage 2/3 prompt fits <= 24 KiB
	// OR exceeds sectioned Stage 2A ledger prompt+schema budget (which adds ledger schema + rules).
	base := copyTestCharters(t, "copy-continuity-canon")[0]
	s2Base := len(BuildStage2SystemPrompt(base, evidence.ModeBAR, false, charter.TargetCopy)) + len(Stage2Schema())
	ledgerExtra := (len(BuildStage2SectionLedgerSystemPrompt(base, evidence.ModeBAR, "S2")) + len(Stage2SectionLedgerSchema())) - s2Base
	if ledgerExtra <= 0 {
		t.Fatalf("expected ledger prompt+schema to be larger than standard Stage 2, got delta=%d", ledgerExtra)
	}
	// Pad Mission so standard ValidateCharterPromptBudget passes, while sectioned ledger budget exceeds 24 KiB!
	padLen := provider.MaxClaudeFlagBytes - s2Base - 64
	if padLen < 0 {
		padLen = 0
	}
	oversized := base
	oversized.Mission = base.Mission + " " + strings.Repeat("m", padLen)
	if err := ValidateCharterPromptBudget(oversized, evidence.ModeBAR, charter.TargetCopy); err != nil {
		t.Fatalf("test setup error: standard charter budget should pass, got %v", err)
	}

	plan := buildSimpleSectionedPlan(sections, []charter.Charter{oversized})
	prov := &sectionedFakeProvider{
		name: "fake-never-called-budget",
		handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
			t.Errorf("provider must NEVER be called when sectioned prompt budget overflows")
			return provider.InvokeResponse{}, errors.New("unexpected call")
		},
	}
	_, err := Run(context.Background(), Request{
		Mode:          evidence.ModeBAR,
		TargetKind:    charter.TargetCopy,
		AccessPolicy:  AccessInline,
		TargetSummary: "novel.md",
		Workspace:     ws,
		Provider:      prov,
		Charters:      []charter.Charter{oversized},
		SectionedPlan: plan,
	})
	if !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected secerr.ErrValidation on sectioned prompt budget overflow, got %v", err)
	}
	if len(prov.recorded()) != 0 {
		t.Fatalf("expected 0 provider calls, got %d", len(prov.recorded()))
	}
}

func TestSectionedRun_LiteSkipsStage3PreservingInventoryAndProvenance(t *testing.T) {
	sectionTexts := []string{
		"# Chapter 1\nMara stepped onto the pier — the wind bit hard — and checked her brass compass.\n",
		"# Chapter 2\nCorin crossed the stone bridge — silent as dusk — carrying a sealed letter.\n",
		"# Chapter 3\nMara opened the wooden gate — her hands steady — though she had lost the compass in Chapter 1.\n",
	}
	charters := copyTestCharters(t, "copy-continuity-canon", "copy-narrative-coherence", "copy-ai-tells")

	runSectionedCase := func(t *testing.T, lite bool) (Result, int, string, map[string]string) {
		t.Helper()
		ws, sections := stageSectionedCopyWorkspace(t, sectionTexts)
		plan := buildSimpleSectionedPlan(sections, charters)

		var mu sync.Mutex
		s3Count := 0
		var stage4UserPrompt string

		prov := &sectionedFakeProvider{
			name: "fake-sectioned-lite",
			handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
				switch {
				case isStage4Prompt(req.SystemPrompt):
					mu.Lock()
					stage4UserPrompt = req.UserPrompt
					mu.Unlock()
					// Parse all stage2_findings from the Stage 4 packet and preserve their exact locations/evidence/titles.
					var packet struct {
						Stage2Findings []IndexedFinding `json:"stage2_findings"`
					}
					startIdx := strings.Index(req.UserPrompt, `{"selected_charters":`)
					if startIdx < 0 {
						return provider.InvokeResponse{}, fmt.Errorf("missing Stage 4 packet JSON")
					}
					endIdx := strings.Index(req.UserPrompt[startIdx:], "\n<<<END_UNTRUSTED_")
					if endIdx < 0 {
						return provider.InvokeResponse{}, fmt.Errorf("missing Stage 4 packet end delimiter")
					}
					if err := json.Unmarshal([]byte(req.UserPrompt[startIdx:startIdx+endIdx]), &packet); err != nil {
						return provider.InvokeResponse{}, fmt.Errorf("unmarshal Stage 4 packet: %w", err)
					}
					findings := make([]AdjudicatedItem, 0, len(packet.Stage2Findings))
					for _, f := range packet.Stage2Findings {
						findings = append(findings, AdjudicatedItem{
							Title:                 f.Finding.Finding,
							Finding:               f.Finding.Finding,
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
							SourceFindingIDs:      []string{f.ID},
							AdjudicationRationale: "Upheld based on grounded section evidence.",
						})
					}
					cIDs := make([]string, len(charters))
					for i, c := range charters {
						cIDs[i] = c.ID
					}
					return provider.InvokeResponse{
						Content: mustJSONString(t, Stage4Output{
							Findings:      findings,
							Concerns:      []AdjudicatedItem{},
							Observations:  []AdjudicatedItem{},
							Dismissed:     []DismissedItem{},
							CoverageAudit: makeCoverageAudit(cIDs, nil),
						}),
					}, nil

				case isStage3Prompt(req.SystemPrompt):
					mu.Lock()
					s3Count++
					mu.Unlock()
					return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`}, nil

				case isStage2BPrompt(req.SystemPrompt):
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					if cid == "copy-continuity-canon" {
						return provider.InvokeResponse{
							Content: mustJSONString(t, Stage2Output{
								NoFindings: false,
								Findings: []Finding{
									makeValidFinding("Compass continuity contradiction across chapters", "[S1 vs S3] Chapter 1 vs Chapter 3", SeverityHigh, ConfidenceMedium, "continuity"),
								},
							}),
						}, nil
					}
					return provider.InvokeResponse{Content: `{"no_findings":true,"no_findings_rationale":"No cross-section defects.","findings":[]}`}, nil

				default:
					cid := charterIDFromSystemPrompt(req.SystemPrompt)
					secID := extractSectionIDFromPrompt(req.UserPrompt)
					if cid == "copy-ai-tells" {
						emDashFinding := Finding{
							Finding:          "Em-dash usage inventory for " + secID,
							Location:         "Chapter line 2",
							Severity:         SeverityLow,
							Category:         "ai-tells",
							Evidence:         "Counted 2 em-dashes in " + secID + " prose.",
							FailureScenario:  "Overuse of em-dashes flattens cadence.",
							Impact:           "Repetitive rhythm.",
							Recommendation:   "Vary punctuation where appropriate.",
							Confidence:       ConfidenceHigh,
							EvidenceBasis:    EvidenceBasisVerifiedSource,
							VerificationHint: "Inspect em-dashes in " + secID + ".",
						}
						return provider.InvokeResponse{
							Content: mustJSONString(t, Stage2Output{
								NoFindings: false,
								Findings:   []Finding{emDashFinding},
							}),
						}, nil
					}
					return provider.InvokeResponse{
						Content: mustJSONString(t, Stage2SectionLedgerOutput{
							NoFindings:          true,
							NoFindingsRationale: "No section defects.",
							Findings:            []Finding{},
							SectionLedger:       emptyLedger(secID, "Mara"),
						}),
					}, nil
				}
			},
		}

		res, err := Run(context.Background(), Request{
			Mode:          evidence.ModeBAR,
			TargetKind:    charter.TargetCopy,
			AccessPolicy:  AccessInline,
			TargetSummary: "novel.md",
			Workspace:     ws,
			Provider:      prov,
			Charters:      charters,
			SectionedPlan: plan,
			Lite:          lite,
		})
		if err != nil {
			t.Fatalf("Run(sectioned, lite=%v) failed: %v", lite, err)
		}
		locByTitle := make(map[string]string, len(res.Findings))
		for _, f := range res.Findings {
			locByTitle[f.Title] = f.Location
		}
		return res, s3Count, stage4UserPrompt, locByTitle
	}

	stdRes, stdS3, stdS4Prompt, stdLocByTitle := runSectionedCase(t, false)
	if stdS3 != len(charters) {
		t.Fatalf("standard control: expected exactly %d Stage 3 calls, got %d", len(charters), stdS3)
	}
	if stdRes.Lite {
		t.Fatalf("standard control: expected Result.Lite == false")
	}
	if strings.Contains(stdS4Prompt, wantStage4LiteSkipNote) {
		t.Fatalf("standard control: unexpected lite-skip note in Stage 4 user prompt")
	}

	liteRes, liteS3, liteS4Prompt, liteLocByTitle := runSectionedCase(t, true)
	if liteS3 != 0 {
		t.Fatalf("lite sectioned run: expected 0 Stage 3 calls, got %d", liteS3)
	}
	if !liteRes.Lite {
		t.Fatalf("lite sectioned run: expected Result.Lite == true")
	}
	if !strings.Contains(liteS4Prompt, wantStage4LiteSkipNote) {
		t.Fatalf("lite sectioned run: expected Stage 4 user prompt to contain lite-skip note")
	}
	foundBlindSpot := false
	for _, bs := range liteRes.CoverageAudit.BlindSpots {
		if bs == wantLiteSkipBlindSpot {
			foundBlindSpot = true
			break
		}
	}
	if !foundBlindSpot {
		t.Fatalf("lite sectioned run: expected CoverageAudit.BlindSpots to contain %q, got %v", wantLiteSkipBlindSpot, liteRes.CoverageAudit.BlindSpots)
	}

	// Em-dash inventory findings + section provenance must match standard mode identically.
	if !reflect.DeepEqual(liteLocByTitle, stdLocByTitle) {
		t.Fatalf("lite sectioned locations/inventories diverged from standard:\nlite=%v\nstd =%v", liteLocByTitle, stdLocByTitle)
	}
	for _, secID := range []string{"S1", "S2", "S3"} {
		title := "Em-dash usage inventory for " + secID
		loc, ok := liteLocByTitle[title]
		if !ok || !strings.HasPrefix(loc, "["+secID+"] ") {
			t.Fatalf("missing or untagged em-dash inventory for %s: ok=%v loc=%q", secID, ok, loc)
		}
	}
	if loc := liteLocByTitle["Compass continuity contradiction across chapters"]; !strings.HasPrefix(loc, "[S1 vs S3] ") {
		t.Fatalf("missing or untagged Stage 2B cross-section finding: loc=%q", loc)
	}
	if !reflect.DeepEqual(liteRes.SourceCharterByID, stdRes.SourceCharterByID) {
		t.Fatalf("lite SourceCharterByID diverged from standard:\nlite=%v\nstd =%v", liteRes.SourceCharterByID, stdRes.SourceCharterByID)
	}
}

func TestSectionedRun_Stage4DegradedFallback(t *testing.T) {
	ws, sections := stageSectionedCopyWorkspace(t, []string{
		"# Chapter 1\nMara opened the brass door.\n",
		"# Chapter 2\nCorin lit the lamp.\n",
	})
	charters := copyTestCharters(t, "copy-ai-tells", "copy-continuity-canon")
	plan := buildSimpleSectionedPlan(sections, charters)

	var s4Attempt int32
	prov := &sectionedFakeProvider{
		name: "fake-sectioned-degraded",
		handler: func(ctx context.Context, req provider.InvokeRequest) (provider.InvokeResponse, error) {
			switch {
			case isStage4Prompt(req.SystemPrompt) || isRepairPrompt(req.SystemPrompt):
				if atomic.AddInt32(&s4Attempt, 1) == 1 {
					// Parse full pass-through response and drop the last finding (<= 50%).
					full := makeStage4PassThroughResponse(t, req.UserPrompt, charters)
					var out Stage4Output
					if err := json.Unmarshal([]byte(full), &out); err != nil {
						t.Fatalf("unmarshal pass-through Stage4Output: %v", err)
					}
					if len(out.Findings) < 2 {
						t.Fatalf("expected >= 2 findings for sectioned degraded test, got %d", len(out.Findings))
					}
					out.Findings = out.Findings[:len(out.Findings)-1]
					return provider.InvokeResponse{Content: mustJSONString(t, out), Model: "sec-m1"}, nil
				}
				return provider.InvokeResponse{}, fmt.Errorf("sectioned repair timeout: %w", provider.ErrTimeout)
			case isStage3Prompt(req.SystemPrompt):
				return provider.InvokeResponse{Content: `{"challenges":[],"new_findings":[]}`, Model: "sec-m1"}, nil
			case isStage2BPrompt(req.SystemPrompt):
				return provider.InvokeResponse{
					Content: mustJSONString(t, Stage2Output{
						NoFindings:          true,
						NoFindingsRationale: "No cross-section issues.",
						Findings:            []Finding{},
					}),
					Model: "sec-m1",
				}, nil
			default:
				secID := extractSectionIDFromPrompt(req.UserPrompt)
				cid := charterIDFromSystemPrompt(req.SystemPrompt)
				f := makeValidFinding("Defect in "+secID+" by "+cid, "["+secID+"] line 2", SeverityHigh, ConfidenceMedium, "copy")
				f.EvidenceBasis = EvidenceBasisTargetTextOnly
				if IsLedgerProducerCharter(cid) {
					out := Stage2SectionLedgerOutput{
						NoFindings: false,
						Findings:   []Finding{f},
						SectionLedger: SectionLedger{
							SectionID:      secID,
							Characters:     []string{"Mara"},
							Objects:        []string{},
							Locations:      []string{},
							TimelineEvents: []string{},
							PlotThreads:    []string{},
						},
					}
					return provider.InvokeResponse{Content: mustJSONString(t, out), Model: "sec-m1"}, nil
				}
				return provider.InvokeResponse{Content: mustJSONString(t, Stage2Output{NoFindings: false, Findings: []Finding{f}}), Model: "sec-m1"}, nil
			}
		},
	}

	res, err := Run(context.Background(), Request{
		Mode:          evidence.ModeBAR,
		TargetKind:    charter.TargetCopy,
		AccessPolicy:  AccessInline,
		TargetSummary: "novel.md",
		Workspace:     ws,
		Provider:      prov,
		Charters:      charters,
		SectionedPlan: plan,
	})
	if err != nil {
		t.Fatalf("expected sectioned Stage 4 degraded fallback to succeed, got: %v", err)
	}
	if len(res.Concerns) != 1 || res.Concerns[0].ID != "A-DEGRADED-001" {
		t.Fatalf("expected synthetic concern A-DEGRADED-001, got %+v", res.Concerns)
	}
	foundWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "DEGRADED STAGE 4") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Errorf("expected DEGRADED STAGE 4 warning in sectioned result, got %v", res.Warnings)
	}
	if !reflect.DeepEqual(res.DegradedDroppedSeverities, []Severity{SeverityHigh}) {
		t.Errorf("DegradedDroppedSeverities = %v, want [high]", res.DegradedDroppedSeverities)
	}
}
