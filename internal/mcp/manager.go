package mcp

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/loaful/agentrig/internal/atomicfile"
	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/filelock"
)

const (
	defaultProjectFileMode os.FileMode = 0o644
	// User-global MCP configs (such as ~/.claude.json and ~/.codex/config.toml)
	// can hold credentials or environment references, so newly created global
	// files use owner-only permissions.
	defaultGlobalFileMode os.FileMode = 0o600
)

type Scope string

const (
	ScopeProject Scope = "project"
	ScopeGlobal  Scope = "global"
)

type State string

const (
	StateDisabled     State = "disabled"
	StateEnabled      State = "enabled"
	StateConflict     State = "conflict"
	StateIncompatible State = "incompatible"
	StateGlobal       State = "global"
	StateDuplicate    State = "duplicate"
)

type Operation struct {
	Server  string
	Client  client.ID
	Enabled bool
	Scope   Scope
}

type Conflict struct {
	Path   string
	Reason string
}

type ConflictError struct {
	Conflicts []Conflict
}

func (e *ConflictError) Error() string {
	parts := make([]string, 0, len(e.Conflicts))
	for _, conflict := range e.Conflicts {
		parts = append(parts, conflict.Path+": "+conflict.Reason)
	}
	return "MCP conflicts: " + strings.Join(parts, "; ")
}

type Manager struct {
	projectRoot string
	userHome    string
	catalog     Catalog
	clients     client.Registry
	beforeWrite func(string)
	writeFile   func(string, []byte, os.FileMode) error
}

func NewManager(projectRoot string, catalog Catalog, clients client.Registry) Manager {
	return NewManagerWithUserHome(projectRoot, "", catalog, clients)
}

func NewManagerWithUserHome(projectRoot, userHome string, catalog Catalog, clients client.Registry) Manager {
	return Manager{
		projectRoot: projectRoot,
		userHome:    userHome,
		catalog:     catalog,
		clients:     clients,
		writeFile:   atomicfile.Write,
	}
}

// CatalogPath returns the MCP catalog file path configured on this Manager.
func (m Manager) CatalogPath() string {
	return m.catalog.Path
}

func oppositeScope(scope Scope) Scope {
	if scope == ScopeGlobal {
		return ScopeProject
	}
	return ScopeGlobal
}

type clientScopeBinding struct {
	clientID  client.ID
	scope     Scope
	path      string
	format    client.MCPFormat
	canonical string
}

type canonicalScopeIndex struct {
	byCanonical map[string][]clientScopeBinding
	byClient    map[client.ID]map[Scope]clientScopeBinding
}

func (m Manager) buildCanonicalScopeIndex() canonicalScopeIndex {
	ids := m.clients.IDsFor(client.CapabilityMCP)
	index := canonicalScopeIndex{
		byCanonical: make(map[string][]clientScopeBinding, len(ids)*2),
		byClient:    make(map[client.ID]map[Scope]clientScopeBinding, len(ids)),
	}
	for _, id := range ids {
		for _, scope := range []Scope{ScopeProject, ScopeGlobal} {
			if !m.SupportsScope(id, scope) {
				continue
			}
			path, format, err := m.TargetFile(id, scope)
			if err != nil {
				continue
			}
			canonical, err := atomicfile.CanonicalPath(path)
			if err != nil {
				continue
			}
			binding := clientScopeBinding{
				clientID:  id,
				scope:     scope,
				path:      path,
				format:    format,
				canonical: canonical,
			}
			index.byCanonical[canonical] = append(index.byCanonical[canonical], binding)
			if index.byClient[id] == nil {
				index.byClient[id] = make(map[Scope]clientScopeBinding, 2)
			}
			index.byClient[id][scope] = binding
		}
	}
	return index
}

// relatedDualScopeClients returns all clients whose dual-scope configurations
// interact with an operation on (clientID, scope) at directCanonical. When
// includeOpposite is true, the client's opposite-scope target canonical path is
// expanded as well so reverse aliases on either scope are covered identically
// by TargetPathsForOps (locking) and verifyPostMergeState (conflict checks).
func (idx canonicalScopeIndex) relatedDualScopeClients(clientID client.ID, scope Scope, directCanonical string, includeOpposite bool) []client.ID {
	seen := make(map[client.ID]struct{}, 4)
	clients := make([]client.ID, 0, 4)
	addClient := func(id client.ID) {
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		clients = append(clients, id)
	}
	addClient(clientID)
	canons := []string{directCanonical}
	if includeOpposite {
		if opp, ok := idx.byClient[clientID][oppositeScope(scope)]; ok {
			canons = append(canons, opp.canonical)
		}
	}
	for _, canon := range canons {
		for _, binding := range idx.byCanonical[canon] {
			addClient(binding.clientID)
		}
	}
	return clients
}

func normalizeScope(scope Scope) (Scope, error) {
	switch scope {
	case "", ScopeProject:
		return ScopeProject, nil
	case ScopeGlobal:
		return ScopeGlobal, nil
	default:
		return "", fmt.Errorf("unknown MCP scope %q", scope)
	}
}

func (m Manager) defaultModeForTarget(scope Scope, targetPath string) (os.FileMode, error) {
	if scope == ScopeGlobal {
		return defaultGlobalFileMode, nil
	}
	if m.userHome != "" {
		targetCanonical, err := atomicfile.CanonicalPath(targetPath)
		if err != nil {
			return 0, fmt.Errorf("canonicalize MCP config %s: %w", targetPath, err)
		}
		for _, id := range m.clients.IDsFor(client.CapabilityGlobalMCP) {
			globalPath, _, err := m.clients.MCPUserFile(m.userHome, id)
			if err != nil {
				continue
			}
			globalCanonical, err := atomicfile.CanonicalPath(globalPath)
			if err == nil && targetCanonical == globalCanonical {
				return defaultGlobalFileMode, nil
			}
		}
	}
	return defaultProjectFileMode, nil
}

func conflictOwnerLabel(scope Scope) string {
	if scope == ScopeGlobal {
		return "global"
	}
	return "project"
}

