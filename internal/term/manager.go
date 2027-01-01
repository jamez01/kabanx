package term

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"kabanx/internal/provider"
)

const (
	defaultRingSize = 512 * 1024 // 512 KB scrollback replay per session
	defaultCols     = 80
	defaultRows     = 24
	readBufSize     = 4096
	flushInterval   = 12 * time.Millisecond
	maxFlushBytes   = 32 * 1024

	RoleAgent = "agent"
	RoleShell = "shell"

	SourceTerminal = "terminal"
	SourceWorker   = "worker"
)

// NormalizeRole maps empty/unknown roles to RoleShell.
func NormalizeRole(role string) string {
	if role == RoleAgent {
		return RoleAgent
	}
	return RoleShell
}

func sessionKey(taskID, role string) string {
	return taskID + "\x00" + NormalizeRole(role)
}

// Snapshot describes the current state of a task's terminal session.
type Snapshot struct {
	TaskID                 string `json:"task_id"`
	Role                   string `json:"role"`
	Label                  string `json:"label"`
	Source                 string `json:"source,omitempty"`
	IsAgent                bool   `json:"is_agent"`
	Running                bool   `json:"running"`
	ExitCode               int    `json:"exit_code"`
	Cwd                    string `json:"cwd"`
	BufferB64              string `json:"buffer_b64"`
	Cols                   int    `json:"cols"`
	Rows                   int    `json:"rows"`
	StartedAt              int64  `json:"started_at,omitempty"`
	LastOutputAt           int64  `json:"last_output_at,omitempty"`
	LastMeaningfulOutputAt int64  `json:"last_meaningful_output_at,omitempty"`
	LastInputAt            int64  `json:"last_input_at,omitempty"`
	OutputBytes            int64  `json:"output_bytes,omitempty"`
	IdleSeconds            int64  `json:"idle_seconds,omitempty"`
}

// SessionInfo is a lightweight status and activity summary for an active session
// without copying the scrollback ring buffer.
type SessionInfo struct {
	TaskID                 string `json:"task_id"`
	Role                   string `json:"role"`
	Label                  string `json:"label"`
	Source                 string `json:"source,omitempty"`
	IsAgent                bool   `json:"is_agent"`
	Running                bool   `json:"running"`
	StartedAt              int64  `json:"started_at,omitempty"`
	LastOutputAt           int64  `json:"last_output_at,omitempty"`
	LastMeaningfulOutputAt int64  `json:"last_meaningful_output_at,omitempty"`
	LastInputAt            int64  `json:"last_input_at,omitempty"`
	OutputBytes            int64  `json:"output_bytes,omitempty"`
	IdleSeconds            int64  `json:"idle_seconds"`
}

// ExitSummary is delivered to the optional OnExit callback when a session ends.
type ExitSummary struct {
	TaskID   string
	Role     string
	IsAgent  bool
	Source   string
	ExitCode int
	Manual   bool
	Output   string
}

// StartEvent is emitted as "term:started".
type StartEvent struct {
	TaskID  string `json:"task_id"`
	Role    string `json:"role"`
	Label   string `json:"label"`
	IsAgent bool   `json:"is_agent"`
}

// OutputEvent is emitted as "term:output".
type OutputEvent struct {
	TaskID  string `json:"task_id"`
	Role    string `json:"role"`
	DataB64 string `json:"data_b64"`
}

// ExitEvent is emitted as "term:exit".
type ExitEvent struct {
	TaskID   string `json:"task_id"`
	Role     string `json:"role"`
	ExitCode int    `json:"exit_code"`
}

type ptyHandle interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	Wait() (int, error)
	Close() error
}

type ringBuffer struct {
	mu   sync.Mutex
	buf  []byte
	cap  int
	head int // next write index
	full bool
}

func newRingBuffer(capacity int) *ringBuffer {
	if capacity <= 0 {
		capacity = defaultRingSize
	}
	return &ringBuffer{
		buf: make([]byte, capacity),
		cap: capacity,
	}
}

func (r *ringBuffer) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(p) >= r.cap {
		copy(r.buf, p[len(p)-r.cap:])
		r.head = 0
		r.full = true
		return
	}

	n := copy(r.buf[r.head:], p)
	if n < len(p) {
		copy(r.buf, p[n:])
		r.head = len(p) - n
		r.full = true
		return
	}
	r.head += n
	if r.head >= r.cap {
		r.head = 0
		r.full = true
	}
}

