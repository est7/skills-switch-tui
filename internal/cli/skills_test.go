package cli

import (
	"os"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"strings"
	"testing"
)

func TestSkillsDiscoverReportsUnmanagedProjectAndGlobalSkillsInStableOrder(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	if err := os.Mkdir(filepath.Join(resourceRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	claudeProjectSkill := filepath.Join(projectRoot, ".claude", "skills", "beta")
	codexProjectSkill := filepath.Join(projectRoot, ".agents", "skills", "zeta")
	codexGlobalSkill := filepath.Join(userHome, ".agents", "skills", "global-tool")
	writeCLISkill(t, claudeProjectSkill, "beta")
	writeCLISkill(t, codexProjectSkill, "zeta")
	writeCLISkill(t, codexGlobalSkill, "global-tool")

	codexProjectTarget := filepath.Join(projectRoot, ".agents", "skills")
	if err := os.MkdirAll(filepath.Join(codexProjectTarget, "not-a-skill"), 0o755); err != nil {
		t.Fatal(err)
	}
	managedTarget := filepath.Join(t.TempDir(), "managed")
	writeCLISkill(t, managedTarget, "managed")
	if err := os.Symlink(managedTarget, filepath.Join(codexProjectTarget, "managed")); err != nil {
		t.Fatal(err)
	}

	base := []string{"--resources", resourceRoot, "--project", projectRoot, "skills", "discover"}
	output, err := execute(t, append(base, "--json")...)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		Client string `json:"client"`
		Scope  string `json:"scope"`
		Name   string `json:"name"`
		Path   string `json:"path"`
	}
	type listData struct {
		Items     []row `json:"items"`
		Total     int   `json:"total"`
		Truncated bool  `json:"truncated"`
	}
	got := decodeJSON[listData](t, output)
	want := []row{
		{Client: "claude", Scope: "project", Name: "beta", Path: claudeProjectSkill},
		{Client: "codex", Scope: "global", Name: "global-tool", Path: codexGlobalSkill},
		{Client: "codex", Scope: "project", Name: "zeta", Path: codexProjectSkill},
	}
	if !reflect.DeepEqual(got.Items, want) || got.Total != 3 || got.Truncated {
		t.Fatalf("skills discover = %#v, want %#v", got, want)
	}

	human, err := execute(t, append(base, "--scope", "project", "--pretty")...)
	if err != nil {
		t.Fatal(err)
	}
	wantFields := []string{
		"CLIENT", "SCOPE", "NAME", "PATH",
		"claude", "project", "beta", claudeProjectSkill,
		"codex", "project", "zeta", codexProjectSkill,
	}
	if fields := strings.Fields(string(human)); !reflect.DeepEqual(fields, wantFields) {
		t.Fatalf("skills discover table fields = %#v, want %#v\n%s", fields, wantFields, human)
	}
}

func TestSkillsDiscoverMissingTargetsReturnsEmptyJSON(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	if err := os.Mkdir(filepath.Join(resourceRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	output, err := execute(t, "--resources", resourceRoot, "--project", projectRoot, "skills", "discover", "--json")
	if err != nil {
		t.Fatalf("skills discover with missing targets: %v", err)
	}
	got := decodeJSON[discoverListOutput](t, output)
	if got.Items == nil || len(got.Items) != 0 || got.Total != 0 || got.Truncated {
		t.Fatalf("empty discovery JSON = %#v, want empty items list", got)
	}
}

func TestSkillsDiscoverHelpIsLocalized(t *testing.T) {
	help, err := execute(t, "--lang", "zh", "--pretty", "skills", "discover", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"发现客户端目标目录中未受管理的 Skills", "发现作用域：project、global 或 all", "输出 JSON"} {
		if !strings.Contains(string(help), want) {
			t.Fatalf("Chinese skills discover help omitted %q:\n%s", want, help)
		}
	}
}

func TestSkillsAdoptJSONMovesUnmanagedSkillAndReportsStableResult(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(projectRoot, ".agents", "skills", "portable")
	writeCLISkill(t, original, "portable")

	output, err := execute(t,
		"--resources", resourceRoot,
		"--project", projectRoot,
		"skills", "adopt", original,
		"--group", "tools",
		"--json",
	)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		Path     string `json:"path"`
		SkillID  string `json:"skillId"`
		SSOTPath string `json:"ssotPath"`
		Status   string `json:"status"`
		Reason   string `json:"reason"`
	}
	got := decodeJSON[[]row](t, output)
	ssot := filepath.Join(resourceRoot, "skills", "local", "shared", "tools", "portable")
	want := []row{{Path: original, SkillID: "local-shared/tools/portable", SSOTPath: ssot, Status: "adopted"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("skills adopt = %#v, want %#v", got, want)
	}
	if info, err := os.Lstat(original); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		t.Fatalf("adopted .agents/skills projection = info=%v err=%v; want managed copy dir", info, err)
	}
	if _, err := os.Stat(filepath.Join(original, ".rig-managed.json")); err != nil {
		t.Fatalf("adopted .agents/skills projection missing managed copy marker: %v", err)
	}
}

func TestSkillsAdoptRendersEveryOutcomeBeforeReturningAggregateError(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	writeCLISkill(t, outside, "outside")
	valid := filepath.Join(projectRoot, ".agents", "skills", "valid")
	writeCLISkill(t, valid, "valid")

	output, err := execute(t,
		"--resources", resourceRoot,
		"--project", projectRoot,
		"skills", "adopt", outside, valid,
		"--json",
	)
	if err == nil {
		t.Fatal("mixed adopt outcomes must return an error")
	}
	_, got := decodeFailureDetails[[]map[string]any](t, output)
	if len(got) != 2 || got[0]["status"] != "refused" || got[1]["status"] != "adopted" {
		t.Fatalf("mixed adopt results = %#v", got)
	}
}

func TestSkillsAdoptHelpIsLocalized(t *testing.T) {
	help, err := execute(t, "--lang", "zh", "--pretty", "skills", "adopt", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"将未受管理的 Skills 纳入本地目录", "本地作用域", "组目录", "输出 JSON"} {
		if !strings.Contains(string(help), want) {
			t.Fatalf("Chinese skills adopt help omitted %q:\n%s", want, help)
		}
	}
}

func TestSkillsDeleteRemovesLocalSkillOnlyWithConfirmation(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sourcesRoot := filepath.Join(resourceRoot, "skills")
	writeCLISkill(t, filepath.Join(sourcesRoot, "local", "shared", "core", "alpha"), "alpha")
	writeCLISkill(t, filepath.Join(sourcesRoot, "local", "shared", "core", "beta"), "beta")
	base := []string{"--resources", resourceRoot, "--project", projectRoot}

	if _, err := execute(t, append(base, "skills", "delete", "local-shared/core/alpha")...); err == nil || ExitCode(err) != ExitUsage {
		t.Fatalf("delete without --confirm must fail with exit 2, got %v (exit %d)", err, ExitCode(err))
	}
	if _, err := execute(t, append(base, "skills", "delete", "local-shared/core/alpha", "--yes")...); err == nil || ExitCode(err) != ExitUsage {
		t.Fatalf("delete with --yes must be rejected with exit 2, got %v (exit %d)", err, ExitCode(err))
	}
	if _, err := os.Stat(filepath.Join(sourcesRoot, "local", "shared", "core", "alpha", "SKILL.md")); err != nil {
		t.Fatalf("skill removed without confirmation: %v", err)
	}

	if _, err := execute(t, append(base, "skills", "delete", "local-shared/core/alpha", "--confirm", "local-shared/core/alpha")...); err != nil {
		t.Fatalf("delete skill: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sourcesRoot, "local", "shared", "core", "alpha")); !os.IsNotExist(err) {
		t.Fatal("skill directory not removed")
	}
	if _, err := os.Stat(filepath.Join(sourcesRoot, "local", "shared", "core", "beta", "SKILL.md")); err != nil {
		t.Fatalf("sibling skill removed: %v", err)
	}

	if _, err := execute(t, append(base, "skills", "delete", "local-shared/core", "--confirm", "local-shared/core")...); err != nil {
		t.Fatalf("delete group: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sourcesRoot, "local", "shared", "core")); !os.IsNotExist(err) {
		t.Fatal("group directory not removed")
	}
}

func TestSkillsDeleteRejectsVendorArchivedAndUnknown(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sourcesRoot := filepath.Join(resourceRoot, "skills")
	writeCLISkill(t, filepath.Join(sourcesRoot, "vendor", "shared", "repo", "skills", "tool"), "tool")
	base := []string{"--resources", resourceRoot, "--project", projectRoot}

	for _, id := range []string{"vendor-shared/repo/skills/tool", "vendor-shared/repo", "local-shared/nope"} {
		if _, err := execute(t, append(base, "skills", "delete", id, "--confirm", id)...); err == nil {
			t.Fatalf("delete of %q must be rejected", id)
		}
	}
	if _, err := os.Stat(filepath.Join(sourcesRoot, "vendor", "shared", "repo")); err != nil {
		t.Fatalf("vendor source removed by skills delete: %v", err)
	}
}

func TestSkillsDeleteRollsBackProjectionsWhenRemoveFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod read-only directory does not fail removal for root")
	}
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sourcesRoot := filepath.Join(resourceRoot, "skills")
	groupDir := filepath.Join(sourcesRoot, "local", "shared", "core")
	skillDir := filepath.Join(groupDir, "alpha")
	writeCLISkill(t, skillDir, "alpha")

	base := []string{"--resources", resourceRoot, "--project", projectRoot}
	if _, err := execute(t, append(base, "skills", "enable", "local-shared/core/alpha", "--client", "claude")...); err != nil {
		t.Fatalf("enable alpha: %v", err)
	}
	projected := filepath.Join(projectRoot, ".claude", "skills", "alpha")
	if _, err := os.Lstat(projected); err != nil {
		t.Fatalf("expected projection %s before delete: %v", projected, err)
	}

	// Make parent groupDir read-only so deleting skillDir fails inside RetireAndRemove.
	if err := os.Chmod(groupDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(groupDir, 0o755) })

	if _, err := execute(t, append(base, "skills", "delete", "local-shared/core/alpha", "--confirm", "local-shared/core/alpha")...); err == nil {
		t.Fatal("expected skills delete to fail when SSOT parent directory is read-only")
	}
	// Retired projection MUST be rolled back intact!
	target, err := os.Readlink(projected)
	if err != nil {
		t.Fatalf("retired projection was not rolled back after failed SSOT delete: %v", err)
	}
	if target != skillDir {
		t.Fatalf("rolled-back projection target = %q, want %q", target, skillDir)
	}
}

func TestSkillsDeleteSurfacesStagingCleanupWarnings(t *testing.T) {
	if goruntime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0o555 enforcement requires non-root POSIX")
	}
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	scopeRoot := filepath.Join(resourceRoot, "skills", "local", "shared")
	groupDir := filepath.Join(scopeRoot, "core")
	alphaDir := filepath.Join(groupDir, "alpha")
	betaDir := filepath.Join(groupDir, "beta")
	writeCLISkill(t, alphaDir, "alpha")
	writeCLISkill(t, betaDir, "beta")
	t.Cleanup(func() {
		_ = filepath.WalkDir(scopeRoot, func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})

	base := []string{"--resources", resourceRoot, "--project", projectRoot}
	if _, err := execute(t, append(base, "skills", "enable", "local-shared/core/alpha", "--client", "claude")...); err != nil {
		t.Fatalf("enable alpha: %v", err)
	}
	if _, err := execute(t, append(base, "skills", "enable", "local-shared/core/beta", "--client", "claude")...); err != nil {
		t.Fatalf("enable beta: %v", err)
	}

	// Read-only child causes trash cleanup to warn after atomic group rename commits.
	if err := os.Chmod(alphaDir, 0o555); err != nil {
		t.Fatal(err)
	}

	out, err := execute(t, append(base, "skills", "delete", "local-shared/core", "--confirm", "local-shared/core", "--json")...)
	if err != nil {
		t.Fatalf("skills delete group --json with cleanup warning failed: %v\n%s", err, out)
	}
	deleted := decodeJSON[skillDeleteOutput](t, out)
	if !deleted.Group || len(deleted.Warnings) != 1 || !strings.Contains(deleted.Warnings[0], ".rig-rm-") {
		t.Fatalf("expected staging cleanup warning in JSON output, got %+v", deleted)
	}
	if _, err := os.Stat(groupDir); !os.IsNotExist(err) {
		t.Fatalf("groupDir %s still exists after committed stage delete", groupDir)
	}
	for _, name := range []string{"alpha", "beta"} {
		if _, err := os.Lstat(filepath.Join(projectRoot, ".claude", "skills", name)); !os.IsNotExist(err) {
			t.Fatalf("projection %s still exists after group delete", name)
		}
	}
}

func TestSkillsDeleteRejectsPartialClientCleanup(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(resourceRoot, "skills", "local", "shared", "core", "alpha")
	writeCLISkill(t, skillDir, "alpha")
	base := []string{"--resources", resourceRoot, "--project", projectRoot}
	_, err := execute(t, append(base, "skills", "delete", "local-shared/core/alpha", "--confirm", "local-shared/core/alpha", "--client", "codex")...)
	if err == nil || !strings.Contains(err.Error(), "cannot limit cleanup") {
		t.Fatalf("partial delete error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(skillDir, "SKILL.md")); err != nil {
		t.Fatalf("partial delete removed the shared provider: %v", err)
	}
}

func TestMCPAddAndRemoveRoundTrip(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sourcesRoot := filepath.Join(resourceRoot, "skills")
	writeCLISkill(t, filepath.Join(sourcesRoot, "local", "shared", "core", "alpha"), "alpha")
	base := []string{"--resources", resourceRoot, "--project", projectRoot}

	if _, err := execute(t, append(base, "mcp", "add", "grafana", "--url", "https://mcp.example.com")...); err != nil {
		t.Fatalf("mcp add http: %v", err)
	}
	if _, err := execute(t, append(base, "mcp", "add", "context7", "--command", "npx", "--arg", "-y")...); err != nil {
		t.Fatalf("mcp add stdio: %v", err)
	}
	out, err := execute(t, append(base, "mcp", "list", "--json")...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "grafana") || !strings.Contains(string(out), "context7") {
		t.Fatalf("added servers not listed: %s", out)
	}
	if _, err := execute(t, append(base, "mcp", "add", "grafana", "--url", "https://x")...); err == nil {
		t.Fatal("duplicate add must fail")
	}
	if _, err := execute(t, append(base, "mcp", "add", "ambiguous")...); err == nil {
		t.Fatal("add without --command or --url must fail")
	}
	if _, err := execute(t, append(base, "mcp", "remove", "grafana")...); err != nil {
		t.Fatalf("mcp remove: %v", err)
	}
	out, err = execute(t, append(base, "mcp", "list", "--json")...)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "grafana") {
		t.Fatalf("removed server still listed: %s", out)
	}
	if !strings.Contains(string(out), "context7") {
		t.Fatalf("unrelated server dropped: %s", out)
	}
}

func TestSkillsCreateScaffoldsADiscoverableLocalSkill(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	base := []string{"--resources", resourceRoot, "--project", projectRoot}

	if _, err := execute(t, append(base, "skills", "create", "make-goal", "--description", "Draft a goal.")...); err != nil {
		t.Fatalf("skills create: %v", err)
	}
	skillFile := filepath.Join(resourceRoot, "skills", "local", "shared", "make-goal", "SKILL.md")
	if _, err := os.Stat(skillFile); err != nil {
		t.Fatalf("scaffolded SKILL.md missing: %v", err)
	}

	out, err := execute(t, append(base, "skills", "list", "--json")...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "local-shared/make-goal/make-goal") {
		t.Fatalf("created skill not listed: %s", out)
	}

	// Re-creating the same skill fails.
	if _, err := execute(t, append(base, "skills", "create", "make-goal")...); err == nil {
		t.Fatal("duplicate skills create must fail")
	}
}

func TestSkillCommandsIgnoreMCPOnlyClientsAndRejectTheirScope(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	registry := `version: 1
clients:
  mcp-only:
    projectMCPFile: .mcp-only.json
    projectMCPFormat: claude-json
`
	if err := os.WriteFile(filepath.Join(resourceRoot, "registry.yaml"), []byte(registry), 0o644); err != nil {
		t.Fatal(err)
	}
	base := []string{"--resources", resourceRoot, "--project", projectRoot}
	if _, err := execute(t, append(base, "skills", "create", "valid")...); err != nil {
		t.Fatal(err)
	}
	for _, command := range [][]string{{"skills", "list", "--json"}, {"status", "--json"}, {"doctor", "--json"}} {
		if _, err := execute(t, append(base, command...)...); err != nil {
			t.Fatalf("%v failed because of an MCP-only client: %v", command, err)
		}
	}
	if _, err := execute(t, append(base, "skills", "create", "invalid", "--scope", "mcp-only")...); err == nil || !strings.Contains(err.Error(), "does not support skills") {
		t.Fatalf("MCP-only Skill scope error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(resourceRoot, "skills", "local", "mcp-only")); !os.IsNotExist(err) {
		t.Fatalf("invalid scope wrote to disk: %v", err)
	}
}

func TestSourceAddRequiresDerivableNameOrExplicitFlag(t *testing.T) {
	resourceRoot := t.TempDir()
	_, err := execute(t, "--resources", resourceRoot, "sources", "add", "https://example.com/")
	if err == nil {
		t.Fatal("source add with no derivable name must fail")
	}
	if !strings.Contains(err.Error(), "source name is required") {
		t.Fatalf("error = %v, want name-required message", err)
	}
}

func TestMCPImportAddsWrapperAndBareDefinitions(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sourcesRoot := filepath.Join(resourceRoot, "skills")
	writeCLISkill(t, filepath.Join(sourcesRoot, "local", "shared", "core", "alpha"), "alpha")
	base := []string{"--resources", resourceRoot, "--project", projectRoot}

	wrapper := `{"mcpServers":{"grafana":{"type":"http","url":"https://mcp.example.com"},"context7":{"command":"npx"}}}`
	if _, err := execute(t, append(base, "mcp", "import", wrapper)...); err != nil {
		t.Fatalf("import wrapper: %v", err)
	}
	out, err := execute(t, append(base, "mcp", "list", "--json")...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "grafana") || !strings.Contains(string(out), "context7") {
		t.Fatalf("imported wrapper servers not listed: %s", out)
	}

	if _, err := execute(t, append(base, "mcp", "import", `{"command":"deno"}`)...); err == nil {
		t.Fatal("bare object without --name must fail")
	}
	if _, err := execute(t, append(base, "mcp", "import", `{"command":"deno"}`, "--name", "denomcp")...); err != nil {
		t.Fatalf("import bare with --name: %v", err)
	}

	defFile := filepath.Join(t.TempDir(), "server.json")
	if err := os.WriteFile(defFile, []byte(`{"mcpServers":{"fromfile":{"url":"https://f"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := execute(t, append(base, "mcp", "import", "--file", defFile)...); err != nil {
		t.Fatalf("import from file: %v", err)
	}
	out, err = execute(t, append(base, "mcp", "list", "--json")...)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"grafana", "context7", "denomcp", "fromfile"} {
		if !strings.Contains(string(out), name) {
			t.Fatalf("server %q missing after imports: %s", name, out)
		}
	}

	// A wrapper where one name already exists is rejected whole: the new sibling
	// must not be partially written.
	if _, err := execute(t, append(base, "mcp", "import", `{"mcpServers":{"grafana":{"url":"https://y"},"brandnew":{"url":"https://z"}}}`)...); err == nil {
		t.Fatal("import with a pre-existing name must fail")
	}
	out, err = execute(t, append(base, "mcp", "list", "--json")...)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "brandnew") {
		t.Fatalf("partial import wrote a server despite a conflict: %s", out)
	}
}
