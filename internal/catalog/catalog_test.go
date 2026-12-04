package catalog

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

func TestScaffoldLocalSkillProducesADiscoverableSkill(t *testing.T) {
	sourcesRoot := t.TempDir()

	// Standalone group named after the skill.
	dir, err := ScaffoldLocalSkill(sourcesRoot, "shared", "", "make-goal", "Draft a goal.")
	if err != nil {
		t.Fatalf("scaffold standalone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
		t.Fatalf("SKILL.md missing: %v", err)
	}

	// Grouped skill.
	if _, err := ScaffoldLocalSkill(sourcesRoot, "shared", "core", "review", ""); err != nil {
		t.Fatalf("scaffold grouped: %v", err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"local-shared/make-goal/make-goal", "local-shared/core/review"} {
		if _, ok := loaded.Skill(id); !ok {
			t.Fatalf("scaffolded skill %q is not discoverable", id)
		}
	}

	// Duplicate is refused.
	if _, err := ScaffoldLocalSkill(sourcesRoot, "shared", "", "make-goal", ""); err == nil {
		t.Fatal("scaffolding an existing skill must fail")
	}
	// Invalid name is refused.
	if _, err := ScaffoldLocalSkill(sourcesRoot, "shared", "", "bad name", ""); err == nil {
		t.Fatal("invalid skill name must fail")
	}
	// A traversal scope must not escape the local tree.
	if _, err := ScaffoldLocalSkill(sourcesRoot, "../../evil", "", "x", ""); err == nil {
		t.Fatal("path-traversal scope must be rejected")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(sourcesRoot), "evil")); !os.IsNotExist(err) {
		t.Fatal("scaffold wrote outside the resources tree")
	}
}

func TestLoadParsesStringFormPluginSkillsField(t *testing.T) {
	sourcesRoot := t.TempDir()
	base := filepath.Join(sourcesRoot, "vendor", "shared", "plugin")
	writeSkill(t, filepath.Join(base, "skills", "one"), "---\nname: one\ndescription: x.\n---\n")
	manifest := filepath.Join(base, ".claude-plugin", "plugin.json")
	if err := os.MkdirAll(filepath.Dir(manifest), 0o755); err != nil {
		t.Fatal(err)
	}
	// Real plugin manifests write "skills" as a string pointing at the skills dir,
	// not an array of paths.
	if err := os.WriteFile(manifest, []byte(`{"name":"plugin","skills":"./skills/"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	config := "version: 1\nsources:\n  vendor-shared/plugin:\n    branch: main\n"
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := loaded.Skill("vendor-shared/plugin/skills/one"); !ok {
		t.Fatal("string-form plugin.json skills field was not parsed")
	}
	source, _ := loaded.Source("vendor-shared/plugin")
	if source.DiscoveryStrategy != DiscoveryClaudePlugin {
		t.Fatalf("discovery strategy = %q, want claude-plugin", source.DiscoveryStrategy)
	}
}

func TestLoadRootWalksManifestlessVendorRepo(t *testing.T) {
	sourcesRoot := t.TempDir()
	base := filepath.Join(sourcesRoot, "vendor", "shared", "android-skills")
	// A curated skills repo with no manifest and no top-level skills/ dir, skills
	// nested by category at varying depths (github.com/android/skills shape).
	writeSkill(t, filepath.Join(base, "build", "agp", "agp-9-upgrade"), "---\nname: agp-9-upgrade\ndescription: x.\n---\n")
	writeSkill(t, filepath.Join(base, "jetpack-compose", "theming", "styles"), "---\nname: styles\ndescription: x.\n---\n")
	config := "version: 1\nsources:\n  vendor-shared/android-skills:\n    branch: main\n"
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{
		"vendor-shared/android-skills/build/agp/agp-9-upgrade",
		"vendor-shared/android-skills/jetpack-compose/theming/styles",
	} {
		if _, ok := loaded.Skill(id); !ok {
			t.Fatalf("manifest-less vendor repo did not root-walk to %q", id)
		}
	}
	source, _ := loaded.Source("vendor-shared/android-skills")
	if source.DiscoveryStrategy != DiscoveryRootWalk {
		t.Fatalf("discovery strategy = %q, want root-walk", source.DiscoveryStrategy)
	}
}

func TestLoadExpandsContainerSkillPathIntoNestedSkills(t *testing.T) {
	sourcesRoot := t.TempDir()
	base := filepath.Join(sourcesRoot, "vendor", "shared", "android-cc-plugin")
	// A GitHub/GitLab tree URL commonly points at a plugin directory (a manifest
	// plus a skills/ tree), not a single leaf skill. Registering that directory
	// as an explicit skillPath must expand to the skills beneath it.
	writeSkill(t, filepath.Join(base, "plugins", "android-debug-tools", "skills", "adb-logcat"), "---\nname: adb-logcat\ndescription: Tail logcat.\n---\n")
	writeSkill(t, filepath.Join(base, "plugins", "android-debug-tools", "skills", "adb-input"), "---\nname: adb-input\ndescription: Send input.\n---\n")
	manifest := filepath.Join(base, "plugins", "android-debug-tools", ".claude-plugin", "plugin.json")
	if err := os.MkdirAll(filepath.Dir(manifest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, []byte(`{"name":"android-debug-tools"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// An unrelated plugin that must NOT be discovered when the skillPath scopes to
	// android-debug-tools only.
	writeSkill(t, filepath.Join(base, "plugins", "other-plugin", "skills", "unrelated"), "---\nname: unrelated\ndescription: nope.\n---\n")

	config := "version: 1\nsources:\n  vendor-shared/android-cc-plugin:\n    branch: main\n    skillPaths:\n      - plugins/android-debug-tools\n"
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{
		"vendor-shared/android-cc-plugin/plugins/android-debug-tools/skills/adb-logcat",
		"vendor-shared/android-cc-plugin/plugins/android-debug-tools/skills/adb-input",
	} {
		if _, ok := loaded.Skill(id); !ok {
			t.Fatalf("container skillPath did not expand to %q", id)
		}
	}
	if _, ok := loaded.Skill("vendor-shared/android-cc-plugin/plugins/other-plugin/skills/unrelated"); ok {
		t.Fatal("skillPath scoping leaked an unrelated plugin's skill")
	}
}

func TestLoadDiscoversSourceGroupsAndAppliesCompatibilityOverrides(t *testing.T) {
	sourcesRoot := t.TempDir()
	writeSkill(t, filepath.Join(sourcesRoot, "local", "shared", "codex-tools", "codex-dynamic-workflows"), `---
name: codex-dynamic-workflows
description: Run Codex-native workflows.
---
`)
	writeSkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "worktrunk", "skills", "worktrunk"), `---
name: worktrunk
description: Manage worktrees with Worktrunk.
---
`)
	writeSkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "worktrunk", "skills", "wt-switch-create"), `---
name: wt-switch-create
description: Create and switch worktrees.
---
`)

	config := `version: 1
defaults:
  targets: [codex, claude]
overrides:
  local-shared/codex-tools/codex-dynamic-workflows:
    targets: [codex]
    reason: Requires Codex goal and collaboration tools.
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if got, want := len(loaded.Sources), 2; got != want {
		t.Fatalf("source count = %d, want %d", got, want)
	}

	worktrunk, ok := loaded.Skill("vendor-shared/worktrunk/skills/worktrunk")
	if !ok {
		t.Fatal("worktrunk skill was not discovered")
	}
	if !worktrunk.Supports(ClientCodex) || !worktrunk.Supports(ClientClaude) {
		t.Fatalf("worktrunk targets = %v, want all clients", worktrunk.Targets)
	}

	dynamic, ok := loaded.Skill("local-shared/codex-tools/codex-dynamic-workflows")
	if !ok {
		t.Fatal("codex-dynamic-workflows skill was not discovered")
	}
	if !dynamic.Supports(ClientCodex) || dynamic.Supports(ClientClaude) {
		t.Fatalf("codex-dynamic-workflows targets = %v, want codex only", dynamic.Targets)
	}
	if got, want := dynamic.CompatibilityReason, "Requires Codex goal and collaboration tools."; got != want {
		t.Fatalf("compatibility reason = %q, want %q", got, want)
	}
}

func TestLoadDiscoversSharedAndClientOnlyLocalSources(t *testing.T) {
	sourcesRoot := t.TempDir()
	writeSkill(t, filepath.Join(sourcesRoot, "local", "shared", "base", "portable"), `---
name: portable
description: Runs in every registered client.
---
`)
	writeSkill(t, filepath.Join(sourcesRoot, "local", "codex", "tools", "codex-workflow"), `---
name: codex-workflow
description: Uses Codex-native workflow APIs.
---
`)
	writeSkill(t, filepath.Join(sourcesRoot, "local", "pi", "tools", "pi-workflow"), `---
name: pi-workflow
description: Uses Pi-native workflow APIs.
---
`)

	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"pi": {ProjectSkillsDir: ".pi/skills"},
	})
	if err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, registry)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	portable, ok := loaded.Skill("local-shared/base/portable")
	if !ok {
		t.Fatal("shared local skill was not discovered")
	}
	for _, target := range []Client{ClientCodex, ClientClaude, Client("pi")} {
		if !portable.Supports(target) {
			t.Fatalf("portable does not support %s: %v", target, portable.Targets)
		}
	}

	codexWorkflow, ok := loaded.Skill("local-codex-only/tools/codex-workflow")
	if !ok {
		t.Fatal("Codex-only local skill was not discovered")
	}
	if !codexWorkflow.Supports(ClientCodex) || codexWorkflow.Supports(ClientClaude) || codexWorkflow.Supports(Client("pi")) {
		t.Fatalf("codex-workflow targets = %v, want codex only", codexWorkflow.Targets)
	}

	piWorkflow, ok := loaded.Skill("local-pi-only/tools/pi-workflow")
	if !ok {
		t.Fatal("Pi-only local skill was not discovered")
	}
	if !piWorkflow.Supports(Client("pi")) || piWorkflow.Supports(ClientCodex) {
		t.Fatalf("pi-workflow targets = %v, want pi only", piWorkflow.Targets)
	}

	piSource, ok := loaded.Source("local-pi-only/tools")
	if !ok {
		t.Fatal("logical local-pi-only/tools source was not discovered")
	}
	if piSource.Kind != SourceLocal || piSource.Scope != "pi" {
		t.Fatalf("pi source = kind %q scope %q", piSource.Kind, piSource.Scope)
	}
}

func TestLoadDiscoversLocalGroupsAsSeparateSources(t *testing.T) {
	sourcesRoot := t.TempDir()
	// Nested group: skills live one level under the group directory.
	writeSkill(t, filepath.Join(sourcesRoot, "local", "shared", "core", "design"), `---
name: design
description: Design philosophy.
---
`)
	writeSkill(t, filepath.Join(sourcesRoot, "local", "shared", "core", "discipline"), `---
name: discipline
description: Coding discipline.
---
`)
	// Bare-root group: the group directory is itself a single skill, so the
	// trailing segment doubles, matching vendor root-level skills.
	writeSkill(t, filepath.Join(sourcesRoot, "local", "shared", "make-goal"), `---
name: make-goal
description: A standalone skill group.
---
`)
	// Manifest-registered group: a .claude-plugin/plugin.json marks the group;
	// skills stay flat under the group root and are still discovered by the
	// root-walk fallback.
	writeSkill(t, filepath.Join(sourcesRoot, "local", "shared", "android", "compose"), `---
name: compose
description: Compose component generator.
---
`)
	writeJSON(t, filepath.Join(sourcesRoot, "local", "shared", "android", ".claude-plugin", "plugin.json"), `{"name": "android"}`)

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	for _, id := range []string{"local-shared/core", "local-shared/make-goal", "local-shared/android"} {
		source, ok := loaded.Source(id)
		if !ok {
			t.Fatalf("local group source %q was not discovered", id)
		}
		if source.Kind != SourceLocal || source.Scope != "shared" {
			t.Fatalf("source %q = kind %q scope %q, want local/shared", id, source.Kind, source.Scope)
		}
	}

	for _, id := range []string{
		"local-shared/core/design",
		"local-shared/core/discipline",
		"local-shared/make-goal/make-goal",
		"local-shared/android/compose",
	} {
		if _, ok := loaded.Skill(id); !ok {
			t.Fatalf("skill %q was not discovered", id)
		}
	}
}

func TestRemoveLocalResourceDeletesGroupAndSkillButGuardsScopeRoot(t *testing.T) {
	sourcesRoot := t.TempDir()
	writeSkill(t, filepath.Join(sourcesRoot, "local", "shared", "core", "design"), `---
name: design
description: Design philosophy.
---
`)
	writeSkill(t, filepath.Join(sourcesRoot, "local", "shared", "core", "discipline"), `---
name: discipline
description: Coding discipline.
---
`)

	// Removing a single skill leaves the group and its siblings intact.
	skillDir := filepath.Join(sourcesRoot, "local", "shared", "core", "design")
	if err := RemoveLocalResource(sourcesRoot, skillDir); err != nil {
		t.Fatalf("remove local skill: %v", err)
	}
	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		t.Fatalf("skill directory still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sourcesRoot, "local", "shared", "core", "discipline", "SKILL.md")); err != nil {
		t.Fatalf("sibling skill was removed: %v", err)
	}

	// Removing the group removes the whole directory.
	groupDir := filepath.Join(sourcesRoot, "local", "shared", "core")
	if err := RemoveLocalResource(sourcesRoot, groupDir); err != nil {
		t.Fatalf("remove local group: %v", err)
	}
	if _, err := os.Stat(groupDir); !os.IsNotExist(err) {
		t.Fatalf("group directory still present: %v", err)
	}

	// A scope root and any path outside the local tree are refused.
	scopeRoot := filepath.Join(sourcesRoot, "local", "shared")
	if err := RemoveLocalResource(sourcesRoot, scopeRoot); err == nil {
		t.Fatal("removing a scope root must be refused")
	}
	if _, err := os.Stat(scopeRoot); err != nil {
		t.Fatalf("scope root was removed despite guard: %v", err)
	}
	if err := RemoveLocalResource(sourcesRoot, filepath.Join(sourcesRoot, "vendor", "shared", "x")); err == nil {
		t.Fatal("removing a vendor path must be refused")
	}
}

func TestLoadDiscoversClientScopedVendorSource(t *testing.T) {
	sourcesRoot := t.TempDir()
	writeSkill(t, filepath.Join(sourcesRoot, "vendor", "pi", "pi-labs", "pi-tools", "skills", "pi-tool"), `---
name: pi-tool
description: Uses Pi-native APIs.
---
`)
	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"pi": {ProjectSkillsDir: ".pi/skills"},
	})
	if err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, registry)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	skill, ok := loaded.Skill("vendor-pi-only/pi-labs/pi-tools/skills/pi-tool")
	if !ok {
		t.Fatal("Pi-only vendor skill was not discovered")
	}
	if !skill.Supports(Client("pi")) || skill.Supports(ClientCodex) || skill.Supports(ClientClaude) {
		t.Fatalf("pi-tool targets = %v, want pi only", skill.Targets)
	}
	source, ok := loaded.Source("vendor-pi-only/pi-labs/pi-tools")
	if !ok || source.Kind != SourceVendor || source.Scope != "pi" {
		t.Fatalf("Pi vendor source = %#v", source)
	}
}

func TestLoadRejectsLegacyAndUnknownSourceScopes(t *testing.T) {
	tests := []struct {
		name string
		path []string
		want string
	}{
		{name: "legacy", path: []string{"local-shared", "example"}, want: "legacy source root"},
		{name: "unknown local client", path: []string{"local", "ghost", "example"}, want: `unknown client "ghost"`},
		{name: "unknown vendor client", path: []string{"vendor", "ghost", "repo", "example"}, want: `unknown client "ghost"`},
		{name: "unknown archived client", path: []string{"archived", "ghost", "repo", "example"}, want: `unknown client "ghost"`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sourcesRoot := t.TempDir()
			parts := append([]string{sourcesRoot}, test.path...)
			writeSkill(t, filepath.Join(parts...), `---
name: example
description: Invalid local source fixture.
---
`)

			_, err := Load(sourcesRoot, client.DefaultRegistry())
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Load() error = %v, want substring %q", err, test.want)
			}
		})
	}
}

func TestLoadRecoversFrontmatterWithAnUnquotedColonInTheDescription(t *testing.T) {
	sourcesRoot := t.TempDir()
	// A very common real-world skill: the description contains an unquoted ':'
	// (e.g. a "word: word" phrase), which strict YAML rejects. It must still be
	// discovered with its name and full description intact — no metadata issue.
	writeSkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "repo", "skills", "reader"), "---\nname: reader\ndescription: Read a doc. Trigger on a link — including a bare URL: providing it is the request.\n---\n")
	config := "version: 1\nsources:\n  vendor-shared/repo:\n    branch: main\n"
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	skill, ok := loaded.Skill("vendor-shared/repo/skills/reader")
	if !ok {
		t.Fatal("skill with an unquoted-colon description was not discovered")
	}
	if skill.MetadataIssue != "" {
		t.Fatalf("recoverable frontmatter reported a metadata issue: %q", skill.MetadataIssue)
	}
	if skill.Name != "reader" || !strings.Contains(skill.Description, "bare URL: providing it") {
		t.Fatalf("recovered fields wrong: name=%q description=%q", skill.Name, skill.Description)
	}
}

func TestLoadDegradesMalformedArchivedFrontmatterWithoutBlockingCatalog(t *testing.T) {
	sourcesRoot := t.TempDir()
	writeSkill(t, filepath.Join(sourcesRoot, "local", "shared", "active", "healthy"), `---
name: healthy
description: Active Skill remains available.
---
`)
	// Tab-indented frontmatter is invalid YAML and carries no recoverable
	// top-level name/description, so it degrades to a metadata issue.
	writeSkill(t, filepath.Join(sourcesRoot, "archived", "shared", "legacy", "broken"), "---\n\tbad: value\n---\n")

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if _, ok := loaded.Skill("local-shared/active/healthy"); !ok {
		t.Fatal("healthy active Skill was not discovered")
	}
	broken, ok := loaded.Skill("archived-shared/legacy/broken")
	if !ok {
		t.Fatal("malformed archived Skill was not retained")
	}
	if broken.MetadataIssue == "" {
		t.Fatal("malformed archived Skill does not expose its metadata issue")
	}
	archived, ok := loaded.Source("archived-shared/legacy")
	if !ok || !archived.IsArchived() {
		t.Fatalf("archived source = %#v", archived)
	}
}

func TestLoadRejectsUnsafeActiveSkillNameAndDegradesArchivedName(t *testing.T) {
	t.Run("active", func(t *testing.T) {
		sourcesRoot := t.TempDir()
		writeSkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "unsafe", "skills", "escape"), `---
name: ../../escape
description: Must not control the projection path.
---
`)

		loaded, err := Load(sourcesRoot, client.DefaultRegistry())
		if err != nil {
			t.Fatalf("Load() error = %v, want the unsafe name isolated to its own source", err)
		}
		assertSourceIsolated(t, loaded, "vendor-shared/unsafe/skills", `invalid skill name "../../escape"`)
		if _, ok := loaded.Skill("vendor-shared/unsafe/skills/escape"); ok {
			t.Fatal("skill with an unsafe name entered the catalog and could reach a projection path")
		}
	})

	t.Run("archived", func(t *testing.T) {
		sourcesRoot := t.TempDir()
		writeSkill(t, filepath.Join(sourcesRoot, "archived", "shared", "legacy", "escape"), `---
name: ../../escape
description: Retain as reference-only metadata.
---
`)

		loaded, err := Load(sourcesRoot, client.DefaultRegistry())
		if err != nil {
			t.Fatal(err)
		}
		skill, ok := loaded.Skill("archived-shared/legacy/escape")
		if !ok {
			t.Fatal("archived skill was not retained")
		}
		if skill.Name != "escape" || !strings.Contains(skill.MetadataIssue, "invalid skill name") {
			t.Fatalf("archived skill = name %q issue %q", skill.Name, skill.MetadataIssue)
		}
	})
}

func TestLoadUsesFirstAvailableDiscoveryStrategyAndOnlyDeclaredSkills(t *testing.T) {
	sourcesRoot := t.TempDir()
	vendorRoot := filepath.Join(sourcesRoot, "vendor", "shared", "mixed")
	writeSkill(t, filepath.Join(vendorRoot, "skills", "registered"), `---
name: registered
description: Declared by the preferred plugin manifest.
---
`)
	writeSkill(t, filepath.Join(vendorRoot, "skills", "unregistered"), `---
name: unregistered
description: Present on disk but not registered.
---
`)
	writeSkill(t, filepath.Join(vendorRoot, "plugins", "codex", "skills", "codex-only"), `---
name: codex-only
description: Declared by a lower-priority marketplace.
---
`)
	writeJSON(t, filepath.Join(vendorRoot, ".claude-plugin", "plugin.json"), `{
  "name": "mixed",
  "skills": ["./skills/registered"]
}`)
	writeJSON(t, filepath.Join(vendorRoot, ".agents", "plugins", "marketplace.json"), `{
  "name": "mixed",
  "plugins": [{
    "name": "codex",
    "source": {"source": "local", "path": "./plugins/codex"}
  }]
}`)
	config := `version: 1
sources:
  vendor-shared/mixed:
    discoveryPriority:
      - claude-plugin
      - agents-marketplace
      - skills-dir
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if _, ok := loaded.Skill("vendor-shared/mixed/skills/registered"); !ok {
		t.Fatal("manifest-declared skill was not discovered")
	}
	for _, id := range []string{
		"vendor-shared/mixed/skills/unregistered",
		"vendor-shared/mixed/plugins/codex/skills/codex-only",
	} {
		if _, ok := loaded.Skill(id); ok {
			t.Fatalf("lower-authority skill %q was discovered", id)
		}
	}
}

