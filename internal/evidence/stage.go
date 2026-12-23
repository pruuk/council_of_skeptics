package evidence

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/pruuk/council_of_skeptics/internal/procutil"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

var errSurroundingCapReached = errors.New("surrounding cap reached")

const (
	maxFocusPaths        = 200
	maxFocusPathBytes    = 1024
	maxRawCitedTokens    = 4096
	maxMatchedCitedFiles = 200
)

// Stage builds an immutable, read-only staged evidence workspace according to
// req.Mode (ModeBAR or ModeCAR) and returns a StagedWorkspace whose Close()
// restores writable permissions and deletes the temporary directory.
func Stage(ctx context.Context, req StageRequest) (*StagedWorkspace, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := req.Mode.Validate(); err != nil {
		return nil, err
	}
	caps, err := req.Caps.withDefaults()
	if err != nil {
		return nil, err
	}
	if req.Task != "" && req.TaskFile != "" {
		return nil, fmt.Errorf("%w: --task and --task-file are mutually exclusive", secerr.ErrValidation)
	}
	diffSpec := strings.TrimSpace(req.DiffSpec)
	if len(req.Targets) == 0 && diffSpec == "" {
		return nil, fmt.Errorf("%w: at least one target or diff must be provided", secerr.ErrValidation)
	}
	focusKeys, err := validateFocusPaths(req.Mode, req.FocusPaths)
	if err != nil {
		return nil, err
	}
	if req.Mode == ModeBAR && len(req.ExtraExcludeGlobs) > 0 {
		return nil, fmt.Errorf("%w: exclude_globs is only valid in CAR mode", secerr.ErrValidation)
	}
	extraExcludeGlobs, err := ValidateExcludeGlobs(req.ExtraExcludeGlobs)
	if err != nil {
		return nil, err
	}
	cred, err := procutil.ReviewerCredentialFromEnv()
	if err != nil {
		return nil, err
	}

	if req.RootPolicy.Enforce && len(req.RootPolicy.Roots) == 0 {
		return nil, fmt.Errorf("%w: root policy enforces containment with no allowed roots", secerr.ErrTrustBoundary)
	}

	wsDir, err := os.MkdirTemp("", "skeptics-stage-*")
	if err != nil {
		return nil, fmt.Errorf("create staging directory: %w", err)
	}

	succeeded := false
	defer func() {
		if !succeeded {
			_ = cleanupWorkspaceDir(wsDir)
		}
	}()

	s := &stager{
		wsDir:                  wsDir,
		caps:                   caps,
		manifest:               Manifest{Mode: req.Mode},
		touchedDirs:            make(map[string]struct{}),
		touchedFiles:           make(map[string]struct{}),
		focusKeys:              focusKeys,
		extraExcludeGlobs:      extraExcludeGlobs,
		citedFileKeys:          make(map[string]struct{}),
		citedDirKeys:           make(map[string]struct{}),
		collectTargetCitations: req.Mode == ModeCAR,
		explicitTargetRelPaths: make(map[string]struct{}),
		git:                    newSafeGitRunner(req.RootPolicy),
	}

	// Resolve canonical repo root if needed (CAR mode or diff requested).
	repoRoot := req.RepoRoot
	if repoRoot == "" && (req.Mode == ModeCAR || diffSpec != "") {
		repoRoot = "."
	}
	var canonRepoRoot string
	if req.Mode == ModeCAR {
		var err error
		canonRepoRoot, err = CanonicalizePath(repoRoot)
		if err != nil {
			return nil, fmt.Errorf("%w: canonicalize repo root %q: %v", secerr.ErrValidation, repoRoot, err)
		}
		info, err := os.Stat(canonRepoRoot)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("%w: repo root %q is not a directory", secerr.ErrValidation, repoRoot)
		}
		s.canonRepoRoot = canonRepoRoot
	}

	// 1. Task (meta/task.md)
	if err := s.stageTask(req.Task, req.TaskFile); err != nil {
		return nil, err
	}

	// 2. Rules (rules/<nn>-<base>)
	if err := s.stageRules(req.Rules); err != nil {
		return nil, err
	}

	// 3. Diff (diff/changes.patch)
	if diffSpec != "" {
		if err := s.stageDiff(ctx, repoRoot, diffSpec, len(req.Targets) == 0); err != nil {
			return nil, err
		}
	}

	// 4. Explicit Targets (targets/<nn>-<base> or targets/<nn>-<sanitized-dir>/<rel>)
	if err := s.stageTargets(ctx, req.Targets); err != nil {
		return nil, err
	}

	// Scan rule citations after task and targets so deterministic priority order
	// is meta/task.md -> targets -> rules under maxRawCitedTokens.
	for _, ruleData := range s.pendingRuleCitations {
		s.recordTargetCitations(ruleData)
	}
	s.pendingRuleCitations = nil

	// 5 & 6. CAR Repo Context: context.md -> Surrounding Repo Files (touched dirs first, then lexicographical)
	if req.Mode == ModeCAR {
		if err := s.stageCARRepoContext(ctx, canonRepoRoot, extraExcludeGlobs); err != nil {
			return nil, err
		}
	}

	// Lock down staged workspace permissions bottom-up.
	if err := lockDownWorkspace(wsDir, cred); err != nil {
		return nil, fmt.Errorf("lock down staged workspace: %w", err)
	}

	succeeded = true
	return &StagedWorkspace{
		Dir:                   wsDir,
		Mode:                  req.Mode,
		Manifest:              s.manifest,
		defaultMaxInlineBytes: caps.MaxInlineBytes,
	}, nil
}

// StageEmptyReadOnly creates an empty, read-only staged workspace directory
// obeying the same UID-drop ownership and cleanup contract as Stage().
func StageEmptyReadOnly() (*StagedWorkspace, error) {
	cred, err := procutil.ReviewerCredentialFromEnv()
	if err != nil {
		return nil, err
	}
	wsDir, err := os.MkdirTemp("", "skeptics-stage-empty-*")
	if err != nil {
		return nil, fmt.Errorf("create empty staging directory: %w", err)
	}
	if err := lockDownWorkspace(wsDir, cred); err != nil {
		_ = cleanupWorkspaceDir(wsDir)
		return nil, fmt.Errorf("lock down empty workspace: %w", err)
	}
	return &StagedWorkspace{
		Dir:                   wsDir,
		Mode:                  ModeBAR,
		Manifest:              Manifest{Mode: ModeBAR},
		defaultMaxInlineBytes: DefaultCaps().MaxInlineBytes,
	}, nil
}

type stager struct {
	wsDir                  string
	caps                   Caps
	manifest               Manifest
	canonRepoRoot          string
	touchedDirs            map[string]struct{}
	touchedFiles           map[string]struct{}
	focusKeys              map[string]struct{}
	extraExcludeGlobs      []string
	citedFileKeys          map[string]struct{}
	citedDirKeys           map[string]struct{}
	collectTargetCitations bool
	citedHitRawCap         bool
	pendingRuleCitations   [][]byte
	explicitTargetRelPaths map[string]struct{}
	git                    *safeGitRunner
}

func (s *stager) stageTask(taskText, taskFile string) error {
	if taskText != "" {
		data := []byte(taskText)
		if _, err := s.writeStagedFile("meta/task.md", RoleTask, data, true); err != nil {
			return err
		}
		s.recordTargetCitations(data)
		return nil
	}
	if taskFile == "" {
		return nil
	}
	if matched, rule := IsSecretPath(taskFile); matched {
		return fmt.Errorf("%w: task file %q matches secret denylist (%s)", secerr.ErrIsolation, taskFile, rule)
	}
	data, err := ReadStandaloneFile(taskFile, s.caps.MaxFileBytes)
	if err != nil {
		return err
	}
	if _, err := s.writeStagedFile("meta/task.md", RoleTask, data, true); err != nil {
		return err
	}
	s.recordTargetCitations(data)
	return nil
}

