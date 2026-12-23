package review

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
)

const (
	ledgerCharterContinuityCanon    = "copy-continuity-canon"
	ledgerCharterNarrativeCoherence = "copy-narrative-coherence"
	emDashInventoryCharterID        = "copy-ai-tells"

	maxLedgerCharacters     = 12
	maxLedgerObjects        = 12
	maxLedgerLocations      = 8
	maxLedgerTimelineEvents = 8
	maxLedgerPlotThreads    = 8
	maxLedgerItemRunes      = 120

	minGroundingQuoteRunes = 8
)

var (
	stage2SectionLedgerSchemaMinified json.RawMessage

	reLeadingSectionTag = regexp.MustCompile(`(?i)^\s*\[(?:S\d+(?:\s*(?:vs|[-–,/&])\s*S\d+)*|Cross-Section)\]\s*`)
	reSingleSectionTag  = regexp.MustCompile(`(?i)^\s*\[\s*(S\d+)\s*\]`)
	reStage2BPairTag    = regexp.MustCompile(`(?i)^\s*\[\s*S(\d+)\s+vs\s+S(\d+)\s*\]\s*`)
	reCrossSectionTag   = regexp.MustCompile(`(?i)^\s*\[\s*Cross-Section\s*\]\s*`)

	reQuotedStraight = regexp.MustCompile(`"([^"\r\n]+)"`)
	reQuotedCurly    = regexp.MustCompile(`“([^”\r\n]+)”`)
	reRewritePrefix  = regexp.MustCompile(`(?i)\b(?:rewrite(?:\s+(?:as|to))?|instead(?:\s+(?:write|use|try))?|replace\s+with|suggest(?:ed|ing|s)?(?:\s+(?:changing\s+to|rewriting\s+as))?)\s*[:\-–—]?\s*$`)

	reEmDashCountBefore = regexp.MustCompile(`(?i)\b(\d+)\s+(?:prose\s+)?em[\s-]?dash(?:es)?\b`)
	reEmDashCountAfter  = regexp.MustCompile(`(?i)\bem[\s-]?dash(?:es)?\s*(?:count|total)?\s*[:=]\s*(\d+)\b`)
	reTotalCountClaim   = regexp.MustCompile(`(?i)\btotal\s*[:=]\s*(\d+)\b`)
	reHorizontalRule    = regexp.MustCompile(`^\s*---+\s*$`)
	reWhitespaceRun     = regexp.MustCompile(`\s+`)
)

func init() {
	stage2SectionLedgerSchemaMinified = json.RawMessage(mustCompactSchema(rawStage2SectionLedgerSchema))
}

// SectionLedger is the bounded per-section continuity and entity ledger emitted
// by copy-continuity-canon and copy-narrative-coherence during Stage 2A.
type SectionLedger struct {
	SectionID      string   `json:"section_id"`
	Characters     []string `json:"characters"`
	Objects        []string `json:"objects"`
	Locations      []string `json:"locations"`
	TimelineEvents []string `json:"timeline_events"`
	PlotThreads    []string `json:"plot_threads"`
}

// Stage2SectionLedgerOutput extends Stage2Output with a required SectionLedger
// for Stage 2A ledger-producing copy charters.
type Stage2SectionLedgerOutput struct {
	NoFindings          bool          `json:"no_findings"`
	NoFindingsRationale string        `json:"no_findings_rationale"`
	Findings            []Finding     `json:"findings"`
	SectionLedger       SectionLedger `json:"section_ledger"`
}

// IsLedgerProducerCharter reports whether charterID emits a SectionLedger in
// Stage 2A and participates in Stage 2B cross-section synthesis.
func IsLedgerProducerCharter(charterID string) bool {
	return charterID == ledgerCharterContinuityCanon || charterID == ledgerCharterNarrativeCoherence
}

// Stage2SectionLedgerSchema returns the minified strict JSON Schema for Stage 2A
// ledger-producing charters.
func Stage2SectionLedgerSchema() json.RawMessage {
	out := make(json.RawMessage, len(stage2SectionLedgerSchemaMinified))
	copy(out, stage2SectionLedgerSchemaMinified)
	return out
}

