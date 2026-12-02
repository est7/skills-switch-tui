package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
)

// agyEvents are Antigravity's hook events in name order, each flagged with
// whether it wraps its handlers in matcher groups. SessionStart,
// PreInvocation, PostInvocation, and Stop take a flat handler list; only
// PreToolUse and PostToolUse use `{matcher, hooks}` groups.
var agyEvents = map[string]bool{
	"PostInvocation": false,
	"PostToolUse":    true,
	"PreInvocation":  false,
	"PreToolUse":     true,
	"SessionStart":   false,
	"Stop":           false,
}

// agyHookFile is one agy hooks.json: named hooks in name order, each with
// its events and its `enabled` flag, nil when the hook does not set it,
// which agy reads as enabled.
type agyHookFile struct {
	names   []string
	events  map[string]hookEvents
	enabled map[string]*bool
}

// decodeAgyHookFile decodes agy's hooks.json. Antigravity skips a file whose
// shape it cannot parse, so every problem is one error and no rows. It
// returns the `<hook>.<event>` keys agy ignores because it has no such
// event.
func decodeAgyHookFile(data []byte) (agyHookFile, []string, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return agyHookFile{}, nil, err
	}
	if top == nil {
		return agyHookFile{}, nil, errors.New("hooks file must be an object")
	}
	names := make([]string, 0, len(top))
	for name := range top {
		names = append(names, name)
	}
	sort.Strings(names)
	file := agyHookFile{names: names, events: make(map[string]hookEvents, len(names)), enabled: map[string]*bool{}}
	var unknown []string
	for _, name := range names {
		events, enabled, ignored, err := decodeAgyNamedHook(top[name])
		if err != nil {
			return agyHookFile{}, nil, fmt.Errorf("hook %q: %w", name, err)
		}
		file.events[name] = events
		file.enabled[name] = enabled
		for _, event := range ignored {
			unknown = append(unknown, name+"."+event)
		}
	}
	return file, unknown, nil
}

// decodeAgyNamedHook decodes one named hook: an object holding `enabled` and
// one array per event agy knows. It returns the event keys agy ignores.
func decodeAgyNamedHook(raw json.RawMessage) (hookEvents, *bool, []string, error) {
	if isJSONNull(raw) {
		return hookEvents{}, nil, nil, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, nil, nil, err
	}
	events := hookEvents{}
	var enabled *bool
	var ignored []string
	for key, value := range fields {
		if key == "enabled" {
			if err := json.Unmarshal(value, &enabled); err != nil {
				return nil, nil, nil, errors.New("enabled must be a Boolean")
			}
			continue
		}
		grouped, known := agyEvents[key]
		if !known {
			ignored = append(ignored, key)
			continue
		}
		groups, err := decodeAgyEvent(value, grouped)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", key, err)
		}
		events[key] = groups
	}
	sort.Strings(ignored)
	return events, enabled, ignored, nil
}

// decodeAgyEvent decodes one event's handlers: a matcher-grouped list for a
// tool event, a flat handler list for the others.
func decodeAgyEvent(raw json.RawMessage, grouped bool) ([]hookGroup, error) {
	if isJSONNull(raw) {
		return nil, nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	groups := make([]hookGroup, 0, len(entries))
	for index, entry := range entries {
		var group hookGroup
		var err error
		if grouped {
			group, err = decodeAgyGroup(entry)
		} else {
			var handler hookHandler
			handler, err = decodeAgyHandler(entry)
			if err == nil {
				group = hookGroup{Hooks: []hookHandler{handler}}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", index, err)
		}
		groups = append(groups, group)
	}
	return groups, nil
}

// decodeAgyGroup decodes one `{matcher, hooks}` entry. A group without a
// `hooks` list registers no handler, which agy accepts.
func decodeAgyGroup(raw json.RawMessage) (hookGroup, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return hookGroup{}, err
	}
	if fields == nil {
		return hookGroup{}, errors.New("matcher group must be an object")
	}
	var group hookGroup
	if matcher, ok := fields["matcher"]; ok {
		var value *string
		if err := json.Unmarshal(matcher, &value); err != nil {
			return hookGroup{}, errors.New("matcher must be a string")
		}
		group.Matcher = value
	}
	if rawHooks, ok := fields["hooks"]; ok && !isJSONNull(rawHooks) {
		var entries []json.RawMessage
		if err := json.Unmarshal(rawHooks, &entries); err != nil {
			return hookGroup{}, errors.New("hooks must be a list")
		}
		for index, entry := range entries {
			handler, err := decodeAgyHandler(entry)
			if err != nil {
				return hookGroup{}, fmt.Errorf("hooks[%d]: %w", index, err)
			}
			group.Hooks = append(group.Hooks, handler)
		}
	}
	return group, nil
}

// decodeAgyHandler decodes one Antigravity handler. Only command hooks
// exist, so a handler without a command, or with another type, is one agy
// cannot load.
func decodeAgyHandler(raw json.RawMessage) (hookHandler, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return hookHandler{}, err
	}
	if fields == nil {
		return hookHandler{}, errors.New("handler must be an object")
	}
	var handler hookHandler
	if kind, ok := fields["type"]; ok && !isJSONNull(kind) {
		var value string
		if err := json.Unmarshal(kind, &value); err != nil {
			return hookHandler{}, errors.New("type must be a string")
		}
		if value != string(TypeCommand) {
			return hookHandler{}, fmt.Errorf("unsupported hook type %q", value)
		}
		handler.Type = value
	}
	if handler.Type == "" {
		handler.Type = string(TypeCommand)
	}
	var command *string
	if raw, ok := fields["command"]; ok {
		if err := json.Unmarshal(raw, &command); err != nil {
			return hookHandler{}, errors.New("command must be a string")
		}
	}
	if command == nil || *command == "" {
		return hookHandler{}, errors.New("command hook must specify a command")
	}
	handler.Command = *command
	if raw, ok := fields["timeout"]; ok && !isJSONNull(raw) {
		seconds, err := strconv.ParseInt(string(bytes.TrimSpace(raw)), 10, 32)
		if err != nil {
			return hookHandler{}, errors.New("timeout must be an integer number of seconds")
		}
		timeout := float64(seconds)
		handler.Timeout = &timeout
	}
	return handler, nil
}
