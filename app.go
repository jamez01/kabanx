package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"kabanx/internal/autostart"
	"kabanx/internal/engine"
	"kabanx/internal/gitutil"
	"kabanx/internal/notify"
	"kabanx/internal/paths"
	"kabanx/internal/provider"
	"kabanx/internal/store"
	"kabanx/internal/term"
)

type BoardSnapshot struct {
	Projects        []store.Project       `json:"projects"`
	Tasks           []store.Task          `json:"tasks"`
	Events          []store.Event         `json:"events"`
	Engine          engine.StatusSnapshot `json:"engine"`
	UnmergedCommits map[string]int        `json:"unmerged_commits,omitempty"`
}

type Diagnostics struct {
	DBPath     string `json:"db_path"`
	LogsDir    string `json:"logs_dir"`
	LockPath   string `json:"lock_path"`
	ClaudePath string `json:"claude_path"`
	ClaudeOK   bool   `json:"claude_ok"`
	ExePath    string `json:"exe_path"`
	MaxWorkers int    `json:"max_workers"`
}

type aheadCacheEntry struct {
	count int
	at    time.Time
}

const aheadCacheTTL = 5 * time.Second

type App struct {
	ctx        context.Context
	store      *store.Store
	engine     *engine.Engine
	term       *term.Manager
	dbPath     string
	lockPath   string
	maxWorkers int
	aheadMu    sync.Mutex
	aheadCache map[string]aheadCacheEntry
}

func (a *App) invalidateAheadCache(taskID string) {
	a.aheadMu.Lock()
	if a.aheadCache != nil {
		if taskID == "" {
			clear(a.aheadCache)
		} else {
			delete(a.aheadCache, taskID)
		}
	}
	a.aheadMu.Unlock()
}

func (a *App) computeUnmergedCommits(tasks []store.Task, projBase map[string]string) map[string]int {
	type workItem struct {
		id         string
		wtPath     string
		baseBranch string
	}
	now := time.Now()
	unmerged := make(map[string]int)
	var misses []workItem

	a.aheadMu.Lock()
	if a.aheadCache == nil {
		a.aheadCache = make(map[string]aheadCacheEntry)
	}
	for _, t := range tasks {
		if t.Status == store.StatusDone || t.Status == store.StatusIgnored {
			continue
		}
		if t.WorktreePath == nil || *t.WorktreePath == "" {
			continue
		}
		if ent, ok := a.aheadCache[t.ID]; ok && now.Sub(ent.at) < aheadCacheTTL {
			if ent.count > 0 {
				unmerged[t.ID] = ent.count
			}
			continue
		}
		misses = append(misses, workItem{
			id:         t.ID,
			wtPath:     *t.WorktreePath,
			baseBranch: projBase[t.ProjectSlug],
		})
	}
	a.aheadMu.Unlock()

	if len(misses) == 0 {
		return unmerged
	}

	const maxParallel = 4
	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup
	var resMu sync.Mutex

	for _, item := range misses {
		wg.Add(1)
		sem <- struct{}{}
		go func(it workItem) {
			defer wg.Done()
			defer func() { <-sem }()
			ahead := gitutil.CountAheadCommits(it.wtPath, it.baseBranch)
			resMu.Lock()
			if ahead > 0 {
				unmerged[it.id] = ahead
			}
			resMu.Unlock()
			a.aheadMu.Lock()
			a.aheadCache[it.id] = aheadCacheEntry{count: ahead, at: time.Now()}
			a.aheadMu.Unlock()
		}(item)
	}
	wg.Wait()
	return unmerged
}

func NewApp(s *store.Store, dbPath, lockPath string, maxWorkers int) *App {
	a := &App{
		store:      s,
		dbPath:     dbPath,
		lockPath:   lockPath,
		maxWorkers: maxWorkers,
	}
	a.engine = engine.New(s, dbPath, maxWorkers, func(eventName string) {
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, eventName)
		}
	})
	a.term = term.NewManager(func(eventName string, payload any) {
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, eventName, payload)
		}
	})
	a.engine.SetTermManager(a.term)
	return a
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	if n, err := a.MigrateLegacyWorktrees(); err != nil {
		log.Printf("legacy worktree migration warning: %v", err)
	} else if n > 0 {
		log.Printf("migrated %d legacy worktree(s) to %s", n, paths.WorktreesDir())
	}
	a.engine.Start(ctx)
}

