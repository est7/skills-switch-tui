package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/est7/skills-switch-tui/internal/client"
)

// A Claude or Codex projection (spec §3.2, §8) gives every handler
// occurrence of a bundle fragment one dedicated matcher group at the tail
// of its event array: {matcher?, hooks: [handler]}, the handler's command
// rewritten to the stable runner command and its native timeout fixed by
// the adapter. Nothing else marks the group as skills-switch's: a row is
// the bundle's when its command parses as `hooks run --client <client>
// <bundle>/<handler>`, and it is the bundle's projection only when the
// whole group equals the one the fragment projects.

// projectedGroup is one matcher group a bundle projects: the handler it
// runs, its event, and the group's fields with the handler's command left
// out, since the command depends on the runner program.
type projectedGroup struct {
	event   string
	handler string
	group   map[string]any
}

// withCommand returns the native group with command set.
func (p projectedGroup) withCommand(command string) map[string]any {
	group := map[string]any{}
	for key, value := range p.group {
		group[key] = value
	}
	handler := map[string]any{"command": command}
	for key, value := range p.group["hooks"].([]any)[0].(map[string]any) {
		handler[key] = value
	}
	group["hooks"] = []any{handler}
	return group
}

// projectedGroups reads bundle's fragment for adapter and returns the
// groups it projects, events in name order and occurrences in fragment
// order. A bundle without that fragment projects nothing.
func projectedGroups(bundle Bundle, adapter client.UserHooksAdapter) ([]projectedGroup, error) {
	path, ok := bundle.Fragments[adapter]
	if !ok {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("hook bundle %s fragments.%s: %w", bundle.ID, adapter, err)
	}
	var fragment struct {
		Hooks map[string][]struct {
			Matcher *string          `json:"matcher"`
			Hooks   []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&fragment); err != nil {
		return nil, fmt.Errorf("hook bundle %s fragments.%s: %w", bundle.ID, adapter, err)
	}
	byCommand := map[string]string{}
	for _, handler := range bundle.Handlers {
		byCommand[handler.NativeCommand()] = handler.ID
	}
	var groups []projectedGroup
	for _, event := range sortedKeys(fragment.Hooks) {
		for _, group := range fragment.Hooks[event] {
			for _, fields := range group.Hooks {
				command, _ := fields["command"].(string)
				handlerID, ok := byCommand[command]
				if !ok {
					// LoadBundle checked the fragment; it changed since.
					return nil, fmt.Errorf("hook bundle %s fragments.%s %s: command %q is no declared handler's argv", bundle.ID, adapter, event, command)
				}
				groups = append(groups, projectedGroup{event: event, handler: handlerID, group: projectGroup(adapter, event, group.Matcher, fields)})
			}
		}
	}
	return groups, nil
}

// projectGroup builds one handler's dedicated group without its command:
// every other fragment field kept verbatim, and the native timeout the
// adapter fixes (spec §3.2): none on Claude, so Claude's default applies,
// and none on Codex (600 s) except 3 s on SessionEnd and Interrupt.
// LoadBundle already refused a fragment that sets a timeout.
func projectGroup(adapter client.UserHooksAdapter, event string, matcher *string, fields map[string]any) map[string]any {
	handler := map[string]any{}
	for key, value := range fields {
		if key != "command" {
			handler[key] = value
		}
	}
	if adapter == client.UserHooksCodexJSON && codexEvents[event].short {
		handler["timeout"] = json.Number(strconv.Itoa(int(codexShortTimeout / time.Second)))
	}
	group := map[string]any{"hooks": []any{handler}}
	if matcher != nil {
		group["matcher"] = *matcher
	}
	return group
}

// runnerRow is one handler in a native Claude or Codex event map whose
// command parses as a runner invocation for the file's client.
type runnerRow struct {
	event      string
	group      int
	handler    int
	command    string
	invocation RunnerInvocation
	// fields is the row's whole matcher group as decoded.
	fields map[string]any
}

// groupSize is how many handlers share the row's matcher group.
func (r runnerRow) groupSize() int {
	handlers, _ := r.fields["hooks"].([]any)
	return len(handlers)
}

// nativeHooks is the decoded "hooks" object of a Claude settings file or a
// Codex hooks.json: event name to matcher groups.
type nativeHooks map[string][]any

// decodeNativeHooks returns root's "hooks" object. Every event must hold a
// list of matcher-group objects whose "hooks", when present, is a list of
// handler objects: a file of any other shape cannot be scanned for
// skills-switch's rows, so it is never changed.
func decodeNativeHooks(root map[string]any) (nativeHooks, error) {
	raw, ok := root["hooks"]
	if !ok {
		return nativeHooks{}, nil
	}
	events, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("hooks must be an object")
	}
	hooks := nativeHooks{}
	for event, rawGroups := range events {
		groups, ok := rawGroups.([]any)
		if !ok {
			return nil, fmt.Errorf("hooks.%s must be a list of matcher groups", event)
		}
		for index, rawGroup := range groups {
			group, ok := rawGroup.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("hooks.%s[%d] must be an object", event, index)
			}
			handlers, present := group["hooks"]
			if !present {
				continue
			}
			list, ok := handlers.([]any)
			if !ok {
				return nil, fmt.Errorf("hooks.%s[%d].hooks must be a list", event, index)
			}
			for handlerIndex, handler := range list {
				if _, ok := handler.(map[string]any); !ok {
					return nil, fmt.Errorf("hooks.%s[%d].hooks[%d] must be an object", event, index, handlerIndex)
				}
			}
		}
		hooks[event] = groups
	}
	return hooks, nil
}

