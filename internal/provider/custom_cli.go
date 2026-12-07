package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

var (
	customCLIModelFlagRE = regexp.MustCompile(`^--?[A-Za-z0-9][A-Za-z0-9_-]*$`)
	customCLIEnvNameRE   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// CustomCLIConfig configures the declarative trusted-only generic CLI adapter.
type CustomCLIConfig struct {
	Binary                string
	Args                  []string
	ModelFlag             string
	Model                 string
	OutputFormat          string // "" or "raw_json", or "json_envelope"
	EnvelopeField         string
	SupportsReadOnlyTools bool
	EnvAllowlist          []string
	DefaultTimeout        time.Duration
	MaxOutputBytes        int64

	// Unexported test seams (default to OS implementations when nil).
	resolveCmd func(binary, defaultBinary string) (ResolvedCommand, error)
	baseEnv    func() []string
}

// CustomCLIProvider executes a user-configured headless CLI from trusted config.
type CustomCLIProvider struct {
	binary                string
	args                  []string
	modelFlag             string
	model                 string
	outputFormat          string
	envelopeField         string
	supportsReadOnlyTools bool
	envAllowlist          []string
	defaultTimeout        time.Duration
	maxOutputBytes        int64
	resolveCmd            func(binary, defaultBinary string) (ResolvedCommand, error)
	baseEnv               func() []string
}

var _ Provider = (*CustomCLIProvider)(nil)

// NewCustomCLIProvider validates cfg and constructs a CustomCLIProvider.
func NewCustomCLIProvider(cfg CustomCLIConfig) (*CustomCLIProvider, error) {
	if strings.TrimSpace(cfg.Binary) == "" {
		return nil, fmt.Errorf("%w: cli binary must not be empty", secerr.ErrValidation)
	}
	if strings.ContainsAny(cfg.Binary, "\x00\r\n") {
		return nil, fmt.Errorf("%w: cli binary must not contain NUL or newline characters", secerr.ErrValidation)
	}

	if cfg.ModelFlag != "" && !customCLIModelFlagRE.MatchString(cfg.ModelFlag) {
		return nil, fmt.Errorf("%w: cli model_flag %q is invalid (must match ^--?[A-Za-z0-9][A-Za-z0-9_-]*$)", secerr.ErrValidation, cfg.ModelFlag)
	}
	if cfg.Model != "" {
		if cfg.ModelFlag == "" {
			return nil, fmt.Errorf("%w: cli model %q specified but model_flag is empty", secerr.ErrValidation, cfg.Model)
		}
		if strings.HasPrefix(cfg.Model, "-") {
			return nil, fmt.Errorf("%w: cli model %q must not start with '-'", secerr.ErrValidation, cfg.Model)
		}
	}

	outFmt := cfg.OutputFormat
	if outFmt == "" {
		outFmt = "raw_json"
	}
	switch outFmt {
	case "raw_json":
		if cfg.EnvelopeField != "" {
			return nil, fmt.Errorf("%w: cli envelope_field must be empty when output_format is %q", secerr.ErrValidation, outFmt)
		}
	case "json_envelope":
		if strings.TrimSpace(cfg.EnvelopeField) == "" {
			return nil, fmt.Errorf("%w: cli envelope_field is required when output_format is %q", secerr.ErrValidation, outFmt)
		}
	default:
		return nil, fmt.Errorf("%w: invalid cli output_format %q (must be raw_json or json_envelope)", secerr.ErrValidation, cfg.OutputFormat)
	}

	for _, envName := range cfg.EnvAllowlist {
		if !customCLIEnvNameRE.MatchString(envName) {
			return nil, fmt.Errorf("%w: invalid cli env_allowlist entry %q (must match ^[A-Za-z_][A-Za-z0-9_]*$)", secerr.ErrValidation, envName)
		}
	}

	maxBytes := cfg.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxResponseBytes
	}
	envFn := cfg.baseEnv
	if envFn == nil {
		envFn = os.Environ
	}

	return &CustomCLIProvider{
		binary:                cfg.Binary,
		args:                  slices.Clone(cfg.Args),
		modelFlag:             cfg.ModelFlag,
		model:                 cfg.Model,
		outputFormat:          outFmt,
		envelopeField:         cfg.EnvelopeField,
		supportsReadOnlyTools: cfg.SupportsReadOnlyTools,
		envAllowlist:          slices.Clone(cfg.EnvAllowlist),
		defaultTimeout:        cfg.DefaultTimeout,
		maxOutputBytes:        maxBytes,
		resolveCmd:            cfg.resolveCmd,
		baseEnv:               envFn,
	}, nil
}

func (p *CustomCLIProvider) Name() string {
	return "cli"
}

func (p *CustomCLIProvider) Capabilities() Capabilities {
	return Capabilities{SupportsReadOnlyTools: p.supportsReadOnlyTools}
}

