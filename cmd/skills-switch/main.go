package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/est7/skills-switch-tui/internal/cli"
)

var version = "dev"

func main() {
	// Ctrl-C or SIGTERM cancels the command context so long-running git
	// operations (source add/update/remove) abort instead of running on
	// after the user gave up.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := cli.NewRootCommand(version).ExecuteContext(ctx)
	var exit *cli.ExitError
	if err != nil && !errors.As(err, &exit) {
		fmt.Fprintln(os.Stderr, err)
	}
	stop()
	os.Exit(cli.ExitCode(err))
}
