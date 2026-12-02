package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/est7/skills-switch-tui/internal/client"
	"gopkg.in/yaml.v3"
)

// A hook bundle is a user-global SSOT directory under
// <resources>/hooks/.bundles/<id>/ (spec §3.2). Its bundle.yaml declares the
// handlers, each with the real argv the runner executes in the bundle
// directory, and names one native fragment per client hook adapter. A
// fragment is the client's own hook config shape holding the handlers'
// real commands; projections (S2, S3) rewrite each command into the stable
// runner command. The directory is dot-prefixed so the v0.20.0 project hook
// catalog (internal/userresource) skips it.

const (
	// BundleFile is each bundle's manifest.
	BundleFile = "bundle.yaml"
	// PolicyFile is the runtime policy the runner reads on every call.
	PolicyFile = "policy.yaml"
)

// BundlesRoot returns <resourcesRoot>/hooks/.bundles.
func BundlesRoot(resourcesRoot string) string {
	return filepath.Join(resourcesRoot, "hooks", ".bundles")
}

// PolicyPath returns <resourcesRoot>/hooks/.bundles/policy.yaml.
func PolicyPath(resourcesRoot string) string {
	return filepath.Join(BundlesRoot(resourcesRoot), PolicyFile)
}

// idPattern is the shape of bundle and handler IDs: a slug that cannot hold
// a path separator, a dot segment, or an upper-case alias.
var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// piEventPattern is the shape of a Pi callback's event label.
var piEventPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// Fallback is what a handler declares the runner does when it cannot
// evaluate policy: policy.yaml is unreadable or invalid, or the policy is
// repo-scoped and the payload carries no usable cwd.
type Fallback string

const (
	// FallbackRun runs the handler, failing closed on an enforcing pair.
	FallbackRun Fallback = "run"
	// FallbackSkip emits the native abstention without running it.
	FallbackSkip Fallback = "skip"
)

// Bundle is one validated bundle directory.
type Bundle struct {
	ID          string
	Description string
	// Dir is the canonical bundle directory, the cwd of every handler.
	Dir      string
	Handlers []Handler
	// Fragments maps each adapter the bundle supports to its fragment's
	// canonical path: a file for the JSON adapters and Pi, a directory for
	// agy.
	Fragments map[client.UserHooksAdapter]string
	// Bindings lists every (handler, adapter, event) the fragments and Pi
	// callbacks declare, sorted by handler, adapter, then event.
	Bindings []Binding
}

// Handler is one executable a bundle declares.
type Handler struct {
	ID string
	// Argv is the real command line the runner executes, with cwd = the
	// bundle directory. A relative program containing a separator resolves
	// against the bundle directory; a bare name resolves on PATH.
	Argv     []string
	Fallback Fallback
}

// NativeCommand is the command line a fragment writes for h: Argv joined
// with POSIX shell quoting where a word needs it.
func (h Handler) NativeCommand() string {
	words := make([]string, len(h.Argv))
	for index, word := range h.Argv {
		words[index] = shellQuote(word)
	}
	return strings.Join(words, " ")
}

// Binding is one native place a handler runs: an adapter's event.
type Binding struct {
	Handler string
	Adapter client.UserHooksAdapter
	Event   string
	// NativeTimeout is the agy handler timeout the projection keeps: the
	// fragment's own, or agy's default when it sets none. 0 elsewhere,
	// where the adapter fixes the timeout.
	NativeTimeout time.Duration
	// Async is a Claude or Codex entry the host runs in the background, so
	// it cannot block the action whatever the event.
	Async bool
	// Enforcing is a Pi callback's declaration that the extension blocks
	// on the runner's exit code. Other adapters fix enforcement per event.
	Enforcing bool
}

// Handler returns the handler with id.
func (b Bundle) Handler(id string) (Handler, bool) {
	for _, handler := range b.Handlers {
		if handler.ID == id {
			return handler, true
		}
	}
	return Handler{}, false
}

// Supports reports whether b declares a native fragment for adapter.
func (b Bundle) Supports(adapter client.UserHooksAdapter) bool {
	return b.Fragments[adapter] != ""
}

// HandlerBindings returns the bindings of handler on adapter.
func (b Bundle) HandlerBindings(handler string, adapter client.UserHooksAdapter) []Binding {
	var bindings []Binding
	for _, binding := range b.Bindings {
		if binding.Handler == handler && binding.Adapter == adapter {
			bindings = append(bindings, binding)
		}
	}
	return bindings
}

