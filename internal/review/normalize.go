package review

import (
	"fmt"
	"sort"
	"strings"
)

// NormalizeResult returns a canonical, idempotent copy of res with:
//   - all nil slices normalized to non-nil empty slices [] (including nested CoverageAudit slices)
//   - each verdict tier (Findings, Concerns, Observations) sorted deterministically by
//     (SeverityRank, ConfidenceRank, Location, Finding, joined SourceFindingIDs)
//   - sequential A-001.. IDs assigned across Findings -> Concerns -> Observations
//   - Dismissed sorted deterministically by first source_finding_id (then joined IDs, reason)
//   - CoverageAudit.CharterCoverage ordered by res.Charters order
func NormalizeResult(res Result) Result {
	out := res

	out.Charters = cloneStringSlice(res.Charters)
	out.Warnings = cloneStringSlice(res.Warnings)
	out.Estimate = cloneEstimateSummary(res.Estimate)

	out.Findings = cloneAndSortAdjudicated(res.Findings)
	out.Concerns = cloneAndSortAdjudicated(res.Concerns)
	out.Observations = cloneAndSortAdjudicated(res.Observations)

	seq := 1
	for i := range out.Findings {
		out.Findings[i].ID = fmt.Sprintf("A-%03d", seq)
		seq++
	}
	for i := range out.Concerns {
		out.Concerns[i].ID = fmt.Sprintf("A-%03d", seq)
		seq++
	}
	for i := range out.Observations {
		out.Observations[i].ID = fmt.Sprintf("A-%03d", seq)
		seq++
	}

	out.Dismissed = cloneAndSortDismissed(res.Dismissed)
	out.CoverageAudit = normalizeCoverageAudit(res.CoverageAudit, out.Charters)

	if len(res.Flagged) == 0 {
		out.Flagged = []FlaggedOutput{}
	} else {
		out.Flagged = append([]FlaggedOutput(nil), res.Flagged...)
	}

	return out
}

func cloneStringSlice(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	cp := make([]string, len(in))
	copy(cp, in)
	return cp
}

func cloneEstimateSelection(sel EstimateSelection) EstimateSelection {
	return EstimateSelection{
		CharterID:      sel.CharterID,
		Group:          sel.Group,
		Source:         sel.Source,
		Reason:         sel.Reason,
		MatchedSignals: cloneStringSlice(sel.MatchedSignals),
		Provider:       sel.Provider,
		Model:          sel.Model,
		Access:         sel.Access,
	}
}

func cloneEstimateSummary(in *EstimateSummary) *EstimateSummary {
	if in == nil {
		return nil
	}
	out := &EstimateSummary{
		RecommendedMode: in.RecommendedMode,
		EffectiveMode:   in.EffectiveMode,
		TargetKind:      in.TargetKind,
		ScopeTier:       in.ScopeTier,
		MaxReviewers:    in.MaxReviewers,
		MatchedSignals:  cloneStringSlice(in.MatchedSignals),
	}
	if in.Adjudicator != nil {
		adj := cloneEstimateSelection(*in.Adjudicator)
		out.Adjudicator = &adj
	}
	if len(in.Selected) == 0 {
		out.Selected = []EstimateSelection{}
		return out
	}
	out.Selected = make([]EstimateSelection, len(in.Selected))
	for i, sel := range in.Selected {
		out.Selected[i] = cloneEstimateSelection(sel)
	}
	return out
}

func cloneAndSortAdjudicated(in []AdjudicatedItem) []AdjudicatedItem {
	if len(in) == 0 {
		return []AdjudicatedItem{}
	}
	cp := make([]AdjudicatedItem, len(in))
	for i, item := range in {
		item.SourceFindingIDs = cloneStringSlice(item.SourceFindingIDs)
		sort.Strings(item.SourceFindingIDs)
		cp[i] = item
	}
	sort.SliceStable(cp, func(i, j int) bool {
		a, b := cp[i], cp[j]
		if ra, rb := SeverityRank(a.Severity), SeverityRank(b.Severity); ra != rb {
			return ra < rb
		}
		if ra, rb := ConfidenceRank(a.Confidence), ConfidenceRank(b.Confidence); ra != rb {
			return ra < rb
		}
		if a.Location != b.Location {
			return a.Location < b.Location
		}
		if a.Finding != b.Finding {
			return a.Finding < b.Finding
		}
		return strings.Join(a.SourceFindingIDs, ",") < strings.Join(b.SourceFindingIDs, ",")
	})
	return cp
}

func cloneAndSortDismissed(in []DismissedItem) []DismissedItem {
	if len(in) == 0 {
		return []DismissedItem{}
	}
	cp := make([]DismissedItem, len(in))
	for i, d := range in {
		d.SourceFindingIDs = cloneStringSlice(d.SourceFindingIDs)
		sort.Strings(d.SourceFindingIDs)
		cp[i] = d
	}
	sort.SliceStable(cp, func(i, j int) bool {
		a, b := cp[i], cp[j]
		firstA, firstB := "", ""
		if len(a.SourceFindingIDs) > 0 {
			firstA = a.SourceFindingIDs[0]
		}
		if len(b.SourceFindingIDs) > 0 {
			firstB = b.SourceFindingIDs[0]
		}
		if firstA != firstB {
			return firstA < firstB
		}
		joinA := strings.Join(a.SourceFindingIDs, ",")
		joinB := strings.Join(b.SourceFindingIDs, ",")
		if joinA != joinB {
			return joinA < joinB
		}
		return a.Reason < b.Reason
	})
	return cp
}

func normalizeCoverageAudit(audit CoverageAudit, charterOrder []string) CoverageAudit {
	out := CoverageAudit{
		OverallAssessment:    audit.OverallAssessment,
		BlindSpots:           cloneStringSlice(audit.BlindSpots),
		RecommendedFollowups: cloneStringSlice(audit.RecommendedFollowups),
	}
	if len(audit.CharterCoverage) == 0 {
		out.CharterCoverage = []CharterCoverage{}
		return out
	}

	rank := make(map[string]int, len(charterOrder))
	for i, id := range charterOrder {
		rank[id] = i
	}
	cp := make([]CharterCoverage, len(audit.CharterCoverage))
	copy(cp, audit.CharterCoverage)
	sort.SliceStable(cp, func(i, j int) bool {
		ri, oki := rank[cp[i].CharterID]
		rj, okj := rank[cp[j].CharterID]
		if oki && okj {
			return ri < rj
		}
		if oki != okj {
			return oki
		}
		return cp[i].CharterID < cp[j].CharterID
	})
	out.CharterCoverage = cp
	return out
}
