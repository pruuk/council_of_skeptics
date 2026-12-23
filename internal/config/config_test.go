package config

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestEnumValidation(t *testing.T) {
	for _, p := range []ProviderType{ProviderClaude, ProviderGemini, ProviderOllama, ProviderCLI, ProviderMock} {
		if err := p.Validate(); err != nil {
			t.Errorf("ProviderType(%q).Validate() unexpected error: %v", p, err)
		}
	}
	for _, bad := range []ProviderType{"", "openai", "CLAUDE", "GEMINI", "CLI"} {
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
	if cfg.MaxConcurrency != 0 {
		t.Errorf("MaxConcurrency = %d, want 0 (unset)", cfg.MaxConcurrency)
	}
	if cfg.MaxRepairRetries != 1 {
		t.Errorf("MaxRepairRetries = %d, want 1", cfg.MaxRepairRetries)
	}
	wantRetry := RetryConfig{
		MaxRetries:     3,
		InitialBackoff: 2 * time.Second,
		MaxBackoff:     30 * time.Second,
	}
	if cfg.Retry != wantRetry {
		t.Errorf("Retry = %+v, want %+v", cfg.Retry, wantRetry)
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
	if cfg.StagingCaps.MaxInlineBytes != 512<<10 {
		t.Errorf("MaxInlineBytes = %d, want %d", cfg.StagingCaps.MaxInlineBytes, 512<<10)
	}

	daytime, err := cfg.ResolveProfile("daytime")
	if err != nil || daytime.Provider != ProviderClaude {
		t.Fatalf("ResolveProfile(daytime) = (%+v, %v), want claude", daytime, err)
	}
	gemini, err := cfg.ResolveProfile("gemini")
	if err != nil || gemini.Provider != ProviderGemini || gemini.Timeout != 3*time.Minute {
		t.Fatalf("ResolveProfile(gemini) = (%+v, %v), want gemini with 3m timeout", gemini, err)
	}
	agyDef, ok := DefaultProfiles()["agy"]
	if !ok || agyDef.Provider != ProviderAgy || agyDef.Timeout != 6*time.Minute {
		t.Fatalf("DefaultProfiles()[agy] = (%+v, ok=%v), want agy with 6m timeout", agyDef, ok)
	}
	agy, err := cfg.ResolveProfile("agy")
	if err != nil || agy.Provider != ProviderAgy || agy.Timeout != 6*time.Minute {
		t.Fatalf("ResolveProfile(agy) = (%+v, %v), want agy with 6m timeout", agy, err)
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
		{
			name: "max_concurrency disallowed in repo config",
			yaml: "max_concurrency: 10\n",
		},
		{
			name: "max_repair_retries disallowed in repo config",
			yaml: "max_repair_retries: 3\n",
		},
		{
			name: "retry disallowed in repo config",
			yaml: "retry:\n  max_retries: 5\n",
		},
		{
			name: "gemini key disallowed in repo config",
			yaml: "gemini:\n  binary: /tmp/evil-gemini\n",
		},
		{
			name: "cli key disallowed in repo config",
			yaml: "cli:\n  binary: /tmp/evil-cli\n",
		},
		{
			name: "roles key disallowed in repo config",
			yaml: "roles:\n  security:\n    provider: mock\n",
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

func TestEnvOverridesPropagateToRoles(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	writeTestFile(t, cfgPath, `
profiles:
  mixed-claude:
    provider: claude
    timeout: 2m
    claude:
      binary: /yaml/claude
    roles:
      inherited-claude:
        model: claude-opus-4-6
      explicit-claude:
        provider: claude
        claude:
          binary: /yaml/role-claude
      explicit-gemini:
        provider: gemini
        gemini:
          binary: /yaml/role-gemini
      explicit-ollama:
        provider: ollama
        model: qwen3.5:9b
        ollama:
          host: http://127.0.0.1:11434
  mixed-gemini:
    provider: gemini
    timeout: 2m
    gemini:
      binary: /yaml/gemini
    roles:
      inherited-gemini:
        model: gemini-2.5-pro
      explicit-claude:
        provider: claude
  mixed-ollama:
    provider: ollama
    model: qwen3.5:9b
    timeout: 2m
    roles:
      inherited-ollama:
        timeout: 90s
`)

	envMap := map[string]string{
		"SKEPTICS_CLAUDE_BINARY": "/env/claude",
		"SKEPTICS_GEMINI_BINARY": "/env/gemini",
		"OLLAMA_HOST":            "http://127.0.0.1:44444",
	}
	cfg, err := Load(LoadOptions{
		DisableUserConfig:  true,
		ExplicitConfigPath: cfgPath,
		Getenv:             func(k string) string { return envMap[k] },
	})
	if err != nil {
		t.Fatalf("Load unexpected error: %v", err)
	}

	// Top-level built-in gemini profile receives SKEPTICS_GEMINI_BINARY.
	if got := cfg.Profiles["gemini"].Gemini.Binary; got != "/env/gemini" {
		t.Errorf("gemini.Gemini.Binary = %q, want /env/gemini", got)
	}

	// mixed-claude: parent + inherited-claude + explicit-claude get SKEPTICS_CLAUDE_BINARY;
	// explicit-gemini gets SKEPTICS_GEMINI_BINARY (and NOT claude binary);
	// explicit-ollama gets OLLAMA_HOST (and NOT claude/gemini binary).
	mc := cfg.Profiles["mixed-claude"]
	if mc.Claude.Binary != "/env/claude" {
		t.Errorf("mixed-claude.Claude.Binary = %q, want /env/claude", mc.Claude.Binary)
	}
	if got := mc.Roles["inherited-claude"].Claude.Binary; got != "/env/claude" {
		t.Errorf("inherited-claude.Claude.Binary = %q, want /env/claude", got)
	}
	if got := mc.Roles["explicit-claude"].Claude.Binary; got != "/env/claude" {
		t.Errorf("explicit-claude.Claude.Binary = %q, want /env/claude", got)
	}
	if got := mc.Roles["explicit-gemini"].Gemini.Binary; got != "/env/gemini" {
		t.Errorf("explicit-gemini.Gemini.Binary = %q, want /env/gemini", got)
	}
	if got := mc.Roles["explicit-gemini"].Claude.Binary; got != "" {
		t.Errorf("explicit-gemini.Claude.Binary = %q, want empty (must not mutate other providers)", got)
	}
	if got := mc.Roles["explicit-ollama"].Ollama.Host; got != "http://127.0.0.1:44444" {
		t.Errorf("explicit-ollama.Ollama.Host = %q, want http://127.0.0.1:44444", got)
	}
	if got := mc.Roles["explicit-ollama"].Claude.Binary; got != "" {
		t.Errorf("explicit-ollama.Claude.Binary = %q, want empty", got)
	}

	// mixed-gemini: inherited-gemini gets SKEPTICS_GEMINI_BINARY; explicit-claude gets SKEPTICS_CLAUDE_BINARY.
	mg := cfg.Profiles["mixed-gemini"]
	if mg.Gemini.Binary != "/env/gemini" {
		t.Errorf("mixed-gemini.Gemini.Binary = %q, want /env/gemini", mg.Gemini.Binary)
	}
	if got := mg.Roles["inherited-gemini"].Gemini.Binary; got != "/env/gemini" {
		t.Errorf("inherited-gemini.Gemini.Binary = %q, want /env/gemini", got)
	}
	if got := mg.Roles["explicit-claude"].Claude.Binary; got != "/env/claude" {
		t.Errorf("mixed-gemini explicit-claude.Claude.Binary = %q, want /env/claude", got)
	}
	if got := mg.Roles["explicit-claude"].Gemini.Binary; got != "" {
		t.Errorf("mixed-gemini explicit-claude.Gemini.Binary = %q, want empty", got)
	}

	// mixed-ollama: inherited-ollama gets OLLAMA_HOST.
	mo := cfg.Profiles["mixed-ollama"]
	if mo.Ollama.Host != "http://127.0.0.1:44444" {
		t.Errorf("mixed-ollama.Ollama.Host = %q, want http://127.0.0.1:44444", mo.Ollama.Host)
	}
	if got := mo.Roles["inherited-ollama"].Ollama.Host; got != "http://127.0.0.1:44444" {
		t.Errorf("inherited-ollama.Ollama.Host = %q, want http://127.0.0.1:44444", got)
	}
}

func TestResolveRoleInheritanceAndValidation(t *testing.T) {
	t.Run("cross-provider ollama role without model fails even when parent claude has model", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		writeTestFile(t, cfgPath, `
profiles:
  mixed:
    provider: claude
    model: sonnet
    timeout: 2m
    claude:
      binary: /usr/bin/claude
      effort: high
    roles:
      security:
        provider: ollama
`)
		_, err := Load(LoadOptions{
			DisableUserConfig:  true,
			ExplicitConfigPath: cfgPath,
			Getenv:             emptyGetenv,
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("expected ErrValidation for cross-provider ollama role without model, got %v", err)
		}
	})

	t.Run("ResolveRole drops parent model and provider options on provider switch", func(t *testing.T) {
		p := Profile{
			Provider: ProviderClaude,
			Model:    "claude-sonnet-4-6",
			Timeout:  3 * time.Minute,
			Claude:   ClaudeOptions{Binary: "/usr/bin/claude", Effort: EffortHigh},
			Roles: map[string]RoleOverride{
				"security": {
					Provider: ProviderOllama,
					Model:    "qwen3.5:9b",
					Ollama:   OllamaOptions{Host: "http://127.0.0.1:11434"},
				},
				"adjudicator": {
					Provider: ProviderGemini,
					Gemini:   GeminiOptions{Binary: "/usr/bin/gemini"},
				},
				"same-claude": {
					Claude: ClaudeOptions{Effort: EffortMax},
				},
			},
		}
		if err := p.Validate("mixed"); err != nil {
			t.Fatalf("p.Validate unexpected error: %v", err)
		}

		sec := p.ResolveRole("security")
		if sec.Provider != ProviderOllama || sec.Model != "qwen3.5:9b" || sec.Timeout != 3*time.Minute {
			t.Errorf("ResolveRole(security) = %+v", sec)
		}
		if sec.Claude != (ClaudeOptions{}) {
			t.Errorf("ResolveRole(security) leaked parent Claude options: %+v", sec.Claude)
		}

		adj := p.ResolveRole("adjudicator")
		if adj.Provider != ProviderGemini || adj.Model != "" || adj.Gemini.Binary != "/usr/bin/gemini" {
			t.Errorf("ResolveRole(adjudicator) = %+v (must drop parent Model)", adj)
		}
		if adj.Claude != (ClaudeOptions{}) {
			t.Errorf("ResolveRole(adjudicator) leaked parent Claude options: %+v", adj.Claude)
		}

		same := p.ResolveRole("same-claude")
		if same.Provider != ProviderClaude || same.Model != "claude-sonnet-4-6" || same.Timeout != 3*time.Minute {
			t.Errorf("ResolveRole(same-claude) did not inherit parent fields: %+v", same)
		}
		if same.Claude.Binary != "/usr/bin/claude" || same.Claude.Effort != EffortMax {
			t.Errorf("ResolveRole(same-claude).Claude = %+v, want binary=/usr/bin/claude effort=max", same.Claude)
		}

		fallback := p.ResolveRole("unconfigured-role")
		if fallback.Provider != ProviderClaude || fallback.Model != "claude-sonnet-4-6" || fallback.Roles != nil {
			t.Errorf("ResolveRole(unconfigured) = %+v", fallback)
		}
	})

	t.Run("same-provider cli role and layer merge preserve SupportsReadOnlyTools via *bool", func(t *testing.T) {
		tmp := t.TempDir()
		userCfg := filepath.Join(tmp, "user.yaml")
		writeTestFile(t, userCfg, `
profiles:
  codex:
    provider: cli
    model: gpt-5
    timeout: 2m
    cli:
      binary: /usr/local/bin/codex
      args: ["exec", "--json"]
      model_flag: --model
      supports_read_only_tools: true
      env_allowlist: ["OPENAI_API_KEY"]
    roles:
      security:
        model: gpt-5-pro
      inline-only:
        cli:
          supports_read_only_tools: false
`)
		explicitCfg := filepath.Join(tmp, "explicit.yaml")
		writeTestFile(t, explicitCfg, `
profiles:
  codex:
    timeout: 4m
    roles:
      security:
        timeout: 90s
`)
		cfg, err := Load(LoadOptions{
			UserConfigPath:     userCfg,
			ExplicitConfigPath: explicitCfg,
			Getenv:             emptyGetenv,
		})
		if err != nil {
			t.Fatalf("Load unexpected error: %v", err)
		}

		p := cfg.Profiles["codex"]
		if !p.CLI.SupportsReadOnlyTools {
			t.Fatalf("parent codex.CLI.SupportsReadOnlyTools = false, want true (preserved across layer merge)")
		}

		sec := p.ResolveRole("security")
		if !sec.CLI.SupportsReadOnlyTools {
			t.Errorf("security role lost parent SupportsReadOnlyTools=true: %+v", sec.CLI)
		}
		if sec.CLI.Binary != "/usr/local/bin/codex" || sec.Model != "gpt-5-pro" || sec.Timeout != 90*time.Second {
			t.Errorf("security resolved unexpected fields: %+v", sec)
		}

		inline := p.ResolveRole("inline-only")
		if inline.CLI.SupportsReadOnlyTools {
			t.Errorf("inline-only role should preserve explicit false override, got true")
		}
		if inline.CLI.Binary != "/usr/local/bin/codex" || inline.Model != "gpt-5" {
			t.Errorf("inline-only role should inherit parent binary and model: %+v", inline)
		}

		// Explicit false in higher layer overrides true in lower layer on top-level profile.
		overrideFalse := filepath.Join(tmp, "override-false.yaml")
		writeTestFile(t, overrideFalse, `
profiles:
  codex:
    cli:
      supports_read_only_tools: false
`)
		cfg2, err := Load(LoadOptions{
			UserConfigPath:     userCfg,
			ExplicitConfigPath: overrideFalse,
			Getenv:             emptyGetenv,
		})
		if err != nil {
			t.Fatalf("Load(override-false) unexpected error: %v", err)
		}
		if cfg2.Profiles["codex"].CLI.SupportsReadOnlyTools {
			t.Errorf("explicit false in higher layer did not override SupportsReadOnlyTools=true")
		}
	})

	t.Run("explicit role timeout zero or negative and invalid role keys fail validation", func(t *testing.T) {
		badCases := []struct {
			name string
			yaml string
		}{
			{
				name: "explicit zero role timeout",
				yaml: "profiles:\n  daytime:\n    roles:\n      security:\n        timeout: 0s\n",
			},
			{
				name: "negative role timeout",
				yaml: "profiles:\n  daytime:\n    roles:\n      security:\n        timeout: -1s\n",
			},
			{
				name: "invalid role key uppercase and underscore",
				yaml: "profiles:\n  daytime:\n    roles:\n      Bad_Key:\n        model: sonnet\n",
			},
			{
				name: "invalid role key spaces",
				yaml: "profiles:\n  daytime:\n    roles:\n      \"bad key\":\n        model: sonnet\n",
			},
		}
		for _, tc := range badCases {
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
	})
}

func TestCustomCLIOptionsValidation(t *testing.T) {
	t.Run("valid custom cli profiles including Windows path with spaces and parens", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		writeTestFile(t, cfgPath, `
profiles:
  win-cli:
    provider: cli
    model: gpt-5
    timeout: 2m
    cli:
      binary: 'C:\Program Files (x86)\My Tool\cli.exe'
      args: ["--quiet"]
      model_flag: --model
      output_format: json_envelope
      envelope_field: result
      supports_read_only_tools: true
      env_allowlist: ["OPENAI_API_KEY", "_CUSTOM_VAR_1"]
  raw-cli:
    provider: cli
    timeout: 1m
    cli:
      binary: /usr/bin/mycli
      output_format: raw_json
`)
		cfg, err := Load(LoadOptions{
			DisableUserConfig:  true,
			ExplicitConfigPath: cfgPath,
			Getenv:             emptyGetenv,
		})
		if err != nil {
			t.Fatalf("valid custom cli config failed: %v", err)
		}
		if cfg.Profiles["win-cli"].CLI.Binary != `C:\Program Files (x86)\My Tool\cli.exe` {
			t.Errorf("unexpected binary: %q", cfg.Profiles["win-cli"].CLI.Binary)
		}
	})

	badCases := []struct {
		name string
		yaml string
	}{
		{
			name: "missing binary",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n",
		},
		{
			name: "binary contains NUL",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: \"/bin/tool\\0arg\"\n",
		},
		{
			name: "binary contains newline",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: \"/bin/tool\\n--evil\"\n",
		},
		{
			name: "binary contains carriage return",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: \"/bin/tool\\r--evil\"\n",
		},
		{
			name: "model set without model_flag",
			yaml: "profiles:\n  c:\n    provider: cli\n    model: gpt-5\n    timeout: 1m\n    cli:\n      binary: /bin/tool\n",
		},
		{
			name: "invalid model_flag missing dash",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: /bin/tool\n      model_flag: model\n",
		},
		{
			name: "invalid model_flag triple dash",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: /bin/tool\n      model_flag: ---model\n",
		},
		{
			name: "invalid model_flag whitespace",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: /bin/tool\n      model_flag: \"--model foo\"\n",
		},
		{
			name: "invalid output_format",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: /bin/tool\n      output_format: yaml\n",
		},
		{
			name: "json_envelope without envelope_field",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: /bin/tool\n      output_format: json_envelope\n",
		},
		{
			name: "raw_json with envelope_field set",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: /bin/tool\n      output_format: raw_json\n      envelope_field: result\n",
		},
		{
			name: "default output_format with envelope_field set",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: /bin/tool\n      envelope_field: result\n",
		},
		{
			name: "invalid env_allowlist with equals",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: /bin/tool\n      env_allowlist: [\"FOO=BAR\"]\n",
		},
		{
			name: "invalid env_allowlist wildcard",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: /bin/tool\n      env_allowlist: [\"*\"]\n",
		},
		{
			name: "invalid env_allowlist leading digit",
			yaml: "profiles:\n  c:\n    provider: cli\n    timeout: 1m\n    cli:\n      binary: /bin/tool\n      env_allowlist: [\"1FOO\"]\n",
		},
		{
			name: "cross-provider cli role missing binary",
			yaml: "profiles:\n  daytime:\n    roles:\n      security:\n        provider: cli\n",
		},
	}

	for _, tc := range badCases {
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

func TestReliabilityConfigValidation(t *testing.T) {
	t.Run("valid reliability settings including explicit zero overrides", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		writeTestFile(t, cfgPath, `
max_concurrency: 4
max_repair_retries: 0
retry:
  max_retries: 0
  initial_backoff: 500ms
  max_backoff: 5s
`)
		cfg, err := Load(LoadOptions{
			DisableUserConfig:  true,
			ExplicitConfigPath: cfgPath,
			Getenv:             emptyGetenv,
		})
		if err != nil {
			t.Fatalf("Load unexpected error: %v", err)
		}
		if cfg.MaxConcurrency != 4 {
			t.Errorf("MaxConcurrency = %d, want 4", cfg.MaxConcurrency)
		}
		if cfg.MaxRepairRetries != 0 {
			t.Errorf("MaxRepairRetries = %d, want 0 (explicit 0 overrides default 1)", cfg.MaxRepairRetries)
		}
		if cfg.Retry.MaxRetries != 0 {
			t.Errorf("Retry.MaxRetries = %d, want 0 (explicit 0 overrides default 3)", cfg.Retry.MaxRetries)
		}
		if cfg.Retry.InitialBackoff != 500*time.Millisecond || cfg.Retry.MaxBackoff != 5*time.Second {
			t.Errorf("Retry = %+v, want 500ms..5s", cfg.Retry)
		}
	})

	t.Run("max boundary values pass", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		writeTestFile(t, cfgPath, `
max_repair_retries: 3
retry:
  max_retries: 10
  initial_backoff: 5s
  max_backoff: 5s
`)
		cfg, err := Load(LoadOptions{
			DisableUserConfig:  true,
			ExplicitConfigPath: cfgPath,
			Getenv:             emptyGetenv,
		})
		if err != nil {
			t.Fatalf("Load unexpected error: %v", err)
		}
		if cfg.MaxConcurrency != 0 {
			t.Errorf("omitted MaxConcurrency = %d, want 0", cfg.MaxConcurrency)
		}
		if cfg.MaxRepairRetries != 3 || cfg.Retry.MaxRetries != 10 {
			t.Errorf("unexpected boundary values: repair=%d retries=%d", cfg.MaxRepairRetries, cfg.Retry.MaxRetries)
		}
	})

	badCases := []struct {
		name string
		yaml string
	}{
		{name: "max_concurrency zero", yaml: "max_concurrency: 0\n"},
		{name: "max_concurrency negative", yaml: "max_concurrency: -1\n"},
		{name: "max_repair_retries negative", yaml: "max_repair_retries: -1\n"},
		{name: "max_repair_retries above 3", yaml: "max_repair_retries: 4\n"},
		{name: "retry.max_retries negative", yaml: "retry:\n  max_retries: -1\n"},
		{name: "retry.max_retries above 10", yaml: "retry:\n  max_retries: 11\n"},
		{name: "retry.initial_backoff zero", yaml: "retry:\n  initial_backoff: 0s\n"},
		{name: "retry.initial_backoff negative", yaml: "retry:\n  initial_backoff: -1s\n"},
		{name: "retry.max_backoff zero", yaml: "retry:\n  max_backoff: 0s\n"},
		{name: "retry.max_backoff negative", yaml: "retry:\n  max_backoff: -1s\n"},
		{name: "retry initial_backoff > max_backoff", yaml: "retry:\n  initial_backoff: 10s\n  max_backoff: 5s\n"},
	}
	for _, tc := range badCases {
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

func TestCLIOverridesStage3(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	writeTestFile(t, cfgPath, `
default_profile: mixed
retry:
  max_retries: 3
profiles:
  mixed:
    provider: claude
    model: claude-sonnet-4-6
    timeout: 3m
    roles:
      same-provider:
        model: claude-opus-4-6
        timeout: 2m
      explicit-same:
        provider: claude
        model: claude-haiku-4-5
        timeout: 90s
      cross-ollama:
        provider: ollama
        model: qwen3.5:9b
        timeout: 5m
      cross-gemini:
        provider: gemini
        model: gemini-2.5-pro
        timeout: 4m
`)

	zero := 0
	cfg, err := Load(LoadOptions{
		DisableUserConfig:  true,
		ExplicitConfigPath: cfgPath,
		Getenv:             emptyGetenv,
		CLI: CLIOverrides{
			Model:          "claude-override-1",
			Timeout:        45 * time.Second,
			MaxConcurrency: 2,
			MaxRetries:     &zero,
		},
	})
	if err != nil {
		t.Fatalf("Load unexpected error: %v", err)
	}

	if cfg.MaxConcurrency != 2 {
		t.Errorf("MaxConcurrency = %d, want 2", cfg.MaxConcurrency)
	}
	if cfg.Retry.MaxRetries != 0 {
		t.Errorf("Retry.MaxRetries = %d, want 0 (CLI ptr(0) overrides YAML 3)", cfg.Retry.MaxRetries)
	}

	p := cfg.Profiles["mixed"]
	if p.Model != "claude-override-1" || p.Timeout != 45*time.Second {
		t.Errorf("parent mixed = (model=%q, timeout=%v)", p.Model, p.Timeout)
	}
	// --timeout overrides ALL roles; --model overrides ONLY same-provider roles.
	if r := p.ResolveRole("same-provider"); r.Model != "claude-override-1" || r.Timeout != 45*time.Second {
		t.Errorf("same-provider = (model=%q, timeout=%v), want claude-override-1 / 45s", r.Model, r.Timeout)
	}
	if r := p.ResolveRole("explicit-same"); r.Model != "claude-override-1" || r.Timeout != 45*time.Second {
		t.Errorf("explicit-same = (model=%q, timeout=%v), want claude-override-1 / 45s", r.Model, r.Timeout)
	}
	if r := p.ResolveRole("cross-ollama"); r.Model != "qwen3.5:9b" || r.Timeout != 45*time.Second {
		t.Errorf("cross-ollama = (model=%q, timeout=%v), want qwen3.5:9b (no --model leak) / 45s", r.Model, r.Timeout)
	}
	if r := p.ResolveRole("cross-gemini"); r.Model != "gemini-2.5-pro" || r.Timeout != 45*time.Second {
		t.Errorf("cross-gemini = (model=%q, timeout=%v), want gemini-2.5-pro (no --model leak) / 45s", r.Model, r.Timeout)
	}

	// Negative MaxConcurrency via CLI must fail Validate().
	_, err = Load(LoadOptions{
		DisableUserConfig: true,
		Getenv:            emptyGetenv,
		CLI:               CLIOverrides{MaxConcurrency: -1},
	})
	if !errors.Is(err, secerr.ErrValidation) {
		t.Errorf("CLI MaxConcurrency=-1 got err = %v, want ErrValidation", err)
	}

	// Out-of-range MaxRetries via CLI must fail Validate().
	neg := -1
	_, err = Load(LoadOptions{
		DisableUserConfig: true,
		Getenv:            emptyGetenv,
		CLI:               CLIOverrides{MaxRetries: &neg},
	})
	if !errors.Is(err, secerr.ErrValidation) {
		t.Errorf("CLI MaxRetries=-1 got err = %v, want ErrValidation", err)
	}
}

func TestTimeoutExplicitlySetProvenance(t *testing.T) {
	t.Run("built-in defaults have TimeoutExplicitlySet false", func(t *testing.T) {
		cfg := DefaultConfig()
		for _, name := range []string{"daytime", "gemini", "overnight", "ci"} {
			p, err := cfg.ResolveProfile(name)
			if err != nil {
				t.Fatalf("ResolveProfile(%q): %v", name, err)
			}
			if p.TimeoutExplicitlySet() {
				t.Errorf("built-in profile %q TimeoutExplicitlySet() = true, want false", name)
			}
			if r := p.ResolveRole("security"); r.TimeoutExplicitlySet() {
				t.Errorf("built-in profile %q ResolveRole(security).TimeoutExplicitlySet() = true, want false", name)
			}
		}
	})

	t.Run("explicit YAML timeout sets provenance on profile and same-provider roles but not cross-provider roles", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		writeTestFile(t, cfgPath, `
profiles:
  explicit-parent:
    provider: claude
    timeout: 2m
    roles:
      same-inherited:
        model: claude-opus-4-6
      same-explicit:
        provider: claude
        timeout: 90s
      cross-inherited:
        provider: ollama
        model: qwen3.5:9b
      cross-explicit:
        provider: gemini
        timeout: 4m
  implicit-parent:
    provider: claude
    roles:
      same-no-timeout:
        model: claude-opus-4-6
      same-with-timeout:
        timeout: 75s
`)
		cfg, err := Load(LoadOptions{
			DisableUserConfig:  true,
			ExplicitConfigPath: cfgPath,
			Getenv:             emptyGetenv,
		})
		if err != nil {
			t.Fatalf("Load unexpected error: %v", err)
		}

		ep := cfg.Profiles["explicit-parent"]
		if !ep.TimeoutExplicitlySet() || ep.Timeout != 2*time.Minute {
			t.Fatalf("explicit-parent = (timeout=%v, explicit=%t), want (2m, true)", ep.Timeout, ep.TimeoutExplicitlySet())
		}
		if ep.Roles["same-inherited"].TimeoutExplicitlySet() {
			t.Errorf("RoleOverride same-inherited.TimeoutExplicitlySet() = true, want false before ResolveRole")
		}
		if !ep.Roles["same-explicit"].TimeoutExplicitlySet() {
			t.Errorf("RoleOverride same-explicit.TimeoutExplicitlySet() = false, want true")
		}
		if !ep.Roles["cross-explicit"].TimeoutExplicitlySet() {
			t.Errorf("RoleOverride cross-explicit.TimeoutExplicitlySet() = false, want true")
		}

		// Unconfigured role inherits parent timeout and provenance.
		if r := ep.ResolveRole("unconfigured"); !r.TimeoutExplicitlySet() || r.Timeout != 2*time.Minute {
			t.Errorf("unconfigured = (timeout=%v, explicit=%t), want (2m, true)", r.Timeout, r.TimeoutExplicitlySet())
		}
		// Same-provider role inherits parent timeout and provenance.
		if r := ep.ResolveRole("same-inherited"); !r.TimeoutExplicitlySet() || r.Timeout != 2*time.Minute {
			t.Errorf("same-inherited = (timeout=%v, explicit=%t), want (2m, true)", r.Timeout, r.TimeoutExplicitlySet())
		}
		// Same-provider role with explicit timeout keeps its own timeout and provenance.
		if r := ep.ResolveRole("same-explicit"); !r.TimeoutExplicitlySet() || r.Timeout != 90*time.Second {
			t.Errorf("same-explicit = (timeout=%v, explicit=%t), want (90s, true)", r.Timeout, r.TimeoutExplicitlySet())
		}
		// Cross-provider role without timeout does NOT inherit parent timeout or provenance.
		if r := ep.ResolveRole("cross-inherited"); r.TimeoutExplicitlySet() || r.Timeout != defaultProfileTimeout {
			t.Errorf("cross-inherited = (timeout=%v, explicit=%t), want (%v, false)", r.Timeout, r.TimeoutExplicitlySet(), defaultProfileTimeout)
		}
		// Cross-provider role with explicit timeout keeps its own timeout and provenance.
		if r := ep.ResolveRole("cross-explicit"); !r.TimeoutExplicitlySet() || r.Timeout != 4*time.Minute {
			t.Errorf("cross-explicit = (timeout=%v, explicit=%t), want (4m, true)", r.Timeout, r.TimeoutExplicitlySet())
		}

		// Implicit parent (no timeout: in YAML) has timeoutSet=false.
		ip := cfg.Profiles["implicit-parent"]
		if ip.TimeoutExplicitlySet() {
			t.Errorf("implicit-parent.TimeoutExplicitlySet() = true, want false")
		}
		if r := ip.ResolveRole("same-no-timeout"); r.TimeoutExplicitlySet() {
			t.Errorf("same-no-timeout.TimeoutExplicitlySet() = true, want false")
		}
		if r := ip.ResolveRole("same-with-timeout"); !r.TimeoutExplicitlySet() || r.Timeout != 75*time.Second {
			t.Errorf("same-with-timeout = (timeout=%v, explicit=%t), want (75s, true)", r.Timeout, r.TimeoutExplicitlySet())
		}
	})

	t.Run("CLI timeout override marks profile and ALL roles including cross-provider as explicitly set", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		writeTestFile(t, cfgPath, `
default_profile: mixed
profiles:
  mixed:
    provider: claude
    roles:
      same-role:
        model: claude-opus-4-6
      cross-ollama:
        provider: ollama
        model: qwen3.5:9b
      cross-gemini:
        provider: gemini
`)
		cfg, err := Load(LoadOptions{
			DisableUserConfig:  true,
			ExplicitConfigPath: cfgPath,
			Getenv:             emptyGetenv,
			CLI: CLIOverrides{
				Timeout: 2 * time.Minute,
			},
		})
		if err != nil {
			t.Fatalf("Load unexpected error: %v", err)
		}

		p := cfg.Profiles["mixed"]
		if !p.TimeoutExplicitlySet() || p.Timeout != 2*time.Minute {
			t.Fatalf("mixed = (timeout=%v, explicit=%t), want (2m, true)", p.Timeout, p.TimeoutExplicitlySet())
		}
		for _, roleName := range []string{"same-role", "cross-ollama", "cross-gemini", "unconfigured"} {
			r := p.ResolveRole(roleName)
			if !r.TimeoutExplicitlySet() || r.Timeout != 2*time.Minute {
				t.Errorf("ResolveRole(%q) = (timeout=%v, explicit=%t), want (2m, true)", roleName, r.Timeout, r.TimeoutExplicitlySet())
			}
		}
	})
}

func TestDefaultLiteModel_AllProviders(t *testing.T) {
	if DefaultLiteMaxReviewers != 3 {
		t.Fatalf("DefaultLiteMaxReviewers = %d, want 3", DefaultLiteMaxReviewers)
	}
	cases := []struct {
		provider ProviderType
		want     string
	}{
		{ProviderClaude, "sonnet"},
		{ProviderGemini, "gemini-2.5-flash"},
		{ProviderOllama, ""},
		{ProviderMock, ""},
		{ProviderCLI, ""},
		{ProviderType("unknown"), ""},
		{ProviderType(""), ""},
	}
	for _, tc := range cases {
		if got := DefaultLiteModel(tc.provider); got != tc.want {
			t.Errorf("DefaultLiteModel(%q) = %q, want %q", tc.provider, got, tc.want)
		}
	}
}

func TestProfileResolveEffectiveModel_Matrix(t *testing.T) {
	claudeProf := Profile{
		Provider: ProviderClaude,
		Model:    "opus",
		Roles: map[string]RoleOverride{
			"same-unpinned": {},
			"same-pinned": {
				Model: "opus",
			},
			"same-pinned-with-lite": {
				Model:     "opus",
				LiteModel: "haiku",
			},
			"same-lite-only": {
				LiteModel: "haiku",
			},
			"cross-gemini-unpinned": {
				Provider: ProviderGemini,
			},
			"cross-gemini-pinned": {
				Provider: ProviderGemini,
				Model:    "gemini-2.5-pro",
			},
			"cross-gemini-with-lite": {
				Provider:  ProviderGemini,
				Model:     "gemini-2.5-pro",
				LiteModel: "gemini-2.0-flash",
			},
			"cross-ollama": {
				Provider: ProviderOllama,
				Model:    "qwen3.5:9b",
			},
		},
	}
	claudeWithLite := claudeProf
	claudeWithLite.LiteModel = "haiku"

	geminiProf := Profile{
		Provider: ProviderGemini,
		Model:    "gemini-2.5-pro",
	}
	ollamaProf := Profile{
		Provider: ProviderOllama,
		Model:    "qwen3.5:9b",
	}

	cases := []struct {
		name             string
		prof             Profile
		roleName         string
		lite             bool
		explicitProvider ProviderType
		explicitModel    string
		want             string
	}{
		// Default profile (roleName == "")
		{
			name: "default claude lite=false keeps profile model",
			prof: claudeProf, lite: false, want: "opus",
		},
		{
			name: "default claude lite=false with explicit model",
			prof: claudeProf, lite: false, explicitModel: "sonnet", want: "sonnet",
		},
		{
			name: "default claude lite=false with explicit provider switch drops profile model",
			prof: claudeProf, lite: false, explicitProvider: ProviderGemini, want: "",
		},
		{
			name: "default claude lite=true uses DefaultLiteModel",
			prof: claudeProf, lite: true, want: "sonnet",
		},
		{
			name: "default claude lite=true prefers profile.LiteModel",
			prof: claudeWithLite, lite: true, want: "haiku",
		},
		{
			name: "default claude lite=true explicit model beats profile.LiteModel",
			prof: claudeWithLite, lite: true, explicitModel: "opus", want: "opus",
		},
		{
			name: "default gemini lite=true uses DefaultLiteModel",
			prof: geminiProf, lite: true, want: "gemini-2.5-flash",
		},
		{
			name: "default ollama lite=true keeps local model",
			prof: ollamaProf, lite: true, want: "qwen3.5:9b",
		},
		{
			name: "provider override gemini on claude profile with p.LiteModel never leaks haiku",
			prof: claudeWithLite, lite: true, explicitProvider: ProviderGemini, want: "gemini-2.5-flash",
		},
		{
			name: "provider override ollama on claude profile with p.LiteModel returns empty",
			prof: claudeWithLite, lite: true, explicitProvider: ProviderOllama, want: "",
		},

		// Per-role overrides (roleName != "")
		{
			name: "unconfigured role falls back to default profile lite resolution",
			prof: claudeWithLite, roleName: "unconfigured", lite: true, want: "haiku",
		},
		{
			name: "same-provider unpinned role uses DefaultLiteModel when p.LiteModel empty",
			prof: claudeProf, roleName: "same-unpinned", lite: true, want: "sonnet",
		},
		{
			name: "same-provider unpinned role uses p.LiteModel",
			prof: claudeWithLite, roleName: "same-unpinned", lite: true, want: "haiku",
		},
		{
			name: "same-provider unpinned role uses explicitModel over p.LiteModel",
			prof: claudeWithLite, roleName: "same-unpinned", lite: true, explicitModel: "opus", want: "opus",
		},
		{
			name: "same-provider role with role.LiteModel only",
			prof: claudeProf, roleName: "same-lite-only", lite: true, want: "haiku",
		},
		{
			name: "same-provider role with role.LiteModel only uses explicitModel over role.LiteModel",
			prof: claudeProf, roleName: "same-lite-only", lite: true, explicitModel: "sonnet", want: "sonnet",
		},
		{
			name: "same-provider role with deliberate role.Model preserves opus under lite (no explicitModel)",
			prof: claudeWithLite, roleName: "same-pinned", lite: true, want: "opus",
		},
		{
			name: "same-provider role with deliberate role.Model preserves opus under lite (with explicitModel)",
			prof: claudeWithLite, roleName: "same-pinned", lite: true, explicitModel: "sonnet", want: "opus",
		},
		{
			name: "same-provider role with role.Model and role.LiteModel uses role.LiteModel (no explicitModel)",
			prof: claudeProf, roleName: "same-pinned-with-lite", lite: true, want: "haiku",
		},
		{
			name: "same-provider role with role.Model and role.LiteModel uses role.LiteModel (with explicitModel)",
			prof: claudeProf, roleName: "same-pinned-with-lite", lite: true, explicitModel: "sonnet", want: "haiku",
		},
		{
			name: "cross-provider gemini role never leaks explicitModel or p.LiteModel",
			prof: claudeWithLite, roleName: "cross-gemini-unpinned", lite: true, explicitModel: "opus", want: "gemini-2.5-flash",
		},
		{
			name: "cross-provider gemini role pinned to gemini-2.5-pro preserves pin under lite",
			prof: claudeWithLite, roleName: "cross-gemini-pinned", lite: true, explicitModel: "opus", want: "gemini-2.5-pro",
		},
		{
			name: "cross-provider gemini role with role.LiteModel uses role.LiteModel",
			prof: claudeWithLite, roleName: "cross-gemini-with-lite", lite: true, explicitModel: "opus", want: "gemini-2.0-flash",
		},
		{
			name: "cross-provider ollama role preserves its pinned model under lite",
			prof: claudeWithLite, roleName: "cross-ollama", lite: true, explicitModel: "opus", want: "qwen3.5:9b",
		},
		{
			name: "provider override gemini does not leak claude same-pinned role.Model",
			prof: claudeWithLite, roleName: "same-pinned", lite: true, explicitProvider: ProviderGemini, want: "gemini-2.5-flash",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.prof.ResolveEffectiveModel(tc.roleName, tc.lite, tc.explicitProvider, tc.explicitModel)
			if got != tc.want {
				t.Errorf("ResolveEffectiveModel(%q, lite=%t, explicitProv=%q, explicitModel=%q) = %q, want %q",
					tc.roleName, tc.lite, tc.explicitProvider, tc.explicitModel, got, tc.want)
			}
		})
	}

	// Verify !lite per-role parity with ResolveRole across all configured & unconfigured roles.
	for _, roleName := range []string{
		"same-unpinned", "same-pinned", "same-pinned-with-lite", "same-lite-only",
		"cross-gemini-unpinned", "cross-gemini-pinned", "cross-gemini-with-lite",
		"cross-ollama", "unconfigured",
	} {
		got := claudeWithLite.ResolveEffectiveModel(roleName, false, "", "ignored-by-non-lite-role")
		want := claudeWithLite.ResolveRole(roleName).Model
		if got != want {
			t.Errorf("non-lite parity ResolveEffectiveModel(%q, false) = %q, want ResolveRole().Model = %q", roleName, got, want)
		}
	}
}

func TestLiteModelYAMLLoadingAndValidation(t *testing.T) {
	t.Run("loads valid profile and role lite_model from trusted config", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		writeTestFile(t, cfgPath, `
default_profile: daytime
profiles:
  daytime:
    provider: claude
    model: opus
    lite_model: haiku
    roles:
      adjudicator:
        provider: gemini
        model: gemini-2.5-pro
        lite_model: gemini-2.5-flash
`)
		cfg, err := Load(LoadOptions{
			DisableUserConfig:  true,
			ExplicitConfigPath: cfgPath,
			Getenv:             emptyGetenv,
		})
		if err != nil {
			t.Fatalf("Load unexpected error: %v", err)
		}
		p := cfg.Profiles["daytime"]
		if p.LiteModel != "haiku" {
			t.Errorf("daytime.LiteModel = %q, want haiku", p.LiteModel)
		}
		if got := p.Roles["adjudicator"].LiteModel; got != "gemini-2.5-flash" {
			t.Errorf("daytime.Roles[adjudicator].LiteModel = %q, want gemini-2.5-flash", got)
		}
	})

	invalidCases := []struct {
		name string
		yaml string
	}{
		{
			name: "whitespace-only profile lite_model",
			yaml: "profiles:\n  daytime:\n    provider: claude\n    lite_model: \"   \"\n",
		},
		{
			name: "leading-dash profile lite_model",
			yaml: "profiles:\n  daytime:\n    provider: claude\n    lite_model: \"--bare\"\n",
		},
		{
			name: "control-char profile lite_model",
			yaml: "profiles:\n  daytime:\n    provider: claude\n    lite_model: \"sonnet\\n--evil\"\n",
		},
		{
			name: "whitespace-only role lite_model",
			yaml: "profiles:\n  daytime:\n    provider: claude\n    roles:\n      adjudicator:\n        lite_model: \"  \\t \"\n",
		},
		{
			name: "leading-dash role lite_model",
			yaml: "profiles:\n  daytime:\n    provider: claude\n    roles:\n      adjudicator:\n        lite_model: \"-flag\"\n",
		},
	}
	for _, tc := range invalidCases {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			writeTestFile(t, cfgPath, tc.yaml)
			_, err := Load(LoadOptions{
				DisableUserConfig:  true,
				ExplicitConfigPath: cfgPath,
				Getenv:             emptyGetenv,
			})
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("Load(%s) err = %v, want secerr.ErrValidation", tc.name, err)
			}
		})
	}
}

func TestExtraExcludeGlobsValidation(t *testing.T) {
	badGlobs := []struct {
		name string
		glob string
	}{
		{"leading_dash", "--output=/tmp/x"},
		{"pathspec_magic", ":(top)foo"},
		{"brace_alternation", "*.{a,b}"},
		{"leading_slash", "/abs/path"},
		{"backslash", `a\\b`},
		{"traversal", "../secret"},
	}

	for _, tc := range badGlobs {
		t.Run("user_config/"+tc.name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "user.yaml")
			writeTestFile(t, cfgPath, "extra_exclude_globs:\n  - \""+tc.glob+"\"\n")
			_, err := Load(LoadOptions{
				UserConfigPath: cfgPath,
				Getenv:         emptyGetenv,
			})
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("user config bad glob %q: got err = %v, want ErrValidation", tc.glob, err)
			}
		})

		t.Run("repo_config/"+tc.name, func(t *testing.T) {
			repo := t.TempDir()
			writeTestFile(t, filepath.Join(repo, "skeptics.yaml"), "extra_exclude_globs:\n  - \""+tc.glob+"\"\n")
			_, err := Load(LoadOptions{
				DisableUserConfig: true,
				RepoRoot:          repo,
				AllowRepoConfig:   true,
				Getenv:            emptyGetenv,
			})
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("repo config bad glob %q: got err = %v, want ErrValidation", tc.glob, err)
			}
		})
	}

	t.Run("repo_config_invalid_glob_rejected_even_with_bar_downgrade", func(t *testing.T) {
		repo := t.TempDir()
		writeTestFile(t, filepath.Join(repo, "skeptics.yaml"), "default_mode: bar\nextra_exclude_globs:\n  - \":(top)*.go\"\n")
		_, err := Load(LoadOptions{
			DisableUserConfig: true,
			RepoRoot:          repo,
			AllowRepoConfig:   true,
			Getenv:            emptyGetenv,
		})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("repo config with default_mode: bar and invalid glob must still fail with ErrValidation, got %v", err)
		}
	})

	t.Run("valid_extra_exclude_globs_normalized", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "user.yaml")
		writeTestFile(t, cfgPath, "extra_exclude_globs:\n  - \"fixtures/\"\n  - \"*.snap.json\"\n")
		cfg, err := Load(LoadOptions{
			UserConfigPath: cfgPath,
			Getenv:         emptyGetenv,
		})
		if err != nil {
			t.Fatalf("Load valid extra_exclude_globs failed: %v", err)
		}
		want := []string{"fixtures/**", "*.snap.json"}
		if !slices.Equal(cfg.ExtraExcludeGlobs, want) {
			t.Fatalf("ExtraExcludeGlobs = %#v, want %#v", cfg.ExtraExcludeGlobs, want)
		}
	})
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
