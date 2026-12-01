package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
	"github.com/est7/skills-switch-tui/internal/client"
)

// codexConfig is the part of a Codex config.toml that declares or switches
// hooks.
type codexConfig struct {
	path     string
	read     bool
	features *bool
	hooks    map[string][]hookGroup
	state    map[string]codexHookState
	plugins  map[string]codexPluginState
}

type codexHookState struct {
	TrustedHash string `json:"trusted_hash"`
	Enabled     *bool  `json:"enabled"`
}

type codexPluginState struct {
	Enabled *bool `json:"enabled"`
}

// readCodex audits Codex: the user and project hooks.json files, inline
// config.toml hooks, and installed plugins. UserHooksTarget is the user
// hooks.json; CODEX_HOME is its parent. Approvals and enabled flags live in
// the user config's [hooks.state].
func readCodex(a *audit, definition client.Definition) {
	userHooks, _, _ := a.options.Clients.UserHooks(a.options.UserHome, definition.ID)
	codexHome := filepath.Dir(userHooks)
	user := a.readCodexConfig(definition.ID, filepath.Join(codexHome, "config.toml"))
	project := codexConfig{}
	var items []Item
	items = append(items, a.readCodexHooksFile(definition.ID, ScopeUser, userHooks)...)
	items = append(items, codexInlineItems(definition.ID, ScopeUser, user)...)
	if a.options.ProjectRoot != "" {
		projectDir := filepath.Join(a.options.ProjectRoot, ".codex")
		items = append(items, a.readCodexHooksFile(definition.ID, ScopeProject, filepath.Join(projectDir, "hooks.json"))...)
		project = a.readCodexConfig(definition.ID, filepath.Join(projectDir, "config.toml"))
		items = append(items, codexInlineItems(definition.ID, ScopeProject, project)...)
	}
	items = append(items, a.readCodexPlugins(definition.ID, codexHome, user)...)
	kill := codexFeatureKill(user, project)
	for index := range items {
		item := &items[index]
		codexResolve(item, user)
		if kill != nil {
			item.disable(*kill)
		}
	}
	a.add(items...)
}

func (a *audit) readCodexHooksFile(clientID client.ID, scope Scope, path string) []Item {
	var declared hooksFile
	if !a.readJSON(clientID, "hooks", path, &declared) {
		return nil
	}
	items := declared.items(Item{
		Client: clientID,
		Scope:  scope,
		Source: ItemSource{Kind: "hooks", Path: path},
		Owner:  OwnerExternal,
		State:  StateEnabled,
	})
	for index := range items {
		items[index].Trust = &Trust{Key: codexTrustKey(filepath.Clean(path), items[index])}
	}
	return items
}

