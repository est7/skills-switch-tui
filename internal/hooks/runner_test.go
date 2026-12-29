//go:build !windows

package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/est7/skills-switch-tui/internal/client"
)

// childScript is every runner test's bundle handler. Each mode is one
// behavior a real hook has: echo its stdin and cwd, block with exit 2,
// print a decision, hang while a grandchild waits to write a marker, or
// die by a signal. The one that hangs writes all the time, so it also ends
// when the test is killed.
const childScript = `#!/bin/sh
case "$1" in
echo) cat; pwd -P >&2 ;;
exit2) cat >/dev/null; printf 'blocked by child\n' >&2; exit 2 ;;
print) cat >/dev/null; printf '%s' "$2" ;;
mark) cat >/dev/null; : > "$2" ;;
sleep) printf 'partial'; (sleep 1 && : > "$2") & while echo; do sleep 1; done ;;
crash) kill -9 $$ ;;
esac
`

// runnerPair is one (client, event) of the matrix with the native
// contract the host documents for it, spelled out independently of
// contract.go.
type runnerPair struct {
	client    client.ID
	adapter   client.UserHooksAdapter
	event     string
	enforcing bool
	// abstention is the exact output that leaves the host's decision alone;
	// nil when the pair has none (agy PreToolUse).
	abstention []byte
}

func runnerPairs() []runnerPair {
	var pairs []runnerPair
	enforcing := map[string]bool{
		"claude PreToolUse": true, "claude PermissionRequest": true, "codex PreToolUse": true,
		"agy PreToolUse": true, "agy PreInvocation": true, "agy PostInvocation": true,
	}
	add := func(id client.ID, adapter client.UserHooksAdapter, events []string, abstention []byte) {
		for _, event := range events {
			pair := runnerPair{client: id, adapter: adapter, event: event, enforcing: enforcing[string(id)+" "+event], abstention: abstention}
			if id == client.Agy && event == "PreToolUse" {
				pair.abstention = nil
			}
			pairs = append(pairs, pair)
		}
	}
	add(client.Claude, client.UserHooksClaudeJSON, sortedKeys(claudeEvents), []byte{})
	add(client.Codex, client.UserHooksCodexJSON, sortedKeys(codexEvents), []byte{})
	add(client.Agy, client.UserHooksAgyPluginDir, sortedKeys(agyEvents), []byte("{}\n"))
	pairs = append(pairs,
		runnerPair{client: client.Pi, adapter: client.UserHooksPiExtension, event: "tool_call", enforcing: true, abstention: []byte{}},
		runnerPair{client: client.Pi, adapter: client.UserHooksPiExtension, event: "session_start", abstention: []byte{}},
	)
	return pairs
}

func (p runnerPair) name() string { return string(p.client) + "/" + p.event }

// payload is the host's stdin for the pair: Claude and Codex name the
// event hook_event_name, agy hookEventName.
func (p runnerPair) payload(cwd string) []byte {
	key := "hook_event_name"
	if p.adapter == client.UserHooksAgyPluginDir {
		key = "hookEventName"
	}
	data, _ := json.Marshal(map[string]any{key: p.event, "cwd": cwd, "tool_input": map[string]string{"command": "rm -rf /tmp/x"}})
	return data
}

// denialMessage checks outcome is the pair's native denial and returns the
// message it carries.
func (p runnerPair) denialMessage(t *testing.T, outcome Outcome) string {
	t.Helper()
	switch {
	case p.client == client.Claude && p.event == "PermissionRequest":
		var got struct {
			HookSpecificOutput struct {
				HookEventName string `json:"hookEventName"`
				Decision      struct {
					Behavior string `json:"behavior"`
					Message  string `json:"message"`
				} `json:"decision"`
			} `json:"hookSpecificOutput"`
		}
		strictJSON(t, outcome.Stdout, &got)
		out := got.HookSpecificOutput
		if out.HookEventName != "PermissionRequest" || out.Decision.Behavior != "deny" || outcome.Code != 0 {
			t.Fatalf("PermissionRequest denial = %s (exit %d)", outcome.Stdout, outcome.Code)
		}
		return out.Decision.Message
	case p.client == client.Agy && p.event == "PreToolUse":
		var got struct {
			Decision string `json:"decision"`
			Reason   string `json:"reason"`
		}
		strictJSON(t, outcome.Stdout, &got)
		if got.Decision != "deny" || outcome.Code != 0 {
			t.Fatalf("agy PreToolUse denial = %s (exit %d)", outcome.Stdout, outcome.Code)
		}
		return got.Reason
	case p.client == client.Agy:
		var got struct {
			InjectSteps []struct {
				ErrorMessage struct {
					UserMessage string `json:"userMessage"`
				} `json:"errorMessage"`
			} `json:"injectSteps"`
			TerminationBehavior string `json:"terminationBehavior"`
		}
		strictJSON(t, outcome.Stdout, &got)
		if got.TerminationBehavior != "terminate" || len(got.InjectSteps) != 1 || outcome.Code != 0 {
			t.Fatalf("agy %s denial = %s (exit %d)", p.event, outcome.Stdout, outcome.Code)
		}
		return got.InjectSteps[0].ErrorMessage.UserMessage
	default:
		if outcome.Code != 2 || len(outcome.Stdout) != 0 {
			t.Fatalf("%s denial = stdout %q exit %d, want exit 2", p.name(), outcome.Stdout, outcome.Code)
		}
		return string(outcome.Stderr)
	}
}

func strictJSON(t *testing.T, data []byte, target any) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		t.Fatalf("decode %q: %v", data, err)
	}
}

// runnerCase is one handler of a pair's bundle and what its call must do.
type runnerCase struct {
	handler string
	argv    []string
	// policy is the handler's policy.yaml override.
	policy string
	check  func(t *testing.T, outcome Outcome)
}

