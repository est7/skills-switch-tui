package cli

import (
	"io"
	"os"
)

// terminalOverride lets tests simulate TTY stdin/stdout without allocating a PTY.
// Production code leaves it nil.
var terminalOverride func(stream any) (isTTY bool, handled bool)

func isTerminalWriter(w io.Writer) bool {
	if terminalOverride != nil {
		if tty, handled := terminalOverride(w); handled {
			return tty
		}
	}
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	return isTerminalFD(f.Fd())
}

func isTerminalReader(r io.Reader) bool {
	if terminalOverride != nil {
		if tty, handled := terminalOverride(r); handled {
			return tty
		}
	}
	f, ok := r.(*os.File)
	if !ok || f == nil {
		return false
	}
	return isTerminalFD(f.Fd())
}