// LoadBundles loads every bundle under BundlesRoot, in ID order. A missing
// root is an empty catalog. Dot entries and policy.yaml are not bundles;
// any other entry must be a valid bundle, and one that is not fails the
// whole load, as the projection must never act on a partial catalog.
func LoadBundles(resourcesRoot string) ([]Bundle, error) {
	entries, err := os.ReadDir(BundlesRoot(resourcesRoot))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read hook bundles: %w", err)
	}
	var bundles []Bundle
	var problems []error
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || entry.Name() == PolicyFile {
			continue
		}
		bundle, err := LoadBundle(resourcesRoot, entry.Name())
		if err != nil {
			problems = append(problems, err)
			continue
		}
		bundles = append(bundles, bundle)
	}
	if err := errors.Join(problems...); err != nil {
		return nil, err
	}
	return bundles, nil
}

// LoadBundle loads and validates the bundle with id.
func LoadBundle(resourcesRoot, id string) (Bundle, error) {
	if !idPattern.MatchString(id) {
		return Bundle{}, fmt.Errorf("hook bundle id %q must match %s", id, idPattern)
	}
	dir, err := confined(canonical(BundlesRoot(resourcesRoot)), id)
	if err == nil {
		err = requireKind(dir, true)
	}
	if err != nil {
		return Bundle{}, fmt.Errorf("hook bundle %s: %w", id, err)
	}
	bundle, err := loadBundle(id, dir)
	if err != nil {
		return Bundle{}, fmt.Errorf("hook bundle %s: %w", id, err)
	}
	return bundle, nil
}

// bundleManifest is bundle.yaml.
type bundleManifest struct {
	ID          string                             `yaml:"id"`
	Description string                             `yaml:"description"`
	Handlers    []handlerManifest                  `yaml:"handlers"`
	Fragments   map[client.UserHooksAdapter]string `yaml:"fragments"`
	PiCallbacks []piCallbackManifest               `yaml:"piCallbacks"`
}

type handlerManifest struct {
	ID       string   `yaml:"id"`
	Argv     []string `yaml:"argv"`
	Fallback Fallback `yaml:"fallback"`
}

type piCallbackManifest struct {
	Handler   string `yaml:"handler"`
	Event     string `yaml:"event"`
	Enforcing bool   `yaml:"enforcing"`
}

func loadBundle(id, dir string) (Bundle, error) {
	manifest, err := decodeBundleManifest(dir)
	if err != nil {
		return Bundle{}, err
	}
	if manifest.ID != id {
		return Bundle{}, fmt.Errorf("%s id %q must equal the directory name %q", BundleFile, manifest.ID, id)
	}
	bundle := Bundle{ID: id, Description: manifest.Description, Dir: dir, Fragments: map[client.UserHooksAdapter]string{}}
	byCommand := map[string]string{}
	for _, declared := range manifest.Handlers {
		handler, err := validateHandler(declared, bundle.Handlers)
		if err != nil {
			return Bundle{}, err
		}
		command := handler.NativeCommand()
		if other, taken := byCommand[command]; taken {
			return Bundle{}, fmt.Errorf("handlers %s and %s have the same command %q, so a fragment cannot name one of them", other, handler.ID, command)
		}
		byCommand[command] = handler.ID
		bundle.Handlers = append(bundle.Handlers, handler)
	}
	if len(bundle.Handlers) == 0 {
		return Bundle{}, errors.New("declares no handlers")
	}
	bindings := map[bindingKey]Binding{}
	adapters := make([]client.UserHooksAdapter, 0, len(manifest.Fragments))
	for adapter := range manifest.Fragments {
		adapters = append(adapters, adapter)
	}
	sort.Slice(adapters, func(i, j int) bool { return adapters[i] < adapters[j] })
	for _, adapter := range adapters {
		path, err := confined(dir, manifest.Fragments[adapter])
		if err != nil {
			return Bundle{}, fmt.Errorf("fragments.%s: %w", adapter, err)
		}
		found, err := readFragment(adapter, path)
		if err != nil {
			return Bundle{}, fmt.Errorf("fragments.%s %s: %w", adapter, manifest.Fragments[adapter], err)
		}
		for _, command := range found {
			handlerID, ok := byCommand[command.command]
			if !ok {
				return Bundle{}, fmt.Errorf("fragments.%s %s: command %q is no declared handler's argv", adapter, command.event, command.command)
			}
			key := bindingKey{handlerID, adapter, command.event}
			if _, dup := bindings[key]; dup && adapter != client.UserHooksAgyPluginDir {
				// Claude and Codex get one managed group per handler and
				// event; a second row would be a conflict once projected.
				return Bundle{}, fmt.Errorf("fragments.%s %s: handler %s is listed twice", adapter, command.event, handlerID)
			}
			addBinding(bindings, Binding{Handler: handlerID, Adapter: adapter, Event: command.event, NativeTimeout: command.timeout, Async: command.async})
		}
		bundle.Fragments[adapter] = path
	}
	if err := addPiCallbacks(bindings, manifest.PiCallbacks, bundle); err != nil {
		return Bundle{}, err
	}
	bundle.Bindings = sortedBindings(bindings)
	for index, binding := range bundle.Bindings {
		handler, _ := bundle.Handler(binding.Handler)
		if handler.Fallback == FallbackSkip && !binding.Pair().Abstains() {
			return Bundle{}, fmt.Errorf("handler %s: fallback skip on %s %s has no native abstention", handler.ID, binding.Adapter, binding.Event)
		}
		if index == 0 {
			continue
		}
		previous := bundle.Bindings[index-1]
		if previous.Handler == binding.Handler && previous.Adapter == binding.Adapter && !previous.Pair().sameContract(binding.Pair()) {
			// When the payload cannot be read the runner cannot tell these
			// events apart, so it could answer one with the other's output.
			return Bundle{}, fmt.Errorf("handler %s runs on %s %s and %s, which answer in different native forms; declare a separate handler for each (they may share argv)", handler.ID, binding.Adapter, previous.Event, binding.Event)
		}
	}
	return bundle, nil
}

