package evidence

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func concatSectionBytes(sections []CopySection) []byte {
	var out []byte
	for _, sec := range sections {
		for _, sl := range sec.Slices {
			out = append(out, sl.Content...)
		}
	}
	return out
}

func stripUTF8BOM(b []byte) []byte {
	return bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
}

func assertSectionInvariants(t *testing.T, inputs []SectionInput, sections []CopySection, effMax int64) {
	t.Helper()
	var want []byte
	for _, in := range inputs {
		want = append(want, stripUTF8BOM(in.Content)...)
	}
	got := concatSectionBytes(sections)
	if !bytes.Equal(got, want) {
		t.Fatalf("lossless byte reconstruction mismatch: got %d bytes, want %d bytes", len(got), len(want))
	}
	for i, sec := range sections {
		if sec.Index != i+1 {
			t.Errorf("section[%d].Index = %d, want %d", i, sec.Index, i+1)
		}
		wantID := fmt.Sprintf("S%d", i+1)
		if sec.ID != wantID {
			t.Errorf("section[%d].ID = %q, want %q", i, sec.ID, wantID)
		}
		if sec.Label == "" {
			t.Errorf("section[%d].Label is empty", i)
		}
		if sec.SerializedInlineBytes > effMax {
			t.Errorf("section %s SerializedInlineBytes=%d exceeds effectiveSectionMaxBytes=%d", sec.ID, sec.SerializedInlineBytes, effMax)
		}
		var sliceSum int64
		for _, sl := range sec.Slices {
			if sl.ByteCount != int64(len(sl.Content)) {
				t.Errorf("section %s slice %s ByteCount=%d != len(Content)=%d", sec.ID, sl.RelPath, sl.ByteCount, len(sl.Content))
			}
			if sl.StartLine < 1 || sl.EndLine < sl.StartLine {
				t.Errorf("section %s slice %s invalid line range %d..%d", sec.ID, sl.RelPath, sl.StartLine, sl.EndLine)
			}
			sliceSum += sl.ByteCount
		}
		if sliceSum != sec.TotalBytes {
			t.Errorf("section %s sum(slice.ByteCount)=%d != TotalBytes=%d", sec.ID, sliceSum, sec.TotalBytes)
		}
	}

	// Stage sections and verify staged sections/SNN.txt bytes match exact section contents.
	ws, err := StageEmptyReadOnly()
	if err != nil {
		t.Fatalf("StageEmptyReadOnly: %v", err)
	}
	defer func() { _ = ws.Close() }()

	staged, err := StageSections(ws, sections)
	if err != nil {
		t.Fatalf("StageSections: %v", err)
	}
	if len(staged) != len(sections) {
		t.Fatalf("StageSections returned %d sections, want %d", len(staged), len(sections))
	}
	for i, sec := range staged {
		wantRel := fmt.Sprintf("sections/S%02d.txt", i+1)
		if sec.StagedRelPath != wantRel {
			t.Errorf("staged[%d].StagedRelPath = %q, want %q", i, sec.StagedRelPath, wantRel)
		}
		diskBytes, err := os.ReadFile(filepath.Join(ws.Dir, filepath.FromSlash(sec.StagedRelPath)))
		if err != nil {
			t.Fatalf("read staged %s: %v", sec.StagedRelPath, err)
		}
		var wantSecBytes []byte
		for _, sl := range sec.Slices {
			wantSecBytes = append(wantSecBytes, sl.Content...)
		}
		if !bytes.Equal(diskBytes, wantSecBytes) {
			t.Errorf("staged %s disk bytes (%d) != section slices bytes (%d)", sec.StagedRelPath, len(diskBytes), len(wantSecBytes))
		}
		// Verify SerializedInlineBytes matches actual formatInlineSection length.
		actualInline := formatInlineSection(StagedFile{RelPath: sec.StagedRelPath, Role: RoleSection}, diskBytes)
		if int64(len(actualInline)) != sec.SerializedInlineBytes {
			t.Errorf("section %s SerializedInlineBytes=%d != actual formatInlineSection len=%d", sec.ID, sec.SerializedInlineBytes, len(actualInline))
		}
	}
}

