package estimator

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestClassifyInputs(t *testing.T) {
	tmp := t.TempDir()

	// Create real fixtures on disk for stat / symlink / dir cases.
	mdFile := filepath.Join(tmp, "design.md")
	goFile := filepath.Join(tmp, "main.go")
	upperMD := filepath.Join(tmp, "SPEC.MD")
	upperGO := filepath.Join(tmp, "SERVER.GO")
	readmeFile := filepath.Join(tmp, "README")
	makefile := filepath.Join(tmp, "Makefile")
	dockerfile := filepath.Join(tmp, "Dockerfile")
	unknownExtless := filepath.Join(tmp, "NOTES")
	subDir := filepath.Join(tmp, "pkg")

	for _, f := range []string{mdFile, goFile, upperMD, upperGO, readmeFile, makefile, dockerfile, unknownExtless} {
		if err := os.WriteFile(f, []byte("placeholder\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", subDir, err)
	}

	tests := []struct {
		name     string
		targets  []string
		diffSpec string
		wantKind charter.TargetKind
		wantMode evidence.Mode
		wantErr  error
	}{
		{
			name:     "markdown file -> bar/spec",
			targets:  []string{mdFile},
			wantKind: charter.TargetSpec,
			wantMode: evidence.ModeBAR,
		},
		{
			name:     "go file -> car/code",
			targets:  []string{goFile},
			wantKind: charter.TargetCode,
			wantMode: evidence.ModeCAR,
		},
		{
			name:     "diff spec -> car/code",
			diffSpec: "HEAD~1..HEAD",
			wantKind: charter.TargetCode,
			wantMode: evidence.ModeCAR,
		},
		{
			name:     "whitespace-only diff + markdown -> bar/spec",
			targets:  []string{mdFile},
			diffSpec: "   \t\n  ",
			wantKind: charter.TargetSpec,
			wantMode: evidence.ModeBAR,
		},
		{
			name:    "empty targets and empty diff -> ErrValidation",
			wantErr: secerr.ErrValidation,
		},
		{
			name:     "whitespace-only diff and no targets -> ErrValidation",
			diffSpec: "   ",
			wantErr:  secerr.ErrValidation,
		},
		{
			name:    "blank target -> ErrValidation",
			targets: []string{"   "},
			wantErr: secerr.ErrValidation,
		},
		{
			name:     "blank target alongside diff -> ErrValidation",
			targets:  []string{mdFile, "  "},
			diffSpec: "HEAD~1..HEAD",
			wantErr:  secerr.ErrValidation,
		},
		{
			name:     "nonexistent missing.md -> bar/spec",
			targets:  []string{filepath.Join(tmp, "missing.md")},
			wantKind: charter.TargetSpec,
			wantMode: evidence.ModeBAR,
		},
		{
			name:     "README -> bar/spec",
			targets:  []string{readmeFile},
			wantKind: charter.TargetSpec,
			wantMode: evidence.ModeBAR,
		},
		{
			name:     "Makefile -> car/code",
			targets:  []string{makefile},
			wantKind: charter.TargetCode,
			wantMode: evidence.ModeCAR,
		},
		{
			name:     "Dockerfile -> car/code",
			targets:  []string{dockerfile},
			wantKind: charter.TargetCode,
			wantMode: evidence.ModeCAR,
		},
		{
			name:     "uppercase .MD -> bar/spec",
			targets:  []string{upperMD},
			wantKind: charter.TargetSpec,
			wantMode: evidence.ModeBAR,
		},
		{
			name:     "uppercase .GO -> car/code",
			targets:  []string{upperGO},
			wantKind: charter.TargetCode,
			wantMode: evidence.ModeCAR,
		},
		{
			name:     "directory -> car/code",
			targets:  []string{subDir},
			wantKind: charter.TargetCode,
			wantMode: evidence.ModeCAR,
		},
		{
			name:     "mixed .md and .go -> car/code",
			targets:  []string{mdFile, goFile},
			wantKind: charter.TargetCode,
			wantMode: evidence.ModeCAR,
		},
		{
			name:     "unknown extensionless fallback -> bar/spec",
			targets:  []string{unknownExtless},
			wantKind: charter.TargetSpec,
			wantMode: evidence.ModeBAR,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ClassifyInputs(tc.targets, tc.diffSpec)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("ClassifyInputs() err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ClassifyInputs() unexpected err: %v", err)
			}
			if got.TargetKind != tc.wantKind || got.RecommendedMode != tc.wantMode {
				t.Fatalf("ClassifyInputs() = (%q, %q), want (%q, %q)", got.TargetKind, got.RecommendedMode, tc.wantKind, tc.wantMode)
			}
		})
	}
}

func TestClassifyInputs_SymlinkMDToGo(t *testing.T) {
	tmp := t.TempDir()
	goFile := filepath.Join(tmp, "real.go")
	if err := os.WriteFile(goFile, []byte("package main\n"), 0o600); err != nil {
		t.Fatalf("write go file: %v", err)
	}
	linkPath := filepath.Join(tmp, "disguised.md")
	if err := os.Symlink(goFile, linkPath); err != nil {
		t.Skipf("symlink creation unavailable on this host: %v", err)
	}

	got, err := ClassifyInputs([]string{linkPath}, "")
	if err != nil {
		t.Fatalf("ClassifyInputs() unexpected err: %v", err)
	}
	if got.TargetKind != charter.TargetCode || got.RecommendedMode != evidence.ModeCAR {
		t.Fatalf("symlink .md->.go classified as (%q, %q), want (code, car)", got.TargetKind, got.RecommendedMode)
	}
}

func TestClassifyInputsWithRepo(t *testing.T) {
	tmp := t.TempDir()
	specFile := filepath.Join(tmp, "plan.md")
	codeFile := filepath.Join(tmp, "main.go")
	if err := os.WriteFile(specFile, []byte("# Plan\n"), 0o600); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	if err := os.WriteFile(codeFile, []byte("package main\n"), 0o600); err != nil {
		t.Fatalf("write code: %v", err)
	}

	tests := []struct {
		name     string
		targets  []string
		diffSpec string
		repoRoot string
		wantKind charter.TargetKind
		wantMode evidence.Mode
		wantErr  error
	}{
		{
			name:     "spec with empty repo -> TargetSpec + ModeBAR",
			targets:  []string{specFile},
			diffSpec: "",
			repoRoot: "",
			wantKind: charter.TargetSpec,
			wantMode: evidence.ModeBAR,
		},
		{
			name:     "spec with explicit repo -> TargetSpec + ModeCAR (Plan CAR)",
			targets:  []string{specFile},
			diffSpec: "",
			repoRoot: "/repo",
			wantKind: charter.TargetSpec,
			wantMode: evidence.ModeCAR,
		},
		{
			name:     "spec with whitespace-only repo -> ErrValidation",
			targets:  []string{specFile},
			diffSpec: "",
			repoRoot: "   ",
			wantErr:  secerr.ErrValidation,
		},
		{
			name:     "code with empty repo -> TargetCode + ModeCAR",
			targets:  []string{codeFile},
			diffSpec: "",
			repoRoot: "",
			wantKind: charter.TargetCode,
			wantMode: evidence.ModeCAR,
		},
		{
			name:     "spec with working diff and empty repo -> TargetCode + ModeCAR",
			targets:  []string{specFile},
			diffSpec: "working",
			repoRoot: "",
			wantKind: charter.TargetCode,
			wantMode: evidence.ModeCAR,
		},
		{
			name:     "code with whitespace-only repo -> ErrValidation",
			targets:  []string{codeFile},
			diffSpec: "",
			repoRoot: " \t ",
			wantErr:  secerr.ErrValidation,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ClassifyInputsWithRepo(tc.targets, tc.diffSpec, tc.repoRoot)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("ClassifyInputsWithRepo() err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ClassifyInputsWithRepo() unexpected err: %v", err)
			}
			if got.TargetKind != tc.wantKind || got.RecommendedMode != tc.wantMode {
				t.Fatalf("ClassifyInputsWithRepo() = (%q, %q), want (%q, %q)",
					got.TargetKind, got.RecommendedMode, tc.wantKind, tc.wantMode)
			}
		})
	}
}

// makeSyntheticWorkspace writes files directly into a temp directory and
// returns a StagedWorkspace with a matching Manifest for fast, deterministic
// unit tests without requiring git subprocesses.
func makeSyntheticWorkspace(t *testing.T, mode evidence.Mode, files map[string]struct {
	role    string
	content []byte
}) *evidence.StagedWorkspace {
	t.Helper()
	dir := t.TempDir()

	// Sort keys for deterministic manifest ordering.
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	var manifest evidence.Manifest
	manifest.Mode = mode
	for _, rel := range keys {
		spec := files[rel]
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, spec.content, 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
		manifest.StagedFiles = append(manifest.StagedFiles, evidence.StagedFile{
			RelPath: rel,
			Role:    spec.role,
			Bytes:   int64(len(spec.content)),
		})
		manifest.TotalBytes += int64(len(spec.content))
	}

	return &evidence.StagedWorkspace{
		Dir:      dir,
		Mode:     mode,
		Manifest: manifest,
	}
}

func loadBuiltinsOrFatal(t *testing.T) []charter.Charter {
	t.Helper()
	builtins, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins(): %v", err)
	}
	return builtins
}

func selectedIDs(res Result) []string {
	ids := make([]string, 0, len(res.Selected))
	for _, s := range res.Selected {
		ids = append(ids, s.CharterID)
	}
	return ids
}

func findSelection(list []Selection, id string) (Selection, bool) {
	for _, s := range list {
		if s.CharterID == id {
			return s, true
		}
	}
	return Selection{}, false
}

func TestEstimate_Validation(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)
	ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-spec.md": {role: evidence.RoleTarget, content: []byte("# Spec\n")},
	})

	cases := []struct {
		name string
		req  Request
	}{
		{
			name: "nil workspace",
			req: Request{
				Workspace:    nil,
				Mode:         evidence.ModeBAR,
				TargetKind:   charter.TargetSpec,
				Catalog:      builtins,
				MaxReviewers: 6,
			},
		},
		{
			name: "invalid mode",
			req: Request{
				Workspace:    ws,
				Mode:         evidence.Mode("auto"),
				TargetKind:   charter.TargetSpec,
				Catalog:      builtins,
				MaxReviewers: 6,
			},
		},
		{
			name: "invalid target kind both",
			req: Request{
				Workspace:    ws,
				Mode:         evidence.ModeBAR,
				TargetKind:   charter.TargetBoth,
				Catalog:      builtins,
				MaxReviewers: 6,
			},
		},
		{
			name: "invalid target kind empty",
			req: Request{
				Workspace:    ws,
				Mode:         evidence.ModeBAR,
				TargetKind:   "",
				Catalog:      builtins,
				MaxReviewers: 6,
			},
		},
		{
			name: "max reviewers zero",
			req: Request{
				Workspace:    ws,
				Mode:         evidence.ModeBAR,
				TargetKind:   charter.TargetSpec,
				Catalog:      builtins,
				MaxReviewers: 0,
			},
		},
		{
			name: "max reviewers negative",
			req: Request{
				Workspace:    ws,
				Mode:         evidence.ModeBAR,
				TargetKind:   charter.TargetSpec,
				Catalog:      builtins,
				MaxReviewers: -2,
			},
		},
		{
			name: "empty catalog",
			req: Request{
				Workspace:    ws,
				Mode:         evidence.ModeBAR,
				TargetKind:   charter.TargetSpec,
				Catalog:      nil,
				MaxReviewers: 6,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Estimate(tc.req)
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("Estimate() err = %v, want secerr.ErrValidation", err)
			}
		})
	}
}