func (m Manager) SupportsScope(clientID client.ID, scope Scope) bool {
	normalized, err := normalizeScope(scope)
	if err != nil {
		return false
	}
	if normalized == ScopeGlobal {
		return m.userHome != "" && m.clients.Supports(clientID, client.CapabilityGlobalMCP)
	}
	return m.projectRoot != "" && m.clients.Supports(clientID, client.CapabilityProjectMCP)
}

func (m Manager) TargetFile(clientID client.ID, scope Scope) (string, client.MCPFormat, error) {
	normalized, err := normalizeScope(scope)
	if err != nil {
		return "", "", err
	}
	if normalized == ScopeGlobal {
		if m.userHome == "" {
			return "", "", errors.New("global MCP scope requires a user home")
		}
		return m.clients.MCPUserFile(m.userHome, clientID)
	}
	if m.projectRoot == "" {
		return "", "", errors.New("project MCP scope requires a project root")
	}
	return m.clients.MCPProjectFile(m.projectRoot, clientID)
}

func (m Manager) State(serverName string, clientID client.ID) (State, error) {
	return m.StateAt(serverName, clientID, ScopeProject)
}

func (m Manager) StateAt(serverName string, clientID client.ID, scope Scope) (State, error) {
	normalized, err := normalizeScope(scope)
	if err != nil {
		return "", err
	}
	server, ok := m.catalog.Server(serverName)
	if !ok {
		return "", fmt.Errorf("unknown MCP server %q", serverName)
	}
	direct, err := m.directState(server, clientID, normalized)
	if err != nil {
		return "", err
	}
	if direct != StateDisabled && direct != StateEnabled {
		return direct, nil
	}
	if normalized == ScopeGlobal || !m.SupportsScope(clientID, ScopeGlobal) {
		return direct, nil
	}
	if same, err := m.sameResolvedTarget(clientID); err != nil {
		return "", err
	} else if same {
		return direct, nil
	}
	globalState, err := m.directState(server, clientID, ScopeGlobal)
	if err != nil {
		return "", err
	}
	if globalState == StateEnabled {
		switch direct {
		case StateDisabled:
			return StateGlobal, nil
		case StateEnabled:
			return StateDuplicate, nil
		default:
			return direct, nil
		}
	}
	return direct, nil
}

func (m Manager) directState(server Server, clientID client.ID, scope Scope) (State, error) {
	path, format, err := m.TargetFile(clientID, scope)
	if err != nil {
		return StateIncompatible, nil
	}
	expected, err := projectDefinition(format, server)
	if err != nil {
		return StateIncompatible, nil
	}
	resolved, err := atomicfile.Resolve(path)
	if err != nil {
		return "", err
	}
	data, exists, _, err := atomicfile.Read(resolved)
	if err != nil {
		return "", err
	}
	if !exists {
		return StateDisabled, nil
	}
	document, err := parseDocument(format, data)
	if err != nil {
		return "", fmt.Errorf("inspect %s: %w", path, err)
	}
	existing, exists, err := document.server(server.Name)
	if err != nil {
		return "", fmt.Errorf("inspect %s server %s: %w", path, server.Name, err)
	}
	if !exists {
		return StateDisabled, nil
	}
	if definitionsEqual(format, existing, expected) {
		return StateEnabled, nil
	}
	return StateConflict, nil
}

// ValidateConfig resolves clientID's target config file at scope, reads it if
// present, and validates that it parses cleanly as a supported MCP document.
// Missing files return (path, nil); corrupt or invalid files return (path, err).
func (m Manager) ValidateConfig(clientID client.ID, scope Scope) (string, error) {
	path, format, err := m.TargetFile(clientID, scope)
	if err != nil {
		return "", err
	}
	resolved, err := atomicfile.Resolve(path)
	if err != nil {
		return path, fmt.Errorf("resolve MCP config %s: %w", path, err)
	}
	data, exists, _, err := atomicfile.Read(resolved)
	if err != nil {
		return path, fmt.Errorf("read MCP config %s: %w", path, err)
	}
	if !exists {
		return path, nil
	}
	document, err := parseDocument(format, data)
	if err != nil {
		return path, fmt.Errorf("parse MCP config %s: %w", path, err)
	}
	if err := document.validate(); err != nil {
		return path, fmt.Errorf("validate MCP config %s: %w", path, err)
	}
	return path, nil
}

// sameResolvedTarget reports whether clientID's project and global MCP config
// paths resolve to the exact same canonical file (for example, when projectRoot
// is the user's home directory, a parent directory is symlinked, or paths alias
// on a case-insensitive filesystem).
func (m Manager) sameResolvedTarget(clientID client.ID) (bool, error) {
	if !m.SupportsScope(clientID, ScopeProject) || !m.SupportsScope(clientID, ScopeGlobal) {
		return false, nil
	}
	projectPath, _, err := m.TargetFile(clientID, ScopeProject)
	if err != nil {
		return false, nil
	}
	globalPath, _, err := m.TargetFile(clientID, ScopeGlobal)
	if err != nil {
		return false, nil
	}
	projectCanonical, err := atomicfile.CanonicalPath(projectPath)
	if err != nil {
		return false, err
	}
	globalCanonical, err := atomicfile.CanonicalPath(globalPath)
	if err != nil {
		return false, err
	}
	return projectCanonical == globalCanonical, nil
}

type filePlan struct {
	requestedPath     string
	requestedPaths    []string
	resolvedPath      string
	canonicalPath     string
	format            client.MCPFormat
	original          []byte
	originalMode      os.FileMode
	defaultMode       os.FileMode
	writtenMode       os.FileMode
	writtenParentInfo os.FileInfo
	writtenFileInfo   os.FileInfo
	existed           bool
	document          configDocument
	result            []byte
	changed           bool
	verifyOnly        bool
	targeted          bool
	createdDirs       []string
	rolledBack        bool
}

type aliasInvariant struct {
	projectPath string
	globalPath  string
	canonical   string
}

