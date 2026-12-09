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

	// 5 & 6. CAR Repo Context: context.md -> Surrounding Repo Files (touched dirs first, then lexicographical)
	if req.Mode == ModeCAR {
		if err := s.stageCARRepoContext(ctx, canonRepoRoot, req.ExtraExcludeGlobs); err != nil {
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
	explicitTargetRelPaths map[string]struct{}
	git                    *safeGitRunner
}

func (s *stager) stageTask(taskText, taskFile string) error {
	if taskText != "" {
		_, err := s.writeStagedFile("meta/task.md", RoleTask, []byte(taskText), true)
		return err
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
	_, err = s.writeStagedFile("meta/task.md", RoleTask, data, true)
	return err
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
		if relSlash, ok := repoRelSlash(s.canonRepoRoot, rulePath); ok {
			s.explicitTargetRelPaths[relSlash] = struct{}{}
		}
	}
	return nil
}

func (s *stager) stageDiff(ctx context.Context, repoRoot, diffSpec string, diffOnly bool) error {
	diffBytes, err := s.git.Diff(ctx, repoRoot, diffSpec, s.caps.MaxDiffBytes)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(diffBytes)) == 0 {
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
			data, err := ReadStandaloneFile(targetPath, s.caps.MaxFileBytes)
			if err != nil {
				return err
			}
			rel := fmt.Sprintf("targets/%02d-%s", i+1, sanitizeSegment(filepath.Base(targetPath)))
			if _, err := s.writeStagedFile(rel, RoleTarget, data, true); err != nil {
				return err
			}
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

		data, err := ReadContainedFile(root, relOS, s.caps.MaxFileBytes)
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

	// Build ancestor touched dirs set (for context.md prioritization).
	contextPriorityDirs := map[string]struct{}{".": {}}
	for td := range s.touchedDirs {
		cur := td
		for cur != "" && cur != "." && cur != "/" {
			contextPriorityDirs[cur] = struct{}{}
			next := path.Dir(cur)
			if next == cur {
				break
			}
			cur = next
		}
	}

	var (
		diffTouchedFiles         []string
		priorityContext          []string
		touchedDirSourceSiblings []string
		otherContext             []string
		otherSourceFiles         []string
		otherDocFiles            []string
		seen                     = make(map[string]struct{}, len(candidates))
	)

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

		dir := path.Dir(relSlash)
		if isContextFile {
			if _, ok := contextPriorityDirs[dir]; ok {
				priorityContext = append(priorityContext, relSlash)
			} else {
				otherContext = append(otherContext, relSlash)
			}
		} else if _, ok := s.touchedFiles[relSlash]; ok {
			diffTouchedFiles = append(diffTouchedFiles, relSlash)
		} else if isRepoDocPath(relSlash) {
			otherDocFiles = append(otherDocFiles, relSlash)
		} else if _, ok := s.touchedDirs[dir]; ok {
			touchedDirSourceSiblings = append(touchedDirSourceSiblings, relSlash)
		} else {
			otherSourceFiles = append(otherSourceFiles, relSlash)
		}
	}

	sort.Strings(diffTouchedFiles)
	sort.Strings(priorityContext)
	sort.Strings(touchedDirSourceSiblings)
	sort.Strings(otherContext)
	sort.Strings(otherSourceFiles)
	sort.Strings(otherDocFiles)

	type tier struct {
		role  string
		files []string
	}
	tiers := []tier{
		{RoleRepo, diffTouchedFiles},
		{RoleContext, priorityContext},
		{RoleRepo, touchedDirSourceSiblings},
		{RoleContext, otherContext},
		{RoleRepo, otherSourceFiles},
		{RoleRepo, otherDocFiles},
	}

	for _, t := range tiers {
		for _, relSlash := range t.files {
			if err := ctx.Err(); err != nil {
				return err
			}
			data, err := ReadContainedFile(repoRootFS, filepath.FromSlash(relSlash), s.caps.MaxFileBytes)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if errors.Is(err, secerr.ErrValidation) {
					s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
						Path:   relSlash,
						Reason: "exceeds max_file_bytes",
					})
					continue
				}
				if errors.Is(err, secerr.ErrIsolation) {
					s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
						Path:   relSlash,
						Reason: "containment check failed",
					})
					continue
				}
				return err
			}
			if IsBinary(data) {
				s.manifest.Excluded = append(s.manifest.Excluded, ExcludedItem{
					Path:   relSlash,
					Reason: "binary file",
				})
				continue
			}

			_, err = s.writeStagedFile("repo/"+relSlash, t.role, data, false)
			if errors.Is(err, errSurroundingCapReached) {
				return nil
			}
			if err != nil {
				return err
			}
		}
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
	if role == RoleDiff {
		fileCap = s.caps.MaxDiffBytes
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
