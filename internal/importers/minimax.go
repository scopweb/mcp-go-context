package importers

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/vault"
)

// ClientMiniMax identifies the MiniMax Code importer.
const ClientMiniMax = "minimax"

// windowsPathRe matches absolute Windows paths mentioned in a conversation.
var windowsPathRe = regexp.MustCompile(`[A-Za-z]:\\[^\s"'<>|?*]+`)

// minimaxManifest is the metadata file of a MiniMax session.
type minimaxManifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	SessionID     string `json:"sessionId"`
	CreatedAtMs   int64  `json:"createdAtMs"`
	UpdatedAtMs   int64  `json:"updatedAtMs"`
	Source        string `json:"source"`
	Layout        string `json:"layout"`
}

// ImportMiniMax imports the sessions of MiniMax Code into the vault.
func ImportMiniMax(v *vault.Vault, mem MemorySink, opts Options) (*Result, error) {
	opts = defaultOptions(opts)
	start := time.Now()
	imp := New(v, mem, opts)

	home, _ := os.UserHomeDir()
	root := opts.Root
	if root == "" {
		root = filepath.Join(home, ".minimax", "v2", "sessions")
	}
	if _, err := os.Stat(root); err != nil {
		return nil, err
	}

	result := &Result{Client: ClientMiniMax}
	projectSet := map[string]bool{}

	if v != nil && !opts.DryRun {
		v.BeginBatch()
		defer v.EndBatch()
	}

	var sessions []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if d.Name() == "messages.jsonl" {
			sessions = append(sessions, filepath.Dir(p))
		}
		return nil
	})
	sort.Strings(sessions)

	if opts.MaxSessions > 0 && len(sessions) > opts.MaxSessions {
		sessions = sessions[len(sessions)-opts.MaxSessions:]
	}

	for _, dir := range sessions {
		session := parseMiniMaxSession(dir)
		if session == nil || len(session.messages) == 0 {
			result.Stats.Skipped++
			continue
		}
		if !opts.Since.IsZero() && !session.last.IsZero() && session.last.Before(opts.Since) {
			result.Stats.Skipped++
			continue
		}
		project := session.project
		if project == "" {
			project = "minimax"
		}
		projectSet[project] = true

		body := buildMiniMaxBody(session, imp.noteLimit())
		rec := vault.ConversationRecord{
			Client:  ClientMiniMax,
			Project: project,
			ID:      session.id,
			Title:   session.title,
			Date:    session.date,
			Tags:    []string{"minimax", "conversacion", project},
			Source:  dir,
			Content: body,
		}
		if !session.last.IsZero() {
			rec.UpdatedAt = session.last
		}
		if !opts.DryRun && v != nil {
			if err := v.MirrorConversation(rec); err != nil {
				result.Stats.Errors = append(result.Stats.Errors, err.Error())
				continue
			}
		}
		result.Stats.Conversations++
		result.Stats.Notes++
	}

	for project := range projectSet {
		result.Projects = append(result.Projects, project)
	}
	sort.Strings(result.Projects)
	result.Stats.Projects = len(result.Projects)
	result.Duration = time.Since(start)
	return result, nil
}

type minimaxSession struct {
	id       string
	title    string
	date     string
	project  string
	first    time.Time
	last     time.Time
	messages []miniMessage
}

type miniMessage struct {
	role string
	text string
	time time.Time
}

