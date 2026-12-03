package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/memory"
)

// WriteDecisionHandler stores a decision in MCP memory and appends it to the
// project's human-readable Markdown summary (DECISIONS.md).
func WriteDecisionHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Key          string   `json:"key"`
		Content      string   `json:"content"`
		DecisionType string   `json:"decisionType"`
		Reason       string   `json:"reason"`
		Alternatives []string `json:"alternatives"`
		Tags         []string `json:"tags"`
		Path         string   `json:"path"`
		Project      string   `json:"project"`
		SummariesDir string   `json:"summariesDir"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid parameters: %w", err)
	}
	if params.Key == "" || params.Content == "" {
		return createErrorResponse("key and content are required")
	}
	if params.DecisionType == "" {
		params.DecisionType = "technical"
	}
	if len(params.Tags) == 0 {
		params.Tags = []string{"decision", params.DecisionType}
	}

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}
	mem := srv.GetMemory()
	if mem == nil {
		return createErrorResponse("Memory not available")
	}

	// Resolve project slug
	slug := params.Project
	if slug == "" && params.Path != "" {
		slug = memory.InferProject(params.Path)
	}
	if slug == "" {
		slug = mem.ActiveProject()
	}
	if slug == "" {
		slug = "default"
	}

	// Store in MCP memory (same path as save-decision)
	err := storeMemory(server, mem, params.Path, params.Project, params.Key, params.Content, params.Tags, params.DecisionType, params.Reason, params.Alternatives)
	if err != nil {
		return createErrorResponse(fmt.Sprintf("failed to store decision: %v", err))
	}

	// Append to Markdown
	home, _ := os.UserHomeDir()
	summariesDir := params.SummariesDir
	if summariesDir == "" {
		summariesDir = filepath.Join(home, ".mcp-go-context", "summaries")
	}
	projDir := filepath.Join(summariesDir, slug)
	_ = os.MkdirAll(projDir, 0755)
	decisionsPath := filepath.Join(projDir, "DECISIONS.md")

	var entry strings.Builder
	entry.WriteString(fmt.Sprintf("\n## %s — %s\n\n", params.Key, time.Now().Format("2006-01-02 15:04")))
	entry.WriteString(fmt.Sprintf("**Type:** %s\n\n", params.DecisionType))
	entry.WriteString(params.Content)
	entry.WriteString("\n")
	if params.Reason != "" {
		entry.WriteString(fmt.Sprintf("\n**Reason:** %s\n", params.Reason))
	}
	if len(params.Alternatives) > 0 {
		entry.WriteString("\n**Alternatives considered:**\n")
		for _, a := range params.Alternatives {
			entry.WriteString("- " + a + "\n")
		}
	}
	entry.WriteString("\n---\n")

	f, err := os.OpenFile(decisionsPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return textResponse(fmt.Sprintf("Decision stored in memory, but failed to write Markdown: %v", err)), nil
	}
	defer f.Close()

	// Write header if file is new
	info, _ := f.Stat()
	if info.Size() == 0 {
		_, _ = f.WriteString(fmt.Sprintf("# Decisions — %s\n\n", slug))
	}
	if _, err := f.WriteString(entry.String()); err != nil {
		return textResponse(fmt.Sprintf("Decision stored in memory, Markdown write failed: %v", err)), nil
	}

	return textResponse(fmt.Sprintf("Decision '%s' stored in memory and appended to %s", params.Key, decisionsPath)), nil
}
