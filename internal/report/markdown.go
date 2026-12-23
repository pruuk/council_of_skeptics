// Package report implements Stage 5 of the Skeptics' Room protocol:
// deterministic 3-tier Markdown rendering, versioned JSON artifact
// serialization, and --fail-on severity threshold evaluation.
package report

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/review"
)

const maxSingleLineDisplayRunes = 512

type ruleAliasEntry struct {
	key     string
	display string
}

func isAliasLeftNonBoundary(c byte) bool {
	return (c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9') ||
		c == '.' || c == '_' || c == '/' || c == '-'
}

func isAliasRightNonBoundary(c byte) bool {
	return (c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9') ||
		c == '.' || c == '_' || c == '-'
}

func isTrailingPeriodBoundary(text string, dotIdx int) bool {
	if dotIdx+1 >= len(text) {
		return true
	}
	switch text[dotIdx+1] {
	case ' ', '\t', '\n', '\r', ')', ']', '}', ',', ';', '\'', '"', '`':
		return true
	default:
		return false
	}
}

// RewriteRuleAliases replaces staged rule alias keys (e.g. "rules/01-plan.md")
// in text with their sanitized single-line display paths in a single
// non-chaining left-to-right pass, trying longest keys first (lexicographical
// tie-break) and enforcing two-sided token boundaries.
func RewriteRuleAliases(text string, aliases map[string]string) string {
	if text == "" || len(aliases) == 0 {
		return text
	}
	entries := make([]ruleAliasEntry, 0, len(aliases))
	for k, v := range aliases {
		if k == "" {
			continue
		}
		display := review.SanitizeSingleLineRunes(v, maxSingleLineDisplayRunes)
		if display == "" {
			continue
		}
		entries = append(entries, ruleAliasEntry{key: k, display: display})
	}
	if len(entries) == 0 {
		return text
	}
	sort.Slice(entries, func(i, j int) bool {
		if len(entries[i].key) != len(entries[j].key) {
			return len(entries[i].key) > len(entries[j].key)
		}
		return entries[i].key < entries[j].key
	})

	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		matched := false
		if i == 0 || !isAliasLeftNonBoundary(text[i-1]) {
			for _, e := range entries {
				if !strings.HasPrefix(text[i:], e.key) {
					continue
				}
				end := i + len(e.key)
				rightOK := end == len(text) ||
					!isAliasRightNonBoundary(text[end]) ||
					(text[end] == '.' && isTrailingPeriodBoundary(text, end))
				if rightOK {
					b.WriteString(e.display)
					i = end
					matched = true
					break
				}
			}
		}
		if !matched {
			b.WriteByte(text[i])
			i++
		}
	}
	return b.String()
}

var tableCellReplacer = strings.NewReplacer(
	"\r\n", " ",
	"\n", " ",
	"\r", " ",
	"|", `\|`,
)

func escapeTableCell(s string) string {
	return tableCellReplacer.Replace(s)
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		return "0ms"
	}
	ms := d.Round(time.Millisecond)
	if ms < time.Second {
		return fmt.Sprintf("%dms", ms.Milliseconds())
	}
	tenths := d.Round(100 * time.Millisecond)
	if tenths < time.Minute {
		return fmt.Sprintf("%.1fs", tenths.Seconds())
	}
	secs := int64(d.Round(time.Second) / time.Second)
	if secs < 3600 {
		return fmt.Sprintf("%dm %02ds", secs/60, secs%60)
	}
	return fmt.Sprintf("%dh %02dm %02ds", secs/3600, (secs%3600)/60, secs%60)
}

func itemHeadline(item review.AdjudicatedItem, aliases map[string]string) string {
	raw := item.Title
	if strings.TrimSpace(raw) == "" {
		raw = item.Finding
	}
	return review.SanitizeSingleLineRunes(RewriteRuleAliases(raw, aliases), review.MaxTitleRunes)
}

func sanitizePanelSnapshotField(s string, stripBackticks bool) string {
	if stripBackticks {
		s = strings.ReplaceAll(s, "`", "")
	}
	return review.SanitizeSingleLineRunes(s, maxSingleLineDisplayRunes)
}

func formatSourceIDs(ids []string, charters map[string]string) string {
	formatted := make([]string, len(ids))
	for i, id := range ids {
		if ch := strings.TrimSpace(charters[id]); ch != "" {
			formatted[i] = fmt.Sprintf("%s (%s)", id, ch)
		} else {
			formatted[i] = id
		}
	}
	return strings.Join(formatted, ", ")
}

