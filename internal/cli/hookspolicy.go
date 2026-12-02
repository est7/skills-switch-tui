package cli

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/i18n"
	"github.com/spf13/cobra"
)

func newHooksPolicyCommand(options *rootOptions) *cobra.Command {
	var scope string
	var outputJSON bool
	command := &cobra.Command{
		Use:   "policy",
		Short: "Show or edit runtime hook policy (policy.yaml) without rewriting client configs",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return runHooksPolicyShow(command, options, scope, outputJSON)
		},
	}
	command.Flags().StringVar(&scope, "scope", "", "policy override scope: <bundle> or <bundle>/<handler> (default top-level)")
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	command.AddCommand(newHooksPolicyShowCommand(options))
	command.AddCommand(newHooksPolicySetCommand(options))
	command.AddCommand(newHooksPolicyUnsetCommand(options))
	return command
}

func newHooksPolicyShowCommand(options *rootOptions) *cobra.Command {
	var scope string
	var outputJSON bool
	command := &cobra.Command{
		Use:   "show",
		Short: "Show hook policy rules and effective settings",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return runHooksPolicyShow(command, options, scope, outputJSON)
		},
	}
	command.Flags().StringVar(&scope, "scope", "", "policy override scope: <bundle> or <bundle>/<handler> (default top-level)")
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

type hooksPolicyRepoView struct {
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
}

type hooksPolicyRulesView struct {
	Enabled    *bool                `json:"enabled,omitempty"`
	Unattended hooks.UnattendedMode `json:"unattended,omitempty"`
	Repos      *hooksPolicyRepoView `json:"repos,omitempty"`
	Timeout    string               `json:"timeout,omitempty"`
	FailMode   hooks.FailMode       `json:"failMode,omitempty"`
}

type hooksPolicyEffectiveView struct {
	Bundle        string                  `json:"bundle"`
	Handler       string                  `json:"handler"`
	Adapter       client.UserHooksAdapter `json:"adapter"`
	Event         string                  `json:"event"`
	Enabled       bool                    `json:"enabled"`
	Unattended    hooks.UnattendedMode    `json:"unattended"`
	Repos         hooksPolicyRepoView     `json:"repos"`
	Timeout       string                  `json:"timeout"`
	FailMode      hooks.FailMode          `json:"failMode"`
	Fallback      hooks.Fallback          `json:"fallback,omitempty"`
	InvalidPolicy string                  `json:"invalidPolicy,omitempty"`
}

type hooksPolicyShowOutput struct {
	Path      string                          `json:"path"`
	Scope     string                          `json:"scope,omitempty"`
	Exists    bool                            `json:"exists"`
	Rules     hooksPolicyRulesView            `json:"rules"`
	Overrides map[string]hooksPolicyRulesView `json:"overrides,omitempty"`
	Effective []hooksPolicyEffectiveView      `json:"effective,omitempty"`
}

type hooksPolicyMutationOutput struct {
	Action  string               `json:"action"`
	Path    string               `json:"path"`
	Scope   string               `json:"scope,omitempty"`
	Changed bool                 `json:"changed"`
	Policy  hooksPolicyRulesView `json:"policy"`
}

