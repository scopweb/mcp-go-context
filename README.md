# MCP Go Context Server

[![Go](https://img.shields.io/badge/Go-1.26.2-00ADD8?style=flat-square&logo=go)](https://golang.org/)
[![License](https://img.shields.io/badge/License-MIT-blue.svg?style=flat-square)](LICENSE)
[![Version](https://img.shields.io/badge/Version-1.2.0-blue?style=flat-square)](CHANGELOG.md)

MCP server written in Go for local project analysis, conversation memory, and documentation lookup.

The project is intended for editor and assistant workflows where it is useful to keep technical context close to the codebase instead of depending only on external services.

## What It Does

- Analyzes project structure, dependencies, and multi-ecosystem workspaces (Go, Node.js, Python)
- Stores persistent memory between sessions (decisions, fixes, conventions) with automatic linking between related memories
- **Shared vault**: every memory, decision and handoff is written twice — in the machine readable store *and* as a readable markdown note in an Obsidian compatible vault with a fast local index (BM25 + tags + backlinks)
- **Importers**: brings the memory of Claude Code (transcripts + its own auto-memory files), Claude Desktop (sessions, user preferences, MCP inventory) and MiniMax Code into the vault, idempotently
- **Multi-project navigation**: scan several roots, switch context between projects, and import Claude Desktop exports
- `get-context` works well even on cold start thanks to bounded git-aware discovery with a self-healing index (mtime + manifest aware)
- `suggest-promotions` helps discover high-value memories worth keeping long-term
- Fetches documentation via Context7 with local fallbacks
- Exposes MCP tools over `stdio`, `http`, or `sse`
- Serves a local memory dashboard when running over `http` or `sse`
- Provides HTTP REST API for lightweight context enrichment

## What It Is NOT

This is NOT a general-purpose memory system. It focuses on:

- Technical context for the current project
- Decision tracking and continuity
- Local documentation lookup

For session summarization and compaction, use SessionMemory (Claude Code's built-in feature).

## Quick Start

### 1. Build the binary

**Windows (recommended):**
```bat
git clone https://github.com/scopweb/mcp-go-context
cd mcp-go-context
build.bat
```

This will generate `bin\mcp-context-server.exe` (the file you configure in Claude Desktop).

**Linux / macOS:**
```bash
git clone https://github.com/scopweb/mcp-go-context
cd mcp-go-context
go build -o bin/mcp-context-server ./cmd/mcp-context-server
```

### 2. Configure Claude Desktop (Windows example):
```json
{
  "mcpServers": {
    "mcp-go-context": {
      "command": "C:\\MCPs\\clone\\mcp-go-context\\bin\\mcp-context-server.exe",
      "args": ["--transport", "stdio", "--verbose"]
    }
  }
}
```

3. Restart Claude Desktop and start coding.

**Nota importante**: Si usas **Grok Build**, Claude Code, o varios asistentes a la vez, consulta la [guía completa de configuración](website/src/content/docs/guides/configuration.md). Incluye instrucciones detalladas para `.grok/config.toml`, configuración por proyecto y compatibilidad entre herramientas.

### 3. Install it in every local client at once

```bat
python scripts\install-clients.py
```

The installer registers the server in **Claude Code** (user scope + `SessionStart`/`Stop` hooks), **Claude Desktop**, **OpenCode** and **MiniMax Code**, and backs up every file it touches (`*.bak-<timestamp>`). It is idempotent: run it again after every rebuild.

### 4. Bring the past in

```bat
bin\mcp-context-server.exe vault import --client all
```

This reads `~/.claude/projects` (transcripts + the auto-memory files Claude Code writes), the Claude Desktop session metadata and user preferences, and the MiniMax Code sessions, and writes them into the vault. Re-running it updates the same notes instead of duplicating them.

## The shared vault

The vault is a plain folder of markdown with YAML frontmatter and `[[wikilinks]]`, so it opens with Obsidian, VS Code or any editor.

```
~/.mcp-go-context/vault/
├── Inicio.md                     # generated home (stats + recent notes)
├── Manual.md                     # how the vault works
├── 00-Inbox/
├── 10-Proyectos/<proyecto>/      # Memoria/, Decisiones/, Handoffs/, Indice.md
├── 20-Conversaciones/<cliente>/  # imported sessions per client
├── 30-Personas/                  # user preferences
├── 90-Plantillas/
├── 99-Archivo/
└── .mcp/                         # search index + cross process lock (hidden in Obsidian)
```

Every write to the memory store is mirrored into a note, and every handoff becomes a note too. `vault-sync` repairs the mirror when needed.

Search is local and fast: an inverted index with BM25 ranking and field weights (title > tags > headings > body), persisted to disk so the four independent client processes start fast and see each other's writes.

| Tool | Purpose |
|------|---------|
| `vault-search` | Full text search with filters (`type`, `project`, `tag`, `client`, `since`) and snippets |
| `vault-read` | Read a note with its metadata and backlinks |
| `vault-write` | Create or update a note with frontmatter |
| `vault-list` | List notes with filters |
| `vault-tags` | Tags and their counters |
| `vault-backlinks` | Incoming and outgoing links of a note |
| `vault-orphans` | Notes without incoming links |
| `vault-stats` | Notes, size, links, tags, breakdown by type/project/client |
| `vault-reindex` | Rebuild the search index from disk |
| `vault-sync` | Mirror every memory into the vault and refresh the project indexes |

The same operations are available from the terminal:

```bat
bin\mcp-context-server.exe vault import --client all
bin\mcp-context-server.exe vault search "valorar presupuestos" --limit 10
bin\mcp-context-server.exe vault brief --path C:\ruta\del\repo
bin\mcp-context-server.exe vault stats
bin\mcp-context-server.exe vault prune --client minimax
```

## Multi-project workflow

1. Set `context.projectRoots` in config (e.g. `~/dev`, `~/proyectos`).
2. Call `list-projects` (optionally with `refresh: true`).
3. Use `switch-context` with a project slug or path to load its memories.
4. Import a Claude Desktop export with `import-claude-export` (pass `path` to a folder or file).

The index is stored at `~/.mcp-go-context/projects.json`.

## Workflow Examples

### Onboarding to a New Repo

```
Use analyze-project to get a quick overview of the project structure and dependencies.
```

### Recovering Past Decisions

```
Use get-decisions with a keyword filter to find why a technical choice was made.
```

### Getting Context for a Task

```
Use get-context with a query like "database migrations" or "authentication flow".
```

### Tracking a Technical Decision (Memory Convergence)

```
1. Use save-decision with reason and alternatives when making important choices.
2. Before ending a complex session, call suggest-promotions to discover high-value items.
3. Use promote-memory on the best suggestions to preserve them long-term.
4. In future sessions, these will surface automatically via get-context and search-memory.
```

### Analyzing Dependencies

```
Use dependency-analysis to see all direct and indirect dependencies with recommendations.
```

### Fetching Library Documentation

```
Use fetch-docs with library name and optional topic. Falls back to local docs if offline.
```

### Enriching Context via HTTP API

When running with HTTP transport, external consumers can query context:

```bash
# Project summary for session start
curl "http://localhost:3000/api/project-summary?path=.&depth=2"

# On-demand technical context
curl "http://localhost:3000/api/quick-context?query=database+migrations&maxTokens=2000"
```

## MCP Tools

| Tool | Purpose |
|------|---------|
| `analyze-project` | Full project structure, dependencies, key files of the given `path` |
| `get-context` | Query-specific context from project + memory (works well even on cold start); `path` scopes the files and the memories to one project |
| `dependency-analysis` | All dependencies with scope grouping (root/package/app/service/module) and recommendations; finds nested manifests in monorepos; `path` scopes the analysis |
| `changed-files-context` | Context from recent git commits |
| `fetch-docs` | Documentation via Context7 (optional `libraryId` skips resolution) with local fallback |
| `remember-conversation` | Store any memory with tags (auto-links to related memories) |
| `save-decision` | Record a technical decision with type, reason and alternatives |
| `get-decisions` | Search decisions by type or keyword |
| `search-memory` | Full-text + ranked search across memories (shows related memories) |
| `suggest-promotions` | Analyzes memories and recommends which ones to promote to long-term storage |
| `promote-memory` | Mark a memory as high-value for persistent storage |
| `get-promoted-memories` | List only the high-value promoted memories |
| `memory-stats` | Aggregate memory statistics (counts, usage hits, storage size, limits) |
| `resume-context` | Recover the shared handoff for a working path |
| `save-handoff` | Save confirmed work state for another client |
| `delete-handoff` | Delete a stale or test handoff and its note in the vault |
| `list-projects` | List discovered projects from roots + memory counts |
| `switch-context` | Switch focus to another project and return its key memories |
| `import-claude-export` | Import text, file, or directory of Claude Desktop projects |
| `import-claude-code` | Import the memory of Claude Code: transcripts and its own auto-memory files |
| `import-claude-desktop` | Import the memory of Claude Desktop: sessions, user preferences, MCP inventory |
| `import-minimax` | Import the sessions of MiniMax Code |
| `import-all` | Run every local importer |
| `vault-*` | Search, read, write, list, tag, backlink, stats, reindex and sync the shared vault |

## Tool result envelope

Every `tools/call` returns the markdown in `content` (unchanged, so text clients keep working) and the same result as `structuredContent`. `tools/list` advertises that object in `outputSchema`, plus annotations (`readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`) derived from what each tool actually does.

```json
{
  "success": true,
  "summary": "one line",
  "command": "search-memory",
  "path": "",
  "exitCode": 0,
  "durationMs": 12,
  "timedOut": false,
  "truncated": false,
  "stdout": "the markdown that is also in content",
  "stderr": "",
  "data": {},
  "errors": [],
  "requestId": ""
}
```

| Field | Meaning |
| --- | --- |
| `success` | The tool ran and did not fail. `false` when `errors` is not empty. |
| `summary` | One line. This is what a trace store should keep. |
| `command` | Tool name. |
| `path` | `path` argument, when the tool has one. |
| `exitCode` | `0` on success, `1` on a tool failure. |
| `durationMs` | Time spent inside the handler. |
| `timedOut` | Always `false` today. Present so the envelope matches the other MCPs. |
| `truncated` | `true` only when a handler marks its own result as cut. |
| `stdout` | The readable markdown. Same text as `content`. |
| `stderr` | Joined error messages. Empty on success. |
| `data` | Tool payload. `{}` when the handler still returns only markdown. |
| `errors` | `[{"code","message"}]`. Empty on success. |
| `requestId` | Echo of `params.request_id`, or of the `request_id` argument on a writing tool. |

A tool that fails (a missing note, a missing argument) sets `isError: true`. The text block still starts with `Error:` so a client that only reads text sees the same line as before. A Go error is different: the tool could not run, and that stays a JSON-RPC error, not an envelope.

`request_id` is optional. It is accepted on every call as `params.request_id`, and writing tools also list it in their input schema. It is echoed; it is not stored inside the memory or the vault.

These tools fill `data` (the markdown stays):

| Tool | `data` |
| --- | --- |
| `search-memory` | `{"hits":[{key,score,tags,project,promoted,decisionType,timestamp,content}]}` |
| `get-decisions` | `{"decisions":[{key,decisionType,reason,alternatives,tags,timestamp,content}]}` |
| `vault-search` | `{"hits":[{path,title,type,project,tags,score}]}` |
| `vault-list` | `{"notes":[{path,title,type,project,tags,updated}],"total","offset"}` |
| `vault-read` | `{"path","title","type","project","tags","content","backlinks"}` |
| `resume-context` | `{"identity","handoff","decisions"}` |
| `memory-stats` | `{"total","promoted","byProject","byType"}` |
| `list-projects` | `{"projects":[...]}` |
| `vault-stats` | `{"notes","orphans","byType","byProject"}` |

Error codes in use: `not_found`, `invalid_params`, `unavailable`, `tool_error`.

## Continuity between applications

Claude Desktop, Claude Code, OpenCode and MiniMax Code share work state when they use the same memory directory (`$HOME/.mcp-go-context/memory` by default) and the same vault (`$HOME/.mcp-go-context/vault`).

1. Call `resume-context` with the working path.
2. Pass that path to `save-decision` and `remember-conversation`.
3. Call `save-handoff` with `expectedRevision` after a milestone or before switching clients.

Files and Git remain the source of truth. A handoff is recoverable work state, not a promoted decision. A `CONFLICT` response keeps both versions. Copy the short instruction block from [CLAUDE.md](CLAUDE.md) into Claude Desktop project instructions; OpenCode reads [AGENTS.md](AGENTS.md).

With the hooks installed by `scripts/install-clients.py`, Claude Code restores the shared context at session start and writes a checkpoint at session stop, without the model having to remember to do it.

Stop older server binaries before the first run of this version. It creates a backup under the memory directory and then uses cross-process locking that older binaries do not understand.

## HTTP REST API

When running with `http` or `sse` transport, these endpoints are available:

| Endpoint | Method | Description |
|----------|--------|-------------|
| `/dashboard` | GET | Web UI for memory management (now includes "Suggested for Promotion" with one-click promote) |
| `/api/memories` | GET | List/search memories |
| `/api/memories/{key}` | GET/DELETE/POST | Get, delete, or promote a specific memory |
| `/api/suggestions` | GET | Get promotion candidates from the smart heuristic (`suggest-promotions` logic) |
| `/api/projects` | GET | Memory projects + persisted scanner index |
| `/api/project-summary` | GET | Lightweight project overview + memory stats (including promoted count) |
| `/api/quick-context` | GET | On-demand context for a technical query |

### HTTP API Examples

```bash
# List all memories
curl "http://localhost:3000/api/memories?limit=25"

# Search memories
curl "http://localhost:3000/api/memories?query=authentication&decisionType=architecture"

# Get project summary
curl "http://localhost:3000/api/project-summary?path=.&depth=2"

# Get technical context
curl "http://localhost:3000/api/quick-context?query=api+endpoint&maxTokens=3000"

# Get promotion suggestions (Fase 3)
curl "http://localhost:3000/api/suggestions?limit=5"

# Promote a memory from the dashboard/API
curl -X POST "http://localhost:3000/api/memories/my-important-decision"
```

When running the dashboard (`http` or `sse` transport), you will see a dedicated **"Suggested for Promotion"** section with the best candidates from the smart heuristic and one-click Promote buttons. This makes the memory convergence workflow (save-decision → suggest-promotions → promote) very practical from the browser.

## Memory Convergence

This server is designed to work **alongside** Claude Code's SessionMemory (summary.md):

| SessionMemory (summary.md) | mcp-go-context (this server) |
|---------------------------|-------------------------------|
| Transient session compaction | Persistent, high-value technical memory |
| Auto-generated summaries | Explicit decisions, fixes and conventions |
| Short-term context | Long-term retention across projects/sessions |

**Recommended workflow**:
1. Use `save-decision` when making architectural, security or important technical choices.
2. At the end of complex work, call `suggest-promotions` to surface the best candidates.
3. Use `promote-memory` to preserve the highest-value items.
4. Future sessions will automatically benefit from promoted memories via `get-context`.

The goal is selective, high-quality promotion — not dumping everything.

## Configuration

Default config (no file needed):

```json
{
  "context": {
    "projectPaths": ["."],
    "projectRoots": ["~/dev", "~/proyectos"],
    "ignorePatterns": ["*.log", "*.tmp", "node_modules", ".git", "vendor"]
  },
  "memory": {
    "enabled": true,
    "persistent": true,
    "storagePath": "$HOME/.mcp-go-context/memory",
    "maxEntries": 1000
  },
  "vault": {
    "path": "$HOME/.mcp-go-context/vault",
    "mirror": true,
    "maxNoteBytes": 120000,
    "searchLimit": 20
  },
  "transport": {
    "type": "stdio",
    "port": 3000
  }
}
```

`vault.mirror` writes every memory, decision and handoff into the vault as well. `obsidian.vaultPath` is still accepted as an alias of `vault.path`.

### Transport Options

**stdio** (for Claude Desktop/Code):
```json
{ "transport": { "type": "stdio" } }
```

**http** (for web dashboard and external consumers):
```json
{ "transport": { "type": "http", "port": 3000 } }
```

**sse** (server-sent events for real-time updates):
```json
{ "transport": { "type": "sse", "port": 3000 } }
```

## Architecture Notes

- Memory convergence: Session memory (summary.md) handles session-level compaction. MCP memory handles persistent, high-value items.
- Use `promote-memory` to mark items that should survive beyond the current session.
- The server is stateless - all memory persists to disk.
- HTTP API provides lightweight enrichment without MCP overhead.
- Project index is persisted independently of memory sessions.

## Documentation

The project includes a full documentation site:

- **[Documentation Website](https://github.com/scopweb/mcp-go-context/tree/main/website)** (built with Astro + Starlight)
- [CHANGELOG](CHANGELOG.md)

**Recommended guides:**
- **Buenas Prácticas de Memoria** — How to use the memory system effectively
- **Flujo de Memoria** — Current recommended workflow using `suggest-promotions`
- **Dashboard y API HTTP** — How to use the web interface

## Development

```bash
# Run tests
go test ./...

# Build (Linux/macOS)
go build -o bin/mcp-context-server ./cmd/mcp-context-server

# Build (Windows - recommended)
build.bat

# Run with HTTP transport (for dashboard)
make run-http
```

## License

MIT. See [LICENSE](LICENSE).
