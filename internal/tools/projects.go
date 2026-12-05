package tools

import (
	"encoding/json"
	"fmt"
	"io/fs"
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

	indexPath := filepath.Join(osExpandHome(".mcp-go-context"), "projects.json")
	if params.Refresh {
		if _, err := projects.Refresh(indexPath, roots); err != nil {
			return createErrorResponse(err.Error())
		}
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
		b.WriteString("(none indexed yet — set context.projectRoots)\n")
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

	return successResult(
		fmt.Sprintf("%d projects", len(idx.Projects)),
		b.String(),
		projectListData(idx.Projects),
	), nil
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

// ImportClaudeExportHandler imports from text, a JSON file, or a directory of Claude Desktop projects.
func ImportClaudeExportHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Text    string `json:"text"`
		Path    string `json:"path"` // file or directory
		Project string `json:"project"`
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

	if params.Path != "" {
		return importFromPath(mem, params.Path, params.Project)
	}

	if strings.TrimSpace(params.Text) == "" {
		return createErrorResponse("provide text or path")
	}

	slug := params.Project
	if slug == "" {
		slug = mem.ActiveProject()
	}
	stored := storeTextFragments(mem, slug, params.Text)
	return textResponse(fmt.Sprintf("Imported %d fragments into '%s'.", stored, slug)), nil
}

func importFromPath(mem MemoryInterface, path, defaultProject string) (interface{}, error) {
	info, err := os.Stat(path)
	if err != nil {
		return createErrorResponse(err.Error())
	}

	var total int
	var projects []string

	if !info.IsDir() {
		data, err := os.ReadFile(path)
		if err != nil {
			return createErrorResponse(err.Error())
		}
		slug := defaultProject
		if slug == "" {
			slug = mem.ActiveProject()
		}
		total += storeTextFragments(mem, slug, string(data))
		projects = append(projects, slug)
		return textResponse(fmt.Sprintf("Imported %d fragments into '%s'.", total, slug)), nil
	}

	// Detect Claude Desktop memory export structure
	entries, err := os.ReadDir(path)
	if err != nil {
		return createErrorResponse(err.Error())
	}

	hasProjectsDir := false
	globalDirs := map[string]bool{"areas": true, "people": true, "topics": true}
	for _, e := range entries {
		if e.IsDir() && strings.EqualFold(e.Name(), "projects") {
			hasProjectsDir = true
		}
	}

	if hasProjectsDir {
		// Standard Claude Desktop export
		projectsDir := filepath.Join(path, "projects")
		_ = filepath.WalkDir(projectsDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() || p == projectsDir {
				return nil
			}
			if strings.Count(p, string(filepath.Separator))-strings.Count(projectsDir, string(filepath.Separator)) > 1 {
				return filepath.SkipDir
			}
			slug := strings.ToLower(strings.ReplaceAll(filepath.Base(p), " ", "-"))
			if slug == "" {
				slug = memory.InferProject(p)
			}
			n := importDirFiles(mem, p, slug)
			if n > 0 {
				total += n
				projects = append(projects, slug)
			}
			return filepath.SkipDir
		})

		// Global categories -> project "global"
		for name := range globalDirs {
			dir := filepath.Join(path, name)
			if st, err := os.Stat(dir); err == nil && st.IsDir() {
				n := importDirFiles(mem, dir, "global")
				total += n
			}
		}

		// Top-level .md files (preferences.md, profile.md, etc.)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if strings.HasSuffix(strings.ToLower(e.Name()), ".md") || strings.HasSuffix(strings.ToLower(e.Name()), ".txt") {
				data, err := os.ReadFile(filepath.Join(path, e.Name()))
				if err == nil {
					total += storeTextFragments(mem, "global", string(data))
				}
			}
		}
		if total > 0 {
			projects = append(projects, "global")
		}
	} else {
		// Fallback: treat each subdir as a project
		err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() || p == path {
				return nil
			}
			if strings.Count(p, string(filepath.Separator))-strings.Count(path, string(filepath.Separator)) > 1 {
				return filepath.SkipDir
			}
			slug := memory.InferProject(p)
			if slug == "" || slug == "default" {
				slug = strings.ToLower(filepath.Base(p))
			}
			n := importDirFiles(mem, p, slug)
			if n > 0 {
				total += n
				projects = append(projects, slug)
			}
			return filepath.SkipDir
		})
		if err != nil {
			return createErrorResponse(err.Error())
		}
	}

	return textResponse(fmt.Sprintf("Imported %d fragments across %d projects: %v", total, len(projects), projects)), nil
}

func importDirFiles(mem MemoryInterface, dir, slug string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := strings.ToLower(e.Name())
		if !strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".md") && !strings.HasSuffix(name, ".txt") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		n += storeTextFragments(mem, slug, string(data))
	}
	return n
}

func storeTextFragments(mem MemoryInterface, slug, text string) int {
	parts := strings.Split(text, "\n\n")
	stored := 0
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || len(part) < 8 {
			continue
		}
		key := fmt.Sprintf("imported-desktop-%s-%d", slug, i+1)
		err := mem.StoreWithType(key, part, []string{"imported", "desktop", slug}, "import", "imported from Claude Desktop", nil)
		if err == nil {
			stored++
		}
	}
	return stored
}

func osExpandHome(p string) string {
	if strings.HasPrefix(p, "~/") || p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
	}
	return p
}
