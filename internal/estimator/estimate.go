package estimator

import (
	"bytes"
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
	case charter.TargetSpec, charter.TargetCode:
	default:
		return Result{}, fmt.Errorf("%w: invalid target kind %q (must be %q or %q)", secerr.ErrValidation, req.TargetKind, charter.TargetSpec, charter.TargetCode)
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

	for _, orig := range req.OriginalTargets {
		addExtractedPath(orig)
	}

	var (
		metrics     ScopeMetrics
		diffPathSet = make(map[string]struct{})
		contentBuf  bytes.Buffer
		remaining   = maxTotalScanBytes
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
				if contentBuf.Len() > 0 {
					contentBuf.WriteByte('\n')
				}
				contentBuf.Write(chunk)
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
	pathSegments := make(map[string]struct{}, len(extractedPaths)*2)
	for i, p := range extractedPaths {
		lp := strings.ToLower(p)
		lowerPaths[i] = lp
		for _, seg := range strings.Split(lp, "/") {
			if seg != "" {
				pathSegments[seg] = struct{}{}
			}
		}
	}

	scannedContent := contentBuf.String()

	// 2. Match activation signals across all compatible charters in catalog.
	matchedByID := make(map[string][]string, len(req.Catalog))
	globalSignalsSet := make(map[string]struct{})
	for _, c := range req.Catalog {
		if !c.CompatibleWith(string(req.Mode), req.TargetKind) {
			continue
		}
		var matched []string
		seenSig := make(map[string]struct{}, len(c.ActivationSignals))
		for _, sig := range c.ActivationSignals {
			if _, dup := seenSig[sig]; dup {
				continue
			}
			if matchSignal(sig, lowerPaths, pathSegments, scannedContent) {
				seenSig[sig] = struct{}{}
				matched = append(matched, sig)
				globalSignalsSet[sig] = struct{}{}
			}
		}
		if matched == nil {
			matched = []string{}
		}
		matchedByID[c.ID] = matched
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
			})
		}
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
	added := make(map[string]struct{}, len(byID))
	addCandidate := func(id, reason string) {
		if _, dup := added[id]; dup {
			return
		}
		c, ok := byID[id]
		if !ok {
			return
		}
		added[id] = struct{}{}
		candidates = append(candidates, Selection{
			CharterID:      c.ID,
			Group:          c.Group,
			Source:         c.Source,
			Reason:         reason,
			MatchedSignals: matchedByID[c.ID],
		})
	}

	// Tier 1: .skeptics/ or skeptics.yaml security priority.
	if touchesSkepticsConfig(extractedPaths) {
		addCandidate("security-abuse", "tier 1 security trigger (.skeptics/ or skeptics.yaml)")
		addCandidate("ruleset-compliance", "tier 1 security trigger (.skeptics/ or skeptics.yaml)")
	}

	// Tier 2: Core baseline.
	switch {
	case req.TargetKind == charter.TargetSpec:
		addCandidate("intent-requirements", "core baseline")
		addCandidate("architecture-anti-sprawl", "core baseline")
		addCandidate("hostile-generalist", "core baseline")
		if metrics.HasRules {
			addCandidate("ruleset-compliance", "core baseline (rules staged)")
		} else if scopeTier == ScopeStandard || scopeTier == ScopeLarge {
			addCandidate("ruleset-compliance", "core baseline (scope >= standard)")
		}

	case req.Mode == evidence.ModeCAR && req.TargetKind == charter.TargetCode:
		addCandidate("intent-requirements", "core baseline")
		addCandidate("architecture-anti-sprawl", "core baseline")
		addCandidate("hostile-generalist", "core baseline")
		addCandidate("test-integrity", "core baseline")
		if metrics.HasRules {
			addCandidate("ruleset-compliance", "core baseline (rules staged)")
		}

	case req.Mode == evidence.ModeBAR && req.TargetKind == charter.TargetCode:
		addCandidate("intent-requirements", "core baseline")
		addCandidate("architecture-anti-sprawl", "core baseline")
		addCandidate("hostile-generalist", "core baseline")
	}

	// Tier 3: Matched Specialists & repo custom charters (score > 0).
	var tier3 []charter.Charter
	for _, c := range req.Catalog {
		if !c.CompatibleWith(string(req.Mode), req.TargetKind) {
			continue
		}
		if _, already := added[c.ID]; already {
			continue
		}
		if c.Group != charter.GroupSpecialist {
			continue
		}
		if len(matchedByID[c.ID]) == 0 {
			continue
		}
		tier3 = append(tier3, c)
	}

	sort.Slice(tier3, func(i, j int) bool {
		scoreI := len(matchedByID[tier3[i].ID])
		scoreJ := len(matchedByID[tier3[j].ID])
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
		if _, wasCandidate := added[c.ID]; wasCandidate {
			continue
		}
		reason := "no activation signals matched"
		if c.Group == charter.GroupCore {
			reason = "not required for current scope/rules"
		}
		res.Skipped = append(res.Skipped, Selection{
			CharterID:      c.ID,
			Group:          c.Group,
			Source:         c.Source,
			Reason:         reason,
			MatchedSignals: matchedByID[c.ID],
		})
	}

	return res, nil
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
