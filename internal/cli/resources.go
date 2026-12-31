package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/i18n"
	"github.com/loaful/agentrig/internal/mcp"
	"github.com/loaful/agentrig/internal/systemprompt"
	"github.com/spf13/cobra"
)

func newMCPCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "mcp",
		Short: "Manage project and user-global MCP servers",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			return runGroupDefault(command, options)
		},
	}
	command.AddCommand(newMCPListCommand(options))
	command.AddCommand(newMCPToggleCommand(options, true))
	command.AddCommand(newMCPToggleCommand(options, false))
	command.AddCommand(newMCPAddCommand(options))
	command.AddCommand(newMCPImportCommand(options))
	command.AddCommand(newMCPRemoveCommand(options))
	return command
}

type mcpAddOutput struct {
	Added []string `json:"added"`
}

type mcpRemoveOutput struct {
	Removed string `json:"removed"`
}

type resourceToggleOutput struct {
	Action  string   `json:"action"`
	Scope   string   `json:"scope,omitempty"`
	ID      string   `json:"id"`
	Changed bool     `json:"changed"`
	Clients []string `json:"clients"`
}

// validateMCPServerInput runs the same zero-trust input validation on decoded
// MCP server definitions regardless of whether they arrived via flags, inline
// JSON, --file, or stdin.
func validateMCPServerInput(server mcp.Server) *CLIError {
	if err := validateValue("server name", server.Name, KindID); err != nil {
		return err
	}
	switch server.Transport {
	case mcp.TransportStdio:
		if strings.TrimSpace(server.Command) == "" {
			return usageError("stdio MCP server %q requires a command", server.Name)
		}
		if err := validateValue("command", server.Command, KindTextLine); err != nil {
			return err
		}
		for _, a := range server.Args {
			if err := validateValue("arg", a, KindTextLine); err != nil {
				return err
			}
		}
		if server.CWD != "" {
			if err := validateValue("cwd", server.CWD, KindPath); err != nil {
				return err
			}
		}
		for k, v := range server.Env {
			if err := validateValue("env key", k, KindSingleLine); err != nil {
				return err
			}
			if err := validateValue("env value", v, KindTextLine); err != nil {
				return err
			}
		}
		if server.URL != "" || len(server.Headers) > 0 {
			return usageError("stdio MCP server %q cannot declare url or headers", server.Name)
		}
	case mcp.TransportHTTP:
		if strings.TrimSpace(server.URL) == "" {
			return usageError("http MCP server %q requires a url", server.Name)
		}
		if err := validateValue("url", server.URL, KindURL); err != nil {
			return err
		}
		for k, v := range server.Headers {
			if err := validateValue("header key", k, KindSingleLine); err != nil {
				return err
			}
			if err := validateValue("header value", v, KindTextLine); err != nil {
				return err
			}
		}
		if server.Command != "" || len(server.Args) > 0 || len(server.Env) > 0 || server.CWD != "" {
			return usageError("http MCP server %q cannot declare stdio fields", server.Name)
		}
	default:
		return usageError("unsupported MCP transport %q: expected stdio or http", server.Transport).
			WithNextAction("rig mcp add --help")
	}
	return nil
}