func TestLoadUsesExplicitSkillPathsAsAuthoritativeVendorRegistration(t *testing.T) {
	sourcesRoot := t.TempDir()
	vendorRoot := filepath.Join(sourcesRoot, "vendor", "shared", "spellbook")
	writeSkill(t, filepath.Join(vendorRoot, "skills", "codebase-audit"), `---
name: codebase-audit
description: Registered explicitly.
---
`)
	writeSkill(t, filepath.Join(vendorRoot, "skills", "unrelated"), `---
name: unrelated
description: Present in the repository but not registered.
---
`)
	config := `version: 1
sources:
  vendor-shared/spellbook:
    branch: main
    skillPaths:
      - skills/codebase-audit
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if _, ok := loaded.Skill("vendor-shared/spellbook/skills/codebase-audit"); !ok {
		t.Fatal("explicitly registered skill was not discovered")
	}
	if _, ok := loaded.Skill("vendor-shared/spellbook/skills/unrelated"); ok {
		t.Fatal("unregistered skill was discovered")
	}
	source, ok := loaded.Source("vendor-shared/spellbook")
	if !ok {
		t.Fatal("spellbook source was not discovered")
	}
	if source.DiscoveryStrategy != DiscoveryExplicit {
		t.Fatalf("discovery strategy = %q, want %q", source.DiscoveryStrategy, DiscoveryExplicit)
	}
	if got, want := source.SkillPaths, []string{"skills/codebase-audit"}; len(got) != 1 || got[0] != want[0] {
		t.Fatalf("skill paths = %v, want %v", got, want)
	}

	plan, err := PlanVendorDiscovery(vendorRoot, nil, source.SkillPaths)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.SparsePaths, []string{"skills/codebase-audit"}; len(got) != 1 || got[0] != want[0] {
		t.Fatalf("sparse paths = %v, want %v", got, want)
	}
}

func TestPlanVendorDiscoveryAllowsExplicitRootSkillWithoutSparseCheckout(t *testing.T) {
	vendorRoot := t.TempDir()
	writeSkill(t, vendorRoot, `---
name: root-skill
description: The repository root is the Skill directory.
---
`)

	plan, err := PlanVendorDiscovery(vendorRoot, nil, []string{"."})
	if err != nil {
		t.Fatalf("PlanVendorDiscovery() error = %v", err)
	}
	if plan.Strategy != DiscoveryExplicit {
		t.Fatalf("strategy = %q, want %q", plan.Strategy, DiscoveryExplicit)
	}
	if len(plan.SparsePaths) != 0 {
		t.Fatalf("sparse paths = %v, want full root checkout", plan.SparsePaths)
	}
}

func TestLoadDiscoversSkillsFromAgentsMarketplacePluginSources(t *testing.T) {
	sourcesRoot := t.TempDir()
	vendorRoot := filepath.Join(sourcesRoot, "vendor", "shared", "worktrunk")
	writeSkill(t, filepath.Join(vendorRoot, "skills", "distribution-copy"), `---
name: distribution-copy
description: A root copy that is outside the selected marketplace.
---
`)
	writeSkill(t, filepath.Join(vendorRoot, "plugins", "worktrunk", "skills", "worktrunk"), `---
name: worktrunk
description: Registered through the Codex marketplace.
---
`)
	writeSkill(t, filepath.Join(vendorRoot, "plugins", "worktrunk", "skills", "wt-switch-create"), `---
name: wt-switch-create
description: Registered through the Codex marketplace.
---
`)
	writeJSON(t, filepath.Join(vendorRoot, ".agents", "plugins", "marketplace.json"), `{
  "name": "worktrunk",
  "plugins": [{
    "name": "worktrunk",
    "source": {"source": "local", "path": "./plugins/worktrunk"}
  }]
}`)
	writeJSON(t, filepath.Join(vendorRoot, "plugins", "worktrunk", ".codex-plugin", "plugin.json"), `{
  "name": "worktrunk"
}`)
	config := `version: 1
sources:
  vendor-shared/worktrunk:
    discoveryPriority: [agents-marketplace, skills-dir]
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	for _, id := range []string{
		"vendor-shared/worktrunk/plugins/worktrunk/skills/worktrunk",
		"vendor-shared/worktrunk/plugins/worktrunk/skills/wt-switch-create",
	} {
		if _, ok := loaded.Skill(id); !ok {
			t.Fatalf("marketplace skill %q was not discovered", id)
		}
	}
	if _, ok := loaded.Skill("vendor-shared/worktrunk/skills/distribution-copy"); ok {
		t.Fatal("lower-priority root skills directory was discovered")
	}
	source, ok := loaded.Source("vendor-shared/worktrunk")
	if !ok {
		t.Fatal("worktrunk source was not discovered")
	}
	if got, want := source.DiscoveryStrategy, DiscoveryAgentsMarketplace; got != want {
		t.Fatalf("discovery strategy = %q, want %q", got, want)
	}
	plan, err := PlanVendorDiscovery(vendorRoot, source.DiscoveryPriority, nil)
	if err != nil {
		t.Fatalf("PlanVendorDiscovery() error = %v", err)
	}
	wantSparsePaths := []string{
		".agents/plugins",
		"plugins/worktrunk/.codex-plugin",
		"plugins/worktrunk/skills",
	}
	if len(plan.SparsePaths) != len(wantSparsePaths) {
		t.Fatalf("sparse paths = %v, want %v", plan.SparsePaths, wantSparsePaths)
	}
	for index, want := range wantSparsePaths {
		if got := plan.SparsePaths[index]; got != want {
			t.Fatalf("sparse path[%d] = %q, want %q", index, got, want)
		}
	}
}