// PreparedApply is a validated, lock-free two-phase transaction over one or more
// MCP config files. Callers orchestrating across subsystems acquire
// filelock.WithExclusiveSet over the union of TargetPathsForOps before calling
// Prepare -> Verify -> Apply, and call Rollback if a later subsystem fails.
type PreparedApply struct {
	plans           []*filePlan
	committed       []*filePlan
	aliases         []aliasInvariant
	applied         bool
	catalogPath     string
	expectedServers map[string]Server
	beforeWrite     func(string)
	writeFile       func(string, []byte, os.FileMode) error
}

// TargetPaths returns the deduplicated resolved paths targeted or modified by
// this prepared transaction (excluding read-only cross-scope sentinel plans).
func (p *PreparedApply) TargetPaths() []string {
	if p == nil || len(p.plans) == 0 {
		return nil
	}
	paths := make([]string, 0, len(p.plans))
	for _, plan := range p.plans {
		if !plan.targeted && !plan.changed {
			continue
		}
		paths = append(paths, plan.resolvedPath)
	}
	return paths
}

// ReadOnlyTargetPaths returns the deduplicated requested and resolved paths of
// participating read-only plans (such as verifyOnly opposite-scope sentinel
// plans) and aliased project/global endpoints that are not included in
// TargetPaths.
func (p *PreparedApply) ReadOnlyTargetPaths() []string {
	if p == nil || (len(p.plans) == 0 && len(p.aliases) == 0) {
		return nil
	}
	seen := make(map[string]struct{}, len(p.plans)*2+len(p.aliases)*2)
	for _, plan := range p.plans {
		if plan.targeted || plan.changed {
			seen[plan.resolvedPath] = struct{}{}
		}
	}
	var paths []string
	addPath := func(path string) {
		if path == "" {
			return
		}
		if _, ok := seen[path]; ok {
			return
		}
		seen[path] = struct{}{}
		paths = append(paths, path)
	}
	for _, plan := range p.plans {
		if plan.targeted || plan.changed {
			if len(plan.requestedPaths) > 1 {
				for _, reqPath := range plan.requestedPaths {
					addPath(reqPath)
				}
			}
			continue
		}
		for _, reqPath := range plan.requestedPaths {
			addPath(reqPath)
		}
		addPath(plan.resolvedPath)
	}
	for _, alias := range p.aliases {
		addPath(alias.projectPath)
		addPath(alias.globalPath)
	}
	return paths
}

// Changed reports whether Apply will write at least one modified MCP config file.
func (p *PreparedApply) Changed() bool {
	if p == nil {
		return false
	}
	for _, plan := range p.plans {
		if plan.changed && !bytes.Equal(plan.original, plan.result) {
			return true
		}
	}
	return false
}

func cloneServer(server Server) Server {
	server.Args = append([]string(nil), server.Args...)
	server.Env = cloneStrings(server.Env)
	server.Headers = cloneStrings(server.Headers)
	return server
}

func serversEqual(a, b Server) bool {
	return a.Name == b.Name &&
		a.Transport == b.Transport &&
		a.Command == b.Command &&
		a.CWD == b.CWD &&
		a.URL == b.URL &&
		slices.Equal(a.Args, b.Args) &&
		maps.Equal(a.Env, b.Env) &&
		maps.Equal(a.Headers, b.Headers)
}

type catalogAliasGuard struct {
	catalogPath     string
	resolved        string
	canonical       string
	parentCanonical string
	baseName        string
	stat            os.FileInfo
	hasStat         bool
	linkStat        os.FileInfo
	hasLinkStat     bool
}

func newCatalogAliasGuard(catalogPath string) (*catalogAliasGuard, error) {
	if catalogPath == "" {
		return nil, nil
	}
	resolved, _, err := atomicfile.ResolveChain(catalogPath)
	if err != nil {
		return nil, fmt.Errorf("resolve MCP catalog %s: %w", catalogPath, err)
	}
	canonical, err := atomicfile.CanonicalPath(resolved)
	if err != nil {
		return nil, fmt.Errorf("canonicalize MCP catalog %s: %w", catalogPath, err)
	}
	var parentCanonical string
	if parent, err := atomicfile.CanonicalPath(filepath.Dir(catalogPath)); err == nil {
		parentCanonical = parent
	}
	stat, statErr := os.Stat(resolved)
	linkStat, linkErr := os.Lstat(catalogPath)
	return &catalogAliasGuard{
		catalogPath:     catalogPath,
		resolved:        resolved,
		canonical:       canonical,
		parentCanonical: parentCanonical,
		baseName:        filepath.Base(catalogPath),
		stat:            stat,
		hasStat:         statErr == nil,
		linkStat:        linkStat,
		hasLinkStat:     linkErr == nil,
	}, nil
}

func (g *catalogAliasGuard) matchesPath(candidate string) bool {
	if g == nil {
		return false
	}
	if canon, err := atomicfile.CanonicalPath(candidate); err == nil && canon == g.canonical {
		return true
	}
	if g.parentCanonical != "" && filepath.Base(candidate) == g.baseName {
		if parent, err := atomicfile.CanonicalPath(filepath.Dir(candidate)); err == nil && parent == g.parentCanonical {
			return true
		}
	}
	if g.hasStat {
		if st, err := os.Stat(candidate); err == nil && os.SameFile(st, g.stat) {
			return true
		}
	}
	if g.hasLinkStat {
		if lst, err := os.Lstat(candidate); err == nil && os.SameFile(lst, g.linkStat) {
			return true
		}
	}
	return false
}

func (g *catalogAliasGuard) checkTarget(targetPath string) error {
	if g == nil || targetPath == "" {
		return nil
	}
	resolved, hops, err := atomicfile.ResolveChain(targetPath)
	if err != nil {
		return fmt.Errorf("resolve MCP config %s: %w", targetPath, err)
	}
	if g.matchesPath(targetPath) {
		return fmt.Errorf("MCP config %s aliases MCP catalog %s", targetPath, g.catalogPath)
	}
	if g.matchesPath(resolved) {
		return fmt.Errorf("MCP config %s resolves to MCP catalog %s", targetPath, g.catalogPath)
	}
	for _, hop := range hops {
		if g.matchesPath(hop) {
			return fmt.Errorf("MCP config %s traverses MCP catalog %s via %s", targetPath, g.catalogPath, hop)
		}
	}
	return nil
}

