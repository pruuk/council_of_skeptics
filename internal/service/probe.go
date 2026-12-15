package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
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

// ProbeRequest configures a provider connectivity and isolation probe.
type ProbeRequest struct {
	ConfigPath string
	Mode       string // "", "bar", or "car"; empty defaults to "bar" ("auto" rejected)
	Profile    string
	Provider   string
	Model      string
	Timeout    time.Duration
	MaxRetries *int
}

// ProbeResult holds the structured result of a BAR or CAR provider probe.
type ProbeResult struct {
	Status        string        `json:"status"`
	Mode          string        `json:"mode"`
	Provider      string        `json:"provider"`
	Model         string        `json:"model"`
	Delivery      string        `json:"delivery"`
	NonceVerified bool          `json:"nonce_verified"`
	IsolationNote string        `json:"isolation_note,omitempty"`
	DurationMs    int64         `json:"duration_ms"`
	Duration      time.Duration `json:"-"`
	Output        string        `json:"-"`
}

// Probe verifies provider connectivity, isolation flags, and structured JSON
// output in BAR or CAR mode. Probe NEVER loads repo-local skeptics.yaml.
func (s *Service) Probe(ctx context.Context, req ProbeRequest, stderr io.Writer) (ProbeResult, error) {
	if err := validateProviderParams(req.Profile, req.Provider, req.Model, req.Timeout, req.MaxRetries); err != nil {
		return ProbeResult{}, err
	}

	modeStr := req.Mode
	if modeStr == "" {
		modeStr = string(evidence.ModeBAR)
	}
	mode := evidence.Mode(modeStr)
	if err := mode.Validate(); err != nil {
		return ProbeResult{}, err
	}

	// probe NEVER loads repo-local skeptics.yaml (policyNever -> AllowRepoConfig: false).
	loaded, err := loadTwoPhaseConfig(s, twoPhaseConfigOptions{
		policy:       policyNever,
		modeFallback: fallbackBAR,
		configPath:   req.ConfigPath,
		profileName:  req.Profile,
		providerName: req.Provider,
		modelFlag:    req.Model,
		timeoutFlag:  req.Timeout,
		maxRetries:   req.MaxRetries,
	})
	if err != nil {
		return ProbeResult{}, err
	}

	pp := providerParams{
		profile:    req.Profile,
		provider:   req.Provider,
		model:      req.Model,
		timeout:    req.Timeout,
		maxRetries: req.MaxRetries,
	}
	provCfg, err := resolveProviderConfig(loaded.cfg, pp, false, loaded.getenv)
	if err != nil {
		return ProbeResult{}, err
	}

	// Provide a deterministic probe fixture for the built-in mock provider
	// when no custom MockConfig is supplied.
	if provCfg.Provider == string(config.ProviderMock) && provCfg.Mock == nil {
		provCfg.Mock = defaultProbeMockConfig(mode)
	}

	syncStderr := NewSyncWriter(stderr)

	rawProv, err := s.providerFactory()(provCfg)
	if err != nil {
		return ProbeResult{}, err
	}
	prov, err := wrapWithRetry(rawProv, loaded.cfg.Retry, syncStderr, "probe")
	if err != nil {
		return ProbeResult{}, err
	}

	if mode == evidence.ModeBAR {
		return s.runProbeBAR(ctx, prov, provCfg, syncStderr)
	}
	return s.runProbeCAR(ctx, prov, provCfg, loaded.cfg.StagingCaps.MaxInlineBytes, syncStderr)
}

func (s *Service) runProbeBAR(ctx context.Context, prov provider.Provider, provCfg provider.ProviderConfig, stderr io.Writer) (ProbeResult, error) {
	// Stage an empty read-only temp dir so claude never inherits the host repo CWD
	// and inherits identical UID-drop ownership/cleanup semantics as Stage().
	ws, err := evidence.StageEmptyReadOnly()
	if err != nil {
		return ProbeResult{}, fmt.Errorf("create empty BAR probe workspace: %w", err)
	}
	s.notifyWorkspace(ws.Dir)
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
		return ProbeResult{}, err
	}
	if err := provider.ValidateJSON(probeBARSchema, []byte(resp.Content)); err != nil {
		return ProbeResult{}, err
	}

	model := resp.Model
	if model == "" {
		model = provCfg.Model
	}
	return ProbeResult{
		Status:        "ok",
		Mode:          string(evidence.ModeBAR),
		Provider:      prov.Name(),
		Model:         model,
		Delivery:      "none",
		NonceVerified: false,
		IsolationNote: "BAR probe verifies provider connectivity and isolation flags with an empty workspace; nonce verification applies to CAR mode only.",
		DurationMs:    resp.Duration.Milliseconds(),
		Duration:      resp.Duration,
		Output:        strings.TrimSpace(resp.Content),
	}, nil
}

