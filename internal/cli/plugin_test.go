package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/hooks"
	"github.com/loaful/agentrig/internal/plugin"
)

func writePluginTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setupFakeRunner(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	fakeBin := filepath.Join(binDir, "rig")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func writeTestHookBundle(t *testing.T, resourcesRoot, id string) {
	t.Helper()
	dir := filepath.Join(resourcesRoot, "hooks", ".bundles", id)
	writePluginTestFile(t, filepath.Join(dir, "check.sh"), "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(filepath.Join(dir, "check.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	writePluginTestFile(t, filepath.Join(dir, "bundle.yaml"), `id: `+id+`
description: Test hook bundle
handlers:
  - id: pre-bash
    argv: ["./check.sh"]
    fallback: run
fragments:
  claude-json: claude.json
  codex-json: codex.json
  agy-plugin-dir: agy
  pi-extension: pi.ts
`)
	frag := `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"./check.sh"}]}]}}`
	writePluginTestFile(t, filepath.Join(dir, "claude.json"), frag)
	writePluginTestFile(t, filepath.Join(dir, "codex.json"), frag)
	writePluginTestFile(t, filepath.Join(dir, "agy", "plugin.json"), `{"name":"`+id+`","version":"1.0.0"}`)
	writePluginTestFile(t, filepath.Join(dir, "agy", "hooks.json"), `{"guard-hook":{"enabled":true,"PostToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"./check.sh"}]}]}}`)
	writePluginTestFile(t, filepath.Join(dir, "pi.ts"), "export default function () {}\n")
}

func TestPluginCLIListShowValidateEnableDisableAndDryRun(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	setupFakeRunner(t)
	resourceRoot, projectRoot, base := mutationFixture(t)

	writePluginTestFile(t, filepath.Join(resourceRoot, "mcp", "mcp.json"), `{"mcpServers":{"docs":{"type":"http","url":"https://mcp.example.com/mcp"}}}`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "commands", "shared", "build.md"), "# build\n")
	writePluginTestFile(t, filepath.Join(resourceRoot, "output-styles", "claude-only", "concise.md"), "# concise\n")
	writeTestHookBundle(t, resourceRoot, "guard")

	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "dev-kit.yaml"), `version: 1
id: dev-kit
description: Full developer kit
resources:
  skills:
    - id: local-shared/core/alpha
      scope: global
  mcp:
    - server: docs
      scope: global
  hookBundles:
    - guard
  commands:
    - id: shared/build.md
      scope: project
  outputStyles:
    - claude-only/concise.md
`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "shared-kit.yaml"), `version: 1
id: shared-kit
description: Shares alpha skill
resources:
  skills:
    - id: local-shared/core/alpha
      scope: global
`)

	// 1. plugin list --json + human.
	out, err := execute(t, append(base, "plugins", "list", "--json")...)
	if err != nil {
		t.Fatalf("plugin list --json: %v", err)
	}
	listed := decodeJSON[pluginListOutput](t, out)
	if listed.Root != filepath.Join(resourceRoot, "plugins") || listed.Project != projectRoot || len(listed.Items) != 2 {
		t.Fatalf("plugin list = %+v", listed)
	}
	if listed.Items[0].ID != "dev-kit" || listed.Items[0].ResourceCount != 5 || listed.Items[0].Clients[client.Claude] != plugin.StateDisabled {
		t.Fatalf("dev-kit list item = %+v", listed.Items[0])
	}
	humanList, err := execute(t, append(base, "--pretty", "plugins", "list")...)
	if err != nil || !strings.Contains(string(humanList), "dev-kit") || !strings.Contains(string(humanList), "Full developer kit") {
		t.Fatalf("human plugin list = %s, err=%v", humanList, err)
	}

	// 2. plugin show dev-kit --json + human.
	out, err = execute(t, append(base, "plugins", "show", "dev-kit", "--json")...)
	if err != nil {
		t.Fatalf("plugin show --json: %v", err)
	}
	inspected := decodeJSON[plugin.Inspection](t, out)
	if inspected.ID != "dev-kit" || len(inspected.Resources) != 5 {
		t.Fatalf("plugin show = %+v", inspected)
	}
	if got := inspected.SharedWith["skill:local-shared/core/alpha"]; len(got) != 1 || got[0] != "shared-kit" {
		t.Fatalf("sharedWith = %+v, want shared-kit", inspected.SharedWith)
	}
	humanShow, err := execute(t, append(base, "--pretty", "plugins", "show", "dev-kit")...)
	if err != nil || !strings.Contains(string(humanShow), "shared-kit") || !strings.Contains(string(humanShow), "claude-only/concise.md") {
		t.Fatalf("human plugin show = %s, err=%v", humanShow, err)
	}

	// 3. plugin validate --json.
	out, err = execute(t, append(base, "plugins", "validate", "--json")...)
	if err != nil {
		t.Fatalf("plugin validate --json: %v", err)
	}
	valReport := decodeJSON[plugin.ValidationReport](t, out)
	if !valReport.Valid || len(valReport.Issues) != 0 {
		t.Fatalf("validate report = %+v", valReport)
	}

	// 4. plugin enable --dry-run touches nothing on disk.
	out, err = execute(t, append(base, "plugins", "enable", "dev-kit", "--dry-run", "--json")...)
	if err != nil {
		t.Fatalf("plugin enable --dry-run: %v", err)
	}
	dryResult := decodeJSON[plugin.ApplyResult](t, out)
	if !dryResult.DryRun || !dryResult.Changed {
		t.Fatalf("dry-run result = %+v", dryResult)
	}
	if _, err := os.Lstat(filepath.Join(userHome, ".claude", "skills", "alpha")); !os.IsNotExist(err) {
		t.Fatalf("dry-run mutated ~/.claude/skills/alpha: %v", err)
	}

	// 5. Real atomic enable across all 4 clients.
	out, err = execute(t, append(base, "plugins", "enable", "dev-kit", "--json")...)
	if err != nil {
		t.Fatalf("plugin enable --json: %v", err)
	}
	enableResult := decodeJSON[plugin.ApplyResult](t, out)
	if enableResult.DryRun || !enableResult.Changed || len(enableResult.Clients) != 4 {
		t.Fatalf("enable result = %+v", enableResult)
	}
	for _, link := range []string{
		filepath.Join(userHome, ".claude", "skills", "alpha"),
		filepath.Join(userHome, ".agents", "skills", "alpha"),
		filepath.Join(userHome, ".gemini", "config", "skills", "alpha"),
		filepath.Join(userHome, ".pi", "agent", "skills", "alpha"),
		filepath.Join(projectRoot, ".claude", "commands", "build.md"),
		filepath.Join(projectRoot, ".codex", "prompts", "build.md"),
		filepath.Join(projectRoot, ".pi", "prompts", "build.md"),
		filepath.Join(userHome, ".claude", "output-styles", "concise.md"),
		filepath.Join(userHome, ".pi", "agent", "extensions", "rig-guard.ts"),
	} {
		if _, err := os.Readlink(link); err != nil {
			t.Fatalf("missing enabled symlink %s: %v", link, err)
		}
	}
	for _, cfg := range []string{
		filepath.Join(userHome, ".claude.json"),
		filepath.Join(userHome, ".codex", "config.toml"),
		filepath.Join(userHome, ".gemini", "config", "mcp_config.json"),
		filepath.Join(userHome, ".pi", "agent", "mcp.json"),
	} {
		if data, err := os.ReadFile(cfg); err != nil || !strings.Contains(string(data), "docs") {
			t.Fatalf("missing MCP entry in %s: err=%v\n%s", cfg, err, data)
		}
	}

	// Append a user hook group after guard in ~/.codex/hooks.json so disabling dev-kit causes a Codex IndexShift.
	codexHooksPath := filepath.Join(userHome, ".codex", "hooks.json")
	codexBytes, err := os.ReadFile(codexHooksPath)
	if err != nil {
		t.Fatal(err)
	}
	patchedCodex := strings.Replace(string(codexBytes), "]\n  }\n}", `,{"hooks":[{"type":"command","command":"/bin/true"}]}]`+"\n  }\n}", 1)
	if patchedCodex == string(codexBytes) {
		// Fallback for compact or different formatting: decode/re-encode with trailing user group.
		t.Fatalf("unexpected codex hooks.json layout:\n%s", codexBytes)
	}
	if err := os.WriteFile(codexHooksPath, []byte(patchedCodex), 0o600); err != nil {
		t.Fatal(err)
	}

	// 6. Disable dev-kit (human): prints Codex IndexShift notice and sharedWith warning.
	stdout, stderr, err := runSplit(t, append(base, "--pretty", "plugins", "disable", "dev-kit")...)
	if err != nil {
		t.Fatalf("plugin disable dev-kit: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if !strings.Contains(stdout, "shifts 1 Codex hook group") || !strings.Contains(stdout, "1 -> 0") {
		t.Fatalf("disable stdout missing Codex shift notice:\n%s", stdout)
	}
	if !strings.Contains(stderr, "shared-kit") {
		t.Fatalf("disable stderr missing sharedWith warning:\n%s", stderr)
	}
	if _, err := os.Lstat(filepath.Join(userHome, ".claude", "skills", "alpha")); !os.IsNotExist(err) {
		t.Fatalf("alpha skill still present after plugin disable: %v", err)
	}
}

