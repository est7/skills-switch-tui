package cli

import (
	"fmt"
	"io"
	"runtime/debug"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type schemaEnvelopeSpec struct {
	ErrorPlacement string `json:"error_placement"`
	SuccessShape   string `json:"success_shape"`
	ErrorShape     string `json:"error_shape"`
	JSONStderr     string `json:"json_stderr"`
	PrettyStderr   string `json:"pretty_stderr"`
}

type schemaFlagSpec struct {
	Name       string `json:"name"`
	Shorthand  string `json:"shorthand,omitempty"`
	Type       string `json:"type"`
	InputKind  string `json:"input_kind,omitempty"`
	Default    string `json:"default,omitempty"`
	Repeatable bool   `json:"repeatable,omitempty"`
	Usage      string `json:"usage"`
}

type schemaArgSpec struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Required bool   `json:"required"`
	Variadic bool   `json:"variadic,omitempty"`
	Help     string `json:"help,omitempty"`
}

type schemaCommandSpec struct {
	Path             string              `json:"path"`
	Use              string              `json:"use"`
	Summary          string              `json:"summary"`
	Group            bool                `json:"group,omitempty"`
	Mutating         bool                `json:"mutating"`
	Idempotent       bool                `json:"idempotent"`
	SupportsDryRun   bool                `json:"supports_dry_run"`
	List             bool                `json:"list,omitempty"`
	RawPassthrough   bool                `json:"raw_passthrough,omitempty"`
	ConfirmationTier ConfirmationTier    `json:"confirmation_tier,omitempty"`
	Args             []schemaArgSpec     `json:"args,omitempty"`
	Flags            []schemaFlagSpec    `json:"flags,omitempty"`
	Guardrails       []string            `json:"guardrails,omitempty"`
	Examples         []string            `json:"examples,omitempty"`
	Subcommands      []schemaCommandSpec `json:"subcommands,omitempty"`
}

type schemaErrorsOutput struct {
	ErrorPlacement string          `json:"error_placement"`
	ExitCodes      []ExitCodeSpec  `json:"exit_codes"`
	Codes          []ErrorCodeSpec `json:"codes"`
}

type schemaRootOutput struct {
	Binary      string              `json:"binary"`
	Product     string              `json:"product"`
	Version     string              `json:"version"`
	Envelope    schemaEnvelopeSpec  `json:"envelope"`
	GlobalFlags []schemaFlagSpec    `json:"global_flags"`
	Errors      schemaErrorsOutput  `json:"errors"`
	Commands    []schemaCommandSpec `json:"commands"`
}

func buildEnvelopeSpec() schemaEnvelopeSpec {
	return schemaEnvelopeSpec{
		ErrorPlacement: "stdout_envelope",
		SuccessShape:   `{"ok": true, "data": <payload>, "meta": {"command", "complete", "trace_id?"}, "warnings?"}`,
		ErrorShape:     `{"ok": false, "data?", "error": {"code", "message", "retryable", "hint?", "next_action?", "details?"}, "meta": {"command", "complete", "trace_id?"}}`,
		JSONStderr:     "empty",
		PrettyStderr:   "diagnostics_only_no_ansi",
	}
}

func buildErrorsSchema() schemaErrorsOutput {
	return schemaErrorsOutput{
		ErrorPlacement: "stdout_envelope",
		ExitCodes:      append([]ExitCodeSpec(nil), exitCodeSpecs...),
		Codes:          append([]ErrorCodeSpec(nil), errorCodeSpecs...),
	}
}

func collectFlagsSchema(fs *pflag.FlagSet, kindMap map[string]InputKind) []schemaFlagSpec {
	var flags []schemaFlagSpec
	fs.VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		typ := f.Value.Type()
		repeatable := typ == "stringSlice" || typ == "stringArray"
		spec := schemaFlagSpec{
			Name:       f.Name,
			Shorthand:  f.Shorthand,
			Type:       typ,
			Default:    f.DefValue,
			Repeatable: repeatable,
			Usage:      f.Usage,
		}
		if kindMap != nil {
			if k, ok := kindMap[f.Name]; ok {
				spec.InputKind = k.SchemaKind()
			}
		}
		flags = append(flags, spec)
	})
	sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
	return flags
}

var globalFlagKinds = map[string]InputKind{
	"resources": KindPath,
	"project":   KindPath,
	"lang":      KindSingleLine,
	"fields":    KindFields,
}

