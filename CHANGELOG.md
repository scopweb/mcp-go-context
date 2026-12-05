# Changelog

All notable changes to this project will be documented in this file.

## [1.4.0] - 2026-12-05

### Added
- Every tool result now includes `structuredContent` with the common envelope (`success`, `summary`, `command`, `path`, `exitCode`, `durationMs`, `timedOut`, `truncated`, `stdout`, `stderr`, `data`, `errors`, `requestId`) and the same `outputSchema` on `tools/list`.
- Tool annotations (`readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`) derived from what each tool does.
- Optional `request_id` (`params.request_id`, and a `request_id` argument on writing tools) is echoed as `requestId`.
- Structured `data` for `search-memory`, `get-decisions`, `vault-search`, `vault-list`, `vault-read`, `resume-context`, `memory-stats`, `list-projects` and `vault-stats`. The markdown in `content` is unchanged.

### Changed
- A tool that fails is `isError: true` with `errors[].code` and `errors[].message`. It is no longer a successful text block that starts with `Error:`.

## [1.3.4] - 2026-12-04

### Fixed
- `vault-sync` rebuilt the whole search index once per mirrored memory, so the sync of a vault with a few hundred notes never finished and the client gave up waiting. The mirroring now runs in batch mode, like the CLI already did, and the index is written once at the end.
- The same happened with the index notes of the projects: refreshing a hundred of them persisted the index a hundred times. Now they are written in one batch, and a batch inside another one does not close the outer one.
- The full sync of a vault with 757 notes and 385 memories went from over 120 seconds (the client gave up) to 24 seconds through the MCP tool, and from 25 seconds to 6 seconds through the CLI.

## [1.3.3] - 2026-12-04

### Added
- `delete-handoff`: deletes a handoff of a project and its note in the vault. Until now a stale or test handoff could only be removed by hand, and the ones left by the smoke test piled up in the wake-up brief of `resume-context`.

### Fixed
- The parameter `path` of `Service.Delete` shadowed the helper that builds the path of a handoff file, so the package did not compile.

## [1.3.2] - 2026-12-04

### Fixed
- The automatic linking between memories escaped the project: the candidates were filtered by the active project of the server instead of the project of the memory, so a decision of one project was linked with the test memories of another one through a generic tag like `decision`.
- The links of the "Relacionado" section pointed to notes that did not exist: they were built with the project and the folder of the current memory instead of the ones of the related memory, so a decision was linked as if it were a plain memory. The related memories are now resolved to the note that really holds them.
- The summary of the index note was cut in the middle of a wikilink, which left a malformed link inside the index of every project.

## [1.3.1] - 2026-12-04

### Added
- `get-context` and `dependency-analysis` accept a `path` parameter that scopes the answer to a concrete project: the files come from that root and the memories from that project, instead of the paths configured in the server.
- The import and the sync regenerate the index of **every** project of the vault, not only the ones with memories, so the imported conversations are linked and stop being orphans.
- `vault brief` without a query lists the latest notes of the project (the index note is left out).

### Fixed
- `analyze-project` reported the dependencies of the project configured in the server instead of the analysed one. It now reads the manifests of the requested path.
- `get-context` returned files of the configured project instead of the requested one.
- The `pyproject.toml` parser read `pytest>=7.0` as the package `pytest>` and `spellcheck[autocorrect>=2.0]` with the brackets inside the version. It now splits the requirement at its operator, understands the extras, the PEP 621 arrays of several lines and the inline tables.
- `resume-context` showed notes of other projects when the caller had no project identity, repeated the matches in the list of notes and listed the project index as if it were a memory.
- The note of a handoff was titled with its identifier (`default`). It is now titled with the objective of the work.
- The mirrored notes linked to an index note that did not exist. The index of the project is created when it is missing, and the imported conversations link to it.
- The light index timestamp could stay the same when the system clock returned the same reading twice, which made the cooldown and the manifest check unreliable.
- `vault-backlinks` matched the links by name, so the index of a project showed the 638 links of the indexes of the other projects. A link with a path is now matched exactly, and a short name only when it is unique, the same way Obsidian resolves it.
- The smoke test left the handoff of the previous run behind and reported a conflict on every repetition.

## [1.3.0] - 2026-12-04

### Added
- **Shared vault (`internal/vault`)**: an Obsidian compatible folder of markdown notes with YAML frontmatter and `[[wikilinks]]`.
  - Dual write: every memory, decision and handoff is stored in the JSON store **and** as a readable note.
  - Local search index (inverted index + BM25, field weights title > tags > headings > body), persisted to `<vault>/.mcp/index.json.gz` and shared between the four client processes.
  - Cross process safe: atomic writes plus the shared store lock; batch mode avoids rewriting the index on every note.
  - Structure: `00-Inbox`, `10-Proyectos/<proyecto>/{Memoria,Decisiones,Handoffs,Indice.md}`, `20-Conversaciones/<cliente>`, `30-Personas`, `90-Plantillas`, `99-Archivo`.
  - Tools: `vault-search`, `vault-read`, `vault-write`, `vault-list`, `vault-tags`, `vault-backlinks`, `vault-orphans`, `vault-stats`, `vault-reindex`, `vault-sync`.
