package importers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scopweb/mcp-go-context/internal/vault"
)

// fakeMemory records what an importer stores in the memory store.
type fakeMemory struct {
	stored map[string]string
}

func (f *fakeMemory) StoreForProject(project, key, content string, tags []string, decisionType, reason string, alternatives []string) error {
	if f.stored == nil {
		f.stored = map[string]string{}
	}
	f.stored[project+"/"+key] = content
	return nil
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write failed: %v", err)
	}
}

func TestImportClaudeCode(t *testing.T) {
	root := t.TempDir()
	projectDir := filepath.Join(root, "c----REPOS-ejemplo")
	writeFile(t, filepath.Join(projectDir, "sesion.jsonl"), `{"type":"ai-title","aiTitle":"Sesión de prueba","sessionId":"abc-123"}
{"type":"user","cwd":"C:\\ejemplo\\repo","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"Arregla la valoración"}]}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Hecho, la vía B queda valorada"},{"type":"tool_use","name":"Edit"}]}}
`)
	writeFile(t, filepath.Join(projectDir, "memory", "REGLA.md"), "Regla: valorar siempre por la vía B porque la otra borra herraje.")

	v, err := vault.New(t.TempDir())
	if err != nil {
		t.Fatalf("vault.New() failed: %v", err)
	}
	mem := &fakeMemory{}
	result, err := ImportClaudeCode(v, mem, Options{Root: root, MaxSessions: 5})
	if err != nil {
		t.Fatalf("ImportClaudeCode() failed: %v", err)
	}
	if result.Stats.Conversations != 1 {
		t.Fatalf("expected 1 conversation, got %d", result.Stats.Conversations)
	}
	if result.Stats.Memories != 1 {
		t.Fatalf("expected 1 auto memory, got %d", result.Stats.Memories)
	}
	if len(mem.stored) != 1 {
		t.Fatalf("expected the auto memory in the memory store, got %v", mem.stored)
	}

	notes, err := v.List(vault.Filter{})
	if err != nil {
		t.Fatalf("List() failed: %v", err)
	}
	// conversation + auto memory + index of the project
	if len(notes) != 3 {
		t.Fatalf("expected 3 vault notes, got %d", len(notes))
	}

	found := false
	for _, note := range notes {
		if note.Meta.Type == vault.TypeConversation {
			if note.Title != "Sesión de prueba" {
				t.Fatalf("conversation title = %q", note.Title)
			}
			if !strings.Contains(note.Body, "Arregla la valoración") {
				t.Fatalf("conversation body missing the user request:\n%s", note.Body)
			}
			if !strings.Contains(note.Body, "vía B queda valorada") {
				t.Fatalf("conversation body missing the answer:\n%s", note.Body)
			}
			if !strings.Contains(note.Body, "Edit") {
				t.Fatalf("conversation body missing the tool usage:\n%s", note.Body)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("no conversation note was created")
	}
}

func TestImportClaudeCodeIsIdempotent(t *testing.T) {
	root := t.TempDir()
	projectDir := filepath.Join(root, "c----REPOS-ejemplo")
	writeFile(t, filepath.Join(projectDir, "sesion.jsonl"), `{"type":"user","cwd":"C:\\ejemplo","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"hola"}]}}
`)
	v, err := vault.New(t.TempDir())
	if err != nil {
		t.Fatalf("vault.New() failed: %v", err)
	}
	mem := &fakeMemory{}
	for i := 0; i < 3; i++ {
		if _, err := ImportClaudeCode(v, mem, Options{Root: root}); err != nil {
			t.Fatalf("ImportClaudeCode() failed: %v", err)
		}
	}
	notes, err := v.List(vault.Filter{})
	if err != nil {
		t.Fatalf("List() failed: %v", err)
	}
	// conversation + index of the project
	if len(notes) != 2 {
		t.Fatalf("expected 2 notes after 3 imports, got %d", len(notes))
	}
}

func TestImportMiniMax(t *testing.T) {
	root := t.TempDir()
	sessionDir := filepath.Join(root, "2026", "12", "04", "sesion")
	writeFile(t, filepath.Join(sessionDir, "manifest.json"), `{"schemaVersion":1,"sessionId":"mvs_1","createdAtMs":1796401334589,"updatedAtMs":1796401334589}`)
	writeFile(t, filepath.Join(sessionDir, "messages.jsonl"), `{"message_id":"1","message":{"role":"user","content":"Quiero revisar el informe"}}
{"message_id":"2","message":{"role":"assistant","content":"Reviso el informe de C:\\proyectos\\miapp"}}
{"message_id":"3","message":{"role":"custom","customType":"memory_v2_summary","content":"ignorar"}}
`)

	v, err := vault.New(t.TempDir())
	if err != nil {
		t.Fatalf("vault.New() failed: %v", err)
	}
	result, err := ImportMiniMax(v, &fakeMemory{}, Options{Root: root})
	if err != nil {
		t.Fatalf("ImportMiniMax() failed: %v", err)
	}
	if result.Stats.Conversations != 1 {
		t.Fatalf("expected 1 conversation, got %d", result.Stats.Conversations)
	}
	notes, err := v.List(vault.Filter{})
	if err != nil {
		t.Fatalf("List() failed: %v", err)
	}
	// conversation + index of the project
	if len(notes) != 2 {
		t.Fatalf("expected 2 notes, got %d", len(notes))
	}
	var conversation *vault.Note
	for _, note := range notes {
		if note.Meta.Type == vault.TypeConversation {
			conversation = note
			break
		}
	}
	if conversation == nil {
		t.Fatal("no conversation note was created")
	}
	body := conversation.Body
	if !strings.Contains(body, "Quiero revisar el informe") {
		t.Fatalf("body missing the user message:\n%s", body)
	}
	if strings.Contains(body, "ignorar") {
		t.Fatalf("body should not contain system messages:\n%s", body)
	}
	if conversation.Meta.Project != "miapp" {
		t.Fatalf("project = %q", conversation.Meta.Project)
	}
	// The conversation links to the index of its project.
	if !strings.Contains(body, "[["+strings.TrimSuffix(vault.ProjectIndexPath("miapp"), ".md")+"]]") {
		t.Fatalf("conversation should link to the project index:\n%s", body)
	}
}

func TestProjectSlug(t *testing.T) {
	cases := map[string]string{
		"C:\\__REPOS\\jotajotape\\Teowin": "teowin",
		"/home/user/mi proyecto":          "mi-proyecto",
		"C:\\MCPs\\clone\\mcp-go-context": "mcp-go-context",
		"":                                "default",
	}
	for path, want := range cases {
		if got := projectSlug(path); got != want {
			t.Fatalf("projectSlug(%q) = %q, want %q", path, got, want)
		}
	}
}
