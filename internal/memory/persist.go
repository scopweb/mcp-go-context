package memory

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/scopweb/mcp-go-context/internal/storage"
)

const storageSchemaVersion = 2

// ErrCapacity means every remaining entry is protected and nothing was evicted.
var ErrCapacity = errors.New("memory capacity reached; promoted memories were not evicted")

func (m *Manager) begin() (func(), error) {
	if !m.config.Enabled || m.config.StoragePath == "" {
		m.mu.Lock()
		return func() { m.mu.Unlock() }, nil
	}
	release, err := storage.Lock(m.config.StoragePath)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if err := m.reloadLocked(); err != nil {
		m.mu.Unlock()
		_ = release()
		return nil, err
	}
	return func() {
		m.mu.Unlock()
		_ = release()
	}, nil
}

func (m *Manager) reloadLocked() error {
	m.sessions = make(map[string]*Session)
	if err := m.loadSessions(); err != nil {
		return err
	}
	m.rebuildIndexes()
	return nil
}

func isSessionFile(name string) bool {
	switch name {
	case "projects.json", "schema.json":
		return false
	}
	return strings.HasSuffix(name, ".json")
}

// StoreForProject saves a memory in an explicit project, preserving promotion and usage on update.
func (m *Manager) StoreForProject(project, key, content string, tags []string, decisionType, reason string, alternatives []string) error {
	if !m.config.Enabled {
		return nil
	}
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("memory key is required")
	}
	if project == "" {
		project = m.activeProject
	}
	unlock, err := m.begin()
	if err != nil {
		return err
	}
	defer unlock()

	loc, found := m.findInProject(key, project)
	session := loc.session
	mapKey := loc.mapKey
	archiveKey := ""
	if !found {
		session = m.getCurrentSession()
		mapKey = m.freshMapKey(key, project)
		if m.config.MaxEntries > 0 && len(session.Memories) >= m.config.MaxEntries {
			if !m.evictLowScored(session) {
				return ErrCapacity
			}
		}
	} else {
		m.removeFromIndexes(mapKey, loc.mem)
		if m.shouldSupersede(loc.mem, content, decisionType, reason) {
			if m.config.MaxEntries > 0 && len(session.Memories) >= m.config.MaxEntries {
				if !m.evictLowScored(session) {
					return ErrCapacity
				}
			}
			archiveKey = m.archiveSuperseded(session, mapKey, loc.mem, key)
		}
	}

	now := time.Now().UTC()
	mem := Memory{
		Key:          key,
		Content:      content,
		Tags:         tags,
		Timestamp:    now,
		Usage:        0,
		Project:      project,
		DecisionType: decisionType,
		Reason:       reason,
		Alternatives: alternatives,
		Status:       "active",
		ValidFrom:    now,
	}
	if found {
		mem.Usage = loc.mem.Usage
		mem.Promoted = loc.mem.Promoted
		mem.Confidence = loc.mem.Confidence
		if mem.DecisionType == "" {
			mem.DecisionType = loc.mem.DecisionType
		}
		if mem.Reason == "" {
			mem.Reason = loc.mem.Reason
		}
		if len(mem.Alternatives) == 0 {
			mem.Alternatives = loc.mem.Alternatives
		}
		if len(mem.Tags) == 0 {
			mem.Tags = loc.mem.Tags
		}
		mem.Supersedes = archiveKey
	}
	mem.Related = m.findRelated(mem)
	session.Memories[mapKey] = mem
	m.addToIndexes(mapKey, mem)
	for _, relKey := range mem.Related {
		m.addBacklink(relKey, mapKey)
	}
	if err := m.saveSession(session); err != nil {
		return err
	}
	m.publish(mem)
	return nil
}