func runHooksPolicyShow(command *cobra.Command, options *rootOptions, scope string, outputJSON bool) error {
	rt, err := loadHooksRuntime(options)
	if err != nil {
		return err
	}
	policyPath := hooks.PolicyPath(rt.layout.Root)
	policy, err := hooks.LoadPolicy(rt.layout.Root)
	if err != nil {
		return fmt.Errorf("%s: %w", policyPath, err)
	}
	_, statErr := os.Lstat(policyPath)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	output := hooksPolicyShowOutput{
		Path:   policyPath,
		Scope:  scope,
		Exists: exists,
	}
	if scope == "" {
		output.Rules = rulesToView(policy.Rules)
		if len(policy.Overrides) > 0 {
			output.Overrides = make(map[string]hooksPolicyRulesView, len(policy.Overrides))
			for key, rules := range policy.Overrides {
				output.Overrides[key] = rulesToView(rules)
			}
		}
	} else {
		bundleID, handlerID, err := hooks.ParsePolicyScope(scope)
		if err != nil {
			return err
		}
		bundles, err := hooks.LoadBundles(rt.layout.Root)
		if err != nil {
			return err
		}
		var matched *hooks.Bundle
		for index := range bundles {
			if bundles[index].ID == bundleID {
				matched = &bundles[index]
				break
			}
		}
		_, hasOverride := policy.Overrides[scope]
		if matched == nil && !hasOverride {
			return fmt.Errorf("unknown hook bundle %q", bundleID)
		}
		if matched != nil && handlerID != "" {
			if _, ok := matched.Handler(handlerID); !ok && !hasOverride {
				return fmt.Errorf("hook bundle %s has no handler %q", bundleID, handlerID)
			}
		}
		output.Rules = rulesToView(policy.Overrides[scope])
		if matched != nil {
			for _, binding := range matched.Bindings {
				if handlerID != "" && binding.Handler != handlerID {
					continue
				}
				handler, _ := matched.Handler(binding.Handler)
				resolved := policy.ResolveForBinding(matched.ID, handler, binding)
				row := hooksPolicyEffectiveView{
					Bundle:     matched.ID,
					Handler:    binding.Handler,
					Adapter:    binding.Adapter,
					Event:      binding.Event,
					Enabled:    resolved.Effective.Enabled,
					Unattended: resolved.Effective.Unattended,
					Repos: hooksPolicyRepoView{
						Include: append([]string(nil), resolved.Effective.Repos.Include...),
						Exclude: append([]string(nil), resolved.Effective.Repos.Exclude...),
					},
					Timeout:  resolved.Effective.Timeout.String(),
					FailMode: resolved.Effective.FailMode,
				}
				if resolved.Invalid != nil {
					row.Fallback = resolved.Fallback
					row.InvalidPolicy = resolved.Invalid.Error()
				}
				output.Effective = append(output.Effective, row)
			}
		}
	}
	if outputJSON {
		return writeJSON(command, output)
	}
	return renderHooksPolicyShow(command, output, rt.translator)
}

