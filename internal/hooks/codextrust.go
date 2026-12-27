package hooks

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/est7/skills-switch-tui/internal/client"
)

// Codex 0.180.0 approves a hook by hashing a normalized declaration
// (codex-rs rust-v0.180.0 hooks/src/engine/discovery.rs hook_hash,
// config/src/fingerprint.rs version_for_toml): sha256 over the sorted,
// compact serde_json form of {event_name, matcher?, hooks: [handler]}. A
// plugin hook also pins its plugin's contents, either in
// trusted_content_hash or in a legacy baseline file under .hook-trust
// (engine/plugin_trust.rs, engine/plugin_fingerprint.rs). Everything here
// only reads; Codex itself writes missing baselines, the audit never does.

// codexEvent is what Codex's discovery does per event: the [hooks.state]
// key label, whether a group's matcher counts (matcher_pattern_for_event),
// whether timeouts follow SessionEnd's 1..3 s rule, whether
// additionalContextLimit applies, and whether the event has nothing to
// block, so that Codex skips a hook of it with onFailure "block".
type codexEvent struct {
	label      string
	matches    bool
	short      bool
	context    bool
	unblocking bool
}

// codexEvents are the event names Codex loads (HookEventsToml in pinned
// protocol/src/hooks.rs). Codex ignores any other key.
var codexEvents = map[string]codexEvent{
	"PreModelRequest":   {label: "pre_model_request", unblocking: true},
	"PostModelRequest":  {label: "post_model_request", unblocking: true},
	"PreToolUse":        {label: "pre_tool_use", matches: true, context: true},
	"PermissionRequest": {label: "permission_request", matches: true},
	"PostToolUse":       {label: "post_tool_use", matches: true, context: true},
	"PreCompact":        {label: "pre_compact", matches: true},
	"PostCompact":       {label: "post_compact", matches: true},
	"SessionStart":      {label: "session_start", matches: true, context: true},
	"SessionEnd":        {label: "session_end", matches: true, short: true, unblocking: true},
	"UserPromptSubmit":  {label: "user_prompt_submit", context: true},
	"SubagentStart":     {label: "subagent_start", matches: true, context: true},
	"SubagentStop":      {label: "subagent_stop", matches: true},
	"Stop":              {label: "stop"},
	"Interrupt":         {label: "interrupt", short: true},
}

const (
	// codexDefaultContextLimit is DEFAULT_HOOK_OUTPUT_TOKEN_LIMIT: a limit
	// equal to it is left out of the hashed declaration.
	codexDefaultContextLimit = 2500
	// codexMCPContextLimit is MAX_MCP_HOOK_CONTEXT_TOKENS, which an MCP hook
	// gets for a limit of 0 or above it.
	codexMCPContextLimit = 10_000
)

// timeout is normalize_command_hook: SessionEnd and Interrupt default to
// 1 s and clamp to 1..3 s; every other event defaults to 600 s, at least 1.
func (e codexEvent) timeout(declared *uint64) uint64 {
	switch {
	case e.short && declared == nil:
		return 1
	case e.short:
		return min(max(*declared, 1), 3)
	case declared == nil:
		return 600
	default:
		return max(*declared, 1)
	}
}

// contextLimit is normalize_additional_context_limit without the default,
// which Codex does not hash: nil on an event that adds no context.
func (e codexEvent) contextLimit(kind HandlerType, declared *uint64) *uint64 {
	if !e.context || declared == nil {
		return nil
	}
	limit := *declared
	if kind == TypeMCPTool && (limit < 1 || limit > codexMCPContextLimit) {
		limit = codexMCPContextLimit
	}
	if limit == codexDefaultContextLimit {
		return nil
	}
	return &limit
}

// codexHandler holds the handler fields Codex hashes and that the shared
// hookHandler does not carry.
type codexHandler struct {
	commandWindows         *string
	timeout                *uint64
	async                  bool
	statusMessage          *string
	onFailure              *string
	includeWorkspaceRoots  bool
	additionalContextLimit *uint64
	input                  map[string]any
}

