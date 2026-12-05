package tools

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/memory"
	"github.com/scopweb/mcp-go-context/internal/vault"
)

// vaultServer exposes the shared vault to the tools.
type vaultServer interface {
	GetVault() *vault.Vault
}

func vaultOf(server interface{}) (*vault.Vault, error) {
	src, ok := server.(vaultServer)
	if !ok || src.GetVault() == nil {
		return nil, fmt.Errorf("vault is not available")
	}
	return src.GetVault(), nil
}

func vaultSearchLimit(server interface{}) int {
	src, ok := server.(interface{ GetConfig() ConfigInterface })
	if !ok {
		return 20
	}
	if cfg, ok := src.GetConfig().(interface{ GetVaultSearchLimit() int }); ok {
		return cfg.GetVaultSearchLimit()
	}
	return 20
}

// VaultSearchHandler searches the vault with the local BM25 index.
func VaultSearchHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Query   string `json:"query"`
		Type    string `json:"type"`
		Project string `json:"project"`
		Tag     string `json:"tag"`
		Client  string `json:"client"`
		Since   string `json:"since"`
		Limit   int    `json:"limit"`
	}
	_ = json.Unmarshal(args, &params)
	if strings.TrimSpace(params.Query) == "" {
		return createErrorResponse("query is required")
	}
	v, err := vaultOf(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	limit := params.Limit
	if limit <= 0 {
		limit = vaultSearchLimit(server)
	}
	filter := vault.Filter{
		Type:    params.Type,
		Project: params.Project,
		Tag:     params.Tag,
		Client:  params.Client,
	}
	if params.Since != "" {
		if since, err := time.Parse("2006-01-02", params.Since); err == nil {
			filter.Since = since
		}
	}
	hits, err := v.Search(params.Query, filter, limit)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	if len(hits) == 0 {
		text := fmt.Sprintf("# Vault search: \"%s\"\n\nNo results.\n", params.Query)
		return successResult("No results", text, map[string]interface{}{"hits": []map[string]interface{}{}}), nil
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Vault search: \"%s\" (%d)\n\n", params.Query, len(hits)))
	for _, hit := range hits {
		note := hit.Note
		b.WriteString(fmt.Sprintf("## %s\n", note.Title))
		b.WriteString(fmt.Sprintf("- Path: `%s`\n", note.Path))
		meta := []string{}
		if note.Meta.Type != "" {
			meta = append(meta, "type: "+note.Meta.Type)
		}
		if note.Meta.Project != "" {
			meta = append(meta, "project: "+note.Meta.Project)
		}
		if note.Meta.Client != "" {
			meta = append(meta, "client: "+note.Meta.Client)
		}
		if len(note.Meta.Tags) > 0 {
			meta = append(meta, "tags: "+strings.Join(note.Meta.Tags, ", "))
		}
		meta = append(meta, fmt.Sprintf("score: %.2f", hit.Score))
		b.WriteString("- " + strings.Join(meta, " | ") + "\n")
		if hit.Snippet != "" {
			b.WriteString("\n> " + strings.ReplaceAll(hit.Snippet, "\n", " ") + "\n")
		}
		b.WriteString("\n")
	}
	return successResult(
		fmt.Sprintf("%d notes", len(hits)),
		b.String(),
		map[string]interface{}{"hits": vaultSearchHits(hits)},
	), nil
}

// VaultReadHandler returns one note of the vault.
func VaultReadHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &params); err != nil || strings.TrimSpace(params.Path) == "" {
		return createErrorResponse("path is required")
	}
	v, err := vaultOf(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	note, err := v.Read(params.Path)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	backlinks, _ := v.Backlinks(note.Path)
	var b strings.Builder
	b.WriteString("# " + note.Title + "\n\n")
	b.WriteString("- Path: `" + note.Path + "`\n")
	if note.Meta.Type != "" {
		b.WriteString("- Type: " + note.Meta.Type + "\n")
	}
	if note.Meta.Project != "" {
		b.WriteString("- Project: " + note.Meta.Project + "\n")
	}
	if note.Meta.Client != "" {
		b.WriteString("- Client: " + note.Meta.Client + "\n")
	}
	if len(note.Meta.Tags) > 0 {
		b.WriteString("- Tags: " + strings.Join(note.Meta.Tags, ", ") + "\n")
	}
	if !note.Meta.Updated.IsZero() {
		b.WriteString("- Updated: " + note.Meta.Updated.Format(time.RFC3339) + "\n")
	}
	if len(backlinks) > 0 {
		b.WriteString("- Backlinks: " + strings.Join(backlinks, ", ") + "\n")
	}
	b.WriteString("\n")
	b.WriteString(note.Body)
	return successResult(note.Title, b.String(), vaultReadData(note, backlinks)), nil
}

