package analyzer

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/config"
)

// Fase 0 cold-start defaults
const (
	DefaultLightIndexMaxFiles    = 400
	DefaultLightIndexMaxDuration = 1800 * time.Millisecond
	LightIndexCooldown           = 5 * time.Minute
)

// ProjectAnalyzer analyzes project structure and content
type ProjectAnalyzer struct {
	config config.ContextConfig
	cache  map[string]*FileInfo

	// Light index state for cold-start optimization (Fase 0)
	lightIndexed    bool
	lightIndexedAt  time.Time
	lastIndexAt     time.Time            // last index timestamp, always strictly increasing
	rootIndexedAt   map[string]time.Time // root set -> last light index time
	recentlyChanged map[string]bool      // basenames of files changed in recent git commits
	manifestMtimes  map[string]int64     // known dependency manifests -> last seen mtime
}

// FileInfo contains information about a file
type FileInfo struct {
	Path         string
	Size         int64
	Language     string
	Imports      []string
	Functions    []string
	Types        []string
	LastModified int64
	Score        int // Relevance score for queries
}

// ProjectStructure represents the analyzed project
type ProjectStructure struct {
	RootPath     string
	Files        []*FileInfo
	Dependencies []Dependency
	Structure    map[string][]string // directory -> files
	Stats        ProjectStats
}

// ProjectStats contains project statistics
type ProjectStats struct {
	TotalFiles   int
	TotalLines   int
	Languages    map[string]int
	TotalSize    int64
	GoModules    []string
	MainPackages []string
}

// Dependency represents a project dependency
type Dependency struct {
	Name    string
	Version string
	Type    string // direct, indirect
	Path    string
	Scope   string // root, module, package, app, service
}

// ChangedFile represents a file changed in git
type ChangedFile struct {
	Path           string
	Status         string // added, modified, deleted, renamed
	OldPath        string // for renamed files
	Lines          int
	SelfAuthorship bool // committed by the author themselves
}

// GitInfo contains git repository information
type GitInfo struct {
	ChangedFiles []ChangedFile
	CommitCount  int
	LastCommit   string
	Branch       string
}

// New creates a new project analyzer
func New(cfg config.ContextConfig) (*ProjectAnalyzer, error) {
	return &ProjectAnalyzer{
		config: cfg,
		cache:  make(map[string]*FileInfo),
	}, nil
}

// AnalyzeProject performs a comprehensive project analysis
func (a *ProjectAnalyzer) AnalyzeProject(rootPath string, depth int) (*ProjectStructure, error) {
	absPath, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, fmt.Errorf("invalid path: %w", err)
	}

	ps := &ProjectStructure{
		RootPath:  absPath,
		Files:     []*FileInfo{},
		Structure: make(map[string][]string),
		Stats: ProjectStats{
			Languages: make(map[string]int),
		},
	}

	// Walk project directory
	err = filepath.WalkDir(absPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}

		// Check ignore patterns
		if a.shouldIgnore(path) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		relPath, _ := filepath.Rel(absPath, path)

		if d.IsDir() {
			ps.Structure[relPath] = []string{}
			return nil
		}

		// Analyze file
		info, err := a.analyzeFile(path)
		if err != nil {
			return nil
		}

		ps.Files = append(ps.Files, info)

		// Update structure
		dir := filepath.Dir(relPath)
		ps.Structure[dir] = append(ps.Structure[dir], filepath.Base(path))

		// Update stats
		ps.Stats.TotalFiles++
		ps.Stats.TotalSize += info.Size
		ps.Stats.Languages[info.Language]++

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("failed to walk directory: %w", err)
	}

	// Analyze dependencies of the analysed project only. The configured
	// project paths may point to a different repository, so the scope has to
	// follow the path that was requested.
	if a.config.AutoDetectDeps {
		deps, err := a.AnalyzeDependenciesAt(absPath, false)
		if err == nil {
			ps.Dependencies = deps
		}
	}

	return ps, nil
}

// analyzeFile analyzes a single file
func (a *ProjectAnalyzer) analyzeFile(path string) (*FileInfo, error) {
	// Check cache
	if info, exists := a.cache[path]; exists {
		stat, err := os.Stat(path)
		if err == nil && stat.ModTime().Unix() == info.LastModified {
			return info, nil
		}
	}

	stat, err := os.Stat(path)
	if err != nil {
		return nil, err
	}

	info := &FileInfo{
		Path:         path,
		Size:         stat.Size(),
		Language:     detectLanguage(path),
		LastModified: stat.ModTime().Unix(),
	}

	// Special handling for Go files
	if strings.HasSuffix(path, ".go") {
		a.analyzeGoFile(path, info)
	}

	// Cache the result
	a.cache[path] = info

	return info, nil
}

