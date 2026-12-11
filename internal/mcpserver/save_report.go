package mcpserver

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	reviewReportsSubdir    = "skeptics-reviews"
	maxReportStemLen       = 80
	maxCollisionAttempts   = 99
	reportTimestampPattern = "20060102-150405"
)

func normalizeReportRelDir(relDir string) string {
	cleaned := path.Clean(filepath.ToSlash(strings.TrimSpace(relDir)))
	if cleaned == "" || cleaned == "." {
		return "."
	}
	return cleaned
}

func relPathWithinRoot(baseAbs, candAbs string) (string, error) {
	base := filepath.Clean(baseAbs)
	cand := filepath.Clean(candAbs)
	rel, err := filepath.Rel(base, cand)
	if (err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel)) && runtime.GOOS == "windows" {
		rel, err = filepath.Rel(strings.ToLower(base), strings.ToLower(cand))
	}
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: path escapes root", secerr.ErrTrustBoundary)
	}
	return normalizeReportRelDir(rel), nil
}

// validateReportDirSegments walks every path segment of relDir inside root via
// root.Lstat, rejecting any symlink/reparse point, non-directory, or missing
// intermediate parent. When allowMissingLeaf is true and only the final segment
// does not exist (with all prior segments verified as real directories), it
// returns (false, nil).
func validateReportDirSegments(root *os.Root, relDir string, allowMissingLeaf bool) (leafExists bool, err error) {
	norm := normalizeReportRelDir(relDir)
	if norm == "." {
		return true, nil
	}

	segments := strings.Split(norm, "/")
	prefix := ""
	for i, seg := range segments {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return false, fmt.Errorf("%w: report_dir segment %q escapes root", secerr.ErrTrustBoundary, seg)
		}
		if prefix == "" {
			prefix = seg
		} else {
			prefix = prefix + "/" + seg
		}

		info, lerr := root.Lstat(prefix)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				if i == len(segments)-1 && allowMissingLeaf {
					return false, nil
				}
				return false, fmt.Errorf("%w: report_dir parent %q does not exist", secerr.ErrValidation, prefix)
			}
			return false, fmt.Errorf("%w: stat report_dir segment %q: %v", secerr.ErrValidation, prefix, lerr)
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return false, fmt.Errorf("%w: report_dir segment %q is a symlink or reparse point", secerr.ErrValidation, prefix)
		}
		if !info.IsDir() {
			return false, fmt.Errorf("%w: report_dir segment %q is not a directory", secerr.ErrValidation, prefix)
		}
	}
	return true, nil
}

func ensureReportDir(root *os.Root, relDir string, leafExists bool) error {
	if leafExists || relDir == "." {
		return nil
	}
	if mkErr := root.Mkdir(relDir, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
		return fmt.Errorf("mkdir %s: %w", relDir, mkErr)
	}
	if _, err := validateReportDirSegments(root, relDir, false); err != nil {
		return err
	}
	return nil
}

// resolveAndValidateReportDir resolves an optional caller-supplied report_dir
// (absolute or repo-relative), enforces --save-reports and containment (inside
// configured --root allowlist, or inside resolvedRepo when --root is unset),
// and validates every segment inside os.OpenRoot(matchedRoot) fail-fast.
func resolveAndValidateReportDir(rawReportDir, resolvedRepo string, allowlist *RootAllowlist, saveReports bool) (matchedRoot, relDir string, err error) {
	trimmed := strings.TrimSpace(rawReportDir)
	if trimmed == "" {
		return "", "", nil
	}
	if !saveReports {
		return "", "", fmt.Errorf("%w: report_dir cannot be set when --save-reports is disabled", secerr.ErrValidation)
	}

	candidate := trimmed
	if !filepath.IsAbs(candidate) {
		if strings.TrimSpace(resolvedRepo) == "" {
			return "", "", fmt.Errorf("%w: relative report_dir requires repo; pass an absolute path inside --root", secerr.ErrValidation)
		}
		candidate = filepath.Join(resolvedRepo, candidate)
	}

	absCand, err := filepath.Abs(candidate)
	if err != nil {
		return "", "", fmt.Errorf("%w: resolve report_dir %q: %v", secerr.ErrValidation, rawReportDir, err)
	}
	absCand = filepath.Clean(absCand)

	if allowlist.Active() {
		var ok bool
		matchedRoot, relDir, ok = allowlist.MatchContainedRoot(absCand)
		if !ok {
			return "", "", fmt.Errorf("%w: report_dir %q is outside configured --root allowlist", secerr.ErrTrustBoundary, rawReportDir)
		}
	} else {
		if strings.TrimSpace(resolvedRepo) == "" {
			return "", "", fmt.Errorf("%w: report_dir %q requires repo (or configured --root allowlist)", secerr.ErrTrustBoundary, rawReportDir)
		}
		absRepo, absErr := filepath.Abs(resolvedRepo)
		if absErr != nil {
			return "", "", fmt.Errorf("%w: resolve repo %q for report_dir containment: %v", secerr.ErrValidation, resolvedRepo, absErr)
		}
		absRepo = filepath.Clean(absRepo)
		entry := rootEntry{absRoot: absRepo}
		if canonRepo, canonErr := evidence.CanonicalizePath(absRepo); canonErr == nil {
			entry.canonRoot = canonRepo
		}
		var ok bool
		matchedRoot, relDir, ok = matchContainedEntry(entry, absCand)
		if !ok {
			return "", "", fmt.Errorf("%w: report_dir %q is outside repo %q", secerr.ErrTrustBoundary, rawReportDir, resolvedRepo)
		}
	}

	root, err := os.OpenRoot(matchedRoot)
	if err != nil {
		return "", "", fmt.Errorf("%w: open report_dir root: %v", secerr.ErrValidation, err)
	}
	defer root.Close()

	if _, err := validateReportDirSegments(root, relDir, true); err != nil {
		return "", "", err
	}
	return matchedRoot, relDir, nil
}