func (s *stager) stageRules(rules []string) error {
	cwd, _ := os.Getwd()
	for i, rulePath := range rules {
		if matched, rule := IsSecretPath(rulePath); matched {
			return fmt.Errorf("%w: rule file %q matches secret denylist (%s)", secerr.ErrIsolation, rulePath, rule)
		}
		data, err := ReadStandaloneFile(rulePath, s.caps.MaxFileBytes)
		if err != nil {
			return err
		}
		rel := fmt.Sprintf("rules/%02d-%s", i+1, sanitizeSegment(filepath.Base(rulePath)))
		displayPath, exposeInPrompt := resolveRuleDisplayPath(s.canonRepoRoot, cwd, rulePath, i)
		if _, err := s.writeStagedFileWithMeta(rel, RoleRules, data, true, displayPath, exposeInPrompt); err != nil {
			return err
		}
		if s.collectTargetCitations {
			s.pendingRuleCitations = append(s.pendingRuleCitations, data)
		}
		if relSlash, ok := repoRelSlash(s.canonRepoRoot, rulePath); ok {
			s.explicitTargetRelPaths[relSlash] = struct{}{}
		}
	}
	return nil
}

func formatActiveExcludeGlobsWarning(globs []string) string {
	const maxSample = 5
	limit := len(globs)
	if limit > maxSample {
		limit = maxSample
	}
	samples := make([]string, limit)
	for i := 0; i < limit; i++ {
		samples[i] = strconv.Quote(globs[i])
	}
	list := strings.Join(samples, ", ")
	if extra := len(globs) - limit; extra > 0 {
		list += fmt.Sprintf(" (+%d more)", extra)
	}
	return fmt.Sprintf("active exclude_globs applied to git diff (%d pattern(s)): %s", len(globs), list)
}

func (s *stager) stageDiff(ctx context.Context, repoRoot, diffSpec string, diffOnly bool) error {
	diffBytes, err := s.git.Diff(ctx, repoRoot, diffSpec, s.caps.MaxDiffBytes, s.extraExcludeGlobs)
	if err != nil {
		return err
	}
	if len(s.extraExcludeGlobs) > 0 {
		s.manifest.Warnings = append(s.manifest.Warnings, formatActiveExcludeGlobsWarning(s.extraExcludeGlobs))
	}
	if len(bytes.TrimSpace(diffBytes)) == 0 {
		if len(s.extraExcludeGlobs) > 0 {
			hasRawChanges, checkErr := s.git.HasDiffChanges(ctx, repoRoot, diffSpec)
			if checkErr != nil {
				return checkErr
			}
			if hasRawChanges {
				if diffOnly {
					return fmt.Errorf("%w: git diff %q produced empty evidence after exclude_globs excluded all modified files", secerr.ErrValidation, diffSpec)
				}
				s.manifest.Warnings = append(s.manifest.Warnings,
					fmt.Sprintf("exclude_globs excluded all modified files in git diff %q; filtered diff is empty", diffSpec),
				)
				s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
					Path:   "diff/changes.patch",
					Reason: "empty diff (all changes excluded by exclude_globs)",
				})
				return nil
			}
		}
		if diffOnly {
			return fmt.Errorf("%w: git diff %q produced empty evidence", secerr.ErrValidation, diffSpec)
		}
		s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
			Path:   "diff/changes.patch",
			Reason: "empty diff",
		})
		return nil
	}

	files, dirs := parseDiffTouchedPaths(diffBytes)
	for _, f := range files {
		s.touchedFiles[f] = struct{}{}
	}
	for _, dir := range dirs {
		s.touchedDirs[dir] = struct{}{}
	}
	_, err = s.writeStagedFile("diff/changes.patch", RoleDiff, diffBytes, true)
	return err
}

func (s *stager) stageTargets(ctx context.Context, targets []string) error {
	for i, targetPath := range targets {
		if err := ctx.Err(); err != nil {
			return err
		}
		if matched, rule := IsSecretPath(targetPath); matched {
			return fmt.Errorf("%w: explicit target %q matches secret denylist (%s)", secerr.ErrIsolation, targetPath, rule)
		}

		info, err := os.Stat(targetPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%w: target %q does not exist", secerr.ErrValidation, targetPath)
			}
			return fmt.Errorf("stat target %q: %w", targetPath, err)
		}

		if !info.IsDir() {
			data, err := ReadStandaloneFile(targetPath, s.caps.effectiveTargetMaxFileBytes())
			if err != nil {
				return err
			}
			rel := fmt.Sprintf("targets/%02d-%s", i+1, sanitizeSegment(filepath.Base(targetPath)))
			if _, err := s.writeStagedFile(rel, RoleTarget, data, true); err != nil {
				return err
			}
			s.recordTargetCitations(data)
			s.recordTouchedPath(targetPath, false)
			continue
		}

		if err := s.stageTargetDir(ctx, i+1, targetPath); err != nil {
			return err
		}
	}
	return nil
}

func (s *stager) stageTargetDir(ctx context.Context, index int, targetPath string) error {
	canonTarget, err := CanonicalizePath(targetPath)
	if err != nil {
		return fmt.Errorf("%w: canonicalize target dir %q: %v", secerr.ErrValidation, targetPath, err)
	}
	s.recordTouchedPath(canonTarget, true)

	root, err := os.OpenRoot(canonTarget)
	if err != nil {
		return fmt.Errorf("open target root %q: %w", targetPath, err)
	}
	defer root.Close()

	dirName := sanitizeTargetDirName(targetPath)
	prefix := fmt.Sprintf("targets/%02d-%s", index, dirName)

	return filepath.WalkDir(canonTarget, func(entryPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entryPath == canonTarget {
			return nil
		}

		relOS, err := filepath.Rel(canonTarget, entryPath)
		if err != nil {
			return fmt.Errorf("%w: rel path for %q: %v", secerr.ErrIsolation, entryPath, err)
		}
		relSlash := filepath.ToSlash(relOS)

		// Inspect EVERY WalkDir entry where ModeSymlink or ModeIrregular is set
		// (covers Unix symlinks AND Windows NTFS junctions, which Go 1.23+ reports
		// with ModeIrregular). Any escape outside canonTarget fails closed.
		if isSymlinkOrReparse(d.Type()) {
			resolved, err := checkSymlinkOrJunctionContained(canonTarget, entryPath)
			if err != nil {
				return fmt.Errorf("%w: target dir %q contains escaping symlink/junction %q: %v", secerr.ErrIsolation, targetPath, relSlash, err)
			}
			targetInfo, err := os.Stat(resolved)
			if err != nil {
				return fmt.Errorf("%w: stat symlink target %q: %v", secerr.ErrIsolation, relSlash, err)
			}
			if targetInfo.IsDir() {
				// Prevent descending into contained directory junctions on Windows
				// (where Go 1.23+ reports d.IsDir() == true for NTFS junctions).
				s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
					Path:   relSlash,
					Reason: "directory symlink inside target",
				})
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}

		if d.IsDir() {
			if strings.EqualFold(d.Name(), ".git") {
				s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
					Path:   relSlash,
					Reason: "secret path (segment:.git)",
				})
				return filepath.SkipDir
			}
			return nil
		}

		if matched, rule := IsSecretPath(relSlash); matched {
			s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
				Path:   relSlash,
				Reason: "secret path (" + rule + ")",
			})
			return nil
		}

		if !isSymlinkOrReparse(d.Type()) && !d.Type().IsRegular() {
			s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
				Path:   relSlash,
				Reason: "non-regular file",
			})
			return nil
		}

		data, err := ReadContainedFile(root, relOS, s.caps.effectiveTargetMaxFileBytes())
		if err != nil {
			return err
		}
		if IsBinary(data) {
			s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
				Path:   relSlash,
				Reason: "binary file",
			})
			return nil
		}

		_, err = s.writeStagedFile(prefix+"/"+relSlash, RoleTarget, data, true)
		if err == nil {
			s.recordTargetCitations(data)
			if repoRel, ok := repoRelSlash(s.canonRepoRoot, entryPath); ok {
				s.explicitTargetRelPaths[repoRel] = struct{}{}
			}
		}
		return err
	})
}

