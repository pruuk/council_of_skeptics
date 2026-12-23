package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	adjudicatorRoleID           = "adjudicator"
	degradedConcernIDPrefix     = "A-DEGRADED-"
	stage4RepairDeadlineReserve = 15 * time.Second
	maxRepairRetriesLimit       = 3
	maxTimeoutRetriesLimit      = 1
)

type resolvedRole struct {
	RoleProvider
	ToolPolicy   provider.ToolPolicy
	ToolsEnabled bool
}

func resolveRoleProvider(req Request, roleID string) RoleProvider {
	if rp, ok := req.RoleProviders[roleID]; ok && rp.Provider != nil {
		if rp.Timeout == 0 {
			rp.Timeout = req.Timeout
		}
		if rp.RepairTimeout == 0 {
			rp.RepairTimeout = rp.Timeout
		}
		return rp
	}
	return RoleProvider{
		Provider:      req.Provider,
		Model:         req.Model,
		Timeout:       req.Timeout,
		RepairTimeout: req.Timeout,
	}
}

func effectiveMaxRepairRetries(req Request) int {
	if req.MaxRepairRetries == nil {
		return 1
	}
	return *req.MaxRepairRetries
}

func effectiveMaxTimeoutRetries(req Request) int {
	if req.MaxTimeoutRetries == nil {
		return 1
	}
	return *req.MaxTimeoutRetries
}

func resolveActiveRoles(req Request) (map[string]resolvedRole, bool, error) {
	roles := make(map[string]resolvedRole, len(req.Charters)+1)
	anyInline := false

	resolveOne := func(roleID string) error {
		rp := resolveRoleProvider(req, roleID)
		tp, err := ResolveToolPolicy(req.Mode, req.AccessPolicy, rp.Provider.Capabilities().SupportsReadOnlyTools)
		if err != nil {
			return err
		}
		toolsEnabled := tp == provider.ToolPolicyReadOnly
		if !toolsEnabled {
			anyInline = true
		}
		roles[roleID] = resolvedRole{
			RoleProvider: rp,
			ToolPolicy:   tp,
			ToolsEnabled: toolsEnabled,
		}
		return nil
	}

	for _, c := range req.Charters {
		if err := resolveOne(c.ID); err != nil {
			return nil, false, err
		}
	}
	if err := resolveOne(adjudicatorRoleID); err != nil {
		return nil, false, err
	}
	return roles, anyInline, nil
}

func summarizeProviders(roleIDs []string, roleConfigs map[string]resolvedRole) string {
	seen := make(map[string]struct{}, len(roleIDs))
	names := make([]string, 0, len(roleIDs))
	for _, id := range roleIDs {
		rc, ok := roleConfigs[id]
		if !ok || rc.Provider == nil {
			continue
		}
		name := rc.Provider.Name()
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	sort.Strings(names)
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	default:
		return fmt.Sprintf("mixed (%s)", strings.Join(names, ", "))
	}
}

func summarizeModels(roleIDs []string, roleConfigs map[string]resolvedRole, observed map[string]string) string {
	if len(roleIDs) == 0 {
		return ""
	}

	allUniformProvider := true
	firstProvider := ""
	allUnconfiguredModel := true
	nonEmptyModels := make(map[string]struct{})
	anyEmptyEffective := false

	for _, id := range roleIDs {
		rc := roleConfigs[id]
		pName := ""
		if rc.Provider != nil {
			pName = rc.Provider.Name()
		}
		if firstProvider == "" {
			firstProvider = pName
		} else if pName != firstProvider {
			allUniformProvider = false
		}
		if rc.Model != "" {
			allUnconfiguredModel = false
		}

		eff := observed[id]
		if eff == "" {
			eff = rc.Model
		}
		if eff == "" {
			anyEmptyEffective = true
		} else {
			nonEmptyModels[eff] = struct{}{}
		}
	}

	if len(nonEmptyModels) != 1 {
		return ""
	}
	if anyEmptyEffective && !(allUniformProvider && allUnconfiguredModel) {
		return ""
	}
	for m := range nonEmptyModels {
		return m
	}
	return ""
}

// Run executes Stages 2–4 of the Skeptics' Room protocol (Independent
// Investigation, Anonymized Challenge Round, Single-Pass Adjudication &
// Coverage Audit) and returns a canonical normalized Result.
func Run(ctx context.Context, req Request) (Result, error) {
	start := time.Now()
	if err := validateRequest(req); err != nil {
		return Result{}, err
	}
	if req.SectionedPlan != nil {
		return runSectioned(ctx, req, start)
	}

	diag := newDiagLogger(req.Stderr)
	roleConfigs, anyInline, err := resolveActiveRoles(req)
	if err != nil {
		return Result{}, err
	}
	maxRepairRetries := effectiveMaxRepairRetries(req)

	if req.Estimate != nil {
		sigNote := "none"
		if len(req.Estimate.MatchedSignals) > 0 {
			sigNote = strings.Join(req.Estimate.MatchedSignals, ",")
		}
		diag.log(diagEvent{
			Stage:  "estimate",
			Status: "ok",
			Note: fmt.Sprintf(
				"recommended_mode=%s effective_mode=%s target_kind=%s scope_tier=%s max_reviewers=%d selected=%d signals=%s",
				req.Estimate.RecommendedMode,
				req.Estimate.EffectiveMode,
				req.Estimate.TargetKind,
				req.Estimate.ScopeTier,
				req.Estimate.MaxReviewers,
				len(req.Estimate.Selected),
				sigNote,
			),
		})
	}

	selectedCharterIDs := make([]string, len(req.Charters))
	for i, c := range req.Charters {
		selectedCharterIDs[i] = c.ID
	}

	// Always seed warnings with caller-supplied initial warnings (e.g. explicit
	// timeout warnings), Stage 1 manifest truncations, and Stage 1 manifest
	// warnings so they are never silent.
	warnings := make([]string, 0, len(req.InitialWarnings)+len(req.Workspace.Manifest.Truncations)+len(req.Workspace.Manifest.Warnings))
	for _, w := range req.InitialWarnings {
		warnings = append(warnings, w)
		diag.logWarning("stage1", w)
	}
	for _, tr := range req.Workspace.Manifest.Truncations {
		warnings = append(warnings, tr)
		diag.logWarning("stage1", tr)
	}
	for _, mw := range req.Workspace.Manifest.Warnings {
		warnings = append(warnings, mw)
		diag.logWarning("stage1", mw)
	}

	// Upfront inline pre-check whenever ANY active role resolves to ToolPolicyNone
	// so primary-evidence budget errors fail fast once before Stage 2 fan-out and
	// inline truncation warnings are surfaced.
	if anyInline {
		prePack, err := req.Workspace.InlinePack(0)
		if err != nil {
			return Result{}, err
		}
		for _, w := range prePack.Warnings {
			warnings = append(warnings, w)
			diag.logWarning("stage1", w)
		}
		if prePack.Truncated && len(prePack.Warnings) == 0 {
			msg := "inline evidence pack truncated due to inline byte budget"
			warnings = append(warnings, msg)
			diag.logWarning("stage1", msg)
		}
	}

	// Stage 2: Parallel Independent Investigation.
	emitProgress(req.OnProgress, ProgressEvent{
		Stage:   "stage2",
		Message: fmt.Sprintf("Running Stage 2 independent investigation (%d reviewers)", len(req.Charters)),
	})
	s2, err := runStage2(ctx, req, diag, roleConfigs, maxRepairRetries)
	if err != nil {
		return Result{}, err
	}

	observedModels := s2.observedModels
	for _, w := range s2.warnings {
		warnings = append(warnings, w)
		diag.logWarning("stage2", w)
	}

	flagged := make([]FlaggedOutput, 0, len(s2.flagged))
	flagged = append(flagged, s2.flagged...)

	validStage2Charters := make([]charter.Charter, 0, len(req.Charters))
	var rawFindings []IndexedFinding
	var taskQuestionChecks []AnonymizedTaskCheck
	for i, c := range req.Charters {
		out, ok := s2.valid[c.ID]
		if !ok {
			continue
		}
		validStage2Charters = append(validStage2Charters, c)
		for _, f := range out.Findings {
			rawFindings = append(rawFindings, IndexedFinding{
				CharterID: c.ID,
				Finding:   f,
			})
		}
		slotID := fmt.Sprintf("R-%02d", i+1)
		for _, chk := range out.TaskQuestionChecks {
			taskQuestionChecks = append(taskQuestionChecks, AnonymizedTaskCheck{
				ReviewerSlot: slotID,
				Question:     chk.Question,
				Status:       chk.Status,
				Note:         chk.Note,
			})
		}
	}

	minQuorum := (len(req.Charters) + 1) / 2
	// Apply the quorum guard only when Stage 2 experienced at least one timeout.
	// When no reviewer timed out, preserve the M2 contract: fail only if ALL
	// reviewers produced unrepairable output (partial unrepairable runs still complete).
	if (len(s2.timedOut) > 0 && len(validStage2Charters) < minQuorum) || len(validStage2Charters) == 0 {
		var quorumErr error
		if len(s2.timedOut) > 0 {
			cfgTimeout := summarizeTimeouts(s2.timedOutConfigs)
			if len(s2.unrepairable) > 0 {
				quorumErr = fmt.Errorf(
					"stage2: insufficient quorum (%d/%d valid, need >= %d): timed_out=[%s], unrepairable=[%s] (configured timeout %s); raise timeout to allow more time: %w",
					len(validStage2Charters), len(req.Charters), minQuorum,
					strings.Join(s2.timedOut, ", "),
					strings.Join(s2.unrepairable, ", "),
					cfgTimeout,
					provider.ErrTimeout,
				)
			} else {
				quorumErr = fmt.Errorf(
					"stage2: insufficient quorum (%d/%d valid, need >= %d): timed_out=[%s] (configured timeout %s); raise timeout to allow more time: %w",
					len(validStage2Charters), len(req.Charters), minQuorum,
					strings.Join(s2.timedOut, ", "),
					cfgTimeout,
					provider.ErrTimeout,
				)
			}
		} else {
			quorumErr = fmt.Errorf("stage2: all %d selected reviewer(s) produced unrepairable output", len(req.Charters))
		}
		diag.log(diagEvent{
			Stage:    "stage2",
			Provider: summarizeProviders(selectedCharterIDs, roleConfigs),
			Model:    summarizeModels(selectedCharterIDs, roleConfigs, observedModels),
			Status:   "error",
			Err:      quorumErr,
		})
		return Result{}, quorumErr
	}

	indexedFindings := sortAndIndexFindingsWithPrefix(rawFindings, "F")
	return finalizeStage34Tail(stage34TailParams{
		req:                     req,
		diag:                    diag,
		start:                   start,
		selectedCharterIDs:      selectedCharterIDs,
		roleConfigs:             roleConfigs,
		observedModels:          observedModels,
		indexedFindings:         indexedFindings,
		stage3Participants:      validStage2Charters,
		s2TimedOut:              s2.timedOut,
		flagged:                 flagged,
		warnings:                warnings,
		adjudicatorToolsEnabled: roleConfigs[adjudicatorRoleID].ToolsEnabled,
		runS3: func(validFindingIDs map[string]struct{}) (stage3Outcome, error) {
			return runStage3(ctx, req, diag, validStage2Charters, indexedFindings, validFindingIDs, roleConfigs, maxRepairRetries)
		},
		runS4: func(indexedS3 []IndexedFinding, validFindingIDs map[string]struct{}, stage3Challenges []CharterChallenges, flagged []FlaggedOutput, warnings []string, stage3TimedOut []string, liteStage3Skipped bool) (Stage4Output, []string, string, []Severity, error) {
			return runStage4(ctx, req, diag, selectedCharterIDs, indexedFindings, taskQuestionChecks, indexedS3, validFindingIDs, stage3Challenges, flagged, warnings, s2.timedOut, stage3TimedOut, liteStage3Skipped, roleConfigs[adjudicatorRoleID], maxRepairRetries)
		},
	})
}

