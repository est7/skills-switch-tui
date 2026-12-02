package hooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/est7/skills-switch-tui/internal/client"
)

// agyCustomizationDirs are the workspace customization roots Antigravity
// looks for in each directory from the working directory up to the
// repository root.
var agyCustomizationDirs = []string{".agents", ".agent", "_agents", "_agent"}

// agyManifests are the files that mark a directory as a native plugin, in
// the order Antigravity documents them.
var agyManifests = []string{"plugin.json", filepath.Join(".antigravity-plugin", "plugin.json"), filepath.Join(".gemini-plugin", "plugin.json")}

// agyConfig is the part of ~/.gemini/config/config.json that switches
// plugins, keyed by plugin directory name.
type agyConfig struct {
	Plugins map[string]struct {
		Enabled *bool `json:"enabled"`
	} `json:"plugins"`
}

type agyManifest struct {
	Version  json.RawMessage `json:"version"`
	Disabled *bool           `json:"disabled"`
}

// agyRegistry is a plugins.json: plugin directories to scan one level
// deep, and other plugins.json files to inherit entries from.
type agyRegistry struct {
	Inherits []agyRegistryEntry `json:"inherits"`
	Entries  []agyRegistryEntry `json:"entries"`
}

type agyRegistryEntry struct {
	Path        string   `json:"path"`
	IncludeOnly []string `json:"include_only"`
	Exclude     []string `json:"exclude"`
}

// agyFilter is one include_only/exclude pair; a plugin directory name must
// pass every filter on the way to it.
type agyFilter struct {
	includeOnly []*regexp.Regexp
	exclude     []*regexp.Regexp
}

func (f agyFilter) allows(name string) bool {
	if len(f.includeOnly) > 0 && !matchesAny(f.includeOnly, name) {
		return false
	}
	return !matchesAny(f.exclude, name)
}

func matchesAny(patterns []*regexp.Regexp, name string) bool {
	for _, pattern := range patterns {
		if pattern.MatchString(name) {
			return true
		}
	}
	return false
}

type agyReader struct {
	a           *audit
	id          client.ID
	configPath  string
	config      agyConfig
	configKnown bool
	seen        map[string]bool
	judgedSlots map[string]bool
}

// readAgy audits Antigravity: the user hooks.json, every plugin under the
// plugins directory or registered in plugins.json, and, with a project, the
// workspace customization roots from the project up to its repository root.
// UserHooksTarget is the plugins directory; ~/.gemini/config is its parent.
// Workspace items load only in a trusted workspace.
func readAgy(a *audit, definition client.Definition) {
	pluginsDir, _, _ := a.options.Clients.UserHooks(a.options.UserHome, definition.ID)
	configDir := filepath.Dir(pluginsDir)
	r := &agyReader{a: a, id: definition.ID, configPath: filepath.Join(configDir, "config.json"), seen: map[string]bool{}, judgedSlots: map[string]bool{}}
	r.configKnown = a.readJSON(r.id, "config", r.configPath, false, &r.config) != SourceError

	user := Item{Client: r.id, Scope: ScopeUser, Owner: OwnerExternal, State: StateEnabled, Source: ItemSource{Kind: "hooks"}}
	a.add(r.hookFile(filepath.Join(configDir, "hooks.json"), user)...)
	a.add(r.pluginsDir(pluginsDir, "")...)
	r.diagnoseLeftoverBackups(configDir, filepath.Dir(canonical(pluginsDir)))
	a.add(r.registry(filepath.Join(configDir, "plugins.json"), false, agyRegistryScope{base: a.options.UserHome}, nil, map[string]bool{})...)
	if a.options.ProjectRoot == "" {
		return
	}
	workspace := r.workspace()
	if len(workspace) > 0 {
		trustFile := filepath.Join(filepath.Dir(configDir), "antigravity-cli", "settings.json")
		workspace = r.gateWorkspace(workspace, trustFile)
	}
	a.add(workspace...)
}

