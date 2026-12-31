package cli

import (
	"context"
	"fmt"
	"io"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
)

// Execute runs the rig CLI end-to-end with top-level panic recovery,
// single-emitter dual-audience output, and semantic exit codes.
func Execute(ctx context.Context, version string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	code, _ := executeInternal(ctx, version, args, stdin, stdout, stderr)
	return code
}

func executeInternal(ctx context.Context, version string, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	root, opts := newRootCommandWithOptions(version)
	return executeWithCommand(ctx, root, opts, args, stdin, stdout, stderr)
}

func executeWithCommand(ctx context.Context, root *cobra.Command, opts *rootOptions, args []string, stdin io.Reader, stdout, stderr io.Writer) (code int, retErr error) {
	formatFallback := peekOutputFormat(args, stdout)
	rawFallback := isHooksRunArgs(args)

	defer func() {
		if p := recover(); p != nil {
			code, retErr = handlePanic(stdout, stderr, formatFallback, rawFallback, args, p, debug.Stack())
		}
	}()

	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetArgs(args)

	executed, err := root.ExecuteContextC(ctx)
	if err == nil {
		return ExitOK, nil
	}

	rawPassthrough := rawFallback
	if executed != nil {
		if spec, ok := commandSpecs[commandContractKey(executed)]; ok && spec.RawPassthrough {
			rawPassthrough = true
		}
	}
	format := resolveFormatForError(opts, args, stdout)
	return emitError(stdout, stderr, format, executed, rawPassthrough, err), err
}

func handlePanic(stdout, stderr io.Writer, format OutputFormat, rawPassthrough bool, args []string, panicVal any, stack []byte) (int, error) {
	path, dumpErr := writeCrashDump(args, panicVal, stack)
	hint := "inspect crash dump at " + path
	if dumpErr != nil {
		hint = fmt.Sprintf("failed to write crash dump: %v", dumpErr)
	}
	crashErr := newCLIError(ErrCodeInternal, "rig panicked: %s", redactCrashText(fmt.Sprint(panicVal))).WithHint(hint)
	return emitError(stdout, stderr, format, nil, rawPassthrough, crashErr), crashErr
}

func resolveFormatForError(opts *rootOptions, args []string, stdout io.Writer) OutputFormat {
	if opts != nil {
		if opts.outputJSON || len(opts.fields) > 0 || strings.TrimSpace(opts.rawFields) != "" {
			return FormatJSON
		}
		if opts.outputPretty {
			return FormatText
		}
	}
	return peekOutputFormat(args, stdout)
}

// peekOutputFormat determines JSON vs text output even when Cobra fails
// during flag parsing before PersistentFlags are populated.
func peekOutputFormat(args []string, stdout io.Writer) OutputFormat {
	hasJSON := false
	hasPretty := false
	hasFields := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		switch {
		case a == "--json":
			hasJSON = true
		case a == "--pretty":
			hasPretty = true
		case a == "--fields" || strings.HasPrefix(a, "--fields="):
			hasFields = true
		}
	}
	if hasJSON || hasFields {
		return FormatJSON
	}
	if hasPretty {
		return FormatText
	}
	if isTerminalWriter(stdout) {
		return FormatText
	}
	return FormatJSON
}

// isHooksRunArgs reports whether args target the native hook pass-through
// command `hooks run`, so even early parse/config errors write plain stderr
// and leave stdout empty as expected by Claude/Codex/Agy hook hosts.
func isHooksRunArgs(args []string) bool {
	var words []string
	skipNext := false
	for _, a := range args {
		if a == "--" {
			break
		}
		if skipNext {
			skipNext = false
			continue
		}
		if strings.HasPrefix(a, "--") {
			if !strings.Contains(a, "=") && !isKnownBoolFlag(a) {
				skipNext = true
			}
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		words = append(words, a)
		if len(words) >= 2 {
			break
		}
	}
	return len(words) >= 2 && words[0] == "hooks" && words[1] == "run"
}