func decodeBundleManifest(dir string) (bundleManifest, error) {
	data, err := readConfinedFile(dir, BundleFile)
	if err != nil {
		return bundleManifest{}, fmt.Errorf("%s: %w", BundleFile, err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var manifest bundleManifest
	if err := decoder.Decode(&manifest); err != nil {
		return bundleManifest{}, fmt.Errorf("decode %s: %w", BundleFile, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return bundleManifest{}, fmt.Errorf("decode %s: multiple YAML documents", BundleFile)
	}
	return manifest, nil
}

func validateHandler(declared handlerManifest, earlier []Handler) (Handler, error) {
	if !idPattern.MatchString(declared.ID) {
		return Handler{}, fmt.Errorf("handler id %q must match %s", declared.ID, idPattern)
	}
	for _, handler := range earlier {
		if handler.ID == declared.ID {
			return Handler{}, fmt.Errorf("handler %s is declared twice", declared.ID)
		}
	}
	if len(declared.Argv) == 0 || declared.Argv[0] == "" {
		return Handler{}, fmt.Errorf("handler %s needs a non-empty argv", declared.ID)
	}
	switch declared.Fallback {
	case FallbackRun, FallbackSkip:
	default:
		return Handler{}, fmt.Errorf("handler %s fallback must be %q or %q, not %q", declared.ID, FallbackRun, FallbackSkip, declared.Fallback)
	}
	return Handler(declared), nil
}

type bindingKey struct {
	handler string
	adapter client.UserHooksAdapter
	event   string
}

// addBinding records one fragment occurrence. An agy handler listed twice
// for one event keeps the tighter native timeout, since either entry may be
// the one the client runs; Claude and Codex never list one twice.
func addBinding(bindings map[bindingKey]Binding, binding Binding) {
	key := bindingKey{binding.Handler, binding.Adapter, binding.Event}
	if existing, ok := bindings[key]; ok && existing.NativeTimeout < binding.NativeTimeout {
		binding.NativeTimeout = existing.NativeTimeout
	}
	bindings[key] = binding
}

func addPiCallbacks(bindings map[bindingKey]Binding, callbacks []piCallbackManifest, bundle Bundle) error {
	if len(callbacks) > 0 && bundle.Fragments[client.UserHooksPiExtension] == "" {
		return fmt.Errorf("piCallbacks need a %s fragment", client.UserHooksPiExtension)
	}
	for index, callback := range callbacks {
		if _, ok := bundle.Handler(callback.Handler); !ok {
			return fmt.Errorf("piCallbacks[%d]: unknown handler %q", index, callback.Handler)
		}
		if !piEventPattern.MatchString(callback.Event) {
			return fmt.Errorf("piCallbacks[%d]: event %q must match %s", index, callback.Event, piEventPattern)
		}
		key := bindingKey{callback.Handler, client.UserHooksPiExtension, callback.Event}
		if _, dup := bindings[key]; dup {
			return fmt.Errorf("piCallbacks[%d]: %s/%s is declared twice", index, callback.Handler, callback.Event)
		}
		bindings[key] = Binding{Handler: callback.Handler, Adapter: client.UserHooksPiExtension, Event: callback.Event, Enforcing: callback.Enforcing}
	}
	return nil
}

func sortedBindings(bindings map[bindingKey]Binding) []Binding {
	sorted := make([]Binding, 0, len(bindings))
	for _, binding := range bindings {
		sorted = append(sorted, binding)
	}
	sort.Slice(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.Handler != b.Handler {
			return a.Handler < b.Handler
		}
		if a.Adapter != b.Adapter {
			return a.Adapter < b.Adapter
		}
		return a.Event < b.Event
	})
	return sorted
}

// confined resolves a path declared relative to dir and proves it stays
// inside dir after symlinks resolve. dir must be canonical.
func confined(dir, rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %q must be relative to the bundle directory", rel)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	if resolved == dir || !within(resolved, dir) {
		return "", fmt.Errorf("path %q leaves the bundle directory", rel)
	}
	return resolved, nil
}

// requireKind checks path is a directory, or a regular file when dir is
// false.
func requireKind(path string, dir bool) error {
	info, err := os.Stat(path)
	switch {
	case err != nil:
		return err
	case dir && !info.IsDir():
		return errors.New("must be a directory")
	case !dir && !info.Mode().IsRegular():
		return errors.New("must be a regular file")
	}
	return nil
}

// fragmentCommand is one command a fragment declares on an event.
type fragmentCommand struct {
	event   string
	command string
	timeout time.Duration
	async   bool
}

// readFragment reads one adapter's native fragment and returns its
// commands. Each adapter keeps its client's own shape; the runner command
// replaces only the command string, so every other field must already be
// what the projection writes.
func readFragment(adapter client.UserHooksAdapter, path string) ([]fragmentCommand, error) {
	switch adapter {
	case client.UserHooksClaudeJSON:
		return readClaudeFragment(path)
	case client.UserHooksCodexJSON:
		return readCodexFragment(path)
	case client.UserHooksAgyPluginDir:
		return readAgyFragment(path)
	case client.UserHooksPiExtension:
		return nil, readPiFragment(path)
	default:
		return nil, fmt.Errorf("unknown hook adapter %q", adapter)
	}
}

// readClaudeFragment reads {"hooks": {Event: [{matcher?, hooks: [handler]}]}}.
// Only command handlers can be rewritten to the runner, and the native
// timeout is left to Claude's default, so a fragment may not set one.
func readClaudeFragment(path string) ([]fragmentCommand, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file struct {
		Hooks map[string][]json.RawMessage `json:"hooks"`
	}
	if err := decodeStrictJSON(data, &file); err != nil {
		return nil, err
	}
	var commands []fragmentCommand
	for _, event := range sortedKeys(file.Hooks) {
		if _, known := claudeEvents[event]; !known {
			return nil, fmt.Errorf("unknown Claude Code event %q", event)
		}
		for groupIndex, rawGroup := range file.Hooks[event] {
			var group struct {
				Matcher *string                      `json:"matcher"`
				Hooks   []map[string]json.RawMessage `json:"hooks"`
			}
			if isJSONNull(rawGroup) {
				return nil, fmt.Errorf("%s[%d]: a matcher group must be an object", event, groupIndex)
			}
			if err := decodeStrictJSON(rawGroup, &group); err != nil {
				return nil, fmt.Errorf("%s[%d]: %w", event, groupIndex, err)
			}
			if group.Hooks == nil {
				return nil, fmt.Errorf("%s[%d]: a matcher group needs a hooks list", event, groupIndex)
			}
			for handlerIndex, fields := range group.Hooks {
				where := fmt.Sprintf("%s[%d].hooks[%d]", event, groupIndex, handlerIndex)
				if fields == nil {
					return nil, fmt.Errorf("%s: a handler must be an object", where)
				}
				var kind, command string
				if err := errors.Join(requiredField(fields, "type", &kind), requiredField(fields, "command", &command)); err != nil {
					return nil, fmt.Errorf("%s: %w", where, err)
				}
				if kind != string(TypeCommand) {
					return nil, fmt.Errorf("%s: type %q is not a command hook", where, kind)
				}
				if _, set := fields["timeout"]; set {
					return nil, fmt.Errorf("%s: timeout is fixed by skills-switch; set it in %s", where, PolicyFile)
				}
				if err := claudeShellForm(fields); err != nil {
					return nil, fmt.Errorf("%s: %w", where, err)
				}
				var async, asyncRewake bool
				if err := errors.Join(defaultedField(fields, "async", &async), defaultedField(fields, "asyncRewake", &asyncRewake)); err != nil {
					return nil, fmt.Errorf("%s: %w", where, err)
				}
				commands = append(commands, fragmentCommand{event: event, command: command, async: async || asyncRewake})
			}
		}
	}
	return commands, nil
}

// claudeShellForm rejects the Claude handler fields that stop the command
// string from running through a POSIX shell: exec-form args, which spawn
// command as the executable itself, and a PowerShell interpreter. The
// runner command the projection writes is a POSIX-quoted shell line.
func claudeShellForm(fields map[string]json.RawMessage) error {
	if _, set := fields["args"]; set {
		return errors.New("exec-form args would run the runner command as one executable; use shell form")
	}
	var shell string
	if err := defaultedField(fields, "shell", &shell); err != nil {
		return err
	}
	if shell != "" && shell != "bash" {
		return fmt.Errorf("shell %q cannot run the POSIX-quoted runner command; use bash", shell)
	}
	return nil
}

// decodeStrictJSON decodes exactly one JSON value with no unknown fields
// and nothing after it.
func decodeStrictJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after the JSON value")
	}
	return nil
}

