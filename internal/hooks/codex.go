package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
	"github.com/est7/skills-switch-tui/internal/client"
)

// codexConfig is the part of a Codex config.toml that declares or switches
// hooks. hooksErr is set when the inline [hooks] events do not parse: Codex
// then loads none of them but still reads the rest of the file.
type codexConfig struct {
	path     string
	read     bool
	absent   bool
	features *bool
	hooks    hookEvents
	hooksErr error
	state    map[string]codexHookState
	plugins  map[string]codexPluginState
	projects map[string]string
	markers  []string
}

// codexHookState is one [hooks.state] entry (HookStateToml): the user's
// enabled override and the approved declaration and plugin content hashes.
type codexHookState struct {
	Enabled            *bool   `json:"enabled"`
	TrustedHash        *string `json:"trusted_hash"`
	TrustedContentHash *string `json:"trusted_content_hash"`
}

type codexPluginState struct {
	Enabled *bool `json:"enabled"`
}

// readCodex audits Codex: the user and project hooks.json files, inline
// config.toml hooks, and installed plugins. UserHooksTarget is the user
// hooks.json; CODEX_HOME is its parent. Approvals and enabled flags live in
// the user config's [hooks.state].
//
// Options.UserHome is Codex run without CODEX_HOME: Codex 0.180.0 then
// takes $HOME/.codex as given, so [hooks.state] keys and .hook-trust names
// keep any symlink in UserHome. A CODEX_HOME override, which Codex
// canonicalizes, is not an audit input (utils/home-dir find_codex_home).
func readCodex(a *audit, definition client.Definition) {
	userHooks, _, _ := a.options.Clients.UserHooks(a.options.UserHome, definition.ID)
	codexHome := filepath.Dir(userHooks)
	user := a.readCodexConfig(definition.ID, filepath.Join(codexHome, "config.toml"))
	scan := newCodexScan()
	var items []Item
	items = append(items, a.readCodexHooksFile(definition, scan, ScopeUser, userHooks)...)
	items = append(items, a.codexInlineItems(definition.ID, scan, ScopeUser, user)...)
	// Feature precedence runs from the user config up through every project
	// layer Codex loads, the closest to the project winning.
	configs := []codexConfig{user}
	var layerItems [][]Item
	var layerTrust []codexProjectTrust
	for _, dir := range codexProjectDirs(a.options.ProjectRoot, user, codexHome) {
		trust := codexTrustFor(dir, user)
		dotCodex := filepath.Join(dir, ".codex")
		config := a.readCodexConfig(definition.ID, filepath.Join(dotCodex, "config.toml"))
		hooksDir, mapped := codexHooksFolder(dir)
		layer := a.readCodexHooksFile(definition, scan, ScopeProject, filepath.Join(hooksDir, "hooks.json"))
		declared := config
		if mapped {
			declared = a.readCodexConfig(definition.ID, filepath.Join(hooksDir, "config.toml"))
		}
		layer = append(layer, a.codexInlineItems(definition.ID, scan, ScopeProject, declared)...)
		if trust.trusted {
			configs = append(configs, config)
		}
		layerItems = append(layerItems, layer)
		layerTrust = append(layerTrust, trust)
	}
	plugins := a.readCodexPlugins(definition.ID, scan, codexHome, user)
	kill := codexFeatureKill(configs)
	trust := &codexTrustResolver{audit: a, clientID: definition.ID, user: user, baselines: map[string]codexBaseline{}}
	resolve := func(group []Item, project *codexProjectTrust) []Item {
		for index := range group {
			item := &group[index]
			trust.resolve(item)
			if kill != nil {
				item.disable(*kill)
			}
			if project != nil {
				project.apply(item)
			}
		}
		return group
	}
	a.add(resolve(items, nil)...)
	for index := range layerItems {
		a.add(resolve(layerItems[index], &layerTrust[index])...)
	}
	a.add(resolve(plugins, nil)...)
	a.diagnoseStaleCodexState(definition.ID, user, scan)
}

