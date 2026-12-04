package mcp

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
)

func verifyTargetCanonical(path, expectedCanonical, expectedResolved string) (string, error) {
	resolved, err := atomicfile.Resolve(path)
	if err != nil {
		return "", err
	}
	resolvedCanonical, err := atomicfile.CanonicalPath(resolved)
	if err != nil {
		return "", err
	}
	if resolvedCanonical != expectedCanonical {
		return "", fmt.Errorf("%s now leads to %s, not %s", path, resolved, expectedResolved)
	}
	return resolved, nil
}

func expectPlanState(plan *filePlan, exists bool, data []byte, mode os.FileMode, verifyAllRequested bool) error {
	planCanonical := plan.canonicalPath
	if planCanonical == "" {
		var err error
		planCanonical, err = atomicfile.CanonicalPath(plan.resolvedPath)
		if err != nil {
			return err
		}
	}
	if verifyAllRequested {
		paths := plan.requestedPaths
		if len(paths) == 0 && plan.requestedPath != "" {
			paths = []string{plan.requestedPath}
		}
		for _, reqPath := range paths {
			if _, err := verifyTargetCanonical(reqPath, planCanonical, plan.resolvedPath); err != nil {
				return err
			}
		}
	}
	primaryResolved, err := verifyTargetCanonical(plan.resolvedPath, planCanonical, plan.resolvedPath)
	if err != nil {
		return err
	}
	current, currentExists, currentMode, err := atomicfile.Read(primaryResolved)
	switch {
	case err != nil:
		return err
	case currentExists != exists:
		return errors.New("it was created or removed")
	case !bytes.Equal(current, data):
		return errors.New("its content differs")
	case exists && !atomicfile.EquivalentPerm(currentMode, mode):
		return fmt.Errorf("its mode is %v, not %v", currentMode, mode.Perm())
	}
	return nil
}

func verifyUnchanged(plan *filePlan) error {
	if err := expectPlanState(plan, plan.existed, plan.original, plan.originalMode, true); err != nil {
		return fmt.Errorf("MCP config changed during operation: %s: %w", plan.requestedPath, err)
	}
	return nil
}

func verifyCommitted(plan *filePlan) error {
	if err := expectPlanState(plan, true, plan.result, plan.writtenMode, true); err != nil {
		return fmt.Errorf("MCP config changed during operation: %s: %w", plan.requestedPath, err)
	}
	if err := verifyWrittenIdentity(plan); err != nil {
		return fmt.Errorf("MCP config changed during operation: %s: %w", plan.requestedPath, err)
	}
	return nil
}

func verifyWrittenIdentity(plan *filePlan) error {
	if plan.writtenParentInfo != nil {
		parentInfo, err := os.Stat(filepath.Dir(plan.resolvedPath))
		if err != nil {
			return err
		}
		if !parentInfo.IsDir() || !os.SameFile(parentInfo, plan.writtenParentInfo) {
			return errors.New("parent directory identity changed")
		}
	}
	if plan.writtenFileInfo != nil {
		fileInfo, err := os.Lstat(plan.resolvedPath)
		if err != nil {
			return err
		}
		if !os.SameFile(fileInfo, plan.writtenFileInfo) {
			return errors.New("file identity changed")
		}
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
		if err := expectPlanState(plan, true, plan.result, plan.writtenMode, false); err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("refuse to overwrite concurrently changed config during rollback: %s: %w", plan.requestedPath, err))
			continue
		}
		if err := verifyWrittenIdentity(plan); err != nil {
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
		if dirErr := atomicfile.RemoveDirectoriesStrict(plan.createdDirs); dirErr != nil {
			rollbackErrors = append(rollbackErrors, dirErr)
		}
		plan.rolledBack = true
	}
	return errors.Join(rollbackErrors...)
}