func (p *PreparedApply) verifyCatalog() error {
	if p == nil || p.catalogPath == "" {
		return nil
	}
	if len(p.expectedServers) == 0 && len(p.plans) == 0 {
		return nil
	}
	guard, err := newCatalogAliasGuard(p.catalogPath)
	if err != nil {
		return err
	}
	for _, plan := range p.plans {
		for _, reqPath := range plan.requestedPaths {
			if err := guard.checkTarget(reqPath); err != nil {
				return err
			}
		}
		if err := guard.checkTarget(plan.resolvedPath); err != nil {
			return err
		}
	}
	if len(p.expectedServers) == 0 {
		return nil
	}
	liveCatalog, err := LoadCatalog(p.catalogPath)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(p.expectedServers))
	for name := range p.expectedServers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		liveServer, ok := liveCatalog.Server(name)
		if !ok {
			return fmt.Errorf("unknown MCP server %q", name)
		}
		if !serversEqual(liveServer, p.expectedServers[name]) {
			return fmt.Errorf("MCP server %q definition changed in catalog %s during operation", name, p.catalogPath)
		}
	}
	return nil
}

func (p *PreparedApply) verifyAliases() error {
	if p == nil || len(p.aliases) == 0 {
		return nil
	}
	for _, alias := range p.aliases {
		projCanon, err := atomicfile.CanonicalPath(alias.projectPath)
		if err != nil {
			return fmt.Errorf("MCP config alias changed during operation: %s: %w", alias.projectPath, err)
		}
		if projCanon != alias.canonical {
			return fmt.Errorf("MCP config alias changed during operation: %s now leads to %s, not %s", alias.projectPath, projCanon, alias.canonical)
		}
		globCanon, err := atomicfile.CanonicalPath(alias.globalPath)
		if err != nil {
			return fmt.Errorf("MCP config alias changed during operation: %s: %w", alias.globalPath, err)
		}
		if globCanon != alias.canonical {
			return fmt.Errorf("MCP config alias changed during operation: %s now leads to %s, not %s", alias.globalPath, globCanon, alias.canonical)
		}
	}
	return nil
}

// Verify checks that every file participating in this prepared transaction
// still has the exact target, bytes, and permissions observed during Prepare,
// that aliased project/global scopes remain pointed at the same canonical file,
// that no participating config path aliases the catalog, and that both enabled
// and disabled servers in the batch still match their full Server definitions
// in the live catalog on disk.
func (p *PreparedApply) Verify() error {
	if p == nil {
		return nil
	}
	if err := p.verifyCatalog(); err != nil {
		return err
	}
	if err := p.verifyAliases(); err != nil {
		return err
	}
	for _, plan := range p.plans {
		if err := verifyUnchanged(plan); err != nil {
			return err
		}
	}
	return nil
}

func (p *PreparedApply) verifyPending(committed map[*filePlan]bool) error {
	if err := p.verifyCatalog(); err != nil {
		return err
	}
	if err := p.verifyAliases(); err != nil {
		return err
	}
	for _, plan := range p.plans {
		if committed[plan] {
			if err := verifyCommitted(plan); err != nil {
				return err
			}
			continue
		}
		if err := verifyUnchanged(plan); err != nil {
			return err
		}
	}
	return nil
}

func (p *PreparedApply) failWithRollback(err error) error {
	if rollbackErr := p.Rollback(); rollbackErr != nil {
		return errors.Join(err, rollbackErr)
	}
	return err
}

// Apply writes every changed file atomically, rolling back any files already
// written in this call if a later verification or write fails.
func (p *PreparedApply) Apply() error {
	if p == nil || len(p.plans) == 0 {
		return nil
	}
	if p.applied {
		return errors.New("prepared MCP apply already executed")
	}
	if err := p.Verify(); err != nil {
		return err
	}

	writeFile := p.writeFile
	if writeFile == nil {
		writeFile = atomicfile.Write
	}

	committed := make(map[*filePlan]bool, len(p.plans))
	for _, plan := range p.plans {
		if !plan.changed || bytes.Equal(plan.original, plan.result) {
			continue
		}
		if p.beforeWrite != nil {
			p.beforeWrite(plan.requestedPath)
		}
		if err := p.verifyPending(committed); err != nil {
			return p.failWithRollback(err)
		}
		created, err := atomicfile.EnsureParentDirectory(filepath.Dir(plan.resolvedPath))
		if err != nil {
			return p.failWithRollback(err)
		}
		plan.createdDirs = created
		mode := plan.originalMode
		if !plan.existed {
			mode = plan.defaultMode
			if mode == 0 {
				mode = defaultProjectFileMode
			}
		}
		if err := writeFile(plan.resolvedPath, plan.result, mode); err != nil {
			writeErr := fmt.Errorf("write MCP config %s: %w", plan.requestedPath, err)
			if dirErr := atomicfile.RemoveDirectoriesStrict(created); dirErr != nil {
				writeErr = errors.Join(writeErr, dirErr)
			}
			return p.failWithRollback(writeErr)
		}
		plan.writtenMode = atomicfile.NormalizePerm(mode)
		p.committed = append(p.committed, plan)
		committed[plan] = true
		parentInfo, statErr := os.Stat(filepath.Dir(plan.resolvedPath))
		if statErr != nil {
			return p.failWithRollback(fmt.Errorf("inspect written MCP config parent %s: %w", plan.requestedPath, statErr))
		}
		fileInfo, lstatErr := os.Lstat(plan.resolvedPath)
		if lstatErr != nil {
			return p.failWithRollback(fmt.Errorf("inspect written MCP config %s: %w", plan.requestedPath, lstatErr))
		}
		plan.writtenParentInfo = parentInfo
		plan.writtenFileInfo = fileInfo
	}
	if len(committed) > 0 {
		if err := p.verifyPending(committed); err != nil {
			return p.failWithRollback(err)
		}
	}
	p.applied = true
	return nil
}