func buildCommandSchema(cmd *cobra.Command) schemaCommandSpec {
	key := commandContractKey(cmd)
	contract, hasContract := commandSpecs[key]
	subcmds := visibleSubcommands(cmd)
	out := schemaCommandSpec{
		Path:    cmd.CommandPath(),
		Use:     cmd.Use,
		Summary: cmd.Short,
		Group:   len(subcmds) > 0,
	}
	if hasContract {
		out.Mutating = contract.Mutating
		out.Idempotent = contract.Idempotent
		out.SupportsDryRun = contract.SupportsDryRun
		out.List = contract.List
		out.RawPassthrough = contract.RawPassthrough
		out.ConfirmationTier = contract.ConfirmationTier
		out.Guardrails = append([]string(nil), contract.Guardrails...)
		out.Examples = append([]string(nil), contract.Examples...)
		for _, a := range contract.Args {
			out.Args = append(out.Args, schemaArgSpec{
				Name:     a.Name,
				Kind:     a.Kind.SchemaKind(),
				Required: a.Required,
				Variadic: a.Variadic,
				Help:     a.Help,
			})
		}
		out.Flags = collectFlagsSchema(cmd.LocalFlags(), contract.FlagKinds)
	} else {
		out.Flags = collectFlagsSchema(cmd.LocalFlags(), nil)
	}
	for _, child := range subcmds {
		out.Subcommands = append(out.Subcommands, buildCommandSchema(child))
	}
	return out
}

func visibleSubcommands(cmd *cobra.Command) []*cobra.Command {
	var children []*cobra.Command
	for _, child := range cmd.Commands() {
		if child.Hidden || child.Name() == "help" || child.Name() == "completion" {
			continue
		}
		children = append(children, child)
	}
	sort.Slice(children, func(i, j int) bool { return children[i].Name() < children[j].Name() })
	return children
}

func buildRootSchema(root *cobra.Command, version string) schemaRootOutput {
	subcmds := visibleSubcommands(root)
	commands := make([]schemaCommandSpec, 0, len(subcmds))
	for _, child := range subcmds {
		commands = append(commands, buildCommandSchema(child))
	}
	return schemaRootOutput{
		Binary:      "rig",
		Product:     "AgentRig",
		Version:     version,
		Envelope:    buildEnvelopeSpec(),
		GlobalFlags: collectFlagsSchema(root.PersistentFlags(), globalFlagKinds),
		Errors:      buildErrorsSchema(),
		Commands:    commands,
	}
}