// analyzeGoFile performs Go-specific analysis
func (a *ProjectAnalyzer) analyzeGoFile(path string, info *FileInfo) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	fset := token.NewFileSet()
	node, err := parser.ParseFile(fset, path, content, parser.ImportsOnly)
	if err != nil {
		return err
	}

	// Extract imports
	for _, imp := range node.Imports {
		importPath := strings.Trim(imp.Path.Value, `"`)
		info.Imports = append(info.Imports, importPath)
	}

	return nil
}

// GetRelevantContext retrieves context relevant to a query
func (a *ProjectAnalyzer) GetRelevantContext(query string, files []string, maxTokens int) (string, error) {
	return a.relevantContext("", query, files, maxTokens)
}

// GetRelevantContextAt retrieves context relevant to a query from an explicit
// root. When rootPath is empty the configured project paths are used.
func (a *ProjectAnalyzer) GetRelevantContextAt(rootPath, query string, files []string, maxTokens int) (string, error) {
	absRoot := ""
	if strings.TrimSpace(rootPath) != "" {
		if abs, err := filepath.Abs(rootPath); err == nil {
			absRoot = abs
		}
	}
	return a.relevantContext(absRoot, query, files, maxTokens)
}

// relevantContext builds the context answer. When absRoot is not empty the
// files come from that root only, so the answer never mixes projects.
func (a *ProjectAnalyzer) relevantContext(absRoot, query string, files []string, maxTokens int) (string, error) {
	var context strings.Builder
	tokenCount := 0

	// If specific files requested
	if len(files) > 0 {
		for _, file := range files {
			content, err := a.getFileContext(file, remainingChars(maxTokens, tokenCount))
			if err != nil || content == "" {
				continue
			}
			context.WriteString(content)
			tokenCount += len(content) / 4

			if tokenCount >= maxTokens {
				break
			}
		}
	} else {
		// Find relevant files based on query
		// Fase 0: Ensure we have a light index on cold start (bounded + git-aware)
		if absRoot != "" {
			a.ensureLightIndexFor([]string{absRoot}, DefaultLightIndexMaxFiles, DefaultLightIndexMaxDuration)
		} else {
			a.EnsureLightIndex(DefaultLightIndexMaxFiles, DefaultLightIndexMaxDuration)
		}

		relevantFiles := a.findRelevantFiles(query, absRoot)
		for _, file := range relevantFiles {
			if absRoot != "" && !isUnderRoot(file.Path, absRoot) {
				continue
			}
			content, err := a.getFileContext(file.Path, remainingChars(maxTokens, tokenCount))
			if err != nil || content == "" {
				continue
			}
			context.WriteString(content)
			tokenCount += len(content) / 4

			if tokenCount >= maxTokens {
				break
			}
		}
	}

	return context.String(), nil
}