// Rollback restores every file committed by Apply in reverse order. It refuses
// to overwrite any file modified externally after Apply and is safe to call
// more than once.
func (p *PreparedApply) Rollback() error {
	if p == nil || len(p.committed) == 0 {
		return nil
	}
	return rollbackPlans(p.committed)
}

// TargetPathsForOps returns the deduplicated, sorted set of config file paths
// that Apply/Prepare may read or write for operations, including the opposite
// scope's path when enabling in global scope (auto-promotion) or project scope
// (mutual-exclusion preflight). Callers use this to acquire
// filelock.WithExclusiveSet before calling Prepare.
func (m Manager) TargetPathsForOps(operations []Operation) ([]string, error) {
	if len(operations) == 0 {
		return nil, nil
	}
	index := m.buildCanonicalScopeIndex()
	seen := make(map[string]struct{}, len(operations)*2)
	paths := make([]string, 0, len(operations)*2)
	addPath := func(path string) {
		clean := filepath.Clean(path)
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		paths = append(paths, clean)
	}
	if m.catalog.Path != "" {
		addPath(m.catalog.Path)
	}

	for _, operation := range operations {
		scope, err := normalizeScope(operation.Scope)
		if err != nil {
			return nil, err
		}
		path, _, err := m.TargetFile(operation.Client, scope)
		if err != nil {
			return nil, err
		}
		addPath(path)
		if operation.Enabled && m.SupportsScope(operation.Client, oppositeScope(scope)) {
			if oppPath, _, oppErr := m.TargetFile(operation.Client, oppositeScope(scope)); oppErr == nil {
				addPath(oppPath)
			}
		}
		canon, err := atomicfile.CanonicalPath(path)
		if err != nil {
			continue
		}
		for _, relatedClient := range index.relatedDualScopeClients(operation.Client, scope, canon, operation.Enabled) {
			for _, s := range []Scope{ScopeProject, ScopeGlobal} {
				if binding, ok := index.byClient[relatedClient][s]; ok {
					addPath(binding.path)
				}
			}
		}
	}
	sort.Strings(paths)
	return paths, nil
}

// Apply executes operations atomically under exclusive inter-process file locks
// acquired in deterministic canonical path order.
func (m Manager) Apply(operations []Operation) error {
	_, err := m.ApplyWithResult(operations)
	return err
}

// ApplyWithResult executes operations atomically and reports whether at least
// one client MCP configuration file changed.
func (m Manager) ApplyWithResult(operations []Operation) (bool, error) {
	if len(operations) == 0 {
		return false, nil
	}
	lockTargets, err := m.TargetPathsForOps(operations)
	if err != nil {
		return false, err
	}
	changed := false
	err = filelock.WithExclusiveSet(lockTargets, func() error {
		prepared, err := m.Prepare(operations)
		if err != nil {
			return err
		}
		if err := prepared.Verify(); err != nil {
			return err
		}
		changed = prepared.Changed()
		return prepared.Apply()
	})
	return changed, err
}

func opKey(scope Scope, clientID client.ID, server string) string {
	return string(scope) + "\x00" + string(clientID) + "\x00" + server
}

