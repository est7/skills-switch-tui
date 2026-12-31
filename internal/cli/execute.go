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

// trackingWriter records whether any byte has been written to stdout so a late
// signal arriving after output starts can never append a second JSON envelope.
type trackingWriter struct {
	w     io.Writer
	wrote bool
}

func (t *trackingWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		t.wrote = true
	}
	return t.w.Write(p)
}

func (t *trackingWriter) Unwrap() io.Writer {
	return t.w
}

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
	tw := &trackingWriter{w: stdout}
	parsedFmt := parseOutputFormatFlags(root, args)
	formatFallback := parsedFmt.resolveFormat(stdout)
	rawFallback := isHooksRunArgs(root, args)

	defer func() {
		if p := recover(); p != nil {
			code, retErr = handlePanic(root, tw, stderr, formatFallback, rawFallback, args, p, debug.Stack())
		}
	}()

	root.SetIn(stdin)
	root.SetOut(tw)
	root.SetErr(stderr)
	root.SetArgs(args)

	// Enforce mutually exclusive output-format flags before Cobra dispatches
	// (including --help, which otherwise bypasses PersistentPreRunE).
	if !rawFallback {
		if err := parsedFmt.validate(); err != nil {
			return emitError(tw, stderr, formatFallback, nil, root, false, err), err
		}
	}

	executed, err := root.ExecuteContextC(ctx)
	if err == nil {
		// Once stdout has started emitting a committed success response, any
		// late signal must not append a second JSON envelope.
		if !tw.wrote && !rawFallback {
			if _, sigErr, ok := signalExitFromContext(ctx, nil); ok {
				return emitError(tw, stderr, resolveFormatForError(opts, parsedFmt, stdout), nil, executed, false, sigErr), sigErr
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
		if sigCode, sigErr, ok := signalExitFromContext(ctx, err); ok {
			if format == FormatJSON && tw.wrote {
				return sigCode, sigErr
			}
			return emitError(tw, stderr, format, fields, executed, false, sigErr), sigErr
		}
	}
	if !rawPassthrough && format == FormatJSON && tw.wrote {
		return ExitCode(err), err
	}
	return emitError(tw, stderr, format, fields, executed, rawPassthrough, err), err
}

func handlePanic(root *cobra.Command, tw *trackingWriter, stderr io.Writer, format OutputFormat, rawPassthrough bool, args []string, panicVal any, stack []byte) (int, error) {
	path, dumpErr := writeCrashDump(root, args, panicVal, stack)
	hint := "inspect crash dump at " + path
	if dumpErr != nil {
		hint = fmt.Sprintf("failed to write crash dump: %v", dumpErr)
	}
	crashErr := newCLIError(ErrCodeInternal, "rig panicked unexpectedly").WithHint(hint)
	if !rawPassthrough && format == FormatJSON && tw.wrote {
		return ExitRuntime, crashErr
	}
	return emitError(tw, stderr, format, nil, nil, rawPassthrough, crashErr), crashErr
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

// lookupCommandFlag finds a long flag by name on cmd or any ancestor's
// PersistentFlags, matching pflag's real value-consumption rules.
func lookupCommandFlag(cmd *cobra.Command, name string) *pflagFlag {
	if cmd == nil {
		return nil
	}
	if f := cmd.Flags().Lookup(name); f != nil {
		return f
	}
	if f := cmd.PersistentFlags().Lookup(name); f != nil {
		return f
	}
	for parent := cmd.Parent(); parent != nil; parent = parent.Parent() {
		if f := parent.PersistentFlags().Lookup(name); f != nil {
			return f
		}
	}
	return nil
}

func lookupCommandShorthand(cmd *cobra.Command, ch string) *pflagFlag {
	if cmd == nil || ch == "" {
		return nil
	}
	if f := cmd.Flags().ShorthandLookup(ch); f != nil {
		return f
	}
	if f := cmd.PersistentFlags().ShorthandLookup(ch); f != nil {
		return f
	}
	for parent := cmd.Parent(); parent != nil; parent = parent.Parent() {
		if f := parent.PersistentFlags().ShorthandLookup(ch); f != nil {
			return f
		}
	}
	return nil
}

// resolveTargetCommand resolves the leaf command using Cobra's own Find so
// pre-leaf option values (e.g., `rig mcp --arg --json add ...`) use the target
// leaf's actual flag definitions rather than the parent group's.
func resolveTargetCommand(root *cobra.Command, args []string) *cobra.Command {
	if root == nil {
		return nil
	}
	target, _, err := root.Find(args)
	if err == nil && target != nil {
		return target
	}
	return root
}

// parseOutputFormatFlags interprets --json[=bool], --pretty[=bool], and
// --fields[=val] using the resolved leaf command's actual Cobra/pflag flag
// definitions so separate option values (both before and after the leaf token,
// e.g. `rig mcp --arg --json add ...` or `rig version --project --json`) are
// never mistaken for output-format flags.
func parseOutputFormatFlags(root *cobra.Command, args []string) parsedFormatFlags {
	var out parsedFormatFlags
	target := resolveTargetCommand(root, args)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "--") {
			name, val, hasEq := strings.Cut(strings.TrimPrefix(a, "--"), "=")
			switch name {
			case "json":
				if !hasEq {
					out.jsonSet = true
					out.jsonVal = true
				} else if v, err := strconv.ParseBool(val); err == nil {
					out.jsonSet = true
					out.jsonVal = v
				}
			case "pretty":
				if !hasEq {
					out.prettySet = true
					out.prettyVal = true
				} else if v, err := strconv.ParseBool(val); err == nil {
					out.prettySet = true
					out.prettyVal = v
				}
			case "fields":
				out.fieldsSet = true
				if hasEq {
					out.fieldsRaw = val
				} else if i+1 < len(args) {
					out.fieldsRaw = args[i+1]
					i++
				}
			default:
				if !hasEq {
					if f := lookupCommandFlag(target, name); f != nil && f.Value.Type() != "bool" && i+1 < len(args) {
						i++
					}
				}
			}
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			if len(a) == 2 {
				if f := lookupCommandShorthand(target, a[1:]); f != nil && f.Value.Type() != "bool" && i+1 < len(args) {
					i++
				}
			}
			continue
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
// command `hooks run`, using Cobra's own command resolution.
func isHooksRunArgs(root *cobra.Command, args []string) bool {
	if target := resolveTargetCommand(root, args); target != nil && commandContractKey(target) == "hooks run" {
		return true
	}
	return false
}
