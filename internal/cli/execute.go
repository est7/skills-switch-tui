package cli

import (
	"context"
	"fmt"
	"io"
	"runtime/debug"
	"strconv"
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
	parsedFmt := parseOutputFormatFlags(args)
	formatFallback := parsedFmt.resolveFormat(stdout)
	rawFallback := isHooksRunArgs(args)

	defer func() {
		if p := recover(); p != nil {
			code, retErr = handlePanic(root, stdout, stderr, formatFallback, rawFallback, args, p, debug.Stack())
		}
	}()

	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetArgs(args)

	// Enforce mutually exclusive output-format flags before Cobra dispatches
	// (including --help, which otherwise bypasses PersistentPreRunE).
	if !rawFallback {
		if err := parsedFmt.validate(); err != nil {
			return emitError(stdout, stderr, formatFallback, nil, root, false, err), err
		}
	}

	executed, err := root.ExecuteContextC(ctx)
	if err == nil {
		if !rawFallback {
			if _, sigErr, ok := signalExitFromContext(ctx, nil); ok {
				return emitError(stdout, stderr, resolveFormatForError(opts, parsedFmt, stdout), nil, executed, false, sigErr), sigErr
			}
		}
		return ExitOK, nil
	}

	rawPassthrough := rawFallback
	if executed != nil {
		if spec, ok := commandSpecs[commandContractKey(executed)]; ok && spec.RawPassthrough {
			rawPassthrough = true
		}
	}
	format := resolveFormatForError(opts, parsedFmt, stdout)
	fields := activeFieldsForError(opts, parsedFmt)

	if !rawPassthrough {
		if _, sigErr, ok := signalExitFromContext(ctx, err); ok {
			return emitError(stdout, stderr, format, fields, executed, false, sigErr), sigErr
		}
	}
	return emitError(stdout, stderr, format, fields, executed, rawPassthrough, err), err
}

func handlePanic(root *cobra.Command, stdout, stderr io.Writer, format OutputFormat, rawPassthrough bool, args []string, panicVal any, stack []byte) (int, error) {
	path, dumpErr := writeCrashDump(root, args, panicVal, stack)
	hint := "inspect crash dump at " + path
	if dumpErr != nil {
		hint = fmt.Sprintf("failed to write crash dump: %v", dumpErr)
	}
	crashErr := newCLIError(ErrCodeInternal, "rig panicked unexpectedly").WithHint(hint)
	return emitError(stdout, stderr, format, nil, nil, rawPassthrough, crashErr), crashErr
}

type parsedFormatFlags struct {
	jsonSet   bool
	jsonVal   bool
	prettySet bool
	prettyVal bool
	fieldsSet bool
	fieldsRaw string
}

func (p parsedFormatFlags) jsonActive() bool {
	return (p.jsonSet && p.jsonVal) || (p.fieldsSet && strings.TrimSpace(p.fieldsRaw) != "")
}

func (p parsedFormatFlags) prettyActive() bool {
	return p.prettySet && p.prettyVal
}

func (p parsedFormatFlags) validate() error {
	if p.jsonSet && p.jsonVal && p.prettySet && p.prettyVal {
		return usageError("--json and --pretty are mutually exclusive")
	}
	if p.fieldsSet && strings.TrimSpace(p.fieldsRaw) != "" && p.prettySet && p.prettyVal {
		return usageError("--fields and --pretty are mutually exclusive: --fields projects JSON output")
	}
	if p.fieldsSet {
		if err := validateValue("--fields", p.fieldsRaw, KindFields); err != nil {
			return err
		}
	}
	return nil
}

func (p parsedFormatFlags) resolveFormat(stdout io.Writer) OutputFormat {
	if p.jsonActive() {
		return FormatJSON
	}
	if p.prettyActive() {
		return FormatText
	}
	if isTerminalWriter(stdout) {
		return FormatText
	}
	return FormatJSON
}

// parseOutputFormatFlags interprets --json[=bool], --pretty[=bool], and
// --fields[=val] identically to pflag so early parse errors and --help share
// the exact same output-format rules as normal command dispatch.
func parseOutputFormatFlags(args []string) parsedFormatFlags {
	var out parsedFormatFlags
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		switch {
		case a == "--json":
			out.jsonSet = true
			out.jsonVal = true
		case strings.HasPrefix(a, "--json="):
			if v, err := strconv.ParseBool(strings.TrimPrefix(a, "--json=")); err == nil {
				out.jsonSet = true
				out.jsonVal = v
			}
		case a == "--pretty":
			out.prettySet = true
			out.prettyVal = true
		case strings.HasPrefix(a, "--pretty="):
			if v, err := strconv.ParseBool(strings.TrimPrefix(a, "--pretty=")); err == nil {
				out.prettySet = true
				out.prettyVal = v
			}
		case a == "--fields":
			out.fieldsSet = true
			if i+1 < len(args) {
				out.fieldsRaw = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "--fields="):
			out.fieldsSet = true
			out.fieldsRaw = strings.TrimPrefix(a, "--fields=")
		}
	}
	return out
}

func resolveFormatForError(opts *rootOptions, parsed parsedFormatFlags, stdout io.Writer) OutputFormat {
	if opts != nil {
		if opts.outputJSON || len(opts.fields) > 0 || strings.TrimSpace(opts.rawFields) != "" {
			return FormatJSON
		}
		if opts.outputPretty {
			return FormatText
		}
	}
	return parsed.resolveFormat(stdout)
}

func activeFieldsForError(opts *rootOptions, parsed parsedFormatFlags) []string {
	if opts != nil && len(opts.fields) > 0 {
		return opts.fields
	}
	if opts != nil && strings.TrimSpace(opts.rawFields) != "" {
		return parseFieldsList(opts.rawFields)
	}
	if parsed.fieldsSet && strings.TrimSpace(parsed.fieldsRaw) != "" {
		return parseFieldsList(parsed.fieldsRaw)
	}
	return nil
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