func TestPluginCLINonGitGlobalOnlyAndProjectRequired(t *testing.T) {
	userHome := t.TempDir()
	resourceRoot := t.TempDir()
	nonGitDir := t.TempDir()
	t.Setenv("HOME", userHome)
	// Empty PATH proves lazy RunnerProgram does not block plugins without hookBundles.
	t.Setenv("PATH", "")
	t.Chdir(nonGitDir)

	writeCLISkill(t, filepath.Join(resourceRoot, "skills", "local", "shared", "core", "alpha"), "alpha")
	writePluginTestFile(t, filepath.Join(resourceRoot, "mcp", "mcp.json"), `{"mcpServers":{"docs":{"url":"https://mcp.example.com/mcp"}}}`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "global-only.yaml"), `version: 1
id: global-only
description: Works without a project
resources:
  skills:
    - id: local-shared/core/alpha
      scope: global
  mcp:
    - server: docs
      scope: global
`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "project-only.yaml"), `version: 1
id: project-only
description: Needs a project
resources:
  skills:
    - id: local-shared/core/alpha
      scope: project
`)

	base := []string{"--resources", resourceRoot}

	// plugin list outside a Git repo lists both, marking project-only as requiresProject.
	out, err := execute(t, append(base, "plugins", "list", "--json")...)
	if err != nil {
		t.Fatalf("plugin list --json outside git repo: %v", err)
	}
	listed := decodeJSON[pluginListOutput](t, out)
	if listed.Project != "" || len(listed.Items) != 2 {
		t.Fatalf("unexpected non-git plugin list: %+v", listed)
	}
	if listed.Items[0].ID != "global-only" || listed.Items[0].RequiresProject {
		t.Fatalf("global-only item = %+v", listed.Items[0])
	}
	if listed.Items[1].ID != "project-only" || !listed.Items[1].RequiresProject {
		t.Fatalf("project-only item = %+v", listed.Items[1])
	}
	humanList, err := execute(t, append(base, "--pretty", "plugins", "list")...)
	if err != nil || !strings.Contains(string(humanList), "needs-project") {
		t.Fatalf("human list outside git repo missing needs-project:\n%s, err=%v", humanList, err)
	}

	// Enabling global-only succeeds outside any Git repo and with empty PATH.
	out, err = execute(t, append(base, "plugins", "enable", "global-only", "--client", "claude", "--json")...)
	if err != nil {
		t.Fatalf("enable global-only outside git repo: %v", err)
	}
	res := decodeJSON[plugin.ApplyResult](t, out)
	if !res.Changed || len(res.Shifts) != 0 {
		t.Fatalf("unexpected global-only result: %+v", res)
	}
	if _, err := os.Readlink(filepath.Join(userHome, ".claude", "skills", "alpha")); err != nil {
		t.Fatalf("missing ~/.claude/skills/alpha: %v", err)
	}

	// Enabling project-only outside a Git repo fails cleanly with ErrProjectRootRequired.
	if _, err := execute(t, append(base, "plugins", "enable", "project-only", "--client", "claude")...); err == nil || !strings.Contains(err.Error(), "project root is required") {
		t.Fatalf("expected project root required error, got: %v", err)
	}
}

