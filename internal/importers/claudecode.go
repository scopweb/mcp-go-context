package importers

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/memory"
	"github.com/scopweb/mcp-go-context/internal/vault"
)

// ClientClaudeCode identifies the Claude Code importer.
const ClientClaudeCode = "claude-code"

// claudeCodeSession is the distilled content of one Claude Code transcript.
type claudeCodeSession struct {
	SessionID  string
	Title      string
	CWD        string
	Version    string
	First      time.Time
	Last       time.Time
	Users      []chatMessage
	Assistants []chatMessage
	Tools      map[string]int
	ToolOrder  []string
	Summary    string
	Sidechains int
}

type chatMessage struct {
	Text string
	Time time.Time
}

// ImportClaudeCode imports the memory of Claude Code into the vault.
//
// It reads the transcripts of ~/.claude/projects, the auto memory files
// Claude Code writes next to them and the global instruction file.
func ImportClaudeCode(v *vault.Vault, mem MemorySink, opts Options) (*Result, error) {
	opts = defaultOptions(opts)
	start := time.Now()
	imp := New(v, mem, opts)

	home, _ := os.UserHomeDir()
	root := opts.Root
	if root == "" {
		root = filepath.Join(home, ".claude", "projects")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", root, err)
	}

	result := &Result{Client: ClientClaudeCode}
	projectSet := map[string]bool{}

	if v != nil && !opts.DryRun {
		v.BeginBatch()
		defer v.EndBatch()
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		encoded := entry.Name()
		if opts.Project != "" && !strings.Contains(strings.ToLower(encoded), strings.ToLower(opts.Project)) {
			continue
		}

		project, _ := imp.projectFromDir(dir, encoded)
		if project == "" {
			continue
		}
		projectSet[project] = true

		if opts.IncludeMem {
			imp.importAutoMemory(dir, project, result)
		}
		if opts.IncludeConv {
			imp.importSessions(dir, project, result)
		}
	}

	// The global instruction file only belongs to the default source root.
	if opts.Root == "" {
		imp.importGlobalInstructions(home, result)
	}

	for project := range projectSet {
		result.Projects = append(result.Projects, project)
	}
	sort.Strings(result.Projects)
	result.Stats.Projects = len(result.Projects)
	result.Duration = time.Since(start)
	return result, nil
}

// projectFromDir resolves the project slug of a Claude Code folder. The
// folder name is a lossy encoding of the working directory, so the real path
// is read from the transcripts when possible.
func (i *Importer) projectFromDir(dir, encoded string) (string, string) {
	sessions, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	sort.Strings(sessions)
	for _, session := range sessions {
		cwd := readCWDFromSession(session)
		if cwd != "" {
			return projectSlug(cwd), cwd
		}
	}
	decoded := decodeClaudeDir(encoded)
	return projectSlug(decoded), decoded
}

// decodeClaudeDir reverses Claude Code folder name encoding.
func decodeClaudeDir(encoded string) string {
	decoded := strings.ReplaceAll(encoded, "-", "/")
	decoded = strings.ReplaceAll(decoded, "//", "/")
	decoded = strings.ReplaceAll(decoded, "/_", "/")
	return decoded
}

// readCWDFromSession returns the first working directory found in a transcript.
func readCWDFromSession(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 256*1024), 4*1024*1024)
	for scanner.Scan() {
		var obj map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &obj); err != nil {
			continue
		}
		if cwd, ok := obj["cwd"].(string); ok && cwd != "" {
			return cwd
		}
	}
	return ""
}

// importAutoMemory imports the memory files Claude Code writes itself.
func (i *Importer) importAutoMemory(dir, project string, result *Result) {
	memDir := filepath.Join(dir, "memory")
	entries, err := os.ReadDir(memDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".md") {
			continue
		}
		path := filepath.Join(memDir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			result.Stats.Errors = append(result.Stats.Errors, "auto-memory "+path+": "+err.Error())
			continue
		}
		content := strings.TrimSpace(string(data))
		if len(content) < 20 {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".md")
		key := "cc-" + sanitizeKey(project) + "-" + sanitizeKey(name)

		rec := memory.MirrorRecord{
			Key:       key,
			Content:   content,
			Project:   project,
			Tags:      []string{"claude-code", "auto-memory", project},
			Timestamp: time.Now().UTC(),
		}
		if !i.Opts.DryRun && i.Vault != nil {
			if err := i.Vault.MirrorMemory(rec); err != nil {
				result.Stats.Errors = append(result.Stats.Errors, "vault "+path+": "+err.Error())
			}
		}
		if !i.Opts.DryRun && i.Memory != nil {
			if err := i.Memory.StoreForProject(project, key, content, rec.Tags, "", "", nil); err != nil {
				result.Stats.Errors = append(result.Stats.Errors, "memory "+key+": "+err.Error())
			} else {
				result.Stats.Memories++
			}
		}
		result.Stats.Notes++
	}
}

