//go:build !darwin && !windows

package atomicfile

import "path/filepath"

func canonicalizeExisting(evaluated string) (string, string, bool, error) {
	return filepath.Clean(evaluated), "", false, nil
}

func foldMissingRoot(path string) string {
	return path
}
