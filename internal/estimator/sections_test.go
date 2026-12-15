package estimator

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func makeTestSections(k int, serializedPerSection int64) []evidence.CopySection {
	sections := make([]evidence.CopySection, k)
	for i := 0; i < k; i++ {
		idx := i + 1
		sections[i] = evidence.CopySection{
			Index:                 idx,
			ID:                    fmt.Sprintf("S%d", idx),
			Label:                 fmt.Sprintf("Chapter %d", idx),
			StagedRelPath:         fmt.Sprintf("sections/S%02d.txt", idx),
			TotalBytes:            serializedPerSection,
			SerializedInlineBytes: serializedPerSection,
		}
	}
	return sections
}

func makeCopyCharters(ids ...string) []charter.Charter {
	out := make([]charter.Charter, len(ids))
	for i, id := range ids {
		out[i] = charter.Charter{
			ID:      id,
			Targets: charter.TargetCopy,
			Group:   charter.GroupCore,
			Source:  charter.SourceBuiltin,
		}
	}
	return out
}

func TestBuildSectionedPlan_SingleSectionReturnsNil(t *testing.T) {
	charters := makeCopyCharters("copy-ai-tells", "copy-prose-craft")

	for _, k := range []int{0, 1} {
		plan, err := BuildSectionedPlan(SectionedPlanOptions{
			Sections:         makeTestSections(k, 16<<10),
			SectionMaxBytes:  evidence.DefaultSectionMaxBytes,
			SelectedCharters: charters,
		})
		if err != nil {
			t.Fatalf("K=%d: unexpected error: %v", k, err)
		}
		if plan != nil {
			t.Fatalf("K=%d: expected nil plan for single-pass, got %+v", k, plan)
		}
	}
}

func TestBuildSectionedPlan_TwoSectionsSixCharters(t *testing.T) {
	panel := makeCopyCharters(
		"copy-ai-tells",
		"copy-prose-craft",
		"copy-continuity-canon",
		"copy-narrative-coherence",
		"copy-commercial-viability",
		"copy-hostile-reader",
	)
	sections := makeTestSections(2, 64<<10)

	plan, err := BuildSectionedPlan(SectionedPlanOptions{
		Sections:             sections,
		SectionMaxBytes:      evidence.DefaultSectionMaxBytes,
		TotalManuscriptBytes: 128 << 10,
		SelectedCharters:     panel,
		TaskBytes:            512,
		RulesBytes:           2 << 10,
		MaxTimeoutRetries:    -1,
		MaxRepairRetries:     -1,
	})
	if err != nil {
		t.Fatalf("BuildSectionedPlan(K=2) failed: %v", err)
	}
	if plan == nil {
		t.Fatal("expected non-nil plan for K=2")
	}

	// 6 charters * 2 sections = 12 Stage 2A + 2 Stage 2B = 14.
	if plan.TotalStage2Invocations != 14 {
		t.Fatalf("TotalStage2Invocations = %d, want 14", plan.TotalStage2Invocations)
	}

	wantSynth := []string{"copy-continuity-canon", "copy-narrative-coherence"}
	if strings.Join(plan.SynthesisCharters, ",") != strings.Join(wantSynth, ",") {
		t.Fatalf("SynthesisCharters = %v, want %v", plan.SynthesisCharters, wantSynth)
	}

	if len(plan.Assignments) != 6 {
		t.Fatalf("len(Assignments) = %d, want 6", len(plan.Assignments))
	}
	for _, a := range plan.Assignments {
		if strings.Join(a.SectionIDs, ",") != "S1,S2" {
			t.Errorf("charter %q assigned %v, want [S1 S2]", a.CharterID, a.SectionIDs)
		}
		wantFlag := a.CharterID == "copy-continuity-canon" || a.CharterID == "copy-narrative-coherence"
		if a.IncludesCrossSectionSynthesis != wantFlag {
			t.Errorf("charter %q IncludesCrossSectionSynthesis = %v, want %v", a.CharterID, a.IncludesCrossSectionSynthesis, wantFlag)
		}
	}
}

