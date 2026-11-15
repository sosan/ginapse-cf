# SDD-010 — Agent Integration Guide

**Scope:** All versions  
**Theme:** How to configure each supported agent to use ginapse-cf  
**Status:** ✅ Mostly documented, some agents need testing

---

## Overview

Ginapse-cf works with any agent that supports MCP (Model Context Protocol).
The agent integration requires:

1. **MCP transport configured** (stdio or HTTP/SSE)
2. **Ginapse tools called correctly** in the agent's workflow
3. **Session lifecycle managed** (start → work → summary → end)

---

## Agent-specific configuration

### Claude Code

The primary target agent. Best integration via MCP stdio.

**`.mcp.json` (project-level):**
```json
{
  "mcpServers": {
    "ginapse": {
      "command": "npx",
      "args": ["tsx", "/path/to/ginapse-cf/src/entrypoints/local.ts", "mcp"],
      "env": {
        "ENGRAM_PROJECT": "my-project",
        "OLLAMA_URL": "http://localhost:11434"
      }
    }
  }
}
```

**Global config (`~/.claude/mcp.json`):**
```json
{
  "mcpServers": {
    "ginapse": {
      "command": "npx",
      "args": ["ginapse-cf", "mcp"]
    }
  }
}
```

**Skill file for Claude Code (`skills/memory/SKILL.md`):**

```markdown
# Memory Management Skill

Always follow this workflow at the start of every session:

1. Call `mem_current_project` with the current working directory
2. Call `mem_session_start` with the detected project and agent="claude-code"
3. Review the `previous_context` returned — this is your memory from previous sessions
4. Before searching the web or asking the user, search your memory with `mem_search`

During work:
- After fixing a bug: `mem_save` with type="bugfix", include What/Why/Where/Learned
- After making an architecture decision: `mem_save` with type="architecture"
- For evolving topics: use `mem_suggest_topic_key` first, then `mem_save` with that key
- Use `mem_working_set` for active context (current file, PR number, etc.)
- Use `mem_pin` for critical decisions that must never be forgotten

At session end:
- Call `mem_session_summary` with Goal/Discoveries/Accomplished/Next Steps/Files
- Call `mem_session_end` to flush working memory

### Content format for mem_save

content field should follow this structure:
```
What: [what was done/decided/discovered]
Why:  [the reason or motivation]
Where: [file paths, components, or systems affected]
Learned: [key insight or lesson]
```

### Privacy

Wrap sensitive values in `<private>` tags:
```
What: Updated database credentials
Why: Rotation policy
Where: .env, deployment config
Credentials: <private>DB_PASSWORD=new-secure-password</private>
```
```

**Hooks config (`.claude-plugin/hooks/hooks.json`):**

```json
{
  "hooks": {
    "session_start": {
      "command": "npx ginapse-cf session-hook start",
      "description": "Initialize memory session"
    },
    "session_end": {
      "command": "npx ginapse-cf session-hook end",
      "description": "Save session summary and close"
    },
    "post_compaction": {
      "command": "npx ginapse-cf session-hook compact",
      "description": "Save memory after context compaction"
    }
  }
}
```

**Note:** Hooks are not yet implemented in ginapse-cf. Tracked in SDD-011.

---

### Cursor

Uses MCP Streamable HTTP transport. Requires ginapse-cf running as HTTP server.

**Start server:**
```bash
npm run serve  # starts HTTP API + MCP (Streamable HTTP) on :7437
```

**Cursor settings (`~/.cursor/mcp.json` or project `.cursorrules`):**
```json
{
  "mcpServers": {
    "ginapse": {
      "url": "http://localhost:7437/mcp",
      "transport": "http"
    }
  }
}
```

**Note:** Cursor's MCP support may require specific transport options.
Check Cursor documentation for the current MCP transport format.

---

### Windsurf (Codeium)

Streamable HTTP transport, same as Cursor.

**Windsurf config:**
```json
{
  "mcpServers": {
    "ginapse": {
      "serverUrl": "http://localhost:7437/mcp"
    }
  }
}
```

---

### OpenCode

Has a native plugin system. Adapter exists at `plugin/opencode/ginapse.ts`
(from Ginapse original — needs adaptation for ginapse-cf API changes).

**Plugin location:** `~/.opencode/plugins/ginapse/`

**Config:**
```typescript
// plugin/opencode/ginapse.ts (needs update)
export default {
  name: "ginapse",
  mcp: {
    command: "npx",
    args: ["tsx", "/path/to/ginapse-cf/src/entrypoints/local.ts", "mcp"],
  },
};
```

**Status:** Plugin needs update for v0.2 tool signatures. Tracked in SDD-011.

---

### Gemini CLI

Standard MCP stdio configuration.

**Config file (`~/.gemini/settings.json`):**
```json
{
  "mcpServers": {
    "ginapse": {
      "command": "npx",
      "args": ["tsx", "/path/to/ginapse-cf/src/entrypoints/local.ts", "mcp"]
    }
  }
}
```

---

### Codex (OpenAI)

Standard MCP stdio. Uses `.codex/mcp.json`.

```json
{
  "servers": {
    "ginapse": {
      "type": "stdio",
      "command": "npx",
      "args": ["tsx", "/path/to/ginapse-cf/src/entrypoints/local.ts", "mcp"]
    }
  }
}
```

---

### VS Code (GitHub Copilot)

Via the MCP extension. Streamable HTTP transport recommended.

