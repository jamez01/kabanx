//go:build linux || darwin

package term

import (
	"os"
	"os/exec"
	"sync"
	"syscall"

	"github.com/creack/pty"
)

type unixPTY struct {
	cmd      *exec.Cmd
	ptmx     *os.File
	waitOnce sync.Once
	exitCode int
	waitErr  error
	done     chan struct{}
}

func defaultShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		if _, err := os.Stat(sh); err == nil {
			return sh
		}
	}
	for _, candidate := range []string{"/bin/bash", "/bin/zsh", "/bin/sh"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return "/bin/sh"
}

func startPTY(cwd string, cols, rows int) (ptyHandle, error) {
	return startPTYCommand(cwd, defaultShell(), nil, cols, rows)
}

func startPTYCommand(cwd, bin string, args []string, cols, rows int) (ptyHandle, error) {
	cmd := exec.Command(bin, args...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(),
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
	)

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{
		Rows: uint16(rows),
		Cols: uint16(cols),
	})
	if err != nil {
		return nil, err
	}

	u := &unixPTY{
		cmd:  cmd,
		ptmx: ptmx,
		done: make(chan struct{}),
	}
	return u, nil
}

func (u *unixPTY) Read(p []byte) (int, error) {
	return u.ptmx.Read(p)
}

func (u *unixPTY) Write(p []byte) (int, error) {
	return u.ptmx.Write(p)
}

func (u *unixPTY) Resize(cols, rows int) error {
	return pty.Setsize(u.ptmx, &pty.Winsize{
		Rows: uint16(rows),
		Cols: uint16(cols),
	})
}

func (u *unixPTY) Wait() (int, error) {
	u.waitOnce.Do(func() {
		err := u.cmd.Wait()
		u.waitErr = err
		if u.cmd.ProcessState != nil {
			u.exitCode = u.cmd.ProcessState.ExitCode()
		} else if err != nil {
			u.exitCode = -1
		}
		close(u.done)
	})
	return u.exitCode, u.waitErr
}

func (u *unixPTY) Close() error {
	if u.cmd.Process != nil {
		// Kill the entire process group started as session leader by creack/pty.
		_ = syscall.Kill(-u.cmd.Process.Pid, syscall.SIGHUP)
		_ = syscall.Kill(-u.cmd.Process.Pid, syscall.SIGKILL)
	}
	return u.ptmx.Close()
}
