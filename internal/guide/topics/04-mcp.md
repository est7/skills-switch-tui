---
topic: mcp
summary: List, add, import, enable/disable, and remove project or global MCP servers.
---

# MCP servers

Client-neutral MCP server definitions live in `~/.agents/resources/mcp/mcp.json`. Projections merge surgically into each client's native config (JSONC or TOML), preserving unrelated entries and comments. Project and global scopes are mutually exclusive per server name: enabling globally auto-promotes matching project entries.

## List, add, and import

Never store plaintext tokens or secrets in `mcp.json`; use `${ENV_VAR}` references (plaintext secret-like env vars and headers are rejected before writing).

```sh
rig mcp list --scope project --limit 50
rig mcp list --scope global
rig mcp add context7 --transport stdio --command npx --arg -y --arg @upstash/context7-mcp --env API_KEY='${CONTEXT7_KEY}' --cwd /path/to/dir
rig mcp add docs --transport http --url https://example.com/mcp --header 'Authorization=Bearer ${DOCS_TOKEN}'
rig mcp import --file servers.json
rig mcp import --name context7 '{"command":"npx","args":["-y","ctx7"]}'
```

## Enable, disable, and remove

```sh
rig mcp enable context7 --scope project --client claude --client codex
rig mcp enable context7 --scope global --client claude --client codex --client agy --client pi
rig mcp disable context7 --scope project --client claude
rig mcp remove context7
```

Reverse-lookup any live client MCP file (for example `~/.claude.json` or `.mcp.json`) with `rig resolve <file>` to see every managed server projected into it.
