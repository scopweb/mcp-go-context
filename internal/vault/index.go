package vault

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const indexVersion = 3

// BM25 parameters.
const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// Field weights used when building the postings list.
const (
	weightTitle = 4.0
	weightTags  = 3.0
	weightHead  = 2.0
	weightBody  = 1.0
)

// posting links a token to a document with its weighted frequency.
type posting struct {
	Doc  string  `json:"d"`
	Freq float64 `json:"f"`
}

// Index is an in-memory inverted index over the vault notes. It is persisted
// to disk so that the four independent client processes start fast and see
// each other's writes.
type Index struct {
	mu       sync.RWMutex
	docs     map[string]*Note
	postings map[string][]posting
	avgLen   float64
	builtAt  time.Time
	tokens   []string
}

func newIndex() *Index {
	return &Index{
		docs:     map[string]*Note{},
		postings: map[string][]posting{},
	}
}

// Notes returns a snapshot of the indexed notes.
func (idx *Index) Notes() []*Note {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make([]*Note, 0, len(idx.docs))
	for _, note := range idx.docs {
		out = append(out, note)
	}
	return out
}

// BuiltAt returns the time the index was last persisted.
func (idx *Index) BuiltAt() time.Time {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.builtAt
}

// Upsert adds or replaces a note in the index.
func (idx *Index) Upsert(note *Note) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if old, ok := idx.docs[note.Path]; ok {
		idx.removeLocked(old)
	}
	idx.docs[note.Path] = note
	idx.addLocked(note)
	idx.recomputeLocked()
}

// Remove drops a note from the index.
func (idx *Index) Remove(rel string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	key := toSlash(rel)
	if note, ok := idx.docs[key]; ok {
		idx.removeLocked(note)
		delete(idx.docs, key)
		idx.recomputeLocked()
	}
}

func (idx *Index) removeLocked(note *Note) {
	for token, postings := range idx.postings {
		filtered := postings[:0]
		for _, p := range postings {
			if p.Doc != note.Path {
				filtered = append(filtered, p)
			}
		}
		if len(filtered) == 0 {
			delete(idx.postings, token)
			continue
		}
		idx.postings[token] = filtered
	}
}

func (idx *Index) addLocked(note *Note) {
	freq := map[string]float64{}
	add := func(text string, weight float64) {
		for _, token := range Tokenize(text) {
			freq[token] += weight
		}
	}
	add(note.Title, weightTitle)
	for _, tag := range note.Meta.Tags {
		add(tag, weightTags)
	}
	for _, heading := range note.Headings {
		add(heading, weightHead)
	}
	add(note.Body, weightBody)

	for token, f := range freq {
		idx.postings[token] = append(idx.postings[token], posting{Doc: note.Path, Freq: f})
	}
}

func (idx *Index) recomputeLocked() {
	total := 0.0
	for _, note := range idx.docs {
		total += float64(note.Length)
	}
	if len(idx.docs) > 0 {
		idx.avgLen = total / float64(len(idx.docs))
	} else {
		idx.avgLen = 0
	}
	tokens := make([]string, 0, len(idx.postings))
	for token := range idx.postings {
		tokens = append(tokens, token)
	}
	sort.Strings(tokens)
	idx.tokens = tokens
}

// Refresh re-reads the vault folder and updates the index with the notes
// that changed since the last scan.
func (idx *Index) Refresh(root string) {
	idx.refresh(root, false)
}

// ForceRefresh re-reads every note of the vault.
func (idx *Index) ForceRefresh(root string) {
	idx.refresh(root, true)
}

func (idx *Index) refresh(root string, force bool) {
	if root == "" {
		return
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()

	seen := map[string]bool{}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") || !strings.EqualFold(path.Ext(name), ".md") {
			return nil
		}
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return nil
		}
		key := toSlash(rel)
		seen[key] = true

		info, statErr := d.Info()
		if statErr != nil {
			return nil
		}
		if !force {
			if existing, ok := idx.docs[key]; ok {
				if existing.MTime.Equal(info.ModTime()) && existing.Size == info.Size() {
					return nil
				}
			}
		}
		data, readErr := os.ReadFile(p)
		if readErr != nil {
			return nil
		}
		note := ParseNote(key, string(data), info.ModTime(), info.Size())
		if old, ok := idx.docs[key]; ok {
			idx.removeLocked(old)
		}
		idx.docs[key] = note
		idx.addLocked(note)
		return nil
	})

	for key, note := range idx.docs {
		if !seen[key] {
			idx.removeLocked(note)
			delete(idx.docs, key)
		}
	}
	idx.recomputeLocked()
	idx.builtAt = time.Now()
}

// diskIndex is the persisted representation of the search index.
type diskIndex struct {
	Version  int                  `json:"version"`
	BuiltAt  time.Time            `json:"builtAt"`
	Docs     []diskDoc            `json:"docs"`
	Postings map[string][]posting `json:"postings"`
}