const rawStage2SectionLedgerSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["no_findings", "no_findings_rationale", "findings", "section_ledger"],
  "properties": {
    "no_findings": {"type": "boolean"},
    "no_findings_rationale": {"type": "string"},
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": [
          "finding",
          "location",
          "severity",
          "category",
          "evidence",
          "failure_scenario",
          "impact",
          "recommendation",
          "confidence",
          "evidence_basis",
          "verification_hint"
        ],
        "properties": {
          "finding": {"type": "string", "minLength": 1},
          "location": {"type": "string", "minLength": 1},
          "severity": {"type": "string", "enum": ["critical", "high", "medium", "low"]},
          "category": {"type": "string", "minLength": 1},
          "evidence": {"type": "string", "minLength": 1},
          "failure_scenario": {"type": "string", "minLength": 1},
          "impact": {"type": "string", "minLength": 1},
          "recommendation": {"type": "string", "minLength": 1},
          "confidence": {"type": "string", "enum": ["high", "medium", "low"]},
          "evidence_basis": {"type": "string", "enum": ["verified_source", "target_text_only"]},
          "verification_hint": {"type": "string", "minLength": 1}
        }
      }
    },
    "section_ledger": {
      "type": "object",
      "additionalProperties": false,
      "required": ["section_id", "characters", "objects", "locations", "timeline_events", "plot_threads"],
      "properties": {
        "section_id": {"type": "string", "minLength": 1},
        "characters": {"type": "array", "maxItems": 12, "items": {"type": "string", "minLength": 1}},
        "objects": {"type": "array", "maxItems": 12, "items": {"type": "string", "minLength": 1}},
        "locations": {"type": "array", "maxItems": 8, "items": {"type": "string", "minLength": 1}},
        "timeline_events": {"type": "array", "maxItems": 8, "items": {"type": "string", "minLength": 1}},
        "plot_threads": {"type": "array", "maxItems": 8, "items": {"type": "string", "minLength": 1}}
      }
    }
  }
}`

// ValidateStage2SectionLedgerOutput validates raw JSON against Stage2SectionLedgerSchema,
// Stage 2 finding invariants, and SectionLedger bounds (matching expectedSectionID,
// item count caps 12/12/8/8/8, max 120 runes per item, non-empty trimmed entries).
func ValidateStage2SectionLedgerOutput(raw []byte, expectedSectionID string) (Stage2SectionLedgerOutput, error) {
	if err := provider.ValidateJSON(Stage2SectionLedgerSchema(), raw); err != nil {
		return Stage2SectionLedgerOutput{}, err
	}

	var out Stage2SectionLedgerOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return Stage2SectionLedgerOutput{}, semanticErr("stage2", "unmarshal validated section ledger JSON: %v", err)
	}

	s2 := Stage2Output{
		NoFindings:          out.NoFindings,
		NoFindingsRationale: out.NoFindingsRationale,
		Findings:            out.Findings,
	}
	if err := validateStage2Output("stage2", &s2); err != nil {
		return Stage2SectionLedgerOutput{}, err
	}

	gotID := strings.TrimSpace(out.SectionLedger.SectionID)
	if gotID != expectedSectionID {
		return Stage2SectionLedgerOutput{}, semanticErr(
			"stage2",
			"section_ledger.section_id %q does not match assigned section %q",
			out.SectionLedger.SectionID, expectedSectionID,
		)
	}
	out.SectionLedger.SectionID = expectedSectionID

	validateList := func(field string, items []string, maxItems int) ([]string, error) {
		if len(items) > maxItems {
			return nil, semanticErr("stage2", "section_ledger.%s has %d items, exceeding max %d", field, len(items), maxItems)
		}
		cleaned := make([]string, 0, len(items))
		for i, rawItem := range items {
			trimmed := strings.TrimSpace(rawItem)
			if trimmed == "" {
				return nil, semanticErr("stage2", "section_ledger.%s[%d] must not be blank", field, i)
			}
			if utf8.RuneCountInString(trimmed) > maxLedgerItemRunes {
				return nil, semanticErr("stage2", "section_ledger.%s[%d] exceeds %d rune limit", field, i, maxLedgerItemRunes)
			}
			cleaned = append(cleaned, trimmed)
		}
		return cleaned, nil
	}

	var err error
	if out.SectionLedger.Characters, err = validateList("characters", out.SectionLedger.Characters, maxLedgerCharacters); err != nil {
		return Stage2SectionLedgerOutput{}, err
	}
	if out.SectionLedger.Objects, err = validateList("objects", out.SectionLedger.Objects, maxLedgerObjects); err != nil {
		return Stage2SectionLedgerOutput{}, err
	}
	if out.SectionLedger.Locations, err = validateList("locations", out.SectionLedger.Locations, maxLedgerLocations); err != nil {
		return Stage2SectionLedgerOutput{}, err
	}
	if out.SectionLedger.TimelineEvents, err = validateList("timeline_events", out.SectionLedger.TimelineEvents, maxLedgerTimelineEvents); err != nil {
		return Stage2SectionLedgerOutput{}, err
	}
	if out.SectionLedger.PlotThreads, err = validateList("plot_threads", out.SectionLedger.PlotThreads, maxLedgerPlotThreads); err != nil {
		return Stage2SectionLedgerOutput{}, err
	}

	return out, nil
}

// MergeSectionLedgers deterministically merges per-charter SectionLedgers for a
// single section in canonical charter order (copy-continuity-canon, then
// copy-narrative-coherence, then any remaining charters alphabetically),
// deduplicates entries case-insensitively, and enforces maxBytes (defaulting to
// evidence.MaxLedgerBytesPerSection = 4 KiB) via deterministic priority-ordered
// truncation preserving plot_threads > characters > objects > timeline_events > locations.
// Never returns an error; returns exact dropped-count warnings when truncated.
func MergeSectionLedgers(sectionID string, byCharter map[string]SectionLedger, maxBytes int) (SectionLedger, []string) {
	if maxBytes <= 0 {
		maxBytes = int(evidence.MaxLedgerBytesPerSection)
	}

	orderedKeys := canonicalLedgerCharterOrder(byCharter)

	merged := SectionLedger{
		SectionID:      sectionID,
		Characters:     []string{},
		Objects:        []string{},
		Locations:      []string{},
		TimelineEvents: []string{},
		PlotThreads:    []string{},
	}

	appendDedup := func(dst *[]string, seen map[string]struct{}, src []string) {
		for _, item := range src {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			key := strings.ToLower(trimmed)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			*dst = append(*dst, trimmed)
		}
	}

	seenChars := make(map[string]struct{})
	seenObjs := make(map[string]struct{})
	seenLocs := make(map[string]struct{})
	seenTime := make(map[string]struct{})
	seenPlots := make(map[string]struct{})

	for _, cid := range orderedKeys {
		led := byCharter[cid]
		appendDedup(&merged.Characters, seenChars, led.Characters)
		appendDedup(&merged.Objects, seenObjs, led.Objects)
		appendDedup(&merged.Locations, seenLocs, led.Locations)
		appendDedup(&merged.TimelineEvents, seenTime, led.TimelineEvents)
		appendDedup(&merged.PlotThreads, seenPlots, led.PlotThreads)
	}

	// Priority order to preserve: plot_threads > characters > objects > timeline_events > locations.
	// Drop from lowest-priority non-empty category tail first until serialized JSON <= maxBytes.
	type dropTarget struct {
		name    string
		slice   *[]string
		dropped int
	}
	dropOrder := []*dropTarget{
		{name: "locations", slice: &merged.Locations},
		{name: "timeline_events", slice: &merged.TimelineEvents},
		{name: "objects", slice: &merged.Objects},
		{name: "characters", slice: &merged.Characters},
		{name: "plot_threads", slice: &merged.PlotThreads},
	}

	for {
		raw, err := json.Marshal(merged)
		if err != nil || len(raw) <= maxBytes {
			break
		}
		droppedAny := false
		for _, dt := range dropOrder {
			if len(*dt.slice) > 0 {
				*dt.slice = (*dt.slice)[:len(*dt.slice)-1]
				dt.dropped++
				droppedAny = true
				break
			}
		}
		if !droppedAny {
			break
		}
	}

	totalDropped := 0
	var parts []string
	for _, dt := range dropOrder {
		if dt.dropped > 0 {
			totalDropped += dt.dropped
			parts = append(parts, fmt.Sprintf("%s=%d", dt.name, dt.dropped))
		}
	}
	if totalDropped == 0 {
		return merged, nil
	}
	warn := fmt.Sprintf(
		"section %s ledger truncated to fit %d bytes (dropped %d entries: %s)",
		sectionID, maxBytes, totalDropped, strings.Join(parts, ", "),
	)
	return merged, []string{warn}
}

func canonicalLedgerCharterOrder(byCharter map[string]SectionLedger) []string {
	if len(byCharter) == 0 {
		return nil
	}
	out := make([]string, 0, len(byCharter))
	if _, ok := byCharter[ledgerCharterContinuityCanon]; ok {
		out = append(out, ledgerCharterContinuityCanon)
	}
	if _, ok := byCharter[ledgerCharterNarrativeCoherence]; ok {
		out = append(out, ledgerCharterNarrativeCoherence)
	}
	var rest []string
	for k := range byCharter {
		if k == ledgerCharterContinuityCanon || k == ledgerCharterNarrativeCoherence {
			continue
		}
		rest = append(rest, k)
	}
	sort.Strings(rest)
	return append(out, rest...)
}

// FormatMergedLedgers deterministically renders S1..SK merged ledgers for Stage
// 2B/3/4, emitting [Si: LEDGER MISSING DUE TO TIMEOUT] for any section where
// ledger producers failed.
func FormatMergedLedgers(sections []evidence.CopySection, merged map[string]SectionLedger, missingSections map[string]bool) string {
	var b strings.Builder
	for i, sec := range sections {
		if i > 0 {
			b.WriteByte('\n')
		}
		if missingSections[sec.ID] {
			fmt.Fprintf(&b, "[%s: LEDGER MISSING DUE TO TIMEOUT]\n", sec.ID)
			continue
		}
		led, ok := merged[sec.ID]
		if !ok {
			led = SectionLedger{
				SectionID:      sec.ID,
				Characters:     []string{},
				Objects:        []string{},
				Locations:      []string{},
				TimelineEvents: []string{},
				PlotThreads:    []string{},
			}
		}
		raw, _ := json.Marshal(led)
		fmt.Fprintf(&b, "=== %s (%s) ===\n%s\n", sec.ID, sec.Label, string(raw))
	}
	return b.String()
}

// NormalizeStage2ALocation strips any model-emitted leading [S...] / [Cross-Section]
// bracket prefix and authoritatively prepends [<sectionID>] so a Stage 2A model
// can never spoof another section's tag.
func NormalizeStage2ALocation(sectionID, rawLoc string) string {
	cleaned := strings.TrimSpace(rawLoc)
	for {
		stripped := reLeadingSectionTag.ReplaceAllString(cleaned, "")
		if stripped == cleaned {
			break
		}
		cleaned = strings.TrimSpace(stripped)
	}
	if cleaned == "" {
		return fmt.Sprintf("[%s]", sectionID)
	}
	return fmt.Sprintf("[%s] %s", sectionID, cleaned)
}

// NormalizeStage2BLocation validates a Stage 2B finding's leading [Sa vs Sb]
// (with 1 <= a, b <= numSections and a != b) or [Cross-Section] prefix. Any
// out-of-range, self-paired, malformed, or missing prefix is normalized to
// "[Cross-Section] ".
func NormalizeStage2BLocation(numSections int, rawLoc string) string {
	trimmed := strings.TrimSpace(rawLoc)
	if m := reStage2BPairTag.FindStringSubmatchIndex(trimmed); m != nil {
		a, errA := strconv.Atoi(trimmed[m[2]:m[3]])
		b, errB := strconv.Atoi(trimmed[m[4]:m[5]])
		rest := strings.TrimSpace(trimmed[m[1]:])
		if errA == nil && errB == nil && a >= 1 && a <= numSections && b >= 1 && b <= numSections && a != b {
			if rest == "" {
				return fmt.Sprintf("[S%d vs S%d]", a, b)
			}
			return fmt.Sprintf("[S%d vs S%d] %s", a, b, rest)
		}
		// Invalid or out-of-range pair tag: strip and replace with [Cross-Section].
		if rest == "" {
			return "[Cross-Section]"
		}
		return "[Cross-Section] " + rest
	}
	if m := reCrossSectionTag.FindStringIndex(trimmed); m != nil {
		rest := strings.TrimSpace(trimmed[m[1]:])
		if rest == "" {
			return "[Cross-Section]"
		}
		return "[Cross-Section] " + rest
	}
	cleaned := trimmed
	for {
		stripped := reLeadingSectionTag.ReplaceAllString(cleaned, "")
		if stripped == cleaned {
			break
		}
		cleaned = strings.TrimSpace(stripped)
	}
	if cleaned == "" {
		return "[Cross-Section]"
	}
	return "[Cross-Section] " + cleaned
}

func extractSingleSectionTag(loc string) (string, bool) {
	m := reSingleSectionTag.FindStringSubmatch(loc)
	if len(m) != 2 {
		return "", false
	}
	return strings.ToUpper(m[1]), true
}

func isEmDashInventoryFinding(f Finding) bool {
	lowTitle := strings.ToLower(f.Finding)
	lowCat := strings.ToLower(f.Category)
	hasEmDash := strings.Contains(lowTitle, "em-dash") ||
		strings.Contains(lowTitle, "em dash") ||
		strings.Contains(lowTitle, "emdash") ||
		strings.Contains(lowCat, "em-dash") ||
		strings.Contains(lowCat, "em_dash") ||
		strings.Contains(lowCat, "em dash") ||
		strings.Contains(lowCat, "emdash")
	if !hasEmDash {
		return false
	}
	return strings.Contains(lowTitle, "inventory") ||
		strings.Contains(lowTitle, "audit") ||
		strings.Contains(lowTitle, "count") ||
		strings.Contains(lowTitle, "occurrence") ||
		strings.Contains(lowCat, "inventory") ||
		strings.Contains(lowCat, "em-dash") ||
		strings.Contains(lowCat, "em_dash")
}

// stripQuotedProseFromEvidence removes verbose quoted prose snippets ("..." / “...”)
// from an em-dash inventory's Evidence while preserving file:line / line-number
// location pointers intact.
func stripQuotedProseFromEvidence(ev string) string {
	strip := func(s string, re *regexp.Regexp) string {
		return re.ReplaceAllStringFunc(s, func(match string) string {
			sub := re.FindStringSubmatch(match)
			if len(sub) == 2 && utf8.RuneCountInString(strings.TrimSpace(sub[1])) >= minGroundingQuoteRunes {
				return ""
			}
			return match
		})
	}
	out := strip(ev, reQuotedStraight)
	out = strip(out, reQuotedCurly)
	if out == ev {
		return ev
	}
	// Clean up trailing colons/spaces left behind where quotes were stripped,
	// preserving newlines and location separators.
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		line = reWhitespaceRun.ReplaceAllString(line, " ")
		line = strings.ReplaceAll(line, " : ", " ")
		line = strings.ReplaceAll(line, ": ,", ",")
		line = strings.ReplaceAll(line, ": ;", ";")
		line = strings.TrimRight(strings.TrimSpace(line), ":")
		lines[i] = strings.TrimSpace(line)
	}
	cleaned := strings.TrimSpace(strings.Join(lines, "\n"))
	if cleaned == "" {
		return ev
	}
	return cleaned
}

// boundInventoryEvidence deterministically bounds ev to <= maxBytes by keeping
// as many leading location entries as fit and reporting the exact count of
// dropped location entries.
func boundInventoryEvidence(ev string, maxBytes int) (string, int) {
	if maxBytes <= 0 || len(ev) <= maxBytes {
		return ev, 0
	}
	// Pick the separator that best splits the location list.
	bestSep := ""
	var bestParts []string
	for _, sep := range []string{"\n", "; ", ", "} {
		parts := strings.Split(ev, sep)
		if len(parts) > len(bestParts) {
			bestParts = parts
			bestSep = sep
		}
	}
	if len(bestParts) >= 2 {
		var kept []string
		curLen := 0
		for i, p := range bestParts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			rem := len(bestParts) - (i + 1)
			suffix := ""
			if rem > 0 {
				suffix = fmt.Sprintf(" (+%d locations omitted)", rem)
			}
			addLen := len(p)
			if len(kept) > 0 {
				addLen += len(bestSep)
			}
			if curLen+addLen+len(suffix) > maxBytes {
				break
			}
			kept = append(kept, p)
			curLen += addLen
		}
		dropped := len(bestParts) - len(kept)
		if dropped < 1 {
			dropped = 1
		}
		if len(kept) > 0 {
			suffix := fmt.Sprintf(" (+%d locations omitted)", dropped)
			joined := strings.Join(kept, bestSep)
			if len(joined)+len(suffix) <= maxBytes {
				return joined + suffix, dropped
			}
			return TruncateUTF8(joined, maxBytes), dropped
		}
		return TruncateUTF8(ev, maxBytes), dropped
	}
	if maxBytes <= 3 {
		return TruncateUTF8(ev, maxBytes), 1
	}
	return TruncateUTF8(ev, maxBytes-3) + "...", 1
}

// compactInventoryFinding strips verbose prose quotes from Evidence while
// keeping file:line / location lists intact, compacts verbose auxiliary fields,
// and when maxEvidenceBytes > 0 deterministically bounds Evidence to fit,
// returning (compacted, changed, droppedLocations).
func compactInventoryFinding(f Finding, maxEvidenceBytes int) (Finding, bool, int) {
	changed := false
	droppedLocs := 0

	stripped := stripQuotedProseFromEvidence(f.Evidence)
	if stripped != f.Evidence {
		f.Evidence = stripped
		changed = true
	}
	if maxEvidenceBytes > 0 && len(f.Evidence) > maxEvidenceBytes {
		bounded, dropped := boundInventoryEvidence(f.Evidence, maxEvidenceBytes)
		f.Evidence = bounded
		droppedLocs = dropped
		changed = true
	}
	if len(f.FailureScenario) > 160 {
		f.FailureScenario = TruncateUTF8(f.FailureScenario, 157) + "..."
		changed = true
	}
	if len(f.Impact) > 160 {
		f.Impact = TruncateUTF8(f.Impact, 157) + "..."
		changed = true
	}
	if len(f.Recommendation) > 160 {
		f.Recommendation = TruncateUTF8(f.Recommendation, 157) + "..."
		changed = true
	}
	return f, changed, droppedLocs
}

// EnforcePerUnitFindingsCap bounds a single Stage 2A unit's findings strictly
// within maxBytes (default evidence.MaxFindingsBytesPerUnit = 16 KiB).
// At most ONE mandated em-dash inventory finding is prioritized — and ONLY when
// charterID == "copy-ai-tells". Returns (kept, droppedFindings, droppedInventoryLocations).
func EnforcePerUnitFindingsCap(charterID string, findings []Finding, maxBytes int) ([]Finding, int, int) {
	if len(findings) == 0 {
		return findings, 0, 0
	}
	if maxBytes <= 0 {
		maxBytes = int(evidence.MaxFindingsBytesPerUnit)
	}
	if raw, err := json.Marshal(findings); err == nil && len(raw) <= maxBytes {
		return findings, 0, 0
	}

	var inventories, others []Finding
	hasInventory := false
	for _, f := range findings {
		if charterID == emDashInventoryCharterID && !hasInventory && isEmDashInventoryFinding(f) {
			inventories = append(inventories, f)
			hasInventory = true
		} else {
			others = append(others, f)
		}
	}

	kept := make([]Finding, 0, len(findings))
	totalBytes := 2 // JSON array brackets "[]"
	addItem := func(f Finding) bool {
		raw, err := json.Marshal(f)
		if err != nil {
			return false
		}
		sep := 0
		if len(kept) > 0 {
			sep = 1
		}
		if totalBytes+sep+len(raw) > maxBytes {
			return false
		}
		kept = append(kept, f)
		totalBytes += sep + len(raw)
		return true
	}

	dropped := 0
	droppedInvLocs := 0
	for _, inv := range inventories {
		if addItem(inv) {
			continue
		}
		compacted, _, _ := compactInventoryFinding(inv, 0)
		if addItem(compacted) {
			continue
		}
		// Compute tight evidence budget so the compacted inventory strictly fits maxBytes.
		if raw, err := json.Marshal(compacted); err == nil {
			sep := 0
			if len(kept) > 0 {
				sep = 1
			}
			excess := (totalBytes + sep + len(raw)) - maxBytes
			targetEv := len(compacted.Evidence) - excess - 16
			if targetEv < 32 {
				targetEv = 32
			}
			bounded, _, dl := compactInventoryFinding(compacted, targetEv)
			if addItem(bounded) {
				droppedInvLocs += dl
				continue
			}
		}
		dropped++
	}

	for _, f := range others {
		if !addItem(f) {
			dropped++
		}
	}
	return kept, dropped, droppedInvLocs
}

// CompactSectionedFindings enforces maxReserveBytes (default
// evidence.Stage34FindingsReserveBytes = 64 KiB) strictly across Stage 2A+2B
// findings before Stage 3/4. Mandated em-dash inventory status is derived
// deterministically from Stage 2A copy-ai-tells ONLY (at most ONE per section,
// never from other charters or Stage 2B synthesis).
func CompactSectionedFindings(findings []IndexedFinding, maxReserveBytes int) ([]IndexedFinding, int, int) {
	kept, compactedCount, droppedCount, _ := compactSectionedFindings(findings, maxReserveBytes)
	return kept, compactedCount, droppedCount
}

func compactSectionedFindings(findings []IndexedFinding, maxReserveBytes int) ([]IndexedFinding, int, int, int) {
	if len(findings) == 0 {
		return findings, 0, 0, 0
	}
	if maxReserveBytes <= 0 {
		maxReserveBytes = int(evidence.Stage34FindingsReserveBytes)
	}
	if raw, err := json.Marshal(findings); err == nil && len(raw) <= maxReserveBytes {
		return findings, 0, 0, 0
	}

	var inventories, others []IndexedFinding
	seenInvSection := make(map[string]bool)
	for _, f := range findings {
		if f.CharterID == emDashInventoryCharterID && !f.fromStage2B && isEmDashInventoryFinding(f.Finding) {
			if secID, ok := extractSingleSectionTag(f.Location); ok && !seenInvSection[secID] {
				seenInvSection[secID] = true
				inventories = append(inventories, f)
				continue
			}
		}
		others = append(others, f)
	}

	compactedCount := 0
	droppedInvLocs := 0
	if len(inventories) > 0 {
		invRaw, _ := json.Marshal(inventories)
		if len(invRaw) > maxReserveBytes {
			// Pass 1: strip verbose prose quotes while keeping file:line / location lists intact.
			for i := range inventories {
				cf, changed, _ := compactInventoryFinding(inventories[i].Finding, 0)
				if changed {
					inventories[i].Finding = cf
					compactedCount++
				}
			}
			// Pass 2: if still over maxReserveBytes, deterministically bound each
			// oversized inventory's Evidence to fit within its per-inventory share.
			invRaw, _ = json.Marshal(inventories)
			if len(invRaw) > maxReserveBytes {
				perInvBudget := (maxReserveBytes - 2 - len(inventories)) / len(inventories)
				if perInvBudget < 64 {
					perInvBudget = 64
				}
				for i := range inventories {
					raw, err := json.Marshal(inventories[i])
					if err != nil || len(raw) <= perInvBudget {
						continue
					}
					excess := len(raw) - perInvBudget
					targetEv := len(inventories[i].Evidence) - excess - 16
					if targetEv < 32 {
						targetEv = 32
					}
					cf, changed, dl := compactInventoryFinding(inventories[i].Finding, targetEv)
					if changed {
						inventories[i].Finding = cf
						if dl > 0 {
							droppedInvLocs += dl
						}
						compactedCount++
					}
				}
			}
		}
	}

	kept := make([]IndexedFinding, 0, len(findings))
	totalBytes := 2 // "[]"
	droppedCount := 0

	tryAppend := func(item IndexedFinding) bool {
		raw, err := json.Marshal(item)
		if err != nil {
			return false
		}
		sep := 0
		if len(kept) > 0 {
			sep = 1
		}
		if totalBytes+sep+len(raw) > maxReserveBytes {
			return false
		}
		kept = append(kept, item)
		totalBytes += sep + len(raw)
		return true
	}

	for _, inv := range inventories {
		if !tryAppend(inv) {
			droppedCount++
		}
	}
	for _, f := range others {
		if !tryAppend(f) {
			droppedCount++
		}
	}

	return kept, compactedCount, droppedCount, droppedInvLocs
}

// CountProseEmDashes counts prose em-dashes in sectionText: Unicode U+2014 (—),
// word--word, and space-bounded " -- ", excluding fenced code blocks (``` / ~~~),
// Markdown horizontal rules (---), inline code spans (`...`), and CLI flags (--flag).
func CountProseEmDashes(sectionText string) int {
	lines := strings.Split(sectionText, "\n")
	inFence := false
	var fenceChar byte
	fenceLen := 0
	count := 0

	for _, rawLine := range lines {
		trimmed := strings.TrimSuffix(rawLine, "\r")
		if inFence {
			if isSimpleFenceCloser(trimmed, fenceChar, fenceLen) {
				inFence = false
			}
			continue
		}
		if ch, n, ok := parseSimpleFenceOpener(trimmed); ok {
			inFence = true
			fenceChar = ch
			fenceLen = n
			continue
		}
		if reHorizontalRule.MatchString(trimmed) {
			continue
		}
		count += countProseEmDashesInLine(trimmed)
	}
	return count
}

