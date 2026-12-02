package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/est7/skills-switch-tui/internal/client"
)

// claudeSettings is the part of a Claude Code settings file that decides
// which hooks run. enabledPlugins values are Booleans; any other value,
// null included, makes the settings file malformed.
type claudeSettings struct {
	Hooks           hookEvents     `json:"hooks"`
	DisableAllHooks *bool          `json:"disableAllHooks"`
	EnabledPlugins  enabledPlugins `json:"enabledPlugins"`
}

type enabledPlugins map[string]bool

// UnmarshalJSON rejects a null entry, which encoding/json would otherwise
// decode as false and let override a lower layer's true.
func (e *enabledPlugins) UnmarshalJSON(data []byte) error {
	var raw map[string]*bool
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	plugins := make(enabledPlugins, len(raw))
	for name, enabled := range raw {
		if enabled == nil {
			return fmt.Errorf("enabledPlugins[%q] must be a Boolean, not null", name)
		}
		plugins[name] = *enabled
	}
	*e = plugins
	return nil
}

type claudeSettingsLayer struct {
	scope    Scope
	path     string
	settings claudeSettings
	read     bool
}

// claudeHooksFile is a Claude plugin hook file: the event map under a
// "hooks" key, and runtime modules whose events are only known when they
// load.
type claudeHooksFile struct {
	Hooks   hookEvents `json:"hooks"`
	Modules []string   `json:"modules"`
}

type claudeInstalledPlugins struct {
	Plugins map[string][]claudeInstall `json:"plugins"`
}

type claudeInstall struct {
	Scope       string `json:"scope"`
	ProjectPath string `json:"projectPath"`
	InstallPath string `json:"installPath"`
	Version     string `json:"version"`
}

// readClaude audits Claude Code: the user, project, and local settings
// layers, then every plugin installation that applies to this project.
// UserHooksTarget is the user settings file; the config dir is its parent.
func readClaude(a *audit, definition client.Definition) {
	userSettings, _, _ := a.options.Clients.UserHooks(a.options.UserHome, definition.ID)
	configDir := filepath.Dir(userSettings)
	layers := []claudeSettingsLayer{{scope: ScopeUser, path: userSettings}}
	if a.options.ProjectRoot != "" {
		projectDir := filepath.Join(a.options.ProjectRoot, ".claude")
		layers = append(layers,
			claudeSettingsLayer{scope: ScopeProject, path: filepath.Join(projectDir, "settings.json")},
			claudeSettingsLayer{scope: ScopeLocal, path: filepath.Join(projectDir, "settings.local.json")},
		)
	}
	for index := range layers {
		layer := &layers[index]
		layer.read = a.readJSON(definition.ID, "settings", layer.path, false, &layer.settings) == SourceRead
	}
	kill := claudeDisableAllHooks(layers)
	for _, layer := range layers {
		if !layer.read {
			continue
		}
		items := layer.settings.Hooks.items(Item{
			Client: definition.ID,
			Scope:  layer.scope,
			Source: ItemSource{Kind: "settings", Path: layer.path},
			Owner:  OwnerExternal,
			State:  StateEnabled,
		})
		a.add(applyKill(items, kill)...)
	}
	a.readClaudePlugins(definition.ID, configDir, layers, kill)
}

// claudeDisableAllHooks returns the cause that switches every hook off, from
// the most specific settings layer that sets disableAllHooks.
func claudeDisableAllHooks(layers []claudeSettingsLayer) *Cause {
	for index := len(layers) - 1; index >= 0; index-- {
		layer := layers[index]
		if !layer.read || layer.settings.DisableAllHooks == nil {
			continue
		}
		if !*layer.settings.DisableAllHooks {
			return nil
		}
		return &Cause{Setting: "disableAllHooks", Value: "true", Path: layer.path}
	}
	return nil
}

func applyKill(items []Item, kill *Cause) []Item {
	if kill == nil {
		return items
	}
	for index := range items {
		items[index].disable(*kill)
	}
	return items
}

// readClaudePlugins audits the installation of every plugin that applies to
// this project, which installed_plugins.json names, then reports every
// other cached version as a diagnostic.
func (a *audit) readClaudePlugins(clientID client.ID, configDir string, layers []claudeSettingsLayer, kill *Cause) {
	pluginsDir := filepath.Join(configDir, "plugins")
	var installed claudeInstalledPlugins
	if a.readJSON(clientID, "installed-plugins", filepath.Join(pluginsDir, "installed_plugins.json"), false, &installed) == SourceError {
		return
	}
	names := make([]string, 0, len(installed.Plugins))
	for name := range installed.Plugins {
		names = append(names, name)
	}
	sort.Strings(names)
	recorded := map[string]bool{}
	for _, name := range names {
		for _, install := range installed.Plugins[name] {
			recorded[canonical(install.InstallPath)] = true
			scope, applies := a.claudeInstallScope(install)
			if !applies {
				continue
			}
			a.readClaudePlugin(clientID, name, install, scope, layers, kill)
		}
	}
	a.claudeCacheOnly(clientID, filepath.Join(pluginsDir, "cache"), recorded)
}

// claudeInstallScope reports whether an installation record applies to this
// audit, and the settings layer whose enabledPlugins it answers to by
// default; project and local installs apply only to their own project.
func (a *audit) claudeInstallScope(install claudeInstall) (Scope, bool) {
	switch install.Scope {
	case "project", "local":
		if a.options.ProjectRoot == "" || install.ProjectPath == "" || canonical(install.ProjectPath) != canonical(a.options.ProjectRoot) {
			return "", false
		}
		return Scope(install.Scope), true
	default:
		return ScopeUser, true
	}
}