// The values of onFailure (HookFailurePolicy).
const (
	codexFailureContinue = "continue"
	codexFailureBlock    = "block"
)

// codexDeclaration returns the trusted_hash Codex computes for a handler
// decodeCodexHandler decoded, of event in a group with matcher. It returns
// an error for a handler Codex skips at load and never lists or runs: an
// empty command, an MCP tool on SessionEnd or without a server and tool,
// onFailure "block" where Codex cannot block, and prompt and agent hooks.
// Whether the matcher compiles is codexMatcherVerdict's call.
func codexDeclaration(event string, matcher *string, handler hookHandler) (string, error) {
	spec := codexEvents[event]
	if !spec.matches {
		matcher = nil
	}
	fields := handler.codex
	var normalized map[string]any
	command := handler.Command
	if fields.onFailure != nil && *fields.onFailure == codexFailureBlock && (spec.unblocking || fields.async) {
		return "", errors.New(`onFailure "block" needs a synchronous hook of an event that can block`)
	}
	switch HandlerType(handler.Type) {
	case TypeCommand:
		if runtime.GOOS == "windows" && fields.commandWindows != nil {
			command = *fields.commandWindows
		}
		if strings.TrimSpace(command) == "" {
			return "", errors.New("its command is empty")
		}
		normalized = map[string]any{"type": "command", "command": command, "timeout": spec.timeout(fields.timeout), "async": fields.async}
	case TypeMCPTool:
		if event == "SessionEnd" {
			return "", errors.New("SessionEnd does not run MCP tool hooks")
		}
		if strings.TrimSpace(handler.Server) == "" || strings.TrimSpace(handler.Tool) == "" {
			return "", errors.New("its server and tool must not be empty")
		}
		input := fields.input
		if input == nil {
			input = map[string]any{}
		}
		normalized = map[string]any{"type": "mcp_tool", "server": handler.Server, "tool": handler.Tool, "input": input, "timeout": spec.timeout(fields.timeout)}
	default:
		return "", fmt.Errorf("%s hooks are not supported yet", handler.Type)
	}
	if fields.statusMessage != nil {
		normalized["statusMessage"] = *fields.statusMessage
	}
	if fields.onFailure != nil {
		normalized["onFailure"] = *fields.onFailure
	}
	if fields.includeWorkspaceRoots {
		normalized["includeWorkspaceRoots"] = true
	}
	if limit := spec.contextLimit(HandlerType(handler.Type), fields.additionalContextLimit); limit != nil {
		normalized["additionalContextLimit"] = *limit
	}
	identity := map[string]any{"event_name": spec.label, "hooks": []any{normalized}}
	if matcher != nil {
		identity["matcher"] = *matcher
	}
	var buffer bytes.Buffer
	writeCodexJSON(&buffer, identity)
	sum := sha256.Sum256(buffer.Bytes())
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// codexNumber is a number in an MCP hook's input, as the text Codex's
// serde_json keeps for it. Codex builds serde_json with arbitrary_precision,
// so a number survives the TOML round trip of hook_hash as the table
// {"$serde_json::private::Number": "<text>"}, and that table is hashed.
type codexNumber string

// writeCodexJSON writes v as serde_json::to_vec does after
// sort_all_objects: compact, object keys in byte order, strings escaped
// only where JSON requires it. encoding/json differs (it escapes U+2028 and
// U+2029), so the hash input is written by hand.
func writeCodexJSON(buffer *bytes.Buffer, value any) {
	switch value := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		buffer.WriteByte('{')
		for index, key := range keys {
			if index > 0 {
				buffer.WriteByte(',')
			}
			writeCodexString(buffer, key)
			buffer.WriteByte(':')
			writeCodexJSON(buffer, value[key])
		}
		buffer.WriteByte('}')
	case []any:
		buffer.WriteByte('[')
		for index, element := range value {
			if index > 0 {
				buffer.WriteByte(',')
			}
			writeCodexJSON(buffer, element)
		}
		buffer.WriteByte(']')
	case string:
		writeCodexString(buffer, value)
	case bool:
		buffer.WriteString(strconv.FormatBool(value))
	case uint64:
		buffer.WriteString(strconv.FormatUint(value, 10))
	case codexNumber:
		buffer.WriteString(`{"$serde_json::private::Number":`)
		writeCodexString(buffer, string(value))
		buffer.WriteByte('}')
	default:
		panic(fmt.Sprintf("writeCodexJSON: unsupported %T", value))
	}
}

