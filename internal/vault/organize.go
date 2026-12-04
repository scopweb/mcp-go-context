package vault

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// WriteProjectIndex regenerates the index note of a project. It is the
// entry point of the project inside the vault.
func (v *Vault) WriteProjectIndex(project string) error {
	return v.WriteProjectIndexes([]string{project})
}

// WriteProjectIndexes regenerates the index notes of several projects with a
// single scan of the vault. The index links every note of the project, so a
// conversation imported without a refreshed index stays an orphan.
func (v *Vault) WriteProjectIndexes(projects []string) error {
	if len(projects) == 0 {
		return nil
	}
	// The notes are read again from the disk: the index of a long running
	// process may be older than the notes written by another one.
	v.idx.ForceRefresh(v.root)
	// The index notes are written in batch mode: every note written persists
	// the search index, and persisting it once per project made the sync of a
	// vault with a hundred projects quadratic.
	return v.Batch(func() error {
		for _, project := range projects {
			if err := v.writeProjectIndex(project); err != nil {
				return err
			}
		}
		return nil
	})
}

// writeProjectIndex writes the index note of one project.
func (v *Vault) writeProjectIndex(project string) error {
	notes := v.listNotes(Filter{Project: project, Limit: 500})
	sections := map[string][]*Note{}
	for _, note := range notes {
		key := note.Meta.Type
		if key == "" {
			key = TypeNote
		}
		if key == TypeIndex {
			continue
		}
		sections[key] = append(sections[key], note)
	}

	var body strings.Builder
	body.WriteString("# " + project + "\n\n")
	body.WriteString("> Índice generado automáticamente. Última actualización: " + time.Now().Format("2006-01-02 15:04") + "\n\n")

	order := []string{TypeHandoff, TypeDecision, TypeMemory, TypeConversation, TypePreference}
	titles := map[string]string{
		TypeHandoff:      "Handoffs",
		TypeDecision:     "Decisiones",
		TypeMemory:       "Memoria",
		TypeConversation: "Conversaciones",
		TypePreference:   "Preferencias",
		TypeNote:         "Notas",
	}
	for _, section := range order {
		items := sections[section]
		if len(items) == 0 {
			continue
		}
		body.WriteString("## " + titles[section] + " (" + fmt.Sprint(len(items)) + ")\n\n")
		for _, note := range items {
			body.WriteString("- [[" + strings.TrimSuffix(note.Path, ".md") + "]] — " + summarize(note, 120) + "\n")
		}
		body.WriteString("\n")
	}
	if len(sections[TypeNote]) > 0 {
		body.WriteString("## " + titles[TypeNote] + " (" + fmt.Sprint(len(sections[TypeNote])) + ")\n\n")
		for _, note := range sections[TypeNote] {
			body.WriteString("- [[" + strings.TrimSuffix(note.Path, ".md") + "]] — " + summarize(note, 120) + "\n")
		}
		body.WriteString("\n")
	}

	meta := Meta{
		ID:      "index:" + safeSegment(project),
		Title:   project,
		Type:    TypeIndex,
		Project: project,
		Source:  "mcp-vault",
		Tags:    []string{"indice"},
	}
	note := &Note{Meta: meta, Body: body.String()}
	return v.Write(ProjectIndexPath(project), note)
}

// WriteHome regenerates the Inicio note of the vault with global statistics.
func (v *Vault) WriteHome() error {
	stats, err := v.Stats()
	if err != nil {
		return err
	}
	projects, err := v.List(Filter{Type: TypeIndex, Limit: 200})
	if err != nil {
		return err
	}
	recent, err := v.List(Filter{Limit: 15})
	if err != nil {
		return err
	}

	var body strings.Builder
	body.WriteString("# Inicio\n\n")
	body.WriteString("Bóveda de memoria compartida entre Claude Desktop, Claude Code, OpenCode y MiniMax Code.\n\n")
	body.WriteString(fmt.Sprintf("- Notas: **%d**\n- Proyectos: **%d**\n- Tipos: %s\n- Actualizado: %s\n\n",
		stats.Notes, len(projects), formatCounts(stats.ByType), time.Now().Format("2006-01-02 15:04")))

	body.WriteString("## Proyectos\n\n")
	if len(projects) == 0 {
		body.WriteString("_Sin proyectos todavía._\n\n")
	} else {
		sort.Slice(projects, func(i, j int) bool { return projects[i].Path < projects[j].Path })
		for _, project := range projects {
			body.WriteString("- [[" + strings.TrimSuffix(project.Path, ".md") + "]]\n")
		}
		body.WriteString("\n")
	}

	body.WriteString("## Notas recientes\n\n")
	for _, note := range recent {
		body.WriteString("- [[" + strings.TrimSuffix(note.Path, ".md") + "]] — " + summarize(note, 100) + "\n")
	}
	body.WriteString("\n")

	meta := Meta{
		ID:     "home",
		Title:  "Inicio",
		Type:   TypeIndex,
		Source: "mcp-vault",
		Tags:   []string{"indice", "inicio"},
	}
	note := &Note{Meta: meta, Body: body.String()}
	return v.Write("Inicio.md", note)
}

