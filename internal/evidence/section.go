package evidence

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pruuk/council_of_skeptics/internal/procutil"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// Single-source M16 sectioned-orchestration constants shared across evidence,
// estimator, service, and review.
const (
	MaxManuscriptBytes          int64 = 4 << 20   // 4 MiB total copy target bytes
	MaxSections                       = 24        // hard upper section count
	DefaultSectionMaxBytes      int64 = 128 << 10 // 128 KiB default target section size
	MinAvailableSectionBudget   int64 = 16 << 10  // 16 KiB minimum remaining inline budget
	MinSectionBytes             int64 = 4 << 10   // 4 KiB lower bound for explicit section_bytes
	MaxSectionBytesOverride     int64 = 384 << 10 // 384 KiB upper bound for explicit section_bytes
	MaxLedgerBytesPerSection    int64 = 4 << 10   // 4 KiB per section ledger
	Stage34FindingsReserveBytes int64 = 64 << 10  // 64 KiB reserved for indexed findings in Stage 3/4
	MaxFindingsBytesPerUnit     int64 = 16 << 10  // 16 KiB per Stage 2A unit
	MaxSectionedInvocations           = 160       // hard upper bound on Stage 2A+2B logical calls
	MaxSectionedInputBytes      int64 = 40 << 20  // 40 MiB total planned input bytes across Stage 2A+2B
)

const (
	sectionHeaderSlack     int64 = 128
	synthesisLedgerRelPath       = "sections/ledgers.txt"
	maxSectionLabelRunes         = 80
)

var (
	utf8BOM = []byte{0xEF, 0xBB, 0xBF}

	reATXHeading     = regexp.MustCompile(`^#{1,3}\s+`)
	rePlainChapter   = regexp.MustCompile(`^(?i)(chapter|part|book|act)\s+([0-9]+|[ivxlcdm]+|one|two|three|four|five|six|seven|eight|nine|ten)\b.*$`)
	rePlainProEpi    = regexp.MustCompile(`^(?i)(prologue|epilogue)\b\s*[:\-—]?.*$`)
	reSceneBreakLine = regexp.MustCompile(`^\s*(\*\s*\*\s*\*|-{3,}|_{3,})\s*$`)
)

// SectionInput is a single ordered, redacted copy target file passed to SplitCopySections.
type SectionInput struct {
	RelPath string
	Content []byte
}

// SectionSlice represents a contiguous line range from one source file inside a CopySection.
type SectionSlice struct {
	RelPath   string
	StartLine int
	EndLine   int
	ByteCount int64
	Content   []byte
}

// CopySection is one deterministically packed manuscript section (S1..SK).
type CopySection struct {
	Index                 int
	ID                    string
	Label                 string
	StagedRelPath         string
	Slices                []SectionSlice
	TotalBytes            int64
	SerializedInlineBytes int64
}

// SectionAssignment records which sections a charter covers in a SectionedPlan.
type SectionAssignment struct {
	CharterID                     string
	SectionIDs                    []string
	IncludesCrossSectionSynthesis bool
}

// SectionedPlan is the single deterministic work-breakdown plan shared between
// Estimate and Review without creating a review -> estimator import.
type SectionedPlan struct {
	Sections               []CopySection
	SectionMaxBytes        int64
	TotalManuscriptBytes   int64
	Assignments            []SectionAssignment
	SynthesisCharters      []string
	TotalStage2Invocations int
	WorstCaseAttempts      int
	TotalPlannedInputBytes int64
	Guidance               string
}

// ValidateSectionMaxBytes validates an optional section_bytes override.
// Zero selects default auto-scaling; non-zero values must lie in
// [MinSectionBytes, MaxSectionBytesOverride].
func ValidateSectionMaxBytes(sectionBytes int64) error {
	if sectionBytes == 0 {
		return nil
	}
	if sectionBytes < 0 || sectionBytes < MinSectionBytes || sectionBytes > MaxSectionBytesOverride {
		return fmt.Errorf(
			"%w: section_bytes %d must be 0 (default) or between %d and %d bytes",
			secerr.ErrValidation, sectionBytes, MinSectionBytes, MaxSectionBytesOverride,
		)
	}
	return nil
}

