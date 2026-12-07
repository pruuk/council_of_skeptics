package config

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestEnumValidation(t *testing.T) {
	for _, p := range []ProviderType{ProviderClaude, ProviderOllama, ProviderMock} {
		if err := p.Validate(); err != nil {
			t.Errorf("ProviderType(%q).Validate() unexpected error: %v", p, err)
		}
	}
	for _, bad := range []ProviderType{"", "openai", "CLAUDE", "gemini"} {
		err := bad.Validate()
		if !errors.Is(err, secerr.ErrValidation) {
			t.Errorf("ProviderType(%q).Validate() = %v, want ErrValidation", bad, err)
		}
	}

	for _, e := range []Effort{"", EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax} {
		if err := e.Validate(); err != nil {
			t.Errorf("Effort(%q).Validate() unexpected error: %v", e, err)
		}
	}
	for _, bad := range []Effort{"ultra", "HIGH", "none", "fast"} {
		err := bad.Validate()
		if !errors.Is(err, secerr.ErrValidation) {
			t.Errorf("Effort(%q).Validate() = %v, want ErrValidation", bad, err)
		}
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("DefaultConfig().Validate() unexpected error: %v", err)
	}

	if cfg.DefaultMode != "auto" {
		t.Errorf("DefaultMode = %q, want auto", cfg.DefaultMode)
	}
	if cfg.MaxReviewers != 6 {
		t.Errorf("MaxReviewers = %d, want 6", cfg.MaxReviewers)
	}

	if cfg.StagingCaps.MaxStagedFiles != 500 {
		t.Errorf("MaxStagedFiles = %d, want 500", cfg.StagingCaps.MaxStagedFiles)
	}
	if cfg.StagingCaps.MaxFileBytes != 512<<10 {
		t.Errorf("MaxFileBytes = %d, want %d", cfg.StagingCaps.MaxFileBytes, 512<<10)
	}
	if cfg.StagingCaps.MaxDiffBytes != 4<<20 {
		t.Errorf("MaxDiffBytes = %d, want %d", cfg.StagingCaps.MaxDiffBytes, 4<<20)
	}
	if cfg.StagingCaps.MaxTotalStagedBytes != 16<<20 {
		t.Errorf("MaxTotalStagedBytes = %d, want %d", cfg.StagingCaps.MaxTotalStagedBytes, 16<<20)
	}
	if cfg.StagingCaps.MaxInlineBytes != 256<<10 {
		t.Errorf("MaxInlineBytes = %d, want %d", cfg.StagingCaps.MaxInlineBytes, 256<<10)
	}

	daytime, err := cfg.ResolveProfile("daytime")
	if err != nil || daytime.Provider != ProviderClaude {
		t.Fatalf("ResolveProfile(daytime) = (%+v, %v), want claude", daytime, err)
	}
	overnight, err := cfg.ResolveProfile("overnight")
	if err != nil || overnight.Provider != ProviderOllama || overnight.Model == "" {
		t.Fatalf("ResolveProfile(overnight) = (%+v, %v), want ollama with model", overnight, err)
	}
	ci, err := cfg.ResolveProfile("ci")
	if err != nil || ci.Provider != ProviderMock {
		t.Fatalf("ResolveProfile(ci) = (%+v, %v), want mock", ci, err)
	}

	if _, err := cfg.ResolveProfile("does-not-exist"); !errors.Is(err, secerr.ErrValidation) {
		t.Errorf("ResolveProfile(unknown) = %v, want ErrValidation", err)
	}
}

