package hooks

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/est7/skills-switch-tui/internal/client"
)

// claudeSettings is the part of a Claude Code settings file that decides
// which hooks run.
type claudeSettings struct {
	Hooks           map[string][]hookGroup `json:"hooks"`
	DisableAllHooks *bool                  `json:"disableAllHooks"`
	EnabledPlugins  map[string]any         `json:"enabledPlugins"`
}

type claudeSettingsLayer struct {
	scope    Scope
	path     string
	settings claudeSettings
	read     bool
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
		layer.read = a.readJSON(definition.ID, "settings", layer.path, &layer.settings)
	}
	kill := claudeDisableAllHooks(layers)
	for _, layer := range layers {
		if !layer.read {
			continue
		}
		items := hooksFile{Hooks: layer.settings.Hooks}.items(Item{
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

// readClaudePlugins audits the active installation of every plugin that
// applies to this project. installed_plugins.json names the active version;
// other cached versions are reported as diagnostics, not items.
func (a *audit) readClaudePlugins(clientID client.ID, configDir string, layers []claudeSettingsLayer, kill *Cause) {
	pluginsDir := filepath.Join(configDir, "plugins")
	var installed claudeInstalledPlugins
	if !a.readJSON(clientID, "installed-plugins", filepath.Join(pluginsDir, "installed_plugins.json"), &installed) {
		return
	}
	names := make([]string, 0, len(installed.Plugins))
	for name := range installed.Plugins {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		active := map[string]bool{}
		for _, install := range installed.Plugins[name] {
			scope, applies := a.claudeInstallScope(install)
			if !applies {
				continue
			}
			active[canonical(install.InstallPath)] = true
			a.readClaudePlugin(clientID, name, install, scope, layers, kill)
		}
		a.claudeCacheOnly(clientID, pluginsDir, name, active)
	}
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

func (a *audit) readClaudePlugin(clientID client.ID, name string, install claudeInstall, scope Scope, layers []claudeSettingsLayer, kill *Cause) {
	root := install.InstallPath
	manifestPath := filepath.Join(root, ".claude-plugin", "plugin.json")
	refs, inline := a.readPluginManifest(clientID, manifestPath)
	files := []string{filepath.Join(root, "hooks", "hooks.json")}
	for _, ref := range refs {
		files = appendUnique(files, filepath.Join(root, filepath.FromSlash(ref)))
	}
	base := Item{
		Client: clientID,
		Scope:  ScopePlugin,
		Owner:  OwnerNativePlugin,
		State:  StateEnabled,
		Source: ItemSource{Plugin: name, Version: install.Version},
	}
	var items []Item
	for _, file := range files {
		var declared hooksFile
		if !a.readJSON(clientID, "plugin-hooks", file, &declared) {
			continue
		}
		fileBase := base
		fileBase.Source.Kind = "plugin-hooks"
		fileBase.Source.Path = file
		items = append(items, declared.items(fileBase)...)
	}
	if inline != nil {
		inlineBase := base
		inlineBase.Source.Kind = "plugin-manifest"
		inlineBase.Source.Path = manifestPath
		items = append(items, inline.items(inlineBase)...)
	}
	if cause := claudePluginDisabled(name, scope, layers); cause != nil {
		for index := range items {
			items[index].disable(*cause)
		}
	}
	a.add(applyKill(items, kill)...)
}

// claudePluginDisabled returns why a plugin is off: the most specific
// settings layer that names it in enabledPlugins decides, and an installed
// plugin no layer names is off.
func claudePluginDisabled(name string, scope Scope, layers []claudeSettingsLayer) *Cause {
	setting := fmt.Sprintf("enabledPlugins[%q]", name)
	for index := len(layers) - 1; index >= 0; index-- {
		layer := layers[index]
		if !layer.read {
			continue
		}
		value, ok := layer.settings.EnabledPlugins[name]
		if !ok {
			continue
		}
		if enabled, isBool := value.(bool); isBool && !enabled {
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

// claudeCacheOnly reports cached versions of a plugin that no applying
// installation points at; Claude Code does not load them.
func (a *audit) claudeCacheOnly(clientID client.ID, pluginsDir, name string, active map[string]bool) {
	plugin, marketplace, ok := strings.Cut(name, "@")
	if !ok {
		return
	}
	cacheDir := filepath.Join(pluginsDir, "cache", marketplace, plugin)
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(cacheDir, entry.Name())
		if active[canonical(path)] {
			continue
		}
		a.diagnose(clientID, "cache-only-version", path, fmt.Sprintf("plugin %s version %s is cached but not installed; Claude Code does not load it", name, entry.Name()))
	}
}

func appendUnique(paths []string, path string) []string {
	for _, existing := range paths {
		if filepath.Clean(existing) == filepath.Clean(path) {
			return paths
		}
	}
	return append(paths, path)
}