// isUnderRoot reports whether path lives inside root.
func isUnderRoot(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// EnsureLightIndex performs a bounded, git-aware light index of the project.
// This makes get-context useful on cold start without requiring analyze-project.
// It prioritizes recently changed files (via git) and limits work by file count and time.
func (a *ProjectAnalyzer) EnsureLightIndex(maxFiles int, maxDuration time.Duration) {
	a.ensureLightIndexFor(a.config.ProjectPaths, maxFiles, maxDuration)
}

// ensureLightIndexFor indexes the given roots. The cooldown is tracked per root
// set, so indexing an explicit project never reuses the state of another one
// and never mixes files of different repositories.
func (a *ProjectAnalyzer) ensureLightIndexFor(paths []string, maxFiles int, maxDuration time.Duration) {
	if maxFiles <= 0 {
		maxFiles = 300
	}
	if maxDuration <= 0 {
		maxDuration = 1500 * time.Millisecond
	}

	// A changed dependency manifest invalidates the light index immediately
	// (imports/dependency ranking may shift even inside the cooldown window).
	if a.manifestsChanged() {
		a.ResetLightIndex()
	}

	roots := make([]string, 0, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		roots = append(roots, abs)
	}
	if len(roots) == 0 {
		return
	}

	key := strings.Join(roots, "|")
	configured := key == a.configuredRootKey()

	// Avoid re-indexing too frequently (the cooldown is per root set).
	if configured {
		if a.lightIndexed && time.Since(a.lightIndexedAt) < LightIndexCooldown {
			return
		}
	} else if last, ok := a.rootIndexedAt[key]; ok && time.Since(last) < LightIndexCooldown {
		return
	}

	start := time.Now()
	filesIndexed := 0

	// Phase 1: Git-first — index recently changed files immediately (highest value for context)
	for _, absRoot := range roots {
		changed, err := a.GetRecentlyChangedFiles(absRoot, 8)
		if err == nil && len(changed) > 0 {
			for _, cf := range changed {
				if filesIndexed >= maxFiles || time.Since(start) > maxDuration {
					break
				}
				// Build full path
				fullPath := filepath.Join(absRoot, cf.Path)
				if _, err := os.Stat(fullPath); err == nil {
					if info, err := a.analyzeFile(fullPath); err == nil {
						a.cache[fullPath] = info
						filesIndexed++
						if a.recentlyChanged == nil {
							a.recentlyChanged = make(map[string]bool)
						}
						a.recentlyChanged[filepath.Base(cf.Path)] = true
					}
				}
			}
		}
	}

	// Phase 2: Bounded walk for the rest of the project (if we still have budget)
	for _, absPath := range roots {
		if filesIndexed >= maxFiles || time.Since(start) > maxDuration {
			break
		}

		_ = filepath.WalkDir(absPath, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}

			if filesIndexed >= maxFiles || time.Since(start) > maxDuration {
				return filepath.SkipDir
			}

			if d.IsDir() {
				if a.shouldIgnore(path) {
					return filepath.SkipDir
				}
				return nil
			}

			if a.shouldIgnore(path) {
				return nil
			}

			// Skip only files whose cached entry is still fresh (mtime unchanged);
			// changed files are re-analyzed so imports/language never go stale.
			if existing, exists := a.cache[path]; exists {
				if stat, statErr := os.Stat(path); statErr == nil && stat.ModTime().Unix() == existing.LastModified {
					return nil
				}
			}

			info, err := a.analyzeFile(path)
			if err == nil {
				a.cache[path] = info
				filesIndexed++
			}
			return nil
		})
	}

	a.refreshManifestMtimesFor(roots)
	now := time.Now()
	// The system clock can return the same reading twice in a row, so the
	// timestamp is forced to move forward: the cooldown window and the
	// manifest check depend on it being strictly increasing.
	if !a.lastIndexAt.IsZero() && !now.After(a.lastIndexAt) {
		now = a.lastIndexAt.Add(time.Nanosecond)
	}
	a.lastIndexAt = now
	if configured {
		a.lightIndexed = true
		a.lightIndexedAt = now
	} else {
		if a.rootIndexedAt == nil {
			a.rootIndexedAt = make(map[string]time.Time)
		}
		a.rootIndexedAt[key] = now
	}
}

// configuredRootKey returns the key of the configured project paths.
func (a *ProjectAnalyzer) configuredRootKey() string {
	roots := make([]string, 0, len(a.config.ProjectPaths))
	for _, p := range a.config.ProjectPaths {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		roots = append(roots, abs)
	}
	return strings.Join(roots, "|")
}

// manifestsChanged reports whether any known dependency manifest changed
// (or disappeared) since the last light index.
func (a *ProjectAnalyzer) manifestsChanged() bool {
	for path, mtime := range a.manifestMtimes {
		stat, err := os.Stat(path)
		if err != nil || stat.ModTime().Unix() != mtime {
			return true
		}
	}
	return false
}

// refreshManifestMtimes records the mtimes of all discovered dependency
// manifests so later EnsureLightIndex calls can cheaply detect changes.
func (a *ProjectAnalyzer) refreshManifestMtimes() {
	a.refreshManifestMtimesFor(nil)
}

// refreshManifestMtimesFor records the mtimes of the manifests found under the
// given roots. With no roots the configured project paths are used.
func (a *ProjectAnalyzer) refreshManifestMtimesFor(roots []string) {
	if a.manifestMtimes == nil {
		a.manifestMtimes = make(map[string]int64)
	}
	if len(roots) == 0 {
		for _, projectPath := range a.config.ProjectPaths {
			absPath, err := filepath.Abs(projectPath)
			if err != nil {
				continue
			}
			roots = append(roots, absPath)
		}
	}
	for _, absPath := range roots {
		for _, m := range a.findManifests(absPath) {
			if stat, err := os.Stat(m.path); err == nil {
				a.manifestMtimes[m.path] = stat.ModTime().Unix()
			}
		}
	}
}

// quickDiscovery kept for backward compatibility (delegates to EnsureLightIndex)
func (a *ProjectAnalyzer) quickDiscovery() {
	a.EnsureLightIndex(DefaultLightIndexMaxFiles, DefaultLightIndexMaxDuration)
}

