package hooks

import (
	"encoding/json"
	"reflect"
	"time"

	"github.com/est7/skills-switch-tui/internal/client"
)

// The native contract of each (adapter, event) pair the runner speaks for:
// whether the host blocks on the hook, what output abstains (leaves the
// host's own decision in place), what output denies, and the host's fixed
// outer timeout. Sources: Claude Code 2.1.332 (event list from the binary,
// timeouts from its changelog), Codex 0.172.0 (codexEvents), agy 1.5.20
// docs/hooks.md, and Pi, whose extension calls the runner itself (C22).

// claudeEvents are the hook events Claude Code 2.1.332 loads.
var claudeEvents = map[string]struct{}{
	"ConfigChange": {}, "CwdChanged": {}, "DirectoryAdded": {}, "Elicitation": {},
	"ElicitationResult": {}, "FileChanged": {}, "InstructionsLoaded": {}, "MessageDisplay": {},
	"Notification": {}, "PermissionDenied": {}, "PermissionRequest": {}, "PostCompact": {},
	"PostModelSwitch": {}, "PostToolBatch": {}, "PostToolUse": {}, "PostToolUseFailure": {},
	"PreCompact": {}, "PreModelSwitch": {}, "PreSkillShellCommand": {}, "PreToolUse": {},
	"SessionEnd": {}, "SessionStart": {}, "Setup": {}, "Stop": {}, "StopFailure": {},
	"SubagentStart": {}, "SubagentStop": {}, "TaskCompleted": {}, "TaskCreated": {},
	"TeammateIdle": {}, "UserPromptExpansion": {}, "UserPromptSubmit": {},
	"WorktreeCreate": {}, "WorktreeRemove": {},
}

const (
	// claudeTimeout is Claude Code's default command hook timeout, which the
	// projection keeps by writing no timeout ("Changed tool hook execution
	// timeout from 60 seconds to 10 minutes").
	claudeTimeout = 600 * time.Second
	// claudeSessionEndTimeout is how long Claude Code lets a SessionEnd hook
	// without its own timeout run on exit.
	claudeSessionEndTimeout = 1500 * time.Millisecond
	// codexTimeout and codexShortTimeout are the native timeouts the Codex
	// projection writes: omitted (600 s) and 3 s on SessionEnd and Interrupt,
	// the most codexEvent.timeout allows there.
	codexTimeout      = 600 * time.Second
	codexShortTimeout = 3 * time.Second
	// agyDefaultTimeout is agy's handler timeout when hooks.json sets none.
	agyDefaultTimeout = 30 * time.Second
	// unboundedDefaultTimeout is the runner's timeout for a pair whose host
	// sets no outer timeout (a Pi callback).
	unboundedDefaultTimeout = 600 * time.Second
	// maxTimeoutMargin bounds the time the runner keeps between its own
	// timeout and the host's, to kill the child and write its verdict.
	maxTimeoutMargin = time.Second
)

// Pair is one (adapter, event) the runner answers for.
type Pair struct {
	Adapter client.UserHooksAdapter
	Event   string
	// NativeTimeout is the host's fixed outer timeout for the entry; 0
	// means the host sets none.
	NativeTimeout time.Duration
	// piEnforcing is a Pi callback's declaration that it blocks on the
	// runner's exit code.
	piEnforcing bool
	// async is an entry the host runs in the background.
	async bool
}

// Pair returns the native contract the binding answers for, with the
// host's outer timeout for that entry.
func (binding Binding) Pair() Pair {
	pair := Pair{Adapter: binding.Adapter, Event: binding.Event, piEnforcing: binding.Enforcing, async: binding.Async}
	switch binding.Adapter {
	case client.UserHooksClaudeJSON:
		pair.NativeTimeout = claudeTimeout
		if binding.Event == "SessionEnd" {
			pair.NativeTimeout = claudeSessionEndTimeout
		}
	case client.UserHooksCodexJSON:
		pair.NativeTimeout = codexTimeout
		if codexEvents[binding.Event].short {
			pair.NativeTimeout = codexShortTimeout
		}
	case client.UserHooksAgyPluginDir:
		pair.NativeTimeout = binding.NativeTimeout
	}
	return pair
}

