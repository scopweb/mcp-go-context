package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/analyzer"
	"github.com/scopweb/mcp-go-context/internal/buildinfo"
	"github.com/scopweb/mcp-go-context/internal/config"
	"github.com/scopweb/mcp-go-context/internal/continuity"
	"github.com/scopweb/mcp-go-context/internal/dashboard"
	"github.com/scopweb/mcp-go-context/internal/memory"
	"github.com/scopweb/mcp-go-context/internal/tools"
	"github.com/scopweb/mcp-go-context/internal/transport"
	"github.com/scopweb/mcp-go-context/internal/vault"
)

// Server represents the MCP Context Server
type Server struct {
	config     *config.Config
	transport  transport.Transport
	analyzer   *analyzer.ProjectAnalyzer
	memory     *memory.Manager
	continuity *continuity.Service
	vault      *vault.Vault
	tools      *tools.Registry
}

// New creates a new MCP Context Server
func New(cfg *config.Config) (*Server, error) {
	var trans transport.Transport
	var err error

	switch cfg.Transport.Type {
	case "stdio":
		trans = transport.NewStdioTransport()
	case "http":
		trans = transport.NewHTTPTransport(cfg.Transport.Port)
	case "sse":
		trans = transport.NewSSETransport(cfg.Transport.Port)
	default:
		return nil, fmt.Errorf("unknown transport type: %s", cfg.Transport.Type)
	}

	projectAnalyzer, err := analyzer.New(cfg.Context)
	if err != nil {
		return nil, fmt.Errorf("failed to create analyzer: %w", err)
	}

	cwd, _ := os.Getwd()
	activeProject := memory.InferProject(cwd)

	memoryManager, err := memory.New(cfg.Memory, activeProject)
	if err != nil {
		return nil, fmt.Errorf("failed to create memory manager: %w", err)
	}

	continuitySvc := continuity.New(cfg.Memory.StoragePath, memoryManager)

	// The vault is the readable mirror of the memory store: every memory,
	// decision and handoff is also written as a markdown note.
	var vaultSvc *vault.Vault
	if vaultPath := cfg.GetVaultPath(); vaultPath != "" {
		opened, vaultErr := vault.New(vaultPath)
		if vaultErr != nil {
			return nil, fmt.Errorf("failed to open vault: %w", vaultErr)
		}
		if cfg.VaultMirrorEnabled() {
			memoryManager.SetMirror(opened)
			continuitySvc.SetMirror(opened)
		}
		if err := opened.EnsureStructure(); err != nil {
			return nil, fmt.Errorf("failed to prepare vault: %w", err)
		}
		vaultSvc = opened
	}

	dashboardHandler, err := dashboard.New(memoryManager, projectAnalyzer)
	if err != nil {
		return nil, fmt.Errorf("failed to create dashboard handler: %w", err)
	}

	srv := &Server{
		config:     cfg,
		transport:  trans,
		analyzer:   projectAnalyzer,
		memory:     memoryManager,
		continuity: continuitySvc,
		vault:      vaultSvc,
		tools:      tools.NewRegistry(),
	}

	if routeConfigurer, ok := trans.(transport.HTTPRouteConfigurer); ok {
		routeConfigurer.SetRouteRegistrar(dashboardHandler.RegisterRoutes)
	}

	srv.registerTools()

	return srv, nil
}

func (s *Server) Start(ctx context.Context) error {
	info := transport.ServerInfo{
		Name:    "MCP Context Server",
		Version: buildinfo.Version,
		Instructions: `This server provides intelligent context management for coding assistance.
It analyzes your project, fetches relevant documentation, and maintains conversation memory.
Memory convergence: use promote-memory to mark high-value items for long-term persistence.
Session memory stays in summary.md; promoted memories persist in MCP memory.`,
	}
	return s.transport.Start(ctx, info, s.handleRequest)
}