// runnerFixture is one resources root holding one bundle per matrix pair.
type runnerFixture struct {
	resources string
	clients   client.Registry
	repo      string
}

func newRunnerFixture(t *testing.T) runnerFixture {
	return runnerFixture{resources: tempResources(t), clients: client.DefaultRegistry(), repo: tempResources(t)}
}

// addBundle writes a bundle for pair whose handlers are cases.
func (f runnerFixture) addBundle(t *testing.T, id string, pair runnerPair, fallback Fallback, cases []runnerCase) string {
	t.Helper()
	handlers := make([]Handler, len(cases))
	for index, c := range cases {
		handlers[index] = Handler{ID: c.handler, Argv: c.argv, Fallback: fallback}
	}
	dir := writeBundle(t, f.resources, bundleSpec{
		id:          id,
		handlers:    handlers,
		events:      map[client.UserHooksAdapter][]string{pair.adapter: {pair.event}},
		piEnforcing: pair.enforcing,
	})
	if err := os.WriteFile(filepath.Join(dir, "child.sh"), []byte(childScript), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (f runnerFixture) run(t *testing.T, pair runnerPair, target string, stdin []byte, environ ...string) Outcome {
	t.Helper()
	outcome, err := Run(context.Background(), RunOptions{
		ResourcesRoot: f.resources,
		Clients:       f.clients,
		Client:        pair.client,
		Target:        target,
		Stdin:         bytes.NewReader(stdin),
		Environ:       append([]string{"PATH=" + os.Getenv("PATH")}, environ...),
	})
	if err != nil {
		t.Fatalf("Run %s: %v", target, err)
	}
	return outcome
}

// TestRunnerMatrix runs real handler subprocesses for every event each
// client loads: policy skip gives the native abstention, a child's exit 2
// and decision output pass through verbatim, a timeout kills the process
// group and drops partial stdout, and an infrastructure failure gives the
// native denial under failMode closed and the abstention under open.
func TestRunnerMatrix(t *testing.T) {
	f := newRunnerFixture(t)
	var policy strings.Builder
	policy.WriteString("overrides:\n")
	type planned struct {
		pair   runnerPair
		bundle string
		cases  []runnerCase
	}
	var plans []planned
	for index, pair := range runnerPairs() {
		bundle := fmt.Sprintf("p%02d", index)
		marker := filepath.Join(f.repo, bundle+"-grandchild")
		cases := matrixCases(pair, filepath.Join(BundlesRoot(f.resources), bundle), f.repo, marker)
		for _, c := range cases {
			if c.policy != "" {
				policy.WriteString("  " + bundle + "/" + c.handler + ": " + c.policy + "\n")
			}
		}
		f.addBundle(t, bundle, pair, FallbackRun, cases)
		plans = append(plans, planned{pair: pair, bundle: bundle, cases: cases})
	}
	writeFile(t, PolicyPath(f.resources), policy.String())
	bundles, err := LoadBundles(f.resources)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := LoadPolicy(f.resources)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidatePolicy(parsed, bundles); err != nil {
		t.Fatalf("plan rejected the matrix policy: %v", err)
	}
	for _, plan := range plans {
		t.Run(plan.pair.name(), func(t *testing.T) {
			t.Parallel()
			for _, c := range plan.cases {
				t.Run(c.handler, func(t *testing.T) {
					c.check(t, f.run(t, plan.pair, plan.bundle+"/"+c.handler, plan.pair.payload(f.repo)))
				})
			}
			marker := filepath.Join(f.repo, plan.bundle+"-grandchild")
			time.Sleep(1500 * time.Millisecond)
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("a timed-out handler's grandchild survived and wrote %s (err %v)", marker, err)
			}
		})
	}
}

// matrixCases is what the matrix runs for pair.
func matrixCases(pair runnerPair, bundleDir, repo, marker string) []runnerCase {
	decision := `{"decision":"deny","reason":"child says no"}`
	if pair.adapter == client.UserHooksClaudeJSON || pair.adapter == client.UserHooksCodexJSON {
		decision = `{"hookSpecificOutput":{"hookEventName":"` + pair.event + `","permissionDecision":"deny","permissionDecisionReason":"child says no"}}`
	}
	cases := []runnerCase{
		{handler: "echo", argv: []string{"./child.sh", "echo"}, check: func(t *testing.T, outcome Outcome) {
			// The child got the exact payload bytes and ran in the bundle dir.
			if !bytes.Equal(outcome.Stdout, pair.payload(repo)) || string(outcome.Stderr) != bundleDir+"\n" || outcome.Code != 0 {
				t.Fatalf("echo = stdout %q stderr %q exit %d", outcome.Stdout, outcome.Stderr, outcome.Code)
			}
		}},
		{handler: "exit2", argv: []string{"./child.sh", "exit2"}, check: func(t *testing.T, outcome Outcome) {
			if len(outcome.Stdout) != 0 || string(outcome.Stderr) != "blocked by child\n" || outcome.Code != 2 {
				t.Fatalf("exit2 = stdout %q stderr %q exit %d", outcome.Stdout, outcome.Stderr, outcome.Code)
			}
		}},
		{handler: "decide", argv: []string{"./child.sh", "print", decision}, check: func(t *testing.T, outcome Outcome) {
			if string(outcome.Stdout) != decision || len(outcome.Stderr) != 0 || outcome.Code != 0 {
				t.Fatalf("decision = stdout %q stderr %q exit %d", outcome.Stdout, outcome.Stderr, outcome.Code)
			}
		}},
	}
	// Only the slow one has a short timeout. The others get the longest that the
	// client allows, since a busy machine takes a while to start a process.
	failures := []struct {
		name    string
		argv    []string
		timeout string
		why     string
	}{
		{name: "slow", argv: []string{"./child.sh", "sleep", marker}, timeout: "timeout: 300ms, ", why: "timed out after 300ms"},
		{name: "crash", argv: []string{"./child.sh", "crash"}, why: "killed by a signal"},
		{name: "missing", argv: []string{"./missing.sh"}, why: "cannot start ./missing.sh"},
	}
	if pair.abstention != nil {
		cases = append(cases, runnerCase{handler: "skipped", argv: []string{"./child.sh", "echo", "skipped"}, policy: "{enabled: false}", check: func(t *testing.T, outcome Outcome) {
			if !bytes.Equal(outcome.Stdout, pair.abstention) || len(outcome.Stderr) != 0 || outcome.Code != 0 {
				t.Fatalf("skip = stdout %q stderr %q exit %d, want abstention %q", outcome.Stdout, outcome.Stderr, outcome.Code, pair.abstention)
			}
		}})
		for _, failure := range failures {
			cases = append(cases, runnerCase{handler: failure.name + "-open", argv: append(failure.argv, "open"), policy: "{" + failure.timeout + "failMode: open}", check: func(t *testing.T, outcome Outcome) {
				if !bytes.Equal(outcome.Stdout, pair.abstention) || outcome.Code != 0 || !strings.Contains(string(outcome.Stderr), failure.why) {
					t.Fatalf("fail-open %s = stdout %q stderr %q exit %d", failure.name, outcome.Stdout, outcome.Stderr, outcome.Code)
				}
			}})
		}
	}
	if pair.enforcing {
		for _, failure := range failures {
			cases = append(cases, runnerCase{handler: failure.name + "-closed", argv: append(failure.argv, "closed"), policy: "{" + failure.timeout + "failMode: closed}", check: func(t *testing.T, outcome Outcome) {
				if message := pair.denialMessage(t, outcome); !strings.Contains(message, failure.why) || strings.Contains(string(outcome.Stdout), "partial") {
					t.Fatalf("fail-closed %s message = %q", failure.name, message)
				}
			}})
		}
	}
	return cases
}

func TestRunnerRejectsUnsupportedPairsAtPlanTime(t *testing.T) {
	for _, tt := range []struct {
		name   string
		pair   runnerPair
		policy string
		want   string
	}{
		{name: "agy PreToolUse disabled", pair: runnerPair{client: client.Agy, adapter: client.UserHooksAgyPluginDir, event: "PreToolUse"}, policy: "enabled: false\n", want: "enabled: false would skip"},
		{name: "agy PreToolUse repo scope", pair: runnerPair{client: client.Agy, adapter: client.UserHooksAgyPluginDir, event: "PreToolUse"}, policy: "repos: {include: [/src/*]}\n", want: "repos would skip"},
		{name: "agy PreToolUse fail-open", pair: runnerPair{client: client.Agy, adapter: client.UserHooksAgyPluginDir, event: "PreToolUse"}, policy: "failMode: open\n", want: "failMode: open needs a native abstention"},
		{name: "fail-closed on Claude PostToolUse", pair: runnerPair{client: client.Claude, adapter: client.UserHooksClaudeJSON, event: "PostToolUse"}, policy: "failMode: closed\n", want: "failMode: closed needs an enforcing pair"},
		{name: "fail-closed on Codex SessionStart", pair: runnerPair{client: client.Codex, adapter: client.UserHooksCodexJSON, event: "SessionStart"}, policy: "failMode: closed\n", want: "failMode: closed needs an enforcing pair"},
		{name: "fail-closed on Codex PermissionRequest", pair: runnerPair{client: client.Codex, adapter: client.UserHooksCodexJSON, event: "PermissionRequest"}, policy: "failMode: closed\n", want: "failMode: closed needs an enforcing pair"},
		{name: "fail-closed on agy Stop", pair: runnerPair{client: client.Agy, adapter: client.UserHooksAgyPluginDir, event: "Stop"}, policy: "failMode: closed\n", want: "failMode: closed needs an enforcing pair"},
		{name: "fail-closed on a Pi callback not declared enforcing", pair: runnerPair{client: client.Pi, adapter: client.UserHooksPiExtension, event: "session_start"}, policy: "failMode: closed\n", want: "failMode: closed needs an enforcing pair"},
		{name: "timeout past Codex SessionEnd", pair: runnerPair{client: client.Codex, adapter: client.UserHooksCodexJSON, event: "SessionEnd"}, policy: "timeout: 3\n", want: "does not fit inside the host's 3s timeout"},
		{name: "timeout past Codex Interrupt", pair: runnerPair{client: client.Codex, adapter: client.UserHooksCodexJSON, event: "Interrupt"}, policy: "timeout: 2800ms\n", want: "at most 2.7s"},
		{name: "timeout past Codex PreToolUse", pair: runnerPair{client: client.Codex, adapter: client.UserHooksCodexJSON, event: "PreToolUse"}, policy: "timeout: 600\n", want: "at most 9m59s"},
		{name: "timeout past Claude SessionEnd", pair: runnerPair{client: client.Claude, adapter: client.UserHooksClaudeJSON, event: "SessionEnd"}, policy: "timeout: 1500ms\n", want: "at most 1.35s"},
		{name: "timeout past agy default", pair: runnerPair{client: client.Agy, adapter: client.UserHooksAgyPluginDir, event: "Stop"}, policy: "timeout: 30s\n", want: "at most 29s"},
		{name: "override names no bundle", pair: runnerPair{client: client.Claude, adapter: client.UserHooksClaudeJSON, event: "Stop"}, policy: "overrides: {nobody: {enabled: false}}\n", want: `no hook bundle "nobody"`},
		{name: "override names no handler", pair: runnerPair{client: client.Claude, adapter: client.UserHooksClaudeJSON, event: "Stop"}, policy: "overrides: {gate/nobody: {enabled: false}}\n", want: `has no handler "nobody"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunnerFixture(t)
			f.addBundle(t, "gate", tt.pair, FallbackRun, []runnerCase{{handler: "check", argv: []string{"./child.sh", "echo"}}})
			bundles, err := LoadBundles(f.resources)
			if err != nil {
				t.Fatal(err)
			}
			policy, err := ParsePolicy([]byte(tt.policy))
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidatePolicy(policy, bundles); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("ValidatePolicy = %v, want %q", err, tt.want)
			}
			// A per-handler override is held to the same rules.
			scoped, err := ParsePolicy([]byte("overrides:\n  gate/check: " + strings.ReplaceAll(strings.TrimSpace(tt.policy), "\n", ", ")))
			if err == nil && !strings.HasPrefix(tt.policy, "overrides") {
				if err := ValidatePolicy(scoped, bundles); err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("ValidatePolicy of the handler override = %v, want %q", err, tt.want)
				}
			}
		})
	}
}

func TestRunnerPlanAcceptsTheDefaultPolicyForEveryPair(t *testing.T) {
	f := newRunnerFixture(t)
	for index, pair := range runnerPairs() {
		f.addBundle(t, fmt.Sprintf("p%02d", index), pair, FallbackRun, []runnerCase{{handler: "check", argv: []string{"./child.sh", "echo"}}})
	}
	bundles, err := LoadBundles(f.resources)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidatePolicy(Policy{}, bundles); err != nil {
		t.Fatalf("the default policy fails plan time: %v", err)
	}
	for _, bundle := range bundles {
		pair := bundle.Bindings[0].Pair()
		effective := Policy{}.Resolve(bundle.ID, "check", pair)
		want := FailOpen
		if !pair.Abstains() {
			want = FailClosed
		}
		if effective.FailMode != want || !effective.Enabled {
			t.Fatalf("%s %s default = %+v", pair.Adapter, pair.Event, effective)
		}
	}
}

func TestRunnerParsePolicyRejectsInvalidValues(t *testing.T) {
	for _, tt := range []struct{ policy, want string }{
		{"timeout: 0\n", "timeout must be positive"},
		{"timeout: -5s\n", "timeout must be positive"},
		{"timeout: soon\n", "must be a duration"},
		{"failMode: maybe\n", `failMode must be "open" or "closed"`},
		{"unattended: skip\n", `unknown field "unattended"; supported fields are enabled, repos, timeout, failMode, overrides`},
		{"overrides: {g/check: {unattended: skip}}\n", `unknown field "overrides.g/check.unattended"; supported fields are enabled, repos, timeout, failMode`},
		{"overrides: {123: {unattended: skip}}\n", `unknown field "overrides.123.unattended"; supported fields are enabled, repos, timeout, failMode`},
		{"overrides: {123: {<<: {unattended: skip}}}\n", `unknown field "overrides.123.unattended"`},
		{"overrides:\n  123: {enabled: false}\n  <<: {123: {unattended: skip}}\n", `unknown field "unattended"; supported fields are enabled, repos, timeout, failMode`},
		{"repos: {inculde: [/example]}\n", `unknown field "repos.inculde"; supported fields are include, exclude`},
		{"overrides: {g/check: {repos: {inculde: [/example]}}}\n", `unknown field "overrides.g/check.repos.inculde"`},
		{"<<: {unattended: skip}\n", `unknown field "unattended"`},
		{"overrides: {g/check: {<<: {unattended: skip}}}\n", `unknown field "overrides.g/check.unattended"`},
		{"repos: {include: [src/*]}\n", "must be an absolute path"},
		{"overrides: {../x: {enabled: false}}\n", "must be <bundle> or <bundle>/<handler>"},
		{"overrides: {g/check: {timeout: 0}}\n", "overrides.g/check.timeout must be positive"},
		{"enable: true\n", `unknown field "enable"`},
	} {
		if _, err := ParsePolicy([]byte(tt.policy)); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Fatalf("ParsePolicy(%q) = %v, want %q", tt.policy, err, tt.want)
		}
	}
	policy, err := ParsePolicy([]byte("timeout: 45\noverrides: {g: {timeout: 1m30s}}\n"))
	if err != nil || policy.Timeout.Duration != 45*time.Second || policy.Overrides["g"].Timeout.Duration != 90*time.Second {
		t.Fatalf("policy = %+v, err = %v", policy, err)
	}
	merged, err := ParsePolicy([]byte("overrides: {g/check: {<<: {enabled: true}}}\n"))
	if err != nil || merged.Overrides["g/check"].Enabled == nil || !*merged.Overrides["g/check"].Enabled {
		t.Fatalf("merged policy = %+v, err = %v", merged, err)
	}
	numeric, err := ParsePolicy([]byte("overrides: {123: {enabled: true}}\n"))
	if err != nil || numeric.Overrides["123"].Enabled == nil || !*numeric.Overrides["123"].Enabled {
		t.Fatalf("numeric-scope policy = %+v, err = %v", numeric, err)
	}
	if _, err := ParsePolicy([]byte("aaa: true\nunattended: skip\n")); err == nil ||
		!strings.Contains(err.Error(), `unknown field "aaa"`) || !strings.Contains(err.Error(), `unknown field "unattended"`) {
		t.Fatalf("ParsePolicy with two unknown fields = %v, want both named", err)
	}
	shadowed, err := ParsePolicy([]byte("<<: {repos: {inculde: [/other]}}\nrepos: {include: [/example]}\n"))
	if err != nil || shadowed.Repos == nil || len(shadowed.Repos.Include) != 1 || shadowed.Repos.Include[0] != "/example" {
		t.Fatalf("explicit repos over merged source = %+v, err = %v", shadowed, err)
	}
	sequence, err := ParsePolicy([]byte("<<: [{repos: {include: [/a]}}, {repos: {inculde: [/b]}}]\n"))
	if err != nil || sequence.Repos == nil || len(sequence.Repos.Include) != 1 || sequence.Repos.Include[0] != "/a" {
		t.Fatalf("first merge source over later one = %+v, err = %v", sequence, err)
	}
	big, err := ParsePolicy([]byte(manyPolicyOverrides(5000)))
	if err != nil || len(big.Overrides) != 5000 {
		t.Fatalf("large policy = %d overrides, err = %v", len(big.Overrides), err)
	}
	quoted, err := ParsePolicy([]byte("overrides:\n  \"123\": {enabled: false}\n  <<: {123: {unattended: skip}}\n"))
	if err != nil || quoted.Overrides["123"].Enabled == nil || *quoted.Overrides["123"].Enabled {
		t.Fatalf("quoted numeric scope over merged = %+v, err = %v", quoted, err)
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

// TestParsePolicyRejectsACyclicMerge proves the schema pre-scan leaves a
// malformed alias graph to the decoder instead of walking itself into a
// stack overflow.
func TestParsePolicyRejectsACyclicMerge(t *testing.T) {
	if _, err := ParsePolicy([]byte("repos: &r {<<: *r}\n")); err == nil || !strings.Contains(err.Error(), "anchor 'r' value contains itself") {
		t.Fatalf("ParsePolicy(cyclic merge) = %v, want the decoder's anchor error", err)
	}
}

// TestParsePolicyKeepsUnrelatedDecoderErrorsOnTheDecodePath proves a decoder
// diagnostic that merely contains the unknown-field wording, such as a
// duplicate key named like one, is not misread as an unknown field.
func TestParsePolicyKeepsUnrelatedDecoderErrorsOnTheDecodePath(t *testing.T) {
	duplicate := "overrides:\n  \"field x not found in type hooks.Rules\": {enabled: true}\n  \"field x not found in type hooks.Rules\": {enabled: true}\n"
	_, err := ParsePolicy([]byte(duplicate))
	if err == nil || strings.Contains(err.Error(), `unknown field "x"`) || !strings.Contains(err.Error(), "decode policy.yaml") {
		t.Fatalf("ParsePolicy(duplicate key) = %v, want the decoder's own error path", err)
	}
}

// TestRunnerRefusesAnUnknownPolicyField proves a policy.yaml field outside
// the schema stops the call before the handler runs, even when the
// handler's fallback would run it.
func TestRunnerRefusesAnUnknownPolicyField(t *testing.T) {
	f := newRunnerFixture(t)
	stop := runnerPair{client: client.Claude, adapter: client.UserHooksClaudeJSON, event: "Stop", abstention: []byte{}}
	marker := filepath.Join(f.resources, "child-ran")
	f.addBundle(t, "gate", stop, FallbackRun, []runnerCase{{handler: "check", argv: []string{"./child.sh", "mark", marker}}})
	for _, tc := range []struct {
		name   string
		policy string
		want   []string
	}{
		{"top level legacy key", "unattended: skip\n", []string{`policy.yaml: unknown field "unattended"; supported fields are enabled, repos, timeout, failMode, overrides; delete the field or fix its name`}},
		{"numeric override scope", "overrides: {123: {unattended: skip}}\n", []string{`unknown field "overrides.123.unattended"`}},
		{"numeric override scope merge", "overrides: {123: {<<: {unattended: skip}}}\n", []string{`unknown field "overrides.123.unattended"`}},
		{"misspelled repo key", "repos: {inculde: [/example]}\n", []string{`unknown field "repos.inculde"; supported fields are include, exclude`}},
		{"legacy key with many overrides", "unattended: skip\n" + manyPolicyOverrides(5000), []string{`unknown field "unattended"`}},
		{"every unknown field", "aaa: true\nunattended: skip\n", []string{`unknown field "aaa"`, `unknown field "unattended"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, PolicyPath(f.resources), tc.policy)
			outcome, err := Run(context.Background(), RunOptions{
				ResourcesRoot: f.resources,
				Clients:       f.clients,
				Client:        client.Claude,
				Target:        "gate/check",
				Stdin:         strings.NewReader(`{"hook_event_name":"Stop"}`),
			})
			if err == nil {
				t.Fatalf("Run = (%+v, nil), want the unknown-field refusal", outcome)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("Run error = %v, want %q", err, want)
				}
			}
			if len(outcome.Stdout) != 0 || len(outcome.Stderr) != 0 || outcome.Code != 0 {
				t.Fatalf("outcome = %+v, want no handler run", outcome)
			}
			if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
				t.Fatalf("handler ran and created %s (%v)", marker, statErr)
			}
		})
	}
}