// readCodexConfig reads an optional config.toml. When it cannot be read or
// parsed, the returned config is not marked read, so nothing it would have
// decided is reported as known.
func (a *audit) readCodexConfig(clientID client.ID, path string) codexConfig {
	config := codexConfig{path: path}
	data, ok := a.readFile(clientID, "config", path)
	if !ok {
		return config
	}
	var raw struct {
		Features map[string]any            `toml:"features"`
		Hooks    map[string]any            `toml:"hooks"`
		Plugins  map[string]map[string]any `toml:"plugins"`
	}
	if _, err := toml.Decode(string(data), &raw); err != nil {
		a.source(clientID, "config", path, SourceError, fmt.Errorf("parse config: %w", err))
		return config
	}
	if err := config.decode(raw.Features, raw.Hooks, raw.Plugins); err != nil {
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
	state := hooks["state"]
	if err := remarshal(state, &c.state); err != nil {
		return fmt.Errorf("hooks.state: %w", err)
	}
	inline := make(map[string]any, len(hooks))
	for event, groups := range hooks {
		if event != "state" {
			inline[event] = groups
		}
	}
	if err := remarshal(inline, &c.hooks); err != nil {
		return fmt.Errorf("hooks: %w", err)
	}
	if err := remarshal(plugins, &c.plugins); err != nil {
		return fmt.Errorf("plugins: %w", err)
	}
	return nil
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

func codexInlineItems(clientID client.ID, scope Scope, config codexConfig) []Item {
	if !config.read {
		return nil
	}
	items := hooksFile{Hooks: config.hooks}.items(Item{
		Client: clientID,
		Scope:  scope,
		Source: ItemSource{Kind: "config", Path: config.path},
		Owner:  OwnerExternal,
		State:  StateEnabled,
	})
	for index := range items {
		items[index].Trust = &Trust{Key: codexTrustKey(filepath.Clean(config.path), items[index])}
	}
	return items
}

// readCodexPlugins audits every plugin the user config lists under
// [plugins], from its cached checkout under plugins/cache.
func (a *audit) readCodexPlugins(clientID client.ID, codexHome string, user codexConfig) []Item {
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
		root, ok := a.codexPluginRoot(clientID, codexHome, name)
		if !ok {
			continue
		}
		pluginItems := a.readCodexPlugin(clientID, name, root)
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

// codexPluginRoot finds the one cached version of a configured plugin. A
// `latest` link names it when several versions are cached.
func (a *audit) codexPluginRoot(clientID client.ID, codexHome, name string) (string, bool) {
	plugin, marketplace, ok := strings.Cut(name, "@")
	if !ok {
		a.diagnose(clientID, "invalid-plugin-name", "", fmt.Sprintf("plugin %q is not <plugin>@<marketplace>", name))
		return "", false
	}
	dir := filepath.Join(codexHome, "plugins", "cache", marketplace, plugin)
	entries, err := os.ReadDir(dir)
	if err != nil {
		a.diagnose(clientID, "plugin-missing", dir, fmt.Sprintf("plugin %s is configured but not cached", name))
		return "", false
	}
	var versions []string
	for _, entry := range entries {
		// A `latest` link is not a DirEntry directory, so it never counts as
		// a version of its own.
		if entry.IsDir() {
			versions = append(versions, filepath.Join(dir, entry.Name()))
		}
	}
	if len(versions) == 1 {
		return versions[0], true
	}
	latest := canonical(filepath.Join(dir, "latest"))
	for _, version := range versions {
		if canonical(version) == latest {
			return version, true
		}
	}
	a.diagnose(clientID, "ambiguous-plugin-version", dir, fmt.Sprintf("plugin %s has %d cached versions and no latest link naming one", name, len(versions)))
	return "", false
}

// readCodexPlugin reads a plugin's hooks: the manifest's hook files or
// inline hooks when it declares them, else hooks/hooks.json. Trust keys for
// file hooks are the plugin ID and the file's path inside the plugin.
func (a *audit) readCodexPlugin(clientID client.ID, name, root string) []Item {
	manifestPath := filepath.Join(root, ".codex-plugin", "plugin.json")
	refs, inline := a.readPluginManifest(clientID, manifestPath)
	version := filepath.Base(root)
	base := Item{
		Client: clientID,
		Scope:  ScopePlugin,
		Owner:  OwnerNativePlugin,
		State:  StateEnabled,
		Source: ItemSource{Plugin: name, Version: version},
	}
	if inline != nil {
		inlineBase := base
		inlineBase.Source.Kind = "plugin-manifest"
		inlineBase.Source.Path = manifestPath
		items := inline.items(inlineBase)
		for index := range items {
			items[index].Trust = &Trust{Status: TrustUnknown}
		}
		return items
	}
	if len(refs) == 0 {
		refs = []string{"hooks/hooks.json"}
	}
	var items []Item
	for _, ref := range refs {
		relative := filepath.ToSlash(filepath.Clean(filepath.FromSlash(ref)))
		path := filepath.Join(root, filepath.FromSlash(relative))
		var declared hooksFile
		if !a.readJSON(clientID, "plugin-hooks", path, &declared) {
			continue
		}
		fileBase := base
		fileBase.Source.Kind = "plugin-hooks"
		fileBase.Source.Path = path
		fileItems := declared.items(fileBase)
		for index := range fileItems {
			fileItems[index].Trust = &Trust{Key: codexTrustKey(name+":"+relative, fileItems[index])}
		}
		items = append(items, fileItems...)
	}
	return items
}

// codexTrustKey is the [hooks.state] key Codex approves a handler under.
func codexTrustKey(prefix string, item Item) string {
	return fmt.Sprintf("%s:%s:%d:%d", prefix, snakeCase(item.Event), item.Position.Group, item.Position.Handler)
}

// codexResolve applies the user config's [hooks.state] entry for the item:
// its enabled flag, and whether it was ever approved. Telling an approved
// hook from one modified since needs Codex's hash and is not decided here.
func codexResolve(item *Item, user codexConfig) {
	if item.Trust == nil {
		return
	}
	if !user.read {
		item.Trust.Status = TrustUnknown
		item.markUnknown()
		return
	}
	if item.Trust.Key == "" {
		return
	}
	state, ok := user.state[item.Trust.Key]
	if !ok {
		item.Trust.Status = TrustUntrusted
		return
	}
	item.Trust.Status = TrustUnknown
	if state.Enabled != nil && !*state.Enabled {
		item.disable(Cause{Setting: fmt.Sprintf("hooks.state.%q.enabled", item.Trust.Key), Value: "false", Path: user.path})
	}
}

// codexFeatureKill returns the cause when [features].hooks switches every
// hook off; a project config that sets it overrides the user config.
func codexFeatureKill(user, project codexConfig) *Cause {
	for _, config := range []codexConfig{project, user} {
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
