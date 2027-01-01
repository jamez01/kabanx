package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"kabanx/internal/gitutil"
	"kabanx/internal/notify"
	"kabanx/internal/paths"
	"kabanx/internal/provider"
	"kabanx/internal/store"
	"kabanx/internal/term"
)

type StatusSnapshot struct {
	Paused        bool     `json:"paused"`
	MaxWorkers    int      `json:"max_workers"`
	ActiveWorkers int      `json:"active_workers"`
	RunningTasks  []string `json:"running_tasks"`
	LastTickAt    int64    `json:"last_tick_at"`
	LastMessage   string   `json:"last_message"`
	ClaudePath    string   `json:"claude_path"`
	ClaudeFound   bool     `json:"claude_found"`
}

type Engine struct {
	store      *store.Store
	term       *term.Manager
	dbPath     string
	logsDir    string
	tickEvery  time.Duration
	onChange   func(eventName string)
	mu         sync.Mutex
	paused     bool
	maxWorkers int
	running       map[string]bool               // taskID -> true (actively running tasks only)
	runGen        map[string]uint64             // taskID -> dispatch generation
	nextRunGen    uint64                        // monotonic counter for runGen
	workerCancels map[string]context.CancelFunc // taskID -> cancel func
	lastTickAt    int64
	lastMsg    string
	claudePath string
	wakeCh      chan struct{}
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	discMu       sync.Mutex
	discStatus   DiscoveryStatus
	discCancel   context.CancelFunc
	discLogPath  string
	syncCooldown map[string]time.Time
	syncWakeCh   chan struct{}
}

func New(s *store.Store, dbPath string, maxWorkers int, onChange func(eventName string)) *Engine {
	if maxWorkers <= 0 {
		maxWorkers = 3
	}
	logsDir := paths.LogsDir()
	_ = os.MkdirAll(logsDir, 0o755)
	claudePath, _ := paths.FindClaudeCLI()

	return &Engine{
		store:      s,
		dbPath:     dbPath,
		logsDir:    logsDir,
		tickEvery:  10 * time.Second,
		onChange:   onChange,
		paused:     false,
		maxWorkers: maxWorkers,
		running:       make(map[string]bool),
		runGen:        make(map[string]uint64),
		workerCancels: make(map[string]context.CancelFunc),
		claudePath:    claudePath,
		wakeCh:        make(chan struct{}, 1),
		syncCooldown:  make(map[string]time.Time),
		syncWakeCh:    make(chan struct{}, 1),
	}
}

func (e *Engine) Start(ctx context.Context) {
	// Recover any tasks left in 'running' status from a prior crash/restart.
	if recovered, err := e.store.RecoverOrphanedRunning(); err != nil {
		log.Printf("engine: orphan recovery failed: %v", err)
	} else if len(recovered) > 0 {
		log.Printf("engine: recovered %d orphaned running task(s): %v", len(recovered), recovered)
		e.setLastMessage(fmt.Sprintf("Recovered %d orphaned running task(s)", len(recovered)))
	}

	ctx, cancel := context.WithCancel(ctx)
	e.mu.Lock()
	e.cancel = cancel
	e.mu.Unlock()

	e.wg.Add(1)
	go e.loop(ctx)
}

// IdleTerminalTimeout is how long an idle terminal session may remain open
// when its task is in done, failed, or ignored status before being closed.
const IdleTerminalTimeout = 60 * time.Minute

// IsTerminalStatus reports whether status is a terminal column (done, failed, or ignored).
func IsTerminalStatus(status string) bool {
	switch status {
	case store.StatusDone, store.StatusFailed, store.StatusIgnored:
		return true
	default:
		return false
	}
}

// SetTermManager attaches a PTY session manager so workers run interactively
// inside each task card's Terminal tab.
func (e *Engine) SetTermManager(tm *term.Manager) {
	e.mu.Lock()
	e.term = tm
	e.mu.Unlock()
	if tm != nil {
		tm.SetOnExit(e.handleTerminalExit)
	}
}

// CancelTaskWorker cancels an actively running worker process for taskID.
// Returns true if a running worker was found and cancelled.
func (e *Engine) CancelTaskWorker(taskID string) bool {
	e.mu.Lock()
	cancel, ok := e.workerCancels[taskID]
	e.mu.Unlock()
	if !ok || cancel == nil {
		return false
	}
	cancel()
	e.setLastMessage(fmt.Sprintf("Stopping worker for %s...", taskID))
	e.emit("engine:status")
	return true
}

// StopTaskSessions cancels any active worker for taskID and terminates all of
// its embedded terminal sessions (agent and shell).
func (e *Engine) StopTaskSessions(taskID string) {
	e.CancelTaskWorker(taskID)
	e.mu.Lock()
	tm := e.term
	e.mu.Unlock()
	if tm != nil {
		tm.StopTask(taskID)
	}
}

// releaseInactiveRunners frees runner slots for tasks that have already left
// 'running' status (e.g. moved to review, blocked, waiting, ready, or done)
// without closing their interactive terminal sessions.
func (e *Engine) releaseInactiveRunners() {
	type runnerEntry struct {
		id  string
		gen uint64
	}
	e.mu.Lock()
	entries := make([]runnerEntry, 0, len(e.running))
	for id := range e.running {
		entries = append(entries, runnerEntry{id: id, gen: e.runGen[id]})
	}
	e.mu.Unlock()

	released := false
	for _, ent := range entries {
		if t, err := e.store.GetTask(ent.id); err == nil && t.Status != store.StatusRunning {
			e.mu.Lock()
			if e.running[ent.id] && e.runGen[ent.id] == ent.gen {
				delete(e.running, ent.id)
				released = true
			}
			e.mu.Unlock()
		}
	}
	if released {
		e.emit("engine:status")
	}
}

// reapDoneSessions frees runner slots for any task that is no longer running.
// Terminals for done, failed, or ignored tasks stay open until they hit
// IdleTerminalTimeout in reapIdleTerminals rather than closing immediately.
func (e *Engine) reapDoneSessions() {
	e.releaseInactiveRunners()
}