type stage34TailParams struct {
	req                     Request
	diag                    *diagLogger
	start                   time.Time
	selectedCharterIDs      []string
	roleConfigs             map[string]resolvedRole
	observedModels          map[string]string
	indexedFindings         []IndexedFinding
	stage3Participants      []charter.Charter
	s2TimedOut              []string
	flagged                 []FlaggedOutput
	warnings                []string
	adjudicatorToolsEnabled bool
	extraAuditBlindSpots    []string
	runS3                   func(validFindingIDs map[string]struct{}) (stage3Outcome, error)
	runS4                   func(indexedS3 []IndexedFinding, validFindingIDs map[string]struct{}, stage3Challenges []CharterChallenges, flagged []FlaggedOutput, warnings []string, stage3TimedOut []string, liteStage3Skipped bool) (Stage4Output, []string, string, []Severity, error)
}

func finalizeStage34Tail(p stage34TailParams) (Result, error) {
	validFindingIDs := make(map[string]struct{}, len(p.indexedFindings))
	sourceBasis := make(map[string]EvidenceBasis, len(p.indexedFindings))
	var sourceCharters map[string]string
	if len(p.indexedFindings) > 0 {
		sourceCharters = make(map[string]string, len(p.indexedFindings))
	}
	for _, f := range p.indexedFindings {
		validFindingIDs[f.ID] = struct{}{}
		sourceBasis[f.ID] = f.EvidenceBasis
		sourceCharters[f.ID] = f.CharterID
	}

	flagged := p.flagged
	warnings := p.warnings
	observedModels := p.observedModels

	// Stage 3: Parallel Anonymized Challenge Round (or clean short-circuit).
	var stage3Challenges []CharterChallenges
	var indexedS3 []IndexedFinding
	var stage3TimedOut []string
	var allStage3TimedOut bool
	liteSkipped := false
	if len(p.indexedFindings) == 0 || len(p.stage3Participants) < 2 {
		reason := "no Stage 2 findings to challenge"
		if len(p.indexedFindings) > 0 {
			reason = fmt.Sprintf("fewer than 2 valid Stage 2 reviewers (%d)", len(p.stage3Participants))
		}
		p.diag.log(diagEvent{
			Stage:  "stage3",
			Status: "skipped",
			Note:   reason,
		})
	} else if p.req.Lite {
		liteSkipped = true
		p.diag.log(diagEvent{
			Stage:  "stage3",
			Status: "skipped",
			Note:   "lite mode (stage3 skipped)",
		})
		emitProgress(p.req.OnProgress, ProgressEvent{
			Stage:   "stage3",
			Message: "Stage 3 skipped (lite mode)",
		})
	} else {
		emitProgress(p.req.OnProgress, ProgressEvent{
			Stage:   "stage3",
			Message: fmt.Sprintf("Running Stage 3 anonymized challenge round (%d findings, %d reviewers)", len(p.indexedFindings), len(p.stage3Participants)),
		})
		s3, err := p.runS3(validFindingIDs)
		if err != nil {
			return Result{}, err
		}
		stage3Challenges = s3.challenges
		stage3TimedOut = s3.timedOut
		flagged = append(flagged, s3.flagged...)
		for _, w := range s3.warnings {
			warnings = append(warnings, w)
			p.diag.logWarning("stage3", w)
		}
		if len(s3.newFindings) > 0 {
			indexedS3 = sortAndIndexFindingsWithPrefix(s3.newFindings, "S3")
			if len(indexedS3) > maxTotalStage3NewFindings {
				dropped := indexedS3[maxTotalStage3NewFindings:]
				indexedS3 = indexedS3[:maxTotalStage3NewFindings]
				msg := formatS3TruncationWarning(dropped, maxTotalStage3NewFindings)
				warnings = append(warnings, msg)
				p.diag.logWarning("stage3", msg)
			}
			for _, f := range indexedS3 {
				validFindingIDs[f.ID] = struct{}{}
				sourceBasis[f.ID] = f.EvidenceBasis
				if sourceCharters == nil {
					sourceCharters = make(map[string]string, len(indexedS3))
				}
				sourceCharters[f.ID] = f.CharterID
			}
		}
		if len(stage3TimedOut) > 0 && len(stage3TimedOut) == len(p.stage3Participants) {
			allStage3TimedOut = true
			msg := "all Stage 3 challengers timed out; challenge round skipped"
			warnings = append(warnings, msg)
			p.diag.logWarning("stage3", msg)
		}
		for id, m := range s3.observedModels {
			if m != "" && observedModels[id] == "" {
				observedModels[id] = m
			}
		}
	}

	// Stage 4: Single-Pass Adjudication & Coverage Audit.
	emitProgress(p.req.OnProgress, ProgressEvent{
		Stage:   "stage4",
		Message: "Running Stage 4 adjudication and coverage audit",
	})
	stage4Out, stage4Warnings, stage4Model, degradedDroppedSeverities, err := p.runS4(indexedS3, validFindingIDs, stage3Challenges, flagged, warnings, stage3TimedOut, liteSkipped)
	if err != nil {
		return Result{}, err
	}
	for _, w := range stage4Warnings {
		warnings = append(warnings, w)
		p.diag.logWarning("stage4", w)
	}
	if stage4Model != "" {
		observedModels[adjudicatorRoleID] = stage4Model
	}
	enforceEvidenceBasisProvenance(&stage4Out, sourceBasis, p.adjudicatorToolsEnabled)
	enforceDegradationAudit(&stage4Out.CoverageAudit, p.s2TimedOut, stage3TimedOut)
	if allStage3TimedOut {
		appendUniqueString(&stage4Out.CoverageAudit.BlindSpots, "All Stage 3 challengers timed out")
	}
	if liteSkipped {
		appendUniqueString(&stage4Out.CoverageAudit.BlindSpots, "Stage 3 anonymized cross-challenge skipped (lite mode)")
	}
	for _, bs := range p.extraAuditBlindSpots {
		appendUniqueString(&stage4Out.CoverageAudit.BlindSpots, bs)
	}

	activeRoleIDs := make([]string, 0, len(p.selectedCharterIDs)+1)
	activeRoleIDs = append(activeRoleIDs, p.selectedCharterIDs...)
	activeRoleIDs = append(activeRoleIDs, adjudicatorRoleID)

	var ruleAliases map[string]string
	for _, sf := range p.req.Workspace.Manifest.StagedFiles {
		if sf.Role == evidence.RoleRules && sf.DisplayPath != "" {
			if ruleAliases == nil {
				ruleAliases = make(map[string]string)
			}
			ruleAliases[sf.RelPath] = sf.DisplayPath
		}
	}

	res := Result{
		Mode:              p.req.Mode,
		Lite:              p.req.Lite,
		TargetSummary:     p.req.TargetSummary,
		Provider:          summarizeProviders(activeRoleIDs, p.roleConfigs),
		Model:             summarizeModels(activeRoleIDs, p.roleConfigs, observedModels),
		Charters:          p.selectedCharterIDs,
		Estimate:          p.req.Estimate,
		Duration:          time.Since(p.start),
		CompletedAt:       time.Now().UTC(),
		Warnings:          warnings,
		Findings:          stage4Out.Findings,
		Concerns:          stage4Out.Concerns,
		Observations:      stage4Out.Observations,
		Dismissed:         stage4Out.Dismissed,
		CoverageAudit:             stage4Out.CoverageAudit,
		Flagged:                   flagged,
		SourceCharterByID:         sourceCharters,
		RuleAliases:               ruleAliases,
		DegradedDroppedSeverities: degradedDroppedSeverities,
	}
	normRes, cappedIDs := normalizeResult(res)
	if len(cappedIDs) > 0 {
		msg := fmt.Sprintf("capped confidence from high to medium for target_text_only item(s): %s", strings.Join(cappedIDs, ", "))
		normRes.Warnings = append(normRes.Warnings, msg)
		p.diag.logWarning("stage4", msg)
	}
	return normRes, nil
}

