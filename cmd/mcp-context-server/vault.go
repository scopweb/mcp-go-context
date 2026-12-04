package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/config"
	"github.com/scopweb/mcp-go-context/internal/continuity"
	"github.com/scopweb/mcp-go-context/internal/importers"
	"github.com/scopweb/mcp-go-context/internal/memory"
	"github.com/scopweb/mcp-go-context/internal/vault"
)

// runVault exposes the vault from the command line. It is the same store the
// MCP tools use, so imports and searches can run from a script or a hook.
func runVault(args []string) int {
	if len(args) == 0 {
		printVaultUsage()
		return 2
	}
	command := args[0]
	rest := args[1:]

	switch command {
	case "import":
		return runVaultImport(rest)
	case "search":
		return runVaultSearch(rest)
	case "stats":
		return runVaultStats(rest)
	case "reindex":
		return runVaultReindex(rest)
	case "sync":
		return runVaultSync(rest)
	case "prune":
		return runVaultPrune(rest)
	case "brief":
		return runVaultBrief(rest)
	case "help", "-h", "--help":
		printVaultUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "vault: unknown command %q\n", command)
		printVaultUsage()
		return 2
	}
}

func printVaultUsage() {
	fmt.Fprintln(os.Stderr, `usage: mcp-context-server vault <command> [flags]

commands:
  import    import the memory of the local clients (claude-code, claude-desktop, minimax, all)
  search    full text search over the vault
  brief    wake-up brief of a project: identity, handoff, decisions and notes
  stats     statistics of the vault
  reindex   rebuild the search index
  sync      mirror the memory store into the vault and refresh the indexes
  prune     remove the notes of a client or a project

flags (common):
  --config <file>   configuration file (default: ~/.mcp-go-context/config.json)`)
}

// vaultContext opens the vault and the memory store described by the config.
func vaultContext(configPath string) (*config.Config, *vault.Vault, *memory.Manager, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, nil, nil, err
	}
	vaultPath := cfg.GetVaultPath()
	if vaultPath == "" {
		return nil, nil, nil, fmt.Errorf("no vault path configured")
	}
	opened, err := vault.New(vaultPath)
	if err != nil {
		return nil, nil, nil, err
	}
	cwd, _ := os.Getwd()
	mem, err := memory.New(cfg.Memory, memory.InferProject(cwd))
	if err != nil {
		return nil, nil, nil, err
	}
	if cfg.VaultMirrorEnabled() {
		mem.SetMirror(opened)
	}
	return cfg, opened, mem, nil
}

func runVaultImport(args []string) int {
	fs := flag.NewFlagSet("vault import", flag.ContinueOnError)
	client := fs.String("client", "all", "claude-code, claude-desktop, minimax or all")
	configPath := fs.String("config", "", "configuration file")
	root := fs.String("root", "", "override the source root")
	maxSessions := fs.Int("max-sessions", 40, "maximum sessions per project")
	since := fs.String("since", "", "only import content newer than YYYY-MM-DD")
	dryRun := fs.Bool("dry-run", false, "count without writing")
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg, v, mem, err := vaultContext(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault import: %v\n", err)
		return 1
	}
	opts := importers.Options{
		Root:        *root,
		MaxSessions: *maxSessions,
		DryRun:      *dryRun,
	}
	if *since != "" {
		parsed, err := time.Parse("2006-01-02", *since)
		if err != nil {
			fmt.Fprintf(os.Stderr, "vault import: invalid --since: %v\n", err)
			return 2
		}
		opts.Since = parsed
	}

	runners := map[string]func(importers.Options) (*importers.Result, error){
		"claude-code":    func(o importers.Options) (*importers.Result, error) { return importers.ImportClaudeCode(v, mem, o) },
		"claude-desktop": func(o importers.Options) (*importers.Result, error) { return importers.ImportClaudeDesktop(v, mem, o) },
		"minimax":        func(o importers.Options) (*importers.Result, error) { return importers.ImportMiniMax(v, mem, o) },
	}
	order := []string{"claude-code", "claude-desktop", "minimax"}

	total := 0
	failed := false
	projects := map[string]bool{}
	for _, name := range order {
		if *client != "all" && *client != name {
			continue
		}
		result, err := runners[name](opts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "vault import: %s: %v\n", name, err)
			failed = true
			continue
		}
		total += result.Stats.Notes
		for _, project := range result.Projects {
			projects[project] = true
		}
		fmt.Printf("%-16s conversations=%d notes=%d memories=%d preferences=%d projects=%d skipped=%d\n",
			name, result.Stats.Conversations, result.Stats.Notes, result.Stats.Memories,
			result.Stats.Preferences, result.Stats.Projects, result.Stats.Skipped)
		for _, message := range result.Stats.Errors {
			fmt.Fprintf(os.Stderr, "  %s\n", message)
		}
	}
	if !*dryRun && v != nil {
		// The index of every project links its notes, so the imported
		// conversations stop being orphans.
		names := make([]string, 0, len(projects))
		for project := range projects {
			names = append(names, project)
		}
		sort.Strings(names)
		if err := v.WriteProjectIndexes(names); err != nil {
			fmt.Fprintf(os.Stderr, "vault import: project indexes: %v\n", err)
		}
		if err := v.WriteHome(); err != nil {
			fmt.Fprintf(os.Stderr, "vault import: home note: %v\n", err)
		}
	}
	fmt.Printf("vault=%s notes=%d dryRun=%v\n", cfg.GetVaultPath(), total, *dryRun)
	if failed {
		return 1
	}
	return 0
}