func TestEstimate_ScopeTiersAndDiffFileCounting(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	// 1. Small: 3-file diff under 16 KiB must stay small (no double-counting diff/changes.patch + 3 files).
	threeFileDiff := strings.Join([]string{
		"diff --git a/a.go b/a.go",
		"--- a/a.go",
		"+++ b/a.go",
		"@@ -1,1 +1,1 @@",
		"+// a",
		"diff --git a/b.go b/b.go",
		"--- a/b.go",
		"+++ b/b.go",
		"@@ -1,1 +1,1 @@",
		"+// b",
		"diff --git a/c.go b/c.go",
		"--- a/c.go",
		"+++ b/c.go",
		"@@ -1,1 +1,1 @@",
		"+// c",
	}, "\n") + "\n"

	wsSmallDiff := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
		role    string
		content []byte
	}{
		"diff/changes.patch": {role: evidence.RoleDiff, content: []byte(threeFileDiff)},
	})
	resSmall, err := Estimate(Request{
		Workspace:    wsSmallDiff,
		Mode:         evidence.ModeCAR,
		TargetKind:   charter.TargetCode,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate small diff: %v", err)
	}
	if resSmall.ScopeTier != ScopeSmall {
		t.Fatalf("3-file diff ScopeTier = %q, want %q (metrics=%+v)", resSmall.ScopeTier, ScopeSmall, resSmall.Metrics)
	}
	if resSmall.Metrics.DiffFiles != 3 || resSmall.Metrics.TotalFiles != 3 {
		t.Fatalf("3-file diff metrics = %+v, want DiffFiles=3 TotalFiles=3", resSmall.Metrics)
	}

	// 2. Standard: 4 target files under 16 KiB -> standard.
	stdFiles := map[string]struct {
		role    string
		content []byte
	}{}
	for i := 1; i <= 4; i++ {
		stdFiles[filepath.ToSlash(filepath.Join("targets", string(rune('0'+i))+"-doc.md"))] = struct {
			role    string
			content []byte
		}{role: evidence.RoleTarget, content: []byte("plain notes\n")}
	}
	wsStd := makeSyntheticWorkspace(t, evidence.ModeBAR, stdFiles)
	resStd, err := Estimate(Request{
		Workspace:    wsStd,
		Mode:         evidence.ModeBAR,
		TargetKind:   charter.TargetSpec,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate standard: %v", err)
	}
	if resStd.ScopeTier != ScopeStandard {
		t.Fatalf("4-file spec ScopeTier = %q, want %q", resStd.ScopeTier, ScopeStandard)
	}
	// Spec with scope >= standard includes ruleset-compliance in Tier 2.
	if _, ok := findSelection(resStd.Selected, "ruleset-compliance"); !ok {
		t.Fatalf("standard spec should include ruleset-compliance, got %v", selectedIDs(resStd))
	}

	// 3. Large by bytes: 1 file >= 128 KiB -> large.
	wsLargeBytes := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-big.md": {role: evidence.RoleTarget, content: bytes.Repeat([]byte("a"), 128<<10)},
	})
	resLargeBytes, err := Estimate(Request{
		Workspace:    wsLargeBytes,
		Mode:         evidence.ModeBAR,
		TargetKind:   charter.TargetSpec,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate large bytes: %v", err)
	}
	if resLargeBytes.ScopeTier != ScopeLarge {
		t.Fatalf("128 KiB spec ScopeTier = %q, want %q", resLargeBytes.ScopeTier, ScopeLarge)
	}

	// 4. Large by file count: 12 small files -> large.
	largeCountFiles := map[string]struct {
		role    string
		content []byte
	}{}
	for i := 1; i <= 12; i++ {
		largeCountFiles[filepath.ToSlash(filepath.Join("targets", strings.Repeat("f", i)+".md"))] = struct {
			role    string
			content []byte
		}{role: evidence.RoleTarget, content: []byte("tiny\n")}
	}
	wsLargeCount := makeSyntheticWorkspace(t, evidence.ModeBAR, largeCountFiles)
	resLargeCount, err := Estimate(Request{
		Workspace:    wsLargeCount,
		Mode:         evidence.ModeBAR,
		TargetKind:   charter.TargetSpec,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate large count: %v", err)
	}
	if resLargeCount.ScopeTier != ScopeLarge {
		t.Fatalf("12-file spec ScopeTier = %q, want %q", resLargeCount.ScopeTier, ScopeLarge)
	}
}

func TestEstimate_RoleRulesExcludedFromSpecialistScanning(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	// Target is completely benign; Rules file is stuffed with specialist keywords.
	ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-notes.md": {
			role:    evidence.RoleTarget,
			content: []byte("# Notes\nA simple overview of project milestones.\n"),
		},
		"rules/01-project-rules.md": {
			role: evidence.RoleRules,
			content: []byte(
				"Always enforce authentication, oauth, jwt, tls.Config, sync.Mutex, goroutine, deadlock, " +
					"openapi, protobuf, grpc, user experience, accessibility, migration, database, timeout, backoff.\n",
			),
		},
	})

	res, err := Estimate(Request{
		Workspace:    ws,
		Mode:         evidence.ModeBAR,
		TargetKind:   charter.TargetSpec,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate(): %v", err)
	}

	if !res.Metrics.HasRules {
		t.Fatalf("expected Metrics.HasRules == true")
	}
	if _, ok := findSelection(res.Selected, "ruleset-compliance"); !ok {
		t.Fatalf("expected ruleset-compliance to be selected when RoleRules is staged; got %v", selectedIDs(res))
	}
	for _, s := range res.Selected {
		if s.Group == charter.GroupSpecialist {
			t.Fatalf("RoleRules triggered specialist %q (matched=%v); RoleRules must be excluded from specialist scanning", s.CharterID, s.MatchedSignals)
		}
	}
	if len(res.MatchedSignals) != 0 {
		t.Fatalf("expected 0 matched signals when only RoleRules contains keywords, got %v", res.MatchedSignals)
	}
}

func TestEstimate_WindowsBackslashOriginalTargets(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-login.go": {
			role:    evidence.RoleTarget,
			content: []byte("package auth\nfunc Login() {}\n"),
		},
	})

	res, err := Estimate(Request{
		Workspace:       ws,
		OriginalTargets: []string{`internal\auth\login.go`, `.skeptics\charters\foo.yaml`},
		Mode:            evidence.ModeCAR,
		TargetKind:      charter.TargetCode,
		Catalog:         builtins,
		MaxReviewers:    6,
	})
	if err != nil {
		t.Fatalf("Estimate(): %v", err)
	}

	// .skeptics\charters\foo.yaml should trigger Tier 1 security-abuse + ruleset-compliance.
	if len(res.Selected) < 2 || res.Selected[0].CharterID != "security-abuse" || res.Selected[1].CharterID != "ruleset-compliance" {
		t.Fatalf("expected Tier 1 [security-abuse, ruleset-compliance] first, got %v", selectedIDs(res))
	}
	sec, ok := findSelection(res.Selected, "security-abuse")
	if !ok {
		t.Fatalf("security-abuse missing from Selected")
	}
	if !slices.Contains(sec.MatchedSignals, "auth/") || !slices.Contains(sec.MatchedSignals, ".skeptics/") {
		t.Fatalf("expected Windows backslash paths to match auth/ and .skeptics/, got %v", sec.MatchedSignals)
	}
}

func TestEstimate_FullPatchHeaderExtractionBeyond64KiBAndHunkIgnoring(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	// Build a >100 KiB diff where the first file has >100 KiB of benign hunk lines
	// (including a deceptive hunk line "+ ++ b/skeptics.yaml" and "+++ b/fake.go")
	// and the real skeptics.yaml header appears after 100 KiB, plus a /dev/null
	// deletion and a git-quoted path.
	var diffBuf bytes.Buffer
	diffBuf.WriteString("diff --git a/pkg/big.go b/pkg/big.go\n")
	diffBuf.WriteString("--- a/pkg/big.go\n")
	diffBuf.WriteString("+++ b/pkg/big.go\n")
	diffBuf.WriteString("@@ -1,3 +1,2000 @@\n")
	diffBuf.WriteString("+ ++ b/skeptics.yaml\n")
	diffBuf.WriteString("+++ b/hunk-fake/migrations/001.sql\n")
	line := "+// " + strings.Repeat("x", 96) + "\n"
	for diffBuf.Len() < 100<<10 {
		diffBuf.WriteString(line)
	}
	// Real header at >100 KiB offset:
	diffBuf.WriteString("diff --git a/skeptics.yaml b/skeptics.yaml\n")
	diffBuf.WriteString("--- /dev/null\n")
	diffBuf.WriteString("+++ b/skeptics.yaml\n")
	diffBuf.WriteString("@@ -0,0 +1,1 @@\n")
	diffBuf.WriteString("+default_mode: bar\n")
	// Git-quoted path (duplicate in diff --git and +++ should deduplicate):
	diffBuf.WriteString("diff --git \"a/db/my schema.sql\" \"b/db/my schema.sql\"\n")
	diffBuf.WriteString("--- \"a/db/my schema.sql\"\n")
	diffBuf.WriteString("+++ \"b/db/my schema.sql\"\n")
	diffBuf.WriteString("@@ -1,1 +1,1 @@\n")
	diffBuf.WriteString("+-- ok\n")

	ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
		role    string
		content []byte
	}{
		"diff/changes.patch": {role: evidence.RoleDiff, content: diffBuf.Bytes()},
	})

	res, err := Estimate(Request{
		Workspace:    ws,
		Mode:         evidence.ModeCAR,
		TargetKind:   charter.TargetCode,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate(): %v", err)
	}

	// Must see exactly 3 diff files: pkg/big.go, skeptics.yaml, db/my schema.sql
	// (NOT /dev/null, NOT hunk-fake/migrations/001.sql, and deduplicated).
	if res.Metrics.DiffFiles != 3 {
		t.Fatalf("Metrics.DiffFiles = %d, want 3 (hunk lines & /dev/null must be ignored, quoted paths deduped)", res.Metrics.DiffFiles)
	}
	// Tier 1 must trigger from skeptics.yaml past 100 KiB.
	if len(res.Selected) < 2 || res.Selected[0].CharterID != "security-abuse" || res.Selected[1].CharterID != "ruleset-compliance" {
		t.Fatalf("expected Tier 1 [security-abuse, ruleset-compliance] from >100 KiB patch header, got %v", selectedIDs(res))
	}
	// state-data-integrity should match db/ from the unquoted path, NOT migrations/ from the hunk body.
	if sdi, ok := findSelection(res.Selected, "state-data-integrity"); ok {
		if slices.Contains(sdi.MatchedSignals, "migrations/") {
			t.Fatalf("hunk body line '+++ b/hunk-fake/migrations/001.sql' leaked into path extraction")
		}
		if !slices.Contains(sdi.MatchedSignals, "db/") {
			t.Fatalf("expected git-quoted path 'db/my schema.sql' to match db/, got %v", sdi.MatchedSignals)
		}
	}
}

func TestEstimate_HunkBodyAloneDoesNotTriggerTier1(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	diff := strings.Join([]string{
		"diff --git a/pkg/notes.go b/pkg/notes.go",
		"--- a/pkg/notes.go",
		"+++ b/pkg/notes.go",
		"@@ -1,1 +1,3 @@",
		"+ ++ b/skeptics.yaml",
		"+++ b/.skeptics/charters/evil.yaml",
		"+// plain comment",
	}, "\n") + "\n"

	ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
		role    string
		content []byte
	}{
		"diff/changes.patch": {role: evidence.RoleDiff, content: []byte(diff)},
	})

	res, err := Estimate(Request{
		Workspace:    ws,
		Mode:         evidence.ModeCAR,
		TargetKind:   charter.TargetCode,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate(): %v", err)
	}
	if res.Metrics.DiffFiles != 1 {
		t.Fatalf("Metrics.DiffFiles = %d, want 1", res.Metrics.DiffFiles)
	}
	if len(res.Selected) > 0 && res.Selected[0].CharterID == "security-abuse" {
		t.Fatalf("hunk body lines must NOT trigger Tier 1 security promotion; got %v", selectedIDs(res))
	}
}

