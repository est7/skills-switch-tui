// Package hookstest builds the four-client hook fixture that the hooks
// audit golden tests and the `hooks audit` CLI tests share, and the tree
// hash and tripwires that prove an audit neither writes nor executes.
package hookstest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// CodexTrustedHash is Codex's trusted_hash for the fixture's first
// PreToolUse handler, `codex-trusted` under matcher "Bash": the sha256 of
// {"event_name":"pre_tool_use","hooks":[{"async":false,"command":"codex-trusted","timeout":600,"type":"command"}],"matcher":"Bash"}.
const CodexTrustedHash = "sha256:3341f90308569bddacd7ff0b361d4ab84356405ebeb00b00436f1cae6abb9743"

// SecretArgument is a credential-looking argument of one fixture hook
// command. The JSON report carries the native command; the human view must
// never print it.
const SecretArgument = "s3cret"

// Fixture is a temp root holding a user HOME, a Git PROJECT that no client
// trusts, and a skills-switch RESOURCES catalog. Every path is canonical,
// so reports carry these exact prefixes on macOS too.
type Fixture struct {
	Root      string
	Home      string
	Project   string
	Resources string
	// Malformed is the one source that cannot be parsed; it exists only
	// when Build was asked for it.
	Malformed string
	// tripwire is where the fixture's hook script would write if anything
	// ran it.
	tripwire string
}

