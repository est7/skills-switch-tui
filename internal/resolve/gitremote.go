package resolve

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"

	"github.com/est7/agentrig/internal/atomicfile"
	"github.com/est7/agentrig/internal/source"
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
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if found := checkCurrent(); found != "" {
				return found
			}
			header := strings.TrimSpace(line[1 : len(line)-1])
			inSubmodule = strings.HasPrefix(strings.ToLower(header), "submodule ")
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
		val := strings.TrimSpace(v)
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
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			header := strings.TrimSpace(line[1 : len(line)-1])
			inOrigin = strings.EqualFold(header, `remote "origin"`)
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
			return strings.TrimSpace(v)
		}
	}
	return ""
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
