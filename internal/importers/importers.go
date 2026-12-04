// Package importers brings the memory of the local AI clients into the vault.
//
// Every importer is idempotent: notes are identified by a stable id derived
// from the source object, so re-running an import updates the existing note
// instead of duplicating it.
package importers

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/vault"
)

// Options controls an import run.
type Options struct {
	Root         string    // override the source root
	MaxSessions  int       // maximum sessions per project (0 = unlimited)
	Since        time.Time // only import sessions newer than this
	Project      string    // restrict to one project slug or encoded folder
	IncludeConv  bool      // import conversation transcripts
	IncludeMem   bool      // import the client own memory files
	DryRun       bool      // do not write anything
	MaxNoteBytes int       // maximum size of a generated note
}

// Stats reports what an import produced.
type Stats struct {
	Conversations int      `json:"conversations"`
	Notes         int      `json:"notes"`
	Memories      int      `json:"memories"`
	Preferences   int      `json:"preferences"`
	Projects      int      `json:"projects"`
	Skipped       int      `json:"skipped"`
	Errors        []string `json:"errors,omitempty"`
}

// Result is the outcome of an import run.
type Result struct {
	Client   string        `json:"client"`
	Stats    Stats         `json:"stats"`
	Paths    []string      `json:"paths"`
	Projects []string      `json:"projects"`
	Duration time.Duration `json:"duration"`
}

// MemorySink stores distilled items in the shared MCP memory.
type MemorySink interface {
	StoreForProject(project, key, content string, tags []string, decisionType, reason string, alternatives []string) error
}

// Importer writes into a vault and optionally mirrors distilled items into
// the MCP memory store.
type Importer struct {
	Vault  *vault.Vault
	Memory MemorySink
	Opts   Options
}

// New creates an importer.
func New(v *vault.Vault, mem MemorySink, opts Options) *Importer {
	if opts.MaxSessions <= 0 {
		opts.MaxSessions = 40
	}
	if opts.MaxNoteBytes <= 0 {
		opts.MaxNoteBytes = 120_000
	}
	return &Importer{Vault: v, Memory: mem, Opts: opts}
}

// defaultOptions keeps both kinds of content enabled.
func defaultOptions(opts Options) Options {
	opts.IncludeConv = true
	opts.IncludeMem = true
	return opts
}

// noteLimit returns the maximum body size for a generated note.
func (i *Importer) noteLimit() int { return i.Opts.MaxNoteBytes }

// withBatch runs fn inside a vault batch so the search index is written once
// instead of once per note.
func (i *Importer) withBatch(v *vault.Vault, fn func() error) error {
	if v == nil || i.Opts.DryRun {
		return fn()
	}
	return v.Batch(fn)
}

// truncate shortens a text to the given number of runes.
func truncate(text string, max int) string {
	text = strings.TrimSpace(text)
	if max <= 0 || len(text) <= max {
		return text
	}
	runes := []rune(text)
	return strings.TrimSpace(string(runes[:max])) + "…"
}

// sanitizeKey turns a free text into a stable identifier.
func sanitizeKey(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range vault.FoldAccents(strings.ToLower(strings.TrimSpace(s))) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "item"
	}
	if len(out) > 80 {
		out = strings.Trim(out[:80], "-")
	}
	return out
}

// projectSlug derives a readable project slug from a filesystem path.
func projectSlug(path string) string {
	cleaned := strings.TrimRight(strings.ReplaceAll(path, "\\", "/"), "/")
	if cleaned == "" {
		return "default"
	}
	segs := strings.Split(cleaned, "/")
	for i := len(segs) - 1; i >= 0; i-- {
		seg := strings.TrimSpace(segs[i])
		if seg == "" || strings.HasSuffix(seg, ":") {
			continue
		}
		return vault.Slugify(seg)
	}
	return "default"
}

// sortedKeys returns the sorted keys of a counter map.
func sortedKeys(counts map[string]int) []string {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// errorList renders the collected errors.
func errorList(errs []string) string {
	if len(errs) == 0 {
		return ""
	}
	return fmt.Sprintf("%d errores: %s", len(errs), strings.Join(errs, "; "))
}
