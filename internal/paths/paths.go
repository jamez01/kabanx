package paths

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

var validTaskIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// FindLatestTaskLog validates taskID and returns the path of the attempt log file
// with the highest integer attempt number, or ("", nil) if none exists.
func FindLatestTaskLog(logsDir, taskID string) (string, error) {
	if !validTaskIDRe.MatchString(taskID) {
		return "", fmt.Errorf("invalid task ID %q", taskID)
	}
	prefix := taskID + "-attempt-"
	matches, err := filepath.Glob(filepath.Join(logsDir, prefix+"*.log"))
	if err != nil || len(matches) == 0 {
		return "", err
	}
	bestPath := ""
	bestAttempt := -1
	for _, m := range matches {
		base := filepath.Base(m)
		if !strings.HasPrefix(base, prefix) || !strings.HasSuffix(base, ".log") {
			continue
		}
		numStr := strings.TrimSuffix(strings.TrimPrefix(base, prefix), ".log")
		attempt, nErr := strconv.Atoi(numStr)
		if nErr != nil {
			continue
		}
		if attempt > bestAttempt {
			bestAttempt = attempt
			bestPath = m
		}
	}
	return bestPath, nil
}

// DataDir returns the platform-standard kabanx data directory.
func DataDir() string {
	return namedDataDir("kabanx")
}

// legacyDataDir returns the previous ckb data directory for fallback migration.
func legacyDataDir() string {
	return namedDataDir("ckb")
}

func namedDataDir(name string) string {
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		return filepath.Join(base, name)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "."+name)
	}
	return filepath.Join(os.TempDir(), name)
}

// DBPath resolves the SQLite database path with flag > KABANX_DB > CKB_DB > default priority.
// If the default kabanx.db does not exist yet and a legacy ckb/ckb.db exists, it falls back
// to the legacy database so existing local data is preserved.
func DBPath(flagVal string) string {
	if v := strings.TrimSpace(flagVal); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("KABANX_DB")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("CKB_DB")); v != "" {
		return v
	}
	defaultPath := filepath.Join(DataDir(), "kabanx.db")
	if _, err := os.Stat(defaultPath); err == nil {
		return defaultPath
	}
	legacyPath := filepath.Join(legacyDataDir(), "ckb.db")
	if _, err := os.Stat(legacyPath); err == nil {
		return legacyPath
	}
	return defaultPath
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
		return filepath.Join(base, "kabanx", "logs")
	}
	return filepath.Join(os.TempDir(), "kabanx", "logs")
}

// LegacyWorktreesDir returns the previous temp-based worktrees root directory.
func LegacyWorktreesDir() string {
	return filepath.Join(os.TempDir(), "kabanx-wt")
}

// WorktreesDir returns the platform-standard persistent worktrees root directory.
// Resolution order: KABANX_WORKTREE_DIR env var > platform data dir > ~/.kabanx/worktrees > LegacyWorktreesDir().
func WorktreesDir() string {
	if v := strings.TrimSpace(os.Getenv("KABANX_WORKTREE_DIR")); v != "" {
		return filepath.Clean(v)
	}
	return worktreesDirForOS(runtime.GOOS)
}

func worktreesDirForOS(goos string) string {
	switch goos {
	case "darwin":
		if base, err := os.UserConfigDir(); err == nil && base != "" {
			return filepath.Join(base, "kabanx", "worktrees")
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, "Library", "Application Support", "kabanx", "worktrees")
		}
	case "windows":
		if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
			return filepath.Join(localApp, "kabanx", "worktrees")
		}
		if base, err := os.UserCacheDir(); err == nil && base != "" {
			return filepath.Join(base, "kabanx", "worktrees")
		}
	default:
		if xdgData := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdgData != "" && filepath.IsAbs(xdgData) {
			return filepath.Join(xdgData, "kabanx", "worktrees")
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, ".local", "share", "kabanx", "worktrees")
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".kabanx", "worktrees")
	}
	return LegacyWorktreesDir()
}

// WorktreePath returns the isolated git worktree directory for a task.
func WorktreePath(projectSlug, taskID string) string {
	return filepath.Join(WorktreesDir(), projectSlug, taskID)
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
