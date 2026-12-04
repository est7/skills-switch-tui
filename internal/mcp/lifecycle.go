package mcp

import (
	"errors"
	"fmt"

	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/filelock"
)

// RemoveWithProjections retires every enabled project and global projection
// before deleting the shared catalog provider, and rolls back those exact file
// edits if the catalog mutation fails. All candidate projection targets and the
// catalog path are locked in one exclusive lock set before scanning so a
// concurrent enable cannot slip into the scan-to-lock or retirement-to-catalog
// window.
func RemoveWithProjections(manager Manager, catalogPath, name string, clients []catalog.Client) error {
	if catalogPath == "" {
		return errors.New("MCP catalog path must not be empty")
	}

	lockTargets := make([]string, 0, len(clients)*2+2)
	lockTargets = append(lockTargets, catalogPath)
	if manager.catalog.Path != "" {
		lockTargets = append(lockTargets, manager.catalog.Path)
	}
	for _, scope := range []Scope{ScopeProject, ScopeGlobal} {
		for _, clientID := range clients {
			if !manager.SupportsScope(clientID, scope) {
				continue
			}
			if path, _, err := manager.TargetFile(clientID, scope); err == nil {
				lockTargets = append(lockTargets, path)
			}
		}
	}

	return filelock.WithExclusiveSet(lockTargets, func() error {
		liveCatalog, err := LoadCatalog(catalogPath)
		if err != nil {
			return err
		}
		server, ok := liveCatalog.Server(name)
		if !ok {
			return fmt.Errorf("unknown MCP server %q", name)
		}
		lockedManager := manager
		lockedManager.catalog = liveCatalog

		disable := make([]Operation, 0, len(clients)*2)
		for _, scope := range []Scope{ScopeProject, ScopeGlobal} {
			for _, clientID := range clients {
				if !lockedManager.SupportsScope(clientID, scope) {
					continue
				}
				state, err := lockedManager.directState(server, clientID, scope)
				if err != nil {
					return fmt.Errorf("inspect %s MCP projection for %s: %w", scope, clientID, err)
				}
				if state == StateEnabled {
					disable = append(disable, Operation{Server: name, Client: clientID, Enabled: false, Scope: scope})
				}
			}
		}

		var prepared *PreparedApply
		if len(disable) > 0 {
			prepared, err = lockedManager.Prepare(disable)
			if err != nil {
				return fmt.Errorf("retire MCP projections: %w", err)
			}
			if verifyErr := prepared.Verify(); verifyErr != nil {
				return fmt.Errorf("retire MCP projections: %w", verifyErr)
			}
			if applyErr := prepared.Apply(); applyErr != nil {
				return fmt.Errorf("retire MCP projections: %w", applyErr)
			}
		}

		if err := removeServerUnlocked(catalogPath, name); err != nil {
			if prepared != nil {
				if restoreErr := prepared.Rollback(); restoreErr != nil {
					return errors.Join(err, fmt.Errorf("restore MCP projections after failed removal: %w", restoreErr))
				}
			}
			return err
		}
		return nil
	})
}
