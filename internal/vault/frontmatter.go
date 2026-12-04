package vault

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Meta is the frontmatter of a vault note. It is intentionally a small,
// Obsidian-compatible subset of YAML so the notes stay readable and editable
// with any Markdown editor.
type Meta struct {
	ID       string            `json:"id,omitempty"`
	Title    string            `json:"title,omitempty"`
	Type     string            `json:"type,omitempty"`
	Project  string            `json:"project,omitempty"`
	Client   string            `json:"client,omitempty"`
	Source   string            `json:"source,omitempty"`
	Tags     []string          `json:"tags,omitempty"`
	Created  time.Time         `json:"created,omitempty"`
	Updated  time.Time         `json:"updated,omitempty"`
	Promoted bool              `json:"promoted,omitempty"`
	Extra    map[string]string `json:"extra,omitempty"`
}

// Note types used across the vault.
const (
	TypeMemory       = "memory"
	TypeDecision     = "decision"
	TypeHandoff      = "handoff"
	TypeConversation = "conversation"
	TypePreference   = "preference"
	TypeIndex        = "index"
	TypeNote         = "note"
)

// canonicalMetaOrder is the order frontmatter keys are written in.
var canonicalMetaOrder = []string{"id", "title", "type", "project", "client", "source", "tags", "created", "updated", "promoted"}

const frontmatterFence = "---"

// ParseFrontmatter splits a note into its frontmatter map and body.
// A missing frontmatter block yields empty metadata and the whole input as body.
func ParseFrontmatter(content string) (map[string]any, string) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, frontmatterFence+"\n") {
		return map[string]any{}, normalized
	}
	rest := normalized[len(frontmatterFence)+1:]
	end := strings.Index(rest, "\n"+frontmatterFence)
	if end < 0 {
		return map[string]any{}, normalized
	}
	rawBlock := rest[:end]
	body := rest[end+1+len(frontmatterFence):]
	body = strings.TrimPrefix(body, "\n")
	return parseYAMLBlock(rawBlock), body
}

// parseYAMLBlock understands the small YAML subset used by the vault:
// scalars, inline lists, block lists and booleans.
func parseYAMLBlock(block string) map[string]any {
	out := map[string]any{}
	lines := strings.Split(block, "\n")
	var currentKey string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			if currentKey == "" {
				continue
			}
			item := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
			items, _ := out[currentKey].([]string)
			out[currentKey] = append(items, unquote(item))
			continue
		}
		idx := strings.Index(trimmed, ":")
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(trimmed[:idx])
		value := strings.TrimSpace(trimmed[idx+1:])
		currentKey = key
		switch {
		case value == "":
			out[key] = []string{}
		case strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]"):
			inner := strings.TrimSuffix(strings.TrimPrefix(value, "["), "]")
			items := []string{}
			for _, part := range strings.Split(inner, ",") {
				part = strings.TrimSpace(part)
				if part != "" {
					items = append(items, unquote(part))
				}
			}
			out[key] = items
		default:
			out[key] = unquote(value)
		}
	}
	return out
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// MetaFromMap converts parsed frontmatter into a Meta value.
func MetaFromMap(raw map[string]any) Meta {
	m := Meta{Extra: map[string]string{}}
	known := map[string]bool{}
	for _, k := range canonicalMetaOrder {
		known[k] = true
	}
	for key, value := range raw {
		switch key {
		case "id":
			m.ID = asString(value)
		case "title":
			m.Title = asString(value)
		case "type":
			m.Type = asString(value)
		case "project":
			m.Project = asString(value)
		case "client":
			m.Client = asString(value)
		case "source":
			m.Source = asString(value)
		case "tags":
			m.Tags = asStringSlice(value)
		case "created":
			m.Created = asTime(value)
		case "updated":
			m.Updated = asTime(value)
		case "promoted":
			m.Promoted = asBool(value)
		default:
			if m.Extra == nil {
				m.Extra = map[string]string{}
			}
			m.Extra[key] = asString(value)
		}
	}
	return m
}

// Render produces the canonical frontmatter block for a note.
func (m Meta) Render() string {
	var b strings.Builder
	b.WriteString(frontmatterFence + "\n")
	write := func(key, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		b.WriteString(key + ": " + value + "\n")
	}
	write("id", m.ID)
	write("title", m.Title)
	write("type", m.Type)
	write("project", m.Project)
	write("client", m.Client)
	write("source", m.Source)
	if len(m.Tags) > 0 {
		b.WriteString("tags: [" + strings.Join(quoteAll(m.Tags), ", ") + "]\n")
	}
	if !m.Created.IsZero() {
		b.WriteString("created: " + m.Created.UTC().Format(time.RFC3339) + "\n")
	}
	if !m.Updated.IsZero() {
		b.WriteString("updated: " + m.Updated.UTC().Format(time.RFC3339) + "\n")
	}
	if m.Promoted {
		b.WriteString("promoted: true\n")
	}
	keys := make([]string, 0, len(m.Extra))
	for k := range m.Extra {
		if !knownMetaKey(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		write(k, m.Extra[k])
	}
	b.WriteString(frontmatterFence + "\n")
	return b.String()
}

func knownMetaKey(k string) bool {
	for _, c := range canonicalMetaOrder {
		if c == k {
			return true
		}
	}
	return false
}

func quoteAll(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if strings.ContainsAny(item, ",[]") {
			out = append(out, `"`+strings.ReplaceAll(item, `"`, "'")+`"`)
			continue
		}
		out = append(out, item)
	}
	return out
}

func asString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []string:
		if len(t) > 0 {
			return t[0]
		}
	case bool:
		return strconv.FormatBool(t)
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
	return ""
}

func asStringSlice(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		return []string{t}
	default:
		return nil
	}
}

func asBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(t))
		return err == nil && b
	default:
		return false
	}
}

func asTime(v any) time.Time {
	s := asString(v)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