// Prepare validates, plans, renders, and verifies operations without acquiring
// file locks or writing to disk. External multi-subsystem coordinators call
// Prepare inside their own filelock.WithExclusiveSet.
func (m Manager) Prepare(operations []Operation) (*PreparedApply, error) {
	if len(operations) == 0 {
		return &PreparedApply{beforeWrite: m.beforeWrite, writeFile: m.writeFile}, nil
	}

	unique := make(map[string]Operation, len(operations))
	conflicts := make([]Conflict, 0)
	for _, operation := range operations {
		scope, err := normalizeScope(operation.Scope)
		if err != nil {
			return nil, err
		}
		operation.Scope = scope
		key := opKey(scope, operation.Client, operation.Server)
		if previous, exists := unique[key]; exists && previous.Enabled != operation.Enabled {
			conflicts = append(conflicts, Conflict{Path: operation.Server, Reason: "operation requests both enabled and disabled"})
			continue
		}
		unique[key] = operation
	}
	for _, operation := range unique {
		if operation.Scope == ScopeGlobal && operation.Enabled {
			if projOp, exists := unique[opKey(ScopeProject, operation.Client, operation.Server)]; exists && projOp.Enabled {
				conflicts = append(conflicts, Conflict{
					Path:   operation.Server,
					Reason: fmt.Sprintf("server %q cannot be enabled in both global and project scope", operation.Server),
				})
			}
		}
	}
	if len(conflicts) > 0 {
		return nil, &ConflictError{Conflicts: conflicts}
	}

	ordered := make([]Operation, 0, len(unique))
	for _, operation := range unique {
		ordered = append(ordered, operation)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Scope != ordered[j].Scope {
			return ordered[i].Scope < ordered[j].Scope
		}
		if ordered[i].Client != ordered[j].Client {
			return ordered[i].Client < ordered[j].Client
		}
		return ordered[i].Server < ordered[j].Server
	})

	liveCatalog := m.catalog
	var catalogGuard *catalogAliasGuard
	if m.catalog.Path != "" {
		reloaded, err := LoadCatalog(m.catalog.Path)
		if err != nil {
			return nil, err
		}
		liveCatalog = reloaded
		catalogGuard, err = newCatalogAliasGuard(m.catalog.Path)
		if err != nil {
			return nil, err
		}
	}

	expectedServers := make(map[string]Server)
	plans := make(map[string]*filePlan)
	explicitIntents := make(map[intentKey]*fileServerIntent, len(ordered))
	appliedOps := make([]appliedOperation, 0, len(ordered))
	var aliases []aliasInvariant
	addAlias := func(projectPath, globalPath, canonical string) {
		for _, existing := range aliases {
			if existing.projectPath == projectPath && existing.globalPath == globalPath {
				return
			}
		}
		aliases = append(aliases, aliasInvariant{
			projectPath: projectPath,
			globalPath:  globalPath,
			canonical:   canonical,
		})
	}
	for _, operation := range ordered {
		server, ok := liveCatalog.Server(operation.Server)
		if !ok {
			return nil, fmt.Errorf("unknown MCP server %q", operation.Server)
		}
		if _, recorded := expectedServers[operation.Server]; !recorded {
			expectedServers[operation.Server] = cloneServer(server)
		}
		path, format, err := m.TargetFile(operation.Client, operation.Scope)
		if err != nil {
			return nil, err
		}
		expected, err := projectDefinition(format, server)
		if err != nil {
			return nil, fmt.Errorf("MCP server %s is incompatible with %s: %w", operation.Server, operation.Client, err)
		}

		// Record the opposite-scope sentinel plan and alias invariant when
		// enabling in project scope; actual mutual-exclusion conflict rejection
		// is deferred to checkPostMergeMutualExclusion over the final plans.
		if operation.Scope == ScopeProject && operation.Enabled && m.SupportsScope(operation.Client, ScopeGlobal) {
			if err := m.checkGlobalMutualExclusion(operation, server, plans, addAlias, catalogGuard); err != nil {
				return nil, err
			}
		}

		defaultMode, err := m.defaultModeForTarget(operation.Scope, path)
		if err != nil {
			return nil, err
		}
		plan, err := loadPlan(path, format, defaultMode, plans, catalogGuard)
		if err != nil {
			return nil, err
		}
		plan.targeted = true
		existing, exists, err := plan.document.server(operation.Server)
		if err != nil {
			return nil, fmt.Errorf("inspect %s server %s: %w", path, operation.Server, err)
		}
		if exists && !definitionsEqual(format, existing, expected) {
			conflicts = append(conflicts, Conflict{
				Path:   path,
				Reason: fmt.Sprintf("server %q has a different %s-owned definition", operation.Server, conflictOwnerLabel(operation.Scope)),
			})
			continue
		}
		key := intentKey{canonicalPath: plan.canonicalPath, server: operation.Server}
		intent := explicitIntents[key]
		if intent == nil {
			intent = &fileServerIntent{}
			explicitIntents[key] = intent
		}
		if operation.Enabled {
			intent.wantEnabled = true
		} else {
			intent.wantDisabled = true
		}
		appliedOps = append(appliedOps, appliedOperation{
			operation:     operation,
			server:        server,
			requestedPath: path,
			format:        format,
			expected:      expected,
			plan:          plan,
		})
		switch {
		case operation.Enabled && !exists:
			if err := plan.document.add(operation.Server, expected); err != nil {
				return nil, fmt.Errorf("plan MCP enable in %s: %w", path, err)
			}
			plan.changed = true
		case !operation.Enabled && exists:
			if err := plan.document.remove(operation.Server); err != nil {
				return nil, fmt.Errorf("plan MCP disable in %s: %w", path, err)
			}
			plan.changed = true
		}
	}
	index := m.buildCanonicalScopeIndex()
	if len(conflicts) == 0 {
		// Auto-promotion runs after all explicit operations so client ordering
		// cannot mask an explicit enable/disable targeting an aliased file.
		for _, item := range appliedOps {
			if item.operation.Scope == ScopeGlobal && item.operation.Enabled && m.SupportsScope(item.operation.Client, ScopeProject) {
				item.plan.verifyOnly = true
				conflict, err := m.planAutoPromotion(item.operation, item.server, plans, explicitIntents, index, addAlias, catalogGuard)
				if err != nil {
					return nil, err
				}
				if conflict != nil {
					conflicts = append(conflicts, *conflict)
				}
			}
		}
	}
	if len(conflicts) == 0 {
		postConflicts, err := m.verifyPostMergeState(appliedOps, explicitIntents, plans, index, addAlias, catalogGuard)
		if err != nil {
			return nil, err
		}
		conflicts = append(conflicts, postConflicts...)
	}
	if len(conflicts) > 0 {
		return nil, &ConflictError{Conflicts: conflicts}
	}
	m.recordCanonicalPlanAliases(plans, index, addAlias)

	planOrder := make([]string, 0, len(plans))
	for key := range plans {
		planOrder = append(planOrder, key)
	}
	sort.Strings(planOrder)

	orderedPlans := make([]*filePlan, 0, len(planOrder))
	for _, key := range planOrder {
		plan := plans[key]
		if plan.changed {
			result, err := plan.document.bytes()
			if err != nil {
				return nil, fmt.Errorf("render MCP config %s: %w", plan.requestedPath, err)
			}
			plan.result = result
		}
		orderedPlans = append(orderedPlans, plan)
	}

	prepared := &PreparedApply{
		plans:           orderedPlans,
		aliases:         aliases,
		catalogPath:     m.catalog.Path,
		expectedServers: expectedServers,
		beforeWrite:     m.beforeWrite,
		writeFile:       m.writeFile,
	}
	if err := prepared.Verify(); err != nil {
		return nil, err
	}
	return prepared, nil
}

type scopeTarget struct {
	path      string
	canonical string
	format    client.MCPFormat
	expected  map[string]any
}