// ComputeEffectiveSectionMaxBytes computes the initial target per-section inline
// byte budget given total manuscript bytes, remaining inline budget per section,
// and optional caller-requested section_bytes.
func ComputeEffectiveSectionMaxBytes(totalBytes, availablePerSection, requestedSectionBytes int64) (int64, error) {
	if availablePerSection < MinAvailableSectionBudget {
		return 0, fmt.Errorf(
			"%w: available per-section inline budget %d bytes is below minimum %d bytes",
			secerr.ErrValidation, availablePerSection, MinAvailableSectionBudget,
		)
	}
	if err := ValidateSectionMaxBytes(requestedSectionBytes); err != nil {
		return 0, err
	}
	if requestedSectionBytes > 0 {
		if requestedSectionBytes < availablePerSection {
			return requestedSectionBytes, nil
		}
		return availablePerSection, nil
	}
	eff := DefaultSectionMaxBytes
	if totalBytes > 0 {
		ceilPerSection := (totalBytes + MaxSections - 1) / MaxSections
		autoTarget := ceilPerSection + sectionHeaderSlack
		if autoTarget > eff {
			eff = autoTarget
		}
	}
	if eff > availablePerSection {
		eff = availablePerSection
	}
	return eff, nil
}

func sectionRelPath(index int) string {
	return fmt.Sprintf("sections/S%02d.txt", index)
}

func sectionHeaderBytes(index int) int64 {
	// formatInlineSection(sf, []byte("\n")) returns header + "\n" (no extra trailing newline).
	sf := StagedFile{RelPath: sectionRelPath(index), Role: RoleSection}
	return int64(len(formatInlineSection(sf, []byte("\n"))) - 1)
}

func sectionSerializedBytes(index int, dataBytes int64, endsWithNewline bool) int64 {
	n := sectionHeaderBytes(index) + dataBytes
	if dataBytes == 0 || !endsWithNewline {
		n++
	}
	return n
}

type rawLine struct {
	num     int
	raw     []byte
	trimmed string // raw with trailing \r\n or \n stripped (used ONLY for boundary matching)
}

func splitRawLines(content []byte) []rawLine {
	if len(content) == 0 {
		return nil
	}
	var lines []rawLine
	start := 0
	lineNum := 1
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			raw := content[start : i+1]
			trimmed := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
			lines = append(lines, rawLine{num: lineNum, raw: raw, trimmed: trimmed})
			start = i + 1
			lineNum++
		}
	}
	if start < len(content) {
		raw := content[start:]
		trimmed := strings.TrimSuffix(string(raw), "\r")
		lines = append(lines, rawLine{num: lineNum, raw: raw, trimmed: trimmed})
	}
	return lines
}