// AnalyzeDependencies analyzes project dependencies of the configured paths.
func (a *ProjectAnalyzer) AnalyzeDependencies(includeTransitive bool) ([]Dependency, error) {
	return a.analyzeDependenciesIn(a.config.ProjectPaths, includeTransitive)
}

// AnalyzeDependenciesAt analyzes the dependencies of an explicit root. The
// configured project paths are ignored so the result never mixes projects.
func (a *ProjectAnalyzer) AnalyzeDependenciesAt(rootPath string, includeTransitive bool) ([]Dependency, error) {
	if strings.TrimSpace(rootPath) == "" {
		return a.analyzeDependenciesIn(a.config.ProjectPaths, includeTransitive)
	}
	return a.analyzeDependenciesIn([]string{rootPath}, includeTransitive)
}

// analyzeDependenciesIn reads the manifests of the given roots.
func (a *ProjectAnalyzer) analyzeDependenciesIn(paths []string, includeTransitive bool) ([]Dependency, error) {
	var deps []Dependency

	// FASE 3 FIX: Iterate over all roots for multi-ecosystem/monorepo support
	for _, projectPath := range paths {
		absPath, err := filepath.Abs(projectPath)
		if err != nil {
			continue
		}
		if _, err := os.Stat(absPath); err != nil {
			continue
		}

		for _, m := range a.findManifests(absPath) {
			var parsed []Dependency
			var err error
			switch m.kind {
			case "go":
				parsed, err = a.parseGoMod(m.path, includeTransitive)
			case "node":
				parsed, err = a.parsePackageJSON(m.path, includeTransitive)
			case "pyproject":
				parsed, err = a.parsePyproject(m.path, includeTransitive)
			case "requirements":
				parsed, err = a.parseRequirements(m.path, includeTransitive)
			}
			if err != nil {
				continue
			}
			for i := range parsed {
				parsed[i].Scope = m.scope
				parsed[i].Path = m.path
			}
			deps = append(deps, parsed...)
		}
	}

	return deps, nil
}

// manifestRef is a dependency manifest found during the bounded walk
type manifestRef struct {
	path  string
	kind  string // go, node, pyproject, requirements
	scope string
}

// manifestDepthLimit and manifestCountLimit bound the manifest walk so
// dependency analysis stays cheap on large trees.
const (
	manifestDepthLimit = 4
	manifestCountLimit = 50
)

// findManifests walks root looking for dependency manifests (go.mod,
// package.json, pyproject.toml, requirements.txt), respecting IgnorePatterns
// and bounded by manifestDepthLimit/manifestCountLimit.
func (a *ProjectAnalyzer) findManifests(root string) []manifestRef {
	var manifests []manifestRef
	stop := errors.New("manifest limit reached")

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if len(manifests) >= manifestCountLimit {
			return stop
		}
		if a.shouldIgnore(path) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		if d.IsDir() {
			if rel != "." && len(strings.Split(rel, string(filepath.Separator))) > manifestDepthLimit {
				return fs.SkipDir
			}
			return nil
		}
		kind := ""
		switch d.Name() {
		case "go.mod":
			kind = "go"
		case "package.json":
			kind = "node"
		case "pyproject.toml":
			kind = "pyproject"
		case "requirements.txt":
			kind = "requirements"
		default:
			return nil
		}
		manifests = append(manifests, manifestRef{
			path:  path,
			kind:  kind,
			scope: scopeForDir(filepath.Dir(rel)),
		})
		return nil
	})
	if err != nil && !errors.Is(err, stop) {
		return manifests
	}

	return manifests
}

// scopeForDir derives a dependency scope from the manifest directory
// relative to the project root: root, package, app, service or module.
func scopeForDir(relDir string) string {
	if relDir == "." || relDir == "" {
		return "root"
	}
	first := strings.Split(filepath.ToSlash(relDir), "/")[0]
	switch first {
	case "packages", "pkg":
		return "package"
	case "apps":
		return "app"
	case "services":
		return "service"
	default:
		return "module"
	}
}

// parseGoMod parses go.mod file for dependencies
func (a *ProjectAnalyzer) parseGoMod(path string, includeTransitive bool) ([]Dependency, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var deps []Dependency
	scanner := bufio.NewScanner(file)
	inRequire := false

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		if line == "require (" {
			inRequire = true
			continue
		}

		if inRequire && line == ")" {
			inRequire = false
			continue
		}

		if inRequire || strings.HasPrefix(line, "require ") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				name := parts[0]
				if name == "require" {
					name = parts[1]
				}
				version := ""
				if len(parts) > 2 {
					version = parts[2]
				} else if len(parts) > 1 && parts[0] != "require" {
					version = parts[1]
				}

				depType := "direct"
				if strings.Contains(line, "// indirect") {
					depType = "indirect"
				}

				if includeTransitive || depType == "direct" {
					deps = append(deps, Dependency{
						Name:    name,
						Version: version,
						Type:    depType,
						Path:    path,
					})
				}
			}
		}
	}

	return deps, scanner.Err()
}