func TestBuildSectionedPlan_FiveSectionsBookendScoping(t *testing.T) {
	panel := makeCopyCharters(
		"copy-ai-tells",
		"copy-prose-craft",
		"copy-continuity-canon",
		"copy-narrative-coherence",
		"copy-commercial-viability",
		"copy-hostile-reader",
	)
	const (
		secBytes   int64 = 100 << 10
		taskBytes  int64 = 1 << 10
		rulesBytes int64 = 4 << 10
	)
	sections := makeTestSections(5, secBytes)

	plan, err := BuildSectionedPlan(SectionedPlanOptions{
		Sections:             sections,
		SectionMaxBytes:      evidence.DefaultSectionMaxBytes,
		TotalManuscriptBytes: 5 * secBytes,
		SelectedCharters:     panel,
		TaskBytes:            taskBytes,
		RulesBytes:           rulesBytes,
		MaxTimeoutRetries:    -1, // defaults to 1
		MaxRepairRetries:     -1, // defaults to 2
		ActivationReason:     "oversized target file > 524288 bytes",
	})
	if err != nil {
		t.Fatalf("BuildSectionedPlan(K=5) failed: %v", err)
	}
	if plan == nil {
		t.Fatal("expected non-nil plan for K=5")
	}
	if !strings.Contains(plan.Guidance, "oversized target file > 524288 bytes") {
		t.Fatalf("Guidance should include ActivationReason, got: %q", plan.Guidance)
	}

	// 5 full-coverage charters * 5 sections = 25 + 2 bookends (S1, S5) + 2 Stage 2B = 29.
	if plan.TotalStage2Invocations != 29 {
		t.Fatalf("TotalStage2Invocations = %d, want 29", plan.TotalStage2Invocations)
	}

	// WorstCaseAttempts: (29 Stage 2 + 6 Stage 3 + 1 Stage 4) * (1 + 1 + 2) = 36 * 4 = 144.
	const wantWorstAttempts = (29 + 6 + 1) * (1 + 1 + 2)
	if plan.WorstCaseAttempts != wantWorstAttempts {
		t.Fatalf("WorstCaseAttempts = %d, want %d", plan.WorstCaseAttempts, wantWorstAttempts)
	}

	// Exact TotalPlannedInputBytes:
	// 27 Stage 2A calls * (perCallOverhead + taskBytes + rulesBytes + secBytes)
	// + 2 Stage 2B calls * (taskBytes + rulesBytes + WorstCaseSynthesisOverheadBytes(5, MaxLedgerBytesPerSection, 0))
	perCallOverhead := evidence.WorstCaseSynthesisOverheadBytes(0, 0, 0)
	wantInputBytes := int64(27)*(perCallOverhead+taskBytes+rulesBytes+secBytes) +
		int64(2)*(taskBytes+rulesBytes+evidence.WorstCaseSynthesisOverheadBytes(5, evidence.MaxLedgerBytesPerSection, 0))
	if plan.TotalPlannedInputBytes != wantInputBytes {
		t.Fatalf("TotalPlannedInputBytes = %d, want %d", plan.TotalPlannedInputBytes, wantInputBytes)
	}

	if strings.TrimSpace(plan.Guidance) == "" {
		t.Fatal("expected non-empty Guidance")
	}
	if !strings.Contains(plan.Guidance, "--charters") || !strings.Contains(plan.Guidance, "--section-bytes") {
		t.Errorf("Guidance should mention override flags --charters and --section-bytes, got: %q", plan.Guidance)
	}

	for _, a := range plan.Assignments {
		if a.CharterID == "copy-commercial-viability" {
			if strings.Join(a.SectionIDs, ",") != "S1,S5" {
				t.Fatalf("copy-commercial-viability assigned %v, want [S1 S5]", a.SectionIDs)
			}
			continue
		}
		if strings.Join(a.SectionIDs, ",") != "S1,S2,S3,S4,S5" {
			t.Errorf("charter %q assigned %v, want [S1 S2 S3 S4 S5]", a.CharterID, a.SectionIDs)
		}
	}
}