func newMCPImportCommand(options *rootOptions) *cobra.Command {
	var file, name string
	command := &cobra.Command{
		Use:   "import [json]",
		Short: "Add MCP servers from a pasted JSON definition",
		Args:  maxArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			// Read, parse, and validate all inputs before touching the catalog.
			data, err := readImportJSON(command, args, file)
			if err != nil {
				return err
			}
			if err := validateValue("json", string(data), KindBody); err != nil {
				return err
			}
			servers, err := mcp.ParseServers(data)
			if err != nil {
				return usageError("%s", err.Error())
			}
			translator, err := i18n.FromEnvironment(options.language)
			if err != nil {
				return usageError("%s", err.Error())
			}
			for index := range servers {
				if servers[index].Name == "" {
					if name == "" {
						return usageError("%s", translator.Text(i18n.MCPImportNameRequired))
					}
					servers[index].Name = name
				}
				if verr := validateMCPServerInput(servers[index]); verr != nil {
					return verr
				}
			}
			runtime, err := loadMCPRuntime(options, mcp.ScopeGlobal)
			if err != nil {
				return err
			}
			for _, server := range servers {
				if _, exists := runtime.mcpCatalog.Server(server.Name); exists {
					return conflictError("%s", runtime.translator.Text(i18n.MCPServerExists, server.Name))
				}
			}
			if err := mcp.AddServers(runtime.mcpCatalog.Path, servers); err != nil {
				return err
			}
			added := make([]string, 0, len(servers))
			for _, server := range servers {
				added = append(added, server.Name)
			}
			return emitSuccess(command, options, mcpAddOutput{Added: added}, emitOptions{complete: true}, func(w io.Writer) error {
				for _, server := range servers {
					if _, err := fmt.Fprintln(w, runtime.translator.Text(i18n.MCPServerAdded, server.Name)); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	command.Flags().StringVar(&file, "file", "", "read the JSON definition from a file")
	command.Flags().StringVar(&name, "name", "", "server name for a bare (unkeyed) object")
	return command
}

func readImportJSON(command *cobra.Command, args []string, file string) ([]byte, error) {
	if len(args) == 1 {
		return []byte(args[0]), nil
	}
	if file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, notFoundError("MCP definition file not found: %s", file)
			}
			return nil, fmt.Errorf("read MCP definition file: %w", err)
		}
		return data, nil
	}
	if isTerminalReader(command.InOrStdin()) {
		return nil, usageError("provide inline JSON, --file <path>, or pipe JSON on stdin").
			WithNextAction("rig mcp import --help")
	}
	data, err := io.ReadAll(command.InOrStdin())
	if err != nil {
		return nil, fmt.Errorf("read MCP definition from stdin: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, usageError("empty MCP JSON input; provide inline JSON, --file <path>, or pipe JSON on stdin").
			WithNextAction("rig mcp import --help")
	}
	return data, nil
}

func newMCPAddCommand(options *rootOptions) *cobra.Command {
	var commandLine, url, cwd, transport string
	var commandArgs, env, headers []string
	command := &cobra.Command{
		Use:   "add <name>",
		Short: "Register a new MCP server in the catalog",
		Args:  exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			// Validate all arguments, key-values, and transport before catalog I/O.
			translator, err := i18n.FromEnvironment(options.language)
			if err != nil {
				return usageError("%s", err.Error())
			}
			envMap, err := parseKeyValues(env)
			if err != nil {
				return err
			}
			headerMap, err := parseKeyValues(headers)
			if err != nil {
				return err
			}
			server := mcp.Server{
				Name:      args[0],
				Transport: mcp.Transport(transport),
				Command:   commandLine,
				Args:      commandArgs,
				Env:       envMap,
				CWD:       cwd,
				URL:       url,
				Headers:   headerMap,
			}
			if server.Transport == "" {
				switch {
				case commandLine != "" && url == "":
					server.Transport = mcp.TransportStdio
				case url != "" && commandLine == "":
					server.Transport = mcp.TransportHTTP
				default:
					return usageError("%s", translator.Text(i18n.MCPTransportAmbiguous))
				}
			}
			if verr := validateMCPServerInput(server); verr != nil {
				return verr
			}
			runtime, err := loadMCPRuntime(options, mcp.ScopeGlobal)
			if err != nil {
				return err
			}
			if err := mcp.AddServer(runtime.mcpCatalog.Path, server); err != nil {
				return err
			}
			return emitSuccess(command, options, mcpAddOutput{Added: []string{args[0]}}, emitOptions{complete: true}, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, runtime.translator.Text(i18n.MCPServerAdded, args[0]))
				return err
			})
		},
	}
	command.Flags().StringVar(&commandLine, "command", "", "stdio command executable")
	command.Flags().StringSliceVar(&commandArgs, "arg", nil, "stdio command argument (repeatable)")
	command.Flags().StringSliceVar(&env, "env", nil, "stdio environment KEY=VALUE (repeatable)")
	command.Flags().StringVar(&cwd, "cwd", "", "stdio working directory")
	command.Flags().StringVar(&url, "url", "", "http(s) endpoint URL")
	command.Flags().StringSliceVar(&headers, "header", nil, "http header KEY=VALUE (repeatable)")
	command.Flags().StringVar(&transport, "transport", "", "stdio or http (inferred when omitted)")
	return command
}

func newMCPRemoveCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:     "remove <name>",
		Aliases: []string{"delete", "del", "rm"},
		Short:   "Remove an MCP server from the catalog",
		Args:    exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadMCPRuntime(options, mcp.ScopeGlobal)
			if err != nil {
				return err
			}
			name := args[0]
			if _, ok := runtime.mcpCatalog.Server(name); !ok {
				return notFoundError("%s", runtime.translator.Text(i18n.UnknownMCPServer, name)).
					WithNextAction("rig mcp list --scope global")
			}
			if err := mcp.RemoveWithProjections(runtime.mcpManager, runtime.mcpCatalog.Path, name, runtime.catalog.Clients.IDsFor(client.CapabilityMCP)); err != nil {
				return err
			}
			return emitSuccess(command, options, mcpRemoveOutput{Removed: name}, emitOptions{complete: true}, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, runtime.translator.Text(i18n.DeletedMCPServer, name))
				return err
			})
		},
	}
	return command
}

func parseKeyValues(values []string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	result := make(map[string]string, len(values))
	for _, value := range values {
		key, val, found := strings.Cut(value, "=")
		if !found || key == "" {
			return nil, usageError("invalid KEY=VALUE %q", value)
		}
		result[key] = val
	}
	return result, nil
}

type mcpView struct {
	Name    string            `json:"name"`
	Scope   string            `json:"scope,omitempty"`
	Clients map[string]string `json:"clients"`
}

type mcpListOutput struct {
	Scope     string    `json:"scope"`
	Items     []mcpView `json:"items"`
	Total     int       `json:"total"`
	Truncated bool      `json:"truncated"`
}

func parseMCPScope(raw string) (mcp.Scope, error) {
	scope := mcp.Scope(strings.TrimSpace(raw))
	if scope != mcp.ScopeProject && scope != mcp.ScopeGlobal {
		return "", usageError("unknown MCP scope %q: expected project or global", raw)
	}
	return scope, nil
}

func mcpCapabilityForScope(scope mcp.Scope) client.Capability {
	if scope == mcp.ScopeGlobal {
		return client.CapabilityGlobalMCP
	}
	return client.CapabilityProjectMCP
}

func mcpClientIDs(registry client.Registry, scope mcp.Scope) []client.ID {
	return registry.IDsFor(mcpCapabilityForScope(scope))
}

