package cli

import (
	"errors"
	"fmt"
)

// ExitIncomplete is the exit code of a command that wrote its full output
// but could not read every source it expected, such as an incomplete
// `hooks audit`.
const ExitIncomplete = 6

// ExitError carries a command's process exit code. The command has already
// written everything it had to say, so the caller exits with Code and
// prints nothing more.
type ExitError struct {
	Code int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("exit status %d", e.Code)
}

// ExitCode returns the process exit code for an error a command returned:
// 0 for nil, an ExitError's own code, and 1 for any other error.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exit *ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}
	return 1
}
