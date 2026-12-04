package vault

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/scopweb/mcp-go-context/internal/storage"
)

// Folder layout of the vault. The numeric prefixes keep the order stable in
// Obsidian's file explorer and make the structure self documenting.
const (
	FolderInbox         = "00-Inbox"
	FolderProjects      = "10-Proyectos"
	FolderConversations = "20-Conversaciones"
	FolderPeople        = "30-Personas"
	FolderTemplates     = "90-Plantillas"
	FolderArchive       = "99-Archivo"
)

// internalDir holds the search index and the cross process lock. Obsidian
// ignores dot prefixed folders, so it stays invisible in the UI.
const internalDir = ".mcp"

var errPathEscapes = errors.New("path escapes the vault")

// Vault is an Obsidian compatible folder of markdown notes with a local
// search index. Every operation is safe across processes: notes are written
// atomically and the shared store lock serialises metadata updates.
type Vault struct {
	root string
	meta string
	idx  *Index

	writeMu  sync.Mutex
	batchMu  sync.Mutex
	batching bool
}

// Batch runs fn with the index persistence suspended. The index is written
// once when fn returns, which makes bulk writes (an import, a sync) linear
// instead of quadratic.
//
// A batch inside another batch does not close the outer one: the index is
// written when the outermost batch finishes.
func (v *Vault) Batch(fn func() error) error {
	if v.isBatching() {
		return fn()
	}
	v.BeginBatch()
	err := fn()
	if saveErr := v.EndBatch(); err == nil {
		err = saveErr
	}
	return err
}

// BeginBatch suspends the index persistence until EndBatch is called.
func (v *Vault) BeginBatch() {
	v.batchMu.Lock()
	v.batching = true
	v.batchMu.Unlock()
}

// EndBatch resumes the index persistence and writes the index once.
func (v *Vault) EndBatch() error {
	v.batchMu.Lock()
	v.batching = false
	v.batchMu.Unlock()
	return v.saveIndex()
}

func (v *Vault) isBatching() bool {
	v.batchMu.Lock()
	defer v.batchMu.Unlock()
	return v.batching
}

// New opens (and creates when missing) a vault at root.
func New(root string) (*Vault, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("vault path is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	meta := filepath.Join(abs, internalDir)
	if err := os.MkdirAll(meta, 0o755); err != nil {
		return nil, fmt.Errorf("create vault: %w", err)
	}
	ignore := filepath.Join(meta, ".gitignore")
	if _, err := os.Stat(ignore); os.IsNotExist(err) {
		_ = os.WriteFile(ignore, []byte("*\n"), 0o644)
	}

	v := &Vault{root: abs, meta: meta}
	idx, err := loadIndex(v.indexPath())
	if err != nil {
		idx = newIndex()
	}
	v.idx = idx
	if err := v.ensureLayout(); err != nil {
		return nil, err
	}
	return v, nil
}

// Root returns the absolute path of the vault.
func (v *Vault) Root() string { return v.root }

func (v *Vault) indexPath() string { return filepath.Join(v.meta, "index.json.gz") }

func (v *Vault) ensureLayout() error {
	for _, dir := range []string{
		FolderInbox, FolderProjects, FolderConversations,
		FolderPeople, FolderTemplates, FolderArchive,
	} {
		if err := os.MkdirAll(filepath.Join(v.root, dir), 0o755); err != nil {
			return fmt.Errorf("create vault folder %s: %w", dir, err)
		}
	}
	return nil
}

// resolve turns a vault relative path into an absolute path, refusing any
// attempt to escape the vault.
func (v *Vault) resolve(rel string) (string, error) {
	clean, err := SafeRelPath(rel)
	if err != nil {
		return "", err
	}
	full := filepath.Join(v.root, filepath.FromSlash(clean))
	back, err := filepath.Rel(v.root, full)
	if err != nil || back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", errPathEscapes
	}
	return full, nil
}

// lock takes the cross process lock of the vault.
func (v *Vault) lock() (func() error, error) {
	return storage.Lock(v.meta)
}

