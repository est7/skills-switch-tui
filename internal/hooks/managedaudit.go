package hooks

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/est7/skills-switch-tui/internal/client"
)

// managedCatalog is what the audit loads from the resources root, once,
// to judge rows that run the stable runner: each bundle a row names and
// the policy in effect.
type managedCatalog struct {
	bundles map[string]bundleLoad
	policy  *Policy
}

type bundleLoad struct {
	bundle Bundle
	err    error
}

func (a *audit) managedCatalog(clientID client.ID) *managedCatalog {
	if a.catalog != nil {
		return a.catalog
	}
	a.catalog = &managedCatalog{bundles: map[string]bundleLoad{}}
	policy, err := LoadPolicy(a.options.ResourcesRoot)
	if err != nil {
		a.diagnose(clientID, "invalid-policy", PolicyPath(a.options.ResourcesRoot), fmt.Sprintf("managed hooks show no policy: %v", err))
		return a.catalog
	}
	a.catalog.policy = &policy
	return a.catalog
}

func (c *managedCatalog) bundle(id string, resourcesRoot string) bundleLoad {
	if load, ok := c.bundles[id]; ok {
		return load
	}
	bundle, err := LoadBundle(resourcesRoot, id)
	load := bundleLoad{bundle: bundle, err: err}
	c.bundles[id] = load
	return load
}

// markManaged finds the rows of a user-global Claude settings file or
// Codex hooks.json that run the stable runner for clientID (spec §3.4):
// each becomes a managed item showing the policy in effect for it, and
// every way the bundle's rows differ from its projection is a drift
// diagnostic. data is the file the items were read from. Without a
// resources root there are no bundles to judge rows against.
func (a *audit) markManaged(definition client.Definition, path string, data []byte, items []Item) {
	if a.options.ResourcesRoot == "" {
		return
	}
	root, err := decodeJSONObject(data)
	if err != nil {
		return
	}
	hooks, err := decodeNativeHooks(root)
	if err != nil {
		return
	}
	rows := hooks.runnerRows(definition.ID)
	if len(rows) == 0 {
		return
	}
	catalog := a.managedCatalog(definition.ID)
	var bundles []string
	byBundle := map[string][]runnerRow{}
	for _, row := range rows {
		id := row.invocation.Bundle
		if _, seen := byBundle[id]; !seen {
			bundles = append(bundles, id)
		}
		byBundle[id] = append(byBundle[id], row)
	}
	for _, id := range bundles {
		mine := byBundle[id]
		for _, row := range mine {
			if item := itemAt(items, row); item != nil {
				item.Owner = OwnerManaged
			}
		}
		load := catalog.bundle(id, a.options.ResourcesRoot)
		if load.err != nil {
			for _, row := range mine {
				a.diagnose(definition.ID, "drift", path, fmt.Sprintf("%s runs hook bundle %s, which cannot be loaded: %v", rowName(row), id, load.err))
			}
			continue
		}
		a.judgeBundle(definition, path, load.bundle, mine, items, catalog.policy)
	}
}

// judgeBundle reports a loaded bundle's drift and shows the policy of
// each row whose handler the bundle binds to the row's event.
func (a *audit) judgeBundle(definition client.Definition, path string, bundle Bundle, rows []runnerRow, items []Item, policy *Policy) {
	expected, err := projectedGroups(bundle, definition.UserHooksAdapter)
	if err != nil {
		a.diagnose(definition.ID, "drift", path, fmt.Sprintf("hook bundle %s cannot be projected: %v", bundle.ID, err))
		return
	}
	_, findings := classifyRows(rows, expected, bundle.ID, definition.ID, a.options.RunnerProgram)
	for _, finding := range findings {
		where := fmt.Sprintf("%s/%s on %s", bundle.ID, finding.handler, finding.event)
		if finding.row >= 0 {
			where = rowName(rows[finding.row])
		}
		a.diagnose(definition.ID, "drift", path, where+": "+finding.reason)
	}
	if policy == nil {
		return
	}
	for _, row := range rows {
		item := itemAt(items, row)
		if item == nil {
			continue
		}
		handler, _ := bundle.Handler(row.invocation.Handler)
		for _, binding := range bundle.HandlerBindings(row.invocation.Handler, definition.UserHooksAdapter) {
			if binding.Event != row.event {
				continue
			}
			pair := binding.Pair()
			effective := policy.Resolve(bundle.ID, binding.Handler, pair)
			if err := effective.Check(pair); err != nil {
				// The runner replaces a policy that does not fit the
				// pair with the handler's fallback (Evaluate).
				a.diagnose(definition.ID, "invalid-policy", PolicyPath(a.options.ResourcesRoot), fmt.Sprintf("%s/%s on %s %s: %v; the runner applies fallback %s", bundle.ID, handler.ID, binding.Adapter, binding.Event, err, handler.Fallback))
				item.Policy = fallbackPolicyFields(handler, pair)
				continue
			}
			item.Policy = policyFields(effective)
		}
	}
}

// itemAt returns the item a row was read as, or nil when the audit left
// that handler out.
func itemAt(items []Item, row runnerRow) *Item {
	for index := range items {
		item := &items[index]
		if item.Event == row.event && item.Position != nil && item.Position.Group == row.group && item.Position.Handler == row.handler {
			return item
		}
	}
	return nil
}

func rowName(row runnerRow) string {
	return fmt.Sprintf("%s/%s at %s[%d].hooks[%d]", row.invocation.Bundle, row.invocation.Handler, row.event, row.group, row.handler)
}

