package mcpserver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	reviewReportsSubdir    = "skeptics-reviews"
	maxReportStemLen       = 80
	maxCollisionAttempts   = 99
	reportTimestampPattern = "20060102-150405"
)

// saveReviewReport writes markdown to a deterministic server-derived path under
// <baseDir>/skeptics-reviews/<stem>-<YYYYMMDD-HHMMSS>.md using os.OpenRoot
// confinement and O_EXCL atomic creation.
func saveReviewReport(resolvedRepo string, resolvedTargets []string, markdown string) (string, error) {
	return saveReviewReportAt(resolvedRepo, resolvedTargets, markdown, time.Now())
}

func saveReviewReportAt(resolvedRepo string, resolvedTargets []string, markdown string, now time.Time) (string, error) {
	baseDir, stem, err := deriveReportLocation(resolvedRepo, resolvedTargets)
	if err != nil {
		return "", err
	}

	absBaseDir, err := filepath.Abs(baseDir)
	if err != nil {
		return "", fmt.Errorf("resolve report base dir %q: %w", baseDir, err)
	}
	absBaseDir = filepath.Clean(absBaseDir)

	root, err := os.OpenRoot(absBaseDir)
	if err != nil {
		return "", fmt.Errorf("open report root %q: %w", absBaseDir, err)
	}
	defer root.Close()

	info, err := root.Lstat(reviewReportsSubdir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("stat %s: %w", reviewReportsSubdir, err)
		}
		if mkErr := root.Mkdir(reviewReportsSubdir, 0o755); mkErr != nil {
			if !errors.Is(mkErr, os.ErrExist) {
				return "", fmt.Errorf("mkdir %s: %w", reviewReportsSubdir, mkErr)
			}
			info, err = root.Lstat(reviewReportsSubdir)
			if err != nil {
				return "", fmt.Errorf("stat %s after mkdir: %w", reviewReportsSubdir, err)
			}
		}
	}
	if info != nil {
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return "", fmt.Errorf("refusing to write report: %s is a symlink or reparse point", reviewReportsSubdir)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("refusing to write report: %s exists and is not a directory", reviewReportsSubdir)
		}
	}

	ts := now.Local().Format(reportTimestampPattern)
	for attempt := 1; attempt <= maxCollisionAttempts; attempt++ {
		name := fmt.Sprintf("%s-%s.md", stem, ts)
		if attempt > 1 {
			name = fmt.Sprintf("%s-%s-%d.md", stem, ts, attempt)
		}
		relPath := reviewReportsSubdir + "/" + name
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
		return filepath.Join(absBaseDir, reviewReportsSubdir, name), nil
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
