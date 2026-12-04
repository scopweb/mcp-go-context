package vault

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/scopweb/mcp-go-context/internal/continuity"
	"github.com/scopweb/mcp-go-context/internal/memory"
)

func memoryRecordFixture() memory.MirrorRecord {
	return memory.MirrorRecord{
		Key:          "usar-via-b",
		Content:      "Valorar siempre por la vía B (la Gestión).",
		Project:      "teowin",
		DecisionType: "architecture",
		Reason:       "La vía A borra las filas de herraje.",
		Alternatives: []string{"Revalorar Pedido por línea de órdenes"},
		Tags:         []string{"valuacion"},
		Timestamp:    time.Now().UTC(),
	}
}

func newTestVault(t *testing.T) *Vault {
	t.Helper()
	v, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	return v
}

func TestFrontmatterRoundTrip(t *testing.T) {
	meta := Meta{
		ID:      "memory:test:key",
		Title:   "Usar la vía B",
		Type:    TypeDecision,
		Project: "teowin",
		Client:  "claude-code",
		Tags:    []string{"decision", "valuacion"},
		Created: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
	}
	content := meta.Render() + "\n## Contenido\n\nValorar siempre por la vía B.\n"

	raw, body := ParseFrontmatter(content)
	parsed := MetaFromMap(raw)
	if parsed.ID != meta.ID || parsed.Title != meta.Title || parsed.Type != meta.Type {
		t.Fatalf("metadata mismatch: %+v", parsed)
	}
	if parsed.Project != "teowin" || parsed.Client != "claude-code" {
		t.Fatalf("project/client mismatch: %+v", parsed)
	}
	if len(parsed.Tags) != 2 || parsed.Tags[0] != "decision" {
		t.Fatalf("tags mismatch: %v", parsed.Tags)
	}
	if !parsed.Created.Equal(meta.Created) {
		t.Fatalf("created mismatch: %v", parsed.Created)
	}
	if !strings.Contains(body, "Valorar siempre") {
		t.Fatalf("body mismatch: %q", body)
	}
}

func TestParseNoteExtractsLinksAndHeadings(t *testing.T) {
	content := "---\nid: x\ntype: memory\n---\n\n# Título\n\nVer [[10-Proyectos/teowin/Indice]] y [[otra-nota]].\n\n## Sección\n\ntexto\n"
	note := ParseNote("10-Proyectos/teowin/Memoria/x.md", content, time.Now(), int64(len(content)))

	if note.Title != "Título" {
		t.Fatalf("title = %q", note.Title)
	}
	if len(note.Links) != 2 {
		t.Fatalf("links = %v", note.Links)
	}
	if note.Links[0] != "10-Proyectos/teowin/Indice" {
		t.Fatalf("first link = %q", note.Links[0])
	}
	if len(note.Headings) != 2 {
		t.Fatalf("headings = %v", note.Headings)
	}
}

func TestSearchRanksTitleAboveBody(t *testing.T) {
	v := newTestVault(t)
	write := func(path, title, body string) {
		t.Helper()
		note := &Note{Meta: Meta{Title: title, Type: TypeNote}, Body: body}
		if err := v.Write(path, note); err != nil {
			t.Fatalf("Write(%s) failed: %v", path, err)
		}
	}
	write("a.md", "Valorar presupuestos", "texto sin relación")
	write("b.md", "Otro tema", "menciona presupuestos de TeoWin en el cuerpo")

	hits, err := v.Search("presupuestos", Filter{}, 10)
	if err != nil {
		t.Fatalf("Search() failed: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 hits, got %d", len(hits))
	}
	if hits[0].Note.Path != "a.md" {
		t.Fatalf("expected a.md first, got %s", hits[0].Note.Path)
	}
}

func TestSearchFilters(t *testing.T) {
	v := newTestVault(t)
	memory := &Note{Meta: Meta{Title: "memoria de teowin", Type: TypeMemory, Project: "teowin", Tags: []string{"kritico"}}, Body: "contenido"}
	if err := v.Write("10-Proyectos/teowin/Memoria/m.md", memory); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	decision := &Note{Meta: Meta{Title: "decision de teowin", Type: TypeDecision, Project: "teowin"}, Body: "contenido"}
	if err := v.Write("10-Proyectos/teowin/Decisiones/d.md", decision); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	other := &Note{Meta: Meta{Title: "nota de otro", Type: TypeNote, Project: "otro"}, Body: "contenido"}
	if err := v.Write("10-Proyectos/otro/n.md", other); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}

	hits, err := v.Search("contenido", Filter{Type: TypeDecision}, 10)
	if err != nil {
		t.Fatalf("Search() failed: %v", err)
	}
	if len(hits) != 1 || hits[0].Note.Meta.Type != TypeDecision {
		t.Fatalf("type filter failed: %+v", hits)
	}

	hits, err = v.Search("contenido", Filter{Project: "otro"}, 10)
	if err != nil {
		t.Fatalf("Search() failed: %v", err)
	}
	if len(hits) != 1 || hits[0].Note.Meta.Project != "otro" {
		t.Fatalf("project filter failed: %+v", hits)
	}

	hits, err = v.Search("contenido", Filter{Tag: "kritico"}, 10)
	if err != nil {
		t.Fatalf("Search() failed: %v", err)
	}
	if len(hits) != 1 || hits[0].Note.Meta.Type != TypeMemory {
		t.Fatalf("tag filter failed: %+v", hits)
	}
}

