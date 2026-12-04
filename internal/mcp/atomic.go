package mcp

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
)

func expectPlanState(plan *filePlan, exists bool, data []byte, mode os.FileMode) error {
	paths := plan.requestedPaths
	if len(paths) == 0 && plan.requestedPath != "" {
		paths = []string{plan.requestedPath}
	}
	for _, reqPath := range paths {
		resolved, err := atomicfile.Resolve(reqPath)
		if err != nil {
			return err
		}
		if resolved != plan.resolvedPath {
			return fmt.Errorf("%s now leads to %s, not %s", reqPath, resolved, plan.resolvedPath)
		}
	}
	current, currentExists, currentMode, err := atomicfile.Read(plan.resolvedPath)
	switch {
	case err != nil:
		return err
	case currentExists != exists:
		return errors.New("it was created or removed")
	case !bytes.Equal(current, data):
		return errors.New("its content differs")
	case exists && currentMode != mode.Perm():
		return fmt.Errorf("its mode is %v, not %v", currentMode, mode.Perm())
	}
	return nil
}

func verifyUnchanged(plan *filePlan) error {
	if !plan.changed && !plan.verifyOnly {
		return nil
	}
	if err := expectPlanState(plan, plan.existed, plan.original, plan.originalMode); err != nil {
		return fmt.Errorf("MCP config changed during operation: %s: %w", plan.requestedPath, err)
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
		if err := expectPlanState(plan, true, plan.result, plan.writtenMode); err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("refuse to overwrite concurrently changed config during rollback: %s: %w", plan.requestedPath, err))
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
