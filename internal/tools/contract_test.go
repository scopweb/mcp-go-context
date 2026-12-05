package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/scopweb/mcp-go-context/internal/memory"
	"github.com/scopweb/mcp-go-context/internal/vault"
)

func resultText(t *testing.T, result interface{}) string {
	t.Helper()
	switch v := result.(type) {
	case []map[string]interface{}:
		if len(v) == 0 {
			t.Fatal("empty content")
		}
		text, _ := v[0]["text"].(string)
		return text
	case *Result:
		return v.Render()
	default:
		t.Fatalf("unexpected result type %T", result)
		return ""
	}
}

func TestCreateErrorResponseIsARealFailure(t *testing.T) {
	result, err := createErrorResponse("note not found")
	if err != nil {
		t.Fatalf("tool failures must not be Go errors: %v", err)
	}
	if !result.Failed() || result.Errors[0].Code != "not_found" {
		t.Fatalf("%+v", result.Errors)
	}
	wrapped := WrapToolResult("vault-read", "req-1", "missing.md", time.Millisecond, result)
	if !wrapped.IsError || wrapped.StructuredContent.Success {
		t.Fatal("a tool failure was reported as success")
	}
	if wrapped.StructuredContent.ExitCode != 1 || wrapped.StructuredContent.RequestID != "req-1" {
		t.Fatalf("%+v", wrapped.StructuredContent)
	}
	if !strings.HasPrefix(resultText(t, wrapped.Content), "Error: ") {
		t.Fatal("text clients still need the error line")
	}
	assertEnvelope(t, "vault-read", wrapped.StructuredContent)
}

func TestLegacyTextKeepsMarkdownAndGainsEnvelope(t *testing.T) {
	original := textResponse("# Memory Stats\n\n- **Memories**: 0\n")
	wrapped := WrapToolResult("memory-stats", "", "", 2*time.Millisecond, original)
	if wrapped.IsError || !wrapped.StructuredContent.Success {
		t.Fatal("success was marked as error")
	}
	if resultText(t, wrapped.Content) != resultText(t, original) {
		t.Fatal("markdown content changed")
	}
	if wrapped.StructuredContent.Stdout != resultText(t, original) {
		t.Fatal("stdout drifted from content")
	}
	if wrapped.StructuredContent.Summary != "# Memory Stats" {
		t.Fatalf("summary %q", wrapped.StructuredContent.Summary)
	}
	assertEnvelope(t, "memory-stats", wrapped.StructuredContent)
}

func TestVaultReadMissingNoteIsStructuredError(t *testing.T) {
	v, err := vault.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	result, err := VaultReadHandler([]byte(`{"path":"missing.md"}`), fakeServer{vault: v})
	if err != nil {
		t.Fatalf("missing note must be a tool error, not a Go error: %v", err)
	}
	res, ok := result.(*Result)
	if !ok || len(res.Errors) != 1 || res.Errors[0].Code != "not_found" {
		t.Fatalf("%T %+v", result, result)
	}
	if res.Errors[0].Message == "" {
		t.Fatal("missing message")
	}
}

func TestSearchMemoryAndDecisionsExposeData(t *testing.T) {
	when := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	server := fakeServer{memory: rankedMemory{
		fakeMemory: fakeMemory{results: []*memory.Memory{{
			Key: "ignored", Content: "fallback",
		}}},
		ranked: []memory.SearchResult{{
			Memory: &memory.Memory{
				Key: "k", Content: "hello", Tags: []string{"a"}, Project: "p",
				Promoted: true, DecisionType: "fix", Timestamp: when,
			},
			Score: 0.8,
		}},
	}}
	result, err := SearchMemoryHandler([]byte(`{"query":"hello","limit":5}`), server)
	if err != nil {
		t.Fatal(err)
	}
	res := result.(*Result)
	hits := res.Data.(map[string]interface{})["hits"].([]map[string]interface{})
	if hits[0]["key"] != "k" || hits[0]["score"] != 0.8 || !strings.Contains(res.Text, "hello") {
		t.Fatalf("hits=%v text=%s", hits, res.Text)
	}

	decisions := fakeServer{memory: fakeMemory{decisions: []*memory.Memory{{
		Key: "arch-1", Content: "Use PostgreSQL", DecisionType: "architecture",
		Reason: "consistency", Alternatives: []string{"MySQL"}, Timestamp: when,
	}}}}
	got, err := GetDecisionsHandler([]byte(`{"decisionType":"architecture"}`), decisions)
	if err != nil {
		t.Fatal(err)
	}
	decision := got.(*Result).Data.(map[string]interface{})["decisions"].([]map[string]interface{})
	if decision[0]["reason"] != "consistency" || !strings.Contains(got.(*Result).Text, "Use PostgreSQL") {
		t.Fatalf("%v", decision)
	}
}

type rankedMemory struct {
	fakeMemory
	ranked []memory.SearchResult
}

func (r rankedMemory) SearchRanked(string, []string, string) ([]memory.SearchResult, error) {
	return r.ranked, nil
}

func TestContractCatalogMatchesTheAgreedSets(t *testing.T) {
	readOnly := []string{
		"analyze-project", "get-context", "fetch-docs", "dependency-analysis",
		"changed-files-context", "search-memory", "get-decisions", "obsidian-list",
		"obsidian-search", "obsidian-read", "get-promoted-memories", "suggest-promotions",
		"list-projects", "switch-context", "vault-search", "vault-read", "vault-list",
		"vault-tags", "vault-backlinks", "vault-orphans", "vault-stats", "resume-context",
		"memory-stats",
	}
	destructive := []string{
		"delete-memory", "obsidian-delete", "delete-summary", "delete-handoff",
		"vault-sync", "vault-reindex",
	}
	if len(contractHints) != 42 {
		t.Fatalf("catalog has %d tools, want 42", len(contractHints))
	}
	for _, name := range readOnly {
		hint, ok := ContractHint(name)
		if !ok || !hint.ReadOnly || hint.Destructive {
			t.Fatalf("%s hints = %+v ok=%v", name, hint, ok)
		}
	}
	for _, name := range destructive {
		hint, ok := ContractHint(name)
		if !ok || hint.ReadOnly || !hint.Destructive {
			t.Fatalf("%s hints = %+v", name, hint)
		}
	}
	docs, _ := ContractHint("fetch-docs")
	if !docs.OpenWorld {
		t.Fatal("fetch-docs is the only open-world tool")
	}
	for name, hint := range contractHints {
		if name != "fetch-docs" && hint.OpenWorld {
			t.Fatalf("%s should not be open world", name)
		}
	}
}

func assertEnvelope(t *testing.T, command string, env Envelope) {
	t.Helper()
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range envelopeFields() {
		if _, ok := fields[key]; !ok {
			t.Fatalf("%s missing %s in %s", command, key, raw)
		}
	}
	if strings.Contains(env.Summary, "\n") || env.Command != command {
		t.Fatalf("summary=%q command=%q", env.Summary, env.Command)
	}
	if strings.TrimSpace(string(fields["data"])) == "null" || strings.TrimSpace(string(fields["errors"])) == "null" {
		t.Fatalf("null data or errors: %s", raw)
	}
}
