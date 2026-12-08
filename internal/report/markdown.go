// Package report implements Stage 5 of the Skeptics' Room protocol:
// deterministic 3-tier Markdown rendering, versioned JSON artifact
// serialization, and --fail-on severity threshold evaluation.
package report

import (
	"fmt"
	"strings"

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
	fmt.Fprintf(&b, "- **Duration:** %dms\n", norm.Duration.Milliseconds())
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

	// 2. Findings (Actionable)
	b.WriteString("\n## Findings (Actionable)\n\n")
	writeTierItems(&b, norm.Findings, false)

	// 3. Concerns (Investigate)
	b.WriteString("\n## Concerns (Investigate)\n\n")
	writeTierItems(&b, norm.Concerns, false)

	// 4. Observations (Informational)
	b.WriteString("\n## Observations (Informational)\n\n")
	writeTierItems(&b, norm.Observations, true)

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
				escapeTableCell(strings.Join(d.SourceFindingIDs, ", ")),
				escapeTableCell(d.Reason),
			)
		}
	}

	return b.String()
}

func writeTierItems(b *strings.Builder, items []review.AdjudicatedItem, omitEmptyFailureScenario bool) {
	if len(items) == 0 {
		b.WriteString("_None._\n")
		return
	}
	for i, item := range items {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(b, "### %s: %s\n", item.ID, item.Finding)
		if item.EvidenceBasis != "" {
			fmt.Fprintf(b, "- **Severity:** `%s` | **Confidence:** `%s` | **Evidence Basis:** `%s` | **Category:** `%s`\n", item.Severity, item.Confidence, item.EvidenceBasis, item.Category)
		} else {
			fmt.Fprintf(b, "- **Severity:** `%s` | **Confidence:** `%s` | **Category:** `%s`\n", item.Severity, item.Confidence, item.Category)
		}
		fmt.Fprintf(b, "- **Location:** `%s`\n", item.Location)
		fmt.Fprintf(b, "- **Evidence:** %s\n", item.Evidence)
		if !omitEmptyFailureScenario || strings.TrimSpace(item.FailureScenario) != "" {
			fmt.Fprintf(b, "- **Failure Scenario:** %s\n", item.FailureScenario)
		}
		fmt.Fprintf(b, "- **Impact:** %s\n", item.Impact)
		fmt.Fprintf(b, "- **Recommendation:** %s\n", item.Recommendation)
		if strings.TrimSpace(item.VerificationHint) != "" {
			fmt.Fprintf(b, "- **Verification Hint:** %s\n", item.VerificationHint)
		}
		fmt.Fprintf(b, "- **Source Findings:** `%s`\n", strings.Join(item.SourceFindingIDs, ", "))
		fmt.Fprintf(b, "- **Adjudication Rationale:** %s\n", item.AdjudicationRationale)
	}
}