func emitProgress(fn func(ProgressEvent), ev ProgressEvent) {
	if fn != nil {
		fn(ev)
	}
}

func formatConfiguredTimeout(d time.Duration) string {
	if d > 0 {
		return d.String()
	}
	return "default"
}

func summarizeTimeouts(vals []string) string {
	seen := make(map[string]struct{}, len(vals))
	unique := make([]string, 0, len(vals))
	for _, v := range vals {
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		unique = append(unique, v)
	}
	if len(unique) == 0 {
		return "default"
	}
	return strings.Join(unique, ", ")
}

func appendUniqueString(slice *[]string, entry string) {
	for _, existing := range *slice {
		if existing == entry {
			return
		}
	}
	*slice = append(*slice, entry)
}

// enforceEvidenceBasisProvenance prevents a no-tools Stage 4 adjudicator from
// upgrading or merge-laundering any target_text_only source finding into
// verified_source. When adjudicatorToolsEnabled is true (CAR), Stage 4's label
// is authoritative because the adjudicator can inspect staged source directly.
func enforceEvidenceBasisProvenance(out *Stage4Output, sourceBasis map[string]EvidenceBasis, adjudicatorToolsEnabled bool) {
	if out == nil || adjudicatorToolsEnabled {
		return
	}
	apply := func(items []AdjudicatedItem) {
		for i := range items {
			for _, srcID := range items[i].SourceFindingIDs {
				if sourceBasis[srcID] == EvidenceBasisTargetTextOnly {
					items[i].EvidenceBasis = EvidenceBasisTargetTextOnly
					break
				}
			}
		}
	}
	apply(out.Findings)
	apply(out.Concerns)
	apply(out.Observations)
}

// enforceDegradationAudit deterministically reconciles Stage 4's CoverageAudit
// with Stage 2 and Stage 3 reviewer timeouts so timed-out charters are never
// misreported as "covered" and timeout blind spots are always surfaced.
func enforceDegradationAudit(audit *CoverageAudit, s2TimedOut, s3TimedOut []string) {
	if audit == nil {
		return
	}
	if len(s2TimedOut) == 0 && len(s3TimedOut) == 0 {
		return
	}

	idxByCharter := make(map[string]int, len(audit.CharterCoverage))
	for i, cc := range audit.CharterCoverage {
		idxByCharter[cc.CharterID] = i
	}

	for _, id := range s2TimedOut {
		if i, ok := idxByCharter[id]; ok {
			audit.CharterCoverage[i].Status = CoverageGap
			if strings.TrimSpace(audit.CharterCoverage[i].Notes) == "" {
				audit.CharterCoverage[i].Notes = fmt.Sprintf("Charter %s timed out during Stage 2 independent investigation.", id)
			} else if !strings.Contains(strings.ToLower(audit.CharterCoverage[i].Notes), "timed out") {
				audit.CharterCoverage[i].Notes = strings.TrimSpace(audit.CharterCoverage[i].Notes) + " (Timed out in Stage 2; coverage enforced as gap.)"
			}
		} else {
			idxByCharter[id] = len(audit.CharterCoverage)
			audit.CharterCoverage = append(audit.CharterCoverage, CharterCoverage{
				CharterID: id,
				Status:    CoverageGap,
				Notes:     fmt.Sprintf("Charter %s timed out during Stage 2 independent investigation.", id),
			})
		}
		appendUniqueString(&audit.BlindSpots, fmt.Sprintf("Charter %s timed out in Stage 2", id))
	}

	for _, id := range s3TimedOut {
		appendUniqueString(&audit.BlindSpots, fmt.Sprintf("Charter %s timed out in Stage 3", id))
	}
}