func (m Manager) resolveDualScopeTargets(clientID client.ID, server Server, addAlias func(string, string, string), catalogGuard *catalogAliasGuard) (projectTarget, globalTarget scopeTarget, sameTarget, ok bool, err error) {
	projectPath, projectFormat, err := m.TargetFile(clientID, ScopeProject)
	if err != nil {
		return scopeTarget{}, scopeTarget{}, false, false, nil
	}
	globalPath, globalFormat, err := m.TargetFile(clientID, ScopeGlobal)
	if err != nil {
		return scopeTarget{}, scopeTarget{}, false, false, nil
	}
	if err := catalogGuard.checkTarget(projectPath); err != nil {
		return scopeTarget{}, scopeTarget{}, false, false, err
	}
	if err := catalogGuard.checkTarget(globalPath); err != nil {
		return scopeTarget{}, scopeTarget{}, false, false, err
	}
	projectExpected, err := projectDefinition(projectFormat, server)
	if err != nil {
		return scopeTarget{}, scopeTarget{}, false, false, nil
	}
	globalExpected, err := projectDefinition(globalFormat, server)
	if err != nil {
		return scopeTarget{}, scopeTarget{}, false, false, nil
	}
	projectCanonical, err := atomicfile.CanonicalPath(projectPath)
	if err != nil {
		return scopeTarget{}, scopeTarget{}, false, false, fmt.Errorf("resolve MCP config %s: %w", projectPath, err)
	}
	globalCanonical, err := atomicfile.CanonicalPath(globalPath)
	if err != nil {
		return scopeTarget{}, scopeTarget{}, false, false, fmt.Errorf("resolve MCP config %s: %w", globalPath, err)
	}
	if projectCanonical == globalCanonical {
		addAlias(projectPath, globalPath, projectCanonical)
		return scopeTarget{}, scopeTarget{}, true, true, nil
	}
	projectTarget = scopeTarget{
		path:      projectPath,
		canonical: projectCanonical,
		format:    projectFormat,
		expected:  projectExpected,
	}
	globalTarget = scopeTarget{
		path:      globalPath,
		canonical: globalCanonical,
		format:    globalFormat,
		expected:  globalExpected,
	}
	return projectTarget, globalTarget, false, true, nil
}

func planHasCatalogServer(plan *filePlan, path string, format client.MCPFormat, serverName string, expected map[string]any) (bool, error) {
	if !plan.existed && !plan.changed {
		return false, nil
	}
	existing, exists, err := plan.document.server(serverName)
	if err != nil {
		return false, fmt.Errorf("inspect %s server %s: %w", path, serverName, err)
	}
	return exists && definitionsEqual(format, existing, expected), nil
}

type intentKey struct {
	canonicalPath string
	server        string
}

type fileServerIntent struct {
	wantEnabled  bool
	wantDisabled bool
}

type appliedOperation struct {
	operation     Operation
	server        Server
	requestedPath string
	format        client.MCPFormat
	expected      map[string]any
	plan          *filePlan
}

func (m Manager) checkGlobalMutualExclusion(operation Operation, server Server, plans map[string]*filePlan, addAlias func(string, string, string), catalogGuard *catalogAliasGuard) error {
	_, glob, sameTarget, ok, err := m.resolveDualScopeTargets(operation.Client, server, addAlias, catalogGuard)
	if err != nil || !ok || sameTarget {
		return err
	}
	globalPlan, err := loadPlan(glob.path, glob.format, defaultGlobalFileMode, plans, catalogGuard)
	if err != nil {
		return err
	}
	globalPlan.verifyOnly = true
	return nil
}