func parseSimpleFenceOpener(line string) (byte, int, bool) {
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
	n := 0
	for n < len(rest) && rest[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.IndexByte(rest[n:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, n, true
}

func isSimpleFenceCloser(line string, ch byte, minLen int) bool {
	spaces := 0
	for spaces < len(line) && spaces < 3 && line[spaces] == ' ' {
		spaces++
	}
	rest := line[spaces:]
	n := 0
	for n < len(rest) && rest[n] == ch {
		n++
	}
	if n < minLen {
		return false
	}
	return strings.TrimSpace(rest[n:]) == ""
}

func countProseEmDashesInLine(line string) int {
	runes := []rune(line)
	count := 0
	inCode := false
	for i := 0; i < len(runes); i++ {
		if runes[i] == '`' {
			inCode = !inCode
			continue
		}
		if inCode {
			continue
		}
		if runes[i] == '—' {
			count++
			continue
		}
		if runes[i] == '-' && i+1 < len(runes) && runes[i+1] == '-' {
			// Skip 3+ consecutive hyphens (---).
			if (i > 0 && runes[i-1] == '-') || (i+2 < len(runes) && runes[i+2] == '-') {
				for i+1 < len(runes) && runes[i+1] == '-' {
					i++
				}
				continue
			}
			prevSpace := i == 0 || unicode.IsSpace(runes[i-1])
			nextSpace := i+2 >= len(runes) || unicode.IsSpace(runes[i+2])
			prevWord := i > 0 && (unicode.IsLetter(runes[i-1]) || unicode.IsDigit(runes[i-1]))
			nextWord := i+2 < len(runes) && (unicode.IsLetter(runes[i+2]) || unicode.IsDigit(runes[i+2]))
			// Count "word--word" or " -- " (not CLI "--flag").
			if (prevWord && nextWord) || (prevSpace && nextSpace && i > 0 && i+2 < len(runes)) {
				count++
			}
			i++ // consume second '-'
		}
	}
	return count
}

func normalizeGroundingText(s string) string {
	s = strings.ReplaceAll(s, "\u201c", `"`)
	s = strings.ReplaceAll(s, "\u201d", `"`)
	s = strings.ReplaceAll(s, "\u2018", `'`)
	s = strings.ReplaceAll(s, "\u2019", `'`)
	return strings.TrimSpace(reWhitespaceRun.ReplaceAllString(s, " "))
}

func extractGroundingQuotes(evidenceText string) []string {
	type span struct {
		start int
		quote string
	}
	var spans []span
	for _, re := range []*regexp.Regexp{reQuotedStraight, reQuotedCurly} {
		for _, loc := range re.FindAllStringSubmatchIndex(evidenceText, -1) {
			if len(loc) < 4 {
				continue
			}
			q := strings.TrimSpace(evidenceText[loc[2]:loc[3]])
			if utf8.RuneCountInString(q) < minGroundingQuoteRunes {
				continue
			}
			// Skip elided quotes containing ellipses so shortened excerpts don't false-positive.
			if strings.Contains(q, "...") || strings.Contains(q, "…") {
				continue
			}
			// Skip explicit rewrite suggestions (e.g. preceded by rewrite/instead/replace with/suggest).
			winStart := loc[0] - 64
			if winStart < 0 {
				winStart = 0
			}
			prefix := evidenceText[winStart:loc[0]]
			if reRewritePrefix.MatchString(prefix) {
				continue
			}
			spans = append(spans, span{start: loc[0], quote: q})
		}
	}
	sort.Slice(spans, func(i, j int) bool {
		return spans[i].start < spans[j].start
	})
	out := make([]string, len(spans))
	for i, sp := range spans {
		out[i] = sp.quote
	}
	return out
}

func extractClaimedEmDashCount(f Finding) (int, bool) {
	combined := f.Finding + " " + f.Evidence
	low := strings.ToLower(combined)
	if !strings.Contains(low, "em-dash") && !strings.Contains(low, "em dash") && !strings.Contains(low, "emdash") && !isEmDashInventoryFinding(f) {
		return 0, false
	}
	for _, re := range []*regexp.Regexp{reEmDashCountBefore, reEmDashCountAfter} {
		if m := re.FindStringSubmatch(combined); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				return n, true
			}
		}
	}
	if isEmDashInventoryFinding(f) {
		if m := reTotalCountClaim.FindStringSubmatch(combined); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				return n, true
			}
		}
	}
	return 0, false
}