func formatTriageRow(tier string, item review.AdjudicatedItem, aliases map[string]string) string {
	return fmt.Sprintf("| %s | %s | %s | %s | %s | %s | %s |\n",
		escapeTableCell(item.ID),
		escapeTableCell(tier),
		escapeTableCell(string(item.Severity)),
		escapeTableCell(string(item.Confidence)),
		escapeTableCell(string(item.EvidenceBasis)),
		escapeTableCell(itemHeadline(item, aliases)),
		escapeTableCell(RewriteRuleAliases(item.Location, aliases)),
	)
}

func writeTriageRows(b *strings.Builder, tier string, items []review.AdjudicatedItem, aliases map[string]string) {
	for _, item := range items {
		b.WriteString(formatTriageRow(tier, item, aliases))
	}
}

func writeBoundedWarnings(b *strings.Builder, warnings []string, maxBytes int) {
	if len(warnings) == 0 || maxBytes <= 0 {
		return
	}
	const header = "\n### Warnings\n"
	if len(header) >= maxBytes {
		return
	}
	var wb strings.Builder
	wb.WriteString(header)
	used := len(header)
	written := 0
	for i, w := range warnings {
		line := fmt.Sprintf("- %s\n", w)
		remAfter := len(warnings) - (i + 1)
		needed := len(line)
		if remAfter > 0 {
			needed += len(fmt.Sprintf("- ... (%d more in saved report)\n", remAfter))
		}
		if used+needed > maxBytes {
			break
		}
		wb.WriteString(line)
		used += len(line)
		written++
	}
	if written < len(warnings) {
		notice := fmt.Sprintf("- ... (%d more in saved report)\n", len(warnings)-written)
		if used+len(notice) <= maxBytes {
			wb.WriteString(notice)
		} else if written == 0 {
			return
		}
	}
	b.WriteString(wb.String())
}

