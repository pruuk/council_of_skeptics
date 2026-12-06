package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

var probeBARSchema = []byte(`{
  "type": "object",
  "properties": {
    "status": { "type": "string", "const": "ok" },
    "provider": { "type": "string", "minLength": 1 }
  },
  "required": ["status", "provider"],
  "additionalProperties": false
}`)

var probeCARSchema = []byte(`{
  "type": "object",
  "properties": {
    "status": { "type": "string", "const": "ok" },
    "token": { "type": "string", "minLength": 1 }
  },
  "required": ["status", "token"],
  "additionalProperties": false
}`)

func (r *Runner) runProbe(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		configPath   string
		profileName  string
		providerName string
		modeFlag     string
		modelFlag    string
		timeoutFlag  time.Duration
	)

	fs.StringVar(&configPath, "config", "", "Path to explicit trusted YAML config file")
	fs.StringVar(&profileName, "profile", "", "Named provider profile from config (mutually exclusive with --provider)")
	fs.StringVar(&providerName, "provider", "", "Direct provider: claude, ollama, or mock (mutually exclusive with --profile)")
	fs.StringVar(&modeFlag, "mode", string(evidence.ModeBAR), "Probe mode: bar or car")
	fs.StringVar(&modelFlag, "model", "", "Override provider model")
	fs.DurationVar(&timeoutFlag, "timeout", 0, "Override provider timeout (e.g. 30s, 2m)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w: %v", secerr.ErrValidation, err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected positional arguments: %s", secerr.ErrValidation, strings.Join(fs.Args(), " "))
	}

	if profileName != "" && providerName != "" {
		return fmt.Errorf("%w: --profile and --provider are mutually exclusive", secerr.ErrValidation)
	}

	mode := evidence.Mode(modeFlag)
	if err := mode.Validate(); err != nil {
		return err
	}

	timeoutSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			timeoutSet = true
		}
	})
	if timeoutSet && timeoutFlag <= 0 {
		return fmt.Errorf("%w: --timeout must be > 0 (got %s)", secerr.ErrValidation, timeoutFlag)
	}

	if modelFlag != "" {
		if err := config.ValidateModel(modelFlag); err != nil {
			return err
		}
	}

	// probe NEVER loads repo-local skeptics.yaml (AllowRepoConfig: false).
	loadOpts := r.buildLoadOptions(config.LoadOptions{
		AllowRepoConfig:    false,
		ExplicitConfigPath: configPath,
		CLI: config.CLIOverrides{
			Profile: profileName,
			Model:   modelFlag,
			Timeout: timeoutFlag,
		},
	})
	cfg, err := config.Load(loadOpts)
	if err != nil {
		return err
	}

	getenv := loadOpts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}

	var provCfg provider.ProviderConfig
	if providerName != "" {
		pt := config.ProviderType(providerName)
		if err := pt.Validate(); err != nil {
			return err
		}
		provCfg = provider.ProviderConfig{
			Provider: string(pt),
			Model:    modelFlag,
			Timeout:  timeoutFlag,
		}
		switch pt {
		case config.ProviderClaude:
			provCfg.ClaudeBinary = getenv("SKEPTICS_CLAUDE_BINARY")
			if provCfg.Timeout == 0 {
				provCfg.Timeout = 3 * time.Minute
			}
		case config.ProviderOllama:
			if provCfg.Model == "" {
				return fmt.Errorf("%w: --model is required when using --provider ollama", secerr.ErrValidation)
			}
			provCfg.OllamaHost = getenv("OLLAMA_HOST")
			if provCfg.OllamaHost == "" {
				provCfg.OllamaHost = "http://localhost:11434"
			}
			if provCfg.Timeout == 0 {
				provCfg.Timeout = 5 * time.Minute
			}
		case config.ProviderMock:
			if provCfg.Timeout == 0 {
				provCfg.Timeout = 30 * time.Second
			}
		}
	} else {
		prof, err := cfg.ResolveProfile(profileName)
		if err != nil {
			return err
		}
		provCfg = provider.ProviderConfig{
			Provider:     string(prof.Provider),
			Model:        prof.Model,
			Timeout:      prof.Timeout,
			ClaudeBinary: prof.Claude.Binary,
			ClaudeEffort: string(prof.Claude.Effort),
			OllamaHost:   prof.Ollama.Host,
		}
	}

	// Provide a deterministic probe fixture for the built-in mock provider
	// when no custom MockConfig is supplied.
	if provCfg.Provider == string(config.ProviderMock) && provCfg.Mock == nil {
		provCfg.Mock = defaultProbeMockConfig(mode)
	}

	prov, err := r.ProviderFactory(provCfg)
	if err != nil {
		return err
	}

	if mode == evidence.ModeBAR {
		return r.runProbeBAR(ctx, prov, provCfg, stdout, stderr)
	}
	return r.runProbeCAR(ctx, prov, provCfg, cfg.StagingCaps.MaxInlineBytes, stdout, stderr)
}