// writeCodexString escapes as serde_json does: quote, backslash, and
// control characters, using the short forms where JSON has them.
func writeCodexString(buffer *bytes.Buffer, value string) {
	const digits = "0123456789abcdef"
	buffer.WriteByte('"')
	for index := 0; index < len(value); index++ {
		switch c := value[index]; c {
		case '"':
			buffer.WriteString(`\"`)
		case '\\':
			buffer.WriteString(`\\`)
		case '\b':
			buffer.WriteString(`\b`)
		case '\t':
			buffer.WriteString(`\t`)
		case '\n':
			buffer.WriteString(`\n`)
		case '\f':
			buffer.WriteString(`\f`)
		case '\r':
			buffer.WriteString(`\r`)
		default:
			if c < 0x20 {
				buffer.WriteString(`\u00`)
				buffer.WriteByte(digits[c>>4])
				buffer.WriteByte(digits[c&0xf])
			} else {
				buffer.WriteByte(c)
			}
		}
	}
	buffer.WriteByte('"')
}

// codexMCPInput decodes an MCP hook's input as Codex's
// deserialize_mcp_tool_input does: an object holding nothing TOML cannot
// represent, which rules out null anywhere and integers above int64 that
// still fit uint64. Numbers come back rendered as Codex hashes them.
func codexMCPInput(raw json.RawMessage) (map[string]any, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var input map[string]any
	if err := decoder.Decode(&input); err != nil || input == nil {
		return nil, false
	}
	converted, ok := codexTOMLValue(input)
	if !ok {
		return nil, false
	}
	return converted.(map[string]any), true
}

func codexTOMLValue(value any) (any, bool) {
	switch value := value.(type) {
	case nil:
		return nil, false
	case json.Number:
		number, ok := codexTOMLNumber(value.String())
		return number, ok
	case []any:
		converted := make([]any, len(value))
		for index, element := range value {
			var ok bool
			if converted[index], ok = codexTOMLValue(element); !ok {
				return nil, false
			}
		}
		return converted, true
	case map[string]any:
		converted := make(map[string]any, len(value))
		for key, element := range value {
			var ok bool
			if converted[key], ok = codexTOMLValue(element); !ok {
				return nil, false
			}
		}
		return converted, true
	default:
		return value, true
	}
}

// codexTOMLNumber is the text Codex's serde_json (1.0.157 with
// arbitrary_precision) keeps for a JSON number literal, or false when
// deserialize_mcp_tool_input rejects it: an integer that fits u64 but not
// i64. Any other literal is kept as scanned, -0 included, with its exponent
// marker lowercased and a + added when it has no sign.
func codexTOMLNumber(literal string) (codexNumber, bool) {
	if !strings.ContainsAny(literal, ".eE") {
		value, err := strconv.ParseUint(literal, 10, 64)
		return codexNumber(literal), err != nil || value <= math.MaxInt64
	}
	mantissa, exponent, scientific := strings.Cut(strings.ReplaceAll(literal, "E", "e"), "e")
	if !scientific {
		return codexNumber(mantissa), true
	}
	if !strings.HasPrefix(exponent, "-") && !strings.HasPrefix(exponent, "+") {
		exponent = "+" + exponent
	}
	return codexNumber(mantissa + "e" + exponent), true
}

