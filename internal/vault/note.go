package vault

import (
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Note is one markdown file inside the vault.
type Note struct {
	Path     string    `json:"path"` // relative to the vault root, slash separated
	Meta     Meta      `json:"meta"`
	Title    string    `json:"title"`
	Body     string    `json:"-"`
	Headings []string  `json:"headings,omitempty"`
	Links    []string  `json:"links,omitempty"`
	Length   int       `json:"length"`
	MTime    time.Time `json:"mtime,omitempty"`
	Size     int64     `json:"size,omitempty"`
}

var (
	headingRe  = regexp.MustCompile(`(?m)^#{1,6}\s+(.*)$`)
	linkRe     = regexp.MustCompile(`\[\[([^\]\[]+)\]\]`)
	tagRe      = regexp.MustCompile(`(?m)(?:^|\s)#([A-Za-zÀ-ÿ0-9_/-]{2,})`)
	fenceRe    = regexp.MustCompile("(?s)```.*?```")
	inlineCode = regexp.MustCompile("`[^`]*`")
)

// ParseNote builds a Note from raw file content.
func ParseNote(relPath, content string, mtime time.Time, size int64) *Note {
	raw, body := ParseFrontmatter(content)
	meta := MetaFromMap(raw)
	body = stripCode(body)
	note := &Note{
		Path:  path.Clean(strings.ReplaceAll(relPath, "\\", "/")),
		Meta:  meta,
		Body:  body,
		MTime: mtime,
		Size:  size,
	}
	note.Title = strings.TrimSpace(meta.Title)
	if note.Title == "" {
		note.Title = deriveTitle(body, note.Path)
	}
	if meta.Title == "" {
		meta.Title = note.Title
		note.Meta = meta
	}
	for _, m := range headingRe.FindAllStringSubmatch(body, -1) {
		note.Headings = append(note.Headings, strings.TrimSpace(m[1]))
	}
	for _, m := range linkRe.FindAllStringSubmatch(body, -1) {
		target := strings.TrimSpace(m[1])
		if target == "" {
			continue
		}
		if idx := strings.Index(target, "|"); idx >= 0 {
			target = strings.TrimSpace(target[:idx])
		}
		if idx := strings.Index(target, "#"); idx >= 0 {
			target = strings.TrimSpace(target[:idx])
		}
		if target != "" {
			note.Links = append(note.Links, target)
		}
	}
	note.Length = tokenCount(indexText(note))
	return note
}

func stripCode(body string) string {
	body = fenceRe.ReplaceAllString(body, " ")
	return inlineCode.ReplaceAllString(body, " ")
}

func deriveTitle(body, relPath string) string {
	if m := headingRe.FindStringSubmatch(body); m != nil {
		return strings.TrimSpace(m[1])
	}
	base := path.Base(relPath)
	return strings.TrimSuffix(base, path.Ext(base))
}

// indexText returns the searchable text of a note (title + headings + body).
func indexText(note *Note) string {
	parts := make([]string, 0, 4)
	parts = append(parts, note.Title)
	if len(note.Headings) > 0 {
		parts = append(parts, strings.Join(note.Headings, " "))
	}
	parts = append(parts, note.Body)
	return strings.Join(parts, "\n")
}

// tokenCount returns the number of indexed tokens of a text.
func tokenCount(text string) int {
	return len(Tokenize(text))
}

// Tokenize splits text into normalized search tokens. Latin accents are folded
// to ASCII so "código" and "codigo" match each other.
func Tokenize(text string) []string {
	lowered := strings.ToLower(text)
	folded := FoldAccents(lowered)
	var tokens []string
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		token := b.String()
		b.Reset()
		if len(token) < 2 && !isNumeric(token) {
			return
		}
		if stopWords[token] {
			return
		}
		tokens = append(tokens, token)
	}
	for _, r := range folded {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return tokens
}

func isNumeric(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return len(s) > 0
}

// FoldAccents replaces common Latin accented characters with their ASCII base.
func FoldAccents(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case 'á', 'à', 'ä', 'â', 'ã', 'å':
			r = 'a'
		case 'é', 'è', 'ë', 'ê':
			r = 'e'
		case 'í', 'ì', 'ï', 'î':
			r = 'i'
		case 'ó', 'ò', 'ö', 'ô', 'õ':
			r = 'o'
		case 'ú', 'ù', 'ü', 'û':
			r = 'u'
		case 'ñ':
			r = 'n'
		case 'ç':
			r = 'c'
		case 'ý', 'ÿ':
			r = 'y'
		case 'š':
			r = 's'
		case 'ž':
			r = 'z'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// stopWords are ignored during indexing to keep the postings list small and
// the ranking meaningful.
var stopWords = map[string]bool{
	"el": true, "la": true, "los": true, "las": true, "un": true, "una": true,
	"de": true, "del": true, "al": true, "y": true, "o": true, "que": true,
	"en": true, "por": true, "para": true, "con": true, "es": true, "son": true,
	"se": true, "su": true, "sus": true, "the": true, "and": true, "for": true,
	"with": true, "this": true, "that": true, "from": true, "was": true, "were": true,
	"are": true, "not": true, "but": true, "you": true, "your": true, "have": true,
	"has": true, "can": true, "will": true, "would": true, "there": true, "their": true,
	"they": true, "them": true, "what": true, "when": true, "how": true, "why": true,
	"todo": true, "todos": true, "este": true, "esta": true, "esto": true, "como": true,
	"pero": true, "muy": true, "mas": true, "sin": true, "sobre": true, "entre": true,
	"ya": true, "no": true, "si": true, "le": true, "lo": true,
	"be": true, "do": true, "if": true, "of": true, "at": true, "by": true,
	"we": true, "i": true, "it": true, "is": true, "in": true, "to": true, "so": true,
	"my": true, "me": true, "he": true, "she": true, "an": true, "as": true, "on": true,
	"or": true, "all": true, "also": true, "más": true,
}

// Slugify converts a string into a filesystem and link friendly slug.
func Slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	folded := FoldAccents(s)
	var b strings.Builder
	prevDash := false
	for _, r := range folded {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		default:
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "sin-titulo"
	}
	if len(out) > 100 {
		out = strings.Trim(out[:100], "-")
	}
	return out
}

// SafeRelPath validates that a user supplied relative path stays inside the vault.
func SafeRelPath(rel string) (string, error) {
	cleaned := strings.TrimSpace(rel)
	if cleaned == "" {
		return "", errPathEscapes
	}
	cleaned = strings.ReplaceAll(cleaned, "\\", "/")
	if strings.HasPrefix(cleaned, "/") || strings.Contains(cleaned, ":") {
		return "", errPathEscapes
	}
	cleaned = path.Clean(cleaned)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errPathEscapes
	}
	return cleaned, nil
}
