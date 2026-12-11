package estimator

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	maxFileScanBytes  int64 = 64 << 10  // 64 KiB prefix per staged file
	maxTotalScanBytes int64 = 512 << 10 // 512 KiB total content scan budget

	smallMaxFiles    = 3
	smallMaxBytes    = int64(16 << 10)  // 16 KiB
	largeMinFiles    = 12
	largeMinBytes    = int64(128 << 10) // 128 KiB

	reasonTier1Ruleset          = "tier 1 ruleset trigger (--rules provided)"
	reasonTier1Skeptics         = "tier 1 security trigger (.skeptics/ or skeptics.yaml)"
	reasonBelowSpecThreshold    = "below spec signal threshold (1 content match; need >= 2 or path match)"
)

// Estimate executes Phase B of the deterministic Estimator: computes scope
// metrics, extracts full-patch diff headers and bounded content prefixes
// (excluding RoleRules), scores charter activation signals, and produces a
// deterministic, capped 3-tier panel selection with explicit Skipped reasons.
func Estimate(req Request) (Result, error) {
	if req.Workspace == nil || strings.TrimSpace(req.Workspace.Dir) == "" {
		return Result{}, fmt.Errorf("%w: workspace must not be nil", secerr.ErrValidation)
	}
	if err := req.Mode.Validate(); err != nil {
		return Result{}, err
	}
	switch req.TargetKind {
	case charter.TargetSpec, charter.TargetCode, charter.TargetCopy:
	default:
		return Result{}, fmt.Errorf("%w: invalid target kind %q (must be %q, %q, or %q)", secerr.ErrValidation, req.TargetKind, charter.TargetSpec, charter.TargetCode, charter.TargetCopy)
	}
	if req.MaxReviewers <= 0 {
		return Result{}, fmt.Errorf("%w: max_reviewers must be positive (got %d)", secerr.ErrValidation, req.MaxReviewers)
	}
	if len(req.Catalog) == 0 {
		return Result{}, fmt.Errorf("%w: charter catalog must not be empty", secerr.ErrValidation)
	}

	recommendedMode := req.RecommendedMode
	if recommendedMode == "" {
		recommendedMode = req.Mode
	} else if err := recommendedMode.Validate(); err != nil {
		return Result{}, err
	}

	root, err := os.OpenRoot(req.Workspace.Dir)
	if err != nil {
		return Result{}, fmt.Errorf("open staged workspace %q: %w", req.Workspace.Dir, err)
	}
	defer root.Close()

	// 1. Collect paths, full-patch diff headers, scope metrics, and bounded content.
	pathSet := make(map[string]struct{})
	addExtractedPath := func(raw string) {
		norm := normalizePath(raw)
		if norm != "" {
			pathSet[norm] = struct{}{}
		}
	}

	// On TargetCode, include caller-provided OriginalTargets as-is.
	// On non-code kinds (TargetSpec, TargetCopy), sanitize OriginalTargets so
	// absolute host paths outside RepoRoot never leak ancestor directories
	// (e.g. /home/alice/world/ch1.md -> ch1.md) into signal matching or
	// signal_contexts, while stripping RepoRoot when inside a repo so legitimate
	// in-repo relative segments (e.g. quests/goblin.md) still match and leading
	// docs/ prefixes do not false-positive specialists like product-ux-design.
	for _, orig := range req.OriginalTargets {
		if req.TargetKind != charter.TargetCode {
			addExtractedPath(nonCodeSafeTargetPath(orig, req.RepoRoot))
		} else {
			addExtractedPath(orig)
		}
	}

	var (
		metrics      ScopeMetrics
		diffPathSet  = make(map[string]struct{})
		scannedFiles []scannedFile
		remaining    = maxTotalScanBytes
	)

	for _, sf := range req.Workspace.Manifest.StagedFiles {
		switch sf.Role {
		case evidence.RoleRules:
			metrics.HasRules = true
			// Explicitly excluded from specialist signal scanning.
			continue

		case evidence.RoleTarget:
			metrics.TargetFiles++
			metrics.TotalBytes += sf.Bytes
			normRel := normalizePath(sf.RelPath)
			addExtractedPath(normRel)
			if stripped := stripStagedTargetPrefix(normRel); stripped != "" {
				addExtractedPath(stripped)
			}

		case evidence.RoleDiff:
			metrics.HasDiff = true
			metrics.TotalBytes += sf.Bytes
			// Full-patch header extraction decoupled from the 64 KiB content scan cap.
			diffPaths, err := extractDiffPathsFromRoot(root, sf.RelPath)
			if err != nil {
				return Result{}, fmt.Errorf("extract diff headers from %q: %w", sf.RelPath, err)
			}
			for _, dp := range diffPaths {
				diffPathSet[dp] = struct{}{}
				addExtractedPath(dp)
			}

		case evidence.RoleTask:
			// Scanned for content signals below; does not count toward target/diff scope metrics.

		default:
			// RoleContext and RoleRepo are excluded from Estimator scanning.
			continue
		}

		// Bounded prefix read for RoleTarget, RoleDiff, and RoleTask.
		if remaining > 0 {
			limit := maxFileScanBytes
			if remaining < limit {
				limit = remaining
			}
			chunk, err := readPrefixFromRoot(root, sf.RelPath, limit)
			if err != nil {
				return Result{}, fmt.Errorf("scan staged file %q: %w", sf.RelPath, err)
			}
			if len(chunk) > 0 {
				scannedFiles = append(scannedFiles, scannedFile{
					relPath: normalizePath(sf.RelPath),
					content: string(chunk),
				})
				remaining -= int64(len(chunk))
				metrics.ScanBytes += int64(len(chunk))
			}
		}
	}

	if metrics.HasDiff {
		if len(diffPathSet) > 0 {
			metrics.DiffFiles = len(diffPathSet)
		} else {
			metrics.DiffFiles = 1
		}
	}
	metrics.TotalFiles = metrics.TargetFiles + metrics.DiffFiles

	scopeTier := classifyScopeTier(metrics)

	// Prepare normalized path structures for signal matching.
	extractedPaths := make([]string, 0, len(pathSet))
	for p := range pathSet {
		extractedPaths = append(extractedPaths, p)
	}
	sort.Strings(extractedPaths)

	lowerPaths := make([]string, len(extractedPaths))
	pathSegments := make(map[string]string, len(extractedPaths)*2)
	for i, p := range extractedPaths {
		lp := strings.ToLower(p)
		lowerPaths[i] = lp
		for _, seg := range strings.Split(lp, "/") {
			if seg != "" {
				if _, exists := pathSegments[seg]; !exists {
					pathSegments[seg] = p
				}
			}
		}
	}

	// 2. Match activation signals across all compatible charters in catalog.
	matchedByID := make(map[string][]string, len(req.Catalog))
	contextsByID := make(map[string][]SignalMatch, len(req.Catalog))
	pathCountByID := make(map[string]int, len(req.Catalog))
	contentCountByID := make(map[string]int, len(req.Catalog))
	globalSignalsSet := make(map[string]struct{})
	for _, c := range req.Catalog {
		if !c.CompatibleWith(string(req.Mode), req.TargetKind) {
			continue
		}
		var matched []string
		var contexts []SignalMatch
		var pathCount, contentCount int
		seenSig := make(map[string]struct{}, len(c.ActivationSignals))
		for _, sig := range c.ActivationSignals {
			if _, dup := seenSig[sig]; dup {
				continue
			}
			if sm, ok := matchSignal(sig, lowerPaths, extractedPaths, pathSegments, scannedFiles); ok {
				seenSig[sig] = struct{}{}
				matched = append(matched, sig)
				contexts = append(contexts, sm)
				if sm.Kind == SignalKindPath {
					pathCount++
				} else {
					contentCount++
				}
				globalSignalsSet[sig] = struct{}{}
			}
		}
		if matched == nil {
			matched = []string{}
		}
		sort.Slice(contexts, func(i, j int) bool {
			return contexts[i].Signal < contexts[j].Signal
		})
		matchedByID[c.ID] = matched
		contextsByID[c.ID] = contexts
		pathCountByID[c.ID] = pathCount
		contentCountByID[c.ID] = contentCount
	}

	allMatchedSignals := make([]string, 0, len(globalSignalsSet))
	for sig := range globalSignalsSet {
		allMatchedSignals = append(allMatchedSignals, sig)
	}
	sort.Strings(allMatchedSignals)

	res := Result{
		RecommendedMode: recommendedMode,
		EffectiveMode:   req.Mode,
		TargetKind:      req.TargetKind,
		ScopeTier:       scopeTier,
		Metrics:         metrics,
		MaxReviewers:    req.MaxReviewers,
		MatchedSignals:  allMatchedSignals,
		Selected:        []Selection{},
		Skipped:         []Selection{},
	}

	// 3. Explicit --charters override mode.
	if len(req.ExplicitCharters) > 0 {
		chosen, err := charter.SelectForTarget(req.Catalog, string(req.Mode), req.TargetKind, req.ExplicitCharters)
		if err != nil {
			return Result{}, err
		}
		chosenSet := make(map[string]struct{}, len(chosen))
		for _, c := range chosen {
			chosenSet[c.ID] = struct{}{}
			res.Selected = append(res.Selected, Selection{
				CharterID:      c.ID,
				Group:          c.Group,
				Source:         c.Source,
				Reason:         "explicit --charters override",
				MatchedSignals: matchedByID[c.ID],
				SignalContexts: contextsByID[c.ID],
			})
		}
		for _, c := range req.Catalog {
			if !c.CompatibleWith(string(req.Mode), req.TargetKind) {
				continue
			}
			if _, ok := chosenSet[c.ID]; ok {
				continue
			}
			res.Skipped = append(res.Skipped, Selection{
				CharterID:      c.ID,
				Group:          c.Group,
				Source:         c.Source,
				Reason:         "not in --charters override",
				MatchedSignals: matchedByID[c.ID],
				SignalContexts: contextsByID[c.ID],
			})
		}
		res.SignalContexts = deriveResultSignalContexts(res.Selected, res.Skipped)
		return res, nil
	}

	// 4. Dynamic 3-tier priority selection.
	byID := make(map[string]charter.Charter, len(req.Catalog))
	catalogOrder := make(map[string]int, len(req.Catalog))
	for i, c := range req.Catalog {
		if !c.CompatibleWith(string(req.Mode), req.TargetKind) {
			continue
		}
		byID[c.ID] = c
		catalogOrder[c.ID] = i
	}

	var candidates []Selection
	candidateIdx := make(map[string]int, len(byID))
	addCandidate := func(id, reason string) {
		if _, dup := candidateIdx[id]; dup {
			return
		}
		c, ok := byID[id]
		if !ok {
			return
		}
		candidateIdx[id] = len(candidates)
		candidates = append(candidates, Selection{
			CharterID:      c.ID,
			Group:          c.Group,
			Source:         c.Source,
			Reason:         reason,
			MatchedSignals: matchedByID[c.ID],
			SignalContexts: contextsByID[c.ID],
		})
	}

	// Tier 1: Explicit --rules promotion (slot #1) followed by .skeptics/ or skeptics.yaml security priority.
	if metrics.HasRules {
		addCandidate("ruleset-compliance", reasonTier1Ruleset)
	}
	if touchesSkepticsConfig(extractedPaths) {
		addCandidate("security-abuse", reasonTier1Skeptics)
		if idx, exists := candidateIdx["ruleset-compliance"]; exists {
			candidates[idx].Reason += "; " + reasonTier1Skeptics
		} else {
			addCandidate("ruleset-compliance", reasonTier1Skeptics)
		}
	}

	// Tier 2: Core baseline (unified via charter.SelectForTarget).
	compatibleCharters, err := charter.SelectForTarget(req.Catalog, string(req.Mode), req.TargetKind, nil)
	if err != nil {
		return Result{}, err
	}
	for _, c := range compatibleCharters {
		if c.Group != charter.GroupCore {
			continue
		}
		if c.ID == "ruleset-compliance" {
			if !metrics.HasRules && req.TargetKind == charter.TargetSpec && (scopeTier == ScopeStandard || scopeTier == ScopeLarge) {
				addCandidate(c.ID, "core baseline (scope >= standard)")
			}
			continue
		}
		addCandidate(c.ID, "core baseline")
	}

	// Tier 3: Matched Specialists & repo custom charters.
	var tier3 []charter.Charter
	belowSpecThreshold := make(map[string]bool)
	for _, c := range req.Catalog {
		if !c.CompatibleWith(string(req.Mode), req.TargetKind) {
			continue
		}
		if _, already := candidateIdx[c.ID]; already {
			continue
		}
		if c.Group != charter.GroupSpecialist {
			continue
		}
		if len(matchedByID[c.ID]) == 0 {
			continue
		}
		if req.TargetKind == charter.TargetSpec && pathCountByID[c.ID] == 0 && len(matchedByID[c.ID]) < 2 {
			belowSpecThreshold[c.ID] = true
			continue
		}
		tier3 = append(tier3, c)
	}

	specialistScore := func(id string) int {
		if req.TargetKind == charter.TargetSpec {
			return pathCountByID[id]*2 + contentCountByID[id]
		}
		return len(matchedByID[id])
	}

	sort.Slice(tier3, func(i, j int) bool {
		scoreI := specialistScore(tier3[i].ID)
		scoreJ := specialistScore(tier3[j].ID)
		if scoreI != scoreJ {
			return scoreI > scoreJ
		}
		repoI := tier3[i].Source == charter.SourceRepo
		repoJ := tier3[j].Source == charter.SourceRepo
		if repoI != repoJ {
			return repoI
		}
		return catalogOrder[tier3[i].ID] < catalogOrder[tier3[j].ID]
	})

	for _, c := range tier3 {
		addCandidate(c.ID, "matched activation signals")
	}

	// Apply hard cap req.MaxReviewers.
	capN := req.MaxReviewers
	if capN > len(candidates) {
		capN = len(candidates)
	}
	res.Selected = append(res.Selected, candidates[:capN]...)

	for _, capped := range candidates[capN:] {
		capped.Reason = "capped by --max-reviewers"
		res.Skipped = append(res.Skipped, capped)
	}

	// Remaining compatible charters that were never added to candidates.
	for _, c := range req.Catalog {
		if !c.CompatibleWith(string(req.Mode), req.TargetKind) {
			continue
		}
		if _, wasCandidate := candidateIdx[c.ID]; wasCandidate {
			continue
		}
		reason := "no activation signals matched"
		if c.Group == charter.GroupCore {
			reason = "not required for current scope/rules"
		} else if belowSpecThreshold[c.ID] {
			reason = reasonBelowSpecThreshold
		}
		res.Skipped = append(res.Skipped, Selection{
			CharterID:      c.ID,
			Group:          c.Group,
			Source:         c.Source,
			Reason:         reason,
			MatchedSignals: matchedByID[c.ID],
			SignalContexts: contextsByID[c.ID],
		})
	}

	res.SignalContexts = deriveResultSignalContexts(res.Selected, res.Skipped)
	return res, nil
}

