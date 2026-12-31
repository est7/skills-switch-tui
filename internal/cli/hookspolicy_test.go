package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/loaful/agentrig/internal/hooks"
)

func TestHooksPolicyShowSetUnsetHumanAndJSON(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("PATH executable and symlinks are Unix-only here")
	}
	f := newHooksCLIFixture(t)

	// Enable guard on all four clients first and snapshot every native client config.
	if _, _, err := runSplit(t, append(f.base, "hooks", "bundle", "enable", "guard")...); err != nil {
		t.Fatalf("enable guard: %v", err)
	}
	claudePath := filepath.Join(f.home, ".claude", "settings.json")
	codexPath := filepath.Join(f.home, ".codex", "hooks.json")
	agyHooksPath := filepath.Join(f.home, ".gemini", "config", "plugins", "rig-guard", "hooks.json")
	agyPluginPath := filepath.Join(f.home, ".gemini", "config", "plugins", "rig-guard", "plugin.json")
	agyMarkerPath := filepath.Join(f.home, ".gemini", "config", "plugins", "rig-guard", ".rig-managed.json")
	piLinkPath := filepath.Join(f.home, ".pi", "agent", "extensions", "rig-guard.ts")

	snapshots := map[string][]byte{}
	for _, p := range []string{claudePath, codexPath, agyHooksPath, agyPluginPath, agyMarkerPath} {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		snapshots[p] = data
	}
	piTargetBefore, err := os.Readlink(piLinkPath)
	if err != nil {
		t.Fatal(err)
	}

	// Default policy show before policy.yaml exists (both `hooks policy` and `hooks policy show`).
	for _, sub := range [][]string{{"hooks", "policy", "--json"}, {"hooks", "policy", "show", "--json"}} {
		stdout, stderr, err := runSplit(t, append(f.base, sub...)...)
		if err != nil || stderr != "" {
			t.Fatalf("%v: err=%v stderr=%q", sub, err, stderr)
		}
		shown := decodeJSON[hooksPolicyShowOutput](t, []byte(stdout))
		if shown.Exists || shown.Path != hooks.PolicyPath(f.resources) {
			t.Fatalf("%v output = %+v", sub, shown)
		}
	}
	humanDefault, stderr, err := runSplit(t, append(f.base, "--pretty", "hooks", "policy")...)
	if err != nil || stderr != "" {
		t.Fatalf("hooks policy human: err=%v stderr=%q", err, stderr)
	}
	if !strings.Contains(humanDefault, hooks.PolicyPath(f.resources)) || !strings.Contains(humanDefault, "(none)") {
		t.Fatalf("hooks policy human unexpected:\n%s", humanDefault)
	}

	// Set override on guard/pre-bash.
	stdout, stderr, err := runSplit(t, append(f.base, "hooks", "policy", "set", "--scope", "guard/pre-bash", "--timeout", "15s", "--fail-mode", "closed", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("policy set pre-bash: err=%v stderr=%q", err, stderr)
	}
	setRes := decodeJSON[hooksPolicyMutationOutput](t, []byte(stdout))
	if setRes.Action != "set" || setRes.Scope != "guard/pre-bash" || !setRes.Changed || setRes.Policy.Timeout != "15s" || setRes.Policy.FailMode != hooks.FailClosed {
		t.Fatalf("set pre-bash output = %+v", setRes)
	}

	// Repeating the same set reports changed: false.
	stdout, stderr, err = runSplit(t, append(f.base, "hooks", "policy", "set", "--scope", "guard/pre-bash", "--timeout", "15s", "--fail-mode", "closed", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("repeat policy set: err=%v stderr=%q", err, stderr)
	}
	if repeat := decodeJSON[hooksPolicyMutationOutput](t, []byte(stdout)); repeat.Changed {
		t.Fatalf("repeat set changed = true: %+v", repeat)
	}

	// Set all 4 fields on guard/notify (including space-separated `--enabled false`).
	stdout, stderr, err = runSplit(t, append(f.base, "hooks", "policy", "set",
		"--scope", "guard/notify",
		"--enabled", "false",
		"--include", "/work/app",
		"--include", "/work/lib/*",
		"--exclude", "/work/app/vendor",
		"--timeout", "2s",
		"--fail-mode", "open",
		"--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("policy set notify: err=%v stderr=%q", err, stderr)
	}
	notifySet := decodeJSON[hooksPolicyMutationOutput](t, []byte(stdout))
	if !notifySet.Changed || notifySet.Policy.Enabled == nil || *notifySet.Policy.Enabled ||
		notifySet.Policy.Timeout != "2s" ||
		notifySet.Policy.FailMode != hooks.FailOpen ||
		notifySet.Policy.Repos == nil ||
		!reflect.DeepEqual(notifySet.Policy.Repos.Include, []string{"/work/app", "/work/lib/*"}) ||
		!reflect.DeepEqual(notifySet.Policy.Repos.Exclude, []string{"/work/app/vendor"}) {
		t.Fatalf("notify set output = %+v", notifySet)
	}

	// Show scoped effective policy (JSON and human).
	stdout, stderr, err = runSplit(t, append(f.base, "hooks", "policy", "show", "--scope", "guard", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("policy show --scope guard --json: err=%v stderr=%q", err, stderr)
	}
	scoped := decodeJSON[hooksPolicyShowOutput](t, []byte(stdout))
	if !scoped.Exists || scoped.Scope != "guard" || len(scoped.Effective) == 0 {
		t.Fatalf("scoped show = %+v", scoped)
	}
	humanScoped, stderr, err := runSplit(t, append(f.base, "--pretty", "hooks", "policy", "show", "--scope", "guard")...)
	if err != nil || stderr != "" {
		t.Fatalf("policy show --scope guard human: err=%v stderr=%q", err, stderr)
	}
	for _, want := range []string{"Scope: guard", "Effective:", "pre-bash", "notify", "15s", "closed"} {
		if !strings.Contains(humanScoped, want) {
			t.Fatalf("human scoped show missing %q:\n%s", want, humanScoped)
		}
	}

	// Clear repos on override scope writes explicit repos: {}.
	stdout, stderr, err = runSplit(t, append(f.base, "hooks", "policy", "set", "--scope", "guard/notify", "--clear-repos", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("policy set --clear-repos: err=%v stderr=%q", err, stderr)
	}
	cleared := decodeJSON[hooksPolicyMutationOutput](t, []byte(stdout))
	if !cleared.Changed || cleared.Policy.Repos == nil || len(cleared.Policy.Repos.Include) != 0 || len(cleared.Policy.Repos.Exclude) != 0 {
		t.Fatalf("clear-repos output = %+v", cleared)
	}

	// Unset selected fields on guard/notify and --all on guard/pre-bash.
	stdout, stderr, err = runSplit(t, append(f.base, "hooks", "policy", "unset", "--scope", "guard/notify", "--enabled", "--repos", "--timeout", "--fail-mode", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("policy unset notify: err=%v stderr=%q", err, stderr)
	}
	unsetNotify := decodeJSON[hooksPolicyMutationOutput](t, []byte(stdout))
	if unsetNotify.Action != "unset" || !unsetNotify.Changed {
		t.Fatalf("unset notify = %+v", unsetNotify)
	}
	stdout, stderr, err = runSplit(t, append(f.base, "hooks", "policy", "unset", "--scope", "guard/pre-bash", "--all", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("policy unset pre-bash --all: err=%v stderr=%q", err, stderr)
	}
	if unsetPre := decodeJSON[hooksPolicyMutationOutput](t, []byte(stdout)); !unsetPre.Changed {
		t.Fatalf("unset pre-bash --all = %+v", unsetPre)
	}
	// Repeat unset is a no-op.
	humanUnchanged, stderr, err := runSplit(t, append(f.base, "--pretty", "hooks", "policy", "unset", "--scope", "guard/pre-bash", "--all")...)
	if err != nil || stderr != "" {
		t.Fatalf("repeat unset human: err=%v stderr=%q", err, stderr)
	}
	if !strings.Contains(humanUnchanged, "unchanged") {
		t.Fatalf("repeat unset human = %q", humanUnchanged)
	}

	// Every client config file and Pi symlink stayed byte-identical throughout every policy edit.
	for p, before := range snapshots {
		after, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, before) {
			t.Fatalf("policy CLI modified client config %s", p)
		}
	}
	if piTargetAfter, err := os.Readlink(piLinkPath); err != nil || piTargetAfter != piTargetBefore {
		t.Fatalf("pi symlink changed: %q -> %q (%v)", piTargetBefore, piTargetAfter, err)
	}
}

func TestHooksPolicySetAndUnsetRejectInvalidPlans(t *testing.T) {
	f := newHooksCLIFixture(t)

	badCommands := []struct {
		name string
		args []string
		want string
	}{
		{"set without fields", []string{"hooks", "policy", "set"}, "at least one policy field"},
		{"unset without fields", []string{"hooks", "policy", "unset"}, "at least one policy field"},
		{"clear-repos with include", []string{"hooks", "policy", "set", "--clear-repos", "--include", "/a"}, "cannot be combined"},
		{"invalid enabled", []string{"hooks", "policy", "set", "--enabled", "maybe"}, "expected true or false"},
		{"invalid fail-mode", []string{"hooks", "policy", "set", "--fail-mode", "drop"}, `expected "open" or "closed"`},
		{"invalid timeout", []string{"hooks", "policy", "set", "--timeout", "0s"}, "timeout must be positive"},
		{"hostile scope", []string{"hooks", "policy", "set", "--scope", "../bad", "--enabled", "false"}, "must not contain '..'"},
		{"agy PreToolUse disabled", []string{"hooks", "policy", "set", "--scope", "guard/pre-bash", "--enabled", "false"}, "no native abstention"},
		{"agy PreToolUse fail-open", []string{"hooks", "policy", "set", "--scope", "guard/pre-bash", "--fail-mode", "open"}, "native abstention"},
		{"non-enforcing fail-closed", []string{"hooks", "policy", "set", "--scope", "guard/notify", "--fail-mode", "closed"}, "failMode: closed needs an enforcing pair"},
		{"oversized Codex SessionEnd timeout", []string{"hooks", "policy", "set", "--scope", "guard/notify", "--timeout", "10s"}, "does not fit inside"},
		{"relative repo include", []string{"hooks", "policy", "set", "--scope", "guard/notify", "--include", "relative/dir"}, "must be an absolute path"},
		{"unknown bundle scope", []string{"hooks", "policy", "set", "--scope", "ghost", "--enabled", "false"}, `no hook bundle "ghost"`},
	}
	for _, tc := range badCommands {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runSplit(t, append(f.base, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%v error = %v, want substring %q", tc.args, err, tc.want)
			}
			if _, statErr := os.Stat(hooks.PolicyPath(f.resources)); !os.IsNotExist(statErr) {
				t.Fatalf("rejected command %v wrote policy.yaml", tc.args)
			}
		})
	}

	// Unset that would expose an invalid inherited setting is also rejected before writing.
	if _, _, err := runSplit(t, append(f.base, "hooks", "policy", "set", "--scope", "guard/pre-bash", "--enabled", "true")...); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runSplit(t, append(f.base, "hooks", "policy", "set", "--enabled", "false")...); err != nil {
		t.Fatal(err)
	}
	beforeUnset, err := os.ReadFile(hooks.PolicyPath(f.resources))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := runSplit(t, append(f.base, "hooks", "policy", "unset", "--scope", "guard/pre-bash", "--enabled")...); err == nil || !strings.Contains(err.Error(), "no native abstention") {
		t.Fatalf("invalid unset error = %v, want abstention error", err)
	}
	afterUnset, err := os.ReadFile(hooks.PolicyPath(f.resources))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterUnset, beforeUnset) {
		t.Fatal("rejected unset mutated policy.yaml")
	}
}

func TestHooksPolicyRejectsRemovedUnattendedField(t *testing.T) {
	f := newHooksCLIFixture(t)
	for _, tc := range []struct {
		name   string
		policy string
		want   string
	}{
		{
			name:   "top level skip",
			policy: "unattended: skip\n",
			want:   `unknown field "unattended"; supported fields are enabled, repos, timeout, failMode, overrides; delete the field or fix its name`,
		},
		{
			name:   "override skip",
			policy: "overrides:\n  guard/notify: {unattended: skip}\n",
			want:   `unknown field "overrides.guard/notify.unattended"; supported fields are enabled, repos, timeout, failMode; delete the field or fix its name`,
		},
		{
			name:   "merged top level",
			policy: "<<: {unattended: skip}\n",
			want:   `unknown field "unattended"; supported fields are enabled, repos, timeout, failMode, overrides; delete the field or fix its name`,
		},
		{
			name:   "merged override",
			policy: "overrides:\n  guard/notify: {<<: {unattended: skip}}\n",
			want:   `unknown field "overrides.guard/notify.unattended"; supported fields are enabled, repos, timeout, failMode; delete the field or fix its name`,
		},
		{
			name:   "numeric override scope",
			policy: "overrides:\n  123: {unattended: skip}\n",
			want:   `unknown field "overrides.123.unattended"; supported fields are enabled, repos, timeout, failMode; delete the field or fix its name`,
		},
		{
			name:   "merged numeric override scope",
			policy: "overrides:\n  123: {<<: {unattended: skip}}\n",
			want:   `unknown field "overrides.123.unattended"; supported fields are enabled, repos, timeout, failMode; delete the field or fix its name`,
		},
		{
			name:   "misspelled repo key",
			policy: "repos:\n  inculde: [/example]\n",
			want:   `unknown field "repos.inculde"; supported fields are include, exclude; delete the field or fix its name`,
		},
		{
			name:   "legacy key with many overrides",
			policy: "unattended: skip\n" + manyPolicyOverrides(5000),
			want:   `unknown field "unattended"; supported fields are enabled, repos, timeout, failMode, overrides; delete the field or fix its name`,
		},
		{
			name:   "merged numeric scope shadows explicit scope",
			policy: "overrides:\n  123: {enabled: false}\n  <<: {123: {unattended: skip}}\n",
			want:   `unknown field "unattended"; supported fields are enabled, repos, timeout, failMode; delete the field or fix its name`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeTestFile(t, hooks.PolicyPath(f.resources), tc.policy)
			for _, sub := range [][]string{
				{"hooks", "policy", "--json"},
				{"hooks", "policy", "show", "--json"},
				{"hooks", "policy", "set", "--enabled", "true"},
			} {
				_, _, err := runSplit(t, append(f.base, sub...)...)
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("%v error = %v, want %q", sub, err, tc.want)
				}
			}
			if got, err := os.ReadFile(hooks.PolicyPath(f.resources)); err != nil || string(got) != tc.policy {
				t.Fatalf("rejected policy.yaml changed to %q (%v)", got, err)
			}
		})
	}
}

func TestHooksPolicyAcceptsANumericOverrideScope(t *testing.T) {
	f := newHooksCLIFixture(t)
	writeTestFile(t, hooks.PolicyPath(f.resources), "overrides:\n  123: {enabled: false}\n")
	stdout, stderr, err := runSplit(t, append(f.base, "hooks", "policy", "show", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("hooks policy show --json: err=%v stderr=%q", err, stderr)
	}
	shown := decodeJSON[hooksPolicyShowOutput](t, []byte(stdout))
	rules, ok := shown.Overrides["123"]
	if !ok || rules.Enabled == nil || *rules.Enabled {
		t.Fatalf("numeric override scope = %+v, want enabled=false under \"123\"", shown.Overrides)
	}
}

func TestHooksPolicyAcceptsAnExplicitRepoScopeOverAMergedOne(t *testing.T) {
	f := newHooksCLIFixture(t)
	writeTestFile(t, hooks.PolicyPath(f.resources), "<<: {repos: {inculde: [/other]}}\nrepos: {include: [/example]}\n")
	stdout, stderr, err := runSplit(t, append(f.base, "hooks", "policy", "show", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("hooks policy show --json: err=%v stderr=%q", err, stderr)
	}
	shown := decodeJSON[hooksPolicyShowOutput](t, []byte(stdout))
	if shown.Rules.Repos == nil || !reflect.DeepEqual(shown.Rules.Repos.Include, []string{"/example"}) {
		t.Fatalf("explicit repo scope over a merged one = %+v, want include [/example]", shown.Rules.Repos)
	}
}

// manyPolicyOverrides builds a valid policy body with count plain overrides.
func manyPolicyOverrides(count int) string {
	var builder strings.Builder
	builder.WriteString("overrides:\n")
	for index := 1; index <= count; index++ {
		fmt.Fprintf(&builder, "  k%d: {enabled: true}\n", index)
	}
	return builder.String()
}

func TestHooksPolicyReportsACyclicMergeAsAMalformedPolicy(t *testing.T) {
	f := newHooksCLIFixture(t)
	writeTestFile(t, hooks.PolicyPath(f.resources), "repos: &r {<<: *r}\n")
	if _, _, err := runSplit(t, append(f.base, "hooks", "policy", "show", "--json")...); err == nil || !strings.Contains(err.Error(), "contains itself") {
		t.Fatalf("cyclic policy show error = %v, want the decoder's anchor error", err)
	}
}

func TestHooksPolicyHelpIsLocalized(t *testing.T) {
	for _, args := range [][]string{
		{"--lang", "zh", "--pretty", "hooks", "policy", "--help"},
		{"--lang", "zh", "--pretty", "hooks", "policy", "show", "--help"},
		{"--lang", "zh", "--pretty", "hooks", "policy", "set", "--help"},
		{"--lang", "zh", "--pretty", "hooks", "policy", "unset", "--help"},
	} {
		out, err := execute(t, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !strings.Contains(string(out), "policy.yaml") && !strings.Contains(string(out), "Hook 策略") {
			t.Fatalf("%v not localized:\n%s", args, out)
		}
	}
}

// S3-1 CLI regression: symlinking .bundles/policy.yaml to ~/.claude/settings.json
// must never overwrite the native client config.
func TestHooksPolicySetRefusesSymlinkToClientConfig(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newHooksCLIFixture(t)
	claudePath := filepath.Join(f.home, ".claude", "settings.json")
	writeTestFile(t, claudePath, "{}\n")
	before, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(claudePath, hooks.PolicyPath(f.resources)); err != nil {
		t.Fatal(err)
	}

	if _, _, err := runSplit(t, append(f.base, "hooks", "policy", "set", "--scope", "guard/notify", "--enabled", "false", "--json")...); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("hooks policy set through symlink err = %v, want symlink refusal", err)
	}
	if _, _, err := runSplit(t, append(f.base, "hooks", "policy", "show", "--json")...); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("hooks policy show through symlink err = %v, want symlink refusal", err)
	}
	after, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, before) {
		t.Fatalf("Claude settings overwritten via policy.yaml symlink:\n%s", after)
	}
}

// S3-4 regression: hooks policy show must validate each binding against its
// native contract and report the runner's actual fallback values + invalid
// policy reason when a hand-edited policy.yaml does not fit the pair.
func TestHooksPolicyShowValidatesBindingsAndReportsFallback(t *testing.T) {
	f := newHooksCLIFixture(t)
	writeTestFile(t, hooks.PolicyPath(f.resources), "overrides:\n  guard/notify: {enabled: false, timeout: 4s}\n")

	stdout, stderr, err := runSplit(t, append(f.base, "hooks", "policy", "show", "--scope", "guard/notify", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("policy show --json: err=%v stderr=%q", err, stderr)
	}
	type showJSON struct {
		Effective []struct {
			Adapter       string `json:"adapter"`
			Event         string `json:"event"`
			Enabled       bool   `json:"enabled"`
			Timeout       string `json:"timeout"`
			Fallback      string `json:"fallback"`
			InvalidPolicy string `json:"invalidPolicy"`
		} `json:"effective"`
	}
	got := decodeJSON[showJSON](t, []byte(stdout))
	foundCodex := false
	for _, row := range got.Effective {
		if row.Adapter == "codex-json" && row.Event == "SessionEnd" {
			foundCodex = true
			if !row.Enabled || row.Timeout != "2.7s" || row.Fallback != "run" || !strings.Contains(row.InvalidPolicy, "does not fit inside") {
				t.Fatalf("Codex SessionEnd effective row = %+v, want fallback enabled=true timeout=2.7s fallback=run with invalidPolicy", row)
			}
		}
	}
	if !foundCodex {
		t.Fatalf("missing codex-json SessionEnd row in %+v", got.Effective)
	}

	human, stderr, err := runSplit(t, append(f.base, "--pretty", "hooks", "policy", "show", "--scope", "guard/notify")...)
	if err != nil || stderr != "" {
		t.Fatalf("policy show human: err=%v stderr=%q", err, stderr)
	}
	if !strings.Contains(human, "fallback") || !strings.Contains(human, "2.7s") {
		t.Fatalf("human policy show did not disclose fallback for unfit Codex SessionEnd override:\n%s", human)
	}
}