func parseFenceOpener(line string) (byte, int, bool) {
	// Up to 3 leading spaces per CommonMark.
	spaces := 0
	for spaces < len(line) && spaces < 3 && line[spaces] == ' ' {
		spaces++
	}
	rest := line[spaces:]
	if len(rest) < 3 {
		return 0, 0, false
	}
	ch := rest[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	count := 0
	for count < len(rest) && rest[count] == ch {
		count++
	}
	if count < 3 {
		return 0, 0, false
	}
	info := rest[count:]
	// CommonMark: backtick info strings cannot contain backticks.
	if ch == '`' && strings.IndexByte(info, '`') >= 0 {
		return 0, 0, false
	}
	return ch, count, true
}

func isFenceCloser(line string, fenceChar byte, minLen int) bool {
	spaces := 0
	for spaces < len(line) && spaces < 3 && line[spaces] == ' ' {
		spaces++
	}
	rest := line[spaces:]
	if len(rest) < minLen {
		return false
	}
	count := 0
	for count < len(rest) && rest[count] == fenceChar {
		count++
	}
	if count < minLen {
		return false
	}
	for i := count; i < len(rest); i++ {
		if rest[i] != ' ' && rest[i] != '\t' {
			return false
		}
	}
	return true
}

// computeFencedLines marks lines inside properly closed ``` or ~~~ fenced code
// blocks. An unclosed lone fence without a matching closing fence later in the
// file is NOT treated as an open fence, so subsequent headings still split
// deterministically.
func computeFencedLines(lines []rawLine) []bool {
	inFence := make([]bool, len(lines))
	noCloseFrom := map[byte]int{}
	for i := 0; i < len(lines); i++ {
		ch, n, ok := parseFenceOpener(lines[i].trimmed)
		if !ok {
			continue
		}
		if idx, failed := noCloseFrom[ch]; failed && i >= idx && n >= 3 {
			continue
		}
		closeIdx := -1
		for j := i + 1; j < len(lines); j++ {
			if isFenceCloser(lines[j].trimmed, ch, n) {
				closeIdx = j
				break
			}
		}
		if closeIdx >= 0 {
			for k := i; k <= closeIdx; k++ {
				inFence[k] = true
			}
			i = closeIdx
		} else if n == 3 {
			noCloseFrom[ch] = i
		}
	}
	return inFence
}

func isHeadingLine(trimmed string) bool {
	if reATXHeading.MatchString(trimmed) {
		return true
	}
	if rePlainChapter.MatchString(trimmed) {
		return true
	}
	if rePlainProEpi.MatchString(trimmed) {
		return true
	}
	return false
}

func isSceneBreakLine(trimmed string) bool {
	return reSceneBreakLine.MatchString(trimmed)
}

type splitUnit struct {
	relPath   string
	startLine int
	endLine   int
	content   []byte
	heading   string
}

func linesToUnit(relPath string, lines []rawLine, heading string) splitUnit {
	var total int
	for _, l := range lines {
		total += len(l.raw)
	}
	buf := make([]byte, 0, total)
	for _, l := range lines {
		buf = append(buf, l.raw...)
	}
	return splitUnit{
		relPath:   relPath,
		startLine: lines[0].num,
		endLine:   lines[len(lines)-1].num,
		content:   buf,
		heading:   heading,
	}
}

func unitFitsSection(content []byte, sectionMaxBytes int64) bool {
	endsNL := len(content) > 0 && content[len(content)-1] == '\n'
	return sectionSerializedBytes(1, int64(len(content)), endsNL) <= sectionMaxBytes
}

func splitOversizedLineByRunes(relPath string, l rawLine, sectionMaxBytes int64) []splitUnit {
	raw := l.raw
	// Reserve header + 1 byte for potential trailing newline added by formatInlineSection.
	maxChunk := sectionMaxBytes - sectionHeaderBytes(1) - 1
	if maxChunk < utf8.UTFMax {
		maxChunk = utf8.UTFMax
	}
	var out []splitUnit
	for len(raw) > 0 {
		if unitFitsSection(raw, sectionMaxBytes) {
			chunk := make([]byte, len(raw))
			copy(chunk, raw)
			out = append(out, splitUnit{
				relPath:   relPath,
				startLine: l.num,
				endLine:   l.num,
				content:   chunk,
			})
			break
		}
		limit := int(maxChunk)
		if limit > len(raw) {
			limit = len(raw)
		}
		origLimit := limit
		for limit > 0 && limit < len(raw) && !utf8.RuneStart(raw[limit]) && (origLimit-limit) < utf8.UTFMax {
			limit--
		}
		if limit == 0 {
			limit = origLimit
		}
		chunk := make([]byte, limit)
		copy(chunk, raw[:limit])
		out = append(out, splitUnit{
			relPath:   relPath,
			startLine: l.num,
			endLine:   l.num,
			content:   chunk,
		})
		raw = raw[limit:]
	}
	return out
}

func splitByLinesOrRunes(relPath string, lines []rawLine, sectionMaxBytes int64) []splitUnit {
	var out []splitUnit
	var cur []rawLine
	var curBytes int64

	flush := func() {
		if len(cur) == 0 {
			return
		}
		out = append(out, linesToUnit(relPath, cur, ""))
		cur = nil
		curBytes = 0
	}

	for _, l := range lines {
		if !unitFitsSection(l.raw, sectionMaxBytes) {
			flush()
			out = append(out, splitOversizedLineByRunes(relPath, l, sectionMaxBytes)...)
			continue
		}
		candBytes := curBytes + int64(len(l.raw))
		endsNL := len(l.raw) > 0 && l.raw[len(l.raw)-1] == '\n'
		if len(cur) > 0 && sectionSerializedBytes(1, candBytes, endsNL) > sectionMaxBytes {
			flush()
		}
		cur = append(cur, l)
		curBytes += int64(len(l.raw))
	}
	flush()
	return out
}

func splitByParagraphs(relPath string, lines []rawLine, sectionMaxBytes int64) []splitUnit {
	// Group lines into paragraphs: consecutive non-blank lines plus their trailing blank line(s).
	var paras [][]rawLine
	i := 0
	for i < len(lines) {
		start := i
		for i < len(lines) && strings.TrimSpace(lines[i].trimmed) != "" {
			i++
		}
		for i < len(lines) && strings.TrimSpace(lines[i].trimmed) == "" {
			i++
		}
		paras = append(paras, lines[start:i])
	}

	var out []splitUnit
	for _, p := range paras {
		u := linesToUnit(relPath, p, "")
		if unitFitsSection(u.content, sectionMaxBytes) {
			out = append(out, u)
		} else {
			out = append(out, splitByLinesOrRunes(relPath, p, sectionMaxBytes)...)
		}
	}
	return out
}

func splitBySceneBreaks(relPath string, lines []rawLine, inFence []bool, sectionMaxBytes int64) []splitUnit {
	var scenes [][]rawLine
	start := 0
	for i := 1; i < len(lines); i++ {
		if !inFence[i] && isSceneBreakLine(lines[i].trimmed) {
			scenes = append(scenes, lines[start:i])
			start = i
		}
	}
	scenes = append(scenes, lines[start:])

	var out []splitUnit
	for _, sc := range scenes {
		u := linesToUnit(relPath, sc, "")
		if unitFitsSection(u.content, sectionMaxBytes) {
			out = append(out, u)
		} else {
			out = append(out, splitByParagraphs(relPath, sc, sectionMaxBytes)...)
		}
	}
	return out
}

func splitFileIntoUnits(relPath string, content []byte, sectionMaxBytes int64) []splitUnit {
	lines := splitRawLines(content)
	if len(lines) == 0 {
		return nil
	}
	inFence := computeFencedLines(lines)

	// Step 1: split on natural chapter/heading boundaries outside fenced code blocks.
	type headingSpan struct {
		start   int
		end     int
		heading string
	}
	var spans []headingSpan
	spanStart := 0
	spanHeading := ""
	if !inFence[0] && isHeadingLine(lines[0].trimmed) {
		spanHeading = strings.TrimSpace(lines[0].trimmed)
	}
	for i := 1; i < len(lines); i++ {
		if !inFence[i] && isHeadingLine(lines[i].trimmed) {
			spans = append(spans, headingSpan{start: spanStart, end: i, heading: spanHeading})
			spanStart = i
			spanHeading = strings.TrimSpace(lines[i].trimmed)
		}
	}
	spans = append(spans, headingSpan{start: spanStart, end: len(lines), heading: spanHeading})

	var out []splitUnit
	for _, sp := range spans {
		spLines := lines[sp.start:sp.end]
		u := linesToUnit(relPath, spLines, sp.heading)
		if unitFitsSection(u.content, sectionMaxBytes) {
			out = append(out, u)
			continue
		}
		subUnits := splitBySceneBreaks(relPath, spLines, inFence[sp.start:sp.end], sectionMaxBytes)
		if len(subUnits) > 0 && sp.heading != "" && subUnits[0].heading == "" {
			subUnits[0].heading = sp.heading
		}
		out = append(out, subUnits...)
	}
	return out
}

func sanitizeSectionLabel(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		if unicode.Is(unicode.Bidi_Control, r) {
			continue
		}
		if unicode.IsControl(r) {
			if r == '\t' || r == '\n' || r == '\r' {
				if !lastSpace && b.Len() > 0 {
					b.WriteByte(' ')
					lastSpace = true
				}
			}
			continue
		}
		if unicode.IsSpace(r) {
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}
	return strings.TrimSpace(b.String())
}

func buildSectionLabel(slices []SectionSlice, firstHeading string) string {
	if firstHeading != "" {
		clean := sanitizeSectionLabel(strings.TrimLeft(firstHeading, "#"))
		if clean != "" {
			if utf8.RuneCountInString(clean) > maxSectionLabelRunes {
				runes := []rune(clean)
				clean = string(runes[:maxSectionLabelRunes-3]) + "..."
			}
			return clean
		}
	}
	if len(slices) == 0 {
		return "empty"
	}
	first := slices[0]
	last := slices[len(slices)-1]
	if first.RelPath == last.RelPath {
		return fmt.Sprintf("%s:%d-%d", first.RelPath, first.StartLine, last.EndLine)
	}
	return fmt.Sprintf("%s..%s", first.RelPath, last.RelPath)
}

func packUnitsIntoSections(inputs []SectionInput, sectionMaxBytes int64) []CopySection {
	var allUnits []splitUnit
	for _, in := range inputs {
		allUnits = append(allUnits, splitFileIntoUnits(in.RelPath, in.Content, sectionMaxBytes)...)
	}
	if len(allUnits) == 0 {
		return nil
	}

	var sections []CopySection
	var curSlices []SectionSlice
	var curTotalBytes int64
	var curHeading string
	var curEndsNL bool

	finalize := func() {
		if len(curSlices) == 0 {
			return
		}
		idx := len(sections) + 1
		sections = append(sections, CopySection{
			Index:                 idx,
			ID:                    fmt.Sprintf("S%d", idx),
			Label:                 buildSectionLabel(curSlices, curHeading),
			Slices:                curSlices,
			TotalBytes:            curTotalBytes,
			SerializedInlineBytes: sectionSerializedBytes(idx, curTotalBytes, curEndsNL),
		})
		curSlices = nil
		curTotalBytes = 0
		curHeading = ""
		curEndsNL = false
	}

	for _, u := range allUnits {
		nextIdx := len(sections) + 1
		uEndsNL := len(u.content) > 0 && u.content[len(u.content)-1] == '\n'
		candBytes := curTotalBytes + int64(len(u.content))
		candSerialized := sectionSerializedBytes(nextIdx, candBytes, uEndsNL)

		if len(curSlices) > 0 && candSerialized > sectionMaxBytes {
			finalize()
		}

		if curHeading == "" && u.heading != "" {
			curHeading = u.heading
		}
		if len(curSlices) > 0 && curSlices[len(curSlices)-1].RelPath == u.relPath {
			last := &curSlices[len(curSlices)-1]
			last.EndLine = u.endLine
			last.Content = append(last.Content, u.content...)
			last.ByteCount = int64(len(last.Content))
		} else {
			buf := make([]byte, len(u.content))
			copy(buf, u.content)
			curSlices = append(curSlices, SectionSlice{
				RelPath:   u.relPath,
				StartLine: u.startLine,
				EndLine:   u.endLine,
				ByteCount: int64(len(buf)),
				Content:   buf,
			})
		}
		curTotalBytes += int64(len(u.content))
		curEndsNL = uEndsNL
	}
	finalize()
	return sections
}

// SplitCopySections deterministically splits redacted copy target files into
// bounded CopySections (S1..SK), preserving exact BOM-stripped bytes (including
// CR bytes) and accounting for per-section formatInlineSection header overhead.
func SplitCopySections(inputs []SectionInput, availablePerSection, requestedSectionBytes int64) ([]CopySection, int64, error) {
	cleaned := make([]SectionInput, 0, len(inputs))
	var totalBytes int64
	for _, in := range inputs {
		stripped := bytes.TrimPrefix(in.Content, utf8BOM)
		cleaned = append(cleaned, SectionInput{
			RelPath: in.RelPath,
			Content: stripped,
		})
		totalBytes += int64(len(stripped))
	}

	if totalBytes > MaxManuscriptBytes {
		return nil, 0, fmt.Errorf(
			"%w: total manuscript size %d bytes exceeds max_manuscript_bytes (%d bytes)",
			secerr.ErrValidation, totalBytes, MaxManuscriptBytes,
		)
	}

	sectionMaxBytes, err := ComputeEffectiveSectionMaxBytes(totalBytes, availablePerSection, requestedSectionBytes)
	if err != nil {
		return nil, 0, err
	}
	if totalBytes == 0 {
		return nil, sectionMaxBytes, nil
	}

	sections := packUnitsIntoSections(cleaned, sectionMaxBytes)
	if len(sections) <= MaxSections {
		return sections, sectionMaxBytes, nil
	}

	if requestedSectionBytes > 0 {
		return nil, 0, fmt.Errorf(
			"%w: manuscript splits into %d sections at section_bytes=%d, exceeding max_sections (%d)",
			secerr.ErrValidation, len(sections), sectionMaxBytes, MaxSections,
		)
	}

	// Default auto-scale: deterministically step sectionMaxBytes upward up to
	// availablePerSection until K <= MaxSections.
	for len(sections) > MaxSections && sectionMaxBytes < availablePerSection {
		next := (sectionMaxBytes*5 + 3) / 4 // ceil(sectionMaxBytes * 1.25)
		if next <= sectionMaxBytes {
			next = sectionMaxBytes + 1
		}
		if next > availablePerSection {
			next = availablePerSection
		}
		sectionMaxBytes = next
		sections = packUnitsIntoSections(cleaned, sectionMaxBytes)
	}

	if len(sections) > MaxSections {
		return nil, 0, fmt.Errorf(
			"%w: manuscript splits into %d sections even at max available section budget (%d bytes), exceeding max_sections (%d)",
			secerr.ErrValidation, len(sections), availablePerSection, MaxSections,
		)
	}

	return sections, sectionMaxBytes, nil
}

// StageSections writes each CopySection to sections/S01.txt..sections/SNN.txt
// inside ws.Dir, records RoleSection entries in ws.Manifest.StagedFiles, and
// returns copies with StagedRelPath populated.
func StageSections(ws *StagedWorkspace, sections []CopySection) ([]CopySection, error) {
	if ws == nil || ws.Dir == "" {
		return nil, fmt.Errorf("%w: workspace is not initialized", secerr.ErrValidation)
	}
	cred, err := procutil.ReviewerCredentialFromEnv()
	if err != nil {
		return nil, err
	}

	// Temporarily restore write access to ws.Dir (and any existing sections dir)
	// so staging works on read-only locked workspaces on both Unix and Windows.
	if err := os.Chmod(ws.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("make staged workspace writable for sections: %w", err)
	}
	sectionsDir := filepath.Join(ws.Dir, "sections")
	if _, statErr := os.Stat(sectionsDir); statErr == nil {
		if err := makeWritableForCleanup(sectionsDir); err != nil {
			return nil, fmt.Errorf("make sections directory writable: %w", err)
		}
	}
	if err := os.MkdirAll(sectionsDir, 0o700); err != nil {
		_ = lockDownWorkspace(ws.Dir, cred)
		return nil, fmt.Errorf("create sections directory: %w", err)
	}

	out := make([]CopySection, len(sections))
	for i, sec := range sections {
		idx := sec.Index
		if idx <= 0 {
			idx = i + 1
		}
		relPath := sectionRelPath(idx)
		var data []byte
		if sec.TotalBytes > 0 {
			data = make([]byte, 0, sec.TotalBytes)
		}
		for _, sl := range sec.Slices {
			data = append(data, sl.Content...)
		}
		destPath := filepath.Join(ws.Dir, filepath.FromSlash(relPath))
		if err := os.WriteFile(destPath, data, 0o600); err != nil {
			_ = lockDownWorkspace(ws.Dir, cred)
			return nil, fmt.Errorf("write staged section %q: %w", relPath, err)
		}
		ws.Manifest.StagedFiles = append(ws.Manifest.StagedFiles, StagedFile{
			RelPath: relPath,
			Role:    RoleSection,
			Bytes:   int64(len(data)),
		})
		ws.Manifest.TotalBytes += int64(len(data))

		secCopy := sec
		secCopy.Index = idx
		if secCopy.ID == "" {
			secCopy.ID = fmt.Sprintf("S%d", idx)
		}
		secCopy.StagedRelPath = relPath
		out[i] = secCopy
	}

	if err := lockDownWorkspace(ws.Dir, cred); err != nil {
		return nil, fmt.Errorf("re-lock staged workspace after sections: %w", err)
	}
	return out, nil
}

func appendTaskAndRulesInline(ws *StagedWorkspace, body *strings.Builder) error {
	for _, sf := range ws.Manifest.StagedFiles {
		if sf.Role != RoleTask && sf.Role != RoleRules {
			continue
		}
		fullPath := filepath.Join(ws.Dir, filepath.FromSlash(sf.RelPath))
		data, err := os.ReadFile(fullPath)
		if err != nil {
			return fmt.Errorf("read staged file %q: %w", sf.RelPath, err)
		}
		body.WriteString(formatInlineSection(sf, data))
	}
	return nil
}

// MeasureTaskAndRulesInlineBytes returns the exact serialized inline byte sizes
// of framing overhead, staged RoleTask files, and staged RoleRules files using
// the same inlineFramingOverhead() and formatInlineSection() math as
// CheckPrimaryInlineBudget and BuildSectionInlinePack.
func (w *StagedWorkspace) MeasureTaskAndRulesInlineBytes() (framingBytes, taskBytes, rulesBytes int64, err error) {
	if w == nil || w.Dir == "" {
		return 0, 0, 0, fmt.Errorf("%w: workspace is not initialized", secerr.ErrValidation)
	}
	framingBytes = inlineFramingOverhead()
	for _, sf := range w.Manifest.StagedFiles {
		if sf.Role != RoleTask && sf.Role != RoleRules {
			continue
		}
		fullPath := filepath.Join(w.Dir, filepath.FromSlash(sf.RelPath))
		data, readErr := os.ReadFile(fullPath)
		if readErr != nil {
			return 0, 0, 0, fmt.Errorf("read staged file %q: %w", sf.RelPath, readErr)
		}
		n := int64(len(formatInlineSection(sf, data)))
		if sf.Role == RoleTask {
			taskBytes += n
		} else {
			rulesBytes += n
		}
	}
	return framingBytes, taskBytes, rulesBytes, nil
}

// BuildSectionInlinePack builds a nonce-delimited inline pack containing ONLY
// task + rules + the single CopySection, failing closed with secerr.ErrValidation
// if the total exceeds maxBytes.
func BuildSectionInlinePack(ws *StagedWorkspace, section CopySection, maxBytes int64) (string, error) {
	resolvedMax, err := ws.resolveMaxInlineBytes(maxBytes)
	if err != nil {
		return "", err
	}
	nonce, err := generateNonce128()
	if err != nil {
		return "", fmt.Errorf("generate section inline pack nonce: %w", err)
	}
	header, footer := buildInlineFraming(nonce)
	baseOverhead := int64(len(header) + len(footer))
	if baseOverhead > resolvedMax {
		return "", fmt.Errorf("%w: inline budget %d bytes is smaller than framing overhead (%d bytes)", secerr.ErrValidation, resolvedMax, baseOverhead)
	}

	var body strings.Builder
	if err := appendTaskAndRulesInline(ws, &body); err != nil {
		return "", err
	}

	var (
		relPath string
		secData []byte
	)
	if section.StagedRelPath != "" {
		relPath = section.StagedRelPath
		secData, err = os.ReadFile(filepath.Join(ws.Dir, filepath.FromSlash(relPath)))
		if err != nil {
			return "", fmt.Errorf("read staged section %q: %w", relPath, err)
		}
	} else {
		idx := section.Index
		if idx <= 0 {
			idx = 1
		}
		relPath = sectionRelPath(idx)
		for _, sl := range section.Slices {
			secData = append(secData, sl.Content...)
		}
	}
	body.WriteString(formatInlineSection(StagedFile{RelPath: relPath, Role: RoleSection}, secData))

	total := baseOverhead + int64(body.Len())
	if total > resolvedMax {
		return "", fmt.Errorf(
			"%w: section inline pack for %s (%d bytes) exceeds inline budget of %d bytes",
			secerr.ErrValidation, relPath, total, resolvedMax,
		)
	}
	return header + body.String() + footer, nil
}

// BuildSynthesisInlinePack builds a nonce-delimited inline pack containing ONLY
// task + rules + ledgerText wrapped inside <<<UNTRUSTED_EVIDENCE_<nonce>>>
// delimiters, failing closed with secerr.ErrValidation if the total exceeds maxBytes.
func BuildSynthesisInlinePack(ws *StagedWorkspace, ledgerText string, maxBytes int64) (string, error) {
	resolvedMax, err := ws.resolveMaxInlineBytes(maxBytes)
	if err != nil {
		return "", err
	}
	nonce, err := generateNonce128()
	if err != nil {
		return "", fmt.Errorf("generate synthesis inline pack nonce: %w", err)
	}
	header, footer := buildInlineFraming(nonce)
	baseOverhead := int64(len(header) + len(footer))
	if baseOverhead > resolvedMax {
		return "", fmt.Errorf("%w: inline budget %d bytes is smaller than framing overhead (%d bytes)", secerr.ErrValidation, resolvedMax, baseOverhead)
	}

	var body strings.Builder
	if err := appendTaskAndRulesInline(ws, &body); err != nil {
		return "", err
	}
	body.WriteString(formatInlineSection(StagedFile{RelPath: synthesisLedgerRelPath, Role: RoleSection}, []byte(ledgerText)))

	total := baseOverhead + int64(body.Len())
	if total > resolvedMax {
		return "", fmt.Errorf(
			"%w: synthesis inline pack (%d bytes) exceeds inline budget of %d bytes",
			secerr.ErrValidation, total, resolvedMax,
		)
	}
	return header + body.String() + footer, nil
}

// WorstCaseSynthesisOverheadBytes returns the exact worst-case byte overhead
// for Stage 2B/3/4 synthesis/adjudication inline packs (untrusted framing +
// ledger section header/newline + k*maxLedgerBytes + findingsReserve), sharing
// inlineFramingOverhead() so estimator admission and evidence packing agree
// byte-for-byte.
func WorstCaseSynthesisOverheadBytes(k int, maxLedgerBytes, findingsReserve int64) int64 {
	if k < 0 {
		k = 0
	}
	if maxLedgerBytes < 0 {
		maxLedgerBytes = 0
	}
	if findingsReserve < 0 {
		findingsReserve = 0
	}
	ledgerSectionOverhead := int64(len(formatInlineSection(StagedFile{
		RelPath: synthesisLedgerRelPath,
		Role:    RoleSection,
	}, nil)))
	return inlineFramingOverhead() + ledgerSectionOverhead + int64(k)*maxLedgerBytes + findingsReserve
}
