package plugin

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// ManifestVersion is the only supported plugin manifest schema version.
	ManifestVersion = 1
	// ManifestExt is the required filename suffix for plugin manifests under
	// <resourcesRoot>/plugins/.
	ManifestExt = ".yaml"
)

// ResourceKind identifies one managed resource family composable inside a Plugin.
type ResourceKind string

const (
	KindSkill       ResourceKind = "skill"
	KindMCP         ResourceKind = "mcp"
	KindHookBundle  ResourceKind = "hook-bundle"
	KindHook        ResourceKind = "hook"
	KindCommand     ResourceKind = "command"
	KindAgent       ResourceKind = "agent"
	KindOutputStyle ResourceKind = "output-style"
)

// Scope names the projection scope for a resource reference.
type Scope string

const (
	ScopeProject Scope = "project"
	ScopeGlobal  Scope = "global"
)

// idPattern matches plugin and hook-bundle slug identifiers: lowercase ASCII
// starting with a letter or digit, no path separators or dot segments.
var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ScopedSkill references one catalog Skill at an explicit projection scope.
type ScopedSkill struct {
	ID    string `json:"id"`
	Scope Scope  `json:"scope"`
}

// ScopedMCP references one catalog MCP server at an explicit projection scope.
type ScopedMCP struct {
	Server string `json:"server"`
	Scope  Scope  `json:"scope"`
}

// ScopedResource references one dual-scope file resource (command or agent) at
// an explicit projection scope.
type ScopedResource struct {
	ID    string `json:"id"`
	Scope Scope  `json:"scope"`
}

// Member is a normalized resource reference inside a Plugin manifest.
type Member struct {
	Kind  ResourceKind `json:"kind"`
	ID    string       `json:"id"`
	Scope Scope        `json:"scope"`
}

// Key returns the canonical "<kind>:<id>" identifier for deduplication and
// shared-resource reporting.
func (m Member) Key() string {
	return string(m.Kind) + ":" + m.ID
}

// Plugin is one validated composite plugin manifest loaded from
// <resourcesRoot>/plugins/<id>.yaml.
type Plugin struct {
	Version      int
	ID           string
	Description  string
	Path         string
	Skills       []ScopedSkill
	MCP          []ScopedMCP
	HookBundles  []string
	Hooks        []string
	Commands     []ScopedResource
	Agents       []ScopedResource
	OutputStyles []string
	// Members lists every declared resource in deterministic section order.
	Members []Member
}

// NeedsProjectRoot reports whether p contains at least one project-scoped
// resource reference.
func (p Plugin) NeedsProjectRoot() bool {
	for _, member := range p.Members {
		if member.Scope == ScopeProject {
			return true
		}
	}
	return false
}

// NeedsUserHome reports whether p contains at least one user-global resource
// reference.
func (p Plugin) NeedsUserHome() bool {
	for _, member := range p.Members {
		if member.Scope == ScopeGlobal {
			return true
		}
	}
	return false
}

// HasHookBundles reports whether p references any managed hook bundle.
func (p Plugin) HasHookBundles() bool {
	return len(p.HookBundles) > 0
}

// ResourceCount returns the total number of resource members declared by p.
func (p Plugin) ResourceCount() int {
	return len(p.Members)
}

type pluginManifest struct {
	Version     int               `yaml:"version"`
	ID          string            `yaml:"id"`
	Description string            `yaml:"description"`
	Resources   resourcesManifest `yaml:"resources"`
}

type resourcesManifest struct {
	Skills       []scopedIDManifest  `yaml:"skills"`
	MCP          []scopedMCPManifest `yaml:"mcp"`
	HookBundles  []string            `yaml:"hookBundles"`
	Hooks        []string            `yaml:"hooks"`
	Commands     []scopedIDManifest  `yaml:"commands"`
	Agents       []scopedIDManifest  `yaml:"agents"`
	OutputStyles []string            `yaml:"outputStyles"`
}

type scopedIDManifest struct {
	ID    string `yaml:"id"`
	Scope Scope  `yaml:"scope"`
}

type scopedMCPManifest struct {
	Server string `yaml:"server"`
	Scope  Scope  `yaml:"scope"`
}