func (s *stager) stageCARRepoContext(ctx context.Context, canonRepoRoot string, extraExcludeGlobs []string) error {
	repoRootFS, err := os.OpenRoot(canonRepoRoot)
	if err != nil {
		return fmt.Errorf("open repo root %q: %w", canonRepoRoot, err)
	}
	defer repoRootFS.Close()

	candidates, err := s.discoverRepoFiles(ctx, canonRepoRoot, repoRootFS)
	if err != nil {
		return err
	}

	// Single filtered walk: containment, symlink/junction, non-regular,
	// secret denylist, extra_exclude_globs, and explicit-target deduplication.
	walked := make([]string, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))

	for _, rawRel := range candidates {
		relSlash := normalizeSlashPath(rawRel)
		if relSlash == "" || relSlash == "." {
			continue
		}
		if _, dup := seen[relSlash]; dup {
			continue
		}
		seen[relSlash] = struct{}{}
		if _, isExplicit := s.explicitTargetRelPaths[relSlash]; isExplicit {
			continue
		}

		fullPath := filepath.Join(canonRepoRoot, filepath.FromSlash(relSlash))
		info, err := os.Lstat(fullPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// Deleted tracked file in git working tree; skip silently.
				continue
			}
			s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
				Path:   relSlash,
				Reason: "lstat error",
			})
			continue
		}

		// In CAR --repo walk, escaping symlinks/junctions are skipped and recorded in manifest.
		if isSymlinkOrReparse(info.Mode()) {
			resolved, err := checkSymlinkOrJunctionContained(canonRepoRoot, fullPath)
			if err != nil {
				s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
					Path:   relSlash,
					Reason: "escaping symlink/junction",
				})
				continue
			}
			targetInfo, err := os.Stat(resolved)
			if err != nil || !targetInfo.Mode().IsRegular() {
				s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
					Path:   relSlash,
					Reason: "non-regular symlink target",
				})
				continue
			}
		} else if !info.Mode().IsRegular() {
			// Skip git submodules (directories) or FIFOs/devices.
			s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
				Path:   relSlash,
				Reason: "non-regular file",
			})
			continue
		}

		if matched, rule := IsSecretPath(relSlash); matched {
			s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
				Path:   relSlash,
				Reason: "secret path (" + rule + ")",
			})
			continue
		}

		isContextFile := strings.EqualFold(path.Base(relSlash), "context.md")
		if !isContextFile && len(extraExcludeGlobs) > 0 {
			if matched, pat := matchExtraExcludeGlobs(relSlash, extraExcludeGlobs); matched {
				s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
					Path:   relSlash,
					Reason: "excluded by extra_exclude_globs (" + pat + ")",
				})
				continue
			}
		}

		walked = append(walked, relSlash)
	}

	// Sort walked candidates lexicographically before post-walk matching so
	// tier assignment and maxMatchedCitedFiles truncation are 100% deterministic.
	sort.Strings(walked)

	matchedFocusKeys := make(map[string]struct{}, len(s.focusKeys))
	markMatchedFocus := func(rel string) {
		for cur := rel; cur != "" && cur != "." && cur != "/"; {
			if _, exists := s.focusKeys[cur]; exists {
				matchedFocusKeys[cur] = struct{}{}
			}
			next := path.Dir(cur)
			if next == cur {
				break
			}
			cur = next
		}
	}
	if len(s.focusKeys) > 0 {
		for rel := range s.explicitTargetRelPaths {
			markMatchedFocus(rel)
		}
	}

	matchedTouchedDirs := make(map[string]struct{})
	citedDirMatchedDirs := make(map[string]struct{})
	focusDirMatchedDirs := make(map[string]struct{})
	diffSet := make(map[string]struct{})
	focusExactSet := make(map[string]struct{})
	focusDirCandidateSet := make(map[string]struct{})
	citedExactSet := make(map[string]struct{})
	citedDirSet := make(map[string]struct{})
	pass1Handled := make(map[string]struct{})
	citedMatchedCount := 0
	hitMatchedCap := false

	// Pass 1: Role-based pre-classification for Tier 1a (diff), Tier 1b (exact focus_paths),
	// exact cited file matches (Tier 2a, including exact cited docs), and directory-prefix
	// focus_paths candidates (Tier 4c).
	for _, relSlash := range walked {
		isContextFile := strings.EqualFold(path.Base(relSlash), "context.md")
		_, isDiff := s.touchedFiles[relSlash]

		isFocusExact := false
		if len(s.focusKeys) > 0 {
			_, isFocusExact = s.focusKeys[relSlash]
			if _, ok := matchesKeyOrAncestor(relSlash, s.focusKeys); ok {
				markMatchedFocus(relSlash)
				if !isFocusExact {
					focusDirMatchedDirs[path.Dir(relSlash)] = struct{}{}
					if !isContextFile {
						focusDirCandidateSet[relSlash] = struct{}{}
					}
				}
			}
		}

		if isDiff {
			pass1Handled[relSlash] = struct{}{}
			matchedTouchedDirs[path.Dir(relSlash)] = struct{}{}
			diffSet[relSlash] = struct{}{}
			continue
		}

		if isFocusExact {
			pass1Handled[relSlash] = struct{}{}
			matchedTouchedDirs[path.Dir(relSlash)] = struct{}{}
			if !isContextFile {
				focusExactSet[relSlash] = struct{}{}
			}
			continue
		}

		if len(s.citedFileKeys) > 0 {
			if _, ok := s.citedFileKeys[relSlash]; ok {
				pass1Handled[relSlash] = struct{}{}
				if isContextFile {
					matchedTouchedDirs[path.Dir(relSlash)] = struct{}{}
				} else {
					if citedMatchedCount < maxMatchedCitedFiles {
						citedExactSet[relSlash] = struct{}{}
						citedMatchedCount++
						matchedTouchedDirs[path.Dir(relSlash)] = struct{}{}
					} else {
						hitMatchedCap = true
					}
				}
			}
		}
	}

	// Pass 2: cited multi-segment directory expansions fill any remaining cited budget
	// (keeping !isRepoDocPath so broad doc directories do not flood).
	if len(s.citedDirKeys) > 0 {
		for _, relSlash := range walked {
			if _, done := pass1Handled[relSlash]; done {
				continue
			}
			if _, ok := matchesKeyOrAncestor(relSlash, s.citedDirKeys); !ok {
				continue
			}
			isContextFile := strings.EqualFold(path.Base(relSlash), "context.md")
			if isContextFile {
				citedDirMatchedDirs[path.Dir(relSlash)] = struct{}{}
			} else if !isRepoDocPath(relSlash) {
				if citedMatchedCount < maxMatchedCitedFiles {
					citedDirSet[relSlash] = struct{}{}
					citedMatchedCount++
					citedDirMatchedDirs[path.Dir(relSlash)] = struct{}{}
				} else {
					hitMatchedCap = true
				}
			}
		}
	}

	if unmatchedFocusCount := len(s.focusKeys) - len(matchedFocusKeys); unmatchedFocusCount > 0 {
		s.manifest.Warnings = append(s.manifest.Warnings,
			fmt.Sprintf("%d focus_paths entry(ies) matched no staged repository files", unmatchedFocusCount),
		)
	}
	if s.citedHitRawCap || hitMatchedCap {
		s.manifest.Warnings = append(s.manifest.Warnings,
			fmt.Sprintf("target-cited path seeding hit cap (raw_limit=%d, matched_limit=%d); some cited files were not prioritized", maxRawCitedTokens, maxMatchedCitedFiles),
		)
	}

	// Derive effectiveTouchedDirs strictly from diff/explicit-target dirs plus
	// matched diff/focusExact/exact-cited dirs (NOT broad citedDir or focusDir
	// dirs, so overflow citedDir or focusDir files are not misclassified as
	// touched-dir siblings). Derive contextPriorityDirs from effectiveTouchedDirs,
	// citedDirMatchedDirs, and focusDirMatchedDirs.
	effectiveTouchedDirs := make(map[string]struct{}, len(s.touchedDirs)+len(matchedTouchedDirs))
	for td := range s.touchedDirs {
		effectiveTouchedDirs[td] = struct{}{}
	}
	for md := range matchedTouchedDirs {
		effectiveTouchedDirs[md] = struct{}{}
	}

	contextPriorityDirs := map[string]struct{}{".": {}}
	addAncestors := func(dir string) {
		cur := dir
		for cur != "" && cur != "." && cur != "/" {
			contextPriorityDirs[cur] = struct{}{}
			next := path.Dir(cur)
			if next == cur {
				break
			}
			cur = next
		}
	}
	for td := range effectiveTouchedDirs {
		addAncestors(td)
	}
	for cd := range citedDirMatchedDirs {
		addAncestors(cd)
	}
	for fd := range focusDirMatchedDirs {
		addAncestors(fd)
	}

	var (
		diffFiles               []string
		focusExactFiles         []string
		citedExactFiles         []string
		priorityContext         []string
		touchedDirCodeSiblings  []string
		citedDirCodeFiles       []string
		focusDirCodeFiles       []string
		touchedDirAssetSiblings []string
		citedDirAssetFiles      []string
		focusDirAssetFiles      []string
		otherContext            []string
		otherSourceFiles        []string
		otherDocFiles           []string
	)

	// Role-based deduplicated tier assignment: every file enters at most ONE tier.
	// Exact cited files (Tier 2a), touched-dir code siblings (Tier 4a), and
	// cited-dir code/assets (Tier 4b) are assigned BEFORE focusDirCandidateSet
	// (Tier 4c) so cited files and same-package tests inside a broad cited or
	// focus_paths dir are never demoted.
	for _, relSlash := range walked {
		isContextFile := strings.EqualFold(path.Base(relSlash), "context.md")
		dir := path.Dir(relSlash)
		_, inTouchedDir := effectiveTouchedDirs[dir]

		switch {
		case hasKey(diffSet, relSlash):
			diffFiles = append(diffFiles, relSlash)
		case isContextFile:
			if _, ok := contextPriorityDirs[dir]; ok {
				priorityContext = append(priorityContext, relSlash)
			} else {
				otherContext = append(otherContext, relSlash)
			}
		case hasKey(focusExactSet, relSlash):
			focusExactFiles = append(focusExactFiles, relSlash)
		case hasKey(citedExactSet, relSlash):
			citedExactFiles = append(citedExactFiles, relSlash)
		case isInTouchedDirTestdata(relSlash, effectiveTouchedDirs) || (inTouchedDir && !isRepoDocPath(relSlash) && isTouchedDirCodeOrTestFile(relSlash)):
			touchedDirCodeSiblings = append(touchedDirCodeSiblings, relSlash)
		case hasKey(citedDirSet, relSlash):
			if isTouchedDirCodeOrTestFile(relSlash) || isInTouchedDirTestdata(relSlash, citedDirMatchedDirs) {
				citedDirCodeFiles = append(citedDirCodeFiles, relSlash)
			} else {
				citedDirAssetFiles = append(citedDirAssetFiles, relSlash)
			}
		case hasKey(focusDirCandidateSet, relSlash):
			if isTouchedDirCodeOrTestFile(relSlash) || isInTouchedDirTestdata(relSlash, focusDirMatchedDirs) {
				focusDirCodeFiles = append(focusDirCodeFiles, relSlash)
			} else {
				focusDirAssetFiles = append(focusDirAssetFiles, relSlash)
			}
		case isRepoDocPath(relSlash):
			otherDocFiles = append(otherDocFiles, relSlash)
		case inTouchedDir:
			touchedDirAssetSiblings = append(touchedDirAssetSiblings, relSlash)
		default:
			otherSourceFiles = append(otherSourceFiles, relSlash)
		}
	}

	stagedSet := make(map[string]struct{}, len(walked))
	unstageableSet := make(map[string]struct{})
	capReached := false

	// stageTierWithBudget stages files in order while enforcing optional per-tier
	// slot and byte limits (negative values mean no per-tier limit). Any single
	// file exceeding the remaining tier byte budget is deferred to backfill
	// without aborting the tier.
	stageTierWithBudget := func(role string, files []string, maxSlots int, maxBytes int64) ([]string, error) {
		if capReached || len(files) == 0 {
			return nil, nil
		}
		var deferred []string
		usedSlots := 0
		var usedBytes int64
		for idx, relSlash := range files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if maxSlots >= 0 && usedSlots >= maxSlots {
				deferred = append(deferred, files[idx:]...)
				break
			}
			data, err := ReadContainedFile(repoRootFS, filepath.FromSlash(relSlash), s.caps.MaxFileBytes)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					unstageableSet[relSlash] = struct{}{}
					continue
				}
				if errors.Is(err, secerr.ErrValidation) {
					unstageableSet[relSlash] = struct{}{}
					s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
						Path:   relSlash,
						Reason: "exceeds max_file_bytes",
					})
					continue
				}
				if errors.Is(err, secerr.ErrIsolation) {
					unstageableSet[relSlash] = struct{}{}
					s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
						Path:   relSlash,
						Reason: "containment check failed",
					})
					continue
				}
				return nil, err
			}
			if IsBinary(data) {
				unstageableSet[relSlash] = struct{}{}
				s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
					Path:   relSlash,
					Reason: "binary file",
				})
				continue
			}

			if maxBytes >= 0 && usedBytes+int64(len(data)) > maxBytes {
				deferred = append(deferred, relSlash)
				continue
			}

			fileRole := role
			if fileRole == RoleRepo && strings.EqualFold(path.Base(relSlash), "context.md") {
				fileRole = RoleContext
			}
			written, err := s.writeStagedFile("repo/"+relSlash, fileRole, data, false)
			if errors.Is(err, errSurroundingCapReached) {
				capReached = true
				return deferred, nil
			}
			if err != nil {
				return nil, err
			}
			if !written {
				unstageableSet[relSlash] = struct{}{}
				continue
			}
			stagedSet[relSlash] = struct{}{}
			usedSlots++
			usedBytes += s.manifest.StagedFiles[len(s.manifest.StagedFiles)-1].Bytes
		}
		return deferred, nil
	}

	stageTier := func(role string, files []string) error {
		_, err := stageTierWithBudget(role, files, -1, -1)
		return err
	}

	// Staging order (Spec 4.1.3):
	// 1a (diffFiles) -> 1b (focusExactFiles) -> 2a (citedExactFiles) ->
	// 3 (priorityContext) -> 4a (touchedDirCodeSiblings) ->
	// 4b (citedDirCodeFiles) & 4c (focusDirCodeFiles) [symmetric 60/40 slot+byte reserve when both non-empty] ->
	// 4d (backfill deferredCited, then deferredFocus) ->
	// touchedDirAssetSiblings -> citedDirAssetFiles -> focusDirAssetFiles ->
	// otherContext -> otherSourceFiles -> otherDocFiles.
	if err := stageTier(RoleRepo, diffFiles); err != nil {
		return err
	}
	if err := stageTier(RoleRepo, focusExactFiles); err != nil {
		return err
	}
	if err := stageTier(RoleRepo, citedExactFiles); err != nil {
		return err
	}
	if err := stageTier(RoleContext, priorityContext); err != nil {
		return err
	}
	if err := stageTier(RoleRepo, touchedDirCodeSiblings); err != nil {
		return err
	}

	var deferredCited, deferredFocus []string
	if !capReached && len(citedDirCodeFiles) > 0 && len(focusDirCodeFiles) > 0 {
		remSlots := s.caps.MaxStagedFiles - len(s.manifest.StagedFiles)
		remBytes := s.caps.MaxTotalStagedBytes - s.manifest.TotalBytes
		if remSlots > 0 && remBytes > 0 {
			citedSlots := (remSlots * 60) / 100
			if citedSlots < 1 {
				citedSlots = 1
			}
			citedBytes := (remBytes * 60) / 100
			focusSlots := remSlots - citedSlots
			focusBytes := remBytes - citedBytes

			var err error
			deferredCited, err = stageTierWithBudget(RoleRepo, citedDirCodeFiles, citedSlots, citedBytes)
			if err != nil {
				return err
			}
			deferredFocus, err = stageTierWithBudget(RoleRepo, focusDirCodeFiles, focusSlots, focusBytes)
			if err != nil {
				return err
			}
		}
	} else {
		if err := stageTier(RoleRepo, citedDirCodeFiles); err != nil {
			return err
		}
		if err := stageTier(RoleRepo, focusDirCodeFiles); err != nil {
			return err
		}
	}

	// Tier 4d backfill: deferredCited then deferredFocus, skipping individual files
	// that exceed remaining global bytes instead of aborting.
	if !capReached && len(deferredCited) > 0 {
		remSlots := s.caps.MaxStagedFiles - len(s.manifest.StagedFiles)
		remBytes := s.caps.MaxTotalStagedBytes - s.manifest.TotalBytes
		if remSlots > 0 && remBytes > 0 {
			if _, err := stageTierWithBudget(RoleRepo, deferredCited, remSlots, remBytes); err != nil {
				return err
			}
		}
	}
	if !capReached && len(deferredFocus) > 0 {
		remSlots := s.caps.MaxStagedFiles - len(s.manifest.StagedFiles)
		remBytes := s.caps.MaxTotalStagedBytes - s.manifest.TotalBytes
		if remSlots > 0 && remBytes > 0 {
			if _, err := stageTierWithBudget(RoleRepo, deferredFocus, remSlots, remBytes); err != nil {
				return err
			}
		}
	}

	if err := stageTier(RoleRepo, touchedDirAssetSiblings); err != nil {
		return err
	}
	if err := stageTier(RoleRepo, citedDirAssetFiles); err != nil {
		return err
	}
	if err := stageTier(RoleRepo, focusDirAssetFiles); err != nil {
		return err
	}
	if err := stageTier(RoleContext, otherContext); err != nil {
		return err
	}
	if err := stageTier(RoleRepo, otherSourceFiles); err != nil {
		return err
	}
	if err := stageTier(RoleRepo, otherDocFiles); err != nil {
		return err
	}

	// Post-loop bounded dropped-priority warning (covers both file-count and byte caps).
	collectDropped := func(files []string) []string {
		var dropped []string
		for _, f := range files {
			if _, ok := stagedSet[f]; ok {
				continue
			}
			if _, ok := unstageableSet[f]; ok {
				continue
			}
			dropped = append(dropped, f)
		}
		return dropped
	}
	allFocusDir := make([]string, 0, len(focusDirCodeFiles)+len(focusDirAssetFiles))
	allFocusDir = append(allFocusDir, focusDirCodeFiles...)
	allFocusDir = append(allFocusDir, focusDirAssetFiles...)

	allCited := make([]string, 0, len(citedExactFiles)+len(citedDirCodeFiles)+len(citedDirAssetFiles))
	allCited = append(allCited, citedExactFiles...)
	allCited = append(allCited, citedDirCodeFiles...)
	allCited = append(allCited, citedDirAssetFiles...)

	if warn := formatDroppedPriorityWarning(droppedPriorityTiers{
		diff:         collectDropped(diffFiles),
		focusExact:   collectDropped(focusExactFiles),
		focusDir:     collectDropped(allFocusDir),
		cited:        collectDropped(allCited),
		touchedTests: collectDropped(touchedDirCodeSiblings),
	}); warn != "" {
		s.manifest.Warnings = append(s.manifest.Warnings, warn)
	}

	return nil
}