// Enforcing reports whether the host blocks on this pair's verdict, so a
// native denial exists and failMode closed means something. An async
// entry never blocks: the host goes ahead without waiting for it (Claude
// Code "Run hooks in the background").
func (p Pair) Enforcing() bool {
	if p.async {
		return false
	}
	switch p.Adapter {
	case client.UserHooksClaudeJSON:
		return p.Event == "PreToolUse" || p.Event == "PermissionRequest"
	case client.UserHooksCodexJSON:
		return p.Event == "PreToolUse"
	case client.UserHooksAgyPluginDir:
		return p.Event == "PreToolUse" || p.Event == "PreInvocation" || p.Event == "PostInvocation"
	case client.UserHooksPiExtension:
		return p.piEnforcing
	}
	return false
}

// Abstains reports whether the pair has a proven native abstention. agy
// PreToolUse requires a decision and "allow" grants permission (agy
// docs/hooks.md:205-218), and no fixture yet proves an output that leaves
// the host's baseline permission outcome unchanged, so it has none: skip
// and fail-open are rejected for it at plan time.
func (p Pair) Abstains() bool {
	return p.Adapter != client.UserHooksAgyPluginDir || p.Event != "PreToolUse"
}

// Abstention is the output that leaves the host's decision unchanged.
// Callers check Abstains first.
func (p Pair) Abstention() Outcome {
	if p.Adapter == client.UserHooksAgyPluginDir {
		return Outcome{Stdout: []byte("{}\n")}
	}
	return Outcome{}
}

// Denial is the native output that refuses the action, with message
// shown to the user. Callers check Enforcing first.
func (p Pair) Denial(message string) Outcome {
	switch {
	case p.Adapter == client.UserHooksClaudeJSON && p.Event == "PermissionRequest":
		return jsonOutcome(map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": "PermissionRequest",
			"decision":      map[string]any{"behavior": "deny", "message": message},
		}})
	case p.Adapter == client.UserHooksAgyPluginDir && p.Event == "PreToolUse":
		return jsonOutcome(map[string]any{"decision": "deny", "reason": message})
	case p.Adapter == client.UserHooksAgyPluginDir:
		return jsonOutcome(map[string]any{
			"injectSteps":         []any{map[string]any{"errorMessage": map[string]any{"userMessage": message}}},
			"terminationBehavior": "terminate",
		})
	default:
		// Claude and Codex PreToolUse block on exit 2 and show stderr; a Pi
		// callback declared enforcing blocks on the same exit code.
		return Outcome{Stderr: []byte(message + "\n"), Code: 2}
	}
}

// sameContract reports whether p and q answer in the same native form:
// both enforce or neither does, both abstain or neither does, with the same
// abstention and denial outputs. A handler bound to several events of one
// adapter must keep one form, because when the payload cannot be read the
// runner cannot tell which event called it.
func (p Pair) sameContract(q Pair) bool {
	if p.Enforcing() != q.Enforcing() || p.Abstains() != q.Abstains() {
		return false
	}
	if p.Abstains() && !reflect.DeepEqual(p.Abstention(), q.Abstention()) {
		return false
	}
	return !p.Enforcing() || reflect.DeepEqual(p.Denial(""), q.Denial(""))
}

// timeoutMargin is the time the runner keeps inside the host's timeout.
func (p Pair) timeoutMargin() time.Duration {
	return min(maxTimeoutMargin, p.NativeTimeout/10)
}

// MaxTimeout is the longest policy timeout that fits inside the host's
// timeout with margin; 0 means unbounded.
func (p Pair) MaxTimeout() time.Duration {
	if p.NativeTimeout == 0 {
		return 0
	}
	return p.NativeTimeout - p.timeoutMargin()
}

// DefaultTimeout is the runner's timeout when policy sets none.
func (p Pair) DefaultTimeout() time.Duration {
	if p.NativeTimeout == 0 {
		return unboundedDefaultTimeout
	}
	return p.MaxTimeout()
}

// Outcome is what the runner writes and the exit code it returns.
type Outcome struct {
	Stdout []byte
	Stderr []byte
	Code   int
}

func jsonOutcome(value any) Outcome {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err) // maps of strings always marshal
	}
	return Outcome{Stdout: append(data, '\n')}
}