// LoadAll loads and validates every plugin manifest under pluginsRoot in ID
// order. A missing pluginsRoot is an empty catalog. Dot-prefixed entries (such
// as .gitkeep) are ignored; any other entry must be a valid confined .yaml
// manifest, and any invalid entry fails the whole load.
func LoadAll(pluginsRoot string) ([]Plugin, error) {
	canonicalRoot, exists, err := resolvePluginsRoot(pluginsRoot)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}
	entries, err := os.ReadDir(canonicalRoot)
	if err != nil {
		return nil, fmt.Errorf("read plugins directory %s: %w", pluginsRoot, err)
	}
	var plugins []Plugin
	var problems []error
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !strings.HasSuffix(name, ManifestExt) {
			problems = append(problems, fmt.Errorf("plugin entry %q must be a %s file", name, ManifestExt))
			continue
		}
		id := strings.TrimSuffix(name, ManifestExt)
		loaded, loadErr := loadPluginFile(canonicalRoot, id, name)
		if loadErr != nil {
			problems = append(problems, loadErr)
			continue
		}
		plugins = append(plugins, loaded)
	}
	if err := errors.Join(problems...); err != nil {
		return nil, err
	}
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].ID < plugins[j].ID })
	return plugins, nil
}

// Load loads and validates the single plugin manifest <pluginsRoot>/<id>.yaml.
func Load(pluginsRoot, id string) (Plugin, error) {
	if !idPattern.MatchString(id) {
		return Plugin{}, fmt.Errorf("plugin id %q must match %s", id, idPattern)
	}
	canonicalRoot, exists, err := resolvePluginsRoot(pluginsRoot)
	if err != nil {
		return Plugin{}, err
	}
	if !exists {
		return Plugin{}, fmt.Errorf("plugin %s: %w", id, os.ErrNotExist)
	}
	return loadPluginFile(canonicalRoot, id, id+ManifestExt)
}

func resolvePluginsRoot(pluginsRoot string) (string, bool, error) {
	if strings.TrimSpace(pluginsRoot) == "" {
		return "", false, errors.New("plugins root is required")
	}
	absRoot, err := filepath.Abs(pluginsRoot)
	if err != nil {
		return "", false, fmt.Errorf("resolve plugins root %s: %w", pluginsRoot, err)
	}
	info, err := os.Stat(absRoot)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("inspect plugins root %s: %w", pluginsRoot, err)
	}
	if !info.IsDir() {
		return "", false, fmt.Errorf("plugins root %s is not a directory", pluginsRoot)
	}
	resolved, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", false, fmt.Errorf("resolve plugins root %s: %w", pluginsRoot, err)
	}
	return filepath.Clean(resolved), true, nil
}

func loadPluginFile(canonicalRoot, id, filename string) (Plugin, error) {
	if !idPattern.MatchString(id) {
		return Plugin{}, fmt.Errorf("plugin id %q must match %s", id, idPattern)
	}
	rawPath := filepath.Join(canonicalRoot, filename)
	resolved, err := confineRegularFile(canonicalRoot, rawPath)
	if err != nil {
		return Plugin{}, fmt.Errorf("plugin %s: %w", id, err)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return Plugin{}, fmt.Errorf("plugin %s: read manifest: %w", id, err)
	}
	manifest, err := decodeManifest(data)
	if err != nil {
		return Plugin{}, fmt.Errorf("plugin %s: %w", id, err)
	}
	parsed, err := buildPlugin(id, resolved, manifest)
	if err != nil {
		return Plugin{}, fmt.Errorf("plugin %s: %w", id, err)
	}
	return parsed, nil
}

