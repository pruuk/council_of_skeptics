package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	stage4FlaggedExcerptMaxBytes = 256
	stage4FlaggedBudgetBytes     = 4 << 10
	stage4WarningsBudgetBytes    = 4 << 10
)

func maxInlineBudget(ws *evidence.StagedWorkspace) int {
	if ws != nil {
		return int(ws.MaxInlineBytes())
	}
	return int(evidence.DefaultCaps().MaxInlineBytes)
}

func boundFlaggedOutputsForPrompt(flagged []FlaggedOutput, maxTotalBytes int) []FlaggedOutput {
	if len(flagged) == 0 {
		return nil
	}
	if maxTotalBytes <= 0 {
		maxTotalBytes = stage4FlaggedBudgetBytes
	}
	out := make([]FlaggedOutput, 0, len(flagged))
	total := 2 // "[]"
	for i, f := range flagged {
		item := f
		if len(item.RawExcerpt) > stage4FlaggedExcerptMaxBytes {
			item.RawExcerpt = TruncateUTF8(item.RawExcerpt, stage4FlaggedExcerptMaxBytes-3) + "..."
		}
		if len(item.Error) > stage4FlaggedExcerptMaxBytes {
			item.Error = TruncateUTF8(item.Error, stage4FlaggedExcerptMaxBytes-3) + "..."
		}
		raw, err := json.Marshal(item)
		if err != nil {
			continue
		}
		sep := 0
		if len(out) > 0 {
			sep = 1
		}
		if total+sep+len(raw) > maxTotalBytes {
			omitted := len(flagged) - i
			summary := FlaggedOutput{
				Stage:     "summary",
				CharterID: "truncated",
				Error:     fmt.Sprintf("+%d additional flagged outputs omitted to stay within Stage 4 prompt budget", omitted),
			}
			if sRaw, err := json.Marshal(summary); err == nil && total+sep+len(sRaw) <= maxTotalBytes {
				out = append(out, summary)
			}
			break
		}
		out = append(out, item)
		total += sep + len(raw)
	}
	return out
}

func boundWarningsForPrompt(warnings []string, maxTotalBytes int) []string {
	if len(warnings) == 0 {
		return nil
	}
	if maxTotalBytes <= 0 {
		maxTotalBytes = stage4WarningsBudgetBytes
	}
	out := make([]string, 0, len(warnings))
	total := 2 // "[]"
	for i, w := range warnings {
		item := w
		if len(item) > stage4FlaggedExcerptMaxBytes {
			item = TruncateUTF8(item, stage4FlaggedExcerptMaxBytes-3) + "..."
		}
		raw, err := json.Marshal(item)
		if err != nil {
			continue
		}
		sep := 0
		if len(out) > 0 {
			sep = 1
		}
		if total+sep+len(raw) > maxTotalBytes {
			omitted := len(warnings) - i
			summary := fmt.Sprintf("... (+%d additional warnings omitted from Stage 4 prompt)", omitted)
			if sRaw, err := json.Marshal(summary); err == nil && total+sep+len(sRaw) <= maxTotalBytes {
				out = append(out, summary)
			}
			break
		}
		out = append(out, item)
		total += sep + len(raw)
	}
	return out
}

type stage2AUnit struct {
	charter        charter.Charter
	section        evidence.CopySection
	producesLedger bool
}

func readSectionText(ws *evidence.StagedWorkspace, sec evidence.CopySection) string {
	if ws != nil && ws.Dir != "" && sec.StagedRelPath != "" {
		if data, err := os.ReadFile(filepath.Join(ws.Dir, filepath.FromSlash(sec.StagedRelPath))); err == nil {
			return string(data)
		}
	}
	var b strings.Builder
	for _, sl := range sec.Slices {
		b.Write(sl.Content)
	}
	return b.String()
}

func resolveSectionedRoles(req Request) map[string]resolvedRole {
	roles := make(map[string]resolvedRole, len(req.Charters)+1)
	add := func(roleID string) {
		rp := resolveRoleProvider(req, roleID)
		// Sectioned mode ALWAYS enforces inline-only isolation (ToolPolicyNone).
		roles[roleID] = resolvedRole{
			RoleProvider: rp,
			ToolPolicy:   provider.ToolPolicyNone,
			ToolsEnabled: false,
		}
	}
	for _, c := range req.Charters {
		add(c.ID)
	}
	add(adjudicatorRoleID)
	return roles
}