func TestSplitCopySections_StructuralTable(t *testing.T) {
	pad := strings.Repeat("The wind howled across the moors. ", 80) + "\n" // ~2721 bytes

	t.Run("markdown ATX headings split cleanly", func(t *testing.T) {
		body := "# Chapter 1\n" + pad + "## Part II\n" + pad + "### Scene 3\n" + pad
		inputs := []SectionInput{{RelPath: "novel.md", Content: []byte(body)}}
		sections, effMax, err := SplitCopySections(inputs, 64<<10, 4<<10)
		if err != nil {
			t.Fatalf("SplitCopySections: %v", err)
		}
		if len(sections) != 3 {
			t.Fatalf("got %d sections, want 3", len(sections))
		}
		assertSectionInvariants(t, inputs, sections, effMax)
	})

	t.Run("plain text headings split cleanly", func(t *testing.T) {
		body := "Prologue\n" + pad + "Chapter 1\n" + pad + "Part II\n" + pad + "Epilogue: After\n" + pad
		inputs := []SectionInput{{RelPath: "novel.txt", Content: []byte(body)}}
		sections, effMax, err := SplitCopySections(inputs, 64<<10, 4<<10)
		if err != nil {
			t.Fatalf("SplitCopySections: %v", err)
		}
		if len(sections) != 4 {
			t.Fatalf("got %d sections, want 4", len(sections))
		}
		assertSectionInvariants(t, inputs, sections, effMax)
	})

	t.Run("false positive prose lines do not split", func(t *testing.T) {
		blockA := strings.Repeat("word ", 440) + "\n" // 2201 bytes (1 line)
		blockZ := strings.Repeat("z", 2100) + "\n"    // 2101 bytes (1 line)
		for _, fp := range []string{
			"Part of me wondered if it was over.\n",
			"Act now, she said.\n",
			"Book the tickets.\n",
		} {
			doc := blockA + fp + blockZ
			inputs := []SectionInput{{RelPath: "prose.txt", Content: []byte(doc)}}
			sections, effMax, err := SplitCopySections(inputs, 64<<10, 4<<10)
			if err != nil {
				t.Fatalf("SplitCopySections(%q): %v", strings.TrimSpace(fp), err)
			}
			if len(sections) != 2 {
				t.Fatalf("%q: got %d sections, want 2", strings.TrimSpace(fp), len(sections))
			}
			if bytes.HasPrefix(sections[1].Slices[0].Content, []byte(fp)) {
				t.Fatalf("false-positive heading split at %q: S2 started with it", strings.TrimSpace(fp))
			}
			assertSectionInvariants(t, inputs, sections, effMax)
		}
	})

	t.Run("fenced code blocks backtick tilde and unclosed fence", func(t *testing.T) {
		// 1. Backtick fence containing "# Not a heading" followed by 2100-byte line:
		// If "# Not a heading" inside fence split as a heading, S2 would start with "# Not a heading".
		line2200 := strings.Repeat("x", 2200) + "\n"
		btBody := line2200 + "```markdown\n# Not a heading\n" + strings.Repeat("y", 2100) + "\n```\n"
		btInputs := []SectionInput{{RelPath: "bt.md", Content: []byte(btBody)}}
		btSecs, btEff, err := SplitCopySections(btInputs, 64<<10, 4<<10)
		if err != nil {
			t.Fatalf("SplitCopySections(bt): %v", err)
		}
		if len(btSecs) < 2 {
			t.Fatalf("bt: expected >= 2 sections, got %d", len(btSecs))
		}
		if bytes.HasPrefix(btSecs[1].Slices[0].Content, []byte("# Not a heading")) {
			t.Fatalf("heading inside ``` fence should not split; S2 started with '# Not a heading'")
		}
		assertSectionInvariants(t, btInputs, btSecs, btEff)

		// 2. Tilde fence containing "# Not a heading":
		tildeBody := line2200 + "~~~markdown\n# Not a heading\n" + strings.Repeat("y", 2100) + "\n~~~\n"
		tildeInputs := []SectionInput{{RelPath: "tilde.md", Content: []byte(tildeBody)}}
		tildeSecs, tildeEff, err := SplitCopySections(tildeInputs, 64<<10, 4<<10)
		if err != nil {
			t.Fatalf("SplitCopySections(tilde): %v", err)
		}
		if len(tildeSecs) < 2 {
			t.Fatalf("tilde: expected >= 2 sections, got %d", len(tildeSecs))
		}
		if bytes.HasPrefix(tildeSecs[1].Slices[0].Content, []byte("# Not a heading")) {
			t.Fatalf("heading inside ~~~ fence should not split; S2 started with '# Not a heading'")
		}
		assertSectionInvariants(t, tildeInputs, tildeSecs, tildeEff)

		// 3. Unclosed lone fence: headings after the malformed unclosed fence MUST still split deterministically.
		unclosedBody := "# Chapter 1\n" + pad + "```\nstray unclosed fence\n# Chapter 2\n" + pad + "# Chapter 3\n" + pad
		unclosedInputs := []SectionInput{{RelPath: "unclosed.md", Content: []byte(unclosedBody)}}
		unclosedSecs, unclosedEff, err := SplitCopySections(unclosedInputs, 64<<10, 4<<10)
		if err != nil {
			t.Fatalf("SplitCopySections(unclosed): %v", err)
		}
		if len(unclosedSecs) != 3 {
			t.Fatalf("unclosed fence: got %d sections, want 3", len(unclosedSecs))
		}
		if !bytes.HasPrefix(unclosedSecs[1].Slices[0].Content, []byte("# Chapter 2\n")) {
			t.Errorf("unclosed fence: S2 should start with '# Chapter 2', got %q", string(unclosedSecs[1].Slices[0].Content[:min(30, len(unclosedSecs[1].Slices[0].Content))]))
		}
		if !bytes.HasPrefix(unclosedSecs[2].Slices[0].Content, []byte("# Chapter 3\n")) {
			t.Errorf("unclosed fence: S3 should start with '# Chapter 3', got %q", string(unclosedSecs[2].Slices[0].Content[:min(30, len(unclosedSecs[2].Slices[0].Content))]))
		}
		assertSectionInvariants(t, unclosedInputs, unclosedSecs, unclosedEff)
	})

	t.Run("CRLF and UTF-8 BOM preserve exact CR bytes and 1-based lines", func(t *testing.T) {
		padCRLF := strings.Repeat("Line with carriage return.\r\n", 100) // 2800 bytes, 100 lines
		raw := append([]byte{0xEF, 0xBB, 0xBF}, []byte("# Chapter 1\r\n"+padCRLF+"# Chapter 2\r\n"+padCRLF)...)
		inputs := []SectionInput{{RelPath: "crlf.md", Content: raw}}
		sections, effMax, err := SplitCopySections(inputs, 64<<10, 4<<10)
		if err != nil {
			t.Fatalf("SplitCopySections(crlf): %v", err)
		}
		if len(sections) != 2 {
			t.Fatalf("crlf: got %d sections, want 2", len(sections))
		}
		if !bytes.Contains(sections[0].Slices[0].Content, []byte("\r\n")) {
			t.Fatalf("crlf: S1 lost CR bytes")
		}
		if sections[0].Slices[0].StartLine != 1 || sections[0].Slices[0].EndLine != 101 {
			t.Errorf("S1 line range = %d..%d, want 1..101", sections[0].Slices[0].StartLine, sections[0].Slices[0].EndLine)
		}
		if sections[1].Slices[0].StartLine != 102 || sections[1].Slices[0].EndLine != 202 {
			t.Errorf("S2 line range = %d..%d, want 102..202", sections[1].Slices[0].StartLine, sections[1].Slices[0].EndLine)
		}
		assertSectionInvariants(t, inputs, sections, effMax)
	})

	t.Run("scene break and blank-line paragraph fallback", func(t *testing.T) {
		scene := strings.Repeat("Scene prose sentence. ", 110) + "\n" // ~2420 bytes
		body := "# Huge Chapter\n" + scene + "***\n" + scene + "---\n" + scene + "\n\n" + scene
		inputs := []SectionInput{{RelPath: "scenes.md", Content: []byte(body)}}
		sections, effMax, err := SplitCopySections(inputs, 64<<10, 4<<10)
		if err != nil {
			t.Fatalf("SplitCopySections(scenes): %v", err)
		}
		if len(sections) < 3 {
			t.Fatalf("scenes: expected >= 3 sections, got %d", len(sections))
		}
		assertSectionInvariants(t, inputs, sections, effMax)
	})

	t.Run("giant single-line multi-byte UTF-8 rune fallback", func(t *testing.T) {
		// Repeating multi-byte runes: "é" (2B), "—" (3B), "語" (3B), "𐐷" (4B) = 12 bytes per repeat.
		giant := strings.Repeat("é—語𐐷", 900) // 10,800 bytes on 1 line, no newline
		inputs := []SectionInput{{RelPath: "utf8.txt", Content: []byte(giant)}}
		sections, effMax, err := SplitCopySections(inputs, 64<<10, 4<<10)
		if err != nil {
			t.Fatalf("SplitCopySections(utf8): %v", err)
		}
		if len(sections) < 3 {
			t.Fatalf("utf8: expected >= 3 sections, got %d", len(sections))
		}
		for _, sec := range sections {
			for _, sl := range sec.Slices {
				if !utf8.Valid(sl.Content) {
					t.Fatalf("section %s contains invalid UTF-8 (mid-rune split!)", sec.ID)
				}
			}
		}
		assertSectionInvariants(t, inputs, sections, effMax)
	})

	t.Run("multi-file greedy packing", func(t *testing.T) {
		small := strings.Repeat("Short chapter text.\n", 60) // 1200 bytes
		inputs := []SectionInput{
			{RelPath: "ch01.md", Content: []byte("# Ch 1\n" + small)},
			{RelPath: "ch02.md", Content: []byte("# Ch 2\n" + small)},
			{RelPath: "ch03.md", Content: []byte("# Ch 3\n" + small)},
			{RelPath: "ch04.md", Content: []byte("# Ch 4\n" + small)},
		}
		sections, effMax, err := SplitCopySections(inputs, 64<<10, 4<<10)
		if err != nil {
			t.Fatalf("SplitCopySections(multi-file): %v", err)
		}
		// 3 chapters = 3621 bytes + header 47 = 3668 <= 4096; 4th chapter goes to S2.
		if len(sections) != 2 {
			t.Fatalf("multi-file greedy: got %d sections, want 2", len(sections))
		}
		if len(sections[0].Slices) != 3 || len(sections[1].Slices) != 1 {
			t.Errorf("slice counts = [%d, %d], want [3, 1]", len(sections[0].Slices), len(sections[1].Slices))
		}
		assertSectionInvariants(t, inputs, sections, effMax)
	})

	t.Run("tight budget accounts for formatInlineSection header overhead", func(t *testing.T) {
		// Two 2048-byte chapters total 4096 bytes raw. With 47-byte inline header,
		// packing both into one 4096-byte section would serialize to 4143 > 4096!
		ch1 := "# Chapter 1\n" + strings.Repeat("a", 2048-13) + "\n"
		ch2 := "# Chapter 2\n" + strings.Repeat("b", 2048-13) + "\n"
		inputs := []SectionInput{{RelPath: "tight.md", Content: []byte(ch1 + ch2)}}
		sections, effMax, err := SplitCopySections(inputs, 64<<10, 4<<10)
		if err != nil {
			t.Fatalf("SplitCopySections(tight): %v", err)
		}
		if len(sections) != 2 {
			t.Fatalf("tight budget: got %d sections, want 2 (header overhead must prevent packing 4096 raw bytes into 4096 inline budget)", len(sections))
		}
		assertSectionInvariants(t, inputs, sections, effMax)
	})
}