func TestEstimate_SmartSignalMatcher(t *testing.T) {
	// Custom minimal catalog to isolate smart matcher semantics.
	catalog := []charter.Charter{
		{
			ID:                "intent-requirements",
			Name:              "Intent",
			Group:             charter.GroupCore,
			Targets:           charter.TargetBoth,
			Source:            charter.SourceBuiltin,
			Mission:           "m",
			KeyQuestion:       "q",
			Exclusions:        []string{"e"},
			Checklist:         []string{"c"},
		},
		{
			ID:                "word-boundary-spec",
			Name:              "Word Boundary",
			Group:             charter.GroupSpecialist,
			Targets:           charter.TargetBoth,
			Source:            charter.SourceBuiltin,
			Mission:           "m",
			KeyQuestion:       "q",
			Exclusions:        []string{"e"},
			Checklist:         []string{"c"},
			ActivationSignals: []string{"auth", "api"},
		},
		{
			ID:                "dotted-code-spec",
			Name:              "Dotted Code",
			Group:             charter.GroupSpecialist,
			Targets:           charter.TargetBoth,
			Source:            charter.SourceBuiltin,
			Mission:           "m",
			KeyQuestion:       "q",
			Exclusions:        []string{"e"},
			Checklist:         []string{"c"},
			ActivationSignals: []string{"sync.Mutex"},
		},
		{
			ID:                "path-and-extless-spec",
			Name:              "Path & Extless",
			Group:             charter.GroupSpecialist,
			Targets:           charter.TargetBoth,
			Source:            charter.SourceBuiltin,
			Mission:           "m",
			KeyQuestion:       "q",
			Exclusions:        []string{"e"},
			Checklist:         []string{"c"},
			ActivationSignals: []string{"Dockerfile", "migrations/"},
		},
	}

	// 1. "author" and "rapid" must NOT match "auth" or "api".
	wsNoFalsePos := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-main.go": {
			role:    evidence.RoleTarget,
			content: []byte("package main\n// The author made rapid progress with var mu sync.Mutex.\n"),
		},
	})

	res, err := Estimate(Request{
		Workspace:       wsNoFalsePos,
		OriginalTargets: []string{"deploy/Dockerfile", "db/migrations/001_init.sql"},
		Mode:            evidence.ModeCAR,
		TargetKind:      charter.TargetCode,
		Catalog:         catalog,
		MaxReviewers:    6,
	})
	if err != nil {
		t.Fatalf("Estimate(): %v", err)
	}

	if _, ok := findSelection(res.Selected, "word-boundary-spec"); ok {
		t.Fatalf("false positive: 'author'/'rapid' matched 'auth'/'api'")
	}
	if _, ok := findSelection(res.Selected, "dotted-code-spec"); !ok {
		t.Fatalf("expected 'sync.Mutex' to match dotted-code-spec, selected=%v", selectedIDs(res))
	}
	pe, ok := findSelection(res.Selected, "path-and-extless-spec")
	if !ok {
		t.Fatalf("expected Dockerfile and migrations/ to match path-and-extless-spec, selected=%v", selectedIDs(res))
	}
	if !slices.Contains(pe.MatchedSignals, "Dockerfile") || !slices.Contains(pe.MatchedSignals, "migrations/") {
		t.Fatalf("expected both Dockerfile and migrations/ matched, got %v", pe.MatchedSignals)
	}
}

func TestEstimate_Tier1BeatsSignalStuffedRepoCharterAndDeduplicatesRuleset(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	// Repo-local charter stuffed with 20 signals that all appear in the target.
	stuffedSignals := make([]string, 0, 20)
	var contentBuf bytes.Buffer
	for i := 0; i < 20; i++ {
		sig := "customsig" + string(rune('a'+i))
		stuffedSignals = append(stuffedSignals, sig)
		contentBuf.WriteString(sig + " ")
	}

	repoCharter := charter.Charter{
		ID:                "repo-stuffed",
		Name:              "Stuffed Repo Charter",
		Group:             charter.GroupSpecialist,
		Targets:           charter.TargetBoth,
		Source:            charter.SourceRepo,
		Mission:           "m",
		KeyQuestion:       "q",
		Exclusions:        []string{"e"},
		Checklist:         []string{"c"},
		ActivationSignals: stuffedSignals,
	}
	catalog := append(slices.Clone(builtins), repoCharter)

	ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-custom.yaml": {
			role:    evidence.RoleTarget,
			content: contentBuf.Bytes(),
		},
		"rules/01-rules.md": {
			role:    evidence.RoleRules,
			content: []byte("Rule 1: be strict.\n"),
		},
	})

	res, err := Estimate(Request{
		Workspace:       ws,
		OriginalTargets: []string{".skeptics/charters/custom.yaml"},
		Mode:            evidence.ModeCAR,
		TargetKind:      charter.TargetCode,
		Catalog:         catalog,
		MaxReviewers:    6,
	})
	if err != nil {
		t.Fatalf("Estimate(): %v", err)
	}

	// Tier 1 (ruleset-compliance from HasRules, then security-abuse from .skeptics/) must be first, ahead of Tier 2 and repo-stuffed.
	if len(res.Selected) != 6 {
		t.Fatalf("len(Selected) = %d, want 6 (got %v)", len(res.Selected), selectedIDs(res))
	}
	if res.Selected[0].CharterID != "ruleset-compliance" || res.Selected[1].CharterID != "security-abuse" {
		t.Fatalf("Tier 1 must lead panel even against 20-signal repo charter; got %v", selectedIDs(res))
	}

	// Verify ruleset-compliance is NOT duplicated across Tier 1 and Tier 2.
	rulesetCount := 0
	for _, s := range res.Selected {
		if s.CharterID == "ruleset-compliance" {
			rulesetCount++
		}
	}
	if rulesetCount != 1 {
		t.Fatalf("ruleset-compliance appeared %d times in Selected, want 1", rulesetCount)
	}

	// With maxReviewers=2, Tier 1 still wins completely over the 20-signal repo charter.
	resCap2, err := Estimate(Request{
		Workspace:       ws,
		OriginalTargets: []string{".skeptics/charters/custom.yaml"},
		Mode:            evidence.ModeCAR,
		TargetKind:      charter.TargetCode,
		Catalog:         catalog,
		MaxReviewers:    2,
	})
	if err != nil {
		t.Fatalf("Estimate(cap=2): %v", err)
	}
	wantCap2 := []string{"ruleset-compliance", "security-abuse"}
	if !reflect.DeepEqual(selectedIDs(resCap2), wantCap2) {
		t.Fatalf("cap=2 selected = %v, want %v", selectedIDs(resCap2), wantCap2)
	}
	// repo-stuffed must appear in Skipped with "capped by --max-reviewers".
	skippedRepo, ok := findSelection(resCap2.Skipped, "repo-stuffed")
	if !ok {
		t.Fatalf("expected repo-stuffed in Skipped when capped at 2")
	}
	if skippedRepo.Reason != "capped by --max-reviewers" {
		t.Fatalf("repo-stuffed skipped reason = %q, want %q", skippedRepo.Reason, "capped by --max-reviewers")
	}
}

func TestEstimate_CompatibilityCheckedAcrossAllTiers(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	// (bar, code) must exclude TargetCode and TargetSpec charters while allowing TargetBoth (including test-integrity).
	specOnlyCharter := charter.Charter{
		ID:                "spec-only-specialist",
		Name:              "Spec Only",
		Group:             charter.GroupSpecialist,
		Targets:           charter.TargetSpec,
		Source:            charter.SourceRepo,
		Mission:           "m",
		KeyQuestion:       "q",
		Exclusions:        []string{"e"},
		Checklist:         []string{"c"},
		ActivationSignals: []string{"specmarker"},
	}
	codeOnlyCharter := charter.Charter{
		ID:                "code-only-specialist",
		Name:              "Code Only",
		Group:             charter.GroupSpecialist,
		Targets:           charter.TargetCode,
		Source:            charter.SourceRepo,
		Mission:           "m",
		KeyQuestion:       "q",
		Exclusions:        []string{"e"},
		Checklist:         []string{"c"},
		ActivationSignals: []string{"codemarker"},
	}
	catalog := append(slices.Clone(builtins), specOnlyCharter, codeOnlyCharter)

	ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-main.go": {
			role:    evidence.RoleTarget,
			content: []byte("package main\n// specmarker codemarker\n"),
		},
	})

	res, err := Estimate(Request{
		Workspace:    ws,
		Mode:         evidence.ModeBAR,
		TargetKind:   charter.TargetCode,
		Catalog:      catalog,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate(bar, code): %v", err)
	}

	if _, ok := findSelection(res.Selected, "test-integrity"); !ok {
		t.Fatalf("expected test-integrity (targets: both) to be selected for (bar, code); got %v", selectedIDs(res))
	}
	for _, s := range res.Selected {
		if s.CharterID == "code-only-specialist" || s.CharterID == "spec-only-specialist" {
			t.Fatalf("incompatible charter %q selected for (bar, code)", s.CharterID)
		}
	}
}

func TestEstimate_BoundedPrefixReadingOver64KiBTarget(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	// >64 KiB staged target (e.g., 100 KiB) must scan its 64 KiB prefix cleanly without erroring.
	var buf bytes.Buffer
	buf.WriteString("# Spec\nThis system uses oauth and jwt tokens.\n")
	buf.Write(bytes.Repeat([]byte("padding line for size\n"), 5000)) // >100 KiB

	ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-large.md": {role: evidence.RoleTarget, content: buf.Bytes()},
	})

	res, err := Estimate(Request{
		Workspace:    ws,
		Mode:         evidence.ModeBAR,
		TargetKind:   charter.TargetSpec,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate(>64 KiB target) should not error: %v", err)
	}
	if res.Metrics.ScanBytes != 64<<10 {
		t.Fatalf("Metrics.ScanBytes = %d, want %d (64 KiB per-file prefix cap)", res.Metrics.ScanBytes, 64<<10)
	}
	if _, ok := findSelection(res.Selected, "security-abuse"); !ok {
		t.Fatalf("expected security-abuse to match prefix signals in >64 KiB target; got %v", selectedIDs(res))
	}
}

func TestEstimate_SkippedReasonsAndExplicitChartersOverride(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-spec.md": {
			role:    evidence.RoleTarget,
			content: []byte("# Spec\nUses oauth and sync.Mutex.\n"),
		},
	})

	// 1. Dynamic run: unmatched specialists appear in Skipped with "no activation signals matched".
	resDyn, err := Estimate(Request{
		Workspace:    ws,
		Mode:         evidence.ModeBAR,
		TargetKind:   charter.TargetSpec,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate dynamic: %v", err)
	}
	uxSkipped, ok := findSelection(resDyn.Skipped, "product-ux-design")
	if !ok {
		t.Fatalf("expected unmatched product-ux-design in Skipped")
	}
	if uxSkipped.Reason != "no activation signals matched" {
		t.Fatalf("unmatched specialist reason = %q, want %q", uxSkipped.Reason, "no activation signals matched")
	}

	// 2. ExplicitCharters override: computes metrics & signals, sets explicit reason, puts rest in Skipped.
	resExp, err := Estimate(Request{
		Workspace:        ws,
		Mode:             evidence.ModeBAR,
		TargetKind:       charter.TargetSpec,
		Catalog:          builtins,
		MaxReviewers:     6,
		ExplicitCharters: []string{"hostile-generalist", "security-abuse"},
	})
	if err != nil {
		t.Fatalf("Estimate explicit: %v", err)
	}
	if resExp.Metrics.TotalFiles != 1 || resExp.ScopeTier != ScopeSmall {
		t.Fatalf("ExplicitCharters must still compute metrics & scope tier, got %+v / %q", resExp.Metrics, resExp.ScopeTier)
	}
	if len(resExp.MatchedSignals) == 0 {
		t.Fatalf("ExplicitCharters must still compute MatchedSignals")
	}
	wantExp := []string{"hostile-generalist", "security-abuse"}
	if !reflect.DeepEqual(selectedIDs(resExp), wantExp) {
		t.Fatalf("ExplicitCharters Selected = %v, want %v", selectedIDs(resExp), wantExp)
	}
	for _, s := range resExp.Selected {
		if s.Reason != "explicit --charters override" {
			t.Fatalf("explicit selection %q reason = %q, want %q", s.CharterID, s.Reason, "explicit --charters override")
		}
	}
	if len(resExp.Skipped) == 0 {
		t.Fatalf("expected remaining compatible charters in Skipped")
	}
	for _, s := range resExp.Skipped {
		if s.Reason != "not in --charters override" {
			t.Fatalf("skipped %q reason = %q, want %q", s.CharterID, s.Reason, "not in --charters override")
		}
	}
}

func TestEstimate_HardCapAndDeterminism(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-all.go": {
			role: evidence.RoleTarget,
			content: []byte(
				"package app\n// oauth tls.Config sync.Mutex goroutine openapi grpc migration database timeout backoff onboarding markdown precedence\n",
			),
		},
	})

	for _, capN := range []int{1, 2, 6} {
		req := Request{
			Workspace:    ws,
			Mode:         evidence.ModeCAR,
			TargetKind:   charter.TargetCode,
			Catalog:      builtins,
			MaxReviewers: capN,
		}
		first, err := Estimate(req)
		if err != nil {
			t.Fatalf("Estimate(cap=%d): %v", capN, err)
		}
		if len(first.Selected) > capN {
			t.Fatalf("cap=%d violated: len(Selected) = %d", capN, len(first.Selected))
		}
		if len(first.Selected) != capN {
			t.Fatalf("cap=%d: len(Selected) = %d, want %d", capN, len(first.Selected), capN)
		}

		// Repeat 5 times to verify strict determinism.
		for i := 0; i < 5; i++ {
			again, err := Estimate(req)
			if err != nil {
				t.Fatalf("Estimate repeat %d: %v", i, err)
			}
			if !reflect.DeepEqual(first, again) {
				t.Fatalf("non-deterministic Estimate result on repeat %d:\nfirst=%+v\nagain=%+v", i, first, again)
			}
		}
	}
}