// reapIdleTerminals closes terminal sessions that have been idle for at least
// IdleTerminalTimeout, but only when their task is in done, failed, or ignored status.
func (e *Engine) reapIdleTerminals() int {
	e.mu.Lock()
	tm := e.term
	e.mu.Unlock()
	if tm == nil {
		return 0
	}
	thresholdSec := int64(IdleTerminalTimeout.Seconds())
	closed := 0
	for _, info := range tm.ListSessionInfos() {
		if !info.Running || info.IdleSeconds < thresholdSec {
			continue
		}
		t, err := e.store.GetTask(info.TaskID)
		if err != nil || t == nil || !IsTerminalStatus(t.Status) {
			continue
		}
		if err := tm.Stop(info.TaskID, info.Role); err == nil {
			closed++
			e.setLastMessage(fmt.Sprintf("Closed idle %s terminal for %s (%s)", info.Role, info.TaskID, t.Status))
			e.emit("engine:status")
		}
	}
	return closed
}

// handleTerminalExit evaluates the card status when an interactive agent terminal
// exits while its task is still marked running.
func (e *Engine) handleTerminalExit(summary term.ExitSummary) {
	if !summary.IsAgent || summary.Source != term.SourceTerminal {
		return
	}
	task, err := e.store.GetTask(summary.TaskID)
	if err != nil || task == nil || task.Status != store.StatusRunning {
		return
	}

	proj, _ := e.store.GetProject(task.ProjectSlug)
	projSlug := task.ProjectSlug
	if proj != nil {
		projSlug = proj.Slug
	}

	// 1. Check for permission denials on natural exit.
	if !summary.Manual {
		if denials := provider.ExtractPermissionDenials("", summary.Output, ""); len(denials) > 0 {
			reason, patterns := formatPermissionRequest(denials)
			if _, bErr := e.store.BlockForPermissions(task.ID, reason, patterns, "worker"); bErr == nil {
				notify.Send("kabanx: Permission Requested", fmt.Sprintf("[%s] %s — %s", projSlug, task.Title, reason))
				e.emit("board:updated")
				return
			}
		}
	}

	// 2. Manual close while running: move to blocked so the engine won't auto-requeue/dispatch unexpectedly.
	if summary.Manual {
		reason := "Interactive agent terminal was closed while task was running. Review progress or reply to resume."
		if _, bErr := e.store.BlockTask(task.ID, reason, "system"); bErr == nil {
			e.emit("board:updated")
		}
		return
	}

	// 3. Non-zero exit code: move to blocked so user can inspect the error.
	if summary.ExitCode != 0 {
		reason := fmt.Sprintf("Interactive agent terminal exited with code %d while task was running.", summary.ExitCode)
		if _, bErr := e.store.BlockTask(task.ID, reason, "system"); bErr == nil {
			notify.Send("kabanx: Task Blocked", fmt.Sprintf("[%s] %s — %s", projSlug, task.Title, reason))
			e.emit("board:updated")
		}
		return
	}

	// 4. Clean exit (code 0) without updating status: inspect worktree for progress.
	wtPath := ""
	if task.WorktreePath != nil && strings.TrimSpace(*task.WorktreePath) != "" {
		wtPath = strings.TrimSpace(*task.WorktreePath)
	}
	baseBranch := "main"
	if proj != nil && strings.TrimSpace(proj.BaseBranch) != "" {
		baseBranch = proj.BaseBranch
	}
	hasChanges := false
	ahead := 0
	if wtPath != "" {
		if dirty, _, dErr := gitutil.HasUncommittedChanges(wtPath); dErr == nil && dirty {
			hasChanges = true
		}
		ahead = gitutil.CountAheadCommits(wtPath, baseBranch)
	}
	if hasChanges || ahead > 0 {
		reviewStatus := store.StatusReview
		msg := "Interactive agent exited cleanly with changes in the worktree; moved to review."
		if _, _, uErr := e.store.UpdateTask(task.ID, store.UpdateTaskInput{
			Status:  &reviewStatus,
			Summary: &msg,
		}); uErr == nil {
			notify.Send("kabanx: Ready for Review", fmt.Sprintf("[%s] %s is ready for review", projSlug, task.Title))
			e.emit("board:updated")
		}
		return
	}

	reason := "Interactive agent exited cleanly without updating task status or modifying the worktree."
	if _, bErr := e.store.BlockTask(task.ID, reason, "system"); bErr == nil {
		notify.Send("kabanx: Task Blocked", fmt.Sprintf("[%s] %s — %s", projSlug, task.Title, reason))
		e.emit("board:updated")
	}
}

func (e *Engine) Stop() {
	e.mu.Lock()
	cancel := e.cancel
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	e.wg.Wait()
}

func (e *Engine) SetPaused(paused bool) {
	e.mu.Lock()
	e.paused = paused
	if paused {
		e.lastMsg = "Manager paused"
	} else {
		e.lastMsg = "Manager resumed"
	}
	e.mu.Unlock()
	e.emit("engine:status")
	if !paused {
		e.TriggerTick()
	}
}

func (e *Engine) SetMaxWorkers(n int) {
	if n < 1 {
		n = 1
	}
	if n > 16 {
		n = 16
	}
	e.mu.Lock()
	e.maxWorkers = n
	e.lastMsg = fmt.Sprintf("Max workers set to %d", n)
	e.mu.Unlock()
	e.emit("engine:status")
	e.TriggerTick()
}

func (e *Engine) TriggerTick() {
	select {
	case e.wakeCh <- struct{}{}:
	default:
	}
}

func (e *Engine) Status() StatusSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	runningList := make([]string, 0, len(e.running))
	for id := range e.running {
		runningList = append(runningList, id)
	}
	sort.Strings(runningList)
	return StatusSnapshot{
		Paused:        e.paused,
		MaxWorkers:    e.maxWorkers,
		ActiveWorkers: len(e.running),
		RunningTasks:  runningList,
		LastTickAt:    e.lastTickAt,
		LastMessage:   e.lastMsg,
		ClaudePath:    e.claudePath,
		ClaudeFound:   e.claudePath != "",
	}
}

