package resolve

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/loaful/agentrig/internal/catalog"
	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/hooks"
	"github.com/loaful/agentrig/internal/mcp"
	"github.com/loaful/agentrig/internal/plugin"
	"github.com/loaful/agentrig/internal/projection"
	"github.com/loaful/agentrig/internal/resource"
	"github.com/loaful/agentrig/internal/systemprompt"
	"github.com/loaful/agentrig/internal/userresource"
)

// ErrNotFound is returned when a query matches no catalog resource and no
// existing filesystem entry.
var ErrNotFound = errors.New("target not found")

type QueryKind string

const (
	QueryKindID   QueryKind = "id"
	QueryKindName QueryKind = "name"
	QueryKindPath QueryKind = "path"
)

type Status string

const (
	StatusResolved  Status = "resolved"
	StatusAmbiguous Status = "ambiguous"
)

type Ownership string

const (
	OwnershipLocal     Ownership = "local"
	OwnershipVendor    Ownership = "vendor"
	OwnershipArchived  Ownership = "archived"
	OwnershipUnmanaged Ownership = "unmanaged"
)

// ActiveProjection describes one client projection currently pointing at or
// materialized from a resolved resource.
type ActiveProjection struct {
	Client   string `json:"client"`
	Scope    string `json:"scope"`
	Mode     string `json:"mode"` // "symlink" or "copy"
	Path     string `json:"path"`
	Stale    bool   `json:"stale"`
	Modified bool   `json:"modified"`
}

// Match is one resolved candidate returned by `rig resolve <target>`.
type Match struct {
	Managed           bool               `json:"managed"`
	Kind              string             `json:"kind"`
	ID                string             `json:"id,omitempty"`
	Name              string             `json:"name"`
	Source            string             `json:"source,omitempty"`
	Ownership         Ownership          `json:"ownership"`
	Editable          bool               `json:"editable"`
	SourcePath        string             `json:"sourcePath"`
	SkillFile         string             `json:"skillFile,omitempty"`
	RemoteURL         string             `json:"remoteUrl,omitempty"`
	ActiveProjections []ActiveProjection `json:"activeProjections"`
	NextAction        string             `json:"nextAction"`
}

// Result is the structured resolution result for a single query.
type Result struct {
	Query     string    `json:"query"`
	QueryKind QueryKind `json:"queryKind"`
	Status    Status    `json:"status"`
	Matches   []Match   `json:"matches"`
}

// Config configures a read-only Resolver. ProjectRoot may be any existing
// directory (Git repository or not) or empty when global-only.
type Config struct {
	ResourcesRoot string
	ProjectRoot   string
	UserHome      string
	WorkingDir    string
}

type subsystemLoadError struct {
	kind            string
	ssotRoot        string
	ssotFile        string
	projectionPaths []string
	projectionDirs  []string
	slashPrefixes   []string
	err             error
}

// Resolver performs read-only reverse and source resolution across Skills,
// sources, user file resources, system prompts, hook bundles, MCP servers,
// composite plugins, and unmanaged filesystem paths.
type Resolver struct {
	layout        resource.Layout
	canonResRoot  string
	projectRoot   string
	userHome      string
	workingDir    string
	clients       client.Registry
	skillCatalog  catalog.Catalog
	hasSkills     bool
	projManager   projection.Manager
	mcpCatalog    mcp.Catalog
	hasMCP        bool
	mcpManager    mcp.Manager
	prompts       systemprompt.Catalog
	hasPrompts    bool
	promptManager systemprompt.Manager
	userResources map[userresource.Kind]userresource.Catalog
	userResMgr    userresource.Manager
	hookBundles   []hooks.Bundle
	plugins       []plugin.Plugin
	loadErrors    []subsystemLoadError
}

