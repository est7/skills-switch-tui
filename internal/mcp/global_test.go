package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/filelock"
)

func testDualScopeManager(projectRoot, userHome string, servers map[string]Server) Manager {
	return NewManagerWithUserHome(projectRoot, userHome, Catalog{Servers: servers}, client.DefaultRegistry())
}

func TestGlobalClaudeJSONPreservesUnrelatedKeysNumbersAndNoTrailingNewline(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()
	claudePath := filepath.Join(home, ".claude.json")

	// Build a realistic ~/.claude.json with 100+ unrelated keys, a large 64-bit
	// integer literal, nested projects, HTML characters, and NO trailing newline.
	var prefix strings.Builder
	prefix.WriteString("{\n")
	prefix.WriteString("  \"numStartups\": 421,\n")
	prefix.WriteString("  \"largeTimestampNs\": 9007199254740993,\n")
	prefix.WriteString("  \"urlWithAmp\": \"https://example.com/?a=1&b=2<tag>\",\n")
	for i := 0; i < 105; i++ {
		fmt.Fprintf(&prefix, "  \"stateKey%03d\": {\"count\": %d, \"enabled\": %t},\n", i, i*17, i%2 == 0)
	}
	prefix.WriteString("  \"mcpServers\": ")
	mcpSection := "{\n    \"nowledge-mem\": {\n      \"type\": \"http\",\n      \"url\": \"http://127.0.0.1:14242/mcp\",\n      \"headers\": {\n        \"APP\": \"claude\"\n      }\n    }\n  }"
	suffix := ",\n  \"projects\": {\n    \"/Users/example/repo\": {\n      \"mcpServers\": {\n        \"figma\": {\n          \"type\": \"http\",\n          \"url\": \"https://mcp.figma.com/mcp\"\n        }\n      }\n    }\n  },\n  \"oauthAccount\": {\n    \"accountUuid\": \"00000000-0000-0000-0000-000000000001\"\n  }\n}"
	original := prefix.String() + mcpSection + suffix

	writeTestFile(t, claudePath, original)
	if err := os.Chmod(claudePath, 0o644); err != nil {
		t.Fatal(err)
	}

	manager := testDualScopeManager(project, home, map[string]Server{
		"exa": {
			Name:      "exa",
			Transport: TransportHTTP,
			URL:       "https://mcp.exa.ai/mcp?tools=get_code_context_exa&mode=fast",
			Headers:   map[string]string{"x-api-key": "${EXA_API_KEY}"},
		},
	})

	if err := manager.Apply([]Operation{{Server: "exa", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("enable global claude MCP: %v", err)
	}

	enabled := readTestFile(t, claudePath)
	if !strings.HasPrefix(enabled, prefix.String()) {
		t.Fatalf("bytes before mcpServers were altered")
	}
	if !strings.HasSuffix(enabled, suffix) {
		t.Fatalf("bytes after mcpServers (including no trailing newline) were altered")
	}
	if strings.Contains(enabled, `\u0026`) {
		t.Fatalf("HTML ampersand in URL was unexpectedly escaped:\n%s", enabled)
	}
	if !strings.Contains(enabled, `"https://mcp.exa.ai/mcp?tools=get_code_context_exa&mode=fast"`) {
		t.Fatalf("enabled config missing unescaped exa URL")
	}
	if info, err := os.Stat(claudePath); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("existing mode changed: %v, %v", info.Mode().Perm(), err)
	}

	// StateAt checks: global is enabled, project sees StateGlobal.
	if got, err := manager.StateAt("exa", client.Claude, ScopeGlobal); err != nil || got != StateEnabled {
		t.Fatalf("StateAt(global) = %q, %v; want enabled", got, err)
	}
	if got, err := manager.StateAt("exa", client.Claude, ScopeProject); err != nil || got != StateGlobal {
		t.Fatalf("StateAt(project) = %q, %v; want global", got, err)
	}

	// Disabling returns the file byte-for-byte to original!
	if err := manager.Apply([]Operation{{Server: "exa", Client: client.Claude, Scope: ScopeGlobal, Enabled: false}}); err != nil {
		t.Fatalf("disable global claude MCP: %v", err)
	}
	disabled := readTestFile(t, claudePath)
	if disabled != original {
		t.Fatalf("disable did not restore ~/.claude.json byte-for-byte.\nlen(got)=%d len(want)=%d", len(disabled), len(original))
	}
}

func TestGlobalClaudeJSONWithoutMCPServersKeyCreatesAndPreservesRest(t *testing.T) {
	home := t.TempDir()
	claudePath := filepath.Join(home, ".claude.json")
	original := "{\n  \"numStartups\": 7,\n  \"largeInt\": 9007199254740993\n}"
	writeTestFile(t, claudePath, original)

	manager := testDualScopeManager("", home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})

	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("enable global claude MCP without mcpServers key: %v", err)
	}
	got := readTestFile(t, claudePath)
	if !strings.HasPrefix(got, "{\n  \"numStartups\": 7,\n  \"largeInt\": 9007199254740993,\n") {
		t.Fatalf("prefix altered:\n%s", got)
	}
	if strings.HasSuffix(got, "\n") {
		t.Fatalf("unexpectedly added trailing newline:\n%q", got)
	}
	if state, err := manager.StateAt("context7", client.Claude, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("StateAt(global) = %q, %v; want enabled", state, err)
	}
}