func TestLoadFallsBackPastUnusableAgentsMarketplaceManifest(t *testing.T) {
	sourcesRoot := t.TempDir()
	vendorRoot := filepath.Join(sourcesRoot, "vendor", "shared", "ponytail")
	writeSkill(t, filepath.Join(vendorRoot, "skills", "ponytail"), `---
name: ponytail
description: Reachable through the Claude marketplace manifest.
---
`)
	// A Codex-style marketplace whose plugin source is a git URL (as published
	// by e.g. DietrichGebert/ponytail); this strategy cannot interpret it.
	writeJSON(t, filepath.Join(vendorRoot, ".agents", "plugins", "marketplace.json"), `{
  "name": "ponytail",
  "plugins": [{
    "name": "ponytail",
    "source": {"source": "url", "url": "https://example.com/ponytail.git", "ref": "main"}
  }]
}`)
	writeJSON(t, filepath.Join(vendorRoot, ".claude-plugin", "marketplace.json"), `{
  "name": "ponytail",
  "plugins": [{"name": "ponytail", "source": "./"}]
}`)
	writeJSON(t, filepath.Join(vendorRoot, ".claude-plugin", "plugin.json"), `{
  "name": "ponytail"
}`)
	config := `version: 1
sources:
  vendor-shared/ponytail:
    branch: main
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if _, ok := loaded.Skill("vendor-shared/ponytail/skills/ponytail"); !ok {
		t.Fatal("skill behind the fallback strategy was not discovered")
	}
	source, ok := loaded.Source("vendor-shared/ponytail")
	if !ok {
		t.Fatal("ponytail source was not discovered")
	}
	if got, want := source.DiscoveryStrategy, DiscoveryClaudeMarketplace; got != want {
		t.Fatalf("discovery strategy = %q, want %q", got, want)
	}

	plan, err := PlanVendorDiscovery(vendorRoot, source.DiscoveryPriority, nil)
	if err != nil {
		t.Fatalf("PlanVendorDiscovery() error = %v", err)
	}
	if got, want := plan.Strategy, DiscoveryClaudeMarketplace; got != want {
		t.Fatalf("plan strategy = %q, want %q", got, want)
	}
}

func TestLoadSurfacesUnusableManifestWhenNoStrategyMatches(t *testing.T) {
	sourcesRoot := t.TempDir()
	vendorRoot := filepath.Join(sourcesRoot, "vendor", "shared", "broken")
	// A loose skill that a silent skip would incorrectly surface via root-walk.
	writeSkill(t, filepath.Join(vendorRoot, "extras", "loose"), `---
name: loose
description: Must stay undiscovered while the sole manifest is unusable.
---
`)
	writeJSON(t, filepath.Join(vendorRoot, ".agents", "plugins", "marketplace.json"), `{
  "name": "broken",
  "plugins": [{
    "name": "broken",
    "source": {"source": "url", "url": "https://example.com/broken.git"}
  }]
}`)
	config := `version: 1
sources:
  vendor-shared/broken:
    branch: main
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v, want the unusable manifest isolated to its own source", err)
	}
	assertSourceIsolated(t, loaded, "vendor-shared/broken", `unsupported source type "url"`)
}

