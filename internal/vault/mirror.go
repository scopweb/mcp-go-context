package vault

import (
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/continuity"
	"github.com/scopweb/mcp-go-context/internal/memory"
)

// Mirror implements memory.Mirror: every stored memory also becomes a
// readable note of the vault.

// Path helpers -------------------------------------------------------------

// MemoryNotePath returns the vault path of a memory note.
func MemoryNotePath(project, key string) string {
	return path.Join(FolderProjects, safeSegment(project), "Memoria", Slugify(key)+".md")
}

// DecisionNotePath returns the vault path of a decision note.
func DecisionNotePath(project, key string) string {
	return path.Join(FolderProjects, safeSegment(project), "Decisiones", Slugify(key)+".md")
}

// HandoffNotePath returns the vault path of a handoff note.
func HandoffNotePath(project, id string) string {
	return path.Join(FolderProjects, safeSegment(project), "Handoffs", Slugify(id)+".md")
}

// ConversationNotePath returns the vault path of an imported conversation.
func ConversationNotePath(client, project, date, id string) string {
	name := date + "-" + Slugify(id)
	return path.Join(FolderConversations, safeSegment(client), safeSegment(project), name+".md")
}

// PreferenceNotePath returns the vault path of a user preference note.
func PreferenceNotePath(name string) string {
	return path.Join(FolderPeople, "Preferencias", Slugify(name)+".md")
}

// ProjectIndexPath returns the vault path of a project index note.
func ProjectIndexPath(project string) string {
	return path.Join(FolderProjects, safeSegment(project), "Indice.md")
}

func safeSegment(s string) string {
	cleaned := Slugify(s)
	if cleaned == "" {
		return "sin-proyecto"
	}
	return cleaned
}

// Mirroring ----------------------------------------------------------------

// MirrorMemory writes (or updates) the note that mirrors a memory.
func (v *Vault) MirrorMemory(rec memory.MirrorRecord) error {
	isDecision := rec.DecisionType != ""
	notePath := MemoryNotePath(rec.Project, rec.Key)
	if isDecision {
		notePath = DecisionNotePath(rec.Project, rec.Key)
	}

	// The note links to the index of the project, so it has to exist.
	if err := v.ensureProjectIndex(rec.Project); err != nil {
		return err
	}

	meta := Meta{
		ID:      "memory:" + safeSegment(rec.Project) + ":" + rec.Key,
		Title:   rec.Key,
		Type:    TypeMemory,
		Project: rec.Project,
		Source:  "mcp-memory",
		Tags:    dedupeTags(rec.Tags, isDecision),
	}
	if isDecision {
		meta.Type = TypeDecision
	}
	meta.Promoted = rec.Promoted

	var body strings.Builder
	body.WriteString("## Contenido\n\n")
	body.WriteString(strings.TrimSpace(rec.Content))
	body.WriteString("\n")
	if rec.DecisionType != "" {
		body.WriteString("\n## Tipo de decisión\n\n")
		body.WriteString(rec.DecisionType)
		body.WriteString("\n")
	}
	if strings.TrimSpace(rec.Reason) != "" {
		body.WriteString("\n## Motivo\n\n")
		body.WriteString(strings.TrimSpace(rec.Reason))
		body.WriteString("\n")
	}
	if len(rec.Alternatives) > 0 {
		body.WriteString("\n## Alternativas consideradas\n\n")
		for _, alt := range rec.Alternatives {
			body.WriteString("- " + strings.TrimSpace(alt) + "\n")
		}
	}
	if len(rec.RelatedNotes) > 0 {
		body.WriteString("\n## Relacionado\n\n")
		for _, rel := range rec.RelatedNotes {
			body.WriteString("- [[" + strings.TrimSuffix(relatedNotePath(rel), ".md") + "]]\n")
		}
	}
	body.WriteString("\n## Enlaces\n\n")
	body.WriteString("- [[" + strings.TrimSuffix(ProjectIndexPath(rec.Project), ".md") + "]]\n")

	note := &Note{Meta: meta, Body: body.String()}
	return v.Write(notePath, note)
}

// relatedNotePath returns the vault path of a related memory: a decision
// lives in its own folder, a plain memory in the memory folder.
func relatedNotePath(rel memory.RelatedNote) string {
	if rel.Decision {
		return DecisionNotePath(rel.Project, rel.Key)
	}
	return MemoryNotePath(rel.Project, rel.Key)
}