// New constructs a read-only Resolver from cfg. Missing optional resource
// subdirectories (catalog.yaml, mcp/, hooks/, plugins/, system-prompts/, or
// even skills/ on an uninitialized HOME) are tolerated cleanly so path
// resolution and partial fixtures always work. Present but invalid or
// unreadable optional catalogs are recorded and surfaced for affected lookups
// rather than silently converting SSOT or projection files to unmanaged.
func New(cfg Config) (*Resolver, error) {
	layout, err := resource.NewLayout(cfg.ResourcesRoot)
	if err != nil {
		return nil, err
	}
	clients, err := client.LoadRegistry(layout.RegistryFile())
	if err != nil {
		return nil, err
	}
	r := &Resolver{
		layout:        layout,
		canonResRoot:  canonicalKey(layout.Root),
		projectRoot:   cfg.ProjectRoot,
		userHome:      cfg.UserHome,
		workingDir:    cfg.WorkingDir,
		clients:       clients,
		userResources: make(map[userresource.Kind]userresource.Catalog),
		userResMgr:    userresource.NewManager(cfg.ProjectRoot, cfg.UserHome, clients),
		promptManager: systemprompt.NewManager(cfg.UserHome, clients),
	}

	if _, statErr := os.Stat(layout.SkillsRoot()); statErr == nil {
		loaded, loadErr := catalog.Load(layout.SkillsRoot(), clients)
		if loadErr != nil {
			return nil, loadErr
		}
		r.skillCatalog = loaded
		r.hasSkills = true
		r.projManager = projection.NewWithUserHome(cfg.ProjectRoot, cfg.UserHome, loaded)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect skills root %s: %w", layout.SkillsRoot(), statErr)
	}

	if _, statErr := os.Stat(layout.MCPCatalogFile()); statErr == nil {
		if mcpCat, loadErr := mcp.LoadCatalog(layout.MCPCatalogFile()); loadErr == nil {
			r.mcpCatalog = mcpCat
			r.hasMCP = true
			r.mcpManager = mcp.NewManagerWithUserHome(cfg.ProjectRoot, cfg.UserHome, mcpCat, clients)
		} else {
			r.loadErrors = append(r.loadErrors, subsystemLoadError{
				kind:            "mcp",
				ssotRoot:        canonicalKey(filepath.Dir(layout.MCPCatalogFile())),
				ssotFile:        canonicalKey(layout.MCPCatalogFile()),
				projectionPaths: r.allMCPProjectionPaths(),
				err:             loadErr,
			})
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		r.loadErrors = append(r.loadErrors, subsystemLoadError{
			kind:            "mcp",
			ssotRoot:        canonicalKey(filepath.Dir(layout.MCPCatalogFile())),
			ssotFile:        canonicalKey(layout.MCPCatalogFile()),
			projectionPaths: r.allMCPProjectionPaths(),
			err:             fmt.Errorf("inspect MCP catalog %s: %w", layout.MCPCatalogFile(), statErr),
		})
	}

	if prompts, loadErr := systemprompt.Discover(layout.SystemPromptsRoot(), clients); loadErr == nil {
		r.prompts = prompts
		r.hasPrompts = true
	} else {
		r.loadErrors = append(r.loadErrors, subsystemLoadError{
			kind:           "system-prompt",
			ssotRoot:       canonicalKey(layout.SystemPromptsRoot()),
			projectionDirs: r.allPromptProjectionDirs(),
			err:            loadErr,
		})
	}

	for _, desc := range userresource.Descriptors() {
		root := layout.UserResourceRoot(desc.Directory)
		if ur, loadErr := userresource.Discover(root, desc.Kind, clients); loadErr == nil {
			r.userResources[desc.Kind] = ur
		} else {
			r.loadErrors = append(r.loadErrors, subsystemLoadError{
				kind:           string(desc.Kind),
				ssotRoot:       canonicalKey(root),
				projectionDirs: r.allUserResourceProjectionDirs(desc),
				slashPrefixes:  r.userResourceSlashPrefixes(desc),
				err:            loadErr,
			})
		}
	}

	if bundles, loadErr := hooks.LoadBundles(layout.Root); loadErr == nil {
		r.hookBundles = bundles
	} else {
		projPaths, projDirs := r.allHookBundleProjectionTargets()
		r.loadErrors = append(r.loadErrors, subsystemLoadError{
			kind:            "hook-bundle",
			ssotRoot:        canonicalKey(hooks.BundlesRoot(layout.Root)),
			projectionPaths: projPaths,
			projectionDirs:  projDirs,
			err:             loadErr,
		})
	}

	if manifests, loadErr := plugin.LoadAll(layout.PluginsRoot()); loadErr == nil {
		r.plugins = manifests
	} else {
		r.loadErrors = append(r.loadErrors, subsystemLoadError{
			kind:     "plugin",
			ssotRoot: canonicalKey(layout.PluginsRoot()),
			err:      loadErr,
		})
	}

	return r, nil
}

// Resolve resolves target (full catalog ID, short name, or filesystem path)
// into authoritative source ownership, editability, active projections, and
// actionable next steps.
func (r *Resolver) Resolve(query string) (Result, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return Result{}, ErrNotFound
	}

	// 1. Explicit filesystem path syntax (absolute, ~/, ./, ../, ., .., ~).
	//    Always treated as path intent and never masked by catalog entries.
	if candidatePath, explicit := r.explicitPath(trimmed); explicit {
		matches, ok, err := r.resolvePath(candidatePath)
		if err != nil {
			return Result{}, err
		}
		if !ok {
			return Result{}, fmt.Errorf("%w: %s", ErrNotFound, query)
		}
		return buildResult(query, QueryKindPath, matches), nil
	}

	// 2. Multi-segment query containing a path separator (e.g.
	//    `.agents/skills/demo/SKILL.md` or `local-shared/core/alpha` or
	//    `shared/demo.md`). Prefer an existing relative filesystem path when
	//    present; otherwise resolve as an exact catalog ID.
	if strings.ContainsRune(trimmed, '/') || strings.ContainsRune(trimmed, filepath.Separator) {
		if existingPath, ok := r.existingRelativePath(trimmed); ok {
			matches, found, err := r.resolvePath(existingPath)
			if err != nil {
				return Result{}, err
			}
			if found {
				return buildResult(query, QueryKindPath, matches), nil
			}
		}
		if loadErr := r.loadErrorForSlashQuery(trimmed); loadErr != nil {
			return Result{}, loadErr
		}
		if idMatches := r.resolveExactID(trimmed); len(idMatches) > 0 {
			return buildResult(query, QueryKindID, idMatches), nil
		}
		return Result{}, fmt.Errorf("%w: %s", ErrNotFound, query)
	}

	// 3. Bare single-segment query (e.g. `demo`, `alpha`, `demo.md`).
	//    Check catalog FIRST (union of exact IDs + short names across every
	//    resource family) so an unrelated directory in cwd never masks catalog
	//    resources, and single-segment exact IDs never hide short-name matches.
	if loadErr := r.loadErrorForBareQuery(); loadErr != nil {
		return Result{}, loadErr
	}
	if bareMatches := r.resolveBareCatalog(trimmed); len(bareMatches) > 0 {
		qKind := QueryKindName
		if len(bareMatches) == 1 && bareMatches[0].ID == trimmed {
			qKind = QueryKindID
		}
		return buildResult(query, qKind, bareMatches), nil
	}

	// 4. Bare cwd/project-relative path fallback only when no catalog resource
	//    matched (e.g. `resolve SKILL.md` inside a skill directory).
	if existingPath, ok := r.existingRelativePath(trimmed); ok {
		matches, found, err := r.resolvePath(existingPath)
		if err != nil {
			return Result{}, err
		}
		if found {
			return buildResult(query, QueryKindPath, matches), nil
		}
	}

	return Result{}, fmt.Errorf("%w: %s", ErrNotFound, query)
}

func buildResult(query string, qKind QueryKind, matches []Match) Result {
	status := StatusResolved
	if len(matches) > 1 {
		status = StatusAmbiguous
	}
	return Result{
		Query:     query,
		QueryKind: qKind,
		Status:    status,
		Matches:   matches,
	}
}

func (r *Resolver) explicitPath(query string) (string, bool) {
	expanded := query
	sep := string(filepath.Separator)
	explicit := false

	switch {
	case query == "~" || strings.HasPrefix(query, "~/") || strings.HasPrefix(query, "~"+sep):
		explicit = true
		if r.userHome != "" {
			if query == "~" {
				expanded = r.userHome
			} else {
				expanded = filepath.Join(r.userHome, query[2:])
			}
		}
	case filepath.IsAbs(query),
		query == ".",
		query == "..",
		strings.HasPrefix(query, "./"),
		strings.HasPrefix(query, "../"),
		strings.HasPrefix(query, "."+sep),
		strings.HasPrefix(query, ".."+sep):
		explicit = true
	}
	if !explicit {
		return "", false
	}
	abs := expanded
	if !filepath.IsAbs(abs) {
		base := r.workingDir
		if base == "" {
			base = r.projectRoot
		}
		if base != "" {
			abs = filepath.Join(base, abs)
		} else if a, err := filepath.Abs(abs); err == nil {
			abs = a
		}
	}
	return filepath.Clean(abs), true
}

func (r *Resolver) existingRelativePath(query string) (string, bool) {
	var candidates []string
	if r.workingDir != "" {
		candidates = append(candidates, filepath.Clean(filepath.Join(r.workingDir, query)))
	}
	if r.projectRoot != "" && r.projectRoot != r.workingDir {
		candidates = append(candidates, filepath.Clean(filepath.Join(r.projectRoot, query)))
	}
	if len(candidates) == 0 {
		if abs, err := filepath.Abs(query); err == nil {
			candidates = append(candidates, filepath.Clean(abs))
		}
	}
	for _, c := range candidates {
		if _, err := os.Lstat(c); err == nil {
			return c, true
		}
	}
	return "", false
}