**.vscode/settings.json:**
```json
{
  "mcp.servers": {
    "ginapse": {
      "url": "http://localhost:7437/mcp",
      "type": "http"
    }
  }
}
```

**Start server before opening VS Code:**
```bash
npm run serve &
code .
```

---

### Any MCP-compatible agent (generic)

**Stdio:**
```json
{
  "mcpServers": {
    "ginapse": {
      "command": "npx",
      "args": ["tsx", "/path/to/ginapse-cf/src/entrypoints/local.ts", "mcp"],
      "env": {}
    }
  }
}
```

**HTTP (Streamable HTTP):**
```json
{
  "mcpServers": {
    "ginapse": {
      "url": "http://localhost:7437/mcp"
    }
  }
}
```

---

## Recommended system prompt additions

Add this to your agent's system prompt to guide memory usage:

```
## Memory System (ginapse-cf)

You have access to a persistent memory system via MCP tools.

### Session start (ALWAYS do this first):
1. `mem_current_project` — detect current project
2. `mem_session_start` — get session_id and review previous_context

### During work:
- `mem_search` BEFORE asking the user or searching the web
- `mem_working_set` for temporary state (active file, current PR)
- `mem_save` after significant work (bugfixes, decisions, discoveries)
- `mem_pin` for critical memories that must never be forgotten

### When to call mem_save:
- Fixed a non-trivial bug → type="bugfix"
- Made an architecture decision → type="architecture"
- Learned something important → type="learning"
- Discovered unexpected behavior → type="discovery"

### Content format:
What: [action taken]
Why: [motivation]
Where: [files/components affected]
Learned: [key insight]

### Session end (ALWAYS do this):
1. `mem_session_summary` with Goal/Discoveries/Accomplished/Next Steps/Files
2. `mem_session_end`

### Privacy:
Wrap secrets in <private>...</private> tags in any mem_save field.
```

---

## Multi-agent setup

When multiple agents share the same project memory:

### Local multi-agent (same machine)

All agents point to the same SQLite file:
```bash
# Agent 1 (Claude Code)
ENGRAM_DB_PATH=~/.ginapse/shared/team.db npm run mcp

# Agent 2 (Gemini CLI)  
ENGRAM_DB_PATH=~/.ginapse/shared/team.db npm run mcp
```

**Problem:** SQLite doesn't support concurrent writes well.
Use WAL mode (already enabled) — limits concurrent writers to 1.
For true multi-agent, use HTTP server:

```bash
# Start shared HTTP server
ENGRAM_DB_PATH=~/.ginapse/shared/team.db npm run serve

# All agents connect via HTTP
{ "url": "http://localhost:7437/mcp" }
```

### Cloud multi-agent (Cloudflare Workers)

Best multi-agent setup: each agent gets its own Durable Object session,
all writing to the same D1 database.

```json
// Agent 1 (Claude Code on machine A)
{
  "url": "https://ginapse.company.workers.dev/mcp",
  "headers": {
    "X-Mcp-Session-Id": "machine-a-claude-code",
    "Authorization": "Bearer TOKEN"
  }
}

// Agent 2 (Cursor on machine B)
{
  "url": "https://ginapse.company.workers.dev/mcp",
  "headers": {
    "X-Mcp-Session-Id": "machine-b-cursor",
    "Authorization": "Bearer TOKEN"
  }
}
```

Each agent has isolated session state (working memory, active context),
but shares the same observation store and vector indexes.

---

## Project detection troubleshooting

If `mem_current_project` returns wrong project or low confidence:

**Option 1: `.ginapse/project` file (highest priority)**
```bash
echo "my-project-name" > .ginapse/project
```

**Option 2: Environment variable**
```bash
export ENGRAM_PROJECT=my-project-name
```

**Option 3: Pass explicitly**
```typescript
// Instead of mem_current_project, call mem_session_start directly:
await mem_session_start({ project: "my-project-name", agent: "claude-code" })
```

---

## Testing your integration

```bash
# 1. Verify MCP server starts
npx ginapse-cf mcp 2>&1 | head -5
# Expected: [ginapse/mcp] stdio server ready

# 2. Test via HTTP (if using serve mode)
curl http://localhost:7437/health
# Expected: {"status":"ok","ts":...}

# 3. Test mem_save
curl -X POST http://localhost:7437/api/save \
  -H "Content-Type: application/json" \
  -d '{"title":"Test","type":"discovery","content":"What: test. Why: testing.","project":"test","session_id":"test-session"}'
# Expected: {"id":"...","status":"saved"}

# 4. Test mem_search
curl -X POST http://localhost:7437/api/search \
  -H "Content-Type: application/json" \
  -d '{"query":"test","project":"test"}'
# Expected: array of results

# 5. Run diagnostics
npm run doctor test
```

---

## Pending agent integration tasks

| # | Task | Priority | Status |
|---|---|---|---|
| AGT-001 | Claude Code hooks (session_start, post_compaction) | HIGH | ⬜ |
| AGT-002 | OpenCode plugin update for v0.2 | MEDIUM | ⬜ |
| AGT-003 | Cursor integration testing | MEDIUM | ⬜ |
| AGT-004 | Windsurf integration testing | LOW | ⬜ |
| AGT-005 | VS Code Copilot integration testing | LOW | ⬜ |
| AGT-006 | Skills/SKILL.md for Claude Code | HIGH | ⬜ |
| AGT-007 | Multi-agent shared HTTP server docs | MEDIUM | ⬜ |
| AGT-008 | Project detection: `ENGRAM_PROJECT` env var support | MEDIUM | ⬜ |
