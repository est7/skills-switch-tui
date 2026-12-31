//go:build windows

package catalog

import (
	"fmt"
	"os"
)

func checkDirWritable(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("inspect parent directory %s: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("parent path is not a directory: %s", dir)
	}
	if info.Mode().Perm()&0o200 == 0 {
		return fmt.Errorf("staging parent directory %s is not writable: %w", dir, os.ErrPermission)
	}
	return nil
}
