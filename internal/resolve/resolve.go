package resolve

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/est7/agentrig/internal/catalog"
	"github.com/est7/agentrig/internal/client"
	"github.com/est7/agentrig/internal/hooks"
	"github.com/est7/agentrig/internal/mcp"
	"github.com/est7/agentrig/internal/plugin"
	"github.com/est7/agentrig/internal/projection"
	"github.com/est7/agentrig/internal/resource"
	"github.com/est7/agentrig/internal/systemprompt"
	"github.com/est7/agentrig/internal/userresource"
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
	Client string `json:"client"`
	Scope  string `json:"scope"`
	Mode   string `json:"mode"` // "symlink" or "copy"
	Path   string `json:"path"`
	Stale  bool   `json:"stale"`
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
}

// New constructs a read-only Resolver from cfg. Missing optional resource
// subdirectories (catalog.yaml, mcp/, hooks/, plugins/, system-prompts/, or
// even skills/ on an uninitialized HOME) are tolerated cleanly so path
// resolution and partial fixtures always work.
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

	if _, err := os.Stat(layout.SkillsRoot()); err == nil {
		loaded, loadErr := catalog.Load(layout.SkillsRoot(), clients)
		if loadErr != nil {
			return nil, loadErr
		}
		r.skillCatalog = loaded
		r.hasSkills = true
		r.projManager = projection.NewWithUserHome(cfg.ProjectRoot, cfg.UserHome, loaded)
	}

	if mcpCat, err := mcp.LoadCatalog(layout.MCPCatalogFile()); err == nil {
		r.mcpCatalog = mcpCat
		r.hasMCP = true
		r.mcpManager = mcp.NewManagerWithUserHome(cfg.ProjectRoot, cfg.UserHome, mcpCat, clients)
	}

	if prompts, err := systemprompt.Discover(layout.SystemPromptsRoot(), clients); err == nil {
		r.prompts = prompts
		r.hasPrompts = true
	}

	for _, desc := range userresource.Descriptors() {
		if ur, err := userresource.Discover(layout.UserResourceRoot(desc.Directory), desc.Kind, clients); err == nil {
			r.userResources[desc.Kind] = ur
		}
	}

	if bundles, err := hooks.LoadBundles(layout.Root); err == nil {
		r.hookBundles = bundles
	}

	if manifests, err := plugin.LoadAll(layout.PluginsRoot()); err == nil {
		r.plugins = manifests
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

	// 1. Filesystem path resolution when the query is path-shaped or exists on disk.
	if candidatePath, isPath := r.classifyAsPath(trimmed); isPath {
		match, ok, err := r.resolvePath(candidatePath)
		if err != nil {
			return Result{}, err
		}
		if !ok {
			return Result{}, fmt.Errorf("%w: %s", ErrNotFound, query)
		}
		return Result{
			Query:     query,
			QueryKind: QueryKindPath,
			Status:    StatusResolved,
			Matches:   []Match{match},
		}, nil
	}

	// 2. Exact catalog ID lookup across all resource kinds.
	if idMatches := r.resolveExactID(trimmed); len(idMatches) > 0 {
		status := StatusResolved
		if len(idMatches) > 1 {
			status = StatusAmbiguous
		}
		qKind := QueryKindID
		if !strings.Contains(trimmed, "/") && len(idMatches) > 1 {
			qKind = QueryKindName
		}
		return Result{
			Query:     query,
			QueryKind: qKind,
			Status:    status,
			Matches:   idMatches,
		}, nil
	}

	// 3. Short name lookup across Skills, sources, user resources, MCP, prompts,
	//    hook bundles, and plugins.
	if nameMatches := r.resolveByName(trimmed); len(nameMatches) > 0 {
		status := StatusResolved
		if len(nameMatches) > 1 {
			status = StatusAmbiguous
		}
		return Result{
			Query:     query,
			QueryKind: QueryKindName,
			Status:    status,
			Matches:   nameMatches,
		}, nil
	}

	return Result{}, fmt.Errorf("%w: %s", ErrNotFound, query)
}

