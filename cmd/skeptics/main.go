package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/pruuk/council_of_skeptics/internal/cli"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func main() {
	// Keep os.Exit outside run() so all deferred cleanup (including ws.Close())
	// executes cleanly on normal exit, errors, and SIGINT/SIGTERM.
	os.Exit(run())
}

func run() int {
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := cli.Run(sigCtx, os.Args[1:], os.Stdout, os.Stderr)
	if err != nil {
		err = cli.TranslateSignalError(sigCtx, err)
		fmt.Fprintf(os.Stderr, "skeptics: %v\n", err)
		return secerr.ExitCode(err)
	}
	return 0
}