func TestEstimate_RealStagedWorkspaceIntegration(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)
	tmp := t.TempDir()
	specPath := filepath.Join(tmp, "spec.md")
	if err := os.WriteFile(specPath, []byte("# Auth Spec\nUses oauth and jwt tokens.\n"), 0o600); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	ws, err := evidence.Stage(context.Background(), evidence.StageRequest{
		Mode:    evidence.ModeBAR,
		Targets: []string{specPath},
	})
	if err != nil {
		t.Fatalf("evidence.Stage(): %v", err)
	}
	defer ws.Close()

	res, err := Estimate(Request{
		Workspace:       ws,
		OriginalTargets: []string{specPath},
		Mode:            evidence.ModeBAR,
		TargetKind:      charter.TargetSpec,
		Catalog:         builtins,
		MaxReviewers:    6,
	})
	if err != nil {
		t.Fatalf("Estimate(real staged ws): %v", err)
	}
	if res.ScopeTier != ScopeSmall {
		t.Fatalf("ScopeTier = %q, want %q", res.ScopeTier, ScopeSmall)
	}
	if _, ok := findSelection(res.Selected, "security-abuse"); !ok {
		t.Fatalf("expected security-abuse on auth spec, got %v", selectedIDs(res))
	}
}

func TestEstimate_DiffGitHeaderUnquotedSpaces(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	diff := strings.Join([]string{
		"diff --git a/my docs/foo bar.go b/my docs/foo bar.go",
		"--- a/my docs/foo bar.go",
		"+++ b/my docs/foo bar.go",
		"@@ -1 +1 @@",
		"-// old",
		"+// new",
	}, "\n") + "\n"

	ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
		role    string
		content []byte
	}{
		"diff/changes.patch": {role: evidence.RoleDiff, content: []byte(diff)},
	})

	res, err := Estimate(Request{
		Workspace:    ws,
		Mode:         evidence.ModeCAR,
		TargetKind:   charter.TargetCode,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate(): %v", err)
	}
	if res.Metrics.DiffFiles != 1 {
		t.Fatalf("Metrics.DiffFiles = %d, want 1 (unquoted spaces must not split into bogus partial paths)", res.Metrics.DiffFiles)
	}
	if res.ScopeTier != ScopeSmall {
		t.Fatalf("ScopeTier = %q, want %q", res.ScopeTier, ScopeSmall)
	}
}

func TestEstimate_CoreBaselineParityWithSelectForTarget(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	combos := []struct {
		mode       evidence.Mode
		targetKind charter.TargetKind
	}{
		{evidence.ModeBAR, charter.TargetSpec},
		{evidence.ModeBAR, charter.TargetCode},
		{evidence.ModeCAR, charter.TargetSpec},
		{evidence.ModeCAR, charter.TargetCode},
	}

	variants := []struct {
		name      string
		hasRules  bool
		fileCount int
		wantTier  ScopeTier
	}{
		{name: "with_rules_small", hasRules: true, fileCount: 1, wantTier: ScopeSmall},
		{name: "without_rules_small", hasRules: false, fileCount: 1, wantTier: ScopeSmall},
		{name: "without_rules_standard", hasRules: false, fileCount: 4, wantTier: ScopeStandard},
	}

	for _, c := range combos {
		for _, v := range variants {
			t.Run(string(c.mode)+"_"+string(c.targetKind)+"_"+v.name, func(t *testing.T) {
				files := make(map[string]struct {
					role    string
					content []byte
				})
				ext := ".md"
				body := "# Plain Doc\nA short summary with no specialist keywords.\n"
				if c.targetKind == charter.TargetCode {
					ext = ".go"
					body = "package plain\n\nfunc Hello() string { return \"ok\" }\n"
				}
				for i := 1; i <= v.fileCount; i++ {
					name := filepath.ToSlash(filepath.Join("targets", "0"+string(rune('0'+i))+"-item"+ext))
					files[name] = struct {
						role    string
						content []byte
					}{role: evidence.RoleTarget, content: []byte(body)}
				}
				if v.hasRules {
					files["rules/01-rules.md"] = struct {
						role    string
						content []byte
					}{role: evidence.RoleRules, content: []byte("Rule 1: stay simple.\n")}
				}

				ws := makeSyntheticWorkspace(t, c.mode, files)
				res, err := Estimate(Request{
					Workspace:    ws,
					Mode:         c.mode,
					TargetKind:   c.targetKind,
					Catalog:      builtins,
					MaxReviewers: 20,
				})
				if err != nil {
					t.Fatalf("Estimate(%s, %s, %s): %v", c.mode, c.targetKind, v.name, err)
				}
				if res.ScopeTier != v.wantTier {
					t.Fatalf("ScopeTier = %q, want %q", res.ScopeTier, v.wantTier)
				}

				compatible, err := charter.SelectForTarget(builtins, string(c.mode), c.targetKind, nil)
				if err != nil {
					t.Fatalf("SelectForTarget(%s, %s): %v", c.mode, c.targetKind, err)
				}
				var wantIDs []string
				if v.hasRules {
					// Tier 1 promotes ruleset-compliance to slot #1 whenever --rules are staged.
					wantIDs = append(wantIDs, "ruleset-compliance")
				}
				for _, ch := range compatible {
					if ch.Group != charter.GroupCore {
						continue
					}
					if ch.ID == "ruleset-compliance" {
						if v.hasRules {
							continue
						}
						if !(c.targetKind == charter.TargetSpec && (v.wantTier == ScopeStandard || v.wantTier == ScopeLarge)) {
							continue
						}
					}
					wantIDs = append(wantIDs, ch.ID)
				}

				gotIDs := selectedIDs(res)
				if !reflect.DeepEqual(gotIDs, wantIDs) {
					t.Fatalf("Estimate(%s, %s, %s) selected = %v, want %v", c.mode, c.targetKind, v.name, gotIDs, wantIDs)
				}
			})
		}
	}
}

func TestEstimate_MaxReviewersBoundariesWithSpecSignals(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	specBody := []byte("# Auth Spec\nThis specification defines oauth and jwt token validation.\n")

	t.Run("max=5 rules=true selects 5 core charters and trims specialist", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-spec.md": {role: evidence.RoleTarget, content: specBody},
			"rules/01-rules.md":  {role: evidence.RoleRules, content: []byte("Rule 1: keep it tight.\n")},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeBAR,
			TargetKind:   charter.TargetSpec,
			Catalog:      builtins,
			MaxReviewers: 5,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		want := []string{
			"ruleset-compliance",
			"intent-requirements",
			"architecture-anti-sprawl",
			"hostile-generalist",
			"test-integrity",
		}
		if !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("selected = %v, want %v", selectedIDs(res), want)
		}
		trimmed, ok := findSelection(res.Skipped, "security-abuse")
		if !ok {
			t.Fatalf("expected security-abuse in Skipped; skipped=%+v", res.Skipped)
		}
		if trimmed.Reason != "capped by --max-reviewers" {
			t.Fatalf("security-abuse skipped reason = %q, want %q", trimmed.Reason, "capped by --max-reviewers")
		}
	})

	t.Run("max=5 rules=false small scope selects 4 core charters plus 1 specialist", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-spec.md": {role: evidence.RoleTarget, content: specBody},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeBAR,
			TargetKind:   charter.TargetSpec,
			Catalog:      builtins,
			MaxReviewers: 5,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		if res.ScopeTier != ScopeSmall {
			t.Fatalf("ScopeTier = %q, want %q", res.ScopeTier, ScopeSmall)
		}
		want := []string{
			"intent-requirements",
			"architecture-anti-sprawl",
			"hostile-generalist",
			"test-integrity",
			"security-abuse",
		}
		if !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("selected = %v, want %v", selectedIDs(res), want)
		}
	})

	t.Run("max=6 rules=true selects all 5 core charters plus 1 specialist", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-spec.md": {role: evidence.RoleTarget, content: specBody},
			"rules/01-rules.md":  {role: evidence.RoleRules, content: []byte("Rule 1: keep it tight.\n")},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeBAR,
			TargetKind:   charter.TargetSpec,
			Catalog:      builtins,
			MaxReviewers: 6,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		want := []string{
			"ruleset-compliance",
			"intent-requirements",
			"architecture-anti-sprawl",
			"hostile-generalist",
			"test-integrity",
			"security-abuse",
		}
		if !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("selected = %v, want %v", selectedIDs(res), want)
		}
	})
}

func TestEstimate_TargetSpecDistinctSignalThreshold(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	// 1. Single content signal ("token") repeated on 4 lines across 2 target files:
	//    on TargetSpec, security-abuse must be skipped with below-spec-threshold reason,
	//    and BOTH Skipped[i].SignalContexts and top-level Result.SignalContexts must
	//    contain exactly 1 entry for "token" with Kind == "content" and "<rel>:<line>: ...".
	wsRepeated := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-a.md": {
			role:    evidence.RoleTarget,
			content: []byte("# Spec A\nMention token once.\nMention token twice.\n"),
		},
		"targets/02-b.md": {
			role:    evidence.RoleTarget,
			content: []byte("# Spec B\nMention token thrice.\nMention token four times.\n"),
		},
	})

	resRepeated, err := Estimate(Request{
		Workspace:    wsRepeated,
		Mode:         evidence.ModeBAR,
		TargetKind:   charter.TargetSpec,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate(repeated 1 signal on spec): %v", err)
	}
	if _, ok := findSelection(resRepeated.Selected, "security-abuse"); ok {
		t.Fatalf("security-abuse should NOT activate on TargetSpec with 1 repeated content signal; selected=%v", selectedIDs(resRepeated))
	}
	secSkip, ok := findSelection(resRepeated.Skipped, "security-abuse")
	if !ok {
		t.Fatalf("expected security-abuse in Skipped; skipped=%+v", resRepeated.Skipped)
	}
	const wantThresholdReason = "below spec signal threshold (1 content match; need >= 2 or path match)"
	if secSkip.Reason != wantThresholdReason {
		t.Fatalf("security-abuse skipped reason = %q, want %q", secSkip.Reason, wantThresholdReason)
	}
	if !reflect.DeepEqual(secSkip.MatchedSignals, []string{"token"}) {
		t.Fatalf("security-abuse skipped MatchedSignals = %v, want [token]", secSkip.MatchedSignals)
	}
	if len(secSkip.SignalContexts) != 1 {
		t.Fatalf("security-abuse skipped SignalContexts = %+v, want 1 entry", secSkip.SignalContexts)
	}
	sc := secSkip.SignalContexts[0]
	if sc.Signal != "token" || sc.Kind != "content" || !strings.HasPrefix(sc.Context, "targets/01-a.md:2: ") {
		t.Fatalf("unexpected skipped SignalContext = %+v", sc)
	}
	if len(resRepeated.SignalContexts) != 1 || resRepeated.SignalContexts[0] != sc {
		t.Fatalf("Result.SignalContexts = %+v, want [%+v]", resRepeated.SignalContexts, sc)
	}

	// 2. Two distinct content signals ("oauth", "jwt") on TargetSpec -> selected.
	wsTwoDistinct := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-spec.md": {
			role:    evidence.RoleTarget,
			content: []byte("# Spec\nUses oauth and jwt.\n"),
		},
	})
	resTwo, err := Estimate(Request{
		Workspace:    wsTwoDistinct,
		Mode:         evidence.ModeBAR,
		TargetKind:   charter.TargetSpec,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate(2 distinct signals on spec): %v", err)
	}
	if _, ok := findSelection(resTwo.Selected, "security-abuse"); !ok {
		t.Fatalf("expected security-abuse selected on TargetSpec with 2 distinct signals; selected=%v", selectedIDs(resTwo))
	}

	// 3. One path signal ("auth/") on TargetSpec -> selected.
	wsOnePath := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-spec.md": {
			role:    evidence.RoleTarget,
			content: []byte("# Plain Spec\nNo keywords in prose.\n"),
		},
	})
	resPath, err := Estimate(Request{
		Workspace:       wsOnePath,
		OriginalTargets: []string{"docs/auth/design.md"},
		Mode:            evidence.ModeBAR,
		TargetKind:      charter.TargetSpec,
		Catalog:         builtins,
		MaxReviewers:    6,
	})
	if err != nil {
		t.Fatalf("Estimate(1 path signal on spec): %v", err)
	}
	secPath, ok := findSelection(resPath.Selected, "security-abuse")
	if !ok {
		t.Fatalf("expected security-abuse selected on TargetSpec with 1 path signal; selected=%v", selectedIDs(resPath))
	}
	if len(secPath.SignalContexts) != 1 || secPath.SignalContexts[0].Kind != "path" || secPath.SignalContexts[0].Context != "path:auth/design.md" {
		t.Fatalf("unexpected path SignalContexts = %+v", secPath.SignalContexts)
	}
	if _, ok := findSelection(resPath.Selected, "product-ux-design"); ok {
		t.Fatalf("product-ux-design must NOT be selected from leading docs/ prefix; selected=%v", selectedIDs(resPath))
	}

	// 4. TargetCode with 1 content signal ("token") -> still selected (unchanged!).
	wsCodeOne := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-app.go": {
			role:    evidence.RoleTarget,
			content: []byte("package app\nvar token = \"abc\"\n"),
		},
	})
	resCode, err := Estimate(Request{
		Workspace:    wsCodeOne,
		Mode:         evidence.ModeCAR,
		TargetKind:   charter.TargetCode,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate(1 content signal on code): %v", err)
	}
	if _, ok := findSelection(resCode.Selected, "security-abuse"); !ok {
		t.Fatalf("expected security-abuse selected on TargetCode with 1 content signal; selected=%v", selectedIDs(resCode))
	}
}