// TestRunnerRefusesAMergedScopeUnknownPolicyField proves the decoder's own
// unknown-field diagnostic is a hard stop too: an unquoted numeric override
// scope in a merge source wins over the mapping's same-named scope in the
// strict decoder, which the pre-scan resolves the other way, so the file
// must still stop the call instead of running the fallback handler.
func TestRunnerRefusesAMergedScopeUnknownPolicyField(t *testing.T) {
	f := newRunnerFixture(t)
	stop := runnerPair{client: client.Claude, adapter: client.UserHooksClaudeJSON, event: "Stop", abstention: []byte{}}
	marker := filepath.Join(f.resources, "child-ran")
	f.addBundle(t, "123", stop, FallbackRun, []runnerCase{{handler: "check", argv: []string{"./child.sh", "mark", marker}}})
	writeFile(t, PolicyPath(f.resources), "overrides:\n  123: {enabled: false}\n  <<: {123: {unattended: skip}}\n")
	outcome, err := Run(context.Background(), RunOptions{
		ResourcesRoot: f.resources,
		Clients:       f.clients,
		Client:        client.Claude,
		Target:        "123/check",
		Stdin:         strings.NewReader(`{"hook_event_name":"Stop"}`),
	})
	if err == nil || !strings.Contains(err.Error(), `policy.yaml: unknown field "unattended"; supported fields are enabled, repos, timeout, failMode; delete the field or fix its name`) {
		t.Fatalf("Run = (%+v, %v), want the unknown-field refusal", outcome, err)
	}
	if len(outcome.Stdout) != 0 || len(outcome.Stderr) != 0 || outcome.Code != 0 {
		t.Fatalf("outcome = %+v, want no handler run", outcome)
	}
	if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
		t.Fatalf("handler ran and created %s (%v)", marker, statErr)
	}
}

