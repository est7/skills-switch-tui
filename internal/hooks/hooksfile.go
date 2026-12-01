package hooks

import (
	"encoding/json"
	"errors"
	"sort"
)

// hooksFile is the hook declaration shape Claude Code and Codex share:
// settings and hooks.json files, plugin hook files, and inline plugin
// manifest hooks. Claude plugin hook files may also list runtime modules.
type hooksFile struct {
	Hooks   map[string][]hookGroup `json:"hooks"`
	Modules []string               `json:"modules"`
}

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
}

// items expands the file into one item per handler, events in name order,
// followed by one item per module. Every item starts as a copy of base.
func (f hooksFile) items(base Item) []Item {
	events := make([]string, 0, len(f.Hooks))
	for event := range f.Hooks {
		events = append(events, event)
	}
	sort.Strings(events)
	var items []Item
	for _, event := range events {
		for groupIndex, group := range f.Hooks[event] {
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
	for _, module := range f.Modules {
		item := base
		item.Event = EventUnknown
		item.Type = TypeModule
		item.Command = module
		items = append(items, item)
	}
	return items
}

// pluginHookRefs reads a plugin manifest's "hooks" value: a path or a list
// of paths relative to the plugin root, or an inline hooks-file object.
func pluginHookRefs(raw json.RawMessage) ([]string, *hooksFile, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil, nil
	}
	var path string
	if json.Unmarshal(raw, &path) == nil {
		return []string{path}, nil, nil
	}
	var paths []string
	if json.Unmarshal(raw, &paths) == nil {
		return paths, nil, nil
	}
	var inline hooksFile
	if err := json.Unmarshal(raw, &inline); err != nil {
		return nil, nil, errors.New("plugin manifest hooks must be a path, a list of paths, or a hooks object")
	}
	return nil, &inline, nil
}

func (it *Item) disable(cause Cause) {
	it.State = StateDisabled
	it.DisabledBy = append(it.DisabledBy, cause)
}

// markUnknown records that the audit cannot tell whether the client loads
// the item; it never overrides a known disable.
func (it *Item) markUnknown() {
	if it.State == StateEnabled {
		it.State = StateUnknown
	}
}