func (p *CustomCLIProvider) Invoke(ctx context.Context, req InvokeRequest) (InvokeResponse, error) {
	start := time.Now()
	if err := req.ToolPolicy.Validate(); err != nil {
		return InvokeResponse{}, err
	}
	if req.ToolPolicy == ToolPolicyReadOnly && !p.supportsReadOnlyTools {
		return InvokeResponse{}, fmt.Errorf("%w: cli provider does not support ToolPolicyReadOnly (supports_read_only_tools is false)", secerr.ErrValidation)
	}
	if strings.TrimSpace(req.WorkspaceDir) == "" {
		return InvokeResponse{}, fmt.Errorf("%w: cli provider requires a non-empty WorkspaceDir (never inherits host CWD)", secerr.ErrIsolation)
	}

	model := req.Model
	if model == "" {
		model = p.model
	}
	if model != "" {
		if p.modelFlag == "" {
			return InvokeResponse{}, fmt.Errorf("%w: cli model %q specified but model_flag is not configured", secerr.ErrValidation, model)
		}
		if strings.HasPrefix(model, "-") {
			return InvokeResponse{}, fmt.Errorf("%w: cli model %q must not start with '-'", secerr.ErrValidation, model)
		}
	}

	args := slices.Clone(p.args)
	if model != "" {
		args = append(args, p.modelFlag, model)
	}

	stdinPrompt, err := buildStdinPrompt(req, p.supportsReadOnlyTools)
	if err != nil {
		return InvokeResponse{}, err
	}

	res, err := runCLISubprocess(ctx, cliRunRequest{
		ProviderName:   p.Name(),
		Binary:         p.binary,
		DefaultBinary:  p.binary,
		Args:           args,
		Stdin:          stdinPrompt,
		WorkspaceDir:   req.WorkspaceDir,
		Timeout:        req.Timeout,
		DefaultTimeout: p.defaultTimeout,
		MaxOutputBytes: p.maxOutputBytes,
		BaseEnv:        p.baseEnv,
		ExtraAllowEnv:  p.envAllowlist,
		DenyEnv:        nil, // Empty denylist: allowlisted keys pass through, unallowlisted host vars stay stripped.
		ResolveCmd:     p.resolveCmd,
	})
	if err != nil {
		return InvokeResponse{}, err
	}

	if res.WaitErr != nil {
		return InvokeResponse{}, classifyCustomCLIFailure(res.Stderr, res.Stdout, res.WaitErr)
	}

	var (
		extracted []byte
		content   string
	)

	switch p.outputFormat {
	case "json_envelope":
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal([]byte(res.Stdout), &envelope); err != nil {
			return InvokeResponse{}, &SchemaValidationError{
				RawOutput: res.Stdout,
				Cause:     fmt.Errorf("invalid cli JSON envelope: %w", err),
			}
		}
		rawField, ok := envelope[p.envelopeField]
		if !ok {
			return InvokeResponse{}, &SchemaValidationError{
				RawOutput: res.Stdout,
				Cause:     fmt.Errorf("cli JSON envelope missing field %q", p.envelopeField),
			}
		}
		var strVal string
		if err := json.Unmarshal(rawField, &strVal); err == nil {
			if len(req.JSONSchema) > 0 {
				extracted = ExtractJSONPayload(strVal)
				content = string(extracted)
			} else {
				content = strVal
			}
		} else {
			trimmedField := bytes.TrimSpace(rawField)
			extracted = trimmedField
			content = string(trimmedField)
		}
	default: // "raw_json"
		if len(req.JSONSchema) > 0 {
			extracted = ExtractJSONPayload(res.Stdout)
			content = string(extracted)
		} else {
			content = res.Stdout
		}
	}

	if len(req.JSONSchema) > 0 {
		if err := ValidateJSON(req.JSONSchema, extracted); err != nil {
			var sve *SchemaValidationError
			if errors.As(err, &sve) {
				return InvokeResponse{}, &SchemaValidationError{
					RawOutput: res.Stdout,
					Cause:     sve.Cause,
				}
			}
			return InvokeResponse{}, err
		}
	}

	return InvokeResponse{
		Content:   content,
		RawOutput: res.Stdout,
		Provider:  p.Name(),
		Model:     model,
		Duration:  time.Since(start),
	}, nil
}

func classifyCustomCLIFailure(stderrStr, stdoutStr string, waitErr error) error {
	combined := strings.ToLower(strings.Join([]string{stderrStr, stdoutStr}, " "))

	if strings.Contains(combined, "429") ||
		strings.Contains(combined, "rate limit") ||
		strings.Contains(combined, "too many requests") ||
		strings.Contains(combined, "quota") {
		return fmt.Errorf("%w: cli rate limited: %s", ErrRateLimited, truncateForError(firstNonEmpty(stderrStr, stdoutStr), 256))
	}

	if strings.Contains(combined, "401") ||
		strings.Contains(combined, "403") ||
		strings.Contains(combined, "unauthorized") ||
		strings.Contains(combined, "unauthenticated") ||
		strings.Contains(combined, "authentication") ||
		strings.Contains(combined, "forbidden") ||
		strings.Contains(combined, "invalid api key") {
		return fmt.Errorf("%w: cli authentication error: %s", ErrAuth, truncateForError(firstNonEmpty(stderrStr, stdoutStr), 256))
	}

	if strings.Contains(combined, "500") ||
		strings.Contains(combined, "502") ||
		strings.Contains(combined, "503") ||
		strings.Contains(combined, "504") ||
		strings.Contains(combined, "unavailable") ||
		strings.Contains(combined, "overloaded") ||
		strings.Contains(combined, "bad gateway") ||
		strings.Contains(combined, "connection refused") ||
		strings.Contains(combined, "connection reset") ||
		strings.Contains(combined, "network") {
		return fmt.Errorf("%w: cli unavailable: %s", ErrUnavailable, truncateForError(firstNonEmpty(stderrStr, stdoutStr), 256))
	}

	return fmt.Errorf("cli exited with error (%v): %s", waitErr, truncateForError(firstNonEmpty(stderrStr, stdoutStr), 512))
}
