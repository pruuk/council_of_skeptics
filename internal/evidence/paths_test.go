package evidence

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestResolveRepoRelativePath verifies mode-free repo-relative path resolution.
// Runs serially (no t.Parallel) because it mutates process CWD.
func TestResolveRepoRelativePath(t *testing.T) {
	base := t.TempDir()
	repoDir := filepath.Join(base, "worktree")
	cwdDir := filepath.Join(base, "cwd")
	if err := os.MkdirAll(filepath.Join(repoDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cwdDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}

	write := func(p, content string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// File only in repo
	write(filepath.Join(repoDir, "docs", "repo-only.md"), "REPO_ONLY")
	// File in BOTH repo and CWD (collision: repo must win)
	write(filepath.Join(repoDir, "docs", "shared.md"), "FROM_REPO")
	write(filepath.Join(cwdDir, "docs", "shared.md"), "FROM_CWD")
	// File only in CWD (fallback)
	write(filepath.Join(cwdDir, "docs", "cwd-only.md"), "CWD_ONLY")
	// Absolute file
	absFile := filepath.Join(base, "abs.md")
	write(absFile, "ABS")

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(cwdDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	tests := []struct {
		name             string
		repoRoot         string
		rawPath          string
		wantResolved     string
		wantCWDFallback  bool
		windowsOnly      bool
	}{
		{
			name:            "empty_raw_path",
			repoRoot:        repoDir,
			rawPath:         "",
			wantResolved:    "",
			wantCWDFallback: false,
		},
		{
			name:            "empty_repo_root",
			repoRoot:        "",
			rawPath:         filepath.Join("docs", "shared.md"),
			wantResolved:    filepath.Join("docs", "shared.md"),
			wantCWDFallback: false,
		},
		{
			name:            "absolute_path_unchanged",
			repoRoot:        repoDir,
			rawPath:         absFile,
			wantResolved:    absFile,
			wantCWDFallback: false,
		},
		{
			name:            "repo_only_hit",
			repoRoot:        repoDir,
			rawPath:         filepath.Join("docs", "repo-only.md"),
			wantResolved:    filepath.Join(repoDir, "docs", "repo-only.md"),
			wantCWDFallback: false,
		},
		{
			name:            "cwd_vs_repo_collision_repo_wins",
			repoRoot:        repoDir,
			rawPath:         filepath.Join("docs", "shared.md"),
			wantResolved:    filepath.Join(repoDir, "docs", "shared.md"),
			wantCWDFallback: false,
		},
		{
			name:            "cwd_fallback_when_missing_in_repo",
			repoRoot:        repoDir,
			rawPath:         filepath.Join("docs", "cwd-only.md"),
			wantResolved:    filepath.Join("docs", "cwd-only.md"),
			wantCWDFallback: true,
		},
		{
			name:            "missing_in_both_returns_repo_joined",
			repoRoot:        repoDir,
			rawPath:         filepath.Join("docs", "missing.md"),
			wantResolved:    filepath.Join(repoDir, "docs", "missing.md"),
			wantCWDFallback: false,
		},
		{
			name:            "leading_slash_non_relative",
			repoRoot:        repoDir,
			rawPath:         "/a.md",
			wantResolved:    "/a.md",
			wantCWDFallback: false,
		},
		{
			name:            "leading_backslash_windows_rooted_non_relative",
			repoRoot:        repoDir,
			rawPath:         `\a.md`,
			wantResolved:    `\a.md`,
			wantCWDFallback: false,
		},
		{
			name:            "windows_drive_relative_non_relative",
			repoRoot:        repoDir,
			rawPath:         `C:a.md`,
			wantResolved:    `C:a.md`,
			wantCWDFallback: false,
			windowsOnly:     true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.windowsOnly && runtime.GOOS != "windows" {
				t.Skip("Windows drive-relative path check")
			}
			got, usedFallback := ResolveRepoRelativePath(tc.repoRoot, tc.rawPath)
			if got != tc.wantResolved || usedFallback != tc.wantCWDFallback {
				t.Fatalf("ResolveRepoRelativePath(%q, %q) = (%q, %v), want (%q, %v)",
					tc.repoRoot, tc.rawPath, got, usedFallback, tc.wantResolved, tc.wantCWDFallback)
			}
		})
	}
}

func TestFormatCWDFallbackWarningSanitizesSingleLine(t *testing.T) {
	w := FormatCWDFallbackWarning("targets[0]", "docs/foo\n## Fake.md", "/tmp/repo\r\nbar")
	if strings.ContainsAny(w, "\r\n") {
		t.Fatalf("warning must be single-line, got %q", w)
	}
	if !strings.Contains(w, "targets[0]") || !strings.Contains(w, "fell back to current working directory") {
		t.Fatalf("unexpected warning format: %q", w)
	}
}