// RemoveMirroredMemory deletes the note that mirrors a memory.
func (v *Vault) RemoveMirroredMemory(project, key string) error {
	candidates := []string{MemoryNotePath(project, key), DecisionNotePath(project, key)}
	var firstErr error
	for _, candidate := range candidates {
		if !v.Exists(candidate) {
			continue
		}
		if err := v.Delete(candidate); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// HandoffRecord is the neutral view of a continuity handoff.
type HandoffRecord = continuity.HandoffRecord

// MirrorHandoff writes the note that mirrors a handoff.
func (v *Vault) MirrorHandoff(rec continuity.HandoffRecord) error {
	// The note links to the index of the project, so it has to exist.
	if err := v.ensureProjectIndex(rec.ProjectID); err != nil {
		return err
	}

	meta := Meta{
		ID:      "handoff:" + safeSegment(rec.ProjectID) + ":" + rec.HandoffID,
		Title:   handoffTitle(rec),
		Type:    TypeHandoff,
		Project: rec.ProjectID,
		Client:  rec.SourceClient,
		Source:  "mcp-handoff",
		Tags:    []string{"handoff"},
	}
	if !rec.UpdatedAt.IsZero() {
		meta.Created = rec.UpdatedAt
	}

	var body strings.Builder
	body.WriteString("## Objetivo\n\n")
	body.WriteString(strings.TrimSpace(rec.Objective))
	body.WriteString("\n")
	writeList(&body, "Completado", rec.Completed)
	writeList(&body, "Verificado", rec.Verification)
	writeList(&body, "Pendiente", rec.Pending)
	if strings.TrimSpace(rec.NextStep) != "" {
		body.WriteString("\n## Siguiente paso\n\n")
		body.WriteString(strings.TrimSpace(rec.NextStep))
		body.WriteString("\n")
	}
	writeList(&body, "Referencias", rec.References)

	body.WriteString("\n## Estado\n\n")
	body.WriteString(fmt.Sprintf("- Revisión: %d\n", rec.Revision))
	if rec.Branch != "" {
		body.WriteString("- Rama: " + rec.Branch + "\n")
	}
	if rec.Commit != "" {
		body.WriteString("- Commit: " + rec.Commit + "\n")
	}
	if rec.Worktree != "" {
		body.WriteString("- Worktree: " + rec.Worktree + "\n")
	}
	body.WriteString("\n## Enlaces\n\n")
	body.WriteString("- [[" + strings.TrimSuffix(ProjectIndexPath(rec.ProjectID), ".md") + "]]\n")

	note := &Note{Meta: meta, Body: body.String()}
	return v.Write(HandoffNotePath(rec.ProjectID, rec.HandoffID), note)
}

// RemoveMirroredHandoff deletes the note that mirrors a handoff.
func (v *Vault) RemoveMirroredHandoff(project, handoffID string) error {
	candidate := HandoffNotePath(project, handoffID)
	if !v.Exists(candidate) {
		return nil
	}
	return v.Delete(candidate)
}

// ConversationRecord is the neutral view of an imported conversation.
type ConversationRecord struct {
	Client    string
	Project   string
	ID        string
	Title     string
	Date      string
	Tags      []string
	Source    string
	Content   string
	UpdatedAt time.Time
}

// MirrorConversation writes the note of an imported conversation.
func (v *Vault) MirrorConversation(rec ConversationRecord) error {
	// The note links to the index of the project, so it has to exist.
	if err := v.ensureProjectIndex(rec.Project); err != nil {
		return err
	}

	meta := Meta{
		ID:      "conversation:" + safeSegment(rec.Client) + ":" + rec.ID,
		Title:   rec.Title,
		Type:    TypeConversation,
		Project: rec.Project,
		Client:  rec.Client,
		Source:  rec.Source,
		Tags:    rec.Tags,
	}
	if !rec.UpdatedAt.IsZero() {
		meta.Created = rec.UpdatedAt
	}

	var body strings.Builder
	body.WriteString(rec.Content)
	if rec.Project != "" {
		body.WriteString("\n## Enlaces\n\n")
		body.WriteString("- [[" + strings.TrimSuffix(ProjectIndexPath(rec.Project), ".md") + "]]\n")
	}

	note := &Note{Meta: meta, Body: body.String()}
	return v.Write(ConversationNotePath(rec.Client, rec.Project, rec.Date, rec.ID), note)
}

// handoffTitle builds a descriptive title for the note of a handoff. The
// objective says what the work was about, the identifier alone ("main") does
// not.
func handoffTitle(rec continuity.HandoffRecord) string {
	title := strings.TrimSpace(rec.Objective)
	if title == "" {
		title = strings.TrimSpace(rec.NextStep)
	}
	if title == "" {
		title = "Handoff " + rec.HandoffID
	}
	title = strings.Join(strings.Fields(title), " ")
	if len(title) > 90 {
		title = strings.TrimSpace(title[:90]) + "…"
	}
	return title
}

// ensureProjectIndex creates the index note of a project when it is missing,
// so the links of the mirrored notes never point to a note that does not exist.
func (v *Vault) ensureProjectIndex(project string) error {
	if strings.TrimSpace(project) == "" {
		return nil
	}
	if v.Exists(ProjectIndexPath(project)) {
		return nil
	}
	var body strings.Builder
	body.WriteString("# " + project + "\n\n")
	body.WriteString("> Índice generado automáticamente.\n\n")
	meta := Meta{
		ID:      "index:" + safeSegment(project),
		Title:   project,
		Type:    TypeIndex,
		Project: project,
		Source:  "mcp-vault",
		Tags:    []string{"indice"},
	}
	return v.Write(ProjectIndexPath(project), &Note{Meta: meta, Body: body.String()})
}

func writeList(body *strings.Builder, title string, items []string) {
	if len(items) == 0 {
		return
	}
	body.WriteString("\n## " + title + "\n\n")
	for _, item := range items {
		body.WriteString("- " + strings.TrimSpace(item) + "\n")
	}
}

func dedupeTags(tags []string, isDecision bool) []string {
	out := make([]string, 0, len(tags)+1)
	seen := map[string]bool{}
	for _, tag := range tags {
		trimmed := strings.TrimSpace(tag)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	if isDecision {
		out = append(out, "decision")
	}
	return out
}