// saveReviewReport writes markdown to a deterministic server-derived path under
// <baseDir>/skeptics-reviews/<stem>-<YYYYMMDD-HHMMSS>.md (or directly under
// reportRoot/reportRelDir when overridden) using os.OpenRoot confinement and
// O_EXCL atomic creation.
func saveReviewReport(resolvedRepo string, resolvedTargets []string, reportRoot, reportRelDir, markdown string) (string, error) {
	return saveReviewReportAt(resolvedRepo, resolvedTargets, reportRoot, reportRelDir, markdown, time.Now())
}

func saveReviewReportAt(resolvedRepo string, resolvedTargets []string, reportRoot, reportRelDir, markdown string, now time.Time) (string, error) {
	baseDir, stem, err := deriveReportLocation(resolvedRepo, resolvedTargets)
	if err != nil {
		return "", err
	}

	var rootDir, targetSubdir string
	if strings.TrimSpace(reportRoot) != "" {
		rootDir = filepath.Clean(reportRoot)
		targetSubdir = normalizeReportRelDir(reportRelDir)
	} else {
		absBaseDir, absErr := filepath.Abs(baseDir)
		if absErr != nil {
			return "", fmt.Errorf("resolve report base dir %q: %w", baseDir, absErr)
		}
		rootDir = filepath.Clean(absBaseDir)
		targetSubdir = reviewReportsSubdir
	}

	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return "", fmt.Errorf("open report root %q: %w", rootDir, err)
	}
	defer root.Close()

	leafExists, err := validateReportDirSegments(root, targetSubdir, true)
	if err != nil {
		return "", err
	}
	if err := ensureReportDir(root, targetSubdir, leafExists); err != nil {
		return "", err
	}

	ts := now.Local().Format(reportTimestampPattern)
	for attempt := 1; attempt <= maxCollisionAttempts; attempt++ {
		name := fmt.Sprintf("%s-%s.md", stem, ts)
		if attempt > 1 {
			name = fmt.Sprintf("%s-%s-%d.md", stem, ts, attempt)
		}
		relPath := name
		if targetSubdir != "." {
			relPath = targetSubdir + "/" + name
		}
		f, openErr := root.OpenFile(relPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if openErr != nil {
			if errors.Is(openErr, os.ErrExist) {
				continue
			}
			return "", fmt.Errorf("create report %s: %w", relPath, openErr)
		}

		_, writeErr := f.WriteString(markdown)
		closeErr := f.Close()
		if writeErr != nil {
			_ = root.Remove(relPath)
			return "", fmt.Errorf("write report %s: %w", relPath, writeErr)
		}
		if closeErr != nil {
			_ = root.Remove(relPath)
			return "", fmt.Errorf("close report %s: %w", relPath, closeErr)
		}
		if targetSubdir == "." {
			return filepath.Join(rootDir, name), nil
		}
		return filepath.Join(rootDir, filepath.FromSlash(targetSubdir), name), nil
	}

	return "", fmt.Errorf("failed to allocate unique report filename for %s-%s after %d attempts", stem, ts, maxCollisionAttempts)
}

func deriveReportLocation(resolvedRepo string, resolvedTargets []string) (baseDir, stem string, err error) {
	switch len(resolvedTargets) {
	case 0:
		if strings.TrimSpace(resolvedRepo) != "" {
			baseDir = resolvedRepo
		} else {
			cwd, cwdErr := os.Getwd()
			if cwdErr != nil {
				return "", "", fmt.Errorf("get working directory for report save: %w", cwdErr)
			}
			baseDir = cwd
		}
		return baseDir, "diff", nil

	case 1:
		baseDir, stem = targetDirAndStem(resolvedTargets[0])
		return baseDir, stem, nil

	default:
		baseDir, firstStem := targetDirAndStem(resolvedTargets[0])
		suffix := fmt.Sprintf("-plus-%d", len(resolvedTargets)-1)
		maxFirst := maxReportStemLen - len(suffix)
		if maxFirst < 1 {
			return baseDir, "review", nil
		}
		if len(firstStem) > maxFirst {
			firstStem = strings.TrimRight(firstStem[:maxFirst], ".-")
		}
		if firstStem == "" {
			firstStem = "review"
		}
		return baseDir, firstStem + suffix, nil
	}
}

func targetDirAndStem(rawTarget string) (baseDir, stem string) {
	target := filepath.Clean(rawTarget)
	info, statErr := os.Stat(target)
	if statErr == nil && info.IsDir() {
		return target, sanitizeReportStem(filepath.Base(target))
	}
	base := filepath.Base(target)
	ext := filepath.Ext(base)
	if ext != "" && len(ext) < len(base) {
		base = strings.TrimSuffix(base, ext)
	}
	return filepath.Dir(target), sanitizeReportStem(base)
}

func sanitizeReportStem(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), ".-")
	if len(s) > maxReportStemLen {
		s = strings.TrimRight(s[:maxReportStemLen], ".-")
	}
	if s == "" {
		return "review"
	}
	return s
}
