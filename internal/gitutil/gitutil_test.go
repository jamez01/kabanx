package gitutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeDiffAndMerge(t *testing.T) {
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	run(repo, "init", "-b", "main")
	run(repo, "config", "user.email", "test@example.com")
	run(repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", ".")
	run(repo, "commit", "-m", "initial")

	if base := DetectBaseBranch(repo); base != "main" {
		t.Fatalf("expected base branch main, got %s", base)
	}

	wt := filepath.Join(t.TempDir(), "wt-t_abc123")
	actualWT, branch, err := EnsureWorktree(repo, "main", wt, "t_abc123")
	if err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	if actualWT != wt {
		t.Fatalf("expected actualWT %s, got %s", wt, actualWT)
	}
	if branch != "card/t_abc123" {
		t.Fatalf("expected card/t_abc123, got %s", branch)
	}

	// Re-running EnsureWorktree with a different target path should reuse the existing worktree.
	altWT := filepath.Join(t.TempDir(), "wt-alt-t_abc123")
	reusedWT, reusedBranch, err := EnsureWorktree(repo, "main", altWT, "t_abc123")
	if err != nil {
		t.Fatalf("EnsureWorktree reuse: %v", err)
	}
	if reusedWT != wt {
		t.Fatalf("expected reusedWT %s, got %s", wt, reusedWT)
	}
	if reusedBranch != branch {
		t.Fatalf("expected reusedBranch %s, got %s", branch, reusedBranch)
	}

	if err := os.WriteFile(filepath.Join(wt, "README.md"), []byte("# Hello\nWorld!\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if dirty, _, err := HasUncommittedChanges(wt); err != nil || !dirty {
		t.Fatalf("expected dirty worktree, dirty=%v err=%v", dirty, err)
	}
	if err := RemoveWorktree(repo, wt); err == nil {
		t.Fatalf("expected RemoveWorktree to refuse dirty worktree")
	}

	diff, err := Diff(wt, "main")
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if !strings.Contains(diff, "+World!") {
		t.Fatalf("expected diff to contain +World!, got:\n%s", diff)
	}

	if ahead := CountAheadCommits(wt, "main"); ahead != 0 {
		t.Fatalf("expected 0 ahead commits before commit, got %d", ahead)
	}

	run(wt, "add", ".")
	run(wt, "commit", "-m", "add world")

	if dirty, _, err := HasUncommittedChanges(wt); err != nil || dirty {
		t.Fatalf("expected clean worktree after commit, dirty=%v err=%v", dirty, err)
	}
	if ahead := CountAheadCommits(wt, "main"); ahead != 1 {
		t.Fatalf("expected 1 ahead commit after commit, got %d", ahead)
	}

	if _, err := MergeTaskBranch(repo, "main", wt, branch); err != nil {
		t.Fatalf("MergeTaskBranch: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(repo, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "World!") {
		t.Fatalf("expected merged README to contain World!, got %s", string(data))
	}
}

func TestRemoveCleanWorktree(t *testing.T) {
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	run(repo, "init", "-b", "main")
	run(repo, "config", "user.email", "test@example.com")
	run(repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", ".")
	run(repo, "commit", "-m", "initial")

	wt := filepath.Join(t.TempDir(), "wt-clean")
	actualWT, _, err := EnsureWorktree(repo, "main", wt, "t_clean")
	if err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	if err := RemoveWorktree(repo, actualWT); err != nil {
		t.Fatalf("RemoveWorktree clean: %v", err)
	}
	if _, err := os.Stat(actualWT); !os.IsNotExist(err) {
		t.Fatalf("expected worktree dir to be removed, stat err=%v", err)
	}
}

func TestMergeTaskBranchDirtyMainAndConflictAbort(t *testing.T) {
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	run(repo, "init", "-b", "main")
	run(repo, "config", "user.email", "test@example.com")
	run(repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", ".")
	run(repo, "commit", "-m", "initial")

	wt := filepath.Join(t.TempDir(), "wt-conflict")
	actualWT, branch, err := EnsureWorktree(repo, "main", wt, "t_conflict")
	if err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(actualWT, "file.txt"), []byte("from-branch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(actualWT, "add", ".")
	run(actualWT, "commit", "-m", "branch change")

	// Dirty main repo must be rejected cleanly.
	if err := os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := MergeTaskBranch(repo, "main", actualWT, branch); err == nil {
		t.Fatalf("expected error merging into dirty main repo")
	}
	if err := os.Remove(filepath.Join(repo, "dirty.txt")); err != nil {
		t.Fatal(err)
	}

	// Conflicting commit on main must abort merge so main stays clean.
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("from-main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", ".")
	run(repo, "commit", "-m", "main change")

	if _, err := MergeTaskBranch(repo, "main", actualWT, branch); err == nil {
		t.Fatalf("expected conflict error")
	}
	dirty, porcelain, err := HasUncommittedChanges(repo)
	if err != nil {
		t.Fatalf("HasUncommittedChanges: %v", err)
	}
	if dirty {
		t.Fatalf("expected main repo to be clean after aborted merge, got:\n%s", porcelain)
	}
}

func TestMergeTaskBranchSquash(t *testing.T) {
	repo := t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	run(repo, "init", "-b", "main")
	run(repo, "config", "user.email", "test@example.com")
	run(repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", ".")
	run(repo, "commit", "-m", "initial")

	wt := filepath.Join(t.TempDir(), "wt-squash")
	actualWT, branch, err := EnsureWorktree(repo, "main", wt, "t_squash")
	if err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(actualWT, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(actualWT, "add", ".")
	run(actualWT, "commit", "-m", "commit 1")
	if err := os.WriteFile(filepath.Join(actualWT, "c.txt"), []byte("c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(actualWT, "add", ".")
	run(actualWT, "commit", "-m", "commit 2")

	if _, err := MergeTaskBranchWithStrategy(repo, "main", actualWT, branch, "squash"); err != nil {
		t.Fatalf("MergeTaskBranchWithStrategy squash: %v", err)
	}
	count := run(repo, "rev-list", "--count", "HEAD")
	if count != "2" {
		t.Fatalf("expected 2 commits after squash merge, got %s", count)
	}
}
