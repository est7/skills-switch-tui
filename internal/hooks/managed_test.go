package hooks

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/loaful/agentrig/internal/client"
)

func TestRunnerCommandIsTheStableCommandAuditRecognizes(t *testing.T) {
	for _, id := range []client.ID{client.Claude, client.Codex, client.Agy, client.Pi} {
		command, err := RunnerCommand("/opt/homebrew/bin/rig", id, "guard", "pre-bash")
		if err != nil {
			t.Fatal(err)
		}
		if want := "'/opt/homebrew/bin/rig' hooks run --client " + string(id) + " guard/pre-bash"; command != want {
			t.Fatalf("RunnerCommand = %s, want %s", command, want)
		}
		if !managedCommand(command, id) {
			t.Fatalf("managedCommand does not recognize %s", command)
		}
	}
}

func TestRunnerCommandRejectsUnstablePrograms(t *testing.T) {
	for _, tt := range []struct{ program, want string }{
		{"rig", "must be an absolute path"},
		{"./bin/rig", "must be an absolute path"},
		{"/opt/homebrew/Cellar/rig/0.20.0/bin/rig", "inside a Homebrew Cellar"},
		{"/opt/homebrew/bin/rig-dev", "must be named rig"},
		{"/Users/o'neil/bin/rig", "quote or control character"},
		{"/tmp/a\nb/rig", "quote or control character"},
	} {
		if _, err := RunnerCommand(tt.program, client.Claude, "guard", "check"); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Fatalf("RunnerCommand(%q) = %v, want %q", tt.program, err, tt.want)
		}
	}
	for _, target := range [][2]string{{"Guard", "check"}, {"guard", "a/b"}, {"..", "check"}} {
		if _, err := RunnerCommand("/usr/local/bin/rig", client.Claude, target[0], target[1]); err == nil {
			t.Fatalf("RunnerCommand accepted target %s/%s", target[0], target[1])
		}
	}
}

// TestRunnerProgramKeepsThePATHLink proves the resolved program is the PATH
// entry itself, not the Cellar file it links to.
func TestRunnerProgramKeepsThePATHLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks and the bare program name are Unix-only here")
	}
	root := tempResources(t)
	cellar := filepath.Join(root, "Cellar", "rig", "0.20.0", "bin", "rig")
	writeFile(t, cellar, "#!/bin/sh\n")
	if err := os.Chmod(cellar, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cellar, filepath.Join(bin, "rig")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	program, err := RunnerProgram()
	if err != nil || program != filepath.Join(bin, "rig") {
		t.Fatalf("RunnerProgram = %q, %v", program, err)
	}
	t.Setenv("PATH", filepath.Dir(cellar))
	if _, err := RunnerProgram(); err == nil || !strings.Contains(err.Error(), "Cellar") {
		t.Fatalf("RunnerProgram on a Cellar PATH = %v", err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := RunnerProgram(); err == nil {
		t.Fatal("RunnerProgram found rig on an empty PATH")
	}
}
