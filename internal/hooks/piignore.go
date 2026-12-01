package hooks

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// piIgnoreFiles are the ignore files Pi 0.84.2 reads in each directory it
// scans for extensions (package-manager.js IGNORE_FILE_NAMES).
var piIgnoreFiles = []string{".gitignore", ".ignore", ".fdignore"}

// piIgnoreRule is one gitignore line, already prefixed with the directory
// that declared it relative to the scan root, as Pi's prefixIgnorePattern
// does.
type piIgnoreRule struct {
	pattern *regexp.Regexp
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
	glob := prefix + pattern
	if !anchored {
		glob = "**/" + pattern
	}
	compiled, err := regexp.Compile("(?i)^" + gitignoreRegexp(glob) + "$")
	if err != nil {
		return piIgnoreRule{}, false
	}
	rule.pattern = compiled
	return rule, true
}

// gitignoreRegexp translates a gitignore glob the way the ignore package
// Pi uses reads it: `*` and `?` stay inside one path segment, a `**`
// segment spans any number of them, `[...]` is a character class (`!` or
// `^` negates it), a backslash escapes the next character, and everything
// else, braces included, is literal. Matching is case-insensitive, the
// package's default.
func gitignoreRegexp(glob string) string {
	var out strings.Builder
	for index := 0; index < len(glob); index++ {
		c := glob[index]
		switch {
		case strings.HasPrefix(glob[index:], "**/"):
			out.WriteString("(?:.*/)?")
			index += 2
		case strings.HasPrefix(glob[index:], "/**") && index+3 == len(glob):
			out.WriteString("/.*")
			index += 2
		case strings.HasPrefix(glob[index:], "**") && (index == 0 || glob[index-1] == '/') && index+2 == len(glob):
			out.WriteString(".*")
			index++
		case c == '*':
			out.WriteString("[^/]*")
		case c == '?':
			out.WriteString("[^/]")
		case c == '\\' && index+1 < len(glob):
			_, width := utf8.DecodeRuneInString(glob[index+1:])
			out.WriteString(regexp.QuoteMeta(glob[index+1 : index+1+width]))
			index += width
		case c == '[':
			end := strings.IndexByte(glob[index+1:], ']')
			if end < 0 {
				out.WriteString(`\[`)
				continue
			}
			class := glob[index+1 : index+1+end]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			out.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
			index += end + 1
		default:
			_, width := utf8.DecodeRuneInString(glob[index:])
			out.WriteString(regexp.QuoteMeta(glob[index : index+width]))
			index += width - 1
		}
	}
	return out.String()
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
		if rule.pattern.MatchString(rel) {
			ignored = !rule.negated
		}
	}
	return ignored
}