// deriveResultSignalContexts merges SignalContexts from Selected and Skipped
// selections into a single deduplicated slice sorted by Signal ascending.
func deriveResultSignalContexts(selected, skipped []Selection) []SignalMatch {
	bySignal := make(map[string]SignalMatch)
	collect := func(list []Selection) {
		for _, sel := range list {
			for _, sm := range sel.SignalContexts {
				if _, exists := bySignal[sm.Signal]; !exists {
					bySignal[sm.Signal] = sm
				}
			}
		}
	}
	collect(selected)
	collect(skipped)
	if len(bySignal) == 0 {
		return []SignalMatch{}
	}
	out := make([]SignalMatch, 0, len(bySignal))
	for _, sm := range bySignal {
		out = append(out, sm)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Signal < out[j].Signal
	})
	return out
}

func classifyScopeTier(m ScopeMetrics) ScopeTier {
	if m.TotalFiles <= smallMaxFiles && m.TotalBytes <= smallMaxBytes {
		return ScopeSmall
	}
	if m.TotalFiles >= largeMinFiles || m.TotalBytes >= largeMinBytes {
		return ScopeLarge
	}
	return ScopeStandard
}

func extractDiffPathsFromRoot(root *os.Root, relPath string) ([]string, error) {
	f, err := root.Open(filepath.FromSlash(relPath))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return extractDiffPaths(f)
}

func readPrefixFromRoot(root *os.Root, relPath string, limit int64) ([]byte, error) {
	f, err := root.Open(filepath.FromSlash(relPath))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

// stripStagedTargetPrefix removes the "targets/NN-" staging prefix from a
// single-file or directory target RelPath (e.g., "targets/01-Dockerfile" ->
// "Dockerfile") so basename/segment matching works even if OriginalTargets is empty.
func stripStagedTargetPrefix(relSlash string) string {
	if !strings.HasPrefix(relSlash, "targets/") {
		return ""
	}
	rest := strings.TrimPrefix(relSlash, "targets/")
	if len(rest) > 3 && rest[0] >= '0' && rest[0] <= '9' && rest[1] >= '0' && rest[1] <= '9' && rest[2] == '-' {
		return rest[3:]
	}
	return ""
}
