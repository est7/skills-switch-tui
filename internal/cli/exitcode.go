package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/loaful/agentrig/internal/guide"
	"github.com/loaful/agentrig/internal/hooks"
	"github.com/loaful/agentrig/internal/mcp"
	"github.com/loaful/agentrig/internal/project"
	"github.com/loaful/agentrig/internal/projection"
	"github.com/loaful/agentrig/internal/source"
	"github.com/loaful/agentrig/internal/systemprompt"
	"github.com/loaful/agentrig/internal/userresource"
	"github.com/spf13/cobra"
)

// Semantic process exit codes published by `rig schema errors`.
const (
	ExitOK         = 0
	ExitRuntime    = 1
	ExitUsage      = 2
	ExitAuth       = 3
	ExitNotFound   = 4
	ExitConflict   = 5
	ExitIncomplete = 6
	ExitInterrupt  = 130
	ExitTerminated = 143
)

// ErrorCode is the closed enum of machine-readable error codes emitted in
// `{"ok": false, "error": {"code": ...}}` and documented by `rig schema errors`.
type ErrorCode string

const (
	ErrCodeInternal             ErrorCode = "internal"
	ErrCodeCheckFailed          ErrorCode = "check_failed"
	ErrCodeUsage                ErrorCode = "usage"
	ErrCodeInvalidInput         ErrorCode = "invalid_input"
	ErrCodeConfirmationRequired ErrorCode = "confirmation_required"
	ErrCodeAuthRequired         ErrorCode = "auth_required"
	ErrCodePermissionDenied     ErrorCode = "permission_denied"
	ErrCodeNotFound             ErrorCode = "not_found"
	ErrCodeConflict             ErrorCode = "conflict"
	ErrCodePreconditionFailed   ErrorCode = "precondition_failed"
	ErrCodeIncomplete           ErrorCode = "incomplete"
)

// ErrorCodeSpec documents one error code for `rig schema` and `rig schema errors`.
type ErrorCodeSpec struct {
	Code        ErrorCode `json:"code"`
	ExitCode    int       `json:"exit_code"`
	Retryable   bool      `json:"retryable"`
	Description string    `json:"description"`
}

// ExitCodeSpec documents one numeric exit status for `rig schema errors`.
type ExitCodeSpec struct {
	Code        int    `json:"code"`
	Meaning     string `json:"meaning"`
	Description string `json:"description"`
}

var errorCodeSpecs = []ErrorCodeSpec{
	{Code: ErrCodeInternal, ExitCode: ExitRuntime, Retryable: false, Description: "Unexpected runtime failure or recovered panic (crash dump under $RIG_STATE_DIR/crashes/)."},
	{Code: ErrCodeCheckFailed, ExitCode: ExitRuntime, Retryable: false, Description: "Validation or health check (doctor, plugins validate) reported issues; see details."},
	{Code: ErrCodeUsage, ExitCode: ExitUsage, Retryable: false, Description: "Unknown command/flag, invalid flag value, or missing required input off a TTY."},
	{Code: ErrCodeInvalidInput, ExitCode: ExitUsage, Retryable: false, Description: "Input rejected by zero-trust validation (control characters, ANSI, bidi, path traversal, or disallowed syntax)."},
	{Code: ErrCodeConfirmationRequired, ExitCode: ExitUsage, Retryable: false, Description: "Destructive operation requires explicit --confirm <target> (never satisfied by -y/--yes)."},
	{Code: ErrCodeAuthRequired, ExitCode: ExitAuth, Retryable: false, Description: "Upstream authentication is required before retrying."},
	{Code: ErrCodePermissionDenied, ExitCode: ExitAuth, Retryable: false, Description: "Insufficient filesystem or process permissions."},
	{Code: ErrCodeNotFound, ExitCode: ExitNotFound, Retryable: false, Description: "Named resource, source, skill, plugin, topic, command, or path does not exist."},
	{Code: ErrCodeConflict, ExitCode: ExitConflict, Retryable: false, Description: "Target already exists, is modified locally, or conflicts with an unmanaged or foreign entry."},
	{Code: ErrCodePreconditionFailed, ExitCode: ExitConflict, Retryable: false, Description: "Operation precondition is not satisfied (e.g., missing Git project root, read-only vendor/archived target, or global scope lock)."},
	{Code: ErrCodeIncomplete, ExitCode: ExitIncomplete, Retryable: true, Description: "Partial result written, but one or more expected sources could not be read (e.g., hooks audit)."},
}

