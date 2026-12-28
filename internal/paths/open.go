package paths

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// OpenInTerminal launches the OS terminal emulator at dir (best-effort, non-blocking).
func OpenInTerminal(dir string) error {
	if dir == "" {
		return fmt.Errorf("directory is empty")
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("directory not found: %s", dir)
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-a", "Terminal", dir)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "cmd", "/k", "cd", "/d", dir)
	default:
		// Try common Linux terminal emulators in order.
		terminals := []struct {
			bin  string
			args []string
		}{
			{"x-terminal-emulator", []string{}},
			{"gnome-terminal", []string{"--working-directory=" + dir}},
			{"konsole", []string{"--workdir", dir}},
			{"xfce4-terminal", []string{"--working-directory=" + dir}},
			{"kitty", []string{"--directory", dir}},
			{"alacritty", []string{"--working-directory", dir}},
			{"wezterm", []string{"start", "--cwd", dir}},
			{"xterm", []string{}},
		}
		for _, t := range terminals {
			if p, err := exec.LookPath(t.bin); err == nil {
				cmd = exec.Command(p, t.args...)
				cmd.Dir = dir
				break
			}
		}
		if cmd == nil {
			return fmt.Errorf("no supported terminal emulator found in PATH")
		}
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch terminal: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

var terminalEditors = map[string]bool{
	"vi":    true,
	"vim":   true,
	"nvim":  true,
	"nano":  true,
	"pico":  true,
	"ed":    true,
	"hx":    true,
	"helix": true,
}

func isTerminalEditor(envVal string) bool {
	fields := strings.Fields(envVal)
	if len(fields) == 0 {
		return true
	}
	base := strings.ToLower(filepath.Base(fields[0]))
	if terminalEditors[base] {
		return true
	}
	if base == "emacs" {
		for _, arg := range fields[1:] {
			if arg == "-nw" || arg == "--no-window-system" {
				return true
			}
		}
	}
	return false
}

// OpenInEditor opens dir in the user's configured GUI editor ($VISUAL, $EDITOR,
// cursor, code, or OS default).
func OpenInEditor(dir string) error {
	if dir == "" {
		return fmt.Errorf("directory is empty")
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("directory not found: %s", dir)
	}

	candidates := []string{"cursor", "code", "zed", "subl"}
	for _, env := range []string{"VISUAL", "EDITOR"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			fields := strings.Fields(v)
			if len(fields) > 0 && !isTerminalEditor(v) {
				candidates = append([]string{fields[0]}, candidates...)
			}
		}
	}

	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			cmd := exec.Command(p, dir)
			if err := cmd.Start(); err == nil {
				go func() { _ = cmd.Wait() }()
				return nil
			}
		}
	}

	// Fallback: OS file manager / default opener
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", dir)
	case "windows":
		cmd = exec.Command("explorer", dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch editor: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
