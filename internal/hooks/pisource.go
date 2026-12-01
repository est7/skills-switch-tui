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
	default:
		var ok bool
		host, path, ok = strings.Cut(rest, "/")
		if !ok || (!strings.Contains(host, ".") && host != "localhost") {
			return piSource{}, false
		}
	}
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
	constraint, err := npmsemver.NewConstraint(parsed.version)
	if parsed.version == "" || err != nil {
		return nil
	}
	version, err := npmsemver.StrictNewVersion(installed)
	if err != nil || !constraint.Check(version) {
		return fmt.Errorf("installed version %q does not satisfy %q", installed, parsed.version)
	}
	return nil
}
