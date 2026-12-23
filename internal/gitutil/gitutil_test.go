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
	branch, err := EnsureWorktree(repo, "main", wt, "t_abc123")
	if err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	if branch != "card/t_abc123" {
		t.Fatalf("expected card/t_abc123, got %s", branch)
	}

	if err := os.WriteFile(filepath.Join(wt, "README.md"), []byte("# Hello\nWorld!\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff, err := Diff(wt, "main")
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if !strings.Contains(diff, "+World!") {
		t.Fatalf("expected diff to contain +World!, got:\n%s", diff)
	}

	run(wt, "add", ".")
	run(wt, "commit", "-m", "add world")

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
