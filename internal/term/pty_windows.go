//go:build windows

package term

import (
	"context"
	"os"
	"os/exec"
	"strings"

	"github.com/UserExistsError/conpty"
)

type winPTY struct {
	cpty *conpty.ConPty
}

func defaultShell() string {
	for _, candidate := range []string{"pwsh.exe", "powershell.exe", "cmd.exe"} {
		if p, err := exec.LookPath(candidate); err == nil {
			return p
		}
	}
	if comspec := os.Getenv("COMSPEC"); comspec != "" {
		return comspec
	}
	return "cmd.exe"
}

func startPTY(cwd string, cols, rows int) (ptyHandle, error) {
	return startPTYCommand(cwd, defaultShell(), nil, cols, rows)
}

func quoteWinArg(s string) string {
	if s == "" || !strings.ContainsAny(s, " \t\n\v\"") {
		return s
	}
	escaped := strings.ReplaceAll(s, `"`, `\"`)
	return `"` + escaped + `"`
}

func startPTYCommand(cwd, bin string, args []string, cols, rows int) (ptyHandle, error) {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, quoteWinArg(bin))
	for _, a := range args {
		parts = append(parts, quoteWinArg(a))
	}
	cmdLine := strings.Join(parts, " ")
	cpty, err := conpty.Start(
		cmdLine,
		conpty.ConPtyDimensions(cols, rows),
		conpty.ConPtyWorkDir(cwd),
		conpty.ConPtyEnv(os.Environ()),
	)
	if err != nil {
		return nil, err
	}
	return &winPTY{cpty: cpty}, nil
}

func (w *winPTY) Read(p []byte) (int, error) {
	return w.cpty.Read(p)
}

func (w *winPTY) Write(p []byte) (int, error) {
	return w.cpty.Write(p)
}

func (w *winPTY) Resize(cols, rows int) error {
	return w.cpty.Resize(cols, rows)
}

func (w *winPTY) Wait() (int, error) {
	code, err := w.cpty.Wait(context.Background())
	return int(code), err
}

func (w *winPTY) Close() error {
	return w.cpty.Close()
}