func TestPluginValidateFailureExitCodeAndDoctorSurface(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	resourceRoot, _, base := mutationFixture(t)

	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "dangling.yaml"), `version: 1
id: dangling
resources:
  skills:
    - id: local-shared/missing/nope
      scope: global
`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "bad-syntax.yaml"), "version: [broken\n")

	// plugin validate --json outputs full report in error.details AND exits with code 1.
	out, err := execute(t, append(base, "plugins", "validate", "--json")...)
	if ExitCode(err) != 1 {
		t.Fatalf("plugin validate exit code = %d (err=%v), want 1", ExitCode(err), err)
	}
	_, report := decodeFailureDetails[plugin.ValidationReport](t, out)
	if report.Valid || len(report.Issues) < 2 {
		t.Fatalf("validate report = %+v, want invalid with >=2 issues", report)
	}

	// doctor --json surfaces both invalid plugins as kind:"plugin", state:"invalid".
	out, err = execute(t, append(base, "doctor", "--json")...)
	if err == nil {
		t.Fatal("doctor unexpectedly reported healthy with invalid plugins")
	}
	_, doc := decodeFailureDetails[doctorOutput](t, out)
	seen := map[string]bool{}
	for _, issue := range doc.Issues {
		if issue.Kind == "plugin" && issue.State == "invalid" {
			seen[issue.Resource] = true
		}
	}
	if !seen["dangling"] || !seen["bad-syntax"] {
		t.Fatalf("doctor missing plugin issues: %+v", doc.Issues)
	}
}

func TestDoctorJSONReportsMalformedGlobalMCPConfigAndContinues(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	resourceRoot, projectRoot, base := mutationFixture(t)

	// Configure two MCP servers in catalog so a broken ~/.claude.json would
	// otherwise repeat or abort before checking plugins and user resources.
	writePluginTestFile(t, filepath.Join(resourceRoot, "mcp", "mcp.json"), `{
  "mcpServers": {
    "alpha": {"url": "https://alpha.example.com/mcp"},
    "beta": {"url": "https://beta.example.com/mcp"}
  }
}`)
	claudeGlobal := filepath.Join(userHome, ".claude.json")
	writePluginTestFile(t, claudeGlobal, `{"mcpServers": null}`)

	// Add a downstream userresource conflict AND an invalid plugin to prove
	// doctor continues past the broken global MCP config.
	writePluginTestFile(t, filepath.Join(resourceRoot, "commands", "shared", "build.md"), "# build\n")
	writePluginTestFile(t, filepath.Join(projectRoot, ".claude", "commands", "build.md"), "unmanaged\n")
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "broken-ref.yaml"), `version: 1
id: broken-ref
resources:
  skills:
    - id: local-shared/missing/nope
      scope: global
`)

	out, err := execute(t, append(base, "doctor", "--json")...)
	if err == nil {
		t.Fatal("doctor unexpectedly reported healthy with malformed ~/.claude.json")
	}
	_, doc := decodeFailureDetails[doctorOutput](t, out)
	if doc.Healthy {
		t.Fatalf("expected healthy=false, got %+v", doc)
	}

	var mcpInvalidIssues []doctorIssue
	foundCommandConflict := false
	foundPluginInvalid := false
	for _, issue := range doc.Issues {
		if issue.Kind == "mcp" && issue.State == "invalid" {
			mcpInvalidIssues = append(mcpInvalidIssues, issue)
		}
		if issue.Kind == "command" && issue.Resource == "shared/build.md" && issue.State == "conflict" {
			foundCommandConflict = true
		}
		if issue.Kind == "plugin" && issue.Resource == "broken-ref" && issue.State == "invalid" {
			foundPluginInvalid = true
		}
	}
	if len(mcpInvalidIssues) != 1 {
		t.Fatalf("expected exactly 1 deduplicated mcp invalid issue for malformed ~/.claude.json, got %+v (all issues: %+v)", mcpInvalidIssues, doc.Issues)
	}
	got := mcpInvalidIssues[0]
	if got.Client != "claude" || got.Scope != "global" || got.Path != claudeGlobal || got.Detail == "" {
		t.Fatalf("unexpected mcp invalid issue: %+v", got)
	}
	if !foundCommandConflict {
		t.Fatalf("doctor stopped before checking user resources; issues=%+v", doc.Issues)
	}
	if !foundPluginInvalid {
		t.Fatalf("doctor stopped before checking plugins; issues=%+v", doc.Issues)
	}
}

