package engine

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kabanx/internal/store"
)

func TestMergeAllowedTools(t *testing.T) {
	extra := "Bash(gh pr view *), Read, Bash(aws ssm get-parameter *)"
	got := store.MergeToolLists("Read,Edit,Bash(git diff *)", extra)
	want := "Read,Edit,Bash(git diff *),Bash(gh pr view *),Bash(aws ssm get-parameter *)"
	if got != want {
		t.Fatalf("MergeToolLists = %q, want %q", got, want)
	}
}

func TestOrphanRecoveryAndCancelWorker(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "engine.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer s.Close()

	// Create a real temp git repo for worktree creation
	repo := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run(repo, "init", "-b", "main")
	run(repo, "config", "user.email", "test@example.com")
	run(repo, "config", "user.name", "Test")
	_ = os.WriteFile(filepath.Join(repo, "README.md"), []byte("hi\n"), 0o644)
	run(repo, "add", ".")
	run(repo, "commit", "-m", "init")

	_, err = s.CreateProject(store.CreateProjectInput{Name: "demo", RepoPath: repo, BaseBranch: "main"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	// Simulate orphaned running task from a crashed prior session
	orphan, err := s.CreateTask(store.CreateTaskInput{ProjectSlug: "demo", Title: "Orphaned task", Status: store.StatusReady})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimTask(orphan.ID); err != nil {
		t.Fatal(err)
	}

	recovered, err := s.RecoverOrphanedRunning()
	if err != nil {
		t.Fatalf("RecoverOrphanedRunning: %v", err)
	}
	if len(recovered) != 1 || recovered[0] != orphan.ID {
		t.Fatalf("expected orphan %s recovered, got %v", orphan.ID, recovered)
	}
	refreshed, _ := s.GetTask(orphan.ID)
	if refreshed.Status != store.StatusReady {
		t.Fatalf("expected orphan moved back to ready, got %s", refreshed.Status)
	}

	// Test streaming log + CancelTaskWorker with a fake claude script
	fakeDir := t.TempDir()
	fakeClaude := filepath.Join(fakeDir, "claude")
	script := "#!/bin/sh\necho 'streaming line 1'\necho 'stderr note' >&2\nsleep 30\n"
	if err := os.WriteFile(fakeClaude, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	logsDir := t.TempDir()
	eng := New(s, dbPath, 2, nil)
	eng.logsDir = logsDir
	eng.claudePath = fakeClaude

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	claimed, err := s.ClaimTask(orphan.ID)
	if err != nil || claimed == nil {
		t.Fatalf("ClaimTask: %v %v", claimed, err)
	}
	proj, _ := s.GetProject("demo")
	eng.mu.Lock()
	eng.running[claimed.ID] = true
	eng.runGen[claimed.ID] = 1
	eng.mu.Unlock()
	eng.wg.Add(1)
	go eng.runWorker(ctx, fakeClaude, *proj, *claimed, 1)

	// Wait briefly for streaming output to hit the log file
	deadline := time.Now().Add(5 * time.Second)
	logPath := filepath.Join(logsDir, claimed.ID+"-attempt-2.log")
	sawStream := false
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(logPath); err == nil && strings.Contains(string(data), "streaming line 1") {
			sawStream = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !sawStream {
		t.Fatalf("expected live streaming output in %s", logPath)
	}

	if !eng.CancelTaskWorker(claimed.ID) {
		t.Fatalf("expected CancelTaskWorker to return true")
	}
	eng.wg.Wait()

	after, _ := s.GetTask(claimed.ID)
	if after.Status != store.StatusReady {
		t.Fatalf("expected cancelled task requeued to ready, got %s", after.Status)
	}
}

func TestWorkerPermissionDenialBlocksInsteadOfGivingUp(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "perm.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer s.Close()

	repo := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run(repo, "init", "-b", "main")
	run(repo, "config", "user.email", "test@example.com")
	run(repo, "config", "user.name", "Test")
	_ = os.WriteFile(filepath.Join(repo, "README.md"), []byte("hi\n"), 0o644)
	run(repo, "add", ".")
	run(repo, "commit", "-m", "init")

	_, err = s.CreateProject(store.CreateProjectInput{Name: "demo", RepoPath: repo, BaseBranch: "main"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	task, err := s.CreateTask(store.CreateTaskInput{ProjectSlug: "demo", Title: "Needs gh", Status: store.StatusReady})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.ClaimTask(task.ID)
	if err != nil || claimed == nil {
		t.Fatalf("ClaimTask: %v %v", claimed, err)
	}

	fakeDir := t.TempDir()
	fakeClaude := filepath.Join(fakeDir, "claude")
	script := "#!/bin/sh\nprintf '%s\\n' '{\"result\":\"permission denied\",\"permission_denials\":[{\"tool_name\":\"Bash\",\"tool_input\":{\"command\":\"gh pr view 12\"}}]}'\n"
	if err := os.WriteFile(fakeClaude, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	eng := New(s, dbPath, 1, nil)
	eng.logsDir = t.TempDir()
	eng.claudePath = fakeClaude

	proj, _ := s.GetProject("demo")
	eng.mu.Lock()
	eng.running[claimed.ID] = true
	eng.runGen[claimed.ID] = 1
	eng.mu.Unlock()
	eng.wg.Add(1)
	go eng.runWorker(context.Background(), fakeClaude, *proj, *claimed, 1)
	eng.wg.Wait()

	after, err := s.GetTask(claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != store.StatusBlocked {
		t.Fatalf("expected task blocked for permission, got %s", after.Status)
	}
	if after.RequestedTools == nil || *after.RequestedTools != "Bash(gh pr *)" {
		t.Fatalf("expected requested_tools 'Bash(gh pr *)', got %v", after.RequestedTools)
	}
	if after.Attempts != 1 {
		t.Fatalf("expected only 1 attempt used (no retry/give-up), got %d", after.Attempts)
	}

	// Grant for task and verify it resumes with extra_allowed_tools merged.
	resumed, err := s.GrantPermissions(after.ID, "", "task")
	if err != nil {
		t.Fatalf("GrantPermissions(task): %v", err)
	}
	if resumed.Status != store.StatusReady {
		t.Fatalf("expected task moved back to ready, got %s", resumed.Status)
	}
	if resumed.RequestedTools != nil {
		t.Fatalf("expected requested_tools cleared, got %v", *resumed.RequestedTools)
	}
	if resumed.ExtraAllowedTools == nil || !strings.Contains(*resumed.ExtraAllowedTools, "Bash(gh pr *)") {
		t.Fatalf("expected extra_allowed_tools to contain Bash(gh pr *), got %v", resumed.ExtraAllowedTools)
	}

	// Grant for project and verify projects.allowed_tools updated.
	if _, err := s.GrantPermissions(after.ID, "WebFetch", "project"); err != nil {
		t.Fatalf("GrantPermissions(project): %v", err)
	}
	projAfter, err := s.GetProject("demo")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(projAfter.AllowedTools, "WebFetch") {
		t.Fatalf("expected project allowed_tools to contain WebFetch, got %s", projAfter.AllowedTools)
	}
}

func TestEffectiveToolsAndAppendRolePrompt(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "eff.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer s.Close()

	if err := s.SaveRoleToolPermissions(store.RoleToolPermissions{
		Worker:    "Read,Bash(git status *)",
		Manager:   "mcp__kabanx__*,Read",
		Discovery: "Read,Grep",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMCPConfig(store.MCPConfig{
		Servers: []store.MCPServerConfig{
			store.BuiltinKabanxMCP(),
			{
				ID:               "ctx",
				Transport:        store.TransportStdio,
				Command:          "npx",
				Args:             []string{"-y", "ctx"},
				EnabledWorker:    true,
				EnabledManager:   false,
				EnabledDiscovery: true,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SavePromptConfig(store.PromptConfig{
		Worker:    "Always run unit tests.",
		Manager:   "Prefer P1 first.",
		Discovery: "Skip stale issues.",
	}); err != nil {
		t.Fatal(err)
	}

	eng := New(s, dbPath, 1, nil)
	extra := "Bash(go test *)"
	wTools := eng.EffectiveAllowedTools(store.RoleWorker, "Edit", &extra)
	for _, want := range []string{"Read", "Bash(git status *)", "Edit", "Bash(go test *)", "mcp__kabanx__*", "mcp__ctx__*"} {
		if !strings.Contains(wTools, want) {
			t.Fatalf("expected %q in worker tools %q", want, wTools)
		}
	}
	mTools := eng.EffectiveAllowedTools(store.RoleManager, "", nil)
	if !strings.Contains(mTools, "mcp__kabanx__*") || strings.Contains(mTools, "mcp__ctx__*") {
		t.Fatalf("unexpected manager tools: %q", mTools)
	}
	p := eng.AppendRolePrompt("CORE PROMPT", store.RoleWorker)
	if !strings.HasPrefix(p, "CORE PROMPT") || !strings.Contains(p, "Always run unit tests.") {
		t.Fatalf("unexpected composed prompt: %q", p)
	}
}

func TestLiveWriterKeepsTail(t *testing.T) {
	var mu sync.Mutex
	var buf bytes.Buffer
	w := &liveWriter{
		mu:       &mu,
		buf:      &buf,
		maxBytes: 10,
	}
	_, _ = w.Write([]byte("012345"))
	_, _ = w.Write([]byte("6789ab"))
	if got := buf.String(); got != "23456789ab" {
		t.Fatalf("expected tail %q, got %q", "23456789ab", got)
	}
	_, _ = w.Write([]byte("ABCDEFGHIJKLMNO"))
	if got := buf.String(); got != "FGHIJKLMNO" {
		t.Fatalf("expected tail %q after oversized write, got %q", "FGHIJKLMNO", got)
	}
}

func TestReleaseInactiveRunnersDoesNotCountOpenTerminals(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "kabanx.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	if _, err := s.CreateProject(store.CreateProjectInput{
		Slug: "proj", Name: "Proj", RepoPath: dir, BaseBranch: "main",
	}); err != nil {
		t.Fatalf("create project: %v", err)
	}
	reviewTask, err := s.CreateTask(store.CreateTaskInput{
		ProjectSlug: "proj", Title: "Moved to review", Status: store.StatusReview,
	})
	if err != nil {
		t.Fatalf("create review task: %v", err)
	}
	blockedTask, err := s.CreateTask(store.CreateTaskInput{
		ProjectSlug: "proj", Title: "Blocked task", Status: store.StatusBlocked,
	})
	if err != nil {
		t.Fatalf("create blocked task: %v", err)
	}
	runningTask, err := s.CreateTask(store.CreateTaskInput{
		ProjectSlug: "proj", Title: "Still running", Status: store.StatusRunning,
	})
	if err != nil {
		t.Fatalf("create running task: %v", err)
	}

	eng := New(s, dbPath, 3, nil)
	cancelled := map[string]bool{}
	eng.mu.Lock()
	eng.running[reviewTask.ID] = true
	eng.runGen[reviewTask.ID] = 1
	eng.workerCancels[reviewTask.ID] = func() { cancelled[reviewTask.ID] = true }
	eng.running[blockedTask.ID] = true
	eng.runGen[blockedTask.ID] = 2
	eng.workerCancels[blockedTask.ID] = func() { cancelled[blockedTask.ID] = true }
	eng.running[runningTask.ID] = true
	eng.runGen[runningTask.ID] = 3
	eng.nextRunGen = 3
	eng.mu.Unlock()

	eng.releaseInactiveRunners()

	snap := eng.Status()
	if snap.ActiveWorkers != 1 {
		t.Fatalf("expected ActiveWorkers=1 (only running task), got %d: %+v", snap.ActiveWorkers, snap.RunningTasks)
	}
	if snap.RunningTasks[0] != runningTask.ID {
		t.Fatalf("expected only %s in RunningTasks, got %+v", runningTask.ID, snap.RunningTasks)
	}
	if cancelled[reviewTask.ID] || cancelled[blockedTask.ID] {
		t.Fatalf("expected open terminal sessions for review/blocked tasks NOT to be cancelled: %+v", cancelled)
	}
}

func TestWorkerBlocksImmediatelyWhenRepoNotCheckedOutLocally(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "missing-repo.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer s.Close()

	missingRepo := filepath.Join(t.TempDir(), "not-cloned")
	proj, err := s.CreateProject(store.CreateProjectInput{
		Name: "remote-only", RepoPath: missingRepo, BaseBranch: "main",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	task, err := s.CreateTask(store.CreateTaskInput{
		ProjectSlug: proj.Slug, Title: "Needs checkout", Status: store.StatusReady,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	claimed, err := s.ClaimTask(task.ID)
	if err != nil || claimed == nil {
		t.Fatalf("ClaimTask: %v %v", claimed, err)
	}

	fakeDir := t.TempDir()
	fakeClaude := filepath.Join(fakeDir, "claude")
	if err := os.WriteFile(fakeClaude, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir)

	eng := New(s, dbPath, 1, nil)
	eng.logsDir = t.TempDir()
	eng.claudePath = fakeClaude
	eng.mu.Lock()
	eng.running[claimed.ID] = true
	eng.runGen[claimed.ID] = 1
	eng.mu.Unlock()
	eng.wg.Add(1)
	go eng.runWorker(context.Background(), fakeClaude, *proj, *claimed, 1)
	eng.wg.Wait()

	after, err := s.GetTask(claimed.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if after.Status != store.StatusBlocked {
		t.Fatalf("expected task blocked immediately, got %s", after.Status)
	}
	if after.Attempts != 1 {
		t.Fatalf("expected only 1 attempt consumed (no retry loop), got %d", after.Attempts)
	}
	if after.BlockedReason == nil || !strings.Contains(*after.BlockedReason, "not checked out locally") {
		t.Fatalf("expected actionable blocked reason, got %v", after.BlockedReason)
	}
}
