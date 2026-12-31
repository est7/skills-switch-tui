package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/loaful/agentrig/internal/source"
	"github.com/spf13/cobra"
)

// OutputFormat selects machine JSON envelopes or plain human text.
type OutputFormat int

const (
	FormatJSON OutputFormat = iota
	FormatText
)

// Meta carries command provenance on every JSON envelope.
type Meta struct {
	Command  string `json:"command"`
	Complete bool   `json:"complete"`
	TraceID  string `json:"trace_id,omitempty"`
}

// SuccessEnvelope is the single stdout JSON envelope for every successful command.
type SuccessEnvelope struct {
	OK       bool     `json:"ok"`
	Data     any      `json:"data"`
	Meta     Meta     `json:"meta"`
	Warnings []string `json:"warnings,omitempty"`
}

// FailureEnvelope is the single stdout JSON envelope for every failed command.
// Data is populated only for partial-result exits such as ExitIncomplete (6).
type FailureEnvelope struct {
	OK    bool      `json:"ok"`
	Data  any       `json:"data,omitempty"`
	Error *CLIError `json:"error"`
	Meta  Meta      `json:"meta"`
}

type emitOptions struct {
	complete bool
	isList   bool
	warnings []string
}

func isInteractiveCommand(cmd *cobra.Command) bool {
	if cmd == nil {
		return false
	}
	return isTerminalReader(cmd.InOrStdin()) && isTerminalWriter(cmd.OutOrStdout())
}

func resolveFormat(cmd *cobra.Command, options *rootOptions) OutputFormat {
	if options != nil {
		if options.outputJSON || len(options.fields) > 0 || strings.TrimSpace(options.rawFields) != "" {
			return FormatJSON
		}
		if options.outputPretty {
			return FormatText
		}
	}
	if cmd != nil && isTerminalWriter(cmd.OutOrStdout()) {
		return FormatText
	}
	return FormatJSON
}

func metaFor(cmd *cobra.Command, complete bool) Meta {
	name := "rig"
	if cmd != nil {
		name = cmd.CommandPath()
	}
	return Meta{
		Command:  name,
		Complete: complete,
		TraceID:  traceID(),
	}
}

// emitSuccess is the sole emitter for structured command output.
func emitSuccess(cmd *cobra.Command, options *rootOptions, data any, opts emitOptions, renderText func(io.Writer) error) error {
	// Decide outcome before writing any bytes to stdout so a pre-emission signal
	// emits one failure envelope instead of starting a success envelope.
	if cmd != nil {
		if _, sigErr, ok := signalExitFromContext(cmd.Context(), nil); ok {
			return sigErr
		}
	}
	format := resolveFormat(cmd, options)
	if format == FormatJSON {
		payload := data
		if options != nil && len(options.fields) > 0 {
			payload = projectFields(payload, options.fields, opts.isList)
		}
		env := SuccessEnvelope{
			OK:       true,
			Data:     payload,
			Meta:     metaFor(cmd, opts.complete),
			Warnings: opts.warnings,
		}
		return writeEnvelopeJSON(cmd.OutOrStdout(), env)
	}
	if renderText != nil {
		var buf bytes.Buffer
		if err := renderText(&buf); err != nil {
			return err
		}
		if _, err := io.WriteString(cmd.OutOrStdout(), ansi.Strip(buf.String())); err != nil {
			return err
		}
	}
	for _, w := range opts.warnings {
		clean := ansi.Strip(w)
		if strings.HasPrefix(clean, "Warning:") || strings.HasPrefix(clean, "warning:") || strings.HasPrefix(clean, "警告：") {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), clean)
		} else {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s\n", clean)
		}
	}
	return nil
}

// emitTextNotice writes a pre-commit text notice (such as a Codex hook index
// shift disclosure) through the single stdout emitter so write failures abort
// before mutating client files.
func emitTextNotice(cmd *cobra.Command, text string) error {
	if text == "" {
		return nil
	}
	_, err := io.WriteString(cmd.OutOrStdout(), ansi.Strip(text))
	return err
}

// emitRaw writes verbatim bytes (used exclusively by raw pass-through commands
// such as `hooks run` and raw `--text` documentation commands).
func emitRaw(cmd *cobra.Command, stdout, stderr []byte) error {
	if len(stdout) > 0 {
		if _, err := cmd.OutOrStdout().Write(stdout); err != nil {
			return err
		}
	}
	if len(stderr) > 0 {
		if _, err := cmd.ErrOrStderr().Write(stderr); err != nil {
			return err
		}
	}
	return nil
}

// emitHelpText renders Cobra's default help text into an internal buffer and
// writes the ANSI-stripped output through the single stdout emitter.
func emitHelpText(cmd *cobra.Command, render func(target *cobra.Command)) {
	var buf bytes.Buffer
	orig := cmd.OutOrStdout()
	cmd.SetOut(&buf)
	render(cmd)
	cmd.SetOut(orig)
	_, _ = io.WriteString(orig, ansi.Strip(buf.String()))
}

// emitError renders err through the single output contract and returns its
// semantic process exit code.
func emitError(stdout, stderr io.Writer, format OutputFormat, fields []string, cmd *cobra.Command, rawPassthrough bool, err error) int {
	if err == nil {
		return ExitOK
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		return exitErr.Code
	}
	if rawPassthrough {
		_, _ = fmt.Fprintln(stderr, ansi.Strip(err.Error()))
		return ExitCode(err)
	}
	cliErr := sanitizeCLIError(classifyError(err, cmd))
	code := ExitCodeForErrorCode(cliErr.Code)
	if sigCode, _, ok := signalExitFromError(err); ok {
		code = sigCode
	}
	if format == FormatJSON {
		partial := cliErr.PartialData
		if partial != nil && len(fields) > 0 {
			partial = projectFields(partial, fields, false)
		}
		env := FailureEnvelope{
			OK:    false,
			Data:  partial,
			Error: cliErr,
			Meta:  metaFor(cmd, false),
		}
		_ = writeEnvelopeJSON(stdout, env)
		return code
	}
	if cliErr.DetailsText != "" {
		_, _ = io.WriteString(stderr, ansi.Strip(cliErr.DetailsText))
		if !strings.HasSuffix(cliErr.DetailsText, "\n") {
			_, _ = io.WriteString(stderr, "\n")
		}
	}
	_, _ = fmt.Fprintf(stderr, "error [%s]: %s\n", cliErr.Code, ansi.Strip(cliErr.Message))
	if cliErr.Hint != "" {
		_, _ = fmt.Fprintf(stderr, "hint: %s\n", ansi.Strip(cliErr.Hint))
	}
	if cliErr.NextAction != "" {
		_, _ = fmt.Fprintf(stderr, "next: %s\n", ansi.Strip(cliErr.NextAction))
	}
	return code
}

func sanitizeCLIError(err *CLIError) *CLIError {
	if err == nil {
		return nil
	}
	cp := *err
	cp.Message = source.SanitizeOutput(cp.Message)
	cp.Hint = source.SanitizeOutput(cp.Hint)
	cp.NextAction = source.SanitizeOutput(cp.NextAction)
	cp.DetailsText = source.SanitizeOutput(cp.DetailsText)
	return &cp
}

func writeEnvelopeJSON(w io.Writer, value any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}