func TestExplicitNonGitProjectFlagAllowsGlobalQueriesAndRejectsInvalidPaths(t *testing.T) {
	userHome := t.TempDir()
	resourceRoot := t.TempDir()
	nonGitDir := t.TempDir()
	notADir := filepath.Join(nonGitDir, "plain-file.txt")
	missingDir := filepath.Join(nonGitDir, "does-not-exist")
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", "")

	writeCLISkill(t, filepath.Join(resourceRoot, "skills", "local", "shared", "core", "alpha"), "alpha")
	writePluginTestFile(t, filepath.Join(resourceRoot, "mcp", "mcp.json"), `{"mcpServers":{"docs":{"url":"https://mcp.example.com/mcp"}}}`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "global-only.yaml"), `version: 1
id: global-only
resources:
  mcp:
    - server: docs
      scope: global
`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "project-only.yaml"), `version: 1
id: project-only
resources:
  skills:
    - id: local-shared/core/alpha
      scope: project
`)
	writePluginTestFile(t, notADir, "not a directory\n")

	// plugin list --project <valid-non-git-dir> --json succeeds and falls back to no-project mode.
	out, err := execute(t, "--resources", resourceRoot, "--project", nonGitDir, "plugins", "list", "--json")
	if err != nil {
		t.Fatalf("plugin list --project <non-git-dir> --json failed: %v\n%s", err, out)
	}
	listed := decodeJSON[pluginListOutput](t, out)
	if listed.Project != "" || len(listed.Items) != 2 {
		t.Fatalf("unexpected plugin list output: %+v", listed)
	}
	if listed.Items[0].ID != "global-only" || listed.Items[0].RequiresProject {
		t.Fatalf("global-only item = %+v", listed.Items[0])
	}
	if listed.Items[1].ID != "project-only" || !listed.Items[1].RequiresProject {
		t.Fatalf("project-only item = %+v", listed.Items[1])
	}

	// mcp list --scope global --project <valid-non-git-dir> --json succeeds.
	out, err = execute(t, "--resources", resourceRoot, "--project", nonGitDir, "mcp", "list", "--scope", "global", "--json")
	if err != nil {
		t.Fatalf("mcp list --scope global --project <non-git-dir> --json failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), `"docs"`) {
		t.Fatalf("mcp list output missing docs:\n%s", out)
	}

	// Invalid --project paths (non-existent or non-directory) MUST still fail.
	if _, err := execute(t, "--resources", resourceRoot, "--project", missingDir, "plugins", "list", "--json"); err == nil {
		t.Fatal("expected error for non-existent --project on plugin list")
	}
	if _, err := execute(t, "--resources", resourceRoot, "--project", notADir, "plugins", "list", "--json"); err == nil {
		t.Fatal("expected error for non-directory --project on plugin list")
	}
	if _, err := execute(t, "--resources", resourceRoot, "--project", missingDir, "mcp", "list", "--scope", "global", "--json"); err == nil {
		t.Fatal("expected error for non-existent --project on mcp list --scope global")
	}

	// Project-scoped queries MUST still require a Git project root.
	if _, err := execute(t, "--resources", resourceRoot, "--project", nonGitDir, "mcp", "list", "--scope", "project", "--json"); err == nil {
		t.Fatal("expected error for non-git --project on mcp list --scope project")
	}
}

func TestDoctorJSONReportsEmptyCatalogMalformedMCPAndUserResourceErrorsAndContinues(t *testing.T) {
	userHome := t.TempDir()
	projectRoot := t.TempDir()
	resourceRoot := t.TempDir()
	outsideDir := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", "")

	if err := os.MkdirAll(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Empty MCP catalog + malformed global configs (including symlinked project .codex -> ~/.codex).
	writePluginTestFile(t, filepath.Join(resourceRoot, "mcp", "mcp.json"), `{"mcpServers":{}}`)
	claudeGlobal := filepath.Join(userHome, ".claude.json")
	writePluginTestFile(t, claudeGlobal, `{"mcpServers": null}`)
	codexGlobalDir := filepath.Join(userHome, ".codex")
	codexGlobal := filepath.Join(codexGlobalDir, "config.toml")
	writePluginTestFile(t, codexGlobal, "mcp_servers = \"bad\"\n")
	if err := os.Symlink(codexGlobalDir, filepath.Join(projectRoot, ".codex")); err != nil {
		t.Fatal(err)
	}

	// Project command directory symlinked outside projectRoot triggers a
	// userresource confinement error during StateAt, which must NOT abort doctor
	// before plugins are validated.
	if err := os.MkdirAll(filepath.Join(projectRoot, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(projectRoot, ".claude", "commands")); err != nil {
		t.Fatal(err)
	}
	writePluginTestFile(t, filepath.Join(resourceRoot, "commands", "shared", "build.md"), "# build\n")
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "broken-ref.yaml"), `version: 1
id: broken-ref
resources:
  skills:
    - id: local-shared/missing/nope
      scope: global
`)

	out, err := execute(t, "--resources", resourceRoot, "--project", projectRoot, "doctor", "--json")
	if err == nil {
		t.Fatal("expected doctor to exit non-zero when issues exist")
	}
	_, doc := decodeFailureDetails[doctorOutput](t, out)
	if doc.Healthy {
		t.Fatalf("expected healthy=false, got %+v", doc)
	}

	var invalidMCPPaths []string
	foundCommandInvalid := false
	foundPluginInvalid := false
	for _, issue := range doc.Issues {
		if issue.Kind == "mcp" && issue.State == "invalid" {
			invalidMCPPaths = append(invalidMCPPaths, issue.Path)
		}
		if issue.Kind == "command" && issue.Resource == "shared/build.md" && issue.Client == "claude" && issue.State == "invalid" {
			foundCommandInvalid = true
		}
		if issue.Kind == "plugin" && issue.Resource == "broken-ref" && issue.State == "invalid" {
			foundPluginInvalid = true
		}
	}
	if len(invalidMCPPaths) != 2 {
		t.Fatalf("expected 2 deduplicated invalid MCP issues (claude global + codex global), got %v (all issues: %+v)", invalidMCPPaths, doc.Issues)
	}
	if !foundCommandInvalid {
		t.Fatalf("doctor did not record userresource confinement error as invalid issue; issues=%+v", doc.Issues)
	}
	if !foundPluginInvalid {
		t.Fatalf("doctor aborted before validating plugins; issues=%+v", doc.Issues)
	}
}

func TestSkillsListGlobalWithValidNonGitProjectFlag(t *testing.T) {
	userHome := t.TempDir()
	resourceRoot := t.TempDir()
	nonGitDir := t.TempDir()
	missingDir := filepath.Join(nonGitDir, "missing")
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", "")

	writeCLISkill(t, filepath.Join(resourceRoot, "skills", "local", "shared", "core", "alpha"), "alpha")

	out, err := execute(t, "--resources", resourceRoot, "--project", nonGitDir, "skills", "list", "--scope", "global", "--json")
	if err != nil {
		t.Fatalf("skills list --scope global --project <non-git-dir> --json failed: %v\n%s", err, out)
	}
	listed := decodeJSON[listOutput](t, out)
	if listed.Project != "" || listed.Scope != "global" || len(listed.Items) != 1 || listed.Items[0].ID != "local-shared/core/alpha" {
		t.Fatalf("unexpected skills list output: %+v", listed)
	}

	if _, err := execute(t, "--resources", resourceRoot, "--project", missingDir, "skills", "list", "--scope", "global", "--json"); err == nil {
		t.Fatal("expected error for non-existent --project on skills list --scope global")
	}
	if _, err := execute(t, "--resources", resourceRoot, "--project", nonGitDir, "skills", "list", "--scope", "project", "--json"); err == nil {
		t.Fatal("expected error for non-git --project on skills list --scope project")
	}
}