// importSessions imports the transcripts of a project folder.
func (i *Importer) importSessions(dir, project string, result *Result) {
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	sort.Slice(files, func(a, b int) bool {
		infoA, errA := os.Stat(files[a])
		infoB, errB := os.Stat(files[b])
		if errA != nil || errB != nil {
			return files[a] < files[b]
		}
		return infoA.ModTime().After(infoB.ModTime())
	})
	if i.Opts.MaxSessions > 0 && len(files) > i.Opts.MaxSessions {
		files = files[:i.Opts.MaxSessions]
	}

	for _, file := range files {
		session := parseClaudeCodeSession(file)
		if session == nil || (len(session.Users) == 0 && len(session.Assistants) == 0) {
			result.Stats.Skipped++
			continue
		}
		if !i.Opts.Since.IsZero() && !session.Last.IsZero() && session.Last.Before(i.Opts.Since) {
			result.Stats.Skipped++
			continue
		}
		title := session.Title
		if title == "" {
			title = deriveSessionTitle(session)
		}
		date := sessionDate(session)
		body := buildClaudeCodeBody(session, i.noteLimit())

		rec := vault.ConversationRecord{
			Client:  ClientClaudeCode,
			Project: project,
			ID:      session.SessionID,
			Title:   title,
			Date:    date,
			Tags:    []string{"claude-code", "conversacion", project},
			Source:  file,
			Content: body,
		}
		if !session.Last.IsZero() {
			rec.UpdatedAt = session.Last
		}
		if !i.Opts.DryRun && i.Vault != nil {
			if err := i.Vault.MirrorConversation(rec); err != nil {
				result.Stats.Errors = append(result.Stats.Errors, "vault "+file+": "+err.Error())
				continue
			}
		}
		result.Stats.Conversations++
		result.Stats.Notes++
		result.Paths = append(result.Paths, vault.ConversationNotePath(ClientClaudeCode, project, date, session.SessionID))
	}
}

// parseClaudeCodeSession reads one Claude Code transcript.
func parseClaudeCodeSession(path string) *claudeCodeSession {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()

	session := &claudeCodeSession{Tools: map[string]int{}}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal(line, &obj); err != nil {
			continue
		}
		typ, _ := obj["type"].(string)
		timestamp := parseTimestamp(obj["timestamp"])

		switch typ {
		case "ai-title":
			if title, ok := obj["aiTitle"].(string); ok && title != "" {
				session.Title = title
			}
		case "summary":
			if summary, ok := obj["summary"].(string); ok && summary != "" {
				session.Summary = summary
			}
		case "session-owner", "file-history-snapshot", "queue-operation", "tools-used",
			"attachment", "last-prompt", "api-request", "api-request-shape",
			"api-request-blob", "data-flow-records", "atis-latch":
			continue
		case "user":
			if isMeta, _ := obj["isMeta"].(bool); isMeta {
				continue
			}
			text := extractText(obj["message"])
			if text != "" {
				session.Users = append(session.Users, chatMessage{Text: text, Time: timestamp})
			}
		case "assistant":
			if isSide, _ := obj["isSidechain"].(bool); isSide {
				session.Sidechains++
			}
			text, tools := extractTextAndTools(obj["message"])
			if text != "" {
				session.Assistants = append(session.Assistants, chatMessage{Text: text, Time: timestamp})
			}
			for _, tool := range tools {
				if session.Tools[tool] == 0 {
					session.ToolOrder = append(session.ToolOrder, tool)
				}
				session.Tools[tool]++
			}
		}

		if session.SessionID == "" {
			if id, ok := obj["sessionId"].(string); ok {
				session.SessionID = id
			}
		}
		if session.CWD == "" {
			if cwd, ok := obj["cwd"].(string); ok {
				session.CWD = cwd
			}
		}
		if session.Version == "" {
			if v, ok := obj["version"].(string); ok {
				session.Version = v
			}
		}
		if !timestamp.IsZero() {
			if session.First.IsZero() || timestamp.Before(session.First) {
				session.First = timestamp
			}
			if timestamp.After(session.Last) {
				session.Last = timestamp
			}
		}
	}
	if session.SessionID == "" {
		base := filepath.Base(path)
		session.SessionID = strings.TrimSuffix(base, ".jsonl")
	}
	return session
}

// extractText pulls the plain text of a message payload.
func extractText(message any) string {
	text, _ := extractTextAndTools(message)
	return text
}