func TestMirrorMemoryCreatesReadableNote(t *testing.T) {
	v := newTestVault(t)
	rec := memoryRecordFixture()
	if err := v.MirrorMemory(rec); err != nil {
		t.Fatalf("MirrorMemory() failed: %v", err)
	}
	// A record with a decision type is stored as a decision note.
	path := DecisionNotePath("teowin", "usar-via-b")
	if !v.Exists(path) {
		t.Fatalf("note %s was not created", path)
	}
	raw, err := v.ReadRaw(path)
	if err != nil {
		t.Fatalf("ReadRaw() failed: %v", err)
	}
	for _, want := range []string{"type: decision", "project: teowin", "Motivo", "Alternativas", "[[10-Proyectos/teowin/Indice]]"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("note missing %q:\n%s", want, raw)
		}
	}

	// A plain memory is stored in the memory folder.
	plain := memory.MirrorRecord{Key: "nota-simple", Content: "contenido", Project: "teowin"}
	if err := v.MirrorMemory(plain); err != nil {
		t.Fatalf("MirrorMemory() failed: %v", err)
	}
	if !v.Exists(MemoryNotePath("teowin", "nota-simple")) {
		t.Fatal("memory note was not created")
	}
}

func TestRemoveMirroredMemoryDeletesBothNotes(t *testing.T) {
	v := newTestVault(t)
	rec := memoryRecordFixture()
	if err := v.MirrorMemory(rec); err != nil {
		t.Fatalf("MirrorMemory() failed: %v", err)
	}
	if err := v.RemoveMirroredMemory("teowin", "usar-via-b"); err != nil {
		t.Fatalf("RemoveMirroredMemory() failed: %v", err)
	}
	if v.Exists(MemoryNotePath("teowin", "usar-via-b")) {
		t.Fatal("memory note still exists")
	}
	if v.Exists(DecisionNotePath("teowin", "usar-via-b")) {
		t.Fatal("decision note still exists")
	}
}

func TestIndexSurvivesRestart(t *testing.T) {
	root := t.TempDir()
	v, err := New(root)
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	note := &Note{Meta: Meta{Title: "persistente", Type: TypeMemory}, Body: "contenido del indice"}
	if err := v.Write("10-Proyectos/x/Memoria/p.md", note); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, internalDir, "index.json.gz")); err != nil {
		t.Fatalf("index file missing: %v", err)
	}

	reopened, err := New(root)
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	hits, err := reopened.Search("persistente", Filter{}, 5)
	if err != nil {
		t.Fatalf("Search() failed: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("expected the persisted note to be searchable, got %d hits", len(hits))
	}
}

func TestBacklinksAndOrphans(t *testing.T) {
	v := newTestVault(t)
	target := &Note{Meta: Meta{Title: "objetivo", Type: TypeMemory}, Body: "contenido"}
	if err := v.Write("10-Proyectos/x/Memoria/objetivo.md", target); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	source := &Note{Meta: Meta{Title: "referencia", Type: TypeMemory}, Body: "ver [[10-Proyectos/x/Memoria/objetivo]]"}
	if err := v.Write("10-Proyectos/x/Memoria/referencia.md", source); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}

	backlinks, err := v.Backlinks("10-Proyectos/x/Memoria/objetivo.md")
	if err != nil {
		t.Fatalf("Backlinks() failed: %v", err)
	}
	if len(backlinks) != 1 || backlinks[0] != "10-Proyectos/x/Memoria/referencia.md" {
		t.Fatalf("backlinks = %v", backlinks)
	}
	orphans := v.Orphans()
	for _, orphan := range orphans {
		if orphan == "10-Proyectos/x/Memoria/objetivo.md" {
			t.Fatal("objetivo should not be an orphan")
		}
	}
}