func (r *Resolver) resolvePath(absPath string) ([]Match, bool, error) {
	info, err := os.Lstat(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}

	// 1. Check if absPath (or any ancestor directory) is a managed copy carrying
	//    .rig-managed.json. This handles both `.agents/skills/demo` and files
	//    inside it like `.agents/skills/demo/SKILL.md`.
	if markerInfo, found := findAncestorManagedCopy(absPath, info); found && !markerInfo.Corrupt {
		key := canonicalKey(markerInfo.SourcePath)
		if match, ok := r.matchCanonicalSSOTPath(key); ok {
			return []Match{match}, true, nil
		}
		if match, ok := r.matchOrphanedSSOTPath(key, markerInfo.SourcePath); ok {
			return []Match{match}, true, nil
		}
	}

	// 2. Resolve symlinks (including intermediate symlinked projection dirs such as
	//    `.agents/skills/demo/SKILL.md` where `.agents/skills/demo` is a symlink).
	resolved, symErr := filepath.EvalSymlinks(absPath)
	if symErr == nil {
		key := canonicalKey(resolved)
		if match, ok := r.matchCanonicalSSOTPath(key); ok {
			return []Match{match}, true, nil
		}
		if match, ok := r.matchGeneratedPromptPath(key); ok {
			return []Match{match}, true, nil
		}
		if matches := r.matchMaterializedProjectionPath(key); len(matches) > 0 {
			return matches, true, nil
		}
		if loadErr := r.loadErrorForPath(key); loadErr != nil {
			return nil, false, loadErr
		}
		return []Match{r.buildUnmanagedMatch(absPath, displayCanonicalPath(resolved), info)}, true, nil
	}

	// 3. Dangling symlink: Lstat succeeded, EvalSymlinks failed. Inspect the raw
	//    symlink target (or ancestor symlink) to detect orphaned SSOT links.
	if target, ok := readBrokenSymlinkTarget(absPath); ok {
		key := canonicalKey(target)
		if match, ok := r.matchCanonicalSSOTPath(key); ok {
			return []Match{match}, true, nil
		}
		if match, ok := r.matchOrphanedSSOTPath(key, target); ok {
			return []Match{match}, true, nil
		}
		if loadErr := r.loadErrorForPath(key); loadErr != nil {
			return nil, false, loadErr
		}
		return []Match{{
			Managed:           false,
			Kind:              "symlink",
			Name:              filepath.Base(absPath),
			Ownership:         OwnershipUnmanaged,
			Editable:          false,
			SourcePath:        displayCanonicalPath(target),
			ActiveProjections: []ActiveProjection{},
			NextAction:        fmt.Sprintf("dangling unmanaged symlink pointing outside AgentRig catalog (%s)", r.layout.Root),
		}}, true, nil
	}

	return []Match{r.buildUnmanagedMatch(absPath, displayCanonicalPath(absPath), info)}, true, nil
}

func findAncestorManagedCopy(absPath string, info os.FileInfo) (projection.ManagedCopyInfo, bool) {
	dir := absPath
	if !info.IsDir() {
		dir = filepath.Dir(absPath)
	}
	for {
		mc, found, err := projection.InspectManagedCopy(dir)
		if err == nil && found {
			return mc, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return projection.ManagedCopyInfo{}, false
		}
		dir = parent
	}
}

func readBrokenSymlinkTarget(absPath string) (string, bool) {
	cur := absPath
	var tail []string
	for {
		info, err := os.Lstat(cur)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			raw, readErr := os.Readlink(cur)
			if readErr != nil {
				return "", false
			}
			target := raw
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(cur), target)
			}
			for i := len(tail) - 1; i >= 0; i-- {
				target = filepath.Join(target, tail[i])
			}
			return filepath.Clean(target), true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func (r *Resolver) matchCanonicalSSOTPath(canonPath string) (Match, bool) {
	// 1. Skills (choose deepest matching skill directory so nested skills win,
	//    preferring a non-symlink directory when an alias symlink resolves to
	//    another catalog skill's directory).
	if r.hasSkills {
		if skill, ok := r.findCatalogSkillByCanonPath(canonPath, ""); ok {
			return r.buildSkillMatch(skill), true
		}

		// 2. Skill sources (e.g. resolving vendor/shared/owner/repo directory itself).
		if src, ok := r.findCatalogSourceByCanonPath(canonPath, ""); ok {
			return r.buildSourceMatch(src), true
		}
	}

	// 3. Hook bundles (`hooks/.bundles/<id>/...`).
	for _, bundle := range r.hookBundles {
		bundleCanon := canonicalKey(bundle.Dir)
		if isSameOrSubpath(bundleCanon, canonPath) {
			return r.buildHookBundleMatch(bundle), true
		}
	}

	// 4. User file resources (commands, hooks, agents, output-styles).
	for _, desc := range userresource.Descriptors() {
		cat, ok := r.userResources[desc.Kind]
		if !ok {
			continue
		}
		for _, res := range cat.Resources {
			if canonicalKey(res.SourcePath) == canonPath {
				return r.buildUserResourceMatch(desc, res), true
			}
		}
	}

	// 5. System prompt groups (`system-prompts/<group>/...`).
	if r.hasPrompts {
		for _, group := range r.prompts.Groups {
			groupDir := filepath.Join(r.layout.SystemPromptsRoot(), group.ID)
			if isSameOrSubpath(canonicalKey(groupDir), canonPath) {
				return r.buildPromptMatch(group), true
			}
		}
	}

	// 6. Composite plugins (`plugins/<id>.yaml`).
	for _, m := range r.plugins {
		if canonicalKey(m.Path) == canonPath {
			return r.buildPluginMatch(m), true
		}
	}

	// 7. MCP catalog file (`mcp/mcp.json`).
	if r.hasMCP && canonicalKey(r.mcpCatalog.Path) == canonPath {
		return Match{
			Managed:           true,
			Kind:              "mcp",
			ID:                "mcp",
			Name:              "mcp.json",
			Ownership:         OwnershipLocal,
			Editable:          true,
			SourcePath:        r.mcpCatalog.Path,
			ActiveProjections: []ActiveProjection{},
			NextAction:        "edit MCP definitions with `rig mcp add|import|remove` or directly in " + r.mcpCatalog.Path,
		}, true
	}

	return Match{}, false
}

func (r *Resolver) matchGeneratedPromptPath(canonPath string) (Match, bool) {
	if !r.hasPrompts || r.userHome == "" {
		return Match{}, false
	}
	for _, group := range r.prompts.Groups {
		if group.Mode != client.PromptConcat {
			continue
		}
		genPath := canonicalKey(r.promptManager.GeneratedPath(group))
		if canonPath == genPath || isSameOrSubpath(filepath.Dir(genPath), canonPath) {
			return r.buildPromptMatch(group), true
		}
	}
	return Match{}, false
}

// matchMaterializedProjectionPath reverse-maps live materialized client files
// and copied directories (such as MCP configs like ~/.claude.json or merged
// hook bundle configs/plugin directories) back to every managed provider
// currently active at canonPath.
func (r *Resolver) matchMaterializedProjectionPath(canonPath string) []Match {
	var matches []Match
	seen := map[string]bool{}
	add := func(m Match) {
		key := m.Kind + ":" + m.ID + ":" + canonicalKey(m.SourcePath)
		if !seen[key] {
			seen[key] = true
			matches = append(matches, m)
		}
	}

	if r.hasMCP {
		for _, name := range r.mcpCatalog.Names() {
			server, ok := r.mcpCatalog.Server(name)
			if !ok {
				continue
			}
			m := r.buildMCPMatch(server)
			for _, p := range m.ActiveProjections {
				if p.Path != "" && canonicalKey(p.Path) == canonPath {
					add(m)
					break
				}
			}
		}
	}

	for _, bundle := range r.hookBundles {
		m := r.buildHookBundleMatch(bundle)
		for _, p := range m.ActiveProjections {
			if p.Path == "" {
				continue
			}
			pCanon := canonicalKey(p.Path)
			if pCanon == canonPath || (p.Mode == "copy" && isSameOrSubpath(pCanon, canonPath)) {
				add(m)
				break
			}
		}
	}

	sortMatches(matches)
	return matches
}