// codexProjectDirs lists the directories whose .codex folder Codex 0.180.0
// reads as project layers: from the project root (the nearest ancestor of
// the project holding a project_root_markers entry, .git by default) down
// to the project itself, lowest precedence first (config/src/loader/mod.rs
// discover_project_layers). Without a marker only the project counts. A
// .codex folder that is CODEX_HOME is the user layer, not a project one.
func codexProjectDirs(project string, user codexConfig, codexHome string) []string {
	if project == "" {
		return nil
	}
	markers := user.markers
	if markers == nil {
		markers = []string{".git"}
	}
	stop := project
	if root, ok := markerRoot(project, markers); ok {
		stop = root
	}
	var dirs []string
	for _, dir := range ancestors(project, stop) {
		dotCodex := filepath.Join(dir, ".codex")
		if !isDir(dotCodex) || canonical(dotCodex) == canonical(codexHome) {
			continue
		}
		dirs = append([]string{dir}, dirs...)
	}
	return dirs
}

// codexHooksFolder is the .codex folder a project layer at dir takes its
// hook declarations from. In a linked Git worktree Codex 0.180.0 keeps the
// worktree layer's other settings, [features] and trust included, but reads
// both hooks.json and inline config.toml hooks from the same relative
// folder of the main checkout (config/src/loader/mod.rs
// root_checkout_hooks_folder_for_dir, merge_root_checkout_project_hooks).
// It reports whether the folder was mapped.
func codexHooksFolder(dir string) (string, bool) {
	own := filepath.Join(dir, ".codex")
	checkout, ok := gitCheckoutRoot(dir)
	if !ok {
		return own, false
	}
	main := mainRepoRoot(checkout)
	if main == checkout {
		return own, false
	}
	relative, err := filepath.Rel(checkout, dir)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return own, false
	}
	return filepath.Join(main, relative, ".codex"), true
}

// codexProjectTrust is whether Codex loads a project .codex layer: its
// hooks.json, inline hooks, and [features]. Codex 0.180.0 loads a project
// layer only when its directory's [projects."<dir>"].trust_level in the user
// config is "trusted" (codex-rs config/src/loader/mod.rs decision_for_dir).
type codexProjectTrust struct {
	known   bool
	trusted bool
	cause   Cause
}

func (t codexProjectTrust) apply(item *Item) {
	switch {
	case t.trusted:
	case !t.known:
		item.markUnknown()
	default:
		item.gate(t.cause)
	}
}

// codexTrustFor looks up a layer directory's trust as Codex's
// decision_for_dir does: the directory's key, then its project root's (the
// nearest ancestor holding a project_root_markers entry, .git by default),
// then the repository root's, which for a linked worktree is the main
// checkout. Each key is tried as the canonical path, then as given.
// Unreadable user config leaves trust unknown.
func codexTrustFor(dir string, user codexConfig) codexProjectTrust {
	if !user.read && !user.absent {
		return codexProjectTrust{}
	}
	markers := user.markers
	if markers == nil {
		markers = []string{".git"}
	}
	dirs := []string{dir}
	if root, ok := markerRoot(dir, markers); ok {
		dirs = append(dirs, root)
	}
	if checkout, ok := gitCheckoutRoot(dir); ok {
		dirs = append(dirs, mainRepoRoot(checkout))
	}
	for _, candidate := range dirs {
		for _, key := range []string{canonical(candidate), filepath.Clean(candidate)} {
			level, ok := user.projects[key]
			if !ok {
				continue
			}
			if level == "trusted" {
				return codexProjectTrust{known: true, trusted: true}
			}
			return codexProjectTrust{known: true, cause: Cause{Setting: fmt.Sprintf("projects.%q.trust_level", key), Value: level, Path: user.path}}
		}
	}
	key := canonical(dirs[len(dirs)-1])
	return codexProjectTrust{known: true, cause: Cause{Setting: fmt.Sprintf("projects.%q.trust_level", key), Value: "unset", Path: user.path}}
}

