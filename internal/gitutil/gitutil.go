package gitutil

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ErrRepoNotFound is returned when a project's configured repo_path is empty,
// missing on disk, or not a directory.
var ErrRepoNotFound = errors.New("repository is not checked out locally")

func validateRepoDir(repoPath string) error {
	p := strings.TrimSpace(repoPath)
	if p == "" {
		return fmt.Errorf("%w: repo_path is empty", ErrRepoNotFound)
	}
	info, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("%w at %s", ErrRepoNotFound, p)
		}
		return fmt.Errorf("%w at %s: %v", ErrRepoNotFound, p, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s is not a directory", ErrRepoNotFound, p)
	}
	return nil
}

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
		if msg == "" {
			return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// DetectBaseBranch returns the repository's default branch, falling back to "main".
func DetectBaseBranch(repoPath string) string {
	if validateRepoDir(repoPath) != nil {
		return "main"
	}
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
	if validateRepoDir(repoPath) != nil {
		return false
	}
	out, err := runGit(repoPath, "rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

// findWorktreeForBranch returns the path of an existing registered worktree that
// currently has branch checked out, or "" if none is found.
func findWorktreeForBranch(repoPath, branch string) string {
	out, err := runGit(repoPath, "worktree", "list", "--porcelain")
	if err != nil || out == "" {
		return ""
	}
	wantRef := "refs/heads/" + branch
	var currentPath string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "worktree "):
			currentPath = strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			if ref == wantRef && currentPath != "" {
				if info, statErr := os.Stat(currentPath); statErr == nil && info.IsDir() {
					return currentPath
				}
			}
		case line == "":
			currentPath = ""
		}
	}
	return ""
}

// EnsureWorktree creates or reuses an isolated git worktree at worktreePath on branch card/<taskID>
// branched off baseBranch. If card/<taskID> is already checked out in another registered worktree,
// that existing worktree path is reused and returned as actualPath.
func EnsureWorktree(repoPath, baseBranch, worktreePath, taskID string) (actualPath, branch string, err error) {
	if err := validateRepoDir(repoPath); err != nil {
		return "", "", err
	}
	branch = "card/" + taskID

	if info, statErr := os.Stat(worktreePath); statErr == nil && info.IsDir() {
		if IsGitRepo(worktreePath) {
			return worktreePath, branch, nil
		}
		_ = os.RemoveAll(worktreePath)
	}

	if err := os.MkdirAll(filepath.Dir(worktreePath), 0o755); err != nil {
		return "", "", fmt.Errorf("mkdir worktree parent: %w", err)
	}

	// Prune stale worktree metadata first (best-effort)
	_, _ = runGit(repoPath, "worktree", "prune")

	// Check if branch already exists
	if _, verifyErr := runGit(repoPath, "rev-parse", "--verify", "refs/heads/"+branch); verifyErr == nil {
		if existing := findWorktreeForBranch(repoPath, branch); existing != "" {
			return existing, branch, nil
		}
		if _, err := runGit(repoPath, "worktree", "add", worktreePath, branch); err != nil {
			return "", "", err
		}
		return worktreePath, branch, nil
	}

	if strings.TrimSpace(baseBranch) == "" {
		baseBranch = DetectBaseBranch(repoPath)
	}

	if _, err := runGit(repoPath, "worktree", "add", "-b", branch, worktreePath, baseBranch); err != nil {
		// Fallback to HEAD if baseBranch doesn't exist locally yet
		if _, err2 := runGit(repoPath, "worktree", "add", "-b", branch, worktreePath, "HEAD"); err2 != nil {
			return "", "", err
		}
	}
	return worktreePath, branch, nil
}

// HasUncommittedChanges reports whether worktreePath has staged, unstaged, or untracked changes.
// If worktreePath is empty or no longer exists on disk, it returns false with no error.
func HasUncommittedChanges(worktreePath string) (bool, string, error) {
	if worktreePath == "" {
		return false, "", nil
	}
	if _, err := os.Stat(worktreePath); err != nil {
		if os.IsNotExist(err) {
			return false, "", nil
		}
		return false, "", err
	}
	porcelain, err := runGit(worktreePath, "status", "--porcelain")
	if err != nil {
		return false, "", err
	}
	return porcelain != "", porcelain, nil
}

// RemoveWorktree removes a clean git worktree and prunes stale metadata.
// It does not pass --force, so git itself refuses to delete uncommitted work.
func RemoveWorktree(repoPath, worktreePath string) error {
	if worktreePath == "" {
		return nil
	}
	if _, err := os.Stat(worktreePath); err != nil {
		if os.IsNotExist(err) {
			if validateRepoDir(repoPath) == nil {
				_, _ = runGit(repoPath, "worktree", "prune")
			}
			return nil
		}
		return err
	}
	if _, err := runGit(repoPath, "worktree", "remove", worktreePath); err != nil {
		return err
	}
	_, _ = runGit(repoPath, "worktree", "prune")
	return nil
}