func (s *Server) handleRequest(ctx context.Context, req json.RawMessage) (json.RawMessage, error) {
	var baseReq struct {
		JSONRPC string      `json:"jsonrpc"`
		Method  string      `json:"method"`
		ID      interface{} `json:"id"`
		Params  interface{} `json:"params,omitempty"`
	}

	if err := json.Unmarshal(req, &baseReq); err != nil {
		return s.createErrorResponse(nil, -32700, fmt.Sprintf("Parse error: %v", err))
	}

	if baseReq.JSONRPC != "2.0" {
		return s.createErrorResponse(baseReq.ID, -32600, "Invalid Request: jsonrpc must be '2.0'")
	}

	log.Printf("Handling request: %s (ID: %v)", baseReq.Method, baseReq.ID)

	var result interface{}
	var err error

	switch baseReq.Method {
	case "initialize":
		protoVersion := "2025-11-25"
		if paramsMap, ok := baseReq.Params.(map[string]interface{}); ok {
			if v, ok := paramsMap["protocolVersion"].(string); ok {
				protoVersion = v
			}
		}
		result, err = s.handleInitialize(baseReq.ID, protoVersion)
	case "tools/list":
		result, err = s.handleToolsList()
	case "tools/call":
		result, err = s.handleToolCall(req)
	case "ping", "logging/setLevel":
		result = map[string]interface{}{}
	case "prompts/list":
		result = map[string]interface{}{"prompts": []interface{}{}}
	case "resources/list":
		result = map[string]interface{}{"resources": []interface{}{}}
	case "resources/templates/list":
		result = map[string]interface{}{"resourceTemplates": []interface{}{}}
	default:
		if strings.HasPrefix(baseReq.Method, "notifications/") || baseReq.ID == nil {
			return nil, nil
		}
		return s.createErrorResponse(baseReq.ID, -32601, fmt.Sprintf("Method not found: %s", baseReq.Method))
	}

	if err != nil {
		return s.createErrorResponse(baseReq.ID, -32603, err.Error())
	}

	return s.createSuccessResponse(baseReq.ID, result)
}

func (s *Server) createSuccessResponse(id interface{}, result interface{}) (json.RawMessage, error) {
	response := map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	}
	return json.Marshal(response)
}

func (s *Server) createErrorResponse(id interface{}, code int, message string) (json.RawMessage, error) {
	response := map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]interface{}{
			"code":    code,
			"message": message,
		},
	}
	return json.Marshal(response)
}

func (s *Server) handleInitialize(id interface{}, protocolVersion string) (interface{}, error) {
	if protocolVersion == "" {
		protocolVersion = "2025-11-25"
	}

	return map[string]interface{}{
		"protocolVersion": protocolVersion,
		"capabilities": map[string]interface{}{
			"tools": map[string]bool{
				"listChanged": false,
			},
		},
		"serverInfo": map[string]string{
			"name":    "MCP Context Server",
			"version": buildinfo.Version,
		},
		"instructions": `This server is the shared memory of every local client (Claude Desktop, Claude Code, OpenCode, MiniMax Code).
Memories live in two places at once: a machine readable store and a readable markdown vault (Obsidian compatible) with a fast local index.

WAKE UP (start of substantive work):
1. resume-context with the repository path (depth=wake for a brief, depth=full for the complete handoff).
2. vault-search for the topic when you need older material: it covers decisions, handoffs, imported conversations and the client own memory files.
Files and Git remain the source of truth for code.

SAVE (during and after the work):
- save-decision for durable choices: include reason and alternatives.
- remember-conversation for facts worth keeping across sessions.
- save-handoff after a milestone or before switching client (pass the expectedRevision).
- Every write is mirrored into the vault automatically; use vault-sync to repair the mirror.

IMPORT (bring the past in):
- import-claude-code reads the Claude Code transcripts and its auto memory files.
- import-claude-desktop reads the Claude Desktop sessions and user preferences.
- import-minimax reads the MiniMax Code sessions.
- import-all runs every importer.

Never promote a handoff: handoffs are work state, decisions are durable. Use suggest-promotions and promote-memory for long term items.`,
	}, nil
}

func (s *Server) handleToolsList() (interface{}, error) {
	toolList := s.tools.List()
	return map[string]interface{}{
		"tools": toolList,
	}, nil
}

func (s *Server) handleToolCall(req json.RawMessage) (interface{}, error) {
	var toolReq struct {
		Params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			RequestID string          `json:"request_id"`
		} `json:"params"`
	}

	if err := json.Unmarshal(req, &toolReq); err != nil {
		return nil, fmt.Errorf("invalid tool call request: %w", err)
	}

	started := time.Now()
	result, err := s.tools.Execute(toolReq.Params.Name, toolReq.Params.Arguments, s)
	if err != nil {
		// The tool could not run. This stays a JSON-RPC error, not an envelope.
		return nil, fmt.Errorf("tool execution failed: %w", err)
	}

	requestID := strings.TrimSpace(toolReq.Params.RequestID)
	if requestID == "" {
		requestID = tools.ArgumentString(toolReq.Params.Arguments, "request_id")
	}
	path := tools.ArgumentString(toolReq.Params.Arguments, "path")
	return tools.WrapToolResult(toolReq.Params.Name, requestID, path, time.Since(started), result), nil
}

