package hooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/est7/skills-switch-tui/internal/client"
)

// Options is one audit's inputs. ProjectRoot and ResourcesRoot are optional:
// without a project the audit reads only user-global sources, and without a
// resources root it reports no legacy projections and judges no managed
// hooks. Only narrows the audit to those client IDs; empty means every
// client the registry declares user hooks for. RunnerProgram is the
// skills-switch a managed hook should run (RunnerProgram()); when it is
// set, a managed row naming another program is drift.
type Options struct {
	UserHome      string
	ProjectRoot   string
	ResourcesRoot string
	Clients       client.Registry
	Only          []client.ID
	RunnerProgram string
}

// reader audits one client's native hooks. Each registry UserHooksAdapter
// value maps to one reader; the audit never switches on client IDs.
type reader func(*audit, client.Definition)

var readers = map[client.UserHooksAdapter]reader{
	client.UserHooksClaudeJSON:   readClaude,
	client.UserHooksCodexJSON:    readCodex,
	client.UserHooksAgyPluginDir: readAgy,
	client.UserHooksPiExtension:  readPi,
}

// Audit statically scans every selected client's hook sources. It returns an
// error only for invalid options; a source it cannot read or parse makes the
// report incomplete instead, keeping every row that survived.
func Audit(options Options) (Report, error) {
	if options.UserHome == "" {
		return Report{}, errors.New("hooks audit requires a user home")
	}
	definitions, err := selectClients(options.Clients, options.Only)
	if err != nil {
		return Report{}, err
	}
	a := &audit{
		options: options,
		report: Report{
			Version:     ReportVersion,
			Complete:    true,
			Sources:     []Source{},
			Items:       []Item{},
			Diagnostics: []Diagnostic{},
		},
	}
	for _, definition := range definitions {
		read, ok := readers[definition.UserHooksAdapter]
		if !ok {
			target, _, _ := options.Clients.UserHooks(options.UserHome, definition.ID)
			a.source(definition.ID, string(definition.UserHooksAdapter), target, SourceUnsupported, nil)
			continue
		}
		read(a, definition)
		a.legacyProjections(definition)
	}
	return a.report, nil
}

func selectClients(registry client.Registry, ids []client.ID) ([]client.Definition, error) {
	if len(ids) == 0 {
		var definitions []client.Definition
		for _, definition := range registry.Definitions() {
			if definition.Supports(client.CapabilityUserHooks) {
				definitions = append(definitions, definition)
			}
		}
		return definitions, nil
	}
	definitions := make([]client.Definition, 0, len(ids))
	seen := make(map[client.ID]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := registry.Require(id, client.CapabilityUserHooks); err != nil {
			return nil, err
		}
		definition, _ := registry.Definition(id)
		definitions = append(definitions, definition)
	}
	return definitions, nil
}

type audit struct {
	options Options
	report  Report
	// catalog is the bundles and policy managed rows are judged against,
	// loaded on the first managed row.
	catalog *managedCatalog
}

func (a *audit) source(clientID client.ID, kind, path string, state SourceState, err error) {
	source := Source{Client: clientID, Kind: kind, Path: path, State: state}
	if err != nil {
		source.Error = err.Error()
	}
	if state == SourceError {
		a.report.Complete = false
	}
	a.report.Sources = append(a.report.Sources, source)
}

func (a *audit) diagnose(clientID client.ID, code, path, message string) {
	a.report.Diagnostics = append(a.report.Diagnostics, Diagnostic{Client: clientID, Code: code, Path: path, Message: message})
}

func (a *audit) add(items ...Item) {
	a.report.Items = append(a.report.Items, items...)
}

// readJSON reads a JSON source into target, records it, and returns its
// state. A missing file is absent unless required says the source was
// declared, which makes it an error.
func (a *audit) readJSON(clientID client.ID, kind, path string, required bool, target any) SourceState {
	_, state := a.readJSONData(clientID, kind, path, required, target)
	return state
}

