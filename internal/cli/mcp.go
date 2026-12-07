package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/mcpserver"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

func (r *Runner) runMCP(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		configPath           string
		roots                stringSliceFlag
		maxConcurrentReviews int
		saveReports          bool
	)

	fs.StringVar(&configPath, "config", "", "Path to explicit trusted YAML config file (server-level only)")
	fs.Var(&roots, "root", "Allowlisted host root directory for tool paths (repeatable)")
	fs.IntVar(&maxConcurrentReviews, "max-concurrent-reviews", 0, "Maximum concurrent sync and async review tool calls (0 = unlimited)")
	fs.BoolVar(&saveReports, "save-reports", true, "Automatically save completed Markdown review reports to <target-dir>/skeptics-reviews/<stem>-<timestamp>.md")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w: %v", secerr.ErrValidation, err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected positional arguments: %s", secerr.ErrValidation, strings.Join(fs.Args(), " "))
	}
	if maxConcurrentReviews < 0 {
		return fmt.Errorf("%w: --max-concurrent-reviews must be >= 0 (got %d)", secerr.ErrValidation, maxConcurrentReviews)
	}

	stdin := r.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	syncStderr := service.NewSyncWriter(stderr)

	return mcpserver.Serve(ctx, mcpserver.Config{
		ConfigPath:           configPath,
		Roots:                []string(roots),
		MaxConcurrentReviews: maxConcurrentReviews,
		SaveReports:          saveReports,
		Version:              Version,
	}, r.service(), stdin, stdout, syncStderr)
}