// MoveWorktree relocates an existing git worktree from oldPath to newPath while keeping
// git's worktree metadata consistent. It tries `git worktree move` first and falls back to
// a verified copy + `git worktree repair` if moving fails with a cross-device link error.
func MoveWorktree(repoPath, oldPath, newPath string) error {
	if oldPath == "" || newPath == "" {
		return fmt.Errorf("move worktree: empty path")
	}
	if filepath.Clean(oldPath) == filepath.Clean(newPath) {
		return nil
	}
	if _, err := os.Stat(oldPath); err != nil {
		return fmt.Errorf("move worktree: source %s: %w", oldPath, err)
	}
	if _, err := os.Stat(newPath); err == nil {
		return fmt.Errorf("move worktree: destination %s already exists", newPath)
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
		return fmt.Errorf("mkdir worktree parent: %w", err)
	}

	if _, err := runGit(repoPath, "worktree", "move", oldPath, newPath); err == nil {
		return nil
	} else {
		msg := strings.ToLower(err.Error())
		if !strings.Contains(msg, "cross-device") && !strings.Contains(msg, "exdev") {
			return err
		}
		if copyErr := copyTree(oldPath, newPath); copyErr != nil {
			_ = os.RemoveAll(newPath)
			return fmt.Errorf("cross-device copy %s -> %s: %w", oldPath, newPath, copyErr)
		}
		if _, repErr := runGit(repoPath, "worktree", "repair", newPath); repErr != nil {
			_ = os.RemoveAll(newPath)
			return fmt.Errorf("repair migrated worktree %s: %w", newPath, repErr)
		}
		if !IsGitRepo(newPath) {
			_ = os.RemoveAll(newPath)
			return fmt.Errorf("migrated worktree %s failed git validation", newPath)
		}
		if rmErr := os.RemoveAll(oldPath); rmErr != nil {
			return fmt.Errorf("remove legacy worktree %s after copy: %w", oldPath, rmErr)
		}
		_, _ = runGit(repoPath, "worktree", "prune")
		return nil
	}
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()
		switch {
		case mode&os.ModeSymlink != 0:
			linkTarget, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(linkTarget, target)
		case d.IsDir():
			return os.MkdirAll(target, mode.Perm())
		default:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			in, err := os.Open(path)
			if err != nil {
				return err
			}
			defer in.Close()
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, in); err != nil {
				_ = out.Close()
				return err
			}
			return out.Close()
		}
	})
}

