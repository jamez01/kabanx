package term

import (
	"encoding/base64"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRingBufferWrapAround(t *testing.T) {
	rb := newRingBuffer(8)
	rb.Write([]byte("12345"))
	if got := string(rb.Bytes()); got != "12345" {
		t.Fatalf("got %q, want %q", got, "12345")
	}
	rb.Write([]byte("6789"))
	if got := string(rb.Bytes()); got != "23456789" {
		t.Fatalf("got %q, want %q", got, "23456789")
	}
	rb.Write([]byte("abcdefghij"))
	if got := string(rb.Bytes()); got != "cdefghij" {
		t.Fatalf("got %q, want %q", got, "cdefghij")
	}
}

type fakePTY struct {
	mu      sync.Mutex
	in      chan []byte
	out     chan []byte
	closed  bool
	cols    int
	rows    int
	exitCh  chan struct{}
	exitErr error
}

func newFakePTY(cols, rows int) *fakePTY {
	return &fakePTY{
		in:     make(chan []byte, 16),
		out:    make(chan []byte, 16),
		cols:   cols,
		rows:   rows,
		exitCh: make(chan struct{}),
	}
}

func (f *fakePTY) Read(p []byte) (int, error) {
	data, ok := <-f.out
	if !ok {
		return 0, io.EOF
	}
	return copy(p, data), nil
}

func (f *fakePTY) Write(p []byte) (int, error) {
	cp := make([]byte, len(p))
	copy(cp, p)
	f.in <- cp
	return len(p), nil
}

func (f *fakePTY) Resize(cols, rows int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cols = cols
	f.rows = rows
	return nil
}

func (f *fakePTY) Wait() (int, error) {
	<-f.exitCh
	return 0, f.exitErr
}

func (f *fakePTY) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.out)
		close(f.exitCh)
	}
	return nil
}