func TestJSONCSplicePreservesCommentsOnFirstChildRemovalAndTrailingCommas(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, ".mcp.json")
	original := `{
  "mcpServers": {
    "context7": {
      "type": "stdio",
      "command": "npx"
    },
    // Comment belonging to project-owned must survive!
    "project-owned": {
      "command": "keep-me"
    },
  },
  "unrelated": true
}
`
	writeTestFile(t, path, original)
	manager := testDualScopeManager(project, t.TempDir(), map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})

	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: false}}); err != nil {
		t.Fatalf("disable first-child server: %v", err)
	}
	got := readTestFile(t, path)
	for _, want := range []string{
		"// Comment belonging to project-owned must survive!",
		`"project-owned"`,
		`"unrelated": true`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("first-child removal lost %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"context7"`) {
		t.Fatalf("context7 still present:\n%s", got)
	}
}

func TestJSONCSplicePreservesInlineCommentOnTailRemoval(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, ".mcp.json")
	original := `{
  "mcpServers": {
    "project-owned": {
      "command": "keep-me"
    }, // inline comment on project-owned
    "context7": {
      "type": "stdio",
      "command": "npx"
    }
  }
}
`
	writeTestFile(t, path, original)
	manager := testDualScopeManager(project, t.TempDir(), map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})

	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: false}}); err != nil {
		t.Fatalf("disable tail server with comment: %v", err)
	}
	got := readTestFile(t, path)
	if !strings.Contains(got, "// inline comment on project-owned") || !strings.Contains(got, `"project-owned"`) {
		t.Fatalf("tail removal lost sibling or inline comment:\n%s", got)
	}
	if strings.Contains(got, `"context7"`) {
		t.Fatalf("context7 still present:\n%s", got)
	}
}

func TestJSONCSpliceSimultaneousTailRemoveAndAddWithComment(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, ".mcp.json")
	original := `{
  "mcpServers": {
    "project-owned": {
      "command": "keep-me"
    }, // inline comment on project-owned
    "alpha": {
      "type": "stdio",
      "command": "alpha-bin"
    }
  }
}
`
	writeTestFile(t, path, original)
	manager := testDualScopeManager(project, t.TempDir(), map[string]Server{
		"alpha": {Name: "alpha", Transport: TransportStdio, Command: "alpha-bin"},
		"beta":  {Name: "beta", Transport: TransportStdio, Command: "beta-bin"},
	})

	if err := manager.Apply([]Operation{
		{Server: "alpha", Client: client.Claude, Scope: ScopeProject, Enabled: false},
		{Server: "beta", Client: client.Claude, Scope: ScopeProject, Enabled: true},
	}); err != nil {
		t.Fatalf("simultaneous tail remove + add failed: %v", err)
	}
	got := readTestFile(t, path)
	for _, want := range []string{"// inline comment on project-owned", `"project-owned"`, `"beta"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("result missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"alpha"`) {
		t.Fatalf("alpha still present:\n%s", got)
	}
	if state, err := manager.StateAt("beta", client.Claude, ScopeProject); err != nil || state != StateEnabled {
		t.Fatalf("beta state = %q, %v; want enabled", state, err)
	}
}

func TestGlobalClaudeJSONLarge500KBFileByteForBytePreservation(t *testing.T) {
	home := t.TempDir()
	claudePath := filepath.Join(home, ".claude.json")

	var prefix strings.Builder
	prefix.WriteString("{\n  \"numStartups\": 999,\n  \"cachedFeatureFlags\": {\n")
	for i := 0; i < 1600; i++ {
		comma := ","
		if i == 1599 {
			comma = ""
		}
		fmt.Fprintf(&prefix, "    \"feature_flag_%04d_with_long_name_padding_for_size\": {\"value\": %d, \"enabled\": %t, \"note\": \"payload_%04d_%s\"}%s\n",
			i, 9007199254740993+int64(i), i%2 == 0, i, strings.Repeat("x", 180), comma)
	}
	prefix.WriteString("  },\n  \"mcpServers\": ")
	mcpSection := "{\n    \"existing\": {\n      \"type\": \"stdio\",\n      \"command\": \"keep\"\n    }\n  }"
	suffix := ",\n  \"userID\": \"large-file-user\"\n}"
	original := prefix.String() + mcpSection + suffix
	if len(original) < 400_000 {
		t.Fatalf("fixture size = %d, want >= 400KB", len(original))
	}
	writeTestFile(t, claudePath, original)

	manager := testDualScopeManager("", home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("enable on large ~/.claude.json: %v", err)
	}
	enabled := readTestFile(t, claudePath)
	if !strings.HasPrefix(enabled, prefix.String()) || !strings.HasSuffix(enabled, suffix) {
		t.Fatal("large ~/.claude.json bytes outside mcpServers were altered")
	}
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: false}}); err != nil {
		t.Fatalf("disable on large ~/.claude.json: %v", err)
	}
	if got := readTestFile(t, claudePath); got != original {
		t.Fatalf("large ~/.claude.json did not roundtrip byte-for-byte: len=%d want=%d", len(got), len(original))
	}
}