func TestMirrorCreatesProjectIndexAndLinks(t *testing.T) {
	v := newTestVault(t)
	plain := memory.MirrorRecord{Key: "nota-simple", Content: "contenido", Project: "teowin"}
	if err := v.MirrorMemory(plain); err != nil {
		t.Fatalf("MirrorMemory() failed: %v", err)
	}

	// The index of the project exists, so the link of the note is not broken.
	if !v.Exists(ProjectIndexPath("teowin")) {
		t.Fatalf("project index %s was not created", ProjectIndexPath("teowin"))
	}

	if err := v.MirrorConversation(ConversationRecord{
		Client:  "claude-code",
		Project: "teowin",
		ID:      "abc",
		Title:   "Sesión",
		Date:    "2026-12-04",
		Content: "contenido de la conversación",
	}); err != nil {
		t.Fatalf("MirrorConversation() failed: %v", err)
	}
	conversation := ConversationNotePath("claude-code", "teowin", "2026-12-04", "abc")
	raw, err := v.ReadRaw(conversation)
	if err != nil {
		t.Fatalf("ReadRaw() failed: %v", err)
	}
	if !strings.Contains(raw, "[[10-Proyectos/teowin/Indice]]") {
		t.Fatalf("conversation does not link to the project index:\n%s", raw)
	}

	// The index lists the notes of the project, so they are not orphans.
	if err := v.WriteProjectIndexes([]string{"teowin"}); err != nil {
		t.Fatalf("WriteProjectIndexes() failed: %v", err)
	}
	orphans := v.Orphans()
	for _, orphan := range orphans {
		if orphan == conversation {
			t.Fatal("the conversation should not be an orphan")
		}
	}
}

func TestMirrorHandoffUsesDescriptiveTitle(t *testing.T) {
	v := newTestVault(t)
	if err := v.MirrorHandoff(continuity.HandoffRecord{
		ProjectID: "teowin",
		HandoffID: "main",
		Objective: "Valorar el presupuesto por la vía B",
	}); err != nil {
		t.Fatalf("MirrorHandoff() failed: %v", err)
	}
	raw, err := v.ReadRaw(HandoffNotePath("teowin", "main"))
	if err != nil {
		t.Fatalf("ReadRaw() failed: %v", err)
	}
	if !strings.Contains(raw, "title: Valorar el presupuesto por la vía B") {
		t.Fatalf("handoff title is not descriptive:\n%s", raw)
	}
	if !strings.Contains(raw, "[[10-Proyectos/teowin/Indice]]") {
		t.Fatalf("handoff does not link to the project index:\n%s", raw)
	}
}

func TestBacklinksDoNotMixProjects(t *testing.T) {
	v := newTestVault(t)
	for _, project := range []string{"uno", "dos"} {
		index := &Note{Meta: Meta{Title: project, Type: TypeIndex, Project: project}, Body: "indice"}
		if err := v.Write("10-Proyectos/"+project+"/Indice.md", index); err != nil {
			t.Fatalf("Write() failed: %v", err)
		}
	}
	note := &Note{Meta: Meta{Title: "memoria", Type: TypeMemory, Project: "uno"}, Body: "ver [[10-Proyectos/uno/Indice]]"}
	if err := v.Write("10-Proyectos/uno/Memoria/m.md", note); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}

	backlinks, err := v.Backlinks("10-Proyectos/uno/Indice.md")
	if err != nil {
		t.Fatalf("Backlinks() failed: %v", err)
	}
	if len(backlinks) != 1 || backlinks[0] != "10-Proyectos/uno/Memoria/m.md" {
		t.Fatalf("backlinks = %v", backlinks)
	}

	// The index of the other project shares the name, but nothing links to it.
	other, err := v.Backlinks("10-Proyectos/dos/Indice.md")
	if err != nil {
		t.Fatalf("Backlinks() failed: %v", err)
	}
	if len(other) != 0 {
		t.Fatalf("the links of another project leaked: %v", other)
	}
}

func TestMirrorLinksRelatedNotesWhereTheyAre(t *testing.T) {
	v := newTestVault(t)
	rec := memory.MirrorRecord{
		Key:     "nota",
		Content: "contenido",
		Project: "teowin",
		Related: []string{"usar-via-b"},
		RelatedNotes: []memory.RelatedNote{
			{Key: "usar-via-b", Project: "teowin", Decision: true},
		},
	}
	if err := v.MirrorMemory(rec); err != nil {
		t.Fatalf("MirrorMemory() failed: %v", err)
	}
	raw, err := v.ReadRaw(MemoryNotePath("teowin", "nota"))
	if err != nil {
		t.Fatalf("ReadRaw() failed: %v", err)
	}
	// The decision lives in its own folder: a link to the memory folder would
	// point to a note that does not exist.
	if !strings.Contains(raw, "[[10-Proyectos/teowin/Decisiones/usar-via-b]]") {
		t.Fatalf("the related decision is not linked where it is:\n%s", raw)
	}
	if strings.Contains(raw, "Memoria/usar-via-b") {
		t.Fatalf("the related decision is linked to a wrong path:\n%s", raw)
	}
}