func TestBuildSectionedPlan_Stage2BSubsets(t *testing.T) {
	sections := makeTestSections(5, 32<<10)

	t.Run("only continuity-canon selected", func(t *testing.T) {
		plan, err := BuildSectionedPlan(SectionedPlanOptions{
			Sections:         sections,
			SectionMaxBytes:  evidence.DefaultSectionMaxBytes,
			SelectedCharters: makeCopyCharters("copy-ai-tells", "copy-continuity-canon"),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Join(plan.SynthesisCharters, ",") != "copy-continuity-canon" {
			t.Fatalf("SynthesisCharters = %v, want [copy-continuity-canon]", plan.SynthesisCharters)
		}
		if plan.TotalStage2Invocations != 11 {
			t.Fatalf("TotalStage2Invocations = %d, want 11", plan.TotalStage2Invocations)
		}
	})

	t.Run("no synthesis charters selected", func(t *testing.T) {
		plan, err := BuildSectionedPlan(SectionedPlanOptions{
			Sections:         sections,
			SectionMaxBytes:  evidence.DefaultSectionMaxBytes,
			SelectedCharters: makeCopyCharters("copy-ai-tells", "copy-prose-craft"),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(plan.SynthesisCharters) != 0 {
			t.Fatalf("SynthesisCharters = %v, want []", plan.SynthesisCharters)
		}
		if plan.TotalStage2Invocations != 10 {
			t.Fatalf("TotalStage2Invocations = %d, want 10", plan.TotalStage2Invocations)
		}
	})
}

func TestBuildSectionedPlan_BookendOnlyUnassignedSectionGuard(t *testing.T) {
	sections := makeTestSections(5, 32<<10)

	_, err := BuildSectionedPlan(SectionedPlanOptions{
		Sections:         sections,
		SectionMaxBytes:  evidence.DefaultSectionMaxBytes,
		SelectedCharters: makeCopyCharters("copy-commercial-viability"),
	})
	if err == nil {
		t.Fatal("expected error when middle sections have zero assigned charters, got nil")
	}
	if !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected secerr.ErrValidation, got: %v", err)
	}
	for _, sid := range []string{"S2", "S3", "S4"} {
		if !strings.Contains(err.Error(), sid) {
			t.Errorf("error %q should name unassigned section %s", err.Error(), sid)
		}
	}
}

func TestBuildSectionedPlan_InvocationBoundaries(t *testing.T) {
	t.Run("K=24 full 7-charter panel 148 invocations with 4MiB-1 novel and 64KiB story bible passes", func(t *testing.T) {
		panel := makeCopyCharters(
			"copy-ai-tells",
			"copy-prose-craft",
			"copy-continuity-canon",
			"copy-narrative-coherence",
			"copy-hostile-reader",
			"copy-interactive-game",
			"copy-commercial-viability",
		)
		const totalNovel int64 = evidence.MaxManuscriptBytes - 1
		// Distribute totalNovel across 24 sections + ~64 bytes per-section header overhead.
		perSec := (totalNovel / 24) + 64
		sections := makeTestSections(24, perSec)

		plan, err := BuildSectionedPlan(SectionedPlanOptions{
			Sections:             sections,
			SectionMaxBytes:      200 << 10,
			TotalManuscriptBytes: totalNovel,
			SelectedCharters:     panel,
			TaskBytes:            512,
			RulesBytes:           64 << 10,
		})
		if err != nil {
			t.Fatalf("expected K=24 full default panel to pass, got error: %v", err)
		}
		// 6 full-coverage * 24 + 2 bookends + 2 synthesis = 148.
		if plan.TotalStage2Invocations != 148 {
			t.Fatalf("TotalStage2Invocations = %d, want 148", plan.TotalStage2Invocations)
		}
		if plan.TotalPlannedInputBytes > evidence.MaxSectionedInputBytes {
			t.Fatalf("TotalPlannedInputBytes = %d exceeds %d", plan.TotalPlannedInputBytes, evidence.MaxSectionedInputBytes)
		}
	})

	t.Run("exact 160 invocations accepted", func(t *testing.T) {
		// K=20 with 8 full-coverage charters (no Stage 2B) -> 20 * 8 = 160.
		panel := makeCopyCharters(
			"copy-ai-tells",
			"copy-prose-craft",
			"copy-hostile-reader",
			"copy-interactive-game",
			"repo-copy-1",
			"repo-copy-2",
			"repo-copy-3",
			"repo-copy-4",
		)
		sections := makeTestSections(20, 1<<10)

		plan, err := BuildSectionedPlan(SectionedPlanOptions{
			Sections:         sections,
			SectionMaxBytes:  evidence.DefaultSectionMaxBytes,
			SelectedCharters: panel,
		})
		if err != nil {
			t.Fatalf("expected exact 160 invocations to pass, got error: %v", err)
		}
		if plan.TotalStage2Invocations != 160 {
			t.Fatalf("TotalStage2Invocations = %d, want 160", plan.TotalStage2Invocations)
		}
	})

	t.Run("exact 161 invocations rejected naming invocation limit", func(t *testing.T) {
		// K=23 with 7 full-coverage charters (no Stage 2B) -> 23 * 7 = 161.
		// Small 1 KiB sections & 0 rules guarantee 40 MiB and 512 KiB admission both pass.
		panel := makeCopyCharters(
			"copy-ai-tells",
			"copy-prose-craft",
			"copy-hostile-reader",
			"copy-interactive-game",
			"repo-copy-1",
			"repo-copy-2",
			"repo-copy-3",
		)
		sections := makeTestSections(23, 1<<10)

		_, err := BuildSectionedPlan(SectionedPlanOptions{
			Sections:         sections,
			SectionMaxBytes:  evidence.DefaultSectionMaxBytes,
			SelectedCharters: panel,
		})
		if err == nil {
			t.Fatal("expected 161 invocations to be rejected, got nil")
		}
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected secerr.ErrValidation, got: %v", err)
		}
		if !strings.Contains(err.Error(), "invocation limit") {
			t.Fatalf("expected error to name %q, got: %v", "invocation limit", err)
		}
	})
}

func TestBuildSectionedPlan_IsolatedMaxSectionedInputBytesGuard(t *testing.T) {
	// K=24, 6 full-coverage charters (no Stage 2B) -> 144 <= 160 invocations.
	// Rules = 256 KiB, Task = 0 -> Stage 2B/3/4 admission ~416 KiB <= 512 KiB.
	// Section = 40 KiB -> 144 * (~296 KiB) ~41.67 MiB > 40 MiB (ONLY 40 MiB trips).
	panel := makeCopyCharters(
		"copy-ai-tells",
		"copy-prose-craft",
		"copy-hostile-reader",
		"copy-interactive-game",
		"repo-copy-1",
		"repo-copy-2",
	)
	sections := makeTestSections(24, 40<<10)
	const rulesBytes int64 = 256 << 10

	// Sanity check: confirm Stage 2B/3/4 admission is strictly <= MaxInlineBytes.
	adm := rulesBytes + evidence.WorstCaseSynthesisOverheadBytes(24, evidence.MaxLedgerBytesPerSection, evidence.Stage34FindingsReserveBytes)
	if adm > evidence.DefaultCaps().MaxInlineBytes {
		t.Fatalf("test setup error: admission %d exceeds MaxInlineBytes %d", adm, evidence.DefaultCaps().MaxInlineBytes)
	}

	_, err := BuildSectionedPlan(SectionedPlanOptions{
		Sections:         sections,
		SectionMaxBytes:  evidence.DefaultSectionMaxBytes,
		SelectedCharters: panel,
		RulesBytes:       rulesBytes,
	})
	if err == nil {
		t.Fatal("expected planned input bytes > 40 MiB to be rejected, got nil")
	}
	if !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected secerr.ErrValidation, got: %v", err)
	}
	if !strings.Contains(err.Error(), "planned input bytes limit") {
		t.Fatalf("expected error to name %q, got: %v", "planned input bytes limit", err)
	}
}

func TestBuildSectionedPlan_IsolatedSynthesisAdmissionGuard(t *testing.T) {
	// K=24, 2 charters (with 1 synthesis) -> 49 <= 160 invocations.
	// Rules = 360 KiB, Section = 1 KiB -> TotalPlannedInputBytes ~17.4 MiB <= 40 MiB.
	// Stage 2B/3/4 admission: 360 KiB + 96 KiB + 64 KiB + framing ~520 KiB > 512 KiB (ONLY admission trips).
	panel := makeCopyCharters("copy-ai-tells", "copy-continuity-canon")
	sections := makeTestSections(24, 1<<10)
	const rulesBytes int64 = 360 << 10

	_, err := BuildSectionedPlan(SectionedPlanOptions{
		Sections:         sections,
		SectionMaxBytes:  evidence.DefaultSectionMaxBytes,
		SelectedCharters: panel,
		RulesBytes:       rulesBytes,
	})
	if err == nil {
		t.Fatal("expected synthesis/Stage 3/4 inline budget overflow to be rejected, got nil")
	}
	if !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected secerr.ErrValidation, got: %v", err)
	}
	if !strings.Contains(err.Error(), "synthesis/Stage 3/4 inline budget") {
		t.Fatalf("expected error to name %q, got: %v", "synthesis/Stage 3/4 inline budget", err)
	}
}

