package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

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

	// CLI rejects explicit --mode "" (and invalid modes such as "auto").
	if err := evidence.Mode(modeFlag).Validate(); err != nil {
		return err
	}

	res, err := r.service().Probe(ctx, service.ProbeRequest{
		ConfigPath: configPath,
		Mode:       modeFlag,
		Profile:    pf.profile,
		Provider:   pf.provider,
		Model:      pf.model,
		Timeout:    pf.timeout,
		MaxRetries: pf.maxRetriesOverride(),
	}, stderr)
	if err != nil {
		return err
	}

	writeProbeOutput(stdout, res)
	return nil
}

func writeProbeOutput(w io.Writer, res service.ProbeResult) {
	fmt.Fprintf(w, "Provider: %s\n", res.Provider)
	fmt.Fprintf(w, "Mode: %s\n", res.Mode)
	fmt.Fprintf(w, "Latency: %s\n", res.Duration.Round(time.Millisecond))
	fmt.Fprintf(w, "Output: %s\n", res.Output)
}