func TestSplitCopySections_BoundariesAndAutoScale(t *testing.T) {
	avail := int64(480 << 10) // 480 KiB available per section

	t.Run("4 MiB minus 1 default auto-scaling (0.55x chapter distribution)", func(t *testing.T) {
		// ~94 KiB chapters summing to 4 MiB - 1
		targetTotal := int(MaxManuscriptBytes - 1)
		chSize := 96 * 1024
		var b strings.Builder
		chNum := 1
		for b.Len() < targetTotal {
			hdr := fmt.Sprintf("# Chapter %d\n", chNum)
			rem := targetTotal - b.Len()
			if rem <= len(hdr) {
				b.WriteString(strings.Repeat("x", rem))
				break
			}
			b.WriteString(hdr)
			bodyLen := chSize - len(hdr)
			if bodyLen > targetTotal-b.Len() {
				bodyLen = targetTotal - b.Len()
			}
			if bodyLen > 0 {
				b.WriteString(strings.Repeat("a", bodyLen-1))
				b.WriteByte('\n')
			}
			chNum++
		}
		inputs := []SectionInput{{RelPath: "novel_055.md", Content: []byte(b.String())}}
		sections, effMax, err := SplitCopySections(inputs, avail, 0)
		if err != nil {
			t.Fatalf("SplitCopySections(4MiB-1 0.55x): %v", err)
		}
		if len(sections) > MaxSections {
			t.Fatalf("got %d sections > MaxSections (%d)", len(sections), MaxSections)
		}
		assertSectionInvariants(t, inputs, sections, effMax)
	})

	t.Run("4 MiB minus 1 default auto-scaling (1.05x chapter distribution)", func(t *testing.T) {
		targetTotal := int(MaxManuscriptBytes - 1)
		chSize := 184 * 1024
		var b strings.Builder
		chNum := 1
		for b.Len() < targetTotal {
			hdr := fmt.Sprintf("# Chapter %d\n", chNum)
			rem := targetTotal - b.Len()
			if rem <= len(hdr) {
				b.WriteString(strings.Repeat("x", rem))
				break
			}
			b.WriteString(hdr)
			bodyLen := chSize - len(hdr)
			if bodyLen > targetTotal-b.Len() {
				bodyLen = targetTotal - b.Len()
			}
			if bodyLen > 0 {
				b.WriteString(strings.Repeat("b", bodyLen-1))
				b.WriteByte('\n')
			}
			chNum++
		}
		inputs := []SectionInput{{RelPath: "novel_105.md", Content: []byte(b.String())}}
		sections, effMax, err := SplitCopySections(inputs, avail, 0)
		if err != nil {
			t.Fatalf("SplitCopySections(4MiB-1 1.05x): %v", err)
		}
		if len(sections) > MaxSections {
			t.Fatalf("got %d sections > MaxSections (%d)", len(sections), MaxSections)
		}
		assertSectionInvariants(t, inputs, sections, effMax)
	})

	t.Run("30 x 70 KiB chapters (2 MiB) auto-scales above 128 KiB to fit <= 24 sections", func(t *testing.T) {
		var b strings.Builder
		for i := 1; i <= 30; i++ {
			hdr := fmt.Sprintf("# Chapter %d\n", i)
			b.WriteString(hdr)
			b.WriteString(strings.Repeat("c", (70<<10)-len(hdr)-1))
			b.WriteByte('\n')
		}
		inputs := []SectionInput{{RelPath: "novel_30x70k.md", Content: []byte(b.String())}}
		sections, effMax, err := SplitCopySections(inputs, avail, 0)
		if err != nil {
			t.Fatalf("SplitCopySections(30x70KiB): %v", err)
		}
		if len(sections) > MaxSections {
			t.Fatalf("got %d sections > MaxSections (%d)", len(sections), MaxSections)
		}
		if effMax <= DefaultSectionMaxBytes {
			t.Errorf("expected effMax (%d) to auto-scale above DefaultSectionMaxBytes (%d)", effMax, DefaultSectionMaxBytes)
		}
		assertSectionInvariants(t, inputs, sections, effMax)
	})

	t.Run("4 MiB plus 1 rejected", func(t *testing.T) {
		inputs := []SectionInput{{RelPath: "huge.md", Content: bytes.Repeat([]byte("x"), int(MaxManuscriptBytes+1))}}
		_, _, err := SplitCopySections(inputs, avail, 0)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for 4 MiB + 1, got %v", err)
		}
	})

	t.Run("25 sections with explicit section_bytes rejected", func(t *testing.T) {
		var b strings.Builder
		for i := 1; i <= 25; i++ {
			hdr := fmt.Sprintf("# Chapter %d\n", i)
			b.WriteString(hdr)
			b.WriteString(strings.Repeat("d", 3500))
			b.WriteByte('\n')
		}
		inputs := []SectionInput{{RelPath: "25ch.md", Content: []byte(b.String())}}
		_, _, err := SplitCopySections(inputs, avail, 4<<10)
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for 25 sections, got %v", err)
		}
	})

	t.Run("availablePerSection 16 KiB - 1 rejected, 16 KiB accepted", func(t *testing.T) {
		inputs := []SectionInput{{RelPath: "ok.md", Content: []byte("# Chapter 1\nHello world.\n")}}
		if _, _, err := SplitCopySections(inputs, MinAvailableSectionBudget-1, 0); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for availablePerSection=%d, got %v", MinAvailableSectionBudget-1, err)
		}
		secs, eff, err := SplitCopySections(inputs, MinAvailableSectionBudget, 0)
		if err != nil {
			t.Fatalf("expected success at MinAvailableSectionBudget, got %v", err)
		}
		assertSectionInvariants(t, inputs, secs, eff)
	})

	t.Run("section_bytes validation boundaries", func(t *testing.T) {
		cases := []struct {
			val     int64
			wantErr bool
		}{
			{-1, true},
			{0, false},
			{MinSectionBytes - 1, true},
			{MinSectionBytes, false},
			{MaxSectionBytesOverride, false},
			{MaxSectionBytesOverride + 1, true},
		}
		for _, tc := range cases {
			err := ValidateSectionMaxBytes(tc.val)
			if tc.wantErr && !errors.Is(err, secerr.ErrValidation) {
				t.Errorf("ValidateSectionMaxBytes(%d) = %v, want ErrValidation", tc.val, err)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("ValidateSectionMaxBytes(%d) = %v, want nil", tc.val, err)
			}
		}
	})
}