func validateRequest(req Request) error {
	if req.Workspace == nil || req.Workspace.Dir == "" {
		return fmt.Errorf("%w: workspace must not be nil", secerr.ErrValidation)
	}
	if req.Provider == nil {
		return fmt.Errorf("%w: provider must not be nil", secerr.ErrValidation)
	}
	if req.SectionedPlan != nil {
		if req.TargetKind != charter.TargetCopy {
			return fmt.Errorf("%w: sectioned orchestration is only allowed for TargetCopy reviews (got %q)", secerr.ErrValidation, req.TargetKind)
		}
		if len(req.SectionedPlan.Sections) < 2 {
			return fmt.Errorf("%w: sectioned plan requires at least 2 sections (got %d)", secerr.ErrValidation, len(req.SectionedPlan.Sections))
		}
		if len(req.SectionedPlan.Assignments) == 0 {
			return fmt.Errorf("%w: sectioned plan must include at least one charter assignment", secerr.ErrValidation)
		}
	}
	if err := req.Mode.Validate(); err != nil {
		return err
	}
	accessPolicy := req.AccessPolicy
	if accessPolicy == "" {
		accessPolicy = AccessAuto
	}
	if _, err := ParseAccessPolicy(string(accessPolicy)); err != nil {
		return err
	}
	if req.MaxConcurrency < 0 {
		return fmt.Errorf("%w: max concurrency must be >= 0 (got %d)", secerr.ErrValidation, req.MaxConcurrency)
	}
	if req.MaxRepairRetries != nil && (*req.MaxRepairRetries < 0 || *req.MaxRepairRetries > maxRepairRetriesLimit) {
		return fmt.Errorf("%w: max repair retries %d out of valid range [0, %d]", secerr.ErrValidation, *req.MaxRepairRetries, maxRepairRetriesLimit)
	}
	if req.MaxTimeoutRetries != nil && (*req.MaxTimeoutRetries < 0 || *req.MaxTimeoutRetries > maxTimeoutRetriesLimit) {
		return fmt.Errorf("%w: max timeout retries %d out of valid range [0, %d]", secerr.ErrValidation, *req.MaxTimeoutRetries, maxTimeoutRetriesLimit)
	}
	for roleID, rp := range req.RoleProviders {
		if rp.Timeout < 0 {
			return fmt.Errorf("%w: role %q timeout must be >= 0 (got %v)", secerr.ErrValidation, roleID, rp.Timeout)
		}
		if rp.RepairTimeout < 0 {
			return fmt.Errorf("%w: role %q repair timeout must be >= 0 (got %v)", secerr.ErrValidation, roleID, rp.RepairTimeout)
		}
	}
	if len(req.Charters) == 0 {
		return fmt.Errorf("%w: at least one charter must be selected", secerr.ErrValidation)
	}
	seen := make(map[string]struct{}, len(req.Charters))
	for _, c := range req.Charters {
		if strings.TrimSpace(c.ID) == "" {
			return fmt.Errorf("%w: charter id must not be empty", secerr.ErrValidation)
		}
		if _, dup := seen[c.ID]; dup {
			return fmt.Errorf("%w: duplicate charter id %q", secerr.ErrValidation, c.ID)
		}
		seen[c.ID] = struct{}{}
		if charter.CopyDomainMismatch(c.Targets, req.TargetKind) {
			return fmt.Errorf(
				"%w: charter %q (targets=%q) is incompatible with review target kind %q",
				secerr.ErrValidation, c.ID, c.Targets, req.TargetKind,
			)
		}
		if err := ValidateCharterPromptBudget(c, req.Mode, req.TargetKind); err != nil {
			return err
		}
		rp := resolveRoleProvider(req, c.ID)
		if _, err := ResolveToolPolicy(req.Mode, accessPolicy, rp.Provider.Capabilities().SupportsReadOnlyTools); err != nil {
			return fmt.Errorf("role %q (%s): %w", c.ID, rp.Provider.Name(), err)
		}
	}
	adjRP := resolveRoleProvider(req, adjudicatorRoleID)
	if _, err := ResolveToolPolicy(req.Mode, accessPolicy, adjRP.Provider.Capabilities().SupportsReadOnlyTools); err != nil {
		return fmt.Errorf("role %q (%s): %w", adjudicatorRoleID, adjRP.Provider.Name(), err)
	}
	if err := ValidateStage4PromptBudget(req.Mode, req.TargetKind); err != nil {
		return err
	}
	if req.SectionedPlan != nil {
		if err := ValidateSectionedPromptBudgets(req.Charters, req.Mode, len(req.SectionedPlan.Sections)); err != nil {
			return err
		}
	}
	return nil
}

func buildEvidenceContext(ws *evidence.StagedWorkspace, toolsEnabled bool) (string, error) {
	evCtx, _, err := buildEvidenceContextWithBudget(ws, toolsEnabled, 0)
	return evCtx, err
}

func buildEvidenceContextWithBudget(ws *evidence.StagedWorkspace, toolsEnabled bool, maxBytes int64) (string, bool, error) {
	if toolsEnabled {
		summary, err := BuildManifestSummary(ws.Manifest)
		return summary, false, err
	}

	var trPrefix string
	if trBlock := formatStagingTruncations(ws.Manifest.Truncations); trBlock != "" {
		framed, err := WrapUntrustedData("staging truncations", trBlock)
		if err != nil {
			return "", false, err
		}
		trPrefix = framed + "\n\n"
	}

	if maxBytes <= 0 {
		pack, err := ws.InlinePack(0)
		if err != nil {
			return "", false, err
		}
		return trPrefix + pack.Text, pack.Truncated, nil
	}

	packBudget := maxBytes - int64(len(trPrefix))
	if packBudget <= 0 {
		return "", false, fmt.Errorf("%w: inline evidence budget %d bytes exhausted by staging truncations prefix (%d bytes)", secerr.ErrValidation, maxBytes, len(trPrefix))
	}

	pack, truncated, err := ws.InlinePackBounded(packBudget)
	if err != nil {
		return "", false, err
	}
	return trPrefix + pack.Text, truncated, nil
}

func sortAndIndexFindingsWithPrefix(in []IndexedFinding, prefix string) []IndexedFinding {
	out := make([]IndexedFinding, len(in))
	copy(out, in)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ra, rb := SeverityRank(a.Severity), SeverityRank(b.Severity); ra != rb {
			return ra < rb
		}
		ca := ConfidenceRank(calibratedConfidence(a.EvidenceBasis, a.Confidence))
		cb := ConfidenceRank(calibratedConfidence(b.EvidenceBasis, b.Confidence))
		if ca != cb {
			return ca < cb
		}
		if a.CharterID != b.CharterID {
			return a.CharterID < b.CharterID
		}
		if a.Location != b.Location {
			return a.Location < b.Location
		}
		if a.Finding.Finding != b.Finding.Finding {
			return a.Finding.Finding < b.Finding.Finding
		}
		return a.Evidence < b.Evidence
	})
	for i := range out {
		out[i].ID = fmt.Sprintf("%s-%03d", prefix, i+1)
	}
	return out
}

func formatS3TruncationWarning(dropped []IndexedFinding, limit int) string {
	shown := len(dropped)
	if shown > maxWarningTitles {
		shown = maxWarningTitles
	}
	entries := make([]string, 0, shown+1)
	for i := 0; i < shown; i++ {
		d := dropped[i]
		entries = append(entries, fmt.Sprintf("%s: %s", d.CharterID, TruncateUTF8(d.Finding.Finding, maxWarningTitleBytes)))
	}
	if len(dropped) > shown {
		entries = append(entries, fmt.Sprintf("... (+%d more)", len(dropped)-shown))
	}
	return fmt.Sprintf(
		"stage3 truncated global new_findings to %d (dropped %d: %s)",
		limit, len(dropped), strings.Join(entries, "; "),
	)
}

type stage2Outcome struct {
	valid           map[string]Stage2Output
	flagged         []FlaggedOutput
	timedOut        []string
	timedOutConfigs []string
	unrepairable    []string
	warnings        []string
	observedModels  map[string]string
}

