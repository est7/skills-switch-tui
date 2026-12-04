package linkprojection

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/est7/skills-switch-tui/internal/linktransaction"
)

type State string

const (
	StateDisabled State = "disabled"
	StateEnabled  State = "enabled"
	StatePartial  State = "partial"
	StateConflict State = "conflict"
	StateBroken   State = "broken"
)

type File struct {
	SourcePath        string
	TargetPath        string
	LegacySourcePaths []string
	// Root optionally confines TargetPath so every existing ancestor between
	// Root and TargetPath's leaf must resolve inside canonical Root. Leave
	// empty for unconfined scopes such as user-global dotfile symlinks.
	Root string
}

type Conflict struct {
	Path   string
	Reason string
}

type ConflictError struct {
	Label     string
	Conflicts []Conflict
}

func (e *ConflictError) Error() string {
	parts := make([]string, 0, len(e.Conflicts))
	for _, conflict := range e.Conflicts {
		parts = append(parts, conflict.Path+": "+conflict.Reason)
	}
	return e.Label + " conflicts: " + strings.Join(parts, "; ")
}

type Manager struct {
	Label string
}

type slotExpectation struct {
	targetPath        string
	root              string
	expectedAbsent    bool
	expectedTarget    string
	validateNewSource string
}

// Prepared is a preflighted, lock-free symlink projection batch ready for
// two-phase execution (TargetPaths -> Verify -> Apply -> Rollback).
type Prepared struct {
	manager      Manager
	engine       linktransaction.Engine
	changes      []linktransaction.Change
	targetPaths  []string
	expectations []slotExpectation

	applied    bool
	rolledBack bool
	executed   linktransaction.Applied
}

// TargetPaths returns a copy of every target symlink path inspected by this
// prepared transaction, suitable for passing to filelock.WithExclusiveSet.
func (p *Prepared) TargetPaths() []string {
	if p == nil {
		return nil
	}
	return append([]string(nil), p.targetPaths...)
}

// Changed reports whether Apply will create, replace, or remove at least one
// managed symlink.
func (p *Prepared) Changed() bool {
	return p != nil && len(p.changes) > 0
}

// Verify re-checks every planned source and target slot against the current
// filesystem state, surfacing external drift before any mutation occurs.
func (p *Prepared) Verify() error {
	if p == nil {
		return nil
	}
	conflicts := make([]Conflict, 0)
	for _, check := range p.expectations {
		if err := linktransaction.CheckPathWithinRoot(check.root, check.targetPath); err != nil {
			conflicts = append(conflicts, Conflict{Path: check.targetPath, Reason: err.Error()})
			continue
		}
		if check.validateNewSource != "" {
			info, err := os.Stat(check.validateNewSource)
			if err != nil || !info.Mode().IsRegular() {
				reason := "source file changed after preflight"
				if err != nil {
					reason += ": " + err.Error()
				}
				conflicts = append(conflicts, Conflict{Path: check.validateNewSource, Reason: reason})
				continue
			}
		}
		if check.expectedAbsent {
			_, err := os.Lstat(check.targetPath)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				conflicts = append(conflicts, Conflict{Path: check.targetPath, Reason: "inspect after preflight: " + err.Error()})
				continue
			}
			conflicts = append(conflicts, Conflict{Path: check.targetPath, Reason: "target changed after preflight"})
			continue
		}
		matches, exists, conflict, err := inspectLink(check.targetPath, check.expectedTarget)
		if err != nil {
			conflicts = append(conflicts, Conflict{Path: check.targetPath, Reason: "inspect after preflight: " + err.Error()})
			continue
		}
		if !exists || conflict || !matches {
			conflicts = append(conflicts, Conflict{Path: check.targetPath, Reason: "target changed after preflight"})
		}
	}
	if len(conflicts) > 0 {
		return p.manager.conflictError(conflicts)
	}
	return nil
}

// Apply executes the prepared symlink changes atomically, retaining the
// reversible handle for a subsequent Rollback call.
func (p *Prepared) Apply() error {
	if p == nil {
		return nil
	}
	if p.applied {
		return fmt.Errorf("%s transaction already applied", p.manager.label())
	}
	executed, err := p.engine.Execute(p.changes)
	if err != nil {
		return err
	}
	p.executed = executed
	p.applied = true
	p.rolledBack = false
	return nil
}

