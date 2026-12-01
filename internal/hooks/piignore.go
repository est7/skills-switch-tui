package hooks

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// piIgnoreFiles are the ignore files Pi 0.84.2 reads in each directory it
// scans for extensions (package-manager.js IGNORE_FILE_NAMES).
var piIgnoreFiles = []string{".gitignore", ".ignore", ".fdignore"}

// piIgnoreRule is one gitignore line, already prefixed with the directory
// that declared it relative to the scan root, as Pi's prefixIgnorePattern
// does.
type piIgnoreRule struct {
	pattern string
	negated bool
	dirOnly bool
}

// piIgnore is the gitignore matcher Pi builds while it scans a directory:
// rules from each scanned directory's ignore files, the last matching rule
// deciding.
type piIgnore struct {
	rules []piIgnoreRule
}

// add reads dir's ignore files. prefix is dir relative to the scan root,
// with a trailing slash, or empty for the root itself.
func (m *piIgnore) add(dir, prefix string) {
	for _, name := range piIgnoreFiles {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		for line := range strings.SplitSeq(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
			if rule, ok := parsePiIgnoreLine(line, prefix); ok {
				m.rules = append(m.rules, rule)
			}
		}
	}
}

// parsePiIgnoreLine is prefixIgnorePattern followed by how the ignore
// package reads the line: blank lines and comments drop out, `!` negates,
// a trailing `/` matches directories only, and a pattern holding a `/`
// before its end is anchored to its directory.
func parsePiIgnoreLine(line, prefix string) (piIgnoreRule, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || (strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, `\#`)) {
		return piIgnoreRule{}, false
	}
	pattern := strings.TrimRight(line, " \t")
	var rule piIgnoreRule
	switch {
	case strings.HasPrefix(pattern, "!"):
		rule.negated = true
		pattern = pattern[1:]
	case strings.HasPrefix(pattern, `\!`), strings.HasPrefix(pattern, `\#`):
		pattern = pattern[1:]
	}
	if rest, ok := strings.CutSuffix(pattern, "/"); ok {
		rule.dirOnly = true
		pattern = rest
	}
	// Pi prefixes every pattern of a nested ignore file with its directory,
	// which anchors it there; only a root-level pattern without a slash
	// matches at any depth.
	anchored := prefix != "" || strings.Contains(pattern, "/")
	pattern = strings.TrimPrefix(pattern, "/")
	if pattern == "" {
		return piIgnoreRule{}, false
	}
	rule.pattern = prefix + pattern
	if !anchored {
		rule.pattern = "**/" + pattern
	}
	return rule, true
}

// ignores reports whether rel, a slash-separated path relative to the scan
// root, is ignored. As in git, once a parent directory is ignored nothing
// under it can be re-included.
func (m *piIgnore) ignores(rel string, isDir bool) bool {
	segments := strings.Split(rel, "/")
	for end := 1; end < len(segments); end++ {
		if m.matches(strings.Join(segments[:end], "/"), true) {
			return true
		}
	}
	return m.matches(rel, isDir)
}

// matches applies the rules to one path, the last matching rule deciding.
func (m *piIgnore) matches(rel string, isDir bool) bool {
	ignored := false
	for _, rule := range m.rules {
		if rule.dirOnly && !isDir {
			continue
		}
		if ok, err := doublestar.Match(rule.pattern, rel); err == nil && ok {
			ignored = !rule.negated
		}
	}
	return ignored
}
