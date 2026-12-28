//go:build linux

package autostart

import (
	"fmt"
	"os"
	"path/filepath"
)

// Install writes Linux desktop entry and XDG autostart files.
func Install() ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve executable: %w", err)
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return nil, fmt.Errorf("abs executable: %w", err)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("user home dir: %w", err)
	}

	execLine := fmt.Sprintf("%q", exe)
	desktop := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=kabanx
Comment=Multi-repo AI Work Manager & Kanban Board
Exec=%s
Icon=kabanx
StartupWMClass=kabanx
Terminal=false
Categories=Development;
StartupNotify=true
`, execLine)

	targets := []string{
		filepath.Join(home, ".local", "share", "applications", "kabanx.desktop"),
		filepath.Join(home, ".config", "autostart", "kabanx.desktop"),
	}

	for _, t := range targets {
		if err := os.MkdirAll(filepath.Dir(t), 0o755); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", filepath.Dir(t), err)
		}
		if err := os.WriteFile(t, []byte(desktop), 0o644); err != nil {
			return nil, fmt.Errorf("write %s: %w", t, err)
		}
	}
	return targets, nil
}