func (a *App) shutdown(ctx context.Context) {
	if a.term != nil {
		a.term.CloseAll()
	}
	if a.engine != nil {
		a.engine.Stop()
	}
}

func (a *App) emitBoard() {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "board:updated")
	}
}

// --- Board & Diagnostics ---

func (a *App) GetBoard(projectSlug string) (*BoardSnapshot, error) {
	projects, err := a.store.ListProjects(false)
	if err != nil {
		return nil, err
	}
	tasks, err := a.store.ListTasks(projectSlug, "")
	if err != nil {
		return nil, err
	}
	events, err := a.store.ListEvents(80)
	if err != nil {
		return nil, err
	}
	projBase := make(map[string]string, len(projects))
	for _, p := range projects {
		projBase[p.Slug] = p.BaseBranch
	}
	unmerged := a.computeUnmergedCommits(tasks, projBase)
	return &BoardSnapshot{
		Projects:        projects,
		Tasks:           tasks,
		Events:          events,
		Engine:          a.engine.Status(),
		UnmergedCommits: unmerged,
	}, nil
}

func (a *App) GetDiagnostics() Diagnostics {
	claudePath, err := paths.FindClaudeCLI()
	exe, _ := os.Executable()
	st := a.engine.Status()
	return Diagnostics{
		DBPath:     a.dbPath,
		LogsDir:    paths.LogsDir(),
		LockPath:   a.lockPath,
		ClaudePath: claudePath,
		ClaudeOK:   err == nil && claudePath != "",
		ExePath:    exe,
		MaxWorkers: st.MaxWorkers,
	}
}

func (a *App) InstallAutostart() ([]string, error) {
	return autostart.Install()
}

// --- Engine Controls ---

func (a *App) GetEngineStatus() engine.StatusSnapshot {
	return a.engine.Status()
}

func (a *App) SetPaused(paused bool) engine.StatusSnapshot {
	a.engine.SetPaused(paused)
	return a.engine.Status()
}

func (a *App) SetMaxWorkers(n int) engine.StatusSnapshot {
	a.engine.SetMaxWorkers(n)
	return a.engine.Status()
}

func (a *App) TriggerTick() {
	a.engine.TriggerTick()
}

// --- Projects ---

func (a *App) PickFolder() (string, error) {
	if a.ctx == nil {
		return "", fmt.Errorf("window not initialized")
	}
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select Git Repository Folder",
	})
	if err != nil {
		return "", err
	}
	return dir, nil
}

func (a *App) DetectBaseBranch(repoPath string) string {
	return gitutil.DetectBaseBranch(repoPath)
}

func (a *App) ListProjects() ([]store.Project, error) {
	return a.store.ListProjects(false)
}

func (a *App) AddProject(in store.CreateProjectInput) (*store.Project, error) {
	if strings.TrimSpace(in.BaseBranch) == "" && strings.TrimSpace(in.RepoPath) != "" {
		in.BaseBranch = gitutil.DetectBaseBranch(in.RepoPath)
	}
	p, err := a.store.CreateProject(in)
	if err != nil {
		return nil, err
	}
	a.emitBoard()
	return p, nil
}

func (a *App) UpdateProject(slug string, in store.UpdateProjectInput) (*store.Project, error) {
	p, err := a.store.UpdateProject(slug, in)
	if err != nil {
		return nil, err
	}
	a.emitBoard()
	return p, nil
}

func (a *App) DeleteProject(slug string) error {
	proj, _ := a.store.GetProject(slug)
	tasks, _ := a.store.ListTasks(slug, "")
	for _, t := range tasks {
		a.engine.StopTaskSessions(t.ID)
		if proj != nil && t.WorktreePath != nil && *t.WorktreePath != "" {
			if dirty, _, err := gitutil.HasUncommittedChanges(*t.WorktreePath); err == nil && !dirty {
				_ = gitutil.RemoveWorktree(proj.RepoPath, *t.WorktreePath)
			}
		}
	}
	if err := a.store.DeleteProject(slug); err != nil {
		return err
	}
	a.emitBoard()
	return nil
}

// --- Tasks ---

