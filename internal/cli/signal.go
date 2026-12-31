package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

type signalError struct {
	sig os.Signal
}

func (e *signalError) Error() string {
	return fmt.Sprintf("interrupted by signal %v", e.sig)
}

func (e *signalError) ExitCode() int {
	if e.sig == syscall.SIGTERM {
		return ExitTerminated
	}
	return ExitInterrupt
}

// WithSignalContext returns a context that cancels with a typed signal cause on
// SIGINT or SIGTERM so the CLI exits with 130 or 143 even when a subprocess
// (such as git) fails as a consequence of the signal.
func WithSignalContext(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case sig := <-ch:
			cancel(&signalError{sig: sig})
		case <-done:
		case <-ctx.Done():
		}
	}()
	stop := func() {
		signal.Stop(ch)
		close(done)
		cancel(nil)
	}
	return ctx, stop
}

func signalExitFromError(err error) (int, *signalError, bool) {
	var sigErr *signalError
	if errors.As(err, &sigErr) {
		return sigErr.ExitCode(), sigErr, true
	}
	return 0, nil, false
}

func signalExitFromContext(ctx context.Context, err error) (int, *signalError, bool) {
	if ctx != nil {
		if code, sigErr, ok := signalExitFromError(context.Cause(ctx)); ok {
			return code, sigErr, true
		}
	}
	return signalExitFromError(err)
}