func (s *stager) discoverRepoFiles(ctx context.Context, canonRepoRoot string, repoRootFS *os.Root) ([]string, error) {
	// If .git exists directly in canonRepoRoot, use the unified safeGitRunner.
	if _, err := os.Lstat(filepath.Join(canonRepoRoot, ".git")); err == nil {
		return s.git.ListFiles(ctx, canonRepoRoot)
	}

	// Non-git directory: load root .gitignore if present and walk with built-in ignores.
	var gitignoreBytes []byte
	if data, err := ReadContainedFile(repoRootFS, ".gitignore", maxGitConfigBytes); err == nil {
		gitignoreBytes = data
	}
	matcher := newGitignoreMatcher(gitignoreBytes)

	var files []string
	err := filepath.WalkDir(canonRepoRoot, func(entryPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entryPath == canonRepoRoot {
			return nil
		}

		relOS, err := filepath.Rel(canonRepoRoot, entryPath)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(relOS)

		// Skip escaping symlinks/junctions in non-git CAR walk and record in manifest.
		if isSymlinkOrReparse(d.Type()) {
			if _, err := checkSymlinkOrJunctionContained(canonRepoRoot, entryPath); err != nil {
				s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
					Path:   relSlash,
					Reason: "escaping symlink/junction",
				})
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}

		if d.IsDir() {
			if matcher.CanPruneDir(relSlash) {
				return filepath.SkipDir
			}
			return nil
		}

		if matcher.Match(relSlash, false) {
			return nil
		}

		files = append(files, relSlash)
		return nil
	})
	return files, err
}

