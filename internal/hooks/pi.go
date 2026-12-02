package hooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/est7/skills-switch-tui/internal/client"
)

// piSettings is the part of a Pi settings.json that decides which
// extensions load.
type piSettings struct {
	Packages            []piPackageEntry `json:"packages"`
	Extensions          []string         `json:"extensions"`
	DefaultProjectTrust string           `json:"defaultProjectTrust"`
}

// piPackageEntry is one `packages` entry: a source string, or an object
// that narrows what loads from the source.
type piPackageEntry struct {
	Source     string
	Extensions *[]string
	Autoload   *bool
	object     bool
}

func (p *piPackageEntry) UnmarshalJSON(data []byte) error {
	if json.Unmarshal(data, &p.Source) == nil {
		return nil
	}
	var entry struct {
		Source     string    `json:"source"`
		Extensions *[]string `json:"extensions"`
		Autoload   *bool     `json:"autoload"`
	}
	if err := json.Unmarshal(data, &entry); err != nil {
		return fmt.Errorf("package entry must be a source string or an object with a source: %w", err)
	}
	if entry.Source == "" {
		return errors.New("package entry object has no source")
	}
	*p = piPackageEntry{Source: entry.Source, Extensions: entry.Extensions, Autoload: entry.Autoload, object: true}
	return nil
}

// piLayer is one settings scope: the user agent directory or the
// project's .pi directory, which also roots its relative paths.
type piLayer struct {
	scope    Scope
	baseDir  string
	extDir   string
	path     string
	settings piSettings
	present  bool
	known    bool
}

// piPackage is a deduplicated `packages` entry with the layer and index
// that declared it, and, for an autoload:false project entry, the user
// source it narrows.
type piPackage struct {
	entry piPackageEntry
	layer *piLayer
	index int
	delta *piPackage
}

// piResource is one extension path Pi resolved, with whether it loads
// and, when it does not, the filter that switched it off.
type piResource struct {
	path    string
	scope   Scope
	rank    int
	item    Item
	enabled bool
	cause   *Cause
}

type piReader struct {
	a        *audit
	id       client.ID
	agentDir string
	user     piLayer
	project  piLayer
	recorded map[string]bool
	judged   map[string]bool
}

// readPi audits Pi's extensions statically, never loading one: configured
// packages, settings `extensions` entries, and the auto-discovered user
// and project extension directories, each with the settings filters that
// switch it off. UserHooksTarget is the user extensions directory; the
// agent directory is its parent. Project settings and resources load only
// in a trusted project, so in an untrusted one the user extensions are
// resolved without them and the project's own are reported gated.
func readPi(a *audit, definition client.Definition) {
	extensionsDir, _, _ := a.options.Clients.UserHooks(a.options.UserHome, definition.ID)
	r := &piReader{a: a, id: definition.ID, agentDir: filepath.Dir(extensionsDir), recorded: map[string]bool{}, judged: map[string]bool{}}
	r.user = r.readLayer(ScopeUser, r.agentDir, extensionsDir)
	if a.options.ProjectRoot == "" {
		a.add(r.items(r.resolve(false))...)
		return
	}
	projectDir := filepath.Join(a.options.ProjectRoot, ".pi")
	r.project = r.readLayer(ScopeProject, projectDir, filepath.Join(projectDir, "extensions"))
	withProject := r.resolve(true)
	var projectItems []Item
	for _, resource := range withProject {
		if resource.scope == ScopeProject {
			projectItems = append(projectItems, r.item(resource))
		}
	}
	if len(projectItems) == 0 && !r.project.present {
		a.add(r.items(withProject)...)
		return
	}
	trusted, cause, known := r.projectTrust()
	switch {
	case !known:
		a.add(markAllUnknown(r.items(withProject))...)
	case trusted:
		a.add(r.items(withProject)...)
	default:
		a.add(r.items(r.resolve(false))...)
		a.add(gateAll(projectItems, cause)...)
	}
}

// readLayer reads one settings scope. baseDir roots its settings, packages,
// and relative paths; extDir is the directory it auto-discovers extensions
// in, which for the user scope is the registry's UserHooksTarget.
func (r *piReader) readLayer(scope Scope, baseDir, extDir string) piLayer {
	layer := piLayer{scope: scope, baseDir: baseDir, extDir: extDir, path: filepath.Join(baseDir, "settings.json")}
	state := r.a.readJSON(r.id, "settings", layer.path, false, &layer.settings)
	layer.present = state != SourceAbsent
	layer.known = state != SourceError
	return layer
}

