package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/est7/skills-switch-tui/internal/client"
)

const (
	// maxPayloadBytes bounds the stdin the runner buffers. A host payload
	// is a JSON event, not a stream; a larger one fails the call.
	maxPayloadBytes = 16 << 20
	// childWaitDelay bounds the wait for a child that exited but left an
	// inherited pipe open (a daemon it started), so one stray process
	// cannot hold a hook call open.
	childWaitDelay = 500 * time.Millisecond
)

// RunOptions is one `hooks run` call.
type RunOptions struct {
	ResourcesRoot string
	Clients       client.Registry
	// Client is the --client the native command names.
	Client client.ID
	// Target is the native command's `<bundle>/<handler>`.
	Target string
	// Stdin is the host's JSON payload, read once.
	Stdin io.Reader
	// Environ is the process environment, as os.Environ returns it. The
	// runner reads the unattended markers from it and passes it to the
	// child unchanged.
	Environ []string
}

// Run is `skills-switch hooks run --client <id> <bundle>/<handler>` (spec
// §3.3). It evaluates policy.yaml, then either answers with the client's
// native abstention, or runs the handler's real argv in the bundle
// directory with the exact stdin bytes. A child that completes, whatever
// its exit code or output, has stdout, stderr, and exit code forwarded
// verbatim under every failMode; only an infrastructure failure (spawn
// error, timeout, signal crash, unreadable payload) is answered by
// failMode. An error return means the call itself is misconfigured, so no
// outcome exists.
func Run(ctx context.Context, options RunOptions) (Outcome, error) {
	bundleID, handlerID, err := parseTarget(options.Target)
	if err != nil {
		return Outcome{}, err
	}
	adapter, err := adapterOf(options.Clients, options.Client)
	if err != nil {
		return Outcome{}, err
	}
	bundle, err := LoadBundle(options.ResourcesRoot, bundleID)
	if err != nil {
		return Outcome{}, err
	}
	handler, ok := bundle.Handler(handlerID)
	if !ok {
		return Outcome{}, fmt.Errorf("hook bundle %s has no handler %q", bundleID, handlerID)
	}
	input, readErr := readPayload(options.Stdin)
	var payload payloadFacts
	if readErr == nil {
		// A payload that could not be read whole carries no cwd or event:
		// a truncated prefix must not pass for one that lacks them.
		payload = scanPayload(input)
	}
	binding, err := selectBinding(bundle, handler, options.Client, adapter, payload.event, readErr != nil)
	if err != nil {
		return Outcome{}, err
	}
	pair := binding.Pair()
	policy, policyErr := LoadPolicy(options.ResourcesRoot)
	verdict := Evaluate(policy, policyErr, Invocation{
		Bundle:            bundleID,
		Handler:           handler,
		Pair:              pair,
		Cwd:               payload.cwd,
		Unattended:        Unattended(options.Environ),
		PayloadUnreadable: readErr != nil,
	})
	if !verdict.Run {
		outcome := pair.Abstention()
		if verdict.Degraded {
			outcome.Stderr = []byte("skills-switch hooks run: " + options.Target + ": " + verdict.Reason + "\n")
		}
		return outcome, nil
	}
	subject := options.Target + " on " + string(options.Client) + " " + binding.Event
	if readErr != nil {
		return failure(verdict, pair, subject, readErr.Error()), nil
	}
	result, why, err := runChild(ctx, bundle.Dir, handler, input, options.Environ, verdict.Timeout)
	if err != nil {
		return Outcome{}, err
	}
	if why != "" {
		return failure(verdict, pair, subject, why), nil
	}
	return result, nil
}

// parseTarget splits `<bundle>/<handler>`.
func parseTarget(target string) (string, string, error) {
	bundle, handler, ok := strings.Cut(target, "/")
	if !ok || !idPattern.MatchString(bundle) || !idPattern.MatchString(handler) {
		return "", "", fmt.Errorf("hook target %q must be <bundle>/<handler>", target)
	}
	return bundle, handler, nil
}

func adapterOf(registry client.Registry, id client.ID) (client.UserHooksAdapter, error) {
	if err := registry.Require(id, client.CapabilityUserHooks); err != nil {
		return "", err
	}
	definition, _ := registry.Definition(id)
	return definition.UserHooksAdapter, nil
}