func (r *Resolver) classifyAsPath(query string) (string, bool) {
	expanded := query
	explicitPath := false

	switch {
	case strings.HasPrefix(query, "~/") || query == "~":
		explicitPath = true
		if r.userHome != "" {
			if query == "~" {
				expanded = r.userHome
			} else {
				expanded = filepath.Join(r.userHome, query[2:])
			}
		}
	case filepath.IsAbs(query),
		strings.HasPrefix(query, "./"),
		strings.HasPrefix(query, "../"),
		query == ".",
		query == "..":
		explicitPath = true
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
	abs = filepath.Clean(abs)

	if _, err := os.Lstat(abs); err == nil {
		return abs, true
	}
	// If relative path did not exist under workingDir, also check under projectRoot
	// (for callers passing `--project <dir> resolve .agents/skills/demo`).
	if !filepath.IsAbs(expanded) && r.projectRoot != "" && r.projectRoot != r.workingDir {
		projAbs := filepath.Clean(filepath.Join(r.projectRoot, expanded))
		if _, err := os.Lstat(projAbs); err == nil {
			return projAbs, true
		}
	}
	if explicitPath {
		return abs, true
	}
	return "", false
}

func (r *Resolver) resolvePath(absPath string) (Match, bool, error) {
	info, err := os.Lstat(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Match{}, false, nil
		}
		return Match{}, false, err
	}

	// 1. Check if absPath (or any ancestor directory) is a managed copy carrying
	//    .rig-managed.json. This handles both `.agents/skills/demo` and files
	//    inside it like `.agents/skills/demo/SKILL.md`.
	if markerInfo, found := findAncestorManagedCopy(absPath, info); found && !markerInfo.Corrupt {
		key := canonicalKey(markerInfo.SourcePath)
		if match, ok := r.matchCanonicalSSOTPath(key); ok {
			return match, true, nil
		}
		if match, ok := r.matchOrphanedSSOTPath(key, markerInfo.SourcePath); ok {
			return match, true, nil
		}
	}

	// 2. Resolve symlinks (including intermediate symlinked projection dirs such as
	//    `.agents/skills/demo/SKILL.md` where `.agents/skills/demo` is a symlink).
	resolved, symErr := filepath.EvalSymlinks(absPath)
	if symErr == nil {
		key := canonicalKey(resolved)
		if match, ok := r.matchCanonicalSSOTPath(key); ok {
			return match, true, nil
		}
		if match, ok := r.matchGeneratedPromptPath(key); ok {
			return match, true, nil
		}
		return r.buildUnmanagedMatch(absPath, displayCanonicalPath(resolved), info), true, nil
	}

	// 3. Dangling symlink: Lstat succeeded, EvalSymlinks failed. Inspect the raw
	//    symlink target (or ancestor symlink) to detect orphaned SSOT links.
	if target, ok := readBrokenSymlinkTarget(absPath); ok {
		key := canonicalKey(target)
		if match, ok := r.matchCanonicalSSOTPath(key); ok {
			return match, true, nil
		}
		if match, ok := r.matchOrphanedSSOTPath(key, target); ok {
			return match, true, nil
		}
		return Match{
			Managed:           false,
			Kind:              "symlink",
			Name:              filepath.Base(absPath),
			Ownership:         OwnershipUnmanaged,
			Editable:          false,
			SourcePath:        displayCanonicalPath(target),
			ActiveProjections: []ActiveProjection{},
			NextAction:        fmt.Sprintf("dangling unmanaged symlink pointing outside AgentRig catalog (%s)", r.layout.Root),
		}, true, nil
	}

	return r.buildUnmanagedMatch(absPath, displayCanonicalPath(absPath), info), true, nil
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
	// 1. Skills (choose deepest matching skill directory so nested skills win).
	if r.hasSkills {
		var bestSkill *catalog.Skill
		bestLen := -1
		for _, src := range r.skillCatalog.Sources {
			for i := range src.Skills {
				skill := src.Skills[i]
				skillCanon := canonicalKey(skill.Path)
				if isSameOrSubpath(skillCanon, canonPath) && len(skillCanon) > bestLen {
					s := skill
					bestSkill = &s
					bestLen = len(skillCanon)
				}
			}
		}
		if bestSkill != nil {
			return r.buildSkillMatch(*bestSkill), true
		}

		// 2. Skill sources (e.g. resolving vendor/shared/owner/repo directory itself).
		var bestSource *catalog.Source
		bestSrcLen := -1
		for i := range r.skillCatalog.Sources {
			src := r.skillCatalog.Sources[i]
			srcCanon := canonicalKey(src.Path)
			if isSameOrSubpath(srcCanon, canonPath) && len(srcCanon) > bestSrcLen {
				s := src
				bestSource = &s
				bestSrcLen = len(srcCanon)
			}
		}
		if bestSource != nil {
			return r.buildSourceMatch(*bestSource), true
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

	if r.hasSkills {
		if skill, ok := r.skillCatalog.Skill(id); ok {
			matches = append(matches, r.buildSkillMatch(skill))
		}
		if src, ok := r.skillCatalog.Source(id); ok {
			// Avoid duplicating when a standalone local skill shares its source ID.
			if len(matches) == 0 {
				matches = append(matches, r.buildSourceMatch(src))
			}
		}
	}

	for _, desc := range userresource.Descriptors() {
		cat, ok := r.userResources[desc.Kind]
		if !ok {
			continue
		}
		if res, ok := cat.Resource(id); ok {
			matches = append(matches, r.buildUserResourceMatch(desc, res))
		}
	}

	if r.hasPrompts {
		if group, ok := r.prompts.Group(id); ok {
			matches = append(matches, r.buildPromptMatch(group))
		}
	}

	for _, bundle := range r.hookBundles {
		if bundle.ID == id {
			matches = append(matches, r.buildHookBundleMatch(bundle))
		}
	}

	for _, m := range r.plugins {
		if m.ID == id {
			matches = append(matches, r.buildPluginMatch(m))
		}
	}

	if r.hasMCP {
		if server, ok := r.mcpCatalog.Server(id); ok {
			matches = append(matches, r.buildMCPMatch(server))
		}
	}

	// If a single-segment query matched e.g. a bundle/plugin/mcp AND ALSO matches
	// skills by short name (e.g. a skill named "guard" alongside hook bundle "guard"),
	// include those skills too so ambiguity is surfaced instead of hidden!
	if !strings.Contains(id, "/") && r.hasSkills && len(matches) > 0 {
		seen := make(map[string]bool, len(matches))
		for _, m := range matches {
			seen[m.Kind+":"+m.ID] = true
		}
		for _, src := range r.skillCatalog.Sources {
			for _, skill := range src.Skills {
				if skill.Name == id && !seen["skill:"+skill.ID] {
					matches = append(matches, r.buildSkillMatch(skill))
				}
			}
		}
	}

	sortMatches(matches)
	return matches
}

func (r *Resolver) resolveByName(name string) []Match {
	var matches []Match
	seen := map[string]bool{}
	add := func(m Match) {
		key := m.Kind + ":" + m.ID + ":" + m.SourcePath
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
	skillFile := filepath.Join(skill.Path, "SKILL.md")
	if _, err := os.Stat(skillFile); err != nil {
		skillFile = ""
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
		SourcePath:        skill.Path,
		SkillFile:         skillFile,
		RemoteURL:         remoteURL,
		ActiveProjections: projections,
		NextAction:        next,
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
				if sErr != nil || state != hooks.BundleEnabled {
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
					Client: string(cid),
					Scope:  "global",
					Mode:   mode,
					Path:   targetPath,
					Stale:  false,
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
			if err != nil || state != mcp.StateEnabled {
				continue
			}
			var targetPath string
			if scope == mcp.ScopeProject {
				targetPath, _, _ = r.clients.MCPProjectFile(r.projectRoot, cid)
			} else {
				targetPath, _, _ = r.clients.MCPUserFile(r.userHome, cid)
			}
			projs = append(projs, ActiveProjection{
				Client: string(cid),
				Scope:  string(scope),
				Mode:   "copy",
				Path:   targetPath,
				Stale:  false,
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
				Client: string(info.Client),
				Scope:  string(info.Scope),
				Mode:   info.Mode,
				Path:   info.Path,
				Stale:  info.Stale,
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
		var copyClients []string
		hasStale := false
		for _, p := range projs {
			if p.Mode == "copy" {
				copyClients = append(copyClients, p.Client)
				if p.Stale {
					hasStale = true
				}
			}
		}
		if len(copyClients) > 0 {
			flagParts := make([]string, len(copyClients))
			for i, c := range copyClients {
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