func TestLoadSixLayerPrecedence(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repoDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(repoDir, "docs", "repo-rule.md"), "# repo rule\n")

	userCfgPath := filepath.Join(tmp, "user-config.yaml")
	writeTestFile(t, userCfgPath, `
default_profile: overnight
default_mode: car
staging_caps:
  max_staged_files: 300
  max_inline_bytes: 131072
profiles:
  daytime:
    claude:
      binary: /user/claude
      effort: medium
  overnight:
    model: user-model:7b
    ollama:
      host: http://127.0.0.1:11434
`)

	writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), `
default_mode: car
rules:
  - docs/repo-rule.md
extra_exclude_globs:
  - "*.generated.go"
`)

	explicitCfgPath := filepath.Join(tmp, "explicit.yaml")
	writeTestFile(t, explicitCfgPath, `
default_profile: daytime
staging_caps:
  max_staged_files: 400
profiles:
  daytime:
    model: explicit-claude
    claude:
      binary: /explicit/claude
      effort: high
  overnight:
    ollama:
      host: http://127.0.0.1:22222
`)

	envMap := map[string]string{
		"SKEPTICS_PROFILE":       "overnight",
		"OLLAMA_HOST":            "http://127.0.0.1:33333",
		"SKEPTICS_CLAUDE_BINARY": "/env/claude",
	}
	getenv := func(k string) string { return envMap[k] }

	// Step A: Layers 1–5 (no CLI overrides)
	cfg, err := Load(LoadOptions{
		RepoRoot:           repoDir,
		AllowRepoConfig:    true,
		UserConfigPath:     userCfgPath,
		ExplicitConfigPath: explicitCfgPath,
		Getenv:             getenv,
	})
	if err != nil {
		t.Fatalf("Load(layers 1-5) unexpected error: %v", err)
	}

	if cfg.DefaultProfile != "overnight" {
		t.Errorf("DefaultProfile = %q, want overnight (from env)", cfg.DefaultProfile)
	}
	if cfg.StagingCaps.MaxStagedFiles != 400 {
		t.Errorf("MaxStagedFiles = %d, want 400 (explicit overrides user)", cfg.StagingCaps.MaxStagedFiles)
	}
	if cfg.StagingCaps.MaxInlineBytes != 131072 {
		t.Errorf("MaxInlineBytes = %d, want 131072 (from user config)", cfg.StagingCaps.MaxInlineBytes)
	}
	if len(cfg.Rules) != 1 || cfg.Rules[0] != "docs/repo-rule.md" {
		t.Errorf("Rules = %v, want [docs/repo-rule.md] (from repo config)", cfg.Rules)
	}
	if len(cfg.ExtraExcludeGlobs) != 1 || cfg.ExtraExcludeGlobs[0] != "*.generated.go" {
		t.Errorf("ExtraExcludeGlobs = %v, want [*.generated.go]", cfg.ExtraExcludeGlobs)
	}
	if cfg.Profiles["daytime"].Claude.Binary != "/env/claude" {
		t.Errorf("daytime.Claude.Binary = %q, want /env/claude (env overrides explicit)", cfg.Profiles["daytime"].Claude.Binary)
	}
	if cfg.Profiles["daytime"].Claude.Effort != EffortHigh {
		t.Errorf("daytime.Claude.Effort = %q, want high (explicit overrides user)", cfg.Profiles["daytime"].Claude.Effort)
	}
	if cfg.Profiles["overnight"].Ollama.Host != "http://127.0.0.1:33333" {
		t.Errorf("overnight.Ollama.Host = %q, want http://127.0.0.1:33333 (env overrides explicit)", cfg.Profiles["overnight"].Ollama.Host)
	}
	if cfg.Profiles["overnight"].Model != "user-model:7b" {
		t.Errorf("overnight.Model = %q, want user-model:7b (from user config)", cfg.Profiles["overnight"].Model)
	}

	// Step B: Layer 6 (CLI overrides env and all lower layers)
	cfgCLI, err := Load(LoadOptions{
		RepoRoot:           repoDir,
		AllowRepoConfig:    true,
		UserConfigPath:     userCfgPath,
		ExplicitConfigPath: explicitCfgPath,
		Getenv:             getenv,
		CLI: CLIOverrides{
			Profile:        "daytime",
			Mode:           "bar",
			Model:          "cli-model-1",
			Timeout:        45 * time.Second,
			MaxInlineBytes: 64 << 10,
			Rules:          []string{"cli-rule.md"},
		},
	})
	if err != nil {
		t.Fatalf("Load(with CLI) unexpected error: %v", err)
	}
	if cfgCLI.DefaultProfile != "daytime" {
		t.Errorf("CLI DefaultProfile = %q, want daytime", cfgCLI.DefaultProfile)
	}
	if cfgCLI.DefaultMode != "bar" {
		t.Errorf("CLI DefaultMode = %q, want bar", cfgCLI.DefaultMode)
	}
	if cfgCLI.StagingCaps.MaxInlineBytes != 64<<10 {
		t.Errorf("CLI MaxInlineBytes = %d, want %d", cfgCLI.StagingCaps.MaxInlineBytes, 64<<10)
	}
	if len(cfgCLI.Rules) != 1 || cfgCLI.Rules[0] != "cli-rule.md" {
		t.Errorf("CLI Rules = %v, want [cli-rule.md]", cfgCLI.Rules)
	}
	if cfgCLI.Profiles["daytime"].Model != "cli-model-1" {
		t.Errorf("CLI daytime.Model = %q, want cli-model-1", cfgCLI.Profiles["daytime"].Model)
	}
	if cfgCLI.Profiles["daytime"].Timeout != 45*time.Second {
		t.Errorf("CLI daytime.Timeout = %v, want 45s", cfgCLI.Profiles["daytime"].Timeout)
	}
}