// readCodexFragment reads a Codex hooks.json with Codex's own decoder. The
// projection fixes each native timeout, so a fragment may not set one.
func readCodexFragment(path string) ([]fragmentCommand, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	events, unknown, err := decodeCodexHooksFile(data)
	if err != nil {
		return nil, err
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("unknown Codex events %s", strings.Join(unknown, ", "))
	}
	var commands []fragmentCommand
	for _, event := range sortedKeys(events) {
		for groupIndex, group := range events[event] {
			for handlerIndex, handler := range group.Hooks {
				where := fmt.Sprintf("%s[%d].hooks[%d]", event, groupIndex, handlerIndex)
				if handler.Type != string(TypeCommand) {
					return nil, fmt.Errorf("%s: type %q is not a command hook", where, handler.Type)
				}
				if handler.Timeout != nil {
					return nil, fmt.Errorf("%s: timeout is fixed by skills-switch; set it in %s", where, PolicyFile)
				}
				if handler.codex.commandWindows != nil {
					// The projection rewrites only command, so a Windows
					// command would run the handler without the runner.
					return nil, fmt.Errorf("%s: commandWindows would bypass the runner", where)
				}
				commands = append(commands, fragmentCommand{event: event, command: handler.Command, async: handler.codex.async})
			}
		}
	}
	return commands, nil
}