func (r *ringBuffer) Bytes() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.full {
		out := make([]byte, r.head)
		copy(out, r.buf[:r.head])
		return out
	}
	out := make([]byte, r.cap)
	n := copy(out, r.buf[r.head:])
	copy(out[n:], r.buf[:r.head])
	return out
}

type session struct {
	taskID                 string
	role                   string
	label                  string
	source                 string
	isAgent                bool
	cwd                    string
	pty                    ptyHandle
	ring                   *ringBuffer
	logW                   io.Writer
	mu                     sync.Mutex
	running                bool
	exitCode               int
	cols                   int
	rows                   int
	closed                 bool
	stoppedManually        bool
	startedAt              time.Time
	lastOutputAt           time.Time
	lastMeaningfulOutputAt time.Time
	lastInputAt            time.Time
	outputBytes            int64
	doneCh                 chan struct{}
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func (s *session) idleSecondsLocked(now time.Time) int64 {
	last := s.startedAt
	if s.lastMeaningfulOutputAt.After(last) {
		last = s.lastMeaningfulOutputAt
	}
	if s.lastInputAt.After(last) {
		last = s.lastInputAt
	}
	if last.IsZero() {
		return 0
	}
	d := now.Sub(last)
	if d < 0 {
		return 0
	}
	return int64(d.Seconds())
}

func hasMeaningfulOutput(p []byte) bool {
	if len(p) == 0 {
		return false
	}
	return strings.TrimSpace(provider.StripANSI(string(p))) != ""
}

func (s *session) snapshot(now time.Time) Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Snapshot{
		TaskID:                 s.taskID,
		Role:                   s.role,
		Label:                  s.label,
		Source:                 s.source,
		IsAgent:                s.isAgent,
		Running:                s.running,
		ExitCode:               s.exitCode,
		Cwd:                    s.cwd,
		BufferB64:              base64.StdEncoding.EncodeToString(s.ring.Bytes()),
		Cols:                   s.cols,
		Rows:                   s.rows,
		StartedAt:              unixOrZero(s.startedAt),
		LastOutputAt:           unixOrZero(s.lastOutputAt),
		LastMeaningfulOutputAt: unixOrZero(s.lastMeaningfulOutputAt),
		LastInputAt:            unixOrZero(s.lastInputAt),
		OutputBytes:            s.outputBytes,
		IdleSeconds:            s.idleSecondsLocked(now),
	}
}

func (s *session) info(now time.Time) SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SessionInfo{
		TaskID:                 s.taskID,
		Role:                   s.role,
		Label:                  s.label,
		Source:                 s.source,
		IsAgent:                s.isAgent,
		Running:                s.running,
		StartedAt:              unixOrZero(s.startedAt),
		LastOutputAt:           unixOrZero(s.lastOutputAt),
		LastMeaningfulOutputAt: unixOrZero(s.lastMeaningfulOutputAt),
		LastInputAt:            unixOrZero(s.lastInputAt),
		OutputBytes:            s.outputBytes,
		IdleSeconds:            s.idleSecondsLocked(now),
	}
}

// CommandSpec configures an interactive command run inside a task's PTY.
type CommandSpec struct {
	TaskID  string
	Role    string
	Cwd     string
	Label   string
	Source  string // SourceTerminal (default) or SourceWorker
	IsAgent bool
	Bin     string
	Args    []string
	Cols    int
	Rows    int
	LogW    io.Writer
	Replace bool // If false and a running session exists for (TaskID, Role), attach instead.
}

// Manager owns interactive PTY sessions keyed by (taskID, role), allowing at
// most one agent session and one shell session per task card.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*session
	emit     func(eventName string, payload any)
	onExit   func(ExitSummary)
	now      func() time.Time
	starter  func(cwd string, cols, rows int) (ptyHandle, error)
	cmdStart func(cwd, bin string, args []string, cols, rows int) (ptyHandle, error)
}

// NewManager creates a terminal session manager. emit may be nil in tests.
func NewManager(emit func(eventName string, payload any)) *Manager {
	return &Manager{
		sessions: make(map[string]*session),
		emit:     emit,
		now:      time.Now,
		starter:  startPTY,
		cmdStart: startPTYCommand,
	}
}

// SetOnExit registers a callback invoked after a session exits (naturally or manually).
func (m *Manager) SetOnExit(fn func(ExitSummary)) {
	m.mu.Lock()
	m.onExit = fn
	m.mu.Unlock()
}

