package evidence

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInlinePack_PromptSourceHeader(t *testing.T) {
	dir := t.TempDir()
	inRepoRel := "rules/01-plan.md"
	extRel := "rules/02-ext.md"
	emptyDisplayRel := "rules/03-empty.md"

	for rel, body := range map[string]string{
		inRepoRel:       "# In-Repo Rule\n",
		extRel:          "# External Rule\n",
		emptyDisplayRel: "# Empty Display Rule\n",
	} {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ws := &StagedWorkspace{
		Dir:  dir,
		Mode: ModeCAR,
		Manifest: Manifest{
			Mode: ModeCAR,
			StagedFiles: []StagedFile{
				{
					RelPath:        inRepoRel,
					Role:           RoleRules,
					Bytes:          int64(len("# In-Repo Rule\n")),
					DisplayPath:    "docs/plans/m12-plan.md",
					ExposeInPrompt: true,
				},
				{
					RelPath:        extRel,
					Role:           RoleRules,
					Bytes:          int64(len("# External Rule\n")),
					DisplayPath:    "<external>/02-ext.md",
					ExposeInPrompt: false,
				},
				{
					RelPath:        emptyDisplayRel,
					Role:           RoleRules,
					Bytes:          int64(len("# Empty Display Rule\n")),
					DisplayPath:    "",
					ExposeInPrompt: true,
				},
			},
		},
		defaultMaxInlineBytes: DefaultCaps().MaxInlineBytes,
	}

	pack, err := ws.InlinePack(64 << 10)
	if err != nil {
		t.Fatalf("InlinePack failed: %v", err)
	}

	wantInRepoHeader := "--- FILE: rules/01-plan.md (role: rules, source: docs/plans/m12-plan.md) ---"
	if !strings.Contains(pack.Text, wantInRepoHeader) {
		t.Errorf("expected in-repo rule header %q in InlinePack:\n%s", wantInRepoHeader, pack.Text)
	}

	wantExtHeader := "--- FILE: rules/02-ext.md (role: rules) ---"
	if !strings.Contains(pack.Text, wantExtHeader) {
		t.Errorf("expected external rule header %q (no source) in InlinePack:\n%s", wantExtHeader, pack.Text)
	}
	if strings.Contains(pack.Text, "<external>/02-ext.md") {
		t.Errorf("external rule DisplayPath must NOT appear in InlinePack when ExposeInPrompt=false:\n%s", pack.Text)
	}

	wantEmptyHeader := "--- FILE: rules/03-empty.md (role: rules) ---"
	if !strings.Contains(pack.Text, wantEmptyHeader) {
		t.Errorf("expected empty DisplayPath header %q (no source) in InlinePack:\n%s", wantEmptyHeader, pack.Text)
	}
}
