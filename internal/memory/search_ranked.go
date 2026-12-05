package memory

import (
	"fmt"
	"sort"
	"strings"
)

// SearchRanked is SearchWithProject with the relevance score kept.
// The score was already computed and then dropped on the way out; the
// common tool envelope needs it in data.hits.
func (m *Manager) SearchRanked(query string, tags []string, project string) ([]SearchResult, error) {
	if !m.config.Enabled {
		return nil, fmt.Errorf("memory disabled")
	}

	unlock, err := m.begin()
	if err != nil {
		return nil, err
	}
	defer unlock()

	candidates := make(map[string]*Memory)
	queryLower := strings.ToLower(query)
	queryWords := tokenize(queryLower)

	if query != "" && len(queryWords) > 0 {
		for _, word := range queryWords {
			keys, exists := m.wordIndex[word]
			if !exists {
				continue
			}
			for key := range keys {
				if mem := m.findMemory(key); mem != nil {
					candidates[key] = mem
				}
			}
		}
	}

	if len(tags) > 0 {
		for _, tag := range tags {
			keys, exists := m.tagIndex[strings.ToLower(tag)]
			if !exists {
				continue
			}
			for key := range keys {
				if mem := m.findMemory(key); mem != nil {
					candidates[key] = mem
				}
			}
		}
	}

	if len(candidates) == 0 {
		for _, session := range m.sessions {
			for mapKey, item := range session.Memories {
				if isSuperseded(item) {
					continue
				}
				memCopy := item
				candidates[mapKey] = &memCopy
			}
		}
	}

	var results []SearchResult
	for _, mem := range candidates {
		if !m.matchesProject(mem, project) {
			continue
		}
		score := m.calculateScore(mem, queryLower, queryWords, tags)
		if score > 0 {
			results = append(results, SearchResult{Memory: mem, Score: score})
		}
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})
	if m.config.MaxResults > 0 && len(results) > m.config.MaxResults {
		results = results[:m.config.MaxResults]
	}
	return results, nil
}