// extractTextAndTools pulls the text blocks and the tool names of a message.
func extractTextAndTools(message any) (string, []string) {
	msg, ok := message.(map[string]any)
	if !ok {
		if s, ok := message.(string); ok {
			return strings.TrimSpace(s), nil
		}
		return "", nil
	}
	content, ok := msg["content"]
	if !ok {
		return "", nil
	}
	var text strings.Builder
	var tools []string
	switch typed := content.(type) {
	case string:
		text.WriteString(typed)
	case []any:
		for _, block := range typed {
			bm, ok := block.(map[string]any)
			if !ok {
				continue
			}
			blockType, _ := bm["type"].(string)
			switch blockType {
			case "text":
				if t, ok := bm["text"].(string); ok {
					text.WriteString(t)
					text.WriteString("\n")
				}
			case "tool_use":
				if name, ok := bm["name"].(string); ok {
					tools = append(tools, name)
				}
			case "tool_result":
				continue
			}
		}
	}
	return strings.TrimSpace(text.String()), tools
}

func parseTimestamp(value any) time.Time {
	switch t := value.(type) {
	case string:
		if parsed, err := time.Parse(time.RFC3339Nano, t); err == nil {
			return parsed.UTC()
		}
	case float64:
		return time.UnixMilli(int64(t)).UTC()
	}
	return time.Time{}
}

func sessionDate(session *claudeCodeSession) string {
	when := session.First
	if when.IsZero() {
		when = session.Last
	}
	if when.IsZero() {
		return "sin-fecha"
	}
	return when.Format("2006-01-02")
}

func deriveSessionTitle(session *claudeCodeSession) string {
	for _, msg := range session.Users {
		line := strings.TrimSpace(strings.SplitN(msg.Text, "\n", 2)[0])
		if len(line) > 10 {
			return truncate(line, 80)
		}
	}
	return "Sesión " + session.SessionID[:min(8, len(session.SessionID))]
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// buildClaudeCodeBody renders the markdown body of a conversation note.
func buildClaudeCodeBody(session *claudeCodeSession, limit int) string {
	var b strings.Builder
	b.WriteString("## Sesión\n\n")
	if session.CWD != "" {
		b.WriteString("- Directorio: `" + session.CWD + "`\n")
	}
	if session.Version != "" {
		b.WriteString("- Versión de Claude Code: " + session.Version + "\n")
	}
	if !session.First.IsZero() {
		b.WriteString("- Inicio: " + session.First.Format("2006-01-02 15:04") + "\n")
	}
	if !session.Last.IsZero() {
		b.WriteString("- Fin: " + session.Last.Format("2006-01-02 15:04") + "\n")
	}
	b.WriteString("- ID: `" + session.SessionID + "`\n")
	if session.Sidechains > 0 {
		b.WriteString("- Subcadenas Laterales: " + fmt.Sprint(session.Sidechains) + "\n")
	}
	b.WriteString("\n")

	if session.Summary != "" {
		b.WriteString("## Resumen de la sesión\n\n")
		b.WriteString(truncate(session.Summary, 4000))
		b.WriteString("\n\n")
	}

	if len(session.Tools) > 0 {
		b.WriteString("## Herramientas utilizadas\n\n")
		for _, name := range session.ToolOrder {
			b.WriteString("- " + name + " (" + fmt.Sprint(session.Tools[name]) + ")\n")
		}
		b.WriteString("\n")
	}

	if len(session.Users) > 0 {
		b.WriteString("## Peticiones del usuario\n\n")
		for _, msg := range session.Users {
			writeMessage(&b, "Usuario", msg)
		}
	}

	if len(session.Assistants) > 0 {
		b.WriteString("## Respuestas del asistente\n\n")
		for _, msg := range session.Assistants {
			writeMessage(&b, "Asistente", msg)
		}
	}

	out := b.String()
	if limit > 0 && len(out) > limit {
		out = out[:limit] + "\n\n_(nota truncada)_\n"
	}
	return out
}

func writeMessage(b *strings.Builder, who string, msg chatMessage) {
	stamp := ""
	if !msg.Time.IsZero() {
		stamp = " · " + msg.Time.Format("2006-01-02 15:04")
	}
	b.WriteString("### " + who + stamp + "\n\n")
	b.WriteString(truncate(msg.Text, 3000))
	b.WriteString("\n\n")
}

// importGlobalInstructions imports the global Claude Code instruction file and
// the prompt history as a searchable note.
func (i *Importer) importGlobalInstructions(home string, result *Result) {
	path := filepath.Join(home, ".claude", "CLAUDE.md")
	data, err := os.ReadFile(path)
	if err != nil || len(strings.TrimSpace(string(data))) < 20 {
		return
	}
	content := "# Instrucciones globales de Claude Code\n\n" + strings.TrimSpace(string(data))
	rec := vault.ConversationRecord{
		Client:  ClientClaudeCode,
		Project: "global",
		ID:      "claude-code-global-instructions",
		Title:   "Instrucciones globales de Claude Code",
		Date:    time.Now().Format("2006-01-02"),
		Tags:    []string{"claude-code", "preferencias", "instrucciones"},
		Source:  path,
		Content: content,
	}
	if !i.Opts.DryRun && i.Vault != nil {
		if err := i.Vault.MirrorConversation(rec); err == nil {
			result.Stats.Notes++
			result.Stats.Preferences++
		}
	}
}
