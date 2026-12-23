package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

func (r *Runner) runStage(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("stage", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		configPath string
		sf         stageFlags
	)

	fs.StringVar(&configPath, "config", "", "Path to explicit trusted YAML config file")
	sf.register(fs)

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w: %v", secerr.ErrValidation, err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected positional arguments: %s", secerr.ErrValidation, strings.Join(fs.Args(), " "))
	}

	if err := sf.validate(fs); err != nil {
		return err
	}

	out, err := r.service().Stage(ctx, service.StageRequest{
		ConfigPath:     configPath,
		Mode:           sf.mode,
		RepoRoot:       sf.repoRoot,
		Targets:        []string(sf.targets),
		DiffSpec:       sf.diffSpec,
		Rules:          []string(sf.rules),
		FocusPaths:     []string(sf.focusPaths),
		ExcludeGlobs:   []string(sf.excludeGlobs),
		Task:           sf.task,
		TaskFile:       sf.taskFile,
		MaxInlineBytes: sf.maxInlineBytes,
		KeepStage:      sf.keepStage,
	}, stderr)
	if err != nil {
		return err
	}

	writeStageManifest(stdout, out, sf.keepStage)
	return nil
}

func writeStageManifest(w io.Writer, out service.StageOutput, keepStage bool) {
	m := out.Manifest
	fmt.Fprintf(w, "Mode: %s\n", m.Mode)
	if keepStage {
		fmt.Fprintf(w, "Workspace: %s\n", out.WorkspaceDir)
	}
	fmt.Fprintf(w, "Total bytes: %d\n", m.TotalBytes)
	fmt.Fprintf(w, "Staged files (%d):\n", len(m.StagedFiles))
	for _, sf := range m.StagedFiles {
		if sf.Redactions > 0 {
			fmt.Fprintf(w, "  - %s (role=%s, bytes=%d, redactions=%d)\n", sf.RelPath, sf.Role, sf.Bytes, sf.Redactions)
		} else {
			fmt.Fprintf(w, "  - %s (role=%s, bytes=%d)\n", sf.RelPath, sf.Role, sf.Bytes)
		}
	}
	if len(m.Excluded) > 0 {
		fmt.Fprintf(w, "Excluded (%d):\n", len(m.Excluded))
		for _, ex := range m.Excluded {
			fmt.Fprintf(w, "  - %s: %s\n", ex.Path, ex.Reason)
		}
	}
	if len(m.Truncations) > 0 {
		fmt.Fprintf(w, "Truncations (%d):\n", len(m.Truncations))
		for _, tr := range m.Truncations {
			fmt.Fprintf(w, "  - %s\n", tr)
		}
	}
	if len(m.Warnings) > 0 {
		fmt.Fprintf(w, "Warnings (%d):\n", len(m.Warnings))
		for _, warn := range m.Warnings {
			fmt.Fprintf(w, "  - %s\n", warn)
		}
	}
}
