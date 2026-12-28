package main

import (
	"os"
	"path/filepath"
	"sort"

	"kabanx/internal/gitutil"
	"kabanx/internal/store"
)

// WorktreeInfo summarizes a task worktree discovered under <tmp>/kabanx-wt.
type WorktreeInfo struct {
	ProjectSlug  string `json:"project_slug"`
	TaskID       string `json:"task_id"`
	Path         string `json:"path"`
	TaskStatus   string `json:"task_status"`
	Orphan       bool   `json:"orphan"`
	Dirty        bool   `json:"dirty"`
	AheadCommits int    `json:"ahead_commits"`
}

func worktreesRootDir() string {
	return filepath.Join(os.TempDir(), "kabanx-wt")
}

// ListWorktrees scans <tmp>/kabanx-wt/<project>/<task-id> and cross-references SQLite tasks.
func (a *App) ListWorktrees() ([]WorktreeInfo, error) {
	root := worktreesRootDir()
	projEntries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return []WorktreeInfo{}, nil
		}
		return nil, err
	}

	projects, _ := a.store.ListProjects(false)
	projBase := make(map[string]string, len(projects))
	for _, p := range projects {
		projBase[p.Slug] = p.BaseBranch
	}
	tasks, _ := a.store.ListTasks("", "")
	taskStatus := make(map[string]string, len(tasks))
	for _, t := range tasks {
		taskStatus[t.ID] = t.Status
	}

	var out []WorktreeInfo
	for _, pe := range projEntries {
		if !pe.IsDir() {
			continue
		}
		slug := pe.Name()
		taskEntries, err := os.ReadDir(filepath.Join(root, slug))
		if err != nil {
			continue
		}
		for _, te := range taskEntries {
			if !te.IsDir() {
				continue
			}
			tid := te.Name()
			wtPath := filepath.Join(root, slug, tid)
			st, exists := taskStatus[tid]
			orphan := !exists || st == store.StatusDone || st == store.StatusIgnored
			if !exists {
				st = "deleted"
			}
			dirty, _, _ := gitutil.HasUncommittedChanges(wtPath)
			ahead := 0
			if base := projBase[slug]; base != "" {
				ahead = gitutil.CountAheadCommits(wtPath, base)
			}
			out = append(out, WorktreeInfo{
				ProjectSlug:  slug,
				TaskID:       tid,
				Path:         wtPath,
				TaskStatus:   st,
				Orphan:       orphan,
				Dirty:        dirty,
				AheadCommits: ahead,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Orphan != out[j].Orphan {
			return out[i].Orphan
		}
		if out[i].ProjectSlug != out[j].ProjectSlug {
			return out[i].ProjectSlug < out[j].ProjectSlug
		}
		return out[i].TaskID < out[j].TaskID
	})
	return out, nil
}

// PruneOrphanWorktrees removes clean worktrees whose tasks are done, ignored, or deleted.
// Returns the number of worktrees removed.
func (a *App) PruneOrphanWorktrees() (int, error) {
	list, err := a.ListWorktrees()
	if err != nil {
		return 0, err
	}
	projects, _ := a.store.ListProjects(false)
	projRepo := make(map[string]string, len(projects))
	for _, p := range projects {
		projRepo[p.Slug] = p.RepoPath
	}

	removed := 0
	for _, wt := range list {
		if !wt.Orphan || wt.Dirty {
			continue
		}
		if repoPath, ok := projRepo[wt.ProjectSlug]; ok && repoPath != "" {
			if err := gitutil.RemoveWorktree(repoPath, wt.Path); err == nil {
				removed++
				continue
			}
		}
		// If the project was deleted and the worktree is clean, remove the directory directly.
		if _, ok := projRepo[wt.ProjectSlug]; !ok {
			if err := os.RemoveAll(wt.Path); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}