// Rollback restores all previously applied symlink changes in reverse order.
// It is a no-op if Apply never succeeded or Rollback already ran.
func (p *Prepared) Rollback() error {
	if p == nil || !p.applied || p.rolledBack {
		return nil
	}
	p.rolledBack = true
	p.applied = false
	return p.executed.Restore()
}

func (m Manager) State(files []File) (State, error) {
	enabled := 0
	for _, file := range files {
		if err := linktransaction.CheckPathWithinRoot(file.Root, file.TargetPath); err != nil {
			return "", err
		}
		if info, err := os.Stat(file.SourcePath); err != nil || !info.Mode().IsRegular() {
			return StateBroken, nil
		}
		matches, exists, conflict, err := inspectLink(file.TargetPath, file.SourcePath)
		if err != nil {
			return "", err
		}
		if conflict {
			return StateConflict, nil
		}
		if exists && matches {
			enabled++
		}
	}
	switch {
	case enabled == 0:
		return StateDisabled, nil
	case enabled == len(files):
		return StateEnabled, nil
	default:
		return StatePartial, nil
	}
}

func (m Manager) SetEnabled(files []File, enabled bool) error {
	prepared, err := m.Prepare(files, enabled)
	if err != nil {
		return err
	}
	return prepared.Apply()
}

// Prepare preflights a homogeneous enable or disable file-projection batch.
func (m Manager) Prepare(files []File, enabled bool) (*Prepared, error) {
	if enabled {
		return m.PrepareChanges(nil, files)
	}
	return m.PrepareChanges(files, nil)
}

// PrepareChanges preflights a mixed disable and enable batch in one pass.
// When the same target path appears in both disableFiles and enableFiles, the
// two intents merge into a single atomic Replace change so a provider switch
// never leaves a gap and never mutates disk before every conflict is checked.
func (m Manager) PrepareChanges(disableFiles, enableFiles []File) (*Prepared, error) {
	conflicts := make([]Conflict, 0)
	order := make([]string, 0, len(disableFiles)+len(enableFiles))
	seenOrder := make(map[string]bool, len(disableFiles)+len(enableFiles))
	recordOrder := func(target string) {
		if !seenOrder[target] {
			seenOrder[target] = true
			order = append(order, target)
		}
	}

	disableByTarget := make(map[string]File, len(disableFiles))
	for _, file := range disableFiles {
		target := filepath.Clean(file.TargetPath)
		if previous, exists := disableByTarget[target]; exists && filepath.Clean(previous.SourcePath) != filepath.Clean(file.SourcePath) {
			conflicts = append(conflicts, Conflict{Path: file.TargetPath, Reason: "multiple disable sources map to the same target"})
			continue
		}
		disableByTarget[target] = file
		recordOrder(target)
	}

	enableByTarget := make(map[string]File, len(enableFiles))
	for _, file := range enableFiles {
		info, err := os.Stat(file.SourcePath)
		if err != nil || !info.Mode().IsRegular() {
			reason := "source file is unavailable"
			if err != nil {
				reason += ": " + err.Error()
			}
			conflicts = append(conflicts, Conflict{Path: file.SourcePath, Reason: reason})
			continue
		}
		target := filepath.Clean(file.TargetPath)
		if previous, exists := enableByTarget[target]; exists && filepath.Clean(previous.SourcePath) != filepath.Clean(file.SourcePath) {
			conflicts = append(conflicts, Conflict{Path: file.TargetPath, Reason: "multiple sources map to the same target"})
			continue
		}
		enableByTarget[target] = file
		recordOrder(target)
	}

	changes := make([]linktransaction.Change, 0, len(order))
	expectations := make([]slotExpectation, 0, len(order))
	targetPaths := make([]string, 0, len(order))

	for _, target := range order {
		disableFile, hasDisable := disableByTarget[target]
		enableFile, hasEnable := enableByTarget[target]
		targetPaths = append(targetPaths, target)

		switch {
		case hasDisable && hasEnable:
			change, expect, conflict := planSwitchTarget(disableFile, enableFile)
			if conflict != nil {
				conflicts = append(conflicts, *conflict)
				continue
			}
			if change != nil {
				changes = append(changes, *change)
			}
			expectations = append(expectations, expect)
		case hasEnable:
			change, expect, conflict := planEnableTarget(enableFile)
			if conflict != nil {
				conflicts = append(conflicts, *conflict)
				continue
			}
			if change != nil {
				changes = append(changes, *change)
			}
			expectations = append(expectations, expect)
		case hasDisable:
			change, expect, conflict := planDisableTarget(disableFile)
			if conflict != nil {
				conflicts = append(conflicts, *conflict)
				continue
			}
			if change != nil {
				changes = append(changes, *change)
			}
			expectations = append(expectations, expect)
		}
	}

	if len(conflicts) > 0 {
		return nil, m.conflictError(conflicts)
	}

	return &Prepared{
		manager:      m,
		engine:       m.newEngine(),
		changes:      changes,
		targetPaths:  targetPaths,
		expectations: expectations,
	}, nil
}

