package hooks

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/loaful/agentrig/internal/client"
)

const (
	// managedPrefix names every directory or link rig generates in
	// a client's native user config, so it never collides with a plugin.
	managedPrefix = "rig-"
	// managedMarkerFile proves a generated directory is rig's, as
	// internal/projection does for copied Skills.
	managedMarkerFile = ".rig-managed.json"
)

// RunnerInvocation is a parsed stable runner command: the program it names
// and the bundle handler it runs.
type RunnerInvocation struct {
	Program string
	Bundle  string
	Handler string
}

// ParseRunnerCommand parses command as the stable runner invocation
// rig writes for a bundle handler on clientID (spec §3.3):
// '<absolute rig>' hooks run --client <client> <bundle>/<handler>.
// A bare or relative program never parses, because rig never
// writes one; a command for another client does not parse either. Any
// absolute rig counts, so a moved binary still names its rows.
func ParseRunnerCommand(command string, clientID client.ID) (RunnerInvocation, bool) {
	program, rest, ok := splitProgram(command)
	if !ok || !filepath.IsAbs(program) || filepath.Base(program) != runnerProgramName {
		return RunnerInvocation{}, false
	}
	fields := strings.Fields(rest)
	if len(fields) != 5 || fields[0] != "hooks" || fields[1] != "run" || fields[2] != "--client" || fields[3] != string(clientID) {
		return RunnerInvocation{}, false
	}
	bundle, handler, ok := strings.Cut(fields[4], "/")
	if !ok || bundle == "" || handler == "" || strings.Contains(handler, "/") {
		return RunnerInvocation{}, false
	}
	return RunnerInvocation{Program: program, Bundle: bundle, Handler: handler}, true
}

// managedCommand reports whether command is a stable runner invocation on
// clientID.
func managedCommand(command string, clientID client.ID) bool {
	_, ok := ParseRunnerCommand(command, clientID)
	return ok
}

// runnerProgramName is the executable the stable runner command names.
const runnerProgramName = "rig"

// RunnerProgram resolves the program the stable runner command names: the
// absolute rig on PATH, kept as PATH spells it. It is not
// resolved through symlinks, so a Homebrew install keeps naming
// /opt/homebrew/bin/rig and survives `brew upgrade`, which
// replaces the versioned Cellar directory the link points into.
func RunnerProgram() (string, error) {
	program, err := exec.LookPath(runnerProgramName)
	if err != nil {
		return "", fmt.Errorf("find %s on PATH: %w", runnerProgramName, err)
	}
	return program, CheckRunnerProgram(program)
}

// CheckRunnerProgram reports why program cannot be the runner command's
// program: it must be an absolute path named rig outside a
// Homebrew Cellar, and must survive single quoting, which a quote or a
// control character would break.
func CheckRunnerProgram(program string) error {
	switch {
	case !filepath.IsAbs(program):
		return fmt.Errorf("runner program %q must be an absolute path", program)
	case filepath.Base(program) != runnerProgramName:
		return fmt.Errorf("runner program %q must be named %s", program, runnerProgramName)
	case strings.Contains(filepath.ToSlash(program), "/Cellar/"):
		return fmt.Errorf("runner program %q is inside a Homebrew Cellar, which `brew upgrade` removes; put its bin link on PATH", program)
	case strings.ContainsFunc(program, func(r rune) bool { return r == '\'' || unicode.IsControl(r) }):
		return fmt.Errorf("runner program %q holds a quote or control character", program)
	}
	return nil
}

// RunnerCommand is the native command a projection writes for one handler
// (spec §3.3): '<program>' hooks run --client <client> <bundle>/<handler>.
// managedCommand recognizes exactly what it returns.
func RunnerCommand(program string, clientID client.ID, bundle, handler string) (string, error) {
	if err := CheckRunnerProgram(program); err != nil {
		return "", err
	}
	if !idPattern.MatchString(bundle) || !idPattern.MatchString(handler) {
		return "", fmt.Errorf("hook target %q must be <bundle>/<handler>", bundle+"/"+handler)
	}
	if strings.ContainsFunc(string(clientID), unicode.IsSpace) || clientID == "" {
		return "", errors.New("client id must be one word")
	}
	return "'" + program + "' hooks run --client " + string(clientID) + " " + bundle + "/" + handler, nil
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

// managedPluginDir reports whether dir is a plugin directory rig
// generated: its name carries the managed prefix and it holds the marker.
func managedPluginDir(dir string) bool {
	if !strings.HasPrefix(filepath.Base(dir), managedPrefix) {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, managedMarkerFile))
	return err == nil && info.Mode().IsRegular()
}

// managedExtensionLink reports whether path is a rig Pi extension:
// a rig-*.ts link into the resources hook bundles.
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