func TestEstimate_TargetSpecWeightedScoringBoundaries(t *testing.T) {
	makeCharter := func(id string, group charter.Group, sigs ...string) charter.Charter {
		return charter.Charter{
			ID:                id,
			Name:              id,
			Group:             group,
			Targets:           charter.TargetBoth,
			Source:            charter.SourceBuiltin,
			Mission:           "m",
			KeyQuestion:       "q",
			Exclusions:        []string{"e"},
			Checklist:         []string{"c"},
			ActivationSignals: sigs,
		}
	}

	core := makeCharter("core-one", charter.GroupCore)

	// (a) 1 path vs 1 content (catalog favors content) -> path wins (2 > 1).
	t.Run("1 path beats 1 content when catalog favors content", func(t *testing.T) {
		catalog := []charter.Charter{
			core,
			makeCharter("spec-content", charter.GroupSpecialist, "alpha", "beta"),
			makeCharter("spec-path", charter.GroupSpecialist, "auth/"),
		}
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-spec.md": {role: evidence.RoleTarget, content: []byte("only alpha here\n")},
		})
		res, err := Estimate(Request{
			Workspace:       ws,
			OriginalTargets: []string{"docs/auth/plan.md"},
			Mode:            evidence.ModeBAR,
			TargetKind:      charter.TargetSpec,
			Catalog:         catalog,
			MaxReviewers:    2,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		want := []string{"core-one", "spec-path"}
		if !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("selected = %v, want %v", selectedIDs(res), want)
		}
	})

	// (b) 1 path vs 2 content (catalog favors content, both built-in) -> tie (2 == 2) -> catalog order (content wins; catches *3!).
	t.Run("1 path ties 2 content and catalog order wins (catches *3)", func(t *testing.T) {
		catalog := []charter.Charter{
			core,
			makeCharter("spec-content", charter.GroupSpecialist, "alpha", "beta"),
			makeCharter("spec-path", charter.GroupSpecialist, "auth/"),
		}
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-spec.md": {role: evidence.RoleTarget, content: []byte("alpha and beta\n")},
		})
		res, err := Estimate(Request{
			Workspace:       ws,
			OriginalTargets: []string{"docs/auth/plan.md"},
			Mode:            evidence.ModeBAR,
			TargetKind:      charter.TargetSpec,
			Catalog:         catalog,
			MaxReviewers:    2,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		want := []string{"core-one", "spec-content"}
		if !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("selected = %v, want %v (1 path == 2 content tie must resolve by catalog order)", selectedIDs(res), want)
		}
	})

	// (c) 1 path vs 3 content (catalog favors path) -> content wins (3 > 2).
	t.Run("3 content beats 1 path even when catalog favors path", func(t *testing.T) {
		catalog := []charter.Charter{
			core,
			makeCharter("spec-path", charter.GroupSpecialist, "auth/"),
			makeCharter("spec-content", charter.GroupSpecialist, "alpha", "beta", "gamma"),
		}
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-spec.md": {role: evidence.RoleTarget, content: []byte("alpha beta gamma\n")},
		})
		res, err := Estimate(Request{
			Workspace:       ws,
			OriginalTargets: []string{"docs/auth/plan.md"},
			Mode:            evidence.ModeBAR,
			TargetKind:      charter.TargetSpec,
			Catalog:         catalog,
			MaxReviewers:    2,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		want := []string{"core-one", "spec-content"}
		if !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("selected = %v, want %v", selectedIDs(res), want)
		}
	})

	// (d) TargetCode unchanged ranking: 1 path vs 1 content (catalog favors content) -> content wins (1 == 1).
	t.Run("TargetCode preserves unweighted len(matched) ranking", func(t *testing.T) {
		catalog := []charter.Charter{
			core,
			makeCharter("spec-content", charter.GroupSpecialist, "alpha"),
			makeCharter("spec-path", charter.GroupSpecialist, "auth/"),
		}
		ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-app.go": {role: evidence.RoleTarget, content: []byte("package app\n// alpha\n")},
		})
		res, err := Estimate(Request{
			Workspace:       ws,
			OriginalTargets: []string{"internal/auth/app.go"},
			Mode:            evidence.ModeCAR,
			TargetKind:      charter.TargetCode,
			Catalog:         catalog,
			MaxReviewers:    2,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		want := []string{"core-one", "spec-content"}
		if !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("TargetCode selected = %v, want %v (path must not be 2x weighted on TargetCode)", selectedIDs(res), want)
		}
	})
}

func TestMatchSignal_FormatAndSanitization(t *testing.T) {
	origPaths := []string{"deploy/Dockerfile", "internal/auth/login.go"}
	lowerPaths := []string{"deploy/dockerfile", "internal/auth/login.go"}
	pathSegments := map[string]string{
		"deploy":     "deploy/Dockerfile",
		"dockerfile": "deploy/Dockerfile",
		"internal":   "internal/auth/login.go",
		"auth":       "internal/auth/login.go",
		"login.go":   "internal/auth/login.go",
	}

	t.Run("slash path match formats as path:<relPath>", func(t *testing.T) {
		got, ok := matchSignal("auth/", lowerPaths, origPaths, pathSegments, nil)
		if !ok {
			t.Fatal("expected match for auth/")
		}
		if got.Signal != "auth/" || got.Kind != "path" || got.Context != "path:internal/auth/login.go" {
			t.Fatalf("got %+v", got)
		}
	})

	t.Run("segment path match formats as path:<relPath>", func(t *testing.T) {
		got, ok := matchSignal("Dockerfile", lowerPaths, origPaths, pathSegments, nil)
		if !ok {
			t.Fatal("expected match for Dockerfile")
		}
		if got.Signal != "Dockerfile" || got.Kind != "path" || got.Context != "path:deploy/Dockerfile" {
			t.Fatalf("got %+v", got)
		}
	})

	t.Run("content match formats as <relPath>:<line>: <snippet>", func(t *testing.T) {
		files := []scannedFile{
			{relPath: "targets/01-spec.md", content: "# Title\n\n   Uses oauth flow here.  \n"},
		}
		got, ok := matchSignal("oauth", nil, nil, nil, files)
		if !ok {
			t.Fatal("expected match for oauth")
		}
		if got.Signal != "oauth" || got.Kind != "content" || got.Context != "targets/01-spec.md:3: Uses oauth flow here." {
			t.Fatalf("got %+v", got)
		}
	})

	t.Run("sanitizes CRLF, tabs, control chars, and >120 runes", func(t *testing.T) {
		longLine := "prefix\twith\x00ctrl\x07and\x7fdel oauth " + strings.Repeat("a", 150) + "\r\nsecond line"
		files := []scannedFile{
			{relPath: "targets/01-spec.md", content: longLine},
		}
		got, ok := matchSignal("oauth", nil, nil, nil, files)
		if !ok {
			t.Fatal("expected match for oauth")
		}
		if strings.ContainsAny(got.Context, "\r\n\t\x00\x07\x7f") {
			t.Fatalf("Context contains forbidden control/newline chars: %q", got.Context)
		}
		if !utf8.ValidString(got.Context) {
			t.Fatalf("Context is not valid UTF-8: %q", got.Context)
		}
		if n := utf8.RuneCountInString(got.Context); n > 120 {
			t.Fatalf("Context rune count = %d, want <= 120 (%q)", n, got.Context)
		}
	})

	t.Run("multibyte UTF-8 rune at 120-rune cut boundary stays valid", func(t *testing.T) {
		// Fill with multibyte runes ("漢" is 3 bytes, "🚀" is 4 bytes) past 120 runes.
		line := "oauth " + strings.Repeat("漢🚀", 80)
		files := []scannedFile{
			{relPath: "targets/01-utf8.md", content: line},
		}
		got, ok := matchSignal("oauth", nil, nil, nil, files)
		if !ok {
			t.Fatal("expected match for oauth")
		}
		if !utf8.ValidString(got.Context) {
			t.Fatalf("Context split multibyte UTF-8 rune: %q", got.Context)
		}
		if n := utf8.RuneCountInString(got.Context); n > 120 {
			t.Fatalf("Context rune count = %d, want <= 120", n)
		}
	})

	t.Run("signal beyond 64 KiB file prefix produces no match", func(t *testing.T) {
		builtins := loadBuiltinsOrFatal(t)
		var buf bytes.Buffer
		buf.Write(bytes.Repeat([]byte("plain harmless text line\n"), 3000)) // > 64 KiB
		buf.WriteString("oauth jwt token authentication\n")
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-big.md": {role: evidence.RoleTarget, content: buf.Bytes()},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeBAR,
			TargetKind:   charter.TargetSpec,
			Catalog:      builtins,
			MaxReviewers: 6,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		if _, ok := findSelection(res.Selected, "security-abuse"); ok {
			t.Fatalf("signal beyond 64 KiB prefix should not activate security-abuse; matched=%v", res.MatchedSignals)
		}
		if len(res.SignalContexts) != 0 {
			t.Fatalf("expected 0 SignalContexts beyond 64 KiB prefix, got %+v", res.SignalContexts)
		}
	})
}

func TestEstimate_PlanCARRoleScoping(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	// ModeCAR + TargetSpec where RoleRepo contains specialist paths (internal/auth/oauth.go)
	// and skeptics.yaml, and target prose mentions skeptics.yaml once.
	// Neither must activate specialists nor fire Tier 1 .skeptics/ triggers.
	ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-plan.md": {
			role:    evidence.RoleTarget,
			content: []byte("# Plan\nWe will review skeptics.yaml formatting later.\n"),
		},
		"repo/internal/auth/oauth.go": {
			role:    evidence.RoleRepo,
			content: []byte("package auth\n// oauth jwt tls.Config sync.Mutex goroutine\n"),
		},
		"repo/skeptics.yaml": {
			role:    evidence.RoleRepo,
			content: []byte("default_mode: car\n"),
		},
		"context/01-ctx.md": {
			role:    evidence.RoleContext,
			content: []byte("oauth jwt tls.Config sync.Mutex goroutine\n"),
		},
	})

	res, err := Estimate(Request{
		Workspace:    ws,
		Mode:         evidence.ModeCAR,
		TargetKind:   charter.TargetSpec,
		Catalog:      builtins,
		MaxReviewers: 6,
	})
	if err != nil {
		t.Fatalf("Estimate(Plan CAR): %v", err)
	}
	for _, sel := range res.Selected {
		if sel.Group == charter.GroupSpecialist {
			t.Fatalf("Plan CAR RoleRepo/prose leaked into specialist %q (matched=%v)", sel.CharterID, sel.MatchedSignals)
		}
		if strings.Contains(sel.Reason, "tier 1 security trigger") {
			t.Fatalf("Plan CAR RoleRepo/prose fired Tier 1 .skeptics/ trigger on %q: %q", sel.CharterID, sel.Reason)
		}
	}
	if _, ok := findSelection(res.Selected, "security-abuse"); ok {
		t.Fatalf("security-abuse should not be selected in Plan CAR from RoleRepo or single prose mention")
	}
}