// publish sends a stored memory to the mirror (the vault) when one is
// configured. A failing mirror never breaks the primary store.
func (m *Manager) publish(mem Memory) {
	m.mirrorMu.RLock()
	mirror := m.mirror
	m.mirrorMu.RUnlock()
	if mirror == nil {
		return
	}
	_ = mirror.MirrorMemory(MirrorRecord{
		Key:          mem.Key,
		Content:      mem.Content,
		Project:      mem.Project,
		DecisionType: mem.DecisionType,
		Reason:       mem.Reason,
		Alternatives: mem.Alternatives,
		Tags:         mem.Tags,
		Related:      mem.Related,
		RelatedNotes: m.relatedNotes(mem, mem.Related),
		Promoted:     mem.Promoted,
		Timestamp:    mem.Timestamp,
	})
}

// relatedNotes resolves the keys of the related memories into the notes that
// really hold them, so the mirror can link to the right path. Only the
// relations of the same project are kept.
func (m *Manager) relatedNotes(mem Memory, keys []string) []RelatedNote {
	if len(keys) == 0 {
		return nil
	}
	out := make([]RelatedNote, 0, len(keys))
	for _, key := range keys {
		target := m.findMemory(key)
		if target == nil || !m.matchesProject(target, mem.Project) {
			continue
		}
		out = append(out, RelatedNote{
			Key:      target.Key,
			Project:  target.Project,
			Decision: target.DecisionType != "",
		})
	}
	return out
}

// unpublish removes the mirrored copy of a deleted memory.
func (m *Manager) unpublish(mem Memory) {
	m.mirrorMu.RLock()
	mirror := m.mirror
	m.mirrorMu.RUnlock()
	if mirror == nil {
		return
	}
	_ = mirror.RemoveMirroredMemory(mem.Project, mem.Key)
}

func (m *Manager) findInProject(userKey, project string) (located, bool) {
	for _, session := range m.sessions {
		for mapKey, mem := range session.Memories {
			if mem.Key == "" {
				mem.Key = mapKey
			}
			if mem.Key != userKey || isSuperseded(mem) {
				continue
			}
			if m.matchesProject(&mem, project) {
				return located{session: session, mapKey: mapKey, mem: mem}, true
			}
		}
	}
	return located{}, false
}

type located struct {
	session *Session
	mapKey  string
	mem     Memory
}

func (m *Manager) freshMapKey(userKey, project string) string {
	for _, session := range m.sessions {
		for mapKey, mem := range session.Memories {
			key := mem.Key
			if key == "" {
				key = mapKey
			}
			if key == userKey {
				return project + "::" + userKey
			}
		}
	}
	return userKey
}

func (m *Manager) shouldSupersede(old Memory, content, decisionType, reason string) bool {
	if old.DecisionType == "" && decisionType == "" {
		return false
	}
	return old.Content != content || old.Reason != reason || (decisionType != "" && decisionType != old.DecisionType)
}

func (m *Manager) archiveSuperseded(session *Session, mapKey string, old Memory, userKey string) string {
	now := time.Now().UTC()
	old.Status = "superseded"
	old.ValidTo = &now
	old.SupersededBy = userKey
	archiveKey := mapKey + "#" + strconv.FormatInt(now.UnixNano(), 10)
	session.Memories[archiveKey] = old
	return archiveKey
}

func isSuperseded(mem Memory) bool {
	return mem.Status == "superseded" || mem.ValidTo != nil
}

func (m *Manager) evictLowScored(session *Session) bool {
	for key, mem := range session.Memories {
		if isSuperseded(mem) {
			m.removeFromIndexes(key, mem)
			delete(session.Memories, key)
			return true
		}
	}
	var lowestKey string
	var lowestScore float64
	var oldest time.Time
	found := false
	for key, mem := range session.Memories {
		if mem.Promoted || isSuperseded(mem) {
			continue
		}
		score := m.calculateScore(&mem, "", nil, nil)
		// Ties are broken by age so the oldest memory leaves first and the
		// eviction stays deterministic.
		if !found || score < lowestScore || (score == lowestScore && mem.Timestamp.Before(oldest)) {
			lowestScore = score
			lowestKey = key
			oldest = mem.Timestamp
			found = true
		}
	}
	if !found {
		return false
	}
	m.removeFromIndexes(lowestKey, session.Memories[lowestKey])
	delete(session.Memories, lowestKey)
	return true
}