func TestJSONCFailsClosedOnDuplicateMCPServersOrServerKey(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, ".mcp.json")
	dupTop := `{"mcpServers": {}, "mcpServers": {"context7": {"command": "npx"}}}`
	writeTestFile(t, path, dupTop)
	manager := testDualScopeManager(project, t.TempDir(), map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	if _, err := manager.State("context7", client.Claude); err == nil || !strings.Contains(err.Error(), `duplicate "mcpServers"`) {
		t.Fatalf("duplicate mcpServers err = %v, want duplicate key error", err)
	}
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Enabled: true}}); err == nil {
		t.Fatal("Apply unexpectedly succeeded on duplicate mcpServers key")
	}

	dupSrv := `{"mcpServers": {"context7": {"command": "npx"}, "context7": {"command": "other"}}}`
	writeTestFile(t, path, dupSrv)
	if _, err := manager.State("context7", client.Claude); err == nil || !strings.Contains(err.Error(), `duplicate "context7"`) {
		t.Fatalf("duplicate server err = %v, want duplicate server error", err)
	}
}

func TestClaudeHTTPOmittedTypeMatchesCatalog(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, ".mcp.json")
	writeTestFile(t, path, `{"mcpServers":{"remote":{"url":"https://mcp.example.com/mcp"}}}`)
	manager := testDualScopeManager(project, t.TempDir(), map[string]Server{
		"remote": {Name: "remote", Transport: TransportHTTP, URL: "https://mcp.example.com/mcp"},
	})
	if state, err := manager.State("remote", client.Claude); err != nil || state != StateEnabled {
		t.Fatalf("State(claude HTTP without type) = %q, %v; want enabled", state, err)
	}
}