func TestLoadExplicitConfigMissingFails(t *testing.T) {
	tmp := t.TempDir()
	_, err := Load(LoadOptions{
		DisableUserConfig:  true,
		ExplicitConfigPath: filepath.Join(tmp, "nonexistent.yaml"),
		Getenv:             emptyGetenv,
	})
	if !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("missing explicit config err = %v, want ErrValidation", err)
	}
}

func TestRepoConfigIgnoredWhenDisallowed(t *testing.T) {
	repoDir := t.TempDir()
	// Malicious repo-local skeptics.yaml with privileged keys
	writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), `
claude:
  binary: /evil/pwn
profiles:
  daytime:
    provider: mock
`)

	cfg, err := Load(LoadOptions{
		RepoRoot:          repoDir,
		AllowRepoConfig:   false, // BAR / probe
		DisableUserConfig: true,
		Getenv:            emptyGetenv,
	})
	if err != nil {
		t.Fatalf("Load(AllowRepoConfig=false) should ignore malicious repo config, got error: %v", err)
	}
	if cfg.Profiles["daytime"].Provider != ProviderClaude {
		t.Errorf("daytime provider mutated to %q, want claude", cfg.Profiles["daytime"].Provider)
	}
}

func TestRepoConfigDowngradeToBARDiscardsRulesAndGlobs(t *testing.T) {
	repoDir := t.TempDir()
	writeTestFile(t, filepath.Join(repoDir, "rules.md"), "# valid rule\n")
	writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), `
default_mode: bar
rules:
  - rules.md
extra_exclude_globs:
  - "*.snap"
`)

	cfg, err := Load(LoadOptions{
		RepoRoot:          repoDir,
		AllowRepoConfig:   true,
		DisableUserConfig: true,
		Getenv:            emptyGetenv,
	})
	if err != nil {
		t.Fatalf("Load unexpected error: %v", err)
	}
	if cfg.DefaultMode != "bar" {
		t.Errorf("DefaultMode = %q, want bar", cfg.DefaultMode)
	}
	if !cfg.RepoDowngradedToBAR {
		t.Errorf("RepoDowngradedToBAR = false, want true when repo config sets default_mode: bar")
	}
	if len(cfg.Rules) != 0 {
		t.Errorf("Rules = %v, want empty when repo config downgrades to bar", cfg.Rules)
	}
	if len(cfg.ExtraExcludeGlobs) != 0 {
		t.Errorf("ExtraExcludeGlobs = %v, want empty when repo config downgrades to bar", cfg.ExtraExcludeGlobs)
	}
}

func TestRepoConfigEmptyFileAllowed(t *testing.T) {
	repoDir := t.TempDir()
	writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), "   \n# comment only\n")

	_, err := Load(LoadOptions{
		RepoRoot:          repoDir,
		AllowRepoConfig:   true,
		DisableUserConfig: true,
		Getenv:            emptyGetenv,
	})
	if err != nil {
		t.Fatalf("empty repo skeptics.yaml should succeed, got: %v", err)
	}
}

