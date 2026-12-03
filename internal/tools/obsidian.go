package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ObsidianListHandler lists markdown notes in the configured vault.
func ObsidianListHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Folder string `json:"folder"`
		Limit  int    `json:"limit"`
	}
	_ = json.Unmarshal(args, &params)
	if params.Limit <= 0 {
		params.Limit = 50
	}

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}
	vault := getVaultPath(srv)
	if vault == "" {
		return createErrorResponse("obsidian.vaultPath not configured")
	}

	root := vault
	if params.Folder != "" {
		root = filepath.Join(vault, params.Folder)
	}

	var notes []string
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(info.Name()), ".md") {
			rel, _ := filepath.Rel(vault, p)
			notes = append(notes, rel)
			if len(notes) >= params.Limit {
				return filepath.SkipAll
			}
		}
		return nil
	})
	if err != nil {
		return createErrorResponse(err.Error())
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Obsidian notes (%d)\n\n", len(notes)))
	for _, n := range notes {
		b.WriteString("- " + n + "\n")
	}
	return textResponse(b.String()), nil
}

// ObsidianSearchHandler searches note content in the vault.
func ObsidianSearchHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal(args, &params); err != nil || strings.TrimSpace(params.Query) == "" {
		return createErrorResponse("query required")
	}
	if params.Limit <= 0 {
		params.Limit = 20
	}

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}
	vault := getVaultPath(srv)
	if vault == "" {
		return createErrorResponse("obsidian.vaultPath not configured")
	}

	query := strings.ToLower(params.Query)
	var hits []string
	err := filepath.Walk(vault, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(strings.ToLower(info.Name()), ".md") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if strings.Contains(strings.ToLower(string(data)), query) {
			rel, _ := filepath.Rel(vault, p)
			hits = append(hits, rel)
			if len(hits) >= params.Limit {
				return filepath.SkipAll
			}
		}
		return nil
	})
	if err != nil {
		return createErrorResponse(err.Error())
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Search results for \"%s\" (%d)\n\n", params.Query, len(hits)))
	for _, h := range hits {
		b.WriteString("- " + h + "\n")
	}
	return textResponse(b.String()), nil
}

// ObsidianReadHandler reads a single note.
func ObsidianReadHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &params); err != nil || params.Path == "" {
		return createErrorResponse("path required")
	}

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}
	vault := getVaultPath(srv)
	if vault == "" {
		return createErrorResponse("obsidian.vaultPath not configured")
	}

	full, err := safeVaultPath(vault, params.Path)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	return textResponse(string(data)), nil
}

// ObsidianWriteHandler creates or overwrites a note.
func ObsidianWriteHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(args, &params); err != nil || params.Path == "" {
		return createErrorResponse("path required")
	}

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}
	vault := getVaultPath(srv)
	if vault == "" {
		return createErrorResponse("obsidian.vaultPath not configured")
	}

	full, err := safeVaultPath(vault, params.Path)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		return createErrorResponse(err.Error())
	}
	if err := os.WriteFile(full, []byte(params.Content), 0644); err != nil {
		return createErrorResponse(err.Error())
	}
	return textResponse("Wrote " + params.Path), nil
}

// ObsidianAppendHandler appends content to a note (creates if missing).
func ObsidianAppendHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(args, &params); err != nil || params.Path == "" {
		return createErrorResponse("path required")
	}

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}
	vault := getVaultPath(srv)
	if vault == "" {
		return createErrorResponse("obsidian.vaultPath not configured")
	}

	full, err := safeVaultPath(vault, params.Path)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		return createErrorResponse(err.Error())
	}

	f, err := os.OpenFile(full, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return createErrorResponse(err.Error())
	}
	defer f.Close()

	if _, err := f.WriteString("\n" + params.Content); err != nil {
		return createErrorResponse(err.Error())
	}
	return textResponse("Appended to " + params.Path), nil
}

func getVaultPath(srv ServerInterface) string {
	cfg := srv.GetConfig()
	if cfg == nil {
		return ""
	}
	if c, ok := cfg.(interface{ GetObsidianVaultPath() string }); ok {
		return c.GetObsidianVaultPath()
	}
	return ""
}

func safeVaultPath(vault, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path escapes vault")
	}
	cleanRel := filepath.Clean(rel)
	if cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes vault")
	}
	root := filepath.Clean(vault)
	full := filepath.Join(root, cleanRel)
	back, err := filepath.Rel(root, full)
	if err != nil || back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes vault")
	}
	return full, nil
}