// TestRunnerPolicyScopesTheCall drives policy decisions that depend on the
// call: repo scope against the payload cwd, a missing cwd, and a policy file
// that cannot be read.
func TestRunnerPolicyScopesTheCall(t *testing.T) {
	stop := runnerPair{client: client.Claude, adapter: client.UserHooksClaudeJSON, event: "Stop", abstention: []byte{}}
	guard := runnerPair{client: client.Claude, adapter: client.UserHooksClaudeJSON, event: "PreToolUse", enforcing: true, abstention: []byte{}}
	inScope := tempResources(t)
	outOfScope := tempResources(t)
	linked := filepath.Join(tempResources(t), "link")
	if err := os.Symlink(inScope, linked); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(inScope, "sub", "dir")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	ran := func(t *testing.T, outcome Outcome) {
		t.Helper()
		if outcome.Code != 0 || len(outcome.Stdout) == 0 {
			t.Fatalf("handler did not run: stdout %q stderr %q exit %d", outcome.Stdout, outcome.Stderr, outcome.Code)
		}
	}
	ranVerbatim := func(t *testing.T, outcome Outcome) {
		t.Helper()
		ran(t, outcome)
		if !strings.HasSuffix(string(outcome.Stderr), "/hooks/.bundles/gate\n") || strings.Count(string(outcome.Stderr), "\n") != 1 {
			t.Fatalf("stderr %q is not the child's alone", outcome.Stderr)
		}
	}
	abstained := func(t *testing.T, outcome Outcome, stderr string) {
		t.Helper()
		if len(outcome.Stdout) != 0 || outcome.Code != 0 || !strings.Contains(string(outcome.Stderr), stderr) || (stderr == "" && len(outcome.Stderr) != 0) {
			t.Fatalf("want abstention with stderr %q: stdout %q stderr %q exit %d", stderr, outcome.Stdout, outcome.Stderr, outcome.Code)
		}
	}
	for _, tt := range []struct {
		name     string
		pair     runnerPair
		fallback Fallback
		policy   string
		payload  string
		check    func(t *testing.T, outcome Outcome)
	}{
		{name: "cwd inside include", pair: stop, policy: "repos: {include: [" + inScope + "]}", payload: nested, check: ran},
		{name: "cwd through a symlink", pair: stop, policy: "repos: {include: [" + inScope + "]}", payload: linked, check: ran},
		{name: "cwd outside include", pair: stop, policy: "repos: {include: [" + inScope + "]}", payload: outOfScope, check: func(t *testing.T, o Outcome) { abstained(t, o, "") }},
		{name: "exclude wins over include", pair: stop, policy: "repos: {include: [" + filepath.Dir(inScope) + "/*], exclude: [" + inScope + "/sub]}", payload: nested, check: func(t *testing.T, o Outcome) { abstained(t, o, "") }},
		{name: "glob include", pair: stop, policy: "repos: {include: [" + filepath.Dir(inScope) + "/*]}", payload: nested, check: ran},
		// A fallback run forwards the child verbatim, so nothing is added.
		{name: "missing cwd falls back to run", pair: stop, fallback: FallbackRun, policy: "repos: {include: [" + inScope + "]}", payload: "", check: ranVerbatim},
		{name: "relative cwd falls back to skip", pair: stop, fallback: FallbackSkip, policy: "repos: {include: [" + inScope + "]}", payload: "relative/dir", check: func(t *testing.T, o Outcome) { abstained(t, o, "no usable cwd") }},
		{name: "missing cwd without a repo scope runs", pair: stop, fallback: FallbackSkip, policy: "enabled: true", payload: "", check: ran},
		{name: "corrupt policy falls back to run", pair: stop, fallback: FallbackRun, policy: "enabled: [", payload: inScope, check: ranVerbatim},
		{name: "cyclic merge policy falls back to run", pair: stop, fallback: FallbackRun, policy: "repos: &r {<<: *r}", payload: inScope, check: ranVerbatim},
		{name: "duplicate key policy falls back to run", pair: stop, fallback: FallbackRun, policy: "overrides:\n  gate/check: {enabled: true}\n  gate/check: {enabled: false}", payload: inScope, check: ranVerbatim},
		{name: "corrupt policy falls back to skip", pair: stop, fallback: FallbackSkip, policy: "failMode: sideways", payload: inScope, check: func(t *testing.T, o Outcome) { abstained(t, o, "policy.yaml cannot be used") }},
		{name: "policy that fails plan time falls back", pair: stop, fallback: FallbackSkip, policy: "failMode: closed", payload: inScope, check: func(t *testing.T, o Outcome) { abstained(t, o, "does not fit this hook") }},
		{name: "unreadable policy falls back", pair: guard, fallback: FallbackSkip, policy: "", payload: inScope, check: func(t *testing.T, o Outcome) { abstained(t, o, "policy.yaml cannot be used") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunnerFixture(t)
			fallback := tt.fallback
			if fallback == "" {
				fallback = FallbackRun
			}
			f.addBundle(t, "gate", tt.pair, fallback, []runnerCase{{handler: "check", argv: []string{"./child.sh", "echo"}}})
			if tt.policy == "" {
				// A directory where the file should be cannot be read.
				if err := os.MkdirAll(PolicyPath(f.resources), 0o755); err != nil {
					t.Fatal(err)
				}
			} else {
				writeFile(t, PolicyPath(f.resources), tt.policy+"\n")
			}
			payload := []byte(`{"hook_event_name":"` + tt.pair.event + `"}`)
			if tt.payload != "" {
				payload = tt.pair.payload(tt.payload)
			}
			tt.check(t, f.run(t, tt.pair, "gate/check", payload))
		})
	}
}