// parsePackageJSON parses package.json for npm dependencies
func (a *ProjectAnalyzer) parsePackageJSON(path string, includeTransitive bool) ([]Dependency, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	// Simple JSON parsing without external dependencies
	var pkg struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}

	if err := json.Unmarshal(data, &pkg); err != nil {
		return nil, err
	}

	var deps []Dependency

	// Add regular dependencies
	for name, version := range pkg.Dependencies {
		deps = append(deps, Dependency{
			Name:    name,
			Version: version,
			Type:    "direct",
			Path:    path,
		})
	}

	// Add dev dependencies if including transitive
	if includeTransitive {
		for name, version := range pkg.DevDependencies {
			deps = append(deps, Dependency{
				Name:    name,
				Version: version,
				Type:    "direct",
				Path:    path,
			})
		}
	}

	return deps, nil
}

// parsePyproject parses pyproject.toml for Python dependencies
func (a *ProjectAnalyzer) parsePyproject(path string, includeTransitive bool) ([]Dependency, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	content := string(data)
	var deps []Dependency

	// Simple TOML parsing for common dependency sections.
	// Supports PEP 621 `[project] dependencies = [...]` (inline or multiline)
	// and table based formats such as `[tool.poetry.dependencies]`.
	section := ""
	var array strings.Builder
	inArray := false

	addArray := func(raw string) {
		content := arrayContent(raw)
		if content == "" {
			return
		}
		for _, item := range splitTopLevel(content, ',') {
			name, version := parsePyprojectEntry(item)
			if name == "" {
				continue
			}
			deps = append(deps, Dependency{
				Name:    name,
				Version: version,
				Type:    "direct",
				Path:    path,
			})
		}
	}

	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)

		if inArray {
			array.WriteString(line)
			array.WriteString(" ")
			// The array is closed by its own bracket: a bracket inside a
			// quoted entry ("pkg[extra]") does not close it.
			if arrayComplete(array.String()) {
				addArray(array.String())
				array.Reset()
				inArray = false
			}
			continue
		}

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.Trim(line, "[]"))
			continue
		}

		key, value, op, ok := splitAtEquals(line)
		if !ok {
			continue
		}

		if section == "project" && key == "dependencies" {
			if strings.HasPrefix(value, "[") {
				array.Reset()
				array.WriteString(value)
				array.WriteString(" ")
				if arrayComplete(array.String()) {
					addArray(array.String())
					array.Reset()
				} else {
					inArray = true
				}
			}
			continue
		}

		if isPyprojectDepsSection(section) {
			name := key
			if idx := strings.Index(name, "["); idx > 0 {
				name = name[:idx]
			}
			if name == "" {
				continue
			}
			version := tomlValueVersion(value)
			if op != "=" {
				version = op + version
			}
			deps = append(deps, Dependency{
				Name:    name,
				Version: version,
				Type:    "direct",
				Path:    path,
			})
			continue
		}
	}

	return deps, nil
}

// isPyprojectDepsSection reports whether a TOML table holds dependency
// entries of the "name = constraint" form.
func isPyprojectDepsSection(section string) bool {
	switch section {
	case "project.dependencies",
		"project.optional-dependencies",
		"tool.poetry.dependencies",
		"tool.poetry.dev-dependencies",
		"tool.pdm.dev-dependencies",
		"tool.uv.dev-dependencies":
		return true
	}
	return false
}

// tomlValueVersion extracts the version constraint of a TOML value such as
// ">=1.0", "^2.0" or {version = "1.0", optional = true}.
func tomlValueVersion(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "{") {
		inner := value
		idx := strings.Index(strings.ToLower(inner), "version")
		if idx < 0 {
			return ""
		}
		inner = inner[idx+len("version"):]
		inner = strings.TrimSpace(inner)
		inner = strings.TrimPrefix(inner, "=")
		inner = strings.TrimSpace(inner)
		if cut := strings.Index(inner, ","); cut >= 0 {
			inner = inner[:cut]
		}
		return strings.Trim(strings.TrimSpace(inner), "\"'")
	}
	return strings.Trim(strings.TrimSpace(value), "\"'")
}