func (e *Engine) emit(eventName string) {
	if e.onChange != nil {
		e.onChange(eventName)
	}
}

func (e *Engine) loop(ctx context.Context) {
	defer e.wg.Done()
	ticker := time.NewTicker(e.tickEvery)
	defer ticker.Stop()

	watchTicker := time.NewTicker(2 * time.Second)
	defer watchTicker.Stop()
	lastDataVer, _ := e.store.DataVersion()

	schedTicker := time.NewTicker(60 * time.Second)
	defer schedTicker.Stop()

	ghPollTicker := time.NewTicker(3 * time.Minute)
	defer ghPollTicker.Stop()

	// Run initial tick promptly
	e.tick(ctx)
	// Also check for any missed/overdue sync schedules immediately on startup.
	e.checkScheduledDiscovery(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-watchTicker.C:
			if v, err := e.store.DataVersion(); err == nil && v != lastDataVer {
				lastDataVer = v
				e.reapDoneSessions()
				e.emit("board:updated")
				e.tick(ctx)
			}
		case <-schedTicker.C:
			e.reapIdleTerminals()
			e.checkScheduledDiscovery(ctx)
		case <-e.syncWakeCh:
			e.checkScheduledDiscovery(ctx)
		case <-ghPollTicker.C:
			e.mu.Lock()
			paused := e.paused
			e.mu.Unlock()
			if !paused {
				if syncState, sErr := e.store.GetGitHubSyncState(); sErr == nil && syncState.PollIntervalSec > 0 {
					if time.Now().Unix()-syncState.LastCheckedAt < int64(syncState.PollIntervalSec) {
						continue
					}
				}
				go func() {
					_, _, _ = e.PollGitHubOnce(ctx)
				}()
			}
		case <-ticker.C:
			e.tick(ctx)
		case <-e.wakeCh:
			e.tick(ctx)
		}
	}
}

// ScheduledSyncCandidate describes an enabled sync schedule that is due or overdue.
type ScheduledSyncCandidate struct {
	Key       string        // "local", "github", "full", or "custom:<id>"
	Mode      string        // "local", "github", "full", or "custom"
	CustomID  string        // set when Mode == "custom"
	LastRunAt int64         // unix seconds of last successful run (0 if never)
	Interval  time.Duration // configured interval
	OverdueBy time.Duration // how long past its schedule it is
	Ratio     float64       // overdue ranking score (higher = run sooner)
}

const syncFailureBackoff = 5 * time.Minute

// FindDueSyncs returns all enabled sync schedules that are due (or missed their schedule)
// as of nowUnix, ordered so the most overdue run catches up first.
func FindDueSyncs(cfg store.SyncScheduleConfig, nowUnix int64) []ScheduledSyncCandidate {
	var due []ScheduledSyncCandidate
	addIfDue := func(key, mode, customID, schedule string, lastRunAt int64) {
		interval, ok := store.SyncIntervalDuration(schedule)
		if !ok || interval <= 0 {
			return
		}
		intervalSec := int64(interval.Seconds())
		elapsed := nowUnix - lastRunAt
		if lastRunAt > 0 && elapsed < intervalSec {
			return
		}
		var overdue time.Duration
		var ratio float64
		if lastRunAt <= 0 {
			// Never run yet: treat as due with moderate catch-up priority behind severely overdue syncs.
			overdue = interval
			ratio = 1.5
		} else {
			overdue = time.Duration(elapsed-intervalSec) * time.Second
			ratio = float64(elapsed) / float64(intervalSec)
		}
		due = append(due, ScheduledSyncCandidate{
			Key:       key,
			Mode:      mode,
			CustomID:  customID,
			LastRunAt: lastRunAt,
			Interval:  interval,
			OverdueBy: overdue,
			Ratio:     ratio,
		})
	}

	addIfDue("local", "local", "", cfg.LocalSync, cfg.LastLocalRunAt)
	addIfDue("github", "github", "", cfg.QuickGitHubSync, cfg.LastQuickRunAt)
	addIfDue("full", "full", "", cfg.FullGitHubSync, cfg.LastFullRunAt)
	for _, item := range cfg.CustomSyncs {
		if strings.TrimSpace(item.Prompt) == "" {
			continue
		}
		addIfDue("custom:"+item.ID, "custom", item.ID, item.Schedule, item.LastRunAt)
	}

	modeOrder := map[string]int{"local": 0, "github": 1, "full": 2, "custom": 3}
	sort.SliceStable(due, func(i, j int) bool {
		if due[i].Ratio != due[j].Ratio {
			return due[i].Ratio > due[j].Ratio
		}
		if due[i].LastRunAt != due[j].LastRunAt {
			return due[i].LastRunAt < due[j].LastRunAt
		}
		return modeOrder[due[i].Mode] < modeOrder[due[j].Mode]
	})
	return due
}

func (e *Engine) triggerSyncCheck() {
	select {
	case e.syncWakeCh <- struct{}{}:
	default:
	}
}

func (e *Engine) checkScheduledDiscovery(ctx context.Context) {
	if e.GetDiscoveryStatus().Running {
		return
	}
	schedCfg, err := e.store.GetSyncScheduleConfig()
	if err != nil {
		return
	}
	now := time.Now()
	due := FindDueSyncs(schedCfg, now.Unix())
	if len(due) == 0 {
		return
	}

	discCfg, _ := e.store.GetDiscoveryConfig()

	for _, cand := range due {
		e.discMu.Lock()
		cooldownUntil := e.syncCooldown[cand.Key]
		e.discMu.Unlock()
		if !cooldownUntil.IsZero() && now.Before(cooldownUntil) {
			continue
		}

		var startErr error
		switch cand.Mode {
		case "local":
			startErr = e.StartLocalSync(ctx)
		case "github":
			startErr = e.StartQuickGitHubSync(ctx)
		case "full":
			startErr = e.StartDiscovery(ctx, discCfg)
		case "custom":
			startErr = e.StartCustomSync(ctx, cand.CustomID)
		}
		if startErr != nil {
			if strings.Contains(startErr.Error(), "already running") {
				return
			}
			e.discMu.Lock()
			e.syncCooldown[cand.Key] = now.Add(syncFailureBackoff)
			e.discMu.Unlock()
			continue
		}
		return
	}
}