// SetClock overrides the clock used for activity timestamps and idle calculations.
func (m *Manager) SetClock(fn func() time.Time) {
	m.mu.Lock()
	if fn == nil {
		m.now = time.Now
	} else {
		m.now = fn
	}
	m.mu.Unlock()
}

func (m *Manager) currentTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func clampSize(cols, rows int) (int, int) {
	if cols <= 0 {
		cols = defaultCols
	}
	if rows <= 0 {
		rows = defaultRows
	}
	if cols > 500 {
		cols = 500
	}
	if rows > 200 {
		rows = 200
	}
	return cols, rows
}

func (m *Manager) emitEvent(name string, payload any) {
	if m.emit != nil {
		m.emit(name, payload)
	}
}

// GetRunning returns the snapshot of an already-running session for (taskID, role),
// resizing it to cols/rows if needed.
func (m *Manager) GetRunning(taskID, role string, cols, rows int) (Snapshot, bool) {
	role = NormalizeRole(role)
	cols, rows = clampSize(cols, rows)
	key := sessionKey(taskID, role)

	m.mu.Lock()
	existing, ok := m.sessions[key]
	m.mu.Unlock()
	if !ok {
		return Snapshot{}, false
	}
	existing.mu.Lock()
	running := existing.running
	changed := existing.cols != cols || existing.rows != rows
	if running && changed {
		existing.cols = cols
		existing.rows = rows
	}
	existing.mu.Unlock()
	if !running {
		return Snapshot{}, false
	}
	if changed {
		_ = existing.pty.Resize(cols, rows)
	}
	return existing.snapshot(m.currentTime()), true
}

// Start returns an existing running shell session for taskID (replaying its ring buffer),
// or starts a new PTY shell in cwd.
func (m *Manager) Start(taskID, cwd string, cols, rows int) (Snapshot, error) {
	cols, rows = clampSize(cols, rows)
	if snap, ok := m.GetRunning(taskID, RoleShell, cols, rows); ok {
		return snap, nil
	}

	if cwd == "" {
		return Snapshot{}, fmt.Errorf("terminal working directory is empty")
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return Snapshot{}, fmt.Errorf("terminal directory not found: %s", cwd)
	}

	h, err := m.starter(cwd, cols, rows)
	if err != nil {
		return Snapshot{}, fmt.Errorf("start terminal: %w", err)
	}

	now := m.currentTime()
	s := &session{
		taskID:    taskID,
		role:      RoleShell,
		label:     "Shell",
		source:    SourceTerminal,
		isAgent:   false,
		cwd:       cwd,
		pty:       h,
		ring:      newRingBuffer(defaultRingSize),
		running:   true,
		cols:      cols,
		rows:      rows,
		startedAt: now,
		doneCh:    make(chan struct{}),
	}

	m.mu.Lock()
	m.sessions[sessionKey(taskID, RoleShell)] = s
	m.mu.Unlock()

	m.emitEvent("term:started", StartEvent{
		TaskID:  s.taskID,
		Role:    s.role,
		Label:   s.label,
		IsAgent: s.isAgent,
	})
	go m.pumpSession(s)

	return s.snapshot(now), nil
}

// Restart stops any existing shell session for taskID and starts a fresh shell in cwd.
func (m *Manager) Restart(taskID, cwd string, cols, rows int) (Snapshot, error) {
	_ = m.Stop(taskID, RoleShell)
	return m.Start(taskID, cwd, cols, rows)
}

