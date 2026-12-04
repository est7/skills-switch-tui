package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/mcp"
	"github.com/est7/skills-switch-tui/internal/projection"
)

type treeEntry struct {
	kind   string // "dir", "file", "symlink"
	data   []byte
	target string
	mode   os.FileMode
}

func snapshotTree(t *testing.T, root string) map[string]treeEntry {
	t.Helper()
	snap := make(map[string]treeEntry)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			snap[rel] = treeEntry{kind: "symlink", target: target}
		case info.IsDir():
			snap[rel] = treeEntry{kind: "dir"}
		default:
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			snap[rel] = treeEntry{kind: "file", data: data, mode: info.Mode().Perm()}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshotTree %s: %v", root, err)
	}
	return snap
}

func assertTreeEqual(t *testing.T, label string, want, got map[string]treeEntry) {
	t.Helper()
	if reflect.DeepEqual(want, got) {
		return
	}
	allKeys := make(map[string]struct{}, len(want)+len(got))
	for k := range want {
		allKeys[k] = struct{}{}
	}
	for k := range got {
		allKeys[k] = struct{}{}
	}
	keys := make([]string, 0, len(allKeys))
	for k := range allKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var diffs []string
	for _, k := range keys {
		w, wok := want[k]
		g, gok := got[k]
		switch {
		case wok && !gok:
			diffs = append(diffs, fmt.Sprintf("missing %s (was %s)", k, w.kind))
		case !wok && gok:
			diffs = append(diffs, fmt.Sprintf("extra %s (%s)", k, g.kind))
		case !reflect.DeepEqual(w, g):
			diffs = append(diffs, fmt.Sprintf("changed %s: want=%+v got=%+v", k, w, g))
		}
	}
	t.Fatalf("%s tree drifted after rollback:\n%s", label, strings.Join(diffs, "\n"))
}

const fullSuiteManifest = `version: 1
id: full-suite
description: Full composite suite for rollback verification
resources:
  skills:
    - id: local-shared/rtk/rtk
      scope: global
    - id: local-shared/review/review
      scope: project
  mcp:
    - server: rtk-mcp
      scope: global
    - server: proj-mcp
      scope: project
  hookBundles:
    - guard
  hooks:
    - shared/pre-commit.sh
  commands:
    - id: shared/global-cmd.md
      scope: global
    - id: shared/check.md
      scope: project
  agents:
    - id: shared/reviewer.md
      scope: global
    - id: shared/proj-agent.md
      scope: project
  outputStyles:
    - claude-only/concise.md
`

func TestRollbackAtEveryStepOnEnableAndDisable(t *testing.T) {
	allSteps := []string{
		"mcp",
		"hook-bundles",
		"skills",
		"project-hooks",
		"commands",
		"agents",
		"output-styles",
	}

	for _, enabled := range []bool{true, false} {
		modeName := "enable"
		if !enabled {
			modeName = "disable"
		}
		for _, failStep := range allSteps {
			t.Run(modeName+"_fail_at_"+failStep, func(t *testing.T) {
				f := newTestFixture(t)
				f.seedExistingClientConfigs()
				f.writePlugin("full-suite", fullSuiteManifest)

				baseMgr := f.manager()
				if !enabled {
					// Pre-enable the full suite cleanly so we test rolling back a mid-disable failure
					// (including Agy quarantine backup restoration and skill copy stash restoration!).
					if _, err := baseMgr.Apply(ApplyRequest{PluginID: "full-suite", Enabled: true}); err != nil {
						t.Fatalf("pre-enable full-suite: %v", err)
					}
				}

				homeBefore := snapshotTree(t, f.home)
				projectBefore := snapshotTree(t, f.project)

				injected := errors.New("injected failure at " + failStep)
				faultMgr := f.manager()
				faultMgr.beforeStepApply = func(stepName string) error {
					if stepName == failStep {
						return injected
					}
					return nil
				}

				_, err := faultMgr.Apply(ApplyRequest{PluginID: "full-suite", Enabled: enabled})
				if !errors.Is(err, injected) {
					t.Fatalf("Apply(%s) with fault at %s: err = %v, want %v", modeName, failStep, err, injected)
				}

				homeAfter := snapshotTree(t, f.home)
				projectAfter := snapshotTree(t, f.project)
				assertTreeEqual(t, "home", homeBefore, homeAfter)
				assertTreeEqual(t, "project", projectBefore, projectAfter)
			})
		}
	}
}