// parseMiniMaxSession reads the manifest and the messages of a session.
func parseMiniMaxSession(dir string) *minimaxSession {
	session := &minimaxSession{}
	if data, err := os.ReadFile(filepath.Join(dir, "manifest.json")); err == nil {
		var manifest minimaxManifest
		if err := json.Unmarshal(data, &manifest); err == nil {
			session.id = manifest.SessionID
			if manifest.CreatedAtMs > 0 {
				session.first = time.UnixMilli(manifest.CreatedAtMs).UTC()
			}
			if manifest.UpdatedAtMs > 0 {
				session.last = time.UnixMilli(manifest.UpdatedAtMs).UTC()
			}
		}
	}
	if session.id == "" {
		session.id = filepath.Base(dir)
	}

	file, err := os.Open(filepath.Join(dir, "messages.jsonl"))
	if err != nil {
		return session
	}
	defer file.Close()

	var pathHints []string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 512*1024), 8*1024*1024)
	for scanner.Scan() {
		var obj struct {
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Timestamp any `json:"timestamp"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &obj); err != nil {
			continue
		}
		role := obj.Message.Role
		if role != "user" && role != "assistant" {
			continue
		}
		text := rawToText(obj.Message.Content)
		if text == "" {
			continue
		}
		session.messages = append(session.messages, miniMessage{role: role, text: text})
		pathHints = append(pathHints, windowsPathRe.FindAllString(text, -1)...)
	}
	if session.first.IsZero() {
		session.first = session.last
	}
	session.project = guessProjectFromPaths(pathHints)
	session.date = "sin-fecha"
	if !session.first.IsZero() {
		session.date = session.first.Format("2006-01-02")
	}
	session.title = deriveMiniMaxTitle(session.messages)
	return session
}

// rawToText converts the content field of a message into plain text.
func rawToText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return strings.TrimSpace(text)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var b strings.Builder
		for _, block := range blocks {
			if block.Text != "" {
				b.WriteString(block.Text)
				b.WriteString("\n")
			}
		}
		return strings.TrimSpace(b.String())
	}
	return ""
}

// genericSegments are directory names that never identify a project.
var genericSegments = map[string]bool{
	"bin": true, "obj": true, "out": true, "output": true, "outputs": true,
	"temp": true, "tmp": true, "src": true, "lib": true, "docs": true, "doc": true,
	"node_modules": true, "dist": true, "build": true, "packages": true,
	"wwwroot": true, "public": true, "assets": true, "static": true, "test": true,
	"tests": true, "scripts": true, "logs": true, "cache": true, "debug": true,
	"release": true, "downloads": true, "pictures": true, "documents": true,
	"artifacts": true, "backups": true, "capturas": true, "export": true,
	"exports": true, "local": true, "memory": true, "research": true,
	"tools": true, "sin-titulo": true, "claude": true, "home": true,
	"users": true, "system32": true, "windows": true, "program files": true,
	"appdata": true, "desktop": true, "usr": true, "new": true, "old": true,
}

// guessProjectFromPaths derives a project name from the directories mentioned
// in a conversation. File names are ignored: only folder names are used.
func guessProjectFromPaths(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	counts := map[string]int{}
	for _, p := range paths {
		cleaned := strings.TrimRight(p, ".,;:)]}\"")
		segments := strings.Split(strings.TrimRight(strings.ReplaceAll(cleaned, "\\", "/"), "/"), "/")
		if len(segments) < 2 {
			continue
		}
		// Drop the file name when it looks like one.
		if strings.Contains(segments[len(segments)-1], ".") {
			segments = segments[:len(segments)-1]
		}
		for i := len(segments) - 1; i >= 0; i-- {
			segment := strings.ToLower(segments[i])
			if segment == "" || strings.Contains(segment, ":") {
				continue
			}
			if genericSegments[segment] {
				continue
			}
			counts[segment]++
			break
		}
	}
	best := ""
	bestCount := 0
	for name, count := range counts {
		if count > bestCount || (count == bestCount && name < best) {
			best = name
			bestCount = count
		}
	}
	if best == "" {
		return ""
	}
	return vault.Slugify(best)
}

func deriveMiniMaxTitle(messages []miniMessage) string {
	for _, message := range messages {
		if message.role != "user" {
			continue
		}
		line := strings.TrimSpace(strings.SplitN(message.text, "\n", 2)[0])
		if len(line) > 10 {
			return truncate(line, 80)
		}
	}
	return "Sesión de MiniMax Code"
}

func buildMiniMaxBody(session *minimaxSession, limit int) string {
	var b strings.Builder
	b.WriteString("## Sesión de MiniMax Code\n\n")
	b.WriteString("- ID: `" + session.id + "`\n")
	if !session.first.IsZero() {
		b.WriteString("- Inicio: " + session.first.Format("2006-01-02 15:04") + "\n")
	}
	if !session.last.IsZero() {
		b.WriteString("- Fin: " + session.last.Format("2006-01-02 15:04") + "\n")
	}
	b.WriteString("\n")

	for _, message := range session.messages {
		who := "Usuario"
		if message.role == "assistant" {
			who = "Asistente"
		}
		b.WriteString("### " + who + "\n\n")
		b.WriteString(truncate(message.text, 3000))
		b.WriteString("\n\n")
	}
	out := b.String()
	if limit > 0 && len(out) > limit {
		out = out[:limit] + "\n\n_(nota truncada)_\n"
	}
	return out
}