func (a *App) GetTaskDetail(taskID string) (*store.TaskDetail, error) {
	return a.store.GetTaskDetail(taskID)
}

func (a *App) CreateTask(in store.CreateTaskInput) (*store.Task, error) {
	t, err := a.store.CreateTask(in)
	if err != nil {
		return nil, err
	}
	a.emitBoard()
	if t.Status == store.StatusReady || t.Status == store.StatusTriage {
		a.engine.TriggerTick()
	}
	return t, nil
}

func (a *App) UpdateTask(taskID string, in store.UpdateTaskInput) (*store.Task, error) {
	if in.Status != nil && strings.TrimSpace(*in.Status) == store.StatusDone {
		detail, err := a.store.GetTaskDetail(taskID)
		if err != nil {
			return nil, err
		}
		if detail.Task.Status != store.StatusDone && detail.Task.WorktreePath != nil && *detail.Task.WorktreePath != "" {
			wtPath := *detail.Task.WorktreePath
			dirty, porcelain, err := gitutil.HasUncommittedChanges(wtPath)
			if err != nil {
				return nil, fmt.Errorf("failed to inspect worktree %s: %w", wtPath, err)
			}
			if dirty {
				return nil, fmt.Errorf("cannot mark task done: worktree has uncommitted changes; commit them first:\n%s", porcelain)
			}
			a.engine.StopTaskSessions(taskID)
			if err := gitutil.RemoveWorktree(detail.Project.RepoPath, wtPath); err != nil {
				return nil, fmt.Errorf("cannot mark task done: failed to remove worktree %s: %w", wtPath, err)
			}
			empty := ""
			in.WorktreePath = &empty
		} else if detail.Task.Status != store.StatusDone {
			a.engine.StopTaskSessions(taskID)
		}
	}
	t, _, err := a.store.UpdateTask(taskID, in)
	if err != nil {
		return nil, err
	}
	if in.Status != nil {
		switch *in.Status {
		case store.StatusBlocked:
			notify.Send("kabanx: Task Blocked", fmt.Sprintf("[%s] %s", t.ProjectSlug, t.Title))
		case store.StatusReview:
			notify.Send("kabanx: Ready for Review", fmt.Sprintf("[%s] %s", t.ProjectSlug, t.Title))
		}
		if *in.Status == store.StatusReady || *in.Status == store.StatusDone {
			a.engine.TriggerTick()
		}
	}
	a.emitBoard()
	return t, nil
}

func (a *App) BlockTask(taskID, reason string) (*store.Task, error) {
	t, err := a.store.BlockTask(taskID, reason, "user")
	if err != nil {
		return nil, err
	}
	notify.Send("kabanx: Task Blocked", fmt.Sprintf("[%s] %s: %s", t.ProjectSlug, t.Title, reason))
	a.emitBoard()
	return t, nil
}

func (a *App) ReplyToBlockedTask(taskID, reply string) (*store.Task, error) {
	t, err := a.store.ReplyAndUnblock(taskID, reply)
	if err != nil {
		return nil, err
	}
	a.emitBoard()
	a.engine.TriggerTick()
	return t, nil
}

func (a *App) GrantTaskPermissions(taskID, tools, scope string) (*store.Task, error) {
	t, err := a.store.GrantPermissions(taskID, tools, scope)
	if err != nil {
		return nil, err
	}
	a.emitBoard()
	a.engine.TriggerTick()
	return t, nil
}

// SuggestProjectRepoURL inspects a task's PR URL, title, body, summary, and messages
// for a GitHub URL and returns "owner/repo" if found.
func (a *App) SuggestProjectRepoURL(taskID string) string {
	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil || detail == nil {
		return ""
	}
	texts := []string{detail.Task.Title, detail.Task.Body}
	if detail.Task.PRURL != nil {
		texts = append(texts, *detail.Task.PRURL)
	}
	if detail.Task.Summary != nil {
		texts = append(texts, *detail.Task.Summary)
	}
	for _, m := range detail.Messages {
		texts = append(texts, m.Body)
	}
	return gitutil.GuessGitHubRepoFromText(texts...)
}