func TestProjectIndexDoesNotBreakTheLinks(t *testing.T) {
	v := newTestVault(t)
	note := &Note{
		Meta: Meta{Title: "nota larga", Type: TypeMemory, Project: "x"},
		Body: "## Contenido\nConsulta [[10-Proyectos/x/Memoria/otra-nota-del-proyecto]] para el detalle",
	}
	if err := v.Write("10-Proyectos/x/Memoria/larga.md", note); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	if err := v.WriteProjectIndex("x"); err != nil {
		t.Fatalf("WriteProjectIndex() failed: %v", err)
	}
	raw, err := v.ReadRaw(ProjectIndexPath("x"))
	if err != nil {
		t.Fatalf("ReadRaw() failed: %v", err)
	}
	// A summary cut in the middle of a wikilink would leave a malformed one.
	if strings.Contains(raw, "[[10-Proyectos/x/Memoria/otra-nota-del-proyecto]]") {
		t.Fatalf("the index repeats the link of the note:\n%s", raw)
	}
	for _, line := range strings.Split(raw, "\n") {
		if strings.Count(line, "[[") != strings.Count(line, "]]") {
			t.Fatalf("the index has a malformed link:\n%s", raw)
		}
	}
}

func TestSafeRelPathRejectsEscape(t *testing.T) {
	for _, bad := range []string{"../escape.md", "/abs.md", "C:/win.md", ""} {
		if _, err := SafeRelPath(bad); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
	good, err := SafeRelPath("10-Proyectos/x/nota.md")
	if err != nil {
		t.Fatalf("SafeRelPath() failed: %v", err)
	}
	if good != "10-Proyectos/x/nota.md" {
		t.Fatalf("good = %q", good)
	}
}

func TestTokenizeFoldsAccents(t *testing.T) {
	tokens := Tokenize("código de presupuesto")
	found := false
	for _, token := range tokens {
		if token == "codigo" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected folded token, got %v", tokens)
	}
}

func TestRemoveMirroredHandoffDeletesTheNote(t *testing.T) {
	v := newTestVault(t)
	if err := v.MirrorHandoff(continuity.HandoffRecord{
		ProjectID: "teowin",
		HandoffID: "smoke-test-1",
		Objective: "Probar el handoff",
	}); err != nil {
		t.Fatalf("MirrorHandoff() failed: %v", err)
	}
	notePath := HandoffNotePath("teowin", "smoke-test-1")
	if !v.Exists(notePath) {
		t.Fatalf("the note %s should exist", notePath)
	}
	if err := v.RemoveMirroredHandoff("teowin", "smoke-test-1"); err != nil {
		t.Fatalf("RemoveMirroredHandoff() failed: %v", err)
	}
	if v.Exists(notePath) {
		t.Fatalf("the note %s should have been deleted", notePath)
	}
	// Removing it again is not an error: the note is already gone.
	if err := v.RemoveMirroredHandoff("teowin", "smoke-test-1"); err != nil {
		t.Fatalf("RemoveMirroredHandoff() failed: %v", err)
	}
}

func TestBatchDefersTheIndexWrite(t *testing.T) {
	v := newTestVault(t)
	indexPath := v.indexPath()
	if _, err := os.Stat(indexPath); !os.IsNotExist(err) {
		t.Fatalf("the index should not exist yet, got %v", err)
	}

	// Inside a batch the index is not written: it goes to disk once, at the
	// end. Without it, mirroring a few hundred notes rebuilds the whole
	// index once per note and the sync never finishes.
	if err := v.Batch(func() error {
		for i := 0; i < 5; i++ {
			note := &Note{
				Meta: Meta{Title: "nota", Type: TypeMemory, Project: "teowin"},
				Body: "contenido",
			}
			if err := v.Write(filepath.Join("10-Proyectos/teowin/Memoria", "nota-"+string(rune('a'+i))+".md"), note); err != nil {
				return err
			}
			if _, err := os.Stat(indexPath); !os.IsNotExist(err) {
				return fmt.Errorf("the index was written inside the batch")
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Batch() failed: %v", err)
	}

	// At the end of the batch the index is on disk and holds the notes.
	if _, err := os.Stat(indexPath); err != nil {
		t.Fatalf("the index should exist after the batch: %v", err)
	}
	notes, err := v.List(Filter{Project: "teowin"})
	if err != nil {
		t.Fatalf("List() failed: %v", err)
	}
	if len(notes) != 5 {
		t.Fatalf("List() returned %d notes, want 5", len(notes))
	}
}