func newMCPListCommand(options *rootOptions) *cobra.Command {
	var rawScope string
	var lf listFlags
	command := &cobra.Command{
		Use:     "list",
		Aliases: []string{"query"},
		Short:   "List MCP servers and projection state",
		Args:    noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			scope, err := parseMCPScope(rawScope)
			if err != nil {
				return err
			}
			runtime, err := loadMCPRuntime(options, scope)
			if err != nil {
				return err
			}
			clientIDs := mcpClientIDs(runtime.catalog.Clients, scope)
			all := make([]mcpView, 0, len(runtime.mcpCatalog.Servers))
			for _, name := range runtime.mcpCatalog.Names() {
				item := mcpView{Name: name, Scope: string(scope), Clients: make(map[string]string, len(clientIDs))}
				for _, clientID := range clientIDs {
					state, err := runtime.mcpManager.StateAt(name, clientID, scope)
					if err != nil {
						return err
					}
					item.Clients[string(clientID)] = string(state)
				}
				all = append(all, item)
			}
			items, total, truncated := paginate(all, lf.limit, lf.offset)
			out := mcpListOutput{Scope: string(scope), Items: items, Total: total, Truncated: truncated}
			return emitSuccess(command, options, out, emitOptions{complete: !truncated, isList: true}, func(w io.Writer) error {
				writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprint(writer, "MCP")
				for _, clientID := range clientIDs {
					fmt.Fprintf(writer, "\t%s", clientID)
				}
				fmt.Fprintln(writer)
				for _, item := range items {
					fmt.Fprint(writer, item.Name)
					for _, clientID := range clientIDs {
						fmt.Fprintf(writer, "\t%s", item.Clients[string(clientID)])
					}
					fmt.Fprintln(writer)
				}
				if err := writer.Flush(); err != nil {
					return err
				}
				if truncated {
					fmt.Fprintf(w, "showing %d of %d (pass --limit 0 for all)\n", len(items), total)
				}
				return nil
			})
		},
	}
	command.Flags().StringVar(&rawScope, "scope", string(mcp.ScopeProject), "projection scope: project or global")
	registerListFlags(command, &lf)
	return command
}

func newMCPToggleCommand(options *rootOptions, enabled bool) *cobra.Command {
	verb := "enable"
	short := "Enable an MCP server in one projection scope"
	if !enabled {
		verb = "disable"
		short = "Disable an MCP server in one projection scope"
	}
	var clients []string
	var rawScope string
	command := &cobra.Command{
		Use:   verb + " <server>",
		Short: short,
		Args:  exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			scope, err := parseMCPScope(rawScope)
			if err != nil {
				return err
			}
			runtime, err := loadMCPRuntime(options, scope)
			if err != nil {
				return err
			}
			if _, ok := runtime.mcpCatalog.Server(args[0]); !ok {
				return notFoundError("%s", runtime.translator.Text(i18n.UnknownMCPServer, args[0])).
					WithNextAction("rig mcp list --scope global")
			}
			parsed, err := parseClientsForCapability(clients, runtime.catalog, runtime.translator, mcpCapabilityForScope(scope))
			if err != nil {
				return err
			}
			operations := make([]mcp.Operation, 0, len(parsed))
			for _, clientID := range parsed {
				operations = append(operations, mcp.Operation{Server: args[0], Client: clientID, Enabled: enabled, Scope: scope})
			}
			changed, err := runtime.mcpManager.ApplyWithResult(operations)
			if err != nil {
				return err
			}
			clientNames := make([]string, len(parsed))
			for index, clientID := range parsed {
				clientNames[index] = string(clientID)
			}
			out := resourceToggleOutput{Action: verb, Scope: string(scope), ID: args[0], Changed: changed, Clients: clientNames}
			return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
				key := i18n.EnabledResource
				if !enabled {
					key = i18n.DisabledResource
				}
				_, err := fmt.Fprintln(w, runtime.translator.Text(key, args[0], strings.Join(clientNames, ",")))
				return err
			})
		},
	}
	command.Flags().StringSliceVar(&clients, "client", nil, "registered target client (repeatable)")
	command.Flags().StringVar(&rawScope, "scope", string(mcp.ScopeProject), "projection scope: project or global")
	return command
}

func newPromptCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "prompts",
		Short: "Manage user-global system prompt files",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			return runGroupDefault(command, options)
		},
	}
	command.AddCommand(newPromptListCommand(options))
	command.AddCommand(newPromptBuildCommand(options))
	command.AddCommand(newPromptToggleCommand(options, true))
	command.AddCommand(newPromptToggleCommand(options, false))
	return command
}

type promptView struct {
	ID     string `json:"id"`
	Client string `json:"client"`
	Mode   string `json:"mode"`
	Files  int    `json:"files"`
	State  string `json:"state"`
}

