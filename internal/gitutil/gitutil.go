package gitutil

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// DetectBaseBranch returns the repository's default branch, falling back to "main".
func DetectBaseBranch(repoPath string) string {
	if out, err := runGit(repoPath, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil && out != "" {
		return strings.TrimPrefix(out, "origin/")
	}
	if out, err := runGit(repoPath, "branch", "--show-current"); err == nil && out != "" {
		return out
	}
	if _, err := runGit(repoPath, "rev-parse", "--verify", "main"); err == nil {
		return "main"
	}
	if _, err := runGit(repoPath, "rev-parse", "--verify", "master"); err == nil {
		return "master"
	}
	return "main"
}

// IsGitRepo verifies that repoPath is inside a git work tree.
func IsGitRepo(repoPath string) bool {
	out, err := runGit(repoPath, "rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

// EnsureWorktree creates or reuses an isolated git worktree at worktreePath on branch card/<taskID>
// branched off baseBranch.
func EnsureWorktree(repoPath, baseBranch, worktreePath, taskID string) (branch string, err error) {
	branch = "card/" + taskID

	if info, statErr := os.Stat(worktreePath); statErr == nil && info.IsDir() {
		if IsGitRepo(worktreePath) {
			return branch, nil
		}
		_ = os.RemoveAll(worktreePath)
	}

	if err := os.MkdirAll(filepath.Dir(worktreePath), 0o755); err != nil {
		return "", fmt.Errorf("mkdir worktree parent: %w", err)
	}

	// Prune stale worktree metadata first (best-effort)
	_, _ = runGit(repoPath, "worktree", "prune")

	// Check if branch already exists
	if _, verifyErr := runGit(repoPath, "rev-parse", "--verify", "refs/heads/"+branch); verifyErr == nil {
		if _, err := runGit(repoPath, "worktree", "add", worktreePath, branch); err != nil {
			return "", err
		}
		return branch, nil
	}

	if strings.TrimSpace(baseBranch) == "" {
		baseBranch = DetectBaseBranch(repoPath)
	}

	if _, err := runGit(repoPath, "worktree", "add", "-b", branch, worktreePath, baseBranch); err != nil {
		// Fallback to HEAD if baseBranch doesn't exist locally yet
		if _, err2 := runGit(repoPath, "worktree", "add", "-b", branch, worktreePath, "HEAD"); err2 != nil {
			return "", err
		}
	}
	return branch, nil
}

// Diff returns the combined committed diff against baseBranch and any uncommitted diff
// inside the task worktree.
func Diff(worktreePath, baseBranch string) (string, error) {
	if worktreePath == "" {
		return "", nil
	}
	if _, err := os.Stat(worktreePath); err != nil {
		return "", fmt.Errorf("worktree not found: %w", err)
	}

	var parts []string
	if baseBranch != "" {
		if committed, err := runGit(worktreePath, "diff", baseBranch+"...HEAD"); err == nil && committed != "" {
			parts = append(parts, committed)
		}
	}
	if working, err := runGit(worktreePath, "diff", "HEAD"); err == nil && working != "" {
		// Avoid duplicating if same as committed
		if len(parts) == 0 || working != parts[0] {
			parts = append(parts, working)
		}
	}
	if untracked, err := runGit(worktreePath, "ls-files", "--others", "--exclude-standard"); err == nil && untracked != "" {
		parts = append(parts, "\n--- Untracked files ---\n"+untracked)
	}
	return strings.TrimSpace(strings.Join(parts, "\n\n")), nil
}

// MergeTaskBranch merges the task branch into baseBranch inside repoPath.
// If there are uncommitted changes in the worktree, it returns a clear error.
func MergeTaskBranch(repoPath, baseBranch, worktreePath, branch string) (string, error) {
	if branch == "" {
		return "", fmt.Errorf("no branch associated with task")
	}
	if strings.TrimSpace(baseBranch) == "" {
		baseBranch = DetectBaseBranch(repoPath)
	}

	if worktreePath != "" {
		if status, err := runGit(worktreePath, "status", "--porcelain"); err == nil && status != "" {
			return "", fmt.Errorf("worktree has uncommitted changes; commit them before merging:\n%s", status)
		}
	}

	if _, err := runGit(repoPath, "checkout", baseBranch); err != nil {
		return "", err
	}
	out, err := runGit(repoPath, "merge", "--no-ff", branch, "-m", fmt.Sprintf("Merge %s into %s", branch, baseBranch))
	if err != nil {
		return "", err
	}

	// Best-effort worktree cleanup after successful merge
	if worktreePath != "" {
		_, _ = runGit(repoPath, "worktree", "remove", "--force", worktreePath)
	}
	return out, nil
}

// WorktreeStatus summarizes uncommitted changes and ahead commits in a task worktree.
type WorktreeStatus struct {
	HasUncommitted bool     `json:"has_uncommitted"`
	Porcelain      string   `json:"porcelain"`
	AheadCommits   int      `json:"ahead_commits"`
	Commits        []string `json:"commits,omitempty"`
	Branch         string   `json:"branch"`
}

func GetWorktreeStatus(worktreePath, baseBranch, branch string) WorktreeStatus {
	st := WorktreeStatus{Branch: branch}
	if worktreePath == "" {
		return st
	}
	if _, err := os.Stat(worktreePath); err != nil {
		return st
	}
	if porcelain, err := runGit(worktreePath, "status", "--porcelain"); err == nil && porcelain != "" {
		st.HasUncommitted = true
		st.Porcelain = porcelain
	}
	if baseBranch != "" {
		if cnt, err := runGit(worktreePath, "rev-list", "--count", baseBranch+"..HEAD"); err == nil {
			_, _ = fmt.Sscanf(strings.TrimSpace(cnt), "%d", &st.AheadCommits)
		}
		if logOut, err := runGit(worktreePath, "log", "--oneline", "-n", "10", baseBranch+"..HEAD"); err == nil && logOut != "" {
			for _, line := range strings.Split(logOut, "\n") {
				line = strings.TrimSpace(line)
				if line != "" {
					st.Commits = append(st.Commits, line)
				}
			}
		}
	}
	return st
}

// CommitAll stages and commits all changes inside worktreePath.
func CommitAll(worktreePath, message string) (string, error) {
	if worktreePath == "" {
		return "", fmt.Errorf("no worktree path")
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return "", fmt.Errorf("commit message is required")
	}
	if _, err := runGit(worktreePath, "add", "-A"); err != nil {
		return "", err
	}
	status, err := runGit(worktreePath, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if status == "" {
		return "Nothing to commit (working tree clean)", nil
	}
	return runGit(worktreePath, "commit", "-m", message)
}

// PushAndCreatePR pushes branch to origin and creates a GitHub PR (or returns the
// existing PR URL if one is already open for branch).
func PushAndCreatePR(worktreePath, baseBranch, branch, title, body string) (prURL string, output string, err error) {
	if worktreePath == "" {
		return "", "", fmt.Errorf("no worktree path")
	}
	if branch == "" {
		return "", "", fmt.Errorf("no branch associated with task")
	}
	ghPath, err := exec.LookPath("gh")
	if err != nil || ghPath == "" {
		return "", "", fmt.Errorf("gh CLI not found in PATH")
	}

	// Refuse push only if clean check fails? Allow pushing committed changes and warn if dirty.
	pushOut, err := runGit(worktreePath, "push", "-u", "origin", branch)
	if err != nil {
		return "", pushOut, err
	}

	// Check if a PR already exists for this branch
	viewCmd := exec.Command(ghPath, "pr", "view", branch, "--json", "url", "--jq", ".url")
	viewCmd.Dir = worktreePath
	if out, vErr := viewCmd.Output(); vErr == nil {
		existing := strings.TrimSpace(string(out))
		if strings.HasPrefix(existing, "http") {
			return existing, fmt.Sprintf("Pushed %s and updated existing PR: %s", branch, existing), nil
		}
	}

	args := []string{"pr", "create", "--head", branch, "--title", strings.TrimSpace(title), "--body", body}
	if strings.TrimSpace(baseBranch) != "" {
		args = append(args, "--base", baseBranch)
	}
	createCmd := exec.Command(ghPath, args...)
	createCmd.Dir = worktreePath
	var stdout, stderr bytes.Buffer
	createCmd.Stdout = &stdout
	createCmd.Stderr = &stderr
	if err := createCmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return "", pushOut, fmt.Errorf("gh pr create: %w: %s", err, msg)
	}

	prURL = strings.TrimSpace(stdout.String())
	// Extract URL if extra lines are present
	for _, line := range strings.Split(prURL, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "http") {
			prURL = line
			break
		}
	}
	return prURL, fmt.Sprintf("Pushed %s and created PR: %s", branch, prURL), nil
}