func (s *stager) writeStagedFile(relPath, role string, content []byte, isPrimary bool) (bool, error) {
	return s.writeStagedFileWithMeta(relPath, role, content, isPrimary, "", false)
}

func (s *stager) writeStagedFileWithMeta(relPath, role string, content []byte, isPrimary bool, displayPath string, exposeInPrompt bool) (bool, error) {
	// Redact secrets BEFORE writing to disk so CAR tool-capable providers never
	// read unredacted secrets.
	redacted, hits := RedactSecrets(content)

	fileCap := s.caps.MaxFileBytes
	switch role {
	case RoleDiff:
		fileCap = s.caps.MaxDiffBytes
	case RoleTarget:
		fileCap = s.caps.effectiveTargetMaxFileBytes()
	}
	if int64(len(redacted)) > fileCap {
		if isPrimary {
			return false, fmt.Errorf("%w: primary input %q (%d bytes) exceeds cap of %d bytes", secerr.ErrValidation, relPath, len(redacted), fileCap)
		}
		s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
			Path:   relPath,
			Reason: "exceeds max_file_bytes",
		})
		return false, nil
	}

	if len(s.manifest.StagedFiles) >= s.caps.MaxStagedFiles {
		if isPrimary {
			return false, fmt.Errorf("%w: staging %q exceeds max_staged_files cap (%d)", secerr.ErrValidation, relPath, s.caps.MaxStagedFiles)
		}
		s.manifest.Truncations = append(s.manifest.Truncations,
			fmt.Sprintf("stopped staging surrounding repo files: reached max_staged_files cap (%d) before %s", s.caps.MaxStagedFiles, relPath),
		)
		return false, errSurroundingCapReached
	}

	if s.manifest.TotalBytes+int64(len(redacted)) > s.caps.MaxTotalStagedBytes {
		if isPrimary {
			return false, fmt.Errorf("%w: staging %q exceeds max_total_staged_bytes cap (%d)", secerr.ErrValidation, relPath, s.caps.MaxTotalStagedBytes)
		}
		s.manifest.Truncations = append(s.manifest.Truncations,
			fmt.Sprintf("stopped staging surrounding repo files: reached max_total_staged_bytes cap (%d) before %s", s.caps.MaxTotalStagedBytes, relPath),
		)
		return false, errSurroundingCapReached
	}

	destPath := filepath.Join(s.wsDir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return false, fmt.Errorf("create staged parent dir for %q: %w", relPath, err)
	}
	if err := os.WriteFile(destPath, redacted, 0o600); err != nil {
		return false, fmt.Errorf("write staged file %q: %w", relPath, err)
	}

	s.manifest.StagedFiles = append(s.manifest.StagedFiles, StagedFile{
		RelPath:        relPath,
		Role:           role,
		Bytes:          int64(len(redacted)),
		Redactions:     len(hits),
		DisplayPath:    displayPath,
		ExposeInPrompt: exposeInPrompt,
	})
	s.manifest.TotalBytes += int64(len(redacted))
	return true, nil
}