// GroundStage2AFindings performs zero-LLM deterministic grounding of Stage 2A
// findings against the assigned section's prose text. Any verified_source
// finding whose quoted snippets (>= 8 runes) do not appear in sectionText, or
// whose claimed em-dash count disagrees with CountProseEmDashes(sectionText),
// is downgraded to target_text_only with an explicit audit note.
func GroundStage2AFindings(findings []Finding, sectionText string) ([]Finding, []string) {
	if len(findings) == 0 {
		return findings, nil
	}
	normSection := normalizeGroundingText(sectionText)
	actualEmDashes := -1 // lazy compute only if needed

	out := make([]Finding, len(findings))
	copy(out, findings)
	var notes []string

	for i := range out {
		if out[i].EvidenceBasis != EvidenceBasisVerifiedSource {
			continue
		}

		// Check 1: ALL non-elided, non-rewrite quoted snippets in Evidence must appear
		// in assigned section prose (all-match prevents smuggling a fabricated quote
		// alongside one real quote).
		quotes := extractGroundingQuotes(out[i].Evidence)
		if len(quotes) > 0 {
			firstUnmatched := ""
			for _, q := range quotes {
				nq := normalizeGroundingText(q)
				if nq == "" || !strings.Contains(normSection, nq) {
					firstUnmatched = q
					break
				}
			}
			if firstUnmatched != "" {
				out[i].EvidenceBasis = EvidenceBasisTargetTextOnly
				notes = append(notes, fmt.Sprintf(
					"grounding downgraded finding at %s to target_text_only: quoted snippet %q not found in assigned section prose",
					out[i].Location, TruncateUTF8(firstUnmatched, 80),
				))
				continue
			}
		}

		// Check 2: claimed em-dash count must match actual prose em-dashes in sectionText.
		if claimed, ok := extractClaimedEmDashCount(out[i]); ok {
			if actualEmDashes < 0 {
				actualEmDashes = CountProseEmDashes(sectionText)
			}
			if claimed != actualEmDashes {
				out[i].EvidenceBasis = EvidenceBasisTargetTextOnly
				notes = append(notes, fmt.Sprintf(
					"grounding downgraded finding at %s to target_text_only: claimed %d em-dash(es) but assigned section prose contains %d",
					out[i].Location, claimed, actualEmDashes,
				))
			}
		}
	}

	return out, notes
}