// readAgyFragment reads an agy plugin directory: plugin.json and a
// hooks.json of named hooks, the layout agy loads from a plugin root. agy
// keeps each handler's timeout, so it bounds the runner.
func readAgyFragment(dir string) ([]fragmentCommand, error) {
	if err := requireKind(dir, true); err != nil {
		return nil, err
	}
	var manifest map[string]json.RawMessage
	data, err := readConfinedFile(dir, "plugin.json")
	if err == nil {
		err = json.Unmarshal(data, &manifest)
	}
	if err == nil && manifest == nil {
		err = errors.New("must be an object")
	}
	if err != nil {
		return nil, fmt.Errorf("plugin.json: %w", err)
	}
	data, err = readConfinedFile(dir, "hooks.json")
	if err != nil {
		return nil, fmt.Errorf("hooks.json: %w", err)
	}
	file, unknown, err := decodeAgyHookFile(data)
	if err != nil {
		return nil, fmt.Errorf("hooks.json: %w", err)
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("hooks.json: unknown agy events %s", strings.Join(unknown, ", "))
	}
	var commands []fragmentCommand
	for _, name := range file.names {
		events := file.events[name]
		for _, event := range sortedKeys(events) {
			for _, group := range events[event] {
				for _, handler := range group.Hooks {
					timeout := agyDefaultTimeout
					if handler.Timeout != nil {
						if *handler.Timeout <= 0 || *handler.Timeout > math.MaxInt32 {
							return nil, fmt.Errorf("hooks.json: %s.%s timeout must be a positive number of seconds", name, event)
						}
						timeout = time.Duration(*handler.Timeout) * time.Second
					}
					commands = append(commands, fragmentCommand{event: event, command: handler.Command, timeout: timeout})
				}
			}
		}
	}
	return commands, nil
}

// readConfinedFile reads the regular file name inside dir, which a symlink
// may not lead out of.
func readConfinedFile(dir, name string) ([]byte, error) {
	path, err := confined(dir, name)
	if err == nil {
		err = requireKind(path, false)
	}
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// readPiFragment checks the Pi entry: a regular TypeScript file. Pi loads
// it in process, so its callbacks are declared in bundle.yaml instead.
func readPiFragment(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || filepath.Ext(path) != ".ts" {
		return errors.New("must be a .ts file")
	}
	return nil
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// shellQuote quotes word for a POSIX shell only when it holds a character
// the shell would treat specially.
func shellQuote(word string) string {
	if word != "" && strings.Trim(word, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-") == "" {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