func (r *Resolver) allMCPProjectionPaths() []string {
	var paths []string
	if r.projectRoot != "" {
		for _, cid := range r.clients.IDsFor(client.CapabilityProjectMCP) {
			if p, _, err := r.clients.MCPProjectFile(r.projectRoot, cid); err == nil && p != "" {
				paths = append(paths, canonicalKey(p))
			}
		}
	}
	if r.userHome != "" {
		for _, cid := range r.clients.IDsFor(client.CapabilityGlobalMCP) {
			if p, _, err := r.clients.MCPUserFile(r.userHome, cid); err == nil && p != "" {
				paths = append(paths, canonicalKey(p))
			}
		}
	}
	return paths
}

func (r *Resolver) allPromptProjectionDirs() []string {
	if r.userHome == "" {
		return nil
	}
	var dirs []string
	for _, cid := range r.clients.IDsFor(client.CapabilitySystemPrompts) {
		if dir, err := r.clients.UserPromptTargetDir(r.userHome, cid); err == nil && dir != "" {
			dirs = append(dirs, canonicalKey(dir))
		}
	}
	return dirs
}

func (r *Resolver) allUserResourceProjectionDirs(desc userresource.Descriptor) []string {
	var dirs []string
	scopes := []userresource.Scope{desc.DefaultScope}
	if desc.IsMultiScope() {
		scopes = []userresource.Scope{userresource.ScopeProject, userresource.ScopeGlobal}
	}
	for _, scope := range scopes {
		base := r.projectRoot
		if scope == userresource.ScopeGlobal {
			base = r.userHome
		}
		if base == "" {
			continue
		}
		capKind, err := desc.CapabilityFor(scope)
		if err != nil {
			continue
		}
		for _, cid := range r.clients.IDsFor(capKind) {
			if dir, err := desc.TargetDirAt(r.clients, base, cid, scope); err == nil && dir != "" {
				dirs = append(dirs, canonicalKey(dir))
			}
		}
	}
	return dirs
}

func (r *Resolver) userResourceSlashPrefixes(desc userresource.Descriptor) []string {
	prefixes := []string{"shared/"}
	for _, cid := range r.clients.IDsFor(desc.Capability) {
		prefixes = append(prefixes, string(cid)+"/")
	}
	return prefixes
}

func (r *Resolver) allHookBundleProjectionTargets() (paths, dirs []string) {
	if r.userHome == "" {
		return nil, nil
	}
	for _, cid := range r.clients.IDsFor(client.CapabilityUserHooks) {
		target, adapter, err := r.clients.UserHooks(r.userHome, cid)
		if err != nil || target == "" {
			continue
		}
		switch adapter {
		case client.UserHooksPiExtension, client.UserHooksAgyPluginDir:
			dirs = append(dirs, canonicalKey(target))
		default:
			paths = append(paths, canonicalKey(target))
		}
	}
	return paths, dirs
}

func (r *Resolver) loadErrorForPath(canonPath string) error {
	var errs []error
	for _, le := range r.loadErrors {
		matched := false
		if le.ssotFile != "" && le.ssotFile == canonPath {
			matched = true
		}
		if !matched && le.ssotRoot != "" && isSameOrSubpath(le.ssotRoot, canonPath) {
			matched = true
		}
		for _, p := range le.projectionPaths {
			if p == canonPath {
				matched = true
				break
			}
		}
		if !matched {
			for _, d := range le.projectionDirs {
				if isSameOrSubpath(d, canonPath) {
					matched = true
					break
				}
			}
		}
		if matched {
			errs = append(errs, le.err)
		}
	}
	return errors.Join(errs...)
}

func (r *Resolver) loadErrorForBareQuery() error {
	if len(r.loadErrors) == 0 {
		return nil
	}
	errs := make([]error, 0, len(r.loadErrors))
	for _, le := range r.loadErrors {
		errs = append(errs, le.err)
	}
	return errors.Join(errs...)
}

func (r *Resolver) loadErrorForSlashQuery(query string) error {
	if len(r.loadErrors) == 0 {
		return nil
	}
	normalized := filepath.ToSlash(query)
	var errs []error
	for _, le := range r.loadErrors {
		for _, prefix := range le.slashPrefixes {
			if strings.HasPrefix(normalized, prefix) {
				errs = append(errs, le.err)
				break
			}
		}
	}
	return errors.Join(errs...)
}

func (r *Resolver) matchOrphanedSSOTPath(canonKey, displayTarget string) (Match, bool) {
	skillsCanon := canonicalKey(r.layout.SkillsRoot())
	if !isSameOrSubpath(skillsCanon, canonKey) {
		return Match{}, false
	}
	rel, err := filepath.Rel(skillsCanon, canonKey)
	if err != nil {
		return Match{}, false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	ownership := OwnershipLocal
	if len(parts) > 0 {
		switch parts[0] {
		case string(catalog.SourceVendor):
			ownership = OwnershipVendor
		case string(catalog.SourceArchived):
			ownership = OwnershipArchived
		case string(catalog.SourceLocal):
			ownership = OwnershipLocal
		}
	}
	return Match{
		Managed:           true,
		Kind:              "skill",
		Name:              filepath.Base(displayTarget),
		Ownership:         ownership,
		Editable:          false,
		SourcePath:        displayCanonicalPath(displayTarget),
		ActiveProjections: []ActiveProjection{},
		NextAction:        "orphaned projection whose SSOT target no longer exists; review with `rig skills prune` and clean with `rig skills prune --yes`",
	}, true
}

func (r *Resolver) buildUnmanagedMatch(slotPath, canonPath string, info os.FileInfo) Match {
	effectiveInfo := info
	if info.Mode()&os.ModeSymlink != 0 {
		if st, err := os.Stat(canonPath); err == nil {
			effectiveInfo = st
		}
	}
	kind := "file"
	if effectiveInfo.IsDir() {
		kind = "directory"
	}
	name := filepath.Base(canonPath)
	skillFile := ""
	skillDir := ""

	if effectiveInfo.IsDir() {
		candidate := filepath.Join(canonPath, "SKILL.md")
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			kind = "skill"
			skillFile = candidate
			skillDir = canonPath
		}
	} else if filepath.Base(canonPath) == "SKILL.md" {
		kind = "skill"
		skillFile = canonPath
		skillDir = filepath.Dir(canonPath)
		name = filepath.Base(skillDir)
	} else {
		candidate := filepath.Join(filepath.Dir(canonPath), "SKILL.md")
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			kind = "skill"
			skillFile = candidate
			skillDir = filepath.Dir(canonPath)
			name = filepath.Base(skillDir)
		}
	}

	next := fmt.Sprintf("unmanaged %s outside AgentRig resource catalog (%s); not managed by rig", kind, r.layout.Root)
	if kind == "skill" && r.isUnderClientSkillsDir(slotPath) {
		adoptTarget := slotPath
		if !effectiveInfo.IsDir() {
			adoptTarget = filepath.Dir(slotPath)
		}
		next = fmt.Sprintf("unmanaged skill in client directory (outside %s); adopt into local SSOT with: rig skills adopt %s", r.layout.Root, shellQuote(adoptTarget))
	}

	sourcePath := canonPath
	if skillDir != "" {
		sourcePath = skillDir
	}

	return Match{
		Managed:           false,
		Kind:              kind,
		Name:              name,
		Ownership:         OwnershipUnmanaged,
		Editable:          false,
		SourcePath:        sourcePath,
		SkillFile:         skillFile,
		ActiveProjections: []ActiveProjection{},
		NextAction:        next,
	}
}