func runStage2(
	ctx context.Context,
	req Request,
	diag *diagLogger,
	roleConfigs map[string]resolvedRole,
	maxRepairRetries int,
) (stage2Outcome, error) {
	stageCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	var sem chan struct{}
	if req.MaxConcurrency > 0 && req.MaxConcurrency < len(req.Charters) {
		sem = make(chan struct{}, req.MaxConcurrency)
	}

	type slot struct {
		ok         bool
		output     Stage2Output
		flagged    *FlaggedOutput
		model      string
		timedOut   bool
		elapsed    time.Duration
		cfgTimeout string
	}
	slots := make([]slot, len(req.Charters))
	schema := Stage2Schema()

	var progressMu sync.Mutex
	completedCount := 0
	timedOutCount := 0
	total := len(req.Charters)
	recordProgress := func(timedOut bool) {
		progressMu.Lock()
		defer progressMu.Unlock()
		if stageCtx.Err() != nil {
			return
		}
		if timedOut {
			timedOutCount++
		} else {
			completedCount++
		}
		if req.OnProgress != nil {
			var msg string
			if timedOutCount > 0 {
				msg = fmt.Sprintf("Stage 2: %d/%d reviewers done (%d timed out)", completedCount, total, timedOutCount)
			} else {
				msg = fmt.Sprintf("Stage 2: %d/%d reviewers done", completedCount, total)
			}
			req.OnProgress(ProgressEvent{
				Stage:     "stage2",
				Message:   msg,
				Completed: completedCount,
				Total:     total,
				TimedOut:  timedOutCount,
			})
		}
	}

	var wg sync.WaitGroup
	for i, c := range req.Charters {
		i, c := i, c
		rc := roleConfigs[c.ID]
		wg.Add(1)
		go func() {
			defer wg.Done()

			if !acquireSemaphore(ctx, stageCtx, sem, diag, "stage2", c.ID, rc.Provider.Name(), rc.Model) {
				return
			}
			if sem != nil {
				defer func() { <-sem }()
			}

			evCtx, err := buildEvidenceContext(req.Workspace, rc.ToolsEnabled)
			if err != nil {
				handleWorkerError(ctx, stageCtx, cancel, diag, "stage2", c.ID, rc.Provider.Name(), rc.Model, 0, err)
				return
			}

			invReq := provider.InvokeRequest{
				SystemPrompt: BuildStage2SystemPrompt(c, req.Mode, rc.ToolsEnabled, req.TargetKind),
				UserPrompt:   BuildStage2UserPrompt(evCtx, rc.ToolsEnabled),
				JSONSchema:   schema,
				ToolPolicy:   rc.ToolPolicy,
				WorkspaceDir: req.Workspace.Dir,
				Model:        rc.Model,
				Timeout:      rc.Timeout,
			}

			callStart := time.Now()
			val, model, flagged, rawForRepair, err := invokeWithTimeoutRetry(
				ctx,
				stageCtx,
				rc.Provider,
				diag,
				"stage2",
				c.ID,
				invReq,
				ValidateStage2,
				"",
				maxRepairRetries,
				effectiveMaxTimeoutRetries(req),
			)
			elapsed := time.Since(callStart)
			if err != nil {
				if errors.Is(err, provider.ErrTimeout) && ctx.Err() == nil && stageCtx.Err() == nil {
					cfgTimeout := formatConfiguredTimeout(rc.Timeout)
					var rawExcerpt string
					if rawForRepair != "" {
						rawExcerpt = ExtractRepairPayload(rawForRepair, ExcerptMaxBytes)
					}
					fo := &FlaggedOutput{
						Stage:      "stage2",
						CharterID:  c.ID,
						Error:      fmt.Sprintf("provider timeout after %s (configured timeout %s); raise timeout to allow more time", elapsed.Round(time.Millisecond), cfgTimeout),
						RawExcerpt: rawExcerpt,
					}
					slots[i] = slot{
						flagged:    fo,
						model:      model,
						timedOut:   true,
						elapsed:    elapsed,
						cfgTimeout: cfgTimeout,
					}
					diag.log(diagEvent{
						Stage:    "stage2",
						Charter:  c.ID,
						Provider: rc.Provider.Name(),
						Model:    model,
						Duration: elapsed,
						Status:   "timeout",
						Err:      err,
						Excerpt:  rawExcerpt,
					})
					recordProgress(true)
					return
				}
				handleWorkerError(ctx, stageCtx, cancel, diag, "stage2", c.ID, rc.Provider.Name(), rc.Model, elapsed, err)
				return
			}
			if flagged != nil {
				slots[i] = slot{flagged: flagged, model: model}
				recordProgress(false)
				return
			}
			slots[i] = slot{ok: true, output: val, model: model}
			recordProgress(false)
		}()
	}

	wg.Wait()

	if stageCtx.Err() != nil {
		return stage2Outcome{}, resolveStageError(ctx, stageCtx)
	}

	out := stage2Outcome{
		valid:          make(map[string]Stage2Output, len(req.Charters)),
		observedModels: make(map[string]string, len(req.Charters)),
	}
	for i, c := range req.Charters {
		s := slots[i]
		if s.model != "" {
			out.observedModels[c.ID] = s.model
		}
		if s.ok {
			out.valid[c.ID] = s.output
		} else if s.flagged != nil {
			out.flagged = append(out.flagged, *s.flagged)
			if s.timedOut {
				out.timedOut = append(out.timedOut, c.ID)
				out.timedOutConfigs = append(out.timedOutConfigs, s.cfgTimeout)
				out.warnings = append(out.warnings, fmt.Sprintf(
					"stage2 charter %s timed out after %s (configured timeout %s); review continued without it",
					c.ID, s.elapsed.Round(time.Millisecond), s.cfgTimeout,
				))
			} else {
				out.unrepairable = append(out.unrepairable, c.ID)
			}
		}
	}
	return out, nil
}

type stage3Outcome struct {
	challenges     []CharterChallenges
	newFindings    []IndexedFinding
	flagged        []FlaggedOutput
	timedOut       []string
	warnings       []string
	observedModels map[string]string
}

type stage3Validated struct {
	output   Stage3Output
	warnings []string
}

func runStage3(
	ctx context.Context,
	req Request,
	diag *diagLogger,
	participants []charter.Charter,
	indexedFindings []IndexedFinding,
	validFindingIDs map[string]struct{},
	roleConfigs map[string]resolvedRole,
	maxRepairRetries int,
) (stage3Outcome, error) {
	anonJSON, err := json.Marshal(AnonymizeFindings(indexedFindings))
	if err != nil {
		return stage3Outcome{}, fmt.Errorf("stage3: marshal anonymized findings for repair context: %w", err)
	}
	repairContext := string(anonJSON)

	stageCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	var sem chan struct{}
	if req.MaxConcurrency > 0 && req.MaxConcurrency < len(participants) {
		sem = make(chan struct{}, req.MaxConcurrency)
	}

	type slot struct {
		ok         bool
		output     Stage3Output
		warnings   []string
		flagged    *FlaggedOutput
		model      string
		timedOut   bool
		elapsed    time.Duration
		cfgTimeout string
	}
	slots := make([]slot, len(participants))
	schema := Stage3Schema()

	var progressMu sync.Mutex
	completedCount := 0
	timedOutCount := 0
	total := len(participants)
	recordProgress := func(timedOut bool) {
		progressMu.Lock()
		defer progressMu.Unlock()
		if stageCtx.Err() != nil {
			return
		}
		if timedOut {
			timedOutCount++
		} else {
			completedCount++
		}
		if req.OnProgress != nil {
			var msg string
			if timedOutCount > 0 {
				msg = fmt.Sprintf("Stage 3: %d/%d reviewers done (%d timed out)", completedCount, total, timedOutCount)
			} else {
				msg = fmt.Sprintf("Stage 3: %d/%d reviewers done", completedCount, total)
			}
			req.OnProgress(ProgressEvent{
				Stage:     "stage3",
				Message:   msg,
				Completed: completedCount,
				Total:     total,
				TimedOut:  timedOutCount,
			})
		}
	}

	var wg sync.WaitGroup
	for i, c := range participants {
		i, c := i, c
		rc := roleConfigs[c.ID]
		wg.Add(1)
		go func() {
			defer wg.Done()

			if !acquireSemaphore(ctx, stageCtx, sem, diag, "stage3", c.ID, rc.Provider.Name(), rc.Model) {
				return
			}
			if sem != nil {
				defer func() { <-sem }()
			}

			evCtx, err := buildEvidenceContext(req.Workspace, rc.ToolsEnabled)
			if err != nil {
				handleWorkerError(ctx, stageCtx, cancel, diag, "stage3", c.ID, rc.Provider.Name(), rc.Model, 0, err)
				return
			}
			userPrompt, err := BuildStage3UserPrompt(evCtx, indexedFindings, rc.ToolsEnabled)
			if err != nil {
				handleWorkerError(ctx, stageCtx, cancel, diag, "stage3", c.ID, rc.Provider.Name(), rc.Model, 0, err)
				return
			}

			invReq := provider.InvokeRequest{
				SystemPrompt: BuildStage3SystemPrompt(c, req.Mode, rc.ToolsEnabled, req.TargetKind),
				UserPrompt:   userPrompt,
				JSONSchema:   schema,
				ToolPolicy:   rc.ToolPolicy,
				WorkspaceDir: req.Workspace.Dir,
				Model:        rc.Model,
				Timeout:      rc.Timeout,
			}

			callStart := time.Now()
			val, model, flagged, rawForRepair, err := invokeWithTimeoutRetry(
				ctx,
				stageCtx,
				rc.Provider,
				diag,
				"stage3",
				c.ID,
				invReq,
				func(raw []byte) (stage3Validated, error) {
					out, warns, verr := validateStage3(raw, validFindingIDs, !rc.ToolsEnabled)
					if verr != nil {
						return stage3Validated{}, verr
					}
					return stage3Validated{output: out, warnings: warns}, nil
				},
				repairContext,
				maxRepairRetries,
				effectiveMaxTimeoutRetries(req),
			)
			elapsed := time.Since(callStart)
			if err != nil {
				if errors.Is(err, provider.ErrTimeout) && ctx.Err() == nil && stageCtx.Err() == nil {
					cfgTimeout := formatConfiguredTimeout(rc.Timeout)
					var rawExcerpt string
					if rawForRepair != "" {
						rawExcerpt = ExtractRepairPayload(rawForRepair, ExcerptMaxBytes)
					}
					fo := &FlaggedOutput{
						Stage:      "stage3",
						CharterID:  c.ID,
						Error:      fmt.Sprintf("provider timeout after %s (configured timeout %s); raise timeout to allow more time", elapsed.Round(time.Millisecond), cfgTimeout),
						RawExcerpt: rawExcerpt,
					}
					slots[i] = slot{
						flagged:    fo,
						model:      model,
						timedOut:   true,
						elapsed:    elapsed,
						cfgTimeout: cfgTimeout,
					}
					diag.log(diagEvent{
						Stage:    "stage3",
						Charter:  c.ID,
						Provider: rc.Provider.Name(),
						Model:    model,
						Duration: elapsed,
						Status:   "timeout",
						Err:      err,
						Excerpt:  rawExcerpt,
					})
					recordProgress(true)
					return
				}
				handleWorkerError(ctx, stageCtx, cancel, diag, "stage3", c.ID, rc.Provider.Name(), rc.Model, elapsed, err)
				return
			}
			if flagged != nil {
				slots[i] = slot{flagged: flagged, model: model}
				recordProgress(false)
				return
			}
			slots[i] = slot{ok: true, output: val.output, warnings: val.warnings, model: model}
			recordProgress(false)
		}()
	}

	wg.Wait()

	if stageCtx.Err() != nil {
		return stage3Outcome{}, resolveStageError(ctx, stageCtx)
	}

	out := stage3Outcome{
		challenges:     make([]CharterChallenges, 0, len(participants)),
		observedModels: make(map[string]string, len(participants)),
	}
	for i, c := range participants {
		s := slots[i]
		if s.model != "" {
			out.observedModels[c.ID] = s.model
		}
		if s.ok {
			out.challenges = append(out.challenges, CharterChallenges{
				CharterID:  c.ID,
				Challenges: nonNilSlice(s.output.Challenges),
			})
			for _, w := range s.warnings {
				out.warnings = append(out.warnings, fmt.Sprintf("stage3 charter %s: %s", c.ID, w))
			}
			for _, f := range s.output.NewFindings {
				out.newFindings = append(out.newFindings, IndexedFinding{
					CharterID: c.ID,
					Finding:   f,
				})
			}
		} else if s.flagged != nil {
			out.flagged = append(out.flagged, *s.flagged)
			if s.timedOut {
				out.timedOut = append(out.timedOut, c.ID)
				out.warnings = append(out.warnings, fmt.Sprintf(
					"stage3 charter %s timed out after %s (configured timeout %s); challenge round continued without it",
					c.ID, s.elapsed.Round(time.Millisecond), s.cfgTimeout,
				))
			}
		}
	}
	return out, nil
}