// arrayComplete reports whether the array opened in the text is closed. The
// brackets inside a quoted entry ("pkg[extra]") do not count.
func arrayComplete(raw string) bool {
	start := strings.Index(raw, "[")
	if start < 0 {
		return false
	}
	depth := 0
	var quote rune
	for _, r := range raw[start:] {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '[':
			depth++
		case r == ']':
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

// arrayContent returns the content of the first array of the text.
func arrayContent(raw string) string {
	start := strings.Index(raw, "[")
	if start < 0 {
		return ""
	}
	depth := 0
	var quote rune
	for i, r := range raw[start:] {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '[':
			depth++
		case r == ']':
			depth--
			if depth == 0 {
				return raw[start+1 : start+i]
			}
		}
	}
	return ""
}

// splitTopLevel splits a string by sep ignoring separators inside brackets or
// quotes, so "a[x,y],b" yields two items.
func splitTopLevel(s string, sep rune) []string {
	var out []string
	depth := 0
	var quote rune
	start := 0
	for i, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '[' || r == '(':
			depth++
		case r == ']' || r == ')':
			if depth > 0 {
				depth--
			}
		case r == sep && depth == 0:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	out = append(out, s[start:])
	return out
}

// splitAtEquals splits a requirement or TOML entry at its constraint
// separator. It returns the left side, the right side and the operator that
// precedes the separator ("" when there is none, "=" for a plain assignment).
func splitAtEquals(s string) (string, string, string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", "", false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '=' {
			continue
		}
		opStart := i
		if i > 0 {
			switch s[i-1] {
			case '<', '>', '~', '!':
				opStart = i - 1
			}
		}
		op := ""
		valueStart := i + 1
		if opStart < i {
			op = s[opStart : i+1]
		} else if valueStart < len(s) && s[valueStart] == '=' {
			op = "=="
			valueStart++
		} else {
			op = "="
		}
		left := strings.TrimSpace(s[:opStart])
		right := strings.TrimSpace(s[valueStart:])
		if left == "" {
			return "", "", "", false
		}
		return left, right, op, true
	}
	return strings.TrimSpace(s), "", "", false
}

// splitAtOperator splits a requirement that carries no '=' such as
// "pydantic<3" into its name and its constraint.
func splitAtOperator(s string) (string, string, bool) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<', '>', '^', '~', '*':
			return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i:]), true
		}
	}
	return s, "", false
}

// constraintOf returns the version constraint found in a fragment such as
// ">=1.0", "^2.0" or "autocorrect>=2.0". Empty means "no constraint".
func constraintOf(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"'")
	if s == "" {
		return ""
	}
	for _, op := range []string{"==", ">=", "<=", "~=", "!=", ">", "<"} {
		if idx := strings.Index(s, op); idx >= 0 {
			return strings.TrimSpace(s[idx:])
		}
	}
	if c := s[0]; c == '^' || c == '~' || c == '*' {
		return s
	}
	if s[0] >= '0' && s[0] <= '9' {
		return s
	}
	return ""
}

// parsePyprojectEntry parses one dependency entry of a pyproject.toml array.
// Supported shapes:
//
//	"pytest>=7.0"                   -> pytest, >=7.0
//	"pytest==7.0"                   -> pytest, ==7.0
//	"pydantic<3"                    -> pydantic, <3
//	"numpy"                         -> numpy, any
//	"spellcheck[autocorrect>=2.0]"  -> spellcheck, >=2.0
func parsePyprojectEntry(entry string) (string, string) {
	entry = strings.TrimSpace(entry)
	entry = strings.Trim(entry, "\"'")
	if entry == "" {
		return "", ""
	}

	name := entry
	extras := ""
	rest := ""

	if open := strings.Index(entry, "["); open > 0 {
		name = entry[:open]
		end := strings.Index(entry[open:], "]")
		if end < 0 {
			// No closing bracket: everything after it are extras.
			extras = entry[open+1:]
		} else {
			extras = entry[open+1 : open+end]
			rest = strings.TrimSpace(entry[open+end+1:])
		}
	}

	version := ""
	if left, right, op, ok := splitAtEquals(name); ok {
		name = left
		if op == "=" {
			version = constraintOf(right)
		} else {
			version = op + strings.TrimSpace(right)
		}
	} else if left, op, ok := splitAtOperator(name); ok {
		name = left
		version = op
	}
	if version == "" && rest != "" {
		version = constraintOf(rest)
	}
	if version == "" && extras != "" {
		version = constraintOf(extras)
	}
	if version == "" {
		version = "any"
	}
	return strings.TrimSpace(name), strings.TrimSpace(version)
}