func TestDoctorJSONKeepsDistinctProjectMCPErrorWithPrefixOverlappingGlobalPath(t *testing.T) {
	userHome := t.TempDir()
	projectRoot := filepath.Join(userHome, "sub-repo")
	resourceRoot := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", "")

	if err := os.MkdirAll(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Configure a client whose global MCP path (<home>/sub) is a literal string
	// prefix of its project MCP path (<home>/sub-repo/.prefixclient-mcp.json).
	writePluginTestFile(t, filepath.Join(resourceRoot, "registry.yaml"), `version: 1
clients:
  prefixclient:
    userMCPFile: sub
    userMCPFormat: claude-json
    projectMCPFile: .prefixclient-mcp.json
    projectMCPFormat: claude-json
`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "mcp", "mcp.json"), `{"mcpServers":{"alpha":{"url":"https://alpha.example.com/mcp"}}}`)

	globalCfg := filepath.Join(userHome, "sub")
	projectCfg := filepath.Join(projectRoot, ".prefixclient-mcp.json")
	writePluginTestFile(t, globalCfg, `{"mcpServers": null}`)
	writePluginTestFile(t, projectCfg, `{"mcpServers": "bad"}`)

	out, err := execute(t, "--resources", resourceRoot, "--project", projectRoot, "doctor", "--json")
	if err == nil {
		t.Fatal("expected doctor to report unhealthy when both global and project MCP configs are invalid")
	}
	_, doc := decodeFailureDetails[doctorOutput](t, out)

	var seenGlobal, seenProject bool
	for _, issue := range doc.Issues {
		if issue.Kind == "mcp" && issue.Client == "prefixclient" && issue.State == "invalid" {
			if issue.Scope == "global" && issue.Path == globalCfg {
				seenGlobal = true
			}
			if issue.Scope == "project" && issue.Path == projectCfg {
				seenProject = true
			}
		}
	}
	if !seenGlobal || !seenProject {
		t.Fatalf("expected both global (%s) and project (%s) invalid MCP issues, got %+v", globalCfg, projectCfg, doc.Issues)
	}
}

func TestDoctorJSONCapturesDiscoveryErrorsAndContinuesFullDiagnostics(t *testing.T) {
	userHome := t.TempDir()
	projectRoot := t.TempDir()
	resourceRoot := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", "")

	if err := os.MkdirAll(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Corrupt both system-prompts/ and commands/ discovery layouts.
	writePluginTestFile(t, filepath.Join(resourceRoot, "system-prompts", "bogus", "README.md"), "# invalid dir\n")
	writePluginTestFile(t, filepath.Join(resourceRoot, "commands", "stray.md"), "# stray root file\n")

	// Also plant an invalid project MCP config and an invalid plugin manifest.
	writePluginTestFile(t, filepath.Join(resourceRoot, "mcp", "mcp.json"), `{"mcpServers":{}}`)
	writePluginTestFile(t, filepath.Join(projectRoot, ".mcp.json"), `{"mcpServers": null}`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "broken-ref.yaml"), `version: 1
id: broken-ref
resources:
  skills:
    - id: local-shared/missing/nope
      scope: global
`)

	out, err := execute(t, "--resources", resourceRoot, "--project", projectRoot, "doctor", "--json")
	if err == nil {
		t.Fatal("expected doctor to report unhealthy when discovery, MCP, and plugins fail")
	}
	_, doc := decodeFailureDetails[doctorOutput](t, out)
	if doc.Healthy {
		t.Fatalf("expected healthy=false, got %+v", doc)
	}

	var foundPromptInvalid, foundCommandInvalid, foundMCPInvalid, foundPluginInvalid bool
	for _, issue := range doc.Issues {
		switch {
		case issue.Kind == "system-prompt" && issue.State == "invalid":
			foundPromptInvalid = true
		case issue.Kind == "command" && issue.State == "invalid":
			foundCommandInvalid = true
		case issue.Kind == "mcp" && issue.State == "invalid" && issue.Client == "claude":
			foundMCPInvalid = true
		case issue.Kind == "plugin" && issue.Resource == "broken-ref" && issue.State == "invalid":
			foundPluginInvalid = true
		}
	}
	if !foundPromptInvalid || !foundCommandInvalid || !foundMCPInvalid || !foundPluginInvalid {
		t.Fatalf("doctor --json missing expected diagnostic issues (prompt=%v cmd=%v mcp=%v plugin=%v): %+v",
			foundPromptInvalid, foundCommandInvalid, foundMCPInvalid, foundPluginInvalid, doc.Issues)
	}
}