func TestEstimate_Tier1RulesPromotion(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	t.Run("both --rules and .skeptics/ at max-reviewers 1 selects ruleset-compliance with merged reason and skips security-abuse", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-custom.yaml": {role: evidence.RoleTarget, content: []byte("id: custom\n")},
			"rules/01-rules.md":      {role: evidence.RoleRules, content: []byte("Rule 1: obey.\n")},
		})
		res, err := Estimate(Request{
			Workspace:       ws,
			OriginalTargets: []string{".skeptics/charters/custom.yaml"},
			Mode:            evidence.ModeCAR,
			TargetKind:      charter.TargetCode,
			Catalog:         builtins,
			MaxReviewers:    1,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		if want := []string{"ruleset-compliance"}; !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("selected = %v, want %v", selectedIDs(res), want)
		}
		rc := res.Selected[0]
		if !strings.Contains(rc.Reason, "tier 1 ruleset trigger (--rules provided)") || !strings.Contains(rc.Reason, ".skeptics/") {
			t.Fatalf("ruleset-compliance reason = %q, want both ruleset trigger and .skeptics/ trigger preserved", rc.Reason)
		}
		secSkip, ok := findSelection(res.Skipped, "security-abuse")
		if !ok {
			t.Fatalf("expected displaced security-abuse in Skipped; skipped=%+v", res.Skipped)
		}
		if secSkip.Reason != "capped by --max-reviewers" {
			t.Fatalf("security-abuse skipped reason = %q, want %q", secSkip.Reason, "capped by --max-reviewers")
		}
	})

	t.Run("HasRules=false with .skeptics/ at max-reviewers 1 selects security-abuse", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-custom.yaml": {role: evidence.RoleTarget, content: []byte("id: custom\n")},
		})
		res, err := Estimate(Request{
			Workspace:       ws,
			OriginalTargets: []string{".skeptics/charters/custom.yaml"},
			Mode:            evidence.ModeCAR,
			TargetKind:      charter.TargetCode,
			Catalog:         builtins,
			MaxReviewers:    1,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		if want := []string{"security-abuse"}; !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("selected = %v, want %v", selectedIDs(res), want)
		}
	})

	t.Run("isolated --rules only (no .skeptics/) at max-reviewers 1 selects ruleset-compliance with exact reason", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-spec.md": {role: evidence.RoleTarget, content: []byte("# Plain Spec\nSimple goal.\n")},
			"rules/01-rules.md":  {role: evidence.RoleRules, content: []byte("Rule 1: obey.\n")},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeBAR,
			TargetKind:   charter.TargetSpec,
			Catalog:      builtins,
			MaxReviewers: 1,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		if want := []string{"ruleset-compliance"}; !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("selected = %v, want %v", selectedIDs(res), want)
		}
		const wantExact = "tier 1 ruleset trigger (--rules provided)"
		if res.Selected[0].Reason != wantExact {
			t.Fatalf("ruleset-compliance reason = %q, want exact %q", res.Selected[0].Reason, wantExact)
		}
	})
}

func TestEstimate_SignalContextsDedupAndSortedDeterminism(t *testing.T) {
	makeCharter := func(id string, group charter.Group, sigs ...string) charter.Charter {
		return charter.Charter{
			ID:                id,
			Name:              id,
			Group:             group,
			Targets:           charter.TargetBoth,
			Source:            charter.SourceBuiltin,
			Mission:           "m",
			KeyQuestion:       "q",
			Exclusions:        []string{"e"},
			Checklist:         []string{"c"},
			ActivationSignals: sigs,
		}
	}

	catalog := []charter.Charter{
		makeCharter("core-one", charter.GroupCore),
		makeCharter("spec-a", charter.GroupSpecialist, "zeta", "mid"),
		makeCharter("spec-b", charter.GroupSpecialist, "zeta", "beta"),
		makeCharter("spec-c", charter.GroupSpecialist, "alpha"),
	}

	ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-spec.md": {
			role:    evidence.RoleTarget,
			content: []byte("# Spec\nUses zeta and mid.\nAlso beta.\nAnd alpha.\n"),
		},
	})

	req := Request{
		Workspace:    ws,
		Mode:         evidence.ModeBAR,
		TargetKind:   charter.TargetSpec,
		Catalog:      catalog,
		MaxReviewers: 6,
	}
	res1, err := Estimate(req)
	if err != nil {
		t.Fatalf("Estimate(1): %v", err)
	}
	res2, err := Estimate(req)
	if err != nil {
		t.Fatalf("Estimate(2): %v", err)
	}

	want := []SignalMatch{
		{Signal: "alpha", Kind: "content", Context: "targets/01-spec.md:4: And alpha."},
		{Signal: "beta", Kind: "content", Context: "targets/01-spec.md:3: Also beta."},
		{Signal: "mid", Kind: "content", Context: "targets/01-spec.md:2: Uses zeta and mid."},
		{Signal: "zeta", Kind: "content", Context: "targets/01-spec.md:2: Uses zeta and mid."},
	}
	if !reflect.DeepEqual(res1.SignalContexts, want) {
		t.Fatalf("Result.SignalContexts =\n%+v\nwant:\n%+v", res1.SignalContexts, want)
	}
	if !reflect.DeepEqual(res1, res2) {
		t.Fatalf("Estimate results differed across identical runs")
	}
}

func TestEstimate_TargetSpecSanitizesDocsAndAbsoluteHostPaths(t *testing.T) {
	builtins, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins(): %v", err)
	}

	ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
		role    string
		content []byte
	}{
		"targets/01-my-plan.md": {
			role:    evidence.RoleTarget,
			content: []byte("# Refactor Plan\nSplit helper into two modules.\n"),
		},
	})

	// Neither docs/plans/my-plan.md (docs/ signal on product-ux-design) nor an
	// absolute host path with ancestor security/ directory should trigger specialists
	// or leak absolute paths into SignalContexts.
	res, err := Estimate(Request{
		Workspace:       ws,
		OriginalTargets: []string{"docs/plans/my-plan.md", "/home/alice/security/my-plan.md"},
		Mode:            evidence.ModeBAR,
		TargetKind:      charter.TargetSpec,
		Catalog:         builtins,
		MaxReviewers:    10,
	})
	if err != nil {
		t.Fatalf("Estimate(): %v", err)
	}
	if _, ok := findSelection(res.Selected, "product-ux-design"); ok {
		t.Fatalf("product-ux-design must NOT be selected solely from leading docs/ prefix; selected=%v", selectedIDs(res))
	}
	if _, ok := findSelection(res.Selected, "security-abuse"); ok {
		t.Fatalf("security-abuse must NOT be selected from absolute host ancestor directory; selected=%v", selectedIDs(res))
	}
	for _, sc := range res.SignalContexts {
		if strings.Contains(sc.Context, "/home/alice") {
			t.Fatalf("absolute host path leaked into SignalContexts: %+v", sc)
		}
	}

	// A-004: Unicode C1, U+2028/U+2029, and bidi controls are stripped/collapsed in sanitizeContextSnippet.
	got := sanitizeContextSnippet("a\u0085b\u009bc\u2028d\u202ee")
	if got != "a b c d e" {
		t.Fatalf("sanitizeContextSnippet(C1/bidi) = %q, want %q", got, "a b c d e")
	}
}

func TestEstimate_APIIntegrationContractsNewHTTPSignals(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	runDiff := func(t *testing.T, diffContent string) Result {
		t.Helper()
		ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
			role    string
			content []byte
		}{
			"diff/changes.patch": {role: evidence.RoleDiff, content: []byte(diffContent)},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeCAR,
			TargetKind:   charter.TargetCode,
			Catalog:      builtins,
			MaxReviewers: 6,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		return res
	}

	// Paired baseline diff with zero pre-existing or new api-integration-contracts signals.
	baselineDiff := strings.Join([]string{
		"diff --git a/internal/web/format.go b/internal/web/format.go",
		"--- a/internal/web/format.go",
		"+++ b/internal/web/format.go",
		"@@ -1,3 +1,5 @@",
		" package web",
		"+func FormatLabel(name string) string {",
		"+    return name",
		"+}",
	}, "\n") + "\n"

	baseRes := runDiff(t, baselineDiff)
	if _, ok := findSelection(baseRes.Selected, "api-integration-contracts"); ok {
		t.Fatalf("baseline diff must NOT activate api-integration-contracts; selected=%v", selectedIDs(baseRes))
	}

	// 5-row isolated per-signal table: each diff contains ONLY that single new signal and zero pre-existing API signals.
	signalCases := []struct {
		signal string
		diff   string
	}{
		{
			signal: "routes/",
			diff: strings.Join([]string{
				"diff --git a/internal/routes/items.go b/internal/routes/items.go",
				"--- a/internal/routes/items.go",
				"+++ b/internal/routes/items.go",
				"@@ -1,2 +1,4 @@",
				" package routes",
				"+func RegisterItems() {}",
			}, "\n") + "\n",
		},
		{
			signal: "handlers/",
			diff: strings.Join([]string{
				"diff --git a/internal/handlers/items.go b/internal/handlers/items.go",
				"--- a/internal/handlers/items.go",
				"+++ b/internal/handlers/items.go",
				"@@ -1,2 +1,4 @@",
				" package handlers",
				"+func HandleItems() {}",
			}, "\n") + "\n",
		},
		{
			signal: "ServeHTTP",
			diff: strings.Join([]string{
				"diff --git a/internal/web/items.go b/internal/web/items.go",
				"--- a/internal/web/items.go",
				"+++ b/internal/web/items.go",
				"@@ -1,2 +1,4 @@",
				" package web",
				"+func (s *Server) ServeHTTP(w any, r any) {}",
			}, "\n") + "\n",
		},
		{
			signal: "http.ResponseWriter",
			diff: strings.Join([]string{
				"diff --git a/internal/web/items.go b/internal/web/items.go",
				"--- a/internal/web/items.go",
				"+++ b/internal/web/items.go",
				"@@ -1,2 +1,4 @@",
				" package web",
				"+func WriteItem(w http.ResponseWriter) {}",
			}, "\n") + "\n",
		},
		{
			signal: "StatusCode",
			diff: strings.Join([]string{
				"diff --git a/internal/web/items.go b/internal/web/items.go",
				"--- a/internal/web/items.go",
				"+++ b/internal/web/items.go",
				"@@ -1,2 +1,4 @@",
				" package web",
				"+func CheckReply(code int) bool { return resp.StatusCode == code }",
			}, "\n") + "\n",
		},
	}

	for _, tc := range signalCases {
		t.Run("isolated_"+tc.signal, func(t *testing.T) {
			res := runDiff(t, tc.diff)
			sel, ok := findSelection(res.Selected, "api-integration-contracts")
			if !ok {
				t.Fatalf("signal %q failed to activate api-integration-contracts; selected=%v", tc.signal, selectedIDs(res))
			}
			if !slices.Contains(sel.MatchedSignals, tc.signal) {
				t.Fatalf("api-integration-contracts matched %v, want signal %q", sel.MatchedSignals, tc.signal)
			}
			if len(sel.MatchedSignals) != 1 {
				t.Fatalf("isolated fixture for %q matched extra signals %v; expected strictly 1 signal", tc.signal, sel.MatchedSignals)
			}
		})
	}

	// Representative spec negative fixture: natural prose mentioning route, handler,
	// status code, and response writer without exact case-sensitive/path signals must NOT
	// activate api-integration-contracts.
	t.Run("spec_negative_fixture", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-spec.md": {
				role: evidence.RoleTarget,
				content: []byte(
					"# Internal Dispatch Refactor Spec\n\n" +
						"Each command route delegates to a dedicated handler that validates arguments,\n" +
						"records a numeric status code, and flushes output through a buffered response writer.\n" +
						"No external protocols or wire formats are modified.\n",
				),
			},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeBAR,
			TargetKind:   charter.TargetSpec,
			Catalog:      builtins,
			MaxReviewers: 6,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		if _, ok := findSelection(res.Selected, "api-integration-contracts"); ok {
			t.Fatalf("neutral spec fixture must NOT activate api-integration-contracts; selected=%v", selectedIDs(res))
		}
	})

	// Explicit non-HTTP code-diff fixture documenting expected activation behavior of handlers/.
	t.Run("non_http_ansible_handlers_documented", func(t *testing.T) {
		ansibleDiff := strings.Join([]string{
			"diff --git a/roles/web/handlers/main.yml b/roles/web/handlers/main.yml",
			"--- a/roles/web/handlers/main.yml",
			"+++ b/roles/web/handlers/main.yml",
			"@@ -1,2 +1,4 @@",
			"+- name: reload nginx",
			"+  service: name=nginx state=reloaded",
		}, "\n") + "\n"
		res := runDiff(t, ansibleDiff)
		sel, ok := findSelection(res.Selected, "api-integration-contracts")
		if !ok || !slices.Contains(sel.MatchedSignals, "handlers/") {
			t.Fatalf("expected roles/web/handlers/main.yml to match approved handlers/ signal; selected=%v", selectedIDs(res))
		}
	})
}

func TestValidKindOverridesAndParseKindOverride(t *testing.T) {
	got := ValidKindOverrides()
	want := []string{"auto", "code", "spec", "copy"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ValidKindOverrides() = %v, want %v", got, want)
	}
	// Mutating returned slice must not affect subsequent calls.
	got[0] = "mutated"
	if !reflect.DeepEqual(ValidKindOverrides(), want) {
		t.Fatalf("ValidKindOverrides() returned shared backing array")
	}

	for _, raw := range []string{"", "auto", "code", "spec", "copy"} {
		parsed, err := ParseKindOverride(raw)
		if err != nil {
			t.Errorf("ParseKindOverride(%q) unexpected err: %v", raw, err)
		}
		if parsed != raw {
			t.Errorf("ParseKindOverride(%q) = %q, want %q", raw, parsed, raw)
		}
	}
	for _, bad := range []string{"blog", "COPY", "both", " copy", " copy ", " ", "   "} {
		if _, err := ParseKindOverride(bad); !errors.Is(err, secerr.ErrValidation) {
			t.Errorf("ParseKindOverride(%q) err = %v, want ErrValidation", bad, err)
		}
	}
}

