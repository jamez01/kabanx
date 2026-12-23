package paths

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// DataDir returns the platform-standard ckb data directory.
func DataDir() string {
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		return filepath.Join(base, "ckb")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".ckb")
	}
	return filepath.Join(os.TempDir(), "ckb")
}

// DBPath resolves the SQLite database path with flag > env > default priority.
func DBPath(flagVal string) string {
	if v := strings.TrimSpace(flagVal); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("CKB_DB")); v != "" {
		return v
	}
	return filepath.Join(DataDir(), "ckb.db")
}

// LockPath returns the single-instance dispatch lock file path next to the DB.
func LockPath(dbPath string) string {
	if dbPath != "" {
		return filepath.Join(filepath.Dir(dbPath), "dispatch.lock")
	}
	return filepath.Join(DataDir(), "dispatch.lock")
}

// LogsDir returns the platform-standard logs directory, falling back to TempDir.
func LogsDir() string {
	if base, err := os.UserCacheDir(); err == nil && base != "" {
		return filepath.Join(base, "ckb", "logs")
	}
	return filepath.Join(os.TempDir(), "ckb", "logs")
}

// WorktreePath returns the isolated git worktree directory for a task.
func WorktreePath(projectSlug, taskID string) string {
	return filepath.Join(os.TempDir(), "ckb-wt", projectSlug, taskID)
}

// FindClaudeCLI resolves the claude CLI binary via PATH first, then common
// user-local install directories (useful when launched from a GUI app menu
// with a minimal PATH).
func FindClaudeCLI() (string, error) {
	if p, err := exec.LookPath("claude"); err == nil && p != "" {
		return p, nil
	}

	home, _ := os.UserHomeDir()
	var candidates []string

	switch runtime.GOOS {
	case "windows":
		localApp := os.Getenv("LOCALAPPDATA")
		appData := os.Getenv("APPDATA")
		if localApp != "" {
			candidates = append(candidates,
				filepath.Join(localApp, "Programs", "claude", "claude.exe"),
				filepath.Join(localApp, "Microsoft", "WinGet", "Links", "claude.exe"),
			)
		}
		if appData != "" {
			candidates = append(candidates,
				filepath.Join(appData, "npm", "claude.cmd"),
				filepath.Join(appData, "npm", "claude.exe"),
			)
		}
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".local", "bin", "claude.exe"),
				filepath.Join(home, ".claude", "local", "claude.exe"),
			)
		}
	default:
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".local", "bin", "claude"),
				filepath.Join(home, ".claude", "local", "claude"),
				filepath.Join(home, ".npm-global", "bin", "claude"),
				filepath.Join(home, ".local", "share", "mise", "shims", "claude"),
				filepath.Join(home, ".nvm", "current", "bin", "claude"),
			)
		}
		candidates = append(candidates,
			"/opt/homebrew/bin/claude",
			"/usr/local/bin/claude",
			"/usr/bin/claude",
		)
	}

	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}

	return exec.LookPath("claude")
}