// readClaudePlugin reads a plugin's hooks: the optional default
// hooks/hooks.json merged with whatever the manifest's "hooks" declares.
func (a *audit) readClaudePlugin(clientID client.ID, name string, install claudeInstall, scope Scope, layers []claudeSettingsLayer, kill *Cause) {
	root := install.InstallPath
	base := Item{
		Client: clientID,
		Scope:  ScopePlugin,
		Owner:  OwnerNativePlugin,
		State:  StateEnabled,
		Source: ItemSource{Plugin: name, Version: install.Version},
	}
	defaultFile := filepath.Join(root, "hooks", "hooks.json")
	manifestPath := filepath.Join(root, ".claude-plugin", "plugin.json")
	var files []string
	var inline []hookEvents
	var problems []error
	raw, manifestRead := a.readManifest(clientID, manifestPath)
	if manifestRead {
		var refs []string
		refs, inline, problems = claudeManifestHooks(raw)
		for _, ref := range refs {
			path, _, valid := pluginRef(root, ref)
			if !valid {
				problems = append(problems, fmt.Errorf("hooks path %q escapes the plugin root", ref))
				continue
			}
			if !slices.Contains(files, path) {
				files = append(files, path)
			}
		}
	}
	// The default file loads whether or not the manifest names it; naming it
	// makes it required.
	namesDefault := slices.Contains(files, defaultFile)
	items := a.readClaudeHookFile(clientID, defaultFile, namesDefault, base)
	for _, path := range files {
		if path != defaultFile {
			items = append(items, a.readClaudeHookFile(clientID, path, true, base)...)
		}
	}
	if manifestRead {
		a.recordManifest(clientID, manifestPath, problems)
		inlineBase := base
		inlineBase.Source.Kind = "plugin-manifest"
		inlineBase.Source.Path = manifestPath
		for _, events := range inline {
			items = append(items, events.items(inlineBase)...)
		}
	}
	if cause := claudePluginDisabled(name, scope, layers); cause != nil {
		for index := range items {
			items[index].disable(*cause)
		}
	}
	a.add(applyKill(items, kill)...)
}

// readClaudeHookFile reads one plugin hook file. A file the manifest names
// is required; the default location is optional.
func (a *audit) readClaudeHookFile(clientID client.ID, path string, required bool, base Item) []Item {
	var declared claudeHooksFile
	if a.readJSON(clientID, "plugin-hooks", path, required, &declared) != SourceRead {
		return nil
	}
	base.Source.Kind = "plugin-hooks"
	base.Source.Path = path
	items := declared.Hooks.items(base)
	for _, module := range declared.Modules {
		item := base
		item.Event = EventUnknown
		item.Type = TypeModule
		item.Command = module
		items = append(items, item)
	}
	return items
}

// claudeManifestHooks decodes a Claude plugin manifest's "hooks": a file
// path, an inline event map (no "hooks" wrapper), or an array mixing both.
// It keeps every valid entry and reports each invalid one.
func claudeManifestHooks(raw json.RawMessage) ([]string, []hookEvents, []error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil, nil
	}
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		entries = []json.RawMessage{raw}
	}
	var refs []string
	var inline []hookEvents
	var problems []error
	for index, entry := range entries {
		var path string
		if json.Unmarshal(entry, &path) == nil {
			refs = append(refs, path)
			continue
		}
		var events hookEvents
		if err := json.Unmarshal(entry, &events); err != nil {
			problems = append(problems, fmt.Errorf("hooks[%d] must be a path or an event map: %w", index, err))
			continue
		}
		inline = append(inline, events)
	}
	return refs, inline, problems
}

// claudePluginDisabled returns why a plugin is off: the most specific
// settings layer that names it in enabledPlugins decides, and an installed
// plugin no layer names is off. Claude Code 2.1.332 lists such a plugin as
// disabled whatever its manifest defaultEnabled says.
func claudePluginDisabled(name string, scope Scope, layers []claudeSettingsLayer) *Cause {
	setting := fmt.Sprintf("enabledPlugins[%q]", name)
	for index := len(layers) - 1; index >= 0; index-- {
		layer := layers[index]
		if !layer.read {
			continue
		}
		enabled, ok := layer.settings.EnabledPlugins[name]
		if !ok {
			continue
		}
		if !enabled {
			return &Cause{Setting: setting, Value: "false", Path: layer.path}
		}
		return nil
	}
	path := ""
	for _, layer := range layers {
		if layer.scope == scope || (path == "" && layer.scope == ScopeUser) {
			path = layer.path
		}
	}
	return &Cause{Setting: setting, Value: "unset", Path: path}
}

// claudeCacheOnly reports every cached plugin version that no installation
// record points at; Claude Code does not load them. The cache is laid out
// as <marketplace>/<plugin>/<version>.
func (a *audit) claudeCacheOnly(clientID client.ID, cacheDir string, recorded map[string]bool) {
	versions, err := filepath.Glob(filepath.Join(cacheDir, "*", "*", "*"))
	if err != nil {
		return
	}
	sort.Strings(versions)
	for _, path := range versions {
		if info, statErr := os.Stat(path); statErr != nil || !info.IsDir() || recorded[canonical(path)] {
			continue
		}
		rel, _ := filepath.Rel(cacheDir, path)
		parts := strings.Split(filepath.ToSlash(rel), "/")
		name := parts[1] + "@" + parts[0]
		a.diagnose(clientID, "cache-only-version", path, fmt.Sprintf("plugin %s version %s is cached but not installed; Claude Code does not load it", name, parts[2]))
	}
}