type stage4Validated struct {
	output   Stage4Output
	warnings []string
}

type stage4DegradedDraft struct {
	draft      Stage4Output
	warnings   []string
	droppedIDs []string
	model      string
}

type stage4ExecParams struct {
	req                    Request
	diag                   *diagLogger
	selectedCharterIDs     []string
	indexedFindings        []IndexedFinding
	taskQuestionChecks     []AnonymizedTaskCheck
	indexedS3              []IndexedFinding
	validFindingIDs        map[string]struct{}
	stage3Challenges       []CharterChallenges
	flagged                []FlaggedOutput
	warnings               []string
	stage2TimedOut         []string
	stage3TimedOut         []string
	liteStage3Skipped      bool
	rc                     resolvedRole
	maxRepairRetries       int
	evCtx                  string
	evidenceTruncated      bool
	systemPrompt           string
	toolPolicy             provider.ToolPolicy
	toolsEnabled           bool
	enforceMaxInlinePrompt bool
}

func runStage4(
	ctx context.Context,
	req Request,
	diag *diagLogger,
	selectedCharterIDs []string,
	indexedFindings []IndexedFinding,
	taskQuestionChecks []AnonymizedTaskCheck,
	indexedS3 []IndexedFinding,
	validFindingIDs map[string]struct{},
	stage3Challenges []CharterChallenges,
	flagged []FlaggedOutput,
	warnings []string,
	stage2TimedOut []string,
	stage3TimedOut []string,
	liteStage3Skipped bool,
	rc resolvedRole,
	maxRepairRetries int,
) (Stage4Output, []string, string, []Severity, error) {
	evCtx, evidenceTruncated, err := buildEvidenceContextWithBudget(req.Workspace, rc.ToolsEnabled, maxStage4EvidenceBytes)
	if err != nil {
		return Stage4Output{}, nil, "", nil, err
	}

	return executeStage4(ctx, stage4ExecParams{
		req:                req,
		diag:               diag,
		selectedCharterIDs: selectedCharterIDs,
		indexedFindings:    indexedFindings,
		taskQuestionChecks: taskQuestionChecks,
		indexedS3:          indexedS3,
		validFindingIDs:    validFindingIDs,
		stage3Challenges:   stage3Challenges,
		flagged:            flagged,
		warnings:           warnings,
		stage2TimedOut:     stage2TimedOut,
		stage3TimedOut:     stage3TimedOut,
		liteStage3Skipped:  liteStage3Skipped,
		rc:                 rc,
		maxRepairRetries:   maxRepairRetries,
		evCtx:              evCtx,
		evidenceTruncated:  evidenceTruncated,
		systemPrompt:       BuildStage4SystemPrompt(req.Mode, rc.ToolsEnabled, req.TargetKind),
		toolPolicy:         rc.ToolPolicy,
		toolsEnabled:       rc.ToolsEnabled,
	})
}