// StartCommand launches a command (e.g. an interactive AI CLI) in a PTY for (spec.TaskID, spec.Role).
// If spec.Replace is false and a running session already exists for that slot, it attaches and replays instead.
func (m *Manager) StartCommand(spec CommandSpec) (Snapshot, error) {
	role := spec.Role
	if role == "" {
		if spec.IsAgent {
			role = RoleAgent
		} else {
			role = RoleShell
		}
	}
	role = NormalizeRole(role)
	cols, rows := clampSize(spec.Cols, spec.Rows)

	if !spec.Replace {
		if snap, ok := m.GetRunning(spec.TaskID, role, cols, rows); ok {
			return snap, nil
		}
	}

	if spec.Cwd == "" {
		return Snapshot{}, fmt.Errorf("terminal working directory is empty")
	}
	if info, err := os.Stat(spec.Cwd); err != nil || !info.IsDir() {
		return Snapshot{}, fmt.Errorf("terminal directory not found: %s", spec.Cwd)
	}
	if spec.Bin == "" {
		return Snapshot{}, fmt.Errorf("terminal command binary is empty")
	}

	if spec.Replace {
		_ = m.Stop(spec.TaskID, role)
	}

	h, err := m.cmdStart(spec.Cwd, spec.Bin, spec.Args, cols, rows)
	if err != nil {
		return Snapshot{}, fmt.Errorf("start terminal command: %w", err)
	}

	label := spec.Label
	if label == "" {
		if spec.IsAgent {
			label = "Agent"
		} else {
			label = "Shell"
		}
	}
	source := spec.Source
	if source == "" {
		source = SourceTerminal
	}
	now := m.currentTime()
	s := &session{
		taskID:    spec.TaskID,
		role:      role,
		label:     label,
		source:    source,
		isAgent:   spec.IsAgent,
		cwd:       spec.Cwd,
		pty:       h,
		ring:      newRingBuffer(defaultRingSize),
		logW:      spec.LogW,
		running:   true,
		cols:      cols,
		rows:      rows,
		startedAt: now,
		doneCh:    make(chan struct{}),
	}

	m.mu.Lock()
	m.sessions[sessionKey(spec.TaskID, role)] = s
	m.mu.Unlock()

	m.emitEvent("term:started", StartEvent{
		TaskID:  s.taskID,
		Role:    s.role,
		Label:   s.label,
		IsAgent: s.isAgent,
	})
	go m.pumpSession(s)

	return s.snapshot(now), nil
}

// WaitSession blocks until (taskID, role)'s session exits and returns its exit code.
func (m *Manager) WaitSession(taskID, role string) (int, bool) {
	key := sessionKey(taskID, role)
	m.mu.Lock()
	s, ok := m.sessions[key]
	m.mu.Unlock()
	if !ok {
		return -1, false
	}
	<-s.doneCh
	s.mu.Lock()
	code := s.exitCode
	s.mu.Unlock()
	return code, true
}

func (m *Manager) pumpSession(s *session) {
	defer close(s.doneCh)

	chunkCh := make(chan []byte, 32)
	readDone := make(chan struct{})

	go func() {
		defer close(readDone)
		buf := make([]byte, readBufSize)
		for {
			n, err := s.pty.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				ts := m.currentTime()
				meaningful := hasMeaningfulOutput(cp)
				s.mu.Lock()
				s.lastOutputAt = ts
				s.outputBytes += int64(n)
				if meaningful {
					s.lastMeaningfulOutputAt = ts
				}
				s.mu.Unlock()
				s.ring.Write(cp)
				if s.logW != nil {
					_, _ = s.logW.Write(cp)
				}
				chunkCh <- cp
			}
			if err != nil {
				return
			}
		}
	}()

	var pending []byte
	flush := func() {
		if len(pending) == 0 {
			return
		}
		m.emitEvent("term:output", OutputEvent{
			TaskID:  s.taskID,
			Role:    s.role,
			DataB64: base64.StdEncoding.EncodeToString(pending),
		})
		pending = pending[:0]
	}

	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

loop:
	for {
		select {
		case chunk := <-chunkCh:
			pending = append(pending, chunk...)
			if len(pending) >= maxFlushBytes {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-readDone:
			for {
				select {
				case chunk := <-chunkCh:
					pending = append(pending, chunk...)
				default:
					flush()
					break loop
				}
			}
		}
	}

	exitCode, _ := s.pty.Wait()
	s.mu.Lock()
	s.running = false
	s.exitCode = exitCode
	alreadyClosed := s.closed
	manual := s.stoppedManually
	s.closed = true
	s.mu.Unlock()
	if !alreadyClosed {
		_ = s.pty.Close()
	}

	m.emitEvent("term:exit", ExitEvent{
		TaskID:   s.taskID,
		Role:     s.role,
		ExitCode: exitCode,
	})

	// Evict naturally exited sessions so their ring buffers don't leak memory.
	key := sessionKey(s.taskID, s.role)
	m.mu.Lock()
	if m.sessions[key] == s {
		delete(m.sessions, key)
	}
	onExit := m.onExit
	m.mu.Unlock()

	if onExit != nil {
		onExit(ExitSummary{
			TaskID:   s.taskID,
			Role:     s.role,
			IsAgent:  s.isAgent,
			Source:   s.source,
			ExitCode: exitCode,
			Manual:   manual,
			Output:   string(s.ring.Bytes()),
		})
	}
}