func prepareStorage(path string) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	release, err := storage.Lock(path)
	if err != nil {
		return err
	}
	defer release()
	return migrateLocked(path)
}

func migrateLocked(path string) error {
	schemaPath := filepath.Join(path, "schema.json")
	if _, err := os.Stat(schemaPath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	var sessions []string
	for _, entry := range entries {
		if entry.IsDir() || !isSessionFile(entry.Name()) {
			continue
		}
		sessions = append(sessions, entry.Name())
	}
	if len(sessions) > 0 {
		backup := filepath.Join(path, "backups", time.Now().UTC().Format("20060102T150405Z"))
		if err := os.MkdirAll(backup, 0o755); err != nil {
			return err
		}
		for _, name := range sessions {
			if err := copyFile(filepath.Join(path, name), filepath.Join(backup, name)); err != nil {
				return fmt.Errorf("backup %s: %w", name, err)
			}
		}
	}
	return storage.WriteAtomic(schemaPath, []byte("{\n  \"schemaVersion\": 2\n}\n"))
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

// SearchDecisionsScoped filters decisions by project. An empty project uses the active project.
func (m *Manager) SearchDecisionsScoped(decisionType, keyword, project string, limit int) ([]*Memory, error) {
	if !m.config.Enabled {
		return nil, fmt.Errorf("memory disabled")
	}
	unlock, err := m.begin()
	if err != nil {
		return nil, err
	}
	defer unlock()

	var results []*Memory
	for _, session := range m.sessions {
		for mapKey, mem := range session.Memories {
			if mem.Key == "" {
				mem.Key = mapKey
			}
			if !m.matchesProject(&mem, project) || isSuperseded(mem) {
				continue
			}
			if decisionType != "" && mem.DecisionType != decisionType {
				continue
			}
			if keyword != "" && !decisionMatches(mem, keyword) {
				continue
			}
			memCopy := mem
			results = append(results, &memCopy)
		}
	}
	sort.Slice(results, func(i, j int) bool {
		return results[i].Timestamp.After(results[j].Timestamp)
	})
	return trimMemories(results, limit), nil
}

func decisionMatches(mem Memory, keyword string) bool {
	if contains(mem.Content, keyword) || contains(mem.Reason, keyword) || contains(mem.Key, keyword) {
		return true
	}
	for _, alt := range mem.Alternatives {
		if contains(alt, keyword) {
			return true
		}
	}
	return false
}

func trimMemories(results []*Memory, limit int) []*Memory {
	if limit > 0 && len(results) > limit {
		return results[:limit]
	}
	return results
}

// DecisionHistory returns superseded snapshots for a current decision key, newest first.
func (m *Manager) DecisionHistory(key, project string) ([]*Memory, error) {
	if !m.config.Enabled {
		return nil, fmt.Errorf("memory disabled")
	}
	unlock, err := m.begin()
	if err != nil {
		return nil, err
	}
	defer unlock()
	var out []*Memory
	for _, session := range m.sessions {
		for _, mem := range session.Memories {
			if mem.Key != key || !isSuperseded(mem) || !m.matchesProject(&mem, project) {
				continue
			}
			copy := mem
			out = append(out, &copy)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ValidTo == nil || out[j].ValidTo == nil {
			return out[i].Timestamp.After(out[j].Timestamp)
		}
		return out[i].ValidTo.After(*out[j].ValidTo)
	})
	return out, nil
}

func searchableText(mem *Memory) string {
	return strings.ToLower(mem.Key + "\n" + mem.Content + "\n" + mem.Reason + "\n" + strings.Join(mem.Alternatives, "\n"))
}