// Read returns the note stored at rel.
func (v *Vault) Read(rel string) (*Note, error) {
	full, err := v.resolve(rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	return ParseNote(toSlash(rel), string(data), info.ModTime(), info.Size()), nil
}

// ReadRaw returns the raw markdown of a note without parsing it.
func (v *Vault) ReadRaw(rel string) (string, error) {
	full, err := v.resolve(rel)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// Write stores a note and refreshes the index. The parent directory is created
// when missing and the file is replaced atomically.
func (v *Vault) Write(rel string, note *Note) error {
	full, err := v.resolve(rel)
	if err != nil {
		return err
	}
	v.writeMu.Lock()
	defer v.writeMu.Unlock()

	release, err := v.lock()
	if err != nil {
		return err
	}
	defer release()

	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if note.Meta.Created.IsZero() {
		note.Meta.Created = time.Now().UTC()
	}
	note.Meta.Updated = time.Now().UTC()
	note.Path = toSlash(rel)

	content := note.Meta.Render() + "\n" + strings.TrimLeft(note.Body, "\n")
	if err := storage.WriteAtomic(full, []byte(content)); err != nil {
		return err
	}
	info, err := os.Stat(full)
	if err != nil {
		return err
	}
	// Re-parse the stored content so the index sees the canonical title,
	// headings and links of the note.
	stored := ParseNote(toSlash(rel), content, info.ModTime(), info.Size())
	v.idx.Upsert(stored)
	return v.persistIndex()
}

// WriteRaw stores raw markdown, keeping any existing frontmatter that is not
// part of the payload.
func (v *Vault) WriteRaw(rel, content string) error {
	full, err := v.resolve(rel)
	if err != nil {
		return err
	}
	v.writeMu.Lock()
	defer v.writeMu.Unlock()

	release, err := v.lock()
	if err != nil {
		return err
	}
	defer release()

	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if err := storage.WriteAtomic(full, []byte(content)); err != nil {
		return err
	}
	info, err := os.Stat(full)
	if err == nil {
		note := ParseNote(toSlash(rel), content, info.ModTime(), info.Size())
		v.idx.Upsert(note)
	}
	return v.persistIndex()
}

// Delete removes a note from the vault.
func (v *Vault) Delete(rel string) error {
	full, err := v.resolve(rel)
	if err != nil {
		return err
	}
	v.writeMu.Lock()
	defer v.writeMu.Unlock()

	release, err := v.lock()
	if err != nil {
		return err
	}
	defer release()

	if err := os.Remove(full); err != nil {
		return err
	}
	v.idx.Remove(toSlash(rel))
	return v.persistIndex()
}

// Exists reports whether a note is present.
func (v *Vault) Exists(rel string) bool {
	full, err := v.resolve(rel)
	if err != nil {
		return false
	}
	_, err = os.Stat(full)
	return err == nil
}

// Reindex rebuilds the search index from the notes on disk.
func (v *Vault) Reindex() error {
	v.writeMu.Lock()
	defer v.writeMu.Unlock()

	release, err := v.lock()
	if err != nil {
		return err
	}
	defer release()

	v.idx.ForceRefresh(v.root)
	return v.saveIndex()
}

// persistIndex writes the index to disk unless a batch is running.
func (v *Vault) persistIndex() error {
	if v.isBatching() {
		return nil
	}
	return v.saveIndex()
}

// Filter narrows a vault listing.
type Filter struct {
	Folder  string
	Type    string
	Project string
	Client  string
	Tag     string
	Since   time.Time
	Limit   int
	Offset  int
}

// List returns the notes matching the filter, newest first.
func (v *Vault) List(filter Filter) ([]*Note, error) {
	v.idx.Refresh(v.root)
	return v.listNotes(filter), nil
}

// listNotes returns the notes matching the filter without rescanning the
// vault. Bulk writers use it after they already know the state.
func (v *Vault) listNotes(filter Filter) []*Note {
	notes := v.idx.Notes()
	out := make([]*Note, 0, len(notes))
	for _, note := range notes {
		if !matchFilter(note, filter) {
			continue
		}
		out = append(out, note)
	}
	sort.Slice(out, func(i, j int) bool {
		ti, tj := noteTime(out[i]), noteTime(out[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return out[i].Path < out[j].Path
	})
	return paginate(out, filter.Limit, filter.Offset)
}

func matchFilter(note *Note, f Filter) bool {
	if f.Folder != "" {
		prefix := strings.Trim(f.Folder, "/") + "/"
		if !strings.HasPrefix(note.Path, prefix) && !strings.Contains(note.Path, "/"+prefix) {
			return false
		}
	}
	if f.Type != "" && !strings.EqualFold(note.Meta.Type, f.Type) {
		return false
	}
	if f.Project != "" && !strings.EqualFold(note.Meta.Project, f.Project) {
		return false
	}
	if f.Client != "" && !strings.EqualFold(note.Meta.Client, f.Client) {
		return false
	}
	if f.Tag != "" {
		found := false
		for _, tag := range note.Meta.Tags {
			if strings.EqualFold(tag, f.Tag) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if !f.Since.IsZero() {
		if noteTime(note).Before(f.Since) {
			return false
		}
	}
	return true
}

func noteTime(note *Note) time.Time {
	if !note.Meta.Updated.IsZero() {
		return note.Meta.Updated
	}
	if !note.Meta.Created.IsZero() {
		return note.Meta.Created
	}
	return note.MTime
}

func paginate(items []*Note, limit, offset int) []*Note {
	if offset > 0 {
		if offset >= len(items) {
			return nil
		}
		items = items[offset:]
	}
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

// AllMarkdown walks the vault and returns every markdown file path.
func (v *Vault) AllMarkdown() ([]string, error) {
	var out []string
	err := filepath.WalkDir(v.root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != v.root && (strings.HasPrefix(name, ".") || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") {
			return nil
		}
		if strings.EqualFold(path.Ext(name), ".md") {
			rel, relErr := filepath.Rel(v.root, p)
			if relErr == nil {
				out = append(out, toSlash(rel))
			}
		}
		return nil
	})
	return out, err
}

// Stats summarizes the vault content.
type Stats struct {
	Notes     int            `json:"notes"`
	ByType    map[string]int `json:"byType"`
	ByProject map[string]int `json:"byProject"`
	ByClient  map[string]int `json:"byClient"`
	Tags      int            `json:"tags"`
	Links     int            `json:"links"`
	Bytes     int64          `json:"bytes"`
	IndexAge  string         `json:"indexAge,omitempty"`
}

// Stats returns aggregate vault statistics.
func (v *Vault) Stats() (Stats, error) {
	v.idx.Refresh(v.root)
	notes := v.idx.Notes()
	stats := Stats{
		ByType:    map[string]int{},
		ByProject: map[string]int{},
		ByClient:  map[string]int{},
	}
	tags := map[string]bool{}
	for _, note := range notes {
		stats.Notes++
		stats.Bytes += note.Size
		stats.Links += len(note.Links)
		typ := note.Meta.Type
		if typ == "" {
			typ = "note"
		}
		stats.ByType[typ]++
		if note.Meta.Project != "" {
			stats.ByProject[note.Meta.Project]++
		}
		if note.Meta.Client != "" {
			stats.ByClient[note.Meta.Client]++
		}
		for _, tag := range note.Meta.Tags {
			tags[strings.ToLower(tag)] = true
		}
	}
	stats.Tags = len(tags)
	if built := v.idx.BuiltAt(); !built.IsZero() {
		stats.IndexAge = time.Since(built).Round(time.Second).String()
	}
	return stats, nil
}

// TagCounts returns the number of notes per tag.
func (v *Vault) TagCounts() map[string]int {
	v.idx.Refresh(v.root)
	counts := map[string]int{}
	for _, note := range v.idx.Notes() {
		for _, tag := range note.Meta.Tags {
			counts[strings.ToLower(tag)]++
		}
	}
	return counts
}

func toSlash(p string) string { return strings.ReplaceAll(p, "\\", "/") }