func runSectioned(ctx context.Context, req Request, start time.Time) (Result, error) {
	diag := newDiagLogger(req.Stderr)
	roleConfigs := resolveSectionedRoles(req)
	maxRepairRetries := effectiveMaxRepairRetries(req)
	maxTimeoutRetries := effectiveMaxTimeoutRetries(req)
	plan := req.SectionedPlan

	selectedCharterIDs := make([]string, len(req.Charters))
	charterByID := make(map[string]charter.Charter, len(req.Charters))
	for i, c := range req.Charters {
		selectedCharterIDs[i] = c.ID
		charterByID[c.ID] = c
	}
	sectionByID := make(map[string]evidence.CopySection, len(plan.Sections))
	for _, sec := range plan.Sections {
		sectionByID[sec.ID] = sec
	}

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

	var auditBlindSpots []string

	// Build deterministic Stage 2A unit list from SectionedPlan.Assignments.
	var units []stage2AUnit
	for _, asgn := range plan.Assignments {
		c, ok := charterByID[asgn.CharterID]
		if !ok {
			continue
		}
		prodLedger := IsLedgerProducerCharter(c.ID)
		for _, sid := range asgn.SectionIDs {
			sec, ok := sectionByID[sid]
			if !ok {
				continue
			}
			units = append(units, stage2AUnit{
				charter:        c,
				section:        sec,
				producesLedger: prodLedger,
			})
		}
	}

	// Stage 2A: Parallel per-section independent investigation (toolsEnabled=false).
	emitProgress(req.OnProgress, ProgressEvent{
		Stage:   "stage2",
		Message: fmt.Sprintf("Running Stage 2A sectioned investigation (%d units across %d sections)", len(units), len(plan.Sections)),
	})

	type unitSlot struct {
		ok                bool
		findings          []Finding
		ledger            *SectionLedger
		groundNotes       []string
		capDropped        int
		capDroppedInvLocs int
		flagged           *FlaggedOutput
		model             string
		timedOut          bool
		elapsed           time.Duration
		cfgTimeout        string
	}
	slots := make([]unitSlot, len(units))

	stage2Ctx, cancel2A := context.WithCancelCause(ctx)
	defer cancel2A(nil)

	var sem2A chan struct{}
	if req.MaxConcurrency > 0 && req.MaxConcurrency < len(units) {
		sem2A = make(chan struct{}, req.MaxConcurrency)
	}

	s2Schema := Stage2Schema()
	ledgerSchema := Stage2SectionLedgerSchema()

	var progressMu sync.Mutex
	completed2A := 0
	timedOut2A := 0
	total2A := len(units)
	record2AProgress := func(timedOut bool) {
		progressMu.Lock()
		defer progressMu.Unlock()
		if stage2Ctx.Err() != nil {
			return
		}
		if timedOut {
			timedOut2A++
		} else {
			completed2A++
		}
		if req.OnProgress != nil {
			req.OnProgress(ProgressEvent{
				Stage:     "stage2",
				Message:   fmt.Sprintf("Stage 2A: %d/%d units done (%d timed out)", completed2A, total2A, timedOut2A),
				Completed: completed2A,
				Total:     total2A,
				TimedOut:  timedOut2A,
			})
		}
	}

	var wg2A sync.WaitGroup
	for i, u := range units {
		i, u := i, u
		rc := roleConfigs[u.charter.ID]
		unitLabel := fmt.Sprintf("%s@%s", u.charter.ID, u.section.ID)
		wg2A.Add(1)
		go func() {
			defer wg2A.Done()

			if !acquireSemaphore(ctx, stage2Ctx, sem2A, diag, "stage2a", unitLabel, rc.Provider.Name(), rc.Model) {
				return
			}
			if sem2A != nil {
				defer func() { <-sem2A }()
			}

			evCtx, err := evidence.BuildSectionInlinePack(req.Workspace, u.section, 0)
			if err != nil {
				handleWorkerError(ctx, stage2Ctx, cancel2A, diag, "stage2a", unitLabel, rc.Provider.Name(), rc.Model, 0, err)
				return
			}

			callStart := time.Now()
			var (
				findings     []Finding
				ledger       *SectionLedger
				model        string
				flaggedOut   *FlaggedOutput
				rawForRepair string
				invokeErr    error
			)

			if u.producesLedger {
				invReq := provider.InvokeRequest{
					SystemPrompt: BuildStage2SectionLedgerSystemPrompt(u.charter, req.Mode, u.section.ID),
					UserPrompt:   BuildStage2UserPrompt(evCtx, false),
					JSONSchema:   ledgerSchema,
					ToolPolicy:   provider.ToolPolicyNone,
					WorkspaceDir: req.Workspace.Dir,
					Model:        rc.Model,
					Timeout:      rc.Timeout,
				}
				var val Stage2SectionLedgerOutput
				val, model, flaggedOut, rawForRepair, invokeErr = invokeWithTimeoutRetry(
					ctx, stage2Ctx, rc.Provider, diag, "stage2a", unitLabel, invReq,
					func(raw []byte) (Stage2SectionLedgerOutput, error) {
						return ValidateStage2SectionLedgerOutput(raw, u.section.ID)
					},
					"", maxRepairRetries, maxTimeoutRetries,
				)
				if invokeErr == nil && flaggedOut == nil {
					findings = val.Findings
					ledCopy := val.SectionLedger
					ledger = &ledCopy
				}
			} else {
				invReq := provider.InvokeRequest{
					SystemPrompt: BuildStage2SystemPrompt(u.charter, req.Mode, false, charter.TargetCopy),
					UserPrompt:   BuildStage2UserPrompt(evCtx, false),
					JSONSchema:   s2Schema,
					ToolPolicy:   provider.ToolPolicyNone,
					WorkspaceDir: req.Workspace.Dir,
					Model:        rc.Model,
					Timeout:      rc.Timeout,
				}
				var val Stage2Output
				val, model, flaggedOut, rawForRepair, invokeErr = invokeWithTimeoutRetry(
					ctx, stage2Ctx, rc.Provider, diag, "stage2a", unitLabel, invReq,
					ValidateStage2,
					"", maxRepairRetries, maxTimeoutRetries,
				)
				if invokeErr == nil && flaggedOut == nil {
					findings = val.Findings
				}
			}

			elapsed := time.Since(callStart)
			if invokeErr != nil {
				if errors.Is(invokeErr, provider.ErrTimeout) && ctx.Err() == nil && stage2Ctx.Err() == nil {
					cfgTimeout := formatConfiguredTimeout(rc.Timeout)
					var rawExcerpt string
					if rawForRepair != "" {
						rawExcerpt = ExtractRepairPayload(rawForRepair, ExcerptMaxBytes)
					}
					fo := &FlaggedOutput{
						Stage:      "stage2a",
						CharterID:  unitLabel,
						Error:      fmt.Sprintf("provider timeout after %s (configured timeout %s); raise timeout to allow more time", elapsed.Round(time.Millisecond), cfgTimeout),
						RawExcerpt: rawExcerpt,
					}
					slots[i] = unitSlot{
						flagged:    fo,
						model:      model,
						timedOut:   true,
						elapsed:    elapsed,
						cfgTimeout: cfgTimeout,
					}
					diag.log(diagEvent{
						Stage:    "stage2a",
						Charter:  unitLabel,
						Provider: rc.Provider.Name(),
						Model:    model,
						Duration: elapsed,
						Status:   "timeout",
						Err:      invokeErr,
						Excerpt:  rawExcerpt,
					})
					record2AProgress(true)
					return
				}
				handleWorkerError(ctx, stage2Ctx, cancel2A, diag, "stage2a", unitLabel, rc.Provider.Name(), rc.Model, elapsed, invokeErr)
				return
			}
			if flaggedOut != nil {
				slots[i] = unitSlot{flagged: flaggedOut, model: model}
				record2AProgress(false)
				return
			}

			// Authoritative Stage 2A [Si] location tagging (anti-spoofing).
			normFindings := make([]Finding, len(findings))
			copy(normFindings, findings)
			for idx := range normFindings {
				normFindings[idx].Location = NormalizeStage2ALocation(u.section.ID, normFindings[idx].Location)
			}

			// Zero-LLM grounding against staged section prose.
			sectionText := readSectionText(req.Workspace, u.section)
			grounded, groundNotes := GroundStage2AFindings(normFindings, sectionText)

			// Enforce per-unit findings byte cap (16 KiB).
			capped, capDropped, capDroppedInvLocs := EnforcePerUnitFindingsCap(u.charter.ID, grounded, int(evidence.MaxFindingsBytesPerUnit))

			slots[i] = unitSlot{
				ok:                true,
				findings:          capped,
				ledger:            ledger,
				groundNotes:       groundNotes,
				capDropped:        capDropped,
				capDroppedInvLocs: capDroppedInvLocs,
				model:             model,
			}
			record2AProgress(false)
		}()
	}

	wg2A.Wait()
	if stage2Ctx.Err() != nil {
		return Result{}, resolveStageError(ctx, stage2Ctx)
	}

	// Collect Stage 2A results deterministically by slot index.
	observedModels := make(map[string]string, len(req.Charters)+1)
	var flagged []FlaggedOutput
	var rawFindings []IndexedFinding

	type secStats struct {
		assigned       int
		valid          int
		timedOut       []string
		timedOutCfgs   []string
		unrepairable   []string
		ledgerAssigned int
		ledgerValid    int
	}
	statsBySec := make(map[string]*secStats, len(plan.Sections))
	for _, sec := range plan.Sections {
		statsBySec[sec.ID] = &secStats{}
	}
	ledgersBySection := make(map[string]map[string]SectionLedger, len(plan.Sections))
	charterValidUnits := make(map[string]int, len(req.Charters))
	charterTimedOutUnits := make(map[string]int, len(req.Charters))

	for i, u := range units {
		s := slots[i]
		st := statsBySec[u.section.ID]
		st.assigned++
		if u.producesLedger {
			st.ledgerAssigned++
		}
		if s.model != "" && observedModels[u.charter.ID] == "" {
			observedModels[u.charter.ID] = s.model
		}
		if s.ok {
			st.valid++
			charterValidUnits[u.charter.ID]++
			if u.producesLedger && s.ledger != nil {
				st.ledgerValid++
				if ledgersBySection[u.section.ID] == nil {
					ledgersBySection[u.section.ID] = make(map[string]SectionLedger)
				}
				ledgersBySection[u.section.ID][u.charter.ID] = *s.ledger
			}
			for _, f := range s.findings {
				rawFindings = append(rawFindings, IndexedFinding{
					CharterID: u.charter.ID,
					Finding:   f,
				})
			}
			for _, note := range s.groundNotes {
				auditBlindSpots = append(auditBlindSpots, note)
			}
			if s.capDropped > 0 {
				w := fmt.Sprintf("stage2a %s@%s dropped %d non-inventory finding(s) exceeding %d-byte per-unit cap",
					u.charter.ID, u.section.ID, s.capDropped, evidence.MaxFindingsBytesPerUnit)
				warnings = append(warnings, w)
				diag.logWarning("stage2a", w)
				auditBlindSpots = append(auditBlindSpots, w)
			}
			if s.capDroppedInvLocs > 0 {
				w := fmt.Sprintf("stage2a %s@%s omitted %d em-dash inventory location(s) to fit %d-byte per-unit cap",
					u.charter.ID, u.section.ID, s.capDroppedInvLocs, evidence.MaxFindingsBytesPerUnit)
				warnings = append(warnings, w)
				diag.logWarning("stage2a", w)
				auditBlindSpots = append(auditBlindSpots, w)
			}
		} else if s.flagged != nil {
			flagged = append(flagged, *s.flagged)
			if s.timedOut {
				charterTimedOutUnits[u.charter.ID]++
				st.timedOut = append(st.timedOut, u.charter.ID)
				st.timedOutCfgs = append(st.timedOutCfgs, s.cfgTimeout)
				w := fmt.Sprintf("stage2a %s@%s timed out after %s (configured timeout %s); review continued without it",
					u.charter.ID, u.section.ID, s.elapsed.Round(time.Millisecond), s.cfgTimeout)
				warnings = append(warnings, w)
				diag.logWarning("stage2a", w)
				auditBlindSpots = append(auditBlindSpots, fmt.Sprintf("Stage 2A unit %s@%s timed out", u.charter.ID, u.section.ID))
			} else {
				st.unrepairable = append(st.unrepairable, u.charter.ID)
				auditBlindSpots = append(auditBlindSpots, fmt.Sprintf("Stage 2A unit %s@%s produced unrepairable output", u.charter.ID, u.section.ID))
			}
		}
	}

	// Deterministic per-section quorum check (S1..SK): every section MUST meet >= ceil(assigned/2).
	missingSections := make(map[string]bool)
	for _, sec := range plan.Sections {
		st := statsBySec[sec.ID]
		minQuorum := (st.assigned + 1) / 2
		if st.valid < minQuorum {
			var qErr error
			if len(st.timedOut) > 0 {
				cfgTimeout := summarizeTimeouts(st.timedOutCfgs)
				qErr = fmt.Errorf(
					"stage2a section %s: insufficient quorum (%d/%d valid, need >= %d): timed_out=[%s] (configured timeout %s); raise timeout to allow more time: %w",
					sec.ID, st.valid, st.assigned, minQuorum,
					strings.Join(st.timedOut, ", "), cfgTimeout, provider.ErrTimeout,
				)
			} else {
				qErr = fmt.Errorf(
					"stage2a section %s: insufficient quorum (%d/%d valid, need >= %d): unrepairable=[%s]",
					sec.ID, st.valid, st.assigned, minQuorum, strings.Join(st.unrepairable, ", "),
				)
			}
			diag.log(diagEvent{
				Stage:    "stage2a",
				Provider: summarizeProviders(selectedCharterIDs, roleConfigs),
				Model:    summarizeModels(selectedCharterIDs, roleConfigs, observedModels),
				Status:   "error",
				Err:      qErr,
			})
			return Result{}, qErr
		}
		if st.ledgerAssigned > 0 && st.ledgerValid == 0 {
			missingSections[sec.ID] = true
			msg := fmt.Sprintf("section %s: all ledger producers failed/timed out; Stage 2B synthesis ran with missing ledger", sec.ID)
			warnings = append(warnings, msg)
			diag.logWarning("stage2a", msg)
			auditBlindSpots = append(auditBlindSpots, msg)
		}
	}

	// Merge per-section ledgers in canonical charter order (independent of completion order).
	mergedLedgers := make(map[string]SectionLedger, len(plan.Sections))
	for _, sec := range plan.Sections {
		if missingSections[sec.ID] {
			continue
		}
		byC := ledgersBySection[sec.ID]
		if len(byC) == 0 {
			continue
		}
		merged, truncWarns := MergeSectionLedgers(sec.ID, byC, int(evidence.MaxLedgerBytesPerSection))
		mergedLedgers[sec.ID] = merged
		for _, w := range truncWarns {
			warnings = append(warnings, w)
			diag.logWarning("stage2a", w)
			auditBlindSpots = append(auditBlindSpots, w)
		}
	}
	ledgerText := FormatMergedLedgers(plan.Sections, mergedLedgers, missingSections)

	// Stage 2B: Cross-Section Synthesis (when synthesis charters are present).
	if len(plan.SynthesisCharters) > 0 {
		type synthSlot struct {
			ok         bool
			findings   []Finding
			flagged    *FlaggedOutput
			model      string
			timedOut   bool
			elapsed    time.Duration
			cfgTimeout string
		}
		synthSlots := make([]synthSlot, len(plan.SynthesisCharters))

		stage2BCtx, cancel2B := context.WithCancelCause(ctx)
		defer cancel2B(nil)

		var sem2B chan struct{}
		if req.MaxConcurrency > 0 && req.MaxConcurrency < len(plan.SynthesisCharters) {
			sem2B = make(chan struct{}, req.MaxConcurrency)
		}

		var wg2B sync.WaitGroup
		for i, cid := range plan.SynthesisCharters {
			i, cid := i, cid
			c, ok := charterByID[cid]
			if !ok {
				continue
			}
			rc := roleConfigs[cid]
			wg2B.Add(1)
			go func() {
				defer wg2B.Done()

				if !acquireSemaphore(ctx, stage2BCtx, sem2B, diag, "stage2b", cid, rc.Provider.Name(), rc.Model) {
					return
				}
				if sem2B != nil {
					defer func() { <-sem2B }()
				}

				evCtx, err := evidence.BuildSynthesisInlinePack(req.Workspace, ledgerText, 0)
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					fo := &FlaggedOutput{
						Stage:     "stage2b",
						CharterID: cid,
						Error:     fmt.Sprintf("synthesis inline pack error: %v", err),
					}
					synthSlots[i] = synthSlot{flagged: fo, model: rc.Model}
					diag.log(diagEvent{
						Stage:    "stage2b",
						Charter:  cid,
						Provider: rc.Provider.Name(),
						Model:    rc.Model,
						Status:   "error",
						Err:      err,
					})
					return
				}

				invReq := provider.InvokeRequest{
					SystemPrompt: BuildStage2BSynthesisSystemPrompt(c, req.Mode, len(plan.Sections)),
					UserPrompt:   BuildStage2UserPrompt(evCtx, false),
					JSONSchema:   s2Schema,
					ToolPolicy:   provider.ToolPolicyNone,
					WorkspaceDir: req.Workspace.Dir,
					Model:        rc.Model,
					Timeout:      rc.Timeout,
				}

				callStart := time.Now()
				val, model, flaggedOut, rawForRepair, invokeErr := invokeWithTimeoutRetry(
					ctx, stage2BCtx, rc.Provider, diag, "stage2b", cid, invReq,
					ValidateStage2,
					"", maxRepairRetries, maxTimeoutRetries,
				)
				elapsed := time.Since(callStart)
				if invokeErr != nil {
					if ctx.Err() != nil {
						return
					}
					cfgTimeout := formatConfiguredTimeout(rc.Timeout)
					var rawExcerpt string
					if rawForRepair != "" {
						rawExcerpt = ExtractRepairPayload(rawForRepair, ExcerptMaxBytes)
					}
					isTimeout := errors.Is(invokeErr, provider.ErrTimeout)
					errMsg := invokeErr.Error()
					status := "error"
					if isTimeout {
						errMsg = fmt.Sprintf("provider timeout after %s (configured timeout %s); raise timeout to allow more time", elapsed.Round(time.Millisecond), cfgTimeout)
						status = "timeout"
					}
					fo := &FlaggedOutput{
						Stage:      "stage2b",
						CharterID:  cid,
						Error:      errMsg,
						RawExcerpt: rawExcerpt,
					}
					synthSlots[i] = synthSlot{
						flagged:    fo,
						model:      model,
						timedOut:   isTimeout,
						elapsed:    elapsed,
						cfgTimeout: cfgTimeout,
					}
					diag.log(diagEvent{
						Stage:    "stage2b",
						Charter:  cid,
						Provider: rc.Provider.Name(),
						Model:    model,
						Duration: elapsed,
						Status:   status,
						Err:      invokeErr,
						Excerpt:  rawExcerpt,
					})
					return
				}
				if flaggedOut != nil {
					synthSlots[i] = synthSlot{flagged: flaggedOut, model: model}
					return
				}

				normFindings := make([]Finding, len(val.Findings))
				copy(normFindings, val.Findings)
				for idx := range normFindings {
					normFindings[idx].Location = NormalizeStage2BLocation(len(plan.Sections), normFindings[idx].Location)
					// Stage 2B never sees raw prose; deterministically cap to target_text_only.
					normFindings[idx].EvidenceBasis = EvidenceBasisTargetTextOnly
				}
				synthSlots[i] = synthSlot{ok: true, findings: normFindings, model: model}
			}()
		}

		wg2B.Wait()
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if stage2BCtx.Err() != nil {
			return Result{}, resolveStageError(ctx, stage2BCtx)
		}

		valid2B := 0
		for i, cid := range plan.SynthesisCharters {
			s := synthSlots[i]
			if s.model != "" && observedModels[cid] == "" {
				observedModels[cid] = s.model
			}
			if s.ok {
				valid2B++
				for _, f := range s.findings {
					rawFindings = append(rawFindings, IndexedFinding{
						CharterID:   cid,
						Finding:     f,
						fromStage2B: true,
					})
				}
			} else if s.flagged != nil {
				flagged = append(flagged, *s.flagged)
			}
		}
		if valid2B == 0 {
			msg := fmt.Sprintf("cross-section synthesis failed: all %d Stage 2B synthesis charter(s) failed or timed out", len(plan.SynthesisCharters))
			warnings = append(warnings, msg)
			diag.logWarning("stage2b", msg)
			auditBlindSpots = append(auditBlindSpots, msg)
		} else if valid2B < len(plan.SynthesisCharters) {
			msg := fmt.Sprintf("cross-section synthesis degraded: %d/%d Stage 2B synthesis charter(s) succeeded", valid2B, len(plan.SynthesisCharters))
			warnings = append(warnings, msg)
			diag.logWarning("stage2b", msg)
			auditBlindSpots = append(auditBlindSpots, msg)
		}
	}

	// Deterministic global indexing & Stage 3/4 findings reserve compaction (64 KiB).
	indexedFindings := sortAndIndexFindingsWithPrefix(rawFindings, "F")
	indexedFindings, compactedCount, droppedCount, droppedInvLocs := compactSectionedFindings(indexedFindings, int(evidence.Stage34FindingsReserveBytes))
	if compactedCount > 0 || droppedCount > 0 || droppedInvLocs > 0 {
		msg := fmt.Sprintf(
			"sectioned findings compacted to fit %d-byte Stage 3/4 reserve (compacted_inventories=%d, dropped_findings=%d)",
			evidence.Stage34FindingsReserveBytes, compactedCount, droppedCount,
		)
		if droppedInvLocs > 0 {
			msg = fmt.Sprintf(
				"sectioned findings compacted to fit %d-byte Stage 3/4 reserve (compacted_inventories=%d, dropped_findings=%d, dropped_inventory_locations=%d)",
				evidence.Stage34FindingsReserveBytes, compactedCount, droppedCount, droppedInvLocs,
			)
		}
		warnings = append(warnings, msg)
		diag.logWarning("stage2", msg)
		auditBlindSpots = append(auditBlindSpots, msg)
		// Re-assign dense sequential F-001..F-NNN IDs after compaction.
		for i := range indexedFindings {
			indexedFindings[i].ID = fmt.Sprintf("F-%03d", i+1)
		}
	}

	// Participating charters for Stage 3: 1 pass per selected charter with >= 1 valid Stage 2A unit.
	var stage3Participants []charter.Charter
	var s2FullyTimedOut []string
	for _, c := range req.Charters {
		if charterValidUnits[c.ID] > 0 {
			stage3Participants = append(stage3Participants, c)
		} else if charterTimedOutUnits[c.ID] > 0 {
			s2FullyTimedOut = append(s2FullyTimedOut, c.ID)
		}
	}

	return finalizeStage34Tail(stage34TailParams{
		req:                     req,
		diag:                    diag,
		start:                   start,
		selectedCharterIDs:      selectedCharterIDs,
		roleConfigs:             roleConfigs,
		observedModels:          observedModels,
		indexedFindings:         indexedFindings,
		stage3Participants:      stage3Participants,
		s2TimedOut:              s2FullyTimedOut,
		flagged:                 flagged,
		warnings:                warnings,
		adjudicatorToolsEnabled: false,
		extraAuditBlindSpots:    auditBlindSpots,
		runS3: func(validFindingIDs map[string]struct{}) (stage3Outcome, error) {
			return runSectionedStage3(ctx, req, diag, stage3Participants, ledgerText, indexedFindings, validFindingIDs, roleConfigs, maxRepairRetries)
		},
		runS4: func(indexedS3 []IndexedFinding, validFindingIDs map[string]struct{}, stage3Challenges []CharterChallenges, flagged []FlaggedOutput, warnings []string, stage3TimedOut []string, liteStage3Skipped bool) (Stage4Output, []string, string, error) {
			return runSectionedStage4(
				ctx, req, diag, selectedCharterIDs, ledgerText, indexedFindings, indexedS3, validFindingIDs,
				stage3Challenges, flagged, warnings, s2FullyTimedOut, stage3TimedOut, liteStage3Skipped,
				roleConfigs[adjudicatorRoleID], maxRepairRetries,
			)
		},
	})
}

