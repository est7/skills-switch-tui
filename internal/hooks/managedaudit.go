package hooks

import (
	"fmt"
	"os"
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
			resolved := policy.ResolveForBinding(bundle.ID, handler, binding)
			if resolved.Invalid != nil {
				// The runner replaces a policy that does not fit the
				// pair with the handler's fallback (Evaluate).
				a.diagnose(definition.ID, "invalid-policy", PolicyPath(a.options.ResourcesRoot), fmt.Sprintf("%s/%s on %s %s: %v; the runner applies fallback %s", bundle.ID, handler.ID, binding.Adapter, binding.Event, resolved.Invalid, handler.Fallback))
				item.Policy = resolvedPolicyFields(resolved)
				continue
			}
			item.Policy = policyFields(resolved.Effective)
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

// resolvedPolicyFields is the effective policy as the audit shows it, with the
// fallback named when the declared policy did not fit the pair.
func resolvedPolicyFields(resolved ResolvedBinding) map[string]string {
	fields := policyFields(resolved.Effective)
	if resolved.Invalid != nil {
		fields["fallback"] = string(resolved.Fallback)
	}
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
			resolved := catalog.policy.ResolveForBinding(load.bundle.ID, handler, binding)
			if resolved.Invalid != nil {
				key := load.bundle.ID + "/" + handler.ID + ":" + binding.Event
				if !reportedInvalid[key] {
					reportedInvalid[key] = true
					a.diagnose(clientID, "invalid-policy", PolicyPath(a.options.ResourcesRoot), fmt.Sprintf("%s/%s on %s %s: %v; the runner applies fallback %s", load.bundle.ID, handler.ID, binding.Adapter, binding.Event, resolved.Invalid, handler.Fallback))
				}
				item.Policy = resolvedPolicyFields(resolved)
				continue
			}
			item.Policy = policyFields(resolved.Effective)
		}
	}
}

// knownBundle reports whether id is a valid bundle slug present under
// <resourcesRoot>/hooks/.bundles/<id>.
func knownBundle(resourcesRoot, id string) bool {
	if resourcesRoot == "" || !idPattern.MatchString(id) {
		return false
	}
	_, err := os.Stat(filepath.Join(BundlesRoot(resourcesRoot), id))
	return err == nil
}

// hasRunnerItems reports whether any item invokes the stable runner for clientID.
func hasRunnerItems(items []Item, clientID client.ID) bool {
	for _, item := range items {
		if managedCommand(item.Command, clientID) {
			return true
		}
	}
	return false
}

// auditAgyConflictSlot checks a non-plugin or manifestless skills-switch-<id>
// entry under ~/.gemini/config/plugins against a known bundle <id> and reports
// drift diagnostics (for example, a regular file, broken symlink, or directory
// missing plugin.json / .skills-switch-managed.json).
func (a *audit) auditAgyConflictSlot(clientID client.ID, path, bundleID string) {
	if a.options.ResourcesRoot == "" || !knownBundle(a.options.ResourcesRoot, bundleID) {
		return
	}
	catalog := a.managedCatalog(clientID)
	load := catalog.bundle(bundleID, a.options.ResourcesRoot)
	if load.err != nil {
		a.diagnose(clientID, "drift", path, fmt.Sprintf("managed plugin slot %s matches hook bundle %s, which cannot be loaded: %v", filepath.Base(path), bundleID, load.err))
		return
	}
	state, conflicts, _, err := inspectAgyPluginDir(path, path, projectionRequest{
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

// auditPiManagedSlots scans ~/.pi/agent/extensions for skills-switch-*.ts
// candidate slots (including broken symlinks that Pi's loader skips, regular
// files, and links retargeted outside .bundles/) and emits drift diagnostics
// for every slot that conflicts with its bundle projection.
func (a *audit) auditPiManagedSlots(clientID client.ID, userExtDir string) {
	if a.options.ResourcesRoot == "" {
		return
	}
	entries, err := os.ReadDir(userExtDir)
	if err != nil {
		return
	}
	bundlesRoot := canonical(BundlesRoot(a.options.ResourcesRoot))
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, managedPrefix) || filepath.Ext(name) != ".ts" {
			continue
		}
		path := filepath.Join(userExtDir, name)
		bundleID := strings.TrimSuffix(strings.TrimPrefix(name, managedPrefix), ".ts")
		if !managedExtensionLink(path, a.options.ResourcesRoot) &&
			!knownBundle(a.options.ResourcesRoot, bundleID) &&
			!isBrokenLinkIntoBundles(path, bundlesRoot) {
			continue
		}
		catalog := a.managedCatalog(clientID)
		load := catalog.bundle(bundleID, a.options.ResourcesRoot)
		if load.err != nil {
			a.diagnose(clientID, "drift", path, fmt.Sprintf("managed extension %s runs hook bundle %s, which cannot be loaded: %v", name, bundleID, load.err))
			continue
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
}

func isBrokenLinkIntoBundles(path, bundlesRoot string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	if _, evalErr := filepath.EvalSymlinks(path); evalErr == nil {
		return false
	}
	rawTarget, err := os.Readlink(path)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(rawTarget) {
		rawTarget = filepath.Join(filepath.Dir(path), rawTarget)
	}
	return within(canonical(rawTarget), bundlesRoot)
}
