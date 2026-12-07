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
	adjudicatorRoleID     = "adjudicator"
	maxRepairRetriesLimit = 3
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
		return rp
	}
	return RoleProvider{
		Provider: req.Provider,
		Model:    req.Model,
		Timeout:  req.Timeout,
	}
}

func effectiveMaxRepairRetries(req Request) int {
	if req.MaxRepairRetries == nil {
		return 1
	}
	return *req.MaxRepairRetries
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

	// Always seed warnings with Stage 1 manifest truncations so CAR tool-capable
	// staging truncations are never silent.
	warnings := make([]string, 0, len(req.Workspace.Manifest.Truncations))
	for _, tr := range req.Workspace.Manifest.Truncations {
		warnings = append(warnings, tr)
		diag.logWarning("stage1", tr)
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
	emitProgress(req.OnProgress, "stage2", fmt.Sprintf("Running Stage 2 independent investigation (%d reviewers)", len(req.Charters)))
	stage2Results, stage2Flagged, observedModels, err := runStage2(ctx, req, diag, roleConfigs, maxRepairRetries)
	if err != nil {
		return Result{}, err
	}

	flagged := make([]FlaggedOutput, 0, len(stage2Flagged))
	flagged = append(flagged, stage2Flagged...)

	validStage2Charters := make([]charter.Charter, 0, len(req.Charters))
	var rawFindings []IndexedFinding
	for _, c := range req.Charters {
		out, ok := stage2Results[c.ID]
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
	}

	if len(validStage2Charters) == 0 {
		err := fmt.Errorf("stage2: all %d selected reviewer(s) produced unrepairable output", len(req.Charters))
		diag.log(diagEvent{
			Stage:    "stage2",
			Provider: summarizeProviders(selectedCharterIDs, roleConfigs),
			Model:    summarizeModels(selectedCharterIDs, roleConfigs, observedModels),
			Status:   "error",
			Err:      err,
		})
		return Result{}, err
	}

	indexedFindings := sortAndIndexFindings(rawFindings)
	validFindingIDs := make(map[string]struct{}, len(indexedFindings))
	for _, f := range indexedFindings {
		validFindingIDs[f.ID] = struct{}{}
	}

	// Stage 3: Parallel Anonymized Challenge Round (or clean short-circuit).
	var stage3Challenges []CharterChallenges
	if len(indexedFindings) == 0 || len(validStage2Charters) < 2 {
		reason := "no Stage 2 findings to challenge"
		if len(indexedFindings) > 0 {
			reason = fmt.Sprintf("fewer than 2 valid Stage 2 reviewers (%d)", len(validStage2Charters))
		}
		diag.log(diagEvent{
			Stage:  "stage3",
			Status: "skipped",
			Note:   reason,
		})
	} else {
		emitProgress(req.OnProgress, "stage3", fmt.Sprintf("Running Stage 3 anonymized challenge round (%d findings, %d reviewers)", len(indexedFindings), len(validStage2Charters)))
		challenges, stage3Flagged, stage3Models, err := runStage3(ctx, req, diag, validStage2Charters, indexedFindings, validFindingIDs, roleConfigs, maxRepairRetries)
		if err != nil {
			return Result{}, err
		}
		stage3Challenges = challenges
		flagged = append(flagged, stage3Flagged...)
		for id, m := range stage3Models {
			if m != "" && observedModels[id] == "" {
				observedModels[id] = m
			}
		}
	}

	// Stage 4: Single-Pass Adjudication & Coverage Audit.
	emitProgress(req.OnProgress, "stage4", "Running Stage 4 adjudication and coverage audit")
	stage4Out, stage4Model, err := runStage4(ctx, req, diag, selectedCharterIDs, indexedFindings, validFindingIDs, stage3Challenges, flagged, warnings, roleConfigs[adjudicatorRoleID], maxRepairRetries)
	if err != nil {
		return Result{}, err
	}
	if stage4Model != "" {
		observedModels[adjudicatorRoleID] = stage4Model
	}

	activeRoleIDs := make([]string, 0, len(selectedCharterIDs)+1)
	activeRoleIDs = append(activeRoleIDs, selectedCharterIDs...)
	activeRoleIDs = append(activeRoleIDs, adjudicatorRoleID)

	res := Result{
		Mode:          req.Mode,
		TargetSummary: req.TargetSummary,
		Provider:      summarizeProviders(activeRoleIDs, roleConfigs),
		Model:         summarizeModels(activeRoleIDs, roleConfigs, observedModels),
		Charters:      selectedCharterIDs,
		Estimate:      req.Estimate,
		Duration:      time.Since(start),
		Warnings:      warnings,
		Findings:      stage4Out.Findings,
		Concerns:      stage4Out.Concerns,
		Observations:  stage4Out.Observations,
		Dismissed:     stage4Out.Dismissed,
		CoverageAudit: stage4Out.CoverageAudit,
		Flagged:       flagged,
	}
	return NormalizeResult(res), nil
}

func emitProgress(fn func(stage, message string), stage, message string) {
	if fn != nil {
		fn(stage, message)
	}
}

func validateRequest(req Request) error {
	if req.Workspace == nil || req.Workspace.Dir == "" {
		return fmt.Errorf("%w: workspace must not be nil", secerr.ErrValidation)
	}
	if req.Provider == nil {
		return fmt.Errorf("%w: provider must not be nil", secerr.ErrValidation)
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
	for roleID, rp := range req.RoleProviders {
		if rp.Timeout < 0 {
			return fmt.Errorf("%w: role %q timeout must be >= 0 (got %v)", secerr.ErrValidation, roleID, rp.Timeout)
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
		if err := ValidateCharterPromptBudget(c, req.Mode); err != nil {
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
	return nil
}

func buildEvidenceContext(ws *evidence.StagedWorkspace, toolsEnabled bool) (string, error) {
	if toolsEnabled {
		return BuildManifestSummary(ws.Manifest)
	}
	pack, err := ws.InlinePack(0)
	if err != nil {
		return "", err
	}
	return pack.Text, nil
}

func sortAndIndexFindings(in []IndexedFinding) []IndexedFinding {
	out := make([]IndexedFinding, len(in))
	copy(out, in)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ra, rb := SeverityRank(a.Severity), SeverityRank(b.Severity); ra != rb {
			return ra < rb
		}
		if a.Location != b.Location {
			return a.Location < b.Location
		}
		if a.Finding.Finding != b.Finding.Finding {
			return a.Finding.Finding < b.Finding.Finding
		}
		if a.Evidence != b.Evidence {
			return a.Evidence < b.Evidence
		}
		return a.CharterID < b.CharterID
	})
	for i := range out {
		out[i].ID = fmt.Sprintf("F-%03d", i+1)
	}
	return out
}

func runStage2(
	ctx context.Context,
	req Request,
	diag *diagLogger,
	roleConfigs map[string]resolvedRole,
	maxRepairRetries int,
) (map[string]Stage2Output, []FlaggedOutput, map[string]string, error) {
	stageCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	var sem chan struct{}
	if req.MaxConcurrency > 0 && req.MaxConcurrency < len(req.Charters) {
		sem = make(chan struct{}, req.MaxConcurrency)
	}

	type slot struct {
		ok      bool
		output  Stage2Output
		flagged *FlaggedOutput
		model   string
	}
	slots := make([]slot, len(req.Charters))
	schema := Stage2Schema()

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
				SystemPrompt: BuildStage2SystemPrompt(c, req.Mode, rc.ToolsEnabled),
				UserPrompt:   BuildStage2UserPrompt(evCtx, rc.ToolsEnabled),
				JSONSchema:   schema,
				ToolPolicy:   rc.ToolPolicy,
				WorkspaceDir: req.Workspace.Dir,
				Model:        rc.Model,
				Timeout:      rc.Timeout,
			}

			val, model, flagged, err := invokeWithRepair(
				stageCtx,
				rc.Provider,
				diag,
				"stage2",
				c.ID,
				invReq,
				ValidateStage2,
				"",
				maxRepairRetries,
			)
			if err != nil {
				handleWorkerError(ctx, stageCtx, cancel, diag, "stage2", c.ID, rc.Provider.Name(), rc.Model, 0, err)
				return
			}
			if flagged != nil {
				slots[i] = slot{flagged: flagged, model: model}
				return
			}
			slots[i] = slot{ok: true, output: val, model: model}
		}()
	}

	wg.Wait()

	if stageCtx.Err() != nil {
		return nil, nil, nil, resolveStageError(ctx, stageCtx)
	}

	valid := make(map[string]Stage2Output, len(req.Charters))
	var flagged []FlaggedOutput
	observedModels := make(map[string]string, len(req.Charters))
	for i, c := range req.Charters {
		s := slots[i]
		if s.model != "" {
			observedModels[c.ID] = s.model
		}
		if s.ok {
			valid[c.ID] = s.output
		} else if s.flagged != nil {
			flagged = append(flagged, *s.flagged)
		}
	}
	return valid, flagged, observedModels, nil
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
) ([]CharterChallenges, []FlaggedOutput, map[string]string, error) {
	anonJSON, err := json.Marshal(AnonymizeFindings(indexedFindings))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("stage3: marshal anonymized findings for repair context: %w", err)
	}
	repairContext := string(anonJSON)

	stageCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	var sem chan struct{}
	if req.MaxConcurrency > 0 && req.MaxConcurrency < len(participants) {
		sem = make(chan struct{}, req.MaxConcurrency)
	}

	type slot struct {
		ok      bool
		output  Stage3Output
		flagged *FlaggedOutput
		model   string
	}
	slots := make([]slot, len(participants))
	schema := Stage3Schema()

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
				SystemPrompt: BuildStage3SystemPrompt(c, req.Mode, rc.ToolsEnabled),
				UserPrompt:   userPrompt,
				JSONSchema:   schema,
				ToolPolicy:   rc.ToolPolicy,
				WorkspaceDir: req.Workspace.Dir,
				Model:        rc.Model,
				Timeout:      rc.Timeout,
			}

			val, model, flagged, err := invokeWithRepair(
				stageCtx,
				rc.Provider,
				diag,
				"stage3",
				c.ID,
				invReq,
				func(raw []byte) (Stage3Output, error) {
					return ValidateStage3(raw, validFindingIDs)
				},
				repairContext,
				maxRepairRetries,
			)
			if err != nil {
				handleWorkerError(ctx, stageCtx, cancel, diag, "stage3", c.ID, rc.Provider.Name(), rc.Model, 0, err)
				return
			}
			if flagged != nil {
				slots[i] = slot{flagged: flagged, model: model}
				return
			}
			slots[i] = slot{ok: true, output: val, model: model}
		}()
	}

	wg.Wait()

	if stageCtx.Err() != nil {
		return nil, nil, nil, resolveStageError(ctx, stageCtx)
	}

	challenges := make([]CharterChallenges, 0, len(participants))
	var flagged []FlaggedOutput
	observedModels := make(map[string]string, len(participants))
	for i, c := range participants {
		s := slots[i]
		if s.model != "" {
			observedModels[c.ID] = s.model
		}
		if s.ok {
			challenges = append(challenges, CharterChallenges{
				CharterID:  c.ID,
				Challenges: nonNilSlice(s.output.Challenges),
			})
		} else if s.flagged != nil {
			flagged = append(flagged, *s.flagged)
		}
	}
	return challenges, flagged, observedModels, nil
}