func TestDoctorJSONCapturesCorruptPluginsRootAlongsideOtherIssues(t *testing.T) {
	userHome := t.TempDir()
	projectRoot := t.TempDir()
	resourceRoot := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", "")

	if err := os.MkdirAll(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Plant other diagnostic issues alongside a corrupt (non-directory) plugins root.
	writePluginTestFile(t, filepath.Join(resourceRoot, "commands", "stray.md"), "# stray root file\n")
	writePluginTestFile(t, filepath.Join(resourceRoot, "mcp", "mcp.json"), `{"mcpServers":{}}`)
	writePluginTestFile(t, filepath.Join(projectRoot, ".mcp.json"), `{"mcpServers": null}`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins"), "not a directory\n")

	out, err := execute(t, "--resources", resourceRoot, "--project", projectRoot, "doctor", "--json")
	if err == nil {
		t.Fatal("expected doctor --json to fail when plugins root is a regular file")
	}
	if code := ExitCode(err); code != 1 {
		t.Fatalf("ExitCode = %d, want 1 (err=%v)", code, err)
	}

	_, doc := decodeFailureDetails[doctorOutput](t, out)
	if doc.Healthy {
		t.Fatalf("expected healthy=false, got %+v", doc)
	}

	pluginsRoot := filepath.Join(resourceRoot, "plugins")
	var foundCommandInvalid, foundMCPInvalid, foundPluginsRootInvalid bool
	for _, issue := range doc.Issues {
		switch {
		case issue.Kind == "command" && issue.State == "invalid":
			foundCommandInvalid = true
		case issue.Kind == "mcp" && issue.State == "invalid" && issue.Client == "claude":
			foundMCPInvalid = true
		case issue.Kind == "plugin" && issue.State == "invalid" && issue.Path == pluginsRoot && strings.Contains(issue.Detail, "not a directory"):
			foundPluginsRootInvalid = true
		}
	}
	if !foundCommandInvalid || !foundMCPInvalid || !foundPluginsRootInvalid {
		t.Fatalf("doctor --json missing expected diagnostic issues (cmd=%v mcp=%v pluginsRoot=%v): %+v",
			foundCommandInvalid, foundMCPInvalid, foundPluginsRootInvalid, doc.Issues)
	}
}

func TestDoctorJSONCapturesCorruptSkillDirAlongsideOtherIssues(t *testing.T) {
	for _, withSkillInCatalog := range []bool{false, true} {
		name := "empty_skill_catalog"
		if withSkillInCatalog {
			name = "populated_skill_catalog"
		}
		t.Run(name, func(t *testing.T) {
			userHome := t.TempDir()
			projectRoot := t.TempDir()
			resourceRoot := t.TempDir()
			t.Setenv("HOME", userHome)
			t.Setenv("PATH", "")

			if err := os.MkdirAll(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(resourceRoot, "skills"), 0o755); err != nil {
				t.Fatal(err)
			}
			if withSkillInCatalog {
				writePluginTestFile(t, filepath.Join(resourceRoot, "skills", "local", "shared", "rtk", "SKILL.md"), "---\nname: rtk\ndescription: RTK\n---\n# RTK\n")
			}

			// Corrupt .claude/skills as a regular file alongside MCP and plugin issues.
			corruptSkillsPath := filepath.Join(projectRoot, ".claude", "skills")
			writePluginTestFile(t, corruptSkillsPath, "not a directory\n")
			writePluginTestFile(t, filepath.Join(resourceRoot, "mcp", "mcp.json"), `{"mcpServers":{}}`)
			writePluginTestFile(t, filepath.Join(projectRoot, ".mcp.json"), `{"mcpServers": null}`)
			writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "broken-ref.yaml"), `version: 1
id: broken-ref
resources:
  skills:
    - id: local-shared/missing/nope
      scope: global
`)

			out, err := execute(t, "--resources", resourceRoot, "--project", projectRoot, "doctor", "--json")
			if err == nil {
				t.Fatal("expected doctor --json to fail when .claude/skills is a regular file")
			}
			if code := ExitCode(err); code != 1 {
				t.Fatalf("ExitCode = %d, want 1 (err=%v)", code, err)
			}

			_, doc := decodeFailureDetails[doctorOutput](t, out)
			if doc.Healthy {
				t.Fatalf("expected healthy=false, got %+v", doc)
			}

			var foundSkillInvalid, foundMCPInvalid, foundPluginInvalid bool
			for _, issue := range doc.Issues {
				switch {
				case issue.Kind == "skill" && issue.State == "invalid" && issue.Client == "claude" && issue.Scope == "project" && issue.Path == corruptSkillsPath && issue.Detail != "":
					foundSkillInvalid = true
				case issue.Kind == "mcp" && issue.State == "invalid" && issue.Client == "claude":
					foundMCPInvalid = true
				case issue.Kind == "plugin" && issue.Resource == "broken-ref" && issue.State == "invalid":
					foundPluginInvalid = true
				}
			}
			if !foundSkillInvalid || !foundMCPInvalid || !foundPluginInvalid {
				t.Fatalf("doctor --json missing expected diagnostic issues (skill=%v mcp=%v plugin=%v): %+v",
					foundSkillInvalid, foundMCPInvalid, foundPluginInvalid, doc.Issues)
			}
		})
	}
}

func TestDoctorJSONRetainsHealthyClientOrphansAlongsideCorruptSkillDir(t *testing.T) {
	userHome := t.TempDir()
	projectRoot := t.TempDir()
	resourceRoot := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", "")

	if err := os.MkdirAll(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills", "local", "shared", "live"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCLISkill(t, filepath.Join(resourceRoot, "skills", "local", "shared", "live"), "live")

	// Corrupt .claude/skills as a regular file, AND create an orphaned projection
	// in codex's .agents/skills plus an invalid plugin manifest.
	corruptClaudeSkills := filepath.Join(projectRoot, ".claude", "skills")
	writePluginTestFile(t, corruptClaudeSkills, "not a directory\n")
	codexOrphan := filepath.Join(projectRoot, ".agents", "skills", "dangling")
	if err := os.MkdirAll(filepath.Dir(codexOrphan), 0o755); err != nil {
		t.Fatal(err)
	}
	missingSSOT := filepath.Join(resourceRoot, "skills", "local", "shared", "deleted")
	if err := os.Symlink(missingSSOT, codexOrphan); err != nil {
		t.Fatal(err)
	}
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "broken-ref.yaml"), `version: 1
id: broken-ref
resources:
  skills:
    - id: local-shared/missing/nope
      scope: global
`)

	out, err := execute(t, "--resources", resourceRoot, "--project", projectRoot, "doctor", "--json")
	if err == nil {
		t.Fatal("expected doctor --json to report issues")
	}
	_, doc := decodeFailureDetails[doctorOutput](t, out)
	if doc.Healthy {
		t.Fatalf("expected healthy=false, got %+v", doc)
	}

	var foundClaudeInvalid, foundCodexOrphan, foundPluginInvalid bool
	for _, issue := range doc.Issues {
		switch {
		case issue.Kind == "skill" && issue.Client == "claude" && issue.Scope == "project" && issue.State == "invalid" && issue.Path == corruptClaudeSkills:
			foundClaudeInvalid = true
		case issue.Kind == "skill" && issue.Client == "codex" && issue.Scope == "project" && issue.State == "orphaned" && issue.Path == codexOrphan:
			foundCodexOrphan = true
		case issue.Kind == "plugin" && issue.Resource == "broken-ref" && issue.State == "invalid":
			foundPluginInvalid = true
		}
	}
	if !foundClaudeInvalid || !foundCodexOrphan || !foundPluginInvalid {
		t.Fatalf("doctor --json missing expected issues (claudeInvalid=%v codexOrphan=%v pluginInvalid=%v): %+v",
			foundClaudeInvalid, foundCodexOrphan, foundPluginInvalid, doc.Issues)
	}
}