// record records a source once, although an untrusted project resolves the
// user extensions twice.
func (r *piReader) record(kind, path string, state SourceState, err error) {
	key := kind + "\x00" + path
	if r.recorded[key] {
		return
	}
	r.recorded[key] = true
	r.a.source(r.id, kind, path, state, err)
}

// resolve is DefaultPackageManager.resolve for extensions: packages first
// (project ones ahead of user ones), then settings entries, then the
// auto-discovered directories. A path keeps the first state any of them
// gives it; then the highest-precedence copy of each real file wins.
func (r *piReader) resolve(withProject bool) []piResource {
	var resources []piResource
	seen := map[string]bool{}
	add := func(resource piResource) {
		if seen[resource.path] {
			return
		}
		seen[resource.path] = true
		resources = append(resources, resource)
	}
	layers := []*piLayer{&r.user}
	if withProject {
		layers = []*piLayer{&r.project, &r.user}
	}
	for _, pkg := range r.packages(layers) {
		for _, resource := range r.packageResources(pkg) {
			add(resource)
		}
	}
	for _, layer := range layers {
		for _, resource := range r.settingsEntries(layer) {
			add(resource)
		}
	}
	for _, layer := range layers {
		for _, resource := range r.autoDiscovered(layer) {
			add(resource)
		}
	}
	sort.SliceStable(resources, func(i, j int) bool { return resources[i].rank < resources[j].rank })
	var unique []piResource
	canonicalSeen := map[string]bool{}
	for _, resource := range resources {
		key := canonical(resource.path)
		if canonicalSeen[key] {
			continue
		}
		canonicalSeen[key] = true
		unique = append(unique, resource)
	}
	return unique
}

// packages lists the configured packages, a project entry replacing the
// user entry for the same package unless it is an autoload:false delta,
// which keeps the user entry and narrows it.
func (r *piReader) packages(layers []*piLayer) []*piPackage {
	var result []*piPackage
	byIdentity := map[string]int{}
	for _, layer := range layers {
		for index, entry := range layer.settings.Packages {
			pkg := &piPackage{entry: entry, layer: layer, index: index}
			identity := r.packageIdentity(entry.Source, layer)
			existing, ok := byIdentity[identity]
			switch {
			case !ok:
				byIdentity[identity] = len(result)
				result = append(result, pkg)
			case result[existing].layer.scope == ScopeProject && layer.scope == ScopeUser:
				if project := result[existing]; project.isDelta() {
					project.delta = pkg
					result = append(result, pkg)
				}
			case layer.scope == ScopeProject:
				result[existing] = pkg
			}
		}
	}
	return result
}

// isDelta reports whether a project entry narrows the user entry for the
// same package instead of replacing it.
func (p *piPackage) isDelta() bool {
	return p.layer.scope == ScopeProject && p.entry.autoloadOff()
}

// autoloadOff reports whether an object entry sets autoload:false, which
// loads only the extensions its filters name.
func (p piPackageEntry) autoloadOff() bool {
	return p.object && p.Autoload != nil && !*p.Autoload
}

func (r *piReader) packageIdentity(source string, layer *piLayer) string {
	parsed := parsePiSource(source)
	switch parsed.kind {
	case "npm":
		return "npm:" + parsed.name
	case "git":
		return "git:" + parsed.host + "/" + parsed.path
	}
	return "local:" + resolvePiPath(parsed.path, layer.baseDir, r.a.options.UserHome)
}

// installPath is where Pi keeps the installed copy of a package source for
// a scope. Pi installs a missing npm or git package at startup; the audit
// reports it missing instead.
func (r *piReader) installPath(parsed piSource, layer *piLayer) string {
	switch parsed.kind {
	case "npm":
		return filepath.Join(layer.baseDir, "npm", "node_modules", filepath.FromSlash(parsed.name))
	case "git":
		return filepath.Join(layer.baseDir, "git", parsed.host, filepath.FromSlash(parsed.path))
	}
	return resolvePiPath(parsed.path, layer.baseDir, r.a.options.UserHome)
}