func writeRunMetadata(b *strings.Builder, norm review.Result, maxWarningBytes int) {
	b.WriteString("# Skeptics' Council Review Report\n\n")
	b.WriteString("## Run Metadata\n")
	fmt.Fprintf(b, "- **Mode:** `%s`\n", norm.Mode)
	if norm.Lite {
		b.WriteString("- **Lite Mode:** true (Stage 3 skipped)\n")
	}
	if norm.TargetSummary != "" {
		fmt.Fprintf(b, "- **Target:** `%s`\n", norm.TargetSummary)
	}
	if norm.Model != "" {
		fmt.Fprintf(b, "- **Provider:** `%s` (`%s`)\n", norm.Provider, norm.Model)
	} else {
		fmt.Fprintf(b, "- **Provider:** `%s`\n", norm.Provider)
	}
	if len(norm.Charters) > 0 {
		fmt.Fprintf(b, "- **Charters:** %s\n", strings.Join(norm.Charters, ", "))
	} else {
		b.WriteString("- **Charters:** none\n")
	}
	if len(norm.RuleAliases) > 0 {
		keys := make([]string, 0, len(norm.RuleAliases))
		for k := range norm.RuleAliases {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		formatted := make([]string, 0, len(keys))
		for _, k := range keys {
			if display := review.SanitizeSingleLineRunes(norm.RuleAliases[k], maxSingleLineDisplayRunes); display != "" {
				formatted = append(formatted, fmt.Sprintf("`%s`", display))
			}
		}
		if len(formatted) > 0 {
			fmt.Fprintf(b, "- **Rules:** %s\n", strings.Join(formatted, ", "))
		}
	}
	if norm.Estimate != nil {
		fmt.Fprintf(b, "- **Target Kind:** `%s`\n", norm.Estimate.TargetKind)
		fmt.Fprintf(b, "- **Scope Tier:** `%s`\n", norm.Estimate.ScopeTier)
		fmt.Fprintf(b, "- **Panel Cap:** %d\n", norm.Estimate.MaxReviewers)
		if len(norm.Estimate.MatchedSignals) > 0 {
			fmt.Fprintf(b, "- **Matched Signals:** %s\n", strings.Join(norm.Estimate.MatchedSignals, ", "))
		} else {
			b.WriteString("- **Matched Signals:** none\n")
		}
	}
	fmt.Fprintf(b, "- **Duration:** %s\n", formatDuration(norm.Duration))
	if !norm.CompletedAt.IsZero() {
		fmt.Fprintf(b, "- **Completed At:** `%s`\n", norm.CompletedAt.UTC().Format(time.RFC3339))
	}
	if len(norm.Flagged) > 0 {
		fmt.Fprintf(b, "- **Summary:** %d Findings (Actionable), %d Concerns (Investigate), %d Observations (Informational), %d Dismissed, %d Flagged\n",
			len(norm.Findings), len(norm.Concerns), len(norm.Observations), len(norm.Dismissed), len(norm.Flagged))
	} else {
		fmt.Fprintf(b, "- **Summary:** %d Findings (Actionable), %d Concerns (Investigate), %d Observations (Informational), %d Dismissed\n",
			len(norm.Findings), len(norm.Concerns), len(norm.Observations), len(norm.Dismissed))
	}

	if len(norm.Warnings) > 0 {
		if maxWarningBytes < 0 {
			b.WriteString("\n### Warnings\n")
			for _, w := range norm.Warnings {
				fmt.Fprintf(b, "- %s\n", w)
			}
		} else {
			writeBoundedWarnings(b, norm.Warnings, maxWarningBytes)
		}
	}
}

func writePanelSnapshot(b *strings.Builder, norm review.Result) {
	if len(norm.CoverageAudit.CharterCoverage) == 0 {
		return
	}
	b.WriteString("\n## Panel Snapshot\n\n")
	for _, c := range norm.CoverageAudit.CharterCoverage {
		charterID := sanitizePanelSnapshotField(c.CharterID, true)
		status := sanitizePanelSnapshotField(string(c.Status), true)
		notes := review.SanitizeSingleLineRunes(RewriteRuleAliases(c.Notes, norm.RuleAliases), maxSingleLineDisplayRunes)
		fmt.Fprintf(b, "- **%s** (`%s`): %s\n", charterID, status, notes)
	}
}

func writeTriageSummary(b *strings.Builder, norm review.Result, aliases map[string]string, maxBytes int) {
	total := len(norm.Findings) + len(norm.Concerns) + len(norm.Observations)
	if total == 0 {
		return
	}
	const header = "\n## Triage Summary\n\n| ID | Tier | Severity | Confidence | Basis | Title | Location |\n| --- | --- | --- | --- | --- | --- | --- |\n"
	if maxBytes < 0 {
		b.WriteString(header)
		writeTriageRows(b, "Finding", norm.Findings, aliases)
		writeTriageRows(b, "Concern", norm.Concerns, aliases)
		writeTriageRows(b, "Observation", norm.Observations, aliases)
		return
	}
	if maxBytes == 0 {
		return
	}
	if len(header) > maxBytes {
		fallback := fmt.Sprintf("\n## Triage Summary\n\n... (%d more in saved report)\n", total)
		if len(fallback) <= maxBytes {
			b.WriteString(fallback)
		}
		return
	}

	var tb strings.Builder
	tb.WriteString(header)
	used := len(header)
	written := 0
	stopped := false

	groups := []struct {
		tier  string
		items []review.AdjudicatedItem
	}{
		{tier: "Finding", items: norm.Findings},
		{tier: "Concern", items: norm.Concerns},
		{tier: "Observation", items: norm.Observations},
	}

	for _, g := range groups {
		for _, item := range g.items {
			row := formatTriageRow(g.tier, item, aliases)
			remAfter := total - (written + 1)
			needed := len(row)
			if remAfter > 0 {
				needed += len(fmt.Sprintf("\n... (%d more in saved report)\n", remAfter))
			}
			if used+needed > maxBytes {
				stopped = true
				break
			}
			tb.WriteString(row)
			used += len(row)
			written++
		}
		if stopped {
			break
		}
	}

	if written < total {
		notice := fmt.Sprintf("\n... (%d more in saved report)\n", total-written)
		if used+len(notice) <= maxBytes {
			tb.WriteString(notice)
		} else if written == 0 {
			fallback := fmt.Sprintf("\n## Triage Summary\n\n... (%d more in saved report)\n", total)
			if len(fallback) <= maxBytes {
				b.WriteString(fallback)
			}
			return
		}
	}
	b.WriteString(tb.String())
}

func truncateLeanOutput(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	const notice = "\n... (truncated; see saved report)\n"
	if maxBytes > len(notice) {
		return review.TruncateUTF8(s, maxBytes-len(notice)) + notice
	}
	return review.TruncateUTF8(s, maxBytes)
}

// RenderLeanSummary renders a strictly byte-bounded Markdown summary of res
// containing Run Metadata, byte-budgeted Warnings, Panel Snapshot, and capped
// Triage Summary rows (omitting verbose Findings/Concerns/Observations bodies).
// It guarantees len(out) <= maxBytes and valid UTF-8 for all maxBytes (returning
// "" when maxBytes <= 0).
func RenderLeanSummary(res review.Result, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	norm := review.NormalizeResult(res)

	var metaBuf strings.Builder
	writeRunMetadata(&metaBuf, norm, 0)
	var snapBuf strings.Builder
	writePanelSnapshot(&snapBuf, norm)

	remaining := maxBytes - metaBuf.Len() - snapBuf.Len()
	hasTriage := len(norm.Findings)+len(norm.Concerns)+len(norm.Observations) > 0
	warnBudget := 0
	if remaining > 0 && len(norm.Warnings) > 0 {
		if hasTriage {
			warnBudget = remaining / 4
			if warnBudget > 2048 {
				warnBudget = 2048
			}
		} else {
			warnBudget = remaining
		}
	}

	var b strings.Builder
	writeRunMetadata(&b, norm, warnBudget)
	writePanelSnapshot(&b, norm)

	if triageBudget := maxBytes - b.Len(); triageBudget > 0 {
		writeTriageSummary(&b, norm, norm.RuleAliases, triageBudget)
	}

	out := b.String()
	if len(out) > maxBytes {
		out = truncateLeanOutput(out, maxBytes)
	}
	return out
}

// dynamicCodeFence returns a backtick fence strictly longer than any contiguous
// backtick run inside s (minimum 3 backticks).
func dynamicCodeFence(s string) string {
	maxRun := 0
	curRun := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			curRun++
			if curRun > maxRun {
				maxRun = curRun
			}
		} else {
			curRun = 0
		}
	}
	fenceLen := 3
	if maxRun+1 > fenceLen {
		fenceLen = maxRun + 1
	}
	return strings.Repeat("`", fenceLen)
}