func (r *Resolver) isUnderClientSkillsDir(absPath string) bool {
	canon := canonicalKey(absPath)
	if r.projectRoot != "" {
		for _, cid := range r.clients.IDsFor(client.CapabilityProjectSkills) {
			if dir, err := r.clients.TargetDir(r.projectRoot, cid); err == nil {
				if isSameOrSubpath(canonicalKey(dir), canon) {
					return true
				}
			}
		}
	}
	if r.userHome != "" {
		for _, cid := range r.clients.IDsFor(client.CapabilityGlobalSkills) {
			if dir, err := r.clients.UserSkillsTargetDir(r.userHome, cid); err == nil {
				if isSameOrSubpath(canonicalKey(dir), canon) {
					return true
				}
			}
		}
	}
	return false
}

func (r *Resolver) resolveExactID(id string) []Match {
	var matches []Match
	seen := map[string]bool{}
	add := func(m Match) {
		key := m.Kind + ":" + m.ID + ":" + canonicalKey(m.SourcePath)
		if !seen[key] {
			seen[key] = true
			matches = append(matches, m)
		}
	}

	if r.hasSkills {
		matchedSkill := false
		if skill, ok := r.skillCatalog.Skill(id); ok {
			add(r.buildSkillMatch(skill))
			matchedSkill = true
		}
		if src, ok := r.skillCatalog.Source(id); ok && !matchedSkill {
			add(r.buildSourceMatch(src))
		}
	}

	for _, desc := range userresource.Descriptors() {
		cat, ok := r.userResources[desc.Kind]
		if !ok {
			continue
		}
		if res, ok := cat.Resource(id); ok {
			add(r.buildUserResourceMatch(desc, res))
		}
	}

	if r.hasPrompts {
		if group, ok := r.prompts.Group(id); ok {
			add(r.buildPromptMatch(group))
		}
	}

	for _, bundle := range r.hookBundles {
		if bundle.ID == id {
			add(r.buildHookBundleMatch(bundle))
		}
	}

	for _, m := range r.plugins {
		if m.ID == id {
			add(r.buildPluginMatch(m))
		}
	}

	if r.hasMCP {
		if server, ok := r.mcpCatalog.Server(id); ok {
			add(r.buildMCPMatch(server))
		}
	}

	sortMatches(matches)
	return matches
}

// resolveBareCatalog unions and deduplicates all exact-ID and short-name
// candidates across every resource family for a single-segment bare query,
// then sorts once so ambiguity is never hidden by a single-segment exact ID.
func (r *Resolver) resolveBareCatalog(name string) []Match {
	var matches []Match
	seen := map[string]bool{}
	add := func(m Match) {
		key := m.Kind + ":" + m.ID + ":" + canonicalKey(m.SourcePath)
		if !seen[key] {
			seen[key] = true
			matches = append(matches, m)
		}
	}

	for _, m := range r.resolveExactID(name) {
		add(m)
	}
	for _, m := range r.resolveByName(name) {
		add(m)
	}

	sortMatches(matches)
	return matches
}

func (r *Resolver) resolveByName(name string) []Match {
	var matches []Match
	seen := map[string]bool{}
	add := func(m Match) {
		key := m.Kind + ":" + m.ID + ":" + canonicalKey(m.SourcePath)
		if !seen[key] {
			seen[key] = true
			matches = append(matches, m)
		}
	}

	if r.hasSkills {
		for _, src := range r.skillCatalog.Sources {
			for _, skill := range src.Skills {
				if skill.Name == name || filepath.Base(skill.Path) == name {
					add(r.buildSkillMatch(skill))
				}
			}
		}
		for _, src := range r.skillCatalog.Sources {
			if filepath.Base(src.Path) == name || strings.HasSuffix(src.ID, "/"+name) {
				// Skip source entry if a skill from that standalone source already matched.
				if len(src.Skills) == 1 && (src.Skills[0].Name == name || filepath.Base(src.Skills[0].Path) == name) {
					continue
				}
				add(r.buildSourceMatch(src))
			}
		}
	}

	for _, desc := range userresource.Descriptors() {
		cat, ok := r.userResources[desc.Kind]
		if !ok {
			continue
		}
		for _, res := range cat.Resources {
			base := filepath.Base(res.RelativePath)
			stem := strings.TrimSuffix(base, filepath.Ext(base))
			if base == name || stem == name {
				add(r.buildUserResourceMatch(desc, res))
			}
		}
	}

	sortMatches(matches)
	return matches
}

func (r *Resolver) findCatalogSkillByCanonPath(canonPath, excludeID string) (catalog.Skill, bool) {
	if !r.hasSkills {
		return catalog.Skill{}, false
	}
	var best *catalog.Skill
	bestLen := -1
	bestIsSym := true
	for _, src := range r.skillCatalog.Sources {
		for i := range src.Skills {
			skill := src.Skills[i]
			if excludeID != "" && skill.ID == excludeID {
				continue
			}
			skillCanon := canonicalKey(skill.Path)
			if !isSameOrSubpath(skillCanon, canonPath) {
				continue
			}
			isSym := isSymlinkPath(skill.Path)
			if len(skillCanon) > bestLen || (len(skillCanon) == bestLen && bestIsSym && !isSym) {
				s := skill
				best = &s
				bestLen = len(skillCanon)
				bestIsSym = isSym
			}
		}
	}
	if best == nil {
		return catalog.Skill{}, false
	}
	return *best, true
}

func (r *Resolver) findCatalogSourceByCanonPath(canonPath, excludeID string) (catalog.Source, bool) {
	if !r.hasSkills {
		return catalog.Source{}, false
	}
	var best *catalog.Source
	bestLen := -1
	bestIsSym := true
	for i := range r.skillCatalog.Sources {
		src := r.skillCatalog.Sources[i]
		if excludeID != "" && src.ID == excludeID {
			continue
		}
		srcCanon := canonicalKey(src.Path)
		if !isSameOrSubpath(srcCanon, canonPath) {
			continue
		}
		isSym := isSymlinkPath(src.Path)
		if len(srcCanon) > bestLen || (len(srcCanon) == bestLen && bestIsSym && !isSym) {
			s := src
			best = &s
			bestLen = len(srcCanon)
			bestIsSym = isSym
		}
	}
	if best == nil {
		return catalog.Source{}, false
	}
	return *best, true
}