// CloneProjectRepo clones remoteURL (a git URL or GitHub "owner/repo") into destPath
// (defaulting to the project's configured repo_path), updates the project's path if
// changed, detects its base branch, and unblocks taskID back to ready.
func (a *App) CloneProjectRepo(taskID, remoteURL, destPath string) (*store.Task, error) {
	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil {
		return nil, err
	}
	dest := strings.TrimSpace(destPath)
	if dest == "" {
		dest = detail.Project.RepoPath
	}
	remote := strings.TrimSpace(remoteURL)
	if remote == "" {
		return nil, fmt.Errorf("repository URL or owner/repo is required")
	}
	clonedPath, err := gitutil.CloneRepo(remote, dest)
	if err != nil {
		return nil, err
	}
	updateIn := store.UpdateProjectInput{}
	changedProj := false
	if clonedPath != detail.Project.RepoPath {
		updateIn.RepoPath = &clonedPath
		changedProj = true
	}
	if detected := gitutil.DetectBaseBranch(clonedPath); detected != "" && detected != detail.Project.BaseBranch {
		updateIn.BaseBranch = &detected
		changedProj = true
	}
	if changedProj {
		if _, uErr := a.store.UpdateProject(detail.Project.Slug, updateIn); uErr != nil {
			return nil, fmt.Errorf("repository cloned to %s, but failed to update project: %w", clonedPath, uErr)
		}
	}
	t, err := a.store.ReplyAndUnblock(taskID, fmt.Sprintf("Checked out repository %s to %s", remote, clonedPath))
	if err != nil {
		return nil, err
	}
	a.emitBoard()
	a.engine.TriggerTick()
	return t, nil
}

func (a *App) AddTaskMessage(taskID, body string) error {
	t, err := a.store.GetTask(taskID)
	if err != nil {
		return err
	}
	// If the card is blocked, review, or failed, posting a user message
	// automatically pushes it back to ready so the agent resumes with context.
	if t.Status == store.StatusBlocked || t.Status == store.StatusReview || t.Status == store.StatusFailed {
		if _, err := a.store.ReplyAndUnblock(taskID, body); err != nil {
			return err
		}
		a.emitBoard()
		a.engine.TriggerTick()
		return nil
	}
	if err := a.store.AddMessage(taskID, "user", body); err != nil {
		return err
	}
	a.emitBoard()
	return nil
}

func (a *App) DeleteTask(taskID string) error {
	detail, _ := a.store.GetTaskDetail(taskID)
	a.engine.StopTaskSessions(taskID)
	if detail != nil && detail.Task.WorktreePath != nil && *detail.Task.WorktreePath != "" {
		if dirty, _, err := gitutil.HasUncommittedChanges(*detail.Task.WorktreePath); err == nil && !dirty {
			_ = gitutil.RemoveWorktree(detail.Project.RepoPath, *detail.Task.WorktreePath)
		}
	}
	if err := a.store.DeleteTask(taskID); err != nil {
		return err
	}
	a.emitBoard()
	return nil
}

func (a *App) GetTaskDiff(taskID string) (string, error) {
	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil {
		return "", err
	}
	if detail.Task.WorktreePath == nil || *detail.Task.WorktreePath == "" {
		return "", nil
	}
	return gitutil.Diff(*detail.Task.WorktreePath, detail.Project.BaseBranch)
}

func (a *App) GetTaskLog(taskID string) (string, error) {
	latest, err := paths.FindLatestTaskLog(paths.LogsDir(), taskID)
	if err != nil {
		return "", err
	}
	if latest == "" {
		return "", nil
	}
	data, err := os.ReadFile(latest)
	if err != nil {
		return "", err
	}
	return provider.StripANSI(string(data)), nil
}

func (a *App) ListTaskLogs(taskID string) ([]int, error) {
	if taskID == "" || strings.ContainsAny(taskID, `/\.*?[]`) {
		return nil, fmt.Errorf("invalid task ID %q", taskID)
	}
	logsDir := paths.LogsDir()
	prefix := taskID + "-attempt-"
	matches, err := filepath.Glob(filepath.Join(logsDir, prefix+"*.log"))
	if err != nil || len(matches) == 0 {
		return []int{}, err
	}
	var attempts []int
	for _, m := range matches {
		base := filepath.Base(m)
		if !strings.HasPrefix(base, prefix) || !strings.HasSuffix(base, ".log") {
			continue
		}
		numStr := strings.TrimSuffix(strings.TrimPrefix(base, prefix), ".log")
		if n, nErr := strconv.Atoi(numStr); nErr == nil {
			attempts = append(attempts, n)
		}
	}
	sort.Ints(attempts)
	return attempts, nil
}