// RenderMarkdown renders a deterministic, safely escaped 3-tier Markdown report
// from res. It defensively normalizes res via review.NormalizeResult so unsorted
// or nil-slice inputs still produce canonical ordering and sequential A-001.. IDs.
func RenderMarkdown(res review.Result) string {
	norm := review.NormalizeResult(res)

	var b strings.Builder

	// 1. Header & Run Metadata (unbounded warnings)
	writeRunMetadata(&b, norm, -1)

	writePanelSnapshot(&b, norm)

	if len(norm.CoverageAudit.UnansweredTaskQuestions) > 0 {
		b.WriteString("\n## Unanswered Task Questions\n\n")
		for _, q := range norm.CoverageAudit.UnansweredTaskQuestions {
			fmt.Fprintf(&b, "- %s\n", review.SanitizeSingleLineRunes(q, maxSingleLineDisplayRunes))
		}
	}

	writeTriageSummary(&b, norm, norm.RuleAliases, -1)

	// 2. Findings (Actionable)
	b.WriteString("\n## Findings (Actionable)\n\n")
	writeTierItems(&b, norm.Findings, false, norm.SourceCharterByID, norm.RuleAliases)

	// 3. Concerns (Investigate)
	b.WriteString("\n## Concerns (Investigate)\n\n")
	writeTierItems(&b, norm.Concerns, false, norm.SourceCharterByID, norm.RuleAliases)

	// 4. Observations (Informational)
	b.WriteString("\n## Observations (Informational)\n\n")
	writeTierItems(&b, norm.Observations, true, norm.SourceCharterByID, norm.RuleAliases)

	// 5. Coverage & Blind-Spot Audit
	b.WriteString("\n## Coverage & Blind-Spot Audit\n\n")
	if norm.CoverageAudit.OverallAssessment != "" {
		fmt.Fprintf(&b, "**Overall Assessment:** %s\n\n", norm.CoverageAudit.OverallAssessment)
	}
	b.WriteString("### Charter Coverage\n\n")
	if len(norm.CoverageAudit.CharterCoverage) == 0 {
		b.WriteString("_None._\n")
	} else {
		b.WriteString("| Charter | Status | Notes |\n")
		b.WriteString("| --- | --- | --- |\n")
		for _, c := range norm.CoverageAudit.CharterCoverage {
			fmt.Fprintf(&b, "| %s | %s | %s |\n",
				escapeTableCell(c.CharterID),
				escapeTableCell(string(c.Status)),
				escapeTableCell(c.Notes),
			)
		}
	}

	b.WriteString("\n### Blind Spots\n\n")
	if len(norm.CoverageAudit.BlindSpots) == 0 {
		b.WriteString("_None._\n")
	} else {
		for _, spot := range norm.CoverageAudit.BlindSpots {
			fmt.Fprintf(&b, "- %s\n", spot)
		}
	}

	b.WriteString("\n### Recommended Follow-ups\n\n")
	if len(norm.CoverageAudit.RecommendedFollowups) == 0 {
		b.WriteString("_None._\n")
	} else {
		for _, followup := range norm.CoverageAudit.RecommendedFollowups {
			fmt.Fprintf(&b, "- %s\n", followup)
		}
	}

	// 6. Flagged / Unrepairable Outputs (rendered only when non-empty)
	if len(norm.Flagged) > 0 {
		b.WriteString("\n## Flagged / Unrepairable Outputs\n")
		for _, f := range norm.Flagged {
			fmt.Fprintf(&b, "\n### %s — %s\n", f.Stage, f.CharterID)
			if strings.TrimSpace(f.RawExcerpt) == "" {
				fmt.Fprintf(&b, "- **Error:** %s\n", f.Error)
				continue
			}
			fmt.Fprintf(&b, "- **Error:** %s\n\n", f.Error)
			excerpt := review.TruncateUTF8(f.RawExcerpt, review.ExcerptMaxBytes)
			fence := dynamicCodeFence(excerpt)
			fmt.Fprintf(&b, "%stext\n%s", fence, excerpt)
			if len(excerpt) > 0 && excerpt[len(excerpt)-1] != '\n' {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "%s\n", fence)
		}
	}

	// 7. Dismissed Candidates
	b.WriteString("\n## Dismissed Candidates\n\n")
	if len(norm.Dismissed) == 0 {
		b.WriteString("_None._\n")
	} else {
		b.WriteString("| Source Finding IDs | Reason |\n")
		b.WriteString("| --- | --- |\n")
		for _, d := range norm.Dismissed {
			fmt.Fprintf(&b, "| %s | %s |\n",
				escapeTableCell(formatSourceIDs(d.SourceFindingIDs, norm.SourceCharterByID)),
				escapeTableCell(RewriteRuleAliases(d.Reason, norm.RuleAliases)),
			)
		}
	}

	return b.String()
}