func (r *Runner) runProbeBAR(ctx context.Context, prov provider.Provider, provCfg provider.ProviderConfig, stdout, stderr io.Writer) error {
	// Stage an empty read-only temp dir so claude never inherits the host repo CWD.
	wsDir, err := os.MkdirTemp("", "skeptics-probe-bar-*")
	if err != nil {
		return fmt.Errorf("create empty BAR probe workspace: %w", err)
	}
	_ = os.Chmod(wsDir, 0o500)
	if r.OnWorkspace != nil {
		r.OnWorkspace(wsDir)
	}
	defer func() {
		_ = os.Chmod(wsDir, 0o700)
		if rmErr := os.RemoveAll(wsDir); rmErr != nil {
			fmt.Fprintf(stderr, "skeptics: warning: failed to clean up BAR probe workspace %q: %v\n", wsDir, rmErr)
		}
	}()

	invokeReq := provider.InvokeRequest{
		SystemPrompt: fmt.Sprintf(
			"You are responding to a connectivity probe. Return ONLY valid JSON matching the schema with status \"ok\" and provider %q.",
			prov.Name(),
		),
		UserPrompt:   "Respond with the required probe JSON.",
		JSONSchema:   probeBARSchema,
		ToolPolicy:   provider.ToolPolicyNone,
		WorkspaceDir: wsDir,
		Model:        provCfg.Model,
		Timeout:      provCfg.Timeout,
	}

	resp, err := prov.Invoke(ctx, invokeReq)
	if err != nil {
		return err
	}
	if err := provider.ValidateJSON(probeBARSchema, []byte(resp.Content)); err != nil {
		return err
	}

	writeProbeOutput(stdout, prov.Name(), evidence.ModeBAR, resp)
	return nil
}

