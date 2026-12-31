package mcp

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"unicode"

	"kabanx/internal/gitutil"
	"kabanx/internal/paths"
	"kabanx/internal/store"
	"kabanx/internal/version"
)

type Server struct {
	store  *store.Store
	logger *log.Logger
}

func NewServer(s *store.Store, errOut io.Writer) *Server {
	if errOut == nil {
		errOut = os.Stderr
	}
	return &Server{
		store:  s,
		logger: log.New(errOut, "[kabanx-mcp] ", log.LstdFlags),
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type callToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (srv *Server) Serve(in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(out)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			srv.logger.Printf("invalid json: %v", err)
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}

		// Notifications have no ID and expect no response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		resp := srv.handleRequest(req)
		if err := enc.Encode(resp); err != nil {
			return fmt.Errorf("encode response: %w", err)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read stdin: %w", err)
	}
	return nil
}

func (srv *Server) handleRequest(req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "kabanx",
					"version": version.Version,
				},
			},
		}
	case "ping":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}
	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": toolDefinitions(),
			},
		}
	case "tools/call":
		var p callToolParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid params: " + err.Error()},
			}
		}
		res, isErr := srv.callTool(p.Name, p.Arguments)
		raw, err := json.Marshal(res)
		if err != nil {
			raw = []byte(fmt.Sprintf("%q", fmt.Sprintf("%v", res)))
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{
						"type": "text",
						"text": string(raw),
					},
				},
				"isError": isErr,
			},
		}
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (srv *Server) callTool(name string, argsRaw json.RawMessage) (any, bool) {
	if len(argsRaw) == 0 {
		argsRaw = []byte("{}")
	}
	switch name {
	// --- Projects ---
	case "kanban_projects":
		projects, err := srv.store.ListProjects(false)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return projects, false

	case "kanban_project_create":
		var args store.CreateProjectInput
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if strings.TrimSpace(args.BaseBranch) == "" && strings.TrimSpace(args.RepoPath) != "" {
			args.BaseBranch = gitutil.DetectBaseBranch(args.RepoPath)
		}
		p, err := srv.store.CreateProject(args)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return p, false

	case "kanban_project_update":
		var args struct {
			Slug         string  `json:"slug"`
			Name         *string `json:"name"`
			BaseBranch   *string `json:"base_branch"`
			AllowedTools *string `json:"allowed_tools"`
			Active       *bool   `json:"active"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if strings.TrimSpace(args.Slug) == "" {
			return map[string]string{"error": "slug is required"}, true
		}
		p, err := srv.store.UpdateProject(args.Slug, store.UpdateProjectInput{
			Name:         args.Name,
			BaseBranch:   args.BaseBranch,
			AllowedTools: args.AllowedTools,
			Active:       args.Active,
		})
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return p, false

	case "kanban_project_delete":
		var args struct {
			Slug string `json:"slug"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if strings.TrimSpace(args.Slug) == "" {
			return map[string]string{"error": "slug is required"}, true
		}
		if proj, err := srv.store.GetProject(args.Slug); err == nil && proj != nil {
			if tasks, tErr := srv.store.ListTasks(args.Slug, ""); tErr == nil {
				for _, t := range tasks {
					if t.WorktreePath != nil && *t.WorktreePath != "" {
						if dirty, _, cErr := gitutil.HasUncommittedChanges(*t.WorktreePath); cErr == nil && !dirty {
							_ = gitutil.RemoveWorktree(proj.RepoPath, *t.WorktreePath)
						}
					}
				}
			}
		}
		if err := srv.store.DeleteProject(args.Slug); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return map[string]any{"deleted": args.Slug}, false

	// --- Tasks ---
	case "kanban_list":
		var args struct {
			ProjectSlug string `json:"project_slug"`
			Status      string `json:"status"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		tasks, err := srv.store.ListTasks(args.ProjectSlug, args.Status)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return tasks, false

	case "kanban_show":
		var args struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if strings.TrimSpace(args.TaskID) == "" {
			return map[string]string{"error": "task_id is required"}, true
		}
		detail, err := srv.store.GetTaskDetail(args.TaskID)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return detail, false

	case "kanban_create":
		var args struct {
			ProjectSlug string   `json:"project_slug"`
			Title       string   `json:"title"`
			Body        string   `json:"body"`
			Status      string   `json:"status"`
			Assignee    string   `json:"assignee"`
			ParentID    *string  `json:"parent_id"`
			Priority    int      `json:"priority"`
			DependsOn   []string `json:"depends_on"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		// Deduplication guard: reject exact/normalized title duplicates across open tasks
		// (same project, or any project if the normalized title is >= 16 chars).
		normNew := normalizeTitle(args.Title)
		if normNew != "" {
			if existing, err := srv.store.ListTasks("", ""); err == nil {
				for _, et := range existing {
					if et.Status == store.StatusDone {
						continue
					}
					normOld := normalizeTitle(et.Title)
					if normOld == normNew && (et.ProjectSlug == args.ProjectSlug || len(normNew) >= 16) {
						return map[string]any{
							"duplicate": true,
							"note":      "matching open task already exists; use kanban_update or kanban_message instead of creating a duplicate",
							"task":      et,
						}, false
					}
				}
			}
		}
		t, err := srv.store.CreateTask(store.CreateTaskInput{
			ProjectSlug: args.ProjectSlug,
			Title:       args.Title,
			Body:        args.Body,
			Status:      args.Status,
			Assignee:    args.Assignee,
			ParentID:    args.ParentID,
			Priority:    args.Priority,
		})
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		for _, depID := range args.DependsOn {
			if err := srv.store.AddTaskDependency(t.ID, depID); err != nil {
				return map[string]string{"error": err.Error()}, true
			}
		}
		return t, false

	case "kanban_update":
		var args struct {
			TaskID   string  `json:"task_id"`
			Status   *string `json:"status"`
			Title    *string `json:"title"`
			Body     *string `json:"body"`
			Assignee *string `json:"assignee"`
			Priority *int    `json:"priority"`
			Starred  *bool   `json:"starred"`
			Summary  *string `json:"summary"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if strings.TrimSpace(args.TaskID) == "" {
			return map[string]string{"error": "task_id is required"}, true
		}
		in := store.UpdateTaskInput{
			Status:   args.Status,
			Title:    args.Title,
			Body:     args.Body,
			Assignee: args.Assignee,
			Priority: args.Priority,
			Starred:  args.Starred,
			Summary:  args.Summary,
		}
		if args.Status != nil && strings.TrimSpace(*args.Status) == store.StatusDone {
			detail, dErr := srv.store.GetTaskDetail(args.TaskID)
			if dErr != nil {
				return map[string]string{"error": dErr.Error()}, true
			}
			if detail.Task.Status != store.StatusDone && detail.Task.WorktreePath != nil && *detail.Task.WorktreePath != "" {
				wtPath := *detail.Task.WorktreePath
				dirty, porcelain, cErr := gitutil.HasUncommittedChanges(wtPath)
				if cErr != nil {
					return map[string]string{"error": fmt.Sprintf("failed to inspect worktree %s: %v", wtPath, cErr)}, true
				}
				if dirty {
					return map[string]string{"error": fmt.Sprintf("cannot mark task done: worktree has uncommitted changes; commit them first:\n%s", porcelain)}, true
				}
				if rErr := gitutil.RemoveWorktree(detail.Project.RepoPath, wtPath); rErr != nil {
					return map[string]string{"error": fmt.Sprintf("cannot mark task done: failed to remove worktree %s: %v", wtPath, rErr)}, true
				}
				empty := ""
				in.WorktreePath = &empty
			}
		}
		t, promoted, err := srv.store.UpdateTask(args.TaskID, in)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return map[string]any{
			"task":     t,
			"promoted": promoted,
		}, false

	case "kanban_star", "kanban_unstar":
		var args struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if strings.TrimSpace(args.TaskID) == "" {
			return map[string]string{"error": "task_id is required"}, true
		}
		starred := name == "kanban_star"
		t, _, err := srv.store.UpdateTask(args.TaskID, store.UpdateTaskInput{Starred: &starred})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return map[string]string{"error": "task not found"}, true
			}
			return map[string]string{"error": err.Error()}, true
		}
		return t, false

	case "kanban_block":
		var args struct {
			TaskID         string `json:"task_id"`
			Reason         string `json:"reason"`
			RequestedTools string `json:"requested_tools"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if strings.TrimSpace(args.TaskID) == "" {
			return map[string]string{"error": "task_id is required"}, true
		}
		t, err := srv.store.BlockForPermissions(args.TaskID, args.Reason, args.RequestedTools, "worker")
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return map[string]string{"error": "task not found"}, true
			}
			return map[string]string{"error": err.Error()}, true
		}
		return t, false

	case "kanban_reply":
		var args struct {
			TaskID string `json:"task_id"`
			Reply  string `json:"reply"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if strings.TrimSpace(args.TaskID) == "" {
			return map[string]string{"error": "task_id is required"}, true
		}
		t, err := srv.store.ReplyAndUnblock(args.TaskID, args.Reply)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return t, false

	case "kanban_message":
		var args struct {
			TaskID string `json:"task_id"`
			Author string `json:"author"`
			Body   string `json:"body"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if strings.TrimSpace(args.TaskID) == "" {
			return map[string]string{"error": "task_id is required"}, true
		}
		if err := srv.store.AddMessage(args.TaskID, args.Author, args.Body); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return map[string]any{"ok": true, "task_id": args.TaskID}, false

	case "kanban_delete":
		var args struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if strings.TrimSpace(args.TaskID) == "" {
			return map[string]string{"error": "task_id is required"}, true
		}
		if detail, err := srv.store.GetTaskDetail(args.TaskID); err == nil && detail != nil {
			if detail.Task.WorktreePath != nil && *detail.Task.WorktreePath != "" {
				if dirty, _, cErr := gitutil.HasUncommittedChanges(*detail.Task.WorktreePath); cErr == nil && !dirty {
					_ = gitutil.RemoveWorktree(detail.Project.RepoPath, *detail.Task.WorktreePath)
				}
			}
		}
		if err := srv.store.DeleteTask(args.TaskID); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return map[string]any{"deleted": args.TaskID}, false

	// --- Events, Diff, Log, Merge ---
	case "kanban_events":
		var args struct {
			Limit int `json:"limit"`
		}
		_ = json.Unmarshal(argsRaw, &args)
		events, err := srv.store.ListEvents(args.Limit)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return events, false

	case "kanban_diff":
		var args struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		detail, err := srv.store.GetTaskDetail(args.TaskID)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if detail.Task.WorktreePath == nil || *detail.Task.WorktreePath == "" {
			return map[string]any{"diff": "", "note": "no worktree created yet"}, false
		}
		diff, err := gitutil.Diff(*detail.Task.WorktreePath, detail.Project.BaseBranch)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return map[string]any{"diff": diff, "branch": detail.Task.Branch, "base_branch": detail.Project.BaseBranch}, false

	case "kanban_log":
		var args struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		latest, err := paths.FindLatestTaskLog(paths.LogsDir(), args.TaskID)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		if latest == "" {
			return map[string]any{"log": "", "note": "no worker log found"}, false
		}
		data, err := os.ReadFile(latest)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return map[string]any{"path": latest, "log": string(data)}, false

	case "kanban_merge":
		var args struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		detail, err := srv.store.GetTaskDetail(args.TaskID)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		branch := ""
		if detail.Task.Branch != nil {
			branch = *detail.Task.Branch
		}
		wtPath := ""
		if detail.Task.WorktreePath != nil {
			wtPath = *detail.Task.WorktreePath
		}
		out, err := gitutil.MergeTaskBranch(detail.Project.RepoPath, detail.Project.BaseBranch, wtPath, branch)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		done := store.StatusDone
		emptyWT := ""
		summary := "Merged " + branch + " into " + detail.Project.BaseBranch
		t, promoted, err := srv.store.UpdateTask(args.TaskID, store.UpdateTaskInput{
			Status:       &done,
			Summary:      &summary,
			WorktreePath: &emptyWT,
		})
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return map[string]any{
			"output":   out,
			"task":     t,
			"promoted": promoted,
		}, false

	default:
		return map[string]string{"error": "unknown tool: " + name}, true
	}
}

func normalizeTitle(s string) string {
	var b strings.Builder
	lastSpace := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace && b.Len() > 0 {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func toolDefinitions() []toolDef {
	return []toolDef{
		{
			Name:        "kanban_projects",
			Description: "List all registered repositories (slug, name, repo_path, base_branch, allowed_tools, active).",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "kanban_project_create",
			Description: "Register a new git repository with kabanx. Auto-detects base_branch if omitted.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repo_path":     map[string]any{"type": "string", "description": "Absolute path to the git repository"},
					"name":          map[string]any{"type": "string", "description": "Optional display name"},
					"slug":          map[string]any{"type": "string", "description": "Optional slug (derived from name if omitted)"},
					"base_branch":   map[string]any{"type": "string", "description": "Optional base branch (auto-detected if omitted)"},
					"allowed_tools": map[string]any{"type": "string", "description": "Optional comma-separated Claude Code --allowedTools list"},
					"active":        map[string]any{"type": "boolean", "description": "Whether the repo is active for autonomous dispatch (default true)"},
				},
				"required": []string{"repo_path"},
			},
		},
		{
			Name:        "kanban_project_update",
			Description: "Update an existing registered repository's settings (name, base_branch, allowed_tools, active).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"slug":          map[string]any{"type": "string", "description": "Project slug"},
					"name":          map[string]any{"type": "string", "description": "Updated display name"},
					"base_branch":   map[string]any{"type": "string", "description": "Updated base branch"},
					"allowed_tools": map[string]any{"type": "string", "description": "Updated comma-separated Claude Code --allowedTools list"},
					"active":        map[string]any{"type": "boolean", "description": "Enable or disable autonomous dispatch for this repo"},
				},
				"required": []string{"slug"},
			},
		},
		{
			Name:        "kanban_project_delete",
			Description: "Delete a registered repository and cascade-delete its tasks from kabanx (does not touch files on disk).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"slug": map[string]any{"type": "string", "description": "Project slug to remove"},
				},
				"required": []string{"slug"},
			},
		},
		{
			Name:        "kanban_list",
			Description: "List Kanban tasks across one or all projects, optionally filtered by status.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_slug": map[string]any{"type": "string", "description": "Optional project slug filter"},
					"status":       map[string]any{"type": "string", "description": "Optional status filter (triage, todo, ready, running, blocked, waiting, review, done, failed, ignored)"},
				},
			},
		},
		{
			Name:        "kanban_show",
			Description: "Return a task with project metadata, parent title/summary, child statuses, full task_messages thread, and recent events.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string", "description": "Task ID (e.g. t_ab12cd)"},
				},
				"required": []string{"task_id"},
			},
		},
		{
			Name:        "kanban_create",
			Description: "Create a new task or parent/child task in any registered project.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_slug": map[string]any{"type": "string", "description": "Target project slug"},
					"title":        map[string]any{"type": "string", "description": "Concise task title"},
					"body":         map[string]any{"type": "string", "description": "Detailed task requirements"},
					"status":       map[string]any{"type": "string", "description": "Optional initial status (triage, todo, ready)"},
					"assignee":     map[string]any{"type": "string", "description": "Optional assignee (default: coder)"},
					"parent_id":    map[string]any{"type": "string", "description": "Optional parent task ID"},
					"depends_on":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional list of task IDs this task depends on"},
					"priority":     map[string]any{"type": "integer", "description": "Priority 1 (highest) to 4 (lowest), default 2"},
				},
				"required": []string{"project_slug", "title", "body"},
			},
		},
		{
			Name:        "kanban_update",
			Description: "Update task fields or move status (triggers child promotion when moved to done).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id":  map[string]any{"type": "string", "description": "Task ID"},
					"status":   map[string]any{"type": "string", "description": "New status"},
					"title":    map[string]any{"type": "string", "description": "Updated title"},
					"body":     map[string]any{"type": "string", "description": "Updated body"},
					"assignee": map[string]any{"type": "string", "description": "Updated assignee"},
					"priority": map[string]any{"type": "integer", "description": "Updated priority 1-4"},
					"starred":  map[string]any{"type": "boolean", "description": "Star or unstar the task"},
					"summary":  map[string]any{"type": "string", "description": "Concise handoff summary"},
				},
				"required": []string{"task_id"},
			},
		},
		{
			Name:        "kanban_star",
			Description: "Star a task so it is highlighted and sorted to the top of its column.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string", "description": "Task ID"},
				},
				"required": []string{"task_id"},
			},
		},
		{
			Name:        "kanban_unstar",
			Description: "Remove the star from a task.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string", "description": "Task ID"},
				},
				"required": []string{"task_id"},
			},
		},
		{
			Name:        "kanban_block",
			Description: "Move a task to blocked with a specific question, blocker reason, or permission request for the user.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id":         map[string]any{"type": "string", "description": "Task ID"},
					"reason":          map[string]any{"type": "string", "description": "Specific question, blocker, or permission request for the user"},
					"requested_tools": map[string]any{"type": "string", "description": "Optional comma-separated tool patterns needed (e.g. Bash(gh pr view *),WebFetch) so the user can approve in one click"},
				},
				"required": []string{"task_id", "reason"},
			},
		},
		{
			Name:        "kanban_reply",
			Description: "Reply to a blocked (or failed) task, clear its blocked_reason, move it back to ready, and emit an unblocked event.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string", "description": "Task ID"},
					"reply":   map[string]any{"type": "string", "description": "Answer or instruction to unblock the task"},
				},
				"required": []string{"task_id", "reply"},
			},
		},
		{
			Name:        "kanban_message",
			Description: "Append a message to a task's thread without changing its status.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string", "description": "Task ID"},
					"author":  map[string]any{"type": "string", "description": "Author (user, manager, worker; default user)"},
					"body":    map[string]any{"type": "string", "description": "Message text"},
				},
				"required": []string{"task_id", "body"},
			},
		},
		{
			Name:        "kanban_delete",
			Description: "Delete a task by ID.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string", "description": "Task ID to delete"},
				},
				"required": []string{"task_id"},
			},
		},
		{
			Name:        "kanban_events",
			Description: "List recent board events and manager triage_decision entries.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{"type": "integer", "description": "Max events to return (default 100)"},
				},
			},
		},
		{
			Name:        "kanban_diff",
			Description: "Inspect the git diff for a task's worktree against its project's base_branch.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string", "description": "Task ID"},
				},
				"required": []string{"task_id"},
			},
		},
		{
			Name:        "kanban_log",
			Description: "Read the latest worker attempt log for a task.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string", "description": "Task ID"},
				},
				"required": []string{"task_id"},
			},
		},
		{
			Name:        "kanban_merge",
			Description: "Merge a task's branch into its project's base_branch, remove the worktree, and mark the task done (promoting child todo tasks).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string", "description": "Task ID"},
				},
				"required": []string{"task_id"},
			},
		},
	}
}