// codexItems expands Codex hook events into items, each carrying the
// [hooks.state] key Codex approves it under, <keySource>:<event>:<g>:<h>,
// and the declaration hash it approves. A handler Codex skips at load is a
// skipped-hook diagnostic instead of an item, and so is a plugin hook
// Codex cannot verify because the plugin's contents cannot be hashed.
// plugin is nil for hooks outside plugins.
func (a *audit) codexItems(clientID client.ID, scan *codexScan, events hookEvents, base Item, keySource string, plugin *codexPlugin) []Item {
	var items []Item
	for _, item := range events.items(base) {
		group := events[item.Event][item.Position.Group]
		handler := group.Hooks[item.Position.Handler]
		key := fmt.Sprintf("%s:%s:%d:%d", keySource, snakeCase(item.Event), item.Position.Group, item.Position.Handler)
		scan.declared[key] = true
		verdict, reason := matcherLoads, ""
		if spec := codexEvents[item.Event]; spec.matches && group.Matcher != nil {
			verdict, reason = codexMatcherVerdict(*group.Matcher)
		}
		if verdict == matcherSkipped {
			a.diagnose(clientID, "skipped-hook", item.Source.Path, fmt.Sprintf("Codex skips hook %s: its group matcher %q is not a valid regex: %s", key, *group.Matcher, reason))
			continue
		}
		declaration, err := codexDeclaration(item.Event, group.Matcher, handler)
		if err != nil {
			a.diagnose(clientID, "skipped-hook", item.Source.Path, fmt.Sprintf("Codex skips hook %s: %v", key, err))
			continue
		}
		if verdict == matcherUnsure {
			a.diagnose(clientID, "unverified-matcher", item.Source.Path, fmt.Sprintf("cannot tell whether Codex loads hook %s: its group matcher %q may not compile (%s)", key, *group.Matcher, reason))
		}
		builtin := plugin != nil && codexBuiltinHook(plugin.id, item.Event, group.Matcher, handler)
		if plugin != nil && !builtin && a.codexPluginContent(clientID, plugin) != nil {
			continue
		}
		item.Trust = &Trust{Key: key}
		item.codex = &codexTrustInput{declaration: declaration, plugin: plugin, builtin: builtin, unsureMatcher: verdict == matcherUnsure}
		items = append(items, item)
	}
	return items
}

// readCodexHooksFile reads a user or project hooks.json. Rows of the user
// file that run the stable runner are judged as managed hooks.
func (a *audit) readCodexHooksFile(definition client.Definition, scan *codexScan, scope Scope, path string) []Item {
	events, data, state := a.readCodexHookSource(definition.ID, "hooks", path, false)
	scan.examined(filepath.Clean(path), state)
	if state != SourceRead {
		return nil
	}
	items := a.codexItems(definition.ID, scan, events, Item{
		Client: definition.ID,
		Scope:  scope,
		Source: ItemSource{Kind: "hooks", Path: path},
		Owner:  OwnerExternal,
		State:  StateEnabled,
	}, filepath.Clean(path), nil)
	if scope == ScopeUser {
		a.markManaged(definition, path, data, items)
	}
	return items
}

// readCodexHookSource reads a JSON file in Codex's HooksFile shape and
// records it, returning its events and bytes. A file Codex would reject is
// a source error with no rows.
func (a *audit) readCodexHookSource(clientID client.ID, kind, path string, required bool) (hookEvents, []byte, SourceState) {
	data, state := a.readFile(clientID, kind, path, required)
	if state != SourceRead {
		return nil, nil, state
	}
	events, unknown, err := decodeCodexHooksFile(data)
	if err != nil {
		a.source(clientID, kind, path, SourceError, fmt.Errorf("parse %s: %w", kind, err))
		return nil, nil, SourceError
	}
	a.source(clientID, kind, path, SourceRead, nil)
	a.diagnoseUnknownEvents(clientID, path, unknown)
	return events, data, SourceRead
}

func (a *audit) diagnoseUnknownEvents(clientID client.ID, path string, unknown []string) {
	for _, event := range unknown {
		a.diagnose(clientID, "unknown-event", path, fmt.Sprintf("Codex does not load hooks for event %q", event))
	}
}

// decodeCodexHooksFile decodes Codex's HooksFile: {description?, hooks},
// with no other top-level key.
func decodeCodexHooksFile(data []byte) (hookEvents, []string, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, nil, err
	}
	if top == nil {
		return nil, nil, errors.New("hooks file must be an object")
	}
	for key := range top {
		if key != "description" && key != "hooks" {
			return nil, nil, fmt.Errorf("unknown field %q", key)
		}
	}
	if raw, ok := top["description"]; ok {
		var description *string
		if err := json.Unmarshal(raw, &description); err != nil {
			return nil, nil, fmt.Errorf("description: %w", err)
		}
	}
	raw, ok := top["hooks"]
	if !ok {
		return hookEvents{}, nil, nil
	}
	if isJSONNull(raw) {
		return nil, nil, errors.New("hooks: null is not allowed here")
	}
	return decodeCodexEvents(raw)
}