func (e *Engine) tick(ctx context.Context) {
	e.releaseInactiveRunners()
	e.mu.Lock()
	paused := e.paused
	maxWorkers := e.maxWorkers
	activeCount := len(e.running)
	e.lastTickAt = time.Now().Unix()
	e.mu.Unlock()

	if paused {
		return
	}

	projects, err := e.store.ListProjects(true)
	if err != nil {
		log.Printf("engine: list projects: %v", err)
		return
	}
	activeProjects := make(map[string]store.Project, len(projects))
	for _, p := range projects {
		activeProjects[p.Slug] = p
	}

	allTasks, err := e.store.ListTasks("", "")
	if err != nil {
		log.Printf("engine: list tasks: %v", err)
		return
	}

	e.mu.Lock()
	tm := e.term
	e.mu.Unlock()

	var triageTasks, readyTasks, runningTasks, blockedTasks []store.Task
	runningByProject := make(map[string]bool)
	taskProjectByID := make(map[string]string, len(allTasks))
	for _, t := range allTasks {
		taskProjectByID[t.ID] = t.ProjectSlug
		if _, ok := activeProjects[t.ProjectSlug]; !ok {
			continue
		}
		switch t.Status {
		case store.StatusTriage:
			triageTasks = append(triageTasks, t)
		case store.StatusReady:
			readyTasks = append(readyTasks, t)
		case store.StatusRunning:
			runningTasks = append(runningTasks, t)
			runningByProject[t.ProjectSlug] = true
		case store.StatusBlocked:
			blockedTasks = append(blockedTasks, t)
		}
	}
	// Treat any active agent terminal session as occupying its project slot.
	if tm != nil {
		for _, info := range tm.ListSessionInfos() {
			if info.Running && info.IsAgent {
				if slug, ok := taskProjectByID[info.TaskID]; ok {
					runningByProject[slug] = true
				}
			}
		}
	}

	discCfg, _ := e.store.GetDiscoveryConfig()
	autoTriage := discCfg.AutoTriage
	activeTriage := triageTasks
	if !autoTriage {
		activeTriage = nil
	}

	availableSlots := maxWorkers - activeCount
	if len(activeTriage) == 0 && (len(readyTasks) == 0 || availableSlots <= 0) {
		return
	}

	// Re-resolve claude path in case it was installed after app launch.
	e.mu.Lock()
	claudePath := e.claudePath
	if claudePath == "" {
		if p, err := paths.FindClaudeCLI(); err == nil {
			claudePath = p
			e.claudePath = p
		}
	}
	e.mu.Unlock()

	// Stage 1: Manager decision pass when auto-triage is enabled & triage exists OR ready exceeds slots.
	var pickedIDs []string
	var reasoning string
	needManager := (autoTriage && len(activeTriage) > 0) || (len(readyTasks) > availableSlots && availableSlots > 0)
	if needManager {
		pickedIDs, reasoning = e.runManagerPass(ctx, claudePath, projects, activeTriage, readyTasks, runningTasks, blockedTasks, availableSlots)
		// Re-fetch ready tasks in case manager promoted triage cards.
		if refreshed, err := e.store.ListTasks("", store.StatusReady); err == nil {
			readyTasks = make([]store.Task, 0, len(refreshed))
			for _, t := range refreshed {
				if _, ok := activeProjects[t.ProjectSlug]; ok {
					readyTasks = append(readyTasks, t)
				}
			}
		}
	}

	if availableSlots <= 0 || len(readyTasks) == 0 {
		if reasoning != "" {
			e.setLastMessage(reasoning)
		}
		e.emit("board:updated")
		return
	}

	// Determine dispatch order: manager picks first, then deterministic ORDER BY priority ASC, created_at ASC.
	readyByID := make(map[string]store.Task, len(readyTasks))
	for _, t := range readyTasks {
		readyByID[t.ID] = t
	}
	var ordered []store.Task
	seen := make(map[string]bool)
	for _, id := range pickedIDs {
		if t, ok := readyByID[id]; ok && !seen[id] {
			ordered = append(ordered, t)
			seen[id] = true
		}
	}
	// Deterministic fallback / remainder (already sorted by priority ASC, created_at ASC from store.ListTasks)
	for _, t := range readyTasks {
		if !seen[t.ID] {
			ordered = append(ordered, t)
		}
	}

	dispatched := 0
	for _, cand := range ordered {
		if dispatched >= availableSlots {
			break
		}
		// Never auto-dispatch a task that already has a live agent terminal session.
		if tm != nil && tm.HasRunningAgent(cand.ID) {
			continue
		}
		// Enforce at most 1 concurrent writer per project_slug.
		if runningByProject[cand.ProjectSlug] {
			continue
		}
		proj, ok := activeProjects[cand.ProjectSlug]
		if !ok {
			continue
		}
		claimed, err := e.store.ClaimTask(cand.ID)
		if err != nil {
			log.Printf("engine: claim %s: %v", cand.ID, err)
			continue
		}
		if claimed == nil {
			continue
		}

		runningByProject[cand.ProjectSlug] = true
		dispatched++
		note := reasoning
		if note == "" {
			note = fmt.Sprintf("Deterministic dispatch (priority %d, oldest ready in %s)", claimed.Priority, claimed.ProjectSlug)
		}
		_ = e.store.LogEvent(&claimed.ID, "triage_decision", map[string]any{
			"decision": "dispatch",
			"reason":   note,
			"project":  claimed.ProjectSlug,
		})
		e.setLastMessage(fmt.Sprintf("Dispatched %s (%s)", claimed.ID, claimed.ProjectSlug))
		e.emit("board:updated")
		e.emit("engine:status")

		e.mu.Lock()
		e.nextRunGen++
		gen := e.nextRunGen
		e.running[claimed.ID] = true
		e.runGen[claimed.ID] = gen
		e.mu.Unlock()

		e.wg.Add(1)
		go e.runWorker(ctx, claudePath, proj, *claimed, gen)
	}
}