// parseRequirements parses requirements.txt for Python dependencies
func (a *ProjectAnalyzer) parseRequirements(path string, includeTransitive bool) ([]Dependency, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var deps []Dependency
	scanner := bufio.NewScanner(strings.NewReader(string(data)))

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Skip options like -r, -e, --index-url, etc.
		if strings.HasPrefix(line, "-") {
			continue
		}

		// Skip git+https:// style deps (we can't resolve them easily)
		if strings.Contains(line, "git+") {
			continue
		}

		// Inline comments ("pkg==1.0  # comment")
		if idx := strings.Index(line, " #"); idx > 0 {
			line = strings.TrimSpace(line[:idx])
		}

		// Parse package==version or package>=version style
		name, version := parsePyprojectEntry(line)
		if name == "" {
			continue
		}

		deps = append(deps, Dependency{
			Name:    name,
			Version: version,
			Type:    "direct",
			Path:    path,
		})
	}

	return deps, scanner.Err()
}

// Helper methods

func (a *ProjectAnalyzer) shouldIgnore(path string) bool {
	for _, pattern := range a.config.IgnorePatterns {
		if matched, _ := filepath.Match(pattern, filepath.Base(path)); matched {
			return true
		}
		if strings.Contains(path, pattern) {
			return true
		}
	}
	return false
}

func (a *ProjectAnalyzer) findRelevantFiles(query, root string) []*FileInfo {
	var relevant []*FileInfo
	queryLower := strings.ToLower(query)

	for _, file := range a.cache {
		score := 0

		// Check filename match (strong signal)
		base := filepath.Base(file.Path)
		if strings.Contains(strings.ToLower(base), queryLower) {
			score += 12
		}

		// Check imports (for Go files)
		for _, imp := range file.Imports {
			if strings.Contains(strings.ToLower(imp), queryLower) {
				score += 5
			}
		}

		// Boost for recently modified on disk (last 7 days)
		if file.LastModified > 0 {
			if time.Now().Unix()-file.LastModified < 7*24*60*60 {
				score += 4
			}
		}

		// Strong boost for files we know are recently changed in git (populated during EnsureLightIndex)
		if a.recentlyChanged != nil && a.recentlyChanged[base] {
			score += 10
		}

		if score > 0 {
			file.Score = score
			relevant = append(relevant, file)
		}
	}

	// Apply additional git history boost when possible (uses GetGitInfo)
	if len(relevant) > 0 {
		// Use the requested root as reference, falling back to the configured one
		ref := root
		if ref == "" && len(a.config.ProjectPaths) > 0 {
			ref = a.config.ProjectPaths[0]
		}
		if ref != "" {
			a.boostFromGit(relevant, ref)
		}
	}

	// Sort by relevance score (highest first)
	sort.Slice(relevant, func(i, j int) bool {
		return relevant[i].Score > relevant[j].Score
	})

	return relevant
}

func remainingChars(maxTokens, usedTokens int) int {
	remaining := maxTokens - usedTokens
	if remaining <= 0 {
		return 0
	}
	return remaining * 4
}

func (a *ProjectAnalyzer) getFileContext(path string, maxChars int) (string, error) {
	if maxChars <= 0 {
		return "", nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}

	result := fmt.Sprintf("\n## File: %s\n\n```%s\n", path, detectLanguage(path))

	if len(content) > maxChars {
		result += string(content[:maxChars])
		result += "\n... (truncated)\n"
	} else {
		result += string(content)
	}

	result += "\n```\n\n"

	return result, nil
}

func detectLanguage(path string) string {
	ext := strings.ToLower(filepath.Ext(path))

	langMap := map[string]string{
		".go":    "go",
		".js":    "javascript",
		".ts":    "typescript",
		".py":    "python",
		".java":  "java",
		".c":     "c",
		".cpp":   "cpp",
		".rs":    "rust",
		".rb":    "ruby",
		".php":   "php",
		".cs":    "csharp",
		".swift": "swift",
		".kt":    "kotlin",
		".md":    "markdown",
		".json":  "json",
		".yaml":  "yaml",
		".yml":   "yaml",
		".xml":   "xml",
		".html":  "html",
		".css":   "css",
		".sql":   "sql",
		".sh":    "bash",
	}

	if lang, exists := langMap[ext]; exists {
		return lang
	}

	return "text"
}