func TestPlanVendorDiscoverySurfacesUnusableManifestWhenNoStrategyMatches(t *testing.T) {
	vendorRoot := t.TempDir()
	writeJSON(t, filepath.Join(vendorRoot, ".agents", "plugins", "marketplace.json"), `{
  "name": "broken",
  "plugins": [{
    "name": "broken",
    "source": {"source": "url", "url": "https://example.com/broken.git"}
  }]
}`)

	_, err := PlanVendorDiscovery(vendorRoot, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `unsupported source type "url"`) {
		t.Fatalf("PlanVendorDiscovery() error = %v, want unsupported source type", err)
	}
}

func TestPlanVendorDiscoveryReturnsOnlyRequiredSparsePaths(t *testing.T) {
	vendorRoot := t.TempDir()
	writeSkill(t, filepath.Join(vendorRoot, "skills", "registered"), `---
name: registered
description: Registered by manifest.
---
`)
	writeSkill(t, filepath.Join(vendorRoot, "skills", "unregistered"), `---
name: unregistered
description: Not registered by manifest.
---
`)
	writeJSON(t, filepath.Join(vendorRoot, ".claude-plugin", "plugin.json"), `{
  "name": "sparse",
  "skills": ["./skills/registered"]
}`)

	plan, err := PlanVendorDiscovery(vendorRoot, []DiscoveryStrategy{
		DiscoveryClaudePlugin,
		DiscoverySkillsDir,
	}, nil)
	if err != nil {
		t.Fatalf("PlanVendorDiscovery() error = %v", err)
	}
	if got, want := plan.Strategy, DiscoveryClaudePlugin; got != want {
		t.Fatalf("strategy = %q, want %q", got, want)
	}
	wantPaths := []string{".claude-plugin", "skills/registered"}
	if len(plan.SparsePaths) != len(wantPaths) {
		t.Fatalf("sparse paths = %v, want %v", plan.SparsePaths, wantPaths)
	}
	for index, want := range wantPaths {
		if got := plan.SparsePaths[index]; got != want {
			t.Fatalf("sparse path[%d] = %q, want %q", index, got, want)
		}
	}
}

