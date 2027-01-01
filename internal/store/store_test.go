package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestStoreStateRules(t *testing.T) {
	s := openTestStore(t)

	p, err := s.CreateProject(CreateProjectInput{
		Name:     "Demo App",
		RepoPath: "/tmp/demo-app",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if p.Slug != "demo-app" {
		t.Fatalf("expected slug demo-app, got %s", p.Slug)
	}

	// Create parent task in ready
	parent, err := s.CreateTask(CreateTaskInput{
		ProjectSlug: p.Slug,
		Title:       "Parent feature",
		Status:      StatusReady,
		Priority:    1,
	})
	if err != nil {
		t.Fatalf("CreateTask parent: %v", err)
	}
	if !strings.HasPrefix(parent.ID, "t_") || len(parent.ID) != 8 {
		t.Fatalf("unexpected task ID format: %s", parent.ID)
	}
	if parent.Status != StatusReady {
		t.Fatalf("expected parent ready, got %s", parent.Status)
	}

	// Child with unspecified status -> should become todo because parent is not done
	child, err := s.CreateTask(CreateTaskInput{
		ProjectSlug: p.Slug,
		ParentID:    &parent.ID,
		Title:       "Child task",
	})
	if err == nil {
		// Wait: empty status defaults to triage which rule 2 keeps!
		if child.Status != StatusTriage {
			t.Fatalf("expected triage kept when default, got %s", child.Status)
		}
	} else {
		t.Fatalf("CreateTask child triage: %v", err)
	}

	// Child with explicit todo -> stays todo
	childTodo, err := s.CreateTask(CreateTaskInput{
		ProjectSlug: p.Slug,
		ParentID:    &parent.ID,
		Title:       "Child dependent task",
		Status:      StatusTodo,
	})
	if err != nil {
		t.Fatalf("CreateTask childTodo: %v", err)
	}
	if childTodo.Status != StatusTodo {
		t.Fatalf("expected todo, got %s", childTodo.Status)
	}

	// Rule 4: Moving to blocked without reason must fail
	blockedStatus := StatusBlocked
	if _, _, err := s.UpdateTask(parent.ID, UpdateTaskInput{Status: &blockedStatus}); err == nil {
		t.Fatalf("expected error moving to blocked without reason")
	}

	// Block with reason succeeds
	bTask, err := s.BlockTask(parent.ID, "Which auth provider?", "worker")
	if err != nil {
		t.Fatalf("BlockTask: %v", err)
	}
	if bTask.Status != StatusBlocked || bTask.BlockedReason == nil || *bTask.BlockedReason != "Which auth provider?" {
		t.Fatalf("unexpected blocked task: %+v", bTask)
	}

	// Rule 5: Reply & unblock appends message, clears reason, moves to ready
	uTask, err := s.ReplyAndUnblock(parent.ID, "Use OAuth2 PKCE")
	if err != nil {
		t.Fatalf("ReplyAndUnblock: %v", err)
	}
	if uTask.Status != StatusReady || uTask.BlockedReason != nil {
		t.Fatalf("expected unblocked ready task with cleared reason, got %+v", uTask)
	}

	detail, err := s.GetTaskDetail(parent.ID)
	if err != nil {
		t.Fatalf("GetTaskDetail: %v", err)
	}
	if len(detail.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(detail.Messages))
	}

	// Atomic claim
	claimed, err := s.ClaimTask(parent.ID)
	if err != nil || claimed == nil {
		t.Fatalf("ClaimTask: %v %v", claimed, err)
	}
	if claimed.Status != StatusRunning || claimed.Attempts != 1 {
		t.Fatalf("unexpected claimed task: %+v", claimed)
	}
	// Double claim returns nil
	claimed2, err := s.ClaimTask(parent.ID)
	if err != nil || claimed2 != nil {
		t.Fatalf("expected second claim to return nil, got %+v %v", claimed2, err)
	}

	// Post-exit guard requeues while attempts < max_attempts
	st, _, err := s.HandleWorkerExit(parent.ID, "temporary error")
	if err != nil || st != StatusReady {
		t.Fatalf("expected requeue to ready, got %s %v", st, err)
	}

	// Rule 3: Moving parent to done promotes child todo -> ready
	doneStatus := StatusDone
	_, promoted, err := s.UpdateTask(parent.ID, UpdateTaskInput{Status: &doneStatus})
	if err != nil {
		t.Fatalf("UpdateTask done: %v", err)
	}
	if len(promoted) != 1 || promoted[0] != childTodo.ID {
		t.Fatalf("expected child %s promoted, got %v", childTodo.ID, promoted)
	}
	refreshedChild, _ := s.GetTask(childTodo.ID)
	if refreshedChild.Status != StatusReady {
		t.Fatalf("expected child status ready after promotion, got %s", refreshedChild.Status)
	}
}

func TestGlobalSettingsRoundTripAndValidation(t *testing.T) {
	s := openTestStore(t)

	// Tool permissions defaults & save
	perms, err := s.GetRoleToolPermissions()
	if err != nil {
		t.Fatalf("GetRoleToolPermissions: %v", err)
	}
	if !strings.Contains(perms.Worker, "mcp__kabanx__*") || !strings.Contains(perms.Manager, "mcp__kabanx__*") || !strings.Contains(perms.Discovery, "mcp__kabanx__*") {
		t.Fatalf("expected mcp__kabanx__* in all default role permissions: %+v", perms)
	}
	perms.Worker = "Read,Edit,Bash(go test *)"
	if err := s.SaveRoleToolPermissions(perms); err != nil {
		t.Fatalf("SaveRoleToolPermissions: %v", err)
	}
	gotPerms, err := s.GetRoleToolPermissions()
	if err != nil || gotPerms.Worker != "Read,Edit,Bash(go test *)" {
		t.Fatalf("unexpected saved permissions: %+v %v", gotPerms, err)
	}

	// MCP config always enforces built-in kabanx enabled for all roles
	mcpCfg, err := s.GetMCPConfig()
	if err != nil {
		t.Fatalf("GetMCPConfig: %v", err)
	}
	if len(mcpCfg.Servers) != 1 || mcpCfg.Servers[0].ID != BuiltinKabanx || !mcpCfg.Servers[0].Builtin {
		t.Fatalf("expected built-in kabanx server, got %+v", mcpCfg.Servers)
	}

	// Attempt to disable/remove kabanx + add custom stdio and http servers
	custom := MCPConfig{
		Servers: []MCPServerConfig{
			{
				ID:               BuiltinKabanx,
				Builtin:          false,
				EnabledWorker:    false,
				EnabledManager:   false,
				EnabledDiscovery: false,
			},
			{
				ID:               "context7",
				Name:             "Context7",
				Transport:        TransportStdio,
				Command:          "npx",
				Args:             []string{"-y", "@upstash/context7-mcp"},
				EnabledWorker:    true,
				EnabledManager:   false,
				EnabledDiscovery: true,
			},
			{
				ID:             "docs-http",
				Transport:      TransportHTTP,
				URL:            "https://example.com/mcp",
				EnabledManager: true,
			},
		},
	}
	if err := s.SaveMCPConfig(custom); err != nil {
		t.Fatalf("SaveMCPConfig: %v", err)
	}
	loadedMCP, err := s.GetMCPConfig()
	if err != nil {
		t.Fatalf("GetMCPConfig after save: %v", err)
	}
	if len(loadedMCP.Servers) != 3 {
		t.Fatalf("expected 3 servers, got %d: %+v", len(loadedMCP.Servers), loadedMCP.Servers)
	}
	kb := loadedMCP.Servers[0]
	if kb.ID != BuiltinKabanx || !kb.Builtin || !kb.EnabledWorker || !kb.EnabledManager || !kb.EnabledDiscovery {
		t.Fatalf("kabanx must remain locked enabled for all roles, got %+v", kb)
	}
	wWild := loadedMCP.EnabledToolWildcards(RoleWorker)
	if len(wWild) != 2 || wWild[0] != "mcp__kabanx__*" || wWild[1] != "mcp__context7__*" {
		t.Fatalf("unexpected worker MCP wildcards: %v", wWild)
	}
	mWild := loadedMCP.EnabledToolWildcards(RoleManager)
	if len(mWild) != 2 || mWild[0] != "mcp__kabanx__*" || mWild[1] != "mcp__docs-http__*" {
		t.Fatalf("unexpected manager MCP wildcards: %v", mWild)
	}

	// Reject invalid MCP configs
	if err := s.SaveMCPConfig(MCPConfig{Servers: []MCPServerConfig{{ID: "BAD ID", Command: "npx"}}}); err == nil {
		t.Fatalf("expected error for invalid MCP server ID")
	}
	if err := s.SaveMCPConfig(MCPConfig{Servers: []MCPServerConfig{{ID: "missing-cmd", Transport: TransportStdio}}}); err == nil {
		t.Fatalf("expected error for missing command")
	}
	if err := s.SaveMCPConfig(MCPConfig{Servers: []MCPServerConfig{{ID: "bad-url", Transport: TransportHTTP, URL: "ftp://example.com"}}}); err == nil {
		t.Fatalf("expected error for invalid URL")
	}

	// Prompt config defaults, single textarea per role, preserves explicit clear
	pc, err := s.GetPromptConfig()
	if err != nil {
		t.Fatalf("GetPromptConfig: %v", err)
	}
	if pc.Worker == "" || pc.Manager == "" || pc.Discovery == "" {
		t.Fatalf("expected non-empty default prompts: %+v", pc)
	}
	pc.Worker = "Custom worker rule"
	pc.Manager = ""
	if err := s.SavePromptConfig(pc); err != nil {
		t.Fatalf("SavePromptConfig: %v", err)
	}
	gotPC, err := s.GetPromptConfig()
	if err != nil {
		t.Fatalf("GetPromptConfig after save: %v", err)
	}
	if gotPC.Worker != "Custom worker rule" || gotPC.Manager != "" {
		t.Fatalf("expected preserved custom & cleared prompt, got %+v", gotPC)
	}
}

func TestAIConfigDisabledAndTaskAgentFields(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "agents.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	// SaveAIConfig normalizes IDs, deduplicates, and refuses to disable the default provider.
	if err := s.SaveAIConfig(AIConfig{
		WorkerProvider:    "AGY",
		DisabledProviders: []string{"agy", "Claude", "claude", "gemini"},
	}); err != nil {
		t.Fatalf("SaveAIConfig: %v", err)
	}
	cfg, err := s.GetAIConfig()
	if err != nil {
		t.Fatalf("GetAIConfig: %v", err)
	}
	if cfg.WorkerProvider != "agy" {
		t.Fatalf("expected worker_provider=agy, got %q", cfg.WorkerProvider)
	}
	if !cfg.IsProviderEnabled("agy") {
		t.Fatalf("default provider agy should stay enabled")
	}
	if cfg.IsProviderEnabled("claude") || cfg.IsProviderEnabled("gemini") {
		t.Fatalf("expected claude & gemini disabled, got %+v", cfg.DisabledProviders)
	}
	if len(cfg.DisabledProviders) != 2 {
		t.Fatalf("expected 2 deduplicated disabled providers, got %v", cfg.DisabledProviders)
	}

	// Task agent_provider & agent_effort persist on create, update, and clear cleanly.
	if _, err := s.CreateProject(CreateProjectInput{Name: "proj", RepoPath: t.TempDir(), BaseBranch: "main"}); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	prov := "  AGY "
	eff := " HIGH "
	task, err := s.CreateTask(CreateTaskInput{
		ProjectSlug:   "proj",
		Title:         "Per-card agent",
		AgentProvider: &prov,
		AgentEffort:   &eff,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if task.AgentProvider == nil || *task.AgentProvider != "agy" {
		t.Fatalf("expected agent_provider=agy, got %v", task.AgentProvider)
	}
	if task.AgentEffort == nil || *task.AgentEffort != "high" {
		t.Fatalf("expected agent_effort=high, got %v", task.AgentEffort)
	}

	empty := ""
	newProv := "claude"
	updated, _, err := s.UpdateTask(task.ID, UpdateTaskInput{
		AgentProvider: &newProv,
		AgentEffort:   &empty,
	})
	if err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	if updated.AgentProvider == nil || *updated.AgentProvider != "claude" {
		t.Fatalf("expected updated agent_provider=claude, got %v", updated.AgentProvider)
	}
	if updated.AgentEffort != nil {
		t.Fatalf("expected cleared agent_effort=nil, got %v", *updated.AgentEffort)
	}
}

func TestResetTaskAttempts(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "reset.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.CreateProject(CreateProjectInput{Name: "Proj", RepoPath: "/tmp/proj"}); err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(CreateTaskInput{ProjectSlug: "proj", Title: "Retry me", Status: StatusReady})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.ClaimTask(task.ID)
	if err != nil || claimed.Attempts != 1 {
		t.Fatalf("expected attempts=1, got %v (err=%v)", claimed, err)
	}
	reset, err := s.ResetTaskAttempts(task.ID)
	if err != nil || reset.Attempts != 0 {
		t.Fatalf("expected attempts=0 after reset, got %v (err=%v)", reset, err)
	}
}

func TestDependenciesPromotionAndCycleCheck(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "deps.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.CreateProject(CreateProjectInput{Name: "Proj", RepoPath: "/tmp/deps"}); err != nil {
		t.Fatal(err)
	}
	a, _ := s.CreateTask(CreateTaskInput{ProjectSlug: "proj", Title: "Dep A", Status: StatusReady})
	b, _ := s.CreateTask(CreateTaskInput{ProjectSlug: "proj", Title: "Dep B", Status: StatusReady})
	c, _ := s.CreateTask(CreateTaskInput{ProjectSlug: "proj", Title: "Child C", Status: StatusTodo})

	if err := s.AddTaskDependency(c.ID, a.ID); err != nil {
		t.Fatalf("AddTaskDependency c->a: %v", err)
	}
	if err := s.AddTaskDependency(c.ID, b.ID); err != nil {
		t.Fatalf("AddTaskDependency c->b: %v", err)
	}
	if err := s.AddTaskDependency(a.ID, c.ID); err == nil {
		t.Fatalf("expected cycle error for a->c")
	}

	done := StatusDone
	if _, promoted, err := s.UpdateTask(a.ID, UpdateTaskInput{Status: &done}); err != nil {
		t.Fatal(err)
	} else if len(promoted) != 0 {
		t.Fatalf("expected c to remain todo while b is open, got promoted=%v", promoted)
	}

	if _, promoted, err := s.UpdateTask(b.ID, UpdateTaskInput{Status: &done}); err != nil {
		t.Fatal(err)
	} else if len(promoted) != 1 || promoted[0] != c.ID {
		t.Fatalf("expected c promoted after both deps done, got promoted=%v", promoted)
	}

	if err := s.RecordTaskUsage(c.ID, 1200, 0.03, 45); err != nil {
		t.Fatalf("RecordTaskUsage: %v", err)
	}
	gotC, err := s.GetTask(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotC.TotalTokens == nil || *gotC.TotalTokens != 1200 || gotC.CostUSD == nil || *gotC.CostUSD != 0.03 || gotC.DurationSec == nil || *gotC.DurationSec != 45 {
		t.Fatalf("unexpected usage fields on task: %+v", gotC)
	}

	tpls, err := s.GetTaskTemplates()
	if err != nil || len(tpls) != 3 {
		t.Fatalf("expected 3 default templates, got %d (err=%v)", len(tpls), err)
	}
}

func TestTaskStarredAndOrdering(t *testing.T) {
	s := openTestStore(t)

	p, err := s.CreateProject(CreateProjectInput{
		Name:     "Star App",
		RepoPath: "/tmp/star-app",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	p1, err := s.CreateTask(CreateTaskInput{
		ProjectSlug: p.Slug,
		Title:       "High priority unstarred",
		Status:      StatusTodo,
		Priority:    1,
	})
	if err != nil {
		t.Fatalf("CreateTask p1: %v", err)
	}
	p3, err := s.CreateTask(CreateTaskInput{
		ProjectSlug: p.Slug,
		Title:       "Low priority to star",
		Status:      StatusTodo,
		Priority:    3,
	})
	if err != nil {
		t.Fatalf("CreateTask p3: %v", err)
	}
	if p1.Starred || p3.Starred {
		t.Fatalf("expected new tasks to default to unstarred")
	}

	star := true
	updated, _, err := s.UpdateTask(p3.ID, UpdateTaskInput{Starred: &star})
	if err != nil {
		t.Fatalf("UpdateTask star: %v", err)
	}
	if !updated.Starred {
		t.Fatalf("expected updated task to be starred")
	}

	tasks, err := s.ListTasks(p.Slug, StatusTodo)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(tasks) != 2 || tasks[0].ID != p3.ID || tasks[1].ID != p1.ID {
		t.Fatalf("expected starred task first, got %+v", tasks)
	}

	unstar := false
	updated, _, err = s.UpdateTask(p3.ID, UpdateTaskInput{Starred: &unstar})
	if err != nil {
		t.Fatalf("UpdateTask unstar: %v", err)
	}
	if updated.Starred {
		t.Fatalf("expected updated task to be unstarred")
	}

	tasks, err = s.ListTasks(p.Slug, StatusTodo)
	if err != nil {
		t.Fatalf("ListTasks after unstar: %v", err)
	}
	if len(tasks) != 2 || tasks[0].ID != p1.ID || tasks[1].ID != p3.ID {
		t.Fatalf("expected priority ordering after unstar, got %+v", tasks)
	}
}

func TestMigrateDropsAssigneeColumn(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open initial: %v", err)
	}
	if _, err := s.db.Exec(`ALTER TABLE tasks ADD COLUMN assignee TEXT NOT NULL DEFAULT 'coder';`); err != nil {
		_ = s.Close()
		t.Fatalf("add legacy assignee column: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close initial: %v", err)
	}

	s2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open migrated: %v", err)
	}
	defer func() { _ = s2.Close() }()

	rows, err := s2.db.Query(`PRAGMA table_info(tasks);`)
	if err != nil {
		t.Fatalf("PRAGMA table_info: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatalf("Scan table_info: %v", err)
		}
		if name == "assignee" {
			t.Fatalf("expected assignee column to be dropped by migration")
		}
	}
}