func (s *Server) GetAnalyzer() tools.AnalyzerInterface {
	return s.analyzer
}

func (s *Server) GetMemory() tools.MemoryInterface {
	return s.memory
}

func (s *Server) GetConfig() tools.ConfigInterface {
	return s.config
}

func (s *Server) Continuity() *continuity.Service {
	return s.continuity
}

// GetVault returns the shared markdown vault.
func (s *Server) GetVault() *vault.Vault {
	return s.vault
}

func (s *Server) registerTools() {
	s.tools.Register(&tools.Tool{
		Name:        "analyze-project",
		Description: "Analyzes the project structure, dependencies, and provides comprehensive context",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Project path to analyze (default: current directory)",
				},
				"depth": map[string]interface{}{
					"type":        "integer",
					"description": "Analysis depth (default: 3)",
				},
			},
		},
		Handler: tools.AnalyzeProjectHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "get-context",
		Description: "Retrieves relevant context for the current task based on files, dependencies, and conversation history",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{
					"type":        "string",
					"description": "Context query or topic",
				},
				"files": map[string]interface{}{
					"type":        "array",
					"description": "Specific files to include in context",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"maxTokens": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum tokens to return",
				},
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Project path that scopes the files and the memories (default: configured project paths)",
				},
				"projectId": map[string]interface{}{
					"type":        "string",
					"description": "Project identity that scopes the memories",
				},
			},
			"required": []string{"query"},
		},
		Handler: tools.GetContextHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "fetch-docs",
		Description: "Fetches documentation for libraries and dependencies",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"library": map[string]interface{}{
					"type":        "string",
					"description": "Library name to fetch docs for",
				},
				"version": map[string]interface{}{
					"type":        "string",
					"description": "Specific version (optional)",
				},
				"topic": map[string]interface{}{
					"type":        "string",
					"description": "Specific topic within the docs",
				},
				"query": map[string]interface{}{
					"type":        "string",
					"description": "Alias for topic: free-text hint used when resolving the library",
				},
				"libraryId": map[string]interface{}{
					"type":        "string",
					"description": "Context7 library ID (e.g. /org/project). Skips the resolve step when provided",
				},
			},
			"required": []string{"library"},
		},
		Handler: tools.FetchDocsHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "remember-conversation",
		Description: "Stores important context from the current conversation for future reference",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key": map[string]interface{}{
					"type":        "string",
					"description": "Key to store the memory under",
				},
				"content": map[string]interface{}{
					"type":        "string",
					"description": "Content to remember",
				},
				"tags": map[string]interface{}{
					"type":        "array",
					"description": "Tags for categorization",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Working directory used to bind the memory to a stable project",
				},
				"project": map[string]interface{}{
					"type":        "string",
					"description": "Explicit project id. Optional when path is provided",
				},
			},
			"required": []string{"key", "content"},
		},
		Handler: tools.RememberConversationHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "dependency-analysis",
		Description: "Analyzes project dependencies and suggests relevant documentation",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"includeTransitive": map[string]interface{}{
					"type":        "boolean",
					"description": "Include transitive dependencies",
				},
				"onlyDirect": map[string]interface{}{
					"type":        "boolean",
					"description": "Only analyze direct dependencies",
				},
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Project path to analyze (default: configured project paths)",
				},
			},
		},
		Handler: tools.DependencyAnalysisHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "changed-files-context",
		Description: "Gets context from files changed in recent git commits",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Project path (default: current directory)",
				},
				"commitCount": map[string]interface{}{
					"type":        "integer",
					"description": "Number of recent commits to analyze (default: 5)",
				},
				"maxFiles": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum number of files to include (default: 10)",
				},
			},
		},
		Handler: tools.ChangedFilesContextHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "search-memory",
		Description: "Powerful search across all memories with smart ranking (relevance + recency + usage). Use this when get-context doesn't surface what you need. Pass project=\"*\" to search across all projects.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{
					"type":        "string",
					"description": "Search query to match against memory content",
				},
				"tags": map[string]interface{}{
					"type":        "array",
					"description": "Filter by tags",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"project": map[string]interface{}{
					"type":        "string",
					"description": "Project slug to filter by. Omit to use the active project, '*' for all projects, 'unassigned' for legacy memories.",
				},
				"limit": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum number of results (default: 10)",
				},
			},
		},
		Handler: tools.SearchMemoryHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "save-decision",
		Description: "Records a technical decision with rich metadata. Preferred tool for architecture choices, important fixes, and team conventions. Include 'reason' and 'alternatives' when possible — this greatly increases the chance it will be suggested for long-term promotion later.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key": map[string]interface{}{
					"type":        "string",
					"description": "Unique identifier for this decision",
				},
				"content": map[string]interface{}{
					"type":        "string",
					"description": "Description of the decision made",
				},
				"decisionType": map[string]interface{}{
					"type":        "string",
					"description": "Type: architecture, fix, approach, tech-debt, security, performance",
				},
				"reason": map[string]interface{}{
					"type":        "string",
					"description": "Why this decision was made",
				},
				"alternatives": map[string]interface{}{
					"type":        "array",
					"description": "Alternative approaches that were considered",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"tags": map[string]interface{}{
					"type":        "array",
					"description": "Additional tags",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Working directory used to bind the decision to a stable project",
				},
				"project": map[string]interface{}{
					"type":        "string",
					"description": "Explicit project id. Optional when path is provided",
				},
			},
			"required": []string{"key", "content"},
		},
		Handler: tools.SaveDecisionHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "get-decisions",
		Description: "Retrieves technical decisions with optional filtering by type or keyword. Complements search-memory when you want structured decision history.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"decisionType": map[string]interface{}{
					"type":        "string",
					"description": "Filter by decision type",
				},
				"query": map[string]interface{}{
					"type":        "string",
					"description": "Keyword filter",
				},
				"limit": map[string]interface{}{
					"type":        "integer",
					"description": "Max results",
				},
			},
		},
		Handler: tools.GetDecisionsHandler,
	})

	// Obsidian tools
	s.tools.Register(&tools.Tool{
		Name:        "obsidian-list",
		Description: "List markdown notes in the configured Obsidian vault",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"folder": map[string]interface{}{
					"type":        "string",
					"description": "Optional subfolder",
				},
				"limit": map[string]interface{}{
					"type":        "integer",
					"description": "Max notes to return (default 50)",
				},
			},
		},
		Handler: tools.ObsidianListHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "obsidian-search",
		Description: "Search note content in the Obsidian vault",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{
					"type":        "string",
					"description": "Text to search for",
				},
				"limit": map[string]interface{}{
					"type":        "integer",
					"description": "Max results (default 20)",
				},
			},
			"required": []string{"query"},
		},
		Handler: tools.ObsidianSearchHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "obsidian-read",
		Description: "Read a single note from the Obsidian vault",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Relative path inside the vault",
				},
			},
			"required": []string{"path"},
		},
		Handler: tools.ObsidianReadHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "obsidian-write",
		Description: "Create or overwrite a note in the Obsidian vault",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Relative path inside the vault",
				},
				"content": map[string]interface{}{
					"type":        "string",
					"description": "Full markdown content",
				},
			},
			"required": []string{"path", "content"},
		},
		Handler: tools.ObsidianWriteHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "obsidian-append",
		Description: "Append content to a note (creates the note if it does not exist)",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Relative path inside the vault",
				},
				"content": map[string]interface{}{
					"type":        "string",
					"description": "Text to append",
				},
			},
			"required": []string{"path", "content"},
		},
		Handler: tools.ObsidianAppendHandler,
	})

	// Claude Code import
	s.tools.Register(&tools.Tool{
		Name:        "import-claude-code",
		Description: "Scans ~/.claude/projects/ (or a given path), extracts auto-memory and recent session snippets, stores them in MCP memory, and writes readable Markdown summaries per project",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Override path to Claude Code projects dir (default ~/.claude/projects)",
				},
				"summariesDir": map[string]interface{}{
					"type":        "string",
					"description": "Where to write per-project SUMMARY.md files (default ~/.mcp-go-context/summaries)",
				},
				"maxSessions": map[string]interface{}{
					"type":        "integer",
					"description": "Max session transcripts to sample per project (default 5)",
				},
				"project": map[string]interface{}{
					"type":        "string",
					"description": "Optional: only import this project slug or encoded name",
				},
			},
		},
		Handler: tools.ImportClaudeCodeHandler,
	})

	// Write decision to memory + Markdown
	s.tools.Register(&tools.Tool{
		Name:        "write-decision",
		Description: "Stores a technical decision in MCP memory and appends a readable entry to the project's DECISIONS.md under ~/.mcp-go-context/summaries/<slug>/",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key": map[string]interface{}{
					"type":        "string",
					"description": "Unique identifier for this decision",
				},
				"content": map[string]interface{}{
					"type":        "string",
					"description": "Description of the decision",
				},
				"decisionType": map[string]interface{}{
					"type":        "string",
					"description": "Type: architecture, fix, approach, tech-debt, security, performance",
				},
				"reason": map[string]interface{}{
					"type":        "string",
					"description": "Why this decision was made",
				},
				"alternatives": map[string]interface{}{
					"type":        "array",
					"description": "Alternative approaches considered",
					"items":       map[string]interface{}{"type": "string"},
				},
				"tags": map[string]interface{}{
					"type":        "array",
					"description": "Additional tags",
					"items":       map[string]interface{}{"type": "string"},
				},
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Working directory to bind the decision to a project",
				},
				"project": map[string]interface{}{
					"type":        "string",
					"description": "Explicit project slug",
				},
				"summariesDir": map[string]interface{}{
					"type":        "string",
					"description": "Override summaries directory (default ~/.mcp-go-context/summaries)",
				},
			},
			"required": []string{"key", "content"},
		},
		Handler: tools.WriteDecisionHandler,
	})

	// Import Claude Desktop export
	s.tools.Register(&tools.Tool{
		Name:        "import-claude-export",
		Description: "Imports memories from a Claude Desktop export (text, file, or directory with projects/ and topics/)",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"text":    map[string]interface{}{"type": "string", "description": "Export text"},
				"path":    map[string]interface{}{"type": "string", "description": "File or directory to import"},
				"project": map[string]interface{}{"type": "string", "description": "Target project slug when the export has no project folders"},
			},
		},
		Handler: tools.ImportClaudeExportHandler,
	})

	// Delete memory
	s.tools.Register(&tools.Tool{
		Name:        "delete-memory",
		Description: "Permanently deletes a memory by key from MCP storage",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key": map[string]interface{}{
					"type":        "string",
					"description": "Key of the memory to delete",
				},
			},
			"required": []string{"key"},
		},
		Handler: tools.DeleteMemoryHandler,
	})

	// Obsidian delete
	s.tools.Register(&tools.Tool{
		Name:        "obsidian-delete",
		Description: "Permanently deletes a note from the configured Obsidian vault by relative path",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Relative path of the note inside the vault (e.g. notes/todo.md)",
				},
			},
			"required": []string{"path"},
		},
		Handler: tools.ObsidianDeleteHandler,
	})

	// Delete summary / decisions Markdown
	s.tools.Register(&tools.Tool{
		Name:        "delete-summary",
		Description: "Deletes a Markdown file (SUMMARY.md, DECISIONS.md, ...) under ~/.mcp-go-context/summaries/<project>/",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"project": map[string]interface{}{
					"type":        "string",
					"description": "Project slug",
				},
				"file": map[string]interface{}{
					"type":        "string",
					"description": "Filename to delete (default SUMMARY.md). Examples: SUMMARY.md, DECISIONS.md",
				},
				"summariesDir": map[string]interface{}{
					"type":        "string",
					"description": "Override summaries directory (default ~/.mcp-go-context/summaries)",
				},
			},
			"required": []string{"project"},
		},
		Handler: tools.DeleteSummaryHandler,
	})

	// ---- Continuity: resume-context / save-handoff -------------------------

	s.tools.Register(&tools.Tool{
		Name:        "resume-context",
		Description: "Restores the shared work context of a project: identity, confirmed handoff, recent decisions and related memories. Use it at the start of substantive work.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Working directory of the project (absolute path)",
				},
				"projectId": map[string]interface{}{
					"type":        "string",
					"description": "Explicit project id when the path is unknown",
				},
				"handoffId": map[string]interface{}{
					"type":        "string",
					"description": "Open a specific handoff instead of the current branch one",
				},
				"query": map[string]interface{}{
					"type":        "string",
					"description": "Objective of the session; used to rank related memories",
				},
				"depth": map[string]interface{}{
					"type":        "string",
					"description": "wake (short, default) or full (complete handoff)",
				},
				"maxTokens": map[string]interface{}{
					"type":        "integer",
					"description": "Approximate token budget of the answer",
				},
			},
		},
		Handler: tools.ResumeContextHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "save-handoff",
		Description: "Stores the recoverable work state of a project (objective, completed, verification, pending, next step) so any other client can continue it.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Working directory of the project",
				},
				"projectId": map[string]interface{}{
					"type":        "string",
					"description": "Explicit project id",
				},
				"handoffId": map[string]interface{}{
					"type":        "string",
					"description": "Handoff slot to update (default: the branch one)",
				},
				"expectedRevision": map[string]interface{}{
					"type":        "integer",
					"description": "Revision returned by the last resume-context; detects concurrent updates",
				},
				"sourceClient": map[string]interface{}{
					"type":        "string",
					"description": "Client that writes the handoff (claude-code, claude-desktop, opencode, minimax)",
				},
				"objective":    map[string]interface{}{"type": "string", "description": "What the work tries to achieve"},
				"completed":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Finished steps"},
				"verification": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Checks that were run"},
				"pending":      map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Remaining work"},
				"nextStep":     map[string]interface{}{"type": "string", "description": "The next concrete action"},
				"references":   map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Files, URLs or commits involved"},
			},
			"required": []string{"objective"},
		},
		Handler: tools.SaveHandoffHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "delete-handoff",
		Description: "Deletes a handoff of a project and its note in the vault. Use it to clean a stale or test handoff.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Working directory of the project",
				},
				"projectId": map[string]interface{}{
					"type":        "string",
					"description": "Explicit project id",
				},
				"handoffId": map[string]interface{}{
					"type":        "string",
					"description": "Handoff slot to delete",
				},
			},
			"required": []string{"handoffId"},
		},
		Handler: tools.DeleteHandoffHandler,
	})

	// ---- Memory promotion and statistics ----------------------------------

	s.tools.Register(&tools.Tool{
		Name:        "memory-stats",
		Description: "Aggregate memory statistics: sessions, memories, promoted items, decisions, usage, storage size and limits",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
		Handler: tools.MemoryStatsHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "promote-memory",
		Description: "Marks a memory as long term so it survives cleanup and is preferred when relevant",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key":        map[string]interface{}{"type": "string", "description": "Key of the memory to promote"},
				"confidence": map[string]interface{}{"type": "string", "description": "low, medium or high"},
			},
			"required": []string{"key"},
		},
		Handler: tools.PromoteMemoryHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "get-promoted-memories",
		Description: "Lists the long term memories of a project",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"limit": map[string]interface{}{"type": "integer", "description": "Max results (default 20)"},
			},
		},
		Handler: tools.GetPromotedMemoriesHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "suggest-promotions",
		Description: "Analyses the stored memories and proposes the best candidates to promote to long term memory",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"limit": map[string]interface{}{"type": "integer", "description": "Max suggestions (default 5)"},
			},
		},
		Handler: tools.SuggestPromotionsHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "list-projects",
		Description: "Lists the known projects with their memory counters",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
		Handler: tools.ListProjectsHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "switch-context",
		Description: "Switches the focus to another project and returns its key memories",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"project": map[string]interface{}{"type": "string", "description": "Target project slug"},
				"path":    map[string]interface{}{"type": "string", "description": "Working directory used to infer the slug"},
			},
		},
		Handler: tools.SwitchContextHandler,
	})

	// ---- Vault: fast search and organisation ------------------------------

	s.tools.Register(&tools.Tool{
		Name:        "vault-search",
		Description: "Fast full text search over the shared vault (memory, decisions, handoffs and imported conversations) using a local BM25 index",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query":   map[string]interface{}{"type": "string", "description": "Text to search for"},
				"type":    map[string]interface{}{"type": "string", "description": "Filter by note type: memory, decision, handoff, conversation, preference"},
				"project": map[string]interface{}{"type": "string", "description": "Filter by project slug"},
				"tag":     map[string]interface{}{"type": "string", "description": "Filter by tag"},
				"client":  map[string]interface{}{"type": "string", "description": "Filter by origin client"},
				"since":   map[string]interface{}{"type": "string", "description": "Only notes updated after this date (YYYY-MM-DD)"},
				"limit":   map[string]interface{}{"type": "integer", "description": "Max results (default 20)"},
			},
			"required": []string{"query"},
		},
		Handler: tools.VaultSearchHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "vault-read",
		Description: "Reads one note of the vault with its metadata and backlinks",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{"type": "string", "description": "Relative path inside the vault"},
			},
			"required": []string{"path"},
		},
		Handler: tools.VaultReadHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "vault-write",
		Description: "Creates or updates a note of the vault with YAML frontmatter",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path":    map[string]interface{}{"type": "string", "description": "Relative path inside the vault"},
				"content": map[string]interface{}{"type": "string", "description": "Markdown body"},
				"title":   map[string]interface{}{"type": "string", "description": "Note title"},
				"type":    map[string]interface{}{"type": "string", "description": "Note type"},
				"project": map[string]interface{}{"type": "string", "description": "Project slug"},
				"client":  map[string]interface{}{"type": "string", "description": "Origin client"},
				"tags":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Tags"},
			},
			"required": []string{"path", "content"},
		},
		Handler: tools.VaultWriteHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "vault-list",
		Description: "Lists the notes of the vault with optional filters",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"folder":  map[string]interface{}{"type": "string", "description": "Folder filter"},
				"type":    map[string]interface{}{"type": "string", "description": "Type filter"},
				"project": map[string]interface{}{"type": "string", "description": "Project filter"},
				"tag":     map[string]interface{}{"type": "string", "description": "Tag filter"},
				"client":  map[string]interface{}{"type": "string", "description": "Client filter"},
				"limit":   map[string]interface{}{"type": "integer", "description": "Max results"},
				"offset":  map[string]interface{}{"type": "integer", "description": "Skip this many results"},
			},
		},
		Handler: tools.VaultListHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "vault-tags",
		Description: "Lists the tags used in the vault with their counters",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
		Handler: tools.VaultTagsHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "vault-backlinks",
		Description: "Returns the notes that link to a note and the links it contains",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{"type": "string", "description": "Relative path inside the vault"},
			},
			"required": []string{"path"},
		},
		Handler: tools.VaultBacklinksHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "vault-orphans",
		Description: "Returns the notes without incoming links",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
		Handler: tools.VaultOrphansHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "vault-stats",
		Description: "Statistics of the vault: notes, size, links, tags and breakdown by type, project and client",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
		Handler: tools.VaultStatsHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "vault-reindex",
		Description: "Rebuilds the vault search index from the notes on disk",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
		Handler: tools.VaultReindexHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "vault-sync",
		Description: "Reconciles the memory store with the vault: mirrors every memory as a note and refreshes the project indexes",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"project": map[string]interface{}{"type": "string", "description": "Restrict to one project slug"},
			},
		},
		Handler: tools.VaultSyncHandler,
	})

	// ---- Importers --------------------------------------------------------

	s.tools.Register(&tools.Tool{
		Name:        "import-claude-desktop",
		Description: "Imports the memory of Claude Desktop: local sessions, user preferences and the MCP server configuration",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path":   map[string]interface{}{"type": "string", "description": "Optional official Claude export file or folder to import as well"},
				"dryRun": map[string]interface{}{"type": "boolean", "description": "Count what would be imported without writing"},
			},
		},
		Handler: tools.ImportClaudeDesktopHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "import-minimax",
		Description: "Imports the sessions of MiniMax Code into the vault",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path":        map[string]interface{}{"type": "string", "description": "Override the sessions root"},
				"maxSessions": map[string]interface{}{"type": "integer", "description": "Maximum sessions to import"},
				"since":       map[string]interface{}{"type": "string", "description": "Only sessions newer than this date (YYYY-MM-DD)"},
				"dryRun":      map[string]interface{}{"type": "boolean", "description": "Count without writing"},
			},
		},
		Handler: tools.ImportMiniMaxHandler,
	})

	s.tools.Register(&tools.Tool{
		Name:        "import-all",
		Description: "Runs every local importer (Claude Code, Claude Desktop, MiniMax Code) into the vault",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"maxSessions": map[string]interface{}{"type": "integer", "description": "Maximum sessions per project"},
				"since":       map[string]interface{}{"type": "string", "description": "Only sessions newer than this date (YYYY-MM-DD)"},
				"dryRun":      map[string]interface{}{"type": "boolean", "description": "Count without writing"},
			},
		},
		Handler: tools.ImportAllHandler,
	})
}
