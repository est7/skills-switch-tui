package hooks

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// Pi resource filters, as Pi 0.84.2 dist/core/package-manager.js applies
// them to extension paths: `!glob` excludes, `+path` force-includes an exact
// path, `-path` force-excludes one, and any other glob includes. A glob
// matches the path relative to the base directory, the file name, or the
// absolute path; an exact path matches the relative or absolute path.
// doublestar stands in for minimatch.

// piVerdict is whether a filter leaves a path enabled and, when it does
// not, the filter entry that decided it.
type piVerdict struct {
	enabled bool
	by      string
}

type piPatterns struct {
	home          string
	includes      []string
	excludes      []string
	forceIncludes []string
	forceExcludes []string
}

func splitPiPatterns(entries []string, home string) piPatterns {
	p := piPatterns{home: home}
	for _, entry := range entries {
		switch {
		case strings.HasPrefix(entry, "+"):
			p.forceIncludes = append(p.forceIncludes, entry[1:])
		case strings.HasPrefix(entry, "-"):
			p.forceExcludes = append(p.forceExcludes, entry[1:])
		case strings.HasPrefix(entry, "!"):
			p.excludes = append(p.excludes, entry[1:])
		default:
			p.includes = append(p.includes, entry)
		}
	}
	return p
}

// isPiPattern reports whether a settings entry filters rather than names a
// path: a prefix or a glob character (isPattern).
func isPiPattern(entry string) bool {
	return strings.HasPrefix(entry, "!") || strings.HasPrefix(entry, "+") || strings.HasPrefix(entry, "-") || strings.ContainsAny(entry, "*?")
}

// isPiOverride reports whether an entry is a `!`, `+`, or `-` filter
// (isOverridePattern).
func isPiOverride(entry string) bool {
	return strings.HasPrefix(entry, "!") || strings.HasPrefix(entry, "+") || strings.HasPrefix(entry, "-")
}

// piOverrides keeps only the `!`, `+`, and `-` entries (getOverridePatterns).
func piOverrides(entries []string) []string {
	var overrides []string
	for _, entry := range entries {
		if isPiOverride(entry) {
			overrides = append(overrides, entry)
		}
	}
	return overrides
}

// apply is applyPatterns: includes select (all when none), excludes drop,
// force-includes add back, and force-excludes drop last.
func (p piPatterns) apply(path, base string) piVerdict {
	verdict := piVerdict{enabled: true}
	if len(p.includes) > 0 && p.matchGlob(path, base, p.includes) == "" {
		data, _ := json.Marshal(p.includes)
		verdict = piVerdict{by: string(data)}
	}
	if verdict.enabled {
		if matched := p.matchGlob(path, base, p.excludes); matched != "" {
			verdict = piVerdict{by: "!" + matched}
		}
	}
	if !verdict.enabled && p.matchExact(path, base, p.forceIncludes) != "" {
		verdict = piVerdict{enabled: true}
	}
	if matched := p.matchExact(path, base, p.forceExcludes); matched != "" {
		verdict = piVerdict{by: "-" + matched}
	}
	return verdict
}

// overrides is isEnabledByOverrides, which auto-discovered resources use:
// apply with the include globs left out.
func (p piPatterns) overrides(path, base string) piVerdict {
	p.includes = nil
	return p.apply(path, base)
}

// delta is applyAutoloadDisabledPatterns: each entry that matches sets the
// path's state, the last match winning; a path no entry matches is left
// to the package entry the delta narrows.
func piDelta(entries []string, path, base, home string) (piVerdict, bool) {
	p := piPatterns{home: home}
	var verdict piVerdict
	matched := false
	for _, entry := range entries {
		target := strings.TrimLeft(entry[:min(1, len(entry))], "+-!") + entry[min(1, len(entry)):]
		exact := strings.HasPrefix(entry, "+") || strings.HasPrefix(entry, "-")
		var hit bool
		if exact {
			hit = p.matchExact(path, base, []string{target}) != ""
		} else {
			hit = p.matchGlob(path, base, []string{target}) != ""
		}
		if hit {
			enabled := !strings.HasPrefix(entry, "-") && !strings.HasPrefix(entry, "!")
			verdict = piVerdict{enabled: enabled}
			if !enabled {
				verdict.by = entry
			}
			matched = true
		}
	}
	return verdict, matched
}

func (p piPatterns) matchGlob(path, base string, patterns []string) string {
	rel := filepath.ToSlash(relPath(base, path))
	name := filepath.Base(path)
	full := filepath.ToSlash(path)
	for _, pattern := range patterns {
		normalized := filepath.ToSlash(expandHome(pattern, p.home))
		for _, candidate := range []string{rel, name, full} {
			if ok, err := doublestar.Match(normalized, candidate); err == nil && ok {
				return pattern
			}
		}
	}
	return ""
}

func (p piPatterns) matchExact(path, base string, patterns []string) string {
	rel := filepath.ToSlash(relPath(base, path))
	full := filepath.ToSlash(path)
	for _, pattern := range patterns {
		normalized := strings.TrimPrefix(strings.TrimPrefix(pattern, "./"), ".\\")
		normalized = filepath.ToSlash(expandHome(normalized, p.home))
		if normalized == rel || normalized == full {
			return pattern
		}
	}
	return ""
}

func relPath(base, path string) string {
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return path
	}
	return rel
}

// expandHome expands a leading `~` the way Pi's normalizePath does.
func expandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return path
}

// resolvePiPath resolves a settings or manifest path against base, after
// expanding `~` (resolvePath).
func resolvePiPath(path, base, home string) string {
	path = expandHome(strings.TrimSpace(path), home)
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}