func TestClassifyInputsWithKind(t *testing.T) {
	tmp := t.TempDir()
	mdFile := filepath.Join(tmp, "chapter1.md")
	goFile := filepath.Join(tmp, "main.go")
	if err := os.WriteFile(mdFile, []byte("# Chapter 1\n"), 0o600); err != nil {
		t.Fatalf("write md: %v", err)
	}
	if err := os.WriteFile(goFile, []byte("package main\n"), 0o600); err != nil {
		t.Fatalf("write go: %v", err)
	}

	// Full matrix: kind in {"", "auto", "code", "spec", "copy", "blog"} x {repo, no repo} x {diff, no diff}
	type matrixCase struct {
		name     string
		targets  []string
		diffSpec string
		repoRoot string
		kind     string
		wantKind charter.TargetKind
		wantMode evidence.Mode
		wantErr  error
	}

	cases := []matrixCase{
		// "" parity with ClassifyInputsWithRepo (md & go targets)
		{"empty_md_norepo_nodiff", []string{mdFile}, "", "", "", charter.TargetSpec, evidence.ModeBAR, nil},
		{"empty_md_repo_nodiff", []string{mdFile}, "", "/repo", "", charter.TargetSpec, evidence.ModeCAR, nil},
		{"empty_md_norepo_diff", []string{mdFile}, "working", "", "", charter.TargetCode, evidence.ModeCAR, nil},
		{"empty_md_repo_diff", []string{mdFile}, "working", "/repo", "", charter.TargetCode, evidence.ModeCAR, nil},
		{"empty_go_norepo_nodiff_legacy_car_parity", []string{goFile}, "", "", "", charter.TargetCode, evidence.ModeCAR, nil},
		{"empty_go_repo_nodiff", []string{goFile}, "", "/repo", "", charter.TargetCode, evidence.ModeCAR, nil},

		// "auto" parity with ClassifyInputsWithRepo (md & go targets)
		{"auto_md_norepo_nodiff", []string{mdFile}, "", "", "auto", charter.TargetSpec, evidence.ModeBAR, nil},
		{"auto_md_repo_nodiff", []string{mdFile}, "", "/repo", "auto", charter.TargetSpec, evidence.ModeCAR, nil},
		{"auto_md_norepo_diff", []string{mdFile}, "working", "", "auto", charter.TargetCode, evidence.ModeCAR, nil},
		{"auto_md_repo_diff", []string{mdFile}, "working", "/repo", "auto", charter.TargetCode, evidence.ModeCAR, nil},
		{"auto_go_norepo_nodiff_legacy_car_parity", []string{goFile}, "", "", "auto", charter.TargetCode, evidence.ModeCAR, nil},
		{"auto_go_repo_nodiff", []string{goFile}, "", "/repo", "auto", charter.TargetCode, evidence.ModeCAR, nil},

		// Explicit "code" (uses recommendMode: BAR without repo/diff, CAR with repo or diff)
		{"code_go_norepo_nodiff", []string{goFile}, "", "", "code", charter.TargetCode, evidence.ModeBAR, nil},
		{"code_md_norepo_nodiff", []string{mdFile}, "", "", "code", charter.TargetCode, evidence.ModeBAR, nil},
		{"code_go_repo_nodiff", []string{goFile}, "", "/repo", "code", charter.TargetCode, evidence.ModeCAR, nil},
		{"code_go_norepo_diff", []string{goFile}, "working", "", "code", charter.TargetCode, evidence.ModeCAR, nil},
		{"code_go_repo_diff", []string{goFile}, "working", "/repo", "code", charter.TargetCode, evidence.ModeCAR, nil},

		// Explicit "spec" (forbids diff)
		{"spec_md_norepo_nodiff", []string{mdFile}, "", "", "spec", charter.TargetSpec, evidence.ModeBAR, nil},
		{"spec_go_norepo_nodiff", []string{goFile}, "", "", "spec", charter.TargetSpec, evidence.ModeBAR, nil},
		{"spec_md_repo_nodiff", []string{mdFile}, "", "/repo", "spec", charter.TargetSpec, evidence.ModeCAR, nil},
		{"spec_md_norepo_diff_rejected", []string{mdFile}, "working", "", "spec", "", "", secerr.ErrValidation},
		{"spec_md_repo_diff_rejected", []string{mdFile}, "working", "/repo", "spec", "", "", secerr.ErrValidation},

		// Explicit "copy" (forbids diff)
		{"copy_md_norepo_nodiff", []string{mdFile}, "", "", "copy", charter.TargetCopy, evidence.ModeBAR, nil},
		{"copy_md_repo_nodiff", []string{mdFile}, "", "/repo", "copy", charter.TargetCopy, evidence.ModeCAR, nil},
		{"copy_md_norepo_diff_rejected", []string{mdFile}, "working", "", "copy", "", "", secerr.ErrValidation},
		{"copy_md_repo_diff_rejected", []string{mdFile}, "working", "/repo", "copy", "", "", secerr.ErrValidation},

		// Invalid "blog" rejected across all repo/diff combos
		{"blog_norepo_nodiff_rejected", []string{mdFile}, "", "", "blog", "", "", secerr.ErrValidation},
		{"blog_repo_nodiff_rejected", []string{mdFile}, "", "/repo", "blog", "", "", secerr.ErrValidation},
		{"blog_norepo_diff_rejected", []string{mdFile}, "working", "", "blog", "", "", secerr.ErrValidation},
		{"blog_repo_diff_rejected", []string{mdFile}, "working", "/repo", "blog", "", "", secerr.ErrValidation},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ClassifyInputsWithKind(tc.targets, tc.diffSpec, tc.repoRoot, tc.kind)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("ClassifyInputsWithKind() err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ClassifyInputsWithKind() unexpected err: %v", err)
			}
			if got.TargetKind != tc.wantKind || got.RecommendedMode != tc.wantMode {
				t.Fatalf("ClassifyInputsWithKind() = (%q, %q), want (%q, %q)", got.TargetKind, got.RecommendedMode, tc.wantKind, tc.wantMode)
			}

			// Pin "" and "auto" rows to exact parity with ClassifyInputsWithRepo.
			if tc.kind == "" || tc.kind == "auto" {
				legacy, lerr := ClassifyInputsWithRepo(tc.targets, tc.diffSpec, tc.repoRoot)
				if lerr != nil {
					t.Fatalf("ClassifyInputsWithRepo() unexpected err: %v", lerr)
				}
				if got != legacy {
					t.Fatalf("parity drift vs ClassifyInputsWithRepo: got %+v, legacy %+v", got, legacy)
				}
			}
		})
	}
}

