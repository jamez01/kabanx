package main

import (
	"log"
	"os"
	"path/filepath"
	"sort"

	"kabanx/internal/gitutil"
	"kabanx/internal/paths"
	"kabanx/internal/store"
)

// WorktreeInfo summarizes a task worktree discovered under the current or legacy worktrees root.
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
	return paths.WorktreesDir()
}

func worktreesRoots() []string {
	primary := filepath.Clean(paths.WorktreesDir())
	legacy := filepath.Clean(paths.LegacyWorktreesDir())
	if primary == legacy {
		return []string{primary}
	}
	return []string{primary, legacy}
}

// ListWorktrees scans the configured worktrees root (and the legacy temp root if distinct)
// and cross-references SQLite tasks.
func (a *App) ListWorktrees() ([]WorktreeInfo, error) {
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

	seen := make(map[string]bool)
	out := []WorktreeInfo{}
	for _, root := range worktreesRoots() {
		projEntries, err := os.ReadDir(root)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}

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
				if seen[wtPath] {
					continue
				}
				seen[wtPath] = true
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

// MigrateLegacyWorktrees moves task worktrees from <TempDir>/kabanx-wt into paths.WorktreesDir()
// and updates matching task worktree_path entries in SQLite. Existing destination paths are never overwritten.
func (a *App) MigrateLegacyWorktrees() (int, error) {
	newRoot := filepath.Clean(paths.WorktreesDir())
	legacyRoot := filepath.Clean(paths.LegacyWorktreesDir())
	if newRoot == legacyRoot {
		return 0, nil
	}
	projEntries, err := os.ReadDir(legacyRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}

	projects, _ := a.store.ListProjects(false)
	projRepo := make(map[string]string, len(projects))
	for _, p := range projects {
		projRepo[p.Slug] = p.RepoPath
	}
	tasks, _ := a.store.ListTasks("", "")
	taskByID := make(map[string]store.Task, len(tasks))
	for _, t := range tasks {
		taskByID[t.ID] = t
	}

	migrated := 0
	for _, pe := range projEntries {
		if !pe.IsDir() {
			continue
		}
		slug := pe.Name()
		legacyProjDir := filepath.Join(legacyRoot, slug)
		taskEntries, err := os.ReadDir(legacyProjDir)
		if err != nil {
			continue
		}
		repoPath := projRepo[slug]
		if repoPath == "" {
			continue
		}
		if _, err := os.Stat(repoPath); err != nil {
			continue
		}
		for _, te := range taskEntries {
			if !te.IsDir() {
				continue
			}
			tid := te.Name()
			oldPath := filepath.Join(legacyProjDir, tid)
			newPath := filepath.Join(newRoot, slug, tid)
			if _, err := os.Stat(newPath); err == nil {
				log.Printf("skip migrating legacy worktree %s: destination %s already exists", oldPath, newPath)
				continue
			}
			if !gitutil.IsGitRepo(oldPath) {
				continue
			}
			if err := gitutil.MoveWorktree(repoPath, oldPath, newPath); err != nil {
				log.Printf("failed to migrate legacy worktree %s -> %s: %v", oldPath, newPath, err)
				continue
			}
			if t, ok := taskByID[tid]; ok && t.WorktreePath != nil && filepath.Clean(*t.WorktreePath) == filepath.Clean(oldPath) {
				np := newPath
				if _, _, err := a.store.UpdateTask(t.ID, store.UpdateTaskInput{WorktreePath: &np}); err != nil {
					log.Printf("migrated worktree %s -> %s but failed to update task %s: %v", oldPath, newPath, t.ID, err)
				}
			}
			migrated++
		}
		_ = os.Remove(legacyProjDir)
	}
	_ = os.Remove(legacyRoot)
	return migrated, nil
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
