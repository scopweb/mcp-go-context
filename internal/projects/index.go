package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ProjectInfo holds a lightweight view of a discovered project.
type ProjectInfo struct {
	Slug   string    `json:"slug"`
	Path   string    `json:"path"`
	HasGit bool      `json:"hasGit"`
	SeenAt time.Time `json:"seenAt,omitempty"`
}

// Index is the persisted collection of discovered projects.
type Index struct {
	Projects []ProjectInfo `json:"projects"`
	Updated  time.Time     `json:"updated"`
}

// Scan walks the given roots and returns projects that look like codebases.
func Scan(roots []string) []ProjectInfo {
	var out []ProjectInfo
	seen := map[string]bool{}

	markers := []string{
		"go.mod", "package.json", "pyproject.toml",
		"Cargo.toml", "composer.json", ".git",
	}

	now := time.Now()
	for _, root := range roots {
		if root == "" || root == "." {
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		_ = filepath.WalkDir(abs, func(path string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			base := filepath.Base(path)
			if base == "node_modules" || base == "vendor" || base == ".git" || strings.HasPrefix(base, ".") {
				if path != abs {
					return filepath.SkipDir
				}
			}
			if path != abs && strings.Count(path, string(filepath.Separator))-strings.Count(abs, string(filepath.Separator)) > 2 {
				return filepath.SkipDir
			}

			for _, m := range markers {
				if _, err := os.Stat(filepath.Join(path, m)); err == nil {
					slug := slugFromPath(path)
					if slug != "" && !seen[slug] {
						seen[slug] = true
						out = append(out, ProjectInfo{
							Slug:   slug,
							Path:   path,
							HasGit: hasGit(path),
							SeenAt: now,
						})
					}
					return filepath.SkipDir
				}
			}
			return nil
		})
	}
	return out
}

// Load reads the persisted index from path. Returns empty Index on missing file.
func Load(path string) (*Index, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Index{}, nil
		}
		return nil, err
	}
	var idx Index
	if err := json.Unmarshal(data, &idx); err != nil {
		return nil, err
	}
	return &idx, nil
}

// Save writes the index to path (creates parent dirs).
func Save(path string, idx *Index) error {
	if idx == nil {
		return nil
	}
	idx.Updated = time.Now()
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// Refresh scans roots, merges with existing (keeps unseen), and saves.
func Refresh(indexPath string, roots []string) (*Index, error) {
	existing, _ := Load(indexPath)
	scanned := Scan(roots)

	bySlug := map[string]ProjectInfo{}
	for _, p := range existing.Projects {
		bySlug[p.Slug] = p
	}
	for _, p := range scanned {
		bySlug[p.Slug] = p // overwrite with fresh scan
	}

	var merged []ProjectInfo
	for _, p := range bySlug {
		merged = append(merged, p)
	}
	idx := &Index{Projects: merged}
	if err := Save(indexPath, idx); err != nil {
		return idx, err
	}
	return idx, nil
}

func hasGit(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

func slugFromPath(p string) string {
	base := filepath.Base(p)
	if base == "" || base == "." || base == "/" {
		return ""
	}
	return strings.ToLower(strings.ReplaceAll(base, " ", "-"))
}