// ManualText is the human readable description of how the vault works.
const ManualText = `# Manual de la bóveda

Esta bóveda es la memoria compartida entre **Claude Desktop**, **Claude Code**, **OpenCode** y **MiniMax Code**.
Todo es Markdown plano con ` + "`frontmatter`" + ` YAML, así que puedes abrirla con Obsidian, Typora, VS Code o cualquier editor.

## Estructura

| Carpeta | Contenido |
|---|---|
| ` + "`00-Inbox`" + ` | Entrada sin clasificar. |
| ` + "`10-Proyectos/<proyecto>/`" + ` | Memoria, decisiones y handoffs de cada proyecto. |
| ` + "`20-Conversaciones/<cliente>/<proyecto>/`" + ` | Conversaciones importadas de cada aplicación. |
| ` + "`30-Personas/`" + ` | Preferencias y contexto personal. |
| ` + "`90-Plantillas/`" + ` | Plantillas reutilizables. |
| ` + "`99-Archivo/`" + ` | Notas retiradas. |
| ` + "`.mcp/`" + ` | Índice de búsqueda y bloqueo entre procesos (invisible en Obsidian). |

## Cómo se escribe

- ` + "`remember-conversation`" + ` y ` + "`save-decision`" + ` escriben **a la vez** en la memoria JSON y en una nota de la bóveda.
- ` + "`save-handoff`" + ` escribe el estado de trabajo en ` + "`10-Proyectos/<proyecto>/Handoffs/`" + `.
- Los importadores (` + "`import-claude-code`" + `, ` + "`import-claude-desktop`" + `, ` + "`import-minimax`" + `) crean notas de conversación.

## Búsqueda

` + "`vault-search`" + ` usa un índice invertido local (BM25) con pesos por campo: título > etiquetas > encabezados > cuerpo.
Filtra por ` + "`type`" + `, ` + "`project`" + `, ` + "`tag`" + `, ` + "`client`" + ` y ` + "`since`" + `.

## Enlaces

Usa ` + "`[[Ruta/De/La/Nota]]`" + ` para enlazar. ` + "`vault-backlinks`" + ` devuelve quién enlaza a una nota y ` + "`vault-orphans`" + ` las que no tienen enlaces entrantes.
`

// WriteManual creates or refreshes the Manual note.
func (v *Vault) WriteManual() error {
	meta := Meta{
		ID:     "manual",
		Title:  "Manual",
		Type:   TypeNote,
		Source: "mcp-vault",
		Tags:   []string{"manual"},
	}
	note := &Note{Meta: meta, Body: ManualText}
	return v.Write("Manual.md", note)
}

// EnsureStructure creates the base notes and the folder skeleton.
func (v *Vault) EnsureStructure() error {
	if err := v.ensureLayout(); err != nil {
		return err
	}
	if !v.Exists("Manual.md") {
		if err := v.WriteManual(); err != nil {
			return err
		}
	}
	if !v.Exists("Inicio.md") {
		if err := v.WriteHome(); err != nil {
			return err
		}
	}
	return nil
}

func summarize(note *Note, max int) string {
	text := strings.TrimSpace(note.Body)
	text = strings.ReplaceAll(text, "\n", " ")
	for _, marker := range []string{"## Contenido", "## Objetivo", "## Inicio", "## Resumen"} {
		if idx := strings.Index(text, marker); idx >= 0 {
			text = strings.TrimSpace(text[idx+len(marker):])
			break
		}
	}
	text = strings.TrimLeft(text, "#>- \n")
	// The brackets of the wikilinks are removed before truncating: a summary
	// cut in the middle of a link would leave a malformed one behind.
	text = strings.ReplaceAll(text, "[[", "")
	text = strings.ReplaceAll(text, "]]", "")
	if len(text) > max {
		return strings.TrimSpace(text[:max]) + "…"
	}
	return text
}

func formatCounts(counts map[string]int) string {
	if len(counts) == 0 {
		return "-"
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s (%d)", k, counts[k]))
	}
	return strings.Join(parts, ", ")
}