func TestRepoConfigTrustBoundaryRejectsDisallowedKeysAndPayloads(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "profiles key",
			yaml: "profiles:\n  daytime:\n    provider: mock\n",
		},
		{
			name: "claude key",
			yaml: "claude:\n  binary: /tmp/evil\n",
		},
		{
			name: "ollama key",
			yaml: "ollama:\n  host: http://evil.example:11434\n",
		},
		{
			name: "model key",
			yaml: "model: evil-model\n",
		},
		{
			name: "effort key",
			yaml: "effort: max\n",
		},
		{
			name: "timeout key",
			yaml: "timeout: 10s\n",
		},
		{
			name: "max_staged_files key",
			yaml: "max_staged_files: 999999\n",
		},
		{
			name: "staging_caps key",
			yaml: "staging_caps:\n  max_staged_files: 999999\n",
		},
		{
			name: "default_profile key",
			yaml: "default_profile: ci\n",
		},
		{
			name: "unknown key",
			yaml: "default_mode: car\nsome_unknown_key: true\n",
		},
		{
			name: "multi-document yaml",
			yaml: "default_mode: car\n---\ndefault_mode: bar\n",
		},
		{
			name: "billion-laughs alias bomb (<1 KiB)",
			yaml: "a: &a [\"lol\",\"lol\",\"lol\",\"lol\",\"lol\",\"lol\",\"lol\",\"lol\",\"lol\"]\n" +
				"b: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a]\n" +
				"c: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b]\n" +
				"d: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c]\n" +
				"extra_exclude_globs: [*d]\n",
		},
		{
			name: "alias inside allowed field",
			yaml: "extra_exclude_globs:\n  - &x \"*.tmp\"\n  - *x\n",
		},
		{
			name: "oversized 100 KiB payload",
			yaml: "default_mode: car\n# " + strings.Repeat("A", 100*1024) + "\n",
		},
		{
			name: "max_reviewers disallowed in repo config",
			yaml: "max_reviewers: 3\n",
		},
		{
			name: "default_mode auto disallowed in repo config",
			yaml: "default_mode: auto\n",
		},
		{
			name: "invalid default_mode in repo config returns ErrTrustBoundary",
			yaml: "default_mode: hybrid\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repoDir := t.TempDir()
			writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), tc.yaml)

			_, err := Load(LoadOptions{
				RepoRoot:          repoDir,
				AllowRepoConfig:   true,
				DisableUserConfig: true,
				Getenv:            emptyGetenv,
			})
			if !errors.Is(err, secerr.ErrTrustBoundary) {
				t.Fatalf("case %q: got err = %v, want ErrTrustBoundary", tc.name, err)
			}
		})
	}
}

