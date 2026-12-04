package mcp

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
)

func verifyUnchanged(plan *filePlan) error {
	if !plan.changed && !plan.verifyOnly {
		return nil
	}
	current, exists, _, err := atomicfile.Read(plan.resolvedPath)
	if err != nil {
		return fmt.Errorf("recheck MCP config %s: %w", plan.requestedPath, err)
	}
	if exists != plan.existed || !bytes.Equal(current, plan.original) {
		return fmt.Errorf("MCP config changed during operation: %s", plan.requestedPath)
	}
	return nil
}

func rollbackPlans(plans []*filePlan) error {
	var rollbackErrors []error
	for index := len(plans) - 1; index >= 0; index-- {
		plan := plans[index]
		if plan.rolledBack {
			continue
		}
		current, exists, _, err := atomicfile.Read(plan.resolvedPath)
		if err != nil {
			rollbackErrors = append(rollbackErrors, err)
			continue
		}
		if !exists || !bytes.Equal(current, plan.result) {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("refuse to overwrite concurrently changed config during rollback: %s", plan.requestedPath))
			continue
		}
		if plan.existed {
			if err := atomicfile.Write(plan.resolvedPath, plan.original, plan.originalMode); err != nil {
				rollbackErrors = append(rollbackErrors, err)
				continue
			}
		} else if err := os.Remove(plan.resolvedPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			rollbackErrors = append(rollbackErrors, err)
			continue
		}
		atomicfile.RemoveDirectories(plan.createdDirs)
		plan.rolledBack = true
	}
	return errors.Join(rollbackErrors...)
}
