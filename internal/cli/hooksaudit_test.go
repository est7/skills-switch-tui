package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loaful/agentrig/internal/hooks"
	"github.com/loaful/agentrig/internal/hooks/hookstest"
)

// auditFixture builds the shared four-client fixture, points HOME at it,
// and returns the arguments every `hooks audit` run passes.
func auditFixture(t *testing.T, malformed bool) (hookstest.Fixture, []string) {
	t.Helper()
	f := hookstest.Build(t, malformed)
	t.Setenv("HOME", f.Home)
	t.Setenv("RIG_RESOURCES", "")
	return f, []string{"--resources", f.Resources, "--project", f.Project}
}

// runSplit runs the root command through the single-emitter CLI pipeline with
// stdout and stderr kept apart.
func runSplit(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	_, err := executeInternal(context.Background(), "test", args, strings.NewReader(""), &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func TestHooksAuditJSONExitCodes(t *testing.T) {
	for _, tt := range []struct {
		name      string
		malformed bool
		code      int
	}{
		{name: "incomplete", malformed: true, code: ExitIncomplete},
		{name: "complete", malformed: false, code: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, base := auditFixture(t, tt.malformed)
			f.ReadOnly(t)
			before := f.TreeHash(t)
			stdout, stderr, err := runSplit(t, append(base, "hooks", "audit", "--json")...)
			if code := ExitCode(err); code != tt.code {
				t.Fatalf("exit code = %d (err %v), want %d", code, err, tt.code)
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want nothing", stderr)
			}
			var report hooks.Report
			if tt.malformed {
				cliErr, partial := decodeFailureData[hooks.Report](t, []byte(stdout))
				if cliErr.Code != ErrCodeIncomplete {
					t.Fatalf("incomplete error code = %q, want %q", cliErr.Code, ErrCodeIncomplete)
				}
				report = partial
			} else {
				report = decodeJSON[hooks.Report](t, []byte(stdout))
			}
			if report.Complete != !tt.malformed || report.Version != hooks.ReportVersion {
				t.Fatalf("report complete = %t version = %d", report.Complete, report.Version)
			}
			reportBytes, err := json.MarshalIndent(report, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			reportBytes = append(reportBytes, '\n')
			golden := "audit-four-client-complete.golden.json"
			if tt.malformed {
				golden = "audit-four-client-incomplete.golden.json"
			}
			want, err := os.ReadFile(filepath.Join("..", "hooks", "testdata", golden))
			if err != nil {
				t.Fatal(err)
			}
			if got := f.Normalize(reportBytes); !bytes.Equal(got, want) {
				t.Fatalf("hooks audit --json data differs from %s:\n%s", golden, got)
			}
			if after := f.TreeHash(t); after != before {
				t.Fatal("hooks audit changed the fixture tree")
			}
			if f.Fired() {
				t.Fatal("hooks audit ran a hook")
			}
		})
	}
}

func TestHooksAuditHumanViewIsLocalized(t *testing.T) {
	for _, tt := range []struct {
		lang string
		want []string
	}{
		{lang: "en", want: []string{"SCOPE", "EVENT", "TRUST", "REASON", "Source errors", "Diagnostics", "Incomplete: 1 source(s)"}},
		{lang: "zh", want: []string{"作用域", "事件", "信任", "原因", "来源错误", "诊断", "不完整：1 个来源"}},
	} {
		t.Run(tt.lang, func(t *testing.T) {
			_, base := auditFixture(t, true)
			stdout, stderr, err := runSplit(t, append(base, "--lang", tt.lang, "--pretty", "hooks", "audit")...)
			if code := ExitCode(err); code != ExitIncomplete {
				t.Fatalf("exit code = %d (err %v), want %d", code, err, ExitIncomplete)
			}
			if !strings.Contains(stderr, "error [incomplete]:") {
				t.Fatalf("stderr = %q, want incomplete diagnostic", stderr)
			}
			for _, want := range append(tt.want,
				"CODEX", "CLAUDE", "AGY", "PI",
				"gated", "disabled", "untrusted", "modified",
				"enabledPlugins[\"clarify@market\"]=false",
				"~/.gemini/config/plugins/broken/hooks.json",
				"plugin-missing", "cache-only-version",
				"tidy-chat@market@0.6.0",
			) {
				if !strings.Contains(stdout, want) {
					t.Fatalf("human view lacks %q:\n%s", want, stdout)
				}
			}
			if strings.Contains(stdout, hookstest.SecretArgument) {
				t.Fatalf("human view printed a hook's arguments:\n%s", stdout)
			}
			if !strings.Contains(stdout, "notify") {
				t.Fatalf("human view does not name the hook's executable:\n%s", stdout)
			}
		})
	}
}

func TestHooksAuditFatalErrorsUseSemanticExitCodes(t *testing.T) {
	f, base := auditFixture(t, false)
	notDir := filepath.Join(f.Project, ".claude", "settings.json")
	badRegistry := t.TempDir()
	if err := os.WriteFile(filepath.Join(badRegistry, "registry.yaml"), []byte("version: 99\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name     string
		args     []string
		wantCode int
		want     string
	}{
		{name: "unknown client", args: append(base, "hooks", "audit", "--client", "cursor"), wantCode: ExitUsage, want: `unknown client "cursor"`},
		{name: "client without user hooks", args: []string{"--resources", writeRegistry(t, "  extra:\n    projectHooksDir: .extra/hooks\n"), "--project", f.Project, "hooks", "audit", "--client", "extra"}, wantCode: ExitConflict, want: "client extra has no user hook adapter"},
		{name: "missing project", args: []string{"--resources", f.Resources, "--project", filepath.Join(f.Root, "nowhere"), "hooks", "audit"}, wantCode: ExitNotFound, want: "nowhere"},
		{name: "project is a file", args: []string{"--resources", f.Resources, "--project", notDir, "hooks", "audit"}, wantCode: ExitUsage, want: "is not a directory"},
		{name: "unreadable registry", args: []string{"--resources", badRegistry, "--project", f.Project, "hooks", "audit"}, wantCode: ExitRuntime, want: "unsupported client registry version"},
		{name: "invalid language", args: append(base, "--lang", "fr", "hooks", "audit"), wantCode: ExitUsage, want: "unsupported --lang"},
		{name: "unknown flag", args: append(base, "hooks", "audit", "--bogus"), wantCode: ExitUsage, want: "unknown flag"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, err := runSplit(t, append([]string{"--pretty"}, tt.args...)...)
			if code := ExitCode(err); code != tt.wantCode || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("exit code = %d err = %v, want %d and %q", code, err, tt.wantCode, tt.want)
			}
			if stdout != "" {
				t.Fatalf("a fatal error in --pretty mode still wrote stdout:\n%s", stdout)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Fatalf("stderr = %q, want %q", stderr, tt.want)
			}
		})
	}
}

func writeRegistry(t *testing.T, clients string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "registry.yaml"), []byte("version: 1\nclients:\n"+clients), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestHooksAuditOnUninitializedHomeWritesNothing runs the audit with no
// resources root and no --project: it must not create the resources root
// the Skill catalog commands create, and must hand the nested working
// directory to the audit, from which Codex finds the project's layers.
func TestHooksAuditOnUninitializedHomeWritesNothing(t *testing.T) {
	f, _ := auditFixture(t, false)
	resources := filepath.Join(f.Root, "absent-resources")
	nested := filepath.Join(f.Project, "app")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)
	before := f.TreeHash(t)
	stdout, _, err := runSplit(t, "--resources", resources, "hooks", "audit", "--client", "codex", "--json")
	if err != nil {
		t.Fatalf("hooks audit: %v", err)
	}
	if _, statErr := os.Lstat(resources); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("hooks audit created the resources root: %v", statErr)
	}
	if after := f.TreeHash(t); after != before {
		t.Fatal("hooks audit changed the fixture tree")
	}
	if !strings.Contains(stdout, `"command": "codex-project"`) {
		t.Fatalf("audit from a nested working directory missed the project settings:\n%s", stdout)
	}
}

