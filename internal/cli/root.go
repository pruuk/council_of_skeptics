// Package cli implements the Council of Skeptics command-line subcommands
// (review, estimate, stage, probe, mcp, version), flag parsing, and output formatting.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime/debug"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/mcpserver"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

// Version is the CLI version string, overridable at build time via -ldflags.
var Version = "0.1.0-dev"

// readBuildInfo is injectable for testing runVersion.
var readBuildInfo = debug.ReadBuildInfo

type cliService interface {
	mcpserver.Backend
	Stage(ctx context.Context, req service.StageRequest, stderr io.Writer) (service.StageOutput, error)
}

// Runner executes CLI subcommands with injectable dependencies for testing.
type Runner struct {
	// Stdin is the input stream for stdio subcommands. Defaults to os.Stdin when nil.
	Stdin io.Reader
	// ProviderFactory constructs a Provider from ProviderConfig. Defaults to provider.New.
	ProviderFactory func(cfg provider.ProviderConfig) (provider.Provider, error)
	// LoadOptionsHook allows tests to customize config.LoadOptions (e.g. DisableUserConfig, Getenv).
	LoadOptionsHook func(opts *config.LoadOptions)
	// OnWorkspace is an optional observer invoked with a staged workspace directory before Close().
	// Implementations MUST be concurrency-safe when used under concurrent MCP calls.
	OnWorkspace func(dir string)
	// svcOverride is an unexported test hook allowing unit tests to capture exact
	// service requests constructed by CLI flag parsing.
	svcOverride cliService
}

// DefaultRunner returns a Runner wired with production defaults.
func DefaultRunner() *Runner {
	return &Runner{
		ProviderFactory: provider.New,
	}
}

// Run executes the CLI using production defaults.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return DefaultRunner().Run(ctx, args, stdout, stderr)
}

// Run dispatches the top-level subcommand (review, estimate, stage, probe, mcp, version).
func (r *Runner) Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if r == nil {
		r = DefaultRunner()
	}
	if r.ProviderFactory == nil {
		r.ProviderFactory = provider.New
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	if len(args) == 0 {
		printRootUsage(stderr)
		return fmt.Errorf("%w: missing subcommand (expected: review, estimate, stage, probe, mcp, version)", secerr.ErrValidation)
	}

	switch args[0] {
	case "-h", "--help", "help":
		printRootUsage(stdout)
		return nil
	case "review":
		return r.runReview(ctx, args[1:], stdout, stderr)
	case "estimate":
		return r.runEstimate(ctx, args[1:], stdout, stderr)
	case "stage":
		return r.runStage(ctx, args[1:], stdout, stderr)
	case "probe":
		return r.runProbe(ctx, args[1:], stdout, stderr)
	case "mcp":
		return r.runMCP(ctx, args[1:], stdout, stderr)
	case "version":
		return r.runVersion(args[1:], stdout, stderr)
	default:
		printRootUsage(stderr)
		return fmt.Errorf("%w: unknown subcommand %q (expected: review, estimate, stage, probe, mcp, version)", secerr.ErrValidation, args[0])
	}
}

func (r *Runner) runVersion(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w: %v", secerr.ErrValidation, err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected arguments for version: %s", secerr.ErrValidation, strings.Join(fs.Args(), " "))
	}
	info, ok := readBuildInfo()
	if !ok {
		info = nil
	}
	fmt.Fprintln(stdout, formatVersion(Version, info))
	return nil
}

func formatVersion(base string, info *debug.BuildInfo) string {
	if info == nil {
		return fmt.Sprintf("skeptics %s", base)
	}
	var rev string
	var modified bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = strings.TrimSpace(s.Value)
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	if rev == "" {
		return fmt.Sprintf("skeptics %s", base)
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	if modified {
		rev += "-dirty"
	}
	return fmt.Sprintf("skeptics %s (%s)", base, rev)
}

// TranslateSignalError wraps err with secerr.ErrInterrupted when sigCtx was
// canceled by an OS signal (SIGINT/SIGTERM), ensuring secerr.ExitCode returns 130.
func TranslateSignalError(sigCtx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if sigCtx != nil && sigCtx.Err() != nil && !errors.Is(err, secerr.ErrInterrupted) {
		return fmt.Errorf("%w: %v", secerr.ErrInterrupted, err)
	}
	return err
}

func printRootUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: skeptics <command> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  review    Run the 5-stage Skeptics' Room review pipeline and emit Markdown/JSON report")
	fmt.Fprintln(w, "  estimate  Preview Estimator mode, access policy, and reviewer panel without LLM calls")
	fmt.Fprintln(w, "  stage     Stage an isolated, read-only evidence workspace (BAR or CAR)")
	fmt.Fprintln(w, "  probe     Verify provider connectivity, isolation flags, and structured JSON output")
	fmt.Fprintln(w, "  mcp       Run a local Model Context Protocol (MCP) server over stdio")
	fmt.Fprintln(w, "  version   Print CLI version")
}

// stringSliceFlag implements flag.Value for repeatable string flags (--target, --rules).
type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(val string) error {
	if strings.TrimSpace(val) == "" {
		return fmt.Errorf("flag value must not be empty")
	}
	*s = append(*s, val)
	return nil
}

func (r *Runner) service() cliService {
	if r.svcOverride != nil {
		return r.svcOverride
	}
	return &service.Service{
		ProviderFactory: r.ProviderFactory,
		LoadOptionsHook: r.LoadOptionsHook,
		OnWorkspace:     r.OnWorkspace,
	}
}