// readPayload reads stdin once, up to maxPayloadBytes.
func readPayload(stdin io.Reader) ([]byte, error) {
	if stdin == nil {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(stdin, maxPayloadBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read payload: %w", err)
	}
	if len(data) > maxPayloadBytes {
		return nil, fmt.Errorf("payload exceeds %d bytes", maxPayloadBytes)
	}
	return data, nil
}

// payloadFacts are the two fields of a host payload the runner reads.
type payloadFacts struct {
	// event is the payload's hook_event_name (Claude, Codex) or
	// hookEventName (agy); "" when absent, not a string, or contradictory.
	event string
	// cwd is the payload's canonical working directory; "" when absent,
	// not an absolute path string, or set more than once.
	cwd string
}

// scanPayload reads the top-level `cwd` and event name of a JSON object. It
// never looks at agy's workspacePaths: a payload without cwd, such as agy
// SessionStart, has no repo.
func scanPayload(data []byte) payloadFacts {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('{') {
		return payloadFacts{}
	}
	var cwds, events []json.RawMessage
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return payloadFacts{}
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return payloadFacts{}
		}
		switch key {
		case "cwd":
			cwds = append(cwds, value)
		case "hook_event_name", "hookEventName":
			events = append(events, value)
		}
	}
	var facts payloadFacts
	if text, ok := onlyString(events); ok {
		facts.event = text
	}
	if text, ok := onlyString(cwds); ok && filepath.IsAbs(text) {
		facts.cwd = canonical(text)
	}
	return facts
}

// onlyString returns the string every raw value agrees on; false when there
// is none, or one is not a non-empty string, or two differ.
func onlyString(values []json.RawMessage) (string, bool) {
	var agreed string
	for index, raw := range values {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil || text == "" || (index > 0 && text != agreed) {
			return "", false
		}
		agreed = text
	}
	return agreed, len(values) > 0
}

// selectBinding finds the pair this call answers for: the handler's only
// binding on the client's adapter, or, when it has several, the one the
// payload's event names. When the payload could not be read, the event is
// unknown, so it takes the strictest binding: one with no abstention, then
// one the host enforces, so a failure still answers with a denial where
// any of the handler's events would.
func selectBinding(bundle Bundle, handler Handler, clientID client.ID, adapter client.UserHooksAdapter, event string, unreadable bool) (Binding, error) {
	bindings := bundle.HandlerBindings(handler.ID, adapter)
	switch {
	case len(bindings) == 0:
		return Binding{}, fmt.Errorf("hook handler %s/%s declares no %s event for client %s", bundle.ID, handler.ID, adapter, clientID)
	case len(bindings) == 1:
		return bindings[0], nil
	case unreadable:
		return strictestBinding(bindings), nil
	}
	for _, binding := range bindings {
		if binding.Event == event {
			return binding, nil
		}
	}
	return Binding{}, fmt.Errorf("hook handler %s/%s runs on several %s events; the payload names %q, which is none of them", bundle.ID, handler.ID, adapter, event)
}

// strictestBinding returns the first binding, in sorted order, of the
// strictest kind: no native abstention, else enforcing, else any.
func strictestBinding(bindings []Binding) Binding {
	rank := func(binding Binding) int {
		pair := binding.Pair()
		switch {
		case !pair.Abstains():
			return 0
		case pair.Enforcing():
			return 1
		}
		return 2
	}
	strictest := bindings[0]
	for _, binding := range bindings[1:] {
		if rank(binding) < rank(strictest) {
			strictest = binding
		}
	}
	return strictest
}

// failure answers an infrastructure failure: failMode closed gives the
// pair's native denial, open its abstention with the reason on stderr so
// the failure stays visible. The pair guarantees closed is only requested
// where a denial exists (Effective.Check).
func failure(verdict Verdict, pair Pair, subject, why string) Outcome {
	message := "skills-switch hooks run: " + subject + ": " + why
	if verdict.FailMode == FailClosed {
		return pair.Denial(message + "; failMode closed denies the action")
	}
	outcome := pair.Abstention()
	outcome.Stderr = []byte(message + "; failMode open continues\n")
	return outcome
}

// runChild executes the handler. A completed child, whatever its exit
// code, returns its output; a spawn error, timeout, or signal death
// returns why instead. The error return is the parent context ending.
func runChild(parent context.Context, dir string, handler Handler, input []byte, environ []string, timeout time.Duration) (Outcome, string, error) {
	errTimeout := errors.New("timeout")
	ctx, cancel := context.WithTimeoutCause(parent, timeout, errTimeout)
	defer cancel()
	var timedOut atomic.Bool
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, handler.Argv[0], handler.Argv[1:]...)
	cmd.Dir = dir
	cmd.Env = environ
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = childWaitDelay
	cmd.Cancel = func() error {
		if errors.Is(context.Cause(ctx), errTimeout) {
			timedOut.Store(true)
		}
		return killProcessGroup(cmd)
	}
	inOwnProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return Outcome{}, "cannot start " + handler.Argv[0] + ": " + err.Error(), nil
	}
	waitErr := cmd.Wait()
	switch {
	case timedOut.Load():
		return Outcome{}, "timed out after " + timeout.String(), nil
	case parent.Err() != nil:
		return Outcome{}, "", parent.Err()
	case cmd.ProcessState == nil:
		return Outcome{}, "wait: " + waitErr.Error(), nil
	}
	code := cmd.ProcessState.ExitCode()
	if code < 0 {
		return Outcome{}, "killed by a signal (" + cmd.ProcessState.String() + ")", nil
	}
	var exit *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exit) && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return Outcome{}, "wait: " + waitErr.Error(), nil
	}
	return Outcome{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), Code: code}, "", nil
}