func planEnableTarget(file File) (*linktransaction.Change, slotExpectation, *Conflict) {
	if err := linktransaction.CheckPathWithinRoot(file.Root, file.TargetPath); err != nil {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: err.Error()}
	}
	matches, exists, conflict, err := inspectLink(file.TargetPath, file.SourcePath)
	if err != nil {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: err.Error()}
	}
	_, legacyManaged, legacyErr := matchingLegacySource(file.TargetPath, file.LegacySourcePaths)
	if legacyErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: legacyErr.Error()}
	}
	if conflict && !legacyManaged {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "target is not this managed symlink"}
	}
	if legacyManaged {
		originalTarget, readErr := os.Readlink(file.TargetPath)
		if readErr != nil {
			return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "read managed legacy link: " + readErr.Error()}
		}
		change := linktransaction.Replace(file.TargetPath, originalTarget, file.SourcePath).WithRoot(file.Root)
		return &change, slotExpectation{
			targetPath:        file.TargetPath,
			root:              file.Root,
			expectedTarget:    resolveLinkTarget(file.TargetPath, originalTarget),
			validateNewSource: file.SourcePath,
		}, nil
	}
	if !exists {
		change := linktransaction.Create(file.TargetPath, file.SourcePath).WithRoot(file.Root)
		return &change, slotExpectation{
			targetPath:        file.TargetPath,
			root:              file.Root,
			expectedAbsent:    true,
			validateNewSource: file.SourcePath,
		}, nil
	}
	if matches {
		return nil, slotExpectation{
			targetPath:        file.TargetPath,
			root:              file.Root,
			expectedTarget:    file.SourcePath,
			validateNewSource: file.SourcePath,
		}, nil
	}
	return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "target is not this managed symlink"}
}

func planDisableTarget(file File) (*linktransaction.Change, slotExpectation, *Conflict) {
	if err := linktransaction.CheckPathWithinRoot(file.Root, file.TargetPath); err != nil {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: err.Error()}
	}
	matches, exists, conflict, err := inspectLink(file.TargetPath, file.SourcePath)
	if err != nil {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: err.Error()}
	}
	_, legacyManaged, legacyErr := matchingLegacySource(file.TargetPath, file.LegacySourcePaths)
	if legacyErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: legacyErr.Error()}
	}
	if conflict && !legacyManaged {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "target is not this managed symlink"}
	}
	if legacyManaged {
		originalTarget, readErr := os.Readlink(file.TargetPath)
		if readErr != nil {
			return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "read managed legacy link: " + readErr.Error()}
		}
		change := linktransaction.Remove(file.TargetPath, originalTarget).WithRoot(file.Root)
		return &change, slotExpectation{
			targetPath:     file.TargetPath,
			root:           file.Root,
			expectedTarget: resolveLinkTarget(file.TargetPath, originalTarget),
		}, nil
	}
	if exists && matches {
		originalTarget, readErr := os.Readlink(file.TargetPath)
		if readErr != nil {
			return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "read managed link: " + readErr.Error()}
		}
		change := linktransaction.Remove(file.TargetPath, originalTarget).WithRoot(file.Root)
		return &change, slotExpectation{
			targetPath:     file.TargetPath,
			root:           file.Root,
			expectedTarget: resolveLinkTarget(file.TargetPath, originalTarget),
		}, nil
	}
	return nil, slotExpectation{
		targetPath:     file.TargetPath,
		root:           file.Root,
		expectedAbsent: true,
	}, nil
}