func executeStage4(ctx context.Context, p stage4ExecParams) (Stage4Output, []string, string, []Severity, error) {
	var stage4ExtraWarnings []string
	if p.evidenceTruncated {
		stage4ExtraWarnings = append(stage4ExtraWarnings, fmt.Sprintf(
			"stage4 evidence context truncated to %d bytes; Stage 2/3 findings were preserved in full",
			maxStage4EvidenceBytes,
		))
	}

	userPrompt, err := BuildStage4UserPrompt(Stage4PromptInput{
		EvidenceContext:    p.evCtx,
		ToolsEnabled:       p.toolsEnabled,
		SelectedCharters:   p.req.Charters,
		Stage2Findings:     p.indexedFindings,
		TaskQuestionChecks: p.taskQuestionChecks,
		Stage3Challenges:   p.stage3Challenges,
		Stage3NewFindings:  p.indexedS3,
		FlaggedOutputs:     p.flagged,
		Warnings:           p.warnings,
		Stage2TimedOut:     p.stage2TimedOut,
		Stage3TimedOut:     p.stage3TimedOut,
		LiteStage3Skipped:  p.liteStage3Skipped,
	})
	if err != nil {
		return Stage4Output{}, nil, "", nil, err
	}
	if p.enforceMaxInlinePrompt {
		if maxInline := maxInlineBudget(p.req.Workspace); len(userPrompt) > maxInline {
			return Stage4Output{}, nil, "", nil, fmt.Errorf(
				"%w: stage4 assembled user prompt (%d bytes) exceeds max inline budget (%d bytes)",
				secerr.ErrValidation, len(userPrompt), maxInline,
			)
		}
	}

	repairCtxPacket := struct {
		SelectedCharters         []string              `json:"selected_charters"`
		Stage2Findings           []IndexedFinding      `json:"stage2_findings"`
		Stage2TaskQuestionChecks []AnonymizedTaskCheck `json:"stage2_task_question_checks,omitempty"`
		Stage3Challenges         []CharterChallenges   `json:"stage3_challenges"`
		Stage3NewFindings        []IndexedFinding      `json:"stage3_new_findings"`
		FlaggedOutputs           []FlaggedOutput       `json:"flagged_outputs"`
	}{
		SelectedCharters:         p.selectedCharterIDs,
		Stage2Findings:           nonNilSlice(p.indexedFindings),
		Stage2TaskQuestionChecks: p.taskQuestionChecks,
		Stage3Challenges:         nonNilSlice(p.stage3Challenges),
		Stage3NewFindings:        nonNilSlice(p.indexedS3),
		FlaggedOutputs:           nonNilSlice(p.flagged),
	}
	repairCtxJSON, err := json.Marshal(repairCtxPacket)
	if err != nil {
		return Stage4Output{}, nil, "", nil, fmt.Errorf("stage4: marshal repair context: %w", err)
	}

	invReq := provider.InvokeRequest{
		SystemPrompt: p.systemPrompt,
		UserPrompt:   userPrompt,
		JSONSchema:   Stage4Schema(),
		ToolPolicy:   p.toolPolicy,
		WorkspaceDir: p.req.Workspace.Dir,
		Model:        p.rc.Model,
		Timeout:      p.rc.Timeout,
	}

	var bestDegraded *stage4DegradedDraft
	callStart := time.Now()
	val, model, flaggedOut, _, err := invokeWithRepair(
		ctx,
		p.rc.Provider,
		p.diag,
		"stage4",
		adjudicatorRoleID,
		invReq,
		func(raw []byte, attemptModel string) (stage4Validated, error) {
			out, warns, missingIDs, verr := validateStage4Draft(raw, p.validFindingIDs, p.selectedCharterIDs)
			if verr != nil {
				return stage4Validated{}, verr
			}
			if len(missingIDs) == 0 {
				return stage4Validated{output: out, warnings: warns}, nil
			}
			if bestDegraded == nil || len(missingIDs) <= len(bestDegraded.droppedIDs) {
				bestDegraded = &stage4DegradedDraft{
					draft:      out,
					warnings:   warns,
					droppedIDs: missingIDs,
					model:      attemptModel,
				}
			}
			return stage4Validated{}, semanticErr("stage4", "candidate finding(s) silently dropped: %s", strings.Join(missingIDs, ", "))
		},
		string(repairCtxJSON),
		p.maxRepairRetries,
		p.rc.RepairTimeout,
		stage4RepairDeadlineReserve,
	)
	elapsed := time.Since(callStart)

	if err == nil && flaggedOut == nil {
		mergedWarnings := append(stage4ExtraWarnings, val.warnings...)
		return val.output, mergedWarnings, model, nil, nil
	}

	// Bounded degraded Stage 4 fallback: ONLY when repair was enabled and failed
	// while outer ctx is still alive, a schema-valid/sanitized/provenance-safe
	// draft was captured, and the completeness bound holds (not all dropped,
	// and <= 50% dropped).
	if p.maxRepairRetries > 0 &&
		ctx.Err() == nil &&
		bestDegraded != nil &&
		len(bestDegraded.droppedIDs) > 0 &&
		len(bestDegraded.droppedIDs) < len(p.validFindingIDs) &&
		len(bestDegraded.droppedIDs)*2 <= len(p.validFindingIDs) {

		candidateByID := make(map[string]IndexedFinding, len(p.indexedFindings)+len(p.indexedS3))
		for _, f := range p.indexedFindings {
			candidateByID[f.ID] = f
		}
		for _, f := range p.indexedS3 {
			candidateByID[f.ID] = f
		}

		draft := bestDegraded.draft
		concerns := make([]AdjudicatedItem, len(draft.Concerns), len(draft.Concerns)+len(bestDegraded.droppedIDs))
		copy(concerns, draft.Concerns)
		droppedSeverities := make([]Severity, 0, len(bestDegraded.droppedIDs))

		for i, id := range bestDegraded.droppedIDs {
			cand, ok := candidateByID[id]
			if !ok {
				continue
			}
			droppedSeverities = append(droppedSeverities, cand.Severity)
			title := SanitizeSingleLineRunes(fmt.Sprintf("[Degraded Stage 4] %s: %s", id, cand.Finding.Finding), MaxTitleRunes)
			concerns = append(concerns, AdjudicatedItem{
				ID:                    fmt.Sprintf("%s%03d", degradedConcernIDPrefix, i+1),
				Title:                 title,
				Finding:               cand.Finding.Finding,
				Location:              cand.Location,
				Severity:              cand.Severity,
				Category:              cand.Category,
				Evidence:              cand.Evidence,
				FailureScenario:       cand.FailureScenario,
				Impact:                cand.Impact,
				Recommendation:        cand.Recommendation,
				Confidence:            cand.Confidence,
				EvidenceBasis:         cand.EvidenceBasis,
				VerificationHint:      cand.VerificationHint,
				SourceFindingIDs:      []string{id},
				AdjudicationRationale: fmt.Sprintf("Preserved verbatim from %s after Stage 4 repair failed; not independently adjudicated in Stage 4.", id),
			})
		}
		draft.Concerns = concerns

		var rawReason string
		if err != nil {
			rawReason = err.Error()
		} else if flaggedOut != nil {
			rawReason = flaggedOut.Error
		}
		reason := SanitizeSingleLineRunes(rawReason, 200)
		if reason == "" {
			reason = "unknown error"
		}
		degradedWarn := fmt.Sprintf(
			"DEGRADED STAGE 4: repair failed (%s); preserved %d unaddressed candidate(s) as Tier 2 concerns: %s",
			reason, len(bestDegraded.droppedIDs), strings.Join(bestDegraded.droppedIDs, ", "),
		)

		mergedWarnings := make([]string, 0, len(stage4ExtraWarnings)+len(bestDegraded.warnings)+1)
		mergedWarnings = append(mergedWarnings, stage4ExtraWarnings...)
		mergedWarnings = append(mergedWarnings, bestDegraded.warnings...)
		mergedWarnings = append(mergedWarnings, degradedWarn)

		p.diag.log(diagEvent{
			Stage:    "stage4",
			Charter:  adjudicatorRoleID,
			Provider: p.rc.Provider.Name(),
			Model:    bestDegraded.model,
			Duration: elapsed,
			Status:   "degraded",
			Note:     degradedWarn,
		})
		return draft, mergedWarnings, bestDegraded.model, droppedSeverities, nil
	}

	if err != nil {
		if errors.Is(err, provider.ErrTimeout) && ctx.Err() == nil {
			cfgTimeout := formatConfiguredTimeout(p.rc.Timeout)
			err = fmt.Errorf(
				"stage=stage4 charter=%s: provider timeout after %s (configured timeout %s); raise timeout to allow more time: %w",
				adjudicatorRoleID, elapsed.Round(time.Millisecond), cfgTimeout, err,
			)
		}
		p.diag.log(diagEvent{
			Stage:    "stage4",
			Charter:  adjudicatorRoleID,
			Provider: p.rc.Provider.Name(),
			Model:    p.rc.Model,
			Duration: elapsed,
			Status:   "error",
			Err:      err,
		})
		return Stage4Output{}, nil, "", nil, err
	}
	if p.maxRepairRetries == 0 {
		return Stage4Output{}, nil, "", nil, fmt.Errorf("stage4 adjudicator failed validation: %s", flaggedOut.Error)
	}
	return Stage4Output{}, nil, "", nil, fmt.Errorf("stage4 adjudicator failed validation after repair retry: %s", flaggedOut.Error)
}

func acquireSemaphore(
	parentCtx context.Context,
	stageCtx context.Context,
	sem chan struct{},
	diag *diagLogger,
	stage, charterID, provName, model string,
) bool {
	if sem == nil {
		if stageCtx.Err() != nil {
			if parentCtx.Err() == nil {
				diag.log(diagEvent{
					Stage:    stage,
					Charter:  charterID,
					Provider: provName,
					Model:    model,
					Status:   "canceled_by_sibling",
				})
			}
			return false
		}
		return true
	}

	select {
	case sem <- struct{}{}:
	case <-stageCtx.Done():
		if parentCtx.Err() == nil {
			diag.log(diagEvent{
				Stage:    stage,
				Charter:  charterID,
				Provider: provName,
				Model:    model,
				Status:   "canceled_by_sibling",
			})
		}
		return false
	}

	// Post-acquire cancellation check: if stageCtx was canceled while racing
	// with semaphore acquisition, release immediately without launching.
	if stageCtx.Err() != nil {
		<-sem
		if parentCtx.Err() == nil {
			diag.log(diagEvent{
				Stage:    stage,
				Charter:  charterID,
				Provider: provName,
				Model:    model,
				Status:   "canceled_by_sibling",
			})
		}
		return false
	}
	return true
}

