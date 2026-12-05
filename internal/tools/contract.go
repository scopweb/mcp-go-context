package tools

import (
	"encoding/json"
	"strings"
	"time"
)

// Result is the structured result of a tool. Handlers may return it
// instead of content blocks. ToolHandler's signature does not change:
// *Result is just another interface{} the protocol layer understands.
type Result struct {
	Summary   string
	Data      interface{}
	Errors    []ToolError
	Text      string
	Truncated bool
	Path      string
}

// ToolError is one structured error of the common envelope.
type ToolError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Envelope is the object every tool puts in structuredContent.
// It extends the go-build envelope so one consumer can read every MCP.
type Envelope struct {
	Success    bool        `json:"success"`
	Summary    string      `json:"summary"`
	Command    string      `json:"command"`
	Path       string      `json:"path"`
	ExitCode   int         `json:"exitCode"`
	DurationMs int64       `json:"durationMs"`
	TimedOut   bool        `json:"timedOut"`
	Truncated  bool        `json:"truncated"`
	Stdout     string      `json:"stdout"`
	Stderr     string      `json:"stderr"`
	Data       interface{} `json:"data"`
	Errors     []ToolError `json:"errors"`
	RequestID  string      `json:"requestId"`
}

// CallResult is the tools/call payload: the legacy text plus the envelope.
type CallResult struct {
	Content           interface{} `json:"content"`
	StructuredContent Envelope    `json:"structuredContent"`
	IsError           bool        `json:"isError"`
}

func (r *Result) Failed() bool {
	return r != nil && len(r.Errors) > 0
}

func (r *Result) Render() string {
	if r == nil {
		return ""
	}
	if r.Text != "" {
		return r.Text
	}
	return r.Summary
}

func successResult(summary, text string, data interface{}) *Result {
	return &Result{Summary: firstLine(summary), Text: text, Data: data}
}

// createErrorResponse marks a tool failure without turning it into a Go
// error. A Go error is reserved for "the tool could not run" (JSON-RPC).
// A Result with Errors is a tool that ran and failed: isError true.
func createErrorResponse(message string) (*Result, error) {
	message = strings.TrimSpace(message)
	return &Result{
		Summary: firstLine(message),
		Text:    "Error: " + message,
		Errors:  []ToolError{{Code: errorCode(message), Message: message}},
	}, nil
}

func errorCode(message string) string {
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "not found"),
		strings.Contains(lower, "no such file"),
		strings.Contains(lower, "cannot find the file"),
		strings.Contains(lower, "cannot find the path"),
		strings.Contains(lower, "no puede encontrar el archivo"),
		strings.Contains(lower, "no puede encontrar la ruta"),
		strings.Contains(lower, "does not exist"),
		strings.Contains(lower, "no existe"):
		return "not_found"
	case strings.Contains(lower, "required"),
		strings.Contains(lower, "invalid"):
		return "invalid_params"
	case strings.Contains(lower, "not available"),
		strings.Contains(lower, "is not available"):
		return "unavailable"
	default:
		return "tool_error"
	}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	const max = 240
	if len(s) > max {
		return s[:max] + "..."
	}
	return s
}

// ArgumentString reads one string field from a tool argument object.
func ArgumentString(args json.RawMessage, key string) string {
	if len(bytesTrim(args)) == 0 || string(args) == "null" {
		return ""
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(args, &raw); err != nil {
		return ""
	}
	value, _ := raw[key].(string)
	return strings.TrimSpace(value)
}

func bytesTrim(args json.RawMessage) json.RawMessage {
	return json.RawMessage(strings.TrimSpace(string(args)))
}

// WrapToolResult turns a handler return value into the common envelope.
// A Go error never reaches here: that path stays a JSON-RPC error.
func WrapToolResult(command, requestID, path string, elapsed time.Duration, result interface{}) CallResult {
	env := Envelope{
		Success:    true,
		Command:    command,
		Path:       path,
		DurationMs: elapsed.Milliseconds(),
		Data:       emptyObject(),
		Errors:     []ToolError{},
		RequestID:  requestID,
	}
	var content interface{}
	switch v := result.(type) {
	case *Result:
		content, env = applyResult(env, v)
	case Result:
		content, env = applyResult(env, &v)
	default:
		content = v
		stdout := textFromContent(v)
		env.Stdout = stdout
		env.Summary = summaryFromText(stdout, command)
	}
	env.Data = objectData(env.Data)
	if env.Errors == nil {
		env.Errors = []ToolError{}
	}
	return CallResult{
		Content:           content,
		StructuredContent: env,
		IsError:           !env.Success,
	}
}

func applyResult(env Envelope, r *Result) (interface{}, Envelope) {
	if r == nil {
		env.Summary = env.Command
		return textResponse(""), env
	}
	text := r.Render()
	env.Stdout = text
	env.Summary = firstLine(firstNonEmpty(r.Summary, text, env.Command))
	env.Truncated = r.Truncated
	if r.Path != "" {
		env.Path = r.Path
	}
	if r.Data != nil {
		env.Data = r.Data
	}
	if len(r.Errors) > 0 {
		env.Success = false
		env.ExitCode = 1
		env.Errors = append([]ToolError(nil), r.Errors...)
		env.Stderr = joinErrors(r.Errors)
	}
	return textResponse(text), env
}

func emptyObject() map[string]interface{} {
	return map[string]interface{}{}
}

func objectData(data interface{}) interface{} {
	if data == nil {
		return emptyObject()
	}
	return data
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func summaryFromText(text, fallback string) string {
	line := firstLine(text)
	if line == "" {
		return fallback
	}
	return line
}

func textFromContent(result interface{}) string {
	blocks, ok := result.([]map[string]interface{})
	if !ok {
		return ""
	}
	var b strings.Builder
	for _, block := range blocks {
		if text, ok := block["text"].(string); ok {
			b.WriteString(text)
		}
	}
	return b.String()
}

func joinErrors(errs []ToolError) string {
	parts := make([]string, 0, len(errs))
	for _, err := range errs {
		if msg := strings.TrimSpace(err.Message); msg != "" {
			parts = append(parts, msg)
		}
	}
	return strings.Join(parts, "\n")
}

// OutputSchema is the JSON Schema of the common envelope. It is the same
// for every tool. data stays a free object so any payload conforms.
func OutputSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"success":    map[string]interface{}{"type": "boolean"},
			"summary":    map[string]interface{}{"type": "string"},
			"command":    map[string]interface{}{"type": "string"},
			"path":       map[string]interface{}{"type": "string"},
			"exitCode":   map[string]interface{}{"type": "integer"},
			"durationMs": map[string]interface{}{"type": "integer"},
			"timedOut":   map[string]interface{}{"type": "boolean"},
			"truncated":  map[string]interface{}{"type": "boolean"},
			"stdout":     map[string]interface{}{"type": "string"},
			"stderr":     map[string]interface{}{"type": "string"},
			"data":       map[string]interface{}{"type": "object"},
			"errors": map[string]interface{}{
				"type": "array",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"code":    map[string]interface{}{"type": "string"},
						"message": map[string]interface{}{"type": "string"},
					},
					"required": []string{"code", "message"},
				},
			},
			"requestId": map[string]interface{}{"type": "string"},
		},
		"required": envelopeFields(),
	}
}