// decodeCodexEvents decodes Codex's HookEventsToml: known event names to
// matcher groups whose handlers parse as Codex's tagged handler enum. It
// returns the event names Codex ignores. serde's `default` covers a missing
// field only, so an explicit null where Codex expects a list or object is
// an error, as it is for Codex.
func decodeCodexEvents(raw json.RawMessage) (hookEvents, []string, error) {
	var byEvent map[string]json.RawMessage
	if err := json.Unmarshal(raw, &byEvent); err != nil {
		return nil, nil, err
	}
	events := hookEvents{}
	var unknown []string
	for event, rawGroups := range byEvent {
		if _, known := codexEvents[event]; !known {
			unknown = append(unknown, event)
			continue
		}
		groups, err := decodeCodexGroups(rawGroups)
		if err != nil {
			return nil, nil, fmt.Errorf("%s%w", event, err)
		}
		events[event] = groups
	}
	sort.Strings(unknown)
	return events, unknown, nil
}

// decodeCodexGroups decodes Vec<MatcherGroup>: each group an object with an
// optional string matcher and a list of handlers.
func decodeCodexGroups(raw json.RawMessage) ([]hookGroup, error) {
	var groups []json.RawMessage
	if err := decodeNonNull(raw, &groups); err != nil {
		return nil, fmt.Errorf(": %w", err)
	}
	decoded := make([]hookGroup, 0, len(groups))
	for groupIndex, rawGroup := range groups {
		var group map[string]json.RawMessage
		if err := decodeNonNull(rawGroup, &group); err != nil {
			return nil, fmt.Errorf("[%d]: %w", groupIndex, err)
		}
		var matcher *string
		if err := optionalField(group, "matcher", &matcher); err != nil {
			return nil, fmt.Errorf("[%d]: %w", groupIndex, err)
		}
		var rawHandlers []json.RawMessage
		if rawList, ok := group["hooks"]; ok {
			if err := decodeNonNull(rawList, &rawHandlers); err != nil {
				return nil, fmt.Errorf("[%d].hooks: %w", groupIndex, err)
			}
		}
		handlers := make([]hookHandler, 0, len(rawHandlers))
		for handlerIndex, rawHandler := range rawHandlers {
			handler, err := decodeCodexHandler(rawHandler)
			if err != nil {
				return nil, fmt.Errorf("[%d].hooks[%d]: %w", groupIndex, handlerIndex, err)
			}
			handlers = append(handlers, handler)
		}
		decoded = append(decoded, hookGroup{Matcher: matcher, Hooks: handlers})
	}
	return decoded, nil
}

// decodeCodexHandler decodes one handler as pinned Codex
// protocol/src/hooks.rs HookHandlerConfig does: an internally tagged enum
// whose variants ignore keys they do not declare.
//   - command: command (string), commandWindows (alias command_windows,
//     not both; optional string), async (Boolean, default false).
//   - mcp_tool: server and tool (strings), input (an object Codex can
//     hash, default empty).
//   - command and mcp_tool: statusMessage (optional string), timeout and
//     additionalContextLimit (optional unsigned integers), onFailure
//     (optional, "continue" or "block"), includeWorkspaceRoots (Boolean,
//     default false).
//   - prompt, agent: no fields.
//
// An optional field accepts null; a defaulted one does not.
func decodeCodexHandler(raw json.RawMessage) (hookHandler, error) {
	var fields map[string]json.RawMessage
	if err := decodeNonNull(raw, &fields); err != nil {
		return hookHandler{}, err
	}
	var kind string
	if err := requiredField(fields, "type", &kind); err != nil {
		return hookHandler{}, err
	}
	codex := &codexHandler{}
	handler := hookHandler{Type: kind, codex: codex}
	var err error
	switch kind {
	case string(TypeCommand):
		err = errors.Join(
			requiredField(fields, "command", &handler.Command),
			codexCommandWindows(fields, &codex.commandWindows),
			defaultedField(fields, "async", &codex.async),
		)
	case string(TypeMCPTool):
		err = errors.Join(
			requiredField(fields, "server", &handler.Server),
			requiredField(fields, "tool", &handler.Tool),
		)
		if raw, ok := fields["input"]; ok {
			input, valid := codexMCPInput(raw)
			if !valid {
				err = errors.Join(err, errors.New("input must be an object TOML can represent: no null, no integer above int64"))
			}
			codex.input = input
		}
	case string(TypePrompt), string(TypeAgent):
		return handler, nil
	default:
		return hookHandler{}, fmt.Errorf("unknown handler type %q", kind)
	}
	err = errors.Join(
		err,
		optionalField(fields, "statusMessage", &codex.statusMessage),
		optionalUint(fields, "timeout", &codex.timeout),
		optionalUint(fields, "additionalContextLimit", &codex.additionalContextLimit),
		codexOnFailure(fields, &codex.onFailure),
		defaultedField(fields, "includeWorkspaceRoots", &codex.includeWorkspaceRoots),
	)
	if err != nil {
		return hookHandler{}, err
	}
	if codex.timeout != nil {
		timeout := float64(*codex.timeout)
		handler.Timeout = &timeout
	}
	return handler, nil
}