func (a *App) GetTaskLogAttempt(taskID string, attempt int) (string, error) {
	if taskID == "" || strings.ContainsAny(taskID, `/\.*?[]`) {
		return "", fmt.Errorf("invalid task ID %q", taskID)
	}
	if attempt <= 0 {
		return "", fmt.Errorf("invalid attempt %d", attempt)
	}
	path := filepath.Join(paths.LogsDir(), fmt.Sprintf("%s-attempt-%d.log", taskID, attempt))
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return provider.StripANSI(string(data)), nil
}

func (a *App) ResetTaskAttempts(taskID string) (*store.Task, error) {
	t, err := a.store.ResetTaskAttempts(taskID)
	if err != nil {
		return nil, err
	}
	a.emitBoard()
	return t, nil
}

func (a *App) MergeTask(taskID string) (string, error) {
	return a.MergeTaskWithStrategy(taskID, "merge")
}

func (a *App) MergeTaskWithStrategy(taskID, strategy string) (string, error) {
	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil {
		return "", err
	}
	branch := ""
	if detail.Task.Branch != nil {
		branch = *detail.Task.Branch
	}
	wtPath := ""
	if detail.Task.WorktreePath != nil {
		wtPath = *detail.Task.WorktreePath
	}
	out, err := gitutil.MergeTaskBranchWithStrategy(detail.Project.RepoPath, detail.Project.BaseBranch, wtPath, branch, strategy)
	if err != nil {
		return "", err
	}
	done := store.StatusDone
	emptyWT := ""
	summary := "Merged " + branch + " into " + detail.Project.BaseBranch
	_, _, err = a.store.UpdateTask(taskID, store.UpdateTaskInput{
		Status:       &done,
		Summary:      &summary,
		WorktreePath: &emptyWT,
	})
	if err != nil {
		return out, err
	}
	a.invalidateAheadCache(taskID)
	a.engine.StopTaskSessions(taskID)
	a.emitBoard()
	a.engine.TriggerTick()
	return out, nil
}

// --- Discovery ---

func (a *App) GetDiscoveryConfig() (store.DiscoveryConfig, error) {
	return a.store.GetDiscoveryConfig()
}

func (a *App) SaveDiscoveryConfig(cfg store.DiscoveryConfig) error {
	return a.store.SaveDiscoveryConfig(cfg)
}

func (a *App) StartDiscovery(cfg store.DiscoveryConfig) error {
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return a.engine.StartDiscovery(ctx, cfg)
}

func (a *App) GetDiscoveryStatus() engine.DiscoveryStatus {
	return a.engine.GetDiscoveryStatus()
}

func (a *App) GetDiscoveryLog() (string, error) {
	return a.engine.GetDiscoveryLog()
}

func (a *App) CancelDiscovery() {
	a.engine.CancelDiscovery()
}

func (a *App) StartQuickGitHubSync() error {
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return a.engine.StartQuickGitHubSync(ctx)
}

func (a *App) StartLocalSync() error {
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return a.engine.StartLocalSync(ctx)
}

func (a *App) StartCustomSync(syncID string) error {
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return a.engine.StartCustomSync(ctx, syncID)
}

func (a *App) GetSyncScheduleConfig() (store.SyncScheduleConfig, error) {
	return a.store.GetSyncScheduleConfig()
}

// SaveSyncScheduleConfig persists updated schedules while preserving existing
// last-run timestamps recorded by background syncs.
func (a *App) SaveSyncScheduleConfig(cfg store.SyncScheduleConfig) error {
	existing, err := a.store.GetSyncScheduleConfig()
	if err == nil {
		cfg.LastLocalRunAt = existing.LastLocalRunAt
		cfg.LastQuickRunAt = existing.LastQuickRunAt
		cfg.LastFullRunAt = existing.LastFullRunAt
		lastByID := make(map[string]int64, len(existing.CustomSyncs))
		for _, item := range existing.CustomSyncs {
			lastByID[item.ID] = item.LastRunAt
		}
		for i := range cfg.CustomSyncs {
			if prev, ok := lastByID[cfg.CustomSyncs[i].ID]; ok {
				cfg.CustomSyncs[i].LastRunAt = prev
			}
		}
	}
	return a.store.SaveSyncScheduleConfig(cfg)
}

