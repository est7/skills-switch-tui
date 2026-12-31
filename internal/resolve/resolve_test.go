package resolve

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loaful/agentrig/internal/catalog"
	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/mcp"
	"github.com/loaful/agentrig/internal/projection"
	"github.com/loaful/agentrig/internal/systemprompt"
)

func writeSkill(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: " + name + "\ndescription: test skill " + name + "\n---\n# " + name + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveLocalSkillByIDNameSymlinkAndManagedCopy(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	res := filepath.Join(home, ".agents", "resources")
	proj := filepath.Join(root, "non-git-project") // deliberately NOT a Git repo
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	skillDir := filepath.Join(res, "skills", "local", "shared", "core", "alpha")
	writeSkill(t, skillDir, "alpha")

	// Enable alpha as a symlink for claude and as a managed copy for agy (shared .agents/skills/alpha).
	clients, err := client.LoadRegistry(filepath.Join(res, "registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load(filepath.Join(res, "skills"), clients)
	if err != nil {
		t.Fatal(err)
	}
	skill, ok := cat.Skill("local-shared/core/alpha")
	if !ok {
		t.Fatal("missing alpha skill in catalog")
	}
	mgr := projection.NewWithUserHome(proj, home, cat)
	if err := mgr.Apply([]projection.Operation{
		{Skills: []catalog.Skill{skill}, Client: client.Claude, Enabled: true, Scope: projection.ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: client.Agy, Enabled: true, Scope: projection.ScopeProject},
	}); err != nil {
		t.Fatalf("apply projections: %v", err)
	}

	resolver, err := New(Config{ResourcesRoot: res, ProjectRoot: proj, UserHome: home, WorkingDir: proj})
	if err != nil {
		t.Fatal(err)
	}

	claudeSkillFile := filepath.Join(proj, ".claude", "skills", "alpha", "SKILL.md")
	agySkillFile := filepath.Join(proj, ".agents", "skills", "alpha", "SKILL.md")

	for _, tc := range []struct {
		name      string
		query     string
		wantKind  QueryKind
		wantStale bool
	}{
		{name: "full ID", query: "local-shared/core/alpha", wantKind: QueryKindID},
		{name: "short name", query: "alpha", wantKind: QueryKindName},
		{name: "symlink projection SKILL.md", query: claudeSkillFile, wantKind: QueryKindPath},
		{name: "managed copy projection SKILL.md", query: agySkillFile, wantKind: QueryKindPath},
		{name: "direct SSOT dir", query: skillDir, wantKind: QueryKindPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolver.Resolve(tc.query)
			if err != nil {
				t.Fatalf("Resolve(%q): %v", tc.query, err)
			}
			if got.QueryKind != tc.wantKind || got.Status != StatusResolved || len(got.Matches) != 1 {
				t.Fatalf("Resolve(%q) = %+v", tc.query, got)
			}
			m := got.Matches[0]
			if !m.Managed || m.Kind != "skill" || m.ID != "local-shared/core/alpha" || m.Ownership != OwnershipLocal || !m.Editable {
				t.Fatalf("match = %+v", m)
			}
			if m.SkillFile != filepath.Join(skillDir, "SKILL.md") {
				t.Fatalf("skillFile = %q, want %q", m.SkillFile, filepath.Join(skillDir, "SKILL.md"))
			}
			var sawClaudeSymlink, sawAgyCopy bool
			for _, p := range m.ActiveProjections {
				if p.Client == "claude" && p.Scope == "project" && p.Mode == "symlink" && !p.Stale {
					sawClaudeSymlink = true
				}
				if p.Client == "agy" && p.Scope == "project" && p.Mode == "copy" && !p.Stale {
					sawAgyCopy = true
				}
			}
			if !sawClaudeSymlink || !sawAgyCopy {
				t.Fatalf("activeProjections = %+v, want claude symlink and agy clean copy", m.ActiveProjections)
			}
			if !strings.Contains(m.NextAction, "copy-mode") || !strings.Contains(m.NextAction, "rig skills enable") {
				t.Fatalf("nextAction missing copy-mode refresh guidance: %q", m.NextAction)
			}
		})
	}

	// Edit SSOT SKILL.md -> managed copy becomes stale!
	writeFile(t, filepath.Join(skillDir, "SKILL.md"), "---\nname: alpha\ndescription: v2\n---\n# v2\n")
	staleRes, err := resolver.Resolve(agySkillFile)
	if err != nil {
		t.Fatal(err)
	}
	var sawStaleAgy bool
	for _, p := range staleRes.Matches[0].ActiveProjections {
		if p.Client == "agy" && p.Mode == "copy" && p.Stale {
			sawStaleAgy = true
		}
	}
	if !sawStaleAgy {
		t.Fatalf("expected stale agy copy after SSOT edit, got %+v", staleRes.Matches[0].ActiveProjections)
	}
}

func TestResolveVendorArchivedAmbiguousGeneratedPromptAndUnmanaged(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	repoRoot := filepath.Join(home, ".agents")
	res := filepath.Join(repoRoot, "resources")
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Vendor skill with .gitmodules carrying credentials (must be sanitized!).
	vendorCheckout := filepath.Join(res, "skills", "vendor", "shared", "acme", "tools")
	vendorSkillDir := filepath.Join(vendorCheckout, "skills", "dupe")
	writeSkill(t, vendorSkillDir, "dupe")
	writeFile(t, filepath.Join(repoRoot, ".gitmodules"), `[submodule "resources/skills/vendor/shared/acme/tools"]
	path = resources/skills/vendor/shared/acme/tools
	url = https://ci:secret-tok-999@github.com/acme/tools.git
	branch = main
`)

	// 2. Local skill sharing short name "dupe" + enabled for codex.
	localSkillDir := filepath.Join(res, "skills", "local", "shared", "my", "dupe")
	writeSkill(t, localSkillDir, "dupe")
	if err := os.MkdirAll(filepath.Join(proj, ".agents", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(localSkillDir, filepath.Join(proj, ".agents", "skills", "dupe")); err != nil {
		t.Fatal(err)
	}

	// 3. Archived skill.
	archivedDir := filepath.Join(res, "skills", "archived", "shared", "old", "legacy")
	writeSkill(t, archivedDir, "legacy")

	// 4. Concat system prompt (codex-prompt) built & symlinked at ~/.codex/AGENTS.md.
	writeFile(t, filepath.Join(res, "system-prompts", "codex-prompt", "AGENTS.md"), "# Base\n")
	clients, err := client.LoadRegistry(filepath.Join(res, "registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	prompts, err := systemprompt.Discover(filepath.Join(res, "system-prompts"), clients)
	if err != nil {
		t.Fatal(err)
	}
	group, ok := prompts.Group("codex-prompt")
	if !ok {
		t.Fatal("missing codex-prompt")
	}
	pm := systemprompt.NewManager(home, clients)
	if err := pm.SetEnabled([]systemprompt.Group{group}, true); err != nil {
		t.Fatal(err)
	}

	// 5. Unmanaged skill directory inside project .claude/skills/stray + unmanaged external symlink.
	unmanagedSkill := filepath.Join(proj, ".claude", "skills", "stray")
	writeSkill(t, unmanagedSkill, "stray")
	outsideSkill := filepath.Join(root, "outside", "ext-skill")
	writeSkill(t, outsideSkill, "ext-skill")
	outsideLink := filepath.Join(proj, ".claude", "skills", "ext-skill")
	if err := os.Symlink(outsideSkill, outsideLink); err != nil {
		t.Fatal(err)
	}

	// 6. Orphaned symlink pointing to deleted local SSOT.
	orphanLink := filepath.Join(proj, ".claude", "skills", "ghost")
	if err := os.Symlink(filepath.Join(res, "skills", "local", "shared", "ghost"), orphanLink); err != nil {
		t.Fatal(err)
	}

	resolver, err := New(Config{ResourcesRoot: res, ProjectRoot: proj, UserHome: home, WorkingDir: proj})
	if err != nil {
		t.Fatal(err)
	}

	// Vendor skill by ID: read-only, sanitized remoteUrl, actionable nextAction.
	vRes, err := resolver.Resolve("vendor-shared/acme/tools/skills/dupe")
	if err != nil {
		t.Fatalf("resolve vendor skill: %v", err)
	}
	vm := vRes.Matches[0]
	if !vm.Managed || vm.Ownership != OwnershipVendor || vm.Editable {
		t.Fatalf("vendor match = %+v", vm)
	}
	if vm.RemoteURL != "https://github.com/acme/tools.git" {
		t.Fatalf("vendor remoteUrl = %q, want sanitized https://github.com/acme/tools.git", vm.RemoteURL)
	}
	if strings.Contains(vm.RemoteURL, "secret-tok-999") || strings.Contains(vm.NextAction, "secret-tok-999") {
		t.Fatalf("vendor output leaked credential: %+v", vm)
	}
	if !strings.Contains(vm.NextAction, "read-only vendor mirror") || !strings.Contains(vm.NextAction, "rig sources update vendor-shared/acme/tools") {
		t.Fatalf("vendor nextAction = %q", vm.NextAction)
	}

	// Ambiguous short name "dupe" returns BOTH candidates with active-projection local candidate first.
	ambRes, err := resolver.Resolve("dupe")
	if err != nil {
		t.Fatalf("resolve ambiguous short name: %v", err)
	}
	if ambRes.QueryKind != QueryKindName || ambRes.Status != StatusAmbiguous || len(ambRes.Matches) != 2 {
		t.Fatalf("ambiguous result = %+v", ambRes)
	}
	if ambRes.Matches[0].Ownership != OwnershipLocal || len(ambRes.Matches[0].ActiveProjections) == 0 {
		t.Fatalf("expected active local candidate first, got %+v", ambRes.Matches)
	}
	if ambRes.Matches[1].Ownership != OwnershipVendor || ambRes.Matches[1].Editable {
		t.Fatalf("expected read-only vendor candidate second, got %+v", ambRes.Matches[1])
	}

	// Archived skill: ownership=archived, editable=false.
	archRes, err := resolver.Resolve("legacy")
	if err != nil {
		t.Fatalf("resolve archived: %v", err)
	}
	if archRes.Matches[0].Ownership != OwnershipArchived || archRes.Matches[0].Editable {
		t.Fatalf("archived match = %+v", archRes.Matches[0])
	}

	// Generated system prompt via ~/.codex/AGENTS.md symlink resolves back to SSOT system-prompts/codex-prompt.
	promptRes, err := resolver.Resolve(filepath.Join(home, ".codex", "AGENTS.md"))
	if err != nil {
		t.Fatalf("resolve generated prompt symlink: %v", err)
	}
	pmatch := promptRes.Matches[0]
	if !pmatch.Managed || pmatch.Kind != "system-prompt" || pmatch.ID != "codex-prompt" || pmatch.Ownership != OwnershipLocal || !pmatch.Editable {
		t.Fatalf("prompt match = %+v", pmatch)
	}
	if !strings.Contains(pmatch.NextAction, "rig prompts build codex-prompt") {
		t.Fatalf("prompt nextAction = %q", pmatch.NextAction)
	}

	// Unmanaged skill directory inside client skills dir: managed=false, ownership=unmanaged, editable=false, suggests adopt.
	unmRes, err := resolver.Resolve(filepath.Join(unmanagedSkill, "SKILL.md"))
	if err != nil {
		t.Fatalf("resolve unmanaged skill: %v", err)
	}
	um := unmRes.Matches[0]
	if um.Managed || um.Ownership != OwnershipUnmanaged || um.Editable || um.Kind != "skill" || !strings.Contains(um.NextAction, "rig skills adopt") {
		t.Fatalf("unmanaged skill match = %+v", um)
	}

	// Unmanaged symlink to external skill dir outside resources root.
	extRes, err := resolver.Resolve(outsideLink)
	if err != nil {
		t.Fatalf("resolve external symlink: %v", err)
	}
	em := extRes.Matches[0]
	if em.Managed || em.Ownership != OwnershipUnmanaged || em.Editable || em.Kind != "skill" || em.SkillFile == "" {
		t.Fatalf("external symlink match = %+v", em)
	}

	// Orphaned symlink pointing to deleted local SSOT.
	orphRes, err := resolver.Resolve(orphanLink)
	if err != nil {
		t.Fatalf("resolve orphan symlink: %v", err)
	}
	om := orphRes.Matches[0]
	if !om.Managed || om.Editable || !strings.Contains(om.NextAction, "rig skills prune") {
		t.Fatalf("orphan match = %+v", om)
	}

	// Unknown name & missing explicit path return ErrNotFound.
	for _, missing := range []string{"nonexistent-skill-xyz", filepath.Join(proj, "does-not-exist")} {
		if _, err := resolver.Resolve(missing); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Resolve(%q) err = %v, want ErrNotFound", missing, err)
		}
	}
}

func TestResolveEscapedLocalSkillSymlinkIsNeverEditable(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	repoRoot := filepath.Join(home, ".agents")
	res := filepath.Join(repoRoot, "resources")
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	vendorCheckout := filepath.Join(res, "skills", "vendor", "shared", "owner", "tools")
	vendorSkillDir := filepath.Join(vendorCheckout, "skills", "demo")
	writeSkill(t, vendorSkillDir, "demo")
	writeFile(t, filepath.Join(repoRoot, ".gitmodules"), `[submodule "tools"] # mirror
	path = "resources/skills/vendor/shared/owner/tools" # quoted path
	url = "https://user:secret@example.invalid/owner/tools.git" ; trailing comment
`)

	// Local alias skill whose SKILL.md symlinks directly into the read-only vendor mirror.
	aliasDir := filepath.Join(res, "skills", "local", "shared", "alias")
	if err := os.MkdirAll(aliasDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(vendorSkillDir, "SKILL.md"), filepath.Join(aliasDir, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	// Also project alias into project .claude/skills/alias.
	if err := os.MkdirAll(filepath.Join(proj, ".claude", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	aliasProj := filepath.Join(proj, ".claude", "skills", "alias")
	if err := os.Symlink(aliasDir, aliasProj); err != nil {
		t.Fatal(err)
	}

	// Local skill whose SKILL.md escapes completely outside resources root.
	outsideFile := filepath.Join(root, "outside", "SKILL.md")
	writeFile(t, outsideFile, "---\nname: extalias\ndescription: outside\n---\n")
	extAliasDir := filepath.Join(res, "skills", "local", "shared", "extalias")
	if err := os.MkdirAll(extAliasDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(extAliasDir, "SKILL.md")); err != nil {
		t.Fatal(err)
	}

	resolver, err := New(Config{ResourcesRoot: res, ProjectRoot: proj, UserHome: home, WorkingDir: proj})
	if err != nil {
		t.Fatal(err)
	}

	for _, query := range []string{
		"local-shared/alias/alias",
		"alias",
		aliasDir,
		filepath.Join(aliasDir, "SKILL.md"),
		aliasProj,
		filepath.Join(aliasProj, "SKILL.md"),
	} {
		got, err := resolver.Resolve(query)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", query, err)
		}
		if got.Status != StatusResolved || len(got.Matches) != 1 {
			t.Fatalf("Resolve(%q) = %+v", query, got)
		}
		m := got.Matches[0]
		if m.Ownership != OwnershipVendor || m.Editable {
			t.Fatalf("Resolve(%q) ownership=%q editable=%t, want vendor/false (match=%+v)", query, m.Ownership, m.Editable, m)
		}
		if m.RemoteURL != "https://example.invalid/owner/tools.git" {
			t.Fatalf("Resolve(%q) remoteUrl = %q, want sanitized https://example.invalid/owner/tools.git", query, m.RemoteURL)
		}
		if !strings.Contains(m.NextAction, "read-only vendor mirror") || !strings.Contains(m.NextAction, "rig sources update") {
			t.Fatalf("Resolve(%q) nextAction = %q", query, m.NextAction)
		}
	}

	// Escaping outside $res must also be non-editable and unmanaged.
	for _, query := range []string{"local-shared/extalias/extalias", extAliasDir} {
		got, err := resolver.Resolve(query)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", query, err)
		}
		m := got.Matches[0]
		if m.Ownership != OwnershipUnmanaged || m.Editable {
			t.Fatalf("Resolve(%q) = %+v, want unmanaged + editable=false", query, m)
		}
		if !strings.Contains(m.NextAction, "non-editable symlink conflict") {
			t.Fatalf("Resolve(%q) nextAction = %q", query, m.NextAction)
		}
	}
}

func TestResolveShortNameUnionAndBareCwdMasking(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	res := filepath.Join(home, ".agents", "resources")
	proj := filepath.Join(root, "proj")
	// Unrelated working directory entry sharing the bare name "demo".
	cwdDemo := filepath.Join(proj, "demo")
	if err := os.MkdirAll(cwdDemo, 0o755); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(res, "mcp", "mcp.json"), `{"version":1,"mcpServers":{"demo":{"command":"echo","args":["hi"]}}}`)
	writeFile(t, filepath.Join(res, "commands", "shared", "demo.md"), "# demo command\n")

	// First check MCP + command without a skill: must surface BOTH, never short-circuit on MCP ID.
	resolver, err := New(Config{ResourcesRoot: res, ProjectRoot: proj, UserHome: home, WorkingDir: proj})
	if err != nil {
		t.Fatal(err)
	}
	res2, err := resolver.Resolve("demo")
	if err != nil {
		t.Fatalf("Resolve(demo) with mcp+command: %v", err)
	}
	if res2.QueryKind != QueryKindName || res2.Status != StatusAmbiguous || len(res2.Matches) != 2 {
		t.Fatalf("Resolve(demo) = %+v, want ambiguous with 2 matches (command + mcp)", res2)
	}

	// Add a third candidate: a local skill named "demo".
	writeSkill(t, filepath.Join(res, "skills", "local", "shared", "demo"), "demo")
	resolver, err = New(Config{ResourcesRoot: res, ProjectRoot: proj, UserHome: home, WorkingDir: proj})
	if err != nil {
		t.Fatal(err)
	}
	res3, err := resolver.Resolve("demo")
	if err != nil {
		t.Fatalf("Resolve(demo) with mcp+command+skill: %v", err)
	}
	if res3.QueryKind != QueryKindName || res3.Status != StatusAmbiguous || len(res3.Matches) != 3 {
		t.Fatalf("Resolve(demo) = %+v, want ambiguous with 3 matches (command + mcp + skill)", res3)
	}
	kinds := map[string]bool{}
	for _, m := range res3.Matches {
		kinds[m.Kind] = true
	}
	for _, want := range []string{"command", "mcp", "skill"} {
		if !kinds[want] {
			t.Fatalf("Resolve(demo) missing kind %q in %+v", want, res3.Matches)
		}
	}

	// Explicit ./demo resolves the cwd filesystem directory unambiguously.
	pathRes, err := resolver.Resolve("./demo")
	if err != nil {
		t.Fatalf("Resolve(./demo): %v", err)
	}
	if pathRes.QueryKind != QueryKindPath || pathRes.Status != StatusResolved || len(pathRes.Matches) != 1 {
		t.Fatalf("Resolve(./demo) = %+v", pathRes)
	}
	if pathRes.Matches[0].Managed || pathRes.Matches[0].Ownership != OwnershipUnmanaged || pathRes.Matches[0].Kind != "directory" {
		t.Fatalf("Resolve(./demo) match = %+v", pathRes.Matches[0])
	}
}

func TestResolveLiveManagedMCPProjectionFile(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	res := filepath.Join(home, ".agents", "resources")
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	mcpFile := filepath.Join(res, "mcp", "mcp.json")
	writeFile(t, mcpFile, `{"version":1,"mcpServers":{"demo":{"command":"echo","args":["a"]},"extra":{"command":"echo","args":["b"]}}}`)

	clients, err := client.LoadRegistry(filepath.Join(res, "registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	mcpCat, err := mcp.LoadCatalog(mcpFile)
	if err != nil {
		t.Fatal(err)
	}
	mgr := mcp.NewManagerWithUserHome(proj, home, mcpCat, clients)
	if err := mgr.Apply([]mcp.Operation{{Server: "demo", Client: client.Claude, Enabled: true, Scope: mcp.ScopeGlobal}}); err != nil {
		t.Fatalf("enable mcp demo: %v", err)
	}

	claudeConfig := filepath.Join(home, ".claude.json")
	resolver, err := New(Config{ResourcesRoot: res, ProjectRoot: proj, UserHome: home, WorkingDir: proj})
	if err != nil {
		t.Fatal(err)
	}

	got, err := resolver.Resolve(claudeConfig)
	if err != nil {
		t.Fatalf("Resolve(%s): %v", claudeConfig, err)
	}
	if got.QueryKind != QueryKindPath || got.Status != StatusResolved || len(got.Matches) != 1 {
		t.Fatalf("Resolve(%s) = %+v", claudeConfig, got)
	}
	if !got.Matches[0].Managed || got.Matches[0].Kind != "mcp" || got.Matches[0].ID != "demo" {
		t.Fatalf("Resolve(%s) match = %+v", claudeConfig, got.Matches[0])
	}

	// Enable a second MCP server in the same file -> reverse resolution surfaces both providers.
	if err := mgr.Apply([]mcp.Operation{{Server: "extra", Client: client.Claude, Enabled: true, Scope: mcp.ScopeGlobal}}); err != nil {
		t.Fatalf("enable mcp extra: %v", err)
	}
	got2, err := resolver.Resolve(claudeConfig)
	if err != nil {
		t.Fatalf("Resolve(%s) with 2 servers: %v", claudeConfig, err)
	}
	if got2.Status != StatusAmbiguous || len(got2.Matches) != 2 {
		t.Fatalf("Resolve(%s) with 2 servers = %+v", claudeConfig, got2)
	}
}

func TestResolveModifiedManagedCopyReportsConflictNotRefresh(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	res := filepath.Join(home, ".agents", "resources")
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	skillDir := filepath.Join(res, "skills", "local", "shared", "alpha")
	writeSkill(t, skillDir, "alpha")

	clients, err := client.LoadRegistry(filepath.Join(res, "registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load(filepath.Join(res, "skills"), clients)
	if err != nil {
		t.Fatal(err)
	}
	skill, ok := cat.Skill("local-shared/alpha/alpha")
	if !ok {
		t.Fatal("missing alpha skill")
	}
	mgr := projection.NewWithUserHome(proj, home, cat)
	if err := mgr.Apply([]projection.Operation{
		{Skills: []catalog.Skill{skill}, Client: client.Agy, Enabled: true, Scope: projection.ScopeProject},
	}); err != nil {
		t.Fatalf("apply agy copy: %v", err)
	}

	// Modify the materialized copy locally -> conflict state!
	agySkillFile := filepath.Join(proj, ".agents", "skills", "alpha", "SKILL.md")
	writeFile(t, agySkillFile, "---\nname: alpha\ndescription: locally edited copy\n---\n# modified locally\n")

	resolver, err := New(Config{ResourcesRoot: res, ProjectRoot: proj, UserHome: home, WorkingDir: proj})
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolver.Resolve(agySkillFile)
	if err != nil {
		t.Fatalf("Resolve modified copy: %v", err)
	}
	m := got.Matches[0]
	var sawModified bool
	for _, p := range m.ActiveProjections {
		if p.Mode == "copy" {
			if !p.Modified || p.Stale {
				t.Fatalf("copy projection = %+v, want modified=true stale=false", p)
			}
			sawModified = true
		}
	}
	if !sawModified {
		t.Fatalf("expected modified copy projection in %+v", m.ActiveProjections)
	}
	if strings.Contains(m.NextAction, "rig skills enable") {
		t.Fatalf("nextAction must not advise failing `rig skills enable` on locally modified copy: %q", m.NextAction)
	}
	if !strings.Contains(m.NextAction, "conflict") || !strings.Contains(m.NextAction, "rig doctor") {
		t.Fatalf("nextAction should describe conflict and rig doctor: %q", m.NextAction)
	}
}

func TestResolveGitConfigOriginFallbackQuotedAndCommented(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	res := filepath.Join(home, ".agents", "resources")
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	vendorCheckout := filepath.Join(res, "skills", "vendor", "shared", "acme", "direct")
	writeSkill(t, filepath.Join(vendorCheckout, "skills", "tool"), "tool")
	writeFile(t, filepath.Join(vendorCheckout, ".git", "config"), `[remote "origin"] # primary
	url = "https://tok:secret@example.invalid/acme/direct.git" # trailing comment
`)

	resolver, err := New(Config{ResourcesRoot: res, ProjectRoot: proj, UserHome: home, WorkingDir: proj})
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolver.Resolve("vendor-shared/acme/direct/skills/tool")
	if err != nil {
		t.Fatal(err)
	}
	if got.Matches[0].RemoteURL != "https://example.invalid/acme/direct.git" {
		t.Fatalf("remoteUrl = %q, want https://example.invalid/acme/direct.git", got.Matches[0].RemoteURL)
	}
}

func TestResolveSurfacesMalformedOptionalCatalogErrors(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	res := filepath.Join(home, ".agents", "resources")
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	skillDir := filepath.Join(res, "skills", "local", "shared", "demo")
	writeSkill(t, skillDir, "demo")
	if err := os.MkdirAll(filepath.Join(proj, ".agents", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	projLink := filepath.Join(proj, ".agents", "skills", "demo")
	if err := os.Symlink(skillDir, projLink); err != nil {
		t.Fatal(err)
	}

	// Malformed mcp/mcp.json and an existing ~/.claude.json.
	badMCP := filepath.Join(res, "mcp", "mcp.json")
	writeFile(t, badMCP, `{broken json`)
	claudeConfig := filepath.Join(home, ".claude.json")
	writeFile(t, claudeConfig, `{"mcpServers":{}}`)

	resolver, err := New(Config{ResourcesRoot: res, ProjectRoot: proj, UserHome: home, WorkingDir: proj})
	if err != nil {
		t.Fatalf("New should isolate optional subsystem error, got: %v", err)
	}

	// Resolving the malformed catalog file itself must error, NEVER report unmanaged.
	if _, err := resolver.Resolve(badMCP); err == nil {
		t.Fatalf("Resolve(%s) succeeded, want parse error", badMCP)
	}
	// Resolving a client MCP projection file when mcp.json failed to parse must also error.
	if _, err := resolver.Resolve(claudeConfig); err == nil {
		t.Fatalf("Resolve(%s) succeeded with corrupt mcp.json, want parse error", claudeConfig)
	}
	// Bare name lookup could match an MCP server, so it must surface the parse error rather than ErrNotFound or partial results.
	if _, err := resolver.Resolve("missing-or-mcp"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Resolve(bare) err = %v, want MCP parse error (not ErrNotFound)", err)
	}

	// Unaffected healthy skill lookups by projection path or multi-segment skill ID still work!
	okPath, err := resolver.Resolve(filepath.Join(projLink, "SKILL.md"))
	if err != nil || okPath.Matches[0].ID != "local-shared/demo/demo" {
		t.Fatalf("unaffected skill path failed: (%+v, %v)", okPath, err)
	}
	okID, err := resolver.Resolve("local-shared/demo/demo")
	if err != nil || okID.Matches[0].ID != "local-shared/demo/demo" {
		t.Fatalf("unaffected skill ID failed: (%+v, %v)", okID, err)
	}
}