func TestAutoPromotionRollbackRestoresProjectSkillAndMCP(t *testing.T) {
	f := newTestFixture(t)
	f.seedExistingClientConfigs()
	f.writePlugin("global-promo", `version: 1
id: global-promo
resources:
  skills:
    - id: local-shared/rtk/rtk
      scope: global
  mcp:
    - server: rtk-mcp
      scope: global
  commands:
    - id: shared/global-cmd.md
      scope: global
`)

	// Pre-enable both rtk skill (including Agy managed copy in .agents/skills)
	// and rtk-mcp in PROJECT scope across all 4 clients.
	projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
	skill, _ := f.skills.Skill("local-shared/rtk/rtk")
	var skillOps []projection.Operation
	var mcpOps []mcp.Operation
	for _, cid := range []client.ID{client.Claude, client.Codex, client.Agy, client.Pi} {
		skillOps = append(skillOps, projection.Operation{Skills: []catalog.Skill{skill}, Client: cid, Enabled: true, Scope: projection.ScopeProject})
		mcpOps = append(mcpOps, mcp.Operation{Server: "rtk-mcp", Client: cid, Enabled: true, Scope: mcp.ScopeProject})
	}
	if err := projMgr.Apply(skillOps); err != nil {
		t.Fatalf("pre-enable project skills: %v", err)
	}
	mcpMgr := mcp.NewManagerWithUserHome(f.project, f.home, f.mcpCatalog, f.clients)
	if err := mcpMgr.Apply(mcpOps); err != nil {
		t.Fatalf("pre-enable project mcp: %v", err)
	}

	homeBefore := snapshotTree(t, f.home)
	projectBefore := snapshotTree(t, f.project)

	injected := errors.New("injected commands failure after global auto-promotion")
	mgr := f.manager()
	mgr.beforeStepApply = func(stepName string) error {
		if stepName == "commands" {
			return injected
		}
		return nil
	}

	_, err := mgr.Apply(ApplyRequest{PluginID: "global-promo", Enabled: true})
	if !errors.Is(err, injected) {
		t.Fatalf("Apply global-promo error = %v, want %v", err, injected)
	}

	// Both global additions AND project auto-promotion removals (including Agy copy!)
	// must be rolled back byte-for-byte.
	assertTreeEqual(t, "home", homeBefore, snapshotTree(t, f.home))
	assertTreeEqual(t, "project", projectBefore, snapshotTree(t, f.project))
}