// --- Worker Control & Git/PR Shipping ---

func (a *App) CancelTaskWorker(taskID string) bool {
	return a.engine.CancelTaskWorker(taskID)
}

func (a *App) GetWorktreeStatus(taskID string) (gitutil.WorktreeStatus, error) {
	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil {
		return gitutil.WorktreeStatus{}, err
	}
	wtPath := ""
	if detail.Task.WorktreePath != nil {
		wtPath = *detail.Task.WorktreePath
	}
	branch := ""
	if detail.Task.Branch != nil {
		branch = *detail.Task.Branch
	}
	return gitutil.GetWorktreeStatus(wtPath, detail.Project.BaseBranch, branch), nil
}

func (a *App) CommitTaskChanges(taskID, message string) (string, error) {
	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil {
		return "", err
	}
	wtPath := ""
	if detail.Task.WorktreePath != nil {
		wtPath = *detail.Task.WorktreePath
	}
	out, err := gitutil.CommitAll(wtPath, message)
	if err != nil {
		return "", err
	}
	a.invalidateAheadCache(taskID)
	a.emitBoard()
	return out, nil
}

func (a *App) PushAndCreatePR(taskID, title, body string) (string, error) {
	return a.PushAndCreatePRWithDraft(taskID, title, body, false)
}

func (a *App) PushAndCreatePRWithDraft(taskID, title, body string, draft bool) (string, error) {
	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil {
		return "", err
	}
	wtPath := ""
	if detail.Task.WorktreePath != nil {
		wtPath = *detail.Task.WorktreePath
	}
	branch := ""
	if detail.Task.Branch != nil {
		branch = *detail.Task.Branch
	}
	if strings.TrimSpace(title) == "" {
		title = detail.Task.Title
	}
	if strings.TrimSpace(body) == "" {
		if detail.Task.Summary != nil && strings.TrimSpace(*detail.Task.Summary) != "" {
			body = *detail.Task.Summary
		} else {
			body = detail.Task.Body
		}
	}
	prURL, msg, err := gitutil.PushAndCreatePRWithOptions(wtPath, detail.Project.BaseBranch, branch, title, body, draft)
	if err != nil {
		return "", err
	}
	if prURL != "" {
		_, _, _ = a.store.UpdateTask(taskID, store.UpdateTaskInput{PRURL: &prURL})
	}
	a.emitBoard()
	return msg, nil
}

// --- Embedded Task Terminal (PTY) ---

func (a *App) taskWorkDir(taskID string) (string, error) {
	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil {
		return "", err
	}
	target := detail.Project.RepoPath
	if detail.Task.WorktreePath != nil && *detail.Task.WorktreePath != "" {
		target = *detail.Task.WorktreePath
	}
	if info, statErr := os.Stat(target); statErr != nil || !info.IsDir() {
		return "", fmt.Errorf("project %q is not checked out locally at %s", detail.Project.Slug, target)
	}
	return target, nil
}

func (a *App) StartTaskTerminal(taskID string, cols, rows int) (term.Snapshot, error) {
	target, err := a.taskWorkDir(taskID)
	if err != nil {
		return term.Snapshot{}, err
	}
	return a.term.Start(taskID, target, cols, rows)
}

func (a *App) RestartTaskTerminal(taskID string, cols, rows int) (term.Snapshot, error) {
	target, err := a.taskWorkDir(taskID)
	if err != nil {
		return term.Snapshot{}, err
	}
	return a.term.Restart(taskID, target, cols, rows)
}

func (a *App) WriteTaskTerminal(taskID, role, data string) error {
	return a.term.Write(taskID, role, data)
}

func (a *App) ResizeTaskTerminal(taskID, role string, cols, rows int) error {
	return a.term.Resize(taskID, role, cols, rows)
}

func (a *App) StopTaskTerminal(taskID, role string) error {
	return a.term.Stop(taskID, role)
}

func (a *App) ListActiveTerminals() []string {
	return a.term.ListActive()
}