func (e *Engine) setLastMessage(msg string) {
	e.mu.Lock()
	e.lastMsg = msg
	e.mu.Unlock()
}

func (e *Engine) writeMCPConfigForRole(role string) (string, func(), error) {
	exe, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return "", nil, err
	}
	mcpCfg, err := e.store.GetMCPConfig()
	if err != nil {
		mcpCfg = store.DefaultMCPConfig()
	}
	return provider.WriteTempMCPConfigForRole(mcpCfg, role, exe, e.dbPath)
}

// WriteRoleMCPConfigPersistent writes a 0600 role-specific MCP config file in the
// kabanx data directory so long-lived interactive terminal agents always have access
// to the kabanx MCP (plus any role-enabled custom MCP servers).
func (e *Engine) WriteRoleMCPConfigPersistent(role string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return "", err
	}
	mcpCfg, err := e.store.GetMCPConfig()
	if err != nil {
		mcpCfg = store.DefaultMCPConfig()
	}
	raw, err := provider.BuildMCPJSONForRole(mcpCfg, role, exe, e.dbPath)
	if err != nil {
		return "", err
	}
	dir := paths.DataDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "mcp-"+strings.ToLower(strings.TrimSpace(role))+".json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// AppendRolePrompt appends the user's configured additive prompt for role onto base.
// The core context prompt in base is always preserved verbatim.
func (e *Engine) AppendRolePrompt(base, role string) string {
	pc, err := e.store.GetPromptConfig()
	if err != nil {
		return base
	}
	addon := pc.ForRole(role)
	if addon == "" {
		return base
	}
	return strings.TrimRight(base, "\n") + "\n\n## Additional Instructions\n" + addon
}

// EffectiveAllowedTools computes the deduplicated comma-separated tool list for role,
// merging global role permissions, optional project/task overrides, and all MCP wildcards
// enabled for role (always including mcp__kabanx__*).
func (e *Engine) EffectiveAllowedTools(role, projectTools string, extra *string) string {
	perms, _ := e.store.GetRoleToolPermissions()
	mcpCfg, _ := e.store.GetMCPConfig()
	wildcards := strings.Join(mcpCfg.EnabledToolWildcards(role), ",")
	var globalForRole string
	switch strings.ToLower(strings.TrimSpace(role)) {
	case store.RoleManager:
		globalForRole = perms.Manager
	case store.RoleDiscovery:
		globalForRole = perms.Discovery
	default:
		globalForRole = perms.Worker
	}
	extraStr := ""
	if extra != nil {
		extraStr = *extra
	}
	return store.MergeToolLists(globalForRole, projectTools, extraStr, "mcp__kabanx__*", wildcards)
}

// WorkerPrompt builds the core task-tracking prompt shared by background workers
// and interactive terminal agent sessions.
func WorkerPrompt(taskID, projectSlug string, exitWhenDone bool) string {
	if exitWhenDone {
		return fmt.Sprintf(
			"Claimed task %s in project %s. Call kanban_show('%s') first to read requirements, parent handoff summary, and any user replies in task_messages. Complete the work in this worktree. If a tool or command fails because you don't have permission (denied/not allowed), do NOT give up or keep retrying — call kanban_block('%s', reason='Permission needed: <exact tool/command and why>', requested_tools='<comma-separated tool patterns like Bash(gh pr *)>') and exit. If you are waiting on another person, external team, or PR review (not the user's own decision), call kanban_update('%s', status='waiting', summary='<who/what we are waiting on>') and exit. If you need the user's own input or decision to proceed, call kanban_block('%s', reason='<specific question or blocker>') and exit. When finished, call kanban_update('%s', status='review', summary='<concise handoff>') and exit.",
			taskID, projectSlug, taskID, taskID, taskID, taskID, taskID,
		)
	}
	return fmt.Sprintf(
		"Working on task %s in project %s. Call kanban_show('%s') first to read requirements, parent handoff summary, and any user replies in task_messages. Keep the card updated as you work so its state reflects your progress: call kanban_update('%s', summary='<brief progress update>') when reaching milestones. If a tool or command fails because you don't have permission (denied/not allowed), call kanban_block('%s', reason='Permission needed: <exact tool/command and why>', requested_tools='<comma-separated tool patterns like Bash(gh pr *)>'). If you are waiting on another person, external team, or PR review, call kanban_update('%s', status='waiting', summary='<who/what we are waiting on>'). If you need the user's own input or decision to proceed, call kanban_block('%s', reason='<specific question or blocker>'). When finished, call kanban_update('%s', status='review', summary='<concise handoff>').",
		taskID, projectSlug, taskID, taskID, taskID, taskID, taskID, taskID,
	)
}

// CorePromptPreview returns a read-only summary of the built-in context prompt
// kabanx always prepends for the given role.
func CorePromptPreview(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case store.RoleManager:
		return "You are the kabanx Kanban manager agent. Review the current multi-repo board state below.\nAvailable worker slots: <N> (enforce max 1 concurrent running task per project_slug).\n1. Inspect triage tasks; break oversized items into concrete parent/child tasks via mcp__kabanx__kanban_create or promote clear tasks to ready via mcp__kabanx__kanban_update.\n2. Choose up to <N> ready task IDs to dispatch next.\n3. Respond with a concise JSON object on the last line: {\"dispatch\":[\"t_...\"],\"reasoning\":\"brief explanation\"}."
	case store.RoleDiscovery:
		return "You are the kabanx work discovery and prioritization agent.\nYour job is to discover ONLY actionable, incomplete work belonging to the current user, deduplicate rigorously across ALL sources (GitHub, notes, local repos, existing board tasks), verify items aren't already complete, and create/update cards using mcp__kabanx__* tools."
	default:
		return "Claimed task <ID> in project <SLUG>. Call kanban_show('<ID>') first to read requirements, parent handoff summary, and any user replies in task_messages. Complete the work in this worktree. If a tool or command is denied, call kanban_block('<ID>', reason='...', requested_tools='...') and exit. If waiting on others, call kanban_update('<ID>', status='waiting', summary='...') and exit. When finished, call kanban_update('<ID>', status='review', summary='...') and exit."
	}
}

