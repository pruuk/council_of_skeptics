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

	// Tier 1 (security-abuse, ruleset-compliance) must be first, ahead of Tier 2 and repo-stuffed.
	if len(res.Selected) != 6 {
		t.Fatalf("len(Selected) = %d, want 6 (got %v)", len(res.Selected), selectedIDs(res))
	}
	if res.Selected[0].CharterID != "security-abuse" || res.Selected[1].CharterID != "ruleset-compliance" {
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
	wantCap2 := []string{"security-abuse", "ruleset-compliance"}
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
				for _, ch := range compatible {
					if ch.Group != charter.GroupCore {
						continue
					}
					if ch.ID == "ruleset-compliance" && !v.hasRules && !(c.targetKind == charter.TargetSpec && (v.wantTier == ScopeStandard || v.wantTier == ScopeLarge)) {
						continue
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
			"intent-requirements",
			"ruleset-compliance",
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
			"intent-requirements",
			"ruleset-compliance",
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
