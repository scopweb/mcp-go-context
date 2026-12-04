package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Config represents the server configuration
type Config struct {
	Transport TransportConfig `json:"transport"`
	Context   ContextConfig   `json:"context"`
	Cache     CacheConfig     `json:"cache"`
	Memory    MemoryConfig    `json:"memory"`
	Obsidian  ObsidianConfig  `json:"obsidian,omitempty"`
	Vault     VaultConfig     `json:"vault,omitempty"`
}

// TransportConfig defines transport settings
type TransportConfig struct {
	Type string `json:"type"` // stdio, http, sse
	Port int    `json:"port"`
}

// ContextConfig defines context analysis settings
type ContextConfig struct {
	MaxTokens         int      `json:"maxTokens"`
	DefaultLibraries  []string `json:"defaultLibraries"`
	ProjectPaths      []string `json:"projectPaths"`
	ProjectRoots      []string `json:"projectRoots,omitempty"` // directories to scan for multiple projects
	IgnorePatterns    []string `json:"ignorePatterns"`
	AutoDetectDeps    bool     `json:"autoDetectDeps"`
	ContextWindowSize int      `json:"contextWindowSize"`
}

// CacheConfig defines caching settings
type CacheConfig struct {
	Enabled    bool   `json:"enabled"`
	Directory  string `json:"directory"`
	MaxSizeMB  int    `json:"maxSizeMB"`
	TTLMinutes int    `json:"ttlMinutes"`
}

// MemoryConfig defines conversation memory settings
type MemoryConfig struct {
	Enabled        bool   `json:"enabled"`
	Persistent     bool   `json:"persistent"`
	StoragePath    string `json:"storagePath"`
	MaxEntries     int    `json:"maxEntries"`
	MaxResults     int    `json:"maxResults"`
	SessionTTLDays int    `json:"sessionTTLDays"`
	MaxSessions    int    `json:"maxSessions"`
}

// ObsidianConfig defines optional personal vault access
type ObsidianConfig struct {
	VaultPath string `json:"vaultPath,omitempty"`
}

// VaultConfig configures the shared markdown vault.
type VaultConfig struct {
	// Path is the root folder of the vault. Defaults to ~/.mcp-go-context/vault.
	Path string `json:"path,omitempty"`
	// Mirror writes every memory, decision and handoff into the vault.
	Mirror bool `json:"mirror,omitempty"`
	// MaxNoteBytes limits the size of a generated note during imports.
	MaxNoteBytes int `json:"maxNoteBytes,omitempty"`
	// SearchLimit is the default number of results of a vault search.
	SearchLimit int `json:"searchLimit,omitempty"`
}

// DefaultConfig returns default configuration
func DefaultConfig() *Config {
	homeDir, _ := os.UserHomeDir()

	return &Config{
		Transport: TransportConfig{
			Type: "stdio",
			Port: 3000,
		},
		Context: ContextConfig{
			MaxTokens:         10000,
			DefaultLibraries:  []string{},
			ProjectPaths:      []string{"."},
			ProjectRoots:      []string{},
			IgnorePatterns:    []string{"*.log", "*.tmp", "node_modules", ".git", "vendor"},
			AutoDetectDeps:    true,
			ContextWindowSize: 5000,
		},
		Cache: CacheConfig{
			Enabled:    true,
			Directory:  filepath.Join(homeDir, ".mcp-go-context", "cache"),
			MaxSizeMB:  500,
			TTLMinutes: 1440,
		},
		Memory: MemoryConfig{
			Enabled:        true,
			Persistent:     true,
			StoragePath:    filepath.Join(homeDir, ".mcp-go-context", "memory"),
			MaxEntries:     1000,
			MaxResults:     10,
			SessionTTLDays: 30,
			MaxSessions:    100,
		},
		Obsidian: ObsidianConfig{},
		Vault: VaultConfig{
			Path:         filepath.Join(homeDir, ".mcp-go-context", "vault"),
			Mirror:       true,
			MaxNoteBytes: 120000,
			SearchLimit:  20,
		},
	}
}

// Load loads configuration from file or returns default
func Load(path string) (*Config, error) {
	cfg := DefaultConfig()

	if path == "" {
		return cfg, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, err
	}

	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, err
	}

	cfg.Memory.StoragePath = expandPath(cfg.Memory.StoragePath)
	cfg.Cache.Directory = expandPath(cfg.Cache.Directory)
	cfg.Obsidian.VaultPath = expandPath(cfg.Obsidian.VaultPath)
	cfg.Vault.Path = expandPath(cfg.Vault.Path)
	if cfg.Vault.Path == "" {
		cfg.Vault.Path = cfg.Obsidian.VaultPath
	}
	if cfg.Vault.Path == "" {
		homeDir, _ := os.UserHomeDir()
		cfg.Vault.Path = filepath.Join(homeDir, ".mcp-go-context", "vault")
	}
	if cfg.Vault.MaxNoteBytes <= 0 {
		cfg.Vault.MaxNoteBytes = 120000
	}
	if cfg.Vault.SearchLimit <= 0 {
		cfg.Vault.SearchLimit = 20
	}
	for i, r := range cfg.Context.ProjectRoots {
		cfg.Context.ProjectRoots[i] = expandPath(r)
	}

	if cfg.Memory.StoragePath != "" {
		if info, err := os.Stat(cfg.Memory.StoragePath); err == nil && !info.IsDir() {
			cfg.Memory.StoragePath = filepath.Dir(cfg.Memory.StoragePath)
		}
	}

	if len(cfg.Context.ProjectPaths) == 0 {
		cfg.Context.ProjectPaths = []string{"."}
	}

	return cfg, nil
}

func expandPath(path string) string {
	if strings.HasPrefix(path, "~/") {
		if homeDir, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(homeDir, path[2:])
		}
	}
	path = os.ExpandEnv(path)
	return path
}

func (c *Config) Save(path string) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

func (c *Config) GetProjectPaths() []string {
	return c.Context.ProjectPaths
}

// GetProjectRoots returns the multi-project scan roots.
func (c *Config) GetProjectRoots() []string {
	return c.Context.ProjectRoots
}

// GetObsidianVaultPath returns the configured personal vault path (may be empty).
func (c *Config) GetObsidianVaultPath() string {
	return c.GetVaultPath()
}

// GetVaultPath returns the root folder of the shared markdown vault.
func (c *Config) GetVaultPath() string {
	return c.Vault.Path
}

// VaultMirrorEnabled reports whether every memory must also be written to the vault.
func (c *Config) VaultMirrorEnabled() bool {
	return c.Vault.Mirror
}

// GetVaultSearchLimit returns the default number of search results.
func (c *Config) GetVaultSearchLimit() int {
	if c.Vault.SearchLimit <= 0 {
		return 20
	}
	return c.Vault.SearchLimit
}

// GetVaultMaxNoteBytes returns the maximum size of an imported note.
func (c *Config) GetVaultMaxNoteBytes() int {
	if c.Vault.MaxNoteBytes <= 0 {
		return 120000
	}
	return c.Vault.MaxNoteBytes
}