func TestLoadTreatsExplicitEmptyPluginSkillsAsAuthoritative(t *testing.T) {
	sourcesRoot := t.TempDir()
	vendorRoot := filepath.Join(sourcesRoot, "vendor", "shared", "empty")
	writeSkill(t, filepath.Join(vendorRoot, "skills", "must-stay-hidden"), `---
name: must-stay-hidden
description: Not registered by the plugin.
---
`)
	writeJSON(t, filepath.Join(vendorRoot, ".claude-plugin", "plugin.json"), `{
  "name": "empty",
  "skills": []
}`)
	config := `version: 1
sources:
  vendor-shared/empty:
    discoveryPriority: [claude-plugin, skills-dir]
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if _, ok := loaded.Skill("vendor-shared/empty/skills/must-stay-hidden"); ok {
		t.Fatal("explicit empty registration fell back to the skills directory")
	}
}

func TestLoadRejectsManifestSkillSymlinkOutsideSource(t *testing.T) {
	sourcesRoot := t.TempDir()
	vendorRoot := filepath.Join(sourcesRoot, "vendor", "shared", "unsafe")
	outside := filepath.Join(t.TempDir(), "outside")
	writeSkill(t, outside, `---
name: outside
description: Must not escape the source boundary.
---
`)
	if err := os.MkdirAll(filepath.Join(vendorRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(vendorRoot, "skills", "outside")); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(vendorRoot, ".claude-plugin", "plugin.json"), `{
  "name": "unsafe",
  "skills": ["./skills/outside"]
}`)
	config := `version: 1
sources:
  vendor-shared/unsafe:
    discoveryPriority: [claude-plugin]
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v, want the boundary violation isolated to its own source", err)
	}
	assertSourceIsolated(t, loaded, "vendor-shared/unsafe", "symlink target escapes source root")
}

