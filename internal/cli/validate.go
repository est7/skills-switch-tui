package cli

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/loaful/agentrig/internal/source"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type pflagFlag = pflag.Flag

// InputKind classifies every positional argument and string flag so
// centralized zero-trust validation runs before any filesystem or network I/O.
type InputKind string

const (
	// KindID is a flat identifier (client id, plugin id, MCP server name, tag,
	// bundle id, skill name, prompt group, skill topic). Rejects ANSI, C0/C1/DEL,
	// bidi, zero-width, whitespace, "..", "/", "\", "?", "#", "%".
	KindID InputKind = "id"
	// KindCatalogID is a slash-delimited catalog identifier such as
	// local-shared/group/skill, vendor-shared/owner/repo, shared/foo.md, or
	// bundle/handler. Allows "/" between non-empty segments, while still
	// rejecting "..", leading/trailing "/", "//", "\", "?", "#", "%",
	// whitespace, newlines, ANSI, control, bidi, and zero-width characters.
	KindCatalogID InputKind = "catalog-id"
	// KindSingleLine is a single-token option value (scope, branch, name,
	// transport, fail-mode, timeout, lang, discovery-priority, skill-path, sparse).
	// Rejects ANSI, control, bidi, zero-width, whitespace, "..", "\", "?", "#", "%".
	KindSingleLine InputKind = "single-line"
	// KindTextLine is single-line human prose or free-form argument value
	// (description, MCP command/arg/env/header). Allows spaces, rejects
	// newlines, ANSI, control, bidi, and zero-width characters.
	KindTextLine InputKind = "text-line"
	// KindURL is a repository or endpoint locator (sources add, mcp add --url).
	// Rejects ANSI, control, bidi, zero-width, whitespace, and "..".
	KindURL InputKind = "url"
	// KindPath is a filesystem path (--resources, --project, --file, --dir,
	// --cwd, --include, --exclude, skills adopt, resolve target).
	// Rejects ANSI, C0/C1/DEL, bidi, zero-width, and newlines.
	KindPath InputKind = "path"
	// KindBody is multi-line payload text (inline JSON for mcp import).
	// Keeps newlines and tabs; rejects ANSI, other C0 controls, DEL, C1,
	// bidi override/isolate controls, and Unicode tag characters.
	KindBody InputKind = "body"
	// KindFields is a comma-separated list of JSON field names for --fields.
	KindFields InputKind = "fields"
	// KindCommand is a schema command selector ("errors", "skills", "skills.list").
	KindCommand InputKind = "command"
)

// SchemaKind maps internal validation sub-kinds to the four documented schema
// argument kinds: id, single-line, path, body.
func (k InputKind) SchemaKind() string {
	switch k {
	case KindID, KindCatalogID:
		return "id"
	case KindPath:
		return "path"
	case KindBody:
		return "body"
	default:
		return "single-line"
	}
}

var fieldNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