func TestDoctorJSONKeepsProjectSkillConflictWhenGlobalSkillDirIsInvalid(t *testing.T) {
	userHome := t.TempDir()
	projectRoot := t.TempDir()
	resourceRoot := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", "")

	if err := os.MkdirAll(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills", "local", "shared", "rtk"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCLISkill(t, filepath.Join(resourceRoot, "skills", "local", "shared", "rtk"), "rtk")

	// Corrupt global .claude/skills as a regular file (ENOTDIR on child lookup)
	// while .claude/skills/rtk in projectRoot has an unmanaged conflict.
	corruptGlobalSkills := filepath.Join(userHome, ".claude", "skills")
	writePluginTestFile(t, corruptGlobalSkills, "not a directory\n")
	projectConflictPath := filepath.Join(projectRoot, ".claude", "skills", "rtk")
	writeCLISkill(t, projectConflictPath, "rtk")

	out, err := execute(t, "--resources", resourceRoot, "--project", projectRoot, "doctor", "--json")
	if err == nil {
		t.Fatal("expected doctor --json to fail when global skill dir is invalid and project skill conflicts")
	}
	if code := ExitCode(err); code != 1 {
		t.Fatalf("ExitCode = %d, want 1 (err=%v)", code, err)
	}

	_, doc := decodeFailureDetails[doctorOutput](t, out)
	if doc.Healthy {
		t.Fatalf("expected healthy=false, got %+v", doc)
	}

	var foundGlobalInvalid, foundProjectConflict bool
	for _, issue := range doc.Issues {
		switch {
		case issue.Kind == "skill" && issue.Client == "claude" && issue.Scope == "global" && issue.State == "invalid" && issue.Path == corruptGlobalSkills:
			foundGlobalInvalid = true
		case issue.Kind == "skill" && issue.Client == "claude" && issue.Scope == "project" && issue.State == "conflict" && issue.Resource == "local-shared/rtk/rtk" && issue.Path == projectConflictPath:
			foundProjectConflict = true
		}
	}
	if !foundGlobalInvalid || !foundProjectConflict {
		t.Fatalf("doctor --json missing expected issues (globalInvalid=%v projectConflict=%v): %+v",
			foundGlobalInvalid, foundProjectConflict, doc.Issues)
	}
}

func TestDoctorJSONKeepsProjectMCPConflictWhenGlobalMCPConfigInvalid(t *testing.T) {
	userHome := t.TempDir()
	projectRoot := t.TempDir()
	resourceRoot := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", "")

	if err := os.MkdirAll(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}

	writePluginTestFile(t, filepath.Join(resourceRoot, "mcp", "mcp.json"), `{
  "mcpServers": {
    "a": {"url": "https://a.example.com/mcp"},
    "b": {"url": "https://b.example.com/mcp"}
  }
}`)
	// Corrupt global ~/.claude.json while project .mcp.json is valid JSON:
	// server "a" is absent (disabled in project, so StateAt inspects global) and
	// server "b" has an unmanaged conflict in .mcp.json.
	globalCfg := filepath.Join(userHome, ".claude.json")
	projectCfg := filepath.Join(projectRoot, ".mcp.json")
	writePluginTestFile(t, globalCfg, `{"mcpServers": null}`)
	writePluginTestFile(t, projectCfg, `{
  "mcpServers": {
    "b": {"url": "https://other.example.com/mcp"}
  }
}`)

	out, err := execute(t, "--resources", resourceRoot, "--project", projectRoot, "doctor", "--json")
	if err == nil {
		t.Fatal("expected doctor --json to fail when global MCP config is invalid and project MCP server conflicts")
	}
	if code := ExitCode(err); code != 1 {
		t.Fatalf("ExitCode = %d, want 1 (err=%v)", code, err)
	}

	_, doc := decodeFailureDetails[doctorOutput](t, out)
	if doc.Healthy {
		t.Fatalf("expected healthy=false, got %+v", doc)
	}

	var foundGlobalInvalid, foundProjectConflict, foundSpuriousProjectInvalid bool
	for _, issue := range doc.Issues {
		switch {
		case issue.Kind == "mcp" && issue.Client == "claude" && issue.Scope == "global" && issue.State == "invalid" && issue.Path == globalCfg:
			foundGlobalInvalid = true
		case issue.Kind == "mcp" && issue.Client == "claude" && issue.Scope == "project" && issue.State == "conflict" && issue.Resource == "b" && issue.Path == projectCfg:
			foundProjectConflict = true
		case issue.Kind == "mcp" && issue.Client == "claude" && issue.Scope == "project" && issue.State == "invalid":
			foundSpuriousProjectInvalid = true
		}
	}
	if !foundGlobalInvalid || !foundProjectConflict || foundSpuriousProjectInvalid {
		t.Fatalf("unexpected MCP doctor issues (globalInvalid=%v projectConflict=%v spuriousProjectInvalid=%v): %+v",
			foundGlobalInvalid, foundProjectConflict, foundSpuriousProjectInvalid, doc.Issues)
	}
}

func TestDoctorJSONCapturesCorruptMCPCatalogAlongsideOtherIssues(t *testing.T) {
	userHome := t.TempDir()
	projectRoot := t.TempDir()
	resourceRoot := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", "")

	if err := os.MkdirAll(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCLISkill(t, filepath.Join(resourceRoot, "skills", "local", "shared", "rtk"), "rtk")
	// Skill conflict in project.
	writeCLISkill(t, filepath.Join(projectRoot, ".claude", "skills", "rtk"), "rtk")

	// Corrupt MCP catalog alongside invalid client MCP config, invalid user resource,
	// invalid system-prompt layout, and invalid plugin manifest.
	mcpCatalogPath := filepath.Join(resourceRoot, "mcp", "mcp.json")
	writePluginTestFile(t, mcpCatalogPath, `{not valid json`)
	writePluginTestFile(t, filepath.Join(projectRoot, ".mcp.json"), `{"mcpServers": null}`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "system-prompts", "bogus", "README.md"), "# invalid dir\n")
	writePluginTestFile(t, filepath.Join(resourceRoot, "commands", "stray.md"), "# stray root file\n")
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "broken-ref.yaml"), `version: 1
id: broken-ref
resources:
  skills:
    - id: local-shared/missing/nope
      scope: global
`)

	out, err := execute(t, "--resources", resourceRoot, "--project", projectRoot, "doctor", "--json")
	if err == nil {
		t.Fatal("expected doctor --json to fail when MCP catalog is corrupt and other issues exist")
	}
	if code := ExitCode(err); code != 1 {
		t.Fatalf("ExitCode = %d, want 1 (err=%v)", code, err)
	}

	_, doc := decodeFailureDetails[doctorOutput](t, out)
	if doc.Healthy {
		t.Fatalf("expected healthy=false, got %+v", doc)
	}

	var foundCatalogInvalid, foundClientMCPInvalid, foundSkillConflict, foundPromptInvalid, foundCommandInvalid, foundPluginInvalid bool
	for _, issue := range doc.Issues {
		switch {
		case issue.Kind == "mcp" && issue.Resource == "catalog" && issue.State == "invalid" && issue.Path == mcpCatalogPath && issue.Detail != "":
			foundCatalogInvalid = true
		case issue.Kind == "mcp" && issue.Client == "claude" && issue.Scope == "project" && issue.State == "invalid":
			foundClientMCPInvalid = true
		case issue.Kind == "skill" && issue.Resource == "local-shared/rtk/rtk" && issue.Client == "claude" && issue.Scope == "project" && issue.State == "conflict":
			foundSkillConflict = true
		case issue.Kind == "system-prompt" && issue.Resource == "catalog" && issue.State == "invalid":
			foundPromptInvalid = true
		case issue.Kind == "command" && issue.Resource == "catalog" && issue.State == "invalid":
			foundCommandInvalid = true
		case issue.Kind == "plugin" && issue.Resource == "broken-ref" && issue.State == "invalid":
			foundPluginInvalid = true
		}
	}
	if !foundCatalogInvalid || !foundClientMCPInvalid || !foundSkillConflict || !foundPromptInvalid || !foundCommandInvalid || !foundPluginInvalid {
		t.Fatalf("doctor --json missing expected diagnostic issues (mcpCatalog=%v clientMCP=%v skill=%v prompt=%v cmd=%v plugin=%v): %+v",
			foundCatalogInvalid, foundClientMCPInvalid, foundSkillConflict, foundPromptInvalid, foundCommandInvalid, foundPluginInvalid, doc.Issues)
	}
}