func TestLoadMarksArchivedSourcesAndLoadsVendorUpdatePolicy(t *testing.T) {
	sourcesRoot := t.TempDir()
	writeSkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "worktrunk", "skills", "worktrunk"), `---
name: worktrunk
description: Manage worktrees with Worktrunk.
---
`)
	writeSkill(t, filepath.Join(sourcesRoot, "archived", "shared", "waza", "read"), `---
name: waza-read
description: Archived reference material.
---
`)
	config := `version: 1
sources:
  vendor-shared/worktrunk:
    branch: main
    sparsePaths: [skills]
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	worktrunk, ok := loaded.Source("vendor-shared/worktrunk")
	if !ok {
		t.Fatal("vendor-shared/worktrunk source was not discovered")
	}
	if got, want := worktrunk.Branch, "main"; got != want {
		t.Fatalf("branch = %q, want %q", got, want)
	}
	if got, want := worktrunk.SparsePaths, []string{"skills"}; len(got) != 1 || got[0] != want[0] {
		t.Fatalf("sparse paths = %v, want %v", got, want)
	}
	if got, want := worktrunk.DiscoveryStrategy, DiscoverySkillsDir; got != want {
		t.Fatalf("discovery strategy = %q, want %q", got, want)
	}
	plan, err := PlanVendorDiscovery(worktrunk.Path, worktrunk.DiscoveryPriority, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.SparsePaths, []string{"skills"}; len(got) != 1 || got[0] != want[0] {
		t.Fatalf("derived sparse paths = %v, want %v", got, want)
	}

	archived, ok := loaded.Source("archived-shared/waza")
	if !ok {
		t.Fatal("archived-shared/waza source was not discovered")
	}
	if !archived.IsArchived() {
		t.Fatal("archived-shared/waza was not marked archived")
	}
}

func TestLoadRegistersConfiguredClientAndIncludesItInDefaultTargets(t *testing.T) {
	sourcesRoot := t.TempDir()
	writeSkill(t, filepath.Join(sourcesRoot, "local", "shared", "base", "portable"), `---
name: portable
description: Works with every registered client.
---
`)
	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"pi": {ProjectSkillsDir: ".pi/skills"},
	})
	if err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, registry)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Clients.Has(Client("pi")) {
		t.Fatal("configured pi client was not registered")
	}
	skill, ok := loaded.Skill("local-shared/base/portable")
	if !ok {
		t.Fatal("portable skill was not discovered")
	}
	if !skill.Supports(Client("pi")) {
		t.Fatalf("portable targets = %v, want pi included by default", skill.Targets)
	}
}

func TestLoadRejectsClientRegistryFieldsInSkillCatalog(t *testing.T) {
	sourcesRoot := t.TempDir()
	config := "version: 1\nclients:\n  pi:\n    projectSkillsDir: .pi/skills\n"
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Load(sourcesRoot, client.DefaultRegistry())
	if err == nil || !strings.Contains(err.Error(), "field clients not found") {
		t.Fatalf("Load() error = %v, want client registry rejection", err)
	}
}

func TestLoadRejectsMultipleSkillCatalogDocuments(t *testing.T) {
	sourcesRoot := t.TempDir()
	config := "version: 1\n---\nversion: 1\n"
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Load(sourcesRoot, client.DefaultRegistry())
	if err == nil || !strings.Contains(err.Error(), "multiple YAML documents") {
		t.Fatalf("Load() error = %v, want multiple-document rejection", err)
	}
}

// assertSourceIsolated checks that a source failed its scan without taking the
// catalog down with it: it stays listable and removable, says why, and exposes
// no skills, so nothing that failed validation can reach a projection path.
func assertSourceIsolated(t *testing.T, loaded Catalog, id, wantDetail string) {
	t.Helper()
	for _, source := range loaded.Sources {
		if source.ID != id {
			continue
		}
		if source.Availability != SourceDiscoveryFailed {
			t.Fatalf("source %s availability = %q, want %q", id, source.Availability, SourceDiscoveryFailed)
		}
		if !strings.Contains(source.AvailabilityDetail, wantDetail) {
			t.Fatalf("source %s detail = %q, want it to contain %q", id, source.AvailabilityDetail, wantDetail)
		}
		if len(source.Skills) != 0 {
			t.Fatalf("source %s exposed %d skills; a failed scan must expose none", id, len(source.Skills))
		}
		return
	}
	t.Fatalf("source %s missing from catalog; a failed source must stay listable and removable", id)
}

func writeSkill(t *testing.T, dir, contents string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeJSON(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestLoadDiscoversOwnerQualifiedAndLegacyVendorSources covers both vendor
// layouts at once: repositories added under an owner level are distinct sources
// even when they share a repository name, while a checkout registered before the
// owner level existed keeps its bare name.
func TestLoadDiscoversOwnerQualifiedAndLegacyVendorSources(t *testing.T) {
	sourcesRoot := t.TempDir()
	writeSkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "lencx", "skills", "skills", "lencx-tool"),
		"---\nname: lencx-tool\ndescription: x.\n---\n")
	writeSkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "markdown-viewer", "skills", "skills", "markdown-tool"),
		"---\nname: markdown-tool\ndescription: x.\n---\n")
	// A pre-owner-level checkout: registered under its bare repository name and
	// holding a subdirectory that must not be read as a repository.
	writeSkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "worktrunk-skills", "skills", "worktrunk"),
		"---\nname: worktrunk\ndescription: x.\n---\n")
	config := "version: 1\nsources:\n  vendor-shared/worktrunk-skills:\n    branch: main\n"
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	for id, skillID := range map[string]string{
		"vendor-shared/lencx/skills":           "vendor-shared/lencx/skills/skills/lencx-tool",
		"vendor-shared/markdown-viewer/skills": "vendor-shared/markdown-viewer/skills/skills/markdown-tool",
		"vendor-shared/worktrunk-skills":       "vendor-shared/worktrunk-skills/skills/worktrunk",
	} {
		source, ok := loaded.Source(id)
		if !ok {
			t.Fatalf("vendor source %q was not discovered", id)
		}
		if source.Kind != SourceVendor || source.Scope != "shared" {
			t.Fatalf("source %q = %#v, want a shared vendor source", id, source)
		}
		if _, ok := loaded.Skill(skillID); !ok {
			t.Fatalf("skill %q was not discovered", skillID)
		}
	}
	// The owner level is a namespace, never a source of its own.
	if _, ok := loaded.Source("vendor-shared/lencx"); ok {
		t.Fatal("owner directory was discovered as a source")
	}
}

// TestLoadTreatsUninitializedVendorCheckoutAsARepository proves an empty
// directory — an uninitialized submodule — is reported as its own missing source
// rather than mistaken for an owner that holds no repositories.
func TestLoadTreatsUninitializedVendorCheckoutAsARepository(t *testing.T) {
	sourcesRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(sourcesRoot, "vendor", "shared", "owner", "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	source, ok := loaded.Source("vendor-shared/owner/repo")
	if !ok {
		t.Fatal("uninitialized vendor checkout was not discovered")
	}
	if len(source.Skills) != 0 {
		t.Fatalf("uninitialized checkout skills = %#v, want none", source.Skills)
	}
	// The owner level must not also surface as a source of its own.
	if len(loaded.Sources) != 1 {
		t.Fatalf("sources = %#v, want exactly the nested checkout", loaded.Sources)
	}
}

// TestRenameSourceRewritesNestedOverridesExactlyOnce covers the case where the
// new source ID nests under the old one — a source named after what turns out to
// be its own owner. Every override key must move exactly once, and unrelated
// overrides must not move at all.
func TestRenameSourceRewritesNestedOverridesExactlyOnce(t *testing.T) {
	sourcesRoot := t.TempDir()
	config := `version: 1