func (m Manager) recordCanonicalPlanAliases(plans map[string]*filePlan, index canonicalScopeIndex, addAlias func(string, string, string)) {
	keys := make([]string, 0, len(plans))
	for key, plan := range plans {
		if plan.targeted || plan.changed {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		plan := plans[key]
		bindings := index.byCanonical[plan.canonicalPath]
		if len(bindings) < 2 {
			continue
		}
		byClient := make(map[client.ID]map[Scope]clientScopeBinding, len(bindings))
		for _, binding := range bindings {
			if byClient[binding.clientID] == nil {
				byClient[binding.clientID] = make(map[Scope]clientScopeBinding, 2)
			}
			byClient[binding.clientID][binding.scope] = binding
		}
		for _, binding := range bindings {
			if scopes := byClient[binding.clientID]; len(scopes) == 2 && binding.scope == ScopeProject {
				addAlias(scopes[ScopeProject].path, scopes[ScopeGlobal].path, plan.canonicalPath)
			}
		}
		for _, binding := range bindings {
			if binding.path == plan.requestedPath {
				continue
			}
			if scopes := byClient[binding.clientID]; len(scopes) == 2 {
				continue
			}
			addAlias(plan.requestedPath, binding.path, plan.canonicalPath)
		}
	}
}

func (m Manager) verifyPostMergeState(
	appliedOps []appliedOperation,
	explicitIntents map[intentKey]*fileServerIntent,
	plans map[string]*filePlan,
	index canonicalScopeIndex,
	addAlias func(string, string, string),
	catalogGuard *catalogAliasGuard,
) ([]Conflict, error) {
	var conflicts []Conflict
	checked := make(map[string]struct{}, len(appliedOps))
	checkClientServer := func(clientID client.ID, server Server) error {
		if !m.SupportsScope(clientID, ScopeProject) || !m.SupportsScope(clientID, ScopeGlobal) {
			return nil
		}
		pairKey := string(clientID) + "\x00" + server.Name
		if _, seen := checked[pairKey]; seen {
			return nil
		}
		checked[pairKey] = struct{}{}
		conflict, err := m.checkPostMergeMutualExclusion(clientID, server, plans, addAlias, catalogGuard)
		if err != nil {
			return err
		}
		if conflict != nil {
			conflicts = append(conflicts, *conflict)
		}
		return nil
	}
	for _, item := range appliedOps {
		if !item.operation.Enabled {
			continue
		}
		for _, relatedClient := range index.relatedDualScopeClients(item.operation.Client, item.operation.Scope, item.plan.canonicalPath, true) {
			if err := checkClientServer(relatedClient, item.server); err != nil {
				return nil, err
			}
		}
	}
	reportedContradiction := make(map[intentKey]bool)
	for _, item := range appliedOps {
		key := intentKey{canonicalPath: item.plan.canonicalPath, server: item.operation.Server}
		if intent := explicitIntents[key]; intent != nil && intent.wantEnabled && intent.wantDisabled {
			if !reportedContradiction[key] {
				reportedContradiction[key] = true
				conflicts = append(conflicts, Conflict{
					Path:   item.requestedPath,
					Reason: fmt.Sprintf("server %q has conflicting enable and disable operations targeting %s", item.operation.Server, item.requestedPath),
				})
			}
			continue
		}
		if item.operation.Enabled {
			enabled, err := planHasCatalogServer(item.plan, item.requestedPath, item.format, item.operation.Server, item.expected)
			if err != nil {
				return nil, err
			}
			if !enabled {
				conflicts = append(conflicts, Conflict{
					Path:   item.requestedPath,
					Reason: fmt.Sprintf("server %q could not remain enabled in %s due to conflicting batch operations", item.operation.Server, item.requestedPath),
				})
			}
		} else {
			_, exists, err := item.plan.document.server(item.operation.Server)
			if err != nil {
				return nil, fmt.Errorf("inspect %s server %s: %w", item.requestedPath, item.operation.Server, err)
			}
			if exists {
				conflicts = append(conflicts, Conflict{
					Path:   item.requestedPath,
					Reason: fmt.Sprintf("server %q could not remain disabled in %s due to conflicting batch operations", item.operation.Server, item.requestedPath),
				})
			}
		}
	}
	return conflicts, nil
}

func (m Manager) checkPostMergeMutualExclusion(clientID client.ID, server Server, plans map[string]*filePlan, addAlias func(string, string, string), catalogGuard *catalogAliasGuard) (*Conflict, error) {
	proj, glob, sameTarget, ok, err := m.resolveDualScopeTargets(clientID, server, addAlias, catalogGuard)
	if err != nil || !ok || sameTarget {
		return nil, err
	}
	globalPlan, err := loadPlan(glob.path, glob.format, defaultGlobalFileMode, plans, catalogGuard)
	if err != nil {
		return nil, err
	}
	globalPlan.verifyOnly = true
	globEnabled, err := planHasCatalogServer(globalPlan, glob.path, glob.format, server.Name, glob.expected)
	if err != nil || !globEnabled {
		return nil, err
	}
	projectDefaultMode, err := m.defaultModeForTarget(ScopeProject, proj.path)
	if err != nil {
		return nil, err
	}
	projectPlan, err := loadPlan(proj.path, proj.format, projectDefaultMode, plans, catalogGuard)
	if err != nil {
		return nil, err
	}
	projectPlan.verifyOnly = true
	projEnabled, err := planHasCatalogServer(projectPlan, proj.path, proj.format, server.Name, proj.expected)
	if err != nil || !projEnabled {
		return nil, err
	}
	return &Conflict{
		Path:   glob.path,
		Reason: fmt.Sprintf("server %q is globally configured; disable global scope first", server.Name),
	}, nil
}

func (m Manager) planAutoPromotion(
	operation Operation,
	server Server,
	plans map[string]*filePlan,
	explicitIntents map[intentKey]*fileServerIntent,
	index canonicalScopeIndex,
	addAlias func(string, string, string),
	catalogGuard *catalogAliasGuard,
) (*Conflict, error) {
	proj, _, sameTarget, ok, err := m.resolveDualScopeTargets(operation.Client, server, addAlias, catalogGuard)
	if err != nil || !ok || sameTarget {
		return nil, err
	}
	defaultMode, err := m.defaultModeForTarget(ScopeProject, proj.path)
	if err != nil {
		return nil, err
	}
	projectPlan, err := loadPlan(proj.path, proj.format, defaultMode, plans, catalogGuard)
	if err != nil {
		return nil, err
	}
	projectPlan.verifyOnly = true
	projEnabled, err := planHasCatalogServer(projectPlan, proj.path, proj.format, operation.Server, proj.expected)
	if err != nil || !projEnabled {
		return nil, err
	}
	if intent := explicitIntents[intentKey{canonicalPath: proj.canonical, server: operation.Server}]; intent != nil && intent.wantEnabled {
		return &Conflict{
			Path:   proj.path,
			Reason: fmt.Sprintf("server %q is globally configured and cannot be retired from %s while also requested enabled there", operation.Server, proj.path),
		}, nil
	}
	for _, binding := range index.byCanonical[proj.canonical] {
		if binding.scope == ScopeGlobal && binding.clientID != operation.Client {
			return &Conflict{
				Path:   proj.path,
				Reason: fmt.Sprintf("server %q is globally configured for %s at %s and cannot be retired from %s", operation.Server, binding.clientID, binding.path, proj.path),
			}, nil
		}
	}
	if err := projectPlan.document.remove(operation.Server); err != nil {
		return nil, fmt.Errorf("plan MCP auto-promotion removal in %s: %w", proj.path, err)
	}
	projectPlan.changed = true
	return nil, nil
}

func loadPlan(path string, format client.MCPFormat, defaultMode os.FileMode, existing map[string]*filePlan, catalogGuard *catalogAliasGuard) (*filePlan, error) {
	if err := catalogGuard.checkTarget(path); err != nil {
		return nil, err
	}
	resolved, err := atomicfile.Resolve(path)
	if err != nil {
		return nil, fmt.Errorf("resolve MCP config %s: %w", path, err)
	}
	canonical, err := atomicfile.CanonicalPath(path)
	if err != nil {
		return nil, fmt.Errorf("canonicalize MCP config %s: %w", path, err)
	}
	if plan, ok := existing[canonical]; ok {
		if plan.format != format {
			return nil, fmt.Errorf("MCP config %s is registered with conflicting formats", resolved)
		}
		if defaultMode == defaultGlobalFileMode {
			plan.defaultMode = defaultGlobalFileMode
		}
		if !slices.Contains(plan.requestedPaths, path) {
			plan.requestedPaths = append(plan.requestedPaths, path)
		}
		return plan, nil
	}
	data, exists, mode, err := atomicfile.Read(resolved)
	if err != nil {
		return nil, fmt.Errorf("read MCP config %s: %w", path, err)
	}
	documentData := data
	if !exists && isJSONFormat(format) {
		documentData = []byte("{\n}\n")
	}
	document, err := parseDocument(format, documentData)
	if err != nil {
		return nil, fmt.Errorf("parse MCP config %s: %w", path, err)
	}
	plan := &filePlan{
		requestedPath:  path,
		requestedPaths: []string{path},
		resolvedPath:   resolved,
		canonicalPath:  canonical,
		format:         format,
		original:       data,
		originalMode:   mode,
		defaultMode:    defaultMode,
		existed:        exists,
		document:       document,
	}
	existing[canonical] = plan
	return plan, nil
}
