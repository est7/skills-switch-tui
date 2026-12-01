package hooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	npmsemver "github.com/Masterminds/semver/v3"
)

// piSource is a parsed `packages` source: an npm package with its version
// spec, a git repository by host and path, or a local path.
type piSource struct {
	kind    string
	name    string
	version string
	host    string
	path    string
}

// parsePiSource is Pi 0.84.2 parseSource: npm:<name>[@<spec>], a git
// source, or else a local path.
func parsePiSource(source string) piSource {
	source = strings.TrimSpace(source)
	if spec, ok := strings.CutPrefix(source, "npm:"); ok {
		name, version := parseNpmSpec(strings.TrimSpace(spec))
		return piSource{kind: "npm", name: name, version: version}
	}
	if git, ok := parsePiGit(source); ok {
		return git
	}
	return piSource{kind: "local", path: source}
}

// npmSpec is parseNpmSpec: a name, scoped or not, then an optional
// @<version or range>.
var npmSpec = regexp.MustCompile(`^(@?[^@]+(?:/[^@]+)?)(?:@(.+))?$`)

func parseNpmSpec(spec string) (string, string) {
	match := npmSpec.FindStringSubmatch(spec)
	if match == nil {
		return spec, ""
	}
	return match[1], match[2]
}

// parsePiGit is Pi 0.84.2 parseGitUrl for the sources it installs: with a
// git: prefix any host/path shorthand, git@host:path, or URL; without it
// only an https://, http://, ssh://, or git:// URL. A ref follows `@` after
// the repository path or `#`; a trailing `.git` is dropped. It reports false
// for what Pi treats as a local path.
func parsePiGit(source string) (piSource, bool) {
	trimmed := strings.TrimSpace(source)
	rest, prefixed := strings.CutPrefix(trimmed, "git:")
	rest = strings.TrimSpace(rest)
	scheme := ""
	for _, candidate := range []string{"https://", "http://", "ssh://", "git://"} {
		if strings.HasPrefix(strings.ToLower(rest), candidate) {
			scheme = candidate
		}
	}
	if !prefixed && scheme == "" {
		return piSource{}, false
	}
	var host, path string
	switch {
	case strings.HasPrefix(rest, "git@"):
		var ok bool
		host, path, ok = strings.Cut(strings.TrimPrefix(rest, "git@"), ":")
		if !ok {
			return piSource{}, false
		}
	case scheme != "":
		parsed, err := url.Parse(rest)
		if err != nil {
			return piSource{}, false
		}
		host, path = parsed.Hostname(), strings.TrimLeft(parsed.Path, "/")
	case piHostedGitShortcuts[strings.SplitN(rest, ":", 2)[0]] != "" && strings.Contains(rest, ":"):
		shortcut, repo, _ := strings.Cut(rest, ":")
		host, path = piHostedGitShortcuts[shortcut], repo
	default:
		var ok bool
		host, path, ok = strings.Cut(rest, "/")
		if !ok || (!strings.Contains(host, ".") && host != "localhost") {
			return piSource{}, false
		}
	}
	host = strings.ToLower(host)
	// A URL keeps its #fragment out of the path; hosted-git-info strips one
	// from a shorthand on the hosts it knows. Elsewhere Pi keeps it.
	if scheme != "" || piHostedGitHosts[host] {
		path, _, _ = strings.Cut(path, "#")
	}
	path, _, _ = strings.Cut(path, "@")
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || strings.Count(path, "/") < 1 || strings.Contains(path, "\\") || strings.Contains(path, "..") || strings.Contains(host, "/") {
		return piSource{}, false
	}
	return piSource{kind: "git", host: host, path: path}, true
}

// piHostedGitShortcuts are the <shortcut>:<user>/<repo> forms
// hosted-git-info accepts after Pi's git: prefix.
var piHostedGitShortcuts = map[string]string{"github": "github.com", "gitlab": "gitlab.com", "bitbucket": "bitbucket.org", "gist": "gist.github.com", "sourcehut": "git.sr.ht"}

// piHostedGitHosts are the hosts hosted-git-info, which Pi parses git
// shorthands with, recognises.
var piHostedGitHosts = map[string]bool{"github.com": true, "gitlab.com": true, "bitbucket.org": true, "gist.github.com": true, "git.sr.ht": true}

// checkNpmInstall is Pi's installedNpmMatchesConfiguredVersion: an
// installed npm package counts only when its package.json has a version
// that satisfies the configured spec. A spec that is no semver version or
// range accepts any version (Pi keeps no range for it).
func checkNpmInstall(root string, parsed piSource) error {
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return fmt.Errorf("installed npm package has no readable package.json: %w", err)
	}
	var pkg struct {
		Version any `json:"version"`
	}
	if err := json.Unmarshal(stripBOM(data), &pkg); err != nil {
		return fmt.Errorf("installed npm package.json: %w", err)
	}
	installed, ok := pkg.Version.(string)
	if !ok || installed == "" {
		return errors.New("installed npm package.json has no version")
	}
	if parsed.version == "" {
		return nil
	}
	satisfied, known := npmSatisfies(installed, parsed.version)
	if known && !satisfied {
		return fmt.Errorf("installed version %q does not satisfy %q", installed, parsed.version)
	}
	return nil
}

// npmSemverVersion is a full version with optional prerelease and build.
var npmSemverVersion = regexp.MustCompile(`\d+\.\d+\.\d+-[0-9A-Za-z.-]+`)

// npmSatisfies is node-semver's satisfies(version, range) as Pi calls it
// (no loose parsing, no includePrerelease). The version may be padded with
// spaces and carry one leading "v". A prerelease version satisfies a
// `||` branch only when a comparator of that branch is a prerelease of the
// same major.minor.patch. known is false when the range is no semver range,
// for which Pi accepts any installed version.
func npmSatisfies(installed, spec string) (satisfied, known bool) {
	if _, err := npmsemver.NewConstraint(spec); err != nil {
		return false, false
	}
	version, err := npmsemver.StrictNewVersion(strings.TrimPrefix(strings.TrimSpace(installed), "v"))
	if err != nil {
		return false, true
	}
	for branch := range strings.SplitSeq(spec, "||") {
		constraint, err := npmsemver.NewConstraint(branch)
		if err != nil {
			continue
		}
		if version.Prerelease() != "" && !npmBranchAdmitsPrerelease(branch, version) {
			continue
		}
		if constraint.Check(version) {
			return true, true
		}
	}
	return false, true
}

// npmBranchAdmitsPrerelease reports whether a branch names a prerelease of
// version's major.minor.patch, which node-semver requires before a
// prerelease version can satisfy it. The -0 upper bounds node-semver adds
// to caret, tilde, and x-ranges never admit a version, so they need no
// stand-in here.
func npmBranchAdmitsPrerelease(branch string, version *npmsemver.Version) bool {
	for _, match := range npmSemverVersion.FindAllString(branch, -1) {
		comparator, err := npmsemver.StrictNewVersion(match)
		if err == nil && comparator.Major() == version.Major() && comparator.Minor() == version.Minor() && comparator.Patch() == version.Patch() {
			return true
		}
	}
	return false
}
