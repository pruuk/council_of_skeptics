// Package report implements Stage 5 of the Skeptics' Room protocol:
// deterministic 3-tier Markdown rendering, versioned JSON artifact
// serialization, and --fail-on severity threshold evaluation.
package report

import (
	"fmt"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/review"
)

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

func itemHeadline(item review.AdjudicatedItem) string {
	raw := item.Title
	if strings.TrimSpace(raw) == "" {
		raw = item.Finding
	}
	return review.SanitizeSingleLineRunes(raw, review.MaxTitleRunes)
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

func writeTriageRows(b *strings.Builder, tier string, items []review.AdjudicatedItem) {
	for _, item := range items {
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %s | %s |\n",
			escapeTableCell(item.ID),
			escapeTableCell(tier),
			escapeTableCell(string(item.Severity)),
			escapeTableCell(string(item.Confidence)),
			escapeTableCell(string(item.EvidenceBasis)),
			escapeTableCell(itemHeadline(item)),
			escapeTableCell(item.Location),
		)
	}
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

	// 1. Header & Run Metadata
	b.WriteString("# Skeptics' Council Review Report\n\n")
	b.WriteString("## Run Metadata\n")
	fmt.Fprintf(&b, "- **Mode:** `%s`\n", norm.Mode)
	if norm.TargetSummary != "" {
		fmt.Fprintf(&b, "- **Target:** `%s`\n", norm.TargetSummary)
	}
	if norm.Model != "" {
		fmt.Fprintf(&b, "- **Provider:** `%s` (`%s`)\n", norm.Provider, norm.Model)
	} else {
		fmt.Fprintf(&b, "- **Provider:** `%s`\n", norm.Provider)
	}
	if len(norm.Charters) > 0 {
		fmt.Fprintf(&b, "- **Charters:** %s\n", strings.Join(norm.Charters, ", "))
	} else {
		b.WriteString("- **Charters:** none\n")
	}
	if norm.Estimate != nil {
		fmt.Fprintf(&b, "- **Target Kind:** `%s`\n", norm.Estimate.TargetKind)
		fmt.Fprintf(&b, "- **Scope Tier:** `%s`\n", norm.Estimate.ScopeTier)
		fmt.Fprintf(&b, "- **Panel Cap:** %d\n", norm.Estimate.MaxReviewers)
		if len(norm.Estimate.MatchedSignals) > 0 {
			fmt.Fprintf(&b, "- **Matched Signals:** %s\n", strings.Join(norm.Estimate.MatchedSignals, ", "))
		} else {
			b.WriteString("- **Matched Signals:** none\n")
		}
	}
	fmt.Fprintf(&b, "- **Duration:** %s\n", formatDuration(norm.Duration))
	if len(norm.Flagged) > 0 {
		fmt.Fprintf(&b, "- **Summary:** %d Findings (Actionable), %d Concerns (Investigate), %d Observations (Informational), %d Dismissed, %d Flagged\n",
			len(norm.Findings), len(norm.Concerns), len(norm.Observations), len(norm.Dismissed), len(norm.Flagged))
	} else {
		fmt.Fprintf(&b, "- **Summary:** %d Findings (Actionable), %d Concerns (Investigate), %d Observations (Informational), %d Dismissed\n",
			len(norm.Findings), len(norm.Concerns), len(norm.Observations), len(norm.Dismissed))
	}

	if len(norm.Warnings) > 0 {
		b.WriteString("\n### Warnings\n")
		for _, w := range norm.Warnings {
			fmt.Fprintf(&b, "- %s\n", w)
		}
	}

	if len(norm.Findings)+len(norm.Concerns)+len(norm.Observations) > 0 {
		b.WriteString("\n## Triage Summary\n\n")
		b.WriteString("| ID | Tier | Severity | Confidence | Basis | Title | Location |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
		writeTriageRows(&b, "Finding", norm.Findings)
		writeTriageRows(&b, "Concern", norm.Concerns)
		writeTriageRows(&b, "Observation", norm.Observations)
	}

	// 2. Findings (Actionable)
	b.WriteString("\n## Findings (Actionable)\n\n")
	writeTierItems(&b, norm.Findings, false, norm.SourceCharterByID)

	// 3. Concerns (Investigate)
	b.WriteString("\n## Concerns (Investigate)\n\n")
	writeTierItems(&b, norm.Concerns, false, norm.SourceCharterByID)

	// 4. Observations (Informational)
	b.WriteString("\n## Observations (Informational)\n\n")
	writeTierItems(&b, norm.Observations, true, norm.SourceCharterByID)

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
				escapeTableCell(d.Reason),
			)
		}
	}

	return b.String()
}

func writeTierItems(b *strings.Builder, items []review.AdjudicatedItem, omitEmptyFailureScenario bool, sourceCharters map[string]string) {
	if len(items) == 0 {
		b.WriteString("_None._\n")
		return
	}
	for i, item := range items {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(b, "### %s: %s\n", item.ID, itemHeadline(item))
		if item.EvidenceBasis != "" {
			fmt.Fprintf(b, "- **Severity:** `%s` | **Confidence:** `%s` | **Evidence Basis:** `%s` | **Category:** `%s`\n", item.Severity, item.Confidence, item.EvidenceBasis, item.Category)
		} else {
			fmt.Fprintf(b, "- **Severity:** `%s` | **Confidence:** `%s` | **Category:** `%s`\n", item.Severity, item.Confidence, item.Category)
		}
		fmt.Fprintf(b, "- **Location:** `%s`\n", item.Location)
		if strings.TrimSpace(item.VerificationHint) != "" {
			fmt.Fprintf(b, "- **Verification Hint:** %s\n", item.VerificationHint)
		}
		if strings.TrimSpace(item.Title) != "" {
			fmt.Fprintf(b, "- **Finding:** %s\n", item.Finding)
		}
		fmt.Fprintf(b, "- **Evidence:** %s\n", item.Evidence)
		if !omitEmptyFailureScenario || strings.TrimSpace(item.FailureScenario) != "" {
			fmt.Fprintf(b, "- **Failure Scenario:** %s\n", item.FailureScenario)
		}
		fmt.Fprintf(b, "- **Impact:** %s\n", item.Impact)
		fmt.Fprintf(b, "- **Recommendation:** %s\n", item.Recommendation)
		fmt.Fprintf(b, "- **Source Findings:** `%s`\n", formatSourceIDs(item.SourceFindingIDs, sourceCharters))
		fmt.Fprintf(b, "- **Adjudication Rationale:** %s\n", item.AdjudicationRationale)
	}
}