func TestConcurrentExternalEditDuringRollbackRefusesToClobberAndRollsBackOthers(t *testing.T) {
	f := newTestFixture(t)
	f.seedExistingClientConfigs()
	f.writePlugin("full-suite", fullSuiteManifest)

	claudeJSONPath := filepath.Join(f.home, ".claude.json")
	codexTOMLPath := filepath.Join(f.home, ".codex", "config.toml")
	claudeSettingsPath := filepath.Join(f.home, ".claude", "settings.json")
	codexHooksPath := filepath.Join(f.home, ".codex", "hooks.json")

	origCodexTOML, _ := os.ReadFile(codexTOMLPath)
	origClaudeSettings, _ := os.ReadFile(claudeSettingsPath)
	origCodexHooks, _ := os.ReadFile(codexHooksPath)

	externalPayload := []byte("{\n  \"numStartups\": 999,\n  \"externalWrite\": true\n}\n")
	injected := errors.New("injected skills failure")

	mgr := f.manager()
	mgr.beforeStepApply = func(stepName string) error {
		if stepName == "skills" {
			// Simulate Claude Code concurrently overwriting ~/.claude.json right
			// after step 0 (mcp) and step 1 (hook-bundles) committed.
			if err := os.WriteFile(claudeJSONPath, externalPayload, 0o644); err != nil {
				return err
			}
			return injected
		}
		return nil
	}

	_, err := mgr.Apply(ApplyRequest{PluginID: "full-suite", Enabled: true})
	if err == nil {
		t.Fatal("expected error from failed skills step + rollback conflict")
	}
	if !errors.Is(err, injected) {
		t.Fatalf("error does not wrap injected apply error: %v", err)
	}
	if !strings.Contains(err.Error(), "refuse to overwrite concurrently changed config during rollback") {
		t.Fatalf("expected rollback refusal notice in error, got: %v", err)
	}

	// External edit to ~/.claude.json MUST be preserved intact.
	gotClaudeJSON, _ := os.ReadFile(claudeJSONPath)
	if !bytes.Equal(gotClaudeJSON, externalPayload) {
		t.Fatalf("rollback clobbered external edit to ~/.claude.json:\nwant: %s\ngot: %s", externalPayload, gotClaudeJSON)
	}

	// Every OTHER committed target MUST still have rolled back byte-for-byte!
	if got, _ := os.ReadFile(codexTOMLPath); !bytes.Equal(got, origCodexTOML) {
		t.Fatalf("~/.codex/config.toml was not rolled back:\n%s", got)
	}
	if got, _ := os.ReadFile(claudeSettingsPath); !bytes.Equal(got, origClaudeSettings) {
		t.Fatalf("~/.claude/settings.json was not rolled back:\n%s", got)
	}
	if got, _ := os.ReadFile(codexHooksPath); !bytes.Equal(got, origCodexHooks) {
		t.Fatalf("~/.codex/hooks.json was not rolled back:\n%s", got)
	}
	assertNotExists(t, filepath.Join(f.home, ".gemini", "config", "plugins", "skills-switch-guard"))
	assertNotExists(t, filepath.Join(f.home, ".pi", "agent", "extensions", "skills-switch-guard.ts"))
}

func TestConcurrentOverlappingPluginsNoDeadlockOrCorruption(t *testing.T) {
	f := newTestFixture(t)
	f.seedExistingClientConfigs()

	f.writePlugin("suite-1", `version: 1
id: suite-1
resources:
  skills:
    - id: local-shared/rtk/rtk
      scope: global
  mcp:
    - server: rtk-mcp
      scope: global
  hookBundles:
    - guard
  commands:
    - id: shared/global-cmd.md
      scope: global
`)
	f.writePlugin("suite-2", `version: 1
id: suite-2
resources:
  skills:
    - id: local-shared/common/common
      scope: global
  mcp:
    - server: common-mcp
      scope: global
  hookBundles:
    - claude-guard
  agents:
    - id: shared/reviewer.md
      scope: global
`)

	mgr := f.manager()
	const iterations = 6
	var wg sync.WaitGroup
	errs := make(chan error, 2)

	wg.Add(2)
	go func() {
		defer wg.Done()
		clients := []client.ID{client.Claude, client.Codex, client.Agy, client.Pi}
		for i := range iterations {
			if _, err := mgr.Apply(ApplyRequest{PluginID: "suite-1", Clients: clients, Enabled: i%2 == 0}); err != nil {
				errs <- fmt.Errorf("suite-1 iter %d: %w", i, err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		// Opposite client ordering to stress AB/BA lock acquisition order.
		clients := []client.ID{client.Pi, client.Agy, client.Codex, client.Claude}
		for i := range iterations {
			if _, err := mgr.Apply(ApplyRequest{PluginID: "suite-2", Clients: clients, Enabled: i%2 == 0}); err != nil {
				errs <- fmt.Errorf("suite-2 iter %d: %w", i, err)
				return
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Verify shared JSON config files remain valid JSON with unrelated keys intact.
	claudeData, err := os.ReadFile(filepath.Join(f.home, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(claudeData, &parsed); err != nil {
		t.Fatalf("~/.claude.json corrupted after concurrent apply: %v", err)
	}
	if parsed["numStartups"] != float64(42) {
		t.Fatalf("~/.claude.json lost numStartups: %+v", parsed["numStartups"])
	}
}