type diskDoc struct {
	Path     string   `json:"path"`
	Meta     Meta     `json:"meta"`
	Title    string   `json:"title"`
	Length   int      `json:"length"`
	MTime    int64    `json:"mtime"`
	Size     int64    `json:"size"`
	Headings []string `json:"headings,omitempty"`
	Links    []string `json:"links,omitempty"`
}

func loadIndex(indexPath string) (*Index, error) {
	file, err := os.Open(indexPath)
	if err != nil {
		if os.IsNotExist(err) {
			return newIndex(), nil
		}
		return nil, err
	}
	defer file.Close()

	gz, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	var disk diskIndex
	if err := json.NewDecoder(gz).Decode(&disk); err != nil {
		return nil, err
	}
	if disk.Version != indexVersion {
		return newIndex(), nil
	}
	idx := newIndex()
	idx.mu.Lock()
	defer idx.mu.Unlock()
	for _, d := range disk.Docs {
		note := &Note{
			Path:     d.Path,
			Meta:     d.Meta,
			Title:    d.Title,
			Length:   d.Length,
			MTime:    time.UnixMilli(d.MTime),
			Size:     d.Size,
			Headings: d.Headings,
			Links:    d.Links,
		}
		idx.docs[d.Path] = note
	}
	idx.postings = disk.Postings
	if idx.postings == nil {
		idx.postings = map[string][]posting{}
	}
	idx.recomputeLocked()
	idx.builtAt = disk.BuiltAt
	return idx, nil
}