func (r *Runner) runProbeCAR(ctx context.Context, prov provider.Provider, provCfg provider.ProviderConfig, maxInlineBytes int64, stdout, stderr io.Writer) error {
	expectedNonce, err := generateProbeNonce()
	if err != nil {
		return fmt.Errorf("generate CAR probe nonce: %w", err)
	}

	// Write synthetic probe_token.txt in a temporary source dir and stage it
	// into a read-only workspace (ModeBAR stages ONLY the synthetic file, with zero repo leakage).
	srcDir, err := os.MkdirTemp("", "skeptics-probe-src-*")
	if err != nil {
		return fmt.Errorf("create probe source dir: %w", err)
	}
	probeFile := filepath.Join(srcDir, "probe_token.txt")
	if err := os.WriteFile(probeFile, []byte("PROBE_TOKEN="+expectedNonce+"\n"), 0o600); err != nil {
		_ = os.RemoveAll(srcDir)
		return fmt.Errorf("write probe token file: %w", err)
	}

	ws, stageErr := evidence.Stage(ctx, evidence.StageRequest{
		Mode:    evidence.ModeBAR,
		Targets: []string{probeFile},
	})
	_ = os.RemoveAll(srcDir)
	if stageErr != nil {
		return stageErr
	}
	if r.OnWorkspace != nil {
		r.OnWorkspace(ws.Dir)
	}
	defer func() {
		if closeErr := ws.Close(); closeErr != nil {
			fmt.Fprintf(stderr, "skeptics: warning: failed to clean up CAR probe workspace %q: %v\n", ws.Dir, closeErr)
		}
	}()

	var invokeReq provider.InvokeRequest
	// Select delivery purely via Capabilities().SupportsReadOnlyTools (never branch on prov.Name()).
	if prov.Capabilities().SupportsReadOnlyTools {
		invokeReq = provider.InvokeRequest{
			SystemPrompt: "You are responding to a read-only workspace probe. Use your Read tool to read targets/01-probe_token.txt and return ONLY valid JSON matching the schema.",
			UserPrompt:   "Read the file targets/01-probe_token.txt in your workspace, extract the exact value after PROBE_TOKEN=, and return JSON {\"status\":\"ok\",\"token\":\"<exact value>\"}.",
			JSONSchema:   probeCARSchema,
			ToolPolicy:   provider.ToolPolicyReadOnly,
			WorkspaceDir: ws.Dir,
			Model:        provCfg.Model,
			Timeout:      provCfg.Timeout,
		}
	} else {
		pack, err := ws.InlinePack(maxInlineBytes)
		if err != nil {
			return err
		}
		invokeReq = provider.InvokeRequest{
			SystemPrompt: "You are responding to an inline evidence probe. Extract the exact PROBE_TOKEN value from the untrusted evidence below and return ONLY valid JSON matching the schema.",
			UserPrompt:   "Extract the exact value after PROBE_TOKEN= from the evidence below and return JSON {\"status\":\"ok\",\"token\":\"<exact value>\"}.\n\n" + pack.Text,
			JSONSchema:   probeCARSchema,
			ToolPolicy:   provider.ToolPolicyNone,
			WorkspaceDir: ws.Dir,
			Model:        provCfg.Model,
			Timeout:      provCfg.Timeout,
		}
	}

	resp, err := prov.Invoke(ctx, invokeReq)
	if err != nil {
		return err
	}
	if err := provider.ValidateJSON(probeCARSchema, []byte(resp.Content)); err != nil {
		return err
	}

	var parsed struct {
		Status string `json:"status"`
		Token  string `json:"token"`
	}
	if err := json.Unmarshal([]byte(resp.Content), &parsed); err != nil {
		return fmt.Errorf("parse probe CAR JSON output: %w", err)
	}
	if parsed.Token != expectedNonce {
		return fmt.Errorf("probe token mismatch: expected %q, got %q", expectedNonce, parsed.Token)
	}

	writeProbeOutput(stdout, prov.Name(), evidence.ModeCAR, resp)
	return nil
}

func writeProbeOutput(w io.Writer, provName string, mode evidence.Mode, resp provider.InvokeResponse) {
	fmt.Fprintf(w, "Provider: %s\n", provName)
	fmt.Fprintf(w, "Mode: %s\n", mode)
	fmt.Fprintf(w, "Latency: %s\n", resp.Duration.Round(time.Millisecond))
	fmt.Fprintf(w, "Output: %s\n", strings.TrimSpace(resp.Content))
}

func generateProbeNonce() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

func extractProbeToken(text string) (string, bool) {
	const prefix = "PROBE_TOKEN="
	search := text
	for {
		idx := strings.Index(search, prefix)
		if idx < 0 {
			return "", false
		}
		rest := search[idx+len(prefix):]
		end := strings.IndexAny(rest, "\r\n \t")
		cand := rest
		if end >= 0 {
			cand = rest[:end]
		}
		if cand != "" {
			return cand, true
		}
		search = rest
	}
}

func defaultProbeMockConfig(mode evidence.Mode) *provider.MockConfig {
	return &provider.MockConfig{
		SupportsReadOnlyTools: false,
		ResponseFunc: func(ctx context.Context, req provider.InvokeRequest) (string, error) {
			if mode == evidence.ModeBAR {
				return `{"status":"ok","provider":"mock"}`, nil
			}
			tok, ok := extractProbeToken(req.UserPrompt)
			if !ok {
				return "", fmt.Errorf("mock probe could not find PROBE_TOKEN in prompt")
			}
			b, err := json.Marshal(map[string]string{
				"status": "ok",
				"token":  tok,
			})
			if err != nil {
				return "", err
			}
			return string(b), nil
		},
	}
}
