package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMCPGlobalScopeCLIAndOutsideGitRepo(t *testing.T) {
	userHome := t.TempDir()
	resourceRoot := t.TempDir()
	nonGitDir := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Chdir(nonGitDir)

	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills", "local", "shared"), 0o755); err != nil {
		t.Fatal(err)
	}
	base := []string{"--resources", resourceRoot}

	// Project-scoped MCP list outside a Git repo must fail.
	if _, err := execute(t, append(base, "mcp", "list")...); err == nil {
		t.Fatal("mcp list (project scope) succeeded outside a Git repository")
	}

	// Invalid scope must fail with exit code 2 (usage).
	if _, err := execute(t, append(base, "mcp", "list", "--scope", "workspace")...); err == nil || ExitCode(err) != ExitUsage {
		t.Fatalf("mcp list --scope workspace error = %v (exit %d), want exit %d", err, ExitCode(err), ExitUsage)
	}
	if _, err := execute(t, append(base, "mcp", "enable", "context7", "--scope", "workspace", "--client", "claude")...); err == nil || ExitCode(err) != ExitUsage {
		t.Fatalf("mcp enable --scope workspace error = %v (exit %d), want exit %d", err, ExitCode(err), ExitUsage)
	}

	// Catalog mutations (add/import) work outside any Git repo.
	if _, err := execute(t, append(base, "mcp", "add", "context7", "--command", "npx", "--arg", "-y", "--arg", "@upstash/context7-mcp", "--json")...); err != nil {
		t.Fatalf("mcp add outside git repo: %v", err)
	}

	// Pre-populate ~/.claude.json with unrelated keys to verify surgical preservation through CLI.
	claudeJSON := filepath.Join(userHome, ".claude.json")
	originalClaude := "{\n  \"numStartups\": 42,\n  \"mcpServers\": {\n    \"keep\": {\n      \"command\": \"keep-cmd\"\n    }\n  },\n  \"tail\": true\n}"
	if err := os.WriteFile(claudeJSON, []byte(originalClaude), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := execute(t, append(base, "mcp", "list", "--scope", "global", "--json")...)
	if err != nil {
		t.Fatalf("mcp list --scope global outside git repo: %v", err)
	}
	listed := decodeJSON[mcpListOutput](t, out)
	if len(listed.Items) != 1 || listed.Items[0].Name != "context7" || listed.Items[0].Scope != "global" {
		t.Fatalf("mcp list --scope global = %+v", listed)
	}
	for _, clientName := range []string{"codex", "claude", "agy", "pi"} {
		if listed.Items[0].Clients[clientName] != "disabled" {
			t.Fatalf("global state for %s = %q, want disabled", clientName, listed.Items[0].Clients[clientName])
		}
	}

	// Enable globally across all four built-in clients outside any Git repo.
	out, err = execute(t, append(base, "mcp", "enable", "context7", "--scope", "global", "--client", "claude", "--client", "codex", "--client", "agy", "--client", "pi", "--json")...)
	if err != nil {
		t.Fatalf("mcp enable --scope global: %v", err)
	}
	enabled := decodeJSON[resourceToggleOutput](t, out)
	wantEnabled := resourceToggleOutput{Action: "enable", Scope: "global", ID: "context7", Changed: true, Clients: []string{"claude", "codex", "agy", "pi"}}
	if !reflect.DeepEqual(enabled, wantEnabled) {
		t.Fatalf("enable output = %#v, want %#v", enabled, wantEnabled)
	}

	for _, target := range []string{
		claudeJSON,
		filepath.Join(userHome, ".codex", "config.toml"),
		filepath.Join(userHome, ".gemini", "config", "mcp_config.json"),
		filepath.Join(userHome, ".pi", "agent", "mcp.json"),
	} {
		data, err := os.ReadFile(target)
		if err != nil || !strings.Contains(string(data), "context7") {
			t.Fatalf("expected global MCP target %s to contain context7: err=%v\n%s", target, err, data)
		}
	}
	claudeAfter, _ := os.ReadFile(claudeJSON)
	if !strings.Contains(string(claudeAfter), `"numStartups": 42`) || !strings.Contains(string(claudeAfter), `"keep"`) || !strings.Contains(string(claudeAfter), `"tail": true`) {
		t.Fatalf("~/.claude.json lost unrelated keys:\n%s", claudeAfter)
	}

	// Disable globally for claude.
	out, err = execute(t, append(base, "mcp", "disable", "context7", "--scope", "global", "--client", "claude", "--json")...)
	if err != nil {
		t.Fatalf("mcp disable --scope global: %v", err)
	}
	disabled := decodeJSON[resourceToggleOutput](t, out)
	if disabled.Action != "disable" || disabled.Scope != "global" || !reflect.DeepEqual(disabled.Clients, []string{"claude"}) {
		t.Fatalf("disable output = %#v", disabled)
	}
	claudeDisabled, _ := os.ReadFile(claudeJSON)
	if strings.Contains(string(claudeDisabled), "context7") || !strings.Contains(string(claudeDisabled), `"numStartups": 42`) {
		t.Fatalf("~/.claude.json after global disable:\n%s", claudeDisabled)
	}

	// Remove from catalog outside a Git repo retires remaining global projections.
	if _, err := execute(t, append(base, "mcp", "remove", "context7", "--json")...); err != nil {
		t.Fatalf("mcp remove outside git repo: %v", err)
	}
	for _, target := range []string{
		filepath.Join(userHome, ".codex", "config.toml"),
		filepath.Join(userHome, ".gemini", "config", "mcp_config.json"),
		filepath.Join(userHome, ".pi", "agent", "mcp.json"),
	} {
		data, err := os.ReadFile(target)
		if err != nil || strings.Contains(string(data), "context7") {
			t.Fatalf("mcp remove left context7 behind in %s: err=%v\n%s", target, err, data)
		}
	}
}