func repoRelSlash(canonRoot, p string) (string, bool) {
	if canonRoot == "" {
		return "", false
	}
	resolved, err := CheckContainedPath(canonRoot, p)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(canonRoot, resolved)
	if err != nil {
		return "", false
	}
	relSlash := normalizeSlashPath(filepath.ToSlash(rel))
	if relSlash == "" || relSlash == "." {
		return "", false
	}
	return relSlash, true
}

func (s *stager) recordTouchedPath(p string, isDir bool) {
	if s.canonRepoRoot == "" {
		return
	}
	relSlash, ok := repoRelSlash(s.canonRepoRoot, p)
	if !ok {
		if isDir {
			if resolved, err := CheckContainedPath(s.canonRepoRoot, p); err == nil {
				if rel, err := filepath.Rel(s.canonRepoRoot, resolved); err == nil && normalizeSlashPath(filepath.ToSlash(rel)) == "." {
					s.touchedDirs["."] = struct{}{}
				}
			}
		}
		return
	}
	if isDir {
		s.touchedDirs[relSlash] = struct{}{}
		return
	}
	s.explicitTargetRelPaths[relSlash] = struct{}{}
	s.touchedDirs[path.Dir(relSlash)] = struct{}{}
}

func parseDiffTouchedPaths(diffBytes []byte) (files []string, dirs []string) {
	fileSet := make(map[string]struct{})
	dirSet := make(map[string]struct{})
	addPath := func(rel string) bool {
		if rel == "" || rel == "." {
			return false
		}
		fileSet[rel] = struct{}{}
		dirSet[path.Dir(rel)] = struct{}{}
		return true
	}

	var pendingFallback []string
	sectionHasExplicitPath := false
	flushFallback := func() {
		if !sectionHasExplicitPath {
			for _, rel := range pendingFallback {
				addPath(rel)
			}
		}
		pendingFallback = nil
		sectionHasExplicitPath = false
	}

	lines := strings.Split(strings.ReplaceAll(string(diffBytes), "\r\n", "\n"), "\n")
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flushFallback()
			pendingFallback = parseDiffGitHeader(strings.TrimPrefix(line, "diff --git "))
		case strings.HasPrefix(line, "+++ "):
			if addPath(parseDiffHeaderPath(strings.TrimPrefix(line, "+++ "), "b/")) {
				sectionHasExplicitPath = true
			}
		case strings.HasPrefix(line, "--- "):
			if addPath(parseDiffHeaderPath(strings.TrimPrefix(line, "--- "), "a/")) {
				sectionHasExplicitPath = true
			}
		case strings.HasPrefix(line, "rename from "):
			if addPath(parseDiffHeaderPath(strings.TrimPrefix(line, "rename from "), "")) {
				sectionHasExplicitPath = true
			}
		case strings.HasPrefix(line, "rename to "):
			if addPath(parseDiffHeaderPath(strings.TrimPrefix(line, "rename to "), "")) {
				sectionHasExplicitPath = true
			}
		}
	}
	flushFallback()

	files = make([]string, 0, len(fileSet))
	for f := range fileSet {
		files = append(files, f)
	}
	sort.Strings(files)

	dirs = make([]string, 0, len(dirSet))
	for d := range dirSet {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	return files, dirs
}

func parseDiffHeaderPath(raw, requiredPrefix string) string {
	if tab := strings.IndexByte(raw, '\t'); tab >= 0 {
		raw = raw[:tab]
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "/dev/null" {
		return ""
	}
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		if unq, err := strconv.Unquote(raw); err == nil {
			raw = unq
		} else {
			raw = strings.Trim(raw, `"`)
		}
	}
	if raw == "" || raw == "/dev/null" {
		return ""
	}
	if requiredPrefix != "" {
		if !strings.HasPrefix(raw, requiredPrefix) {
			return ""
		}
		raw = strings.TrimPrefix(raw, requiredPrefix)
	}
	if raw == "" || raw == "/dev/null" {
		return ""
	}
	return normalizeSlashPath(raw)
}

func parseDiffGitHeader(rest string) []string {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return nil
	}
	var leftRaw, rightRaw string
	if rest[0] == '"' {
		end := scanQuotedTokenEnd(rest)
		if end <= 0 {
			return nil
		}
		leftRaw = rest[:end]
		rightRaw = strings.TrimSpace(rest[end:])
	} else if idx := strings.Index(rest, " \"b/"); idx >= 0 {
		leftRaw = rest[:idx]
		rightRaw = strings.TrimSpace(rest[idx+1:])
	} else if idx := strings.Index(rest, " b/"); idx >= 0 {
		leftRaw = rest[:idx]
		rightRaw = strings.TrimSpace(rest[idx+1:])
	} else {
		return nil
	}

	var out []string
	if p := parseDiffHeaderPath(leftRaw, "a/"); p != "" {
		out = append(out, p)
	}
	if p := parseDiffHeaderPath(rightRaw, "b/"); p != "" {
		out = append(out, p)
	}
	return out
}

func scanQuotedTokenEnd(s string) int {
	if len(s) < 2 || s[0] != '"' {
		return -1
	}
	escaped := false
	for i := 1; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		if s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == '"' {
			return i + 1
		}
	}
	return -1
}

// isRepoDocPath reports whether relSlash is a documentation path (any whole
// path segment equal to "docs" or "doc" case-insensitively, or file extension
// .md, .markdown, .rst, or .adoc; .txt is intentionally excluded).
func isRepoDocPath(relSlash string) bool {
	norm := normalizeSlashPath(relSlash)
	if norm == "" || norm == "." {
		return false
	}
	for _, seg := range strings.Split(norm, "/") {
		lowerSeg := strings.ToLower(seg)
		if lowerSeg == "docs" || lowerSeg == "doc" {
			return true
		}
	}
	switch strings.ToLower(path.Ext(norm)) {
	case ".md", ".markdown", ".rst", ".adoc":
		return true
	default:
		return false
	}
}

func hasKey(m map[string]struct{}, k string) bool {
	_, ok := m[k]
	return ok
}

// isTouchedDirCodeOrTestFile reports whether relSlash is a source code, build,
// test, or golden fixture file that belongs in Tier 4a (touchedDirCodeSiblings)
// when located in a touched directory. Unlisted non-code assets (e.g. .template,
// .html, .svg, .txt, .yaml, .json, .toml, .tmpl) outside <dir>/testdata/...
// fall through to Tier 4b (touchedDirAssetSiblings).
func isTouchedDirCodeOrTestFile(relSlash string) bool {
	base := strings.ToLower(path.Base(relSlash))
	switch base {
	case "makefile", "dockerfile", "justfile", "go.mod", "cargo.toml":
		return true
	}
	ext := strings.ToLower(path.Ext(base))
	if ext == ".golden" {
		return true
	}
	stem := strings.TrimSuffix(base, ext)
	if strings.HasSuffix(stem, "_test") && ext != "" {
		return true
	}
	switch ext {
	case ".go", ".rs", ".py", ".js", ".ts", ".tsx", ".jsx", ".java",
		".c", ".cpp", ".cc", ".cxx", ".h", ".hpp", ".cs", ".rb", ".php",
		".swift", ".kt", ".kts", ".sh", ".bash", ".zsh", ".ps1", ".lua",
		".zig", ".ex", ".exs", ".erl", ".hs", ".ml", ".scala", ".dart",
		".vue", ".svelte", ".proto", ".graphql", ".gql", ".sql":
		return true
	default:
		return false
	}
}