- **Importers (`internal/importers`)**: idempotent import of the local clients memory into the vault.
  - `import-claude-code`: parses the `~/.claude/projects` transcripts (user and assistant messages, tool usage, titles, working directory) and the auto-memory files Claude Code writes next to them.
  - `import-claude-desktop`: local session metadata, the user preferences embedded in the system prompt and the MCP server inventory; also accepts the official export file.
  - `import-minimax`: the sessions of MiniMax Code (`~/.minimax/v2/sessions`).
  - `import-all` runs every importer.
- **CLI**: `mcp-context-server vault <import|search|brief|stats|reindex|sync|prune>` to operate the vault without an MCP client.
- **Installer**: `scripts/install-clients.py` registers the server in Claude Code (user scope + `SessionStart`/`Stop` hooks), Claude Desktop, OpenCode and MiniMax Code, backing up every file it touches.
- **Smoke test**: `scripts/mcp-smoke.py` starts the binary, lists the tools and exercises memory, vault and continuity over the real MCP protocol.
- Configuration section `vault` (`path`, `mirror`, `maxNoteBytes`, `searchLimit`); `obsidian.vaultPath` still works as an alias.

### Fixed
- `resume-context`, `save-handoff`, `memory-stats`, `promote-memory`, `suggest-promotions`, `get-promoted-memories`, `list-projects` and `switch-context` were implemented but never registered as MCP tools: they are now exposed (41 tools instead of 20).
- `import-claude-code` used to store the last assistant message of every session under unstable keys (`claude-code-<slug>-<n>`), duplicating the memory on every run. It is now idempotent and imports the real content.
- Memory eviction is deterministic: ties in the eviction score are broken by age instead of the random map order.
- The Claude Code hooks ignore a UTF-8 BOM in the JSON payload on stdin.

## [Unreleased]

### Added
- **Multi-project support**:
  - Config key `context.projectRoots` to scan multiple directories for projects.
  - Persisted project index at `~/.mcp-go-context/projects.json`.
  - New tools:
    - `list-projects` — lists discovered projects + memory counts.
    - `switch-context` — switches focus to another project and returns its key memories.
    - `import-claude-export` — imports text, a file, or a whole directory of Claude Desktop projects (each subfolder becomes a project).
    - **`import-claude-code`** — scans `~/.claude/projects/`, extracts auto-memory (`memory/`) and recent session snippets, stores them in MCP memory, and writes readable Markdown summaries under `~/.mcp-go-context/summaries/<slug>/SUMMARY.md`. Any MCP client can then `resume-context` / `search-memory`.
    - **`write-decision`** — stores a technical decision in MCP memory **and** appends a readable entry to `~/.mcp-go-context/summaries/<slug>/DECISIONS.md`. Complements `save-decision` with a human-readable Markdown trail.
    - **`delete-memory`** — permanently removes a memory by key from MCP storage.
    - **`obsidian-delete`** — permanently deletes a note from the configured Obsidian vault by relative path.
    - **`delete-summary`** — deletes a Markdown file (`SUMMARY.md`, `DECISIONS.md`, …) under `~/.mcp-go-context/summaries/<project>/`.
- New tool `memory-stats`: aggregate memory statistics (sessions, memories, promoted, decisions, usage hits, storage bytes, limits).
- `fetch-docs` accepts optional `libraryId` to skip the Context7 resolve step, plus `query` as alias for `topic` (closes TECH-02).
- `dependency-analysis` now tags every dependency with a scope (`root`, `package`, `app`, `service`, `module`) discovered via a bounded manifest walk (nested `apps/`, `services/`, etc.), and groups output by scope (closes TECH-03).
- Memories auto-link to each other (`related` field): storing a memory links it to up to 5 memories with shared tags (ranked by tag + word overlap), with bidirectional backlinks. `remember-conversation`, `save-decision` and `search-memory` surface the links. Deletes and evictions clean up dangling links.
- Light index self-healing: cached files are re-analyzed when their mtime changes, and any dependency manifest change (`go.mod`, `package.json`, `pyproject.toml`, `requirements.txt`) forces re-indexing even inside the cooldown window.
- Pagination helpers (`ParsePage` / `Slice`) for list endpoints (`limit`/`offset` or `page`/`pageSize`).

### Fixed
- `internal/memory` test build (duplicate `contains` helper).
- `InferProject` returned `"c"` for `C:\\` on non-Windows hosts (`filepath.ToSlash` is a no-op there).

