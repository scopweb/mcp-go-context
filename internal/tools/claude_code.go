package tools

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/memory"
)

// ImportClaudeCodeHandler scans ~/.claude/projects/ and imports memories/summaries
// into MCP memory + writes human-readable Markdown per project.
func ImportClaudeCodeHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Path         string `json:"path"`          // optional override for ~/.claude/projects
		SummariesDir string `json:"summariesDir"`  // where to write Markdown (default ~/.mcp-go-context/summaries)
		MaxSessions  int    `json:"maxSessions"`   // per project (default 5)
		Project      string `json:"project"`       // optional: only this slug/path
	}
	_ = json.Unmarshal(args, &params)
	if params.MaxSessions <= 0 {
		params.MaxSessions = 5
	}

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}
	mem := srv.GetMemory()
	if mem == nil {
		return createErrorResponse("Memory not available")
	}

	home, _ := os.UserHomeDir()
	projectsRoot := params.Path
	if projectsRoot == "" {
		projectsRoot = filepath.Join(home, ".claude", "projects")
	}
	summariesDir := params.SummariesDir
	if summariesDir == "" {
		summariesDir = filepath.Join(home, ".mcp-go-context", "summaries")
	}

	entries, err := os.ReadDir(projectsRoot)
	if err != nil {
		return createErrorResponse(fmt.Sprintf("cannot read %s: %v", projectsRoot, err))
	}

	var totalMemories, projectsDone int
	var report strings.Builder
	report.WriteString("# Claude Code import\n\n")

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		projDir := filepath.Join(projectsRoot, e.Name())
		slug := decodeClaudeProjectSlug(e.Name())
		if params.Project != "" && !strings.EqualFold(slug, params.Project) && !strings.Contains(strings.ToLower(e.Name()), strings.ToLower(params.Project)) {
			continue
		}

		n, summaryPath, err := importClaudeProject(mem, projDir, slug, summariesDir, params.MaxSessions)
		if err != nil {
			report.WriteString(fmt.Sprintf("- **%s**: error %v\n", slug, err))
			continue
		}
		if n > 0 {
			totalMemories += n
			projectsDone++
			report.WriteString(fmt.Sprintf("- **%s**: %d items → `%s`\n", slug, n, summaryPath))
		}
	}

	report.WriteString(fmt.Sprintf("\nImported %d memories across %d projects.\n", totalMemories, projectsDone))
	return textResponse(report.String()), nil
}

func importClaudeProject(mem MemoryInterface, projDir, slug, summariesDir string, maxSessions int) (int, string, error) {
	var collected []string

	// 1. Prefer Claude's own auto-memory folder
	memDir := filepath.Join(projDir, "memory")
	if st, err := os.Stat(memDir); err == nil && st.IsDir() {
		_ = filepath.Walk(memDir, func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(info.Name()), ".md") {
				data, err := os.ReadFile(p)
				if err == nil && len(data) > 10 {
					rel, _ := filepath.Rel(memDir, p)
					collected = append(collected, fmt.Sprintf("## memory/%s\n\n%s", rel, string(data)))
				}
			}
			return nil
		})
	}

	// 2. Recent session transcripts — extract useful snippets
	sessionFiles, _ := filepath.Glob(filepath.Join(projDir, "*.jsonl"))
	if len(sessionFiles) > maxSessions {
		// keep the newest ones (by name/mtime is approximate; we just take the last N after sort)
		sessionFiles = sessionFiles[len(sessionFiles)-maxSessions:]
	}
	for _, sf := range sessionFiles {
		snips := extractFromJSONL(sf)
		collected = append(collected, snips...)
	}

	if len(collected) == 0 {
		return 0, "", nil
	}

	// Store in MCP memory
	stored := 0
	for i, c := range collected {
		key := fmt.Sprintf("claude-code-%s-%d", slug, i+1)
		tags := []string{"claude-code", "imported", slug}
		if err := mem.StoreWithType(key, c, tags, "import", "imported from Claude Code", nil); err == nil {
			stored++
		}
	}

	// Write human-readable Markdown
	projSummaryDir := filepath.Join(summariesDir, slug)
	_ = os.MkdirAll(projSummaryDir, 0755)
	summaryPath := filepath.Join(projSummaryDir, "SUMMARY.md")
	var md strings.Builder
	md.WriteString(fmt.Sprintf("# Claude Code summary — %s\n\n", slug))
	md.WriteString(fmt.Sprintf("Generated: %s\n\n", time.Now().Format(time.RFC3339)))
	md.WriteString(fmt.Sprintf("Source: `%s`\n\n", projDir))
	for _, c := range collected {
		md.WriteString(c)
		md.WriteString("\n\n---\n\n")
	}
	_ = os.WriteFile(summaryPath, []byte(md.String()), 0644)

	return stored, summaryPath, nil
}

func extractFromJSONL(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []string
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var lastAssistant string
	for scanner.Scan() {
		line := scanner.Bytes()
		var obj map[string]interface{}
		if err := json.Unmarshal(line, &obj); err != nil {
			continue
		}
		typ, _ := obj["type"].(string)
		if typ == "assistant" {
			if msg, ok := obj["message"].(map[string]interface{}); ok {
				if content, ok := msg["content"].(string); ok && len(content) > 40 {
					lastAssistant = content
				} else if parts, ok := msg["content"].([]interface{}); ok {
					var sb strings.Builder
					for _, p := range parts {
						if m, ok := p.(map[string]interface{}); ok {
							if t, _ := m["text"].(string); t != "" {
								sb.WriteString(t)
								sb.WriteString("\n")
							}
						}
					}
					if sb.Len() > 40 {
						lastAssistant = sb.String()
					}
				}
			}
		}
	}
	if lastAssistant != "" {
		// keep a reasonable length
		if len(lastAssistant) > 2500 {
			lastAssistant = lastAssistant[:2500] + "\n\n…"
		}
		out = append(out, fmt.Sprintf("### Session snippet (%s)\n\n%s", filepath.Base(path), lastAssistant))
	}
	return out
}

func decodeClaudeProjectSlug(encoded string) string {
	// Claude replaces non-alnum with '-'
	s := strings.TrimPrefix(encoded, "-")
	s = strings.ReplaceAll(s, "-", "/")
	if strings.Contains(s, "/") {
		return memory.InferProject("/" + s)
	}
	return strings.ToLower(encoded)
}
