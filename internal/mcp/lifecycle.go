package mcp

import (
	"errors"
	"fmt"

	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/filelock"
)

// RemoveWithProjections retires every enabled project and global projection
// before deleting the shared catalog provider, and rolls back those exact file
// edits if the catalog mutation fails.
func RemoveWithProjections(manager Manager, catalogPath, name string, clients []catalog.Client) error {
	server, ok := manager.catalog.Server(name)
	if !ok {
		return fmt.Errorf("unknown MCP server %q", name)
	}
	disable := make([]Operation, 0, len(clients)*2)
	for _, scope := range []Scope{ScopeProject, ScopeGlobal} {
		for _, clientID := range clients {
			if !manager.SupportsScope(clientID, scope) {
				continue
			}
			state, err := manager.directState(server, clientID, scope)
			if err != nil {
				return fmt.Errorf("inspect %s MCP projection for %s: %w", scope, clientID, err)
			}
			if state == StateEnabled {
				disable = append(disable, Operation{Server: name, Client: clientID, Enabled: false, Scope: scope})
			}
		}
	}

	var prepared *PreparedApply
	var lockTargets []string
	if len(disable) > 0 {
		var err error
		lockTargets, err = manager.TargetPathsForOps(disable)
		if err != nil {
			return fmt.Errorf("resolve MCP projection targets: %w", err)
		}
		err = filelock.WithExclusiveSet(lockTargets, func() error {
			var prepErr error
			prepared, prepErr = manager.Prepare(disable)
			if prepErr != nil {
				return prepErr
			}
			if verifyErr := prepared.Verify(); verifyErr != nil {
				return verifyErr
			}
			return prepared.Apply()
		})
		if err != nil {
			return fmt.Errorf("retire MCP projections: %w", err)
		}
	}

	if err := RemoveServer(catalogPath, name); err != nil {
		if prepared != nil {
			restoreErr := filelock.WithExclusiveSet(lockTargets, func() error {
				return prepared.Rollback()
			})
			if restoreErr != nil {
				return errors.Join(err, fmt.Errorf("restore MCP projections after failed removal: %w", restoreErr))
			}
		}
		return err
	}
	return nil
}
