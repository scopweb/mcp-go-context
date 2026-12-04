# AGENTS.md

MCP server in Go (stdio/http/sse) for project analysis, persistent memory, a shared markdown vault and doc lookup. Module: `github.com/scopweb/mcp-go-context`.

## Commands

- Build: `make build` (injects version/commit into `internal/buildinfo` via ldflags — bare `go build` produces an unversioned binary). Windows: `build-enhanced.bat` (README's `build.bat` reference is stale).
- Test all: `go test ./...` — single package: `go test ./internal/memory -run TestName -v`
- Format: `make fmt`; Lint: `make lint` (requires `golangci-lint` installed, no repo config file)
- Run: `make run-stdio` (default, for Claude Desktop), `make run-http` / `make run-sse` (port 3000, enables dashboard at `/dashboard` and REST API under `/api/`)
- Vault CLI: `bin\mcp-context-server.exe vault <import|search|brief|stats|reindex|sync|prune> --config <file>`
- Install in the local clients: `python scripts/install-clients.py` (backs up every file it touches)
- Protocol smoke test: `python scripts/mcp-smoke.py`
- No CI, no codegen, no external services needed for build or tests. Windows builds use `build-enhanced.bat` (README's `build.bat` reference is stale).

## Layout

- Entrypoint: `cmd/mcp-context-server/main.go`. Flags: `-transport`, `-port`, `-config`, `-verbose`, `-version`. Subcommands: `checkpoint`, `vault`.
- `internal/server/server.go` — MCP protocol handling **and tool registration** (`registerTools`, ~line 270+). To add a tool: handler in `internal/tools/`, register in `server.go`, tests in `internal/tools/tools_test.go`.
- `internal/memory/manager.go` — memory persists in `$HOME/.mcp-go-context/memory` (`current.json` + `projects.json` + `store.lock`, schema v2). Project scope is a slug inferred from cwd at startup.
- `internal/vault/` — the shared markdown vault: `note.go` (frontmatter, wikilinks, tokenizer), `index.go` (BM25 index, persistence), `vault.go` (read/write/delete/list, atomic writes), `mirror.go` (memory/handoff → note), `organize.go` (project indexes, Inicio, Manual).
- `internal/importers/` — `claudecode.go`, `claudedesktop.go`, `minimax.go`: idempotent importers of the local clients memory into the vault.
- `internal/continuity/` — handoffs (`save-handoff` / `resume-context`), stored as JSON under the memory directory.
- `internal/analyzer`, `internal/dashboard` (web UI + REST), `internal/transport`, `internal/config`, `internal/storage` (cross process lock + atomic write).
- `issues/` — design/tech-debt docs (TECH-*.md) that explain why features exist; check before changing memory or get-context behavior. `.claude/skills/mcp-go-context/SKILL.md` documents the tool surface.

## Gotchas

- **Zero external dependencies** — stdlib only. Do not add deps without strong reason; `go.mod` intentionally has no `require` block.
- The vault mirrors every memory write: `memory.Manager.SetMirror` and `continuity.Service.SetMirror` are wired in `server.New`. A failing mirror never breaks the JSON store.
- Bulk writes (import, sync) must run inside `Vault.Batch`/`BeginBatch`/`EndBatch`, otherwise the index is serialised once per note.
- The tools that work on a project (`analyze-project`, `get-context`, `dependency-analysis`) take a `path`: without it they use the paths configured in the server. A tool must never mix files or memories of two projects.
- The index note of a project (`10-Proyectos/<proyecto>/Indice.md`) is the entry point of the project: it links every note, so a note without it is an orphan. `WriteProjectIndexes` regenerates them.
- The system clock can return the same reading twice in a row: the light index timestamp is forced to move forward, otherwise the cooldown and the manifest check are unreliable.
- `go.md` at repo root is a stale leftover, not a real file — ignore it.
- Tests are hermetic: memory tests use `t.TempDir()`, no network required (`fetch-docs` has local fallback).
- Docs drift: README and CONTRIBUTING occasionally lag the code — trust `Makefile`, `main.go` flags, and `server.go` registration over prose.
- Commits: conventional commits (`feat:`, `fix:`, ...).

## Continuity between clients

- At the start of substantive work, call `resume-context` with the repository path.
- Pass that same `path` to `save-decision` and `remember-conversation`.
- After a milestone or before switching clients, call `save-handoff` with `expectedRevision`.
- Files and Git remain the source of truth. A handoff is the shared work state, not a promoted decision.
- On `CONFLICT`, keep both versions and reconcile them.
- All local clients must use the same memory directory (`$HOME/.mcp-go-context/memory`) and the same vault (`$HOME/.mcp-go-context/vault`).
- `resume-context` defaults to a short wake-up. Pass `depth=full` for the complete handoff.
- Updating a decision supersedes the previous version. Search returns only the current one.
- Event save, without relying on the model: `bin\mcp-context-server.exe checkpoint --path <repo> --event stop --transcript <jsonl> --client claude`. It writes handoff `auto` and does not replace the confirmed handoff. Claude Code can call `hooks\checkpoint.ps1` from Stop and PreCompact.