// hookFile reads one named-hooks file into items copied from base. A named
// hook with "enabled": false disables its handlers.
func (r *agyReader) hookFile(path string, base Item) []Item {
	data, state := r.a.readFile(r.id, base.Source.Kind, path, false)
	if state != SourceRead {
		return nil
	}
	file, unknown, err := decodeAgyHookFile(data)
	if err != nil {
		r.a.source(r.id, base.Source.Kind, path, SourceError, fmt.Errorf("parse %s: %w", base.Source.Kind, err))
		return nil
	}
	r.a.source(r.id, base.Source.Kind, path, SourceRead, nil)
	for _, key := range unknown {
		r.a.diagnose(r.id, "unknown-event", path, fmt.Sprintf("Antigravity does not load hooks for event key %q", key))
	}
	var items []Item
	for _, name := range file.names {
		hookBase := base
		hookBase.Source.Path = path
		hookBase.Source.Hook = name
		hookItems := file.events[name].items(hookBase)
		for index := range hookItems {
			item := &hookItems[index]
			if managedCommand(item.Command, r.id) {
				item.Owner = OwnerManaged
			}
			if enabled := file.enabled[name]; enabled != nil && !*enabled {
				item.disable(Cause{Setting: strconv.Quote(name) + ".enabled", Value: "false", Path: path})
			}
		}
		items = append(items, hookItems...)
	}
	return items
}

// pluginsDir reads every plugin directory under root, symlinked ones
// included. Only a directory with a plugin manifest is a plugin. confine,
// when set, is the directory a plugin must resolve inside.
func (r *agyReader) pluginsDir(root, confine string) []Item {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		r.a.source(r.id, "plugins", root, SourceAbsent, nil)
		return nil
	}
	if err != nil {
		r.a.source(r.id, "plugins", root, SourceError, err)
		return nil
	}
	r.a.source(r.id, "plugins", root, SourceRead, nil)
	var items []Item
	for _, entry := range entries {
		name := entry.Name()
		entryPath := filepath.Join(root, name)
		if strings.HasPrefix(name, "."+managedPrefix) {
			if confine == "" && strings.HasPrefix(name, "."+managedPrefix+"disable-") {
				r.a.diagnose(r.id, "leftover-backup", entryPath, "retained backup from a previous hook bundle disable could not be removed; delete this directory manually")
			}
			continue
		}
		items = append(items, r.plugin(entryPath, confine)...)
		if confine == "" && strings.HasPrefix(name, managedPrefix) && !r.judgedSlots[entryPath] {
			r.judgedSlots[entryPath] = true
			r.a.auditAgyConflictSlot(r.id, entryPath, strings.TrimPrefix(name, managedPrefix))
		}
	}
	return items
}

func (r *agyReader) diagnoseLeftoverBackups(dirs ...string) {
	seenDirs := map[string]bool{}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		clean := canonical(dir)
		if seenDirs[clean] {
			continue
		}
		seenDirs[clean] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "."+managedPrefix+"disable-") {
				r.a.diagnose(r.id, "leftover-backup", filepath.Join(dir, entry.Name()), "retained backup from a previous hook bundle disable could not be removed; delete this directory manually")
			}
		}
	}
}