func TestRunnerScanPayloadReadsOnlyCwdAndEvent(t *testing.T) {
	dir := tempResources(t)
	for _, tt := range []struct {
		payload    string
		cwd, event string
	}{
		{payload: `{"cwd":"` + dir + `","hook_event_name":"Stop"}`, cwd: dir, event: "Stop"},
		{payload: `{"hookEventName":"SessionStart","workspacePaths":["` + dir + `"]}`, event: "SessionStart"},
		{payload: `{"cwd":"` + dir + `","cwd":"/elsewhere"}`},
		{payload: `{"cwd":42}`},
		{payload: `{"cwd":"rel"}`},
		{payload: `{"hook_event_name":"A","hookEventName":"B"}`},
		{payload: `not json`},
		{payload: `{"nested":{"cwd":"` + dir + `"}}`},
	} {
		got := scanPayload([]byte(tt.payload))
		if got.cwd != tt.cwd || got.event != tt.event {
			t.Fatalf("scanPayload(%s) = %+v, want cwd %q event %q", tt.payload, got, tt.cwd, tt.event)
		}
	}
}

func TestRunnerSelectsTheEventOfAMultiEventHandler(t *testing.T) {
	f := newRunnerFixture(t)
	pair := runnerPair{client: client.Codex, adapter: client.UserHooksCodexJSON}
	dir := writeBundle(t, f.resources, bundleSpec{
		id:       "multi",
		handlers: []Handler{{ID: "check", Argv: []string{"./child.sh", "sleep", filepath.Join(f.repo, "marker")}, Fallback: FallbackRun}},
		events:   map[client.UserHooksAdapter][]string{client.UserHooksCodexJSON: {"PostToolUse", "SessionEnd"}},
	})
	if err := os.WriteFile(filepath.Join(dir, "child.sh"), []byte(childScript), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, PolicyPath(f.resources), "overrides: {multi/check: {timeout: 300ms}}\n")
	// The payload names SessionEnd, so the call answers for that binding:
	// its failure message names it and, as SessionEnd does not enforce,
	// the default failMode open abstains.
	outcome := f.run(t, pair, "multi/check", []byte(`{"hook_event_name":"SessionEnd"}`))
	if len(outcome.Stdout) != 0 || outcome.Code != 0 || !strings.Contains(string(outcome.Stderr), "SessionEnd: timed out") {
		t.Fatalf("SessionEnd outcome = stdout %q stderr %q exit %d", outcome.Stdout, outcome.Stderr, outcome.Code)
	}
	_, err := Run(context.Background(), RunOptions{ResourcesRoot: f.resources, Clients: f.clients, Client: client.Codex, Target: "multi/check", Stdin: strings.NewReader(`{"hook_event_name":"Stop"}`)})
	if err == nil || !strings.Contains(err.Error(), `runs on several codex-json events; the payload names "Stop"`) {
		t.Fatalf("unknown event err = %v", err)
	}
}