type promptListOutput struct {
	Items     []promptView `json:"items"`
	Total     int          `json:"total"`
	Truncated bool         `json:"truncated"`
}

func newPromptListCommand(options *rootOptions) *cobra.Command {
	var lf listFlags
	command := &cobra.Command{
		Use:     "list",
		Aliases: []string{"query"},
		Short:   "List system prompt groups and user-global state",
		Args:    noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			runtime, err := loadPromptRuntime(options)
			if err != nil {
				return err
			}
			all := make([]promptView, 0, len(runtime.prompts.Groups))
			for _, group := range runtime.prompts.Groups {
				state, err := runtime.promptMgr.State(group)
				if err != nil {
					return err
				}
				all = append(all, promptView{ID: group.ID, Client: string(group.Client), Mode: string(group.Mode), Files: len(group.Files), State: string(state)})
			}
			items, total, truncated := paginate(all, lf.limit, lf.offset)
			out := promptListOutput{Items: items, Total: total, Truncated: truncated}
			return emitSuccess(command, options, out, emitOptions{complete: !truncated, isList: true}, func(w io.Writer) error {
				writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintf(writer, "%s\t%s\t%s\t%s\n",
					runtime.translator.Text(i18n.PromptHeader),
					runtime.translator.Text(i18n.ClientHeader),
					runtime.translator.Text(i18n.FilesHeader),
					runtime.translator.Text(i18n.StateHeader),
				)
				for _, item := range items {
					fmt.Fprintf(writer, "%s\t%s\t%d\t%s\n", item.ID, item.Client, item.Files, item.State)
				}
				if err := writer.Flush(); err != nil {
					return err
				}
				if truncated {
					fmt.Fprintf(w, "showing %d of %d (pass --limit 0 for all)\n", len(items), total)
				}
				return nil
			})
		},
	}
	registerListFlags(command, &lf)
	return command
}

func newPromptBuildCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "build <group>",
		Short: "Build a generated system prompt from its source files",
		Args:  exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadPromptRuntime(options)
			if err != nil {
				return err
			}
			group, ok := runtime.prompts.Group(args[0])
			if !ok {
				return notFoundError("%s", runtime.translator.Text(i18n.UnknownPromptGroup, args[0])).
					WithNextAction("rig prompts list")
			}
			result, err := runtime.promptMgr.Build(group)
			if err != nil {
				return err
			}
			return emitSuccess(command, options, result, emitOptions{complete: true}, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, runtime.translator.Text(i18n.BuiltPrompt, result.GroupID, result.Path, result.Bytes, result.Changed))
				return err
			})
		},
	}
	return command
}

func newPromptToggleCommand(options *rootOptions, enabled bool) *cobra.Command {
	verb := "enable"
	short := "Enable a system prompt group for its user-global client"
	if !enabled {
		verb = "disable"
		short = "Disable a system prompt group for its user-global client"
	}
	command := &cobra.Command{
		Use:   verb + " <group>",
		Short: short,
		Args:  exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadPromptRuntime(options)
			if err != nil {
				return err
			}
			group, ok := runtime.prompts.Group(args[0])
			if !ok {
				return notFoundError("%s", runtime.translator.Text(i18n.UnknownPromptGroup, args[0])).
					WithNextAction("rig prompts list")
			}
			changed, err := runtime.promptMgr.SetEnabledWithResult([]systemprompt.Group{group}, enabled)
			if err != nil {
				return err
			}
			out := resourceToggleOutput{Action: verb, ID: group.ID, Changed: changed, Clients: []string{string(group.Client)}}
			return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
				key := i18n.EnabledResource
				if !enabled {
					key = i18n.DisabledResource
				}
				_, err := fmt.Fprintln(w, runtime.translator.Text(key, group.ID, group.Client))
				return err
			})
		},
	}
	return command
}