var exitCodeSpecs = []ExitCodeSpec{
	{Code: ExitOK, Meaning: "success", Description: "Success, help, preview (--dry-run), or empty list result."},
	{Code: ExitRuntime, Meaning: "runtime_error", Description: "Runtime failure, check failure (doctor / plugins validate), or recovered panic."},
	{Code: ExitUsage, Meaning: "usage_error", Description: "Usage error, invalid input, missing required argument off TTY, or missing --confirm."},
	{Code: ExitAuth, Meaning: "auth_or_permission", Description: "Authentication or filesystem permission error."},
	{Code: ExitNotFound, Meaning: "not_found", Description: "Requested target, resource, command, or topic was not found."},
	{Code: ExitConflict, Meaning: "conflict_or_precondition", Description: "Conflict with existing/unmanaged state or failed precondition."},
	{Code: ExitIncomplete, Meaning: "incomplete", Description: "Incomplete audit (full partial report emitted with meta.complete=false)."},
	{Code: ExitInterrupt, Meaning: "sigint", Description: "Interrupted by SIGINT."},
	{Code: ExitTerminated, Meaning: "sigterm", Description: "Terminated by SIGTERM."},
}

var errorCodeExitMap = func() map[ErrorCode]int {
	m := make(map[ErrorCode]int, len(errorCodeSpecs))
	for _, spec := range errorCodeSpecs {
		m[spec.Code] = spec.ExitCode
	}
	return m
}()

// ExitCodeForErrorCode returns the semantic process exit code for code.
func ExitCodeForErrorCode(code ErrorCode) int {
	if exit, ok := errorCodeExitMap[code]; ok {
		return exit
	}
	return ExitRuntime
}

// ExitError carries a raw process exit code when a pass-through command
// (such as `hooks run`) has already written its own stdout and stderr.
type ExitError struct {
	Code int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("exit status %d", e.Code)
}

// CLIError is a structured error emitted by the single CLI output layer.
type CLIError struct {
	Code       ErrorCode `json:"code"`
	Message    string    `json:"message"`
	Retryable  bool      `json:"retryable"`
	Hint       string    `json:"hint,omitempty"`
	NextAction string    `json:"next_action,omitempty"`
	Details    any       `json:"details,omitempty"`

	// PartialData holds full partial output for ExitIncomplete (exit 6).
	PartialData any `json:"-"`
	// DetailsText holds optional plain-text diagnostic lines written to stderr
	// in text/--pretty mode (for example doctor or plugin validation tables).
	DetailsText string `json:"-"`
	// AlreadyPrintedStdout marks commands (ExitIncomplete) that already wrote
	// their full partial report to stdout in text/--pretty mode.
	AlreadyPrintedStdout bool `json:"-"`
	// Cause retains the underlying error for errors.Is / errors.As.
	Cause error `json:"-"`
}

func (e *CLIError) Error() string {
	return e.Message
}

func (e *CLIError) Unwrap() error {
	return e.Cause
}

func (e *CLIError) WithHint(hint string) *CLIError {
	e.Hint = hint
	return e
}

func (e *CLIError) WithNextAction(cmd string) *CLIError {
	e.NextAction = cmd
	return e
}

func (e *CLIError) WithDetails(details any) *CLIError {
	e.Details = details
	return e
}

func (e *CLIError) WithDetailsText(text string) *CLIError {
	e.DetailsText = text
	return e
}

func (e *CLIError) WithRetryable(retryable bool) *CLIError {
	e.Retryable = retryable
	return e
}

func (e *CLIError) WithCause(err error) *CLIError {
	e.Cause = err
	return e
}

func newCLIError(code ErrorCode, format string, args ...any) *CLIError {
	return &CLIError{
		Code:    code,
		Message: fmt.Sprintf(format, args...),
	}
}

func usageError(format string, args ...any) *CLIError {
	return newCLIError(ErrCodeUsage, format, args...)
}

func invalidInputError(format string, args ...any) *CLIError {
	return newCLIError(ErrCodeInvalidInput, format, args...)
}

func confirmationError(target string, format string, args ...any) *CLIError {
	return newCLIError(ErrCodeConfirmationRequired, format, args...).
		WithHint("irreversible SSOT deletion requires --confirm matching the exact target id; -y/--yes is never accepted").
		WithNextAction(fmt.Sprintf("rig skills delete %s --confirm %s", shellQuoteArg(target), shellQuoteArg(target)))
}