// packageResources is collectPackageResources for one package's
// extensions. A configured package whose installed copy or local path is
// missing is a source error: Pi would skip it, or need the network to
// install it.
func (r *piReader) packageResources(pkg *piPackage) []piResource {
	source, layer := pkg.entry.Source, pkg.layer
	if pkg.delta != nil {
		source, layer = pkg.delta.entry.Source, pkg.delta.layer
	}
	parsed := parsePiSource(source)
	root := r.installPath(parsed, layer)
	info, err := os.Stat(root)
	if err != nil {
		r.record("package", root, SourceError, fmt.Errorf("configured package %q is not installed at %s", pkg.entry.Source, root))
		return nil
	}
	if parsed.kind == "npm" {
		if err := checkNpmInstall(root, parsed); err != nil {
			r.record("package", root, SourceError, fmt.Errorf("configured package %q: %w", pkg.entry.Source, err))
			return nil
		}
	}
	r.record("package", root, SourceRead, nil)
	base := Item{
		Client: r.id,
		Scope:  ScopePackage,
		Owner:  OwnerNativePlugin,
		State:  StateEnabled,
		Event:  EventUnknown,
		Type:   TypeModule,
		Source: ItemSource{Kind: "package", Package: pkg.entry.Source},
	}
	if info.IsDir() {
		base.Source.Version = packageVersion(root)
	}
	setting := fmt.Sprintf("packages[%d].extensions", pkg.index)
	resource := func(path string, verdict piVerdict) piResource {
		item := base
		item.Source.Path = path
		return piResource{path: path, scope: pkg.layer.scope, rank: 4, item: item, enabled: verdict.enabled, cause: r.cause(setting, verdict, pkg.layer)}
	}
	enabled := piVerdict{enabled: true}
	if !info.IsDir() {
		return []piResource{resource(root, enabled)}
	}
	if err := piManifestProblem(root); err != nil {
		r.record("package-manifest", filepath.Join(root, "package.json"), SourceError, err)
	}
	home := r.a.options.UserHome
	manifest, _ := readPiManifest(filepath.Join(root, "package.json"))
	var resources []piResource
	switch {
	case pkg.entry.autoloadOff():
		if pkg.entry.Extensions == nil || len(*pkg.entry.Extensions) == 0 {
			return nil
		}
		for _, path := range piPackageFiles(root, manifest, home) {
			if verdict, matched := piDelta(*pkg.entry.Extensions, path, root, home); matched {
				resources = append(resources, resource(path, verdict))
			}
		}
	case pkg.entry.Extensions != nil:
		patterns := *pkg.entry.Extensions
		filter := splitPiPatterns(patterns, home)
		for _, path := range piPackageFiles(root, manifest, home) {
			verdict := piVerdict{by: "[]"}
			if len(patterns) > 0 {
				verdict = filter.apply(path, root)
			}
			resources = append(resources, resource(path, verdict))
		}
	case manifest.extensions != nil || (!pkg.entry.object && manifest.hasResource):
		for _, path := range piManifestEnabled(manifest.extensions, root, home) {
			resources = append(resources, resource(path, enabled))
		}
	default:
		for _, path := range piDiscover(filepath.Join(root, "extensions")) {
			resources = append(resources, resource(path, enabled))
		}
		if parsed.kind == "local" && !pkg.entry.object && !piHasResourceDir(root) {
			resources = append(resources, resource(root, enabled))
		}
	}
	return resources
}

// piPackageFiles is collectManifestFiles for extensions: the files the
// manifest lists and its own filters leave enabled, or the conventional
// extensions directory.
func piPackageFiles(root string, manifest piManifest, home string) []string {
	if len(manifest.extensions) > 0 {
		return piManifestEnabled(manifest.extensions, root, home)
	}
	return piDiscover(filepath.Join(root, "extensions"))
}

// piManifestEnabled is addManifestEntries: the files a manifest list names,
// narrowed by its own `!`, `+`, and `-` entries.
func piManifestEnabled(entries []string, root, home string) []string {
	filter := splitPiPatterns(piOverrides(entries), home)
	var enabled []string
	for _, path := range piManifestFiles(entries, root) {
		if filter.apply(path, root).enabled {
			enabled = append(enabled, path)
		}
	}
	return enabled
}

// piHasResourceDir reports whether a local package directory holds any
// conventional resource directory; one with none is loaded as a single
// extension.
func piHasResourceDir(root string) bool {
	for _, dir := range []string{"extensions", "skills", "prompts", "themes"} {
		if _, err := os.Stat(filepath.Join(root, dir)); err == nil {
			return true
		}
	}
	return false
}

func packageVersion(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(stripBOM(data), &pkg) != nil {
		return ""
	}
	return pkg.Version
}