// rustFloat formats a finite float as serde_json's float formatter does for
// a TOML float in an inline hook's MCP input: the shortest round-tripping
// digits, written as an integer with ".0", a plain decimal, or
// d.ddde±exp outside 1e-5..1e16.
func rustFloat(value float64) string {
	sign := ""
	if math.Signbit(value) {
		sign = "-"
	}
	if value == 0 {
		return sign + "0.0"
	}
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(math.Abs(value), 'e', -1, 64), "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	power, _ := strconv.Atoi(exponent)
	length := len(digits)
	kk := power + 1
	k := kk - length
	switch {
	case k >= 0 && kk <= 16:
		return sign + digits + strings.Repeat("0", k) + ".0"
	case kk > 0 && kk <= 16:
		return sign + digits[:kk] + "." + digits[kk:]
	case kk > -5 && kk <= 0:
		return sign + "0." + strings.Repeat("0", -kk) + digits
	}
	scientific := digits
	if length > 1 {
		scientific = digits[:1] + "." + digits[1:]
	}
	if power >= 0 {
		return sign + scientific + "e+" + strconv.Itoa(power)
	}
	return sign + scientific + "e" + strconv.Itoa(power)
}

// codexCleanupHooks are pinned Codex plugin/src/bundled_hooks.rs
// ALLOWLISTED_BUNDLED_HOOKS with an MCP server target: unmatched Stop,
// Interrupt, and SubagentStop hooks Codex always runs as trusted and leaves
// out of hooks/list. The App-target entry needs the session's connector
// catalog, which discovery passes as None, so it never matches here.
var codexCleanupHooks = []struct{ plugin, server string }{
	{"browser@openai-bundled", "node_repl"},
	{"chrome@openai-bundled", "node_repl"},
	{"chrome-dev@openai-bundled", "node_repl"},
	{"chrome-internal@openai-bundled", "node_repl"},
	{"computer-use@openai-bundled", "node_repl"},
	{"unified-computer-use@openai-bundled", "cua_repl"},
}

// codexBuiltinHook reports whether Codex treats a plugin's handler as a
// built-in: an allowlisted cleanup hook, or the bundled dream-memory
// SessionStart hook (bundled_hook_app_connector_id). matcher is the group's
// matcher as declared.
func codexBuiltinHook(pluginID, event string, matcher *string, handler hookHandler) bool {
	if HandlerType(handler.Type) != TypeMCPTool {
		return false
	}
	emptyInput := len(handler.codex.input) == 0
	if pluginID == "codex-dream-memory@openai-bundled" && event == "SessionStart" && matcher != nil && *matcher == "^(startup|compact)$" &&
		handler.Server == "codex_apps" && handler.Tool == "codex_dream_memory.get_mec" && emptyInput {
		return true
	}
	if matcher != nil || (event != "Stop" && event != "Interrupt" && event != "SubagentStop") {
		return false
	}
	for _, hook := range codexCleanupHooks {
		if hook.plugin == pluginID && hook.server == handler.Server && handler.Tool == "turn_ended" {
			return true
		}
	}
	return false
}

// errCodexUnsupportedEntry marks a plugin Codex refuses to fingerprint
// because of what it holds, as opposed to a file it could not read.
var errCodexUnsupportedEntry = errors.New("unsupported plugin entry")