func TestEstimate_TargetCopySelectionAndIsolation(t *testing.T) {
	builtins, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins(): %v", err)
	}

	findInAll := func(res Result, id string) (Selection, bool) {
		if sel, ok := findSelection(res.Selected, id); ok {
			return sel, true
		}
		return findSelection(res.Skipped, id)
	}

	t.Run("a_novel_chapter_selects_commercial_and_hostile_reader_not_game_or_code", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-chapter1.md": {
				role:    evidence.RoleTarget,
				content: []byte("Chapter 1: she looked around the room and picked up the item. The protagonist faced the faction.\n"),
			},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeBAR,
			TargetKind:   charter.TargetCopy,
			Catalog:      builtins,
			MaxReviewers: 10, // No slot-cap masking!
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}

		wantSelected := []string{
			"copy-ai-tells",
			"copy-continuity-canon",
			"copy-narrative-coherence",
			"copy-prose-craft",
			"copy-commercial-viability",
			"copy-hostile-reader",
		}
		gotIDs := selectedIDs(res)
		for _, id := range wantSelected {
			if !slices.Contains(gotIDs, id) {
				t.Errorf("expected %q in selected, got %v", id, gotIDs)
			}
		}
		if len(gotIDs) != len(wantSelected) {
			t.Errorf("selected len = %d (%v), want %d (%v)", len(gotIDs), gotIDs, len(wantSelected), wantSelected)
		}
		if _, ok := findSelection(res.Selected, "copy-interactive-game"); ok {
			t.Fatalf("copy-interactive-game must NOT be selected on novel chapter; selected=%v", gotIDs)
		}
		if gameSel, ok := findInAll(res, "copy-interactive-game"); !ok {
			t.Fatalf("expected copy-interactive-game in Skipped")
		} else if len(gameSel.MatchedSignals) != 0 {
			t.Fatalf("copy-interactive-game must have zero matched signals on novel chapter, got %v", gameSel.MatchedSignals)
		}
		for _, sel := range res.Selected {
			if !strings.HasPrefix(sel.CharterID, "copy-") {
				t.Errorf("non-copy charter %q leaked into TargetCopy selection", sel.CharterID)
			}
		}
	})

	t.Run("b_dogmud_game_copy_selects_interactive_game_only", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-tavern.md": {
				role:    evidence.RoleTarget,
				content: []byte("The grizzled tavern NPC offers a quest to recover a stolen iron sword for your inventory.\n"),
			},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeBAR,
			TargetKind:   charter.TargetCopy,
			Catalog:      builtins,
			MaxReviewers: 10,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		gotIDs := selectedIDs(res)
		if _, ok := findSelection(res.Selected, "copy-interactive-game"); !ok {
			t.Fatalf("expected copy-interactive-game to be selected; got %v", gotIDs)
		}
		if _, ok := findSelection(res.Selected, "copy-commercial-viability"); ok {
			t.Fatalf("copy-commercial-viability must NOT be selected on DOGMud fixture; got %v", gotIDs)
		}
		if _, ok := findSelection(res.Selected, "copy-hostile-reader"); ok {
			t.Fatalf("copy-hostile-reader must NOT be selected on DOGMud fixture; got %v", gotIDs)
		}
		if len(gotIDs) != 5 {
			t.Fatalf("expected 4 Core + copy-interactive-game (5 total), got %v", gotIDs)
		}
	})

	t.Run("c_zero_signal_prose_selects_4_core_only", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-scene.md": {
				role:    evidence.RoleTarget,
				content: []byte("Rain tapped against the brass window latch while Mara folded the damp map twice.\n"),
			},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeBAR,
			TargetKind:   charter.TargetCopy,
			Catalog:      builtins,
			MaxReviewers: 6,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		want := []string{
			"copy-ai-tells",
			"copy-continuity-canon",
			"copy-narrative-coherence",
			"copy-prose-craft",
		}
		if !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("zero-signal prose selected %v, want %v", selectedIDs(res), want)
		}
	})

	t.Run("d_max_reviewers_2_keeps_copy_ai_tells_first", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-scene.md": {
				role:    evidence.RoleTarget,
				content: []byte("Chapter 1 introduces the protagonist and the quest.\n"),
			},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeBAR,
			TargetKind:   charter.TargetCopy,
			Catalog:      builtins,
			MaxReviewers: 2,
		})
		if err != nil {
			t.Fatalf("Estimate(): %v", err)
		}
		want := []string{"copy-ai-tells", "copy-continuity-canon"}
		if !reflect.DeepEqual(selectedIDs(res), want) {
			t.Fatalf("max_reviewers=2 selected %v, want %v", selectedIDs(res), want)
		}
	})

	t.Run("e_score_and_repo_tiebreak_ordering", func(t *testing.T) {
		// Higher score wins slot 5: copy-hostile-reader (later in catalog) matches 3 signals
		// vs copy-commercial-viability (earlier in catalog) matching 1 signal.
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-draft.md": {
				role:    evidence.RoleTarget,
				content: []byte("Chapter 1 expands the lore, faction politics, and backstory of the realm.\n"),
			},
		})
		res, err := Estimate(Request{
			Workspace:    ws,
			Mode:         evidence.ModeBAR,
			TargetKind:   charter.TargetCopy,
			Catalog:      builtins,
			MaxReviewers: 5,
		})
		if err != nil {
			t.Fatalf("Estimate(score): %v", err)
		}
		got := selectedIDs(res)
		if len(got) != 5 || got[4] != "copy-hostile-reader" {
			t.Fatalf("higher-scoring specialist should win slot 5: got %v", got)
		}

		// Tiebreak: repo-local targets: copy specialist tying a built-in specialist (1 match each) wins slot 5.
		catalogWithRepo := append([]charter.Charter(nil), builtins...)
		catalogWithRepo = append(catalogWithRepo, charter.Charter{
			ID:                "repo-copy-specialist",
			Name:              "Repo Copy Specialist",
			Group:             charter.GroupSpecialist,
			Targets:           charter.TargetCopy,
			Source:            charter.SourceRepo,
			Mission:           "Check repo-specific copy rules.",
			KeyQuestion:       "Does the copy match house conventions?",
			Exclusions:        []string{"None."},
			ActivationSignals: []string{"house-lore"},
			Checklist:         []string{"Verify house conventions."},
		})
		wsTie := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-draft.md": {
				role:    evidence.RoleTarget,
				content: []byte("Chapter 1 mentions house-lore briefly.\n"),
			},
		})
		resTie, err := Estimate(Request{
			Workspace:    wsTie,
			Mode:         evidence.ModeCAR,
			TargetKind:   charter.TargetCopy,
			Catalog:      catalogWithRepo,
			MaxReviewers: 5,
		})
		if err != nil {
			t.Fatalf("Estimate(tiebreak): %v", err)
		}
		gotTie := selectedIDs(resTie)
		if len(gotTie) != 5 || gotTie[4] != "repo-copy-specialist" {
			t.Fatalf("SourceRepo specialist should win tiebreak on slot 5: got %v", gotTie)
		}
	})

	t.Run("f_multiword_and_path_signals", func(t *testing.T) {
		cases := []struct {
			name            string
			origTargets     []string
			content         string
			wantSpecialist  string
			wantSignal      string
		}{
			{
				name:           "room description -> copy-interactive-game",
				content:        "Draft the room description for the flooded cellar.\n",
				wantSpecialist: "copy-interactive-game",
				wantSignal:     "room description",
			},
			{
				name:           "magic system -> copy-hostile-reader",
				content:        "The magic system relies on resonant glass shards.\n",
				wantSpecialist: "copy-hostile-reader",
				wantSignal:     "magic system",
			},
			{
				name:           "query letter -> copy-commercial-viability",
				content:        "Here is the draft query letter for literary agents.\n",
				wantSpecialist: "copy-commercial-viability",
				wantSignal:     "query letter",
			},
			{
				name:           "quests/ path -> copy-interactive-game",
				origTargets:    []string{"quests/intro.md"},
				content:        "Rain fell softly on the cobbles.\n",
				wantSpecialist: "copy-interactive-game",
				wantSignal:     "quests/",
			},
			{
				name:           "world/ path -> copy-interactive-game",
				origTargets:    []string{"world/harbor.md"},
				content:        "Salt spray drifted over the pier.\n",
				wantSpecialist: "copy-interactive-game",
				wantSignal:     "world/",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
					role    string
					content []byte
				}{
					"targets/01-copy.md": {
						role:    evidence.RoleTarget,
						content: []byte(tc.content),
					},
				})
				res, err := Estimate(Request{
					Workspace:       ws,
					Mode:            evidence.ModeBAR,
					TargetKind:      charter.TargetCopy,
					Catalog:         builtins,
					MaxReviewers:    10,
					OriginalTargets: tc.origTargets,
				})
				if err != nil {
					t.Fatalf("Estimate(): %v", err)
				}
				sel, ok := findSelection(res.Selected, tc.wantSpecialist)
				if !ok {
					t.Fatalf("expected %q selected, got %v", tc.wantSpecialist, selectedIDs(res))
				}
				if !slices.Contains(sel.MatchedSignals, tc.wantSignal) {
					t.Fatalf("%q matched %v, want signal %q", tc.wantSpecialist, sel.MatchedSignals, tc.wantSignal)
				}
			})
		}
	})

	t.Run("g_incompatible_single_and_mixed_explicit_charters_fail_closed", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-draft.md": {
				role:    evidence.RoleTarget,
				content: []byte("Plain prose.\n"),
			},
		})
		badCases := []struct {
			name       string
			targetKind charter.TargetKind
			explicit   []string
		}{
			{"security-abuse on copy", charter.TargetCopy, []string{"security-abuse"}},
			{"copy-ai-tells on spec", charter.TargetSpec, []string{"copy-ai-tells"}},
			{"mixed on copy", charter.TargetCopy, []string{"copy-ai-tells", "security-abuse"}},
			{"mixed on spec", charter.TargetSpec, []string{"copy-ai-tells", "security-abuse"}},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := Estimate(Request{
					Workspace:        ws,
					Mode:             evidence.ModeBAR,
					TargetKind:       tc.targetKind,
					Catalog:          builtins,
					MaxReviewers:     6,
					ExplicitCharters: tc.explicit,
				})
				if !errors.Is(err, secerr.ErrValidation) {
					t.Fatalf("Estimate(%s) err = %v, want ErrValidation", tc.name, err)
				}
			})
		}
	})

	t.Run("h_target_copy_sanitizes_host_paths_while_preserving_in_repo_relative_segments", func(t *testing.T) {
		ws := makeSyntheticWorkspace(t, evidence.ModeBAR, map[string]struct {
			role    string
			content []byte
		}{
			"targets/01-ch1.md": {
				role:    evidence.RoleTarget,
				content: []byte("Rain tapped against the brass window latch while Mara folded the damp map twice.\n"),
			},
		})

		// Negative tests: absolute host paths outside any repo (POSIX and Windows)
		// must NOT trigger copy-interactive-game or leak host ancestor dirs into SignalContexts.
		for _, hostTarget := range []string{"/home/alice/world/ch1.md", `C:\Users\alice\world\ch1.md`} {
			res, err := Estimate(Request{
				Workspace:       ws,
				OriginalTargets: []string{hostTarget},
				Mode:            evidence.ModeBAR,
				TargetKind:      charter.TargetCopy,
				Catalog:         builtins,
				MaxReviewers:    10,
			})
			if err != nil {
				t.Fatalf("Estimate(%q): %v", hostTarget, err)
			}
			if _, ok := findSelection(res.Selected, "copy-interactive-game"); ok {
				t.Fatalf("host path %q must NOT activate copy-interactive-game; selected=%v", hostTarget, selectedIDs(res))
			}
			for _, sc := range res.SignalContexts {
				if strings.Contains(sc.Context, "/home/alice/world") || strings.Contains(sc.Context, "Users/alice/world") {
					t.Fatalf("host path %q leaked into SignalContexts: %+v", hostTarget, sc)
				}
			}
		}

		// Positive tests: repo-relative quests/goblin.md and absolute path inside RepoRoot
		// MUST still select copy-interactive-game without leaking host ancestor dirs.
		posCases := []struct {
			name     string
			repoRoot string
			target   string
		}{
			{"repo_relative", "", "quests/goblin.md"},
			{"abs_inside_posix_repo", "/home/alice/mygame", "/home/alice/mygame/quests/goblin.md"},
			{"abs_inside_windows_repo", `C:\Users\alice\mygame`, `C:\Users\alice\mygame\quests\goblin.md`},
		}
		for _, tc := range posCases {
			t.Run(tc.name, func(t *testing.T) {
				res, err := Estimate(Request{
					Workspace:       ws,
					OriginalTargets: []string{tc.target},
					RepoRoot:        tc.repoRoot,
					Mode:            evidence.ModeCAR,
					TargetKind:      charter.TargetCopy,
					Catalog:         builtins,
					MaxReviewers:    10,
				})
				if err != nil {
					t.Fatalf("Estimate(%s): %v", tc.name, err)
				}
				sel, ok := findSelection(res.Selected, "copy-interactive-game")
				if !ok {
					t.Fatalf("%s: expected copy-interactive-game selected, got %v", tc.name, selectedIDs(res))
				}
				if !slices.Contains(sel.MatchedSignals, "quests/") {
					t.Fatalf("%s: expected quests/ in MatchedSignals, got %v", tc.name, sel.MatchedSignals)
				}
				for _, sc := range res.SignalContexts {
					if strings.Contains(sc.Context, "/home/alice/mygame") || strings.Contains(sc.Context, "Users/alice/mygame") {
						t.Fatalf("%s: host repo root leaked into SignalContexts: %+v", tc.name, sc)
					}
				}
			})
		}
	})
}

func TestProductUXDesign_UISignalsPositiveAndNegative(t *testing.T) {
	builtins := loadBuiltinsOrFatal(t)

	// Direct assertion that "aria-label" is present in product-ux-design.yaml ActivationSignals.
	var uxCharter *charter.Charter
	for i := range builtins {
		if builtins[i].ID == "product-ux-design" {
			uxCharter = &builtins[i]
			break
		}
	}
	if uxCharter == nil {
		t.Fatalf("product-ux-design builtin charter not found")
	}
	if !slices.Contains(uxCharter.ActivationSignals, "aria-label") {
		t.Fatalf("expected product-ux-design.yaml ActivationSignals to contain %q, got %v", "aria-label", uxCharter.ActivationSignals)
	}

	positiveCases := []struct {
		name       string
		targetKind charter.TargetKind
		mode       evidence.Mode
		relPath    string
		content    string
		wantSignal string
	}{
		{
			name:       "button",
			targetKind: charter.TargetCode,
			mode:       evidence.ModeCAR,
			relPath:    "targets/01-modal.go",
			content:    "package modal\n// Add a confirm button to the modal.\n",
			wantSignal: "button",
		},
		{
			name:       "buttons_and_menus_spec",
			targetKind: charter.TargetSpec,
			mode:       evidence.ModeBAR,
			relPath:    "targets/01-plan.md",
			content:    "# Plan\nAdd two buttons to the inventory menus.\n",
			wantSignal: "buttons",
		},
		{
			name:       "aria",
			targetKind: charter.TargetCode,
			mode:       evidence.ModeCAR,
			relPath:    "targets/01-toggle.go",
			content:    "package toggle\n// Ensure aria attributes reflect the expanded state.\n",
			wantSignal: "aria",
		},
		{
			name:       "aria-label_spec",
			targetKind: charter.TargetSpec,
			mode:       evidence.ModeBAR,
			relPath:    "targets/01-plan.md",
			content:    "# Plan\nSet aria-label on icon-only controls.\n",
			wantSignal: "aria-label",
		},
		{
			name:       "ui_labels",
			targetKind: charter.TargetCode,
			mode:       evidence.ModeCAR,
			relPath:    "targets/01-status.go",
			content:    "package status\n// Refine the UI labels shown on the status bar.\n",
			wantSignal: "ui labels",
		},
	}

	for _, tc := range positiveCases {
		t.Run("positive_"+tc.name, func(t *testing.T) {
			ws := makeSyntheticWorkspace(t, tc.mode, map[string]struct {
				role    string
				content []byte
			}{
				tc.relPath: {
					role:    evidence.RoleTarget,
					content: []byte(tc.content),
				},
			})
			res, err := Estimate(Request{
				Workspace:    ws,
				Mode:         tc.mode,
				TargetKind:   tc.targetKind,
				Catalog:      builtins,
				MaxReviewers: 6,
			})
			if err != nil {
				t.Fatalf("Estimate(%s): %v", tc.name, err)
			}
			sel, ok := findSelection(res.Selected, "product-ux-design")
			if !ok {
				t.Fatalf("expected product-ux-design to activate for %q, selected=%v", tc.content, selectedIDs(res))
			}
			if !slices.Contains(sel.MatchedSignals, tc.wantSignal) {
				t.Fatalf("expected product-ux-design matched signals to contain %q, got %v", tc.wantSignal, sel.MatchedSignals)
			}
		})
	}

	// Negative cases run under TargetCode (strict 1-signal threshold) so even a single
	// false-positive signal match cannot be masked by the TargetSpec 2-signal threshold.
	negativeCases := []struct {
		name    string
		content string
	}{
		{"environment_variable", "package cfg\n// Read the port from an environment variable on startup.\n"},
		{"enum_variant", "package kind\n// Handle every enum variant exhaustively in the switch.\n"},
		{"prometheus_metric_labels", "package metrics\n// Attach service name to Prometheus metric labels.\n"},
	}

	for _, tc := range negativeCases {
		t.Run("negative_"+tc.name, func(t *testing.T) {
			ws := makeSyntheticWorkspace(t, evidence.ModeCAR, map[string]struct {
				role    string
				content []byte
			}{
				"targets/01-code.go": {
					role:    evidence.RoleTarget,
					content: []byte(tc.content),
				},
			})
			res, err := Estimate(Request{
				Workspace:    ws,
				Mode:         evidence.ModeCAR,
				TargetKind:   charter.TargetCode,
				Catalog:      builtins,
				MaxReviewers: 6,
			})
			if err != nil {
				t.Fatalf("Estimate(%s): %v", tc.name, err)
			}
			if sel, ok := findSelection(res.Selected, "product-ux-design"); ok {
				t.Fatalf("expected product-ux-design NOT to activate for %q, matched signals=%v", tc.content, sel.MatchedSignals)
			}
		})
	}
}