func runVaultSearch(args []string) int {
	fs := flag.NewFlagSet("vault search", flag.ContinueOnError)
	configPath := fs.String("config", "", "configuration file")
	limit := fs.Int("limit", 20, "maximum results")
	project := fs.String("project", "", "filter by project")
	noteType := fs.String("type", "", "filter by note type")
	tag := fs.String("tag", "", "filter by tag")
	fs.SetOutput(os.Stderr)

	query, rest := splitQuery(args)
	if err := fs.Parse(rest); err != nil {
		return 2
	}
	if strings.TrimSpace(query) == "" {
		fmt.Fprintln(os.Stderr, "vault search: a query is required, for example: vault search \"valorar presupuestos\" --limit 10")
		return 2
	}

	_, v, _, err := vaultContext(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault search: %v\n", err)
		return 1
	}
	hits, err := v.Search(query, vault.Filter{Project: *project, Type: *noteType, Tag: *tag}, *limit)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault search: %v\n", err)
		return 1
	}
	fmt.Printf("%d results for %q\n\n", len(hits), query)
	for _, hit := range hits {
		fmt.Printf("%.2f  %s\n", hit.Score, hit.Note.Path)
		fmt.Printf("      %s\n", hit.Note.Title)
		if hit.Snippet != "" {
			fmt.Printf("      %s\n", strings.ReplaceAll(hit.Snippet, "\n", " "))
		}
	}
	return 0
}

func runVaultStats(args []string) int {
	fs := flag.NewFlagSet("vault stats", flag.ContinueOnError)
	configPath := fs.String("config", "", "configuration file")
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, v, _, err := vaultContext(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault stats: %v\n", err)
		return 1
	}
	stats, err := v.Stats()
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault stats: %v\n", err)
		return 1
	}
	fmt.Printf("root:  %s\n", v.Root())
	fmt.Printf("notes: %d\n", stats.Notes)
	fmt.Printf("size:  %d bytes\n", stats.Bytes)
	fmt.Printf("links: %d\n", stats.Links)
	fmt.Printf("tags:  %d\n", stats.Tags)
	fmt.Printf("index age: %s\n", stats.IndexAge)
	fmt.Printf("\nby type:    %s\n", formatCounts(stats.ByType))
	fmt.Printf("by project: %s\n", formatCounts(stats.ByProject))
	fmt.Printf("by client:  %s\n", formatCounts(stats.ByClient))
	return 0
}

func runVaultReindex(args []string) int {
	fs := flag.NewFlagSet("vault reindex", flag.ContinueOnError)
	configPath := fs.String("config", "", "configuration file")
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, v, _, err := vaultContext(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault reindex: %v\n", err)
		return 1
	}
	if err := v.Reindex(); err != nil {
		fmt.Fprintf(os.Stderr, "vault reindex: %v\n", err)
		return 1
	}
	fmt.Println("index rebuilt")
	return 0
}

func runVaultSync(args []string) int {
	fs := flag.NewFlagSet("vault sync", flag.ContinueOnError)
	configPath := fs.String("config", "", "configuration file")
	project := fs.String("project", "", "restrict to one project")
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, v, mem, err := vaultContext(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault sync: %v\n", err)
		return 1
	}
	memories, err := mem.ListMemories(0, "")
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault sync: %v\n", err)
		return 1
	}
	projects := map[string]bool{}
	mirrored := 0
	err = v.Batch(func() error {
		for _, mem := range memories {
			if mem.Status == "superseded" {
				continue
			}
			projectID := mem.Project
			if projectID == "" {
				projectID = "unassigned"
			}
			if *project != "" && projectID != *project {
				continue
			}
			if err := v.MirrorMemory(memory.MirrorRecord{
				Key:          mem.Key,
				Content:      mem.Content,
				Project:      projectID,
				DecisionType: mem.DecisionType,
				Reason:       mem.Reason,
				Alternatives: mem.Alternatives,
				Tags:         mem.Tags,
				Related:      mem.Related,
				Promoted:     mem.Promoted,
				Timestamp:    mem.Timestamp,
			}); err != nil {
				return err
			}
			mirrored++
			projects[projectID] = true
		}
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault sync: %v\n", err)
		return 1
	}
	// The index of every project of the vault is refreshed, not only the ones
	// with memories: the imported conversations need it to stop being orphans.
	if *project == "" {
		if stats, statsErr := v.Stats(); statsErr == nil {
			for projectID := range stats.ByProject {
				projects[projectID] = true
			}
		}
	}
	names := make([]string, 0, len(projects))
	for projectID := range projects {
		names = append(names, projectID)
	}
	sort.Strings(names)
	if err := v.WriteProjectIndexes(names); err != nil {
		fmt.Fprintf(os.Stderr, "vault sync: indexes: %v\n", err)
	}
	if err := v.WriteHome(); err != nil {
		fmt.Fprintf(os.Stderr, "vault sync: home: %v\n", err)
	}
	fmt.Printf("mirrored=%d projects=%d\n", mirrored, len(names))
	return 0
}