### Fase 0: Cold-Start Robustness
- Major improvements to `get-context` so it works well even without prior `analyze-project` call (addresses TECH-01).
- New `EnsureLightIndex()` with time and file count limits + git-aware prioritization.
- Better relevance scoring using recent git changes.
- New observability APIs and dedicated cold-start tests.

### Fase 1: Intelligent Memory Promotion
- New tool `suggest-promotions` that analyzes existing memories and recommends the best candidates for long-term storage.
- Significantly improved promotion heuristic (`SuggestForPromotion`) using decision structure, usage, recency, weighted keywords, and alternatives considered.
- Clear recommended workflow: `save-decision` → `suggest-promotions` → `promote-memory`.

### Fase 3: Dashboard & Promotion Observability
- New `GET /api/suggestions` endpoint.
- Ability to promote memories directly via `POST /api/memories/{key}`.
- Full "Suggested for Promotion" section in the web dashboard with one-click promote buttons.
- Promoted count in stats + "Promoted only" filter.
- Visual badges for promoted memories.
- `/api/projects` now also returns the persisted scanner index.

### Improved
- **`instructions` field** in the `initialize` response completely rewritten for much better tool discoverability and memory convergence guidance.
- Build scripts for Windows (`build.bat` and `build-enhanced.bat`) with clean output name `mcp-context-server.exe` in `bin/`.

### Documentation
- Major overhaul of the entire documentation site (`website/`).
- New guides: **Buenas Prácticas de Memoria** and **Dashboard y API HTTP**.
- Significantly improved **Flujo de Memoria** guide with real practical examples.
- Updated README with modern workflow and Windows build instructions.
- All phases (0, 1, 3) and new tools properly documented.

## [1.2.0] - 2026-05-20

### Changed
- Go version updated to 1.26.2
- README badge updated to reflect Go 1.26.2

### Added
- **Fase 5**: HTTP REST API endpoints for context enrichment:
  - `GET /api/project-summary` - lightweight project overview for session start
  - `GET /api/quick-context` - on-demand technical context for queries
- Dashboard handler now integrates with project analyzer for richer endpoints
- Memory convergence documentation in README explaining SessionMemory vs MCP memory roles

### Documentation
- README now includes:
  - HTTP REST API section with all endpoints and examples
  - Memory Convergence section explaining promotion flow
  - Transport Options (stdio, http, sse) with configuration examples
  - HTTP API examples for common use cases

## [1.1.1] - 2026-04-13

### Fixed
- Protocol version negotiation: server now echoes client's version instead of hardcoded `2024-11-05`, ensuring compatibility with Claude Desktop and Claude Code (which use `2025-11-25`).
- Stdio transport: switched from HTTP-style header parsing (`Content-Length`) to proper MCP newline-delimited JSON per spec.
- `listChanged` capability corrected from `false` to `true`.
- Stdio transport now auto-detects HTTP headers (`Content-Length`) vs LDJ mode, fixing connection timeout issues with Claude Desktop (which uses HTTP headers) while maintaining compatibility with Claude Code (LDJ mode).

### Changed
- `InitializeResult` now includes `instructions` field with full tool catalog, enabling better tool discovery by AI models.

### Added
- Claude Desktop compatible configuration example in README.
- **Fase 5**: Integrated `src/context` enrichment via MCP. Server now supports auto-detection of HTTP headers (Claude Desktop) vs LDJ mode (Claude Code), resolving 30s connection timeout issues.
- **Fase 6**: Memory convergence with SessionMemory. Added `promote-memory` and `get-promoted-memories` tools to mark high-value memories for long-term persistence. Memory items now have `promoted` (bool) and `confidence` (low/medium/high) fields. Session memory stays in summary.md; promoted memories persist in MCP memory.
- **Fase 7**: Documentation overhaul. README now includes workflow examples, tool table, architecture notes, and clear scope (what it is vs what it is NOT).

## [1.1.0] - 2026-04-12

### Added
- Separate memory dashboard module served over HTTP/SSE at `/dashboard`.
- JSON API for memory listing, filtering, retrieval, and deletion at `/api/memories`.
- Memory manager support for listing memories by recency and deleting entries by key.
- Regression tests for dashboard handlers and new memory manager operations.

### Changed
- HTTP and SSE transports can now register extra routes before startup.
- Server version metadata now uses centralized build information instead of duplicated hardcoded strings.
- Build scripts and Makefile now inject version and commit from a shared build info package.

### Fixed
- Memory usage updates are persisted correctly after retrieval.
- Memory cleanup now removes stale index entries consistently.
- Analyzer handling for `pyproject.toml` dependencies and git changed-files parsing is more robust.

### Documentation
- README documents how to access the dashboard and the API.

## [1.0.0] - 2026-04-12

### Added
- Initial production-ready MCP context server release with project analysis, memory, documentation fetch, and multi-transport support.