func runSectionedStage3(
	ctx context.Context,
	req Request,
	diag *diagLogger,
	participants []charter.Charter,
	ledgerText string,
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

			evCtx, err := evidence.BuildSynthesisInlinePack(req.Workspace, ledgerText, 0)
			if err != nil {
				handleWorkerError(ctx, stageCtx, cancel, diag, "stage3", c.ID, rc.Provider.Name(), rc.Model, 0, err)
				return
			}
			userPrompt, err := BuildStage3UserPrompt(evCtx, indexedFindings, false)
			if err != nil {
				handleWorkerError(ctx, stageCtx, cancel, diag, "stage3", c.ID, rc.Provider.Name(), rc.Model, 0, err)
				return
			}
			if maxInline := maxInlineBudget(req.Workspace); len(userPrompt) > maxInline {
				sizeErr := fmt.Errorf("%w: stage3 assembled user prompt (%d bytes) exceeds max inline budget (%d bytes)",
					secerr.ErrValidation, len(userPrompt), maxInline)
				handleWorkerError(ctx, stageCtx, cancel, diag, "stage3", c.ID, rc.Provider.Name(), rc.Model, 0, sizeErr)
				return
			}

			invReq := provider.InvokeRequest{
				SystemPrompt: BuildStage3SectionedSystemPrompt(c, req.Mode),
				UserPrompt:   userPrompt,
				JSONSchema:   schema,
				ToolPolicy:   provider.ToolPolicyNone,
				WorkspaceDir: req.Workspace.Dir,
				Model:        rc.Model,
				Timeout:      rc.Timeout,
			}

			callStart := time.Now()
			val, model, flagged, rawForRepair, err := invokeWithTimeoutRetry(
				ctx, stageCtx, rc.Provider, diag, "stage3", c.ID, invReq,
				func(raw []byte) (stage3Validated, error) {
					out, warns, verr := validateStage3(raw, validFindingIDs, true)
					if verr != nil {
						return stage3Validated{}, verr
					}
					return stage3Validated{output: out, warnings: warns}, nil
				},
				repairContext, maxRepairRetries, effectiveMaxTimeoutRetries(req),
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
					slots[i] = slot{flagged: fo, model: model, timedOut: true, elapsed: elapsed, cfgTimeout: cfgTimeout}
					return
				}
				handleWorkerError(ctx, stageCtx, cancel, diag, "stage3", c.ID, rc.Provider.Name(), rc.Model, elapsed, err)
				return
			}
			if flagged != nil {
				slots[i] = slot{flagged: flagged, model: model}
				return
			}
			slots[i] = slot{ok: true, output: val.output, warnings: val.warnings, model: model}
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

