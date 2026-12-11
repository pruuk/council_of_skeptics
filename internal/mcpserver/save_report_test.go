package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

func mustParseRoots(t *testing.T, roots ...string) *RootAllowlist {
	t.Helper()
	al, err := ParseRoots(roots)
	if err != nil {
		t.Fatalf("ParseRoots(%v): %v", roots, err)
	}
	return al
}

func TestReportDir_DefaultUnchanged(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fixedTime := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	expectedTS := fixedTime.Local().Format(reportTimestampPattern)

	p, err := saveReviewReportAt("", []string{target}, "", "", "# Report\n", fixedTime)
	if err != nil {
		t.Fatalf("saveReviewReportAt default failed: %v", err)
	}
	want := filepath.Join(dir, reviewReportsSubdir, "spec-"+expectedTS+".md")
	if p != want {
		t.Fatalf("saved path = %q, want %q", p, want)
	}
}

func TestReportDir_AbsoluteAndRelativeOverride(t *testing.T) {
	completedAt := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	wantCompletedLine := "- **Completed At:** `2026-12-10T18:00:00Z`"

	newBackend := func() *fakeBackend {
		return &fakeBackend{
			reviewFn: func(_ context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
				return service.ReviewOutput{
					Result: review.Result{
						Mode:        evidence.ModeBAR,
						Provider:    "mock",
						Duration:    2 * time.Second,
						CompletedAt: completedAt,
					},
				}, nil
			},
		}
	}

	rootDir := t.TempDir()
	repoDir := filepath.Join(rootDir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(repoDir, "plan.md")
	if err := os.WriteFile(target, []byte("# Plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	absOverride := filepath.Join(rootDir, "custom-reports")
	if err := os.MkdirAll(absOverride, 0o755); err != nil {
		t.Fatal(err)
	}
	relOverride := filepath.Join("docs", "reviews")
	if err := os.MkdirAll(filepath.Join(repoDir, relOverride), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		tool      string
		repo      string
		reportDir string
		wantDir   string
	}{
		{
			name:      "absolute_async_start_review",
			tool:      "skeptics_start_review",
			reportDir: absOverride,
			wantDir:   absOverride,
		},
		{
			name:      "absolute_sync_review",
			tool:      "skeptics_review",
			reportDir: absOverride,
			wantDir:   absOverride,
		},
		{
			name:      "relative_with_repo_async_start_review",
			tool:      "skeptics_start_review",
			repo:      repoDir,
			reportDir: relOverride,
			wantDir:   filepath.Join(repoDir, relOverride),
		},
		{
			name:      "relative_with_repo_sync_review",
			tool:      "skeptics_review",
			repo:      repoDir,
			reportDir: relOverride,
			wantDir:   filepath.Join(repoDir, relOverride),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := startInMemoryTestServer(t, Config{
				Roots:       []string{rootDir},
				SaveReports: true,
			}, newBackend())

			args := map[string]any{
				"targets":    []string{target},
				"mode":       "bar",
				"report_dir": tc.reportDir,
			}
			if tc.repo != "" {
				args["repo"] = tc.repo
			}

			var returnedMD string
			if tc.tool == "skeptics_start_review" {
				started := mustStartAsyncReview(t, env.clientSession, args)
				res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
					Name: "skeptics_get_review",
					Arguments: map[string]any{
						"job_id":       started.JobID,
						"wait_seconds": 5,
					},
				})
				if err != nil || res.IsError {
					t.Fatalf("skeptics_get_review failed: err=%v res=%+v", err, res)
				}
				returnedMD = firstText(t, res)
			} else {
				res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
					Name:      "skeptics_review",
					Arguments: args,
				})
				if err != nil || res.IsError {
					t.Fatalf("skeptics_review failed: err=%v res=%+v", err, res)
				}
				returnedMD = firstText(t, res)
			}

			if !strings.HasPrefix(returnedMD, "> Saved report: `") {
				t.Fatalf("expected Saved report banner, got: %s", returnedMD)
			}
			firstLine := strings.SplitN(returnedMD, "\n", 2)[0]
			savedPath := strings.TrimSuffix(strings.TrimPrefix(firstLine, "> Saved report: `"), "`")

			canonWantDir, err := evidence.CanonicalizePath(tc.wantDir)
			if err != nil {
				t.Fatal(err)
			}
			canonSavedDir, err := evidence.CanonicalizePath(filepath.Dir(savedPath))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.EqualFold(canonSavedDir, canonWantDir) {
				t.Fatalf("saved dir = %q, want %q (must save directly inside report_dir with no nested skeptics-reviews/)", canonSavedDir, canonWantDir)
			}
			if _, err := os.Stat(filepath.Join(tc.wantDir, reviewReportsSubdir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected nested %s directory inside report_dir", reviewReportsSubdir)
			}

			diskBytes, err := os.ReadFile(savedPath)
			if err != nil {
				t.Fatalf("read saved report %q: %v", savedPath, err)
			}
			diskContent := string(diskBytes)
			if !strings.Contains(diskContent, wantCompletedLine) {
				t.Fatalf("saved report missing %q:\n%s", wantCompletedLine, diskContent)
			}
		})
	}
}