// codexPluginContentHash fingerprints an installed plugin as pinned Codex
// engine/plugin_fingerprint.rs plugin_content_hash does: every entry in
// name order, depth first, as its length-prefixed relative path and either
// "directory" or "file" with its length and bytes, skipping Python caches,
// virtual environments, and egg-info. Any other entry type, a symlink
// included, makes the plugin unhashable, and Codex then runs none of its
// hooks.
func codexPluginContentHash(root string) (string, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: plugin root is not a directory", errCodexUnsupportedEntry)
	}
	digest := sha256.New()
	digest.Write([]byte("codex-plugin-bundle-v1"))
	pending := []string{root}
	for len(pending) > 0 {
		path := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		relative := strings.TrimPrefix(strings.TrimPrefix(path, root), string(filepath.Separator))
		if relative != "" && codexFingerprintSkips(filepath.Base(relative)) {
			continue
		}
		writeLengthPrefixed(digest, relative)
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		switch {
		case info.IsDir():
			digest.Write([]byte("directory"))
			entries, err := os.ReadDir(path)
			if err != nil {
				return "", err
			}
			for index := len(entries) - 1; index >= 0; index-- {
				pending = append(pending, filepath.Join(path, entries[index].Name()))
			}
		case info.Mode().IsRegular():
			digest.Write([]byte("file"))
			length := uint64(info.Size())
			_ = binary.Write(digest, binary.LittleEndian, length)
			if err := hashFile(digest, path, length); err != nil {
				return "", err
			}
		default:
			return "", fmt.Errorf("%w type: %s", errCodexUnsupportedEntry, path)
		}
	}
	return "sha256:" + hex.EncodeToString(digest.Sum(nil)), nil
}

func codexFingerprintSkips(name string) bool {
	return name == "__pycache__" || name == ".venv" || strings.HasSuffix(name, ".pyc") || strings.HasSuffix(name, ".egg-info")
}

// hashFile adds a file's bytes, failing when it no longer holds the length
// observed, as Codex does.
func hashFile(digest hash.Hash, path string, length uint64) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	read, err := io.Copy(digest, io.LimitReader(file, int64(length)+1))
	if err != nil {
		return err
	}
	if uint64(read) != length {
		return errors.New("plugin file changed while fingerprinting")
	}
	return nil
}

func writeLengthPrefixed(digest hash.Hash, part string) {
	_ = binary.Write(digest, binary.LittleEndian, uint64(len(part)))
	digest.Write([]byte(part))
}

// codexLegacyTrustPath is pinned Codex engine/plugin_trust.rs
// legacy_trust_path: the baseline file for a plugin's legacy approvals,
// named by the hash of the length-prefixed user config path and plugin ID,
// in .hook-trust beside the user config.
func codexLegacyTrustPath(userConfig, pluginID string) string {
	digest := sha256.New()
	writeLengthPrefixed(digest, userConfig)
	writeLengthPrefixed(digest, pluginID)
	return filepath.Join(filepath.Dir(userConfig), ".hook-trust", hex.EncodeToString(digest.Sum(nil)))
}

// codexStateKeySource splits a [hooks.state] key into the source it names
// (a hooks.json or config.toml path, or <plugin>:<relative path>) and
// reports whether the rest is <event label>:<group>:<handler>.
func codexStateKeySource(key string) (string, bool) {
	parts := strings.Split(key, ":")
	if len(parts) < 4 {
		return "", false
	}
	tail := parts[len(parts)-3:]
	known := false
	for _, event := range codexEvents {
		known = known || event.label == tail[0]
	}
	for _, index := range tail[1:] {
		if _, err := strconv.ParseUint(index, 10, 64); err != nil {
			return "", false
		}
	}
	return strings.Join(parts[:len(parts)-3], ":"), known
}

// codexPlugin is the installed plugin a hook came from: its ID, its root,
// and, once a hook needs it, the content hash Codex compares against the
// hook's approval.
type codexPlugin struct {
	id         string
	root       string
	hashed     bool
	content    string
	contentErr error
}

