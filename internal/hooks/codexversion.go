package hooks

import (
	"os"
	"sort"
	"strings"
)

// codexDefaultPluginVersion is the cache directory a locally developed
// plugin uses; Codex prefers it over every published version.
const codexDefaultPluginVersion = "local"

// codexActiveVersion picks the cached version directory Codex loads, as
// pinned Codex rust-v0.172.0 core-plugin-common/src/installed.rs
// active_plugin_version does: real directories (a `latest` symlink is not
// one) with a valid version name, `local` when present, otherwise the
// highest. It also returns the versions Codex leaves unused.
func codexActiveVersion(dir string) (string, []string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, false
	}
	var versions []string
	for _, entry := range entries {
		if entry.IsDir() && validCodexVersionSegment(entry.Name()) {
			versions = append(versions, entry.Name())
		}
	}
	if len(versions) == 0 {
		return "", nil, false
	}
	sort.SliceStable(versions, func(i, j int) bool { return compareCodexVersions(versions[i], versions[j]) < 0 })
	active := versions[len(versions)-1]
	for _, version := range versions {
		if version == codexDefaultPluginVersion {
			active = version
		}
	}
	var unused []string
	for _, version := range versions {
		if version != active {
			unused = append(unused, version)
		}
	}
	return active, unused, true
}

func validCodexVersionSegment(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for index := 0; index < len(name); index++ {
		if b := name[index]; !isASCIIAlnum(b) && b != '-' && b != '_' && b != '.' && b != '+' {
			return false
		}
	}
	return true
}

// compareCodexVersions is compare_plugin_versions: SemVer order (the Rust
// semver crate's, build metadata included) when both names parse, byte
// order otherwise.
func compareCodexVersions(left, right string) int {
	l, lok := parseSemver(left)
	r, rok := parseSemver(right)
	if !lok || !rok {
		return strings.Compare(left, right)
	}
	for index := range 3 {
		if c := compareNumeric(l.core[index], r.core[index]); c != 0 {
			return c
		}
	}
	if c := comparePrerelease(l.pre, r.pre); c != 0 {
		return c
	}
	return compareIdentifiers(l.build, r.build, true)
}

type semver struct {
	core  [3]string
	pre   []string
	build []string
}

// parseSemver accepts strict SemVer 2.0.0: no leading `v`, no leading zeros
// in the core or in numeric prerelease identifiers, and non-empty
// identifiers of ASCII letters, digits, and hyphens.
func parseSemver(raw string) (semver, bool) {
	var version semver
	rest, build, hasBuild := strings.Cut(raw, "+")
	core, pre, hasPre := strings.Cut(rest, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	for index, part := range parts {
		if !isNumeric(part) || (len(part) > 1 && part[0] == '0') || len(part) > 20 {
			return semver{}, false
		}
		version.core[index] = part
	}
	if hasPre {
		version.pre = strings.Split(pre, ".")
		for _, identifier := range version.pre {
			if !validIdentifier(identifier) || (isNumeric(identifier) && len(identifier) > 1 && identifier[0] == '0') {
				return semver{}, false
			}
		}
	}
	if hasBuild {
		version.build = strings.Split(build, ".")
		for _, identifier := range version.build {
			if !validIdentifier(identifier) {
				return semver{}, false
			}
		}
	}
	return version, true
}

// comparePrerelease ranks a release above any of its prereleases.
func comparePrerelease(left, right []string) int {
	switch {
	case len(left) == 0 && len(right) == 0:
		return 0
	case len(left) == 0:
		return 1
	case len(right) == 0:
		return -1
	}
	return compareIdentifiers(left, right, false)
}

// compareIdentifiers orders dot-separated identifiers pairwise: numeric
// ones by value and below alphanumeric ones, alphanumeric ones by bytes, a
// shorter list first when it is a prefix. Build metadata keeps leading
// zeros, which rank a numerically equal identifier higher.
func compareIdentifiers(left, right []string, build bool) int {
	for index := 0; index < len(left) && index < len(right); index++ {
		l, r := left[index], right[index]
		ln, rn := isNumeric(l), isNumeric(r)
		var c int
		switch {
		case ln && rn:
			c = compareNumeric(strings.TrimLeft(l, "0"), strings.TrimLeft(r, "0"))
			if c == 0 && build {
				c = compareInt(len(l), len(r))
			}
		case ln:
			c = -1
		case rn:
			c = 1
		default:
			c = strings.Compare(l, r)
		}
		if c != 0 {
			return c
		}
	}
	return compareInt(len(left), len(right))
}

// compareNumeric compares decimal strings without leading zeros.
func compareNumeric(left, right string) int {
	if c := compareInt(len(left), len(right)); c != 0 {
		return c
	}
	return strings.Compare(left, right)
}

func compareInt(left, right int) int {
	switch {
	case left < right:
		return -1
	case left > right:
		return 1
	}
	return 0
}

func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	for index := 0; index < len(s); index++ {
		if s[index] < '0' || s[index] > '9' {
			return false
		}
	}
	return true
}

func validIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for index := 0; index < len(s); index++ {
		if !isASCIIAlnum(s[index]) && s[index] != '-' {
			return false
		}
	}
	return true
}

func isASCIIAlnum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
