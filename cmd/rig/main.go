package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/est7/agentrig/internal/cli"
)

var version = "dev"

func main() {
	// Ctrl-C or SIGTERM cancels the command context so long-running git
	// operations (sources add/update/remove) abort instead of running on
	// after the user gave up.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Execute(ctx, version, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
