package tools

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/importers"
	"github.com/scopweb/mcp-go-context/internal/vault"
)

// importTargets resolves the vault and the memory store used by the importers.
func importTargets(server interface{}) (*vault.Vault, importers.MemorySink, error) {
	v, err := vaultOf(server)
	if err != nil {
		return nil, nil, err
	}
	srv, ok := server.(ServerInterface)
	if !ok {
		return nil, nil, fmt.Errorf("server interface error")
	}
	mem := srv.GetMemory()
	if mem == nil {
		return v, nil, nil
	}
	saver, ok := mem.(projectSaver)
	if !ok {
		return v, nil, nil
	}
	return v, saver, nil
}

// ImportClaudeCodeHandler imports the memory of Claude Code into the vault and
// into the shared memory store.
func ImportClaudeCodeHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Path        string `json:"path"`
		Project     string `json:"project"`
		MaxSessions int    `json:"maxSessions"`
		Since       string `json:"since"`
		DryRun      bool   `json:"dryRun"`
	}
	_ = json.Unmarshal(args, &params)

	v, mem, err := importTargets(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	opts := importers.Options{
		Root:        params.Path,
		Project:     params.Project,
		MaxSessions: params.MaxSessions,
		DryRun:      params.DryRun,
	}
	if params.Since != "" {
		if since, err := time.Parse("2006-01-02", params.Since); err == nil {
			opts.Since = since
		}
	}
	result, err := importers.ImportClaudeCode(v, mem, opts)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	if !opts.DryRun && v != nil {
		if err := v.WriteProjectIndexes(result.Projects); err != nil {
			return createErrorResponse(err.Error())
		}
	}
	return textResponse(formatImportResult(result)), nil
}

// ImportClaudeDesktopHandler imports the memory of Claude Desktop into the vault.
func ImportClaudeDesktopHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Path   string `json:"path"`
		DryRun bool   `json:"dryRun"`
	}
	_ = json.Unmarshal(args, &params)

	v, mem, err := importTargets(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	result, err := importers.ImportClaudeDesktop(v, mem, importers.Options{
		Root:   params.Path,
		DryRun: params.DryRun,
	})
	if err != nil {
		return createErrorResponse(err.Error())
	}
	if !params.DryRun && v != nil {
		if err := v.WriteProjectIndexes(result.Projects); err != nil {
			return createErrorResponse(err.Error())
		}
	}
	return textResponse(formatImportResult(result)), nil
}

// ImportMiniMaxHandler imports the sessions of MiniMax Code into the vault.
func ImportMiniMaxHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Path        string `json:"path"`
		MaxSessions int    `json:"maxSessions"`
		Since       string `json:"since"`
		DryRun      bool   `json:"dryRun"`
	}
	_ = json.Unmarshal(args, &params)

	v, mem, err := importTargets(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	opts := importers.Options{
		Root:        params.Path,
		MaxSessions: params.MaxSessions,
		DryRun:      params.DryRun,
	}
	if params.Since != "" {
		if since, err := time.Parse("2006-01-02", params.Since); err == nil {
			opts.Since = since
		}
	}
	result, err := importers.ImportMiniMax(v, mem, opts)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	if !opts.DryRun && v != nil {
		if err := v.WriteProjectIndexes(result.Projects); err != nil {
			return createErrorResponse(err.Error())
		}
	}
	return textResponse(formatImportResult(result)), nil
}

