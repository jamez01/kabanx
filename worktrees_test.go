package main

import (
	"os"
	"path/filepath"
	"testing"

	"kabanx/internal/gitutil"
	"kabanx/internal/paths"
	"kabanx/internal/store"
)

func TestMigrateLegacyWorktreesAndList(t *testing.T) {
	fakeTmp := t.TempDir()
	newRoot := filepath.Join(t.TempDir(), "persistent-wt")
	t.Setenv("TMPDIR", fakeTmp)
	t.Setenv("KABANX_WORKTREE_DIR", newRoot)

	app, st := newTestApp(t)
	repo := initTestRepo(t)

	proj, err := app.AddProject(store.CreateProjectInput{
		Name:     "Demo",
		RepoPath: repo,
	})
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	task, err := app.CreateTask(store.CreateTaskInput{
		ProjectSlug: proj.Slug,
		Title:       "Migrate worktree",
		Body:        "Test migration",
		Status:      store.StatusReady,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	legacyWT := filepath.Join(paths.LegacyWorktreesDir(), proj.Slug, task.ID)
	actualWT, branch, err := gitutil.EnsureWorktree(repo, "main", legacyWT, task.ID)
	if err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	if _, err := app.UpdateTask(task.ID, store.UpdateTaskInput{
		WorktreePath: &actualWT,
		Branch:       &branch,
	}); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}

	// Write an uncommitted file to confirm dirty state survives migration.
	const sentinel = "unsaved work\n"
	if err := os.WriteFile(filepath.Join(legacyWT, "wip.txt"), []byte(sentinel), 0o644); err != nil {
		t.Fatal(err)
	}

	// ListWorktrees should see the legacy worktree before migration.
	before, err := app.ListWorktrees()
	if err != nil {
		t.Fatalf("ListWorktrees before migration: %v", err)
	}
	if len(before) != 1 || filepath.Clean(before[0].Path) != filepath.Clean(legacyWT) {
		t.Fatalf("expected legacy worktree %s in ListWorktrees, got %+v", legacyWT, before)
	}

	n, err := app.MigrateLegacyWorktrees()
	if err != nil {
		t.Fatalf("MigrateLegacyWorktrees: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected 1 migrated worktree, got %d", n)
	}

	wantWT := filepath.Join(newRoot, proj.Slug, task.ID)
	if _, err := os.Stat(legacyWT); !os.IsNotExist(err) {
		t.Fatalf("expected legacy worktree %s to be removed, stat err=%v", legacyWT, err)
	}
	if !gitutil.IsGitRepo(wantWT) {
		t.Fatalf("expected migrated worktree %s to be a valid git repo", wantWT)
	}
	gotContent, err := os.ReadFile(filepath.Join(wantWT, "wip.txt"))
	if err != nil || string(gotContent) != sentinel {
		t.Fatalf("expected uncommitted file preserved, got %q (err=%v)", string(gotContent), err)
	}

	updated, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if updated.WorktreePath == nil || filepath.Clean(*updated.WorktreePath) != filepath.Clean(wantWT) {
		t.Fatalf("expected task worktree_path=%s, got %v", wantWT, updated.WorktreePath)
	}

	after, err := app.ListWorktrees()
	if err != nil {
		t.Fatalf("ListWorktrees after migration: %v", err)
	}
	if len(after) != 1 || filepath.Clean(after[0].Path) != filepath.Clean(wantWT) {
		t.Fatalf("expected migrated worktree %s in ListWorktrees, got %+v", wantWT, after)
	}

	// Empty legacy root should be cleaned up automatically.
	if _, err := os.Stat(paths.LegacyWorktreesDir()); !os.IsNotExist(err) {
		t.Fatalf("expected empty legacy root %s to be removed, stat err=%v", paths.LegacyWorktreesDir(), err)
	}
}
