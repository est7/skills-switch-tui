//go:build !windows

package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestSourceGitAuthSanitizationAndSignalExitCodes exercises an offline git
// shim against the real compiled binary to verify:
//  1. Upstream Git auth failure maps to exit 3 (auth_required) and strips
//     embedded URL userinfo credentials from error output (S2-4, S2-6).
//  2. SIGINT and SIGTERM during a running command exit 130 and 143 (S2-5).
func TestSourceGitAuthSanitizationAndSignalExitCodes(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "rig")
	build := exec.Command("go", "build", "-o", binary, "github.com/loaful/agentrig/cmd/rig")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build rig: %v\n%s", err, out)
	}

	// Set up an initialized catalog repo under a scratch HOME so `sources add`
	// reaches `git clone`.
	initCatalog := func(t *testing.T) (home, resources string) {
		t.Helper()
		home = t.TempDir()
		resources = filepath.Join(home, ".agents", "resources")
		cmd := exec.Command(binary, "init")
		cmd.Env = append(os.Environ(), "HOME="+home, "RIG_RESOURCES=", "RIG_STATE_DIR="+filepath.Join(home, "state"), "RIG_LANG=en")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("rig init: %v\n%s", err, out)
		}
		return home, resources
	}

	t.Run("auth failure exits 3 and strips URL credentials", func(t *testing.T) {
		home, _ := initCatalog(t)
		shimDir := t.TempDir()
		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Skip("git not on PATH")
		}
		shim := filepath.Join(shimDir, "git")
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"clone\" ]; then\n" +
			"  echo \"fatal: Authentication failed for 'https://ci:synth-secret-pw-991@example.invalid/owner/repo.git/'\" >&2\n" +
			"  exit 128\n" +
			"fi\n" +
			"exec '" + realGit + "' \"$@\"\n"
		if err := os.WriteFile(shim, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}

		cmd := exec.Command(binary, "sources", "add", "https://ci:synth-secret-pw-991@example.invalid/owner/repo.git")
		cmd.Env = append(os.Environ(),
			"HOME="+home,
			"RIG_RESOURCES=",
			"RIG_STATE_DIR="+filepath.Join(home, "state"),
			"RIG_LANG=en",
			"PATH="+shimDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		runErr := cmd.Run()
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) || exitErr.ExitCode() != ExitAuth {
			t.Fatalf("auth failure exit = %v, want %d\nstdout: %s\nstderr: %s", runErr, ExitAuth, stdout.String(), stderr.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("auth failure wrote stderr in JSON mode: %q", stderr.String())
		}
		if strings.Contains(stdout.String(), "synth-secret-pw-991") {
			t.Fatalf("auth failure leaked credential in stdout:\n%s", stdout.String())
		}
		cliErr, _ := decodeFailureData[any](t, stdout.Bytes())
		if cliErr.Code != ErrCodeAuthRequired {
			t.Fatalf("error code = %q, want %q", cliErr.Code, ErrCodeAuthRequired)
		}
	})

	t.Run("successful sources add strips URL credentials from JSON output", func(t *testing.T) {
		home, _ := initCatalog(t)
		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Skip("git not on PATH")
		}
		// Create a local upstream repo with one skill so git clone/submodule add succeeds offline.
		upstream := filepath.Join(t.TempDir(), "upstream")
		writeCLISkill(t, filepath.Join(upstream, "skills", "demo"), "demo")
		for _, args := range [][]string{
			{"init", "-b", "main"},
			{"config", "user.email", "test@example.invalid"},
			{"config", "user.name", "Test"},
			{"add", "."},
			{"commit", "-m", "init"},
		} {
			c := exec.Command(realGit, args...)
			c.Dir = upstream
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}

		// Git shim rewrites the synthetic credentialed URL to the local upstream repo.
		shimDir := t.TempDir()
		shim := filepath.Join(shimDir, "git")
		wrapper := "#!/bin/sh\n" +
			"n=$#\n" +
			"i=0\n" +
			"while [ $i -lt $n ]; do\n" +
			"  arg=$1; shift\n" +
			"  if [ \"$arg\" = \"https://ci:synth-secret-pw-991@example.invalid/owner/repo.git\" ]; then\n" +
			"    set -- \"$@\" '" + upstream + "'\n" +
			"  else\n" +
			"    set -- \"$@\" \"$arg\"\n" +
			"  fi\n" +
			"  i=$((i + 1))\n" +
			"done\n" +
			"exec '" + realGit + "' -c protocol.file.allow=always \"$@\"\n"
		if err := os.WriteFile(shim, []byte(wrapper), 0o755); err != nil {
			t.Fatal(err)
		}

		cmd := exec.Command(binary, "sources", "add", "https://ci:synth-secret-pw-991@example.invalid/owner/repo.git")
		cmd.Env = append(os.Environ(),
			"HOME="+home,
			"RIG_RESOURCES=",
			"RIG_STATE_DIR="+filepath.Join(home, "state"),
			"RIG_LANG=en",
			"PATH="+shimDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("sources add failed: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("sources add wrote stderr in JSON mode: %q", stderr.String())
		}
		if strings.Contains(stdout.String(), "synth-secret-pw-991") {
			t.Fatalf("sources add success output leaked credential:\n%s", stdout.String())
		}
		added := decodeJSON[sourceAddOutput](t, stdout.Bytes())
		if added.URL != "https://example.invalid/owner/repo.git" {
			t.Fatalf("sanitized URL = %q, want %q", added.URL, "https://example.invalid/owner/repo.git")
		}
	})

	for _, tc := range []struct {
		name     string
		sig      syscall.Signal
		wantExit int
	}{
		{name: "SIGINT exits 130", sig: syscall.SIGINT, wantExit: ExitInterrupt},
		{name: "SIGTERM exits 143", sig: syscall.SIGTERM, wantExit: ExitTerminated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, _ := initCatalog(t)
			shimDir := t.TempDir()
			marker := filepath.Join(t.TempDir(), "clone-started")
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Skip("git not on PATH")
			}
			shim := filepath.Join(shimDir, "git")
			script := "#!/bin/sh\n" +
				"if [ \"$1\" = \"clone\" ]; then\n" +
				"  : > '" + marker + "'\n" +
				"  sleep 30\n" +
				"  exit 1\n" +
				"fi\n" +
				"exec '" + realGit + "' \"$@\"\n"
			if err := os.WriteFile(shim, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command(binary, "sources", "add", "https://example.invalid/owner/repo.git")
			cmd.Env = append(os.Environ(),
				"HOME="+home,
				"RIG_RESOURCES=",
				"RIG_STATE_DIR="+filepath.Join(home, "state"),
				"RIG_LANG=en",
				"PATH="+shimDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(marker); err == nil {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
			if _, err := os.Stat(marker); err != nil {
				_ = cmd.Process.Kill()
				t.Fatalf("git clone shim never started (stdout=%q stderr=%q)", stdout.String(), stderr.String())
			}
			if err := cmd.Process.Signal(tc.sig); err != nil {
				t.Fatal(err)
			}
			waitErr := cmd.Wait()
			var exitErr *exec.ExitError
			if !errors.As(waitErr, &exitErr) || exitErr.ExitCode() != tc.wantExit {
				t.Fatalf("signal %v exit = %v, want %d\nstdout: %s\nstderr: %s", tc.sig, waitErr, tc.wantExit, stdout.String(), stderr.String())
			}
		})
	}
}