// isInTouchedDirTestdata reports whether relSlash is inside <dir>/testdata/...
// (including nested subdirectories) for any dir in touchedDirs.
func isInTouchedDirTestdata(relSlash string, touchedDirs map[string]struct{}) bool {
	if len(touchedDirs) == 0 || relSlash == "" || relSlash == "." {
		return false
	}
	for cur := path.Dir(relSlash); cur != "" && cur != "." && cur != "/"; {
		if path.Base(cur) == "testdata" {
			parent := path.Dir(cur)
			if _, ok := touchedDirs[parent]; ok {
				return true
			}
		}
		next := path.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	return false
}

type droppedPriorityTiers struct {
	diff         []string
	focusExact   []string
	focusDir     []string
	cited        []string
	touchedTests []string
}

// formatDroppedPriorityWarning formats ONE bounded, single-line warning when
// staging caps drop prioritized files across diff, focus_exact, focus_dir,
// cited, and touched_tests tiers.
func formatDroppedPriorityWarning(d droppedPriorityTiers) string {
	const maxSamplePaths = 5

	type bucket struct {
		label string
		paths []string
	}
	buckets := []bucket{
		{"diff", d.diff},
		{"focus_exact", d.focusExact},
		{"focus_dir", d.focusDir},
		{"cited", d.cited},
		{"touched_tests", d.touchedTests},
	}

	total := 0
	var counts []string
	samples := make([]string, 0, maxSamplePaths)
	for _, b := range buckets {
		if len(b.paths) == 0 {
			continue
		}
		total += len(b.paths)
		counts = append(counts, fmt.Sprintf("%s=%d", b.label, len(b.paths)))
		for _, p := range b.paths {
			if len(samples) < maxSamplePaths {
				samples = append(samples, strconv.Quote(p))
			}
		}
	}
	if total == 0 {
		return ""
	}

	sampleList := strings.Join(samples, ", ")
	if extra := total - len(samples); extra > 0 {
		sampleList += fmt.Sprintf(" (+%d more)", extra)
	}

	return fmt.Sprintf(
		"staging caps dropped %d prioritized file(s) (%s): %s; narrow focus_paths or split the diff",
		total,
		strings.Join(counts, ", "),
		sampleList,
	)
}

// sanitizeDisplayPath collapses control characters (including \r, \n, ASCII
// < 0x20, 0x7f, C1 0x80..0x9f, U+2028, U+2029, and Unicode Bidi_Control) and
// runs of spaces into clean single-line text.
func sanitizeDisplayPath(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	inSpace := true
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == '\u2028' || r == '\u2029' || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		if r == ' ' {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		b.WriteRune(r)
		inSpace = false
	}
	return strings.TrimRight(b.String(), " ")
}

func resolveRuleDisplayPath(canonRepoRoot, cwd, rulePath string, index int) (string, bool) {
	if relSlash, ok := repoRelSlash(canonRepoRoot, rulePath); ok {
		return sanitizeDisplayPath(relSlash), true
	}

	// External rule (outside canonRepoRoot or BAR without repo): never expose in LLM prompts.
	if cwd != "" {
		if absRule, err := filepath.Abs(rulePath); err == nil {
			if rel, err := filepath.Rel(cwd, absRule); err == nil {
				if rel != "" && rel != "." && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					return sanitizeDisplayPath(filepath.ToSlash(rel)), false
				}
			}
		}
	}

	fallback := fmt.Sprintf("<external>/%02d-%s", index+1, sanitizeSegment(filepath.Base(rulePath)))
	return sanitizeDisplayPath(fallback), false
}

func sanitizeTargetDirName(rawPath string) string {
	cleaned := filepath.Clean(rawPath)
	if cleaned == "." || cleaned == string(filepath.Separator) {
		return "root"
	}
	vol := filepath.VolumeName(cleaned)
	if vol != "" && (cleaned == vol || cleaned == vol+string(filepath.Separator)) {
		return "root"
	}
	base := filepath.Base(cleaned)
	if base == "." || base == ".." || base == string(filepath.Separator) || base == "" {
		return "root"
	}
	return sanitizeSegment(base)
}

func isSymlinkOrReparse(m fs.FileMode) bool {
	return m&(os.ModeSymlink|os.ModeIrregular) != 0
}

// checkSymlinkOrJunctionContained verifies that a symlink or Windows NTFS
// junction resolves inside canonRoot via CheckContainedPath (which delegates
// to platform-aware CanonicalizePath).
func checkSymlinkOrJunctionContained(canonRoot, entryPath string) (string, error) {
	return CheckContainedPath(canonRoot, entryPath)
}

func sanitizeSegment(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "root"
	}
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		return "root"
	}
	return out
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// normalizeOrderingKey performs pure-lexical normalization of a repo-relative
// ordering key (zero filesystem syscalls). Rejects blank/"." with ErrValidation,
// and rejects absolute, Windows drive/volume, UNC/device, and ".." paths with
// ErrTrustBoundary.
func normalizeOrderingKey(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: ordering key must not be empty", secerr.ErrValidation)
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if strings.HasPrefix(s, "/") {
		return "", fmt.Errorf("%w: ordering key %q must be repo-relative (not absolute/UNC/device)", secerr.ErrTrustBoundary, raw)
	}
	if len(s) >= 2 && isASCIIAlpha(s[0]) && s[1] == ':' {
		return "", fmt.Errorf("%w: ordering key %q must not include a Windows drive prefix", secerr.ErrTrustBoundary, raw)
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: ordering key %q must not contain '..'", secerr.ErrTrustBoundary, raw)
		}
	}
	s = strings.TrimRight(s, "/")
	cleaned := path.Clean(s)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: ordering key %q escapes repository root", secerr.ErrTrustBoundary, raw)
	}
	if cleaned == "." || cleaned == "" {
		return "", fmt.Errorf("%w: ordering key %q must identify a file or subdirectory (not '.')", secerr.ErrValidation, raw)
	}
	return cleaned, nil
}

// matchesKeyOrAncestor checks rel and each of its parent directories via
// path.Dir in O(depth) time, enforcing exact "/" segment boundaries.
func matchesKeyOrAncestor(rel string, keys map[string]struct{}) (string, bool) {
	if len(keys) == 0 || rel == "" || rel == "." {
		return "", false
	}
	for cur := rel; cur != "" && cur != "." && cur != "/"; {
		if _, ok := keys[cur]; ok {
			return cur, true
		}
		next := path.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	return "", false
}

func validateFocusPaths(mode Mode, rawPaths []string) (map[string]struct{}, error) {
	if len(rawPaths) == 0 {
		return nil, nil
	}
	if mode == ModeBAR {
		return nil, fmt.Errorf("%w: focus_paths is only valid in CAR mode with a repo", secerr.ErrValidation)
	}
	if len(rawPaths) > maxFocusPaths {
		return nil, fmt.Errorf("%w: focus_paths exceeds maximum of %d entries (got %d)", secerr.ErrValidation, maxFocusPaths, len(rawPaths))
	}
	keys := make(map[string]struct{}, len(rawPaths))
	for _, raw := range rawPaths {
		if len(raw) > maxFocusPathBytes {
			return nil, fmt.Errorf("%w: focus_paths entry exceeds maximum length of %d bytes", secerr.ErrValidation, maxFocusPathBytes)
		}
		norm, err := normalizeOrderingKey(raw)
		if err != nil {
			return nil, err
		}
		keys[norm] = struct{}{}
	}
	return keys, nil
}

func (s *stager) recordTargetCitations(data []byte) {
	if !s.collectTargetCitations || s.citedHitRawCap {
		return
	}
	remaining := maxRawCitedTokens - (len(s.citedFileKeys) + len(s.citedDirKeys))
	if remaining <= 0 {
		s.citedHitRawCap = true
		return
	}
	files, dirs, hitCap := extractCitedRepoPaths(data, remaining)
	for _, f := range files {
		if _, dup := s.citedFileKeys[f]; dup {
			continue
		}
		if len(s.citedFileKeys)+len(s.citedDirKeys) >= maxRawCitedTokens {
			s.citedHitRawCap = true
			return
		}
		s.citedFileKeys[f] = struct{}{}
	}
	for _, d := range dirs {
		if _, dup := s.citedDirKeys[d]; dup {
			continue
		}
		if len(s.citedFileKeys)+len(s.citedDirKeys) >= maxRawCitedTokens {
			s.citedHitRawCap = true
			return
		}
		s.citedDirKeys[d] = struct{}{}
	}
	if hitCap {
		s.citedHitRawCap = true
	}
}

func isCitationTokenSep(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '\v', '\f',
		'`', '(', ')', '[', ']', '<', '>', '"', '\'', ',', ';', '|':
		return true
	default:
		return false
	}
}

