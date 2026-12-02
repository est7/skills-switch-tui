// Package hooks is the read model for every native hook a client can run:
// user-global and project config, native plugins and packages, and legacy
// skills-switch file projections. Audit only reads; it never executes a
// hook, writes a file, takes a lock, or touches the network. Beside it the
// package holds managed hook bundles: their catalog and policy, the
// `hooks run` runner, and BundleManager, which projects bundles into
// clients' user-global hook config.
package hooks

import "github.com/est7/skills-switch-tui/internal/client"

// ReportVersion is the version of the Report JSON contract.
const ReportVersion = 1

type Scope string

const (
	ScopeUser    Scope = "user"
	ScopeProject Scope = "project"
	ScopeLocal   Scope = "local"
	ScopePlugin  Scope = "plugin"
	ScopePackage Scope = "package"
)

// HandlerType is the native handler type. Readers pass unknown native types
// through verbatim instead of guessing.
type HandlerType string

const (
	TypeCommand HandlerType = "command"
	TypeMCPTool HandlerType = "mcp_tool"
	TypeHTTP    HandlerType = "http"
	TypePrompt  HandlerType = "prompt"
	TypeAgent   HandlerType = "agent"
	TypeModule  HandlerType = "module"
)

type Owner string

const (
	OwnerManaged          Owner = "managed"
	OwnerExternal         Owner = "external"
	OwnerNativePlugin     Owner = "native-plugin"
	OwnerLegacyProjection Owner = "legacy-projection"
)

type State string

const (
	StateEnabled  State = "enabled"
	StateDisabled State = "disabled"
	StateGated    State = "gated"
	StateUnknown  State = "unknown"
)

type SourceState string

const (
	SourceAbsent      SourceState = "absent"
	SourceRead        SourceState = "read"
	SourceUnsupported SourceState = "unsupported"
	SourceError       SourceState = "error"
)

type TrustStatus string

const (
	TrustTrusted   TrustStatus = "trusted"
	TrustUntrusted TrustStatus = "untrusted"
	TrustModified  TrustStatus = "modified"
	TrustManaged   TrustStatus = "managed"
	TrustUnknown   TrustStatus = "unknown"
)

// EventUnknown is the event of an entry whose events are only known at
// runtime, such as a plugin module.
const EventUnknown = "unknown"

// Report is the result of one audit. Complete is false when an expected
// source could not be read or parsed; the surviving rows are still reported.
type Report struct {
	Version     int          `json:"version"`
	Complete    bool         `json:"complete"`
	Sources     []Source     `json:"sources"`
	Items       []Item       `json:"items"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

// Source is one file or directory the audit looked at.
type Source struct {
	Client client.ID   `json:"client"`
	Kind   string      `json:"kind"`
	Path   string      `json:"path"`
	State  SourceState `json:"state"`
	Error  string      `json:"error,omitempty"`
}

// Item is one native handler or module, with its raw client event name and
// fields; there is no cross-client hook vocabulary.
type Item struct {
	Client     client.ID         `json:"client"`
	Scope      Scope             `json:"scope"`
	Source     ItemSource        `json:"source"`
	Event      string            `json:"event"`
	Matcher    *string           `json:"matcher,omitempty"`
	Position   *Position         `json:"position,omitempty"`
	Type       HandlerType       `json:"type"`
	Command    string            `json:"command,omitempty"`
	Server     string            `json:"server,omitempty"`
	Tool       string            `json:"tool,omitempty"`
	URL        string            `json:"url,omitempty"`
	Timeout    *float64          `json:"timeout,omitempty"`
	Owner      Owner             `json:"owner"`
	State      State             `json:"state"`
	DisabledBy []Cause           `json:"disabledBy,omitempty"`
	Trust      *Trust            `json:"trust,omitempty"`
	Policy     map[string]string `json:"policy,omitempty"`
	// codex is what the Codex reader needs to decide Trust.Status.
	codex *codexTrustInput
}

// ItemSource names the file an item was declared in and, for plugin or
// package items, which plugin or package and version shipped it. Hook is
// the Antigravity named hook the handler belongs to. Target is the resolved
// SSOT path of a legacy projection link.
type ItemSource struct {
	Kind    string `json:"kind"`
	Path    string `json:"path"`
	Hook    string `json:"hook,omitempty"`
	Plugin  string `json:"plugin,omitempty"`
	Package string `json:"package,omitempty"`
	Version string `json:"version,omitempty"`
	Target  string `json:"target,omitempty"`
}

// Position is the zero-based matcher group and handler index inside the
// item's event array, the same indices Codex keys trust by.
type Position struct {
	Group   int `json:"group"`
	Handler int `json:"handler"`
}

// Cause is one setting that disables or gates an item: the setting's dotted
// name, its effective value ("unset" when its absence disables), and the file
// that sets it.
type Cause struct {
	Setting string `json:"setting"`
	Value   string `json:"value"`
	Path    string `json:"path"`
}

// Trust is a Codex hook's review state under its hooks.state key. Key is
// empty when the audit cannot name the key Codex would use.
type Trust struct {
	Key    string      `json:"key,omitempty"`
	Status TrustStatus `json:"status"`
}

type Diagnostic struct {
	Client  client.ID `json:"client"`
	Code    string    `json:"code"`
	Path    string    `json:"path,omitempty"`
	Message string    `json:"message"`
}