type managerOutput struct {
	Dispatch  []string `json:"dispatch"`
	Reasoning string   `json:"reasoning"`
}

// ResolvedAgent describes the concrete AI provider, model, and effort selected for a task.
type ResolvedAgent struct {
	Provider provider.ProviderInfo
	Model    string
	Effort   string
}

// ResolveTaskAgent resolves the AI provider, model, and effort for a task,
// applying per-card overrides on top of global AIConfig (including disabled providers).
// Global worker_model is only applied when running the default provider so a model alias
// meant for one CLI (e.g. Claude "sonnet") is never passed to a different CLI.
func ResolveTaskAgent(task store.Task, aiCfg store.AIConfig) (ResolvedAgent, error) {
	override := ""
	if task.AgentProvider != nil {
		override = strings.ToLower(strings.TrimSpace(*task.AgentProvider))
	}
	info, err := provider.ResolveWithPolicy(override, aiCfg.WorkerProvider, aiCfg.DisabledProviderMap())
	if err != nil {
		return ResolvedAgent{}, err
	}
	model := ""
	if override == "" || info.ID == strings.ToLower(strings.TrimSpace(aiCfg.WorkerProvider)) {
		model = strings.TrimSpace(aiCfg.WorkerModel)
	}
	effort := ""
	if task.AgentEffort != nil {
		effort = provider.NormalizeEffort(info.ID, *task.AgentEffort)
	}
	return ResolvedAgent{
		Provider: info,
		Model:    model,
		Effort:   effort,
	}, nil
}

func (e *Engine) runManagerPass(
	ctx context.Context,
	claudePath string,
	projects []store.Project,
	triage, ready, running, blocked []store.Task,
	availableSlots int,
) ([]string, string) {
	cfgPath, cleanup, err := e.writeMCPConfigForRole(store.RoleManager)
	if err != nil {
		return nil, ""
	}
	defer cleanup()

	stateSummary := map[string]any{
		"available_slots": availableSlots,
		"projects":        projects,
		"triage":          triage,
		"ready":           ready,
		"running":         running,
		"blocked":         blocked,
	}
	stateJSON, _ := json.MarshalIndent(stateSummary, "", "  ")

	basePrompt := fmt.Sprintf(`You are the kabanx Kanban manager agent. Review the current multi-repo board state below.
Available worker slots: %d (enforce max 1 concurrent running task per project_slug).

Your responsibilities:
1. If there are triage tasks, inspect them. Break oversized items into concrete parent/child tasks using mcp__kabanx__kanban_create (immediately actionable -> status="ready", dependent -> status="todo"), or move small clear triage tasks to "ready" using mcp__kabanx__kanban_update.
2. Choose up to %d ready task IDs to dispatch next (weighing priority, age, child tasks unblocked, and per-project concurrency).
3. Respond with a concise JSON object on the last line: {"dispatch":["t_..."],"reasoning":"brief explanation"}.

Board state:
%s`, availableSlots, availableSlots, string(stateJSON))
	prompt := e.AppendRolePrompt(basePrompt, store.RoleManager)

	mctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	aiCfg, _ := e.store.GetAIConfig()
	info, rErr := provider.ResolveWithPolicy(aiCfg.ManagerProvider, aiCfg.WorkerProvider, aiCfg.DisabledProviderMap())
	if rErr != nil {
		msg := fmt.Sprintf("Manager pass skipped (%v); using deterministic priority order", rErr)
		_ = e.store.LogEvent(nil, "triage_decision", map[string]any{
			"decision": "fallback",
			"reason":   msg,
		})
		return nil, msg
	}
	mgrProvID := info.ID
	mgrBin := info.Path
	if mgrProvID == provider.IDClaude && claudePath != "" {
		mgrBin = claudePath
	}
	mgrModel := strings.TrimSpace(aiCfg.ManagerModel)
	if mgrModel == "" && mgrProvID == strings.ToLower(strings.TrimSpace(aiCfg.WorkerProvider)) {
		mgrModel = aiCfg.WorkerModel
	}
	mgrArgs := provider.BuildArgs(mgrProvID, provider.RunSpec{
		Prompt:       prompt,
		Model:        mgrModel,
		AllowedTools: e.EffectiveAllowedTools(store.RoleManager, "", nil),
		MCPConfig:    cfgPath,
		MaxTurns:     8,
	})
	cmd := exec.CommandContext(mctx, mgrBin, mgrArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := fmt.Sprintf("Manager pass timed out or failed (%v); using deterministic priority order", err)
		_ = e.store.LogEvent(nil, "triage_decision", map[string]any{
			"decision": "fallback",
			"reason":   msg,
		})
		return nil, msg
	}

	text := provider.ExtractResultText(mgrProvID, stdout.String())

	// Find last JSON object in text
	start := strings.LastIndex(text, "{")
	end := strings.LastIndex(text, "}")
	if start >= 0 && end > start {
		var mo managerOutput
		if err := json.Unmarshal([]byte(text[start:end+1]), &mo); err == nil {
			if mo.Reasoning != "" {
				_ = e.store.LogEvent(nil, "triage_decision", map[string]any{
					"decision": "manager_pick",
					"dispatch": mo.Dispatch,
					"reason":   mo.Reasoning,
				})
			}
			return mo.Dispatch, mo.Reasoning
		}
	}
	return nil, "Manager pass completed; using deterministic order for remaining slots"
}