// Write sends input data to the task's running PTY for the given role.
func (m *Manager) Write(taskID, role, data string) error {
	key := sessionKey(taskID, role)
	m.mu.Lock()
	s, ok := m.sessions[key]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("no %s terminal session for task %s", NormalizeRole(role), taskID)
	}
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if !running {
		return fmt.Errorf("%s terminal session for task %s is not running", NormalizeRole(role), taskID)
	}
	_, err := s.pty.Write([]byte(data))
	if err == nil {
		s.mu.Lock()
		s.lastInputAt = m.currentTime()
		s.mu.Unlock()
	}
	return err
}

// Resize updates the dimensions of the task's running PTY for the given role.
func (m *Manager) Resize(taskID, role string, cols, rows int) error {
	cols, rows = clampSize(cols, rows)
	key := sessionKey(taskID, role)
	m.mu.Lock()
	s, ok := m.sessions[key]
	m.mu.Unlock()
	if !ok {
		return nil
	}
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	s.cols = cols
	s.rows = rows
	s.mu.Unlock()
	return s.pty.Resize(cols, rows)
}

// Stop terminates the (taskID, role) terminal session if running.
func (m *Manager) Stop(taskID, role string) error {
	key := sessionKey(taskID, role)
	m.mu.Lock()
	s, ok := m.sessions[key]
	if ok {
		delete(m.sessions, key)
	}
	m.mu.Unlock()
	if !ok {
		return nil
	}

	s.mu.Lock()
	alreadyClosed := s.closed
	s.closed = true
	s.stoppedManually = true
	s.running = false
	s.mu.Unlock()

	var err error
	if !alreadyClosed {
		err = s.pty.Close()
	}
	select {
	case <-s.doneCh:
	case <-time.After(1 * time.Second):
	}
	return err
}

// ListActive returns sorted unique task IDs with at least one running session.
func (m *Manager) ListActive() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := make(map[string]bool)
	for _, s := range m.sessions {
		s.mu.Lock()
		running := s.running
		s.mu.Unlock()
		if running {
			seen[s.taskID] = true
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// HasRunningAgent reports whether taskID currently has a running agent terminal session.
func (m *Manager) HasRunningAgent(taskID string) bool {
	key := sessionKey(taskID, RoleAgent)
	m.mu.Lock()
	s, ok := m.sessions[key]
	m.mu.Unlock()
	if !ok {
		return false
	}
	s.mu.Lock()
	running := s.running && s.isAgent
	s.mu.Unlock()
	return running
}

// ListSessionInfos returns lightweight activity summaries for all running sessions.
func (m *Manager) ListSessionInfos() []SessionInfo {
	now := m.currentTime()
	m.mu.Lock()
	sessions := make([]*session, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()

	var out []SessionInfo
	for _, s := range sessions {
		info := s.info(now)
		if info.Running {
			out = append(out, info)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TaskID != out[j].TaskID {
			return out[i].TaskID < out[j].TaskID
		}
		return out[i].Role < out[j].Role
	})
	return out
}

// ActiveRoles returns sorted running terminal role names for taskID.
func (m *Manager) ActiveRoles(taskID string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var roles []string
	for _, s := range m.sessions {
		if s.taskID != taskID {
			continue
		}
		s.mu.Lock()
		running := s.running
		s.mu.Unlock()
		if running {
			roles = append(roles, s.role)
		}
	}
	sort.Strings(roles)
	return roles
}

// StopTask terminates all terminal sessions (agent, shell, etc.) for taskID.
func (m *Manager) StopTask(taskID string) {
	m.mu.Lock()
	var roles []string
	for _, s := range m.sessions {
		if s.taskID == taskID {
			roles = append(roles, s.role)
		}
	}
	m.mu.Unlock()

	for _, role := range roles {
		_ = m.Stop(taskID, role)
	}
}

// CloseAll terminates every active terminal session cleanly.
func (m *Manager) CloseAll() {
	type target struct {
		taskID string
		role   string
	}
	m.mu.Lock()
	targets := make([]target, 0, len(m.sessions))
	for _, s := range m.sessions {
		targets = append(targets, target{taskID: s.taskID, role: s.role})
	}
	m.mu.Unlock()

	for _, t := range targets {
		_ = m.Stop(t.taskID, t.role)
	}
}
