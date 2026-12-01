package hooks

import (
	"path/filepath"
	"sort"
	"strings"
)

// hookEvents is the event map Claude Code and Codex share: event name to
// matcher groups, each holding handlers. Each client decodes its own file
// and manifest shapes around it.
type hookEvents map[string][]hookGroup

type hookGroup struct {
	Matcher *string       `json:"matcher"`
	Hooks   []hookHandler `json:"hooks"`
}

type hookHandler struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Timeout *float64 `json:"timeout"`
	URL     string   `json:"url"`
	Server  string   `json:"server"`
	Tool    string   `json:"tool"`
	// codex holds the fields Codex hashes; only the Codex decoder sets it.
	codex *codexHandler
}

// items expands the map into one positioned item per handler, events in
// name order. Every item starts as a copy of base.
func (e hookEvents) items(base Item) []Item {
	events := make([]string, 0, len(e))
	for event := range e {
		events = append(events, event)
	}
	sort.Strings(events)
	var items []Item
	for _, event := range events {
		for groupIndex, group := range e[event] {
			for handlerIndex, handler := range group.Hooks {
				item := base
				item.Event = event
				item.Matcher = group.Matcher
				item.Position = &Position{Group: groupIndex, Handler: handlerIndex}
				item.Type = HandlerType(handler.Type)
				item.Command = handler.Command
				item.Timeout = handler.Timeout
				item.URL = handler.URL
				item.Server = handler.Server
				item.Tool = handler.Tool
				items = append(items, item)
			}
		}
	}
	return items
}

// pluginRef resolves a manifest hook file path against the plugin root. It
// reports false when the path is empty or escapes the root.
func pluginRef(root, ref string) (string, string, bool) {
	relative := filepath.Clean(filepath.FromSlash(ref))
	if ref == "" || relative == "." || filepath.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", "", false
	}
	return filepath.Join(root, relative), filepath.ToSlash(relative), true
}

func (it *Item) disable(cause Cause) {
	it.State = StateDisabled
	it.DisabledBy = append(it.DisabledBy, cause)
}

// gate records that project trust keeps the client from loading the item.
// An explicit disable still wins the state; the trust cause is kept beside
// it, so every reason the item does not run is reported.
func (it *Item) gate(cause Cause) {
	if it.State != StateDisabled {
		it.State = StateGated
	}
	it.DisabledBy = append(it.DisabledBy, cause)
}

// markUnknown records that the audit cannot tell whether the client loads
// the item; it never overrides a known disable or gate.
func (it *Item) markUnknown() {
	if it.State == StateEnabled {
		it.State = StateUnknown
	}
}
