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
		configPath string
		modeFlag   string
		pf         providerFlags
	)

	fs.StringVar(&configPath, "config", "", "Path to explicit trusted YAML config file")
	pf.register(fs)
	fs.StringVar(&modeFlag, "mode", string(evidence.ModeBAR), "Probe mode: bar or car")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w: %v", secerr.ErrValidation, err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected positional arguments: %s", secerr.ErrValidation, strings.Join(fs.Args(), " "))
	}

	if err := pf.validate(fs); err != nil {
		return err
	}

	mode := evidence.Mode(modeFlag)
	if err := mode.Validate(); err != nil {
		return err
	}

	// probe NEVER loads repo-local skeptics.yaml (policyNever -> AllowRepoConfig: false).
	loaded, err := loadTwoPhaseConfig(r, twoPhaseConfigOptions{
		policy:       policyNever,
		modeFallback: fallbackBAR,
		configPath:   configPath,
		profileName:  pf.profile,
		providerName: pf.provider,
		modelFlag:    pf.model,
		timeoutFlag:  pf.timeout,
		maxRetries:   pf.maxRetriesOverride(),
	})
	if err != nil {
		return err
	}

	provCfg, err := resolveProviderConfig(loaded.cfg, pf, loaded.getenv)
	if err != nil {
		return err
	}

	// Provide a deterministic probe fixture for the built-in mock provider
	// when no custom MockConfig is supplied.
	if provCfg.Provider == string(config.ProviderMock) && provCfg.Mock == nil {
		provCfg.Mock = defaultProbeMockConfig(mode)
	}

	syncStderr := newSyncWriter(stderr)

	rawProv, err := r.ProviderFactory(provCfg)
	if err != nil {
		return err
	}
	prov, err := wrapWithRetry(rawProv, loaded.cfg.Retry, syncStderr, "probe")
	if err != nil {
		return err
	}

	if mode == evidence.ModeBAR {
		return r.runProbeBAR(ctx, prov, provCfg, stdout, syncStderr)
	}
	return r.runProbeCAR(ctx, prov, provCfg, loaded.cfg.StagingCaps.MaxInlineBytes, stdout, syncStderr)
}

func (r *Runner) runProbeBAR(ctx context.Context, prov provider.Provider, provCfg provider.ProviderConfig, stdout, stderr io.Writer) error {
	// Stage an empty read-only temp dir so claude never inherits the host repo CWD
	// and inherits identical UID-drop ownership/cleanup semantics as Stage().
	ws, err := evidence.StageEmptyReadOnly()
	if err != nil {
		return fmt.Errorf("create empty BAR probe workspace: %w", err)
	}
	if r.OnWorkspace != nil {
		r.OnWorkspace(ws.Dir)
	}
	defer func() {
		if closeErr := ws.Close(); closeErr != nil {
			fmt.Fprintf(stderr, "skeptics: warning: failed to clean up BAR probe workspace %q: %v\n", ws.Dir, closeErr)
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
		WorkspaceDir: ws.Dir,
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
			SystemPrompt: "You are responding to a read-only workspace probe. Use your file-reading tool to read targets/01-probe_token.txt and return ONLY valid JSON matching the schema.",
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