func TestRunnerRejectsMisconfiguredCalls(t *testing.T) {
	f := newRunnerFixture(t)
	pair := runnerPair{client: client.Claude, adapter: client.UserHooksClaudeJSON, event: "Stop"}
	f.addBundle(t, "gate", pair, FallbackRun, []runnerCase{{handler: "check", argv: []string{"./child.sh", "echo"}}})
	for _, tt := range []struct {
		client client.ID
		target string
		want   string
	}{
		{client: client.Claude, target: "gate", want: "must be <bundle>/<handler>"},
		{client: client.Claude, target: "../gate/check", want: "must be <bundle>/<handler>"},
		{client: client.Claude, target: "gate/nobody", want: `has no handler "nobody"`},
		{client: client.Claude, target: "absent/check", want: "hook bundle absent"},
		{client: client.Codex, target: "gate/check", want: "declares no codex-json event for client codex"},
		{client: "cursor", target: "gate/check", want: `unknown client "cursor"`},
	} {
		_, err := Run(context.Background(), RunOptions{ResourcesRoot: f.resources, Clients: f.clients, Client: tt.client, Target: tt.target, Stdin: strings.NewReader("{}")})
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Fatalf("Run(%s, %s) = %v, want %q", tt.client, tt.target, err, tt.want)
		}
	}
}