// CountAheadCommits returns the number of commits in worktreePath ahead of baseBranch.
func CountAheadCommits(worktreePath, baseBranch string) int {
	if worktreePath == "" || baseBranch == "" {
		return 0
	}
	if _, err := os.Stat(worktreePath); err != nil {
		return 0
	}
	cnt, err := runGit(worktreePath, "rev-list", "--count", baseBranch+"..HEAD")
	if err != nil {
		return 0
	}
	n := 0
	_, _ = fmt.Sscanf(strings.TrimSpace(cnt), "%d", &n)
	return n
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

// MergeTaskBranch merges the task branch into baseBranch inside repoPath using --no-ff.
func MergeTaskBranch(repoPath, baseBranch, worktreePath, branch string) (string, error) {
	return MergeTaskBranchWithStrategy(repoPath, baseBranch, worktreePath, branch, "merge")
}

// MergeTaskBranchWithStrategy merges branch into baseBranch using strategy:
// "merge" (default --no-ff), "squash" (--squash + commit), or "rebase" (rebase onto baseBranch then --ff-only).
func MergeTaskBranchWithStrategy(repoPath, baseBranch, worktreePath, branch, strategy string) (string, error) {
	if branch == "" {
		return "", fmt.Errorf("no branch associated with task")
	}
	if err := validateRepoDir(repoPath); err != nil {
		return "", err
	}
	if strings.TrimSpace(baseBranch) == "" {
		baseBranch = DetectBaseBranch(repoPath)
	}
	strategy = strings.ToLower(strings.TrimSpace(strategy))
	if strategy == "" {
		strategy = "merge"
	}

	if worktreePath != "" {
		if status, err := runGit(worktreePath, "status", "--porcelain"); err == nil && status != "" {
			return "", fmt.Errorf("worktree has uncommitted changes; commit them before merging:\n%s", status)
		}
	}

	if dirty, porcelain, err := HasUncommittedChanges(repoPath); err != nil {
		return "", fmt.Errorf("inspect main repo %s: %w", repoPath, err)
	} else if dirty {
		return "", fmt.Errorf("main repository has uncommitted changes; commit or stash them before merging:\n%s", porcelain)
	}

	var out string
	var err error
	switch strategy {
	case "squash":
		if _, err = runGit(repoPath, "checkout", baseBranch); err != nil {
			return "", err
		}
		if _, err = runGit(repoPath, "merge", "--squash", branch); err != nil {
			_, _ = runGit(repoPath, "merge", "--abort")
			return "", err
		}
		out, err = runGit(repoPath, "commit", "-m", fmt.Sprintf("Squash merge %s into %s", branch, baseBranch))
	case "rebase":
		if worktreePath != "" {
			if _, err = runGit(worktreePath, "rebase", baseBranch); err != nil {
				_, _ = runGit(worktreePath, "rebase", "--abort")
				return "", err
			}
		}
		if _, err = runGit(repoPath, "checkout", baseBranch); err != nil {
			return "", err
		}
		out, err = runGit(repoPath, "merge", "--ff-only", branch)
	case "merge":
		if _, err = runGit(repoPath, "checkout", baseBranch); err != nil {
			return "", err
		}
		out, err = runGit(repoPath, "merge", "--no-ff", branch, "-m", fmt.Sprintf("Merge %s into %s", branch, baseBranch))
		if err != nil {
			_, _ = runGit(repoPath, "merge", "--abort")
			return "", err
		}
	default:
		return "", fmt.Errorf("unsupported merge strategy %q (expected merge, squash, or rebase)", strategy)
	}
	if err != nil {
		_, _ = runGit(repoPath, "merge", "--abort")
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
	return PushAndCreatePRWithOptions(worktreePath, baseBranch, branch, title, body, false)
}

// PushAndCreatePRWithOptions pushes branch to origin and creates a GitHub PR,
// passing --draft when draft is true.
func PushAndCreatePRWithOptions(worktreePath, baseBranch, branch, title, body string, draft bool) (prURL string, output string, err error) {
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
	if draft {
		args = append(args, "--draft")
	}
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

// CloneRepo clones remoteOrSlug (either a full git URL or a GitHub "owner/repo" slug)
// into destPath. If destPath already exists and is a git repository, it returns destPath
// without re-cloning.
func CloneRepo(remoteOrSlug, destPath string) (string, error) {
	remote := strings.TrimSpace(remoteOrSlug)
	dest := strings.TrimSpace(destPath)
	if remote == "" {
		return "", fmt.Errorf("repository URL or owner/repo is required")
	}
	if dest == "" {
		return "", fmt.Errorf("destination path is required")
	}
	if info, err := os.Stat(dest); err == nil {
		if info.IsDir() && IsGitRepo(dest) {
			return dest, nil
		}
		if entries, rErr := os.ReadDir(dest); rErr == nil && len(entries) > 0 {
			return "", fmt.Errorf("destination %s already exists and is not a git repository", dest)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", fmt.Errorf("create parent directory: %w", err)
	}

	isFullURL := strings.HasPrefix(remote, "http://") ||
		strings.HasPrefix(remote, "https://") ||
		strings.HasPrefix(remote, "git@") ||
		strings.HasPrefix(remote, "ssh://") ||
		strings.HasPrefix(remote, "file://")

	if !isFullURL {
		if ghPath, err := exec.LookPath("gh"); err == nil && ghPath != "" {
			cmd := exec.Command(ghPath, "repo", "clone", remote, dest)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				msg := strings.TrimSpace(stderr.String())
				if msg == "" {
					msg = strings.TrimSpace(stdout.String())
				}
				if msg == "" {
					return "", fmt.Errorf("gh repo clone %s: %w", remote, err)
				}
				return "", fmt.Errorf("gh repo clone %s: %w: %s", remote, err, msg)
			}
			return dest, nil
		}
		remote = "https://github.com/" + strings.TrimSuffix(strings.Trim(remote, "/"), ".git") + ".git"
	}

	if _, err := runGit("", "clone", remote, dest); err != nil {
		return "", err
	}
	return dest, nil
}

// GuessGitHubRepoFromText scans texts for a GitHub URL and returns "owner/repo" if found.
func GuessGitHubRepoFromText(texts ...string) string {
	for _, txt := range texts {
		for _, field := range strings.Fields(txt) {
			cleaned := strings.TrimRight(strings.TrimLeft(field, "(<[\"'"), ").,;:]>'\"")
			if !strings.HasPrefix(cleaned, "https://github.com/") && !strings.HasPrefix(cleaned, "http://github.com/") {
				continue
			}
			u, err := url.Parse(cleaned)
			if err != nil || !strings.EqualFold(u.Host, "github.com") {
				continue
			}
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
				repo := strings.TrimSuffix(parts[1], ".git")
				return parts[0] + "/" + repo
			}
		}
	}
	return ""
}