sources:
  vendor-shared/lencx:
    branch: main
  vendor-shared/other:
    branch: main
overrides:
  vendor-shared/lencx/skills/one:
    targets: [claude]
    reason: a
  vendor-shared/lencx/skills/two:
    targets: [codex]
    reason: b
  vendor-shared/other/skills/three:
    targets: [claude]
    reason: c
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RenameSource(sourcesRoot, "vendor-shared/lencx", "vendor-shared/lencx/skills"); err != nil {
		t.Fatalf("RenameSource(): %v", err)
	}

	updated, err := loadConfig(filepath.Join(sourcesRoot, "catalog.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, moved := updated.Sources["vendor-shared/lencx/skills"]; !moved {
		t.Fatalf("source registration did not move: %#v", updated.Sources)
	}
	if _, stale := updated.Sources["vendor-shared/lencx"]; stale {
		t.Fatalf("old source registration survived: %#v", updated.Sources)
	}
	want := map[string]string{
		"vendor-shared/lencx/skills/skills/one": "a",
		"vendor-shared/lencx/skills/skills/two": "b",
		"vendor-shared/other/skills/three":      "c",
	}
	if len(updated.Overrides) != len(want) {
		t.Fatalf("overrides = %#v, want %d entries", updated.Overrides, len(want))
	}
	for id, reason := range want {
		override, ok := updated.Overrides[id]
		if !ok {
			t.Fatalf("override %q is missing: %#v", id, updated.Overrides)
		}
		if override.Reason != reason {
			t.Fatalf("override %q reason = %q, want %q", id, override.Reason, reason)
		}
	}
}