func isBidiRune(r rune) bool {
	return r == 0x061C || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

func isZeroWidthRune(r rune) bool {
	return (r >= 0x200B && r <= 0x200F) || r == 0x2060 || r == 0xFEFF
}

func isControlRune(r rune) bool {
	return r < 0x20 || (r >= 0x7F && r <= 0x9F)
}

func isTagRune(r rune) bool {
	return r >= 0xE0000 && r <= 0xE007F
}

func isWhitespaceRune(r rune) bool {
	return unicode.IsSpace(r)
}

func safeQuoteInput(v string) string {
	v = source.SanitizeOutput(v)
	if len(v) > 80 {
		v = v[:80] + "…"
	}
	return strconv.QuoteToASCII(v)
}

func safeQuoteForKind(v string, kind InputKind) string {
	if kind == KindURL {
		// Fail closed on URL validation errors: emit only a cleanly parsed
		// host/path without userinfo/query/fragment, or a fixed placeholder.
		if !strings.ContainsAny(v, " \t\r\n") && strings.Contains(v, "://") {
			if parsed, err := url.Parse(v); err == nil && parsed.Host != "" && !strings.Contains(parsed.Host, "@") && !strings.Contains(v, "%") {
				clean := &url.URL{
					Scheme: parsed.Scheme,
					Host:   parsed.Host,
					Path:   parsed.Path,
				}
				return safeQuoteInput(clean.String())
			}
		}
		return `"<url>"`
	}
	return safeQuoteInput(v)
}

// validateValue checks v against kind before any I/O. Returns nil when valid.
func validateValue(label, v string, kind InputKind) *CLIError {
	quoted := func() string { return safeQuoteForKind(v, kind) }
	if !utf8.ValidString(v) {
		return invalidInputError("%s %s is not valid UTF-8", label, quoted())
	}
	for _, r := range v {
		switch {
		case r == 0x1b:
			return invalidInputError("%s %s contains an ANSI escape sequence", label, quoted())
		case isBidiRune(r):
			return invalidInputError("%s %s contains a Unicode bidi override/isolate character", label, quoted())
		case isTagRune(r):
			return invalidInputError("%s %s contains a Unicode tag character", label, quoted())
		case r == 0x7F || (r >= 0x80 && r <= 0x9F):
			return invalidInputError("%s %s contains a DEL or C1 control character", label, quoted())
		case isControlRune(r):
			if kind == KindBody && (r == '\n' || r == '\r' || r == '\t') {
				continue
			}
			return invalidInputError("%s %s contains a control character", label, quoted())
		case isZeroWidthRune(r) && kind != KindBody:
			return invalidInputError("%s %s contains a zero-width character", label, quoted())
		}
	}

	switch kind {
	case KindBody, KindTextLine:
		return nil
	case KindPath:
		if strings.TrimSpace(v) == "" {
			return invalidInputError("%s must not be empty", label)
		}
		return nil
	case KindURL:
		if strings.TrimSpace(v) == "" {
			return invalidInputError("%s must not be empty", label)
		}
		if strings.Contains(v, "..") {
			return invalidInputError("%s %s must not contain '..'", label, quoted())
		}
		for _, r := range v {
			if isWhitespaceRune(r) {
				return invalidInputError("%s %s must not contain whitespace", label, quoted())
			}
		}
		return nil
	case KindFields:
		parts := parseFieldsList(v)
		if len(parts) == 0 {
			return invalidInputError("%s must name at least one field", label)
		}
		for _, f := range parts {
			if !fieldNamePattern.MatchString(f) {
				return invalidInputError("%s contains invalid field name %s", label, safeQuoteInput(f))
			}
		}
		return nil
	case KindID, KindCatalogID, KindSingleLine, KindCommand:
		if strings.TrimSpace(v) == "" {
			return invalidInputError("%s must not be empty", label)
		}
		if strings.Contains(v, "..") {
			return invalidInputError("%s %s must not contain '..'", label, quoted())
		}
		for _, r := range v {
			switch {
			case isWhitespaceRune(r):
				return invalidInputError("%s %s must not contain whitespace", label, quoted())
			case r == '\\':
				return invalidInputError("%s %s must not contain backslash", label, quoted())
			case r == '?' || r == '#':
				return invalidInputError("%s %s must not contain URL query or fragment characters", label, quoted())
			case r == '%':
				return invalidInputError("%s %s must not contain percent-encoding", label, quoted())
			case r == '/' && (kind == KindID || kind == KindCommand):
				return invalidInputError("%s %s must not contain '/'", label, quoted())
			}
		}
		if kind == KindCatalogID {
			if strings.HasPrefix(v, "/") || strings.HasSuffix(v, "/") || strings.Contains(v, "//") {
				return invalidInputError("%s %s has an empty path segment", label, quoted())
			}
		}
		return nil
	default:
		return invalidInputError("%s has undeclared validation kind %q", label, kind)
	}
}

// validateCommandInputs enforces global and per-command zero-trust validation
// before any command RunE performs filesystem, catalog, or Git I/O.
func validateCommandInputs(cmd *cobra.Command, options *rootOptions, args []string) error {
	if options.outputJSON && options.outputPretty {
		return usageError("--json and --pretty are mutually exclusive")
	}
	if strings.TrimSpace(options.rawFields) != "" && options.outputPretty {
		return usageError("--fields and --pretty are mutually exclusive: --fields projects JSON output")
	}
	if cmd.Flags().Changed("fields") || strings.TrimSpace(options.rawFields) != "" {
		if err := validateValue("--fields", options.rawFields, KindFields); err != nil {
			return err
		}
		options.fields = parseFieldsList(options.rawFields)
	} else {
		options.fields = nil
	}
	if cmd.Flags().Changed("resources") {
		if err := validateValue("--resources", options.resourcesRoot, KindPath); err != nil {
			return err
		}
	}
	if cmd.Flags().Changed("project") {
		if err := validateValue("--project", options.projectRoot, KindPath); err != nil {
			return err
		}
	}
	if cmd.Flags().Changed("lang") {
		if err := validateValue("--lang", options.language, KindSingleLine); err != nil {
			return err
		}
		lang := strings.ToLower(strings.TrimSpace(options.language))
		if lang != "auto" && lang != "en" && lang != "zh" {
			return usageError("unsupported --lang %q: expected auto, en, or zh", options.language)
		}
	}

	key := commandContractKey(cmd)
	spec, ok := commandSpecs[key]
	if !ok {
		return nil
	}

	// Validate positional arguments against declared ArgContracts.
	for i, arg := range args {
		var argSpec ArgContract
		switch {
		case i < len(spec.Args):
			argSpec = spec.Args[i]
		case len(spec.Args) > 0 && spec.Args[len(spec.Args)-1].Variadic:
			argSpec = spec.Args[len(spec.Args)-1]
		default:
			continue
		}
		if err := validateValue(argSpec.Name, arg, argSpec.Kind); err != nil {
			return err.WithNextAction(cmd.CommandPath() + " --help")
		}
	}

	// Validate changed flags against declared FlagKinds. Must use cmd.Flags()
	// (the FlagSet Cobra actually parses into) rather than cmd.LocalFlags(),
	// whose internal `actual` map is not populated by Parse().
	var flagErr error
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if flagErr != nil {
			return
		}
		switch f.Name {
		case "limit":
			n, err := cmd.Flags().GetInt("limit")
			if err != nil || n < 0 {
				flagErr = usageError("--limit must be a non-negative integer (0 for unlimited)")
			}
			return
		case "offset":
			n, err := cmd.Flags().GetInt("offset")
			if err != nil || n < 0 {
				flagErr = usageError("--offset must be a non-negative integer")
			}
			return
		case "help", "resources", "project", "lang", "json", "pretty", "fields", "version":
			return
		}
		kind, declared := spec.FlagKinds[f.Name]
		if !declared {
			return
		}
		switch f.Value.Type() {
		case "string":
			if err := validateValue("--"+f.Name, f.Value.String(), kind); err != nil {
				flagErr = err.WithNextAction(cmd.CommandPath() + " --help")
			}
		case "stringSlice", "stringArray":
			var values []string
			var err error
			if f.Value.Type() == "stringSlice" {
				values, err = cmd.Flags().GetStringSlice(f.Name)
			} else {
				values, err = cmd.Flags().GetStringArray(f.Name)
			}
			if err != nil {
				flagErr = usageError("read --%s: %v", f.Name, err)
				return
			}
			for _, v := range values {
				if verr := validateValue("--"+f.Name, v, kind); verr != nil {
					flagErr = verr.WithNextAction(cmd.CommandPath() + " --help")
					return
				}
			}
		}
	})
	if flagErr != nil {
		return flagErr
	}
	return nil
}

