package importers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/vault"
)

// ClientClaudeDesktop identifies the Claude Desktop importer.
const ClientClaudeDesktop = "claude-desktop"

// desktopSession is the metadata Claude Desktop stores for a local session.
type desktopSession struct {
	SessionID       string   `json:"sessionId"`
	CLISessionID    string   `json:"cliSessionId"`
	CWD             string   `json:"cwd"`
	OriginCWD       string   `json:"originCwd"`
	WorktreePath    string   `json:"worktreePath"`
	CreatedAt       int64    `json:"createdAt"`
	LastActivityAt  int64    `json:"lastActivityAt"`
	Model           string   `json:"model"`
	Title           string   `json:"title"`
	InitialMessage  string   `json:"initialMessage"`
	SystemPrompt    string   `json:"systemPrompt"`
	AccountName     string   `json:"accountName"`
	IsArchived      bool     `json:"isArchived"`
	SlashCommands   []string `json:"slashCommands"`
	Project         string   `json:"project"`
	ProcessName     string   `json:"processName"`
	SourcePath      string   `json:"-"`
	UserPreferences string   `json:"-"`
}

var preferencesRe = regexp.MustCompile(`(?s)<user_preferences>(.*?)</user_preferences>`)

// ImportClaudeDesktop imports the memory of Claude Desktop into the vault.
//
// Three sources are used: the local session metadata (titles, working
// directory, model and the user preferences embedded in the system prompt),
// the MCP server configuration and, when the user points at one, the official
// export file with the full conversations.
func ImportClaudeDesktop(v *vault.Vault, mem MemorySink, opts Options) (*Result, error) {
	opts = defaultOptions(opts)
	start := time.Now()
	imp := New(v, mem, opts)

	appData := os.Getenv("APPDATA")
	if appData == "" {
		home, _ := os.UserHomeDir()
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	desktopRoot := filepath.Join(appData, "Claude")

	result := &Result{Client: ClientClaudeDesktop}
	projectSet := map[string]bool{}
	preferences := map[string]string{}

	if v != nil && !opts.DryRun {
		v.BeginBatch()
		defer v.EndBatch()
	}

	// 1. Local sessions metadata.
	sessions := collectDesktopSessions(desktopRoot)
	for _, session := range sessions {
		project := session.Project
		if project == "" {
			project = projectSlug(firstNonEmpty(session.OriginCWD, session.CWD))
		}
		projectSet[project] = true

		if session.UserPreferences != "" {
			preferences[project] = session.UserPreferences
		}

		body := buildDesktopBody(session)
		rec := vault.ConversationRecord{
			Client:  ClientClaudeDesktop,
			Project: project,
			ID:      session.SessionID,
			Title:   desktopTitle(session),
			Date:    desktopDate(session),
			Tags:    []string{"claude-desktop", "conversacion", project},
			Source:  session.SourcePath,
			Content: body,
		}
		if session.LastActivityAt > 0 {
			rec.UpdatedAt = time.UnixMilli(session.LastActivityAt).UTC()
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

	// 2. User preferences extracted from the system prompt.
	for project, prefs := range preferences {
		note := &vault.Note{
			Meta: vault.Meta{
				ID:      "preference:claude-desktop:" + sanitizeKey(project),
				Title:   "Preferencias de trabajo (" + project + ")",
				Type:    vault.TypePreference,
				Project: project,
				Client:  ClientClaudeDesktop,
				Source:  "claude-desktop",
				Tags:    []string{"preferencias", "claude-desktop", project},
			},
			Body: "# Preferencias de trabajo\n\n" + strings.TrimSpace(prefs),
		}
		if !opts.DryRun && v != nil {
			if err := v.Write(vault.PreferenceNotePath("preferencias-"+project), note); err != nil {
				result.Stats.Errors = append(result.Stats.Errors, err.Error())
				continue
			}
		}
		result.Stats.Preferences++
		result.Stats.Notes++
	}

	// 3. MCP server configuration.
	imp.importDesktopConfig(desktopRoot, result)

	// 4. Official export (optional, when the user points to it).
	if opts.Root != "" {
		if err := imp.importExport(opts.Root, result); err != nil {
			result.Stats.Errors = append(result.Stats.Errors, err.Error())
		}
	}

	for project := range projectSet {
		result.Projects = append(result.Projects, project)
	}
	sort.Strings(result.Projects)
	result.Stats.Projects = len(result.Projects)
	result.Duration = time.Since(start)
	return result, nil
}

// collectDesktopSessions reads every local session file of Claude Desktop.
func collectDesktopSessions(desktopRoot string) []*desktopSession {
	candidates := []string{
		filepath.Join(desktopRoot, "local-agent-mode-sessions"),
		filepath.Join(desktopRoot, "claude-code-sessions"),
	}
	var out []*desktopSession
	for _, dir := range candidates {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() || !strings.EqualFold(filepath.Ext(d.Name()), ".json") {
				return nil
			}
			if !strings.HasPrefix(d.Name(), "local_") {
				return nil
			}
			data, readErr := os.ReadFile(p)
			if readErr != nil {
				return nil
			}
			var session desktopSession
			if err := json.Unmarshal(data, &session); err != nil {
				return nil
			}
			if session.SessionID == "" {
				return nil
			}
			session.SourcePath = p
			if match := preferencesRe.FindStringSubmatch(session.SystemPrompt); len(match) == 2 {
				session.UserPreferences = strings.TrimSpace(match[1])
			}
			out = append(out, &session)
			return nil
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out
}

func desktopTitle(session *desktopSession) string {
	if session.Title != "" {
		return session.Title
	}
	if session.InitialMessage != "" {
		return truncate(strings.SplitN(session.InitialMessage, "\n", 2)[0], 80)
	}
	return "Sesión " + session.SessionID
}

func desktopDate(session *desktopSession) string {
	ms := session.CreatedAt
	if ms == 0 {
		ms = session.LastActivityAt
	}
	if ms == 0 {
		return "sin-fecha"
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02")
}

func buildDesktopBody(session *desktopSession) string {
	var b strings.Builder
	b.WriteString("## Sesión de Claude Desktop\n\n")
	if session.CWD != "" {
		b.WriteString("- Directorio: `" + session.CWD + "`\n")
	}
	if session.OriginCWD != "" {
		b.WriteString("- Directorio de origen: `" + session.OriginCWD + "`\n")
	}
	if session.WorktreePath != "" {
		b.WriteString("- Worktree: `" + session.WorktreePath + "`\n")
	}
	if session.Model != "" {
		b.WriteString("- Modelo: " + session.Model + "\n")
	}
	if session.CreatedAt > 0 {
		b.WriteString("- Creada: " + time.UnixMilli(session.CreatedAt).UTC().Format("2006-01-02 15:04") + "\n")
	}
	if session.LastActivityAt > 0 {
		b.WriteString("- Última actividad: " + time.UnixMilli(session.LastActivityAt).UTC().Format("2006-01-02 15:04") + "\n")
	}
	if session.AccountName != "" {
		b.WriteString("- Cuenta: " + session.AccountName + "\n")
	}
	b.WriteString("- ID: `" + session.SessionID + "`\n")
	b.WriteString("\n")

	if session.InitialMessage != "" {
		b.WriteString("## Petición inicial\n\n")
		b.WriteString(truncate(session.InitialMessage, 4000))
		b.WriteString("\n\n")
	}
	if len(session.SlashCommands) > 0 {
		b.WriteString("## Comandos slash utilizados\n\n")
		for _, cmd := range session.SlashCommands {
			b.WriteString("- " + cmd + "\n")
		}
		b.WriteString("\n")
	}
	if session.UserPreferences != "" {
		b.WriteString("## Preferencias del usuario\n\n")
		b.WriteString(truncate(session.UserPreferences, 4000))
		b.WriteString("\n\n")
	}
	return b.String()
}

// importDesktopConfig stores the MCP server inventory of Claude Desktop.
func (i *Importer) importDesktopConfig(desktopRoot string, result *Result) {
	path := filepath.Join(desktopRoot, "claude_desktop_config.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return
	}
	if len(cfg.MCPServers) == 0 {
		return
	}
	var b strings.Builder
	b.WriteString("## Servidores MCP configurados\n\n")
	names := make([]string, 0, len(cfg.MCPServers))
	for name := range cfg.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		server := cfg.MCPServers[name]
		b.WriteString("- **" + name + "** → `" + server.Command + "`")
		if len(server.Args) > 0 {
			b.WriteString(" " + strings.Join(server.Args, " "))
		}
		b.WriteString("\n")
	}
	rec := vault.ConversationRecord{
		Client:  ClientClaudeDesktop,
		Project: "global",
		ID:      "claude-desktop-mcp-config",
		Title:   "Configuración MCP de Claude Desktop",
		Date:    time.Now().Format("2006-01-02"),
		Tags:    []string{"claude-desktop", "configuracion"},
		Source:  path,
		Content: "# Configuración de Claude Desktop\n\n" + b.String(),
	}
	if !i.Opts.DryRun && i.Vault != nil {
		if err := i.Vault.MirrorConversation(rec); err == nil {
			result.Stats.Notes++
		}
	}
}

// exportConversation is one entry of the Claude export file.
type exportConversation struct {
	Name         string `json:"name"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
	Project      string `json:"project"`
	ChatMessages []struct {
		Sender    string `json:"sender"`
		Text      string `json:"text"`
		CreatedAt string `json:"created_at"`
	} `json:"chat_messages"`
}

// importExport reads an official Claude export (file or folder).
func (i *Importer) importExport(source string, result *Result) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	var files []string
	if info.IsDir() {
		_ = filepath.WalkDir(source, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if strings.EqualFold(filepath.Ext(d.Name()), ".json") {
				files = append(files, p)
			}
			return nil
		})
	} else {
		files = []string{source}
	}
	sort.Strings(files)

	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var conversations []exportConversation
		if err := json.Unmarshal(data, &conversations); err != nil {
			var wrapper struct {
				Conversations []exportConversation `json:"conversations"`
			}
			if err := json.Unmarshal(data, &wrapper); err != nil {
				continue
			}
			conversations = wrapper.Conversations
		}
		if len(conversations) == 0 {
			continue
		}
		for index, conversation := range conversations {
			project := projectSlug(conversation.Project)
			if conversation.Project == "" {
				project = "general"
			}
			var b strings.Builder
			b.WriteString("## Conversación exportada\n\n")
			if conversation.CreatedAt != "" {
				b.WriteString("- Creada: " + conversation.CreatedAt + "\n")
			}
			if conversation.UpdatedAt != "" {
				b.WriteString("- Actualizada: " + conversation.UpdatedAt + "\n")
			}
			b.WriteString("\n")
			for _, message := range conversation.ChatMessages {
				who := "Usuario"
				if message.Sender == "assistant" {
					who = "Asistente"
				}
				b.WriteString("### " + who + "\n\n")
				b.WriteString(truncate(message.Text, 3000))
				b.WriteString("\n\n")
			}
			title := conversation.Name
			if title == "" {
				title = "Conversación exportada"
			}
			rec := vault.ConversationRecord{
				Client:  ClientClaudeDesktop,
				Project: project,
				ID:      fmt.Sprintf("export-%d-%s", index, sanitizeKey(title)),
				Title:   title,
				Date:    time.Now().Format("2006-01-02"),
				Tags:    []string{"claude-desktop", "export", project},
				Source:  file,
				Content: b.String(),
			}
			if !i.Opts.DryRun && i.Vault != nil {
				if err := i.Vault.MirrorConversation(rec); err != nil {
					result.Stats.Errors = append(result.Stats.Errors, err.Error())
					continue
				}
			}
			result.Stats.Conversations++
			result.Stats.Notes++
		}
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