// ImportAllHandler runs every local importer.
func ImportAllHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		MaxSessions int    `json:"maxSessions"`
		Since       string `json:"since"`
		DryRun      bool   `json:"dryRun"`
	}
	_ = json.Unmarshal(args, &params)

	v, mem, err := importTargets(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	opts := importers.Options{
		MaxSessions: params.MaxSessions,
		DryRun:      params.DryRun,
	}
	if params.Since != "" {
		if since, err := time.Parse("2006-01-02", params.Since); err == nil {
			opts.Since = since
		}
	}

	var b strings.Builder
	b.WriteString("# Import\n\n")
	runners := []struct {
		title string
		fn    func() (*importers.Result, error)
	}{
		{"Claude Code", func() (*importers.Result, error) {
			return importers.ImportClaudeCode(v, mem, opts)
		}},
		{"Claude Desktop", func() (*importers.Result, error) {
			return importers.ImportClaudeDesktop(v, mem, importers.Options{DryRun: opts.DryRun})
		}},
		{"MiniMax Code", func() (*importers.Result, error) {
			return importers.ImportMiniMax(v, mem, opts)
		}},
	}
	total := 0
	projects := map[string]bool{}
	for _, runner := range runners {
		result, err := runner.fn()
		if err != nil {
			b.WriteString("## " + runner.title + "\n\n- Error: " + err.Error() + "\n\n")
			continue
		}
		b.WriteString("## " + runner.title + "\n\n")
		b.WriteString(fmt.Sprintf("- Conversaciones: %d\n", result.Stats.Conversations))
		b.WriteString(fmt.Sprintf("- Memorias: %d\n", result.Stats.Memories))
		b.WriteString(fmt.Sprintf("- Preferencias: %d\n", result.Stats.Preferences))
		b.WriteString(fmt.Sprintf("- Proyectos: %d\n", result.Stats.Projects))
		b.WriteString(fmt.Sprintf("- Omitidos: %d\n", result.Stats.Skipped))
		b.WriteString(fmt.Sprintf("- Duración: %s\n\n", result.Duration.Round(time.Millisecond)))
		total += result.Stats.Notes
		for _, project := range result.Projects {
			projects[project] = true
		}
	}
	if !opts.DryRun && v != nil {
		// The index of every project is refreshed, not only the ones of the
		// import: the imported conversations stop being orphans and the
		// indexes stay consistent with the notes on the disk.
		names := make([]string, 0, len(projects))
		for project := range projects {
			names = append(names, project)
		}
		if stats, statsErr := v.Stats(); statsErr == nil {
			for project := range stats.ByProject {
				names = append(names, project)
			}
		}
		names = dedupeStrings(names)
		sort.Strings(names)
		if err := v.WriteProjectIndexes(names); err != nil {
			return createErrorResponse(err.Error())
		}
		if err := v.WriteHome(); err == nil {
			b.WriteString("Bóveda actualizada (índices de proyecto e Inicio.md regenerados).\n")
		}
	}
	b.WriteString(fmt.Sprintf("\nTotal de notas: %d.\n", total))
	return textResponse(b.String()), nil
}

func formatImportResult(result *importers.Result) string {
	var b strings.Builder
	b.WriteString("# Import: " + result.Client + "\n\n")
	b.WriteString(fmt.Sprintf("- Conversaciones: %d\n", result.Stats.Conversations))
	b.WriteString(fmt.Sprintf("- Notas: %d\n", result.Stats.Notes))
	b.WriteString(fmt.Sprintf("- Memorias: %d\n", result.Stats.Memories))
	b.WriteString(fmt.Sprintf("- Preferencias: %d\n", result.Stats.Preferences))
	b.WriteString(fmt.Sprintf("- Proyectos: %d\n", result.Stats.Projects))
	b.WriteString(fmt.Sprintf("- Omitidos: %d\n", result.Stats.Skipped))
	b.WriteString(fmt.Sprintf("- Duración: %s\n", result.Duration.Round(time.Millisecond)))
	if len(result.Projects) > 0 {
		b.WriteString("\n## Proyectos\n\n")
		for _, project := range result.Projects {
			b.WriteString("- " + project + "\n")
		}
	}
	if len(result.Stats.Errors) > 0 {
		b.WriteString("\n## Errores\n\n")
		for _, message := range result.Stats.Errors {
			b.WriteString("- " + message + "\n")
		}
	}
	return b.String()
}