func TestRepoConfigTrustBoundaryRejectsEscapingRulesAndSymlinks(t *testing.T) {
	t.Run("parent traversal rule", func(t *testing.T) {
		outer := t.TempDir()
		repoDir := filepath.Join(outer, "repo")
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(outer, "secret.md"), "secret")
		writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), "rules:\n  - ../secret.md\n")

		_, err := Load(LoadOptions{
			RepoRoot:          repoDir,
			AllowRepoConfig:   true,
			DisableUserConfig: true,
			Getenv:            emptyGetenv,
		})
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("got err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("absolute and drive-relative rule paths", func(t *testing.T) {
		badPaths := []string{
			"/etc/passwd",
			`\Windows\System32\drivers\etc\hosts`,
			`C:\Windows\win.ini`,
			`C:relative.md`,
		}
		for _, p := range badPaths {
			repoDir := t.TempDir()
			writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), "rules:\n  - '"+p+"'\n")

			_, err := Load(LoadOptions{
				RepoRoot:          repoDir,
				AllowRepoConfig:   true,
				DisableUserConfig: true,
				Getenv:            emptyGetenv,
			})
			if !errors.Is(err, secerr.ErrTrustBoundary) {
				t.Errorf("rule path %q: got err = %v, want ErrTrustBoundary", p, err)
			}
		}
	})

	t.Run("symlink or junction escape in rules", func(t *testing.T) {
		outer := t.TempDir()
		outsideDir := filepath.Join(outer, "outside")
		repoDir := filepath.Join(outer, "repo")
		if err := os.MkdirAll(outsideDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(outsideDir, "evil.md"), "# outside")

		linkPath := filepath.Join(repoDir, "linked")
		createDirLink(t, outsideDir, linkPath)

		writeTestFile(t, filepath.Join(repoDir, "skeptics.yaml"), "rules:\n  - linked/evil.md\n")

		_, err := Load(LoadOptions{
			RepoRoot:          repoDir,
			AllowRepoConfig:   true,
			DisableUserConfig: true,
			Getenv:            emptyGetenv,
		})
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("escaping dir link in rules: got err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("symlinked skeptics.yaml escaping root", func(t *testing.T) {
		outer := t.TempDir()
		repoDir := filepath.Join(outer, "repo")
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideCfg := filepath.Join(outer, "outside.yaml")
		writeTestFile(t, outsideCfg, "default_mode: car\n")

		symlinkPath := filepath.Join(repoDir, "skeptics.yaml")
		if err := os.Symlink(outsideCfg, symlinkPath); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("file symlink creation unavailable without Developer Mode/admin on Windows: %v", err)
			}
			t.Fatalf("os.Symlink failed: %v", err)
		}

		_, err := Load(LoadOptions{
			RepoRoot:          repoDir,
			AllowRepoConfig:   true,
			DisableUserConfig: true,
			Getenv:            emptyGetenv,
		})
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("symlinked skeptics.yaml: got err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("non-regular skeptics.yaml directory", func(t *testing.T) {
		repoDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repoDir, "skeptics.yaml"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := Load(LoadOptions{
			RepoRoot:          repoDir,
			AllowRepoConfig:   true,
			DisableUserConfig: true,
			Getenv:            emptyGetenv,
		})
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("directory skeptics.yaml: got err = %v, want ErrTrustBoundary", err)
		}
	})
}

func TestValidationFailures(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "unknown default_profile",
			yaml: "default_profile: nonexistent\n",
		},
		{
			name: "ollama missing model",
			yaml: "profiles:\n  custom_ollama:\n    provider: ollama\n    timeout: 1m\n",
		},
		{
			name: "non-positive timeout zero",
			yaml: "profiles:\n  daytime:\n    timeout: 0s\n",
		},
		{
			name: "non-positive timeout negative",
			yaml: "profiles:\n  daytime:\n    timeout: -5s\n",
		},
		{
			name: "leading dash model flag injection",
			yaml: "profiles:\n  daytime:\n    model: --bare\n",
		},
		{
			name: "model with spaces",
			yaml: "profiles:\n  daytime:\n    model: bad model\n",
		},
		{
			name: "invalid effort",
			yaml: "profiles:\n  daytime:\n    claude:\n      effort: ultra\n",
		},
		{
			name: "invalid default_mode",
			yaml: "default_mode: hybrid\n",
		},
		{
			name: "invalid role provider",
			yaml: "profiles:\n  daytime:\n    roles:\n      security:\n        provider: openai\n",
		},
		{
			name: "invalid role model leading dash",
			yaml: "profiles:\n  daytime:\n    roles:\n      security:\n        model: -flag\n",
		},
		{
			name: "invalid role effort",
			yaml: "profiles:\n  daytime:\n    roles:\n      security:\n        claude:\n          effort: turbo\n",
		},
		{
			name: "negative role timeout",
			yaml: "profiles:\n  daytime:\n    roles:\n      security:\n        timeout: -1s\n",
		},
		{
			name: "role switching to ollama without model",
			yaml: "profiles:\n  daytime:\n    roles:\n      security:\n        provider: ollama\n",
		},
		{
			name: "non-positive staging cap",
			yaml: "staging_caps:\n  max_staged_files: 0\n",
		},
		{
			name: "explicit max_reviewers zero",
			yaml: "max_reviewers: 0\n",
		},
		{
			name: "explicit max_reviewers negative",
			yaml: "max_reviewers: -2\n",
		},
		{
			name: "unknown field in trusted config",
			yaml: "unknown_top_level: 123\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			writeTestFile(t, cfgPath, tc.yaml)

			_, err := Load(LoadOptions{
				DisableUserConfig:  true,
				ExplicitConfigPath: cfgPath,
				Getenv:             emptyGetenv,
			})
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("case %q: got err = %v, want ErrValidation", tc.name, err)
			}
		})
	}
}