// readJSONData is readJSON that also returns the bytes it decoded.
func (a *audit) readJSONData(clientID client.ID, kind, path string, required bool, target any) ([]byte, SourceState) {
	data, state := a.readFile(clientID, kind, path, required)
	if state != SourceRead {
		return nil, state
	}
	if err := json.Unmarshal(data, target); err != nil {
		a.source(clientID, kind, path, SourceError, fmt.Errorf("parse %s: %w", kind, err))
		return nil, SourceError
	}
	a.source(clientID, kind, path, SourceRead, nil)
	return data, SourceRead
}

// readFile reads a source without recording a successful read, so the
// caller can still reject what it holds. A missing optional file is
// recorded as absent; a missing required file or any other failure is
// recorded as an error, which makes the report incomplete.
func (a *audit) readFile(clientID client.ID, kind, path string, required bool) ([]byte, SourceState) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && !required {
		a.source(clientID, kind, path, SourceAbsent, nil)
		return nil, SourceAbsent
	}
	if errors.Is(err, fs.ErrNotExist) {
		a.source(clientID, kind, path, SourceError, errors.New("declared file does not exist"))
		return nil, SourceError
	}
	if err != nil {
		a.source(clientID, kind, path, SourceError, err)
		return nil, SourceError
	}
	return data, SourceRead
}

// readManifest reads an optional plugin manifest's raw "hooks" value. A
// manifest that is not JSON is an error and declares nothing.
func (a *audit) readManifest(clientID client.ID, path string) (json.RawMessage, bool) {
	data, state := a.readFile(clientID, "plugin-manifest", path, false)
	if state != SourceRead {
		return nil, false
	}
	var manifest struct {
		Hooks json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		a.source(clientID, "plugin-manifest", path, SourceError, fmt.Errorf("parse plugin-manifest: %w", err))
		return nil, false
	}
	return manifest.Hooks, true
}

// recordManifest records a manifest that was read, as an error when its
// hooks declaration had problems.
func (a *audit) recordManifest(clientID client.ID, path string, problems []error) {
	if len(problems) > 0 {
		a.source(clientID, "plugin-manifest", path, SourceError, errors.Join(problems...))
		return
	}
	a.source(clientID, "plugin-manifest", path, SourceRead, nil)
}

// legacyProjections reports links under the client's v0.20.0 project hooks
// directory that resolve into the SSOT hooks catalog. Other files there are
// not skills-switch's and are left out.
func (a *audit) legacyProjections(definition client.Definition) {
	if a.options.ProjectRoot == "" || a.options.ResourcesRoot == "" || definition.ProjectHooksDir == "" {
		return
	}
	root := filepath.Join(a.options.ProjectRoot, filepath.FromSlash(definition.ProjectHooksDir))
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		a.source(definition.ID, "legacy-projection", root, SourceAbsent, nil)
		return
	}
	catalogRoot := canonical(filepath.Join(a.options.ResourcesRoot, "hooks"))
	var items []Item
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			a.diagnose(definition.ID, "broken-legacy-projection", path, err.Error())
			return nil
		}
		if !within(target, catalogRoot) {
			return nil
		}
		items = append(items, Item{
			Client: definition.ID,
			Scope:  ScopeProject,
			Source: ItemSource{Kind: "legacy-projection", Path: path, Target: target},
			Event:  EventUnknown,
			Type:   TypeCommand,
			Owner:  OwnerLegacyProjection,
			State:  StateEnabled,
		})
		return nil
	})
	if err != nil {
		a.source(definition.ID, "legacy-projection", root, SourceError, err)
	} else {
		a.source(definition.ID, "legacy-projection", root, SourceRead, nil)
	}
	a.add(items...)
}

// canonical resolves symlinks in path so macOS /var and /private/var
// aliases compare equal. When path does not exist it resolves the deepest
// ancestor that does and reattaches the rest, so a removed directory keeps
// the alias its parent resolves to (as internal/projection canonicalPath).
func canonical(path string) string {
	clean := filepath.Clean(path)
	var tail []string
	for current := clean; ; {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			for index := len(tail) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, tail[index])
			}
			return resolved
		}
		parent := filepath.Dir(current)
		if parent == current {
			return clean
		}
		tail = append(tail, filepath.Base(current))
		current = parent
	}
}

func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