// extractCitedRepoPaths performs a single-pass O(n) scan over data to extract
// deduplicated repo-relative file paths (multi-segment or root-level with a
// valid extension or known extensionless build filename) and multi-segment
// directory paths (ending with "/" and having >= 2 segments).
func extractCitedRepoPaths(data []byte, maxRawTokens int) (fileKeys []string, dirKeys []string, hitRawCap bool) {
	if maxRawTokens <= 0 || len(data) == 0 {
		return nil, nil, false
	}
	seenFiles := make(map[string]struct{})
	seenDirs := make(map[string]struct{})

	addFileCand := func(cand string) (hit bool) {
		if strings.Contains(cand, "/") {
			base := path.Base(cand)
			if !isValidCitedFileExt(base) && !isKnownExtensionlessRootFile(base) {
				return false
			}
		} else {
			if !isValidRootCitedFile(cand) {
				return false
			}
		}
		if _, dup := seenFiles[cand]; dup {
			return false
		}
		if len(fileKeys)+len(dirKeys) >= maxRawTokens {
			return true
		}
		seenFiles[cand] = struct{}{}
		fileKeys = append(fileKeys, cand)
		return false
	}

	n := len(data)
	i := 0
	for i < n {
		for i < n && isCitationTokenSep(data[i]) {
			i++
		}
		if i >= n {
			break
		}
		start := i
		for i < n && !isCitationTokenSep(data[i]) {
			i++
		}
		tok := string(data[start:i])
		tok = strings.Trim(tok, "*")
		for len(tok) > 0 {
			last := tok[len(tok)-1]
			if last == '.' || last == ':' || last == '?' || last == '!' {
				tok = tok[:len(tok)-1]
			} else {
				break
			}
		}
		if tok == "" {
			continue
		}
		// Skip URLs (http://, https://, file://, ftp://, mailto:, etc.).
		if strings.Contains(tok, "://") || (len(tok) >= 7 && strings.EqualFold(tok[:7], "mailto:")) {
			continue
		}

		tok = stripCitationLineSuffix(tok)
		if tok == "" {
			continue
		}

		isDirTok := strings.HasSuffix(tok, "/") || strings.HasSuffix(tok, "\\")
		norm, err := normalizeOrderingKey(tok)
		if err != nil {
			continue
		}

		if isDirTok {
			// Require >= 2 path segments so broad 1-segment dirs (src/, docs/) are skipped.
			if !strings.Contains(norm, "/") {
				continue
			}
			if _, dup := seenDirs[norm]; dup {
				continue
			}
			if len(fileKeys)+len(dirKeys) >= maxRawTokens {
				return fileKeys, dirKeys, true
			}
			seenDirs[norm] = struct{}{}
			dirKeys = append(dirKeys, norm)
			continue
		}

		// Strip a single leading a/ or b/ unified-diff prefix BEFORE root vs.
		// multi-segment classification, recording both raw and stripped forms.
		if strings.HasPrefix(norm, "a/") || strings.HasPrefix(norm, "b/") {
			stripped := norm[2:]
			if stripped != "" && stripped != "." {
				if addFileCand(stripped) {
					return fileKeys, dirKeys, true
				}
			}
		}
		if addFileCand(norm) {
			return fileKeys, dirKeys, true
		}
	}

	return fileKeys, dirKeys, false
}

func isASCIIDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isCitationLineRangeSuffix(s string) bool {
	if len(s) == 0 {
		return false
	}
	hasL := s[0] == 'L' || s[0] == 'l'
	body := s
	if hasL {
		body = s[1:]
	}
	if dash := strings.IndexByte(body, '-'); dash >= 0 {
		left := body[:dash]
		right := body[dash+1:]
		if hasL && len(right) > 0 && (right[0] == 'L' || right[0] == 'l') {
			right = right[1:]
		}
		return isASCIIDigits(left) && isASCIIDigits(right)
	}
	return isASCIIDigits(body)
}

func stripCitationLineSuffix(tok string) string {
	// Strip #L12 / #L12-L34 / #L12-34 suffix.
	if hash := strings.IndexByte(tok, '#'); hash >= 0 {
		frag := tok[hash+1:]
		if len(frag) >= 2 && (frag[0] == 'L' || frag[0] == 'l') && frag[1] >= '0' && frag[1] <= '9' {
			tok = tok[:hash]
		}
	}
	// Strip trailing colon line/range suffix: :N, :N:M, :N-M, :LN, :LN-M, :LN-LM.
	// Guard colon == 1 with leading ASCII alpha so Windows drive prefixes are never stripped.
	colon := strings.LastIndexByte(tok, ':')
	if colon <= 0 || colon == len(tok)-1 || (colon == 1 && isASCIIAlpha(tok[0])) {
		return tok
	}
	suffix := tok[colon+1:]
	if isASCIIDigits(suffix) {
		tok = tok[:colon]
		// Allow a second trailing :digits for :line:col (e.g. hub.go:42:5).
		colon2 := strings.LastIndexByte(tok, ':')
		if colon2 > 0 && colon2 < len(tok)-1 && !(colon2 == 1 && isASCIIAlpha(tok[0])) && isASCIIDigits(tok[colon2+1:]) {
			tok = tok[:colon2]
		}
		return tok
	}
	if isCitationLineRangeSuffix(suffix) {
		return tok[:colon]
	}
	return tok
}

func isValidCitedFileExt(base string) bool {
	ext := path.Ext(base)
	if len(ext) < 2 || len(ext) > 16 {
		return false
	}
	for i := 1; i < len(ext); i++ {
		b := ext[i]
		if !((b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-' || b == '+') {
			return false
		}
	}
	return true
}

func isKnownExtensionlessRootFile(base string) bool {
	switch base {
	case "Makefile", "Dockerfile", "Justfile", "CODEOWNERS",
		"Procfile", "Jenkinsfile", "Brewfile", "Vagrantfile":
		return true
	default:
		return false
	}
}

// isValidRootCitedFile validates a root-level filename token (no "/") for
// citedFileKeys. Accepts known extensionless build/config files or filenames
// with a letter-led extension while rejecting prose abbreviations (e.g., i.e.)
// and version numbers (v1.0, 3.14, go1.24).
func isValidRootCitedFile(name string) bool {
	if isKnownExtensionlessRootFile(name) {
		return true
	}
	if !isValidCitedFileExt(name) {
		return false
	}
	ext := path.Ext(name)
	// Reject numeric-led extensions (e.g. v1.0, 3.14, go1.24).
	if !isASCIIAlpha(ext[1]) {
		return false
	}
	stem := strings.TrimSuffix(name, ext)
	if len(ext) == 2 {
		// Reject 1-char-stem abbreviations like e.g. / i.e. and unknown 1-char exts.
		if len(stem) < 2 {
			return false
		}
		switch strings.ToLower(ext) {
		case ".c", ".h", ".m", ".r", ".s", ".v", ".d", ".f":
			return true
		default:
			return false
		}
	}
	return true
}