func (a *App) GetTaskTerminalRoles(taskID string) []string {
	return a.term.ActiveRoles(taskID)
}

// LaunchAgentTerminal attaches to the card's existing running agent session,
// or starts the configured AI CLI interactively in the card's worktree.
func (a *App) LaunchAgentTerminal(taskID string, cols, rows int) (term.Snapshot, error) {
	if snap, ok := a.term.GetRunning(taskID, term.RoleAgent, cols, rows); ok {
		return snap, nil
	}

	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil {
		return term.Snapshot{}, err
	}
	target := detail.Project.RepoPath
	if detail.Task.WorktreePath != nil && *detail.Task.WorktreePath != "" {
		target = *detail.Task.WorktreePath
	}
	if info, statErr := os.Stat(target); statErr != nil || !info.IsDir() {
		return term.Snapshot{}, fmt.Errorf("project %q is not checked out locally at %s", detail.Project.Slug, target)
	}

	aiCfg, _ := a.store.GetAIConfig()
	resolved, err := engine.ResolveTaskAgent(detail.Task, aiCfg)
	if err != nil {
		return term.Snapshot{}, err
	}
	prov := resolved.Provider

	prompt := engine.WorkerPrompt(detail.Task.ID, detail.Project.Slug, false)
	prompt = a.engine.AppendRolePrompt(prompt, store.RoleWorker)
	allowedTools := a.engine.EffectiveAllowedTools(store.RoleWorker, detail.Project.AllowedTools, detail.Task.ExtraAllowedTools)
	mcpCfgPath, _ := a.engine.WriteRoleMCPConfigPersistent(store.RoleWorker)
	args := provider.BuildInteractiveArgs(prov.ID, provider.RunSpec{
		Prompt:       prompt,
		Model:        resolved.Model,
		Effort:       resolved.Effort,
		AllowedTools: allowedTools,
		MCPConfig:    mcpCfgPath,
	})
	snap, err := a.term.StartCommand(term.CommandSpec{
		TaskID:  taskID,
		Role:    term.RoleAgent,
		Cwd:     target,
		Label:   prov.Name,
		Source:  term.SourceTerminal,
		IsAgent: true,
		Bin:     prov.Path,
		Args:    args,
		Cols:    cols,
		Rows:    rows,
		Replace: false,
	})
	if err != nil {
		return term.Snapshot{}, err
	}
	// Mark non-terminal cards as running while the interactive agent is working
	// without dispatching through runWorker or incrementing attempts.
	if detail.Task.Status != store.StatusRunning && !engine.IsTerminalStatus(detail.Task.Status) {
		runningStatus := store.StatusRunning
		if _, _, uErr := a.store.UpdateTask(taskID, store.UpdateTaskInput{
			Status: &runningStatus,
		}); uErr == nil {
			a.emitBoard()
		}
	}
	return snap, nil
}

// --- Quick Actions (OS Launchers) ---

func (a *App) OpenInTerminal(taskID string) error {
	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil {
		return err
	}
	target := detail.Project.RepoPath
	if detail.Task.WorktreePath != nil && *detail.Task.WorktreePath != "" {
		target = *detail.Task.WorktreePath
	}
	return paths.OpenInTerminal(target)
}

func (a *App) OpenInEditor(taskID string) error {
	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil {
		return err
	}
	target := detail.Project.RepoPath
	if detail.Task.WorktreePath != nil && *detail.Task.WorktreePath != "" {
		target = *detail.Task.WorktreePath
	}
	return paths.OpenInEditor(target)
}

func (a *App) OpenURL(url string) {
	if a.ctx != nil && (strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "http://")) {
		runtime.BrowserOpenURL(a.ctx, url)
	}
}

// --- AI Providers ---

func (a *App) ListAIProviders() []provider.ProviderInfo {
	return provider.DetectAll()
}

func (a *App) ListProviderModels(providerID string) []provider.ModelOption {
	return provider.ListModels(providerID)
}

func (a *App) GetAIConfig() (store.AIConfig, error) {
	return a.store.GetAIConfig()
}

func (a *App) SaveAIConfig(cfg store.AIConfig) error {
	return a.store.SaveAIConfig(cfg)
}

// --- Global Tool Permissions ---