func (s *Service) runProbeCAR(ctx context.Context, prov provider.Provider, provCfg provider.ProviderConfig, maxInlineBytes int64, stderr io.Writer) (ProbeResult, error) {
	expectedNonce, err := generateProbeNonce()
	if err != nil {
		return ProbeResult{}, fmt.Errorf("generate CAR probe nonce: %w", err)
	}

	// Write synthetic probe_token.txt in a temporary source dir and stage it
	// into a read-only workspace (ModeBAR stages ONLY the synthetic file, with zero repo leakage).
	srcDir, err := os.MkdirTemp("", "skeptics-probe-src-*")
	if err != nil {
		return ProbeResult{}, fmt.Errorf("create probe source dir: %w", err)
	}
	probeFile := filepath.Join(srcDir, "probe_token.txt")
	if err := os.WriteFile(probeFile, []byte("PROBE_TOKEN="+expectedNonce+"\n"), 0o600); err != nil {
		_ = os.RemoveAll(srcDir)
		return ProbeResult{}, fmt.Errorf("write probe token file: %w", err)
	}

	ws, stageErr := evidence.Stage(ctx, evidence.StageRequest{
		Mode:    evidence.ModeBAR,
		Targets: []string{probeFile},
	})
	_ = os.RemoveAll(srcDir)
	if stageErr != nil {
		return ProbeResult{}, stageErr
	}
	s.notifyWorkspace(ws.Dir)
	defer func() {
		if closeErr := ws.Close(); closeErr != nil {
			fmt.Fprintf(stderr, "skeptics: warning: failed to clean up CAR probe workspace %q: %v\n", ws.Dir, closeErr)
		}
	}()

	var invokeReq provider.InvokeRequest
	var delivery string
	// Select delivery purely via Capabilities().SupportsReadOnlyTools (never branch on prov.Name()).
	if prov.Capabilities().SupportsReadOnlyTools {
		delivery = "read-only-tools"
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
		delivery = "inline"
		pack, err := ws.InlinePack(maxInlineBytes)
		if err != nil {
			return ProbeResult{}, err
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
		return ProbeResult{}, err
	}
	if err := provider.ValidateJSON(probeCARSchema, []byte(resp.Content)); err != nil {
		return ProbeResult{}, err
	}

	var parsed struct {
		Status string `json:"status"`
		Token  string `json:"token"`
	}
	if err := json.Unmarshal([]byte(resp.Content), &parsed); err != nil {
		return ProbeResult{}, fmt.Errorf("parse probe CAR JSON output: %w", err)
	}
	if parsed.Token != expectedNonce {
		return ProbeResult{}, fmt.Errorf("probe token mismatch: expected %q, got %q", expectedNonce, parsed.Token)
	}

	model := resp.Model
	if model == "" {
		model = provCfg.Model
	}
	return ProbeResult{
		Status:        "ok",
		Mode:          string(evidence.ModeCAR),
		Provider:      prov.Name(),
		Model:         model,
		Delivery:      delivery,
		NonceVerified: true,
		IsolationNote: "CAR probe verified staged nonce readback via " + delivery + ".",
		DurationMs:    resp.Duration.Milliseconds(),
		Duration:      resp.Duration,
		Output:        strings.TrimSpace(resp.Content),
	}, nil
}

func generateProbeNonce() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

// ExtractProbeToken parses the token value following PROBE_TOKEN= in text.
func ExtractProbeToken(text string) (string, bool) {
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
			tok, ok := ExtractProbeToken(req.UserPrompt)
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