func (v *Vault) saveIndex() error {
	data, err := v.idx.snapshot()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(v.meta, 0o755); err != nil {
		return err
	}
	tmp := v.indexPath() + ".tmp"
	file, err := os.Create(tmp)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(file)
	if _, err := gz.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, v.indexPath()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (idx *Index) snapshot() ([]byte, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	disk := diskIndex{
		Version:  indexVersion,
		BuiltAt:  time.Now(),
		Docs:     make([]diskDoc, 0, len(idx.docs)),
		Postings: make(map[string][]posting, len(idx.postings)),
	}
	for _, note := range idx.docs {
		disk.Docs = append(disk.Docs, diskDoc{
			Path:     note.Path,
			Meta:     note.Meta,
			Title:    note.Title,
			Length:   note.Length,
			MTime:    note.MTime.UnixMilli(),
			Size:     note.Size,
			Headings: note.Headings,
			Links:    note.Links,
		})
	}
	sort.Slice(disk.Docs, func(i, j int) bool { return disk.Docs[i].Path < disk.Docs[j].Path })
	for token, postings := range idx.postings {
		copied := make([]posting, len(postings))
		copy(copied, postings)
		disk.Postings[token] = copied
	}
	return json.Marshal(disk)
}

// Hit is one ranked search result.
type Hit struct {
	Note    *Note    `json:"note"`
	Score   float64  `json:"score"`
	Snippet string   `json:"snippet,omitempty"`
	Matched []string `json:"matched,omitempty"`
}

// Search ranks the vault notes against a free text query.
func (v *Vault) Search(query string, filter Filter, limit int) ([]Hit, error) {
	v.idx.Refresh(v.root)
	if limit <= 0 {
		limit = 20
	}
	return v.idx.Search(query, filter, limit)
}

// Search ranks the indexed notes.
func (idx *Index) Search(query string, filter Filter, limit int) ([]Hit, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	tokens := Tokenize(query)
	if len(tokens) == 0 {
		return nil, nil
	}
	scores := map[string]float64{}
	matched := map[string]map[string]bool{}
	totalDocs := float64(len(idx.docs))
	avgLen := idx.avgLen
	if avgLen == 0 {
		avgLen = 1
	}

	expand := func(token string) []posting {
		postings := idx.postings[token]
		if len(postings) > 0 {
			return postings
		}
		// Prefix fallback: match tokens starting with the query token.
		var out []posting
		for _, candidate := range idx.tokens {
			if !strings.HasPrefix(candidate, token) {
				continue
			}
			out = append(out, idx.postings[candidate]...)
			if len(out) > 4000 {
				break
			}
		}
		return out
	}

	for _, token := range tokens {
		postings := expand(token)
		if len(postings) == 0 {
			continue
		}
		df := float64(len(postings))
		idf := math.Log(1 + (totalDocs-df+0.5)/(df+0.5))
		for _, p := range postings {
			note, ok := idx.docs[p.Doc]
			if !ok {
				continue
			}
			dl := float64(note.Length)
			if dl == 0 {
				dl = 1
			}
			freq := p.Freq
			score := idf * (freq * (bm25K1 + 1)) / (freq + bm25K1*(1-bm25B+bm25B*dl/avgLen))
			scores[p.Doc] += score
			if matched[p.Doc] == nil {
				matched[p.Doc] = map[string]bool{}
			}
			matched[p.Doc][token] = true
		}
	}
	if len(scores) == 0 {
		return nil, nil
	}

	foldedQuery := FoldAccents(strings.ToLower(strings.TrimSpace(query)))
	now := time.Now()

	hits := make([]Hit, 0, len(scores))
	for key, score := range scores {
		note, ok := idx.docs[key]
		if !ok {
			continue
		}
		if !matchFilter(note, filter) {
			continue
		}
		if foldedQuery != "" {
			title := FoldAccents(strings.ToLower(note.Title))
			body := FoldAccents(strings.ToLower(note.Body))
			switch {
			case strings.Contains(title, foldedQuery):
				score += 4
			case strings.Contains(body, foldedQuery):
				score += 1.5
			}
		}
		ageDays := now.Sub(noteTime(note)).Hours() / 24
		if ageDays >= 0 {
			score *= 1 + 0.15*math.Exp(-ageDays/45)
		}
		if note.Meta.Promoted {
			score *= 1.3
		}
		hits = append(hits, Hit{Note: note, Score: score, Matched: sortedKeys(matched[key])})
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Note.Path < hits[j].Note.Path
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	for i := range hits {
		hits[i].Snippet = snippet(hits[i].Note, tokens)
	}
	return hits, nil
}

func sortedKeys(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// snippet extracts a readable excerpt around the first matching term.
func snippet(note *Note, tokens []string) string {
	body := strings.TrimSpace(note.Body)
	if body == "" {
		return ""
	}
	flat := strings.Join(strings.Fields(body), " ")
	lowered := FoldAccents(strings.ToLower(flat))
	pos := -1
	for _, token := range tokens {
		if idx := strings.Index(lowered, token); idx >= 0 {
			pos = idx
			break
		}
	}
	const window = 220
	if pos < 0 {
		if len(flat) <= window {
			return flat
		}
		return flat[:window] + "…"
	}
	start := pos - window/2
	if start < 0 {
		start = 0
	}
	end := start + window
	if end > len(flat) {
		end = len(flat)
	}
	out := flat[start:end]
	if start > 0 {
		out = "…" + out
	}
	if end < len(flat) {
		out += "…"
	}
	return out
}

// resolveLink returns the path of the note a wikilink points to. A link with
// a path is matched exactly; a short link only matches when its name is
// unique in the vault, the same way Obsidian resolves it. Without this rule
// every "Indice" of every project would be a backlink of every other.
func (idx *Index) resolveLink(link string) (string, bool) {
	clean := strings.TrimSuffix(strings.TrimSpace(link), ".md")
	if clean == "" {
		return "", false
	}
	if strings.Contains(clean, "/") {
		if _, ok := idx.docs[clean+".md"]; ok {
			return clean, true
		}
		return "", false
	}
	found := ""
	for key := range idx.docs {
		if path.Base(key) != clean+".md" {
			continue
		}
		if found != "" {
			// Ambiguous name: it cannot be resolved to a single note.
			return "", false
		}
		found = key
	}
	if found == "" {
		return "", false
	}
	return strings.TrimSuffix(found, ".md"), true
}

// Backlinks returns the notes linking to the given note.
func (v *Vault) Backlinks(rel string) ([]string, error) {
	v.idx.Refresh(v.root)
	target := toSlash(rel)
	target = strings.TrimSuffix(target, ".md")

	v.idx.mu.RLock()
	defer v.idx.mu.RUnlock()
	var out []string
	for key, note := range v.idx.docs {
		for _, link := range note.Links {
			if resolved, ok := v.idx.resolveLink(link); ok && resolved == target {
				out = append(out, key)
				break
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// Outgoing returns the notes linked from the given note.
func (v *Vault) Outgoing(rel string) ([]string, error) {
	v.idx.Refresh(v.root)
	key := toSlash(rel)
	v.idx.mu.RLock()
	defer v.idx.mu.RUnlock()
	note, ok := v.idx.docs[key]
	if !ok {
		return nil, fmt.Errorf("note not found: %s", rel)
	}
	out := append([]string{}, note.Links...)
	sort.Strings(out)
	return out, nil
}

// Orphans returns notes without incoming links.
func (v *Vault) Orphans() []string {
	v.idx.Refresh(v.root)
	v.idx.mu.RLock()
	defer v.idx.mu.RUnlock()
	linked := map[string]bool{}
	for _, note := range v.idx.docs {
		for _, link := range note.Links {
			if resolved, ok := v.idx.resolveLink(link); ok {
				linked[resolved] = true
			}
		}
	}
	var out []string
	for key, note := range v.idx.docs {
		clean := strings.TrimSuffix(key, ".md")
		if linked[clean] {
			continue
		}
		if note.Meta.Type == TypeIndex {
			continue
		}
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