// runnerRows lists every row of hooks that invokes the runner for
// clientID, events in name order. A row naming another client, or any
// other command, is external.
func (h nativeHooks) runnerRows(clientID client.ID) []runnerRow {
	var rows []runnerRow
	for _, event := range sortedKeys(h) {
		for groupIndex, rawGroup := range h[event] {
			group := rawGroup.(map[string]any)
			handlers, _ := group["hooks"].([]any)
			for handlerIndex, handler := range handlers {
				command, _ := handler.(map[string]any)["command"].(string)
				invocation, ok := ParseRunnerCommand(command, clientID)
				if !ok {
					continue
				}
				rows = append(rows, runnerRow{event: event, group: groupIndex, handler: handlerIndex, command: command, invocation: invocation, fields: group})
			}
		}
	}
	return rows
}

// projectionFinding is one way a bundle's rows differ from its projection:
// a row that is not the projection of a fragment occurrence (row >= 0), or
// a fragment occurrence no row projects (row == -1).
type projectionFinding struct {
	row     int
	event   string
	handler string
	reason  string
}

// classifyRows compares a bundle's rows with the groups it projects. Each
// expected group must appear exactly once, as a group of its own equal to
// the projection, with the canonical runner command for program; program
// "" accepts any runner program the row names. It returns the rows that
// are exact projections and every finding.
func classifyRows(rows []runnerRow, expected []projectedGroup, bundle string, clientID client.ID, program string) ([]int, []projectionFinding) {
	type key struct{ event, handler string }
	want := map[key]projectedGroup{}
	bound := map[string]bool{}
	for _, group := range expected {
		want[key{group.event, group.handler}] = group
		bound[group.handler] = true
	}
	seen := map[key]bool{}
	var matched []int
	var findings []projectionFinding
	for index, row := range rows {
		handler := row.invocation.Handler
		target := bundle + "/" + handler
		var reasons []string
		if size := row.groupSize(); size > 1 {
			reasons = append(reasons, fmt.Sprintf("shares its matcher group with %d other handlers", size-1))
		}
		k := key{row.event, handler}
		group, ok := want[k]
		switch {
		case !ok && !bound[handler]:
			reasons = append(reasons, fmt.Sprintf("the bundle projects no handler %q here", handler))
		case !ok:
			reasons = append(reasons, fmt.Sprintf("the bundle does not bind %s to %s", target, row.event))
		case seen[k]:
			reasons = append(reasons, fmt.Sprintf("duplicates an earlier %s row on %s", target, row.event))
		default:
			seen[k] = true
			reasons = append(reasons, commandDrift(row, clientID, program)...)
			if fields := differingFields(row.fields, group.group); len(fields) > 0 {
				reasons = append(reasons, "fields differ from the bundle fragment: "+strings.Join(fields, ", "))
			}
		}
		if len(reasons) == 0 {
			matched = append(matched, index)
			continue
		}
		findings = append(findings, projectionFinding{row: index, event: row.event, handler: handler, reason: strings.Join(reasons, "; ")})
	}
	if len(rows) == 0 {
		return matched, findings
	}
	for _, group := range expected {
		if !seen[key{group.event, group.handler}] {
			findings = append(findings, projectionFinding{row: -1, event: group.event, handler: group.handler, reason: fmt.Sprintf("no row runs %s/%s on %s, so the projection is partial", bundle, group.handler, group.event)})
		}
	}
	return matched, findings
}

// commandDrift reports how a row's command differs from the canonical
// runner command: another runner program than program, or a spelling
// RunnerCommand would not write.
func commandDrift(row runnerRow, clientID client.ID, program string) []string {
	invocation := row.invocation
	if program != "" && invocation.Program != program {
		return []string{fmt.Sprintf("runner program %s is not %s", invocation.Program, program)}
	}
	canonical, err := RunnerCommand(invocation.Program, clientID, invocation.Bundle, invocation.Handler)
	if err != nil {
		return []string{err.Error()}
	}
	if row.command != canonical {
		return []string{fmt.Sprintf("command %q is not the canonical runner command %q", row.command, canonical)}
	}
	return nil
}

// differingFields names the group and handler fields, the command aside,
// in which a single-handler group differs from the projected one.
func differingFields(actual, expected map[string]any) []string {
	names := map[string]bool{}
	compare := func(prefix string, a, b map[string]any, skip string) {
		for key := range a {
			if key != skip && !reflect.DeepEqual(a[key], b[key]) {
				names[prefix+key] = true
			}
		}
		for key := range b {
			if _, ok := a[key]; key != skip && !ok {
				names[prefix+key] = true
			}
		}
	}
	compare("", actual, expected, "hooks")
	actualHandlers, _ := actual["hooks"].([]any)
	expectedHandler := expected["hooks"].([]any)[0].(map[string]any)
	if len(actualHandlers) == 1 {
		compare("", actualHandlers[0].(map[string]any), expectedHandler, "command")
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)
	return sorted
}

// bundleRows returns the rows that name bundle.
func bundleRows(rows []runnerRow, bundle string) []runnerRow {
	var mine []runnerRow
	for _, row := range rows {
		if row.invocation.Bundle == bundle {
			mine = append(mine, row)
		}
	}
	return mine
}