func envelopeFields() []string {
	return []string{
		"success", "summary", "command", "path", "exitCode", "durationMs",
		"timedOut", "truncated", "stdout", "stderr", "data", "errors", "requestId",
	}
}

// Hint is what a tool does to its environment, read from the handler,
// not invented. Idempotent is derived: a read, a delete, a reindex or a
// sync can be repeated without a further effect.
type Hint struct {
	ReadOnly    bool
	Destructive bool
	OpenWorld   bool
}

func (h Hint) Idempotent() bool {
	return h.ReadOnly || h.Destructive
}

func ContractHint(name string) (Hint, bool) {
	hint, ok := contractHints[name]
	return hint, ok
}

func ContractToolNames() []string {
	names := make([]string, 0, len(contractHints))
	for name := range contractHints {
		names = append(names, name)
	}
	return names
}

func applyHint(tool *Tool) {
	hint, ok := contractHints[tool.Name]
	if !ok {
		return
	}
	tool.ReadOnly = hint.ReadOnly
	tool.Destructive = hint.Destructive
	tool.OpenWorld = hint.OpenWorld
	tool.Idempotent = hint.Idempotent()
}

func toolAnnotations(tool *Tool) map[string]interface{} {
	return map[string]interface{}{
		"readOnlyHint":    tool.ReadOnly,
		"destructiveHint": tool.Destructive,
		"idempotentHint":  tool.Idempotent,
		"openWorldHint":   tool.OpenWorld,
	}
}

// schemaWithRequestID adds the optional correlation field to a copy of
// the schema. The registered schema is left alone; only tools/list grows
// an optional property, and only on tools that write.
func schemaWithRequestID(schema map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{"type": "object"}
	for key, value := range schema {
		out[key] = value
	}
	props, _ := out["properties"].(map[string]interface{})
	copied := make(map[string]interface{}, len(props)+1)
	for key, value := range props {
		copied[key] = value
	}
	if _, exists := copied["request_id"]; !exists {
		copied["request_id"] = map[string]interface{}{
			"type":        "string",
			"description": "Optional correlation id. Echoed as requestId. It does not change what the tool does.",
		}
	}
	out["properties"] = copied
	return out
}

// contractHints is the effect of each registered tool. A name missing
// from this map is a bug: tools/list would advertise the wrong policy.
var contractHints = map[string]Hint{
	"analyze-project":       {ReadOnly: true},
	"get-context":           {ReadOnly: true},
	"fetch-docs":            {ReadOnly: true, OpenWorld: true},
	"dependency-analysis":   {ReadOnly: true},
	"changed-files-context": {ReadOnly: true},
	"search-memory":         {ReadOnly: true},
	"get-decisions":         {ReadOnly: true},
	"obsidian-list":         {ReadOnly: true},
	"obsidian-search":       {ReadOnly: true},
	"obsidian-read":         {ReadOnly: true},
	"get-promoted-memories": {ReadOnly: true},
	"suggest-promotions":    {ReadOnly: true},
	"list-projects":         {ReadOnly: true},
	"switch-context":        {ReadOnly: true},
	"vault-search":          {ReadOnly: true},
	"vault-read":            {ReadOnly: true},
	"vault-list":            {ReadOnly: true},
	"vault-tags":            {ReadOnly: true},
	"vault-backlinks":       {ReadOnly: true},
	"vault-orphans":         {ReadOnly: true},
	"vault-stats":           {ReadOnly: true},
	"resume-context":        {ReadOnly: true},
	"memory-stats":          {ReadOnly: true},

	"delete-memory":   {Destructive: true},
	"obsidian-delete": {Destructive: true},
	"delete-summary":  {Destructive: true},
	"delete-handoff":  {Destructive: true},
	"vault-reindex":   {Destructive: true},
	"vault-sync":      {Destructive: true},

	"remember-conversation": {},
	"save-decision":         {},
	"write-decision":        {},
	"save-handoff":          {},
	"promote-memory":        {},
	"obsidian-write":        {},
	"obsidian-append":       {},
	"vault-write":           {},
	"import-claude-code":    {},
	"import-claude-export":  {},
	"import-claude-desktop": {},
	"import-minimax":        {},
	"import-all":            {},
}