// codexCommandWindows decodes commandWindows, which Codex also accepts as
// command_windows; serde rejects a handler that sets both.
func codexCommandWindows(fields map[string]json.RawMessage, target **string) error {
	_, camel := fields["commandWindows"]
	_, snake := fields["command_windows"]
	switch {
	case camel && snake:
		return errors.New("duplicate field commandWindows (also set as command_windows)")
	case snake:
		return optionalField(fields, "command_windows", target)
	default:
		return optionalField(fields, "commandWindows", target)
	}
}

// codexOnFailure decodes onFailure, for which serde knows two values.
func codexOnFailure(fields map[string]json.RawMessage, target **string) error {
	if err := optionalField(fields, "onFailure", target); err != nil {
		return err
	}
	if policy := *target; policy != nil && *policy != codexFailureContinue && *policy != codexFailureBlock {
		return fmt.Errorf("onFailure: %q is neither %q nor %q", *policy, codexFailureContinue, codexFailureBlock)
	}
	return nil
}

// requiredField decodes a field serde requires: present and not null.
func requiredField(fields map[string]json.RawMessage, name string, target any) error {
	raw, ok := fields[name]
	if !ok {
		return fmt.Errorf("missing field %q", name)
	}
	if err := decodeNonNull(raw, target); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// defaultedField decodes a `#[serde(default)]` field: it may be missing,
// but when present it must hold the type, not null.
func defaultedField(fields map[string]json.RawMessage, name string, target any) error {
	if _, ok := fields[name]; !ok {
		return nil
	}
	return requiredField(fields, name, target)
}

// optionalField decodes an Option field: missing or null is None. target
// must be a pointer to a pointer so null stays representable.
func optionalField(fields map[string]json.RawMessage, name string, target any) error {
	raw, ok := fields[name]
	if !ok {
		return nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// optionalUint decodes an Option<u64> field: missing, null, or an unquoted
// non-negative integer that fits 64 bits.
func optionalUint(fields map[string]json.RawMessage, name string, target **uint64) error {
	raw, ok := fields[name]
	if !ok || isJSONNull(raw) {
		return nil
	}
	value, err := strconv.ParseUint(string(bytes.TrimSpace(raw)), 10, 64)
	if err != nil {
		return fmt.Errorf("%s: %s is not a non-negative integer", name, bytes.TrimSpace(raw))
	}
	*target = &value
	return nil
}

// decodeNonNull decodes raw into target, rejecting an explicit null that
// encoding/json would otherwise turn into a zero value.
func decodeNonNull(raw json.RawMessage, target any) error {
	if isJSONNull(raw) {
		return errors.New("null is not allowed here")
	}
	return json.Unmarshal(raw, target)
}

func isJSONNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

// readCodexConfig reads an optional config.toml. When it cannot be read or
// parsed, the returned config is not marked read, so nothing it would have
// decided is reported as known.
func (a *audit) readCodexConfig(clientID client.ID, path string) codexConfig {
	config := codexConfig{path: path}
	data, state := a.readFile(clientID, "config", path, false)
	if state != SourceRead {
		config.absent = state == SourceAbsent
		return config
	}
	var raw struct {
		Features           map[string]any            `toml:"features"`
		Hooks              map[string]any            `toml:"hooks"`
		Plugins            map[string]map[string]any `toml:"plugins"`
		Projects           map[string]map[string]any `toml:"projects"`
		ProjectRootMarkers any                       `toml:"project_root_markers"`
	}
	if _, err := toml.Decode(string(data), &raw); err != nil {
		a.source(clientID, "config", path, SourceError, fmt.Errorf("parse config: %w", err))
		return config
	}
	if err := errors.Join(config.decode(raw.Features, raw.Hooks, raw.Plugins), config.decodeProjects(raw.Projects, raw.ProjectRootMarkers)); err != nil {
		a.source(clientID, "config", path, SourceError, fmt.Errorf("parse config: %w", err))
		return config
	}
	config.read = true
	a.source(clientID, "config", path, SourceRead, nil)
	return config
}

// decode moves the generic TOML tables into typed fields through JSON, so
// inline hooks share hooks.json's decoding.
func (c *codexConfig) decode(features, hooks map[string]any, plugins map[string]map[string]any) error {
	if value, ok := features["hooks"]; ok {
		enabled, isBool := value.(bool)
		if !isBool {
			return fmt.Errorf("features.hooks must be a boolean")
		}
		c.features = &enabled
	}
	var states map[string]codexHookState
	if err := remarshal(hooks["state"], &states); err != nil {
		return fmt.Errorf("hooks.state: %w", err)
	}
	c.state = trimCodexStates(states)
	if err := remarshal(plugins, &c.plugins); err != nil {
		return fmt.Errorf("plugins: %w", err)
	}
	inline := make(map[string]any, len(hooks))
	for event, groups := range hooks {
		if event != "state" {
			inline[event] = groups
		}
	}
	data, err := json.Marshal(tomlFloats(inline))
	if err != nil {
		return fmt.Errorf("hooks: %w", err)
	}
	c.hooks, _, c.hooksErr = decodeCodexEvents(data)
	return nil
}

// decodeProjects reads the project trust table and project_root_markers.
// A trust_level must be "trusted" or "untrusted", as Codex's TrustLevel.
func (c *codexConfig) decodeProjects(projects map[string]map[string]any, markers any) error {
	c.projects = map[string]string{}
	for key, project := range projects {
		value, ok := project["trust_level"]
		if !ok {
			continue
		}
		level, isString := value.(string)
		if !isString || (level != "trusted" && level != "untrusted") {
			return fmt.Errorf("projects.%q.trust_level must be \"trusted\" or \"untrusted\"", key)
		}
		c.projects[key] = level
	}
	if markers == nil {
		return nil
	}
	list, ok := markers.([]any)
	if !ok {
		return errors.New("project_root_markers must be a list of strings")
	}
	c.markers = []string{}
	for _, marker := range list {
		name, isString := marker.(string)
		if !isString {
			return errors.New("project_root_markers must be a list of strings")
		}
		c.markers = append(c.markers, name)
	}
	return nil
}

// trimCodexStates keys [hooks.state] entries as hook_states_from_stack does:
// trimmed, empty keys dropped, entries that collide after trimming merged
// field by field, later keys winning.
func trimCodexStates(states map[string]codexHookState) map[string]codexHookState {
	keys := make([]string, 0, len(states))
	for key := range states {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	trimmed := make(map[string]codexHookState, len(states))
	for _, key := range keys {
		name := strings.TrimSpace(key)
		if name == "" {
			continue
		}
		state, merged := states[key], trimmed[name]
		if state.Enabled != nil {
			merged.Enabled = state.Enabled
		}
		if state.TrustedHash != nil {
			merged.TrustedHash = state.TrustedHash
		}
		if state.TrustedContentHash != nil {
			merged.TrustedContentHash = state.TrustedContentHash
		}
		trimmed[name] = merged
	}
	return trimmed
}

// tomlFloats marks every TOML float in a decoded table as a JSON number
// literal Codex would hash, so an integral float such as 5.0 stays a float
// on its way through encoding/json instead of turning into the integer 5.
func tomlFloats(value any) any {
	switch value := value.(type) {
	case float64:
		if math.IsInf(value, 0) || math.IsNaN(value) {
			// Left for encoding/json to reject, failing the config.
			return value
		}
		return json.Number(rustFloat(value))
	case []any:
		converted := make([]any, len(value))
		for index, element := range value {
			converted[index] = tomlFloats(element)
		}
		return converted
	case []map[string]any:
		converted := make([]any, len(value))
		for index, element := range value {
			converted[index] = tomlFloats(element)
		}
		return converted
	case map[string]any:
		converted := make(map[string]any, len(value))
		for key, element := range value {
			converted[key] = tomlFloats(element)
		}
		return converted
	default:
		return value
	}
}

func remarshal(from, to any) error {
	if from == nil {
		return nil
	}
	data, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, to)
}

// codexInlineItems reports a config's inline [hooks]. Inline hooks Codex
// cannot parse are their own source error; the rest of the config stands.
func (a *audit) codexInlineItems(clientID client.ID, scan *codexScan, scope Scope, config codexConfig) []Item {
	switch {
	case config.absent:
		scan.examined(filepath.Clean(config.path), SourceAbsent)
		return nil
	case !config.read:
		return nil
	case config.hooksErr != nil:
		a.source(clientID, "config-hooks", config.path, SourceError, fmt.Errorf("parse inline hooks: %w", config.hooksErr))
		return nil
	}
	scan.examined(filepath.Clean(config.path), SourceRead)
	return a.codexItems(clientID, scan, config.hooks, Item{
		Client: clientID,
		Scope:  scope,
		Source: ItemSource{Kind: "config", Path: config.path},
		Owner:  OwnerExternal,
		State:  StateEnabled,
	}, filepath.Clean(config.path), nil)
}

// readCodexPlugins audits every plugin the user config lists under
// [plugins], from the cached version Codex selects.
func (a *audit) readCodexPlugins(clientID client.ID, scan *codexScan, codexHome string, user codexConfig) []Item {
	if !user.read {
		return nil
	}
	names := make([]string, 0, len(user.plugins))
	for name := range user.plugins {
		names = append(names, name)
	}
	sort.Strings(names)
	var items []Item
	for _, name := range names {
		root, version, ok := a.codexPluginRoot(clientID, codexHome, name)
		if !ok {
			continue
		}
		pluginItems := a.readCodexPlugin(clientID, scan, name, root, version)
		if enabled := user.plugins[name].Enabled; enabled != nil && !*enabled {
			cause := Cause{Setting: fmt.Sprintf("plugins.%q.enabled", name), Value: "false", Path: user.path}
			for index := range pluginItems {
				pluginItems[index].disable(cause)
			}
		}
		items = append(items, pluginItems...)
	}
	return items
}

// codexPluginRoot finds the cached version of a configured plugin that
// Codex loads, and reports the other cached versions as diagnostics.
func (a *audit) codexPluginRoot(clientID client.ID, codexHome, name string) (string, string, bool) {
	plugin, marketplace, ok := strings.Cut(name, "@")
	if !ok {
		a.diagnose(clientID, "invalid-plugin-name", "", fmt.Sprintf("plugin %q is not <plugin>@<marketplace>", name))
		return "", "", false
	}
	dir := filepath.Join(codexHome, "plugins", "cache", marketplace, plugin)
	active, unused, ok := codexActiveVersion(dir)
	if !ok {
		a.diagnose(clientID, "plugin-missing", dir, fmt.Sprintf("plugin %s is configured but not cached", name))
		return "", "", false
	}
	for _, version := range unused {
		a.diagnose(clientID, "cache-only-version", filepath.Join(dir, version), fmt.Sprintf("plugin %s version %s is cached but Codex loads %s", name, version, active))
	}
	return filepath.Join(dir, active), active, true
}

// readCodexPlugin reads a plugin's hooks as pinned Codex
// core-plugins/src/loader.rs load_plugin_hooks does: the manifest's hooks
// (a path, paths, an inline HooksFile, or a list of them) when it declares
// a usable value, otherwise the optional hooks/hooks.json.
func (a *audit) readCodexPlugin(clientID client.ID, scan *codexScan, name, root, version string) []Item {
	plugin := &codexPlugin{id: name, root: root}
	clean := true
	base := Item{
		Client: clientID,
		Scope:  ScopePlugin,
		Owner:  OwnerNativePlugin,
		State:  StateEnabled,
		Source: ItemSource{Plugin: name, Version: version},
	}
	manifestPath := filepath.Join(root, ".codex-plugin", "plugin.json")
	declaration := codexPluginHooks{}
	if raw, ok := a.readManifest(clientID, manifestPath); ok {
		declaration = decodeCodexManifestHooks(root, raw)
		a.recordManifest(clientID, manifestPath, declaration.problems)
		clean = len(declaration.problems) == 0
	} else if sourceErrored(a.report.Sources, manifestPath) {
		clean = false
	}
	var items []Item
	switch {
	case declaration.inline != nil:
		inlineBase := base
		inlineBase.Source.Kind = "plugin-manifest"
		inlineBase.Source.Path = manifestPath
		for index, events := range declaration.inline {
			a.diagnoseUnknownEvents(clientID, manifestPath, events.unknown)
			items = append(items, a.codexItems(clientID, scan, events.events, inlineBase, fmt.Sprintf("%s:plugin.json#hooks[%d]", name, index), plugin)...)
		}
	case len(declaration.paths) > 0:
		for _, relative := range declaration.paths {
			fileItems, ok := a.readCodexPluginFile(clientID, scan, plugin, root, relative, true, base)
			items, clean = append(items, fileItems...), clean && ok
		}
	default:
		fileItems, ok := a.readCodexPluginFile(clientID, scan, plugin, root, "hooks/hooks.json", false, base)
		items, clean = append(items, fileItems...), clean && ok
	}
	scan.plugins[name] = clean
	return items
}

// readCodexPluginFile reads one of a plugin's hook files. It reports false
// when the file could not be read or parsed.
func (a *audit) readCodexPluginFile(clientID client.ID, scan *codexScan, plugin *codexPlugin, root, relative string, required bool, base Item) ([]Item, bool) {
	path := filepath.Join(root, filepath.FromSlash(relative))
	events, _, state := a.readCodexHookSource(clientID, "plugin-hooks", path, required)
	if state != SourceRead {
		return nil, state == SourceAbsent
	}
	base.Source.Kind = "plugin-hooks"
	base.Source.Path = path
	return a.codexItems(clientID, scan, events, base, plugin.id+":"+relative, plugin), true
}

func sourceErrored(sources []Source, path string) bool {
	for _, source := range sources {
		if source.Path == path && source.State == SourceError {
			return true
		}
	}
	return false
}

type codexInlineBlock struct {
	events  hookEvents
	unknown []string
}

// codexPluginHooks is a decoded manifest "hooks" value: hook file paths
// relative to the plugin root, or inline blocks. Neither set means Codex
// falls back to hooks/hooks.json.
type codexPluginHooks struct {
	paths    []string
	inline   []codexInlineBlock
	problems []error
}

// decodeCodexManifestHooks follows pinned Codex
// core-plugins/src/manifest.rs RawPluginManifestHooks: a path, a list of
// paths, an inline HooksFile, or a list of them. Paths must start with
// `./` and stay inside the plugin root. A value of any other shape is
// ignored, as Codex ignores it, and reported as a problem.
func decodeCodexManifestHooks(root string, raw json.RawMessage) codexPluginHooks {
	var declaration codexPluginHooks
	if len(raw) == 0 || string(raw) == "null" {
		return declaration
	}
	var path string
	if json.Unmarshal(raw, &path) == nil {
		declaration.addPath(root, path)
		return declaration
	}
	var paths []string
	if json.Unmarshal(raw, &paths) == nil {
		for _, path := range paths {
			declaration.addPath(root, path)
		}
		return declaration
	}
	if events, unknown, err := decodeCodexHooksFile(raw); err == nil {
		declaration.inline = []codexInlineBlock{{events: events, unknown: unknown}}
		return declaration
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) == nil {
		inline := make([]codexInlineBlock, 0, len(blocks))
		for _, block := range blocks {
			events, unknown, err := decodeCodexHooksFile(block)
			if err != nil {
				declaration.problems = append(declaration.problems, fmt.Errorf("hooks is a list mixing paths and inline hooks, or holds an invalid inline block (%w); Codex ignores it", err))
				return declaration
			}
			inline = append(inline, codexInlineBlock{events: events, unknown: unknown})
		}
		if len(inline) > 0 {
			declaration.inline = inline
		}
		return declaration
	}
	declaration.problems = append(declaration.problems, errors.New("hooks must be a path, a list of paths, an inline hooks object, or a list of them; Codex ignores it"))
	return declaration
}

func (d *codexPluginHooks) addPath(root, path string) {
	relative, ok := strings.CutPrefix(path, "./")
	if !ok {
		d.problems = append(d.problems, fmt.Errorf("hooks path %q must start with ./; Codex ignores it", path))
		return
	}
	if _, cleaned, valid := pluginRef(root, relative); valid {
		d.paths = append(d.paths, cleaned)
		return
	}
	d.problems = append(d.problems, fmt.Errorf("hooks path %q escapes the plugin root; Codex ignores it", path))
}

// codexFeatureKill returns the cause when [features].hooks switches every
// hook off. configs run from the user config to the closest loaded project
// layer; the last that sets it wins.
func codexFeatureKill(configs []codexConfig) *Cause {
	for index := len(configs) - 1; index >= 0; index-- {
		config := configs[index]
		if !config.read || config.features == nil {
			continue
		}
		if *config.features {
			return nil
		}
		return &Cause{Setting: "features.hooks", Value: "false", Path: config.path}
	}
	return nil
}

func snakeCase(name string) string {
	var builder strings.Builder
	for index, r := range name {
		if unicode.IsUpper(r) {
			if index > 0 {
				builder.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		builder.WriteRune(r)
	}
	return builder.String()
}
