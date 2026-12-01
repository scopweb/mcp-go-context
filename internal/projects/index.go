package projects

import (
	"os"
	"path/filepath"
	"strings"
)

// ProjectInfo holds a lightweight view of a discovered project.
type ProjectInfo struct {
	Slug string `json:"slug"`
	Path string `json:"path"`
	HasGit bool `json:"hasGit"`
}

// Scan walks the given roots and returns projects that look like codebases.
// A directory is considered a project if it contains any of:
// go.mod, package.json, pyproject.toml, Cargo.toml, composer.json, .csproj, or .git
func Scan(roots []string) []ProjectInfo {
	var out []ProjectInfo
	seen := map[string]bool{}

	markers := []string{
		"go.mod", "package.json", "pyproject.toml",
		"Cargo.toml", "composer.json", ".git",
	}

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
			// skip deep vendor / node_modules / .git internals
			base := filepath.Base(path)
			if base == "node_modules" || base == "vendor" || base == ".git" || strings.HasPrefix(base, ".") {
				if path != abs {
					return filepath.SkipDir
				}
			}
			// only check direct children of root or one level down for speed
			if path != abs && strings.Count(path, string(filepath.Separator)) - strings.Count(abs, string(filepath.Separator)) > 2 {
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
						})
					}
					return filepath.SkipDir // don't descend further once we found a marker
				}
			}
			return nil
		})
	}
	return out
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