func TestBuildSectionedPlan_SkipStage3ExactWorstCaseAttempts(t *testing.T) {
	panel := makeCopyCharters(
		"copy-ai-tells",
		"copy-prose-craft",
		"copy-continuity-canon",
	)
	sections := makeTestSections(3, 32<<10)
	const (
		maxTimeoutRetries = 1
		maxRepairRetries  = 2
		retryFactor       = 1 + maxTimeoutRetries + maxRepairRetries // 4
	)

	stdPlan, err := BuildSectionedPlan(SectionedPlanOptions{
		Sections:          sections,
		SectionMaxBytes:   evidence.DefaultSectionMaxBytes,
		SelectedCharters:  panel,
		MaxTimeoutRetries: maxTimeoutRetries,
		MaxRepairRetries:  maxRepairRetries,
		SkipStage3:        false,
	})
	if err != nil {
		t.Fatalf("BuildSectionedPlan(SkipStage3=false) failed: %v", err)
	}

	litePlan, err := BuildSectionedPlan(SectionedPlanOptions{
		Sections:          sections,
		SectionMaxBytes:   evidence.DefaultSectionMaxBytes,
		SelectedCharters:  panel,
		MaxTimeoutRetries: maxTimeoutRetries,
		MaxRepairRetries:  maxRepairRetries,
		SkipStage3:        true,
	})
	if err != nil {
		t.Fatalf("BuildSectionedPlan(SkipStage3=true) failed: %v", err)
	}

	// K=3 with 3 charters (1 synthesis: copy-continuity-canon) => 3*3 + 1 = 10 Stage 2 invocations.
	const wantStage2 = 10
	if stdPlan.TotalStage2Invocations != wantStage2 || litePlan.TotalStage2Invocations != wantStage2 {
		t.Fatalf("TotalStage2Invocations = (std=%d, lite=%d), want %d", stdPlan.TotalStage2Invocations, litePlan.TotalStage2Invocations, wantStage2)
	}

	wantStd := (wantStage2 + len(panel) + 1) * retryFactor // (10 + 3 + 1) * 4 = 56
	if stdPlan.WorstCaseAttempts != wantStd {
		t.Fatalf("SkipStage3=false WorstCaseAttempts = %d, want %d", stdPlan.WorstCaseAttempts, wantStd)
	}

	wantLite := (wantStage2 + 1) * retryFactor // (10 + 1) * 4 = 44
	if litePlan.WorstCaseAttempts != wantLite {
		t.Fatalf("SkipStage3=true WorstCaseAttempts = %d, want %d", litePlan.WorstCaseAttempts, wantLite)
	}
}
