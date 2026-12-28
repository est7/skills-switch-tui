package hooks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// codexProject is what Codex 0.180.0 works out once about the folder it runs
// in, before it reads a project layer (config/src/loader/mod.rs
// project_trust_context).
type codexProject struct {
	dir string
	// root is the project root: the nearest folder from dir up that holds a
	// project_root_markers entry, .git by default, or dir without one.
	root string
	// checkout is the root of the Git checkout around dir, and trustRoot the
	// checkout whose trust also counts for it: itself, or the main checkout
	// of a linked worktree. Either is empty when there is none.
	checkout  string
	trustRoot string
}

func newCodexProject(dir string, user codexConfig) codexProject {
	markers := user.markers
	if markers == nil {
		markers = []string{".git"}
	}
	project := codexProject{dir: dir, root: dir}
	if root, ok := codexMarkerRoot(dir, markers); ok {
		project.root = root
	}
	if checkout, ok := codexMarkerRoot(dir, []string{".git"}); ok {
		project.checkout = checkout
		project.trustRoot = codexTrustRoot(checkout)
	}
	return project
}

// codexMarkerRoot is discover_project_root: the nearest folder from dir up
// that holds one of markers, links followed. A .git folder without a HEAD is
// no repository and does not count.
func codexMarkerRoot(dir string, markers []string) (string, bool) {
	for _, current := range ancestors(dir, "") {
		for _, marker := range markers {
			path := filepath.Join(current, marker)
			info, err := os.Stat(path)
			if err != nil {
				continue
			}
			if marker == ".git" && info.IsDir() {
				if _, err := os.Stat(filepath.Join(path, "HEAD")); err != nil {
					continue
				}
			}
			return current, true
		}
	}
	return "", false
}

// codexGitFileLimit is MAX_GIT_METADATA_FILE_BYTES.
const codexGitFileLimit = 64 * 1024

// codexTrustRoot is git-utils/src/trust.rs validate_checkout: a checkout with
// a .git folder is its own trust root. One with a .git file is a linked
// worktree, whose trust root is the main checkout, but only while the main
// checkout's record of the worktree names this very folder. For any other
// .git file (a submodule's, a broken one, that of a worktree moved without
// git worktree move) it is empty.
func codexTrustRoot(checkout string) string {
	dotGit := filepath.Join(checkout, ".git")
	if isDir(dotGit) {
		return checkout
	}
	gitDir, ok := codexGitPointer(dotGit)
	if !ok {
		return ""
	}
	if info, err := os.Lstat(gitDir); err != nil || !info.IsDir() {
		return ""
	}
	record, err := filepath.EvalSymlinks(gitDir)
	if err != nil || filepath.Base(filepath.Dir(record)) != "worktrees" {
		return ""
	}
	common := filepath.Dir(filepath.Dir(record))
	registered, ok := codexGitPath(filepath.Join(record, "gitdir"), "")
	if !ok || filepath.Base(registered) != ".git" || !samePath(filepath.Dir(registered), checkout) {
		return ""
	}
	if linked, ok := codexGitPath(filepath.Join(record, "commondir"), ""); !ok || !samePath(linked, common) {
		return ""
	}
	main := filepath.Dir(filepath.Dir(filepath.Dir(gitDir)))
	mainGit := filepath.Join(main, ".git")
	if !isDir(mainGit) {
		if mainGit, ok = codexGitPointer(mainGit); !ok {
			return ""
		}
	}
	if !samePath(mainGit, common) {
		return ""
	}
	return main
}

// codexGitPointer reads the folder a .git file names.
func codexGitPointer(path string) (string, bool) {
	return codexGitPath(path, "gitdir:")
}

// codexGitPath reads the path a Git metadata file holds after prefix,
// relative to the file's folder.
func codexGitPath(path, prefix string) (string, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > codexGitFileLimit {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), prefix)
	target = strings.TrimSpace(target)
	if !ok || target == "" {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return target, true
}

// samePath reports whether two existing paths resolve to the same one.
func samePath(left, right string) bool {
	l, lerr := filepath.EvalSymlinks(left)
	r, rerr := filepath.EvalSymlinks(right)
	return lerr == nil && rerr == nil && l == r
}

// layers lists the folders whose .codex folder Codex reads as project layers:
// from the project root down to the project itself, lowest precedence first
// (discover_project_layers). A .codex folder that is CODEX_HOME is the user
// layer, not a project one.
func (p codexProject) layers(codexHome string) []string {
	var dirs []string
	for _, dir := range ancestors(p.dir, p.root) {
		dotCodex := filepath.Join(dir, ".codex")
		if !isDir(dotCodex) || canonical(dotCodex) == canonical(codexHome) {
			continue
		}
		dirs = append([]string{dir}, dirs...)
	}
	return dirs
}

// hooksFolder is the .codex folder the project layer at dir takes its hook
// declarations from. In a linked worktree Codex keeps the layer's other
// settings, [features] and trust included, but reads both hooks.json and
// inline config.toml hooks from the same relative folder of the main checkout
// (root_checkout_hooks_folder_for_dir, merge_root_checkout_project_hooks). It
// reports whether the folder was mapped.
func (p codexProject) hooksFolder(dir string) (string, bool) {
	own := filepath.Join(dir, ".codex")
	if p.trustRoot == "" || p.trustRoot == p.checkout || !within(dir, p.checkout) {
		return own, false
	}
	relative, err := filepath.Rel(p.checkout, dir)
	if err != nil {
		return own, false
	}
	return filepath.Join(p.trustRoot, relative, ".codex"), true
}

// codexProjectTrust is whether Codex loads a project .codex layer: its
// hooks.json, inline hooks, and [features]. Codex 0.180.0 loads a project
// layer only when its directory's [projects."<dir>"].trust_level in the user
// config is "trusted" (codex-rs config/src/loader/mod.rs decision_for_dir).
type codexProjectTrust struct {
	known   bool
	trusted bool
	cause   Cause
}

func (t codexProjectTrust) apply(item *Item) {
	switch {
	case t.trusted:
	case !t.known:
		item.markUnknown()
	default:
		item.gate(t.cause)
	}
}

// trust looks up the trust of the project layer at dir as decision_for_dir
// does: the folder's own key, then the project root's, then the trust root's.
// Each key is tried as the canonical path, then as given. Unreadable user
// config leaves trust unknown.
func (p codexProject) trust(dir string, user codexConfig) codexProjectTrust {
	if !user.read && !user.absent {
		return codexProjectTrust{}
	}
	dirs := []string{dir, p.root}
	if p.trustRoot != "" {
		dirs = append(dirs, p.trustRoot)
	}
	for _, candidate := range dirs {
		for _, key := range []string{canonical(candidate), filepath.Clean(candidate)} {
			level, ok := user.projects[key]
			if !ok {
				continue
			}
			if level == "trusted" {
				return codexProjectTrust{known: true, trusted: true}
			}
			return codexProjectTrust{known: true, cause: Cause{Setting: fmt.Sprintf("projects.%q.trust_level", key), Value: level, Path: user.path}}
		}
	}
	key := canonical(dirs[len(dirs)-1])
	return codexProjectTrust{known: true, cause: Cause{Setting: fmt.Sprintf("projects.%q.trust_level", key), Value: "unset", Path: user.path}}
}
