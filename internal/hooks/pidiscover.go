package hooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// Extension discovery as Pi 0.84.2 dist/core/package-manager.js does it,
// statically: nothing is imported or run.

// piManifest is the `pi` field of a package.json: the resource lists Pi
// reads, nil when the field is absent or not a list of strings
// (readPiManifest).
type piManifest struct {
	extensions  []string
	hasResource bool
}

func readPiManifest(packageJSON string) (piManifest, bool) {
	data, err := os.ReadFile(packageJSON)
	if err != nil {
		return piManifest{}, false
	}
	var pkg struct {
		Pi map[string]json.RawMessage `json:"pi"`
	}
	if json.Unmarshal(stripBOM(data), &pkg) != nil || pkg.Pi == nil {
		return piManifest{}, false
	}
	var manifest piManifest
	for _, field := range []string{"extensions", "skills", "prompts", "themes"} {
		var entries []string
		if raw, ok := pkg.Pi[field]; ok && json.Unmarshal(raw, &entries) == nil && entries != nil {
			manifest.hasResource = true
			if field == "extensions" {
				manifest.extensions = entries
			}
		}
	}
	return manifest, true
}

// piEntryPoints is resolveExtensionEntries: a directory's package.json
// `pi.extensions` that exist, else its index.ts or index.js.
func piEntryPoints(dir string) []string {
	if manifest, ok := readPiManifest(filepath.Join(dir, "package.json")); ok && len(manifest.extensions) > 0 {
		var entries []string
		for _, entry := range manifest.extensions {
			path := filepath.Join(dir, entry)
			if _, err := os.Stat(path); err == nil {
				entries = append(entries, path)
			}
		}
		if len(entries) > 0 {
			return entries
		}
	}
	for _, index := range []string{"index.ts", "index.js"} {
		path := filepath.Join(dir, index)
		if _, err := os.Stat(path); err == nil {
			return []string{path}
		}
	}
	return nil
}

// piDiscover is collectAutoExtensionEntries: the directory's own entry
// points, else each .ts or .js file in it and each subdirectory's entry
// points, one level deep. Symlinks are followed; dot entries, node_modules,
// and what the directory's .gitignore, .ignore, or .fdignore ignore are
// skipped. An entry point a manifest or index names is never ignored.
func piDiscover(dir string) []string {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil
	}
	if entries := piEntryPoints(dir); entries != nil {
		return entries
	}
	children, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	ignore := &piIgnore{}
	ignore.add(dir, "")
	var entries []string
	for _, child := range children {
		name := child.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil || ignore.ignores(name, info.IsDir()) {
			continue
		}
		switch {
		case info.Mode().IsRegular() && (strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".js")):
			entries = append(entries, path)
		case info.IsDir():
			entries = append(entries, piEntryPoints(path)...)
		}
	}
	return entries
}

// piFilesFromPaths is collectFilesFromPaths: a file names itself, a
// directory is discovered, a missing path adds nothing.
func piFilesFromPaths(paths []string) []string {
	var files []string
	for _, path := range paths {
		info, err := os.Stat(path)
		switch {
		case err != nil:
		case info.Mode().IsRegular():
			files = append(files, path)
		case info.IsDir():
			files = append(files, piDiscover(path)...)
		}
	}
	return files
}

// piManifestFiles is collectFilesFromManifestEntries: the non-filter
// entries of a manifest list, a glob expanded inside root without dot
// segments.
func piManifestFiles(entries []string, root string) []string {
	var paths []string
	for _, entry := range entries {
		if isPiOverride(entry) {
			continue
		}
		if !strings.ContainsAny(entry, "*?") {
			paths = append(paths, filepath.Join(root, entry))
			continue
		}
		matches, err := doublestar.Glob(os.DirFS(root), strings.TrimPrefix(filepath.ToSlash(entry), "./"))
		if err != nil {
			continue
		}
		var visible []string
		for _, match := range matches {
			if !hasDotSegment(match) {
				visible = append(visible, filepath.Join(root, filepath.FromSlash(match)))
			}
		}
		sort.Strings(visible)
		paths = append(paths, visible...)
	}
	return piFilesFromPaths(paths)
}

func hasDotSegment(path string) bool {
	for segment := range strings.SplitSeq(path, "/") {
		if strings.HasPrefix(segment, ".") && segment != ".." {
			return true
		}
	}
	return false
}

// stripBOM drops a leading UTF-8 byte order mark, as Pi's stripBom does
// before it parses JSON.
func stripBOM(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}

// piManifestProblem reports a package.json that exists but is not JSON.
// Pi then reads the package as having no manifest.
func piManifestProblem(root string) error {
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return nil
	}
	var value any
	if err := json.Unmarshal(stripBOM(data), &value); err != nil {
		return fmt.Errorf("parse package.json: %w", err)
	}
	return nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