// VaultWriteHandler creates or updates a note of the vault.
func VaultWriteHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Path    string   `json:"path"`
		Content string   `json:"content"`
		Title   string   `json:"title"`
		Type    string   `json:"type"`
		Project string   `json:"project"`
		Client  string   `json:"client"`
		Tags    []string `json:"tags"`
	}
	if err := json.Unmarshal(args, &params); err != nil || strings.TrimSpace(params.Path) == "" {
		return createErrorResponse("path is required")
	}
	v, err := vaultOf(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	meta := vault.Meta{
		Title:   params.Title,
		Type:    params.Type,
		Project: params.Project,
		Client:  params.Client,
		Tags:    params.Tags,
	}
	if meta.Type == "" {
		meta.Type = vault.TypeNote
	}
	if meta.Title == "" {
		base := params.Path
		if idx := strings.LastIndexAny(base, "/\\"); idx >= 0 {
			base = base[idx+1:]
		}
		meta.Title = strings.TrimSuffix(base, ".md")
	}
	note := &vault.Note{Meta: meta, Body: params.Content}
	if err := v.Write(params.Path, note); err != nil {
		return createErrorResponse(err.Error())
	}
	return textResponse("Note written: " + params.Path), nil
}

// VaultListHandler lists the notes of the vault.
func VaultListHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Folder  string `json:"folder"`
		Type    string `json:"type"`
		Project string `json:"project"`
		Tag     string `json:"tag"`
		Client  string `json:"client"`
		Limit   int    `json:"limit"`
		Offset  int    `json:"offset"`
	}
	_ = json.Unmarshal(args, &params)
	v, err := vaultOf(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	limit := params.Limit
	if limit <= 0 {
		limit = vaultSearchLimit(server)
	}
	filter := vault.Filter{
		Folder:  params.Folder,
		Type:    params.Type,
		Project: params.Project,
		Tag:     params.Tag,
		Client:  params.Client,
	}
	all, err := v.List(filter)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	filter.Limit = limit
	filter.Offset = params.Offset
	notes, err := v.List(filter)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Vault notes (%d)\n\n", len(notes)))
	for _, note := range notes {
		b.WriteString("- `" + note.Path + "`")
		if note.Meta.Type != "" {
			b.WriteString(" [" + note.Meta.Type + "]")
		}
		if note.Meta.Project != "" {
			b.WriteString(" (" + note.Meta.Project + ")")
		}
		b.WriteString(" — " + note.Title + "\n")
	}
	return successResult(
		fmt.Sprintf("%d notes", len(all)),
		b.String(),
		vaultListData(notes, len(all), params.Offset),
	), nil
}

// VaultTagsHandler lists the tags of the vault with their counters.
func VaultTagsHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	v, err := vaultOf(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	counts := v.TagCounts()
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Vault tags (%d)\n\n", len(keys)))
	for _, key := range keys {
		b.WriteString(fmt.Sprintf("- %s (%d)\n", key, counts[key]))
	}
	return textResponse(b.String()), nil
}

// VaultBacklinksHandler returns the notes linking to a note.
func VaultBacklinksHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &params); err != nil || strings.TrimSpace(params.Path) == "" {
		return createErrorResponse("path is required")
	}
	v, err := vaultOf(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	backlinks, err := v.Backlinks(params.Path)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	outgoing, _ := v.Outgoing(params.Path)
	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Backlinks of %s (%d)\n\n", params.Path, len(backlinks)))
	for _, link := range backlinks {
		b.WriteString("- `" + link + "`\n")
	}
	b.WriteString(fmt.Sprintf("\n## Outgoing links (%d)\n\n", len(outgoing)))
	for _, link := range outgoing {
		b.WriteString("- " + link + "\n")
	}
	return textResponse(b.String()), nil
}

// VaultOrphansHandler returns the notes without incoming links.
func VaultOrphansHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	v, err := vaultOf(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	orphans := v.Orphans()
	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Orphan notes (%d)\n\n", len(orphans)))
	for _, orphan := range orphans {
		b.WriteString("- `" + orphan + "`\n")
	}
	return textResponse(b.String()), nil
}