func planSwitchTarget(disableFile, enableFile File) (*linktransaction.Change, slotExpectation, *Conflict) {
	if err := linktransaction.CheckPathWithinRoot(disableFile.Root, disableFile.TargetPath); err != nil {
		return nil, slotExpectation{}, &Conflict{Path: disableFile.TargetPath, Reason: err.Error()}
	}
	if err := linktransaction.CheckPathWithinRoot(enableFile.Root, enableFile.TargetPath); err != nil {
		return nil, slotExpectation{}, &Conflict{Path: enableFile.TargetPath, Reason: err.Error()}
	}
	root := enableFile.Root
	if root == "" {
		root = disableFile.Root
	}
	if filepath.Clean(disableFile.SourcePath) == filepath.Clean(enableFile.SourcePath) {
		merged := enableFile
		merged.Root = root
		return planEnableTarget(merged)
	}
	matchesEnable, exists, _, err := inspectLink(enableFile.TargetPath, enableFile.SourcePath)
	if err != nil {
		return nil, slotExpectation{}, &Conflict{Path: enableFile.TargetPath, Reason: err.Error()}
	}
	if !exists {
		change := linktransaction.Create(enableFile.TargetPath, enableFile.SourcePath).WithRoot(root)
		return &change, slotExpectation{
			targetPath:        enableFile.TargetPath,
			root:              root,
			expectedAbsent:    true,
			validateNewSource: enableFile.SourcePath,
		}, nil
	}
	if matchesEnable {
		return nil, slotExpectation{
			targetPath:        enableFile.TargetPath,
			root:              root,
			expectedTarget:    enableFile.SourcePath,
			validateNewSource: enableFile.SourcePath,
		}, nil
	}
	matchesDisable, _, _, disableErr := inspectLink(disableFile.TargetPath, disableFile.SourcePath)
	if disableErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: disableFile.TargetPath, Reason: disableErr.Error()}
	}
	_, disableLegacy, disableLegacyErr := matchingLegacySource(disableFile.TargetPath, disableFile.LegacySourcePaths)
	if disableLegacyErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: disableFile.TargetPath, Reason: disableLegacyErr.Error()}
	}
	_, enableLegacy, enableLegacyErr := matchingLegacySource(enableFile.TargetPath, enableFile.LegacySourcePaths)
	if enableLegacyErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: enableFile.TargetPath, Reason: enableLegacyErr.Error()}
	}
	if !matchesDisable && !disableLegacy && !enableLegacy {
		return nil, slotExpectation{}, &Conflict{Path: enableFile.TargetPath, Reason: "target is not this managed symlink"}
	}
	originalTarget, readErr := os.Readlink(enableFile.TargetPath)
	if readErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: enableFile.TargetPath, Reason: "read managed link: " + readErr.Error()}
	}
	change := linktransaction.Replace(enableFile.TargetPath, originalTarget, enableFile.SourcePath).WithRoot(root)
	return &change, slotExpectation{
		targetPath:        enableFile.TargetPath,
		root:              root,
		expectedTarget:    resolveLinkTarget(enableFile.TargetPath, originalTarget),
		validateNewSource: enableFile.SourcePath,
	}, nil
}

func (m Manager) newEngine() linktransaction.Engine {
	return linktransaction.Engine{
		Label:       m.label(),
		MatchTarget: linktransaction.EquivalentTarget,
		Conflict: func(path, reason string) error {
			return m.conflictError([]Conflict{{Path: path, Reason: reason}})
		},
		ValidateTarget: func(target string) error {
			info, err := os.Stat(target)
			if err == nil && info.Mode().IsRegular() {
				return nil
			}
			reason := "source file changed after preflight"
			if err != nil {
				reason += ": " + err.Error()
			}
			return m.conflictError([]Conflict{{Path: target, Reason: reason}})
		},
	}
}

func resolveLinkTarget(linkPath, rawTarget string) string {
	if !filepath.IsAbs(rawTarget) {
		rawTarget = filepath.Join(filepath.Dir(linkPath), rawTarget)
	}
	return filepath.Clean(rawTarget)
}

func matchingLegacySource(path string, sources []string) (string, bool, error) {
	for _, source := range sources {
		matches, exists, conflict, err := inspectLink(path, source)
		if err != nil {
			return "", false, err
		}
		if exists && matches && !conflict {
			return source, true, nil
		}
	}
	return "", false, nil
}

func (m Manager) conflictError(conflicts []Conflict) error {
	return &ConflictError{Label: m.label(), Conflicts: conflicts}
}

func (m Manager) label() string {
	if strings.TrimSpace(m.Label) == "" {
		return "file projection"
	}
	return m.Label
}

func inspectLink(path, source string) (matches, exists, conflict bool, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, false, nil
	}
	if err != nil {
		return false, false, false, err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return false, true, true, nil
	}
	target, err := os.Readlink(path)
	if err != nil {
		return false, true, false, err
	}
	if resolveLinkTarget(path, target) != filepath.Clean(source) {
		return false, true, true, nil
	}
	return true, true, false, nil
}
