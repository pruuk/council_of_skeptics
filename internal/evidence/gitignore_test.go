package evidence

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestValidateExcludeGlobs(t *testing.T) {
	t.Run("valid_and_normalized", func(t *testing.T) {
		got, err := ValidateExcludeGlobs([]string{
			"fixtures/*.json",
			"*.snap.json",
			"fixtures/",
			"**/generated/*.go",
			"fixtures/*.json", // duplicate must be deduped preserving order
		})
		if err != nil {
			t.Fatalf("ValidateExcludeGlobs unexpected error: %v", err)
		}
		want := []string{
			"fixtures/*.json",
			"*.snap.json",
			"fixtures/**",
			"**/generated/*.go",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ValidateExcludeGlobs = %#v, want %#v", got, want)
		}
	})

	t.Run("merge_dedupes_and_enforces_post_merge_cap", func(t *testing.T) {
		cfgGlobs := []string{"fixtures/", "*.snap.json"}
		callGlobs := []string{"fixtures/**", "dist/*.js"}
		merged, err := MergeExcludeGlobs(cfgGlobs, callGlobs)
		if err != nil {
			t.Fatalf("MergeExcludeGlobs unexpected error: %v", err)
		}
		want := []string{"fixtures/**", "*.snap.json", "dist/*.js"}
		if !reflect.DeepEqual(merged, want) {
			t.Fatalf("MergeExcludeGlobs = %#v, want %#v", merged, want)
		}

		// 64 unique globs passes; 65 unique globs fails.
		var sixtyFour []string
		for i := 0; i < 64; i++ {
			sixtyFour = append(sixtyFour, fmt.Sprintf("dir%d/*.json", i))
		}
		if _, err := ValidateExcludeGlobs(sixtyFour); err != nil {
			t.Fatalf("expected 64 globs to pass, got %v", err)
		}
		if _, err := MergeExcludeGlobs(sixtyFour[:40], sixtyFour[40:]); err != nil {
			t.Fatalf("expected 40+24=64 merged globs to pass, got %v", err)
		}
		sixtyFive := append(append([]string(nil), sixtyFour...), "extra/*.json")
		if _, err := ValidateExcludeGlobs(sixtyFive); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for 65 globs, got %v", err)
		}
		if _, err := MergeExcludeGlobs(sixtyFour[:40], sixtyFive[40:]); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for 65 merged globs, got %v", err)
		}
	})

	t.Run("git_pathspec_conversion", func(t *testing.T) {
		got := excludeGlobsToGitPathspecs([]string{"*.snap.json", "fixtures/*.json", "fixtures/**"})
		want := []string{
			":(exclude,glob)**/*.snap.json",
			":(exclude,glob)fixtures/*.json",
			":(exclude,glob)fixtures/**",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("excludeGlobsToGitPathspecs = %#v, want %#v", got, want)
		}
	})

	invalidCases := []struct {
		name string
		glob string
	}{
		{"empty", ""},
		{"whitespace_only", "   \t  "},
		{"nul_byte", "fixtures/\x00.json"},
		{"newline_control", "fixtures/\n*.json"},
		{"cr_control", "fixtures/\r*.json"},
		{"del_control", "fixtures/\x7f.json"},
		{"leading_dash", "--output=/tmp/pwn"},
		{"leading_single_dash", "-f"},
		{"leading_colon_pathspec_magic", ":(top)*.go"},
		{"leading_slash", "/etc/passwd"},
		{"traversal_leading", "../secret/*.json"},
		{"traversal_middle", "fixtures/../secret.json"},
		{"traversal_bare", ".."},
		{"dot_prefix", "./fixtures/*.json"},
		{"dot_slash", "./"},
		{"dot_interior", "a/./b.json"},
		{"empty_interior_segment", "fixtures//*.json"},
		{"double_trailing_slash", "fixtures//"},
		{"windows_backslash", `fixtures\*.json`},
		{"brace_alternation", "*.{json,snap}"},
		{"open_brace", "fixtures/{a"},
		{"close_brace", "fixtures/a}"},
		{"too_long_257_bytes", strings.Repeat("a", 257)},
		{"invalid_doublestar_unclosed_bracket", "fixtures/[unclosed"},
	}

	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			_, err := ValidateExcludeGlobs([]string{tc.glob})
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("ValidateExcludeGlobs(%q): got err = %v, want ErrValidation", tc.glob, err)
			}
		})
	}
}

func runGitForExcludeTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func writeRepoFileForExcludeTest(t *testing.T, repo, rel, content string) string {
	t.Helper()
	full := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(full), err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	return full
}

func TestGitDiff_ExcludeGlobsAndEmptyDiffWarning(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}

	t.Run("fixture_overflow_prevented_by_exclude_globs_variants", func(t *testing.T) {
		repo := t.TempDir()
		runGitForExcludeTest(t, repo, "init")
		writeRepoFileForExcludeTest(t, repo, "app.go", "package app\n\nfunc Hello() string { return \"v1\" }\n")
		writeRepoFileForExcludeTest(t, repo, "fixtures/big.json", "{}\n")
		runGitForExcludeTest(t, repo, "add", ".")
		runGitForExcludeTest(t, repo, "commit", "-m", "initial")

		// Modify app.go (small) and fixtures/big.json (> 4 MiB diff).
		writeRepoFileForExcludeTest(t, repo, "app.go", "package app\n\nfunc Hello() string { return \"v2\" }\n")
		bigLine := strings.Repeat("x", 1024) + "\n"
		bigContent := strings.Repeat(bigLine, 4200) // ~4.2 MiB > 4 MiB DefaultMaxDiffBytes
		writeRepoFileForExcludeTest(t, repo, "fixtures/big.json", bigContent)

		// Without ExtraExcludeGlobs, default 4 MiB diff cap fails.
		_, err := Stage(context.Background(), StageRequest{
			Mode:     ModeCAR,
			RepoRoot: repo,
			DiffSpec: "working",
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation (>4 MiB diff overflow) without exclude_globs, got %v", err)
		}

		// With each valid glob form, staging succeeds, diff contains app.go only,
		// fixtures/big.json is excluded from repo staging, and manifest.Warnings notes active exclusions.
		for _, glob := range []string{"fixtures/*.json", "*.json", "fixtures/"} {
			t.Run("glob="+glob, func(t *testing.T) {
				ws, err := Stage(context.Background(), StageRequest{
					Mode:              ModeCAR,
					RepoRoot:          repo,
					DiffSpec:          "working",
					ExtraExcludeGlobs: []string{glob},
				})
				if err != nil {
					t.Fatalf("Stage(%q) unexpected error: %v", glob, err)
				}
				defer ws.Close()

				diffData, err := os.ReadFile(filepath.Join(ws.Dir, "diff", "changes.patch"))
				if err != nil {
					t.Fatalf("read staged diff: %v", err)
				}
				if !strings.Contains(string(diffData), "app.go") {
					t.Fatalf("expected app.go in staged diff, got:\n%s", string(diffData))
				}
				if strings.Contains(string(diffData), "fixtures/big.json") {
					t.Fatalf("excluded fixtures/big.json leaked into staged diff")
				}

				for _, sf := range ws.Manifest.StagedFiles {
					if sf.RelPath == "repo/fixtures/big.json" {
						t.Fatalf("excluded fixtures/big.json leaked into CAR repo staging")
					}
				}

				foundActiveWarn := false
				for _, w := range ws.Manifest.Warnings {
					if strings.Contains(w, "exclude_globs") {
						foundActiveWarn = true
						break
					}
				}
				if !foundActiveWarn {
					t.Fatalf("expected manifest.Warnings to note active diff exclusions, got %v", ws.Manifest.Warnings)
				}
			})
		}
	})

	t.Run("exclude_globs_hiding_all_modified_files_fails_closed_diff_only_and_warns_with_target", func(t *testing.T) {
		repo := t.TempDir()
		runGitForExcludeTest(t, repo, "init")
		appPath := writeRepoFileForExcludeTest(t, repo, "app.go", "package app\n")
		writeRepoFileForExcludeTest(t, repo, "fixtures/only.json", "{\"v\":1}\n")
		runGitForExcludeTest(t, repo, "add", ".")
		runGitForExcludeTest(t, repo, "commit", "-m", "initial")

		// Modify ONLY fixtures/only.json.
		writeRepoFileForExcludeTest(t, repo, "fixtures/only.json", "{\"v\":2}\n")

		// diffOnly == true must fail closed with ErrValidation mentioning exclude_globs.
		wsFail, err := Stage(context.Background(), StageRequest{
			Mode:              ModeCAR,
			RepoRoot:          repo,
			DiffSpec:          "working",
			ExtraExcludeGlobs: []string{"fixtures/*.json"},
		})
		if wsFail != nil {
			_ = wsFail.Close()
		}
		if !errors.Is(err, secerr.ErrValidation) || !strings.Contains(err.Error(), "exclude_globs") {
			t.Fatalf("expected ErrValidation mentioning exclude_globs for diffOnly, got %v", err)
		}

		// With an explicit target (!diffOnly), Stage succeeds with an empty-diff warning and ExcludedItem.
		ws, err := Stage(context.Background(), StageRequest{
			Mode:              ModeCAR,
			RepoRoot:          repo,
			DiffSpec:          "working",
			Targets:           []string{appPath},
			ExtraExcludeGlobs: []string{"fixtures/*.json"},
		})
		if err != nil {
			t.Fatalf("expected Stage with explicit target to succeed with empty-diff warning, got %v", err)
		}
		defer ws.Close()

		foundEmptyWarn := false
		for _, w := range ws.Manifest.Warnings {
			lower := strings.ToLower(w)
			if strings.Contains(lower, "empty") && strings.Contains(lower, "exclude") {
				foundEmptyWarn = true
				break
			}
		}
		if !foundEmptyWarn {
			t.Fatalf("expected explicit empty-diff warning in manifest.Warnings, got %v", ws.Manifest.Warnings)
		}
		foundExcluded := false
		for _, ex := range ws.Manifest.Excluded {
			if ex.Path == "diff/changes.patch" && strings.Contains(ex.Reason, "exclude_globs") {
				foundExcluded = true
				break
			}
		}
		if !foundExcluded {
			t.Fatalf("expected diff/changes.patch ExcludedItem mentioning exclude_globs, got %+v", ws.Manifest.Excluded)
		}
	})

	t.Run("non_goal_5_explicit_targets_and_rules_never_excluded", func(t *testing.T) {
		repo := t.TempDir()
		runGitForExcludeTest(t, repo, "init")
		targetPath := writeRepoFileForExcludeTest(t, repo, "fixtures/case.json", "{\"case\":\"explicit\"}\n")
		rulePath := writeRepoFileForExcludeTest(t, repo, "docs/plan.md", "# Plan\nRule content.\n")
		writeRepoFileForExcludeTest(t, repo, "fixtures/other.json", "{\"case\":\"other\"}\n")
		writeRepoFileForExcludeTest(t, repo, "docs/other.md", "# Other\n")
		runGitForExcludeTest(t, repo, "add", ".")
		runGitForExcludeTest(t, repo, "commit", "-m", "initial")

		ws, err := Stage(context.Background(), StageRequest{
			Mode:              ModeCAR,
			RepoRoot:          repo,
			Targets:           []string{targetPath},
			Rules:             []string{rulePath},
			ExtraExcludeGlobs: []string{"fixtures/*.json", "docs/*.md"},
		})
		if err != nil {
			t.Fatalf("Stage failed: %v", err)
		}
		defer ws.Close()

		var sawTarget, sawRule bool
		for _, sf := range ws.Manifest.StagedFiles {
			if sf.Role == RoleTarget && strings.HasSuffix(sf.RelPath, "case.json") {
				sawTarget = true
			}
			if sf.Role == RoleRules && strings.HasSuffix(sf.RelPath, "plan.md") {
				sawRule = true
			}
			if sf.RelPath == "repo/fixtures/other.json" || sf.RelPath == "repo/docs/other.md" {
				t.Fatalf("excluded repo file %q should not be staged", sf.RelPath)
			}
		}
		if !sawTarget {
			t.Fatalf("explicit target fixtures/case.json must still be staged in targets/ despite exclude_globs")
		}
		if !sawRule {
			t.Fatalf("explicit rule docs/plan.md must still be staged in rules/ despite exclude_globs")
		}
	})

	t.Run("mode_bar_rejects_non_empty_extra_exclude_globs", func(t *testing.T) {
		dir := t.TempDir()
		specPath := writeRepoFileForExcludeTest(t, dir, "spec.md", "# Spec\n")
		_, err := Stage(context.Background(), StageRequest{
			Mode:              ModeBAR,
			Targets:           []string{specPath},
			ExtraExcludeGlobs: []string{"*.json"},
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for ExtraExcludeGlobs in ModeBAR, got %v", err)
		}
	})
}