func TestReportDir_CreateSingleChildAndConcurrentMkdir(t *testing.T) {
	fixedTime := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)

	t.Run("nonexistent_single_child_created", func(t *testing.T) {
		rootDir := t.TempDir()
		parentDir := filepath.Join(rootDir, "docs")
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(rootDir, "spec.md")
		if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		newDir := filepath.Join(parentDir, "reviews")

		matchedRoot, relDir, err := resolveAndValidateReportDir(newDir, "", mustParseRoots(t, rootDir), true)
		if err != nil {
			t.Fatalf("resolveAndValidateReportDir failed: %v", err)
		}
		saved, err := saveReviewReportAt("", []string{target}, matchedRoot, relDir, "# Report\n", fixedTime)
		if err != nil {
			t.Fatalf("saveReviewReportAt failed: %v", err)
		}
		if _, err := os.Stat(saved); err != nil {
			t.Fatalf("expected saved file at %q: %v", saved, err)
		}
	})

	t.Run("pre_created_after_validate_tolerates_os_ErrExist", func(t *testing.T) {
		rootDir := t.TempDir()
		parentDir := filepath.Join(rootDir, "docs")
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(rootDir, "spec.md")
		if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		newDir := filepath.Join(parentDir, "reviews")

		// Validate while newDir does not exist yet.
		matchedRoot, relDir, err := resolveAndValidateReportDir(newDir, "", mustParseRoots(t, rootDir), true)
		if err != nil {
			t.Fatalf("resolveAndValidateReportDir failed: %v", err)
		}

		// Simulate a concurrent writer creating newDir between validate and Mkdir:
		// ensureReportDir(root, relDir, false) must tolerate os.ErrExist and re-validate.
		if err := os.Mkdir(newDir, 0o755); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(matchedRoot)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if err := ensureReportDir(root, relDir, false); err != nil {
			t.Fatalf("ensureReportDir(leafExists=false) on pre-created dir failed: %v", err)
		}

		// End-to-end saveReviewReportAt also succeeds cleanly.
		saved, err := saveReviewReportAt("", []string{target}, matchedRoot, relDir, "# PreCreated\n", fixedTime)
		if err != nil {
			t.Fatalf("saveReviewReportAt failed after pre-creation: %v", err)
		}
		if _, err := os.Stat(saved); err != nil {
			t.Fatalf("expected saved file at %q: %v", saved, err)
		}
	})

	t.Run("concurrent_two_goroutines_same_new_report_dir", func(t *testing.T) {
		rootDir := t.TempDir()
		parentDir := filepath.Join(rootDir, "docs")
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f1 := filepath.Join(rootDir, "alpha.md")
		f2 := filepath.Join(rootDir, "beta.md")
		if err := os.WriteFile(f1, []byte("# Alpha\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f2, []byte("# Beta\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Run multiple rounds with a tight start barrier so both goroutines race Mkdir.
		for round := 0; round < 10; round++ {
			newDir := filepath.Join(parentDir, "race-"+string(rune('a'+round)))
			matchedRoot, relDir, err := resolveAndValidateReportDir(newDir, "", mustParseRoots(t, rootDir), true)
			if err != nil {
				t.Fatalf("round %d resolveAndValidateReportDir failed: %v", round, err)
			}

			start := make(chan struct{})
			var wg sync.WaitGroup
			paths := make([]string, 2)
			errs := make([]error, 2)
			targets := []string{f1, f2}

			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-start
					paths[idx], errs[idx] = saveReviewReportAt("", []string{targets[idx]}, matchedRoot, relDir, "# Concurrent\n", fixedTime)
				}(i)
			}
			close(start)
			wg.Wait()

			for i := 0; i < 2; i++ {
				if errs[i] != nil {
					t.Fatalf("round %d goroutine %d failed: %v", round, i, errs[i])
				}
				if _, err := os.Stat(paths[i]); err != nil {
					t.Fatalf("round %d goroutine %d missing file %q: %v", round, i, paths[i], err)
				}
			}
			if paths[0] == paths[1] {
				t.Fatalf("round %d expected distinct report paths, both got %q", round, paths[0])
			}
		}
	})
}