func TestRunnerOversizedPayloadIsAnInfrastructureFailure(t *testing.T) {
	f := newRunnerFixture(t)
	pair := runnerPair{client: client.Claude, adapter: client.UserHooksClaudeJSON, event: "PreToolUse", enforcing: true}
	f.addBundle(t, "gate", pair, FallbackRun, []runnerCase{{handler: "check", argv: []string{"./child.sh", "echo"}}})
	writeFile(t, PolicyPath(f.resources), "failMode: closed\n")
	outcome := f.run(t, pair, "gate/check", bytes.Repeat([]byte("x"), maxPayloadBytes+1))
	if message := pair.denialMessage(t, outcome); !strings.Contains(message, "payload exceeds") {
		t.Fatalf("message = %q", message)
	}
}

// TestRunnerUnreadablePayloadNeverSkipsOnItsMissingFields proves a payload
// cut at the size limit is an infrastructure failure: a cwd or event the
// truncated prefix lacks is unknown, not missing, so neither a repo-scope
// fallback skip nor an unknown multi-event call slips past failMode closed.
func TestRunnerUnreadablePayloadNeverSkipsOnItsMissingFields(t *testing.T) {
	huge := strings.Repeat("x", maxPayloadBytes)
	for _, tt := range []struct {
		name    string
		client  client.ID
		adapter client.UserHooksAdapter
		events  []string
		policy  string
		payload string
		check   func(t *testing.T, outcome Outcome)
	}{
		{
			name: "repo-scoped fallback skip with cwd past the limit", client: client.Claude, adapter: client.UserHooksClaudeJSON, events: []string{"PreToolUse"},
			policy:  "repos: {include: [REPO]}\nfailMode: closed\n",
			payload: `{"tool_input":{"content":"` + huge + `"},"cwd":"REPO","hook_event_name":"PreToolUse"}`,
			check: func(t *testing.T, o Outcome) {
				p := runnerPair{client: client.Claude, event: "PreToolUse"}
				if m := p.denialMessage(t, o); !strings.Contains(m, "payload exceeds") {
					t.Fatalf("message %q", m)
				}
			},
		},
		{
			name: "Claude PreToolUse with the event past the limit", client: client.Claude, adapter: client.UserHooksClaudeJSON, events: []string{"PreToolUse"},
			policy:  "failMode: closed\n",
			payload: `{"tool_input":{"content":"` + huge + `"},"hook_event_name":"PreToolUse"}`,
			check: func(t *testing.T, o Outcome) {
				p := runnerPair{client: client.Claude, event: "PreToolUse"}
				if m := p.denialMessage(t, o); !strings.Contains(m, "claude PreToolUse: payload exceeds") {
					t.Fatalf("message %q", m)
				}
			},
		},
		{
			name: "agy PreInvocation and PostInvocation with the event past the limit", client: client.Agy, adapter: client.UserHooksAgyPluginDir, events: []string{"PostInvocation", "PreInvocation"},
			policy:  "failMode: closed\n",
			payload: `{"toolCall":{"args":"` + huge + `"},"hookEventName":"PreInvocation","cwd":"REPO"}`,
			check: func(t *testing.T, o Outcome) {
				p := runnerPair{client: client.Agy, event: "PreInvocation"}
				if m := p.denialMessage(t, o); !strings.Contains(m, "payload exceeds") {
					t.Fatalf("message %q", m)
				}
			},
		},
		{
			name: "a payload-independent skip still abstains", client: client.Claude, adapter: client.UserHooksClaudeJSON, events: []string{"PreToolUse"},
			policy:  "enabled: false\nfailMode: closed\n",
			payload: `{"tool_input":{"content":"` + huge + `"}}`,
			check: func(t *testing.T, o Outcome) {
				if len(o.Stdout) != 0 || len(o.Stderr) != 0 || o.Code != 0 {
					t.Fatalf("skip = stdout %q stderr %q exit %d", o.Stdout, o.Stderr, o.Code)
				}
			},
		},
		{
			name: "fail-open abstains", client: client.Claude, adapter: client.UserHooksClaudeJSON, events: []string{"PreToolUse"},
			policy:  "repos: {include: [REPO]}\n",
			payload: `{"tool_input":{"content":"` + huge + `"},"cwd":"REPO"}`,
			check: func(t *testing.T, o Outcome) {
				if len(o.Stdout) != 0 || o.Code != 0 || !strings.Contains(string(o.Stderr), "payload exceeds") {
					t.Fatalf("fail-open = stdout %q stderr %q exit %d", o.Stdout, o.Stderr, o.Code)
				}
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunnerFixture(t)
			dir := writeBundle(t, f.resources, bundleSpec{
				id:       "gate",
				handlers: []Handler{{ID: "check", Argv: []string{"./child.sh", "echo"}, Fallback: FallbackSkip}},
				events:   map[client.UserHooksAdapter][]string{tt.adapter: tt.events},
			})
			if err := os.WriteFile(filepath.Join(dir, "child.sh"), []byte(childScript), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, PolicyPath(f.resources), strings.ReplaceAll(tt.policy, "REPO", f.repo))
			// The same payload under the limit is in scope and would run.
			tt.check(t, f.run(t, runnerPair{client: tt.client}, "gate/check", []byte(strings.ReplaceAll(tt.payload, "REPO", f.repo))))
		})
	}
}