// GetGitInfo returns git repository information for a project
func (a *ProjectAnalyzer) GetGitInfo(rootPath string) (*GitInfo, error) {
	absPath, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, fmt.Errorf("invalid path: %w", err)
	}

	// Check if it's a git repo
	gitDir := filepath.Join(absPath, ".git")
	if _, err := os.Stat(gitDir); os.IsNotExist(err) {
		return nil, nil // Not a git repo, not an error
	}

	info := &GitInfo{
		ChangedFiles: []ChangedFile{},
	}

	// Get current branch
	branch, err := a.runGitCommand(absPath, "rev-parse", "--abbrev-ref", "HEAD")
	if err == nil {
		info.Branch = strings.TrimSpace(branch)
	}

	// Get last commit hash
	commit, err := a.runGitCommand(absPath, "rev-parse", "HEAD")
	if err == nil {
		info.LastCommit = strings.TrimSpace(commit)[:12]
	}

	// Get commit count
	count, err := a.runGitCommand(absPath, "rev-list", "--count", "HEAD")
	if err == nil {
		fmt.Sscanf(strings.TrimSpace(count), "%d", &info.CommitCount)
	}

	// Get changed files from last commit
	output, err := a.runGitCommand(absPath, "diff", "--name-status", "HEAD~1", "HEAD")
	if err == nil {
		info.ChangedFiles = a.parseChangedFiles(output)
	}

	return info, nil
}

// GetRecentlyChangedFiles returns files changed in the last N commits.
// Also feeds the internal recentlyChanged map used for cold-start boosting.
func (a *ProjectAnalyzer) GetRecentlyChangedFiles(rootPath string, commitCount int) ([]ChangedFile, error) {
	absPath, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, fmt.Errorf("invalid path: %w", err)
	}

	gitDir := filepath.Join(absPath, ".git")
	if _, err := os.Stat(gitDir); os.IsNotExist(err) {
		return nil, nil
	}

	// Get files changed in last N commits
	commitRange := fmt.Sprintf("HEAD~%d..HEAD", commitCount)
	output, err := a.runGitCommand(absPath, "diff", "--name-status", commitRange)
	if err != nil {
		return nil, nil
	}

	files := a.parseChangedFiles(output)

	// Feed the recentlyChanged map (used by cold-start ranking)
	if a.recentlyChanged == nil {
		a.recentlyChanged = make(map[string]bool)
	}
	for _, f := range files {
		a.recentlyChanged[filepath.Base(f.Path)] = true
	}

	return files, nil
}

// ResetLightIndex clears the light index state (mainly useful for tests)
func (a *ProjectAnalyzer) ResetLightIndex() {
	a.lightIndexed = false
	a.lightIndexedAt = time.Time{}
	a.rootIndexedAt = nil
	a.recentlyChanged = nil
}

// IsLightIndexed returns whether a light index has been performed.
func (a *ProjectAnalyzer) IsLightIndexed() bool {
	return a.lightIndexed
}

// LightIndexStats returns basic information about the current light index state.
func (a *ProjectAnalyzer) LightIndexStats() map[string]interface{} {
	return map[string]interface{}{
		"indexed":         a.lightIndexed,
		"indexedAt":       a.lightIndexedAt,
		"cacheSize":       len(a.cache),
		"recentlyChanged": len(a.recentlyChanged),
	}
}

func (a *ProjectAnalyzer) runGitCommand(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(output), nil
}

func (a *ProjectAnalyzer) parseChangedFiles(output string) []ChangedFile {
	var files []ChangedFile
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}

		status := normalizeGitStatus(parts[0])
		file := ChangedFile{Status: status}

		if strings.HasPrefix(parts[0], "R") && len(parts) >= 3 {
			file.OldPath = parts[1]
			file.Path = parts[2]
		} else {
			file.Path = parts[1]
		}

		files = append(files, file)
	}
	return files
}

func normalizeGitStatus(status string) string {
	if status == "" {
		return "modified"
	}

	switch status[0] {
	case 'A':
		return "added"
	case 'D':
		return "deleted"
	case 'R':
		return "renamed"
	default:
		return "modified"
	}
}

// boostFromGit boosts file scores based on git change history
func (a *ProjectAnalyzer) boostFromGit(relevant []*FileInfo, rootPath string) {
	gitInfo, err := a.GetGitInfo(rootPath)
	if err != nil || gitInfo == nil {
		return
	}

	// Create a map of recently changed files
	changedMap := make(map[string]bool)
	for _, cf := range gitInfo.ChangedFiles {
		changedMap[filepath.Base(cf.Path)] = true
	}

	// Boost files that were recently changed
	for _, file := range relevant {
		if changedMap[filepath.Base(file.Path)] {
			file.Score += 5 // Extra boost for recently changed files
		}
	}
}