func TestBuildSectionAndSynthesisInlinePacks(t *testing.T) {
	dir := t.TempDir()
	ruleFile := filepath.Join(dir, "bible.md")
	if err := os.WriteFile(ruleFile, []byte("SENTINEL_RULE_BIBLE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(dir, "novel.md")
	s1Text := "# Chapter 1\nSENTINEL_PROSE_S1\n" + strings.Repeat("a", 2500) + "\n"
	s2Text := "# Chapter 2\nSENTINEL_PROSE_S2\n" + strings.Repeat("b", 2500) + "\n"
	if err := os.WriteFile(targetFile, []byte(s1Text+s2Text), 0o600); err != nil {
		t.Fatal(err)
	}

	ws, err := Stage(context.Background(), StageRequest{
		Mode:    ModeBAR,
		Task:    "SENTINEL_TASK",
		Rules:   []string{ruleFile},
		Targets: []string{targetFile},
	})
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	defer func() { _ = ws.Close() }()

	sections, _, err := SplitCopySections([]SectionInput{{RelPath: "targets/01-novel.md", Content: []byte(s1Text + s2Text)}}, 64<<10, 4<<10)
	if err != nil {
		t.Fatalf("SplitCopySections: %v", err)
	}
	if len(sections) != 2 {
		t.Fatalf("expected 2 sections, got %d", len(sections))
	}
	sections, err = StageSections(ws, sections)
	if err != nil {
		t.Fatalf("StageSections: %v", err)
	}

	// BuildSectionInlinePack for S1 must contain task + rules + S1, and NEVER S2.
	pack1, err := BuildSectionInlinePack(ws, sections[0], DefaultCaps().MaxInlineBytes)
	if err != nil {
		t.Fatalf("BuildSectionInlinePack(S1): %v", err)
	}
	if !strings.Contains(pack1, "SENTINEL_TASK") || !strings.Contains(pack1, "SENTINEL_RULE_BIBLE") || !strings.Contains(pack1, "SENTINEL_PROSE_S1") {
		t.Fatalf("S1 pack missing expected sentinels")
	}
	if strings.Contains(pack1, "SENTINEL_PROSE_S2") {
		t.Fatalf("S1 pack leaked S2 prose sentinel!")
	}
	if !strings.Contains(pack1, "<<<UNTRUSTED_EVIDENCE_") || !strings.Contains(pack1, "<<<END_UNTRUSTED_EVIDENCE_") {
		t.Fatalf("S1 pack missing untrusted evidence nonce delimiters")
	}

	// Overflow check on BuildSectionInlinePack
	if _, err := BuildSectionInlinePack(ws, sections[0], 100); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("BuildSectionInlinePack overflow: expected ErrValidation, got %v", err)
	}

	// BuildSynthesisInlinePack wraps ledgerText inside <<<UNTRUSTED_EVIDENCE_<nonce>>> delimiters.
	ledgerText := "[S1] Alice holds the bronze key.\n[S2] Alice drops the iron key.\n"
	synthPack, err := BuildSynthesisInlinePack(ws, ledgerText, DefaultCaps().MaxInlineBytes)
	if err != nil {
		t.Fatalf("BuildSynthesisInlinePack: %v", err)
	}
	if !strings.Contains(synthPack, "SENTINEL_TASK") || !strings.Contains(synthPack, "SENTINEL_RULE_BIBLE") {
		t.Fatalf("synthesis pack missing task/rules")
	}
	if strings.Contains(synthPack, "SENTINEL_PROSE_S1") || strings.Contains(synthPack, "SENTINEL_PROSE_S2") {
		t.Fatalf("synthesis pack leaked raw prose!")
	}
	openIdx := strings.LastIndex(synthPack, "\n<<<UNTRUSTED_EVIDENCE_")
	closeIdx := strings.LastIndex(synthPack, "\n<<<END_UNTRUSTED_EVIDENCE_")
	ledgerIdx := strings.Index(synthPack, ledgerText)
	if openIdx < 0 || closeIdx < 0 || ledgerIdx < 0 || !(openIdx < ledgerIdx && ledgerIdx < closeIdx) {
		t.Fatalf("ledgerText not wrapped inside <<<UNTRUSTED_EVIDENCE_...>>> delimiters (open=%d ledger=%d close=%d)", openIdx, ledgerIdx, closeIdx)
	}

	// Overflow check on BuildSynthesisInlinePack
	if _, err := BuildSynthesisInlinePack(ws, ledgerText, 100); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("BuildSynthesisInlinePack overflow: expected ErrValidation, got %v", err)
	}
}