func isSymlinkPath(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func (r *Resolver) buildSkillMatch(skill catalog.Skill) Match {
	src, hasSrc := r.skillCatalog.Source(skill.SourceID)
	ownership := OwnershipUnmanaged
	if hasSrc {
		ownership = ownershipForSourceKind(src.Kind)
	}
	editable := ownership == OwnershipLocal

	remoteURL := ""
	if ownership == OwnershipVendor && hasSrc {
		remoteURL = readVendorRemoteURL(r.layout.Root, src.Path)
	}

	projections := r.skillActiveProjections(skill)
	rawSkillFile := filepath.Join(skill.Path, "SKILL.md")
	sourcePath := skill.Path
	skillFile := ""

	// Authoritatively verify that neither the skill directory nor its SKILL.md
	// entry escapes the declared provider via symlinks (e.g., a local alias
	// symlinking SKILL.md into a read-only vendor mirror).
	dirIsSym := isSymlinkPath(skill.Path)
	realDir, realDirErr := filepath.EvalSymlinks(skill.Path)
	kindRootCanon := ""
	if hasSrc {
		kindRootCanon = canonicalKey(filepath.Join(r.layout.SkillsRoot(), string(src.Kind)))
	}
	dirEscaped := realDirErr == nil && (dirIsSym || (kindRootCanon != "" && !isSameOrSubpath(kindRootCanon, canonicalKey(realDir))))

	if _, lstatErr := os.Lstat(rawSkillFile); lstatErr == nil {
		realSkillFile, realFileErr := filepath.EvalSymlinks(rawSkillFile)
		if realFileErr != nil {
			// Dangling or unreadable SKILL.md symlink: never editable.
			targetHint := rawSkillFile
			if broken, ok := readBrokenSymlinkTarget(rawSkillFile); ok {
				targetHint = displayCanonicalPath(broken)
				if inferred, ok := r.ownershipForPath(canonicalKey(broken)); ok {
					ownership = inferred
				}
			}
			return Match{
				Managed:           true,
				Kind:              "skill",
				ID:                skill.ID,
				Name:              skill.Name,
				Source:            skill.SourceID,
				Ownership:         ownership,
				Editable:          false,
				SourcePath:        sourcePath,
				SkillFile:         targetHint,
				RemoteURL:         remoteURL,
				ActiveProjections: projections,
				NextAction:        fmt.Sprintf("non-editable symlink conflict: %s is a broken symlink pointing to %s; repair or replace the symlink before editing", rawSkillFile, targetHint),
			}
		}
		dirAnchor := canonicalKey(skill.Path)
		if realDirErr == nil {
			dirAnchor = canonicalKey(realDir)
		}
		fileEscaped := !isSameOrSubpath(dirAnchor, canonicalKey(realSkillFile))
		if dirEscaped || fileEscaped {
			return r.buildEscapedSkillMatch(skill, rawSkillFile, realSkillFile, projections)
		}
		skillFile = rawSkillFile
	} else if dirEscaped {
		return r.buildEscapedSkillMatch(skill, skill.Path, realDir, projections)
	}

	next := skillNextAction(skill, ownership, skillFile, remoteURL, projections)

	return Match{
		Managed:           true,
		Kind:              "skill",
		ID:                skill.ID,
		Name:              skill.Name,
		Source:            skill.SourceID,
		Ownership:         ownership,
		Editable:          editable,
		SourcePath:        sourcePath,
		SkillFile:         skillFile,
		RemoteURL:         remoteURL,
		ActiveProjections: projections,
		NextAction:        next,
	}
}

func (r *Resolver) buildEscapedSkillMatch(skill catalog.Skill, rawEntry, realTarget string, projections []ActiveProjection) Match {
	targetKey := canonicalKey(realTarget)
	displayTarget := displayCanonicalPath(realTarget)
	skillFile := ""
	if info, err := os.Stat(realTarget); err == nil && !info.IsDir() {
		skillFile = displayTarget
	}

	if targetSkill, ok := r.findCatalogSkillByCanonPath(targetKey, skill.ID); ok {
		targetSrc, hasSrc := r.skillCatalog.Source(targetSkill.SourceID)
		targetOwner := OwnershipUnmanaged
		if hasSrc {
			targetOwner = ownershipForSourceKind(targetSrc.Kind)
		}
		remoteURL := ""
		if targetOwner == OwnershipVendor && hasSrc {
			remoteURL = readVendorRemoteURL(r.layout.Root, targetSrc.Path)
		}
		var next string
		switch targetOwner {
		case OwnershipVendor:
			if remoteURL != "" {
				next = fmt.Sprintf("non-editable symlink conflict: %s resolves to read-only vendor mirror %s (do not edit in place); submit changes upstream at %s and refresh with: rig sources update %s", rawEntry, targetSkill.ID, remoteURL, shellQuote(targetSkill.SourceID))
			} else {
				next = fmt.Sprintf("non-editable symlink conflict: %s resolves to read-only vendor mirror %s (do not edit in place); edit upstream and refresh with: rig sources update %s", rawEntry, targetSkill.ID, shellQuote(targetSkill.SourceID))
			}
		case OwnershipArchived:
			next = fmt.Sprintf("non-editable symlink conflict: %s resolves to archived read-only skill %s; create a local skill with: rig skills create <name>", rawEntry, targetSkill.ID)
		default:
			next = fmt.Sprintf("non-editable symlink conflict: %s escapes %s and points to %s (%s); resolve %s directly or replace the symlink", rawEntry, skill.Path, targetSkill.ID, displayTarget, shellQuote(targetSkill.ID))
		}
		return Match{
			Managed:           true,
			Kind:              "skill",
			ID:                skill.ID,
			Name:              skill.Name,
			Source:            targetSkill.SourceID,
			Ownership:         targetOwner,
			Editable:          false,
			SourcePath:        displayCanonicalPath(targetSkill.Path),
			SkillFile:         skillFile,
			RemoteURL:         remoteURL,
			ActiveProjections: projections,
			NextAction:        next,
		}
	}

	if targetSrc, ok := r.findCatalogSourceByCanonPath(targetKey, skill.SourceID); ok {
		targetOwner := ownershipForSourceKind(targetSrc.Kind)
		remoteURL := ""
		if targetOwner == OwnershipVendor {
			remoteURL = readVendorRemoteURL(r.layout.Root, targetSrc.Path)
		}
		var next string
		switch targetOwner {
		case OwnershipVendor:
			if remoteURL != "" {
				next = fmt.Sprintf("non-editable symlink conflict: %s resolves inside read-only vendor mirror %s (do not edit in place); submit changes upstream at %s and refresh with: rig sources update %s", rawEntry, targetSrc.ID, remoteURL, shellQuote(targetSrc.ID))
			} else {
				next = fmt.Sprintf("non-editable symlink conflict: %s resolves inside read-only vendor mirror %s (do not edit in place); edit upstream and refresh with: rig sources update %s", rawEntry, targetSrc.ID, shellQuote(targetSrc.ID))
			}
		case OwnershipArchived:
			next = fmt.Sprintf("non-editable symlink conflict: %s resolves inside archived read-only source %s; create a local skill with: rig skills create <name>", rawEntry, targetSrc.ID)
		default:
			next = fmt.Sprintf("non-editable symlink conflict: %s escapes %s into %s (%s); edit the target directly or replace the symlink", rawEntry, skill.Path, targetSrc.ID, displayTarget)
		}
		return Match{
			Managed:           true,
			Kind:              "skill",
			ID:                skill.ID,
			Name:              skill.Name,
			Source:            targetSrc.ID,
			Ownership:         targetOwner,
			Editable:          false,
			SourcePath:        displayCanonicalPath(targetSrc.Path),
			SkillFile:         skillFile,
			RemoteURL:         remoteURL,
			ActiveProjections: projections,
			NextAction:        next,
		}
	}

	ownership := OwnershipUnmanaged
	if inferred, ok := r.ownershipForPath(targetKey); ok {
		ownership = inferred
	}
	sourcePath := displayTarget
	if skillFile != "" {
		sourcePath = filepath.Dir(displayTarget)
	}
	return Match{
		Managed:           true,
		Kind:              "skill",
		ID:                skill.ID,
		Name:              skill.Name,
		Source:            skill.SourceID,
		Ownership:         ownership,
		Editable:          false,
		SourcePath:        sourcePath,
		SkillFile:         skillFile,
		ActiveProjections: projections,
		NextAction:        fmt.Sprintf("non-editable symlink conflict: %s escapes declared skill directory %s and resolves to %s", rawEntry, skill.Path, displayTarget),
	}
}

func (r *Resolver) ownershipForPath(canonKey string) (Ownership, bool) {
	skillsCanon := canonicalKey(r.layout.SkillsRoot())
	if !isSameOrSubpath(skillsCanon, canonKey) {
		return OwnershipUnmanaged, false
	}
	rel, err := filepath.Rel(skillsCanon, canonKey)
	if err != nil {
		return OwnershipUnmanaged, false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) == 0 {
		return OwnershipUnmanaged, false
	}
	switch parts[0] {
	case string(catalog.SourceVendor):
		return OwnershipVendor, true
	case string(catalog.SourceArchived):
		return OwnershipArchived, true
	case string(catalog.SourceLocal):
		return OwnershipLocal, true
	default:
		return OwnershipUnmanaged, false
	}
}

func (r *Resolver) buildSourceMatch(src catalog.Source) Match {
	ownership := ownershipForSourceKind(src.Kind)
	editable := ownership == OwnershipLocal
	remoteURL := ""
	if ownership == OwnershipVendor {
		remoteURL = readVendorRemoteURL(r.layout.Root, src.Path)
	}
	var next string
	switch ownership {
	case OwnershipVendor:
		if remoteURL != "" {
			next = fmt.Sprintf("read-only vendor mirror (do not edit in place); submit changes upstream at %s and refresh with: rig sources update %s", remoteURL, shellQuote(src.ID))
		} else {
			next = fmt.Sprintf("read-only vendor mirror (do not edit in place); edit upstream and refresh with: rig sources update %s", shellQuote(src.ID))
		}
	case OwnershipArchived:
		next = "archived reference-only source (read-only and cannot be enabled); create a new local skill with: rig skills create <name>"
	default:
		next = fmt.Sprintf("local source directory; edit skills directly under %s", src.Path)
	}
	return Match{
		Managed:           true,
		Kind:              "source",
		ID:                src.ID,
		Name:              filepath.Base(src.Path),
		Source:            src.ID,
		Ownership:         ownership,
		Editable:          editable,
		SourcePath:        src.Path,
		RemoteURL:         remoteURL,
		ActiveProjections: []ActiveProjection{},
		NextAction:        next,
	}
}

func (r *Resolver) buildUserResourceMatch(desc userresource.Descriptor, res userresource.Resource) Match {
	projs := []ActiveProjection{}
	scopes := []userresource.Scope{desc.DefaultScope}
	if desc.IsMultiScope() {
		scopes = []userresource.Scope{userresource.ScopeProject, userresource.ScopeGlobal}
	}
	for _, scope := range scopes {
		if scope == userresource.ScopeProject && r.projectRoot == "" {
			continue
		}
		if scope == userresource.ScopeGlobal && r.userHome == "" {
			continue
		}
		capKind, err := desc.CapabilityFor(scope)
		if err != nil {
			continue
		}
		for _, cid := range r.clients.IDsFor(capKind) {
			if !res.Supports(cid) {
				continue
			}
			state, err := r.userResMgr.StateAt(res, cid, scope)
			if err != nil || state != userresource.StateEnabled {
				continue
			}
			base := r.projectRoot
			if scope == userresource.ScopeGlobal {
				base = r.userHome
			}
			targetDir, err := desc.TargetDirAt(r.clients, base, cid, scope)
			if err != nil {
				continue
			}
			projs = append(projs, ActiveProjection{
				Client: string(cid),
				Scope:  string(scope),
				Mode:   "symlink",
				Path:   filepath.Join(targetDir, filepath.FromSlash(res.RelativePath)),
				Stale:  false,
			})
		}
	}
	return Match{
		Managed:           true,
		Kind:              string(desc.Kind),
		ID:                res.ID,
		Name:              filepath.Base(res.RelativePath),
		Ownership:         OwnershipLocal,
		Editable:          true,
		SourcePath:        res.SourcePath,
		ActiveProjections: projs,
		NextAction:        fmt.Sprintf("edit local %s source directly at %s", desc.Kind, res.SourcePath),
	}
}

func (r *Resolver) buildPromptMatch(group systemprompt.Group) Match {
	projs := []ActiveProjection{}
	if r.userHome != "" {
		if state, err := r.promptManager.State(group); err == nil && (state == systemprompt.StateEnabled || state == systemprompt.StateStale) {
			if targetDir, dirErr := r.clients.UserPromptTargetDir(r.userHome, group.Client); dirErr == nil {
				target := targetDir
				if group.EntryFile != "" {
					target = filepath.Join(targetDir, group.EntryFile)
				}
				projs = append(projs, ActiveProjection{
					Client: string(group.Client),
					Scope:  "global",
					Mode:   "symlink",
					Path:   target,
					Stale:  state == systemprompt.StateStale,
				})
			}
		}
	}
	sourceDir := filepath.Join(r.layout.SystemPromptsRoot(), group.ID)
	next := fmt.Sprintf("edit source files directly under %s", sourceDir)
	if group.Mode == client.PromptConcat {
		next = fmt.Sprintf("edit source files under %s (never edit generated files) and rebuild with: rig prompts build %s", sourceDir, shellQuote(group.ID))
	}
	return Match{
		Managed:           true,
		Kind:              "system-prompt",
		ID:                group.ID,
		Name:              group.ID,
		Ownership:         OwnershipLocal,
		Editable:          true,
		SourcePath:        sourceDir,
		ActiveProjections: projs,
		NextAction:        next,
	}
}

func (r *Resolver) buildHookBundleMatch(bundle hooks.Bundle) Match {
	projs := []ActiveProjection{}
	if r.userHome != "" {
		if bm, err := hooks.NewBundleManager(r.userHome, r.layout.Root, r.clients, ""); err == nil {
			for _, cid := range r.clients.IDsFor(client.CapabilityUserHooks) {
				state, sErr := bm.State(bundle.ID, cid)
				if sErr != nil || (state != hooks.BundleEnabled && state != hooks.BundleConflict) {
					continue
				}
				mode := "copy"
				targetPath := ""
				if t, adapter, uErr := r.clients.UserHooks(r.userHome, cid); uErr == nil {
					targetPath = t
					switch adapter {
					case client.UserHooksPiExtension:
						mode = "symlink"
						targetPath = filepath.Join(t, "rig-"+bundle.ID+".ts")
					case client.UserHooksAgyPluginDir:
						mode = "copy"
						targetPath = filepath.Join(t, "rig-"+bundle.ID)
					}
				}
				projs = append(projs, ActiveProjection{
					Client:   string(cid),
					Scope:    "global",
					Mode:     mode,
					Path:     targetPath,
					Stale:    false,
					Modified: state == hooks.BundleConflict,
				})
			}
		}
	}
	return Match{
		Managed:           true,
		Kind:              "hook-bundle",
		ID:                bundle.ID,
		Name:              bundle.ID,
		Ownership:         OwnershipLocal,
		Editable:          true,
		SourcePath:        bundle.Dir,
		ActiveProjections: projs,
		NextAction:        fmt.Sprintf("edit hook bundle source under %s (runtime policy via `rig hooks policy set --scope %s`)", bundle.Dir, shellQuote(bundle.ID)),
	}
}

func (r *Resolver) buildPluginMatch(manifest plugin.Plugin) Match {
	return Match{
		Managed:           true,
		Kind:              "plugin",
		ID:                manifest.ID,
		Name:              manifest.ID,
		Ownership:         OwnershipLocal,
		Editable:          true,
		SourcePath:        manifest.Path,
		ActiveProjections: []ActiveProjection{},
		NextAction:        fmt.Sprintf("edit plugin manifest at %s and validate with: rig plugins validate %s", manifest.Path, shellQuote(manifest.ID)),
	}
}

func (r *Resolver) buildMCPMatch(server mcp.Server) Match {
	projs := []ActiveProjection{}
	for _, scope := range []mcp.Scope{mcp.ScopeProject, mcp.ScopeGlobal} {
		if scope == mcp.ScopeProject && r.projectRoot == "" {
			continue
		}
		if scope == mcp.ScopeGlobal && r.userHome == "" {
			continue
		}
		capKind := client.CapabilityProjectMCP
		if scope == mcp.ScopeGlobal {
			capKind = client.CapabilityGlobalMCP
		}
		for _, cid := range r.clients.IDsFor(capKind) {
			state, err := r.mcpManager.StateAt(server.Name, cid, scope)
			if err != nil || (state != mcp.StateEnabled && state != mcp.StateDuplicate && state != mcp.StateConflict) {
				continue
			}
			var targetPath string
			if scope == mcp.ScopeProject {
				targetPath, _, _ = r.clients.MCPProjectFile(r.projectRoot, cid)
			} else {
				targetPath, _, _ = r.clients.MCPUserFile(r.userHome, cid)
			}
			projs = append(projs, ActiveProjection{
				Client:   string(cid),
				Scope:    string(scope),
				Mode:     "copy",
				Path:     targetPath,
				Stale:    false,
				Modified: state == mcp.StateConflict,
			})
		}
	}
	return Match{
		Managed:           true,
		Kind:              "mcp",
		ID:                server.Name,
		Name:              server.Name,
		Ownership:         OwnershipLocal,
		Editable:          true,
		SourcePath:        r.mcpCatalog.Path,
		ActiveProjections: projs,
		NextAction:        fmt.Sprintf("manage MCP server %s in %s via `rig mcp enable|disable|remove %s`", server.Name, r.mcpCatalog.Path, shellQuote(server.Name)),
	}
}

func (r *Resolver) skillActiveProjections(skill catalog.Skill) []ActiveProjection {
	projs := []ActiveProjection{}
	for _, scope := range []projection.Scope{projection.ScopeProject, projection.ScopeGlobal} {
		capKind := client.CapabilityProjectSkills
		if scope == projection.ScopeGlobal {
			capKind = client.CapabilityGlobalSkills
		}
		for _, cid := range r.clients.IDsFor(capKind) {
			info, active, err := r.projManager.ActiveProjectionAt(skill, cid, scope)
			if err != nil || !active {
				continue
			}
			projs = append(projs, ActiveProjection{
				Client:   string(info.Client),
				Scope:    string(info.Scope),
				Mode:     info.Mode,
				Path:     info.Path,
				Stale:    info.Stale,
				Modified: info.Modified,
			})
		}
	}
	sort.Slice(projs, func(i, j int) bool {
		if projs[i].Scope != projs[j].Scope {
			return projs[i].Scope < projs[j].Scope
		}
		if projs[i].Client != projs[j].Client {
			return projs[i].Client < projs[j].Client
		}
		return projs[i].Path < projs[j].Path
	})
	return projs
}

func skillNextAction(skill catalog.Skill, ownership Ownership, skillFile, remoteURL string, projs []ActiveProjection) string {
	switch ownership {
	case OwnershipVendor:
		if remoteURL != "" {
			return fmt.Sprintf("read-only vendor mirror (do not edit in place); submit changes upstream at %s and refresh with: rig sources update %s", remoteURL, shellQuote(skill.SourceID))
		}
		return fmt.Sprintf("read-only vendor mirror (do not edit in place); edit upstream and refresh with: rig sources update %s", shellQuote(skill.SourceID))
	case OwnershipArchived:
		return "archived reference-only skill (read-only and cannot be enabled); create a local skill with: rig skills create <name>"
	default:
		editTarget := skillFile
		if editTarget == "" {
			editTarget = skill.Path
		}
		var cleanCopyClients []string
		seenCleanClients := map[string]bool{}
		var modifiedCopyClients []string
		seenModifiedClients := map[string]bool{}
		var modifiedCopyPaths []string
		seenModifiedPaths := map[string]bool{}
		hasStale := false
		for _, p := range projs {
			if p.Mode != "copy" {
				continue
			}
			if p.Modified {
				if !seenModifiedClients[p.Client] {
					seenModifiedClients[p.Client] = true
					modifiedCopyClients = append(modifiedCopyClients, p.Client)
				}
				if p.Path != "" && !seenModifiedPaths[p.Path] {
					seenModifiedPaths[p.Path] = true
					modifiedCopyPaths = append(modifiedCopyPaths, p.Path)
				}
				continue
			}
			if !seenCleanClients[p.Client] {
				seenCleanClients[p.Client] = true
				cleanCopyClients = append(cleanCopyClients, p.Client)
			}
			if p.Stale {
				hasStale = true
			}
		}
		if len(modifiedCopyClients) > 0 {
			return fmt.Sprintf(
				"conflict: locally modified copy-mode projection at %s (%s); merge any wanted edits into %s, inspect with `rig doctor`, and remove or reconcile the modified copy before refreshing",
				strings.Join(modifiedCopyPaths, ", "),
				strings.Join(modifiedCopyClients, ", "),
				editTarget,
			)
		}
		if len(cleanCopyClients) > 0 {
			flagParts := make([]string, len(cleanCopyClients))
			for i, c := range cleanCopyClients {
				flagParts[i] = "--client " + c
			}
			refresh := fmt.Sprintf("rig skills enable %s %s", shellQuote(skill.ID), strings.Join(flagParts, " "))
			if hasStale {
				return fmt.Sprintf("edit local source at %s and refresh stale copy-mode projection(s) with: %s", editTarget, refresh)
			}
			return fmt.Sprintf("edit local source at %s, then refresh active copy-mode projection(s) with: %s", editTarget, refresh)
		}
		if len(projs) > 0 {
			return fmt.Sprintf("edit local source directly at %s (active symlink projections update automatically)", editTarget)
		}
		return fmt.Sprintf("edit local source directly at %s; enable with: rig skills enable %s --client <client>", editTarget, shellQuote(skill.ID))
	}
}

func ownershipForSourceKind(kind catalog.SourceKind) Ownership {
	switch kind {
	case catalog.SourceLocal:
		return OwnershipLocal
	case catalog.SourceVendor:
		return OwnershipVendor
	case catalog.SourceArchived:
		return OwnershipArchived
	default:
		return OwnershipUnmanaged
	}
}

func isSameOrSubpath(parent, child string) bool {
	if parent == "" || child == "" {
		return false
	}
	if parent == child {
		return true
	}
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func sortMatches(matches []Match) {
	sort.Slice(matches, func(i, j int) bool {
		// Prioritize matches with active projections first, then local before vendor/archived, then kind/id/path.
		ai := len(matches[i].ActiveProjections) > 0
		aj := len(matches[j].ActiveProjections) > 0
		if ai != aj {
			return ai
		}
		if matches[i].Kind != matches[j].Kind {
			return matches[i].Kind < matches[j].Kind
		}
		if matches[i].ID != matches[j].ID {
			return matches[i].ID < matches[j].ID
		}
		return matches[i].SourcePath < matches[j].SourcePath
	})
}

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:@+,-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
