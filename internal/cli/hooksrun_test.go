//go:build !windows

package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// writeRunBundle lays out a resources root with one Claude Code bundle
// whose PreToolUse handlers exit 2 with a message, print a decision, or
// hang.
func writeRunBundle(t *testing.T) string {
	t.Helper()
	resources, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(resources, "hooks", ".bundles", "guard")
	files := map[string]string{
		"bundle.yaml": `id: guard
description: test guard
handlers:
  - {id: block, argv: [./hook.sh, block], fallback: run}
  - {id: decide, argv: [./hook.sh, decide], fallback: run}
  - {id: hang, argv: [./hook.sh, hang], fallback: run}
fragments:
  claude-json: claude/hooks.json
`,
		"claude/hooks.json": `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [
  {"type": "command", "command": "./hook.sh block"},
  {"type": "command", "command": "./hook.sh decide"},
  {"type": "command", "command": "./hook.sh hang"}
]}]}}`,
		"hook.sh": `#!/bin/sh
case "$1" in
block) cat >/dev/null; echo "blocked: rm is not allowed" >&2; exit 2 ;;
decide) cat >/dev/null; printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny"}}' ;;
hang) printf 'partial'; sleep 30 ;;
esac
`,
		"../policy.yaml": "overrides:\n  guard/hang: {timeout: 200ms, failMode: closed}\n",
	}
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return resources
}

// TestHooksRunProcessExitCodes runs the real binary, as a client does: the
// handler's exit code, stdout, and stderr reach the client with nothing
// added, and a fail-closed timeout exits 2 with the runner's message.
func TestHooksRunProcessExitCodes(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "skills-switch")
	build := exec.Command("go", "build", "-o", binary, "github.com/est7/skills-switch-tui/cmd/skills-switch")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	resources := writeRunBundle(t)
	home := t.TempDir()
	for _, tt := range []struct {
		target string
		code   int
		stdout string
		stderr string
	}{
		{target: "guard/block", code: 2, stderr: "blocked: rm is not allowed\n"},
		{target: "guard/decide", code: 0, stdout: `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny"}}`},
		{target: "guard/hang", code: 2, stderr: "skills-switch hooks run: guard/hang on claude PreToolUse: timed out after 200ms; failMode closed denies the action\n"},
		{target: "guard/absent", code: 1, stderr: "hook bundle guard has no handler \"absent\"\n"},
	} {
		t.Run(tt.target, func(t *testing.T) {
			command := exec.Command(binary, "--resources", resources, "hooks", "run", "--client", "claude", tt.target)
			command.Env = append(os.Environ(), "HOME="+home, "SKILLS_SWITCH_LANG=en")
			command.Stdin = strings.NewReader(`{"hook_event_name":"PreToolUse","cwd":"/","tool_name":"Bash"}`)
			var stdout, stderr bytes.Buffer
			command.Stdout, command.Stderr = &stdout, &stderr
			err := command.Run()
			code := 0
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tt.code || stdout.String() != tt.stdout || stderr.String() != tt.stderr {
				t.Fatalf("exit %d stdout %q stderr %q, want exit %d stdout %q stderr %q", code, stdout.String(), stderr.String(), tt.code, tt.stdout, tt.stderr)
			}
		})
	}
}

// TestHooksRunRejectsAnUnknownPolicyField runs the real binary: a policy
// field outside the schema stops the hook with exit 1 and an actionable
// error on stderr, and the handler never runs.
func TestHooksRunRejectsAnUnknownPolicyField(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "skills-switch")
	build := exec.Command("go", "build", "-o", binary, "github.com/est7/skills-switch-tui/cmd/skills-switch")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	for _, tc := range []struct {
		name   string
		policy string
		want   string
	}{
		{
			name:   "legacy top-level key",
			policy: "unattended: skip\n",
			want:   "policy.yaml: unknown field \"unattended\"; supported fields are enabled, repos, timeout, failMode, overrides; delete the field or fix its name\n",
		},
		{
			name:   "legacy key under a numeric scope",
			policy: "overrides: {123: {unattended: skip}}\n",
			want:   "policy.yaml: unknown field \"overrides.123.unattended\"; supported fields are enabled, repos, timeout, failMode; delete the field or fix its name\n",
		},
		{
			name:   "legacy key with many overrides",
			policy: "unattended: skip\n" + manyPolicyOverrides(5000),
			want:   "policy.yaml: unknown field \"unattended\"; supported fields are enabled, repos, timeout, failMode, overrides; delete the field or fix its name\n",
		},
		{
			name:   "merged numeric scope shadows explicit scope",
			policy: "overrides:\n  123: {enabled: false}\n  <<: {123: {unattended: skip}}\n",
			want:   "policy.yaml: unknown field \"unattended\"; supported fields are enabled, repos, timeout, failMode; delete the field or fix its name\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resources := writeRunBundle(t)
			marker := filepath.Join(t.TempDir(), "child-ran")
			hook := filepath.Join(resources, "hooks", ".bundles", "guard", "hook.sh")
			script := "#!/bin/sh\n: > '" + marker + "'\nprintf 'blocked: rm is not allowed' >&2\nexit 2\n"
			if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			policy := filepath.Join(resources, "hooks", ".bundles", "policy.yaml")
			if err := os.WriteFile(policy, []byte(tc.policy), 0o644); err != nil {
				t.Fatal(err)
			}
			command := exec.Command(binary, "--resources", resources, "hooks", "run", "--client", "claude", "guard/block")
			command.Env = append(os.Environ(), "HOME="+t.TempDir(), "SKILLS_SWITCH_LANG=en")
			command.Stdin = strings.NewReader(`{"hook_event_name":"PreToolUse","cwd":"/","tool_name":"Bash"}`)
			var stdout, stderr bytes.Buffer
			command.Stdout, command.Stderr = &stdout, &stderr
			err := command.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
				t.Fatalf("err = %v, want exit 1", err)
			}
			if stdout.Len() != 0 || stderr.String() != tc.want {
				t.Fatalf("stdout %q stderr %q, want empty stdout and %q", stdout.String(), stderr.String(), tc.want)
			}
			if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
				t.Fatalf("handler ran and created %s (%v)", marker, statErr)
			}
		})
	}
}

func TestHooksRunRequiresClientAndTarget(t *testing.T) {
	resources := writeRunBundle(t)
	if _, _, err := runSplit(t, "--resources", resources, "hooks", "run", "guard/block"); err == nil || err.Error() != "--client is required" {
		t.Fatalf("missing --client: err = %v", err)
	}
	if _, _, err := runSplit(t, "--resources", resources, "hooks", "run", "--client", "claude"); err == nil {
		t.Fatal("missing target was accepted")
	}
}

func TestHooksRunHelpIsLocalized(t *testing.T) {
	output, err := execute(t, "--lang", "zh", "hooks", "run", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(output), "按 policy.yaml 运行 Hook bundle") || !strings.Contains(string(output), "调用此命令的原生 Hook 所属客户端") {
		t.Fatalf("zh hooks run help is not localized:\n%s", output)
	}
}