// plugin reads one plugin directory: its manifest and its root hooks.json.
// The config.json entry for the directory name decides whether it is on;
// without one, the manifest's "disabled" does.
func (r *agyReader) plugin(dir, confine string) []Item {
	info, err := os.Stat(dir)
	if err != nil {
		r.a.diagnose(r.id, "broken-plugin-link", dir, err.Error())
		return nil
	}
	if !info.IsDir() {
		return nil
	}
	resolved := canonical(dir)
	if confine != "" && !within(resolved, confine) {
		r.a.diagnose(r.id, "plugin-outside-workspace", dir, "Antigravity skips a workspace plugin that resolves outside the workspace")
		return nil
	}
	if r.seen[resolved] {
		return nil
	}
	r.seen[resolved] = true
	name := filepath.Base(dir)
	manifestPath, found := agyManifestPath(dir)
	if !found {
		if _, err := os.Stat(filepath.Join(dir, "hooks.json")); err == nil {
			r.a.diagnose(r.id, "plugin-without-manifest", dir, "Antigravity does not load a plugin directory without plugin.json")
		}
		return nil
	}
	var manifest agyManifest
	manifestKnown := r.a.readJSON(r.id, "plugin-manifest", manifestPath, true, &manifest) == SourceRead
	base := Item{
		Client: r.id,
		Scope:  ScopePlugin,
		Owner:  OwnerNativePlugin,
		State:  StateEnabled,
		Source: ItemSource{Kind: "plugin-hooks", Plugin: name, Version: jsonString(manifest.Version)},
	}
	isManagedPlugin := managedPluginDir(dir)
	if isManagedPlugin {
		base.Owner = OwnerManaged
	}
	items := r.hookFile(filepath.Join(dir, "hooks.json"), base)
	if confine == "" && r.a.options.ResourcesRoot != "" {
		if isManagedPlugin {
			r.judgedSlots[dir] = true
			r.a.markManagedAgyPlugin(r.id, dir, name, items)
		} else if strings.HasPrefix(name, managedPrefix) {
			bundleID := strings.TrimPrefix(name, managedPrefix)
			if knownBundle(r.a.options.ResourcesRoot, bundleID) || hasRunnerItems(items, r.id) {
				r.judgedSlots[dir] = true
				r.a.markManagedAgyPlugin(r.id, dir, name, items)
			}
		}
	}
	if entry, ok := r.config.Plugins[name]; ok && entry.Enabled != nil {
		if !*entry.Enabled {
			for index := range items {
				items[index].disable(Cause{Setting: fmt.Sprintf("plugins.%q.enabled", name), Value: "false", Path: r.configPath})
			}
		}
		return items
	}
	switch {
	case !r.configKnown || !manifestKnown:
		markAllUnknown(items)
	case manifest.Disabled != nil && *manifest.Disabled:
		for index := range items {
			items[index].disable(Cause{Setting: "disabled", Value: "true", Path: manifestPath})
		}
	}
	return items
}

func agyManifestPath(dir string) (string, bool) {
	for _, name := range agyManifests {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, true
		}
	}
	return "", false
}