// TestRunnerAsyncEntriesNeverFailClosed proves the plan rejects failMode
// closed on a Claude or Codex PreToolUse entry the host runs in the
// background, and that the fallback treats such an entry as non-enforcing.
func TestRunnerAsyncEntriesNeverFailClosed(t *testing.T) {
	for _, adapter := range []client.UserHooksAdapter{client.UserHooksClaudeJSON, client.UserHooksCodexJSON} {
		t.Run(string(adapter), func(t *testing.T) {
			f := newRunnerFixture(t)
			dir := f.addBundle(t, "gate", runnerPair{adapter: adapter, event: "PreToolUse"}, FallbackRun, []runnerCase{{handler: "check", argv: []string{"./child.sh", "crash"}}})
			file := map[client.UserHooksAdapter]string{client.UserHooksClaudeJSON: "claude", client.UserHooksCodexJSON: "codex"}[adapter]
			rewrite(t, filepath.Join(dir, file, "hooks.json"), `"type": "command"`, `"type": "command", "async": true`)
			bundles, err := LoadBundles(f.resources)
			if err != nil {
				t.Fatal(err)
			}
			closed, err := ParsePolicy([]byte("failMode: closed\n"))
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidatePolicy(closed, bundles); err == nil || !strings.Contains(err.Error(), "failMode: closed needs an enforcing pair") {
				t.Fatalf("ValidatePolicy = %v", err)
			}
			call := Invocation{Bundle: "gate", Handler: bundles[0].Handlers[0], Pair: bundles[0].Bindings[0].Pair()}
			if verdict := Evaluate(Policy{}, errors.New("corrupt"), call); !verdict.Run || verdict.FailMode != FailOpen {
				t.Fatalf("fallback verdict = %+v, want run with failMode open", verdict)
			}
		})
	}
}
