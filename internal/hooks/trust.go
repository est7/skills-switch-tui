package hooks

import (
	"os"
	"path/filepath"
	"strings"
)

// markerRoot returns the nearest ancestor of dir, dir included, that holds
// any of markers as a file or directory.
func markerRoot(dir string, markers []string) (string, bool) {
	for current := filepath.Clean(dir); ; current = filepath.Dir(current) {
		for _, marker := range markers {
			if _, err := os.Lstat(filepath.Join(current, marker)); err == nil {
				return current, true
			}
		}
		if parent := filepath.Dir(current); parent == current {
			return "", false
		}
	}
}

// gitCheckoutRoot returns the root of the Git checkout holding dir: the
// nearest ancestor with a .git directory or a linked worktree's .git file.
func gitCheckoutRoot(dir string) (string, bool) {
	return markerRoot(dir, []string{".git"})
}

// mainRepoRoot returns the main checkout of a linked worktree, which is
// where Codex and Antigravity look up trust for it; any other checkout is
// its own main checkout. A .git file that does not lead to a readable
// commondir leaves the checkout as its own root.
func mainRepoRoot(checkout string) string {
	data, err := os.ReadFile(filepath.Join(checkout, ".git"))
	if err != nil {
		return checkout
	}
	gitDir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return checkout
	}
	gitDir = strings.TrimSpace(gitDir)
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(checkout, gitDir)
	}
	common, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return checkout
	}
	commonDir := strings.TrimSpace(string(common))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(gitDir, commonDir)
	}
	commonDir = filepath.Clean(commonDir)
	if filepath.Base(commonDir) != ".git" {
		return checkout
	}
	return filepath.Dir(commonDir)
}

// ancestors lists dir and each parent up to and including stop, or up to
// the filesystem root when stop is empty or not an ancestor of dir.
func ancestors(dir, stop string) []string {
	var dirs []string
	for current := filepath.Clean(dir); ; current = filepath.Dir(current) {
		dirs = append(dirs, current)
		if current == stop {
			return dirs
		}
		if parent := filepath.Dir(current); parent == current {
			return dirs
		}
	}
}

// gateAll gates every item with cause.
func gateAll(items []Item, cause Cause) []Item {
	for index := range items {
		items[index].gate(cause)
	}
	return items
}

// markAllUnknown records that whether the client loads items cannot be
// told, because the trust source could not be read.
func markAllUnknown(items []Item) []Item {
	for index := range items {
		items[index].markUnknown()
	}
	return items
}