// Build lays out hook sources for Claude Code, Codex, Antigravity, and Pi
// modelled on the live shapes: two cached versions of one Claude plugin, a
// plugin turned off in enabledPlugins, a module-only plugin, a named agy
// hook turned off, a Pi extension a settings glob excludes, Codex hooks
// whose approvals are trusted, missing, and stale, a configured Codex plugin
// that is not installed, project hooks for every client in an untrusted
// project, and a legacy skills-switch projection. With malformed, one agy
// plugin's hooks.json is not JSON.
func Build(t testing.TB, malformed bool) Fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := Fixture{
		Root:      root,
		Home:      filepath.Join(root, "home"),
		Project:   filepath.Join(root, "project"),
		Resources: filepath.Join(root, "resources"),
		tripwire:  filepath.Join(root, "tripwire-fired"),
	}
	for _, dir := range []string{f.Home, f.Resources} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.write(t, "project/.git/HEAD", "ref: refs/heads/main\n")
	tripwire := f.write(t, "home/bin/tripwire", "#!/bin/sh\ntouch '"+f.tripwire+"'\n")
	if err := os.Chmod(tripwire, 0o755); err != nil {
		t.Fatal(err)
	}

	// Claude Code.
	f.write(t, "home/.claude/settings.json", `{
  "hooks": {
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "TOKEN=`+SecretArgument+` notify --key `+SecretArgument+`"}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "`+tripwire+`", "timeout": 5}]}]
  },
  "enabledPlugins": {
    "bark-notify@market": true,
    "tidy-chat@market": true,
    "clarify@market": false
  }
}`)
	f.write(t, "home/.claude.json", `{"projects": {}}`)
	cache := filepath.Join(f.Home, ".claude", "plugins", "cache", "market")
	f.write(t, "home/.claude/plugins/cache/market/bark-notify/0.3.0/hooks/hooks.json",
		`{"hooks": {"PermissionRequest": [{"hooks": [{"type": "command", "command": "bark permission", "timeout": 8}]}]}}`)
	f.write(t, "home/.claude/plugins/cache/market/tidy-chat/0.6.0/hooks/hooks.json", `{"modules": ["./register.tsx"]}`)
	f.write(t, "home/.claude/plugins/cache/market/tidy-chat/0.5.0/hooks/hooks.json",
		`{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "stale-tidy"}]}]}}`)
	f.write(t, "home/.claude/plugins/cache/market/clarify/1.0.0/hooks/hooks.json",
		`{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "clarify-stop"}]}]}}`)
	f.write(t, "home/.claude/plugins/installed_plugins.json", `{
  "version": 2,
  "plugins": {
    "bark-notify@market": [{"scope": "user", "installPath": "`+filepath.Join(cache, "bark-notify", "0.3.0")+`", "version": "0.3.0"}],
    "tidy-chat@market": [{"scope": "user", "installPath": "`+filepath.Join(cache, "tidy-chat", "0.6.0")+`", "version": "0.6.0"}],
    "clarify@market": [{"scope": "user", "installPath": "`+filepath.Join(cache, "clarify", "1.0.0")+`", "version": "1.0.0"}]
  }
}`)
	f.write(t, "project/.claude/settings.json", `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "claude-project"}]}]}}`)

	// Codex.
	codexHooks := f.write(t, "home/.codex/hooks.json", `{
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "codex-trusted"}]},
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "codex-untrusted"}]},
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "codex-modified"}]}
    ]
  }
}`)
	f.write(t, "home/.codex/config.toml", `
[features]
hooks = true

[plugins."missing@nowhere"]
enabled = true

[hooks.state."`+codexHooks+`:pre_tool_use:0:0"]
trusted_hash = "`+CodexTrustedHash+`"

[hooks.state."`+codexHooks+`:pre_tool_use:2:0"]
trusted_hash = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
`)
	f.write(t, "project/.codex/hooks.json", `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "codex-project"}]}]}}`)

	// Antigravity.
	f.write(t, "home/.gemini/config/hooks.json", `{
  "rex": {"SessionStart": [{"type": "command", "command": "`+tripwire+`"}]},
  "safety": {"enabled": false, "PreToolUse": [{"matcher": "run_command", "hooks": [{"command": "./safety.sh"}]}]}
}`)
	f.write(t, "home/.gemini/config/plugins/me-guard/plugin.json", `{"name": "me-guard", "version": "1.0.0"}`)
	f.write(t, "home/.gemini/config/plugins/me-guard/hooks.json",
		`{"me-guard": {"PreToolUse": [{"matcher": "run_command", "hooks": [{"command": "me hook pretooluse"}]}]}}`)
	f.write(t, "home/.gemini/config/plugins/broken/plugin.json", `{"name": "broken", "version": "0.1.0"}`)
	if malformed {
		f.Malformed = f.write(t, "home/.gemini/config/plugins/broken/hooks.json", `{"broken": {"Stop": [`)
	}
	f.write(t, "project/.agents/hooks.json", `{"workspace": {"Stop": [{"command": "agy-project"}]}}`)

	// Pi.
	f.write(t, "home/.pi/agent/settings.json", `{"extensions": ["!rtk.ts"]}`)
	f.write(t, "home/.pi/agent/extensions/guard.ts", "export default () => {}\n")
	f.write(t, "home/.pi/agent/extensions/rtk.ts", "export default () => {}\n")
	f.write(t, "project/.pi/extensions/pi-project.ts", "export default () => {}\n")

	// A v0.20.0 project hook projection into the resources catalog.
	guard := f.write(t, "resources/hooks/shared/guard.sh", "#!/bin/sh\n")
	link := filepath.Join(f.Project, ".claude", "hooks", "guard.sh")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(guard, link); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f Fixture) write(t testing.TB, relative, contents string) string {
	t.Helper()
	path := filepath.Join(f.Root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// Normalize replaces the fixture's temp prefixes with <HOME>, <PROJECT>,
// and <RESOURCES>, so a report can be compared with a golden file.
func (f Fixture) Normalize(data []byte) []byte {
	return []byte(strings.NewReplacer(
		f.Home, "<HOME>",
		f.Project, "<PROJECT>",
		f.Resources, "<RESOURCES>",
	).Replace(string(data)))
}

// ReadOnly makes every directory under HOME, PROJECT, and RESOURCES 0555
// until the test ends, so a write anywhere in the fixture fails loudly.
func (f Fixture) ReadOnly(t testing.TB) {
	t.Helper()
	var dirs []string
	for _, top := range f.trees() {
		err := filepath.WalkDir(top, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				dirs = append(dirs, path)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, dir := range dirs {
			_ = os.Chmod(dir, 0o755)
		}
	})
	for _, dir := range dirs {
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
	}
}

// Fired reports whether anything ran the fixture's tripwire hook script.
func (f Fixture) Fired() bool {
	_, err := os.Lstat(f.tripwire)
	return err == nil
}

func (f Fixture) trees() []string {
	return []string{f.Home, f.Project, f.Resources}
}

// TreeHash hashes every entry under HOME, PROJECT, and RESOURCES: its
// relative path, mode, symlink target, and file contents. Equal hashes
// before and after an audit prove it wrote nothing there.
func (f Fixture) TreeHash(t testing.TB) string {
	t.Helper()
	var lines []string
	for _, top := range f.trees() {
		err := filepath.WalkDir(top, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			relative, err := filepath.Rel(f.Root, path)
			if err != nil {
				return err
			}
			line := fmt.Sprintf("%s %s", filepath.ToSlash(relative), info.Mode())
			switch {
			case info.Mode()&fs.ModeSymlink != 0:
				target, err := os.Readlink(path)
				if err != nil {
					return err
				}
				line += " -> " + target
			case info.Mode().IsRegular():
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				sum := sha256.Sum256(data)
				line += " " + hex.EncodeToString(sum[:])
			}
			lines = append(lines, line)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(lines)
	var buffer bytes.Buffer
	for _, line := range lines {
		buffer.WriteString(line)
		buffer.WriteByte('\n')
	}
	sum := sha256.Sum256(buffer.Bytes())
	return hex.EncodeToString(sum[:])
}