func TestReportDir_WriteTimeTOCTOUSymlinkSwap(t *testing.T) {
	fixedTime := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)

	t.Run("intermediate_segment_swapped_for_in_root_link", func(t *testing.T) {
		rootDir := t.TempDir()
		realDocs := filepath.Join(rootDir, "docs")
		reviewsDir := filepath.Join(realDocs, "plans", "reviews")
		if err := os.MkdirAll(reviewsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		inRootAlt := filepath.Join(rootDir, "alt-docs")
		if err := os.MkdirAll(filepath.Join(inRootAlt, "plans", "reviews"), 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(rootDir, "spec.md")
		if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Prepare-time validation succeeds on real dirs.
		matchedRoot, relDir, err := resolveAndValidateReportDir(reviewsDir, "", mustParseRoots(t, rootDir), true)
		if err != nil {
			t.Fatalf("prepare-time validate failed: %v", err)
		}

		// TOCTOU swap: replace intermediate segment "docs" with an in-root symlink/junction.
		if err := os.RemoveAll(realDocs); err != nil {
			t.Fatal(err)
		}
		makeDirLink(t, inRootAlt, realDocs)

		saved, err := saveReviewReportAt("", []string{target}, matchedRoot, relDir, "# Report\n", fixedTime)
		if err == nil {
			t.Fatalf("expected intermediate-segment TOCTOU symlink swap to be rejected, but saved to %q", saved)
		}
		if !strings.Contains(err.Error(), "symlink or reparse point") || !strings.Contains(err.Error(), `"docs"`) {
			t.Fatalf("expected per-segment symlink/reparse rejection on \"docs\", got: %v", err)
		}
		entries, err := os.ReadDir(filepath.Join(inRootAlt, "plans", "reviews"))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("intermediate-segment symlink wrote %d files into alt dir", len(entries))
		}
	})

	t.Run("leaf_swapped_for_in_root_link", func(t *testing.T) {
		rootDir := t.TempDir()
		reviewsDir := filepath.Join(rootDir, "docs", "plans", "reviews")
		if err := os.MkdirAll(reviewsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		inRootAlt := filepath.Join(rootDir, "alt-reviews")
		if err := os.MkdirAll(inRootAlt, 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(rootDir, "spec.md")
		if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		matchedRoot, relDir, err := resolveAndValidateReportDir(reviewsDir, "", mustParseRoots(t, rootDir), true)
		if err != nil {
			t.Fatalf("prepare-time validate failed: %v", err)
		}

		if err := os.RemoveAll(reviewsDir); err != nil {
			t.Fatal(err)
		}
		makeDirLink(t, inRootAlt, reviewsDir)

		if saved, err := saveReviewReportAt("", []string{target}, matchedRoot, relDir, "# Report\n", fixedTime); err == nil {
			t.Fatalf("expected leaf in-root TOCTOU symlink swap to be rejected, but saved to %q", saved)
		}
		entries, err := os.ReadDir(inRootAlt)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("leaf in-root symlink wrote %d files", len(entries))
		}
	})

	t.Run("leaf_swapped_for_escaping_link", func(t *testing.T) {
		rootDir := t.TempDir()
		outsideDir := t.TempDir()
		reviewsDir := filepath.Join(rootDir, "docs", "plans", "reviews")
		if err := os.MkdirAll(reviewsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(rootDir, "spec.md")
		if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		matchedRoot, relDir, err := resolveAndValidateReportDir(reviewsDir, "", mustParseRoots(t, rootDir), true)
		if err != nil {
			t.Fatalf("prepare-time validate failed: %v", err)
		}

		if err := os.RemoveAll(reviewsDir); err != nil {
			t.Fatal(err)
		}
		makeDirLink(t, outsideDir, reviewsDir)

		if saved, err := saveReviewReportAt("", []string{target}, matchedRoot, relDir, "# Report\n", fixedTime); err == nil {
			t.Fatalf("expected leaf escaping TOCTOU symlink swap to be rejected, but saved to %q", saved)
		}
		entries, err := os.ReadDir(outsideDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("leaf escaping symlink wrote %d files into outside dir", len(entries))
		}
	})
}

func TestReportDir_WriteTimeFailureBestEffortAsyncJob(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	reviewsDir := filepath.Join(rootDir, "docs", "reviews")
	if err := os.MkdirAll(reviewsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(rootDir, "spec.md")
	if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	fb := &fakeBackend{
		reviewFn: func(_ context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			close(entered)
			<-release
			return service.ReviewOutput{
				Result: review.Result{
					Mode:     evidence.ModeBAR,
					Provider: "mock",
				},
			}, nil
		},
	}

	var stderr bytes.Buffer
	srv, err := NewServer(Config{
		Roots:       []string{rootDir},
		SaveReports: true,
	}, fb, &stderr)
	if err != nil {
		t.Fatal(err)
	}

	startRes, _, err := srv.handleStartReview(context.Background(), nil, reviewInput{
		Targets:   []string{target},
		Mode:      "bar",
		ReportDir: reviewsDir,
	})
	if err != nil || startRes.IsError {
		t.Fatalf("handleStartReview failed: err=%v res=%+v", err, startRes)
	}
	var started startReviewResponse
	if err := json.Unmarshal([]byte(firstText(t, startRes)), &started); err != nil {
		t.Fatal(err)
	}

	<-entered
	// Swap reviewsDir for an escaping junction while review is in flight!
	if err := os.RemoveAll(reviewsDir); err != nil {
		t.Fatal(err)
	}
	makeDirLink(t, outsideDir, reviewsDir)
	close(release)

	waitSec := 5
	getRes, _, err := srv.handleGetReview(context.Background(), nil, getReviewInput{
		JobID:       started.JobID,
		WaitSeconds: &waitSec,
	})
	if err != nil || getRes.IsError {
		t.Fatalf("async review should still complete on write-time save failure: err=%v res=%+v", err, getRes)
	}
	md := firstText(t, getRes)
	if !strings.Contains(md, "# Skeptics' Council Review Report") {
		t.Fatalf("expected full Markdown report, got: %s", md)
	}
	if strings.Contains(md, "> Saved report:") {
		t.Fatalf("must not prepend Saved report banner when save failed: %s", md)
	}
	if !strings.Contains(stderr.String(), "warning: failed to auto-save review report") {
		t.Fatalf("expected warning on stderr, got: %q", stderr.String())
	}
	entries, err := os.ReadDir(outsideDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("escaping link wrote %d files into outside dir", len(entries))
	}
}

func TestReportDir_PrepareTimeNegativeValidation(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	repoDir := filepath.Join(rootDir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	inRootTarget := filepath.Join(rootDir, "real-target")
	if err := os.MkdirAll(filepath.Join(inRootTarget, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Prepare-time in-root symlink/junction leaf.
	inRootLink := filepath.Join(rootDir, "in-root-link")
	makeDirLink(t, inRootTarget, inRootLink)

	// Prepare-time escaping symlink/junction leaf.
	escapingLink := filepath.Join(rootDir, "escaping-link")
	makeDirLink(t, outsideDir, escapingLink)

	// Prepare-time intermediate-segment symlink/junction.
	interLink := filepath.Join(rootDir, "inter-link")
	makeDirLink(t, inRootTarget, interLink)
	interChild := filepath.Join(interLink, "nested")

	// Existing regular file.
	regFile := filepath.Join(rootDir, "not-a-dir.txt")
	if err := os.WriteFile(regFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name        string
		rawDir      string
		repo        string
		saveReports bool
		wantErr     error
	}{
		{
			name:        "save_reports_disabled",
			rawDir:      filepath.Join(rootDir, "out"),
			saveReports: false,
			wantErr:     secerr.ErrValidation,
		},
		{
			name:        "relative_without_repo",
			rawDir:      "docs/reviews",
			repo:        "",
			saveReports: true,
			wantErr:     secerr.ErrValidation,
		},
		{
			name:        "relative_escape_with_repo",
			rawDir:      filepath.Join("..", "..", "escaped"),
			repo:        repoDir,
			saveReports: true,
			wantErr:     secerr.ErrTrustBoundary,
		},
		{
			name:        "out_of_root_absolute",
			rawDir:      outsideDir,
			saveReports: true,
			wantErr:     secerr.ErrTrustBoundary,
		},
		{
			name:        "prepare_time_in_root_link",
			rawDir:      inRootLink,
			saveReports: true,
			wantErr:     secerr.ErrValidation,
		},
		{
			name:        "prepare_time_escaping_link",
			rawDir:      escapingLink,
			saveReports: true,
			wantErr:     secerr.ErrValidation,
		},
		{
			name:        "prepare_time_intermediate_segment_link",
			rawDir:      interChild,
			saveReports: true,
			wantErr:     secerr.ErrValidation,
		},
		{
			name:        "existing_regular_file",
			rawDir:      regFile,
			saveReports: true,
			wantErr:     secerr.ErrValidation,
		},
		{
			name:        "missing_grandparent",
			rawDir:      filepath.Join(rootDir, "a", "b", "c"),
			saveReports: true,
			wantErr:     secerr.ErrValidation,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := resolveAndValidateReportDir(tc.rawDir, tc.repo, mustParseRoots(t, rootDir), tc.saveReports)
			if err == nil {
				t.Fatalf("expected error %v, got nil", tc.wantErr)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want errors.Is(..., %v)", err, tc.wantErr)
			}
		})
	}
}

func TestReportDir_NilAllowlistContainment(t *testing.T) {
	repoDir := t.TempDir()
	outsideDir := t.TempDir()
	relDir := filepath.Join("docs", "reviews")
	if err := os.MkdirAll(filepath.Join(repoDir, relDir), 0o755); err != nil {
		t.Fatal(err)
	}
	canonRepo, err := evidence.CanonicalizePath(repoDir)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("repo_relative_with_nil_roots_succeeds_with_canonRepo", func(t *testing.T) {
		matchedRoot, gotRel, err := resolveAndValidateReportDir(relDir, repoDir, nil, true)
		if err != nil {
			t.Fatalf("resolveAndValidateReportDir failed: %v", err)
		}
		if matchedRoot != canonRepo {
			t.Fatalf("matchedRoot = %q, want %q", matchedRoot, canonRepo)
		}
		if gotRel != "docs/reviews" {
			t.Fatalf("relDir = %q, want %q", gotRel, "docs/reviews")
		}
	})

	t.Run("absolute_outside_repo_with_nil_roots_rejected_trust_boundary", func(t *testing.T) {
		_, _, err := resolveAndValidateReportDir(outsideDir, repoDir, nil, true)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("error = %v, want secerr.ErrTrustBoundary", err)
		}
	})

	t.Run("empty_repo_and_nil_roots_rejects_absolute_report_dir_trust_boundary", func(t *testing.T) {
		_, _, err := resolveAndValidateReportDir(outsideDir, "", nil, true)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("error = %v, want secerr.ErrTrustBoundary", err)
		}
	})
}