func (e *Engine) runWorker(parentCtx context.Context, claudePath string, proj store.Project, task store.Task, gen uint64) {
	ctx, cancelWorker := context.WithCancel(parentCtx)
	e.mu.Lock()
	e.workerCancels[task.ID] = cancelWorker
	e.mu.Unlock()

	defer e.wg.Done()
	defer cancelWorker()
	defer func() {
		e.mu.Lock()
		if e.runGen[task.ID] == gen {
			delete(e.running, task.ID)
			delete(e.runGen, task.ID)
			delete(e.workerCancels, task.ID)
		}
		e.mu.Unlock()
		e.emit("board:updated")
		e.emit("engine:status")
		e.TriggerTick()
	}()

	logPath := filepath.Join(e.logsDir, fmt.Sprintf("%s-attempt-%d.log", task.ID, task.Attempts))
	logFile, err := os.Create(logPath)
	if err != nil {
		log.Printf("engine: create log %s: %v", logPath, err)
	} else {
		defer logFile.Close()
	}
	var logMu sync.Mutex
	lastEmit := time.Time{}
	emitLog := func() {
		if time.Since(lastEmit) >= 750*time.Millisecond {
			lastEmit = time.Now()
			e.emit("worker:log")
		}
	}
	writeLog := func(format string, args ...any) {
		line := fmt.Sprintf("[%s] "+format+"\n", append([]any{time.Now().Format(time.RFC3339)}, args...)...)
		logMu.Lock()
		if logFile != nil {
			_, _ = logFile.WriteString(line)
		}
		emitLog()
		logMu.Unlock()
	}

	writeLog("Starting worker for task %s (project=%s, attempt=%d/%d)", task.ID, proj.Slug, task.Attempts, task.MaxAttempts)

	aiCfg, _ := e.store.GetAIConfig()
	resolved, resolveErr := ResolveTaskAgent(task, aiCfg)
	if resolveErr != nil {
		errMsg := fmt.Sprintf("agent resolution failed: %v", resolveErr)
		writeLog("ERROR: %s", errMsg)
		finalStatus, _, _ := e.store.HandleWorkerExit(task.ID, errMsg)
		if finalStatus == store.StatusBlocked {
			notify.Send("kabanx: Task Blocked", fmt.Sprintf("[%s] %s: %s", proj.Slug, task.Title, errMsg))
		}
		return
	}
	workerProvID := resolved.Provider.ID
	workerModel := resolved.Model
	workerEffort := resolved.Effort
	runBin := resolved.Provider.Path
	provLabel := resolved.Provider.Name
	hasCardOverride := task.AgentProvider != nil && strings.TrimSpace(*task.AgentProvider) != ""
	if !hasCardOverride && workerProvID == provider.IDClaude && claudePath != "" {
		runBin = claudePath
	}

	wtPath := paths.WorktreePath(proj.Slug, task.ID)
	actualWtPath, branch, err := gitutil.EnsureWorktree(proj.RepoPath, proj.BaseBranch, wtPath, task.ID)
	if err != nil {
		if errors.Is(err, gitutil.ErrRepoNotFound) {
			errMsg := fmt.Sprintf("Repository not checked out locally: `%s` is expected at `%s`.\n\nWould you like to check it out here? Use **Check Out & Resume** below to clone it and continue this task.", proj.Slug, proj.RepoPath)
			writeLog("ERROR: %s", errMsg)
			if _, bErr := e.store.BlockTask(task.ID, errMsg, "system"); bErr != nil {
				writeLog("ERROR blocking task for missing repo: %v", bErr)
			}
			notify.Send("kabanx: Checkout Needed", fmt.Sprintf("[%s] %s is not checked out locally", proj.Slug, proj.Slug))
			return
		}
		errMsg := fmt.Sprintf("worktree setup failed: %v", err)
		writeLog("ERROR: %s", errMsg)
		finalStatus, _, _ := e.store.HandleWorkerExit(task.ID, errMsg)
		if finalStatus == store.StatusBlocked {
			notify.Send("kabanx: Task Blocked", fmt.Sprintf("[%s] %s: %s", proj.Slug, task.Title, errMsg))
		}
		return
	}
	writeLog("Worktree ready at %s (branch %s)", actualWtPath, branch)

	_, _, _ = e.store.UpdateTask(task.ID, store.UpdateTaskInput{
		WorktreePath: &actualWtPath,
		Branch:       &branch,
	})
	e.emit("board:updated")

	cfgPath, cleanup, err := e.writeMCPConfigForRole(store.RoleWorker)
	if err != nil {
		errMsg := fmt.Sprintf("mcp config creation failed: %v", err)
		writeLog("ERROR: %s", errMsg)
		finalStatus, _, _ := e.store.HandleWorkerExit(task.ID, errMsg)
		if finalStatus == store.StatusBlocked {
			notify.Send("kabanx: Task Blocked", fmt.Sprintf("[%s] %s: %s", proj.Slug, task.Title, errMsg))
		}
		return
	}
	defer cleanup()

	basePrompt := WorkerPrompt(task.ID, proj.Slug, true)
	prompt := e.AppendRolePrompt(basePrompt, store.RoleWorker)

	allowedTools := e.EffectiveAllowedTools(store.RoleWorker, proj.AllowedTools, task.ExtraAllowedTools)

	if workerEffort != "" {
		writeLog("Selected agent: %s (effort=%s)", provLabel, workerEffort)
	} else {
		writeLog("Selected agent: %s", provLabel)
	}

	e.mu.Lock()
	tm := e.term
	e.mu.Unlock()

	var stdoutBuf, stderrBuf bytes.Buffer
	streamOut := &liveWriter{
		mu:       &logMu,
		file:     logFile,
		buf:      &stdoutBuf,
		maxBytes: 2 * 1024 * 1024,
		onWrite:  emitLog,
	}
	streamErr := &liveWriter{
		mu:       &logMu,
		file:     logFile,
		buf:      &stderrBuf,
		maxBytes: 256 * 1024,
		onWrite:  emitLog,
	}

	var runErr error
	workerStart := time.Now()
	if tm != nil && runBin != "" {
		args := provider.BuildInteractiveArgs(workerProvID, provider.RunSpec{
			Prompt:       prompt,
			Model:        workerModel,
			Effort:       workerEffort,
			AllowedTools: allowedTools,
			MCPConfig:    cfgPath,
			MaxTurns:     35,
		})
		writeLog("Starting interactive %s in terminal (allowedTools=%s)", provLabel, allowedTools)
		_, startErr := tm.StartCommand(term.CommandSpec{
			TaskID:  task.ID,
			Role:    term.RoleAgent,
			Cwd:     actualWtPath,
			Label:   provLabel,
			Source:  term.SourceWorker,
			IsAgent: true,
			Bin:     runBin,
			Args:    args,
			Cols:    120,
			Rows:    36,
			LogW:    streamOut,
			Replace: true,
		})
		if startErr != nil {
			runErr = startErr
		} else {
			waitDone := make(chan int, 1)
			go func() {
				code, _ := tm.WaitSession(task.ID, term.RoleAgent)
				waitDone <- code
			}()
			select {
			case code := <-waitDone:
				if code != 0 {
					runErr = fmt.Errorf("exit status %d", code)
				}
			case <-ctx.Done():
				_ = tm.Stop(task.ID, term.RoleAgent)
				<-waitDone
				runErr = ctx.Err()
			}
		}
	} else {
		args := provider.BuildArgs(workerProvID, provider.RunSpec{
			Prompt:       prompt,
			Model:        workerModel,
			Effort:       workerEffort,
			AllowedTools: allowedTools,
			MCPConfig:    cfgPath,
			MaxTurns:     35,
		})

		cmd := exec.CommandContext(ctx, runBin, args...)
		cmd.Dir = actualWtPath
		cmd.WaitDelay = 2 * time.Second
		cmd.Stdout = streamOut
		cmd.Stderr = streamErr

		writeLog("Starting %s (headless) with allowedTools=%s", provLabel, allowedTools)
		runErr = cmd.Run()
	}
	e.emit("worker:log")

	durationSec := int(time.Since(workerStart).Seconds())
	if durationSec < 0 {
		durationSec = 0
	}
	usage := provider.ExtractUsage(workerProvID, stdoutBuf.String())
	if usage.TotalTokens > 0 || usage.CostUSD > 0 || durationSec > 0 {
		_ = e.store.RecordTaskUsage(task.ID, usage.TotalTokens, usage.CostUSD, durationSec)
	}

	wasCancelled := ctx.Err() == context.Canceled && parentCtx.Err() == nil
	if wasCancelled {
		writeLog("Worker cancelled by user")
	} else if runErr != nil {
		writeLog("Process exited with error: %v", runErr)
	} else {
		writeLog("Process exited cleanly (code 0)")
	}

	lastErr := ""
	if wasCancelled {
		lastErr = "worker stopped by user"
	} else if runErr != nil {
		lastErr = lastNonEmptyLine(stderrBuf.String())
		if lastErr == "" {
			lastErr = runErr.Error()
		}
	} else {
		lastErr = "worker exited without moving task out of running"
	}

	// If the worker exited without moving the task out of running (and wasn't cancelled),
	// check for permission denials and ask the user for permission instead of retrying/giving up.
	if !wasCancelled {
		if cur, gErr := e.store.GetTask(task.ID); gErr == nil && cur != nil && cur.Status == store.StatusRunning {
			denials := provider.ExtractPermissionDenials(workerProvID, stdoutBuf.String(), stderrBuf.String())
			if len(denials) > 0 {
				reason, patterns := formatPermissionRequest(denials)
				writeLog("Permission denial detected; blocking task to ask user: %s (requested_tools=%s)", reason, patterns)
				if _, bErr := e.store.BlockForPermissions(task.ID, reason, patterns, "worker"); bErr != nil {
					writeLog("ERROR blocking task for permission: %v", bErr)
				} else {
					notify.Send("kabanx: Permission Requested", fmt.Sprintf("[%s] %s — %s", proj.Slug, task.Title, reason))
					return
				}
			}
		}
	}

	// Post-exit guard
	finalStatus, updated, err := e.store.HandleWorkerExit(task.ID, lastErr)
	if err != nil {
		writeLog("ERROR in post-exit guard: %v", err)
		return
	}
	writeLog("Final task status: %s", finalStatus)

	if updated != nil {
		switch updated.Status {
		case store.StatusBlocked:
			reason := ""
			if updated.BlockedReason != nil {
				reason = *updated.BlockedReason
			}
			notify.Send("kabanx: Task Blocked", fmt.Sprintf("[%s] %s — %s", proj.Slug, task.Title, reason))
		case store.StatusReview:
			notify.Send("kabanx: Ready for Review", fmt.Sprintf("[%s] %s is ready for review", proj.Slug, task.Title))
		}
	}
}