// TestRenameSourceRefusesToOverwriteADormantTargetOverride guards user data:
// unregistering a source leaves its overrides behind, so the destination ID can
// hold an override with no registration to guard it. Renaming onto it would be
// silent loss. An override this same rename is moving away is not such a
// collision.
func TestRenameSourceRefusesToOverwriteADormantTargetOverride(t *testing.T) {
	sourcesRoot := t.TempDir()
	config := `version: 1
sources:
  vendor-shared/lencx:
    branch: main
overrides:
  vendor-shared/lencx/skills/one:
    targets: [claude]
    reason: incoming
  vendor-shared/lencx/skills/skills/one:
    targets: [codex]
    reason: dormant
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	// Both keys belong to the source being renamed, so both move and neither is
	// a collision, even though one's destination is the other's old key.
	if err := RenameSource(sourcesRoot, "vendor-shared/lencx", "vendor-shared/lencx/skills"); err != nil {
		t.Fatalf("RenameSource(): %v", err)
	}
	updated, err := loadConfig(filepath.Join(sourcesRoot, "catalog.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"vendor-shared/lencx/skills/skills/one":        "incoming",
		"vendor-shared/lencx/skills/skills/skills/one": "dormant",
	}
	if len(updated.Overrides) != len(want) {
		t.Fatalf("overrides = %#v, want %d entries", updated.Overrides, len(want))
	}
	for id, reason := range want {
		if updated.Overrides[id].Reason != reason {
			t.Fatalf("override %q = %#v, want reason %q", id, updated.Overrides[id], reason)
		}
	}

	// An override under a source that is not moving is a real collision.
	blocked := t.TempDir()
	blockedConfig := `version: 1
sources:
  vendor-shared/lencx:
    branch: main
overrides:
  vendor-shared/lencx/skills/one:
    targets: [claude]
    reason: incoming
  vendor-shared/owner/repo/skills/one:
    targets: [codex]
    reason: dormant
`
	if err := os.WriteFile(filepath.Join(blocked, "catalog.yaml"), []byte(blockedConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	err = RenameSource(blocked, "vendor-shared/lencx", "vendor-shared/owner/repo")
	if err == nil {
		t.Fatal("renaming onto a dormant override must fail")
	}
	if !strings.Contains(err.Error(), "vendor-shared/owner/repo/skills/one") {
		t.Fatalf("error = %v, want the colliding override id", err)
	}
	survived, err := loadConfig(filepath.Join(blocked, "catalog.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if survived.Overrides["vendor-shared/owner/repo/skills/one"].Reason != "dormant" {
		t.Fatalf("dormant override was disturbed: %#v", survived.Overrides)
	}
	if _, ok := survived.Sources["vendor-shared/lencx"]; !ok {
		t.Fatalf("refused rename still moved the registration: %#v", survived.Sources)
	}
}

// TestRenameSourceTreatsOverrideTargetsAsASet keeps an equivalent override from
// reading as a conflicting one. Targets become a set at runtime, so neither
// order nor a repeated client changes what the override expresses.
func TestRenameSourceTreatsOverrideTargetsAsASet(t *testing.T) {
	sourcesRoot := t.TempDir()
	config := `version: 1
sources:
  vendor-shared/lencx:
    branch: main
overrides:
  vendor-shared/lencx/skills/one:
    targets: [claude, codex, claude]
    reason: same
  vendor-shared/owner/repo/skills/one:
    targets: [codex, claude]
    reason: same
`
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RenameSource(sourcesRoot, "vendor-shared/lencx", "vendor-shared/owner/repo"); err != nil {
		t.Fatalf("RenameSource(): %v", err)
	}
}

// TestLoadIgnoresStagingDirectories keeps a relocation interrupted mid-move from
// leaving a phantom source behind: the staging checkout carries a .git and would
// otherwise be discovered as a source of its own.
func TestLoadIgnoresStagingDirectories(t *testing.T) {
	sourcesRoot := t.TempDir()
	writeSkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "owner", "repo", "skills", "tool"),
		"---\nname: tool\ndescription: x.\n---\n")
	staged := filepath.Join(sourcesRoot, "vendor", "shared", StagingPrefix+"repo-0")
	writeSkill(t, filepath.Join(staged, "skills", "tool"), "---\nname: tool\ndescription: x.\n---\n")
	if err := os.WriteFile(filepath.Join(staged, ".git"), []byte("gitdir: ../../../../.git/modules/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A staging directory can also be left at the owner level.
	ownerStaged := filepath.Join(sourcesRoot, "vendor", "shared", "owner", StagingPrefix+"repo-0")
	writeSkill(t, filepath.Join(ownerStaged, "skills", "tool"), "---\nname: tool\ndescription: x.\n---\n")

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(loaded.Sources) != 1 {
		t.Fatalf("sources = %#v, want only the real checkout", loaded.Sources)
	}
	if loaded.Sources[0].ID != "vendor-shared/owner/repo" {
		t.Fatalf("source = %q, want vendor-shared/owner/repo", loaded.Sources[0].ID)
	}
}

func TestLoadIsolatesSourceDiscoveryFailureToItsOwnSource(t *testing.T) {
	sourcesRoot := t.TempDir()
	writeSkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "acme", "healthy", "skills", "good"), `---
name: good
description: Stays loadable while a sibling source is broken.
---
`)
	writeSkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "acme", "broken", "skills", "bad"), `---
name: Bad Name
description: An upstream skill whose name cannot be a projection path.
---
`)

	loaded, err := Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("Load() error = %v, want the healthy source to survive a broken sibling", err)
	}

	if _, ok := loaded.Skill("vendor-shared/acme/healthy/skills/good"); !ok {
		t.Fatal("healthy source lost its skill because a sibling source failed discovery")
	}

	var broken Source
	for _, source := range loaded.Sources {
		if source.ID == "vendor-shared/acme/broken" {
			broken = source
		}
	}
	if broken.ID == "" {
		t.Fatal("broken source disappeared from the catalog; source remove could not reach it")
	}
	if broken.Availability != SourceDiscoveryFailed {
		t.Fatalf("broken source availability = %q, want %q", broken.Availability, SourceDiscoveryFailed)
	}
	if !strings.Contains(broken.AvailabilityDetail, `invalid skill name "Bad Name"`) {
		t.Fatalf("broken source detail = %q, want the discovery error", broken.AvailabilityDetail)
	}
	if len(broken.Skills) != 0 {
		t.Fatalf("broken source exposed %d skills; an unvalidated name must never reach projection", len(broken.Skills))
	}
	if _, ok := loaded.Skill("vendor-shared/acme/broken/skills/bad"); ok {
		t.Fatal("skill from a failed source entered the catalog")
	}
}

func TestRemoveLocalResourcePreservesSSOTContentsWhenParentIsReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0o555 parent enforcement requires non-root POSIX")
	}

	sourcesRoot := t.TempDir()
	groupDir := filepath.Join(sourcesRoot, "local", "shared", "core")
	skillDir := filepath.Join(groupDir, "alpha")
	skillContent := "---\nname: alpha\ndescription: Preserved on delete error.\n---\n# alpha\n"
	writeSkill(t, skillDir, skillContent)
	siblingDir := filepath.Join(groupDir, "beta")
	betaContent := "---\nname: beta\ndescription: Sibling.\n---\n"
	writeSkill(t, siblingDir, betaContent)

	if err := os.Chmod(groupDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(groupDir, 0o755) })

	if cleanup, err := StageRemoveLocalResource(sourcesRoot, skillDir); err == nil || cleanup != nil {
		t.Fatalf("StageRemoveLocalResource() = (cleanupNonNil=%t, %v), want nil cleanup and error", cleanup != nil, err)
	}
	if err := RemoveLocalResource(sourcesRoot, skillDir); err == nil {
		t.Fatal("RemoveLocalResource() succeeded despite read-only parent directory")
	}

	got, readErr := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	if readErr != nil {
		t.Fatalf("SKILL.md inside SSOT was damaged when RemoveLocalResource failed: %v", readErr)
	}
	if string(got) != skillContent {
		t.Fatalf("SKILL.md content = %q, want %q", got, skillContent)
	}
	gotBeta, betaErr := os.ReadFile(filepath.Join(siblingDir, "SKILL.md"))
	if betaErr != nil || string(gotBeta) != betaContent {
		t.Fatalf("sibling beta damaged when RemoveLocalResource failed: %q, %v", gotBeta, betaErr)
	}
	groupEntries, err := os.ReadDir(groupDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(groupEntries) != 2 {
		t.Fatalf("groupDir entries after failed stage = %v, want [alpha beta]", groupEntries)
	}

	if err := os.Chmod(groupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RemoveLocalResource(sourcesRoot, skillDir); err != nil {
		t.Fatalf("RemoveLocalResource() after restoring write permission: %v", err)
	}
	if _, err := os.Lstat(skillDir); !os.IsNotExist(err) {
		t.Fatalf("skillDir still exists after removal: %v", err)
	}
	entries, err := os.ReadDir(groupDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "beta" {
		t.Fatalf("groupDir entries after removal = %v, want only [beta]", entries)
	}
}

func TestRemoveLocalResourceCommitsStageWithoutRestoringWhenTrashCleanupFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0o555 enforcement requires non-root POSIX")
	}

	sourcesRoot := t.TempDir()
	scopeRoot := filepath.Join(sourcesRoot, "local", "shared")
	groupDir := filepath.Join(scopeRoot, "core")
	alphaDir := filepath.Join(groupDir, "alpha")
	betaDir := filepath.Join(groupDir, "beta")
	writeSkill(t, alphaDir, "---\nname: alpha\ndescription: Read-only child.\n---\n# alpha\n")
	writeSkill(t, betaDir, "---\nname: beta\ndescription: Writable sibling.\n---\n# beta\n")

	t.Cleanup(func() {
		_ = filepath.WalkDir(scopeRoot, func(path string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})

	// Make alpha read-only while keeping scopeRoot and groupDir writable so
	// os.Rename into staging succeeds and os.RemoveAll(trashDir) deletes beta
	// before failing on alpha.
	if err := os.Chmod(alphaDir, 0o555); err != nil {
		t.Fatal(err)
	}

	err := RemoveLocalResource(sourcesRoot, groupDir)
	if err == nil {
		t.Fatal("RemoveLocalResource() succeeded despite unremovable 0o555 child directory")
	}
	if !strings.Contains(err.Error(), deleteStagingPrefix) {
		t.Fatalf("RemoveLocalResource() error = %v, want staging dir path in error", err)
	}

	if _, statErr := os.Lstat(groupDir); !os.IsNotExist(statErr) {
		t.Fatalf("groupDir was restored gutted instead of staying removed: stat err = %v", statErr)
	}

	entries, readErr := os.ReadDir(scopeRoot)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), deleteStagingPrefix) {
		t.Fatalf("scopeRoot entries = %v, want only leftover staging dir", entries)
	}

	loaded, loadErr := Load(sourcesRoot, client.DefaultRegistry())
	if loadErr != nil {
		t.Fatalf("Load() after committed stage remove: %v", loadErr)
	}
	if len(loaded.Sources) != 0 {
		t.Fatalf("loaded sources = %v, want 0 after committed stage remove", loaded.Sources)
	}

	// Verify StageRemoveLocalResource directly separates rename commit from cleanup.
	group2 := filepath.Join(scopeRoot, "core2")
	alpha2 := filepath.Join(group2, "alpha2")
	writeSkill(t, alpha2, "---\nname: alpha2\ndescription: Read-only child.\n---\n")
	if err := os.Chmod(alpha2, 0o555); err != nil {
		t.Fatal(err)
	}
	cleanup, stageErr := StageRemoveLocalResource(sourcesRoot, group2)
	if stageErr != nil {
		t.Fatalf("StageRemoveLocalResource(core2): %v", stageErr)
	}
	if _, statErr := os.Lstat(group2); !os.IsNotExist(statErr) {
		t.Fatalf("group2 still exists after StageRemoveLocalResource: %v", statErr)
	}
	if cleanupErr := cleanup(); cleanupErr == nil || !strings.Contains(cleanupErr.Error(), deleteStagingPrefix) {
		t.Fatalf("cleanup() error = %v, want staging dir path in error", cleanupErr)
	}
	if _, statErr := os.Lstat(group2); !os.IsNotExist(statErr) {
		t.Fatalf("group2 restored after cleanup failure: %v", statErr)
	}
}