// splitQuery separates the free text query from the flags. Everything before
// the first flag is the query, so it may contain spaces.
func splitQuery(args []string) (string, []string) {
	var words []string
	for i, arg := range args {
		if strings.HasPrefix(arg, "-") {
			return strings.Join(words, " "), args[i:]
		}
		words = append(words, arg)
	}
	return strings.Join(words, " "), nil
}

// runVaultBrief prints the wake-up brief of a project: identity, confirmed
// handoff, decisions and the most relevant notes of the vault.
func runVaultBrief(args []string) int {
	fs := flag.NewFlagSet("vault brief", flag.ContinueOnError)
	configPath := fs.String("config", "", "configuration file")
	workPath := fs.String("path", "", "working directory of the project")
	query := fs.String("query", "", "optional topic to rank the notes")
	limit := fs.Int("limit", 8, "maximum notes")
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *workPath == "" {
		cwd, _ := os.Getwd()
		*workPath = cwd
	}
	if info, err := os.Stat(*workPath); err != nil || !info.IsDir() {
		fmt.Fprintf(os.Stderr, "vault brief: %s is not a directory\n", *workPath)
		return 2
	}

	cfg, v, mem, err := vaultContext(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault brief: %v\n", err)
		return 1
	}
	svc := continuity.New(cfg.Memory.StoragePath, mem)
	view, err := svc.Resume(*workPath, "", "", *query, "wake", 1200)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault brief: %v\n", err)
		return 1
	}
	fmt.Print(continuity.FormatResume(view, 1200))

	if *query != "" {
		hits, err := v.Search(*query, vault.Filter{Project: view.Project.ID}, *limit)
		if err == nil && len(hits) > 0 {
			fmt.Printf("\n## Notas de la bóveda\n\n")
			for _, hit := range hits {
				fmt.Printf("- %s — %s\n", hit.Note.Path, hit.Note.Title)
			}
		}
	} else {
		// Without a topic the brief lists the latest notes of the project.
		notes, err := v.List(vault.Filter{Project: view.Project.ID, Limit: *limit * 2})
		if err == nil && len(notes) > 0 {
			fmt.Printf("\n## Notas de la bóveda\n\n")
			listed := 0
			for _, note := range notes {
				// The index of the project is the entry point, not a memory.
				if note.Meta.Type == vault.TypeIndex {
					continue
				}
				fmt.Printf("- %s — %s\n", note.Path, note.Title)
				listed++
				if listed >= *limit {
					break
				}
			}
		}
	}
	return 0
}

// runVaultPrune removes notes by client or project. It is the safe way to
// clean an import whose attribution changed.
func runVaultPrune(args []string) int {
	fs := flag.NewFlagSet("vault prune", flag.ContinueOnError)
	configPath := fs.String("config", "", "configuration file")
	client := fs.String("client", "", "remove the notes of this client")
	project := fs.String("project", "", "remove the notes of this project")
	noteType := fs.String("type", "", "remove the notes of this type")
	dryRun := fs.Bool("dry-run", false, "list what would be removed")
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *client == "" && *project == "" && *noteType == "" {
		fmt.Fprintln(os.Stderr, "vault prune: use --client, --project or --type")
		return 2
	}
	_, v, _, err := vaultContext(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault prune: %v\n", err)
		return 1
	}
	notes, err := v.List(vault.Filter{Client: *client, Project: *project, Type: *noteType, Limit: 100000})
	if err != nil {
		fmt.Fprintf(os.Stderr, "vault prune: %v\n", err)
		return 1
	}
	removed := 0
	for _, note := range notes {
		if *dryRun {
			fmt.Println(note.Path)
			removed++
			continue
		}
		if err := v.Delete(note.Path); err != nil {
			fmt.Fprintf(os.Stderr, "vault prune: %s: %v\n", note.Path, err)
			continue
		}
		removed++
	}
	fmt.Printf("removed=%d dryRun=%v\n", removed, *dryRun)
	return 0
}

func formatCounts(counts map[string]int) string {
	if len(counts) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(counts))
	for _, key := range sortedCountKeys(counts) {
		parts = append(parts, key+"="+strconv.Itoa(counts[key]))
	}
	return strings.Join(parts, " ")
}

func sortedCountKeys(counts map[string]int) []string {
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