func TestDoctorJSONSkipsMCPPluginValidationErrorsWhenMCPCatalogCorrupt(t *testing.T) {
	userHome := t.TempDir()
	projectRoot := t.TempDir()
	resourceRoot := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", "")

	if err := os.MkdirAll(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCLISkill(t, filepath.Join(resourceRoot, "skills", "local", "shared", "rtk"), "rtk")
	writePluginTestFile(t, filepath.Join(resourceRoot, "commands", "shared", "check.md"), "# Check\n")

	mcpCatalogPath := filepath.Join(resourceRoot, "mcp", "mcp.json")
	writePluginTestFile(t, mcpCatalogPath, `{not valid json`)

	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "mcp-only.yaml"), `version: 1
id: mcp-only
resources:
  mcp:
    - server: rtk-mcp
      scope: global
`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "mcp-mixed.yaml"), `version: 1
id: mcp-mixed
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  skills:
    - id: local-shared/rtk/rtk
      scope: global
  commands:
    - id: shared/check.md
      scope: global
`)
	writePluginTestFile(t, filepath.Join(resourceRoot, "plugins", "broken-skill.yaml"), `version: 1
id: broken-skill
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  skills:
    - id: local-shared/missing/nope
      scope: global
`)

	out, err := execute(t, "--resources", resourceRoot, "--project", projectRoot, "doctor", "--json")
	if err == nil {
		t.Fatal("expected doctor --json to fail when MCP catalog is corrupt")
	}
	if code := ExitCode(err); code != 1 {
		t.Fatalf("ExitCode = %d, want 1 (err=%v)", code, err)
	}

	_, doc := decodeFailureDetails[doctorOutput](t, out)
	if doc.Healthy {
		t.Fatalf("expected healthy=false, got %+v", doc)
	}

	var foundCatalogInvalid, foundBrokenSkill bool
	for _, issue := range doc.Issues {
		if strings.Contains(issue.Detail, "unknown MCP server") || strings.Contains(issue.Detail, "no compatible clients") {
			t.Fatalf("unexpected false-positive MCP/compatibility plugin issue: %+v", issue)
		}
		if issue.Kind == "plugin" && (issue.Resource == "mcp-only" || issue.Resource == "mcp-mixed") {
			t.Fatalf("unexpected false-positive plugin issue for %s: %+v", issue.Resource, issue)
		}
		if issue.Kind == "mcp" && issue.Resource == "catalog" && issue.State == "invalid" && issue.Path == mcpCatalogPath {
			foundCatalogInvalid = true
		}
		if issue.Kind == "plugin" && issue.Resource == "broken-skill" && issue.State == "invalid" && strings.Contains(issue.Detail, "unknown skill") {
			foundBrokenSkill = true
		}
	}
	if !foundCatalogInvalid || !foundBrokenSkill {
		t.Fatalf("doctor --json missing expected issues (mcpCatalog=%v brokenSkill=%v): %+v",
			foundCatalogInvalid, foundBrokenSkill, doc.Issues)
	}
}

// Keep unused import check satisfied if hooks.IndexShift is referenced in assertions.
var _ hooks.IndexShift
