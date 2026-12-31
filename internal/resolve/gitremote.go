package resolve

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"

	"github.com/loaful/agentrig/internal/atomicfile"
	"github.com/loaful/agentrig/internal/source"
)

// readVendorRemoteURL finds the upstream Git remote URL for a vendor checkout
// strictly offline by inspecting <repoRoot>/.gitmodules and the checkout's own
// .git/config (supporting both regular .git directories and submodule gitdir
// files). Any embedded credentials are stripped via source.SanitizeURL.
func readVendorRemoteURL(resourcesRoot, vendorCheckoutPath string) string {
	if vendorCheckoutPath == "" {
		return ""
	}
	canonCheckout := canonicalKey(vendorCheckoutPath)

	// 1. Try .gitmodules in the parent catalog repository (typically ~/.agents/.gitmodules
	//    or resourcesRoot/.gitmodules).
	for _, candidateRoot := range []string{filepath.Dir(resourcesRoot), resourcesRoot} {
		if candidateRoot == "" {
			continue
		}
		if u := readSubmoduleURLFromGitmodules(candidateRoot, canonCheckout); u != "" {
			return source.SanitizeURL(u)
		}
	}

	// 2. Fallback: inspect <vendorCheckout>/.git (directory or gitdir file) config.
	if u := readOriginURLFromGitDir(vendorCheckoutPath); u != "" {
		return source.SanitizeURL(u)
	}
	return ""
}

func readSubmoduleURLFromGitmodules(repoRoot, canonCheckout string) string {
	gitmodulesPath := filepath.Join(repoRoot, ".gitmodules")
	f, err := os.Open(gitmodulesPath)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	canonRepoRoot := canonicalKey(repoRoot)
	var curPath, curURL string
	inSubmodule := false

	checkCurrent := func() string {
		if !inSubmodule || curPath == "" || curURL == "" {
			return ""
		}
		joined := canonicalKey(filepath.Join(canonRepoRoot, filepath.FromSlash(curPath)))
		if joined == canonCheckout {
			return curURL
		}
		return ""
	}

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if section, _, ok := parseGitSectionHeader(line); ok {
			if found := checkCurrent(); found != "" {
				return found
			}
			inSubmodule = strings.EqualFold(section, "submodule")
			curPath = ""
			curURL = ""
			continue
		}
		if !inSubmodule {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := parseGitConfigValue(v)
		switch key {
		case "path":
			curPath = val
		case "url":
			curURL = val
		}
	}
	return checkCurrent()
}

func readOriginURLFromGitDir(checkoutDir string) string {
	gitEntry := filepath.Join(checkoutDir, ".git")
	info, err := os.Lstat(gitEntry)
	if err != nil {
		return ""
	}
	gitDir := gitEntry
	if info.Mode().IsRegular() {
		data, err := os.ReadFile(gitEntry)
		if err != nil {
			return ""
		}
		line, found := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
		if !found {
			return ""
		}
		target := strings.TrimSpace(line)
		if !filepath.IsAbs(target) {
			target = filepath.Join(checkoutDir, target)
		}
		gitDir = target
	}
	configPath := filepath.Join(gitDir, "config")
	f, err := os.Open(configPath)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	inOrigin := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if section, subsection, ok := parseGitSectionHeader(line); ok {
			inOrigin = strings.EqualFold(section, "remote") && subsection == "origin"
			continue
		}
		if !inOrigin {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k), "url") {
			return parseGitConfigValue(v)
		}
	}
	return ""
}

// parseGitSectionHeader parses a git-config(1) section header line such as
// `[submodule "name"]` or `[remote "origin"] # comment` (plus legacy dot form
// `[remote.origin]`), ignoring any unquoted trailing `#`/`;` comment after `]`.
func parseGitSectionHeader(line string) (section, subsection string, ok bool) {
	if !strings.HasPrefix(line, "[") {
		return "", "", false
	}
	inQuote := false
	escaped := false
	closeIdx := -1
	for i := 1; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && inQuote {
			escaped = true
			continue
		}
		if ch == '"' {
			inQuote = !inQuote
			continue
		}
		if ch == ']' && !inQuote {
			closeIdx = i
			break
		}
	}
	if closeIdx < 0 {
		return "", "", false
	}
	rest := strings.TrimSpace(line[closeIdx+1:])
	if rest != "" && !strings.HasPrefix(rest, "#") && !strings.HasPrefix(rest, ";") {
		return "", "", false
	}
	inner := strings.TrimSpace(line[1:closeIdx])
	if inner == "" {
		return "", "", false
	}
	if idx := strings.IndexAny(inner, " \t"); idx >= 0 {
		section = inner[:idx]
		subRaw := strings.TrimSpace(inner[idx+1:])
		if len(subRaw) >= 2 && subRaw[0] == '"' && subRaw[len(subRaw)-1] == '"' {
			subsection = parseGitConfigValue(subRaw)
		} else {
			subsection = subRaw
		}
		return section, subsection, true
	}
	if sec, sub, found := strings.Cut(inner, "."); found {
		return sec, sub, true
	}
	return inner, "", true
}

// parseGitConfigValue decodes a Git config value per git-config(1): strips
// unquoted trailing # or ; comments and outer whitespace, unquotes double-quoted
// spans, and expands standard Git escapes (\", \\, \n, \t, \b).
func parseGitConfigValue(raw string) string {
	s := strings.TrimLeft(raw, " \t")
	var b strings.Builder
	b.Grow(len(s))
	inQuote := false
	escaped := false
	var pendingSpace strings.Builder

	flushSpace := func() {
		if pendingSpace.Len() > 0 {
			b.WriteString(pendingSpace.String())
			pendingSpace.Reset()
		}
	}

	for _, r := range s {
		if escaped {
			flushSpace()
			switch r {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			default:
				b.WriteRune(r)
			}
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == '"' {
			flushSpace()
			inQuote = !inQuote
			continue
		}
		if !inQuote {
			if r == '#' || r == ';' {
				break
			}
			if r == ' ' || r == '\t' {
				pendingSpace.WriteRune(r)
				continue
			}
		}
		flushSpace()
		b.WriteRune(r)
	}
	return b.String()
}

func canonicalKey(p string) string {
	if p == "" {
		return ""
	}
	if c, err := atomicfile.CanonicalPath(p); err == nil {
		return c
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func displayCanonicalPath(p string) string {
	if p == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}