func parseFieldsList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// Arg validators wrapping Cobra's defaults so missing/extra arguments always
// produce ErrCodeUsage (exit 2) with a runnable --help next_action.

func noArgs() cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return usageError("unknown argument %q for %q", args[0], cmd.CommandPath()).
				WithNextAction(cmd.CommandPath() + " --help")
		}
		return nil
	}
}

func exactArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != n {
			return usageError("%q requires %d argument(s), got %d", cmd.CommandPath(), n, len(args)).
				WithHint(fmt.Sprintf("usage: %s", cmd.UseLine())).
				WithNextAction(cmd.CommandPath() + " --help")
		}
		return nil
	}
}

func minArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) < n {
			return usageError("%q requires at least %d argument(s), got %d", cmd.CommandPath(), n, len(args)).
				WithHint(fmt.Sprintf("usage: %s", cmd.UseLine())).
				WithNextAction(cmd.CommandPath() + " --help")
		}
		return nil
	}
}

func maxArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) > n {
			return usageError("%q accepts at most %d argument(s), got %d", cmd.CommandPath(), n, len(args)).
				WithHint(fmt.Sprintf("usage: %s", cmd.UseLine())).
				WithNextAction(cmd.CommandPath() + " --help")
		}
		return nil
	}
}