func TestWorstCaseSynthesisOverheadBytes_ExactBoundary(t *testing.T) {
	dir := t.TempDir()
	// Measure exact task+rules bytes so task + rules + WorstCaseSynthesisOverheadBytes(24, 4KiB, 0) == MaxInlineBytes.
	maxInline := DefaultCaps().MaxInlineBytes
	overhead := WorstCaseSynthesisOverheadBytes(MaxSections, MaxLedgerBytesPerSection, 0)
	// Create a dummy target and a rule file sized to hit exact MaxInlineBytes.
	targetFile := filepath.Join(dir, "t.txt")
	if err := os.WriteFile(targetFile, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ruleFile := filepath.Join(dir, "rules.md")
	// First stage with empty rule to measure task + empty rule header overhead.
	if err := os.WriteFile(ruleFile, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wsProbe, err := Stage(context.Background(), StageRequest{
		Mode:    ModeBAR,
		Task:    "task\n",
		Rules:   []string{ruleFile},
		Targets: []string{targetFile},
	})
	if err != nil {
		t.Fatalf("Stage probe: %v", err)
	}
	var baseTaskRulesBytes int64
	for _, sf := range wsProbe.Manifest.StagedFiles {
		if sf.Role == RoleTask || sf.Role == RoleRules {
			data, err := os.ReadFile(filepath.Join(wsProbe.Dir, filepath.FromSlash(sf.RelPath)))
			if err != nil {
				t.Fatal(err)
			}
			baseTaskRulesBytes += int64(len(formatInlineSection(sf, data)))
		}
	}
	_ = wsProbe.Close()

	// Add extra bytes to rules.md so taskInline + rulesInline + overhead == maxInline exactly.
	extraRuleBytes := maxInline - overhead - baseTaskRulesBytes
	if extraRuleBytes <= 0 {
		t.Fatalf("unexpected non-positive extraRuleBytes=%d", extraRuleBytes)
	}
	if err := os.WriteFile(ruleFile, append(bytes.Repeat([]byte("r"), int(extraRuleBytes)), '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := Stage(context.Background(), StageRequest{
		Mode:    ModeBAR,
		Task:    "task\n",
		Rules:   []string{ruleFile},
		Targets: []string{targetFile},
	})
	if err != nil {
		t.Fatalf("Stage exact: %v", err)
	}
	defer func() { _ = ws.Close() }()

	maxLedgerText := strings.Repeat("L", int(MaxSections*MaxLedgerBytesPerSection))
	pack, err := BuildSynthesisInlinePack(ws, maxLedgerText, maxInline)
	if err != nil {
		t.Fatalf("max-size K=24 synthesis pack should fit at exact WorstCaseSynthesisOverheadBytes boundary, got %v", err)
	}
	if int64(len(pack)) > maxInline {
		t.Fatalf("pack length %d > maxInline %d", len(pack), maxInline)
	}
	// +1 byte over boundary MUST fail closed.
	if _, err := BuildSynthesisInlinePack(ws, maxLedgerText+"!", maxInline); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation at +1 byte over boundary, got %v", err)
	}
}

func TestCapsTargetMaxFileBytes(t *testing.T) {
	dir := t.TempDir()
	bigTarget := filepath.Join(dir, "big.md")
	// 600 KiB > default 512 KiB MaxFileBytes
	if err := os.WriteFile(bigTarget, bytes.Repeat([]byte("a"), 600<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	bigRule := filepath.Join(dir, "big_rule.md")
	if err := os.WriteFile(bigRule, bytes.Repeat([]byte("r"), 600<<10), 0o600); err != nil {
		t.Fatal(err)
	}

	// Default caps reject 600 KiB target.
	if _, err := Stage(context.Background(), StageRequest{
		Mode:    ModeBAR,
		Targets: []string{bigTarget},
	}); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("default caps should reject 600 KiB target, got %v", err)
	}

	// Negative TargetMaxFileBytes rejected.
	if _, err := Stage(context.Background(), StageRequest{
		Mode:    ModeBAR,
		Targets: []string{bigTarget},
		Caps:    Caps{TargetMaxFileBytes: -1},
	}); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("negative TargetMaxFileBytes should be rejected, got %v", err)
	}

	// Raised TargetMaxFileBytes accepts 600 KiB target...
	ws, err := Stage(context.Background(), StageRequest{
		Mode:    ModeBAR,
		Targets: []string{bigTarget},
		Caps:    Caps{TargetMaxFileBytes: MaxManuscriptBytes},
	})
	if err != nil {
		t.Fatalf("raised TargetMaxFileBytes should accept 600 KiB target, got %v", err)
	}
	_ = ws.Close()

	// ...but rules STILL obey MaxFileBytes (512 KiB)!
	if _, err := Stage(context.Background(), StageRequest{
		Mode:    ModeBAR,
		Targets: []string{bigTarget},
		Rules:   []string{bigRule},
		Caps:    Caps{TargetMaxFileBytes: MaxManuscriptBytes},
	}); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("rules > MaxFileBytes should still be rejected even with raised TargetMaxFileBytes, got %v", err)
	}
}

func TestSplitCopySections_SanitizesControlAndBidiRunesInLabel(t *testing.T) {
	// Include ANSI ESC (\x1b), BEL (\x07), and Unicode RLO (\u202e) bidi control in heading.
	content := "# Chapter 1 \x1b[31m\x07\u202eEvil\tHeading\nSome prose text.\n"
	sections, _, err := SplitCopySections([]SectionInput{{RelPath: "novel.md", Content: []byte(content)}}, DefaultCaps().MaxInlineBytes, 0)
	if err != nil {
		t.Fatalf("SplitCopySections: %v", err)
	}
	if len(sections) != 1 {
		t.Fatalf("expected 1 section, got %d", len(sections))
	}
	lbl := sections[0].Label
	if strings.ContainsAny(lbl, "\x1b\x07\u202e\t\r\n") {
		t.Fatalf("CopySection.Label retained control or bidi runes: %q", lbl)
	}
	if !strings.Contains(lbl, "Chapter 1") || !strings.Contains(lbl, "Evil Heading") {
		t.Fatalf("CopySection.Label lost clean heading text: %q", lbl)
	}
}