// invokeWithTimeoutRetry wraps invokeWithRepair for Stage 2 and Stage 3
// reviewers, allowing up to maxTimeoutRetries (default 1, max 1) fresh retry
// when a single reviewer hits provider.ErrTimeout while parentCtx and stageCtx
// are still alive. Non-timeout errors and outer cancellations never retry.
func invokeWithTimeoutRetry[T any](
	parentCtx context.Context,
	stageCtx context.Context,
	prov provider.Provider,
	diag *diagLogger,
	stage string,
	charterID string,
	invReq provider.InvokeRequest,
	validate func([]byte) (T, error),
	repairContext string,
	maxRepairRetries int,
	maxTimeoutRetries int,
) (T, string, *FlaggedOutput, string, error) {
	var zero T
	for attempt := 0; attempt <= maxTimeoutRetries; attempt++ {
		attemptStart := time.Now()
		val, model, flagged, rawForRepair, err := invokeWithRepair(
			stageCtx,
			prov,
			diag,
			stage,
			charterID,
			invReq,
			func(raw []byte, _ string) (T, error) {
				return validate(raw)
			},
			repairContext,
			maxRepairRetries,
			invReq.Timeout,
			0,
		)
		if err == nil {
			return val, model, flagged, rawForRepair, nil
		}
		if attempt < maxTimeoutRetries &&
			errors.Is(err, provider.ErrTimeout) &&
			parentCtx.Err() == nil &&
			stageCtx.Err() == nil {
			diag.log(diagEvent{
				Stage:    stage,
				Charter:  charterID,
				Provider: prov.Name(),
				Model:    model,
				Duration: time.Since(attemptStart),
				Status:   "timeout_retry",
				Note:     fmt.Sprintf("retrying timed-out reviewer (%d/%d)", attempt+1, maxTimeoutRetries),
				Err:      err,
			})
			continue
		}
		return zero, model, flagged, rawForRepair, err
	}
	return zero, "", nil, "", fmt.Errorf("%w: exhausted timeout retries", provider.ErrTimeout)
}

func handleWorkerError(
	parentCtx context.Context,
	stageCtx context.Context,
	cancel context.CancelCauseFunc,
	diag *diagLogger,
	stage, charterID, provName, model string,
	dur time.Duration,
	err error,
) {
	if stageCtx.Err() != nil && parentCtx.Err() == nil && errors.Is(err, context.Canceled) {
		diag.log(diagEvent{
			Stage:    stage,
			Charter:  charterID,
			Provider: provName,
			Model:    model,
			Duration: dur,
			Status:   "canceled_by_sibling",
		})
		return
	}
	cancel(err)
	diag.log(diagEvent{
		Stage:    stage,
		Charter:  charterID,
		Provider: provName,
		Model:    model,
		Duration: dur,
		Status:   "error",
		Err:      err,
	})
}

func resolveStageError(parentCtx, stageCtx context.Context) error {
	if parentCtx.Err() != nil {
		return context.Cause(parentCtx)
	}
	return context.Cause(stageCtx)
}

func isRepairableValidationError(err error) bool {
	return errors.Is(err, provider.ErrSchemaValidation) || errors.Is(err, ErrSemanticValidation)
}

func extractRawFromValidationError(err error, fallback string) string {
	var sve *provider.SchemaValidationError
	if errors.As(err, &sve) && sve.RawOutput != "" {
		return sve.RawOutput
	}
	if fallback != "" {
		return fallback
	}
	return err.Error()
}

// clampRepairTimeout bounds a repair attempt's per-call timeout against ctx's
// remaining deadline when repairReserve > 0 (e.g., Stage 4's 15s reservation
// for graceful teardown/fallback). When repairReserve <= 0, it returns
// (repairTimeout, true) unchanged so Stage 2/3 repairs are unaffected. When
// repairReserve > 0 and ctx has a deadline with remaining - repairReserve <= 5s,
// it returns (0, false) so invokeWithRepair skips dispatching a doomed repair
// attempt and returns a local provider.ErrTimeout while ctx.Err() == nil.
func clampRepairTimeout(ctx context.Context, repairTimeout, repairReserve time.Duration) (time.Duration, bool) {
	if repairReserve <= 0 {
		return repairTimeout, true
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return repairTimeout, true
	}
	rem := time.Until(deadline) - repairReserve
	if rem <= 5*time.Second {
		return 0, false
	}
	if repairTimeout <= 0 || rem < repairTimeout {
		return rem, true
	}
	return repairTimeout, true
}

func invokeWithRepair[T any](
	ctx context.Context,
	prov provider.Provider,
	diag *diagLogger,
	stage string,
	charterID string,
	invokeReq provider.InvokeRequest,
	validate func(raw []byte, model string) (T, error),
	repairStageContext string,
	maxRepairRetries int,
	repairTimeout time.Duration,
	repairReserve time.Duration,
) (T, string, *FlaggedOutput, string, error) {
	var zero T
	start := time.Now()
	resp, err := prov.Invoke(ctx, invokeReq)
	lastDur := time.Since(start)

	var validationErr error
	var rawForRepair string
	model := invokeReq.Model
	if resp.Model != "" {
		model = resp.Model
	}

	if err == nil {
		val, verr := validate([]byte(resp.Content), model)
		if verr == nil {
			diag.log(diagEvent{
				Stage:    stage,
				Charter:  charterID,
				Provider: prov.Name(),
				Model:    model,
				Duration: lastDur,
				Status:   "ok",
			})
			return val, model, nil, "", nil
		}
		validationErr = verr
		rawForRepair = resp.Content
	} else {
		if !isRepairableValidationError(err) {
			return zero, model, nil, "", err
		}
		validationErr = err
		rawForRepair = extractRawFromValidationError(err, "")
	}

	// Up to maxRepairRetries automated repair attempts (ToolPolicyNone + WorkspaceDir preserved).
	for attempt := 1; attempt <= maxRepairRetries; attempt++ {
		diag.log(diagEvent{
			Stage:    stage,
			Charter:  charterID,
			Provider: prov.Name(),
			Model:    model,
			Duration: lastDur,
			Status:   "repair_retry",
			Err:      validationErr,
			Excerpt:  ExtractRepairPayload(rawForRepair, ExcerptMaxBytes),
		})

		repairUser, berr := BuildRepairUserPrompt(stage, validationErr, rawForRepair, repairStageContext)
		if berr != nil {
			return zero, model, nil, rawForRepair, berr
		}

		effRepairTimeout := repairTimeout
		if effRepairTimeout <= 0 {
			effRepairTimeout = invokeReq.Timeout
		}
		clampedTimeout, ok := clampRepairTimeout(ctx, effRepairTimeout, repairReserve)
		if !ok {
			return zero, model, nil, rawForRepair, fmt.Errorf("%w: insufficient remaining context deadline for %s repair attempt", provider.ErrTimeout, stage)
		}

		repairReq := provider.InvokeRequest{
			SystemPrompt: BuildRepairSystemPrompt(stage),
			UserPrompt:   repairUser,
			JSONSchema:   invokeReq.JSONSchema,
			ToolPolicy:   provider.ToolPolicyNone,
			WorkspaceDir: invokeReq.WorkspaceDir,
			Model:        invokeReq.Model,
			Timeout:      clampedTimeout,
		}

		repairStart := time.Now()
		repairResp, rerr := prov.Invoke(ctx, repairReq)
		lastDur = time.Since(repairStart)
		attemptModel := invokeReq.Model
		if repairResp.Model != "" {
			attemptModel = repairResp.Model
			model = repairResp.Model
		}

		if rerr == nil {
			val, verr := validate([]byte(repairResp.Content), attemptModel)
			if verr == nil {
				diag.log(diagEvent{
					Stage:    stage,
					Charter:  charterID,
					Provider: prov.Name(),
					Model:    model,
					Duration: lastDur,
					Status:   "repaired",
				})
				return val, model, nil, "", nil
			}
			validationErr = verr
			rawForRepair = repairResp.Content
		} else {
			// Runtime/transport/timeout/cancellation error during repair returns
			// rawForRepair so callers can degrade timeouts with the prior excerpt
			// while still failing fast on fatal errors.
			if !isRepairableValidationError(rerr) {
				return zero, model, nil, rawForRepair, rerr
			}
			validationErr = rerr
			rawForRepair = extractRawFromValidationError(rerr, "")
		}
	}

	excerpt := ExtractRepairPayload(rawForRepair, ExcerptMaxBytes)
	flagged := &FlaggedOutput{
		Stage:      stage,
		CharterID:  charterID,
		Error:      validationErr.Error(),
		RawExcerpt: excerpt,
	}
	diag.log(diagEvent{
		Stage:    stage,
		Charter:  charterID,
		Provider: prov.Name(),
		Model:    model,
		Duration: lastDur,
		Status:   "unrepairable",
		Err:      validationErr,
		Excerpt:  excerpt,
	})
	return zero, model, flagged, "", nil
}