// TestHooksAuditProcessExitCodes runs the real binary, so the exit code
// and the stream split are what a caller sees.
func TestHooksAuditProcessExitCodes(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "rig")
	build := exec.Command("go", "build", "-o", binary, "github.com/loaful/agentrig/cmd/rig")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	for _, tt := range []struct {
		name       string
		malformed  bool
		extra      []string
		pretty     bool
		code       int
		stderrWant string
		stdoutWant string
	}{
		{name: "incomplete", malformed: true, code: ExitIncomplete},
		{name: "complete", code: 0},
		{name: "fatal json", extra: []string{"--client", "cursor"}, code: ExitUsage, stdoutWant: `unknown client "cursor"`},
		{name: "fatal pretty", extra: []string{"--client", "cursor"}, pretty: true, code: ExitUsage, stderrWant: `unknown client "cursor"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := hookstest.Build(t, tt.malformed)
			formatFlag := "--json"
			if tt.pretty {
				formatFlag = "--pretty"
			}
			command := exec.Command(binary, append([]string{"--resources", f.Resources, "--project", f.Project, "hooks", "audit", formatFlag}, tt.extra...)...)
			command.Env = append(os.Environ(), "HOME="+f.Home, "RIG_RESOURCES=", "RIG_LANG=en")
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
			if code != tt.code {
				t.Fatalf("exit code = %d, want %d\nstdout: %s\nstderr: %s", code, tt.code, stdout.String(), stderr.String())
			}
			if tt.pretty {
				if stdout.Len() != 0 || !strings.Contains(stderr.String(), tt.stderrWant) {
					t.Fatalf("pretty error streams: stdout=%q stderr=%q, want empty stdout and %q", stdout.String(), stderr.String(), tt.stderrWant)
				}
				return
			}
			if stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty in JSON mode", stderr.String())
			}
			if tt.code == ExitUsage {
				cliErr, _ := decodeFailureData[any](t, stdout.Bytes())
				if cliErr.Code != ErrCodeUsage || !strings.Contains(cliErr.Message, tt.stdoutWant) {
					t.Fatalf("json failure = %+v, want usage containing %q", cliErr, tt.stdoutWant)
				}
				return
			}
			var report hooks.Report
			if tt.code == ExitIncomplete {
				cliErr, partial := decodeFailureData[hooks.Report](t, stdout.Bytes())
				if cliErr.Code != ErrCodeIncomplete {
					t.Fatalf("error code = %q, want %q", cliErr.Code, ErrCodeIncomplete)
				}
				report = partial
			} else {
				report = decodeJSON[hooks.Report](t, stdout.Bytes())
			}
			if report.Complete != (tt.code == 0) {
				t.Fatalf("stdout report complete = %t:\n%s", report.Complete, stdout.String())
			}
		})
	}
}

func TestHooksAuditHelpIsLocalized(t *testing.T) {
	for lang, want := range map[string]string{"en": "Audit every hook each client can run", "zh": "只读审计各客户端可运行的全部 Hook"} {
		output, err := execute(t, "--lang", lang, "--pretty", "hooks", "--help")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(output), want) {
			t.Fatalf("%s hooks help lacks %q:\n%s", lang, want, output)
		}
	}
	output, err := execute(t, "--lang", "zh", "--pretty", "hooks", "audit", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(output), "要审计的客户端") {
		t.Fatalf("zh hooks audit help lacks the localized --client flag:\n%s", output)
	}
}

func TestHooksAuditExitCodeMapsErrors(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want int
	}{
		{err: nil, want: 0},
		{err: errors.New("boom"), want: 1},
		{err: &ExitError{Code: ExitIncomplete}, want: ExitIncomplete},
	} {
		if got := ExitCode(tt.err); got != tt.want {
			t.Fatalf("ExitCode(%v) = %d, want %d", tt.err, got, tt.want)
		}
	}
}

// TestUserResourceHooksListJSONGolden pins the v0.20.0 project `hooks list
// --json` output, which `hooks audit` must leave unchanged (spec §3.1).
func TestUserResourceHooksListJSONGolden(t *testing.T) {
	resourceRoot, projectRoot, base := mutationFixture(t)
	t.Setenv("HOME", t.TempDir())
	for _, path := range []string{"hooks/shared/guard.sh", "hooks/claude-only/audit.sh", "hooks/codex-only/nested/stop.sh"} {
		full := filepath.Join(resourceRoot, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := execute(t, append(base, "hooks", "enable", "shared/guard.sh", "--client", "claude")...); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(projectRoot, ".codex", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, ".codex", "hooks", "guard.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runSplit(t, append(base, "hooks", "list", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("hooks list --json: err = %v stderr = %q", err, stderr)
	}
	listed := decodeJSON[userResourceListOutput](t, []byte(stdout))
	if listed.Kind != "hook" || listed.Total != 3 || listed.Truncated {
		t.Fatalf("hooks list wrapper = %+v", listed)
	}
	itemsBytes, err := json.MarshalIndent(listed.Items, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	itemsBytes = append(itemsBytes, '\n')
	want, err := os.ReadFile(filepath.Join("testdata", "hooks-list.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(itemsBytes, want) {
		t.Fatalf("hooks list --json items changed:\n%s", itemsBytes)
	}
}

func TestHooksAuditShellExecutableNamesOnlyTheProgram(t *testing.T) {
	for _, tt := range []struct {
		command string
		want    string
		ok      bool
	}{
		{command: "notify --key s3cret", want: "notify", ok: true},
		{command: "API_TOKEN='dummy REVIEW_ENV_SUFFIX' notify --flag DUMMY_ARG", want: "notify", ok: true},
		{command: `A="x \" y" B=c\ d  '/opt/my tools/run' arg`, want: "/opt/my tools/run", ok: true},
		{command: `"/usr/bin/env" -i`, want: "/usr/bin/env", ok: true},
		{command: `./hook\ name.sh`, want: "./hook name.sh", ok: true},
		{command: "sh -c 'curl -H \"Authorization: s3cret\" x'", want: "sh", ok: true},
		{command: "TOKEN='unclosed notify", ok: false},
		{command: "$SECRET_CMD --flag", ok: false},
		{command: "TOKEN=$(cat key) notify", ok: false},
		{command: "TOKEN=`cat key` notify", ok: false},
		{command: `"${HOME}/bin/x"`, ok: false},
		{command: "a=b; notify", ok: false},
		{command: "notify|tee", ok: false},
		{command: "notify>out", ok: false},
		{command: "notify\nrm", ok: false},
		{command: "# comment", ok: false},
		{command: "ONLY=assignment", ok: false},
		{command: "TOKEN+='ordinary REVIEW_APPEND_VALUE' notify", want: "notify", ok: true},
		{command: "arr[0]='ARRAY_SECRET' notify", ok: false},
		{command: "0=secret notify", ok: false},
		{command: "notify--key=secret", ok: false},
		{command: `"a=b" notify`, ok: false},
		{command: "   ", ok: false},
	} {
		got, ok := shellExecutable(tt.command)
		if ok != tt.ok || got != tt.want {
			t.Errorf("shellExecutable(%q) = %q, %t; want %q, %t", tt.command, got, ok, tt.want, tt.ok)
		}
	}
}

func TestHooksAuditHumanTextRedactsURLsAndControls(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{in: "https://ci:s3cret-pw@example.invalid/team/utility.git?token=s3cret-tok#frag", want: "https://example.invalid/team/utility.git"},
		{in: `configured package "git:https://u:pw@h.invalid/a/b.git?t=1" is not installed`, want: `configured package "git:https://h.invalid/a/b.git" is not installed`},
		{in: "git:ci:s3cret-pw@example.invalid/team/repo", want: "git:example.invalid/team/repo"},
		{in: "git@github.com:owner/repo", want: "git@github.com:owner/repo"},
		{in: "Bash\x1b[0m", want: "Bash"},
		{in: "a\tb\nc\x00d\u009be", want: `a\x09b\x0ac\x00d\x9be`},
		{in: `projects["/p"].trust_level`, want: `projects["/p"].trust_level`},
		{in: "https://ci:literal'REVIEW_URL_SUFFIX@example.invalid/team/utility.git?token=REVIEW_QUERY", want: "https://example.invalid/team/utility.git"},
		{in: "ci:literal'sec@host.tld/repo?tok=1", want: "host.tld/repo"},
		{in: `"https://u:p@h.invalid/x?q=1"`, want: `"https://h.invalid/x"`},
		{in: "https://u:p@'evil'/x", want: "<redacted-url>"},
		{in: "://u:p@h/x", want: "<redacted-url>"},
		{in: "bark-notify@market", want: "bark-notify@market"},
		{in: "npm:@scope/name@1.2.3", want: "npm:@scope/name@1.2.3"},
		{in: "Bash\u202eTEXT\u2066", want: `Bash\u202eTEXT\u2066`},
		{in: "a\u061cb\u200ec\ufeffd\U000e0001", want: `a\u061cb\u200ec\ufeffd\U000e0001`},
	} {
		if got := humanText(tt.in); got != tt.want {
			t.Errorf("humanText(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	got := humanError(`parse config: toml: line 3 (last key "hooks.Stop.hooks.command"): expected value but found "ReviewTomlSecret" instead`)
	if want := `parse config: toml: line 3 (last key "…"): expected value but found "…" instead`; got != want {
		t.Errorf("humanError() = %q, want %q", got, want)
	}
}

// TestHooksAuditHumanViewNeverPrintsSecretsOrControls feeds the audit
// commands, package URLs, malformed config, and matchers that carry
// credentials and terminal escapes, and checks none reaches the human view
// while --json keeps the native values.
func TestHooksAuditHumanViewNeverPrintsSecretsOrControls(t *testing.T) {
	f, base := auditFixture(t, false)
	write := func(path, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(f.Home, ".claude", "settings.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash\u001b[0m", "hooks": [
    {"type": "command", "command": "API_TOKEN='dummy REVIEW_ENV_SUFFIX' notify --flag DUMMY_ARG"},
    {"type": "command", "command": "TOKEN='UNCLOSED_SECRET notify"},
    {"type": "command", "command": "sh -c 'curl -H SH_C_SECRET'"},
    {"type": "command", "command": "$SECRET_CMD --flag VAR_ARG"}
  ]}]
}}`)
	write(filepath.Join(f.Home, ".codex", "config.toml"), "[[hooks.Stop]]\n[[hooks.Stop.hooks]]\ncommand = ReviewTomlSecret\n")
	secretURL := "https://ci:s3cret-pw@example.invalid/team/utility.git?token=s3cret-tok"
	write(filepath.Join(f.Home, ".pi", "agent", "settings.json"), `{"packages": ["`+secretURL+`", "git:https://ci:s3cret-pw@example.invalid/team/missing.git?token=s3cret-tok"]}`)
	write(filepath.Join(f.Home, ".pi", "agent", "git", "example.invalid", "team", "utility", "extensions", "x.ts"), "export default () => {}\n")

	human, _, err := runSplit(t, append(base, "--lang", "en", "--pretty", "hooks", "audit")...)
	if ExitCode(err) != ExitIncomplete {
		t.Fatalf("exit code = %d (err %v), want %d", ExitCode(err), err, ExitIncomplete)
	}
	for _, leak := range []string{"REVIEW_ENV_SUFFIX", "DUMMY_ARG", "UNCLOSED_SECRET", "SH_C_SECRET", "SECRET_CMD", "VAR_ARG", "ReviewTomlSecret", "s3cret-pw", "s3cret-tok", hookstest.SecretArgument} {
		if strings.Contains(human, leak) {
			t.Errorf("human view leaks %q:\n%s", leak, human)
		}
	}
	for _, r := range human {
		if (r < 0x20 && r != '\n') || (r >= 0x7f && r <= 0x9f) {
			t.Fatalf("human view holds control character %U:\n%q", r, human)
		}
	}
	for _, want := range []string{"notify", shellPlaceholder, "https://example.invalid/team/utility.git", "PreToolUse (Bash)", `(last key "…")`} {
		if !strings.Contains(human, want) {
			t.Errorf("human view lacks %q:\n%s", want, human)
		}
	}

	raw, _, _ := runSplit(t, append(base, "hooks", "audit", "--json")...)
	for _, native := range []string{`Bash\u001b[0m`, "REVIEW_ENV_SUFFIX", secretURL, "ReviewTomlSecret"} {
		if !strings.Contains(raw, native) {
			t.Errorf("--json lost the native value %q", native)
		}
	}
}

func TestHooksAuditPackageLabelFailsClosed(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{in: "https://ci:literal'REVIEW_URL_SUFFIX@example.invalid/team/utility.git?token=REVIEW_QUERY", want: "https://example.invalid/team/utility.git"},
		{in: "git:https://u:p@example.invalid/a/b.git#ref", want: "git:https://example.invalid/a/b.git"},
		{in: "git:ci:tok@example.invalid/team/repo", want: "git:example.invalid/team/repo"},
		{in: "git:github.com/est7/1st-pi", want: "git:github.com/est7/1st-pi"},
		{in: "npm:@scope/name@1.2.3", want: "npm:@scope/name@1.2.3"},
		{in: "./vendor/local pkg", want: "<package>"},
		{in: "user@host.invalid", want: "<package>"},
		{in: "https://u:p@bad host/x", want: "<package>"},
	} {
		if got := packageLabel(tt.in); got != tt.want {
			t.Errorf("packageLabel(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestHooksAuditHumanViewFailsClosedOnRoundTwoEdges covers the append
// assignment, an apostrophe inside URL credentials, and bidi controls end
// to end: none reaches the human view, and --json keeps every raw value.
func TestHooksAuditHumanViewFailsClosedOnRoundTwoEdges(t *testing.T) {
	f, base := auditFixture(t, false)
	write := func(path, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(f.Home, ".claude", "settings.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash\u202eTEXT\u2066", "hooks": [
    {"type": "command", "command": "TOKEN+='ordinary REVIEW_APPEND_VALUE' notify"},
    {"type": "command", "command": "arr[0]='ARRAY_SECRET' notify"}
  ]}]
}}`)
	installed := "https://ci:literal'REVIEW_URL_SUFFIX@example.invalid/team/utility.git?token=REVIEW_QUERY"
	missing := "https://ci:literal'REVIEW_URL_SUFFIX@example.invalid/team/missing.git?token=REVIEW_QUERY"
	write(filepath.Join(f.Home, ".pi", "agent", "settings.json"), `{"packages": ["`+installed+`", "`+missing+`"]}`)
	write(filepath.Join(f.Home, ".pi", "agent", "git", "example.invalid", "team", "utility", "extensions", "x.ts"), "export default () => {}\n")

	human, _, err := runSplit(t, append(base, "--lang", "en", "--pretty", "hooks", "audit")...)
	if ExitCode(err) != ExitIncomplete {
		t.Fatalf("exit code = %d (err %v), want %d (the missing package)", ExitCode(err), err, ExitIncomplete)
	}
	for _, leak := range []string{"REVIEW_APPEND_VALUE", "ARRAY_SECRET", "REVIEW_URL_SUFFIX", "REVIEW_QUERY", "literal", "\u202e", "\u2066"} {
		if strings.Contains(human, leak) {
			t.Errorf("human view leaks %q:\n%s", leak, human)
		}
	}
	for _, want := range []string{"notify", shellPlaceholder, "https://example.invalid/team/utility.git", `Bash\u202eTEXT\u2066`} {
		if !strings.Contains(human, want) {
			t.Errorf("human view lacks %q:\n%s", want, human)
		}
	}
	raw, _, _ := runSplit(t, append(base, "hooks", "audit", "--json")...)
	_, report := decodeFailureData[hooks.Report](t, []byte(raw))
	natives := map[string]bool{}
	for _, item := range report.Items {
		natives[item.Command], natives[item.Source.Package] = true, true
		if item.Matcher != nil {
			natives[*item.Matcher] = true
		}
	}
	for _, native := range []string{"TOKEN+='ordinary REVIEW_APPEND_VALUE' notify", "arr[0]='ARRAY_SECRET' notify", installed, "Bash\u202eTEXT\u2066"} {
		if !natives[native] {
			t.Errorf("--json lost the native value %q", native)
		}
	}
	if !strings.Contains(raw, "REVIEW_QUERY") {
		t.Error("--json lost the missing package source")
	}
}