// settingsEntries is resolveLocalEntries for a layer's `extensions` list:
// its plain paths, filtered by all of its pattern entries.
func (r *piReader) settingsEntries(layer *piLayer) []piResource {
	var plain, patterns []string
	for _, entry := range layer.settings.Extensions {
		if isPiPattern(entry) {
			patterns = append(patterns, entry)
		} else {
			plain = append(plain, resolvePiPath(entry, layer.baseDir, r.a.options.UserHome))
		}
	}
	if len(plain) == 0 {
		return nil
	}
	filter := splitPiPatterns(patterns, r.a.options.UserHome)
	var resources []piResource
	for _, path := range piFilesFromPaths(plain) {
		verdict := filter.apply(path, layer.baseDir)
		item := Item{Client: r.id, Scope: layer.scope, Owner: OwnerExternal, State: StateEnabled, Event: EventUnknown, Type: TypeModule, Source: ItemSource{Kind: "settings", Path: path}}
		resources = append(resources, piResource{path: path, scope: layer.scope, rank: piRank(layer.scope, true), item: item, enabled: verdict.enabled, cause: r.cause("extensions", verdict, layer)})
	}
	return resources
}

// autoDiscovered lists the layer's extensions directory, each entry
// switched by the layer's own `!`, `+`, and `-` entries only.
func (r *piReader) autoDiscovered(layer *piLayer) []piResource {
	dir := layer.extDir
	if !isDir(dir) {
		r.record("extensions", dir, SourceAbsent, nil)
		return nil
	}
	r.record("extensions", dir, SourceRead, nil)
	filter := splitPiPatterns(layer.settings.Extensions, r.a.options.UserHome)
	var resources []piResource
	for _, path := range piDiscover(dir) {
		verdict := filter.overrides(path, layer.baseDir)
		item := Item{Client: r.id, Scope: layer.scope, Owner: OwnerExternal, State: StateEnabled, Event: EventUnknown, Type: TypeModule, Source: ItemSource{Kind: "extensions", Path: path}}
		if layer.scope == ScopeUser && managedExtensionLink(path, r.a.options.ResourcesRoot) {
			item.Owner = OwnerManaged
			if !r.judged[path] {
				r.judged[path] = true
				r.a.markManagedPiExtension(r.id, path, &item)
			} else {
				item.Policy = naPolicyFields()
			}
		}
		resources = append(resources, piResource{path: path, scope: layer.scope, rank: piRank(layer.scope, false), item: item, enabled: verdict.enabled, cause: r.cause("extensions", verdict, layer)})
	}
	return resources
}

// piRank is resourcePrecedenceRank: project before user, settings entries
// before auto-discovered ones, packages last.
func piRank(scope Scope, listed bool) int {
	rank := 2
	if scope == ScopeProject {
		rank = 0
	}
	if !listed {
		rank++
	}
	return rank
}

func (r *piReader) cause(setting string, verdict piVerdict, layer *piLayer) *Cause {
	if verdict.enabled {
		return nil
	}
	return &Cause{Setting: setting, Value: verdict.by, Path: layer.path}
}

func (r *piReader) items(resources []piResource) []Item {
	items := make([]Item, 0, len(resources))
	for _, resource := range resources {
		items = append(items, r.item(resource))
	}
	return items
}

// item is the row for one resolved extension. Settings Pi could not parse
// leave it unknown.
func (r *piReader) item(resource piResource) Item {
	item := resource.item
	if resource.cause != nil {
		item.disable(*resource.cause)
	}
	if !r.user.known || (resource.scope == ScopeProject && !r.project.known) {
		item.markUnknown()
	}
	return item
}

// projectTrust is Pi's project trust for the project: the nearest
// trust.json entry for it or an ancestor, else the user's
// defaultProjectTrust, where "ask" with no answer recorded loads nothing.
// An unreadable or invalid trust.json leaves trust unknown.
func (r *piReader) projectTrust() (bool, Cause, bool) {
	trustFile := filepath.Join(r.agentDir, "trust.json")
	var decisions map[string]*bool
	switch r.a.readJSON(r.id, "project-trust", trustFile, false, &decisions) {
	case SourceError:
		return false, Cause{}, false
	case SourceRead:
		if decisions == nil {
			r.a.source(r.id, "project-trust", trustFile, SourceError, errors.New("trust store must be an object"))
			return false, Cause{}, false
		}
	}
	byPath := make(map[string]*bool, len(decisions))
	for key, decision := range decisions {
		byPath[filepath.Clean(key)] = decision
	}
	project := canonical(r.a.options.ProjectRoot)
	for _, dir := range ancestors(project, "") {
		if trusted := byPath[dir]; trusted != nil {
			return *trusted, Cause{Setting: strconv.Quote(dir), Value: "false", Path: trustFile}, true
		}
	}
	switch r.user.settings.DefaultProjectTrust {
	case "always":
		return true, Cause{}, true
	case "never":
		return false, Cause{Setting: "defaultProjectTrust", Value: "never", Path: r.user.path}, true
	}
	return false, Cause{Setting: strconv.Quote(project), Value: "unset", Path: trustFile}, true
}
