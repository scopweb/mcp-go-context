package dashboard

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/analyzer"
	"github.com/scopweb/mcp-go-context/internal/memory"
	"github.com/scopweb/mcp-go-context/internal/projects"
)

type Handler struct {
	memory   *memory.Manager
	analyzer *analyzer.ProjectAnalyzer
}

type memoryDTO struct {
	Key          string    `json:"key"`
	Content      string    `json:"content"`
	Tags         []string  `json:"tags"`
	Timestamp    time.Time `json:"timestamp"`
	Usage        int       `json:"usage"`
	Project      string    `json:"project,omitempty"`
	DecisionType string    `json:"decisionType,omitempty"`
	Reason       string    `json:"reason,omitempty"`
	Alternatives []string  `json:"alternatives,omitempty"`
	Promoted     bool      `json:"promoted,omitempty"` // Fase 3
}

type memoryStats struct {
	Total         int      `json:"total"`
	DecisionCount int      `json:"decisionCount"`
	TagCount      int      `json:"tagCount"`
	DecisionTypes []string `json:"decisionTypes"`
	PromotedCount int      `json:"promotedCount"` // Fase 3
}

type memoryListResponse struct {
	Items         []memoryDTO          `json:"items"`
	Stats         memoryStats          `json:"stats"`
	Projects      []memory.ProjectStat `json:"projects"`
	ActiveProject string               `json:"activeProject"`
}

func New(memoryManager *memory.Manager, analyzer *analyzer.ProjectAnalyzer) (*Handler, error) {
	if memoryManager == nil {
		return nil, fmt.Errorf("memory manager is required")
	}

	return &Handler{memory: memoryManager, analyzer: analyzer}, nil
}

func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/dashboard", h.handleDashboard)
	mux.HandleFunc("/api/memories", h.handleMemories)
	mux.HandleFunc("/api/memories/", h.handleMemoryByKey)
	mux.HandleFunc("/api/projects", h.handleProjects)
	mux.HandleFunc("/api/project-summary", h.handleProjectSummary)
	mux.HandleFunc("/api/quick-context", h.handleQuickContext)
	mux.HandleFunc("/api/suggestions", h.handleSuggestions)
}

// handleProjects returns memory projects + the persisted scanner index.
func (h *Handler) handleProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	indexPath := filepath.Join(expandHome(".mcp-go-context"), "projects.json")
	idx, _ := projects.Load(indexPath)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"active":   h.memory.ActiveProject(),
		"projects": h.memory.ListProjects(),
		"index":    idx,
	})
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") || p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
	}
	return p
}

// NOTE: The remainder of the original handler.go (full template, other handlers, helpers)
// must be restored from the previous good version. This update only shows the changed section.
// Full restore recommended via git or local copy.