func findCommandByQuery(root *cobra.Command, args []string) (*cobra.Command, bool) {
	var tokens []string
	for _, a := range args {
		for _, part := range strings.Split(a, ".") {
			part = strings.TrimSpace(part)
			if part != "" {
				tokens = append(tokens, part)
			}
		}
	}
	if len(tokens) == 0 {
		return nil, false
	}
	if tokens[0] == root.Name() {
		tokens = tokens[1:]
	}
	if len(tokens) == 0 {
		return root, true
	}
	cur := root
	for _, tok := range tokens {
		var next *cobra.Command
		for _, child := range visibleSubcommands(cur) {
			if child.Name() == tok {
				next = child
				break
			}
		}
		if next == nil {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func newSchemaCommand(options *rootOptions, version string) *cobra.Command {
	return &cobra.Command{
		Use:   "schema [errors|<command>]",
		Short: "Print offline machine-readable CLI schema and error exit-code map",
		Args:  cobra.ArbitraryArgs,
		RunE: func(command *cobra.Command, args []string) error {
			root := command.Root()
			if len(args) == 0 {
				doc := buildRootSchema(root, version)
				return emitSuccess(command, options, doc, emitOptions{complete: true}, func(w io.Writer) error {
					return renderRootSchemaText(w, doc)
				})
			}
			if len(args) == 1 && args[0] == "errors" {
				errSchema := buildErrorsSchema()
				return emitSuccess(command, options, errSchema, emitOptions{complete: true}, func(w io.Writer) error {
					return renderErrorsSchemaText(w, errSchema)
				})
			}
			target, ok := findCommandByQuery(root, args)
			if !ok {
				query := strings.Join(args, " ")
				return notFoundError("unknown schema command %q", query).
					WithHint("pass 'errors', a command group (e.g. 'skills'), or a command path (e.g. 'skills.list')").
					WithNextAction("rig schema")
			}
			if target == root {
				doc := buildRootSchema(root, version)
				return emitSuccess(command, options, doc, emitOptions{complete: true}, func(w io.Writer) error {
					return renderRootSchemaText(w, doc)
				})
			}
			cmdSchema := buildCommandSchema(target)
			return emitSuccess(command, options, cmdSchema, emitOptions{complete: true}, func(w io.Writer) error {
				return renderCommandSchemaText(w, cmdSchema)
			})
		},
	}
}

func renderRootSchemaText(w io.Writer, doc schemaRootOutput) error {
	fmt.Fprintf(w, "%s (%s) %s\n", doc.Product, doc.Binary, doc.Version)
	fmt.Fprintf(w, "Error placement: %s\n\n", doc.Envelope.ErrorPlacement)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "COMMAND\tMUTATING\tIDEMPOTENT\tDRY-RUN\tSUMMARY")
	var walk func(cmds []schemaCommandSpec)
	walk = func(cmds []schemaCommandSpec) {
		for _, c := range cmds {
			if c.Group && len(c.Subcommands) > 0 {
				walk(c.Subcommands)
				continue
			}
			fmt.Fprintf(tw, "%s\t%t\t%t\t%t\t%s\n", c.Path, c.Mutating, c.Idempotent, c.SupportsDryRun, c.Summary)
		}
	}
	walk(doc.Commands)
	return tw.Flush()
}

func renderErrorsSchemaText(w io.Writer, doc schemaErrorsOutput) error {
	fmt.Fprintf(w, "Error placement: %s\n\n", doc.ErrorPlacement)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "EXIT\tMEANING\tDESCRIPTION")
	for _, e := range doc.ExitCodes {
		fmt.Fprintf(tw, "%d\t%s\t%s\n", e.Code, e.Meaning, e.Description)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(w)
	tw2 := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw2, "CODE\tEXIT\tRETRYABLE\tDESCRIPTION")
	for _, c := range doc.Codes {
		fmt.Fprintf(tw2, "%s\t%d\t%t\t%s\n", c.Code, c.ExitCode, c.Retryable, c.Description)
	}
	return tw2.Flush()
}

func renderCommandSchemaText(w io.Writer, doc schemaCommandSpec) error {
	fmt.Fprintf(w, "%s — %s\n", doc.Path, doc.Summary)
	if doc.Group && len(doc.Subcommands) > 0 {
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "SUBCOMMAND\tMUTATING\tIDEMPOTENT\tDRY-RUN\tSUMMARY")
		for _, sub := range doc.Subcommands {
			fmt.Fprintf(tw, "%s\t%t\t%t\t%t\t%s\n", sub.Path, sub.Mutating, sub.Idempotent, sub.SupportsDryRun, sub.Summary)
		}
		return tw.Flush()
	}
	fmt.Fprintf(w, "mutating=%t idempotent=%t supports_dry_run=%t tier=%s\n", doc.Mutating, doc.Idempotent, doc.SupportsDryRun, doc.ConfirmationTier)
	if len(doc.Args) > 0 {
		fmt.Fprintln(w, "Arguments:")
		for _, a := range doc.Args {
			fmt.Fprintf(w, "  %s (kind=%s, required=%t): %s\n", a.Name, a.Kind, a.Required, a.Help)
		}
	}
	if len(doc.Flags) > 0 {
		fmt.Fprintln(w, "Flags:")
		for _, f := range doc.Flags {
			fmt.Fprintf(w, "  --%s (%s): %s\n", f.Name, f.Type, f.Usage)
		}
	}
	return nil
}

// runGroupDefault handles invoking a command group with no subcommand:
// text/--pretty mode prints that group's help (exit 0); JSON mode prints its
// matching schema (exit 0).
func runGroupDefault(command *cobra.Command, options *rootOptions) error {
	if resolveFormat(command, options) == FormatJSON {
		doc := buildCommandSchema(command)
		return emitSuccess(command, options, doc, emitOptions{complete: true}, nil)
	}
	return command.Help()
}

type versionOutput struct {
	Version  string `json:"version"`
	Commit   string `json:"commit,omitempty"`
	Modified bool   `json:"modified,omitempty"`
	Go       string `json:"go,omitempty"`
}

func buildVersionOutput(version string) versionOutput {
	out := versionOutput{Version: version}
	if bi, ok := debug.ReadBuildInfo(); ok {
		out.Go = bi.GoVersion
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				out.Commit = s.Value
			case "vcs.modified":
				out.Modified = s.Value == "true"
			}
		}
	}
	return out
}

func emitVersion(command *cobra.Command, options *rootOptions, version string) error {
	info := buildVersionOutput(version)
	return emitSuccess(command, options, info, emitOptions{complete: true}, func(w io.Writer) error {
		if info.Commit == "" {
			_, err := fmt.Fprintf(w, "rig %s\n", info.Version)
			return err
		}
		short := info.Commit
		if len(short) > 12 {
			short = short[:12]
		}
		suffix := ""
		if info.Modified {
			suffix = ", modified"
		}
		_, err := fmt.Fprintf(w, "rig %s (%s%s)\n", info.Version, short, suffix)
		return err
	})
}

func newVersionCommand(options *rootOptions, version string) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version and build information",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			return emitVersion(command, options, version)
		},
	}
}