func renderHooksPolicyShow(command *cobra.Command, output hooksPolicyShowOutput, translator i18n.Translator) error {
	out := command.OutOrStdout()
	fmt.Fprintln(out, translator.Text(i18n.HooksPolicyPathLabel, humanText(output.Path)))
	if output.Scope == "" {
		fmt.Fprintf(out, "%s: %s\n", translator.Text(i18n.HooksPolicyTopLevelLabel), formatRulesLine(output.Rules, translator))
		if len(output.Overrides) > 0 {
			fmt.Fprintf(out, "%s:\n", translator.Text(i18n.HooksPolicyOverridesLabel))
			keys := make([]string, 0, len(output.Overrides))
			for key := range output.Overrides {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			writer := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			for _, key := range keys {
				fmt.Fprintf(writer, "  %s\t%s\n", humanText(key), formatRulesLine(output.Overrides[key], translator))
			}
			return writer.Flush()
		}
		return nil
	}
	fmt.Fprintln(out, translator.Text(i18n.HooksPolicyScopeLabel, humanText(output.Scope)))
	fmt.Fprintf(out, "%s: %s\n", translator.Text(i18n.HooksPolicyOverridesLabel), formatRulesLine(output.Rules, translator))
	if len(output.Effective) == 0 {
		return nil
	}
	fmt.Fprintf(out, "%s:\n", translator.Text(i18n.HooksPolicyEffectiveLabel))
	writer := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintf(writer, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
		translator.Text(i18n.HooksPolicyHandlerHeader),
		translator.Text(i18n.HooksPolicyAdapterHeader),
		translator.Text(i18n.HookEventHeader),
		translator.Text(i18n.EnabledHeader),
		translator.Text(i18n.HooksPolicyUnattendedHeader),
		translator.Text(i18n.HooksPolicyReposHeader),
		translator.Text(i18n.HooksPolicyTimeoutHeader),
		translator.Text(i18n.HooksPolicyFailModeHeader),
	)
	for _, row := range output.Effective {
		humanRow(writer,
			row.Handler,
			string(row.Adapter),
			row.Event,
			strconv.FormatBool(row.Enabled),
			string(row.Unattended),
			formatRepoView(row.Repos),
			row.Timeout,
			string(row.FailMode),
		)
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	for _, row := range output.Effective {
		if row.InvalidPolicy != "" {
			fmt.Fprintln(out, translator.Text(i18n.HooksPolicyFallbackNotice,
				humanText(row.Bundle+"/"+row.Handler),
				humanText(string(row.Adapter)),
				humanText(row.Event),
				humanText(row.InvalidPolicy),
				humanText(string(row.Fallback)),
			))
		}
	}
	return nil
}

func newHooksPolicySetCommand(options *rootOptions) *cobra.Command {
	var scope string
	var enabledRaw string
	var unattendedRaw string
	var includes []string
	var excludes []string
	var clearRepos bool
	var timeoutRaw string
	var failModeRaw string
	var outputJSON bool

	command := &cobra.Command{
		Use:   "set",
		Short: "Set runtime hook policy fields in policy.yaml",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			rt, err := loadHooksRuntime(options)
			if err != nil {
				return err
			}
			flags := command.Flags()
			enabledSet := flags.Changed("enabled")
			unattendedSet := flags.Changed("unattended")
			includeSet := flags.Changed("include")
			excludeSet := flags.Changed("exclude")
			timeoutSet := flags.Changed("timeout")
			failModeSet := flags.Changed("fail-mode")

			if !enabledSet && !unattendedSet && !includeSet && !excludeSet && !clearRepos && !timeoutSet && !failModeSet {
				return errors.New("specify at least one policy field to set")
			}
			if clearRepos && (includeSet || excludeSet) {
				return errors.New("--clear-repos cannot be combined with --include or --exclude")
			}
			if scope != "" {
				if _, _, err := hooks.ParsePolicyScope(scope); err != nil {
					return err
				}
			}
			var enabledVal bool
			if enabledSet {
				enabledVal, err = parseStrictBool(enabledRaw, "--enabled")
				if err != nil {
					return err
				}
			}
			var unattendedVal hooks.UnattendedMode
			if unattendedSet {
				switch hooks.UnattendedMode(strings.TrimSpace(unattendedRaw)) {
				case hooks.UnattendedRun:
					unattendedVal = hooks.UnattendedRun
				case hooks.UnattendedSkip:
					unattendedVal = hooks.UnattendedSkip
				default:
					return fmt.Errorf("invalid --unattended %q: expected %q or %q", unattendedRaw, hooks.UnattendedRun, hooks.UnattendedSkip)
				}
			}
			var timeoutVal hooks.Timeout
			if timeoutSet {
				timeoutVal, err = hooks.ParseTimeout(timeoutRaw)
				if err != nil {
					return err
				}
			}
			var failModeVal hooks.FailMode
			if failModeSet {
				switch hooks.FailMode(strings.TrimSpace(failModeRaw)) {
				case hooks.FailOpen:
					failModeVal = hooks.FailOpen
				case hooks.FailClosed:
					failModeVal = hooks.FailClosed
				default:
					return fmt.Errorf("invalid --fail-mode %q: expected %q or %q", failModeRaw, hooks.FailOpen, hooks.FailClosed)
				}
			}

			updated, changed, err := hooks.UpdatePolicy(rt.layout.Root, func(policy *hooks.Policy) error {
				rules := policy.Rules
				if scope != "" {
					rules = policy.Overrides[scope]
				}
				if enabledSet {
					v := enabledVal
					rules.Enabled = &v
				}
				if unattendedSet {
					rules.Unattended = unattendedVal
				}
				if clearRepos {
					if scope == "" {
						rules.Repos = nil
					} else {
						rules.Repos = &hooks.RepoScope{}
					}
				} else if includeSet || excludeSet {
					var next hooks.RepoScope
					if rules.Repos != nil {
						next = *rules.Repos
					}
					if includeSet {
						next.Include = append([]string(nil), includes...)
					}
					if excludeSet {
						next.Exclude = append([]string(nil), excludes...)
					}
					rules.Repos = &next
				}
				if timeoutSet {
					t := timeoutVal
					rules.Timeout = &t
				}
				if failModeSet {
					rules.FailMode = failModeVal
				}
				if scope == "" {
					policy.Rules = rules
				} else {
					if policy.Overrides == nil {
						policy.Overrides = map[string]hooks.Rules{}
					}
					policy.Overrides[scope] = rules
				}
				return nil
			})
			if err != nil {
				return err
			}
			return writePolicyMutationOutput(command, rt, "set", scope, updated, changed, outputJSON)
		},
	}

	command.Flags().StringVar(&scope, "scope", "", "policy override scope: <bundle> or <bundle>/<handler> (default top-level)")
	command.Flags().StringVar(&enabledRaw, "enabled", "", "enable or disable handlers: true or false")
	command.Flags().StringVar(&unattendedRaw, "unattended", "", "behavior during unattended runs: run or skip")
	command.Flags().StringArrayVar(&includes, "include", nil, "absolute repository path or glob to include (repeatable)")
	command.Flags().StringArrayVar(&excludes, "exclude", nil, "absolute repository path or glob to exclude (repeatable)")
	command.Flags().BoolVar(&clearRepos, "clear-repos", false, "clear repository scope (unscoped; overrides inherited repos when --scope is set)")
	command.Flags().StringVar(&timeoutRaw, "timeout", "", "policy timeout as a duration (e.g. 20s) or integer seconds")
	command.Flags().StringVar(&failModeRaw, "fail-mode", "", "infrastructure failure behavior: open or closed")
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

func newHooksPolicyUnsetCommand(options *rootOptions) *cobra.Command {
	var scope string
	var unsetEnabled bool
	var unsetUnattended bool
	var unsetRepos bool
	var unsetTimeout bool
	var unsetFailMode bool
	var unsetAll bool
	var outputJSON bool

	command := &cobra.Command{
		Use:   "unset",
		Short: "Unset runtime hook policy fields in policy.yaml",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			rt, err := loadHooksRuntime(options)
			if err != nil {
				return err
			}
			if !unsetEnabled && !unsetUnattended && !unsetRepos && !unsetTimeout && !unsetFailMode && !unsetAll {
				return errors.New("specify at least one policy field to unset, or --all")
			}
			if scope != "" {
				if _, _, err := hooks.ParsePolicyScope(scope); err != nil {
					return err
				}
			}

			updated, changed, err := hooks.UpdatePolicy(rt.layout.Root, func(policy *hooks.Policy) error {
				if scope == "" {
					if unsetAll {
						policy.Rules = hooks.Rules{}
						return nil
					}
					clearSelectedRules(&policy.Rules, unsetEnabled, unsetUnattended, unsetRepos, unsetTimeout, unsetFailMode)
					return nil
				}
				rules, ok := policy.Overrides[scope]
				if !ok {
					return nil
				}
				if unsetAll {
					delete(policy.Overrides, scope)
					return nil
				}
				clearSelectedRules(&rules, unsetEnabled, unsetUnattended, unsetRepos, unsetTimeout, unsetFailMode)
				policy.Overrides[scope] = rules
				return nil
			})
			if err != nil {
				return err
			}
			return writePolicyMutationOutput(command, rt, "unset", scope, updated, changed, outputJSON)
		},
	}

	command.Flags().StringVar(&scope, "scope", "", "policy override scope: <bundle> or <bundle>/<handler> (default top-level)")
	command.Flags().BoolVar(&unsetEnabled, "enabled", false, "unset enabled")
	command.Flags().BoolVar(&unsetUnattended, "unattended", false, "unset unattended")
	command.Flags().BoolVar(&unsetRepos, "repos", false, "unset repos")
	command.Flags().BoolVar(&unsetTimeout, "timeout", false, "unset timeout")
	command.Flags().BoolVar(&unsetFailMode, "fail-mode", false, "unset failMode")
	command.Flags().BoolVar(&unsetAll, "all", false, "unset all fields in the selected scope")
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

func clearSelectedRules(rules *hooks.Rules, enabled, unattended, repos, timeout, failMode bool) {
	if enabled {
		rules.Enabled = nil
	}
	if unattended {
		rules.Unattended = ""
	}
	if repos {
		rules.Repos = nil
	}
	if timeout {
		rules.Timeout = nil
	}
	if failMode {
		rules.FailMode = ""
	}
}

func writePolicyMutationOutput(command *cobra.Command, rt hooksRuntime, action, scope string, updated hooks.Policy, changed, outputJSON bool) error {
	path := hooks.PolicyPath(rt.layout.Root)
	var scopedRules hooks.Rules
	if scope == "" {
		scopedRules = updated.Rules
	} else {
		scopedRules = updated.Overrides[scope]
	}
	if outputJSON {
		return writeJSON(command, hooksPolicyMutationOutput{
			Action:  action,
			Path:    path,
			Scope:   scope,
			Changed: changed,
			Policy:  rulesToView(scopedRules),
		})
	}
	key := i18n.HooksPolicyUpdated
	if !changed {
		key = i18n.HooksPolicyUnchanged
	}
	fmt.Fprintln(command.OutOrStdout(), rt.translator.Text(key, humanText(path)))
	return nil
}

func parseStrictBool(raw, flagName string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("invalid %s %q: expected true or false", flagName, raw)
	}
}

func rulesToView(rules hooks.Rules) hooksPolicyRulesView {
	view := hooksPolicyRulesView{
		Unattended: rules.Unattended,
		FailMode:   rules.FailMode,
	}
	if rules.Enabled != nil {
		v := *rules.Enabled
		view.Enabled = &v
	}
	if rules.Timeout != nil {
		view.Timeout = rules.Timeout.String()
	}
	if rules.Repos != nil {
		view.Repos = &hooksPolicyRepoView{
			Include: append([]string(nil), rules.Repos.Include...),
			Exclude: append([]string(nil), rules.Repos.Exclude...),
		}
	}
	return view
}

func formatRulesLine(rules hooksPolicyRulesView, translator i18n.Translator) string {
	var parts []string
	if rules.Enabled != nil {
		parts = append(parts, "enabled="+strconv.FormatBool(*rules.Enabled))
	}
	if rules.Unattended != "" {
		parts = append(parts, "unattended="+string(rules.Unattended))
	}
	if rules.Repos != nil {
		parts = append(parts, "repos="+formatRepoView(*rules.Repos))
	}
	if rules.Timeout != "" {
		parts = append(parts, "timeout="+rules.Timeout)
	}
	if rules.FailMode != "" {
		parts = append(parts, "failMode="+string(rules.FailMode))
	}
	if len(parts) == 0 {
		return translator.Text(i18n.HooksPolicyNoneSet)
	}
	return humanText(strings.Join(parts, " "))
}

func formatRepoView(repos hooksPolicyRepoView) string {
	if len(repos.Include) == 0 && len(repos.Exclude) == 0 {
		return "any"
	}
	var parts []string
	if len(repos.Include) > 0 {
		parts = append(parts, "include="+strings.Join(repos.Include, ","))
	}
	if len(repos.Exclude) > 0 {
		parts = append(parts, "exclude="+strings.Join(repos.Exclude, ","))
	}
	return strings.Join(parts, "; ")
}

func localizeHooksPolicyCommands(command *cobra.Command, translator i18n.Translator) {
	localizeOutputFlags(command, translator)
	if flag := command.Flags().Lookup("scope"); flag != nil {
		flag.Usage = translator.Text(i18n.HooksPolicyScopeFlag)
	}
	for _, child := range command.Commands() {
		localizeOutputFlags(child, translator)
		if flag := child.Flags().Lookup("scope"); flag != nil {
			flag.Usage = translator.Text(i18n.HooksPolicyScopeFlag)
		}
		switch child.Name() {
		case "show":
			child.Short = translator.Text(i18n.HooksPolicyShowShort)
		case "set":
			child.Short = translator.Text(i18n.HooksPolicySetShort)
			for name, key := range map[string]i18n.Key{
				"enabled":     i18n.HooksPolicyEnabledFlag,
				"unattended":  i18n.HooksPolicyUnattendedFlag,
				"include":     i18n.HooksPolicyIncludeFlag,
				"exclude":     i18n.HooksPolicyExcludeFlag,
				"clear-repos": i18n.HooksPolicyClearReposFlag,
				"timeout":     i18n.HooksPolicyTimeoutFlag,
				"fail-mode":   i18n.HooksPolicyFailModeFlag,
			} {
				if flag := child.Flags().Lookup(name); flag != nil {
					flag.Usage = translator.Text(key)
				}
			}
		case "unset":
			child.Short = translator.Text(i18n.HooksPolicyUnsetShort)
			for name, key := range map[string]i18n.Key{
				"enabled":    i18n.HooksPolicyUnsetEnabledFlag,
				"unattended": i18n.HooksPolicyUnsetUnattendedFlag,
				"repos":      i18n.HooksPolicyUnsetReposFlag,
				"timeout":    i18n.HooksPolicyUnsetTimeoutFlag,
				"fail-mode":  i18n.HooksPolicyUnsetFailModeFlag,
				"all":        i18n.HooksPolicyUnsetAllFlag,
			} {
				if flag := child.Flags().Lookup(name); flag != nil {
					flag.Usage = translator.Text(key)
				}
			}
		}
	}
}
