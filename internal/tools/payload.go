package tools

import (
	"fmt"
	"time"

	"github.com/scopweb/mcp-go-context/internal/continuity"
	"github.com/scopweb/mcp-go-context/internal/memory"
	"github.com/scopweb/mcp-go-context/internal/projects"
	"github.com/scopweb/mcp-go-context/internal/vault"
)

type rankedSearcher interface {
	SearchRanked(query string, tags []string, project string) ([]memory.SearchResult, error)
}

func stringList(items []string) []string {
	if items == nil {
		return []string{}
	}
	return items
}

func memoryHit(mem *memory.Memory, score float64) map[string]interface{} {
	if mem == nil {
		return map[string]interface{}{}
	}
	return map[string]interface{}{
		"key":          mem.Key,
		"score":        score,
		"tags":         stringList(mem.Tags),
		"project":      mem.Project,
		"promoted":     mem.Promoted,
		"decisionType": mem.DecisionType,
		"timestamp":    mem.Timestamp.UTC().Format(time.RFC3339),
		"content":      mem.Content,
	}
}

func decisionRecord(mem *memory.Memory) map[string]interface{} {
	if mem == nil {
		return map[string]interface{}{}
	}
	return map[string]interface{}{
		"key":          mem.Key,
		"decisionType": mem.DecisionType,
		"reason":       mem.Reason,
		"alternatives": stringList(mem.Alternatives),
		"tags":         stringList(mem.Tags),
		"timestamp":    mem.Timestamp.UTC().Format(time.RFC3339),
		"content":      mem.Content,
	}
}

func decisionRecords(items []*memory.Memory) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		if item != nil {
			out = append(out, decisionRecord(item))
		}
	}
	return out
}

func rankedMemoryResult(ranked []memory.SearchResult, limit int) *Result {
	if limit > 0 && len(ranked) > limit {
		ranked = ranked[:limit]
	}
	items := make([]*memory.Memory, 0, len(ranked))
	scores := make([]float64, 0, len(ranked))
	for _, item := range ranked {
		if item.Memory == nil {
			continue
		}
		items = append(items, item.Memory)
		scores = append(scores, item.Score)
	}
	return searchMemoryResult(items, scores)
}

func searchMemoryResult(items []*memory.Memory, scores []float64) *Result {
	if len(items) == 0 {
		return successResult("No memories found", "No memories found matching your query", map[string]interface{}{
			"hits": []map[string]interface{}{},
		})
	}
	hits := make([]map[string]interface{}, 0, len(items))
	for i, item := range items {
		score := 0.0
		if i < len(scores) {
			score = scores[i]
		}
		hits = append(hits, memoryHit(item, score))
	}
	return successResult(
		fmt.Sprintf("%d memories", len(hits)),
		formatSearchResults(items),
		map[string]interface{}{"hits": hits},
	)
}

func vaultSearchHits(hits []vault.Hit) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(hits))
	for _, hit := range hits {
		if hit.Note == nil {
			continue
		}
		out = append(out, map[string]interface{}{
			"path":    hit.Note.Path,
			"title":   hit.Note.Title,
			"type":    hit.Note.Meta.Type,
			"project": hit.Note.Meta.Project,
			"tags":    stringList(hit.Note.Meta.Tags),
			"score":   hit.Score,
		})
	}
	return out
}

func vaultListData(notes []*vault.Note, total, offset int) map[string]interface{} {
	items := make([]map[string]interface{}, 0, len(notes))
	for _, note := range notes {
		if note == nil {
			continue
		}
		updated := ""
		if !note.Meta.Updated.IsZero() {
			updated = note.Meta.Updated.UTC().Format(time.RFC3339)
		}
		items = append(items, map[string]interface{}{
			"path":    note.Path,
			"title":   note.Title,
			"type":    note.Meta.Type,
			"project": note.Meta.Project,
			"tags":    stringList(note.Meta.Tags),
			"updated": updated,
		})
	}
	return map[string]interface{}{
		"notes":  items,
		"total":  total,
		"offset": offset,
	}
}

func vaultReadData(note *vault.Note, backlinks []string) map[string]interface{} {
	return map[string]interface{}{
		"path":      note.Path,
		"title":     note.Title,
		"type":      note.Meta.Type,
		"project":   note.Meta.Project,
		"tags":      stringList(note.Meta.Tags),
		"content":   note.Body,
		"backlinks": stringList(backlinks),
	}
}

func resumeData(view continuity.ResumeView) map[string]interface{} {
	var handoff interface{} = map[string]interface{}{}
	if view.Handoff != nil {
		handoff = view.Handoff
	}
	return map[string]interface{}{
		"identity":  view.Project,
		"handoff":   handoff,
		"decisions": decisionRecords(view.Decisions),
	}
}

func memoryStatsData(stats memory.Stats, byProject map[string]int) map[string]interface{} {
	if byProject == nil {
		byProject = map[string]int{}
	}
	other := stats.Memories - stats.Decisions
	if other < 0 {
		other = 0
	}
	return map[string]interface{}{
		"total":     stats.Memories,
		"promoted":  stats.Promoted,
		"byProject": byProject,
		"byType": map[string]int{
			"decision": stats.Decisions,
			"memory":   other,
		},
	}
}

func projectCounts(stats []memory.ProjectStat) map[string]int {
	out := map[string]int{}
	for _, stat := range stats {
		out[stat.Project] = stat.Count
	}
	return out
}

func projectListData(items []projects.ProjectInfo) map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		out = append(out, map[string]interface{}{
			"slug":   item.Slug,
			"path":   item.Path,
			"hasGit": item.HasGit,
		})
	}
	return map[string]interface{}{"projects": out}
}

func vaultStatsData(stats vault.Stats, orphans int) map[string]interface{} {
	byType := stats.ByType
	if byType == nil {
		byType = map[string]int{}
	}
	byProject := stats.ByProject
	if byProject == nil {
		byProject = map[string]int{}
	}
	return map[string]interface{}{
		"notes":     stats.Notes,
		"orphans":   orphans,
		"byType":    byType,
		"byProject": byProject,
	}
}
