package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"kabanx/internal/gitutil"
	"kabanx/internal/store"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "initial")
	return repo
}

func newTestApp(t *testing.T) (*App, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	lockPath := filepath.Join(dir, "test.lock")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return NewApp(st, dbPath, lockPath, 2), st
}

func TestAppProjectTaskLifecycle(t *testing.T) {
	app, _ := newTestApp(t)
	repo := initTestRepo(t)

	proj, err := app.AddProject(store.CreateProjectInput{
		Name:     "Demo",
		RepoPath: repo,
	})
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	if proj.BaseBranch != "main" {
		t.Fatalf("expected auto-detected base branch main, got %q", proj.BaseBranch)
	}

	task, err := app.CreateTask(store.CreateTaskInput{
		ProjectSlug: proj.Slug,
		Title:       "Test task",
		Body:        "Details",
		Status:      store.StatusReady,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// Attach a clean worktree and verify marking done removes it.
	wt := filepath.Join(t.TempDir(), "wt-app")
	actualWT, branch, err := gitutil.EnsureWorktree(repo, "main", wt, task.ID)
	if err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	if _, err := app.UpdateTask(task.ID, store.UpdateTaskInput{
		WorktreePath: &actualWT,
		Branch:       &branch,
	}); err != nil {
		t.Fatalf("UpdateTask attach wt: %v", err)
	}

	// Dirty worktree must block marking done.
	dirtyFile := filepath.Join(actualWT, "change.txt")
	if err := os.WriteFile(dirtyFile, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := store.StatusDone
	if _, err := app.UpdateTask(task.ID, store.UpdateTaskInput{Status: &done}); err == nil {
		t.Fatalf("expected error marking task done with dirty worktree")
	}

	// Commit changes and verify GetBoard reports ahead commit.
	if _, err := app.CommitTaskChanges(task.ID, "add change"); err != nil {
		t.Fatalf("CommitTaskChanges: %v", err)
	}
	snap, err := app.GetBoard(proj.Slug)
	if err != nil {
		t.Fatalf("GetBoard: %v", err)
	}
	if snap.UnmergedCommits[task.ID] != 1 {
		t.Fatalf("expected 1 unmerged commit for %s, got %v", task.ID, snap.UnmergedCommits)
	}

	// Now marking done should succeed and remove the clean worktree.
	if _, err := app.UpdateTask(task.ID, store.UpdateTaskInput{Status: &done}); err != nil {
		t.Fatalf("UpdateTask done: %v", err)
	}
	if _, err := os.Stat(actualWT); !os.IsNotExist(err) {
		t.Fatalf("expected worktree removed after marking done, stat err=%v", err)
	}

	if err := app.DeleteTask(task.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
}