func TestManagerSeparateAgentAndShellPerCard(t *testing.T) {
	var mu sync.Mutex
	var outputs []string

	m := NewManager(func(name string, payload any) {
		mu.Lock()
		defer mu.Unlock()
		if name == "term:output" {
			ev := payload.(OutputEvent)
			raw, _ := base64.StdEncoding.DecodeString(ev.DataB64)
			outputs = append(outputs, ev.Role+":"+string(raw))
		}
	})

	var shellPTYs, agentPTYs []*fakePTY
	m.starter = func(cwd string, cols, rows int) (ptyHandle, error) {
		fp := newFakePTY(cols, rows)
		shellPTYs = append(shellPTYs, fp)
		return fp, nil
	}
	m.cmdStart = func(cwd, bin string, args []string, cols, rows int) (ptyHandle, error) {
		fp := newFakePTY(cols, rows)
		agentPTYs = append(agentPTYs, fp)
		return fp, nil
	}

	dir := t.TempDir()

	// Start agent session
	a1, err := m.StartCommand(CommandSpec{
		TaskID:  "t_1",
		Role:    RoleAgent,
		Cwd:     dir,
		Label:   "Claude Code",
		IsAgent: true,
		Bin:     "claude",
		Cols:    100,
		Rows:    30,
	})
	if err != nil {
		t.Fatalf("StartCommand agent failed: %v", err)
	}
	if !a1.Running || a1.Role != RoleAgent {
		t.Fatalf("unexpected agent snap: %+v", a1)
	}
	agentPTYs[0].out <- []byte("agent-hi\r\n")

	// Start shell session on the SAME card — must NOT kill agent!
	s1, err := m.Start("t_1", dir, 100, 30)
	if err != nil {
		t.Fatalf("Start shell failed: %v", err)
	}
	if !s1.Running || s1.Role != RoleShell {
		t.Fatalf("unexpected shell snap: %+v", s1)
	}
	shellPTYs[0].out <- []byte("shell-hi\r\n")
	time.Sleep(40 * time.Millisecond)

	// Re-calling StartCommand with Replace=false must attach & replay, NOT spawn a second agent.
	a2, err := m.StartCommand(CommandSpec{
		TaskID:  "t_1",
		Role:    RoleAgent,
		Cwd:     dir,
		Label:   "Claude Code",
		IsAgent: true,
		Bin:     "claude",
		Cols:    120,
		Rows:    40,
		Replace: false,
	})
	if err != nil {
		t.Fatalf("re-attach agent failed: %v", err)
	}
	if len(agentPTYs) != 1 || len(shellPTYs) != 1 {
		t.Fatalf("expected 1 agent & 1 shell PTY, got %d & %d", len(agentPTYs), len(shellPTYs))
	}
	aReplay, _ := base64.StdEncoding.DecodeString(a2.BufferB64)
	if !strings.Contains(string(aReplay), "agent-hi") {
		t.Fatalf("agent replay missing output: %q", string(aReplay))
	}

	// Re-calling Start shell attaches & replays shell buffer.
	s2, err := m.Start("t_1", dir, 120, 40)
	if err != nil {
		t.Fatalf("re-attach shell failed: %v", err)
	}
	sReplay, _ := base64.StdEncoding.DecodeString(s2.BufferB64)
	if !strings.Contains(string(sReplay), "shell-hi") {
		t.Fatalf("shell replay missing output: %q", string(sReplay))
	}

	// Writes go to the respective PTYs.
	if err := m.Write("t_1", RoleAgent, "a-in"); err != nil {
		t.Fatalf("Write agent failed: %v", err)
	}
	if got := string(<-agentPTYs[0].in); got != "a-in" {
		t.Fatalf("agent got %q, want %q", got, "a-in")
	}
	if err := m.Write("t_1", RoleShell, "s-in"); err != nil {
		t.Fatalf("Write shell failed: %v", err)
	}
	if got := string(<-shellPTYs[0].in); got != "s-in" {
		t.Fatalf("shell got %q, want %q", got, "s-in")
	}

	// ListActive deduplicates task IDs.
	if active := m.ListActive(); len(active) != 1 || active[0] != "t_1" {
		t.Fatalf("unexpected active list: %v", active)
	}

	// Stopping shell leaves agent running.
	_ = m.Stop("t_1", RoleShell)
	if _, ok := m.GetRunning("t_1", RoleAgent, 120, 40); !ok {
		t.Fatalf("expected agent to remain running after stopping shell")
	}

	// StopTask terminates all remaining sessions for t_1 only.
	if _, err := m.Start("t_1", "/tmp", 80, 24); err != nil {
		t.Fatalf("Start shell t_1 failed: %v", err)
	}
	if _, err := m.Start("t_2", "/tmp", 80, 24); err != nil {
		t.Fatalf("Start shell t_2 failed: %v", err)
	}
	m.StopTask("t_1")
	if active := m.ListActive(); len(active) != 1 || active[0] != "t_2" {
		t.Fatalf("expected only t_2 active after StopTask(t_1), got %v", active)
	}

	m.CloseAll()
	if active := m.ListActive(); len(active) != 0 {
		t.Fatalf("expected empty active list after CloseAll, got %v", active)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(outputs) == 0 {
		t.Fatalf("expected term:output events")
	}
}

func TestManagerEvictsExitedSessions(t *testing.T) {
	exitCh := make(chan struct{})
	m := NewManager(nil)
	m.starter = func(cwd string, cols, rows int) (ptyHandle, error) {
		p := newFakePTY(cols, rows)
		go func() {
			<-exitCh
			_ = p.Close()
		}()
		return p, nil
	}
	if _, err := m.Start("t_evict", "/tmp", 80, 24); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	close(exitCh)
	if code, ok := m.WaitSession("t_evict", RoleShell); !ok || code != 0 {
		t.Fatalf("WaitSession = (%d, %v), want (0, true)", code, ok)
	}
	// Wait briefly for post-exit map deletion.
	for i := 0; i < 50; i++ {
		m.mu.Lock()
		n := len(m.sessions)
		m.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.mu.Lock()
	n := len(m.sessions)
	m.mu.Unlock()
	t.Fatalf("expected exited session to be evicted, got %d remaining", n)
}