func TestMCPGlobalAutoPromotionMutualExclusionAndRemoveBothScopes(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	_, projectRoot, base := mutationFixture(t)

	if _, err := execute(t, append(base, "mcp", "add", "context7", "--command", "npx")...); err != nil {
		t.Fatalf("mcp add: %v", err)
	}
	if _, err := execute(t, append(base, "mcp", "enable", "context7", "--client", "claude", "--client", "codex")...); err != nil {
		t.Fatalf("project mcp enable: %v", err)
	}

	// Global enable for claude auto-promotes from .mcp.json to ~/.claude.json.
	if _, err := execute(t, append(base, "mcp", "enable", "context7", "--scope", "global", "--client", "claude")...); err != nil {
		t.Fatalf("global mcp enable auto-promote: %v", err)
	}
	projectClaude, err := os.ReadFile(filepath.Join(projectRoot, ".mcp.json"))
	if err != nil || strings.Contains(string(projectClaude), "context7") {
		t.Fatalf("project .mcp.json still has context7 after auto-promotion: err=%v\n%s", err, projectClaude)
	}
	globalClaude, err := os.ReadFile(filepath.Join(userHome, ".claude.json"))
	if err != nil || !strings.Contains(string(globalClaude), "context7") {
		t.Fatalf("global ~/.claude.json missing context7 after auto-promotion: err=%v\n%s", err, globalClaude)
	}

	// Project list shows claude=global, codex=enabled, with scope="project".
	out, err := execute(t, append(base, "mcp", "list", "--json")...)
	if err != nil {
		t.Fatalf("mcp list --json: %v", err)
	}
	listed := decodeJSON[mcpListOutput](t, out)
	if len(listed.Items) != 1 || listed.Items[0].Scope != "project" || listed.Items[0].Clients["claude"] != "global" || listed.Items[0].Clients["codex"] != "enabled" {
		t.Fatalf("mcp list --json = %+v", listed)
	}

	// Re-enabling claude in project scope is refused while global scope is active.
	if _, err := execute(t, append(base, "mcp", "enable", "context7", "--client", "claude")...); err == nil || !strings.Contains(err.Error(), "globally configured") {
		t.Fatalf("expected global mutual-exclusion conflict, got: %v", err)
	}

	// mcp remove retires both codex (project) and claude (global).
	if _, err := execute(t, append(base, "mcp", "remove", "context7")...); err != nil {
		t.Fatalf("mcp remove: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(projectRoot, ".codex", "config.toml")); strings.Contains(string(data), "context7") {
		t.Fatalf("project codex config still contains context7:\n%s", data)
	}
	if data, _ := os.ReadFile(filepath.Join(userHome, ".claude.json")); strings.Contains(string(data), "context7") {
		t.Fatalf("global claude config still contains context7:\n%s", data)
	}
}

func TestCommandsAndAgentsScopeSymmetryAndSingleScopeRejection(t *testing.T) {
	userHome := t.TempDir()
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	nonGitDir := t.TempDir()
	t.Setenv("HOME", userHome)

	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills", "local", "shared"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(resourceRoot, "commands", "shared", "build.md"), "# build\n")
	writeFile(filepath.Join(resourceRoot, "agents", "shared", "reviewer.md"), "# reviewer\n")
	writeFile(filepath.Join(resourceRoot, "hooks", "shared", "guard.sh"), "#!/bin/sh\n")

	// Global commands and default (global) agents work outside any Git repo.
	t.Chdir(nonGitDir)
	noProj := []string{"--resources", resourceRoot}

	out, err := execute(t, append(noProj, "commands", "enable", "shared/build.md", "--scope", "global", "--client", "claude", "--client", "codex", "--client", "pi", "--json")...)
	if err != nil {
		t.Fatalf("commands enable --scope global outside git repo: %v", err)
	}
	cmdGlobal := decodeJSON[userResourceToggleOutput](t, out)
	if cmdGlobal.Scope != "global" || !reflect.DeepEqual(cmdGlobal.Clients, []string{"claude", "codex", "pi"}) {
		t.Fatalf("commands global output = %#v", cmdGlobal)
	}
	for _, link := range []string{
		filepath.Join(userHome, ".claude", "commands", "build.md"),
		filepath.Join(userHome, ".codex", "prompts", "build.md"),
		filepath.Join(userHome, ".pi", "agent", "prompts", "build.md"),
	} {
		if _, err := os.Readlink(link); err != nil {
			t.Fatalf("missing global command symlink %s: %v", link, err)
		}
	}

	out, err = execute(t, append(noProj, "agents", "enable", "shared/reviewer.md", "--client", "claude", "--client", "codex", "--client", "agy", "--json")...)
	if err != nil {
		t.Fatalf("agents enable (default global) outside git repo: %v", err)
	}
	agentGlobal := decodeJSON[userResourceToggleOutput](t, out)
	if agentGlobal.Scope != "global" || !reflect.DeepEqual(agentGlobal.Clients, []string{"claude", "codex", "agy"}) {
		t.Fatalf("agents global output = %#v", agentGlobal)
	}
	if _, err := os.Readlink(filepath.Join(userHome, ".gemini", "config", "agents", "reviewer.md")); err != nil {
		t.Fatalf("missing agy global agent symlink: %v", err)
	}

	// Project commands and project agents coexist independently with global links.
	withProj := []string{"--resources", resourceRoot, "--project", projectRoot}
	if _, err := execute(t, append(withProj, "commands", "enable", "shared/build.md", "--client", "pi", "--json")...); err != nil {
		t.Fatalf("commands enable project: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(projectRoot, ".pi", "prompts", "build.md")); err != nil {
		t.Fatalf("missing project pi command symlink: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(userHome, ".pi", "agent", "prompts", "build.md")); err != nil {
		t.Fatalf("global pi command symlink disappeared: %v", err)
	}

	out, err = execute(t, append(withProj, "agents", "enable", "shared/reviewer.md", "--scope", "project", "--client", "claude", "--client", "codex", "--json")...)
	if err != nil {
		t.Fatalf("agents enable --scope project: %v", err)
	}
	agentProject := decodeJSON[userResourceToggleOutput](t, out)
	if agentProject.Scope != "project" || !reflect.DeepEqual(agentProject.Clients, []string{"claude", "codex"}) {
		t.Fatalf("agents project output = %#v", agentProject)
	}
	if _, err := os.Readlink(filepath.Join(projectRoot, ".claude", "agents", "reviewer.md")); err != nil {
		t.Fatalf("missing project claude agent symlink: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(projectRoot, ".codex", "agents", "reviewer.md")); err != nil {
		t.Fatalf("missing project codex agent symlink: %v", err)
	}

	// Agy does not support project agents; Pi does not support agents in either scope.
	if _, err := execute(t, append(withProj, "agents", "enable", "shared/reviewer.md", "--scope", "project", "--client", "agy")...); err == nil {
		t.Fatal("agy unexpectedly accepted for project agents")
	}
	if _, err := execute(t, append(withProj, "agents", "enable", "shared/reviewer.md", "--client", "pi")...); err == nil {
		t.Fatal("pi unexpectedly accepted for global agents")
	}

	// Invalid scope and single-scope --scope flag rejection.
	if _, err := execute(t, append(withProj, "commands", "list", "--scope", "bogus")...); err == nil || ExitCode(err) != ExitUsage {
		t.Fatalf("commands list --scope bogus error = %v", err)
	}
	if _, err := execute(t, append(withProj, "agents", "list", "--scope", "bogus")...); err == nil || ExitCode(err) != ExitUsage {
		t.Fatalf("agents list --scope bogus error = %v", err)
	}
	if _, err := execute(t, append(withProj, "hooks", "list", "--scope", "global")...); err == nil {
		t.Fatal("single-scope hooks list unexpectedly accepted --scope")
	}
	if _, err := execute(t, append(withProj, "output-styles", "list", "--scope", "project")...); err == nil {
		t.Fatal("single-scope output-styles list unexpectedly accepted --scope")
	}
}

func TestDoctorReportsMCPAndMultiScopeUserResourceIssues(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	resourceRoot, projectRoot, base := mutationFixture(t)

	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(resourceRoot, "mcp", "mcp.json"), `{"mcpServers":{"context7":{"type":"stdio","command":"npx"}}}`)
	writeFile(filepath.Join(resourceRoot, "commands", "shared", "build.md"), "# build\n")
	writeFile(filepath.Join(resourceRoot, "agents", "shared", "reviewer.md"), "# reviewer\n")

	// 1. MCP project duplicate (same managed definition in both .mcp.json and ~/.claude.json).
	writeFile(filepath.Join(projectRoot, ".mcp.json"), `{"mcpServers":{"context7":{"type":"stdio","command":"npx"}}}`)
	writeFile(filepath.Join(userHome, ".claude.json"), `{"mcpServers":{"context7":{"type":"stdio","command":"npx"}}}`)
	// 2. MCP global conflict (different definition in ~/.codex/config.toml).
	writeFile(filepath.Join(userHome, ".codex", "config.toml"), "[mcp_servers.context7]\ncommand = \"other\"\n")
	// 3. Global command conflict.
	writeFile(filepath.Join(userHome, ".claude", "commands", "build.md"), "unmanaged\n")
	// 4. Project agent conflict.
	writeFile(filepath.Join(projectRoot, ".codex", "agents", "reviewer.md"), "unmanaged\n")

	out, err := execute(t, append(base, "doctor", "--json")...)
	if err == nil {
		t.Fatal("doctor unexpectedly reported healthy")
	}
	_, report := decodeFailureDetails[doctorOutput](t, out)
	if report.Healthy {
		t.Fatalf("doctor report healthy=true, issues=%+v", report.Issues)
	}

	hasIssue := func(kind, resource, clientName, scope, state string) bool {
		for _, issue := range report.Issues {
			if issue.Kind == kind && issue.Resource == resource && issue.Client == clientName && issue.Scope == scope && issue.State == state {
				return true
			}
		}
		return false
	}
	for _, want := range []struct {
		kind, resource, client, scope, state string
	}{
		{"mcp", "context7", "claude", "project", "duplicate"},
		{"mcp", "context7", "codex", "global", "conflict"},
		{"command", "shared/build.md", "claude", "global", "conflict"},
		{"agent", "shared/reviewer.md", "codex", "project", "conflict"},
	} {
		if !hasIssue(want.kind, want.resource, want.client, want.scope, want.state) {
			t.Errorf("doctor missing issue %+v; got %+v", want, report.Issues)
		}
	}
}

func TestPiEndToEndCLI(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	resourceRoot, projectRoot, base := mutationFixture(t)

	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(resourceRoot, "commands", "shared", "build.md"), "# build\n")
	writeFile(filepath.Join(resourceRoot, "system-prompts", "pi-prompt", "AGENTS.md"), "# Pi Prompt\n")

	// Skills: project -> global auto-promotion for pi.
	if _, err := execute(t, append(base, "skills", "enable", "local-shared/core/alpha", "--client", "pi")...); err != nil {
		t.Fatalf("skills enable pi project: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(projectRoot, ".pi", "skills", "alpha")); err != nil {
		t.Fatalf("missing .pi/skills/alpha: %v", err)
	}
	if _, err := execute(t, append(base, "skills", "enable", "local-shared/core/alpha", "--scope", "global", "--client", "pi")...); err != nil {
		t.Fatalf("skills enable pi global: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(projectRoot, ".pi", "skills", "alpha")); !os.IsNotExist(err) {
		t.Fatalf(".pi/skills/alpha not retired on global promotion: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(userHome, ".pi", "agent", "skills", "alpha")); err != nil {
		t.Fatalf("missing ~/.pi/agent/skills/alpha: %v", err)
	}

	// MCP: project -> global auto-promotion for pi.
	if _, err := execute(t, append(base, "mcp", "add", "docs", "--url", "https://mcp.example.com/mcp")...); err != nil {
		t.Fatalf("mcp add: %v", err)
	}
	if _, err := execute(t, append(base, "mcp", "enable", "docs", "--client", "pi")...); err != nil {
		t.Fatalf("mcp enable pi project: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(projectRoot, ".pi", "mcp.json")); err != nil || !strings.Contains(string(data), "docs") {
		t.Fatalf("missing .pi/mcp.json entry: err=%v\n%s", err, data)
	}
	if _, err := execute(t, append(base, "mcp", "enable", "docs", "--scope", "global", "--client", "pi")...); err != nil {
		t.Fatalf("mcp enable pi global: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(userHome, ".pi", "agent", "mcp.json")); err != nil || !strings.Contains(string(data), "docs") {
		t.Fatalf("missing ~/.pi/agent/mcp.json entry: err=%v\n%s", err, data)
	}
	if data, _ := os.ReadFile(filepath.Join(projectRoot, ".pi", "mcp.json")); strings.Contains(string(data), "docs") {
		t.Fatalf(".pi/mcp.json not retired on global promotion:\n%s", data)
	}

	// Commands: project + global coexistence for pi.
	if _, err := execute(t, append(base, "commands", "enable", "shared/build.md", "--client", "pi")...); err != nil {
		t.Fatalf("commands enable pi project: %v", err)
	}
	if _, err := execute(t, append(base, "commands", "enable", "shared/build.md", "--scope", "global", "--client", "pi")...); err != nil {
		t.Fatalf("commands enable pi global: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(projectRoot, ".pi", "prompts", "build.md")); err != nil {
		t.Fatalf("missing .pi/prompts/build.md: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(userHome, ".pi", "agent", "prompts", "build.md")); err != nil {
		t.Fatalf("missing ~/.pi/agent/prompts/build.md: %v", err)
	}

	// System prompt: build + enable pi-prompt -> ~/.pi/agent/AGENTS.md.
	if _, err := execute(t, append(base, "prompts", "build", "pi-prompt")...); err != nil {
		t.Fatalf("prompt build pi-prompt: %v", err)
	}
	if _, err := execute(t, append(base, "prompts", "enable", "pi-prompt")...); err != nil {
		t.Fatalf("prompt enable pi-prompt: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(userHome, ".pi", "agent", "AGENTS.md")); err != nil {
		t.Fatalf("missing ~/.pi/agent/AGENTS.md: %v", err)
	}

	// Doctor must report healthy across all Pi projections.
	out, err := execute(t, append(base, "doctor", "--json")...)
	if err != nil {
		t.Fatalf("doctor --json failed: %v\n%s", err, out)
	}
	report := decodeJSON[doctorOutput](t, out)
	if !report.Healthy || len(report.Issues) != 0 {
		t.Fatalf("doctor unhealthy: %+v", report)
	}
}