func notFoundError(format string, args ...any) *CLIError {
	return newCLIError(ErrCodeNotFound, format, args...)
}

func conflictError(format string, args ...any) *CLIError {
	return newCLIError(ErrCodeConflict, format, args...)
}

func preconditionError(format string, args ...any) *CLIError {
	return newCLIError(ErrCodePreconditionFailed, format, args...)
}

func checkFailedError(message string, details any, detailsText string) *CLIError {
	return &CLIError{
		Code:        ErrCodeCheckFailed,
		Message:     message,
		Details:     details,
		DetailsText: detailsText,
	}
}

func incompleteError(message string, partialData any, alreadyPrintedStdout bool) *CLIError {
	return &CLIError{
		Code:                 ErrCodeIncomplete,
		Message:              message,
		Retryable:            true,
		PartialData:          partialData,
		AlreadyPrintedStdout: alreadyPrintedStdout,
	}
}

// classifyError converts any Go error into a structured *CLIError.
func classifyError(err error, cmd *cobra.Command) *CLIError {
	if err == nil {
		return nil
	}
	var cliErr *CLIError
	if errors.As(err, &cliErr) {
		return cliErr
	}
	if _, sigErr, ok := signalExitFromError(err); ok {
		return newCLIError(ErrCodeInternal, "%s", sigErr.Error()).WithCause(sigErr)
	}
	if errors.Is(err, source.ErrAuthRequired) {
		return newCLIError(ErrCodeAuthRequired, "%s", source.SanitizeOutput(err.Error())).
			WithHint("authenticate with Git (SSH key or credential helper) and retry").
			WithCause(err)
	}
	var projConflict *projection.ConflictError
	var hooksConflict *hooks.ConflictError
	var mcpConflict *mcp.ConflictError
	var promptConflict *systemprompt.ConflictError
	var guideConflict *guide.ConflictError
	if errors.As(err, &guideConflict) {
		return conflictError("%s", source.SanitizeOutput(err.Error())).
			WithHint("move that file aside or pass --dir to install into another skills directory").
			WithCause(err)
	}
	if errors.As(err, &projConflict) ||
		errors.As(err, &hooksConflict) ||
		errors.As(err, &mcpConflict) ||
		errors.As(err, &promptConflict) ||
		userresource.IsConflictError(err) {
		return conflictError("%s", source.SanitizeOutput(err.Error())).WithCause(err)
	}
	if errors.Is(err, project.ErrNotGitProject) {
		return preconditionError("%s", source.SanitizeOutput(err.Error())).
			WithHint("run inside a Git repository or pass --project <dir>").
			WithCause(err)
	}
	if errors.Is(err, os.ErrPermission) {
		return newCLIError(ErrCodePermissionDenied, "%s", source.SanitizeOutput(err.Error())).WithCause(err)
	}
	msg := source.SanitizeOutput(err.Error())
	if strings.HasPrefix(msg, "unknown command ") ||
		strings.HasPrefix(msg, "unknown flag:") ||
		strings.HasPrefix(msg, "unknown shorthand flag:") ||
		strings.HasPrefix(msg, "flag needs an argument:") ||
		strings.HasPrefix(msg, "invalid argument ") {
		ce := usageError("%s", msg).WithCause(err)
		if cmd != nil {
			ce = ce.WithNextAction(cmd.CommandPath() + " --help")
		} else {
			ce = ce.WithNextAction("rig --help")
		}
		return ce
	}
	if strings.Contains(msg, "already exists") {
		return conflictError("%s", msg).WithCause(err)
	}
	if strings.Contains(msg, "is incompatible with") || strings.Contains(msg, "does not support") {
		return preconditionError("%s", msg).WithCause(err)
	}
	return newCLIError(ErrCodeInternal, "%s", msg).WithCause(err)
}

// ExitCode returns the semantic process exit code for err.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var exit *ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}
	if sigCode, _, ok := signalExitFromError(err); ok {
		return sigCode
	}
	if errors.Is(err, context.Canceled) {
		return ExitInterrupt
	}
	cliErr := classifyError(err, nil)
	return ExitCodeForErrorCode(cliErr.Code)
}

func shellQuoteArg(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:@+,-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
