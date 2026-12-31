package guide

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/loaful/agentrig/internal/atomicfile"
)

// ConflictError is returned when `rig skill install` refuses to overwrite a
// foreign SKILL.md or a non-regular / symlink target.
type ConflictError struct {
	Path   string
	Reason string
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("%s %s; refusing to overwrite", e.Path, e.Reason)
}

// InstallOptions configures an atomic stub installation.
type InstallOptions struct {
	// Dir is the parent skills directory (writes <Dir>/rig/SKILL.md).
	// Required and must be an absolute path.
	Dir string
	// Bin is the command name embedded in the stub (typically "rig").
	Bin string
	// DryRun computes the result and foreign-file checks without creating
	// directories or writing any file.
	DryRun bool
	// CatalogLocalShared is the active catalog's local/shared skills dir
	// (used to populate NextAction when installing into the catalog).
	CatalogLocalShared string
	// ResourcesRoot is the active resources root for NextAction hints.
	ResourcesRoot string
	// DefaultResourcesRoot is ~/.agents/resources so default NextAction omits
	// redundant --resources flags.
	DefaultResourcesRoot string
}

// InstallResult reports the before-state and action taken (or previewed) by
// Install.
type InstallResult struct {
	Path       string `json:"path"`
	State      string `json:"state"`
	Changed    bool   `json:"changed"`
	DryRun     bool   `json:"dry_run"`
	NextAction string `json:"next_action,omitempty"`
}

// CatalogDir returns <resourcesRoot>/skills/local/shared.
func CatalogDir(resourcesRoot string) string {
	return filepath.Join(resourcesRoot, "skills", "local", "shared")
}

// DefaultDir selects <resourcesRoot>/skills/local/shared when it exists as a
// directory, otherwise <home>/.agents/skills. The bool reports whether the
// catalog directory was chosen.
func DefaultDir(home, resourcesRoot string) (string, bool) {
	if strings.TrimSpace(resourcesRoot) != "" {
		catDir := CatalogDir(resourcesRoot)
		if fi, err := os.Stat(catDir); err == nil && fi.IsDir() {
			return catDir, true
		}
	}
	return filepath.Join(home, ".agents", "skills"), false
}

// Install validates the target path, checks for foreign files or symlinks, and
// atomically writes <Dir>/rig/SKILL.md unless DryRun is set or the stub is
// already current.
func Install(opts InstallOptions) (InstallResult, error) {
	bin := opts.Bin
	if bin == "" {
		bin = SkillName
	}
	dir := filepath.Clean(opts.Dir)
	if dir == "" || dir == "." {
		return InstallResult{}, errors.New("install directory is required")
	}

	if fi, err := os.Stat(dir); err == nil {
		if !fi.IsDir() {
			return InstallResult{}, &ConflictError{Path: dir, Reason: "exists and is not a directory"}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallResult{}, fmt.Errorf("stat %s: %w", dir, err)
	}

	skillDir := filepath.Join(dir, SkillName)
	if lfi, err := os.Lstat(skillDir); err == nil {
		if lfi.Mode()&os.ModeSymlink != 0 || !lfi.IsDir() {
			return InstallResult{}, &ConflictError{Path: skillDir, Reason: "is not a regular directory"}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallResult{}, fmt.Errorf("stat %s: %w", skillDir, err)
	}

	target := filepath.Join(skillDir, "SKILL.md")
	stub := Stub(bin)
	res := InstallResult{
		Path:   target,
		DryRun: opts.DryRun,
	}

	if opts.CatalogLocalShared != "" && samePath(dir, opts.CatalogLocalShared) {
		res.NextAction = enableCommand(bin, opts.ResourcesRoot, opts.DefaultResourcesRoot)
	}

	switch lfi, err := os.Lstat(target); {
	case errors.Is(err, os.ErrNotExist):
		res.State = "missing"
	case err != nil:
		return InstallResult{}, fmt.Errorf("stat %s: %w", target, err)
	case lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular():
		return InstallResult{}, &ConflictError{Path: target, Reason: "is not a regular file"}
	default:
		old, readErr := os.ReadFile(target)
		if readErr != nil {
			return InstallResult{}, fmt.Errorf("read %s: %w", target, readErr)
		}
		switch {
		case string(old) == stub:
			res.State = "current"
		case HasStubMarker(string(old)):
			res.State = "outdated"
		default:
			return InstallResult{}, &ConflictError{Path: target, Reason: "has no " + StubMarker + " frontmatter marker"}
		}
	}

	res.Changed = res.State != "current"
	if res.Changed && !opts.DryRun {
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			return InstallResult{}, fmt.Errorf("create skill directory %s: %w", skillDir, err)
		}
		if err := atomicfile.Write(target, []byte(stub), 0o644); err != nil {
			return InstallResult{}, fmt.Errorf("write %s: %w", target, err)
		}
	}
	return res, nil
}

func samePath(a, b string) bool {
	ca, errA := atomicfile.CanonicalPath(a)
	cb, errB := atomicfile.CanonicalPath(b)
	if errA == nil && errB == nil {
		return ca == cb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func enableCommand(bin, resourcesRoot, defaultResourcesRoot string) string {
	id := "local-shared/" + SkillName + "/" + SkillName
	if resourcesRoot != "" && defaultResourcesRoot != "" && !samePath(resourcesRoot, defaultResourcesRoot) {
		return bin + " --resources " + shellQuote(resourcesRoot) + " skills enable " + id + " --scope global --client claude --client codex"
	}
	return bin + " skills enable " + id + " --scope global --client claude --client codex"
}

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:@+,-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
