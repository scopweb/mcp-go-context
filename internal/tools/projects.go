package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/scopweb/mcp-go-context/internal/memory"
	"github.com/scopweb/mcp-go-context/internal/projects"
)

// ListProjectsHandler lists discovered projects from the persisted index.
func ListProjectsHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Refresh bool `json:"refresh"`
	}
	_ = json.Unmarshal(args, &params)

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}

	cfg := srv.GetConfig()
	roots := []string{}
	if cfg != nil {
		if c, ok := cfg.(interface{ GetProjectRoots() []string }); ok {
			roots = c.GetProjectRoots()
		}
		if len(roots) == 0 {
			roots = cfg.GetProjectPaths()
		}
	}

	// Index lives next to memory storage
	indexPath := filepath.Join(osExpandHome(".mcp-go-context"), "projects.json")
	if params.Refresh || true { // always ensure index exists
		_, _ = projects.Refresh(indexPath, roots)
	}
	idx, err := projects.Load(indexPath)
	if err != nil {
		return createErrorResponse(err.Error())
	}

	mem := srv.GetMemory()
	var memStats []memory.ProjectStat
	if mem != nil {
		if m, ok := mem.(interface{ ListProjects() []memory.ProjectStat }); ok {
			memStats = m.ListProjects()
		}
	}

	var b strings.Builder
	b.WriteString("# Known Projects\n\n")
	if len(idx.Projects) == 0 {
		b.WriteString("(none indexed yet — set context.projectRoots and call with refresh:true)\n")
	} else {
		for _, p := range idx.Projects {
			b.WriteString(fmt.Sprintf("- **%s** `%s`", p.Slug, p.Path))
			if p.HasGit {
				b.WriteString(" (git)")
			}
			b.WriteString("\n")
		}
	}

	if len(memStats) > 0 {
		b.WriteString("\n## Memory by project\n\n")
		for _, s := range memStats {
			active := ""
			if s.Active {
				active = " *(active)*"
			}
			b.WriteString(fmt.Sprintf("- %s: %d memories%s\n", s.Project, s.Count, active))
		}
	}

	return textResponse(b.String()), nil
}

// SwitchContextHandler sets the active project context and returns a short summary.
func SwitchContextHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Project string `json:"project"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid parameters: %w", err)
	}

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}

	mem := srv.GetMemory()
	if mem == nil {
		return createErrorResponse("Memory not available")
	}

	slug := params.Project
	if slug == "" && params.Path != "" {
		slug = memory.InferProject(params.Path)
	}
	if slug == "" {
		return createErrorResponse("provide project slug or path")
	}

	results, err := mem.SearchWithProject("", nil, slug)
	if err != nil {
		return createErrorResponse(err.Error())
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Switched context to project: %s\n\n", slug))
	if len(results) == 0 {
		b.WriteString("No memories stored for this project yet.\n")
	} else {
		b.WriteString("## Key memories\n\n")
		for i, m := range results {
			if i >= 8 {
				break
			}
			b.WriteString(fmt.Sprintf("- **%s**: %s\n", m.Key, truncate(m.Content, 200)))
		}
	}

	return textResponse(b.String()), nil
}

// ImportClaudeExportHandler stores plain text or JSON lines from a Claude Desktop memory export.
func ImportClaudeExportHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Text    string `json:"text"`
		Project string `json:"project"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid parameters: %w", err)
	}
	if strings.TrimSpace(params.Text) == "" {
		return createErrorResponse("text is required")
	}

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}
	mem := srv.GetMemory()
	if mem == nil {
		return createErrorResponse("Memory not available")
	}

	slug := params.Project
	if slug == "" {
		slug = mem.ActiveProject()
	}

	parts := strings.Split(params.Text, "\n\n")
	stored := 0
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || len(part) < 10 {
			continue
		}
		key := fmt.Sprintf("imported-desktop-%s-%d", slug, i+1)
		err := mem.StoreWithType(key, part, []string{"imported", "desktop", slug}, "import", "imported from Claude Desktop export", nil)
		if err == nil {
			stored++
		}
	}

	return textResponse(fmt.Sprintf("Imported %d memory fragments into project '%s'.", stored, slug)), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func osExpandHome(p string) string {
	if strings.HasPrefix(p, "~/") || p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
	}
	return p
}