func runSectionedStage4(
	ctx context.Context,
	req Request,
	diag *diagLogger,
	selectedCharterIDs []string,
	ledgerText string,
	indexedFindings []IndexedFinding,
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
) (Stage4Output, []string, string, error) {
	evCtx, err := evidence.BuildSynthesisInlinePack(req.Workspace, ledgerText, 0)
	if err != nil {
		return Stage4Output{}, nil, "", err
	}

	boundedFlagged := boundFlaggedOutputsForPrompt(flagged, stage4FlaggedBudgetBytes)
	boundedWarnings := boundWarningsForPrompt(warnings, stage4WarningsBudgetBytes)

	userPrompt, err := BuildStage4UserPrompt(Stage4PromptInput{
		EvidenceContext:   evCtx,
		ToolsEnabled:      false,
		SelectedCharters:  req.Charters,
		Stage2Findings:    indexedFindings,
		Stage3Challenges:  stage3Challenges,
		Stage3NewFindings: indexedS3,
		FlaggedOutputs:    boundedFlagged,
		Warnings:          boundedWarnings,
		Stage2TimedOut:    stage2TimedOut,
		Stage3TimedOut:    stage3TimedOut,
		LiteStage3Skipped: liteStage3Skipped,
	})
	if err != nil {
		return Stage4Output{}, nil, "", err
	}
	if maxInline := maxInlineBudget(req.Workspace); len(userPrompt) > maxInline {
		return Stage4Output{}, nil, "", fmt.Errorf(
			"%w: stage4 assembled user prompt (%d bytes) exceeds max inline budget (%d bytes)",
			secerr.ErrValidation, len(userPrompt), maxInline,
		)
	}

	repairCtxPacket := struct {
		SelectedCharters  []string            `json:"selected_charters"`
		Stage2Findings    []IndexedFinding    `json:"stage2_findings"`
		Stage3Challenges  []CharterChallenges `json:"stage3_challenges"`
		Stage3NewFindings []IndexedFinding    `json:"stage3_new_findings"`
		FlaggedOutputs    []FlaggedOutput     `json:"flagged_outputs"`
	}{
		SelectedCharters:  selectedCharterIDs,
		Stage2Findings:    nonNilSlice(indexedFindings),
		Stage3Challenges:  nonNilSlice(stage3Challenges),
		Stage3NewFindings: nonNilSlice(indexedS3),
		FlaggedOutputs:    nonNilSlice(boundedFlagged),
	}
	repairCtxJSON, err := json.Marshal(repairCtxPacket)
	if err != nil {
		return Stage4Output{}, nil, "", fmt.Errorf("stage4: marshal repair context: %w", err)
	}

	invReq := provider.InvokeRequest{
		SystemPrompt: BuildStage4SectionedSystemPrompt(req.Mode),
		UserPrompt:   userPrompt,
		JSONSchema:   Stage4Schema(),
		ToolPolicy:   provider.ToolPolicyNone,
		WorkspaceDir: req.Workspace.Dir,
		Model:        rc.Model,
		Timeout:      rc.Timeout,
	}

	callStart := time.Now()
	val, model, flaggedOut, _, err := invokeWithRepair(
		ctx, rc.Provider, diag, "stage4", adjudicatorRoleID, invReq,
		func(raw []byte) (stage4Validated, error) {
			out, warns, verr := ValidateStage4(raw, validFindingIDs, selectedCharterIDs)
			if verr != nil {
				return stage4Validated{}, verr
			}
			return stage4Validated{output: out, warnings: warns}, nil
		},
		string(repairCtxJSON), maxRepairRetries,
	)
	elapsed := time.Since(callStart)
	if err != nil {
		if errors.Is(err, provider.ErrTimeout) && ctx.Err() == nil {
			cfgTimeout := formatConfiguredTimeout(rc.Timeout)
			err = fmt.Errorf(
				"stage=stage4 charter=%s: provider timeout after %s (configured timeout %s); raise timeout to allow more time: %w",
				adjudicatorRoleID, elapsed.Round(time.Millisecond), cfgTimeout, err,
			)
		}
		diag.log(diagEvent{
			Stage:    "stage4",
			Charter:  adjudicatorRoleID,
			Provider: rc.Provider.Name(),
			Model:    rc.Model,
			Duration: elapsed,
			Status:   "error",
			Err:      err,
		})
		return Stage4Output{}, nil, "", err
	}
	if flaggedOut != nil {
		if maxRepairRetries == 0 {
			return Stage4Output{}, nil, "", fmt.Errorf("stage4 adjudicator failed validation: %s", flaggedOut.Error)
		}
		return Stage4Output{}, nil, "", fmt.Errorf("stage4 adjudicator failed validation after repair retry: %s", flaggedOut.Error)
	}
	return val.output, val.warnings, model, nil
}