func runStage4(
	ctx context.Context,
	req Request,
	diag *diagLogger,
	selectedCharterIDs []string,
	indexedFindings []IndexedFinding,
	validFindingIDs map[string]struct{},
	stage3Challenges []CharterChallenges,
	flagged []FlaggedOutput,
	warnings []string,
	rc resolvedRole,
	maxRepairRetries int,
) (Stage4Output, string, error) {
	evCtx, err := buildEvidenceContext(req.Workspace, rc.ToolsEnabled)
	if err != nil {
		return Stage4Output{}, "", err
	}

	userPrompt, err := BuildStage4UserPrompt(Stage4PromptInput{
		EvidenceContext:  evCtx,
		ToolsEnabled:     rc.ToolsEnabled,
		SelectedCharters: req.Charters,
		Stage2Findings:   indexedFindings,
		Stage3Challenges: stage3Challenges,
		FlaggedOutputs:   flagged,
		Warnings:         warnings,
	})
	if err != nil {
		return Stage4Output{}, "", err
	}

	repairCtxPacket := struct {
		SelectedCharters []string            `json:"selected_charters"`
		Stage2Findings   []IndexedFinding    `json:"stage2_findings"`
		Stage3Challenges []CharterChallenges `json:"stage3_challenges"`
		FlaggedOutputs   []FlaggedOutput     `json:"flagged_outputs"`
	}{
		SelectedCharters: selectedCharterIDs,
		Stage2Findings:   nonNilSlice(indexedFindings),
		Stage3Challenges: nonNilSlice(stage3Challenges),
		FlaggedOutputs:   nonNilSlice(flagged),
	}
	repairCtxJSON, err := json.Marshal(repairCtxPacket)
	if err != nil {
		return Stage4Output{}, "", fmt.Errorf("stage4: marshal repair context: %w", err)
	}

	invReq := provider.InvokeRequest{
		SystemPrompt: BuildStage4SystemPrompt(req.Mode, rc.ToolsEnabled),
		UserPrompt:   userPrompt,
		JSONSchema:   Stage4Schema(),
		ToolPolicy:   rc.ToolPolicy,
		WorkspaceDir: req.Workspace.Dir,
		Model:        rc.Model,
		Timeout:      rc.Timeout,
	}

	val, model, flaggedOut, err := invokeWithRepair(
		ctx,
		rc.Provider,
		diag,
		"stage4",
		adjudicatorRoleID,
		invReq,
		func(raw []byte) (Stage4Output, error) {
			return ValidateStage4(raw, validFindingIDs, selectedCharterIDs)
		},
		string(repairCtxJSON),
		maxRepairRetries,
	)
	if err != nil {
		diag.log(diagEvent{
			Stage:    "stage4",
			Charter:  adjudicatorRoleID,
			Provider: rc.Provider.Name(),
			Model:    rc.Model,
			Status:   "error",
			Err:      err,
		})
		return Stage4Output{}, "", err
	}
	if flaggedOut != nil {
		if maxRepairRetries == 0 {
			return Stage4Output{}, "", fmt.Errorf("stage4 adjudicator failed validation: %s", flaggedOut.Error)
		}
		return Stage4Output{}, "", fmt.Errorf("stage4 adjudicator failed validation after repair retry: %s", flaggedOut.Error)
	}
	return val, model, nil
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

func invokeWithRepair[T any](
	ctx context.Context,
	prov provider.Provider,
	diag *diagLogger,
	stage string,
	charterID string,
	invokeReq provider.InvokeRequest,
	validate func(raw []byte) (T, error),
	repairStageContext string,
	maxRepairRetries int,
) (T, string, *FlaggedOutput, error) {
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
		val, verr := validate([]byte(resp.Content))
		if verr == nil {
			diag.log(diagEvent{
				Stage:    stage,
				Charter:  charterID,
				Provider: prov.Name(),
				Model:    model,
				Duration: lastDur,
				Status:   "ok",
			})
			return val, model, nil, nil
		}
		validationErr = verr
		rawForRepair = resp.Content
	} else {
		if !isRepairableValidationError(err) {
			return zero, model, nil, err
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
			return zero, model, nil, berr
		}

		repairReq := provider.InvokeRequest{
			SystemPrompt: BuildRepairSystemPrompt(stage),
			UserPrompt:   repairUser,
			JSONSchema:   invokeReq.JSONSchema,
			ToolPolicy:   provider.ToolPolicyNone,
			WorkspaceDir: invokeReq.WorkspaceDir,
			Model:        invokeReq.Model,
			Timeout:      invokeReq.Timeout,
		}

		repairStart := time.Now()
		repairResp, rerr := prov.Invoke(ctx, repairReq)
		lastDur = time.Since(repairStart)
		if repairResp.Model != "" {
			model = repairResp.Model
		}

		if rerr == nil {
			val, verr := validate([]byte(repairResp.Content))
			if verr == nil {
				diag.log(diagEvent{
					Stage:    stage,
					Charter:  charterID,
					Provider: prov.Name(),
					Model:    model,
					Duration: lastDur,
					Status:   "repaired",
				})
				return val, model, nil, nil
			}
			validationErr = verr
			rawForRepair = repairResp.Content
		} else {
			// Runtime/transport/timeout/cancellation error during repair MUST fail fast.
			if !isRepairableValidationError(rerr) {
				return zero, model, nil, rerr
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
	return zero, model, flagged, nil
}
