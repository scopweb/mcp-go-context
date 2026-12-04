package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ObsidianDeleteHandler permanently deletes a note from the configured Obsidian vault.
func ObsidianDeleteHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &params); err != nil || strings.TrimSpace(params.Path) == "" {
		return createErrorResponse("path required")
	}

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}
	vault := getVaultPath(srv)
	if vault == "" {
		return createErrorResponse("obsidian.vaultPath not configured")
	}

	full, err := safeVaultPath(vault, params.Path)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	if err := os.Remove(full); err != nil {
		if os.IsNotExist(err) {
			return createErrorResponse("note not found: " + params.Path)
		}
		return createErrorResponse(err.Error())
	}
	return textResponse("Deleted note " + params.Path), nil
}

// DeleteSummaryHandler deletes a Markdown file under the summaries directory
// (e.g. SUMMARY.md or DECISIONS.md for a project).
func DeleteSummaryHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Project      string `json:"project"`
		File         string `json:"file"`         // e.g. "SUMMARY.md" or "DECISIONS.md"
		SummariesDir string `json:"summariesDir"` // optional override
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid parameters: %w", err)
	}
	if params.Project == "" {
		return createErrorResponse("project required")
	}
	if params.File == "" {
		params.File = "SUMMARY.md"
	}

	home, _ := os.UserHomeDir()
	dir := params.SummariesDir
	if dir == "" {
		dir = filepath.Join(home, ".mcp-go-context", "summaries")
	}

	// Prevent path escape
	cleanProject := filepath.Base(params.Project)
	cleanFile := filepath.Base(params.File)
	if cleanProject == "" || cleanFile == "" || strings.Contains(cleanProject, "..") || strings.Contains(cleanFile, "..") {
		return createErrorResponse("invalid project or file name")
	}

	full := filepath.Join(dir, cleanProject, cleanFile)
	if err := os.Remove(full); err != nil {
		if os.IsNotExist(err) {
			return createErrorResponse("file not found: " + full)
		}
		return createErrorResponse(err.Error())
	}
	return textResponse("Deleted " + full), nil
}