func writeTierItems(b *strings.Builder, items []review.AdjudicatedItem, omitEmptyFailureScenario bool, sourceCharters map[string]string, aliases map[string]string) {
	if len(items) == 0 {
		b.WriteString("_None._\n")
		return
	}
	for i, item := range items {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(b, "### %s: %s\n", item.ID, itemHeadline(item, aliases))
		if item.EvidenceBasis != "" {
			fmt.Fprintf(b, "- **Severity:** `%s` | **Confidence:** `%s` | **Evidence Basis:** `%s` | **Category:** `%s`\n", item.Severity, item.Confidence, item.EvidenceBasis, item.Category)
		} else {
			fmt.Fprintf(b, "- **Severity:** `%s` | **Confidence:** `%s` | **Category:** `%s`\n", item.Severity, item.Confidence, item.Category)
		}
		fmt.Fprintf(b, "- **Location:** `%s`\n", RewriteRuleAliases(item.Location, aliases))
		if strings.TrimSpace(item.VerificationHint) != "" {
			fmt.Fprintf(b, "- **Verification Hint:** %s\n", RewriteRuleAliases(item.VerificationHint, aliases))
		}
		if strings.TrimSpace(item.Title) != "" {
			fmt.Fprintf(b, "- **Finding:** %s\n", RewriteRuleAliases(item.Finding, aliases))
		}
		fmt.Fprintf(b, "- **Evidence:** %s\n", RewriteRuleAliases(item.Evidence, aliases))
		if !omitEmptyFailureScenario || strings.TrimSpace(item.FailureScenario) != "" {
			fmt.Fprintf(b, "- **Failure Scenario:** %s\n", RewriteRuleAliases(item.FailureScenario, aliases))
		}
		fmt.Fprintf(b, "- **Impact:** %s\n", RewriteRuleAliases(item.Impact, aliases))
		fmt.Fprintf(b, "- **Recommendation:** %s\n", RewriteRuleAliases(item.Recommendation, aliases))
		fmt.Fprintf(b, "- **Source Findings:** `%s`\n", formatSourceIDs(item.SourceFindingIDs, sourceCharters))
		fmt.Fprintf(b, "- **Adjudication Rationale:** %s\n", RewriteRuleAliases(item.AdjudicationRationale, aliases))
	}
}
