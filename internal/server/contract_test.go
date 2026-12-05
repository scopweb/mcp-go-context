package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/scopweb/mcp-go-context/internal/config"
	"github.com/scopweb/mcp-go-context/internal/memory"
	"github.com/scopweb/mcp-go-context/internal/tools"
	"github.com/scopweb/mcp-go-context/internal/vault"
)

func newContractServer(t *testing.T) *Server {
	t.Helper()
	v, err := vault.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mem, err := memory.New(config.MemoryConfig{Enabled: false}, "contract-test")
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		vault:  v,
		memory: mem,
		tools:  tools.NewRegistry(),
	}
	srv.registerTools()
	return srv
}

func TestToolsListAdvertisesTheContract(t *testing.T) {
	srv := newContractServer(t)
	result, err := srv.handleToolsList()
	if err != nil {
		t.Fatal(err)
	}
	list := result.(map[string]interface{})["tools"].([]map[string]interface{})
	if len(list) != 42 {
		t.Fatalf("registered %d tools, catalog has %d", len(list), len(tools.ContractToolNames()))
	}
	seen := map[string]bool{}
	for _, item := range list {
		name := item["name"].(string)
		seen[name] = true
		hint, ok := tools.ContractHint(name)
		if !ok {
			t.Fatalf("unclassified tool %s", name)
		}
		ann := item["annotations"].(map[string]interface{})
		for _, key := range []string{"readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint"} {
			if _, ok := ann[key]; !ok {
				t.Fatalf("%s missing %s", name, key)
			}
		}
		if ann["readOnlyHint"] != hint.ReadOnly || ann["destructiveHint"] != hint.Destructive || ann["openWorldHint"] != hint.OpenWorld {
			t.Fatalf("%s annotations %+v hint %+v", name, ann, hint)
		}
		if ann["idempotentHint"] != hint.Idempotent() {
			t.Fatalf("%s idempotent", name)
		}
		schema := item["outputSchema"].(map[string]interface{})
		required := schema["required"].([]string)
		if len(required) != 13 {
			t.Fatalf("%s outputSchema required %v", name, required)
		}
		if !hint.ReadOnly {
			props := item["inputSchema"].(map[string]interface{})["properties"].(map[string]interface{})
			if _, ok := props["request_id"]; !ok {
				t.Fatalf("%s should accept request_id", name)
			}
		}
	}
	if len(seen) != 42 {
		t.Fatalf("duplicate tool names: %d unique", len(seen))
	}
}

func TestEveryRegisteredToolReturnsTheEnvelope(t *testing.T) {
	srv := newContractServer(t)
	for _, item := range srv.tools.List() {
		name := item["name"].(string)
		tool, ok := srv.tools.Get(name)
		if !ok {
			t.Fatal(name)
		}
		tool.Handler = func(json.RawMessage, interface{}) (interface{}, error) {
			return []map[string]interface{}{{"type": "text", "text": "ok " + name}}, nil
		}
		payload, _ := json.Marshal(map[string]interface{}{
			"params": map[string]interface{}{
				"name":       name,
				"arguments":  map[string]interface{}{"request_id": "from-args", "path": "C:/repo"},
				"request_id": "from-params",
			},
		})
		result, err := srv.handleToolCall(payload)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		call := result.(tools.CallResult)
		if call.IsError || !call.StructuredContent.Success {
			t.Fatalf("%s marked as error", name)
		}
		if call.StructuredContent.Command != name || call.StructuredContent.RequestID != "from-params" {
			t.Fatalf("%s envelope %+v", name, call.StructuredContent)
		}
		if call.StructuredContent.Path != "C:/repo" || call.StructuredContent.Stdout != "ok "+name {
			t.Fatalf("%s path=%q stdout=%q", name, call.StructuredContent.Path, call.StructuredContent.Stdout)
		}
		raw, _ := json.Marshal(call.StructuredContent)
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"success", "summary", "command", "path", "exitCode", "durationMs", "timedOut", "truncated", "stdout", "stderr", "data", "errors", "requestId"} {
			if _, ok := fields[key]; !ok {
				t.Fatalf("%s missing %s", name, key)
			}
		}
	}
}

func TestRequestIDFromArgumentsAndVaultReadFailure(t *testing.T) {
	srv := newContractServer(t)
	payload, _ := json.Marshal(map[string]interface{}{
		"params": map[string]interface{}{
			"name":      "vault-read",
			"arguments": map[string]interface{}{"path": "missing.md", "request_id": "from-args"},
		},
	})
	result, err := srv.handleToolCall(payload)
	if err != nil {
		t.Fatal(err)
	}
	call := result.(tools.CallResult)
	if !call.IsError || call.StructuredContent.Success {
		t.Fatalf("missing note counted as success: %+v", call.StructuredContent)
	}
	if len(call.StructuredContent.Errors) != 1 || call.StructuredContent.Errors[0].Code == "" || call.StructuredContent.Errors[0].Message == "" {
		t.Fatalf("%+v", call.StructuredContent.Errors)
	}
	if call.StructuredContent.RequestID != "from-args" {
		t.Fatalf("requestId %q", call.StructuredContent.RequestID)
	}
	text := call.Content.([]map[string]interface{})[0]["text"].(string)
	if !strings.HasPrefix(text, "Error:") {
		t.Fatalf("text %q", text)
	}
}

func TestMemoryStatsKeepsMarkdown(t *testing.T) {
	srv := newContractServer(t)
	payload, _ := json.Marshal(map[string]interface{}{
		"params": map[string]interface{}{
			"name":      "memory-stats",
			"arguments": map[string]interface{}{},
		},
	})
	result, err := srv.handleToolCall(payload)
	if err != nil {
		t.Fatal(err)
	}
	call := result.(tools.CallResult)
	if call.IsError {
		t.Fatalf("%+v", call.StructuredContent)
	}
	text := call.Content.([]map[string]interface{})[0]["text"].(string)
	if !strings.Contains(text, "# Memory Stats") || call.StructuredContent.Stdout != text {
		t.Fatalf("text drifted: %s", text)
	}
	data := call.StructuredContent.Data.(map[string]interface{})
	if _, ok := data["total"]; !ok {
		t.Fatalf("%#v", data)
	}
	if _, ok := data["promoted"]; !ok {
		t.Fatalf("%#v", data)
	}
}