// VaultStatsHandler returns the statistics of the vault.
func VaultStatsHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	v, err := vaultOf(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	stats, err := v.Stats()
	if err != nil {
		return createErrorResponse(err.Error())
	}
	var b strings.Builder
	b.WriteString("# Vault statistics\n\n")
	b.WriteString("- Root: `" + v.Root() + "`\n")
	b.WriteString("- Notes: " + fmt.Sprint(stats.Notes) + "\n")
	b.WriteString("- Size: " + formatBytes(stats.Bytes) + "\n")
	b.WriteString("- Links: " + fmt.Sprint(stats.Links) + "\n")
	b.WriteString("- Tags: " + fmt.Sprint(stats.Tags) + "\n")
	b.WriteString("- Index age: " + stats.IndexAge + "\n\n")
	b.WriteString("## By type\n\n")
	for _, key := range sortedMapKeys(stats.ByType) {
		b.WriteString("- " + key + ": " + fmt.Sprint(stats.ByType[key]) + "\n")
	}
	b.WriteString("\n## By project\n\n")
	for _, key := range sortedMapKeys(stats.ByProject) {
		b.WriteString("- " + key + ": " + fmt.Sprint(stats.ByProject[key]) + "\n")
	}
	b.WriteString("\n## By client\n\n")
	for _, key := range sortedMapKeys(stats.ByClient) {
		b.WriteString("- " + key + ": " + fmt.Sprint(stats.ByClient[key]) + "\n")
	}
	return successResult(
		fmt.Sprintf("%d notes", stats.Notes),
		b.String(),
		vaultStatsData(stats, len(v.Orphans())),
	), nil
}

// VaultReindexHandler rebuilds the search index from the notes on disk.
func VaultReindexHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	v, err := vaultOf(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	if err := v.Reindex(); err != nil {
		return createErrorResponse(err.Error())
	}
	stats, err := v.Stats()
	if err != nil {
		return createErrorResponse(err.Error())
	}
	return textResponse(fmt.Sprintf("Index rebuilt: %d notes, %s.", stats.Notes, formatBytes(stats.Bytes))), nil
}

// VaultSyncHandler reconciles the memory store with the vault and refreshes
// the generated index notes.
func VaultSyncHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Project string `json:"project"`
	}
	_ = json.Unmarshal(args, &params)
	v, err := vaultOf(server)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("server interface error")
	}

	mirrored := 0
	projects := map[string]bool{}
	if mem := srv.GetMemory(); mem != nil {
		memSvc := mem
		memories, err := mem.ListMemories(0, "")
		if err != nil {
			return createErrorResponse(err.Error())
		}
		// The mirroring runs in batch mode: the search index is written once
		// at the end instead of once per memory. Without it the sync of a
		// vault with a few hundred notes rebuilds the whole index hundreds of
		// times and the client gives up waiting.
		if err := v.Batch(func() error {
			for _, mem := range memories {
				if mem.Status == "superseded" {
					continue
				}
				project := mem.Project
				if project == "" {
					project = "unassigned"
				}
				if params.Project != "" && !strings.EqualFold(project, params.Project) {
					continue
				}
				if err := v.MirrorMemory(memory.MirrorRecord{
					Key:          mem.Key,
					Content:      mem.Content,
					Project:      project,
					DecisionType: mem.DecisionType,
					Reason:       mem.Reason,
					Alternatives: mem.Alternatives,
					Tags:         mem.Tags,
					Related:      mem.Related,
					RelatedNotes: relatedNotesOf(memSvc, mem.Project, mem.Related),
					Promoted:     mem.Promoted,
					Timestamp:    mem.Timestamp,
				}); err != nil {
					return err
				}
				mirrored++
				projects[project] = true
			}
			return nil
		}); err != nil {
			return createErrorResponse(err.Error())
		}
	}

	names := make([]string, 0, len(projects))
	for project := range projects {
		names = append(names, project)
	}
	// The index of every project of the vault is refreshed, not only the ones
	// with memories: the imported conversations need it to stop being orphans.
	if params.Project == "" {
		if stats, statsErr := v.Stats(); statsErr == nil {
			for project := range stats.ByProject {
				names = append(names, project)
			}
		}
	}
	names = dedupeStrings(names)
	sort.Strings(names)
	if err := v.WriteProjectIndexes(names); err != nil {
		return createErrorResponse(err.Error())
	}
	if err := v.WriteHome(); err != nil {
		return createErrorResponse(err.Error())
	}
	return textResponse(fmt.Sprintf("Vault synchronised: %d memories mirrored, %d project indexes refreshed.", mirrored, len(names))), nil
}

// dedupeStrings removes the repeated values of a list.
func dedupeStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// relatedNotesOf resolves the keys of the related memories into the notes
// that hold them, so the mirrored links point to the real path. Only the
// relations of the same project are kept.
func relatedNotesOf(mem MemoryInterface, project string, keys []string) []memory.RelatedNote {
	if mem == nil || len(keys) == 0 {
		return nil
	}
	out := make([]memory.RelatedNote, 0, len(keys))
	for _, key := range keys {
		target, err := mem.Get(key)
		if err != nil || target == nil {
			continue
		}
		if target.Project != project {
			continue
		}
		out = append(out, memory.RelatedNote{
			Key:      target.Key,
			Project:  target.Project,
			Decision: target.DecisionType != "",
		})
	}
	return out
}

func sortedMapKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