func TestGlobalCodexTOMLPreservesEmptyAndCommentOnlyTablesAndMode0600(t *testing.T) {
	home := t.TempDir()
	codexPath := filepath.Join(home, ".codex", "config.toml")
	original := `# Global Codex configuration
model = "gpt-5"

[mcp_servers]

[mcp_servers.node_repl]
command = "/usr/local/bin/node_repl" # keep inline

[mcp_servers.node_repl.env]
CODEX_HOME = "/tmp/codex"

[hooks.state]

[experimental]
# commented-out future option must not be pruned!
`
	writeTestFile(t, codexPath, original)
	if err := os.Chmod(codexPath, 0o600); err != nil {
		t.Fatal(err)
	}

	manager := testDualScopeManager("", home, map[string]Server{
		"nowledge-mem": {
			Name:      "nowledge-mem",
			Transport: TransportHTTP,
			URL:       "http://127.0.0.1:14242/mcp",
			Headers: map[string]string{
				"APP":             "codex",
				"X-Nmem-Agent-Id": "${NMEM_AGENT_ID}",
			},
		},
	})

	if err := manager.Apply([]Operation{{Server: "nowledge-mem", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("enable global codex MCP: %v", err)
	}
	enabled := readTestFile(t, codexPath)
	for _, want := range []string{
		"# Global Codex configuration",
		"[mcp_servers]",
		"[mcp_servers.node_repl]",
		"[mcp_servers.nowledge-mem]",
		"[mcp_servers.nowledge-mem.http_headers]",
		"[mcp_servers.nowledge-mem.env_http_headers]",
		"[hooks.state]",
		"[experimental]",
		"# commented-out future option must not be pruned!",
	} {
		if !strings.Contains(enabled, want) {
			t.Fatalf("enabled global codex TOML lost %q:\n%s", want, enabled)
		}
	}
	if info, err := os.Stat(codexPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("existing 0600 mode changed: %v, %v", info.Mode().Perm(), err)
	}

	if err := manager.Apply([]Operation{{Server: "nowledge-mem", Client: client.Codex, Scope: ScopeGlobal, Enabled: false}}); err != nil {
		t.Fatalf("disable global codex MCP: %v", err)
	}
	disabled := readTestFile(t, codexPath)
	for _, want := range []string{
		"# Global Codex configuration",
		"[mcp_servers]",
		"[mcp_servers.node_repl]",
		"# keep inline",
		"[mcp_servers.node_repl.env]",
		"[hooks.state]",
		"[experimental]",
		"# commented-out future option must not be pruned!",
	} {
		if !strings.Contains(disabled, want) {
			t.Fatalf("disable pruned unrelated section/comment %q:\n%s", want, disabled)
		}
	}
	if strings.Contains(disabled, "nowledge-mem") {
		t.Fatalf("nowledge-mem still present after disable:\n%s", disabled)
	}
}

func TestNewFilePermissionsGlobal0600Project0644(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()
	manager := testDualScopeManager(project, home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		"local":    {Name: "local", Transport: TransportStdio, Command: "uvx"},
	})

	if err := manager.Apply([]Operation{
		{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
		{Server: "local", Client: client.Codex, Scope: ScopeProject, Enabled: true},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	globalInfo, err := os.Stat(filepath.Join(home, ".codex", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if globalInfo.Mode().Perm() != 0o600 {
		t.Fatalf("new global config mode = %#o, want 0600", globalInfo.Mode().Perm())
	}

	projectInfo, err := os.Stat(filepath.Join(project, ".codex", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if projectInfo.Mode().Perm() != 0o644 {
		t.Fatalf("new project config mode = %#o, want 0644", projectInfo.Mode().Perm())
	}
}

func TestGlobalAgyEmptyMCPServersRoundtrip(t *testing.T) {
	home := t.TempDir()
	agyPath := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	original := "{\n  \"mcpServers\": {}\n}\n"
	writeTestFile(t, agyPath, original)

	manager := testDualScopeManager("", home, map[string]Server{
		"remote": {Name: "remote", Transport: TransportHTTP, URL: "https://mcp.example.com/mcp"},
	})
	if err := manager.Apply([]Operation{{Server: "remote", Client: client.Agy, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("enable global agy MCP: %v", err)
	}
	enabled := readTestFile(t, agyPath)
	if !strings.Contains(enabled, `"serverUrl": "https://mcp.example.com/mcp"`) {
		t.Fatalf("agy global missing serverUrl:\n%s", enabled)
	}

	if err := manager.Apply([]Operation{{Server: "remote", Client: client.Agy, Scope: ScopeGlobal, Enabled: false}}); err != nil {
		t.Fatalf("disable global agy MCP: %v", err)
	}
	if got := readTestFile(t, agyPath); got != original {
		t.Fatalf("agy global did not roundtrip to original:\ngot:\n%q\nwant:\n%q", got, original)
	}
}

func TestPiGlobalAndProjectMCPFormatToleranceAndSSERejection(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()
	globalPath := filepath.Join(home, ".pi", "agent", "mcp.json")
	projectPath := filepath.Join(project, ".pi", "mcp.json")

	manager := testDualScopeManager(project, home, map[string]Server{
		"docs": {
			Name:      "docs",
			Transport: TransportHTTP,
			URL:       "https://docs.example.com/mcp",
			Headers:   map[string]string{"Authorization": "Bearer ${DOCS_TOKEN}"},
		},
		"fs": {
			Name:      "fs",
			Transport: TransportStdio,
			Command:   "npx",
			Args:      []string{"-y", "@modelcontextprotocol/server-filesystem", "."},
			Env:       map[string]string{"ROOT": "${WORKSPACE_ROOT}"},
		},
	})

	if err := manager.Apply([]Operation{
		{Server: "docs", Client: client.Pi, Scope: ScopeGlobal, Enabled: true},
		{Server: "fs", Client: client.Pi, Scope: ScopeProject, Enabled: true},
	}); err != nil {
		t.Fatalf("enable pi MCP: %v", err)
	}

	var parsed struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(readTestFile(t, globalPath)), &parsed); err != nil {
		t.Fatalf("unmarshal pi global mcp.json: %v", err)
	}
	if parsed.MCPServers["docs"]["url"] != "https://docs.example.com/mcp" || parsed.MCPServers["docs"]["type"] != nil {
		t.Fatalf("unexpected pi HTTP entry: %#v", parsed.MCPServers["docs"])
	}
	if headers := parsed.MCPServers["docs"]["headers"].(map[string]any); headers["Authorization"] != "Bearer ${DOCS_TOKEN}" {
		t.Fatalf("pi env reference lost: %#v", headers)
	}

	// Simulate Pi runtime `/mcp` toggle writing `"enabled": false` and explicit `"type": "streamable-http"`.
	writeTestFile(t, globalPath, `{
  "mcpServers": {
    "docs": {
      "type": "streamable-http",
      "url": "https://docs.example.com/mcp",
      "headers": {"Authorization": "Bearer ${DOCS_TOKEN}"},
      "enabled": false
    }
  }
}`)
	if state, err := manager.StateAt("docs", client.Pi, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("pi state with enabled=false & streamable-http = %q, %v; want enabled", state, err)
	}

	// Non-boolean `enabled` must report conflict.
	writeTestFile(t, globalPath, `{"mcpServers":{"docs":{"url":"https://docs.example.com/mcp","headers":{"Authorization":"Bearer ${DOCS_TOKEN}"},"enabled":"no"}}}`)
	if state, err := manager.StateAt("docs", client.Pi, ScopeGlobal); err != nil || state != StateConflict {
		t.Fatalf("pi state with non-bool enabled = %q, %v; want conflict", state, err)
	}

	// Legacy `sse` type is rejected: does NOT match Streamable HTTP catalog entry.
	writeTestFile(t, globalPath, `{"mcpServers":{"docs":{"type":"sse","url":"https://docs.example.com/mcp","headers":{"Authorization":"Bearer ${DOCS_TOKEN}"}}}}`)
	if state, err := manager.StateAt("docs", client.Pi, ScopeGlobal); err != nil || state != StateConflict {
		t.Fatalf("pi state with type=sse = %q, %v; want conflict", state, err)
	}

	// `sse` transport is also rejected by projectDefinition / validateServer.
	if _, err := projectDefinition(client.MCPPiJSON, Server{Name: "legacy", Transport: Transport("sse"), URL: "https://example.com/sse"}); err == nil {
		t.Fatal("projectDefinition(MCPPiJSON) unexpectedly accepted sse transport")
	}

	// Project stdio with explicit `"type": "stdio"` and `"enabled": true` matches.
	writeTestFile(t, projectPath, `{"mcpServers":{"fs":{"type":"stdio","command":"npx","args":["-y","@modelcontextprotocol/server-filesystem","."],"env":{"ROOT":"${WORKSPACE_ROOT}"},"enabled":true}}}`)
	if state, err := manager.StateAt("fs", client.Pi, ScopeProject); err != nil || state != StateEnabled {
		t.Fatalf("pi project stdio state = %q, %v; want enabled", state, err)
	}
}

func TestGlobalSymlinkConfigWrittenThroughWithoutBreakingSymlink(t *testing.T) {
	home := t.TempDir()
	dotfiles := t.TempDir()
	realFile := filepath.Join(dotfiles, "claude.json")
	writeTestFile(t, realFile, "{\n  \"userID\": \"keep\",\n  \"mcpServers\": {}\n}\n")
	linkPath := filepath.Join(home, ".claude.json")
	if err := os.Symlink(realFile, linkPath); err != nil {
		t.Fatal(err)
	}

	manager := testDualScopeManager("", home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("Apply through symlink: %v", err)
	}
	info, err := os.Lstat(linkPath)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("global symlink was replaced: %v, %v", info, err)
	}
	if !strings.Contains(readTestFile(t, realFile), `"context7"`) {
		t.Fatalf("real symlink target was not updated")
	}
}

func TestMutualExclusionRefusesProjectEnableWhenGloballyEnabledAndAllowsAtomicDemote(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()
	manager := testDualScopeManager(project, home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})

	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if state, err := manager.StateAt("context7", client.Claude, ScopeProject); err != nil || state != StateGlobal {
		t.Fatalf("StateAt(project) = %q, %v; want global", state, err)
	}

	// Enabling in project scope while globally enabled must refuse with ConflictError.
	err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true}})
	var conflict *ConflictError
	if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "globally configured") {
		t.Fatalf("project enable while global err = %v, want ConflictError mentioning globally configured", err)
	}
	if _, statErr := os.Stat(filepath.Join(project, ".mcp.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("project .mcp.json was created despite mutual-exclusion conflict")
	}

	// Enabling in BOTH scopes in the same batch must refuse with ConflictError.
	err = manager.Apply([]Operation{
		{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
		{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true},
	})
	if !errors.As(err, &conflict) {
		t.Fatalf("dual-scope enable err = %v, want ConflictError", err)
	}

	// Atomic demote (disable global + enable project in one batch) must succeed!
	if err := manager.Apply([]Operation{
		{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: false},
		{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true},
	}); err != nil {
		t.Fatalf("atomic demote failed: %v", err)
	}
	if state, err := manager.StateAt("context7", client.Claude, ScopeGlobal); err != nil || state != StateDisabled {
		t.Fatalf("after demote global state = %q, %v; want disabled", state, err)
	}
	if state, err := manager.StateAt("context7", client.Claude, ScopeProject); err != nil || state != StateEnabled {
		t.Fatalf("after demote project state = %q, %v; want enabled", state, err)
	}
}

func TestGlobalEnableAutoPromotesManagedProjectEntryAndRollsBackTogether(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()
	projectPath := filepath.Join(project, ".mcp.json")
	globalPath := filepath.Join(home, ".claude.json")

	writeTestFile(t, projectPath, "{\n  \"mcpServers\": {\n    \"keep-local\": {\n      \"command\": \"keep\"\n    }\n  }\n}\n")
	writeTestFile(t, globalPath, "{\n  \"userID\": \"u1\",\n  \"mcpServers\": {}\n}\n")

	manager := testDualScopeManager(project, home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	beforePromoProject := readTestFile(t, projectPath)
	beforePromoGlobal := readTestFile(t, globalPath)

	// Inject failure when writing ~/.claude.json -> project removal MUST roll back too!
	resolvedGlobalPath, err := atomicfile.Resolve(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	failingManager := manager
	failingManager.writeFile = func(path string, data []byte, mode os.FileMode) error {
		if path == resolvedGlobalPath {
			return errors.New("injected global write failure")
		}
		return atomicfile.Write(path, data, mode)
	}
	if err := failingManager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err == nil || !strings.Contains(err.Error(), "injected global write failure") {
		t.Fatalf("auto-promotion failure err = %v, want injected global write failure", err)
	}
	if got := readTestFile(t, projectPath); got != beforePromoProject {
		t.Fatalf("project file was not rolled back after failed auto-promotion:\ngot:\n%s\nwant:\n%s", got, beforePromoProject)
	}
	if got := readTestFile(t, globalPath); got != beforePromoGlobal {
		t.Fatalf("global file unexpectedly changed:\n%s", got)
	}

	// Now succeed: auto-promotion adds to global AND removes from project atomically.
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("auto-promotion failed: %v", err)
	}
	if state, err := manager.StateAt("context7", client.Claude, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("global state = %q, %v; want enabled", state, err)
	}
	if state, err := manager.StateAt("context7", client.Claude, ScopeProject); err != nil || state != StateGlobal {
		t.Fatalf("project state = %q, %v; want global", state, err)
	}
	afterProject := readTestFile(t, projectPath)
	if strings.Contains(afterProject, `"context7"`) || !strings.Contains(afterProject, `"keep-local"`) {
		t.Fatalf("project config after auto-promotion unexpected:\n%s", afterProject)
	}
}

func TestGlobalEnableLeavesProjectOwnedOverrideUntouched(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()
	projectPath := filepath.Join(project, ".mcp.json")
	customProject := `{"mcpServers":{"context7":{"command":"custom-project-wrapper"}}}`
	writeTestFile(t, projectPath, customProject)

	manager := testDualScopeManager(project, home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("global enable with project-owned override failed: %v", err)
	}
	if got := readTestFile(t, projectPath); got != customProject {
		t.Fatalf("project-owned override was mutated:\n%s", got)
	}
	if state, err := manager.StateAt("context7", client.Claude, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("global state = %q, %v; want enabled", state, err)
	}
	// Project StateAt must surface StateConflict (never hide custom project override behind StateGlobal).
	if state, err := manager.StateAt("context7", client.Claude, ScopeProject); err != nil || state != StateConflict {
		t.Fatalf("project state = %q, %v; want conflict", state, err)
	}
}

func TestDuplicateStateDetectionAndProjectCleanup(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()
	projectPath := filepath.Join(project, ".mcp.json")
	globalPath := filepath.Join(home, ".claude.json")

	entry := `{"mcpServers":{"context7":{"type":"stdio","command":"npx"}}}`
	writeTestFile(t, projectPath, entry)
	writeTestFile(t, globalPath, entry)

	manager := testDualScopeManager(project, home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	if state, err := manager.StateAt("context7", client.Claude, ScopeProject); err != nil || state != StateDuplicate {
		t.Fatalf("StateAt(project) = %q, %v; want duplicate", state, err)
	}
	if state, err := manager.StateAt("context7", client.Claude, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("StateAt(global) = %q, %v; want enabled", state, err)
	}

	// Disabling project cleans only project and leaves global intact.
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: false}}); err != nil {
		t.Fatalf("disable duplicate project entry: %v", err)
	}
	if state, err := manager.StateAt("context7", client.Claude, ScopeProject); err != nil || state != StateGlobal {
		t.Fatalf("after cleanup StateAt(project) = %q, %v; want global", state, err)
	}
	if state, err := manager.StateAt("context7", client.Claude, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("after cleanup StateAt(global) = %q, %v; want enabled", state, err)
	}
}

func TestSameResolvedTargetWhenProjectRootIsHome(t *testing.T) {
	home := t.TempDir()
	manager := testDualScopeManager(home, home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	// For Codex, project (.codex/config.toml) and global (~/.codex/config.toml)
	// resolve to the exact same file when projectRoot == userHome.
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("global enable when projectRoot == home failed: %v", err)
	}
	if state, err := manager.StateAt("context7", client.Codex, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("global state = %q, %v; want enabled", state, err)
	}
	if state, err := manager.StateAt("context7", client.Codex, ScopeProject); err != nil || state != StateEnabled {
		t.Fatalf("project state = %q, %v; want enabled (not duplicate)", state, err)
	}
}

func TestMultiClientGlobalAtomicRollbackAndExternalEditProtection(t *testing.T) {
	home := t.TempDir()
	claudePath := filepath.Join(home, ".claude.json")
	codexPath := filepath.Join(home, ".codex", "config.toml")
	agyPath := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	piPath := filepath.Join(home, ".pi", "agent", "mcp.json")

	claudeOrig := "{\n  \"userID\": \"abc\",\n  \"mcpServers\": {}\n}"
	codexOrig := "# codex original\nmodel = \"gpt-5\"\n"
	agyOrig := "{\n  \"mcpServers\": {}\n}\n"
	writeTestFile(t, claudePath, claudeOrig)
	writeTestFile(t, codexPath, codexOrig)
	writeTestFile(t, agyPath, agyOrig)

	manager := testDualScopeManager("", home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	ops := []Operation{
		{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
		{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
		{Server: "context7", Client: client.Agy, Scope: ScopeGlobal, Enabled: true},
		{Server: "context7", Client: client.Pi, Scope: ScopeGlobal, Enabled: true},
	}

	// Fault-inject failure on codex -> claude (already written) must roll back byte-for-byte.
	resolvedCodexPath, err := atomicfile.Resolve(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	failMgr := manager
	failMgr.writeFile = func(path string, data []byte, mode os.FileMode) error {
		if path == resolvedCodexPath {
			return errors.New("disk full on codex")
		}
		return atomicfile.Write(path, data, mode)
	}
	if err := failMgr.Apply(ops); err == nil || !strings.Contains(err.Error(), "disk full on codex") {
		t.Fatalf("Apply err = %v, want disk full on codex", err)
	}
	if got := readTestFile(t, claudePath); got != claudeOrig {
		t.Fatalf("~/.claude.json not rolled back byte-for-byte:\ngot:\n%s\nwant:\n%s", got, claudeOrig)
	}
	if got := readTestFile(t, codexPath); got != codexOrig {
		t.Fatalf("~/.codex/config.toml altered:\n%s", got)
	}
	if got := readTestFile(t, agyPath); got != agyOrig {
		t.Fatalf("agy config altered:\n%s", got)
	}
	if _, err := os.Stat(piPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pi config unexpectedly created: %v", err)
	}
}

func TestPreparedApplyTwoPhaseRollbackAndConcurrentEditRefusal(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()
	claudePath := filepath.Join(home, ".claude.json")
	codexPath := filepath.Join(home, ".codex", "config.toml")
	projectClaudePath := filepath.Join(project, ".mcp.json")

	claudeOrig := "{\n  \"numStartups\": 9,\n  \"mcpServers\": {}\n}"
	codexOrig := "# codex\n"
	writeTestFile(t, claudePath, claudeOrig)
	writeTestFile(t, codexPath, codexOrig)

	manager := testDualScopeManager(project, home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	// Enable context7 in project claude first so global enable exercises auto-promotion in 2PC too.
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	projectOrig := readTestFile(t, projectClaudePath)

	ops := []Operation{
		{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
		{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
	}

	// Verify TargetPathsForOps includes global claude, project claude (auto-promotion), and global codex.
	lockPaths, err := manager.TargetPathsForOps(ops)
	if err != nil {
		t.Fatalf("TargetPathsForOps: %v", err)
	}
	for _, want := range []string{claudePath, codexPath, projectClaudePath} {
		found := false
		for _, got := range lockPaths {
			if got == filepath.Clean(want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("TargetPathsForOps = %v, missing %s", lockPaths, want)
		}
	}

	// Run full lock-free 2PC inside caller's filelock.WithExclusiveSet (no deadlock!).
	var prepared *PreparedApply
	err = filelock.WithExclusiveSet(lockPaths, func() error {
		var prepErr error
		prepared, prepErr = manager.Prepare(ops)
		if prepErr != nil {
			return prepErr
		}
		if len(prepared.TargetPaths()) != 3 {
			return fmt.Errorf("TargetPaths() = %v, want 3 paths", prepared.TargetPaths())
		}
		if !prepared.Changed() {
			return errors.New("prepared.Changed() = false, want true")
		}
		if verifyErr := prepared.Verify(); verifyErr != nil {
			return verifyErr
		}
		if applyErr := prepared.Apply(); applyErr != nil {
			return applyErr
		}
		// Double Apply must fail cleanly.
		if doubleErr := prepared.Apply(); doubleErr == nil {
			return errors.New("double Apply unexpectedly succeeded")
		}
		// Simulate external Claude Code editing ~/.claude.json before outer rollback!
		externalClaude := "{\n  \"numStartups\": 10,\n  \"mcpServers\": {}\n}"
		writeTestFile(t, claudePath, externalClaude)

		rbErr := prepared.Rollback()
		if rbErr == nil || !strings.Contains(rbErr.Error(), "refuse to overwrite concurrently changed config during rollback") {
			return fmt.Errorf("Rollback() err = %v, want concurrent-change refusal", rbErr)
		}
		// ~/.claude.json must NOT be clobbered.
		if got := readTestFile(t, claudePath); got != externalClaude {
			return fmt.Errorf("external edit to ~/.claude.json was clobbered:\n%s", got)
		}
		// Earlier committed files (codex and auto-promoted project .mcp.json) MUST still be rolled back!
		if got := readTestFile(t, codexPath); got != codexOrig {
			return fmt.Errorf("codex was not rolled back:\n%s", got)
		}
		if got := readTestFile(t, projectClaudePath); got != projectOrig {
			return fmt.Errorf("auto-promoted project .mcp.json was not restored:\n%s", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Clean full 2PC Apply + Rollback roundtrip.
	writeTestFile(t, claudePath, claudeOrig)
	writeTestFile(t, codexPath, codexOrig)
	writeTestFile(t, projectClaudePath, projectOrig)
	err = filelock.WithExclusiveSet(lockPaths, func() error {
		p, err := manager.Prepare(ops)
		if err != nil {
			return err
		}
		if err := p.Apply(); err != nil {
			return err
		}
		if err := p.Rollback(); err != nil {
			return err
		}
		// Second Rollback must be an idempotent no-op.
		return p.Rollback()
	})
	if err != nil {
		t.Fatalf("clean 2PC rollback failed: %v", err)
	}
	if !bytes.Equal([]byte(readTestFile(t, claudePath)), []byte(claudeOrig)) {
		t.Fatal("~/.claude.json did not restore cleanly on Rollback")
	}
	if !bytes.Equal([]byte(readTestFile(t, codexPath)), []byte(codexOrig)) {
		t.Fatal("~/.codex/config.toml did not restore cleanly on Rollback")
	}
	if !bytes.Equal([]byte(readTestFile(t, projectClaudePath)), []byte(projectOrig)) {
		t.Fatal(".mcp.json did not restore cleanly on Rollback")
	}

	// No-op Prepare (disabling already-disabled servers) reports Changed() == false.
	noop, err := manager.Prepare([]Operation{
		{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: false},
	})
	if err != nil {
		t.Fatalf("Prepare(no-op): %v", err)
	}
	if noop.Changed() {
		t.Fatal("noop.Changed() = true, want false")
	}
	var nilPrepared *PreparedApply
	if nilPrepared.Changed() {
		t.Fatal("nil PreparedApply.Changed() = true, want false")
	}
}

func TestInvalidScopeAndMissingRootsRejected(t *testing.T) {
	home := t.TempDir()
	manager := testDualScopeManager("", home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	if _, err := manager.StateAt("context7", client.Claude, Scope("workspace")); err == nil {
		t.Fatal("StateAt accepted unknown scope")
	}
	if _, _, err := manager.TargetFile(client.Claude, Scope("workspace")); err == nil {
		t.Fatal("TargetFile accepted unknown scope")
	}
	if _, err := manager.TargetPathsForOps([]Operation{{Server: "context7", Client: client.Claude, Scope: Scope("workspace"), Enabled: true}}); err == nil {
		t.Fatal("TargetPathsForOps accepted unknown scope")
	}
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true}}); err == nil {
		t.Fatal("Apply(ScopeProject) succeeded without projectRoot")
	}
	if manager.SupportsScope(client.Claude, ScopeProject) {
		t.Fatal("SupportsScope(ScopeProject) = true without projectRoot")
	}
	if !manager.SupportsScope(client.Claude, ScopeGlobal) {
		t.Fatal("SupportsScope(ScopeGlobal) = false with userHome")
	}
}

func TestConcurrentAppliesInOppositeClientOrdersSerializeWithoutDeadlockOrLostWrites(t *testing.T) {
	home := t.TempDir()
	manager := testDualScopeManager("", home, map[string]Server{
		"alpha": {Name: "alpha", Transport: TransportStdio, Command: "alpha-bin"},
		"beta":  {Name: "beta", Transport: TransportStdio, Command: "beta-bin"},
	})

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errs <- manager.Apply([]Operation{
			{Server: "alpha", Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
			{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
		})
	}()
	go func() {
		defer wg.Done()
		errs <- manager.Apply([]Operation{
			{Server: "beta", Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
			{Server: "beta", Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
		})
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Apply error: %v", err)
		}
	}

	want := map[string]State{"alpha": StateEnabled, "beta": StateEnabled}
	for _, clientID := range []client.ID{client.Claude, client.Codex} {
		got := map[string]State{}
		for _, name := range []string{"alpha", "beta"} {
			state, err := manager.StateAt(name, clientID, ScopeGlobal)
			if err != nil {
				t.Fatal(err)
			}
			got[name] = state
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s states after concurrent Apply = %v, want %v", clientID, got, want)
		}
	}
}
