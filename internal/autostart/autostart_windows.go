//go:build windows

package autostart

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Install registers kabanx under HKCU\Software\Microsoft\Windows\CurrentVersion\Run.
func Install() ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve executable: %w", err)
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return nil, fmt.Errorf("abs executable: %w", err)
	}

	regKey := `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
	valueData := fmt.Sprintf(`"%s"`, exe)
	cmd := exec.Command("reg", "add", regKey, "/v", "kabanx", "/t", "REG_SZ", "/d", valueData, "/f")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("reg add failed: %w: %s", err, string(out))
	}
	return []string{regKey + `\kabanx`}, nil
}