type liveWriter struct {
	mu       *sync.Mutex
	file     *os.File
	buf      *bytes.Buffer
	maxBytes int
	onWrite  func()
}

func (w *liveWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.buf != nil {
		if w.maxBytes <= 0 {
			_, _ = w.buf.Write(p)
		} else if len(p) >= w.maxBytes {
			w.buf.Reset()
			_, _ = w.buf.Write(p[len(p)-w.maxBytes:])
		} else if overflow := w.buf.Len() + len(p) - w.maxBytes; overflow > 0 {
			tail := append([]byte(nil), w.buf.Bytes()[overflow:]...)
			w.buf.Reset()
			_, _ = w.buf.Write(tail)
			_, _ = w.buf.Write(p)
		} else {
			_, _ = w.buf.Write(p)
		}
	}
	if w.file != nil {
		_, _ = w.file.Write(p)
	}
	if w.onWrite != nil {
		w.onWrite()
	}
	return len(p), nil
}

func formatPermissionRequest(denials []provider.PermissionDenial) (string, string) {
	var lines []string
	var patterns []string
	seenPat := make(map[string]bool)
	for _, d := range denials {
		switch {
		case d.ToolName != "" && d.Detail != "":
			lines = append(lines, fmt.Sprintf("- `%s`: `%s`", d.ToolName, d.Detail))
		case d.ToolName != "":
			lines = append(lines, fmt.Sprintf("- `%s`", d.ToolName))
		case d.Detail != "":
			lines = append(lines, fmt.Sprintf("- %s", d.Detail))
		}
		p := strings.TrimSpace(d.Pattern)
		if p != "" && !seenPat[p] {
			seenPat[p] = true
			patterns = append(patterns, p)
		}
	}
	reason := "Permission needed to continue:\n" + strings.Join(lines, "\n") + "\n\nApprove the requested tool permission(s) below (or reply with guidance) to resume."
	return reason, strings.Join(patterns, ",")
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(provider.StripANSI(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t != "" {
			return t
		}
	}
	return ""
}