// codexPluginContent hashes the plugin's contents the first time a hook of
// it needs them, as Codex's listing does, and reports a plugin it cannot
// hash: Codex then skips every hook of it but built-in ones. A plugin
// holding an entry Codex does not fingerprint (a symlink) is a diagnostic;
// a file the audit could not read is also a source error, since the audit
// could not tell what Codex sees.
func (a *audit) codexPluginContent(clientID client.ID, plugin *codexPlugin) error {
	if !plugin.hashed {
		plugin.hashed = true
		plugin.content, plugin.contentErr = codexPluginContentHash(plugin.root)
		if plugin.contentErr != nil {
			a.diagnose(clientID, "plugin-unhashable", plugin.root, fmt.Sprintf("Codex skips plugin %s's hooks, built-in ones aside: it cannot hash the plugin's contents: %v", plugin.id, plugin.contentErr))
			if !errors.Is(plugin.contentErr, errCodexUnsupportedEntry) {
				a.source(clientID, "plugin-content", plugin.root, SourceError, plugin.contentErr)
			}
		}
	}
	return plugin.contentErr
}

// codexTrustInput is what deciding a Codex item's trust needs beyond its
// key: the hash of its normalized declaration, and for plugin hooks the
// plugin and whether Codex runs it as a built-in.
type codexTrustInput struct {
	declaration string
	plugin      *codexPlugin
	builtin     bool
	// unsureMatcher is set when the audit cannot tell whether Codex
	// compiles the group's matcher, and so whether it loads the hook.
	unsureMatcher bool
}

// codexScan records, while Codex sources are read, every [hooks.state] key
// a declared handler occupies and which key sources were examined cleanly,
// so stale keys are told from keys of sources the audit could not read.
type codexScan struct {
	declared map[string]bool
	// files maps a hooks.json or config.toml key source to whether it was
	// read or found absent (true) or failed (false).
	files map[string]bool
	// plugins maps a configured plugin ID to whether all its hook sources
	// were read cleanly.
	plugins map[string]bool
}

func newCodexScan() *codexScan {
	return &codexScan{declared: map[string]bool{}, files: map[string]bool{}, plugins: map[string]bool{}}
}

func (s *codexScan) examined(keySource string, state SourceState) {
	s.files[keySource] = state == SourceRead || state == SourceAbsent
}

// codexBaseline is a plugin's legacy .hook-trust baseline as read.
type codexBaseline struct {
	path  string
	hash  string
	state SourceState
}

// codexTrustResolver decides each Codex item's trust as pinned Codex
// discovery.rs append_matcher_groups does in listing mode, against the
// user config's [hooks.state].
type codexTrustResolver struct {
	audit     *audit
	clientID  client.ID
	user      codexConfig
	baselines map[string]codexBaseline
}

// resolve sets the item's trust status and applies its [hooks.state]
// enabled override. Without readable approvals the trust is unknown; an
// absent user config approves nothing.
func (r *codexTrustResolver) resolve(item *Item) {
	input := item.codex
	if !r.user.read && !r.user.absent {
		item.Trust.Status = TrustUnknown
		item.markUnknown()
		return
	}
	if input.unsureMatcher {
		// Codex may not load the hook at all, so neither its trust nor
		// its state can be told.
		item.Trust.Status = TrustUnknown
		item.markUnknown()
		r.applyEnabled(item)
		return
	}
	if input.builtin {
		// Codex runs allowlisted bundled hooks as trusted whatever
		// [hooks.state] says (hook_enabled, hook_trust_status).
		item.Trust.Status = TrustTrusted
		return
	}
	state, approved := r.user.state[item.Trust.Key]
	r.applyEnabled(item)
	switch {
	case !approved || state.TrustedHash == nil:
		item.Trust.Status = TrustUntrusted
	case *state.TrustedHash != input.declaration:
		item.Trust.Status = TrustModified
	case input.plugin == nil:
		item.Trust.Status = TrustTrusted
	case state.TrustedContentHash != nil:
		item.Trust.Status = codexMatch(*state.TrustedContentHash == input.plugin.content)
	default:
		r.resolveLegacy(item, input.plugin)
	}
}