func confineRegularFile(canonicalRoot, path string) (string, error) {
	lstatInfo, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if lstatInfo.Mode()&os.ModeSymlink != 0 {
		resolved, evalErr := filepath.EvalSymlinks(path)
		if evalErr != nil {
			return "", evalErr
		}
		if !withinDir(resolved, canonicalRoot) {
			return "", fmt.Errorf("manifest symlink %q escapes plugins directory", filepath.Base(path))
		}
		info, statErr := os.Stat(resolved)
		if statErr != nil {
			return "", statErr
		}
		if !info.Mode().IsRegular() {
			return "", errors.New("manifest must be a regular file")
		}
		return filepath.Clean(resolved), nil
	}
	if !lstatInfo.Mode().IsRegular() {
		return "", errors.New("manifest must be a regular file")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if !withinDir(resolved, canonicalRoot) {
		return "", fmt.Errorf("manifest %q leaves plugins directory", filepath.Base(path))
	}
	return filepath.Clean(resolved), nil
}

func withinDir(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func decodeManifest(data []byte) (pluginManifest, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var manifest pluginManifest
	if err := decoder.Decode(&manifest); err != nil {
		return pluginManifest{}, fmt.Errorf("decode manifest: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return pluginManifest{}, errors.New("decode manifest: multiple YAML documents")
	}
	return manifest, nil
}

func buildPlugin(expectedID, path string, manifest pluginManifest) (Plugin, error) {
	if manifest.Version != ManifestVersion {
		return Plugin{}, fmt.Errorf("manifest version must be %d, not %d", ManifestVersion, manifest.Version)
	}
	if manifest.ID != expectedID {
		return Plugin{}, fmt.Errorf("manifest id %q must equal filename stem %q", manifest.ID, expectedID)
	}

	seen := make(map[string]struct{})
	addMember := func(kind ResourceKind, id string, scope Scope) (Member, error) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || trimmed != id {
			return Member{}, fmt.Errorf("%s id %q must be non-empty without surrounding whitespace", kind, id)
		}
		member := Member{Kind: kind, ID: id, Scope: scope}
		key := member.Key()
		if _, dup := seen[key]; dup {
			return Member{}, fmt.Errorf("duplicate %s reference %q", kind, id)
		}
		seen[key] = struct{}{}
		return member, nil
	}

	result := Plugin{
		Version:     manifest.Version,
		ID:          manifest.ID,
		Description: strings.TrimSpace(manifest.Description),
		Path:        path,
	}

	for index, item := range manifest.Resources.Skills {
		if err := validateExplicitScope(KindSkill, item.ID, item.Scope); err != nil {
			return Plugin{}, fmt.Errorf("resources.skills[%d]: %w", index, err)
		}
		member, err := addMember(KindSkill, item.ID, item.Scope)
		if err != nil {
			return Plugin{}, fmt.Errorf("resources.skills[%d]: %w", index, err)
		}
		result.Skills = append(result.Skills, ScopedSkill{ID: item.ID, Scope: item.Scope})
		result.Members = append(result.Members, member)
	}

	for index, item := range manifest.Resources.MCP {
		if err := validateExplicitScope(KindMCP, item.Server, item.Scope); err != nil {
			return Plugin{}, fmt.Errorf("resources.mcp[%d]: %w", index, err)
		}
		member, err := addMember(KindMCP, item.Server, item.Scope)
		if err != nil {
			return Plugin{}, fmt.Errorf("resources.mcp[%d]: %w", index, err)
		}
		result.MCP = append(result.MCP, ScopedMCP{Server: item.Server, Scope: item.Scope})
		result.Members = append(result.Members, member)
	}

	for index, id := range manifest.Resources.HookBundles {
		if !idPattern.MatchString(id) {
			return Plugin{}, fmt.Errorf("resources.hookBundles[%d]: hook bundle id %q must match %s", index, id, idPattern)
		}
		member, err := addMember(KindHookBundle, id, ScopeGlobal)
		if err != nil {
			return Plugin{}, fmt.Errorf("resources.hookBundles[%d]: %w", index, err)
		}
		result.HookBundles = append(result.HookBundles, id)
		result.Members = append(result.Members, member)
	}

	for index, id := range manifest.Resources.Hooks {
		member, err := addMember(KindHook, id, ScopeProject)
		if err != nil {
			return Plugin{}, fmt.Errorf("resources.hooks[%d]: %w", index, err)
		}
		result.Hooks = append(result.Hooks, id)
		result.Members = append(result.Members, member)
	}

	for index, item := range manifest.Resources.Commands {
		if err := validateExplicitScope(KindCommand, item.ID, item.Scope); err != nil {
			return Plugin{}, fmt.Errorf("resources.commands[%d]: %w", index, err)
		}
		member, err := addMember(KindCommand, item.ID, item.Scope)
		if err != nil {
			return Plugin{}, fmt.Errorf("resources.commands[%d]: %w", index, err)
		}
		result.Commands = append(result.Commands, ScopedResource{ID: item.ID, Scope: item.Scope})
		result.Members = append(result.Members, member)
	}

	for index, item := range manifest.Resources.Agents {
		if err := validateExplicitScope(KindAgent, item.ID, item.Scope); err != nil {
			return Plugin{}, fmt.Errorf("resources.agents[%d]: %w", index, err)
		}
		member, err := addMember(KindAgent, item.ID, item.Scope)
		if err != nil {
			return Plugin{}, fmt.Errorf("resources.agents[%d]: %w", index, err)
		}
		result.Agents = append(result.Agents, ScopedResource{ID: item.ID, Scope: item.Scope})
		result.Members = append(result.Members, member)
	}

	for index, id := range manifest.Resources.OutputStyles {
		member, err := addMember(KindOutputStyle, id, ScopeGlobal)
		if err != nil {
			return Plugin{}, fmt.Errorf("resources.outputStyles[%d]: %w", index, err)
		}
		result.OutputStyles = append(result.OutputStyles, id)
		result.Members = append(result.Members, member)
	}

	if len(result.Members) == 0 {
		return Plugin{}, errors.New("manifest declares no resources")
	}
	return result, nil
}

func validateExplicitScope(kind ResourceKind, id string, scope Scope) error {
	switch scope {
	case ScopeProject, ScopeGlobal:
		return nil
	case "":
		return fmt.Errorf("%s %q requires explicit scope (project or global)", kind, id)
	default:
		return fmt.Errorf("%s %q has invalid scope %q: expected project or global", kind, id, scope)
	}
}