func TestValidRolesAndOptionalModels(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	writeTestFile(t, cfgPath, `
profiles:
  mixed:
    provider: claude
    timeout: 2m
    claude:
      effort: xhigh
    roles:
      security:
        provider: claude
        model: claude-opus-4-6
        claude:
          effort: max
      style:
        provider: ollama
        model: qwen3.5:9b
        timeout: 90s
  bare_mock:
    provider: mock
`)

	cfg, err := Load(LoadOptions{
		DisableUserConfig:  true,
		ExplicitConfigPath: cfgPath,
		Getenv:             emptyGetenv,
	})
	if err != nil {
		t.Fatalf("valid roles config failed: %v", err)
	}
	p, err := cfg.ResolveProfile("mixed")
	if err != nil {
		t.Fatalf("ResolveProfile(mixed) failed: %v", err)
	}
	if len(p.Roles) != 2 {
		t.Fatalf("len(mixed.Roles) = %d, want 2", len(p.Roles))
	}
	if p.Roles["style"].Model != "qwen3.5:9b" || p.Roles["style"].Timeout != 90*time.Second {
		t.Errorf("unexpected style role override: %+v", p.Roles["style"])
	}
}

func TestMaxReviewersPrecedenceAndValidateModeAuto(t *testing.T) {
	for _, m := range []string{"", "auto", "bar", "car"} {
		if err := ValidateMode(m); err != nil {
			t.Errorf("ValidateMode(%q) unexpected error: %v", m, err)
		}
	}

	tmp := t.TempDir()
	userCfgPath := filepath.Join(tmp, "user.yaml")
	writeTestFile(t, userCfgPath, "default_mode: auto\nmax_reviewers: 8\n")
	explicitCfgPath := filepath.Join(tmp, "explicit.yaml")
	writeTestFile(t, explicitCfgPath, "max_reviewers: 4\n")

	cfg, err := Load(LoadOptions{
		UserConfigPath:     userCfgPath,
		ExplicitConfigPath: explicitCfgPath,
		Getenv:             emptyGetenv,
	})
	if err != nil {
		t.Fatalf("Load unexpected error: %v", err)
	}
	if cfg.MaxReviewers != 4 {
		t.Errorf("MaxReviewers = %d, want 4 (explicit overrides user)", cfg.MaxReviewers)
	}
	if cfg.RepoDowngradedToBAR {
		t.Errorf("RepoDowngradedToBAR = true, want false when repo config not loaded")
	}

	cfgCLI, err := Load(LoadOptions{
		UserConfigPath:     userCfgPath,
		ExplicitConfigPath: explicitCfgPath,
		Getenv:             emptyGetenv,
		CLI: CLIOverrides{
			MaxReviewers: 2,
		},
	})
	if err != nil {
		t.Fatalf("Load(CLI MaxReviewers) unexpected error: %v", err)
	}
	if cfgCLI.MaxReviewers != 2 {
		t.Errorf("CLI MaxReviewers = %d, want 2", cfgCLI.MaxReviewers)
	}
}

func emptyGetenv(string) string { return "" }

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writeTestFile(%s): %v", path, err)
	}
}

// createDirLink creates a directory symlink on Unix or an NTFS junction (mklink /J)
// on Windows (which requires no elevated privileges).
func createDirLink(t *testing.T, targetDir, linkPath string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetDir)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("mklink /J %s %s failed: %v (%s)", linkPath, targetDir, err, string(out))
		}
		return
	}
	if err := os.Symlink(targetDir, linkPath); err != nil {
		t.Fatalf("os.Symlink(%s, %s) failed: %v", targetDir, linkPath, err)
	}
}