// applyEnabled applies the item's [hooks.state] enabled = false override.
func (r *codexTrustResolver) applyEnabled(item *Item) {
	if state := r.user.state[item.Trust.Key]; state.Enabled != nil && !*state.Enabled {
		item.disable(Cause{Setting: fmt.Sprintf("hooks.state.%q.enabled", item.Trust.Key), Value: "false", Path: r.user.path})
	}
}

func codexMatch(same bool) TrustStatus {
	if same {
		return TrustTrusted
	}
	return TrustModified
}

// resolveLegacy decides a plugin hook approved before Codex pinned plugin
// contents in trusted_content_hash: its contents must equal the plugin's
// .hook-trust baseline. Codex writes a missing baseline from the current
// contents and then trusts the hook; the audit never writes it, so that
// approval is unknown until Codex has run.
func (r *codexTrustResolver) resolveLegacy(item *Item, plugin *codexPlugin) {
	baseline := r.baseline(plugin.id)
	switch baseline.state {
	case SourceRead:
		item.Trust.Status = codexMatch(baseline.hash == plugin.content)
	case SourceAbsent:
		item.Trust.Status = TrustUnknown
		r.audit.diagnose(r.clientID, "hook-trust-baseline-missing", baseline.path, fmt.Sprintf("hook %s has a legacy approval but plugin %s has no .hook-trust baseline; Codex records the current contents as approved the next time it lists or runs the hook", item.Trust.Key, plugin.id))
	default:
		item.Trust.Status = TrustUnknown
		item.markUnknown()
	}
}

// baseline reads a plugin's legacy baseline once.
func (r *codexTrustResolver) baseline(pluginID string) codexBaseline {
	if baseline, ok := r.baselines[pluginID]; ok {
		return baseline
	}
	path := codexLegacyTrustPath(r.user.path, pluginID)
	data, state := r.audit.readFile(r.clientID, "hook-trust", path, false)
	if state == SourceRead {
		r.audit.source(r.clientID, "hook-trust", path, SourceRead, nil)
	}
	baseline := codexBaseline{path: path, hash: string(data), state: state}
	r.baselines[pluginID] = baseline
	return baseline
}

// diagnoseStaleCodexState reports [hooks.state] keys in the user config
// that no Codex hook occupies: a malformed key, or one naming a source the
// audit read cleanly (or a file that no longer exists) without a handler at
// that position. Keys of sources it could not read, or of other projects'
// files that still exist, are left alone.
func (a *audit) diagnoseStaleCodexState(clientID client.ID, user codexConfig, scan *codexScan) {
	keys := make([]string, 0, len(user.state))
	for key := range user.state {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if scan.declared[key] {
			continue
		}
		source, wellFormed := codexStateKeySource(key)
		reason := ""
		switch {
		case !wellFormed:
			reason = "it is not <source>:<event>:<group>:<handler> for an event Codex loads"
		case filepath.IsAbs(source):
			clean, examined := scan.files[source]
			if !examined {
				if _, err := os.Lstat(source); errors.Is(err, fs.ErrNotExist) {
					reason = "its source file does not exist"
				}
			} else if clean {
				reason = "its source declares no hook at that position"
			}
		default:
			// A plugin hook's source is <plugin>@<marketplace>:<path>; any
			// other one (a managed requirements file) is left alone.
			plugin, _, _ := strings.Cut(source, ":")
			name, marketplace, isPlugin := strings.Cut(plugin, "@")
			if !isPlugin || name == "" || marketplace == "" || strings.ContainsAny(plugin, `/\<>`) {
				break
			}
			clean, scanned := scan.plugins[plugin]
			_, configured := user.plugins[plugin]
			switch {
			case scanned && clean:
				reason = "plugin " + plugin + " declares no hook at that position"
			case !configured:
				reason = "plugin " + plugin + " is not configured under [plugins]"
			}
		}
		if reason != "" {
			a.diagnose(clientID, "stale-hook-state", user.path, fmt.Sprintf("[hooks.state] key %q matches no Codex hook: %s", key, reason))
		}
	}
}
