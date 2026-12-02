package hooks

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/est7/skills-switch-tui/internal/client"
)

const (
	// managedPrefix names every directory or link skills-switch generates in
	// a client's native user config, so it never collides with a plugin.
	managedPrefix = "skills-switch-"
	// managedMarkerFile proves a generated directory is skills-switch's, as
	// internal/projection does for copied Skills.
	managedMarkerFile = ".skills-switch-managed.json"
)

// managedCommand reports whether command is the stable runner invocation
// skills-switch writes for a bundle handler (spec §3.3):
// '<absolute skills-switch>' hooks run --client <client> <bundle>/<handler>.
// A bare or relative program never counts, because skills-switch never
// writes one.
func managedCommand(command string, clientID client.ID) bool {
	program, rest, ok := splitProgram(command)
	if !ok || !filepath.IsAbs(program) || filepath.Base(program) != "skills-switch" {
		return false
	}
	fields := strings.Fields(rest)
	if len(fields) != 5 || fields[0] != "hooks" || fields[1] != "run" || fields[2] != "--client" || fields[3] != string(clientID) {
		return false
	}
	bundle, handler, ok := strings.Cut(fields[4], "/")
	return ok && bundle != "" && handler != "" && !strings.Contains(handler, "/")
}

// splitProgram splits a shell command into its program, single-quoted or
// bare, and the rest.
func splitProgram(command string) (string, string, bool) {
	if quoted, ok := strings.CutPrefix(command, "'"); ok {
		program, rest, closed := strings.Cut(quoted, "'")
		return program, rest, closed && program != ""
	}
	program, rest, _ := strings.Cut(command, " ")
	return program, rest, program != ""
}

// managedPluginDir reports whether dir is a plugin directory skills-switch
// generated: its name carries the managed prefix and it holds the marker.
func managedPluginDir(dir string) bool {
	if !strings.HasPrefix(filepath.Base(dir), managedPrefix) {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, managedMarkerFile))
	return err == nil && info.Mode().IsRegular()
}

// managedExtensionLink reports whether path is a skills-switch Pi extension:
// a skills-switch-*.ts link into the resources hook bundles.
func managedExtensionLink(path, resourcesRoot string) bool {
	name := filepath.Base(path)
	if resourcesRoot == "" || !strings.HasPrefix(name, managedPrefix) || filepath.Ext(name) != ".ts" {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	target, err := filepath.EvalSymlinks(path)
	return err == nil && within(target, canonical(filepath.Join(resourcesRoot, "hooks", ".bundles")))
}
