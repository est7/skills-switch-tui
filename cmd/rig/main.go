package main

import (
	"context"
	"os"

	"github.com/loaful/agentrig/internal/cli"
)

var version = "dev"

func main() {
	// Ctrl-C or SIGTERM cancels the command context with a typed signal cause so
	// long-running operations abort and map cleanly to exit 130 or 143.
	ctx, stop := cli.WithSignalContext(context.Background())
	code := cli.Execute(ctx, version, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