func jsonString(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

// agyRegistryScope says how one plugins.json resolves its relative paths:
// against base, and, for a workspace file, only inside confine.
type agyRegistryScope struct {
	base    string
	confine string
}

// registry reads a plugins.json: each entry directory is scanned one level
// deep for plugins that pass the filters, and each inherited file adds its
// entries under its own filters. An inherited file must exist. inStack holds
// the files being read on the way here, so only a file that inherits itself
// is a cycle; one inherited twice with different filters is read twice.
func (r *agyReader) registry(path string, required bool, scope agyRegistryScope, filters []agyFilter, inStack map[string]bool) []Item {
	key := canonical(path)
	if inStack[key] {
		r.a.diagnose(r.id, "plugin-registry-cycle", path, "plugins.json inherits itself")
		return nil
	}
	inStack[key] = true
	defer delete(inStack, key)
	var registry agyRegistry
	if r.a.readJSON(r.id, "plugin-registry", path, required, &registry) != SourceRead {
		return nil
	}
	var items []Item
	for _, inherit := range registry.Inherits {
		filter, err := compileAgyFilter(inherit)
		if err != nil {
			r.a.source(r.id, "plugin-registry", path, SourceError, err)
			continue
		}
		inherited, ok := r.registryPath(inherit.Path, scope)
		if !ok {
			continue
		}
		items = append(items, r.registry(inherited, true, scope, append(slicesClone(filters), filter), inStack)...)
	}
	for _, entry := range registry.Entries {
		filter, err := compileAgyFilter(entry)
		if err != nil {
			r.a.source(r.id, "plugin-registry", path, SourceError, err)
			continue
		}
		dir, ok := r.registryPath(entry.Path, scope)
		if !ok {
			continue
		}
		children, err := os.ReadDir(dir)
		if err != nil {
			r.a.diagnose(r.id, "plugin-registry-entry-missing", dir, err.Error())
			continue
		}
		active := append(slicesClone(filters), filter)
		for _, child := range children {
			if allowsAll(active, child.Name()) {
				items = append(items, r.plugin(filepath.Join(dir, child.Name()), scope.confine)...)
			}
		}
	}
	return items
}

// registryPath resolves a plugins.json path: absolute, home-relative, or
// relative to the scope's base, which for a workspace file is the
// repository root (docs/json_configs.md "Workspace-Relative Paths"). A
// workspace path that resolves outside the workspace is skipped, as
// Antigravity skips it.
func (r *agyReader) registryPath(path string, scope agyRegistryScope) (string, bool) {
	var resolved string
	switch {
	case filepath.IsAbs(path):
		resolved = filepath.Clean(path)
	case path == "~" || strings.HasPrefix(path, "~/"):
		resolved = filepath.Join(r.a.options.UserHome, strings.TrimPrefix(path[1:], "/"))
	default:
		resolved = filepath.Join(scope.base, filepath.FromSlash(path))
	}
	if scope.confine != "" && !within(canonical(resolved), scope.confine) {
		r.a.diagnose(r.id, "plugin-registry-outside-workspace", resolved, "Antigravity skips a workspace plugins.json path outside the workspace")
		return "", false
	}
	return resolved, true
}

func compileAgyFilter(entry agyRegistryEntry) (agyFilter, error) {
	var filter agyFilter
	for _, group := range []struct {
		patterns []string
		target   *[]*regexp.Regexp
	}{{entry.IncludeOnly, &filter.includeOnly}, {entry.Exclude, &filter.exclude}} {
		for _, pattern := range group.patterns {
			compiled, err := regexp.Compile("^(?:" + pattern + ")$")
			if err != nil {
				return agyFilter{}, fmt.Errorf("pattern %q for %q: %w", pattern, entry.Path, err)
			}
			*group.target = append(*group.target, compiled)
		}
	}
	return filter, nil
}

func allowsAll(filters []agyFilter, name string) bool {
	for _, filter := range filters {
		if !filter.allows(name) {
			return false
		}
	}
	return true
}

func slicesClone(filters []agyFilter) []agyFilter {
	return append([]agyFilter(nil), filters...)
}

// workspace reads the customization roots in every directory from the
// project up to its repository root: hooks.json, plugins/, and plugins.json,
// whose entries must stay inside the repository.
func (r *agyReader) workspace() []Item {
	project := r.a.options.ProjectRoot
	stop := project
	if root, ok := gitCheckoutRoot(project); ok {
		stop = root
	}
	confine := canonical(stop)
	var items []Item
	for _, dir := range ancestors(project, stop) {
		for _, name := range agyCustomizationDirs {
			root := filepath.Join(dir, name)
			if info, err := os.Stat(root); err != nil || !info.IsDir() {
				continue
			}
			base := Item{Client: r.id, Scope: ScopeProject, Owner: OwnerExternal, State: StateEnabled, Source: ItemSource{Kind: "hooks"}}
			items = append(items, r.hookFile(filepath.Join(root, "hooks.json"), base)...)
			items = append(items, r.pluginsDir(filepath.Join(root, "plugins"), confine)...)
			scope := agyRegistryScope{base: stop, confine: confine}
			items = append(items, r.registry(filepath.Join(root, "plugins.json"), false, scope, nil, map[string]bool{})...)
		}
	}
	return items
}

// gateWorkspace gates workspace items unless an entry of trustedWorkspaces
// is the project or contains it; a linked worktree is trusted through its
// main checkout. An unreadable trust file leaves them unknown.
func (r *agyReader) gateWorkspace(items []Item, trustFile string) []Item {
	var settings struct {
		TrustedWorkspaces []string `json:"trustedWorkspaces"`
	}
	switch r.a.readJSON(r.id, "workspace-trust", trustFile, false, &settings) {
	case SourceError:
		return markAllUnknown(items)
	case SourceRead:
		candidates := []string{canonical(r.a.options.ProjectRoot)}
		if checkout, ok := gitCheckoutRoot(r.a.options.ProjectRoot); ok {
			candidates = append(candidates, canonical(mainRepoRoot(checkout)))
		}
		for _, trusted := range settings.TrustedWorkspaces {
			root := canonical(trusted)
			for _, candidate := range candidates {
				if candidate == root || within(candidate, root) {
					return items
				}
			}
		}
	}
	return gateAll(items, Cause{Setting: "trustedWorkspaces", Value: "unset", Path: trustFile})
}