func (a *App) GetRoleToolPermissions() (store.RoleToolPermissions, error) {
	return a.store.GetRoleToolPermissions()
}

func (a *App) GetDefaultRoleToolPermissions() store.RoleToolPermissions {
	return store.DefaultRoleToolPermissions()
}

func (a *App) SaveRoleToolPermissions(cfg store.RoleToolPermissions) error {
	return a.store.SaveRoleToolPermissions(cfg)
}

// --- Global MCP Settings ---

func (a *App) GetMCPConfig() (store.MCPConfig, error) {
	return a.store.GetMCPConfig()
}

// SaveMCPConfig validates, persists, and immediately syncs global MCP config
// to all installed non-flag AI CLIs (OpenCode, Antigravity, Codex, Gemini).
func (a *App) SaveMCPConfig(cfg store.MCPConfig) ([]provider.MCPSyncResult, error) {
	if err := a.store.SaveMCPConfig(cfg); err != nil {
		return nil, err
	}
	norm, err := a.store.GetMCPConfig()
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	exe, _ = filepath.Abs(exe)
	return provider.SyncGlobalMCPConfigs(norm, exe, a.dbPath), nil
}

func (a *App) HasMCPToggleConflict(cfg store.MCPConfig) bool {
	return provider.HasRoleToggleConflict(cfg)
}

// --- Prompt Configurator ---

func (a *App) GetPromptConfig() (store.PromptConfig, error) {
	return a.store.GetPromptConfig()
}

func (a *App) GetDefaultPromptConfig() store.PromptConfig {
	return store.DefaultPromptConfig()
}

func (a *App) SavePromptConfig(cfg store.PromptConfig) error {
	return a.store.SavePromptConfig(cfg)
}

func (a *App) GetCorePromptPreview(role string) string {
	return engine.CorePromptPreview(role)
}

func (a *App) RegisterProviderMCP(providerID string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return "", err
	}
	return provider.RegisterMCP(providerID, exe, a.dbPath)
}

// GenerateAIBrief runs a fast single-turn headless summary using the configured
// AI provider so the Overview modal can present a crisp executive brief.
func (a *App) GenerateAIBrief() (string, error) {
	aiCfg, _ := a.store.GetAIConfig()
	prov, err := provider.ResolveWithPolicy("", aiCfg.WorkerProvider, aiCfg.DisabledProviderMap())
	if err != nil {
		return "", err
	}
	claudePath := prov.Path
	tasks, err := a.store.ListTasks("", "")
	if err != nil {
		return "", err
	}
	type compact struct {
		ID      string `json:"id"`
		Project string `json:"project"`
		Status  string `json:"status"`
		Prio    int    `json:"p"`
		Title   string `json:"title"`
		Blocker string `json:"blocker,omitempty"`
		Summary string `json:"summary,omitempty"`
	}
	items := make([]compact, 0, len(tasks))
	for _, t := range tasks {
		if t.Status == store.StatusDone || t.Status == store.StatusIgnored {
			continue
		}
		c := compact{ID: t.ID, Project: t.ProjectSlug, Status: t.Status, Prio: t.Priority, Title: t.Title}
		if t.BlockedReason != nil {
			r := *t.BlockedReason
			if len(r) > 160 {
				r = r[:160] + "..."
			}
			c.Blocker = r
		}
		if t.Summary != nil {
			s := *t.Summary
			if len(s) > 160 {
				s = s[:160] + "..."
			}
			c.Summary = s
		}
		items = append(items, c)
	}
	raw, _ := json.Marshal(items)
	prompt := "Summarize this Kanban board in crisp Markdown for the user. Sections: **Top Priorities (Do Next)**, **Ready for Review**, **Blocked / Needs Your Input**, and **Quick Win Recommendations**. Reference card IDs like `t_abc123` and keep it concise and actionable.\n\nOpen cards JSON:\n" + string(raw)

	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	bctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	args := provider.BuildArgs(prov.ID, provider.RunSpec{
		Prompt:   prompt,
		Model:    aiCfg.WorkerModel,
		MaxTurns: 1,
		NoTools:  true,
	})
	cmd := exec.CommandContext(bctx, claudePath, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("AI brief failed (%s): %s", prov.Name, msg)
	}
	return provider.ExtractResultText(prov.ID, stdout.String()), nil
}