// fallbackPolicyFields is the policy fallbackVerdict puts in effect, as
// the audit shows it, with the fallback named.
func fallbackPolicyFields(handler Handler, pair Pair) map[string]string {
	verdict := fallbackVerdict(Invocation{Handler: handler, Pair: pair}, "")
	fields := policyFields(Effective{Enabled: verdict.Run, Unattended: UnattendedRun, Timeout: verdict.Timeout, FailMode: verdict.FailMode})
	fields["fallback"] = string(handler.Fallback)
	return fields
}

// policyFields is the effective policy as the audit shows it.
func policyFields(effective Effective) map[string]string {
	repos := "any"
	if effective.Repos.scoped() {
		var parts []string
		if len(effective.Repos.Include) > 0 {
			parts = append(parts, "include "+strings.Join(effective.Repos.Include, ", "))
		}
		if len(effective.Repos.Exclude) > 0 {
			parts = append(parts, "exclude "+strings.Join(effective.Repos.Exclude, ", "))
		}
		repos = strings.Join(parts, "; ")
	}
	return map[string]string{
		"enabled":    strconv.FormatBool(effective.Enabled),
		"unattended": string(effective.Unattended),
		"repos":      repos,
		"timeout":    effective.Timeout.String(),
		"failMode":   string(effective.FailMode),
	}
}

// naPolicyFields is the audit policy map for Pi managed extension symlinks,
// where Pi gets native enable only and policy fields do not apply globally
// (spec §3.2, §3.4, C22).
func naPolicyFields() map[string]string {
	return map[string]string{
		"enabled":    "n/a",
		"unattended": "n/a",
		"repos":      "n/a",
		"timeout":    "n/a",
		"failMode":   "n/a",
	}
}

// markManagedAgyPlugin checks a managed Antigravity plugin directory against
// its bundle projection for drift and populates each managed handler item's
// effective policy (spec §3.4).
func (a *audit) markManagedAgyPlugin(clientID client.ID, dir, pluginName string, items []Item) {
	if a.options.ResourcesRoot == "" {
		return
	}
	bundleID := strings.TrimPrefix(pluginName, managedPrefix)
	catalog := a.managedCatalog(clientID)
	load := catalog.bundle(bundleID, a.options.ResourcesRoot)
	if load.err != nil {
		a.diagnose(clientID, "drift", dir, fmt.Sprintf("managed plugin %s runs hook bundle %s, which cannot be loaded: %v", pluginName, bundleID, load.err))
		return
	}
	state, conflicts, _, err := inspectAgyPluginDir(dir, dir, projectionRequest{
		bundle:   load.bundle,
		clientID: clientID,
		program:  a.options.RunnerProgram,
	})
	if err != nil {
		a.diagnose(clientID, "drift", dir, err.Error())
	} else if state == BundleConflict {
		for _, conflict := range conflicts {
			a.diagnose(clientID, "drift", conflict.Path, conflict.Reason)
		}
	}
	if catalog.policy == nil {
		return
	}
	reportedInvalid := map[string]bool{}
	for index := range items {
		item := &items[index]
		inv, ok := ParseRunnerCommand(item.Command, clientID)
		if !ok || inv.Bundle != load.bundle.ID {
			continue
		}
		handler, ok := load.bundle.Handler(inv.Handler)
		if !ok {
			continue
		}
		for _, binding := range load.bundle.HandlerBindings(inv.Handler, client.UserHooksAgyPluginDir) {
			if binding.Event != item.Event {
				continue
			}
			pair := binding.Pair()
			effective := catalog.policy.Resolve(load.bundle.ID, binding.Handler, pair)
			if err := effective.Check(pair); err != nil {
				key := load.bundle.ID + "/" + handler.ID + ":" + binding.Event
				if !reportedInvalid[key] {
					reportedInvalid[key] = true
					a.diagnose(clientID, "invalid-policy", PolicyPath(a.options.ResourcesRoot), fmt.Sprintf("%s/%s on %s %s: %v; the runner applies fallback %s", load.bundle.ID, handler.ID, binding.Adapter, binding.Event, err, handler.Fallback))
				}
				item.Policy = fallbackPolicyFields(handler, pair)
				continue
			}
			item.Policy = policyFields(effective)
		}
	}
}

// markManagedPiExtension populates n/a policy fields on a managed Pi extension
// symlink (spec §3.2, §3.4, C22) and reports drift when the link no longer
// matches its bundle's Pi fragment.
func (a *audit) markManagedPiExtension(clientID client.ID, path string, item *Item) {
	item.Policy = naPolicyFields()
	if a.options.ResourcesRoot == "" {
		return
	}
	name := filepath.Base(path)
	bundleID := strings.TrimSuffix(strings.TrimPrefix(name, managedPrefix), ".ts")
	catalog := a.managedCatalog(clientID)
	load := catalog.bundle(bundleID, a.options.ResourcesRoot)
	if load.err != nil {
		a.diagnose(clientID, "drift", path, fmt.Sprintf("managed extension %s runs hook bundle %s, which cannot be loaded: %v", name, bundleID, load.err))
		return
	}
	state, conflicts, _, err := inspectPiExtensionSlot(path, path, projectionRequest{
		bundle:   load.bundle,
		clientID: clientID,
		program:  a.options.RunnerProgram,
	})
	if err != nil {
		a.diagnose(clientID, "drift", path, err.Error())
	} else if state == BundleConflict {
		for _, conflict := range conflicts {
			a.diagnose(clientID, "drift", conflict.Path, conflict.Reason)
		}
	}
}
